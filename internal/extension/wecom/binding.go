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
)

// BindResolver auto-binds a WeCom userid to a local WeKnora account on the
// first IM message (SPEC-ID-03, T-10). Implements im.IdentityResolver.
//
// Design constraints (ADR-004/006, and the session-scope invariant in
// internal/im/service.go): we ONLY stamp a context value via the IM hook —
// we never rewrite sessions.user_id, so existing IM session reuse keeps working.
type BindResolver struct {
	db       *gorm.DB
	userRepo interfaces.UserRepository
}

func NewBindResolver(db *gorm.DB, userRepo interfaces.UserRepository) *BindResolver {
	return &BindResolver{db: db, userRepo: userRepo}
}

// Resolve implements im.IdentityResolver.
// Rules:
//  1. Disabled WeCom member (离职) -> refuse (no local account, AC-04).
//  2. Already bound + local user active + tenant matches -> return it (idempotent).
//  3. Unbound -> auto-create a local shadow account and bind it (auto mode).
//  4. Concurrency: conditional UPDATE ... WHERE local_user_id IS NULL; on
//     RowsAffected=0 re-read (another goroutine won the race).
func (r *BindResolver) Resolve(
	ctx context.Context, msg *im.IncomingMessage, channel *im.IMChannel,
) (*types.User, error) {
	if msg == nil || channel == nil || msg.UserID == "" {
		return nil, nil
	}
	userid := msg.UserID
	tenantID := channel.TenantID

	// 1) Read the WeCom mirror row.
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
		// Not in synced directory (e.g. external group member): no binding,
		// upstream synthetic IM identity stays in effect.
		return nil, nil
	}
	if row.Status == "disabled" {
		logger.Warnf(ctx, "[WecomBind] disabled member %s refused (AC-04)", userid)
		return nil, fmt.Errorf("wecom user %s is disabled", userid)
	}

	// 2) Already bound -> validate local account and return.
	if row.LocalUserID != nil && *row.LocalUserID != "" {
		u, err := r.userRepo.GetUserByID(ctx, *row.LocalUserID)
		if err != nil {
			return nil, fmt.Errorf("get bound user %s: %w", *row.LocalUserID, err)
		}
		if u != nil && u.IsActive && u.TenantID == tenantID {
			return u, nil
		}
		return nil, fmt.Errorf("bound user %s inactive or wrong tenant", *row.LocalUserID)
	}

	// 3) Auto-create a local shadow account (no login possible).
	// Username/Email must be unique and within column limits (types/user.go).
	digest := sha256.Sum256([]byte(userid))
	short := hex.EncodeToString(digest[:])[:16]
	local := &types.User{
		ID:           uuid.New().String(),
		Username:     "wecom_" + short, // <=100 chars, unique
		Email:        "wecom+" + short + "@local.invalid",
		PasswordHash: "!" + hex.EncodeToString(digest[:]), // no valid login
		TenantID:     tenantID,
		IsActive:     true,
	}
	if err := r.userRepo.CreateUser(ctx, local); err != nil {
		return nil, fmt.Errorf("create local user for %s: %w", userid, err)
	}

	// 4) Conditional backfill (idempotent under concurrency).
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
		// Another goroutine bound first — re-read and use the winner's account.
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

// HashMobile is shared with the directory sync service for conflict matching.
func HashMobile(mobile string) string {
	if mobile == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(mobile)))
	return hex.EncodeToString(sum[:])
}
