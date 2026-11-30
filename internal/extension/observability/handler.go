package observability

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

// Handler 暴露可观测查询接口。
type Handler struct {
	store *Store
}

func NewHandler(store *Store) *Handler { return &Handler{store: store} }

// Traces 返回最近 traces。
func (h *Handler) Traces(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("limit"))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": h.store.Snapshots(limit)})
}

// Summary 返回成本与调用量汇总。
func (h *Handler) Summary(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": h.store.Summary()})
}
