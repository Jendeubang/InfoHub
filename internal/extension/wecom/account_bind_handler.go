package wecom

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/chataudit"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// AccountBindingRow 表示一条本地账号与其绑定的企微成员关系。
type AccountBindingRow struct {
	LocalUserID    string   `json:"local_user_id"`
	Username       string   `json:"username"`
	Email          string   `json:"email"`
	TenantRole     string   `json:"tenant_role"`
	IsActive       bool     `json:"is_active"`
	WecomUserID    string   `json:"wecom_userid"`
	WecomName      string   `json:"wecom_name"`
	WecomDepts     []string `json:"wecom_departments"`
	WecomStatus    string   `json:"wecom_status,omitempty"`
}

// WecomBindOption 供管理员下拉选择的企微通讯录成员。
type WecomBindOption struct {
	UserID       string   `json:"userid"`
	Name         string   `json:"name"`
	Status       string   `json:"status"`
	Departments  []string `json:"departments"`
	BoundLocalID string   `json:"bound_local_user_id,omitempty"`
}

// ListAccountBindings 处理 GET /api/v1/ext/wecom/account-bindings
// 列出当前空间所有本地注册账号（含分享链接注册号）及其企微通讯录绑定关系。
func (h *DepartmentsHandler) ListAccountBindings(c *gin.Context) {
	if h == nil || h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)

	// 1. 读取当前空间成员及其本地账号信息
	var members []struct {
		UserID   string `gorm:"column:user_id"`
		Role     string `gorm:"column:role"`
		Username string `gorm:"column:username"`
		Email    string `gorm:"column:email"`
		IsActive bool   `gorm:"column:is_active"`
	}
	if h.db.Migrator().HasTable("tenant_members") && h.db.Migrator().HasTable("users") {
		q := h.db.WithContext(ctx).Table("tenant_members tm").
			Select("tm.user_id, tm.role, u.username, u.email, u.is_active").
			Joins("JOIN users u ON u.id = tm.user_id AND u.deleted_at IS NULL")
		if tenantID > 0 {
			q = q.Where("tm.tenant_id = ?", tenantID)
		}
		if err := q.Order("tm.created_at ASC").Scan(&members).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
			return
		}
	}

	// 2. 读取企微部门与人员-部门映射
	deptNames := make(map[int64]string)
	if h.db.Migrator().HasTable("wecom_department") {
		var drows []struct {
			DeptID int64  `gorm:"column:dept_id"`
			Name   string `gorm:"column:name"`
		}
		_ = h.db.WithContext(ctx).Table("wecom_department").Select("dept_id, name").Scan(&drows).Error
		for _, d := range drows {
			deptNames[d.DeptID] = d.Name
		}
	}

	userDeptsByWecomRowID := make(map[string][]string)
	if h.db.Migrator().HasTable("user_dept_map") {
		var mrows []struct {
			UserID string `gorm:"column:user_id"`
			DeptID int64  `gorm:"column:dept_id"`
		}
		_ = h.db.WithContext(ctx).Table("user_dept_map").Select("user_id, dept_id").Scan(&mrows).Error
		for _, m := range mrows {
			if name := deptNames[m.DeptID]; name != "" {
				userDeptsByWecomRowID[m.UserID] = append(userDeptsByWecomRowID[m.UserID], name)
			}
		}
	}

	// 3. 读取企微通讯录成员与现有 local_user_id 绑定
	wecomByLocalID := make(map[string]struct {
		UserID string
		Name   string
		Status string
		Depts  []string
	})
	options := make([]WecomBindOption, 0)
	if h.db.Migrator().HasTable("wecom_user") {
		var wrows []struct {
			ID          string  `gorm:"column:id"`
			UserID      string  `gorm:"column:userid"`
			Name        string  `gorm:"column:name"`
			Status      string  `gorm:"column:status"`
			LocalUserID *string `gorm:"column:local_user_id"`
		}
		_ = h.db.WithContext(ctx).Table("wecom_user").
			Select("id, userid, name, status, local_user_id").
			Where("deleted_at IS NULL").
			Order("name ASC").
			Scan(&wrows).Error
		for _, w := range wrows {
			depts := userDeptsByWecomRowID[w.ID]
			if depts == nil {
				depts = []string{}
			}
			boundLocal := ""
			if w.LocalUserID != nil {
				boundLocal = strings.TrimSpace(*w.LocalUserID)
			}
			if boundLocal != "" {
				wecomByLocalID[boundLocal] = struct {
					UserID string
					Name   string
					Status string
					Depts  []string
				}{UserID: w.UserID, Name: w.Name, Status: w.Status, Depts: depts}
			}
			if w.Status == "active" {
				options = append(options, WecomBindOption{
					UserID:       w.UserID,
					Name:         w.Name,
					Status:       w.Status,
					Departments:  depts,
					BoundLocalID: boundLocal,
				})
			}
		}
	}

	rows := make([]AccountBindingRow, 0, len(members))
	for _, m := range members {
		// 跳过企微自动建号生成的纯占位账号（仅保留真实邮箱账号，或已绑定账号也展示便于排查）
		b := wecomByLocalID[m.UserID]
		depts := b.Depts
		if depts == nil {
			depts = []string{}
		}
		rows = append(rows, AccountBindingRow{
			LocalUserID: m.UserID,
			Username:    m.Username,
			Email:       m.Email,
			TenantRole:  m.Role,
			IsActive:    m.IsActive,
			WecomUserID: b.UserID,
			WecomName:   b.Name,
			WecomDepts:  depts,
			WecomStatus: b.Status,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"accounts":      rows,
			"wecom_options": options,
		},
	})
}

