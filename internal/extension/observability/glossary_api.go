package observability

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/extension/glossary"
)

func (h *Handler) glossaryStore() *glossary.Store {
	db := h.evalDB()
	if db == nil {
		return nil
	}
	h.glossaryMu.Lock()
	defer h.glossaryMu.Unlock()
	if h.glossary == nil {
		h.glossary = glossary.NewStore(db)
	}
	return h.glossary
}

// ListGlossaryTerms GET /api/v1/ext/observability/glossary/terms
func (h *Handler) ListGlossaryTerms(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	store := h.glossaryStore()
	if store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "database not configured"})
		return
	}
	items, err := store.ListEffective(c.Request.Context(), tid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

type upsertGlossaryBody struct {
	ID        string   `json:"id"`
	Canonical string   `json:"canonical" binding:"required"`
	Aliases   []string `json:"aliases"`
	AliasesText string `json:"aliases_text"`
}

// UpsertGlossaryTerm PUT /api/v1/ext/observability/glossary/terms
func (h *Handler) UpsertGlossaryTerm(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var body upsertGlossaryBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "规范词不能为空"})
		return
	}
	aliases := body.Aliases
	if len(aliases) == 0 && strings.TrimSpace(body.AliasesText) != "" {
		replacer := strings.NewReplacer("，", ",", "、", ",", "\n", ",", ";", ",", "；", ",")
		for _, part := range strings.Split(replacer.Replace(body.AliasesText), ",") {
			if p := strings.TrimSpace(part); p != "" {
				aliases = append(aliases, p)
			}
		}
	}
	store := h.glossaryStore()
	if store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "database not configured"})
		return
	}
	rec, err := store.Upsert(c.Request.Context(), tid, body.ID, body.Canonical, aliases)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	// If global ContextExpander uses a separate store instance, refresh its cache as well.
	if g := glossary.GetContextExpander(); g != nil {
		if sc, ok := g.(interface{ InvalidateCache(uint64) }); ok {
			sc.InvalidateCache(tid)
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rec})
}

// DeleteGlossaryTerm DELETE /api/v1/ext/observability/glossary/terms/:id
func (h *Handler) DeleteGlossaryTerm(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	termID := strings.TrimSpace(c.Param("id"))
	if termID == "" || strings.HasPrefix(termID, "builtin-") {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "内置词条不可删除，可通过同名新增覆盖"})
		return
	}
	store := h.glossaryStore()
	if store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "database not configured"})
		return
	}
	if err := store.Delete(c.Request.Context(), tid, termID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	if g := glossary.GetContextExpander(); g != nil {
		if sc, ok := g.(interface{ InvalidateCache(uint64) }); ok {
			sc.InvalidateCache(tid)
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}
