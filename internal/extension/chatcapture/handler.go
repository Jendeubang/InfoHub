package chatcapture

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	autoSaveImages := false
	autoSaveFiles := false
	minImageBytes := DefaultMinImageBytes
	if existing, _ := h.store.GetGroupConfig(ctx, tenantID, strings.TrimSpace(body.ChatID)); existing != nil {
		autoSaveImages = existing.AutoSaveImages
		autoSaveFiles = existing.AutoSaveFiles
		if existing.MinImageBytes > 0 {
			minImageBytes = existing.MinImageBytes
		}
	}
	if body.AutoSaveImages != nil {
		autoSaveImages = *body.AutoSaveImages
	}
	if body.AutoSaveFiles != nil {
		autoSaveFiles = *body.AutoSaveFiles
	}
	if body.MinImageBytes != nil {
		if *body.MinImageBytes < 0 {
			minImageBytes = 0
		} else {
			minImageBytes = *body.MinImageBytes
		}
	}
	actor, _ := types.UserIDFromContext(ctx)
	targetKBID := strings.TrimSpace(body.TargetKBID)
	if targetKBID != "" && h.store != nil && h.store.db != nil && h.store.db.Migrator().HasTable("knowledge_bases") {
		var kbCnt int64
		kbQ := h.store.db.WithContext(ctx).Table("knowledge_bases").
			Where("id = ? AND tenant_id = ?", targetKBID, tenantID)
		if h.store.db.Migrator().HasColumn("knowledge_bases", "deleted_at") {
			kbQ = kbQ.Where("deleted_at IS NULL")
		}
		if err := kbQ.Count(&kbCnt).Error; err != nil {
			writeError(c, http.StatusInternalServerError, err.Error())
			return
		}
		if kbCnt == 0 {
			writeError(c, http.StatusForbidden, "target knowledge base not found in current tenant")
			return
		}
	}
	cfg := &GroupConfig{
		ChatID:               strings.TrimSpace(body.ChatID),
		TenantID:             tenantID,
		GroupName:            strings.TrimSpace(body.GroupName),
		TargetKBID:           targetKBID,
		SensitivityLevel:     lv,
		CaptureMode:          mode,
		PublishMode:          pub,
		SummaryWindowMinutes: win,
		AutoSaveImages:       autoSaveImages,
		AutoSaveFiles:        autoSaveFiles,
		MinImageBytes:        minImageBytes,
		Enabled:              enabled,
		UpdatedBy:            actor,
	}
	if err := h.store.UpsertGroupConfig(ctx, cfg); err != nil {
		if strings.Contains(err.Error(), "forbidden") {
			writeError(c, http.StatusForbidden, err.Error())
			return
		}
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

// ListArchives 返回当前租户下的日/周/月自动归档列表（支持按 chat_id 和 period_type 筛选）。
func (h *Handler) ListArchives(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeError(c, http.StatusUnauthorized, "tenant required")
		return
	}
	chatID := strings.TrimSpace(c.Query("chat_id"))
	periodType := strings.TrimSpace(c.Query("period_type"))
	if periodType != "" && periodType != PeriodDaily && periodType != PeriodWeekly && periodType != PeriodMonthly {
		writeError(c, http.StatusBadRequest, "period_type must be daily, weekly, or monthly")
		return
	}
	limit := 100
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	items, err := h.store.ListPeriodArchives(ctx, tenantID, chatID, periodType, limit)
	if err != nil {
		writeError(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"archives": items}})
}

// RollupGroup 立即对指定群执行日/周/月分层幂等归档刷新（默认回溯最近 35 天覆盖整月）。
func (h *Handler) RollupGroup(c *gin.Context) {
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
	var req RollupRequest
	_ = c.ShouldBindJSON(&req)
	days := req.Days
	if days <= 0 || days > 365 {
		days = 35
	}
	since := time.Now().UTC().AddDate(0, 0, -days)
	res, err := h.service.RollupGroupArchives(ctx, tenantID, gcfg, since)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": res})
}

// BackfillGallery 幂等回填当前租户尚未投影至知识库画廊的历史群聊图片。
func (h *Handler) BackfillGallery(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeError(c, http.StatusUnauthorized, "tenant required")
		return
	}
	stats, err := h.service.BackfillGalleryImages(ctx, tenantID)
	if err != nil {
		writeError(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": stats})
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
