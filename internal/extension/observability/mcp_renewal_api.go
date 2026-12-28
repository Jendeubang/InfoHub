package observability

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/extension/wecomnotify"
)

type mcpRenewalResponse struct {
	*wecomnotify.PeriodicReminderConfig
	SidecarReady bool `json:"sidecar_ready"`
}

// GetMCPRenewalReminder GET /api/v1/ext/observability/reminders/mcp-renewal
func (h *Handler) GetMCPRenewalReminder(c *gin.Context) {
	db := h.evalDB()
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "database not configured"})
		return
	}
	cfg, err := wecomnotify.GetOrInitMCPRenewalReminder(c.Request.Context(), db)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	svc := wecomnotify.GetGlobalNotifier()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": mcpRenewalResponse{
			PeriodicReminderConfig: cfg,
			SidecarReady:           svc != nil && svc.HasSender(),
		},
	})
}

// UpdateMCPRenewalReminder PUT /api/v1/ext/observability/reminders/mcp-renewal
func (h *Handler) UpdateMCPRenewalReminder(c *gin.Context) {
	db := h.evalDB()
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "database not configured"})
		return
	}
	var req wecomnotify.UpdateMCPRenewalRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "请求参数格式错误"})
		return
	}
	cfg, err := wecomnotify.UpsertMCPRenewalReminder(c.Request.Context(), db, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	svc := wecomnotify.GetGlobalNotifier()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": mcpRenewalResponse{
			PeriodicReminderConfig: cfg,
			SidecarReady:           svc != nil && svc.HasSender(),
		},
	})
}

// ResetMCPRenewalReminder POST /api/v1/ext/observability/reminders/mcp-renewal/reset
func (h *Handler) ResetMCPRenewalReminder(c *gin.Context) {
	db := h.evalDB()
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "database not configured"})
		return
	}
	cfg, err := wecomnotify.ResetMCPRenewalReminder(c.Request.Context(), db)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	svc := wecomnotify.GetGlobalNotifier()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": mcpRenewalResponse{
			PeriodicReminderConfig: cfg,
			SidecarReady:           svc != nil && svc.HasSender(),
		},
	})
}

// TestMCPRenewalReminder POST /api/v1/ext/observability/reminders/mcp-renewal/test
func (h *Handler) TestMCPRenewalReminder(c *gin.Context) {
	db := h.evalDB()
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "database not configured"})
		return
	}
	cfg, err := wecomnotify.GetOrInitMCPRenewalReminder(c.Request.Context(), db)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	channels, err := wecomnotify.SendMCPRenewalReminder(c.Request.Context(), wecomnotify.GetGlobalNotifier(), cfg, true)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"delivered_channels": channels,
		},
	})
}
