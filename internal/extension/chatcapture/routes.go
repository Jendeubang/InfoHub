package chatcapture

import "github.com/gin-gonic/gin"

type guards interface {
	Contributor() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes mounts the group chat capture, policy config, summary and review endpoints.
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/chat-capture", g.Contributor())
	{
		grp.POST("/import", h.Import)
		grp.GET("/candidates", h.List)
		grp.POST("/review", g.Admin(), h.Review)
		grp.GET("/groups", h.ListGroups)
		grp.PUT("/groups", g.Admin(), h.UpsertGroup)
		grp.DELETE("/groups/:chat_id", g.Admin(), h.DeleteGroup)
		grp.POST("/groups/:chat_id/summarize", g.Admin(), h.SummarizeGroup)
		grp.GET("/archives", h.ListArchives)
		grp.POST("/groups/:chat_id/rollup", g.Admin(), h.RollupGroup)
		grp.POST("/backfill-gallery", g.Admin(), h.BackfillGallery)
		grp.POST("/backfill-ocr", g.Admin(), h.BackfillGalleryOCR)
	}
}

// RegisterImageSearchRoutes 挂载跨库「搜图里的文字」接口 /api/v1/ext/image-search/ocr。
func RegisterImageSearchRoutes(r *gin.RouterGroup, h *Handler, pageMiddlewares ...gin.HandlerFunc) {
	if h == nil {
		return
	}
	grp := r.Group("/ext/image-search", pageMiddlewares...)
	grp.GET("/ocr", h.SearchGalleryOCR)
}
