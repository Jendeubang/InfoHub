package retrieval

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// 本文件是可见性权限回归矩阵的可执行部分。全部使用内存 fake，不依赖真实
// 数据库、外部服务或网络；覆盖 public/dept/whitelist 三种级别、未配置授权
// 的 fail-open、多 KB 收窄以及请求级 PermissionState 标记。

// ---------- 测试专用 fake（与 guard_multi_kb_test.go 中的 fake 不重名） ----------

type matrixVisibility map[string]string

func (m matrixVisibility) Level(_ context.Context, kbID string) (string, error) {
	return m[kbID], nil
}

// matrixGrant 以 KB 为粒度模拟部门授权判定。
// allowed: kbID -> 当前用户是否有权；configured: kbID -> 是否存在任何授权记录。
type matrixGrant struct {
	allowed    map[string]bool
	configured map[string]bool
}

func (m matrixGrant) HasAnyGrant(_ context.Context, kbID string) (bool, error) {
	if m.configured == nil {
		return true, nil
	}
	if v, ok := m.configured[kbID]; ok {
		return v, nil
	}
	return true, nil
}

func (m matrixGrant) CanAccess(_ context.Context, _, kbID string) (bool, error) {
	return m.allowed[kbID], nil
}

// matrixWhitelist 在 GrantLookup 层模拟 kb_whitelist_entry 的语义：
// 用户显式命中，或用户所属部门命中白名单，均视为有权。
type matrixWhitelist struct {
	users map[string]map[string]bool // kbID -> 白名单用户集合
	depts map[string]map[int64]bool  // kbID -> 白名单部门集合
	// userDepts 模拟 user_dept_map：用户 -> 部门 ID 列表。
	userDepts map[string][]int64
}

func (m matrixWhitelist) HasAnyGrant(_ context.Context, kbID string) (bool, error) {
	return len(m.users[kbID]) > 0 || len(m.depts[kbID]) > 0, nil
}

func (m matrixWhitelist) CanAccess(_ context.Context, userID, kbID string) (bool, error) {
	if m.users[kbID][userID] {
		return true, nil
	}
	for _, dept := range m.userDepts[userID] {
		if m.depts[kbID][dept] {
			return true, nil
		}
	}
	return false, nil
}

// matrixPanicGrant 用于断言 public KB 完全不触发授权查询。
type matrixPanicGrant struct{}

func (matrixPanicGrant) HasAnyGrant(context.Context, string) (bool, error) {
	panic("grant lookup must not run for a public KB")
}
func (matrixPanicGrant) CanAccess(context.Context, string, string) (bool, error) {
	panic("grant lookup must not run for a public KB")
}

type matrixLifecycle struct{}

func (matrixLifecycle) Filter(context.Context, string, *types.SearchParams) (map[string]bool, error) {
	return nil, nil
}

type matrixKBService struct {
	interfaces.KnowledgeBaseService
	called     bool
	primary    string
	params     types.SearchParams
	withRerank bool
}

func (m *matrixKBService) HybridSearch(
	_ context.Context, primary string, params types.SearchParams,
) ([]*types.SearchResult, error) {
	m.called = true
	m.primary = primary
	m.params = params
	return []*types.SearchResult{{ID: "chunk-1"}}, nil
}

func (m *matrixKBService) HybridSearchWithRerank(
	_ context.Context, primary string, params types.SearchParams,
) (*types.RetrievalResult, error) {
	m.withRerank = true
	m.called = true
	m.primary = primary
	m.params = params
	return &types.RetrievalResult{Results: []*types.SearchResult{{ID: "chunk-1"}}}, nil
}

type matrixAudit struct {
	interfaces.AuditLogService
	entries []*types.AuditLog
}

func (m *matrixAudit) Log(_ context.Context, entry *types.AuditLog) error {
	m.entries = append(m.entries, entry)
	return nil
}

func matrixCtx(userID string) context.Context {
	ctx := context.WithValue(context.Background(), types.UserIDContextKey, userID)
	return WithPermissionState(ctx)
}

func newMatrixGuard(inner interfaces.KnowledgeBaseService, v VisibilityLookup, g GrantLookup, audit interfaces.AuditLogService) *GuardService {
	guard := NewGuardService(inner, NewScopeGuard(v, g), audit)
	guard.SetLifecycleRule(matrixLifecycle{})
	return guard
}

