package semantic

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

// Handler 提供业务语义、指标口径、回答模板与高频问题的管理端 REST 接口。
type Handler struct {
	store *Store
}

// NewHandler 创建语义中心 Handler。
func NewHandler(store *Store) *Handler {
	return &Handler{store: store}
}

func resolveTenant(c *gin.Context) (uint64, bool) {
	tid, ok := types.TenantIDFromContext(c.Request.Context())
	return tid, ok && tid > 0
}

func actorID(c *gin.Context) string {
	if uid, ok := types.UserIDFromContext(c.Request.Context()); ok && uid != "" {
		return uid
	}
	return "admin"
}

func (h *Handler) ListMetrics(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	items, err := h.store.ListMetrics(c.Request.Context(), tid, c.Query("domain"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

func (h *Handler) UpsertMetric(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var body MetricDef
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid request body"})
		return
	}
	saved, err := h.store.UpsertMetric(c.Request.Context(), tid, actorID(c), body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": saved})
}

func (h *Handler) DeleteMetric(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	if err := h.store.DeleteMetric(c.Request.Context(), tid, c.Param("id")); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *Handler) ListTemplates(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	items, err := h.store.ListTemplates(c.Request.Context(), tid, c.Query("domain"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

func (h *Handler) UpsertTemplate(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var body AnswerTemplate
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid request body"})
		return
	}
	saved, err := h.store.UpsertTemplate(c.Request.Context(), tid, actorID(c), body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": saved})
}

func (h *Handler) DeleteTemplate(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	if err := h.store.DeleteTemplate(c.Request.Context(), tid, c.Param("id")); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *Handler) ListHotQuestions(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	items, err := h.store.ListHotQuestions(c.Request.Context(), tid, c.Query("domain"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

func (h *Handler) UpsertHotQuestion(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var body HotQuestion
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid request body"})
		return
	}
	saved, err := h.store.UpsertHotQuestion(c.Request.Context(), tid, actorID(c), body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": saved})
}

func (h *Handler) DeleteHotQuestion(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	if err := h.store.DeleteHotQuestion(c.Request.Context(), tid, c.Param("id")); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *Handler) BuildContext(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var req RewriteContextRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid request body"})
		return
	}
	resp, err := h.store.BuildRewriteContext(c.Request.Context(), tid, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}
