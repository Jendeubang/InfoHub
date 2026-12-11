package observability

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes 挂载 /api/v1/ext/observability（仅管理员可访问，避免普通成员越权查看链路与成本明细）。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/ext/observability", g.Admin())
	grp.GET("/traces", h.Traces)
	grp.GET("/traces/:id", h.TraceDetail)
	grp.GET("/summary", h.Summary)
}
