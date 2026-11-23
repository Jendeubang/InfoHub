package wecom

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Repository persists synced directory data into migrations 000138-000140.
type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// UpsertDepartments writes the department tree. parent_id=0 means root.
func (r *Repository) UpsertDepartments(ctx context.Context, depts []Department, at time.Time) error {
	if len(depts) == 0 {
		return nil
	}
	rows := make([]map[string]any, 0, len(depts))
	for _, d := range depts {
		rows = append(rows, map[string]any{
			"dept_id":   d.DeptID,
			"name":      d.Name,
			"parent_id": d.ParentID,
			"sort":      d.Order,
			"synced_at": at,
		})
	}
	return r.db.WithContext(ctx).
		Table("wecom_department").
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "dept_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"name", "parent_id", "sort", "synced_at", "updated_at"}),
		}).
		Create(&rows).Error
}

// UpsertUsers writes members and their dept relations in one transaction.
// mobile is SHA-256 hashed (ERR-20: plaintext PII never stored).
func (r *Repository) UpsertUsers(ctx context.Context, users []User, at time.Time) (disabled int, err error) {
	if len(users) == 0 {
		return 0, nil
	}

	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, u := range users {
			status := u.NormalizedStatus()
			if status == "disabled" {
				disabled++
			}
			mobileHash := ""
			if u.Mobile != "" {
				sum := sha256.Sum256([]byte(u.Mobile))
				mobileHash = hex.EncodeToString(sum[:])
			}

			// Upsert wecom_user by userid
			if e := tx.Table("wecom_user").Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "userid"}},
				DoUpdates: clause.AssignmentColumns([]string{"name", "status", "mobile_hash", "synced_at", "updated_at"}),
			}).Create(&map[string]any{
				"userid":      u.UserID,
				"name":        u.Name,
				"status":      status,
				"mobile_hash": mobileHash,
				"synced_at":   at,
			}).Error; e != nil {
				return fmt.Errorf("upsert user %s: %w", u.UserID, e)
			}

			// Resolve local UUID for the user
			var userPK string
			if e := tx.Table("wecom_user").Where("userid = ?", u.UserID).
				Select("id").Scan(&userPK).Error; e != nil {
				return fmt.Errorf("lookup user %s: %w", u.UserID, e)
			}

			// Replace dept membership (authoritative from WeCom)
			if e := tx.Table("user_dept_map").Where("user_id = ?", userPK).
				Delete(&map[string]any{}).Error; e != nil {
				return fmt.Errorf("clear dept map %s: %w", u.UserID, e)
			}
			for i, deptID := range u.Department {
				primary := i == 0
				if e := tx.Table("user_dept_map").Create(&map[string]any{
					"user_id":    userPK,
					"dept_id":    deptID,
					"is_primary": primary,
				}).Error; e != nil {
					return fmt.Errorf("map user %s dept %d: %w", u.UserID, deptID, e)
				}
			}
		}
		return nil
	})
	return disabled, err
}

// MarkStale deactivates members not seen in this sync (departed employees).
// AC-04: disabled users lose access within 1 hour of the next incremental sync.
func (r *Repository) MarkStale(ctx context.Context, seenUserIDs []string, at time.Time) (int64, error) {
	q := r.db.WithContext(ctx).Table("wecom_user").
		Where("status = ?", "active").
		Where("deleted_at IS NULL")
	if len(seenUserIDs) > 0 {
		q = q.Where("userid NOT IN ?", seenUserIDs)
	}
	res := q.Updates(map[string]any{
		"status":    "disabled",
		"synced_at": at,
		"updated_at": at,
	})
	return res.RowsAffected, res.Error
}