// ---------- ScopeGuard.Apply 级别：逐级别 / 身份判定 ----------

func TestPermissionMatrixScopeVisibility(t *testing.T) {
	whitelist := matrixWhitelist{
		users: map[string]map[string]bool{
			"kb": {"alice": true},
		},
		depts: map[string]map[int64]bool{
			"kb": {10: true},
		},
		userDepts: map[string][]int64{
			"alice": {20},
			"bob":   {30},
			"carol": {10}, // 命中白名单部门
			"dave":  {99},
		},
	}

	cases := []struct {
		name      string
		level     matrixVisibility
		grant     GrantLookup
		userID    string
		wantWarn  bool
		wantError bool
	}{
		{
			name:   "public 放行且不查询授权",
			level:  matrixVisibility{"kb": "public"},
			grant:  matrixPanicGrant{},
			userID: "nobody",
		},
		{
			name:   "dept 有权",
			level:  matrixVisibility{"kb": "dept"},
			grant:  matrixGrant{allowed: map[string]bool{"kb": true}},
			userID: "alice",
		},
		{
			name:      "dept 无权",
			level:     matrixVisibility{"kb": "dept"},
			grant:     matrixGrant{allowed: map[string]bool{"kb": false}},
			userID:    "alice",
			wantError: true,
		},
		{
			name:   "whitelist 用户命中",
			level:  matrixVisibility{"kb": "whitelist"},
			grant:  whitelist,
			userID: "alice",
		},
		{
			name:   "whitelist 部门命中",
			level:  matrixVisibility{"kb": "whitelist"},
			grant:  whitelist,
			userID: "carol",
		},
		{
			name:      "whitelist 用户与部门均未命中",
			level:     matrixVisibility{"kb": "whitelist"},
			grant:     whitelist,
			userID:    "bob",
			wantError: true,
		},
		{
			name:      "whitelist 空白名单严格 fail-closed（绝不 warning 放行）",
			level:     matrixVisibility{"kb": "whitelist"},
			grant:     matrixGrant{allowed: map[string]bool{}, configured: map[string]bool{"kb": false}},
			userID:    "alice",
			wantError: true,
		},
		{
			name:      "未配置授权默认 fail-closed",
			level:     matrixVisibility{"kb": "dept"},
			grant:     matrixGrant{allowed: map[string]bool{}, configured: map[string]bool{"kb": false}},
			userID:    "alice",
			wantError: true,
		},
		{
			name:      "已配置授权但无身份 fail-closed",
			level:     matrixVisibility{"kb": "dept"},
			grant:     matrixGrant{allowed: map[string]bool{"kb": true}},
			userID:    "",
			wantError: true,
		},
		{
			name:      "已配置授权但为合成身份 fail-closed",
			level:     matrixVisibility{"kb": "dept"},
			grant:     matrixGrant{allowed: map[string]bool{"kb": true}},
			userID:    "system-7",
			wantError: true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			scope := NewScopeGuard(c.level, c.grant)
			ctx := matrixCtx(c.userID)
			err := scope.Apply(ctx, "kb", &types.SearchParams{})
			if c.wantError || c.wantWarn {
				if err == nil {
					t.Fatalf("Apply() = nil, want an error (wantWarn=%v)", c.wantWarn)
				}
				_, isWarning := err.(*Warning)
				if c.wantWarn != isWarning {
					t.Fatalf("Apply() error = %T (%v), wantWarning=%v", err, err, c.wantWarn)
				}
				return
			}
			if err != nil {
				t.Fatalf("Apply() = %v, want nil", err)
			}
		})
	}

	t.Run("显式开启过渡环境变量时未配置 dept 授权 warning 放行", func(t *testing.T) {
		t.Setenv("INFOHUB_ALLOW_UNCONFIGURED_DEPT_KB", "true")
		scope := NewScopeGuard(matrixVisibility{"kb": "dept"}, matrixGrant{allowed: map[string]bool{}, configured: map[string]bool{"kb": false}})
		err := scope.Apply(matrixCtx("alice"), "kb", &types.SearchParams{})
		if _, isWarning := err.(*Warning); !isWarning {
			t.Fatalf("Apply() error = %T (%v), want *Warning", err, err)
		}
	})
}

// ---------- GuardService 端到端：放行 / 拒绝 / 收窄 / 审计 ----------

