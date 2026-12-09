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
	if !ok {
		tenantID = DefaultTenantID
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
		"accepted": n, "kb_id": configuredKBID(h.service), "status": "pending",
	}})
}

func (h *Handler) List(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok {
		tenantID = DefaultTenantID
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
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok {
		tenantID = DefaultTenantID
	}
	var req ReviewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	title, err := h.service.Review(c.Request.Context(), tenantID, req)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"decision": req.Decision, "document_title": title, "reviewer": req.Reviewer,
	}})
}

func configuredKBID(s *Service) string {
	if s == nil || s.config.KBID == "" {
		return DefaultKnowledgeBaseID
	}
	return s.config.KBID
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
	}
	writeError(c, status, err.Error())
}
