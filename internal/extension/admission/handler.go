package admission

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

type Handler struct{ repo *DLQRepository }

func NewHandler(repo *DLQRepository) *Handler { return &Handler{repo: repo} }

// ListDLQ 处理 GET /api/ext/admission/dlq
func (h *Handler) ListDLQ(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	rows, err := h.repo.List(c.Request.Context(), tenantID, strings.TrimSpace(c.Query("status")), limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// ResolveDLQ 处理 POST /api/ext/admission/dlq/:id/resolve
func (h *Handler) ResolveDLQ(c *gin.Context) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tenantID == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	if err := h.repo.Resolve(c.Request.Context(), tenantID, c.Param("id")); err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// DescribeRule 返回给前端的准入规则（ERR-11/12 的提示文案）。
// GET /api/ext/admission/rules
func (h *Handler) DescribeRule(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"async_threshold_bytes": AsyncThresholdBytes,
		"pdf_encrypted_hint":    "PDF 已加密，请提供解密版本",
		"duplicate_hint":        "该文件已存在，是否作为新版本上传？",
		"too_large_hint":        "文件超过 100MB，已转后台异步处理",
	}})
}
