package openapi

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/extension/experience"
	"github.com/Tencent/WeKnora/internal/extension/semantic"
	"github.com/Tencent/WeKnora/internal/types"
)

// SemanticContext POST /api/open/v1/semantic/context
// 为驾驶舱问数、SCM 排产与外部 Agent 提供确定性的 Query 改写、指标口径与回答模板约束。
func (h *Handler) SemanticContext(c *gin.Context) {
	if h.semanticStore == nil {
		writeOpenError(c, http.StatusServiceUnavailable, "SEMANTIC_UNAVAILABLE", "semantic store is not configured")
		return
	}
	ctx, tenantID, _, _, ok := h.authContext(c, types.APIKeyCapabilityRetrieve)
	if !ok {
		return
	}
	var req semantic.RewriteContextRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "invalid json body")
		return
	}
	resp, err := h.semanticStore.BuildRewriteContext(ctx, tenantID, req)
	if err != nil {
		writeOpenError(c, http.StatusBadRequest, "SEMANTIC_ERROR", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}

// RecordExperience POST /api/open/v1/experiences
// 将人工确认后的有限排产 / 按订单需求排产 / 经营决策正反经验幂等写入知识中台。
func (h *Handler) RecordExperience(c *gin.Context) {
	if h.experienceStore == nil {
		writeOpenError(c, http.StatusServiceUnavailable, "EXPERIENCE_UNAVAILABLE", "experience store is not configured")
		return
	}
	ctx, tenantID, _, actingUser, ok := h.authContext(c, types.APIKeyCapabilityIngest)
	if !ok {
		return
	}
	var req experience.DecisionExperience
	if err := c.ShouldBindJSON(&req); err != nil {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "invalid json body")
		return
	}
	if req.SourceSystem == "" {
		req.SourceSystem = channelOpenAPI
	}
	actor := actingUser
	if actor == "" {
		if uid, hasUID := types.UserIDFromContext(ctx); hasUID {
			actor = uid
		}
	}
	saved, err := h.experienceStore.Record(ctx, tenantID, actor, req)
	if err != nil {
		writeOpenError(c, http.StatusBadRequest, "EXPERIENCE_ERROR", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": saved})
}

// RecallExperiences POST /api/open/v1/experiences/recall
// 按排产模式（finite_capacity / order_driven / cockpit）双轨召回 Top-3 成功方案 + Top-2 踩坑反例。
func (h *Handler) RecallExperiences(c *gin.Context) {
	if h.experienceStore == nil {
		writeOpenError(c, http.StatusServiceUnavailable, "EXPERIENCE_UNAVAILABLE", "experience store is not configured")
		return
	}
	ctx, tenantID, _, _, ok := h.authContext(c, types.APIKeyCapabilityRetrieve)
	if !ok {
		return
	}
	var req experience.RecallRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "invalid json body")
		return
	}
	resp, err := h.experienceStore.Recall(ctx, tenantID, req)
	if err != nil {
		writeOpenError(c, http.StatusBadRequest, "EXPERIENCE_ERROR", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}
