package experience

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

// Handler 提供决策经验循环库的管理端 REST 接口。
type Handler struct {
	store *Store
}

// NewHandler 创建决策经验 Handler。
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

func (h *Handler) List(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	items, stats, err := h.store.List(c.Request.Context(), tid, ListFilter{
		SchedulingMode: c.Query("scheduling_mode"),
		ScenarioType:   c.Query("scenario_type"),
		Outcome:        c.Query("outcome"),
		Status:         c.Query("status"),
		Keyword:        c.Query("keyword"),
		Limit:          limit,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"stats": stats,
			"items": items,
		},
	})
}

func (h *Handler) Record(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var body DecisionExperience
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid request body"})
		return
	}
	saved, err := h.store.Record(c.Request.Context(), tid, actorID(c), body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": saved})
}

func (h *Handler) UpdateStatus(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid request body"})
		return
	}
	if err := h.store.UpdateStatus(c.Request.Context(), tid, c.Param("id"), body.Status); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *Handler) Recall(c *gin.Context) {
	tid, ok := resolveTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var req RecallRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid request body"})
		return
	}
	resp, err := h.store.Recall(c.Request.Context(), tid, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}
