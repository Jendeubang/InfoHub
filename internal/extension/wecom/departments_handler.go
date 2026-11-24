package wecom

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// DepartmentsHandler exposes the synced WeCom department tree (T-14).
type DepartmentsHandler struct{ db *gorm.DB }

func NewDepartmentsHandler(db *gorm.DB) *DepartmentsHandler {
	return &DepartmentsHandler{db: db}
}

// List handles GET /api/v1/ext/wecom/departments.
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

// KnowledgeBases handles GET /api/v1/ext/wecom/kb-list — a lightweight list
// for the authorization UI to pick a KB without importing upstream handler.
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
