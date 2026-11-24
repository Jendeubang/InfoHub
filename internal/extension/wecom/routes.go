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
func RegisterRoutes(
	r *gin.RouterGroup, h *Handler, vh *VisibilityHandler, oh *OAuthHandler, g guards,
) {
	if h == nil && vh == nil && oh == nil {
		return
	}
	// OAuth endpoints must be public: the browser isn't logged in yet.
	// They are self-protected by a signed one-time state (CSRF/replay).
	if oh != nil {
		oauth := r.Group("/ext/wecom/oauth")
		{
			oauth.GET("/start", oh.Start)
			oauth.GET("/callback", oh.Callback)
		}
	}

	ext := r.Group("/ext/wecom", g.Admin())
	{
		if h != nil {
			ext.POST("/contacts/sync", h.TriggerSync)
		}
		if vh != nil {
			ext.GET("/visibility/:kb_id", vh.GetVisibility)
			ext.PUT("/visibility/:kb_id", vh.SetVisibility)
		}
	}
}
