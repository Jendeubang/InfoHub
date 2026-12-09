package wecom

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// GrantHandler 持久化部门到知识库的授权（T-14）。
type GrantHandler struct{ db *gorm.DB }

func NewGrantHandler(db *gorm.DB) *GrantHandler { return &GrantHandler{db: db} }

type grantBody struct {
	KBID            string  `json:"kb_id"`
	DeptIDs         []int64 `json:"dept_ids"`
	IncludeChildren bool    `json:"include_children"`
}

// ListGrants 处理 GET /api/ext/wecom/grants?kb_id=...
func (h *GrantHandler) ListGrants(c *gin.Context) {
	ctx := c.Request.Context()
	kbID := c.Query("kb_id")
	if kbID != "" {
		if err := EnsureKBOwnedByCaller(ctx, h.db, kbID); err != nil {
			c.JSON(visibilityErrStatus(err), gin.H{"success": false, "error": err.Error()})
			return
		}
	}
	q := h.db.WithContext(ctx).Table("kb_dept_grant g").
		Joins("JOIN knowledge_bases kb ON kb.id = g.kb_id AND kb.deleted_at IS NULL").
		Select("g.dept_id, g.include_children")
	if kbID != "" {
		q = q.Where("g.kb_id = ?", kbID)
	} else if !types.IsSystemAdminFromContext(ctx) {
		tenantID, ok := types.TenantIDFromContext(ctx)
		if !ok || tenantID == 0 {
			c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
			return
		}
		q = q.Where("kb.tenant_id = ?", tenantID)
	}
	var rows []struct {
		DeptID          int64 `json:"dept_id"`
		IncludeChildren bool  `json:"include_children"`
	}
	if err := q.Scan(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// SetGrants 处理 PUT /api/ext/wecom/grants —— 替换某库的全部授权。
func (h *GrantHandler) SetGrants(c *gin.Context) {
	var body grantBody
	if err := c.ShouldBindJSON(&body); err != nil || body.KBID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "kb_id is required"})
		return
	}
	ctx := c.Request.Context()
	if err := EnsureKBOwnedByCaller(ctx, h.db, body.KBID); err != nil {
		c.JSON(visibilityErrStatus(err), gin.H{"success": false, "error": err.Error()})
		return
	}
	actorID, _ := c.Get(types.UserIDContextKey.String())
	actor, _ := actorID.(string)

	db := h.db.WithContext(ctx)
	txErr := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("kb_dept_grant").Where("kb_id = ?", body.KBID).
			Delete(&map[string]any{}).Error; err != nil {
			return err
		}
		for _, deptID := range body.DeptIDs {
			if err := tx.Table("kb_dept_grant").Create(&map[string]any{
				"id": uuid.New().String(), "kb_id": body.KBID, "dept_id": deptID,
				"include_children": body.IncludeChildren, "granted_by": actor,
				"created_at": gorm.Expr("NOW()"), "updated_at": gorm.Expr("NOW()"),
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": txErr.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"kb_id": body.KBID, "dept_count": strconv.Itoa(len(body.DeptIDs)),
	}})
}
