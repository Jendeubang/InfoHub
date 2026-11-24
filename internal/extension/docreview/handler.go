package docreview

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// filenameRe parses "WI-QA-012_A1_20260101_外观不良判定标准.md"
var filenameRe = regexp.MustCompile(`^([A-Za-z0-9\-]+)_([AB]\d+)_(\d{8})_`)

// ParseFilename extracts doc_no, version and effective date from a controlled
// filename. Falls back to empty fields when the convention doesn't match.
func ParseFilename(name string) (docNo, version string, effective *time.Time) {
	n := name
	if i := strings.LastIndexAny(n, `/\\`); i >= 0 {
		n = n[i+1:]
	}
	m := filenameRe.FindStringSubmatch(n)
	if len(m) < 4 {
		return "", "", nil
	}
	t, err := time.Parse("20060102", m[3])
	if err != nil {
		return m[1], m[2], nil
	}
	return m[1], m[2], &t
}

type Handler struct{ repo *Repository }

func NewHandler(repo *Repository) *Handler { return &Handler{repo: repo} }

type transitionBody struct {
	Event         string `json:"event" binding:"required"`
	ActorID       string `json:"actor_id"`
	ActorDeptIDs  []int64 `json:"actor_dept_ids"`
	EffectiveFrom string `json:"effective_from"`
	Reason        string `json:"reason"`
}

// Transition handles POST /api/ext/doc/:knowledge_id/transition
func (h *Handler) Transition(c *gin.Context) {
	var body transitionBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "event is required"})
		return
	}
	req := TransitionRequest{
		KnowledgeID:  c.Param("knowledge_id"),
		Event:        body.Event,
		ActorID:      body.ActorID,
		ActorDeptIDs: body.ActorDeptIDs,
		Reason:       body.Reason,
	}
	if body.EffectiveFrom != "" {
		if t, err := time.Parse("2006-01-02", body.EffectiveFrom); err == nil {
			req.EffectiveFrom = &t
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid effective_from"})
			return
		}
	}
	row, err := h.repo.Transition(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": row})
}

// Get handles GET /api/ext/doc/:knowledge_id
func (h *Handler) Get(c *gin.Context) {
	row, err := h.repo.Get(c.Request.Context(), c.Param("knowledge_id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": row})
}

// Ledger handles GET /api/ext/doc/ledger?status=&expiring_days=30
func (h *Handler) Ledger(c *gin.Context) {
	status := strings.TrimSpace(c.Query("status"))
	if status == "" {
		status = StatusPublished
	}
	rows, err := h.repo.ListByStatus(c.Request.Context(), status)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	// DG-04: filter expiring within N days when asked.
	if days := c.Query("expiring_days"); days != "" {
		var n int
		if _, e := fmt.Sscan(days, &n); e == nil {
			today := time.Now()
			filtered := make([]LifecycleRow, 0, len(rows))
			for _, row := range rows {
				if ExpiringSoon(&row, today, time.Duration(n)*24*time.Hour) {
					filtered = append(filtered, row)
				}
			}
			rows = filtered
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}
