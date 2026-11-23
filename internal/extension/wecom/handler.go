package wecom

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// Handler exposes manual sync trigger (TAD §5.2: POST /api/ext/wecom/contacts/sync).
type Handler struct {
	svc *SyncService
}

func NewHandler(svc *SyncService) *Handler {
	return &Handler{svc: svc}
}

// TriggerSync runs a synchronous directory sync and returns stats.
// Admin-only (wired via rbacGuards.Admin() in routes.go) — directory data
// is sensitive and sync changes access scope.
func (h *Handler) TriggerSync(c *gin.Context) {
	ctx := c.Request.Context()
	stats, err := h.svc.SyncOnce(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"error":   err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    stats,
	})
}
