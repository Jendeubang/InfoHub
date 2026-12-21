package modelrouter

import "github.com/gin-gonic/gin"

type guards interface {
	Admin() gin.HandlerFunc
	SystemAdmin() gin.HandlerFunc
	AuditReader() gin.HandlerFunc
}

// RegisterRoutes 将混合部署配置与敏感级别管理接口挂载到 /api/v1/system/admin/hybrid。
func RegisterRoutes(v1 *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := v1.Group("/system/admin/hybrid")
	{
		grp.GET("/config", g.AuditReader(), h.GetConfig)
		grp.PUT("/config", g.SystemAdmin(), h.UpdateConfig)
		grp.GET("/egress-audit", g.AuditReader(), h.EgressAudit)
		grp.GET("/levels", g.AuditReader(), h.ListLevels)
		grp.PUT("/levels/dept/:dept_id", g.SystemAdmin(), h.SetDeptLevel)
		grp.PUT("/levels/kb/:kb_id", g.SystemAdmin(), h.SetKBLevel)
		grp.PUT("/levels/doc/:knowledge_id", g.Admin(), h.SetDocLevel)
	}
}
