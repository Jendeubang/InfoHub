package wecomnotify

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

type opsGuards interface {
	SystemAdmin() gin.HandlerFunc
}

// OpsHandler 提供运维主动巡检、瞬态失败重跑及备份脚本告警回调 HTTP 接口。
type OpsHandler struct {
	svc        *Service
	reparseFn  ReparseDocFunc
	opsToken   string
}

func NewOpsHandler(svc *Service, reparseFn ReparseDocFunc, opsToken string) *OpsHandler {
	tok := strings.TrimSpace(opsToken)
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("WEKNORA_WECOM_SIDECAR_TOKEN"))
	}
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN"))
	}
	return &OpsHandler{
		svc:       svc,
		reparseFn: reparseFn,
		opsToken:  tok,
	}
}

// RegisterOpsRoutes 挂载运维巡检与告警回调路由到 /api/v1/ext/ops。
func RegisterOpsRoutes(r *gin.RouterGroup, h *OpsHandler, g opsGuards, pageGuards ...gin.HandlerFunc) {
	if h == nil {
		return
	}
	ops := r.Group("/ext/ops")
	{
		adminChain := append([]gin.HandlerFunc{g.SystemAdmin()}, pageGuards...)
		ops.POST("/check-now", append(append([]gin.HandlerFunc(nil), adminChain...), h.CheckNow)...)
		ops.POST("/reparse-failed", append(append([]gin.HandlerFunc(nil), adminChain...), h.ReparseFailed)...)
		// 支持备份脚本携带 X-Ops-Token 回调，或由系统管理员通过控制台触发。
		ops.POST("/notify-alert", h.NotifyAlert)
	}
}

// CheckNow 立即执行一次文档临期分级预警 + 运维健康巡检。
func (h *OpsHandler) CheckNow(c *gin.Context) {
	if h.svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "wecom notify service is disabled"})
		return
	}
	ctx := c.Request.Context()
	expiring := h.svc.CheckExpiringOnce(ctx)
	report := h.svc.CheckOpsHealthOnce(ctx)
	report.ExpiringDocsAlerted = expiring
	c.JSON(http.StatusOK, gin.H{"success": true, "data": report})
}

// ReparseFailed 立即对瞬态解析失败的文档触发重新解析。
func (h *OpsHandler) ReparseFailed(c *gin.Context) {
	if h.svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "wecom notify service is disabled"})
		return
	}
	healed := h.svc.HealTransientFailedDocsOnce(c.Request.Context(), h.reparseFn)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"reparse_triggered": healed}})
}

// NotifyAlert 接收定时备份或宿主机巡检脚本发来的告警卡片并通过企微推送给管理员。
func (h *OpsHandler) NotifyAlert(c *gin.Context) {
	if !h.authorizeOpsWebhook(c) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "unauthorized ops alert request"})
		return
	}
	if h.svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "wecom notify service is disabled"})
		return
	}
	var ev OpsAlertEvent
	if err := c.ShouldBindJSON(&ev); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	if strings.TrimSpace(ev.Title) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "title is required"})
		return
	}
	h.svc.NotifyOpsAlert(c.Request.Context(), ev)
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *OpsHandler) authorizeOpsWebhook(c *gin.Context) bool {
	if types.IsSystemAdminFromContext(c.Request.Context()) {
		return true
	}
	if h.opsToken != "" {
		got := strings.TrimSpace(c.GetHeader("X-Ops-Token"))
		if got == "" {
			auth := strings.TrimSpace(c.GetHeader("Authorization"))
			if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
				got = strings.TrimSpace(auth[7:])
			}
		}
		if got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(h.opsToken)) == 1 {
			return true
		}
	}
	return false
}
