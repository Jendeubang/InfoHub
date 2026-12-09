package batchimport

import (
	"bytes"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

// Handler 暴露批量导入的三个 HTTP 端点。
type Handler struct {
	service *Service
	store   *Store
}

// NewHandler 创建 handler。
func NewHandler(service *Service, store *Store) *Handler {
	return &Handler{service: service, store: store}
}

// Create 处理 POST /api/v1/ext/batch-import。
// multipart 字段 file 为 ZIP；kb_id 来自 query 或 form。
func (h *Handler) Create(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	kbID := c.Query("kb_id")
	if kbID == "" {
		kbID = c.PostForm("kb_id")
	}
	if kbID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "kb_id is required"})
		return
	}
	// 解压前先校验目标知识库是否归属当前租户，杜绝跨租户投毒与无谓内存开销。
	if err := h.store.ValidateKBOwnership(ctx, tenantID, kbID); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, ErrKBNotFound) {
			status = http.StatusForbidden
		}
		c.JSON(status, gin.H{"success": false, "error": err.Error()})
		return
	}

	// 在 multipart 解析前限流，避免把超大请求体读进内存。
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, h.service.MaxZIPBytes())
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "file is required: " + err.Error()})
		return
	}
	src, err := file.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "open file failed: " + err.Error()})
		return
	}
	defer src.Close()
	data, err := io.ReadAll(io.LimitReader(src, h.service.MaxZIPBytes()+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "read file failed: " + err.Error()})
		return
	}
	if int64(len(data)) > h.service.MaxZIPBytes() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "zip file too large"})
		return
	}

	taskID, err := h.service.CreateTask(ctx, tenantID, kbID, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{
		"success": true,
		"data":    gin.H{"task_id": taskID, "status": string(TaskRunning)},
	})
}

// Get 处理 GET /api/v1/ext/batch-import/:task_id。
func (h *Handler) Get(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	task, ok := h.store.Snapshot(c.Param("task_id"), tenantID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "task not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": task})
}

// Retry 处理 POST /api/v1/ext/batch-import/:task_id/retry。
func (h *Handler) Retry(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	taskID := c.Param("task_id")
	if _, ok := h.store.Snapshot(taskID, tenantID); !ok {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "task not found"})
		return
	}
	if err := h.service.Retry(c.Request.Context(), taskID); err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, ErrTaskNotFound):
			status = http.StatusNotFound
		case errors.Is(err, ErrTaskRunning):
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{
		"success": true,
		"data":    gin.H{"task_id": taskID, "status": string(TaskRunning)},
	})
}
