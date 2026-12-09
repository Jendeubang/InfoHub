package chatcapture

import "github.com/gin-gonic/gin"

type guards interface {
	Contributor() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes mounts the operator-controlled capture/review endpoints.
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/chat-capture", g.Contributor())
	{
		grp.POST("/import", h.Import)
		grp.GET("/candidates", h.List)
		grp.POST("/review", g.Admin(), h.Review)
	}
}
