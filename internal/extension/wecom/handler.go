package wecom

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// Handler 暴露手动同步触发接口（TAD §5.2：POST /api/ext/wecom/contacts/sync）。
type Handler struct {
	svc *SyncService
}

func NewHandler(svc *SyncService) *Handler {
	return &Handler{svc: svc}
}

// TriggerSync 执行同步并返回统计。
// 仅管理员可用（routes.go 中经 rbacGuards.Admin() 接线）——
// 通讯录数据敏感，同步会改变访问范围。
func (h *Handler) TriggerSync(c *gin.Context) {
	ctx := c.Request.Context()
	stats, err := h.svc.SyncOnce(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"error":   err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    stats,
	})
}