func TestPermissionMatrixGuardPublicAllowed(t *testing.T) {
	inner := &matrixKBService{}
	guard := newMatrixGuard(inner, matrixVisibility{"kb-public": "public"}, matrixGrant{}, nil)
	ctx := matrixCtx("alice")

	results, err := guard.HybridSearch(ctx, "kb-public", types.SearchParams{KnowledgeBaseIDs: []string{"kb-public"}})
	if err != nil {
		t.Fatalf("HybridSearch() error = %v", err)
	}
	if !inner.called {
		t.Fatal("inner HybridSearch was not called for a public KB")
	}
	if !reflect.DeepEqual(inner.params.KnowledgeBaseIDs, []string{"kb-public"}) {
		t.Fatalf("scope = %v, want [kb-public]", inner.params.KnowledgeBaseIDs)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1", len(results))
	}
	if PermissionDenied(ctx) {
		t.Fatal("public KB must not mark permission denied")
	}
}

func TestPermissionMatrixGuardDepartmentDenied(t *testing.T) {
	inner := &matrixKBService{}
	guard := newMatrixGuard(
		inner,
		matrixVisibility{"kb-secret": "dept"},
		matrixGrant{allowed: map[string]bool{"kb-secret": false}},
		nil,
	)
	ctx := matrixCtx("alice")

	results, err := guard.HybridSearch(ctx, "kb-secret", types.SearchParams{KnowledgeBaseIDs: []string{"kb-secret"}})
	if err != nil {
		t.Fatalf("HybridSearch() error = %v", err)
	}
	if inner.called {
		t.Fatal("inner HybridSearch must not be called for a denied KB")
	}
	if len(results) != 0 {
		t.Fatalf("results = %d, want 0 for a denied KB", len(results))
	}
	if !PermissionDenied(ctx) {
		t.Fatal("request state must record the denial")
	}
}

func TestPermissionMatrixGuardWhitelistAllowed(t *testing.T) {
	whitelist := matrixWhitelist{
		users:     map[string]map[string]bool{"kb-wl": {"alice": true}},
		depts:     map[string]map[int64]bool{"kb-wl": {10: true}},
		userDepts: map[string][]int64{"carol": {10}},
	}
	for _, userID := range []string{"alice", "carol"} {
		t.Run(userID, func(t *testing.T) {
			inner := &matrixKBService{}
			guard := newMatrixGuard(inner, matrixVisibility{"kb-wl": "whitelist"}, whitelist, nil)
			ctx := matrixCtx(userID)

			if _, err := guard.HybridSearch(ctx, "kb-wl", types.SearchParams{KnowledgeBaseIDs: []string{"kb-wl"}}); err != nil {
				t.Fatalf("HybridSearch() error = %v", err)
			}
			if !inner.called {
				t.Fatal("inner HybridSearch was not called for a whitelisted user")
			}
			if PermissionDenied(ctx) {
				t.Fatal("whitelisted user must not be marked denied")
			}
		})
	}
}

func TestPermissionMatrixGuardUnconfiguredGrantsWarnAndAllow(t *testing.T) {
	t.Setenv("INFOHUB_ALLOW_UNCONFIGURED_DEPT_KB", "true")
	inner := &matrixKBService{}
	audit := &matrixAudit{}
	guard := newMatrixGuard(
		inner,
		matrixVisibility{"kb-new": "dept"},
		matrixGrant{allowed: map[string]bool{}, configured: map[string]bool{"kb-new": false}},
		audit,
	)
	ctx := matrixCtx("alice")

	if _, err := guard.HybridSearch(ctx, "kb-new", types.SearchParams{KnowledgeBaseIDs: []string{"kb-new"}}); err != nil {
		t.Fatalf("HybridSearch() error = %v", err)
	}
	if !inner.called {
		t.Fatal("unconfigured grants must fail open and still call the inner search")
	}
	if PermissionDenied(ctx) {
		t.Fatal("warning path must not mark permission denied")
	}
	if len(audit.entries) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(audit.entries))
	}
	if audit.entries[0].Action != types.AuditAction("retrieval.guard_warning") {
		t.Fatalf("audit action = %q, want retrieval.guard_warning", audit.entries[0].Action)
	}
	if audit.entries[0].Outcome != types.AuditOutcome("success") {
		t.Fatalf("audit outcome = %q, want success", audit.entries[0].Outcome)
	}
}

