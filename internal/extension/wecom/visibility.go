package wecom

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// VisibilityRepository 管理知识库可见性级别（迁移 000142，SPEC-AU-01）。
// 级别：public（全员）/ dept（仅部门，默认）/ whitelist（指定用户）。
type VisibilityRepository struct {
	db *gorm.DB
}

func NewVisibilityRepository(db *gorm.DB) *VisibilityRepository {
	return &VisibilityRepository{db: db}
}

// validLevel 在应用层也执行 CHECK 约束，
// 给出清晰错误而不是原始数据库报错。
func validLevel(level string) bool {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "public", "dept", "whitelist":
		return true
	}
	return false
}

// EnsureKBOwnedByCaller 校验 kbID 属于当前调用者的租户（系统管理员放行）。
func EnsureKBOwnedByCaller(ctx context.Context, db *gorm.DB, kbID string) error {
	if kbID == "" {
		return fmt.Errorf("kb_id is required")
	}
	var row struct {
		TenantID uint64
	}
	err := db.WithContext(ctx).Table("knowledge_bases").
		Where("id = ? AND deleted_at IS NULL", kbID).
		Select("tenant_id").Scan(&row).Error
	if err != nil {
		return fmt.Errorf("check kb ownership: %w", err)
	}
	if row.TenantID == 0 {
		return fmt.Errorf("knowledge base %s not found", kbID)
	}
	if types.IsSystemAdminFromContext(ctx) {
		return nil
	}
	callerTenant, ok := types.TenantIDFromContext(ctx)
	if !ok || callerTenant == 0 || row.TenantID != callerTenant {
		return fmt.Errorf("forbidden: knowledge base %s does not belong to current tenant", kbID)
	}
	return nil
}

// Get returns the effective visibility level for a KB.
// Unconfigured KBs default to "dept" (conservative by design, SPEC-AU-01).
func (r *VisibilityRepository) Get(ctx context.Context, kbID string) (string, error) {
	if err := EnsureKBOwnedByCaller(ctx, r.db, kbID); err != nil {
		return "", err
	}
	var level string
	err := r.db.WithContext(ctx).Table("kb_visibility").
		Where("kb_id = ?", kbID).Select("level").Scan(&level).Error
	if err != nil {
		return "", fmt.Errorf("get visibility %s: %w", kbID, err)
	}
	if level == "" {
		return string(types.DefaultVisibility), nil // conservative default
	}
	return level, nil
}

// Upsert sets the visibility level for a KB. Returns the stored level.
func (r *VisibilityRepository) Upsert(ctx context.Context, kbID, level string) (string, error) {
	level = strings.ToLower(strings.TrimSpace(level))
	if !validLevel(level) {
		return "", fmt.Errorf("invalid visibility level %q (want public/dept/whitelist)", level)
	}
	// Verify the KB exists and belongs to the caller's tenant.
	if err := EnsureKBOwnedByCaller(ctx, r.db, kbID); err != nil {
		return "", err
	}

	now := time.Now()
	err := r.db.WithContext(ctx).Table("kb_visibility").Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "kb_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"level", "updated_at"}),
	}).Create(&map[string]any{
		"id":         uuid.New().String(),
		"kb_id":      kbID,
		"level":      level,
		"created_at": now,
		"updated_at": now,
	}).Error
	if err != nil {
		return "", fmt.Errorf("upsert visibility %s: %w", kbID, err)
	}
	return level, nil
}
