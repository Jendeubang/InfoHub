package lexiangsync

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

// Numeric error codes are stable for this endpoint family.
const (
	CodeInvalidParam = 40001
	CodeCompliance   = 40301
	CodeForbidden    = 40302
	CodeNotFound     = 40401
	CodeConflict     = 40901
	CodeInternal     = 50001
	CodeWALFailure   = 50002
	CodeRateLimited  = 42901
	CodeUpstreamFail = 50301
)

// Handler exposes POST /api/v1/sync/trigger and GET /api/v1/sync/status.
type Handler struct {
	service Service
}

// jobDTO is the wire projection consumed by the operator UI. SyncJob persists
// Go-style field names for GORM and internal use; the frontend contract is
// snake_case. Keeping the conversion at the API boundary avoids exposing the
// storage shape and makes omitted optional fields stable.
type jobDTO struct {
	ID             uint64          `json:"-"`
	JobID          string          `json:"job_id"`
	SourceType     SourceType      `json:"source_type"`
	SourceID       string          `json:"source_id"`
	SourceVersion  string          `json:"source_version,omitempty"`
	KBID           string          `json:"kb_id,omitempty"`
	MappingID      string          `json:"mapping_id,omitempty"`
	State          State           `json:"state"`
	Result         Result          `json:"result,omitempty"`
	Decision       Decision        `json:"decision,omitempty"`
	Trigger        Trigger         `json:"trigger,omitempty"`
	Attempt        int             `json:"attempt,omitempty"`
	RetryCount     int             `json:"retry_count,omitempty"`
	CostMS         int64           `json:"cost_ms,omitempty"`
	SourceHash     string          `json:"source_hash,omitempty"`
	TargetHash     string          `json:"target_hash,omitempty"`
	TargetEntryID  string          `json:"target_entry_id,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	ErrorCode      string          `json:"error_code,omitempty"`
	RequestID      string          `json:"request_id,omitempty"`
	CreatedAt      string          `json:"created_at,omitempty"`
	FinishedAt     string          `json:"finished_at,omitempty"`
	ContentResults []ContentResult `json:"content_results,omitempty"`
	Partial        bool            `json:"partial,omitempty"`
	PageKey        string          `json:"page_key,omitempty"`
}

func toJobDTO(j SyncJob) jobDTO {
	out := jobDTO{
		ID: j.ID, JobID: j.JobID, SourceType: j.SourceType, SourceID: j.SourceID,
		SourceVersion: j.SourceVersion, KBID: j.KBID, MappingID: j.MappingID,
		State: j.State, Result: j.Result, Decision: j.Decision, Trigger: j.Trigger,
		Attempt: j.Attempt, RetryCount: j.RetryCount, CostMS: j.CostMS,
		SourceHash: j.SourceHash, TargetHash: j.TargetHash,
		TargetEntryID: j.TargetEntryID, LastError: j.LastError,
		ErrorCode: j.ErrorCode, RequestID: j.RequestID,
		ContentResults: j.ContentResults, Partial: j.Partial, PageKey: j.PageKey,
	}
	if !j.CreatedAt.IsZero() {
		out.CreatedAt = j.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	if j.FinishedAt != nil && !j.FinishedAt.IsZero() {
		finished := j.FinishedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
		out.FinishedAt = finished
	}
	return out
}

func toJobDTOs(jobs []SyncJob) []jobDTO {
	out := make([]jobDTO, 0, len(jobs))
	for _, job := range jobs {
		out = append(out, toJobDTO(job))
	}
	return out
}

// NewHandler creates the HTTP handler.
func NewHandler(service Service) *Handler { return &Handler{service: service} }

func (h *Handler) requestID(c *gin.Context) string {
	if id, ok := types.RequestIDFromContext(c.Request.Context()); ok {
		return id
	}
	return ""
}

// writeError writes the same envelope shape as middleware/ErrorHandler:
// {success:false, data:{request_id}, error:{code,message,details}}.
func (h *Handler) writeError(c *gin.Context, httpStatus, code int, message string, details ...gin.H) {
	extra := gin.H{}
	if len(details) > 0 && details[0] != nil {
		extra = details[0]
	}
	c.JSON(httpStatus, gin.H{
		"success": false,
		"data":    gin.H{"request_id": h.requestID(c)},
		"error":   gin.H{"code": code, "message": message, "details": extra},
	})
}

// writeServiceError maps domain sentinels onto the frozen error codes.
func (h *Handler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrInvalidParam):
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, err.Error())
	case errors.Is(err, ErrTargetOutOfWhitelist):
		h.writeError(c, http.StatusConflict, CodeConflict, "target outside fixed whitelist")
	case errors.Is(err, ErrInFlight):
		h.writeError(c, http.StatusConflict, CodeConflict, "sync job already in flight")
	case errors.Is(err, ErrComplianceDenied):
		h.writeError(c, http.StatusForbidden, CodeCompliance, "compliance denied")
	case errors.Is(err, ErrForbidden):
		h.writeError(c, http.StatusForbidden, CodeForbidden, "forbidden")
	case errors.Is(err, ErrMappingNotFound), errors.Is(err, ErrSourceNotFound),
		errors.Is(err, ErrStateNotFound), errors.Is(err, ErrJobNotFound):
		h.writeError(c, http.StatusNotFound, CodeNotFound, "resource not found")
	case errors.Is(err, ErrWALFailed):
		h.writeError(c, http.StatusInternalServerError, CodeWALFailure, "WAL transaction failed")
	case errors.Is(err, ErrRateLimited):
		h.writeError(c, http.StatusTooManyRequests, CodeRateLimited, "rate limited")
	case errors.Is(err, ErrUpstreamUnavailable):
		h.writeError(c, http.StatusServiceUnavailable, CodeUpstreamFail, "upstream unavailable")
	default:
		h.writeError(c, http.StatusInternalServerError, CodeInternal, "internal sync error")
	}
}

// Trigger handles POST /sync/trigger. It accepts the job and returns before
// processing; the caller polls /sync/status for the terminal state.
func (h *Handler) Trigger(c *gin.Context) {
	var req TriggerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, "invalid request body: "+err.Error())
		return
	}
	result, err := h.service.Enqueue(c.Request.Context(), req)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	jobIDs := result.JobIDs
	if jobIDs == nil {
		jobIDs = []string{}
	}
	c.JSON(http.StatusAccepted, gin.H{
		"success": true,
		"data": gin.H{
			"accepted":       result.Accepted,
			"job_id":         result.JobID,
			"job_ids":        jobIDs,
			"accepted_count": result.AcceptedCount,
			"dedup":          result.Dedup,
			"state":          string(result.State),
			"request_id":     h.requestID(c),
		},
	})
}

// Status handles GET /sync/status.
func (h *Handler) Status(c *gin.Context) {
	var q StatusQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, "invalid query: "+err.Error())
		return
	}
	result, err := h.service.Status(c.Request.Context(), q)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    result,
	})
}

func queryLimit(c *gin.Context) int {
	raw := c.Query("limit")
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return defaultReplayBatch
	}
	return n
}

// Mapping handles GET /sync/mapping including the runtime mode triple.
func (h *Handler) Mapping(c *gin.Context) {
	result, err := h.service.Mapping(c.Request.Context())
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// Jobs handles GET /sync/jobs.
func (h *Handler) Jobs(c *gin.Context) {
	jobs, err := h.service.Jobs(c.Request.Context(), queryLimit(c))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"jobs": toJobDTOs(jobs), "request_id": h.requestID(c),
		"runtime_mode": h.service.RuntimeMode(),
	}})
}

// DeadLetters handles GET /sync/deadletter.
func (h *Handler) DeadLetters(c *gin.Context) {
	jobs, err := h.service.DeadLetters(c.Request.Context(), queryLimit(c))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"jobs": toJobDTOs(jobs), "request_id": h.requestID(c),
		"runtime_mode": h.service.RuntimeMode(),
	}})
}

// Blocked handles GET /sync/blocked (blocked + denied combined view).
func (h *Handler) Blocked(c *gin.Context) {
	jobs, err := h.service.Blocked(c.Request.Context(), queryLimit(c))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"jobs": toJobDTOs(jobs), "request_id": h.requestID(c),
		"runtime_mode": h.service.RuntimeMode(),
	}})
}

// UpsertMapping handles POST /sync/mapping. The frontend sends the mapping both
// flattened and nested; accepting both shapes keeps the API forgiving during
// rollout without weakening server-side validation.
func (h *Handler) UpsertMapping(c *gin.Context) {
	var raw struct {
		Mapping  *MappingUpsertRequest  `json:"mapping"`
		Mappings []MappingUpsertRequest `json:"mappings"`
		MappingUpsertRequest
	}
	if err := c.ShouldBindJSON(&raw); err != nil {
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, "invalid request body: "+err.Error())
		return
	}
	req := &raw.MappingUpsertRequest
	if raw.Mapping != nil {
		req = raw.Mapping
	} else if len(raw.Mappings) > 0 {
		req = &raw.Mappings[0]
	}
	result, err := h.service.UpsertMapping(c.Request.Context(), req)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// ReplayDeadLetters handles POST /sync/deadletter/replay.
func (h *Handler) ReplayDeadLetters(c *gin.Context) {
	var req ReplayDeadRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, "invalid request body: "+err.Error())
		return
	}
	result, err := h.service.ReplayDeadLetters(c.Request.Context(), &req)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": result})
}

// DecideBlocked handles POST /sync/blocked/decide.
func (h *Handler) DecideBlocked(c *gin.Context) {
	var req DecideBlockedRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, "invalid request body: "+err.Error())
		return
	}
	result, err := h.service.DecideBlocked(c.Request.Context(), &req)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// Retry handles POST /sync/retry with a failed/dead job_id.
func (h *Handler) Retry(c *gin.Context) {
	var req struct {
		JobID string `json:"job_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, "invalid request body: "+err.Error())
		return
	}
	result, err := h.service.Retry(c.Request.Context(), req.JobID)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": result})
}

