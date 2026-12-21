package retrieval

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

const deptTreeCacheTTL = 30 * time.Second

// DBLookups 从扩展表实现 VisibilityLookup 与 GrantLookup
// （000142 kb_visibility、000141 kb_dept_grant、000146 kb_whitelist_entry、000138-140 通讯录表）。
type DBLookups struct {
	db *gorm.DB

	deptMu        sync.RWMutex
	deptNodes     []DeptNode
	deptFetchedAt time.Time
}

func NewDBLookups(db *gorm.DB) *DBLookups {
	return &DBLookups{db: db}
}

func (d *DBLookups) loadDeptTree(ctx context.Context) ([]DeptNode, error) {
	d.deptMu.RLock()
	if !d.deptFetchedAt.IsZero() && time.Since(d.deptFetchedAt) < deptTreeCacheTTL {
		nodes := d.deptNodes
		d.deptMu.RUnlock()
		return nodes, nil
	}
	d.deptMu.RUnlock()

	var allNodes []DeptNode
	if err := d.db.WithContext(ctx).Table("wecom_department").
		Select("dept_id AS id, parent_id").Scan(&allNodes).Error; err != nil {
		return nil, fmt.Errorf("department tree: %w", err)
	}

	d.deptMu.Lock()
	d.deptNodes = allNodes
	d.deptFetchedAt = time.Now()
	d.deptMu.Unlock()
	return allNodes, nil
}

// Level 返回知识库的 public/dept/whitelist 级别；未配置默认为 dept（保守）。
func (d *DBLookups) Level(ctx context.Context, kbID string) (string, error) {
	var level string
	err := d.db.WithContext(ctx).Table("kb_visibility").
		Where("kb_id = ?", kbID).Select("level").Scan(&level).Error
	if err != nil {
		return "", fmt.Errorf("get visibility: %w", err)
	}
	if level == "" {
		return string(types.DefaultVisibility), nil
	}
	return level, nil
}

// Sensitivity 返回知识库密级（PUBLIC/INTERNAL/SENSITIVE/RESTRICTED）；
// 从 kb_sensitivity 扩展表读取，未配置时默认 INTERNAL。
func (d *DBLookups) Sensitivity(ctx context.Context, kbID string) (string, error) {
	if !d.db.Migrator().HasTable("kb_sensitivity") {
		return string(types.SensitivityInternal), nil
	}
	var sens string
	err := d.db.WithContext(ctx).Table("kb_sensitivity").
		Where("kb_id = ?", kbID).
		Select("level").Scan(&sens).Error
	if err != nil {
		return "", fmt.Errorf("get sensitivity: %w", err)
	}
	lv, ok := types.ParseSensitivityLevel(sens)
	if !ok {
		lv = types.SensitivityInternal
	}
	return string(lv), nil
}

// HasAnyGrant 判断知识库是否存在任何授权记录。
// 按知识库当前可见性级别分别检查 kb_whitelist_entry 或 kb_dept_grant。
func (d *DBLookups) HasAnyGrant(ctx context.Context, kbID string) (bool, error) {
	level, err := d.Level(ctx, kbID)
	if err != nil {
		return false, err
	}
	table := "kb_dept_grant"
	if level == "whitelist" {
		table = "kb_whitelist_entry"
	}
	var n int64
	if err := d.db.WithContext(ctx).Table(table).
		Where("kb_id = ?", kbID).Count(&n).Error; err != nil {
		return false, fmt.Errorf("count grants (%s): %w", table, err)
	}
	return n > 0, nil
}

// isUserActive 校验本地账号与企微通讯录绑定均未被停用/离职。
func (d *DBLookups) isUserActive(ctx context.Context, localUserID string) (bool, []string, error) {
	// 1. 若本地 users 表存在该用户，必须处于启用态（is_active=true 且 status!='disabled'）。
	var localRows []struct {
		IsActive bool
		Status   string
	}
	if err := d.db.WithContext(ctx).Table("users").
		Where("id = ? AND deleted_at IS NULL", localUserID).
		Select("is_active, status").Scan(&localRows).Error; err == nil && len(localRows) > 0 {
		if !localRows[0].IsActive || localRows[0].Status == "disabled" {
			return false, nil, nil
		}
	}

	// 2. 查询绑定的企微账号状态：若存在任何绑定记录但全部非 active（如离职 disabled），拒绝访问。
	var wecomRows []struct {
		UserID string
		Status string
	}
	if err := d.db.WithContext(ctx).Table("wecom_user").
		Where("local_user_id = ? AND deleted_at IS NULL", localUserID).
		Select("userid AS user_id, status").Scan(&wecomRows).Error; err != nil {
		return false, nil, fmt.Errorf("wecom user status: %w", err)
	}
	if len(wecomRows) > 0 {
		activeWecomIDs := make([]string, 0, len(wecomRows))
		for _, r := range wecomRows {
			if r.Status == "active" && r.UserID != "" {
				activeWecomIDs = append(activeWecomIDs, r.UserID)
			}
		}
		if len(activeWecomIDs) == 0 {
			return false, nil, nil
		}
		return true, activeWecomIDs, nil
	}
	return true, nil, nil
}

