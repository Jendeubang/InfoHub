package wecom

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// GrantHandler persists department-to-KB authorizations (T-14).
type GrantHandler struct{ db *gorm.DB }

func NewGrantHandler(db *gorm.DB) *GrantHandler { return &GrantHandler{db: db} }

type grantBody struct {
	KBID            string  `json:"kb_id"`
	DeptIDs         []int64 `json:"dept_ids"`
	IncludeChildren bool    `json:"include_children"`
}

// ListGrants handles GET /api/ext/wecom/grants?kb_id=...
func (h *GrantHandler) ListGrants(c *gin.Context) {
	kbID := c.Query("kb_id")
	q := h.db.WithContext(c.Request.Context()).Table("kb_dept_grant").Select("dept_id, include_children")
	if kbID != "" {
		q = q.Where("kb_id = ?", kbID)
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

// SetGrants handles PUT /api/ext/wecom/grants — replaces all grants for a KB.
func (h *GrantHandler) SetGrants(c *gin.Context) {
	var body grantBody
	if err := c.ShouldBindJSON(&body); err != nil || body.KBID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "kb_id is required"})
		return
	}
	actorID, _ := c.Get(types.UserIDContextKey.String())
	actor, _ := actorID.(string)

	db := h.db.WithContext(c.Request.Context())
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
