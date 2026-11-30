package retrieval

import (
	"context"
	"reflect"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type fakeVisibilityLookup map[string]string

func (f fakeVisibilityLookup) Level(_ context.Context, kbID string) (string, error) {
	return f[kbID], nil
}

type fakeGrantLookup map[string]bool

func (f fakeGrantLookup) HasAnyGrant(_ context.Context, _ string) (bool, error) {
	return true, nil
}

func (f fakeGrantLookup) CanAccess(_ context.Context, _, kbID string) (bool, error) {
	return f[kbID], nil
}

type fakeLifecycleRule struct{}

func (fakeLifecycleRule) Filter(_ context.Context, _ string, _ *types.SearchParams) (map[string]bool, error) {
	return nil, nil
}

type fakeKnowledgeBaseService struct {
	interfaces.KnowledgeBaseService
	gotPrimary string
	gotParams  types.SearchParams
}

func (f *fakeKnowledgeBaseService) HybridSearch(
	_ context.Context, primary string, params types.SearchParams,
) ([]*types.SearchResult, error) {
	f.gotPrimary = primary
	f.gotParams = params
	return []*types.SearchResult{}, nil
}

func TestGuardFiltersEveryKBInMultiKBSearch(t *testing.T) {
	inner := &fakeKnowledgeBaseService{}
	guard := NewGuardService(
		inner,
		NewScopeGuard(
			fakeVisibilityLookup{"kb-prod": "dept", "kb-ceo": "dept"},
			fakeGrantLookup{"kb-prod": true, "kb-ceo": false},
		),
		nil,
	)
	guard.SetLifecycleRule(fakeLifecycleRule{})

	ctx := WithPermissionState(context.WithValue(context.Background(), types.UserIDContextKey, "user-1"))
	params := types.SearchParams{KnowledgeBaseIDs: []string{"kb-prod", "kb-ceo"}}

	if _, err := guard.HybridSearch(ctx, "kb-prod", params); err != nil {
		t.Fatalf("HybridSearch returned error: %v", err)
	}
	if !reflect.DeepEqual(inner.gotParams.KnowledgeBaseIDs, []string{"kb-prod"}) {
		t.Fatalf("scope = %v, want [kb-prod]", inner.gotParams.KnowledgeBaseIDs)
	}
	if inner.gotPrimary != "kb-prod" {
		t.Fatalf("primary = %q, want kb-prod", inner.gotPrimary)
	}
	if !PermissionDenied(ctx) {
		t.Fatal("permission denial not recorded in request state")
	}
}

func TestGuardMovesPrimaryToAllowedKB(t *testing.T) {
	inner := &fakeKnowledgeBaseService{}
	guard := NewGuardService(
		inner,
		NewScopeGuard(
			fakeVisibilityLookup{"kb-prod": "dept", "kb-ceo": "dept"},
			fakeGrantLookup{"kb-prod": false, "kb-ceo": true},
		),
		nil,
	)
	guard.SetLifecycleRule(fakeLifecycleRule{})

	ctx := WithPermissionState(context.WithValue(context.Background(), types.UserIDContextKey, "user-1"))
	params := types.SearchParams{KnowledgeBaseIDs: []string{"kb-prod", "kb-ceo"}}

	if _, err := guard.HybridSearch(ctx, "kb-prod", params); err != nil {
		t.Fatalf("HybridSearch returned error: %v", err)
	}
	if !reflect.DeepEqual(inner.gotParams.KnowledgeBaseIDs, []string{"kb-ceo"}) {
		t.Fatalf("scope = %v, want [kb-ceo]", inner.gotParams.KnowledgeBaseIDs)
	}
	if inner.gotPrimary != "kb-ceo" {
		t.Fatalf("primary = %q, want kb-ceo", inner.gotPrimary)
	}
	if !PermissionDenied(ctx) {
		t.Fatal("permission denial not recorded in request state")
	}
}
