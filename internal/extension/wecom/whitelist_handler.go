package wecom

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// WhitelistHandler manages kb_whitelist_entry (SPEC-AU-01).
type WhitelistHandler struct{ db *gorm.DB }

func NewWhitelistHandler(db *gorm.DB) *WhitelistHandler {
	return &WhitelistHandler{db: db}
}

type whitelistEntryJSON struct {
	SubjectType string `json:"subject_type"`
	SubjectID   string `json:"subject_id"`
}

type whitelistBody struct {
	KBID    string               `json:"kb_id"`
	Entries []whitelistEntryJSON `json:"entries"`
}

// List handles GET /api/ext/wecom/whitelist?kb_id=...
func (h *WhitelistHandler) List(c *gin.Context) {
	ctx := c.Request.Context()
	kbID := c.Query("kb_id")
	if err := EnsureKBOwnedByCaller(ctx, h.db, kbID); err != nil {
		c.JSON(visibilityErrStatus(err), gin.H{"success": false, "error": err.Error()})
		return
	}
	var rows []whitelistEntryJSON
	err := h.db.WithContext(ctx).Table("kb_whitelist_entry").
		Where("kb_id = ?", kbID).
		Select("subject_type, subject_id").Scan(&rows).Error
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// Set 处理 PUT /api/ext/wecom/whitelist —— 替换某库的全部白名单记录。
func (h *WhitelistHandler) Set(c *gin.Context) {
	var body whitelistBody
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

	txErr := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("kb_whitelist_entry").Where("kb_id = ?", body.KBID).
			Delete(&map[string]any{}).Error; err != nil {
			return err
		}
		for _, e := range body.Entries {
			if e.SubjectType != "user" && e.SubjectType != "dept" {
				continue
			}
			if e.SubjectID == "" {
				continue
			}
			if err := tx.Table("kb_whitelist_entry").Create(&map[string]any{
				"id": uuid.New().String(), "kb_id": body.KBID,
				"subject_type": e.SubjectType, "subject_id": e.SubjectID,
				"granted_by": actor,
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
		"kb_id": body.KBID, "entries": len(body.Entries),
	}})
}
