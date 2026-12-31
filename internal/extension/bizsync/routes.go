package bizsync

import "github.com/gin-gonic/gin"

type guards interface {
	Admin() gin.HandlerFunc
}

// RegisterRoutes 在 /api/v1/ext/biz-sync 下挂载通用业务数据源连接器与接入看板路由。
// 所有路由受页面访问权限守卫保护，写入、连接测试、手动同步与重放额外要求管理员权限。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards, pageMiddlewares ...gin.HandlerFunc) {
	if h == nil {
		return
	}
	readGroup := r.Group("/ext/biz-sync", pageMiddlewares...)
	{
		readGroup.GET("/overview", h.Overview)
		readGroup.GET("/connectors", h.ListConnectors)
		readGroup.GET("/runs", h.ListRuns)
		readGroup.GET("/ingest-logs", h.ListIngestLogs)
	}

	writeMws := make([]gin.HandlerFunc, 0, len(pageMiddlewares)+1)
	writeMws = append(writeMws, pageMiddlewares...)
	writeMws = append(writeMws, g.Admin())
	writeGroup := r.Group("/ext/biz-sync", writeMws...)
	{
		writeGroup.POST("/connectors", h.CreateConnector)
		writeGroup.PUT("/connectors/:id", h.UpdateConnector)
		writeGroup.DELETE("/connectors/:id", h.DeleteConnector)
		writeGroup.POST("/connectors/test", h.TestConnector)
		writeGroup.POST("/connectors/:id/run", h.RunConnector)
		writeGroup.POST("/ingest-logs/:id/replay", h.ReplayIngestLog)
	}
}
