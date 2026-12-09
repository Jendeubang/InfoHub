package wecom

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/im"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// BindResolver 在首次 IM 消息时把企微 userid 自动绑定到 WeKnora 本地账号
// （SPEC-ID-03，T-10）。实现 im.IdentityResolver。
// 
// 设计约束（ADR-004/006，以及 internal/im/service.go 中的会话作用域不变量）：
// 只通过 IM hook 写入一个 context 值——
// 绝不改写 sessions.user_id，因此现有 IM 会话复用逻辑保持不变。
type BindResolver struct {
	db       *gorm.DB
	userRepo interfaces.UserRepository
}

func NewBindResolver(db *gorm.DB, userRepo interfaces.UserRepository) *BindResolver {
	return &BindResolver{db: db, userRepo: userRepo}
}

// Resolve 实现 im.IdentityResolver。
// 规则：
// 1. 企微成员已离职（disabled）→ 拒绝（不创建本地账号，AC-04）。
// 2. 已绑定 + 本地用户 active + 租户匹配 → 直接返回（幂等）。
// 3. 未绑定 → 自动创建本地影子账号并绑定（自动模式）。
// 4. 并发：条件 UPDATE ... WHERE local_user_id IS NULL；
//    RowsAffected=0 时重读（另一个 goroutine 抢先绑定）。
func (r *BindResolver) Resolve(
	ctx context.Context, msg *im.IncomingMessage, channel *im.IMChannel,
) (*types.User, error) {
	if msg == nil || channel == nil || msg.UserID == "" {
		return nil, nil
	}
	userid := msg.UserID
	tenantID := channel.TenantID

	// 1）读取企微镜像记录。
	var row struct {
		ID           string
		UserID       string
		Status       string
		LocalUserID  *string
		MobileHash   string
	}
	err := r.db.WithContext(ctx).Table("wecom_user").
		Select("id, userid, status, local_user_id, mobile_hash").
		Where("userid = ? AND deleted_at IS NULL", userid).
		Scan(&row).Error
	if err != nil {
		return nil, fmt.Errorf("lookup wecom_user %s: %w", userid, err)
	}
	if row.ID == "" {
		// 不在同步目录中（如外部群成员）：不绑定，
		// 上游合成 IM 身份继续生效。
		return nil, nil
	}
	if row.Status == "disabled" {
		logger.Warnf(ctx, "[WecomBind] disabled member %s refused (AC-04)", userid)
		return nil, fmt.Errorf("%w: wecom user %s is disabled", im.ErrIdentityDisabled, userid)
	}

	// 2）已绑定 → 校验本地账号状态并返回，同时兜底补齐 tenant_members。
	if row.LocalUserID != nil && *row.LocalUserID != "" {
		u, err := r.userRepo.GetUserByID(ctx, *row.LocalUserID)
		if err != nil {
			return nil, fmt.Errorf("get bound user %s: %w", *row.LocalUserID, err)
		}
		if u == nil || !u.IsActive || u.Status == string(types.UserStatusDisabled) {
			return nil, fmt.Errorf("%w: bound user %s inactive or disabled", im.ErrIdentityDisabled, *row.LocalUserID)
		}
		if u.TenantID != tenantID {
			return nil, fmt.Errorf("bound user %s wrong tenant", *row.LocalUserID)
		}
		_ = r.ensureTenantMembership(ctx, tenantID, u.ID)
		return u, nil
	}

	// 3）自动创建本地影子账号（不可密码登录），并发撞唯一键时自动重查复用。
	digest := sha256.Sum256([]byte(userid))
	short := hex.EncodeToString(digest[:])[:16]
	username := "wecom_" + short
	local := &types.User{
		ID:           uuid.New().String(),
		Username:     username, // <=100 chars, unique
		Email:        "wecom+" + short + "@local.invalid",
		PasswordHash: "!" + hex.EncodeToString(digest[:]), // no valid login
		TenantID:     tenantID,
		IsActive:     true,
		Status:       string(types.UserStatusActive),
	}
	if err := r.userRepo.CreateUser(ctx, local); err != nil {
		// 并发首次发消息可能同时撞 username/email 唯一键，重查已有账号。
		existing, gErr := r.userRepo.GetUserByUsername(ctx, username)
		if gErr != nil || existing == nil {
			return nil, fmt.Errorf("create local user for %s: %w", userid, err)
		}
		local = existing
	}

	// 确保写入默认 viewer 的 tenant_members，避免开启 RBAC 后网页 OAuth 登录 403。
	if err := r.ensureTenantMembership(ctx, tenantID, local.ID); err != nil {
		logger.Warnf(ctx, "[WecomBind] ensure tenant_members failed for %s: %v", local.ID, err)
	}

	// 4）条件回填（并发下幂等）。
	res := r.db.WithContext(ctx).Table("wecom_user").
		Where("userid = ? AND (local_user_id IS NULL OR local_user_id = '')", userid).
		Updates(map[string]any{
			"local_user_id": local.ID,
			"bound_at":      time.Now(),
		})
	if res.Error != nil {
		return nil, fmt.Errorf("bind wecom user %s: %w", userid, res.Error)
	}
	if res.RowsAffected == 0 {
		// 另一个 goroutine 先绑定——重读并使用胜出者的账号。
		var winner string
		if e := r.db.WithContext(ctx).Table("wecom_user").
			Where("userid = ?", userid).Select("local_user_id").Scan(&winner).Error; e != nil {
			return nil, fmt.Errorf("re-read binding %s: %w", userid, e)
		}
		u, e := r.userRepo.GetUserByID(ctx, winner)
		if e != nil || u == nil {
			return nil, fmt.Errorf("re-read bound user %s: %v", winner, e)
		}
		logger.Infof(ctx, "[WecomBind] %s concurrent-bind resolved to %s", userid, winner)
		return u, nil
	}

	logger.Infof(ctx, "[WecomBind] %s auto-bound to local user %s", userid, local.ID)
	return local, nil
}

// ensureTenantMembership 幂等写入 tenant_members(viewer)，保证 RBAC 下企微绑定账号可正常登录。
func (r *BindResolver) ensureTenantMembership(ctx context.Context, tenantID uint64, userID string) error {
	if tenantID == 0 || userID == "" {
		return nil
	}
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Table("tenant_members").
		Clauses(clause.OnConflict{DoNothing: true}).
		Create(&map[string]any{
			"id":         uuid.New().String(),
			"tenant_id":  tenantID,
			"user_id":    userID,
			"role":       string(types.TenantRoleViewer),
			"created_at": now,
			"updated_at": now,
		}).Error
}

// HashMobile 与通讯录同步服务共用，用于冲突匹配。
func HashMobile(mobile string) string {
	if mobile == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(mobile)))
	return hex.EncodeToString(sum[:])
}
