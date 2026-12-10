package wecomsync

import "github.com/gin-gonic/gin"

type guards interface {
	Admin() gin.HandlerFunc
}

// RegisterRoutes 挂载 /api/v1/ext/wecom-workspace（仅租户管理员/系统管理员可访问）。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/ext/wecom-workspace", g.Admin())
	{
		grp.GET("/configs", h.ListConfigs)
		grp.PUT("/configs", h.UpsertConfig)
		grp.POST("/configs", h.UpsertConfig)
		grp.DELETE("/configs/:id", h.DeleteConfig)
		grp.POST("/configs/:id/sync", h.TriggerSync)
		grp.GET("/items", h.ListItems)
	}
}
