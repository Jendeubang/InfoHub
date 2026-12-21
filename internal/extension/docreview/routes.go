package docreview

import "github.com/gin-gonic/gin"

type guards interface {
	Admin() gin.HandlerFunc
	Contributor() gin.HandlerFunc
}

// RegisterRoutes 将文档生命周期接口挂载到 /api/ext/doc。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/ext/doc", g.Contributor())
	{
		grp.GET("/ledger", h.Ledger)
		grp.GET("/:knowledge_id", h.Get)
		grp.POST("/:knowledge_id/transition", h.Transition)
		grp.PUT("/:knowledge_id/owner", h.AssignOwner)
	}
}
