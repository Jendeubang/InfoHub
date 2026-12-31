package experience

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes 挂载决策经验循环库管理路由到 /api/v1/ext/experiences。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards, pageGuards ...gin.HandlerFunc) {
	if h == nil {
		return
	}
	viewerChain := append([]gin.HandlerFunc{g.Viewer()}, pageGuards...)
	adminChain := append([]gin.HandlerFunc{g.Admin()}, pageGuards...)

	grp := r.Group("/ext/experiences")
	{
		grp.GET("", append(append([]gin.HandlerFunc(nil), viewerChain...), h.List)...)
		grp.POST("", append(append([]gin.HandlerFunc(nil), adminChain...), h.Record)...)
		grp.PATCH("/:id/status", append(append([]gin.HandlerFunc(nil), adminChain...), h.UpdateStatus)...)
		grp.POST("/recall", append(append([]gin.HandlerFunc(nil), viewerChain...), h.Recall)...)
	}
}