type saveAccountBindingBody struct {
	LocalUserID string `json:"local_user_id" binding:"required"`
	WecomUserID string `json:"wecom_userid"` // 留空表示解绑
}

// SaveAccountBinding 处理 PUT /api/v1/ext/wecom/account-bindings
// 管理员手动将本地注册账号（如分享链接注册号）绑定或解绑到企微通讯录成员。
func (h *DepartmentsHandler) SaveAccountBinding(c *gin.Context) {
	if h == nil || h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	var body saveAccountBindingBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "local_user_id is required"})
		return
	}
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	isSysAdmin := types.IsSystemAdminFromContext(ctx)
	localID := strings.TrimSpace(body.LocalUserID)
	wecomUID := strings.TrimSpace(body.WecomUserID)

	if !h.db.Migrator().HasTable("wecom_user") {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "尚未同步企微通讯录"})
		return
	}
	// 非系统管理员必须校验目标本地账号属于当前租户成员，严禁跨租户劫持绑定。
	if !isSysAdmin && tenantID > 0 && h.db.Migrator().HasTable("tenant_members") {
		var memberCnt int64
		if err := h.db.WithContext(ctx).Table("tenant_members").
			Where("tenant_id = ? AND user_id = ?", tenantID, localID).
			Count(&memberCnt).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
			return
		}
		if memberCnt == 0 {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "目标本地账号不属于当前租户，无权绑定"})
			return
		}
	}

	now := time.Now().UTC()
	var boundName string
	err := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 先解除该本地账号之前可能绑定的其他企微成员
		if e := tx.Table("wecom_user").
			Where("local_user_id = ?", localID).
			Updates(map[string]any{"local_user_id": nil, "bound_at": nil}).Error; e != nil {
			return e
		}
		if wecomUID == "" {
			return nil
		}
		// 2. 校验目标企微成员存在，且不得被普通租户管理员抢绑他人已绑定的真实账号
		var target struct {
			ID          string  `gorm:"column:id"`
			Name        string  `gorm:"column:name"`
			Status      string  `gorm:"column:status"`
			LocalUserID *string `gorm:"column:local_user_id"`
		}
		if e := tx.Table("wecom_user").
			Select("id, name, status, local_user_id").
			Where("userid = ? AND deleted_at IS NULL", wecomUID).
			Limit(1).Scan(&target).Error; e != nil {
			return e
		}
		if target.ID == "" {
			return fmt.Errorf("未找到企微成员: %s", wecomUID)
		}
		if !isSysAdmin && target.LocalUserID != nil {
			existingLocal := strings.TrimSpace(*target.LocalUserID)
			if existingLocal != "" && existingLocal != localID && tx.Migrator().HasTable("users") {
				var existingEmail string
				_ = tx.Table("users").Where("id = ?", existingLocal).Limit(1).Pluck("email", &existingEmail).Error
				isPlaceholder := strings.HasPrefix(strings.ToLower(strings.TrimSpace(existingEmail)), "wecom+") &&
					strings.HasSuffix(strings.ToLower(strings.TrimSpace(existingEmail)), "@local.invalid")
				if !isPlaceholder {
					return fmt.Errorf("该企微成员已绑定其他真实账号，请联系系统管理员先解绑")
				}
			}
		}
		boundName = target.Name
		// 3. 将目标企微成员绑定到该本地账号（若原指向自动占位号，直接换绑到真实账号）
		return tx.Table("wecom_user").
			Where("id = ?", target.ID).
			Updates(map[string]any{
				"local_user_id": localID,
				"bound_at":      now,
			}).Error
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}

	chataudit.EmitEvent(ctx, types.AuditAction("wecom.account.bind"), "user", localID, map[string]any{
		"local_user_id": localID,
		"wecom_userid":  wecomUID,
		"wecom_name":    boundName,
	})

	msg := "已解除企微账号绑定"
	if wecomUID != "" {
		msg = fmt.Sprintf("已成功绑定企微成员：%s（立刻继承其部门与文件夹权限）", boundName)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": msg,
		"data": gin.H{
			"local_user_id": localID,
			"wecom_userid":  wecomUID,
			"wecom_name":    boundName,
		},
	})
}
