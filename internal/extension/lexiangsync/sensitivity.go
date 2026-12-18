package lexiangsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// EnvAutoBySensitivity 开启“按知识库/文档密级自动分流同步”模式。
// 开启后：
//   - 「公开(PUBLIC)」与「内部普通(INTERNAL)」知识库绑定乐享空间后自动同步，无需手工维护文档 ID 白名单；
//   - 「内部敏感(SENSITIVE)」、「核心机密(RESTRICTED)」以及未配置密级的知识库一律 fail-closed 拦截在本地 PG，永不推送乐享。
const EnvAutoBySensitivity = "LEXIANG_SYNC_AUTO_BY_SENSITIVITY"

// AutoBySensitivityFromEnv 解析是否开启按密级自动分流模式（默认 false，保持既有显式白名单行为兼容）。
func AutoBySensitivityFromEnv() bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(EnvAutoBySensitivity)))
	switch raw {
	case "1", "true", "yes", "on", "enabled":
		return true
	default:
		return false
	}
}

// SensitivityChecker 判断知识库或单篇文档的有效密级是否允许同步到外部乐享知识库。
// 遵循 fail-closed 原则：任何查询失败、未配置密级或非法密级均降级为 RESTRICTED 并拒绝同步。
type SensitivityChecker interface {
	CheckKB(ctx context.Context, kbID string) (types.SensitivityLevel, bool, string, error)
	CheckDocument(ctx context.Context, kbID, knowledgeID string) (types.SensitivityLevel, bool, string, error)
}

// IsLexiangAllowedSensitivity 仅允许 PUBLIC(S0) 与 INTERNAL(S1) 出域同步至腾讯乐享；
// SENSITIVE(S2) 与 RESTRICTED(S3) 永久锁定在中台本地 PostgreSQL。
func IsLexiangAllowedSensitivity(level types.SensitivityLevel) bool {
	return level == types.SensitivityPublic || level == types.SensitivityInternal
}

// SQLSensitivityChecker 直接基于 kb_sensitivity、kb_dept_grant、dept_sensitivity、doc_lifecycle
// 计算知识库与文档的有效密级，避免反向依赖 modelrouter 扩展包。
type SQLSensitivityChecker struct {
	db *gorm.DB
}

// NewSQLSensitivityChecker 构造基于数据库表的密级门禁校验器。
func NewSQLSensitivityChecker(db *gorm.DB) *SQLSensitivityChecker {
	return &SQLSensitivityChecker{db: db}
}

var _ SensitivityChecker = (*SQLSensitivityChecker)(nil)

func (c *SQLSensitivityChecker) CheckKB(ctx context.Context, kbID string) (types.SensitivityLevel, bool, string, error) {
	kbID = strings.TrimSpace(kbID)
	if kbID == "" {
		return types.SensitivityRestricted, false, "kb_id is empty (fail-closed)", nil
	}
	if c == nil || c.db == nil {
		return types.SensitivityRestricted, false, "sensitivity db unavailable (fail-closed)", nil
	}

	// 1. 查询知识库自身密级（未配置按 fail-closed 视为 RESTRICTED）
	var kbRow struct {
		Level string `gorm:"column:level"`
	}
	err := c.db.WithContext(ctx).Table("kb_sensitivity").
		Select("level").Where("kb_id = ?", kbID).First(&kbRow).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return types.SensitivityRestricted, false,
				fmt.Sprintf("知识库 %s 未配置密级，按安全兜底规则锁定本地禁止同步乐享", kbID), nil
		}
		return types.SensitivityRestricted, false,
			fmt.Sprintf("查询知识库 %s 密级失败，按安全兜底规则禁止同步乐享", kbID), err
	}
	kbLevel, degraded := types.FailClosedSensitivityLevel(kbRow.Level)
	levels := []types.SensitivityLevel{kbLevel}
	if degraded {
		return types.SensitivityRestricted, false,
			fmt.Sprintf("知识库 %s 密级值无效(%q)，锁定本地禁止同步乐享", kbID, kbRow.Level), nil
	}

	// 2. 叠加该知识库已授权部门的密级基线（取最高密级）
	if c.db.Migrator().HasTable("kb_dept_grant") && c.db.Migrator().HasTable("dept_sensitivity") {
		var deptLevels []string
		if dErr := c.db.WithContext(ctx).Table("kb_dept_grant g").
			Joins("JOIN dept_sensitivity d ON d.dept_id = g.dept_id").
			Where("g.kb_id = ?", kbID).
			Pluck("d.level", &deptLevels).Error; dErr == nil {
			for _, raw := range deptLevels {
				lv, _ := types.FailClosedSensitivityLevel(raw)
				levels = append(levels, lv)
			}
		}
	}

	effective := types.MaxSensitivityLevel(levels...)
	if !IsLexiangAllowedSensitivity(effective) {
		return effective, false,
			fmt.Sprintf("知识库 %s 有效密级为 %s（涉密/核心机密），强制锁定本地 PG 禁止同步至乐享", kbID, effective), nil
	}
	return effective, true, "", nil
}

func (c *SQLSensitivityChecker) CheckDocument(ctx context.Context, kbID, knowledgeID string) (types.SensitivityLevel, bool, string, error) {
	kbLevel, kbAllowed, kbReason, err := c.CheckKB(ctx, kbID)
	if err != nil || !kbAllowed {
		return kbLevel, false, kbReason, err
	}
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" || !c.db.Migrator().HasTable("doc_lifecycle") {
		return kbLevel, true, "", nil
	}

	// 3. 叠加单篇文档在 doc_lifecycle 中的独立密级（若高于知识库密级，单调抬升）
	var docRow struct {
		SensitivityLevel *string `gorm:"column:sensitivity_level"`
	}
	dErr := c.db.WithContext(ctx).Table("doc_lifecycle").
		Select("sensitivity_level").
		Where("knowledge_id = ?", knowledgeID).
		First(&docRow).Error
	if dErr != nil {
		if errors.Is(dErr, gorm.ErrRecordNotFound) {
			return kbLevel, true, "", nil
		}
		return types.SensitivityRestricted, false,
			fmt.Sprintf("查询文档 %s 生命周期密级失败，按安全兜底规则禁止同步乐享", knowledgeID), dErr
	}
	if docRow.SensitivityLevel != nil && strings.TrimSpace(*docRow.SensitivityLevel) != "" {
		docLevel, degraded := types.FailClosedSensitivityLevel(*docRow.SensitivityLevel)
		if degraded {
			return types.SensitivityRestricted, false,
				fmt.Sprintf("文档 %s 密级值无效(%q)，锁定本地禁止同步乐享", knowledgeID, *docRow.SensitivityLevel), nil
		}
		effective := types.MaxSensitivityLevel(kbLevel, docLevel)
		if !IsLexiangAllowedSensitivity(effective) {
			return effective, false,
				fmt.Sprintf("文档 %s 密级为 %s（涉密/核心机密），已拦截并锁定本地 PG，禁止同步至乐享", knowledgeID, effective), nil
		}
		return effective, true, "", nil
	}
	return kbLevel, true, "", nil
}
