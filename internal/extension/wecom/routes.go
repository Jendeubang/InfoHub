package wecom

import (
	"github.com/gin-gonic/gin"
)

// rbacGuards is defined in package router; we accept the two guard funcs it
// exposes through a small local interface to avoid an import cycle.
type guards interface {
	Admin() gin.HandlerFunc
	Viewer() gin.HandlerFunc
}

// RegisterRoutes mounts the contacts-sync endpoint under /api/ext/wecom.
// Called from internal/router/router.go at the registration point (ADR-006).
func RegisterRoutes(
	r *gin.RouterGroup, h *Handler, vh *VisibilityHandler, oh *OAuthHandler,
	dh *DepartmentsHandler, gh *GrantHandler, wh *WhitelistHandler, g guards,
) {
	if h == nil && vh == nil && oh == nil && dh == nil && gh == nil {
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

	ext := r.Group("/ext/wecom")
	{
		// Read-only data for the authorization UI (Viewer+).
		if dh != nil {
			ext.GET("/departments", g.Viewer(), dh.List)
			ext.GET("/kb-list", g.Viewer(), dh.KnowledgeBases)
		}
		// Mutating endpoints stay Admin.
		admin := ext.Group("", g.Admin())
		if h != nil {
			admin.POST("/contacts/sync", h.TriggerSync)
		}
		if vh != nil {
			admin.GET("/visibility/:kb_id", vh.GetVisibility)
			admin.PUT("/visibility/:kb_id", vh.SetVisibility)
		}
		if gh != nil {
			admin.GET("/grants", gh.ListGrants)
			admin.PUT("/grants", gh.SetGrants)
		}
		if wh != nil {
			admin.GET("/whitelist", wh.List)
			admin.PUT("/whitelist", wh.Set)
		}
	}
}
