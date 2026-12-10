package wecomsync

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

type Handler struct {
	service *Service
	store   *Store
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
	if srcType != SourceTypeMeeting && srcType != SourceTypeWeDrive {
		writeErr(c, http.StatusBadRequest, "source_type must be meeting or wedrive")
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
