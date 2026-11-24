package docreview

import (
	"context"
	"fmt"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// LifecycleRule implements retrieval.LifecycleRule: filters out documents
// that are not published or outside their validity window (ADR-005).
//
// Two-stage enforcement (both at the single guard funnel):
//  1. Filter(): narrow params.KnowledgeIDs when the caller specified a subset.
//  2. BlockedKnowledgeIDs(): the set of non-retrievable IDs; the guard applies
//     it as a post-filter to search results (upstream SearchParams has no
//     exclusion field, so pre-filter alone cannot guarantee AC-06).
type LifecycleRule struct {
	db      *gorm.DB
	blocked map[string]bool // per-request blocked set (set by Filter, read by guard)
}

func NewLifecycleRule(db *gorm.DB) *LifecycleRule {
	return &LifecycleRule{db: db, blocked: make(map[string]bool)}
}

// Filter computes the non-retrievable set for this KB and narrows explicit
// KnowledgeIDs. Thread-safety: guard creates one rule per request in T-24
// wiring; if shared, guard must serialize (documented at wiring point).
func (r *LifecycleRule) Filter(ctx context.Context, kbID string, params *types.SearchParams) error {
	if params == nil {
		return nil
	}

	var rows []struct {
		KnowledgeID   string
		Status        string
		EffectiveFrom *time.Time
		EffectiveTo   *time.Time
	}
	if err := r.db.WithContext(ctx).Table("doc_lifecycle").
		Where("knowledge_base_id = ?", kbID).
		Select("knowledge_id, status, effective_from, effective_to").
		Scan(&rows).Error; err != nil {
		return fmt.Errorf("lifecycle lookup: %w", err)
	}
	if len(rows) == 0 {
		return nil // no lifecycle enrollment -> no gating (legacy documents)
	}

	now := time.Now()
	allowed := make(map[string]bool, len(rows))
	r.blocked = make(map[string]bool)
	for _, row := range rows {
		lr := &LifecycleRow{Status: row.Status, EffectiveFrom: row.EffectiveFrom, EffectiveTo: row.EffectiveTo}
		if IsRetrievable(lr, now) {
			allowed[row.KnowledgeID] = true
		} else {
			r.blocked[row.KnowledgeID] = true
		}
	}
	if len(r.blocked) == 0 {
		return nil
	}

	if len(params.KnowledgeIDs) > 0 {
		kept := make([]string, 0, len(params.KnowledgeIDs))
		for _, id := range params.KnowledgeIDs {
			if !r.blocked[id] {
				kept = append(kept, id)
			}
		}
		params.KnowledgeIDs = kept
		if len(kept) == 0 {
			return fmt.Errorf("all requested documents are non-retrievable (draft/expired/superseded)")
		}
	}
	return nil
}

// IsBlocked reports whether a knowledge id must be removed from results.
func (r *LifecycleRule) IsBlocked(knowledgeID string) bool {
	return r.blocked != nil && r.blocked[knowledgeID]
}

// FilterResults removes blocked documents from search results (post-filter).
func (r *LifecycleRule) FilterResults(results []*types.SearchResult) []*types.SearchResult {
	if len(r.blocked) == 0 {
		return results
	}
	out := make([]*types.SearchResult, 0, len(results))
	for _, res := range results {
		if res != nil && !r.blocked[res.KnowledgeID] {
			out = append(out, res)
		}
	}
	return out
}
