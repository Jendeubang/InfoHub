package wecom

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// VisibilityHandler exposes KB visibility configuration (SPEC-AU-01, T-12).
type VisibilityHandler struct {
	repo *VisibilityRepository
}

func NewVisibilityHandler(repo *VisibilityRepository) *VisibilityHandler {
	return &VisibilityHandler{repo: repo}
}

func visibilityErrStatus(err error) int {
	msg := err.Error()
	if strings.Contains(msg, "forbidden") {
		return http.StatusForbidden
	}
	if strings.Contains(msg, "not found") {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// GetVisibility returns the configured level (default "dept").
// GET /api/ext/wecom/visibility/:kb_id
func (h *VisibilityHandler) GetVisibility(c *gin.Context) {
	kbID := c.Param("kb_id")
	level, err := h.repo.Get(c.Request.Context(), kbID)
	if err != nil {
		c.JSON(visibilityErrStatus(err), gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"kb_id": kbID, "level": level,
	}})
}

// SetVisibilityRequest is the body of PUT /visibility/:kb_id.
type SetVisibilityRequest struct {
	Level string `json:"level" binding:"required"`
}

// SetVisibility handles PUT /api/ext/wecom/visibility/:kb_id.
func (h *VisibilityHandler) SetVisibility(c *gin.Context) {
	kbID := c.Param("kb_id")
	var req SetVisibilityRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "level is required"})
		return
	}
	level, err := h.repo.Upsert(c.Request.Context(), kbID, req.Level)
	if err != nil {
		status := visibilityErrStatus(err)
		if len(req.Level) == 0 || !validLevel(req.Level) {
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"kb_id": kbID, "level": level,
	}})
}
