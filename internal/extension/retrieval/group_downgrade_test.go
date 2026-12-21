package retrieval

import (
	"context"
	"errors"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

type stubVisSens struct {
	vis  map[string]string
	sens map[string]string
}

func (s stubVisSens) Level(_ context.Context, kbID string) (string, error) {
	if v, ok := s.vis[kbID]; ok {
		return v, nil
	}
	return "dept", nil
}

func (s stubVisSens) Sensitivity(_ context.Context, kbID string) (string, error) {
	if v, ok := s.sens[kbID]; ok {
		return v, nil
	}
	return string(types.SensitivityInternal), nil
}

type allowAllGrant struct{}

func (allowAllGrant) CanAccess(_ context.Context, _, _ string) (bool, error) { return true, nil }

func TestScopeGuard_GroupChatDowngrade(t *testing.T) {
	vis := stubVisSens{
		vis: map[string]string{
			"kb-public-internal":  "public",
			"kb-public-sensitive": "public",
			"kb-dept-finance":     "dept",
			"kb-whitelist-exec":   "whitelist",
		},
		sens: map[string]string{
			"kb-public-internal":  string(types.SensitivityInternal),
			"kb-public-sensitive": string(types.SensitivitySensitive),
			"kb-dept-finance":     string(types.SensitivitySensitive),
			"kb-whitelist-exec":   string(types.SensitivityRestricted),
		},
	}
	guard := NewScopeGuard(vis, allowAllGrant{})

	// 即使调用方是系统管理员 + 已授权，在群聊场景下也必须强制防串密降级。
	groupCtx := types.WithIMGroupChat(context.Background(), "wr-all-hands")
	groupCtx = context.WithValue(groupCtx, types.SystemAdminContextKey, true)
	groupCtx = types.WithBoundLocalUserID(groupCtx, "boss-001")

	if err := guard.Apply(groupCtx, "kb-public-internal", &types.SearchParams{}); err != nil {
		t.Fatalf("expected public+INTERNAL KB allowed in group chat, got %v", err)
	}

	for _, blockedKB := range []string{"kb-dept-finance", "kb-whitelist-exec", "kb-public-sensitive"} {
		err := guard.Apply(groupCtx, blockedKB, &types.SearchParams{})
		if err == nil {
			t.Fatalf("expected %s to be blocked in group chat, got nil", blockedKB)
		}
		var gd *GroupDowngradeError
		if !errors.As(err, &gd) {
			t.Fatalf("expected GroupDowngradeError for %s, got %T: %v", blockedKB, err, err)
		}
	}

	// 同一个人在私聊场景下（非群聊）仍可正常访问部门库与涉密库。
	dmCtx := types.WithBoundLocalUserID(context.Background(), "boss-001")
	dmCtx = context.WithValue(dmCtx, types.SystemAdminContextKey, true)
	for _, kb := range []string{"kb-dept-finance", "kb-whitelist-exec", "kb-public-sensitive"} {
		if err := guard.Apply(dmCtx, kb, &types.SearchParams{}); err != nil {
			t.Fatalf("expected %s allowed in DM for authorized user, got %v", kb, err)
		}
	}
}

func TestPermissionState_MarkGroupDowngraded(t *testing.T) {
	ctx := WithPermissionState(context.Background())
	if PermissionDenied(ctx) || GroupDowngraded(ctx) {
		t.Fatal("fresh permission state must be false")
	}
	MarkGroupDowngraded(ctx, "kb-dept-finance")
	if !PermissionDenied(ctx) {
		t.Fatal("MarkGroupDowngraded should also set PermissionDenied=true")
	}
	if !GroupDowngraded(ctx) {
		t.Fatal("GroupDowngraded should be true after MarkGroupDowngraded")
	}
}
