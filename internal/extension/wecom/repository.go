package wecom

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Repository 把同步的通讯录数据写入迁移 000138-000140 的表。
type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// UpsertDepartments 写入部门树；parent_id=0 表示根节点。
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

// UpsertUsers 在单个事务内写入成员及其部门关系。
// 手机号做 SHA-256 哈希（ERR-20：绝不存明文 PII）。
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

			// 按 userid upsert wecom_user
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

			// 解析该用户的本地 UUID 与已绑定的中台账号 ID
			var wcMeta struct {
				ID          string  `gorm:"column:id"`
				LocalUserID *string `gorm:"column:local_user_id"`
			}
			if e := tx.Table("wecom_user").Where("userid = ?", u.UserID).
				Select("id, local_user_id").Scan(&wcMeta).Error; e != nil {
				return fmt.Errorf("lookup user %s: %w", u.UserID, e)
			}
			userPK := wcMeta.ID

			// 若该企微成员已绑定中台本地账号，同步企微通讯录时自动按企业微信姓名更新用户名（避免冲突）
			if wcMeta.LocalUserID != nil && strings.TrimSpace(*wcMeta.LocalUserID) != "" && strings.TrimSpace(u.Name) != "" && tx.Migrator().HasTable("users") {
				boundID := strings.TrimSpace(*wcMeta.LocalUserID)
				desiredName := strings.TrimSpace(u.Name)
				var dupCnt int64
				_ = tx.Table("users").
					Where("username = ? AND id <> ? AND deleted_at IS NULL", desiredName, boundID).
					Count(&dupCnt).Error
				if dupCnt == 0 {
					_ = tx.Table("users").
						Where("id = ? AND deleted_at IS NULL", boundID).
						Updates(map[string]any{
							"username":   desiredName,
							"updated_at": at,
						}).Error
				}
			}

			// 替换部门关系（以企微通讯录为准，去重并防御重复主键冲突）
			if e := tx.Table("user_dept_map").Where("user_id = ?", userPK).
				Delete(&map[string]any{}).Error; e != nil {
				return fmt.Errorf("clear dept map %s: %w", u.UserID, e)
			}
			seenDept := make(map[int64]struct{}, len(u.Department))
			idx := 0
			for _, deptID := range u.Department {
				if _, dup := seenDept[deptID]; dup {
					continue
				}
				seenDept[deptID] = struct{}{}
				primary := idx == 0
				idx++
				if e := tx.Table("user_dept_map").Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "user_id"}, {Name: "dept_id"}},
					DoNothing: true,
				}).Create(&map[string]any{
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

// MarkStale 将本次同步中未出现的托管成员置为失效（离职员工）。
// AC-04：离职用户在下次增量同步后 1 小时内失去访问权。
// 本地手工创建的影子账号（managed_by_sync=false）不参与此逻辑，
// 否则会被误判为离职，导致 Web/API 全量拒答。
func (r *Repository) MarkStale(ctx context.Context, seenUserIDs []string, at time.Time) (int64, error) {
	q := r.db.WithContext(ctx).Table("wecom_user").
		Where("status = ?", "active").
		Where("deleted_at IS NULL").
		Where("managed_by_sync = ?", true)
	if len(seenUserIDs) > 0 {
		q = q.Where("userid NOT IN ?", seenUserIDs)
	}
	res := q.Updates(map[string]any{
		"status":     "disabled",
		"synced_at":  at,
		"updated_at": at,
	})
	return res.RowsAffected, res.Error
}

// CascadeDisableLocalUsers 将企微通讯录中已停用/离职成员关联的本地账号同步置为停用，并吊销其未过期令牌。
func (r *Repository) CascadeDisableLocalUsers(ctx context.Context, at time.Time) (int64, error) {
	if r == nil || r.db == nil {
		return 0, nil
	}
	var localUserIDs []string
	if err := r.db.WithContext(ctx).Table("wecom_user").
		Select("local_user_id").
		Where("status = ? AND local_user_id IS NOT NULL AND local_user_id <> ''", "disabled").
		Pluck("local_user_id", &localUserIDs).Error; err != nil {
		return 0, err
	}
	if len(localUserIDs) == 0 {
		return 0, nil
	}
	var affected int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Migrator().HasTable("users") {
			res := tx.Table("users").
				Where("id IN ? AND (is_active = ? OR status <> ?)", localUserIDs, true, "disabled").
				Updates(map[string]any{
					"is_active":  false,
					"status":     "disabled",
					"updated_at": at,
				})
			if res.Error != nil {
				return res.Error
			}
			affected = res.RowsAffected
		}
		if tx.Migrator().HasTable("auth_tokens") {
			_ = tx.Table("auth_tokens").
				Where("user_id IN ?", localUserIDs).
				Delete(&map[string]any{}).Error
		}
		return nil
	})
	return affected, err
}
