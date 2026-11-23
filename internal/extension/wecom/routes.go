package wecom

import (
	"github.com/gin-gonic/gin"
)

// rbacGuards is defined in package router; we accept the two guard funcs it
// exposes through a small local interface to avoid an import cycle.
type guards interface {
	Admin() gin.HandlerFunc
}

// RegisterRoutes mounts the contacts-sync endpoint under /api/ext/wecom.
// Called from internal/router/router.go at the registration point (ADR-006).
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	ext := r.Group("/ext/wecom", g.Admin())
	{
		ext.POST("/contacts/sync", h.TriggerSync)
	}
}
