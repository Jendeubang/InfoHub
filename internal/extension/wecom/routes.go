package wecom

import (
	"github.com/gin-gonic/gin"
)

// rbacGuards 定义在 router 包；这里用本地小接口接收它暴露的两个
// guard 方法，避免循环导入。
type guards interface {
	Admin() gin.HandlerFunc
	Viewer() gin.HandlerFunc
}

// RegisterRoutes 把通讯录同步接口挂载到 /api/ext/wecom。
// 由 internal/router/router.go 在注册点调用（ADR-006）。
func RegisterRoutes(
	r *gin.RouterGroup, h *Handler, vh *VisibilityHandler, oh *OAuthHandler,
	dh *DepartmentsHandler, gh *GrantHandler, wh *WhitelistHandler, g guards,
) {
	if h == nil && vh == nil && oh == nil && dh == nil && gh == nil {
		return
	}
	// OAuth 端点必须公开：浏览器此时尚未登录。
	// 它们通过一次性签名 state 自保护（防 CSRF/重放）。
	if oh != nil {
		oauth := r.Group("/ext/wecom/oauth")
		{
			oauth.GET("/start", oh.Start)
			oauth.GET("/callback", oh.Callback)
		}
	}

	ext := r.Group("/ext/wecom")
	{
		// 供授权 UI 读取的只读数据（Viewer+）。
		if dh != nil {
			ext.GET("/departments", g.Viewer(), dh.List)
			ext.GET("/users", g.Viewer(), dh.Users)
			ext.GET("/kb-list", g.Viewer(), dh.KnowledgeBases)
		}
		// 会修改数据的接口保持 Admin 权限。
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
