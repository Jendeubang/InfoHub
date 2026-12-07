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
	c.JSON(http.StatusAccepted, gin.H{
		"success": true,
		"data": gin.H{
			"accepted":   result.Accepted,
			"job_id":     result.JobID,
			"dedup":      result.Dedup,
			"state":      string(result.State),
			"request_id": h.requestID(c),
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
		"jobs": jobs, "request_id": h.requestID(c),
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
		"jobs": jobs, "request_id": h.requestID(c),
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
		"jobs": jobs, "request_id": h.requestID(c),
	}})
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
