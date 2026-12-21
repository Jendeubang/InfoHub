package observability

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes 挂载 /api/v1/ext/observability（仅管理员可访问，避免普通成员越权查看链路与成本明细）。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/ext/observability", g.Admin())
	grp.GET("/traces", h.Traces)
	grp.GET("/traces/:id", h.TraceDetail)
	grp.GET("/summary", h.Summary)
	// 第 3 步：准确率评测与回归验收中心
	grp.GET("/eval/suites", h.ListEvalSuites)
	grp.POST("/eval/suites", h.SaveEvalSuite)
	grp.POST("/eval/suites/auto-generate", h.AutoGenerateEvalSuite)
	grp.DELETE("/eval/suites/:id", h.DeleteEvalSuite)
	grp.POST("/eval/suites/:id/run", h.RunEvalSuite)
	grp.GET("/eval/runs", h.ListEvalRuns)
	grp.GET("/eval/runs/:id", h.GetEvalRun)
	// 第 4 步：老板 ROI 经营看板与部门预算预警
	grp.GET("/roi-overview", h.ROIOverview)
	grp.PUT("/dept-budgets", h.UpsertDeptBudget)
}
