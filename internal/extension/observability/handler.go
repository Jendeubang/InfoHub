package observability

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

// Handler 暴露可观测查询接口（按租户严格隔离；系统管理员可查看全局或指定租户）。
type Handler struct {
	store *Store
}

func NewHandler(store *Store) *Handler { return &Handler{store: store} }

func resolveScopeTenant(c *gin.Context) (uint64, bool) {
	ctx := c.Request.Context()
	if types.IsSystemAdminFromContext(ctx) {
		if raw := c.Query("tenant_id"); raw != "" {
			if tid, err := strconv.ParseUint(raw, 10, 64); err == nil && tid > 0 {
				return tid, true
			}
		}
		return 0, true // 系统管理员未指定 tenant_id 时查看全局
	}
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		return 0, false
	}
	return tenantID, true
}

// Traces 返回最近 traces（按租户过滤）。
func (h *Handler) Traces(c *gin.Context) {
	tenantID, ok := resolveScopeTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": h.store.SnapshotsForTenant(tenantID, limit)})
}

// TraceDetail 返回单条问答链路富详情（含真实用户提问、AI 回复、用户名及模型/知识库名称）。
func (h *Handler) TraceDetail(c *gin.Context) {
	tenantID, ok := resolveScopeTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	detail, found := h.store.GetTraceDetailForTenant(tenantID, c.Param("id"))
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "trace not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": detail})
}

// Summary 返回成本与调用量汇总（默认近 30 天，按租户过滤）。
func (h *Handler) Summary(c *gin.Context) {
	tenantID, ok := resolveScopeTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	days, _ := strconv.Atoi(c.Query("days"))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": h.store.SummaryForTenant(tenantID, days)})
}
