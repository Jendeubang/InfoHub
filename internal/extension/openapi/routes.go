package openapi

import "github.com/gin-gonic/gin"

// RegisterRoutes 在根引擎上挂载独立版本化的数据中台开放网关 /api/open/v1/*。
// 其中 /spec 公开可读；其余端点复用全局 Auth（支持 X-API-Key 与 JWT）+ 令牌桶限流。
func RegisterRoutes(r *gin.Engine, h *Handler) {
	if r == nil || h == nil {
		return
	}
	open := r.Group("/api/open/v1")
	open.GET("/spec", h.Spec)

	secured := open.Group("", h.RateLimitMiddleware())
	{
		secured.GET("/knowledge-bases", h.ListKnowledgeBases)
		secured.POST("/documents", h.UpsertDocument)
		secured.POST("/documents/batch", h.BatchUpsertDocuments)
		secured.GET("/documents/by-external/:external_id/status", h.GetDocumentStatusByExternalID)
		secured.DELETE("/documents/by-external/:external_id", h.DeleteDocumentByExternalID)
		secured.POST("/retrieve", h.Retrieve)
		secured.POST("/ask", h.Ask)
		secured.POST("/semantic/context", h.SemanticContext)
		secured.POST("/experiences", h.RecordExperience)
		secured.POST("/experiences/recall", h.RecallExperiences)
	}
}
