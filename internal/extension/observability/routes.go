package observability

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes 挂载 /api/v1/ext/observability。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/ext/observability", g.Viewer())
	grp.GET("/traces", h.Traces)
	grp.GET("/summary", h.Summary)
}
