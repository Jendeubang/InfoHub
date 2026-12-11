package qafeedback

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes 挂载问答反馈闭环路由到 /api/v1/ext/qa-feedback。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	fb := r.Group("/ext/qa-feedback")
	{
		fb.POST("", g.Viewer(), h.Submit)
		fb.GET("/mine", g.Viewer(), h.Mine)
		fb.GET("/gaps", g.Admin(), h.ListGaps)
		fb.POST("/:id/resolve-faq", g.Admin(), h.ResolveFAQ)
		fb.PATCH("/:id/status", g.Admin(), h.UpdateStatus)
	}
}
