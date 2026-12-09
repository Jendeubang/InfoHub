package admission

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Contributor() gin.HandlerFunc
}

func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/ext/admission")
	{
		grp.GET("/rules", g.Viewer(), h.DescribeRule)
		grp.GET("/dlq", g.Viewer(), h.ListDLQ)
		grp.POST("/dlq/:id/resolve", g.Contributor(), h.ResolveDLQ)
	}
}