func TestPermissionMatrixGuardDenyAlsoAudits(t *testing.T) {
	inner := &matrixKBService{}
	audit := &matrixAudit{}
	guard := newMatrixGuard(
		inner,
		matrixVisibility{"kb-secret": "dept"},
		matrixGrant{allowed: map[string]bool{"kb-secret": false}},
		audit,
	)
	ctx := matrixCtx("alice")

	if _, err := guard.HybridSearch(ctx, "kb-secret", types.SearchParams{KnowledgeBaseIDs: []string{"kb-secret"}}); err != nil {
		t.Fatalf("HybridSearch() error = %v", err)
	}
	if len(audit.entries) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(audit.entries))
	}
	if audit.entries[0].Action != types.AuditAction("retrieval.access_denied") {
		t.Fatalf("audit action = %q, want retrieval.access_denied", audit.entries[0].Action)
	}
	if audit.entries[0].Outcome != types.AuditOutcome("failure") {
		t.Fatalf("audit outcome = %q, want failure", audit.entries[0].Outcome)
	}
}

// ---------- 多 KB：部分无权剔除 / 全部无权返回空 ----------

func TestPermissionMatrixMultiKBPartialDenial(t *testing.T) {
	inner := &matrixKBService{}
	guard := newMatrixGuard(
		inner,
		matrixVisibility{"kb-prod": "dept", "kb-ceo": "dept", "kb-public": "public"},
		matrixGrant{allowed: map[string]bool{
			"kb-prod": true, "kb-ceo": false, "kb-public": true,
		}},
		nil,
	)
	ctx := matrixCtx("alice")

	_, err := guard.HybridSearch(ctx, "kb-prod", types.SearchParams{
		KnowledgeBaseIDs: []string{"kb-prod", "kb-ceo", "kb-public"},
	})
	if err != nil {
		t.Fatalf("HybridSearch() error = %v", err)
	}
	if !inner.called {
		t.Fatal("inner HybridSearch should be called when at least one KB is allowed")
	}
	want := []string{"kb-prod", "kb-public"}
	if !reflect.DeepEqual(inner.params.KnowledgeBaseIDs, want) {
		t.Fatalf("scope = %v, want %v", inner.params.KnowledgeBaseIDs, want)
	}
	if inner.primary != "kb-prod" {
		t.Fatalf("primary = %q, want kb-prod", inner.primary)
	}
	if !PermissionDenied(ctx) {
		t.Fatal("partial denial must be recorded in request state")
	}
}

func TestPermissionMatrixMultiKBAllDenied(t *testing.T) {
	inner := &matrixKBService{}
	guard := newMatrixGuard(
		inner,
		matrixVisibility{"kb-a": "dept", "kb-b": "dept"},
		matrixGrant{allowed: map[string]bool{"kb-a": false, "kb-b": false}},
		nil,
	)
	ctx := matrixCtx("alice")

	results, err := guard.HybridSearch(ctx, "kb-a", types.SearchParams{
		KnowledgeBaseIDs: []string{"kb-a", "kb-b"},
	})
	if err != nil {
		t.Fatalf("HybridSearch() error = %v", err)
	}
	if inner.called {
		t.Fatal("inner HybridSearch must not be called when every KB is denied")
	}
	if len(results) != 0 {
		t.Fatalf("results = %d, want 0", len(results))
	}
	if !PermissionDenied(ctx) {
		t.Fatal("all-denied must be recorded in request state")
	}
}

func TestPermissionMatrixMultiKBAllDeniedWithRerank(t *testing.T) {
	inner := &matrixKBService{}
	guard := newMatrixGuard(
		inner,
		matrixVisibility{"kb-a": "dept", "kb-b": "dept"},
		matrixGrant{allowed: map[string]bool{"kb-a": false, "kb-b": false}},
		nil,
	)
	ctx := matrixCtx("alice")

	result, err := guard.HybridSearchWithRerank(ctx, "kb-a", types.SearchParams{
		KnowledgeBaseIDs: []string{"kb-a", "kb-b"},
	})
	if err != nil {
		t.Fatalf("HybridSearchWithRerank() error = %v", err)
	}
	if inner.withRerank {
		t.Fatal("inner HybridSearchWithRerank must not be called when every KB is denied")
	}
	if result == nil || len(result.Results) != 0 {
		t.Fatalf("result = %+v, want empty non-nil result", result)
	}
	if !PermissionDenied(ctx) {
		t.Fatal("all-denied must be recorded in request state")
	}
}

