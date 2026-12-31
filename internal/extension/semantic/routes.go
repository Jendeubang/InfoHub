package semantic

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes 挂载业务语义与口径中心管理路由到 /api/v1/ext/semantic。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards, pageGuards ...gin.HandlerFunc) {
	if h == nil {
		return
	}
	viewerChain := append([]gin.HandlerFunc{g.Viewer()}, pageGuards...)
	adminChain := append([]gin.HandlerFunc{g.Admin()}, pageGuards...)

	grp := r.Group("/ext/semantic")
	{
		grp.GET("/metrics", append(append([]gin.HandlerFunc(nil), viewerChain...), h.ListMetrics)...)
		grp.POST("/metrics", append(append([]gin.HandlerFunc(nil), adminChain...), h.UpsertMetric)...)
		grp.DELETE("/metrics/:id", append(append([]gin.HandlerFunc(nil), adminChain...), h.DeleteMetric)...)

		grp.GET("/templates", append(append([]gin.HandlerFunc(nil), viewerChain...), h.ListTemplates)...)
		grp.POST("/templates", append(append([]gin.HandlerFunc(nil), adminChain...), h.UpsertTemplate)...)
		grp.DELETE("/templates/:id", append(append([]gin.HandlerFunc(nil), adminChain...), h.DeleteTemplate)...)

		grp.GET("/hot-questions", append(append([]gin.HandlerFunc(nil), viewerChain...), h.ListHotQuestions)...)
		grp.POST("/hot-questions", append(append([]gin.HandlerFunc(nil), adminChain...), h.UpsertHotQuestion)...)
		grp.DELETE("/hot-questions/:id", append(append([]gin.HandlerFunc(nil), adminChain...), h.DeleteHotQuestion)...)

		grp.POST("/context", append(append([]gin.HandlerFunc(nil), viewerChain...), h.BuildContext)...)
	}
}
