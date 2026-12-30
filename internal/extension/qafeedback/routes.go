package qafeedback

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes 挂载问答反馈闭环路由到 /api/v1/ext/qa-feedback。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards, adminPageGuards ...gin.HandlerFunc) {
	if h == nil {
		return
	}
	adminChain := append([]gin.HandlerFunc{g.Admin()}, adminPageGuards...)
	fb := r.Group("/ext/qa-feedback")
	{
		fb.POST("", g.Viewer(), h.Submit)
		fb.GET("/mine", g.Viewer(), h.Mine)
		fb.GET("/gaps", append(append([]gin.HandlerFunc(nil), adminChain...), h.ListGaps)...)
		fb.POST("/:id/resolve-faq", append(append([]gin.HandlerFunc(nil), adminChain...), h.ResolveFAQ)...)
		fb.PATCH("/:id/status", append(append([]gin.HandlerFunc(nil), adminChain...), h.UpdateStatus)...)
	}
}
