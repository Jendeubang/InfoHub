package retrieval

import (
	"context"
	"fmt"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// DBLookups 从扩展表实现 VisibilityLookup 与 GrantLookup
// （000142 kb_visibility、000141 kb_dept_grant、000138-140 通讯录表）。
type DBLookups struct {
	db *gorm.DB
}

func NewDBLookups(db *gorm.DB) *DBLookups {
	return &DBLookups{db: db}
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

// CanAccess 判断 localUserID 是否可通过部门授权检索 kbID。
// 
// 规则（SPEC-AU-01/02）：
// - public：由调用方处理（不查库）
// - whitelist：用户 ID 必须出现在 kb_visibility 的白名单记录中
//   （存于 metadata —— 尚未初始化；当前 fail-closed）
// - dept：用户部门（user_dept_map 经 wecom_user.local_user_id）
//   必须与该库的 kb_dept_grant.dept_id 有交集；include_children 为真时
//   包含祖先部门。没有任何授权记录则拒绝（保守）。
// HasAnyGrant 判断知识库是否存在任何授权记录。供 guard 使用，
// 仅在授权完全未配置时 fail-open。
func (d *DBLookups) HasAnyGrant(ctx context.Context, kbID string) (bool, error) {
	var n int64
	if err := d.db.WithContext(ctx).Table("kb_dept_grant").
		Where("kb_id = ?", kbID).Count(&n).Error; err != nil {
		return false, fmt.Errorf("count grants: %w", err)
	}
	return n > 0, nil
}

func (d *DBLookups) CanAccess(ctx context.Context, localUserID, kbID string) (bool, error) {
	// 再次解析级别，用于区分 whitelist 与 dept。
	var level string
	if err := d.db.WithContext(ctx).Table("kb_visibility").
		Where("kb_id = ?", kbID).Select("level").Scan(&level).Error; err != nil {
		return false, fmt.Errorf("get visibility: %w", err)
	}
	// 收集用户部门 ID（whitelist-dept 与 dept 分支都需要）。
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

	// T-13：加载完整部门树与该库的授权记录，再用纯函数
	// （已单测）计算祖先链授权。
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

// whitelistAccess 检查 kb_whitelist_entry（SPEC-AU-01）：
// - subject_type='user' 且 subject_id == localUserID → 允许
// - subject_type='dept' → 复用 T-13 祖先链逻辑（部门记录视为
//   其子树的 include_children=true 授权）
// - 无记录 → fail-closed（白名单意味着仅显式允许）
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