// 主 KB 被拒但备用 KB 有权时，primary 必须切换到有权 KB。
func TestPermissionMatrixMultiKBDeniedPrimaryMovesToAllowed(t *testing.T) {
	inner := &matrixKBService{}
	guard := newMatrixGuard(
		inner,
		matrixVisibility{"kb-prod": "dept", "kb-other": "dept"},
		matrixGrant{allowed: map[string]bool{"kb-prod": false, "kb-other": true}},
		nil,
	)
	ctx := matrixCtx("alice")

	_, err := guard.HybridSearch(ctx, "kb-prod", types.SearchParams{
		KnowledgeBaseIDs: []string{"kb-prod", "kb-other"},
	})
	if err != nil {
		t.Fatalf("HybridSearch() error = %v", err)
	}
	if inner.primary != "kb-other" {
		t.Fatalf("primary = %q, want kb-other", inner.primary)
	}
	if !reflect.DeepEqual(inner.params.KnowledgeBaseIDs, []string{"kb-other"}) {
		t.Fatalf("scope = %v, want [kb-other]", inner.params.KnowledgeBaseIDs)
	}
	if !PermissionDenied(ctx) {
		t.Fatal("denied primary must still be recorded in request state")
	}
}

// ---------- PermissionState 请求级状态 ----------

func TestPermissionMatrixPermissionState(t *testing.T) {
	t.Run("无状态时默认未拒绝", func(t *testing.T) {
		if PermissionDenied(context.Background()) {
			t.Fatal("background context must report no denial")
		}
		if PermissionDenied(nil) {
			t.Fatal("nil context must report no denial")
		}
	})

	t.Run("MarkPermissionDenied 标记并记录 kbID", func(t *testing.T) {
		ctx := WithPermissionState(context.Background())
		MarkPermissionDenied(ctx, "kb-secret")
		if !PermissionDenied(ctx) {
			t.Fatal("denial not recorded")
		}
		state, ok := ctx.Value(types.PermissionStateContextKey).(*PermissionState)
		if !ok || state == nil {
			t.Fatal("permission state missing from context")
		}
		if _, ok := state.kbIDs["kb-secret"]; !ok {
			t.Fatalf("kbIDs = %v, want kb-secret recorded", state.kbIDs)
		}
	})

	t.Run("空 kbID 仅标记拒绝不记录 ID", func(t *testing.T) {
		ctx := WithPermissionState(context.Background())
		MarkPermissionDenied(ctx, "")
		if !PermissionDenied(ctx) {
			t.Fatal("denial not recorded")
		}
		state := ctx.Value(types.PermissionStateContextKey).(*PermissionState)
		if len(state.kbIDs) != 0 {
			t.Fatalf("kbIDs = %v, want empty", state.kbIDs)
		}
	})

	t.Run("重复 WithPermissionState 复用同一状态", func(t *testing.T) {
		ctx := WithPermissionState(context.Background())
		ctx2 := WithPermissionState(ctx)
		MarkPermissionDenied(ctx2, "kb-1")
		if !PermissionDenied(ctx) {
			t.Fatal("state must be shared across WithPermissionState calls")
		}
	})

	t.Run("状态不跨请求共享", func(t *testing.T) {
		first := WithPermissionState(context.Background())
		second := WithPermissionState(context.Background())
		MarkPermissionDenied(first, "kb-1")
		if PermissionDenied(second) {
			t.Fatal("permission state leaked across requests")
		}
	})

	t.Run("统一话术与提示词保持一致", func(t *testing.T) {
		if !strings.Contains(PermissionDeniedPromptNote, PermissionDeniedReply) {
			t.Fatalf("prompt note must contain the exact unified reply %q", PermissionDeniedReply)
		}
	})
}

// 确保 fake 满足接口约束（编译期检查）。
var (
	_ GrantLookup      = matrixGrant{}
	_ GrantLookup      = matrixWhitelist{}
	_ GrantLookup      = matrixPanicGrant{}
	_ VisibilityLookup = matrixVisibility(nil)
	_ LifecycleRule    = matrixLifecycle{}
	_ error            = (*Warning)(nil)
)