// ListKnowledgeBases handles GET /sync/kbs for the operator KB dropdown with sensitivity badges.
func (h *Handler) ListKnowledgeBases(c *gin.Context) {
	ext, ok := h.service.(ExtendedService)
	if !ok {
		h.writeError(c, http.StatusNotImplemented, CodeInternal, "kb overview not supported")
		return
	}
	tenantID, _ := types.TenantIDFromContext(c.Request.Context())
	result, err := ext.ListKnowledgeBaseOverview(c.Request.Context(), tenantID)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// ProvisionFolder handles POST /sync/provision-folder: creates a same-name folder in Lexiang
// for a PUBLIC/INTERNAL KB, persists the confirmed mapping, and optionally triggers full sync.
func (h *Handler) ProvisionFolder(c *gin.Context) {
	ext, ok := h.service.(ExtendedService)
	if !ok {
		h.writeError(c, http.StatusNotImplemented, CodeInternal, "folder provisioning not supported")
		return
	}
	var req ProvisionFolderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, "invalid request body: "+err.Error())
		return
	}
	if req.TenantID == 0 {
		req.TenantID, _ = types.TenantIDFromContext(c.Request.Context())
	}
	result, err := ext.ProvisionKBFolder(c.Request.Context(), &req)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// Revoke handles POST /sync/revoke to withdraw a synced document or whole KB from Lexiang.
func (h *Handler) Revoke(c *gin.Context) {
	ext, ok := h.service.(ExtendedService)
	if !ok {
		h.writeError(c, http.StatusNotImplemented, CodeInternal, "revoke not supported")
		return
	}
	var req RevokeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, "invalid request body: "+err.Error())
		return
	}
	var (
		result *RevokeResult
		err    error
	)
	if strings.TrimSpace(req.KBID) != "" {
		result, err = ext.RevokeKB(c.Request.Context(), req.KBID, req.Reason)
	} else if strings.TrimSpace(req.SourceID) != "" {
		result, err = ext.RevokeDocument(c.Request.Context(), req.SourceID, req.Reason)
	} else {
		h.writeError(c, http.StatusBadRequest, CodeInvalidParam, "kb_id or source_id is required")
		return
	}
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
