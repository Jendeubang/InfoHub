package wecom

import (
	"github.com/gin-gonic/gin"
)

// rbacGuards 定义在 router 包；这里用本地小接口接收它暴露的两个
// guard 方法，避免循环导入。
type guards interface {
	Admin() gin.HandlerFunc
	Viewer() gin.HandlerFunc
	SystemAdmin() gin.HandlerFunc
}

// RegisterRoutes 把通讯录同步接口挂载到 /api/ext/wecom。
// 由 internal/router/router.go 在注册点调用（ADR-006）。
// pageGuards 仅挂在已认证的 /ext/wecom 路由组上，绝不拦截登录前的 /ext/wecom/oauth/*。
func RegisterRoutes(
	r *gin.RouterGroup, h *Handler, vh *VisibilityHandler, oh *OAuthHandler,
	dh *DepartmentsHandler, gh *GrantHandler, wh *WhitelistHandler, g guards,
	pageGuards ...gin.HandlerFunc,
) {
	if h == nil && vh == nil && oh == nil && dh == nil && gh == nil && wh == nil {
		return
	}
	// OAuth 端点必须公开：浏览器此时尚未登录。
	// 它们通过一次性签名 state 自保护（防 CSRF/重放）。
	if oh != nil {
		oauth := r.Group("/ext/wecom/oauth")
		{
			oauth.GET("/config", oh.Config)
			oauth.GET("/start", oh.Start)
			oauth.GET("/callback", oh.Callback)
		}
	}

	ext := r.Group("/ext/wecom", pageGuards...)
	{
		// 供授权 UI 读取的只读数据（Viewer+）。
		if dh != nil {
			ext.GET("/departments", g.Viewer(), dh.List)
			ext.GET("/users", g.Viewer(), dh.Users)
			ext.GET("/kb-list", g.Viewer(), dh.KnowledgeBases)
		}
		// 全局通讯录同步收归平台系统管理员。
		if h != nil {
			ext.POST("/contacts/sync", g.SystemAdmin(), h.TriggerSync)
		}
		// 知识库可见性/部门授权/白名单按租户 Admin 管控（handler 内强校验 KB 租户归属）。
		admin := ext.Group("", g.Admin())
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
		// 权限透视镜（管理员只读模拟：支持 Web/私聊、WorkBuddy 员工 MCP、企微群聊防串密三视角）与账号企微手动绑定。
		if dh != nil {
			admin.GET("/permission-preview/subjects", dh.PreviewSubjects)
			admin.POST("/permission-preview", dh.PermissionPreview)
			admin.GET("/account-bindings", dh.ListAccountBindings)
			admin.PUT("/account-bindings", dh.SaveAccountBinding)
		}
	}
}
