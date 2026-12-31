package bizsync

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/extension/openapi"
	"github.com/Tencent/WeKnora/internal/types"
)

// Handler 暴露 /api/v1/ext/biz-sync/* 管理端与接入看板接口。
type Handler struct {
	store       *Store
	service     *Service
	ingestStore *openapi.Store
}

func NewHandler(store *Store, service *Service, ingestStore *openapi.Store) *Handler {
	return &Handler{
		store:       store,
		service:     service,
		ingestStore: ingestStore,
	}
}

func resolveTenant(c *gin.Context) (uint64, bool) {
	tid, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tid == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": gin.H{"code": "TENANT_REQUIRED", "message": "需要有效工作空间上下文"}})
		return 0, false
	}
	return tid, true
}

func actorID(c *gin.Context) string {
	uid, _ := types.UserIDFromContext(c.Request.Context())
	return uid
}

// Overview GET /api/v1/ext/biz-sync/overview
func (h *Handler) Overview(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	connectors, err := h.store.ListConnectors(ctx, tenantID, false)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	var enabledCnt, failedConnCnt int
	for _, conn := range connectors {
		if conn.Enabled {
			enabledCnt++
		}
		if conn.LastRunStatus == "failed" {
			failedConnCnt++
		}
	}
	stats, err := h.ingestStore.SummarizeIngestStats(ctx, tenantID, 7)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"total_connectors":   len(connectors),
			"enabled_connectors": enabledCnt,
			"failed_connectors":  failedConnCnt,
			"ingest_7d":          stats,
		},
	})
}

// ListConnectors GET /api/v1/ext/biz-sync/connectors
func (h *Handler) ListConnectors(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	rows, err := h.store.ListConnectors(c.Request.Context(), tenantID, false)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	views := make([]ConnectorView, 0, len(rows))
	for i := range rows {
		views = append(views, toConnectorView(&rows[i]))
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": views})
}

// CreateConnector POST /api/v1/ext/biz-sync/connectors
func (h *Handler) CreateConnector(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	var in ConnectorInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": gin.H{"message": "请求参数解析失败: " + err.Error()}})
		return
	}
	in.ID = ""
	h.saveConnectorFromInput(c, tenantID, &in, nil)
}

// UpdateConnector PUT /api/v1/ext/biz-sync/connectors/:id
func (h *Handler) UpdateConnector(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	existing, err := h.store.GetConnector(c.Request.Context(), tenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, ErrConnectorNotFound) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	var in ConnectorInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": gin.H{"message": "请求参数解析失败: " + err.Error()}})
		return
	}
	in.ID = existing.ID
	h.saveConnectorFromInput(c, tenantID, &in, existing)
}

func (h *Handler) saveConnectorFromInput(c *gin.Context, tenantID uint64, in *ConnectorInput, existing *Connector) {
	ctx := c.Request.Context()
	cfg, err := ValidateAndNormalizeInput(in, false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	if err := h.store.ValidateKBOwnership(ctx, tenantID, in.TargetKBID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}

	var secretEnc string
	if existing != nil {
		secretEnc = existing.SecretEncrypted
	}
	if in.ClearSecret {
		secretEnc = ""
	} else if in.Secret != "" {
		enc, encErr := encryptSecret(in.Secret)
		if encErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": gin.H{"message": "凭证加密失败: " + encErr.Error()}})
			return
		}
		secretEnc = enc
	}

	enabled := true
	if existing != nil {
		enabled = existing.Enabled
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}

	model := &Connector{
		TenantID:            tenantID,
		Name:                in.Name,
		SourceSystem:        in.SourceSystem,
		ConnectorType:       in.ConnectorType,
		TargetKBID:          in.TargetKBID,
		SensitivityLevel:    in.SensitivityLevel,
		OwnerDeptID:         in.OwnerDeptID,
		ConfigJSON:          string(cfgBytes),
		SecretEncrypted:     secretEnc,
		SyncIntervalMinutes: in.SyncIntervalMinutes,
		Enabled:             enabled,
		UpdatedBy:           actorID(c),
	}
	if existing != nil {
		model.ID = existing.ID
		model.LastCursor = existing.LastCursor
		model.LastRunAt = existing.LastRunAt
		model.LastRunStatus = existing.LastRunStatus
		model.LastRunMessage = existing.LastRunMessage
		model.CreatedAt = existing.CreatedAt
	}
	if strings.TrimSpace(in.Cursor) != "" {
		model.LastCursor = strings.TrimSpace(in.Cursor)
	}

	if err := h.store.SaveConnector(ctx, model); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}
	c.JSON(status, gin.H{"success": true, "data": toConnectorView(model)})
}

// DeleteConnector DELETE /api/v1/ext/biz-sync/connectors/:id
func (h *Handler) DeleteConnector(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	if err := h.store.DeleteConnector(c.Request.Context(), tenantID, c.Param("id")); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// TestConnector POST /api/v1/ext/biz-sync/connectors/test
func (h *Handler) TestConnector(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	var in ConnectorInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": gin.H{"message": "请求参数解析失败: " + err.Error()}})
		return
	}
	res, err := h.service.TestConnection(c.Request.Context(), tenantID, &in)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": res})
}

// RunConnector POST /api/v1/ext/biz-sync/connectors/:id/run
func (h *Handler) RunConnector(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	run, err := h.service.SyncConnector(c.Request.Context(), tenantID, c.Param("id"), "connector_manual")
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrConnectorNotFound) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": run})
}

// ListRuns GET /api/v1/ext/biz-sync/runs
func (h *Handler) ListRuns(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	rows, err := h.store.ListRuns(c.Request.Context(), tenantID, c.Query("connector_id"), limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// ListIngestLogs GET /api/v1/ext/biz-sync/ingest-logs
func (h *Handler) ListIngestLogs(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	rows, err := h.ingestStore.ListIngestLogs(c.Request.Context(), openapi.IngestLogFilter{
		TenantID:     tenantID,
		SourceSystem: c.Query("source_system"),
		Status:       c.Query("status"),
		TriggerType:  c.Query("trigger_type"),
		ExternalID:   c.Query("external_id"),
		Limit:        limit,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// ReplayIngestLog POST /api/v1/ext/biz-sync/ingest-logs/:id/replay
func (h *Handler) ReplayIngestLog(c *gin.Context) {
	tenantID, ok := resolveTenant(c)
	if !ok {
		return
	}
	res, err := h.service.ReplayIngestLog(c.Request.Context(), tenantID, c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": gin.H{"message": err.Error()}})
		return
	}
	if !res.Success {
		c.JSON(http.StatusOK, gin.H{"success": false, "data": res, "error": gin.H{"code": res.ErrorCode, "message": res.ErrorMessage}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": res})
}
