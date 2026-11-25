package wecom

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// DepartmentsHandler 暴露已同步的企微部门树（T-14）。
type DepartmentsHandler struct{ db *gorm.DB }

func NewDepartmentsHandler(db *gorm.DB) *DepartmentsHandler {
	return &DepartmentsHandler{db: db}
}

// List 处理 GET /api/v1/ext/wecom/departments。
func (h *DepartmentsHandler) List(c *gin.Context) {
	var rows []Department
	if err := h.db.WithContext(c.Request.Context()).Table("wecom_department").
		Order("parent_id, sort, dept_id").
		Scan(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// Users 处理 GET /api/v1/ext/wecom/users —— 白名单编辑器用的成员只读列表。
// 只返回 active 且未删除的通讯录成员，避免给白名单添加离职人员。
func (h *DepartmentsHandler) Users(c *gin.Context) {
	var rows []struct {
		UserID string `json:"userid" gorm:"column:userid"`
		Name   string `json:"name" gorm:"column:name"`
		Status string `json:"status" gorm:"column:status"`
	}
	if err := h.db.WithContext(c.Request.Context()).Table("wecom_user").
		Where("status = ? AND deleted_at IS NULL", "active").
		Order("name, userid").
		Select("userid, name, status").
		Scan(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// KnowledgeBases 处理 GET /api/v1/ext/wecom/kb-list —— 轻量列表，
// 供授权 UI 选择知识库，无需引入上游 handler。
func (h *DepartmentsHandler) KnowledgeBases(c *gin.Context) {
	tid, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var rows []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := h.db.WithContext(c.Request.Context()).Table("knowledge_bases").
		Where("tenant_id = ? AND deleted_at IS NULL", tid).
		Order("name").Scan(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}
