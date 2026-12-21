package docreview

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/chataudit"
	"github.com/Tencent/WeKnora/internal/extension/lexiangsync/hookbus"
	"github.com/Tencent/WeKnora/internal/extension/wecomnotify"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

// filenameRe 解析受控文件名，如 "WI-QA-012_A1_20260101_外观不良判定标准.md"
var filenameRe = regexp.MustCompile(`^([A-Za-z0-9\-]+)_([AB]\d+)_(\d{8})_`)

// ParseFilename 从受控文件名中提取 doc_no、版本和生效日期；
// 文件名不符合命名约定时返回空字段。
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

type Handler struct {
	repo              *Repository
	deleteKnowledgeFn KnowledgeDeleterFn
}

func NewHandler(repo *Repository) *Handler { return &Handler{repo: repo} }

type transitionBody struct {
	Event         string `json:"event" binding:"required"`
	EffectiveFrom string `json:"effective_from"`
	Reason        string `json:"reason"`
}

// Transition 处理 POST /api/ext/doc/:knowledge_id/transition
func (h *Handler) Transition(c *gin.Context) {
	var body transitionBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "event is required"})
		return
	}
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	// 安全红线：审批人身份与部门必须 100% 由服务端从当前认证上下文解析，严禁信任请求体传入的 ActorID / ActorDeptIDs。
	actorID, _ := types.UserIDFromContext(ctx)
	if actorID == "" {
		if uid, ok := c.Get(types.UserIDContextKey.String()); ok {
			actorID, _ = uid.(string)
		}
	}
	if actorID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "authenticated user required"})
		return
	}
	actorDepts := h.repo.ActorDeptIDsFromContext(ctx)
	isAdmin := types.IsSystemAdminFromContext(ctx)

	req := TransitionRequest{
		KnowledgeID:  c.Param("knowledge_id"),
		Event:        body.Event,
		ActorID:      actorID,
		ActorDeptIDs: actorDepts,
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
	if isAdmin {
		if existing, gErr := h.repo.Get(ctx, tenantID, req.KnowledgeID); gErr == nil && existing != nil && existing.OwnerDeptID != nil {
			req.ActorDeptIDs = append(req.ActorDeptIDs, *existing.OwnerDeptID)
		}
	}
	row, err := h.repo.Transition(ctx, tenantID, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	chataudit.EmitEvent(ctx, types.AuditAction("doc.lifecycle."+body.Event), "knowledge", req.KnowledgeID, map[string]any{
		"event":  body.Event,
		"status": row.Status,
		"doc_no": row.DocNo,
		"reason": body.Reason,
	})
	wecomnotify.NotifyDocTransition(ctx, wecomnotify.DocTransitionEvent{
		TenantID:    tenantID,
		KnowledgeID: req.KnowledgeID,
		DocNo:       row.DocNo,
		DocVersion:  row.DocVersion,
		Event:       body.Event,
		Status:      row.Status,
		ActorID:     actorID,
		SubmitterID: row.ReviewedBy,
		OwnerDeptID: row.OwnerDeptID,
		Reason:      body.Reason,
	})
	hookbus.NotifyDocStatusChanged(ctx, tenantID, req.KnowledgeID, row.Status)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": row})
}

// Get 处理 GET /api/ext/doc/:knowledge_id
func (h *Handler) Get(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	row, err := h.repo.Get(ctx, tenantID, c.Param("knowledge_id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": row})
}

// Ledger 处理 GET /api/ext/doc/ledger?status=&expiring_days=30
func (h *Handler) Ledger(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	status := strings.TrimSpace(c.Query("status"))
	if status == "" {
		status = StatusPublished
	}
	rows, err := h.repo.ListByStatus(ctx, tenantID, status)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	// 按可选知识库筛选
	if kbID := strings.TrimSpace(c.Query("kb_id")); kbID != "" {
		filtered := make([]LifecycleRow, 0, len(rows))
		for _, row := range rows {
			if row.KnowledgeBaseID == kbID {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	// DG-04：按需筛选 N 天内即将失效的文档。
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
	// 补齐知识 Owner（具体企微责任人）、归口部门名与「是否已自动退出检索」显性状态
	h.enrichLedgerRows(ctx, rows)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}
