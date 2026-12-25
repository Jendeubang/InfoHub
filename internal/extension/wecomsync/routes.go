package wecomsync

import "github.com/gin-gonic/gin"

type guards interface {
	Admin() gin.HandlerFunc
}

// RegisterRoutes 挂载 /api/v1/ext/wecom-workspace（管理端需租户管理员/系统管理员权限；Webhook 走腾讯会议官方签名校验）。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards, extraAdminMiddlewares ...gin.HandlerFunc) {
	if h == nil {
		return
	}
	// 公开 Webhook 端点（无需 JWT，内部通过腾讯会议 SHA1 签名 + EncodingAESKey 鉴权）。
	r.GET("/ext/wecom-workspace/wemeet/webhook", h.WemeetWebhookVerify)
	r.POST("/ext/wecom-workspace/wemeet/webhook", h.WemeetWebhookEvent)

	middlewares := make([]gin.HandlerFunc, 0, 1+len(extraAdminMiddlewares))
	middlewares = append(middlewares, g.Admin())
	middlewares = append(middlewares, extraAdminMiddlewares...)
	grp := r.Group("/ext/wecom-workspace", middlewares...)
	{
		grp.GET("/configs", h.ListConfigs)
		grp.PUT("/configs", h.UpsertConfig)
		grp.POST("/configs", h.UpsertConfig)
		grp.DELETE("/configs/:id", h.DeleteConfig)
		grp.POST("/configs/:id/sync", h.TriggerSync)
		grp.GET("/items", h.ListItems)
		// 腾讯会议商业版 / 企业版凭证配置与连通性检测
		grp.GET("/wemeet/credential", h.GetWemeetCredential)
		grp.PUT("/wemeet/credential", h.UpsertWemeetCredential)
		grp.POST("/wemeet/test", h.TestWemeetCredential)
	}
}
