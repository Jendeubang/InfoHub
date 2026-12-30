package observability

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
	SystemAdmin() gin.HandlerFunc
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
	grp.POST("/eval/suites/:id/cases", h.AppendEvalCase)
	grp.POST("/eval/suites/:id/run", h.RunEvalSuite)
	grp.GET("/eval/runs", h.ListEvalRuns)
	grp.GET("/eval/runs/:id", h.GetEvalRun)
	// 企业同义词与术语词典（全渠道 BM25 扩展）
	grp.GET("/glossary/terms", h.ListGlossaryTerms)
	grp.PUT("/glossary/terms", h.UpsertGlossaryTerm)
	grp.DELETE("/glossary/terms/:id", h.DeleteGlossaryTerm)
	// 第 3.5 步：RAG 质量定时回归策略与退化告警
	grp.GET("/eval/schedules", h.ListEvalSchedules)
	grp.PUT("/eval/schedules", h.UpsertEvalSchedule)
	grp.POST("/eval/schedules/:id/trigger", h.TriggerEvalSchedule)
	// 第 4 步：老板 ROI 经营看板与部门预算预警
	grp.GET("/roi-overview", h.ROIOverview)
	grp.PUT("/dept-budgets", h.UpsertDeptBudget)
	// 第 5 步：业务运维与数据库健康进阶巡检（慢查询/表容量/连接池/P50-P99/TLS/备份）
	grp.GET("/ops-health", h.OpsHealth)
	// 企业微信机器人「消息」MCP 6 天续期提醒（全局配置写操作收归系统管理员，GET 仅返回脱敏 Webhook）
	grp.GET("/reminders/mcp-renewal", h.GetMCPRenewalReminder)
	grp.PUT("/reminders/mcp-renewal", g.SystemAdmin(), h.UpdateMCPRenewalReminder)
	grp.POST("/reminders/mcp-renewal/reset", g.SystemAdmin(), h.ResetMCPRenewalReminder)
	grp.POST("/reminders/mcp-renewal/test", g.SystemAdmin(), h.TestMCPRenewalReminder)
}
