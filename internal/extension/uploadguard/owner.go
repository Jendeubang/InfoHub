// 归口部门解析：上传的受控文档需要 owner_dept_id，
// 否则 docreview 状态机的 submit_review 守卫会拒绝（实测缺陷）。
//
// 优先级：
//  1. 文档正文里的「归口部门：XXX」→ 匹配 wecom_department.name
//  2. 上传者在企微通讯录里的第一个部门
//  3. 部门表中最小非根部门 id（保守默认，保证审核流可用）
package uploadguard

import (
	"context"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

var ownerDeptRe = regexp.MustCompile(`(?m)^\s*归口部门\s*[:：]\s*([^\s\r\n]+)`)

type deptRow struct {
	DeptID   int64  `gorm:"column:dept_id"`
	Name     string `gorm:"column:name"`
	ParentID int64  `gorm:"column:parent_id"`
}

// ResolveOwnerDept 返回该次上传应写入 lifecycle 的 owner_dept_id。
func ResolveOwnerDept(ctx context.Context, db *gorm.DB, content []byte) *int64 {
	if db == nil {
		return nil
	}
	var depts []deptRow
	if err := db.WithContext(ctx).Table("wecom_department").
		Select("dept_id, name, parent_id").Order("dept_id").Scan(&depts).Error; err != nil || len(depts) == 0 {
		return nil
	}

	// 1. 文档正文声明的归口部门
	if m := ownerDeptRe.FindSubmatch(content); len(m) > 1 {
		name := strings.TrimSpace(string(m[1]))
		for _, d := range depts {
			if d.Name == name || strings.Contains(name, d.Name) || strings.Contains(d.Name, name) {
				id := d.DeptID
				return &id
			}
		}
	}

	// 2. 上传者所在部门
	if userID, ok := types.UserIDFromContext(ctx); ok && userID != "" {
		var deptID int64
		err := db.WithContext(ctx).Table("user_dept_map m").
			Joins("JOIN wecom_user u ON u.id = m.user_id").
			Where("(u.userid = ? OR u.id = ? OR u.local_user_id = ?) AND u.status = ? AND u.deleted_at IS NULL",
				userID, userID, userID, "active").
			Order("m.dept_id").Limit(1).Pluck("m.dept_id", &deptID).Error
		if err == nil && deptID > 0 {
			return &deptID
		}
	}

	// 3. 保守默认：最小非根部门
	for _, d := range depts {
		if d.ParentID > 0 {
			id := d.DeptID
			return &id
		}
	}
	id := depts[0].DeptID
	return &id
}
