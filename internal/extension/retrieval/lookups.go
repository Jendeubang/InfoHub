package retrieval

import (
	"context"
	"fmt"

	"gorm.io/gorm"
)

// DBLookups implements VisibilityLookup and GrantLookup from the extension
// tables (000142 kb_visibility, 000141 kb_dept_grant, 000138-140 directory).
type DBLookups struct {
	db *gorm.DB
}

func NewDBLookups(db *gorm.DB) *DBLookups {
	return &DBLookups{db: db}
}

// Level returns public/dept/whitelist for a KB. Unconfigured = dept (conservative).
func (d *DBLookups) Level(ctx context.Context, kbID string) (string, error) {
	var level string
	err := d.db.WithContext(ctx).Table("kb_visibility").
		Where("kb_id = ?", kbID).Select("level").Scan(&level).Error
	if err != nil {
		return "", fmt.Errorf("get visibility: %w", err)
	}
	if level == "" {
		return "dept", nil
	}
	return level, nil
}

// CanAccess answers whether localUserID may search kbID via department grant.
//
// Rules (SPEC-AU-01/02):
//   - public handled by caller (no lookup)
//   - whitelist: exact user id must appear in kb_visibility whitelist entries
//     (stored in metadata — not yet seeded; fail closed)
//   - dept: user's departments (user_dept_map via wecom_user.local_user_id)
//     must intersect kb_dept_grant.dept_id for this KB, including ancestors
//     when include_children is set. No grant rows => deny (conservative).
// HasAnyGrant reports whether any grant row exists for a KB. Used by the
// guard to fail-open only when authorization is not configured at all.
func (d *DBLookups) HasAnyGrant(ctx context.Context, kbID string) (bool, error) {
	var n int64
	if err := d.db.WithContext(ctx).Table("kb_dept_grant").
		Where("kb_id = ?", kbID).Count(&n).Error; err != nil {
		return false, fmt.Errorf("count grants: %w", err)
	}
	return n > 0, nil
}

func (d *DBLookups) CanAccess(ctx context.Context, localUserID, kbID string) (bool, error) {
	// Resolve level again to distinguish whitelist vs dept.
	var level string
	if err := d.db.WithContext(ctx).Table("kb_visibility").
		Where("kb_id = ?", kbID).Select("level").Scan(&level).Error; err != nil {
		return false, fmt.Errorf("get visibility: %w", err)
	}
	// Gather the user's department ids (needed by both whitelist-dept and dept).
	var deptIDs []int64
	if err := d.db.WithContext(ctx).Table("user_dept_map m").
		Joins("JOIN wecom_user u ON m.user_id = u.id").
		Where("u.local_user_id = ? AND u.status = ? AND u.deleted_at IS NULL", localUserID, "active").
		Select("m.dept_id").Scan(&deptIDs).Error; err != nil {
		return false, fmt.Errorf("user departments: %w", err)
	}

	if level == "whitelist" {
		return d.whitelistAccess(ctx, localUserID, deptIDs, kbID)
	}

	if len(deptIDs) == 0 {
		return false, nil
	}

	// T-13: load full department tree + this KB's grants, then evaluate
	// ancestor-chain authorization with a pure, unit-tested function.
	var allNodes []DeptNode
	if err := d.db.WithContext(ctx).Table("wecom_department").
		Select("dept_id AS id, parent_id").Scan(&allNodes).Error; err != nil {
		return false, fmt.Errorf("department tree: %w", err)
	}
	var grants []DeptGrant
	if err := d.db.WithContext(ctx).Table("kb_dept_grant").
		Where("kb_id = ?", kbID).
		Select("dept_id, include_children").Scan(&grants).Error; err != nil {
		return false, fmt.Errorf("grant lookup: %w", err)
	}
	return DeptAuthorized(deptIDs, allNodes, grants), nil
}

// whitelistAccess checks kb_whitelist_entry (SPEC-AU-01, T-whitelist):
//   - subject_type='user' with subject_id == localUserID -> allow
//   - subject_type='dept' -> reuse T-13 ancestor-chain logic (dept entries
//     are treated as include_children=true grants for their subtree)
//   - no entries -> fail closed (whitelist means explicit allow only)
func (d *DBLookups) whitelistAccess(
	ctx context.Context, localUserID string, deptIDs []int64, kbID string,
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

	deptGrants := make([]DeptGrant, 0)
	for _, e := range entries {
		if e.SubjectType == "user" && e.SubjectID == localUserID {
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
	var allNodes []DeptNode
	if err := d.db.WithContext(ctx).Table("wecom_department").
		Select("dept_id AS id, parent_id").Scan(&allNodes).Error; err != nil {
		return false, fmt.Errorf("department tree: %w", err)
	}
	return DeptAuthorized(deptIDs, allNodes, deptGrants), nil
}