func (d *DBLookups) CanAccess(ctx context.Context, localUserID, kbID string) (bool, error) {
	active, activeWecomIDs, err := d.isUserActive(ctx, localUserID)
	if err != nil {
		return false, err
	}
	if !active {
		return false, nil
	}

	level, err := d.Level(ctx, kbID)
	if err != nil {
		return false, err
	}

	// 收集用户有效部门 ID（whitelist-dept 与 dept 分支都需要）。
	var deptIDs []int64
	if err := d.db.WithContext(ctx).Table("user_dept_map m").
		Joins("JOIN wecom_user u ON m.user_id = u.id").
		Where("u.local_user_id = ? AND u.status = ? AND u.deleted_at IS NULL", localUserID, "active").
		Select("m.dept_id").Scan(&deptIDs).Error; err != nil {
		return false, fmt.Errorf("user departments: %w", err)
	}

	if level == "whitelist" {
		return d.whitelistAccess(ctx, localUserID, activeWecomIDs, deptIDs, kbID)
	}

	if len(deptIDs) == 0 {
		return false, nil
	}

	// T-13：加载部门树（带短 TTL 缓存）与该库的授权记录，计算祖先链授权。
	allNodes, err := d.loadDeptTree(ctx)
	if err != nil {
		return false, err
	}
	var grants []DeptGrant
	if err := d.db.WithContext(ctx).Table("kb_dept_grant").
		Where("kb_id = ?", kbID).
		Select("dept_id, include_children").Scan(&grants).Error; err != nil {
		return false, fmt.Errorf("grant lookup: %w", err)
	}
	return DeptAuthorized(deptIDs, allNodes, grants), nil
}

// whitelistAccess 检查 kb_whitelist_entry（SPEC-AU-01）：
// - subject_type='user' 且 subject_id 命中 localUserID 或已激活的企微 userid → 允许
// - subject_type='dept' → 复用 T-13 祖先链逻辑（本部门及全部子部门均允许）
// - 无记录 → fail-closed（白名单意味着仅显式允许）
func (d *DBLookups) whitelistAccess(
	ctx context.Context, localUserID string, activeWecomIDs []string, deptIDs []int64, kbID string,
) (bool, error) {
	var entries []struct {
		SubjectType string `json:"subject_type"`
		SubjectID   string `json:"subject_id"`
	}
	if err := d.db.WithContext(ctx).Table("kb_whitelist_entry").
		Where("kb_id = ?", kbID).
		Select("subject_type, subject_id").Scan(&entries).Error; err != nil {
		return false, fmt.Errorf("whitelist lookup: %w", err)
	}
	if len(entries) == 0 {
		return false, nil // fail closed
	}

	wecomSet := make(map[string]bool, len(activeWecomIDs))
	for _, wid := range activeWecomIDs {
		wecomSet[wid] = true
	}

	deptGrants := make([]DeptGrant, 0)
	for _, e := range entries {
		if e.SubjectType == "user" && (e.SubjectID == localUserID || wecomSet[e.SubjectID]) {
			return true, nil
		}
		if e.SubjectType == "dept" {
			var id int64
			if _, err := fmt.Sscan(e.SubjectID, &id); err == nil {
				deptGrants = append(deptGrants, DeptGrant{DeptID: id, IncludeChildren: true})
			}
		}
	}
	if len(deptGrants) == 0 || len(deptIDs) == 0 {
		return false, nil
	}
	allNodes, err := d.loadDeptTree(ctx)
	if err != nil {
		return false, err
	}
	return DeptAuthorized(deptIDs, allNodes, deptGrants), nil
}
