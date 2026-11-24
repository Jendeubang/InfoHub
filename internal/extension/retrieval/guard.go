// Package retrieval implements the single retrieval guard funnel (ADR-004/005).
//
// It decorates interfaces.KnowledgeBaseService and applies permission
// narrowing to HybridSearch / HybridSearchWithRerank — the single convergence
// point used by Web, IM, Agent, FAQ and HTTP API (12 call sites verified).
// All other interface methods are forwarded via Go embedding, so upstream
// behavior is untouched (additive-only, ADR-006).
package retrieval

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// GuardService wraps a KnowledgeBaseService with a permission guard.
// Embedding the interface means unmodified methods forward to inner
// automatically; we override only the two retrieval methods.
type GuardService struct {
	interfaces.KnowledgeBaseService // embedded: all other methods forward
	scope                          *ScopeGuard
	lifecycle                      LifecycleRule
	audit                          interfaces.AuditLogService
}

// NewGuardService builds the guarded service.
func NewGuardService(
	inner interfaces.KnowledgeBaseService,
	scope *ScopeGuard,
	audit interfaces.AuditLogService,
) *GuardService {
	return &GuardService{
		KnowledgeBaseService: inner,
		scope:                scope,
		lifecycle:            noopLifecycleRule{}, // T-23/MS2: swap real rule when doc_lifecycle lands
		audit:                audit,
	}
}

// SetLifecycleRule replaces the no-op lifecycle rule with a real one
// (T-23/T-24 doc_lifecycle-backed rule). Called at DI wiring only.
func (g *GuardService) SetLifecycleRule(rule LifecycleRule) {
	if rule != nil {
		g.lifecycle = rule
	}
}

// apply runs all three filter families at this one funnel:
//  1. permission scope (active now)
//  2. lifecycle status + validity (framework only until T-23/MS2)
func (g *GuardService) apply(ctx context.Context, kbID string, params *types.SearchParams) error {
	if err := g.scope.Apply(ctx, kbID, params); err != nil {
		// Warning (e.g. dept mode unconfigured) = audit only, allow through.
		if w, ok := err.(*Warning); ok {
			g.recordAudit(ctx, kbID, "retrieval.guard_warning", w.Message)
		} else {
			g.recordDenial(ctx, kbID, err)
			return err
		}
	}
	if err := g.lifecycle.Filter(ctx, kbID, params); err != nil {
		g.recordDenial(ctx, kbID, err)
		return err
	}
	return nil
}

// postFilter applies the optional result-level lifecycle filter (T-23/T-24).
// Pre-filter alone cannot exclude non-retrievable docs when the caller didn't
// specify KnowledgeIDs — upstream SearchParams has no exclusion field.
func (g *GuardService) postFilter(results []*types.SearchResult) []*types.SearchResult {
	if rf, ok := g.lifecycle.(ResultFilter); ok {
		return rf.FilterResults(results)
	}
	return results
}

// HybridSearch is the guarded override.
func (g *GuardService) HybridSearch(
	ctx context.Context, id string, params types.SearchParams,
) ([]*types.SearchResult, error) {
	if err := g.apply(ctx, id, &params); err != nil {
		return nil, err
	}
	results, err := g.KnowledgeBaseService.HybridSearch(ctx, id, params)
	if err != nil {
		return nil, err
	}
	return g.postFilter(results), nil
}

// HybridSearchWithRerank is also guarded — the HTTP API calls this directly,
// so leaving it unguarded would bypass the funnel.
func (g *GuardService) HybridSearchWithRerank(
	ctx context.Context, id string, params types.SearchParams,
) (*types.RetrievalResult, error) {
	if err := g.apply(ctx, id, &params); err != nil {
		return nil, err
	}
	result, err := g.KnowledgeBaseService.HybridSearchWithRerank(ctx, id, params)
	if err != nil {
		return nil, err
	}
	if result != nil {
		result.Results = g.postFilter(result.Results)
	}
	return result, nil
}

// recordDenial writes an access_denied audit entry.
func (g *GuardService) recordDenial(ctx context.Context, kbID string, reason error) {
	g.recordAudit(ctx, kbID, "retrieval.access_denied", fmt.Sprintf("%v", reason))
}

// recordAudit writes an audit entry when available. Auditing is best-effort:
// a logging failure must never turn a clean decision into a 500.
func (g *GuardService) recordAudit(ctx context.Context, kbID, action, message string) {
	if g.audit == nil {
		return
	}
	uid, _ := types.BoundLocalUserIDFromContext(ctx)
	if uid == "" {
		uid, _ = types.UserIDFromContext(ctx)
	}
	details, _ := json.Marshal(map[string]string{"reason": message})
	outcome := types.AuditOutcome("failure")
	if action == "retrieval.guard_warning" {
		outcome = types.AuditOutcome("success") // allowed, with warning
	}
	entry := &types.AuditLog{
		Action:      types.AuditAction(action),
		ActorUserID: uid,
		ScopeType:   "knowledge_base",
		ScopeID:     kbID,
		Outcome:     outcome,
		Details:     types.JSON(details),
	}
	if tid, ok := types.TenantIDFromContext(ctx); ok {
		entry.TenantID = tid
	}
	if err := g.audit.Log(ctx, entry); err != nil {
		logger.Warnf(ctx, "[Guard] audit %s failed: %v", action, err)
	}
}
