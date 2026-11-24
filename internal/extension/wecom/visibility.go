package wecom

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// VisibilityRepository manages KB visibility levels (migration 000142, SPEC-AU-01).
// Levels: public (all) / dept (department-only, default) / whitelist (explicit users).
type VisibilityRepository struct {
	db *gorm.DB
}

func NewVisibilityRepository(db *gorm.DB) *VisibilityRepository {
	return &VisibilityRepository{db: db}
}

// validLevel enforces the CHECK constraint at the application layer too,
// giving a clear error instead of a raw DB violation.
func validLevel(level string) bool {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "public", "dept", "whitelist":
		return true
	}
	return false
}

// Get returns the effective visibility level for a KB.
// Unconfigured KBs default to "dept" (conservative by design, SPEC-AU-01).
func (r *VisibilityRepository) Get(ctx context.Context, kbID string) (string, error) {
	var level string
	err := r.db.WithContext(ctx).Table("kb_visibility").
		Where("kb_id = ?", kbID).Select("level").Scan(&level).Error
	if err != nil {
		return "", fmt.Errorf("get visibility %s: %w", kbID, err)
	}
	if level == "" {
		return "dept", nil // conservative default
	}
	return level, nil
}

// Upsert sets the visibility level for a KB. Returns the stored level.
func (r *VisibilityRepository) Upsert(ctx context.Context, kbID, level string) (string, error) {
	level = strings.ToLower(strings.TrimSpace(level))
	if !validLevel(level) {
		return "", fmt.Errorf("invalid visibility level %q (want public/dept/whitelist)", level)
	}
	// Verify the KB exists (FK would catch it, but this gives a clear message).
	var n int64
	if err := r.db.WithContext(ctx).Table("knowledge_bases").
		Where("id = ? AND deleted_at IS NULL", kbID).Count(&n).Error; err != nil {
		return "", fmt.Errorf("check kb %s: %w", kbID, err)
	}
	if n == 0 {
		return "", fmt.Errorf("knowledge base %s not found", kbID)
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
