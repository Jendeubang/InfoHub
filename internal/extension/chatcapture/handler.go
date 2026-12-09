package chatcapture

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

type Handler struct {
	service *Service
	store   *Store
}

func NewHandler(service *Service, store *Store) *Handler {
	return &Handler{service: service, store: store}
}

func (h *Handler) Import(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tenantID == 0 {
		writeError(c, http.StatusUnauthorized, "tenant required")
		return
	}
	var req ImportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	n, err := h.service.Import(c.Request.Context(), tenantID, req)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": gin.H{
		"accepted": n, "status": "pending",
	}})
}

func (h *Handler) List(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tenantID == 0 {
		writeError(c, http.StatusUnauthorized, "tenant required")
		return
	}
	status := CandidateStatus(strings.TrimSpace(c.Query("status")))
	items, err := h.store.List(c.Request.Context(), tenantID, status, c.Query("group_id"), 0)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"candidates": items}})
}

func (h *Handler) Review(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeError(c, http.StatusUnauthorized, "tenant required")
		return
	}
	// 安全红线：审核人 100% 由服务端登录上下文解析，忽略客户端伪造传入。
	reviewer, _ := types.UserIDFromContext(ctx)
	if reviewer == "" {
		writeError(c, http.StatusUnauthorized, "authenticated reviewer required")
		return
	}
	var req ReviewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	req.Reviewer = reviewer
	title, err := h.service.Review(ctx, tenantID, req)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"decision": req.Decision, "document_title": title, "reviewer": reviewer,
	}})
}

// ListGroups 返回当前租户已配置的群沉淀策略列表。
func (h *Handler) ListGroups(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tenantID == 0 {
		writeError(c, http.StatusUnauthorized, "tenant required")
		return
	}
	rows, err := h.store.ListGroupConfigs(c.Request.Context(), tenantID, false)
	if err != nil {
		writeError(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"groups": rows}})
}

// UpsertGroup 创建或更新某个群的沉淀策略（目标知识库、敏感级别、总结/逐条/双模式、发布模式）。
func (h *Handler) UpsertGroup(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeError(c, http.StatusUnauthorized, "tenant required")
		return
	}
	var body UpsertGroupConfigRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		writeError(c, http.StatusBadRequest, "invalid group config: "+err.Error())
		return
	}
	mode := strings.TrimSpace(body.CaptureMode)
	if mode == "" {
		mode = CaptureModeSummary
	}
	if mode != CaptureModeSummary && mode != CaptureModePerMessage && mode != CaptureModeBoth {
		writeError(c, http.StatusBadRequest, "capture_mode must be summary, per_message, or both")
		return
	}
	pub := strings.TrimSpace(body.PublishMode)
	if pub == "" {
		pub = PublishModeManual
	}
	if pub != PublishModeManual && pub != PublishModeAuto {
		writeError(c, http.StatusBadRequest, "publish_mode must be manual_review or auto_publish")
		return
	}
	lv := types.SensitivitySensitive
	if strings.TrimSpace(body.SensitivityLevel) != "" {
		parsed, valid := types.ParseSensitivityLevel(body.SensitivityLevel)
		if !valid {
			writeError(c, http.StatusBadRequest, "sensitivity_level must be PUBLIC/INTERNAL/SENSITIVE/RESTRICTED")
			return
		}
		lv = parsed
	}
	win := body.SummaryWindowMinutes
	if win <= 0 {
		win = 120
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	actor, _ := types.UserIDFromContext(ctx)
	cfg := &GroupConfig{
		ChatID:               strings.TrimSpace(body.ChatID),
		TenantID:             tenantID,
		GroupName:            strings.TrimSpace(body.GroupName),
		TargetKBID:           strings.TrimSpace(body.TargetKBID),
		SensitivityLevel:     lv,
		CaptureMode:          mode,
		PublishMode:          pub,
		SummaryWindowMinutes: win,
		Enabled:              enabled,
		UpdatedBy:            actor,
	}
	if err := h.store.UpsertGroupConfig(ctx, cfg); err != nil {
		writeError(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": cfg})
}

func (h *Handler) DeleteGroup(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tenantID == 0 {
		writeError(c, http.StatusUnauthorized, "tenant required")
		return
	}
	chatID := strings.TrimSpace(c.Param("chat_id"))
	if chatID == "" {
		writeError(c, http.StatusBadRequest, "chat_id is required")
		return
	}
	if err := h.store.DeleteGroupConfig(c.Request.Context(), tenantID, chatID); err != nil {
		writeError(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// SummarizeGroup 立即基于指定群最近时间窗的文字与语音转写记录生成一篇结构化知识总结候选。
func (h *Handler) SummarizeGroup(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeError(c, http.StatusUnauthorized, "tenant required")
		return
	}
	chatID := strings.TrimSpace(c.Param("chat_id"))
	gcfg, err := h.store.GetGroupConfig(ctx, tenantID, chatID)
	if err != nil {
		writeError(c, http.StatusInternalServerError, err.Error())
		return
	}
	if gcfg == nil {
		writeError(c, http.StatusNotFound, "group config not found")
		return
	}
	hours := maxInt(1, (gcfg.SummaryWindowMinutes+59)/60)
	cand, err := h.service.SummarizeWindow(
		ctx, tenantID, gcfg.ChatID, gcfg.GroupName, gcfg.TargetKBID,
		gcfg.SensitivityLevel, hours, gcfg.PublishMode == PublishModeAuto,
	)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": cand})
}

func writeError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"success": false, "error": gin.H{"message": message}})
}

func writeDomainError(c *gin.Context, err error) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, ErrGroupNotAllowed), errors.Is(err, ErrControlled), errors.Is(err, ErrASRPending):
		status = http.StatusForbidden
	case errors.Is(err, ErrCandidateNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ErrAlreadyApproved):
		status = http.StatusConflict
	}
	writeError(c, status, err.Error())
}
