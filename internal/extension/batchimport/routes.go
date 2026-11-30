package batchimport

import "github.com/gin-gonic/gin"

// guards 由 router 包的 rbacGuards 满足；本地小接口避免循环导入。
type guards interface {
	Contributor() gin.HandlerFunc
}

// RegisterRoutes 把批量导入接口挂载到 /api/v1/ext/batch-import（ADR-006 注册点）。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	r.POST("/ext/batch-import", g.Contributor(), h.Create)
	grp := r.Group("/ext/batch-import", g.Contributor())
	{
		grp.GET("/:task_id", h.Get)
		grp.POST("/:task_id/retry", h.Retry)
	}
}
