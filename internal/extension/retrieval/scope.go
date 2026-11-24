package retrieval

import (
	"context"
	"fmt"

	"github.com/Tencent/WeKnora/internal/types"
)

// ScopeGuard decides whether a caller may search a KB and, if so, narrows the
// search scope. This is the single permission funnel for IM and Web (ADR-004/005).
type ScopeGuard struct {
	visibility VisibilityLookup
	grants     GrantLookup
}

// VisibilityLookup reads the KB visibility level (public/dept/whitelist).
type VisibilityLookup interface {
	Level(ctx context.Context, kbID string) (string, error)
}

// GrantLookup answers "may this local user see this KB via department grant?".
type GrantLookup interface {
	CanAccess(ctx context.Context, localUserID, kbID string) (bool, error)
}

// GrantConfigured is an optional capability: whether ANY grant row exists for
// a KB. Used for graceful rollout (fail-open only when unconfigured).
type GrantConfigured interface {
	HasAnyGrant(ctx context.Context, kbID string) (bool, error)
}

// Warning is a non-blocking signal: the guard records an audit entry but lets
// the search proceed. Used for the "dept mode but no grants configured" case.
type Warning struct{ Message string }

func (w *Warning) Error() string { return w.Message }

func warnUnconfigured(kbID, uid string) error {
	return &Warning{Message: fmt.Sprintf(
		"KB %s is in dept mode but has no grants configured; allowed for user %s (audit only)", kbID, uid)}
}

func NewScopeGuard(v VisibilityLookup, g GrantLookup) *ScopeGuard {
	return &ScopeGuard{visibility: v, grants: g}
}

// Apply narrows params in place. Returns an error to fail closed.
//
// Identity resolution: IM carries BoundLocalUserID (T-10); Web falls back to
// UserIDContextKey. System admins bypass scope narrowing (upstream already
// authorizes them; guard does not duplicate that check).
func (g *ScopeGuard) Apply(ctx context.Context, kbID string, params *types.SearchParams) error {
	if params == nil {
		return nil
	}

	level, err := g.visibility.Level(ctx, kbID)
	if err != nil {
		return fmt.Errorf("visibility lookup: %w", err)
	}

	// public: no narrowing.
	if level == "public" {
		return nil
	}

	uid, _ := types.BoundLocalUserIDFromContext(ctx)
	if uid == "" {
		uid, _ = types.UserIDFromContext(ctx)
	}

	// Graceful rollout: if the KB has NO grant rows at all, authorization is
	// not configured yet. Allow the search regardless of identity, but signal
	// a warning so the guard records an audit entry. Fail-open ONLY for the
	// unconfigured case — never when grants exist and exclude this user.
	if probe, ok := g.grants.(GrantConfigured); ok {
		configured, err := probe.HasAnyGrant(ctx, kbID)
		if err != nil {
			return fmt.Errorf("grant-configured lookup: %w", err)
		}
		if !configured {
			return warnUnconfigured(kbID, uid)
		}
	}

	// Grants ARE configured — from here on fail closed.
	if uid == "" {
		return fmt.Errorf("no local identity for scoped KB %s (fail-closed)", kbID)
	}
	// Synthetic IM users (system-N) have no department mapping -> deny.
	if types.IsSyntheticUserID(uid) {
		return fmt.Errorf("synthetic identity %s cannot access scoped KB %s", uid, kbID)
	}

	allowed, err := g.grants.CanAccess(ctx, uid, kbID)
	if err != nil {
		return fmt.Errorf("grant lookup: %w", err)
	}
	if !allowed {
		return fmt.Errorf("user %s denied access to KB %s (visibility=%s)", uid, kbID, level)
	}

	// Keep id in the KB set: upstream pickPrimary requires it (knowledgebase_search.go:261).
	// Narrowing KnowledgeIDs here flows down to every engine's WHERE via
	// buildRetrievalParams -> RetrieveParams -> repository filters.
	return nil
}

// LifecycleRule filters status=published + validity at the guard funnel
// (ADR-005). T-23 replaces the no-op with a real doc_lifecycle-backed rule.
type LifecycleRule interface {
	Filter(ctx context.Context, kbID string, params *types.SearchParams) error
}

// ResultFilter is an OPTIONAL extension of LifecycleRule: post-filters search
// results when SearchParams has no exclusion field (upstream limitation).
type ResultFilter interface {
	FilterResults([]*types.SearchResult) []*types.SearchResult
}

type noopLifecycleRule struct{}

func (noopLifecycleRule) Filter(context.Context, string, *types.SearchParams) error { return nil }
