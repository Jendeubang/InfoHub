package wecomsync

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

type Handler struct {
	service            *Service
	store              *Store
	skipBaseValidation bool // 仅用于同包 httptest 端到端单测，禁止通过配置或环境变量开启
}

func NewHandler(service *Service, store *Store) *Handler {
	return &Handler{service: service, store: store}
}

func (h *Handler) ListConfigs(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tenantID == 0 {
		writeErr(c, http.StatusUnauthorized, "tenant required")
		return
	}
	rows, err := h.store.ListConfigs(c.Request.Context(), tenantID, false)
	if err != nil {
		writeErr(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"configs": rows}})
}

func (h *Handler) UpsertConfig(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeErr(c, http.StatusUnauthorized, "tenant required")
		return
	}
	var req UpsertConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, "invalid config: "+err.Error())
		return
	}
	srcType := strings.ToLower(strings.TrimSpace(req.SourceType))
	if srcType != SourceTypeMeeting && srcType != SourceTypeWeDrive && srcType != SourceTypeWemeet {
		writeErr(c, http.StatusBadRequest, "source_type must be meeting, wedrive, or wemeet")
		return
	}
	if err := h.store.ValidateKBOwnership(ctx, tenantID, strings.TrimSpace(req.TargetKBID)); err != nil {
		writeErr(c, http.StatusForbidden, err.Error())
		return
	}
	lv := types.SensitivitySensitive
	if strings.TrimSpace(req.SensitivityLevel) != "" {
		parsed, valid := types.ParseSensitivityLevel(req.SensitivityLevel)
		if !valid {
			writeErr(c, http.StatusBadRequest, "invalid sensitivity_level")
			return
		}
		lv = parsed
	}
	lookback := req.LookbackHours
	if lookback <= 0 || lookback > 720 {
		lookback = 72
	}
	interval := req.SyncIntervalMinutes
	if interval <= 0 {
		interval = 60
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	actor, _ := types.UserIDFromContext(ctx)
	cfg := &SyncConfig{
		ID:                  strings.TrimSpace(req.ID),
		TenantID:            tenantID,
		Name:                strings.TrimSpace(req.Name),
		SourceType:          srcType,
		TargetKBID:          strings.TrimSpace(req.TargetKBID),
		SensitivityLevel:    lv,
		OwnerDeptID:         req.OwnerDeptID,
		SpaceID:             strings.TrimSpace(req.SpaceID),
		FolderID:            strings.TrimSpace(req.FolderID),
		LookbackHours:       lookback,
		SyncIntervalMinutes: interval,
		Enabled:             enabled,
		UpdatedBy:           actor,
	}
	if err := h.store.UpsertConfig(ctx, cfg); err != nil {
		writeErr(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": cfg})
}

func (h *Handler) DeleteConfig(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tenantID == 0 {
		writeErr(c, http.StatusUnauthorized, "tenant required")
		return
	}
	if err := h.store.DeleteConfig(c.Request.Context(), tenantID, c.Param("id")); err != nil {
		writeErr(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *Handler) TriggerSync(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeErr(c, http.StatusUnauthorized, "tenant required")
		return
	}
	res, err := h.service.SyncConfig(ctx, tenantID, c.Param("id"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrConfigNotFound) {
			status = http.StatusNotFound
		}
		writeErr(c, status, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": res})
}

func (h *Handler) ListItems(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tenantID == 0 {
		writeErr(c, http.StatusUnauthorized, "tenant required")
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	rows, err := h.store.ListItems(c.Request.Context(), tenantID, c.Query("config_id"), limit)
	if err != nil {
		writeErr(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"items": rows}})
}

func writeErr(c *gin.Context, status int, msg string) {
	c.JSON(status, gin.H{"success": false, "error": gin.H{"message": msg}})
}

// GetWemeetCredential 获取当前租户腾讯会议商业版/企业版凭证（脱敏视图）。
func (h *Handler) GetWemeetCredential(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeErr(c, http.StatusUnauthorized, "tenant required")
		return
	}
	view, err := h.service.GetWemeetCredentialView(ctx, tenantID)
	if err != nil {
		writeErr(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": view})
}

// UpsertWemeetCredential 保存当前租户腾讯会议商业版/企业版凭证（加密存储 SecretKey / WebhookAESKey）。
func (h *Handler) UpsertWemeetCredential(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeErr(c, http.StatusUnauthorized, "tenant required")
		return
	}
	var req UpsertWemeetCredentialRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, "invalid credential: "+err.Error())
		return
	}
	if !h.skipBaseValidation {
		if err := ValidateWemeetAPIBase(req.APIBase); err != nil {
			writeErr(c, http.StatusBadRequest, err.Error())
			return
		}
	}
	actor, _ := types.UserIDFromContext(ctx)
	if _, err := h.store.UpsertWemeetCredential(ctx, &WemeetCredential{
		TenantID:       tenantID,
		AppID:          req.AppID,
		SdkID:          req.SdkID,
		SecretID:       req.SecretID,
		SecretKey:      req.SecretKey,
		OperatorID:     req.OperatorID,
		OperatorIDType: req.OperatorIDType,
		APIBase:        req.APIBase,
		WebhookToken:   req.WebhookToken,
		WebhookAESKey:  req.WebhookAESKey,
		UpdatedBy:      actor,
	}); err != nil {
		writeErr(c, http.StatusBadRequest, err.Error())
		return
	}
	view, err := h.service.GetWemeetCredentialView(ctx, tenantID)
	if err != nil {
		writeErr(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": view})
}

// TestWemeetCredential 校验腾讯会议商业版/企业版 API 连通性。
func (h *Handler) TestWemeetCredential(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeErr(c, http.StatusUnauthorized, "tenant required")
		return
	}
	var req UpsertWemeetCredentialRequest
	_ = c.ShouldBindJSON(&req)
	res, err := h.service.TestWemeetConnection(ctx, tenantID, &req)
	if err != nil {
		writeErr(c, http.StatusBadRequest, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": res})
}

// WemeetWebhookVerify 处理腾讯会议事件订阅 URL 校验（GET 请求）。
func (h *Handler) WemeetWebhookVerify(c *gin.Context) {
	sig := c.GetHeader("signature")
	ts := c.GetHeader("timestamp")
	nonce := c.GetHeader("nonce")
	checkStr := c.Query("check_str")
	if checkStr == "" {
		c.String(http.StatusBadRequest, "missing check_str")
		return
	}
	cred := h.service.MatchWemeetWebhookCredential(c.Request.Context(), ts, nonce, checkStr, sig)
	if cred == nil {
		c.String(http.StatusForbidden, "invalid signature")
		return
	}
	if strings.TrimSpace(cred.WebhookAESKey) != "" {
		plain, err := DecryptWemeetWebhookPayload(cred.WebhookAESKey, checkStr)
		if err != nil {
			c.String(http.StatusBadRequest, "decrypt failed")
			return
		}
		c.String(http.StatusOK, string(plain))
		return
	}
	c.String(http.StatusOK, checkStr)
}

// WemeetWebhookEvent 接收腾讯会议录制/转写完成事件推送并触发实时增量同步。
func (h *Handler) WemeetWebhookEvent(c *gin.Context) {
	sig := c.GetHeader("signature")
	ts := c.GetHeader("timestamp")
	nonce := c.GetHeader("nonce")
	var body struct {
		Data string `json:"data"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.Data) == "" {
		c.String(http.StatusBadRequest, "invalid webhook body")
		return
	}
	cred := h.service.MatchWemeetWebhookCredential(c.Request.Context(), ts, nonce, body.Data, sig)
	if cred == nil {
		c.String(http.StatusForbidden, "invalid signature")
		return
	}
	rawEvent := []byte(body.Data)
	if strings.TrimSpace(cred.WebhookAESKey) != "" {
		plain, err := DecryptWemeetWebhookPayload(cred.WebhookAESKey, body.Data)
		if err != nil {
			c.String(http.StatusBadRequest, "decrypt failed")
			return
		}
		rawEvent = plain
	}
	var envelope struct {
		Event string `json:"event"`
	}
	_ = json.Unmarshal(rawEvent, &envelope)
	ev := strings.ToLower(strings.TrimSpace(envelope.Event))
	if ev == "" || strings.Contains(ev, "recording") || strings.Contains(ev, "transcript") || strings.Contains(ev, "minutes") {
		h.service.TriggerWemeetWebhookSync(cred.TenantID, ev)
	}
	c.String(http.StatusOK, "successfully received callback")
}
