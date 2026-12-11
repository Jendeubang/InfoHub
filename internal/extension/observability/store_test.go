package observability

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestStoreAggregatesTraceAndCost(t *testing.T) {
	store := NewStore()
	ctx := types.WithSessionID(context.Background(), "session-1")
	store.SetPrice("model-a", Price{InputCNY: 0.01, OutputCNY: 0.02})

	store.Record(ctx, "Search", "input", map[string]interface{}{
		"session_id": "session-1",
		"kb_ids":     []string{"kb-1"},
		"chat_model": "model-a",
	})
	store.RecordUsage(ctx, "model-a", "model-a", types.TokenUsage{PromptTokens: 1000, CompletionTokens: 500})
	store.Finish(ctx)

	traces := store.Snapshots(10)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	trace := traces[0]
	if trace.PromptTok != 1000 || trace.CompleteTok != 500 {
		t.Fatalf("tokens = %d/%d, want 1000/500", trace.PromptTok, trace.CompleteTok)
	}
	if trace.CostCNY != 0.02 {
		t.Fatalf("cost = %v, want 0.02", trace.CostCNY)
	}
	if trace.Status != "completed" {
		t.Fatalf("status = %q, want completed", trace.Status)
	}
	if len(trace.Models) != 1 || trace.Models[0] != "model-a" {
		t.Fatalf("models = %v, want [model-a]", trace.Models)
	}
	if len(trace.KBIDs) != 1 || trace.KBIDs[0] != "kb-1" {
		t.Fatalf("kb_ids = %v, want [kb-1]", trace.KBIDs)
	}

	summary := store.Summary()
	if summary.Traces != 1 || summary.PromptTokens != 1000 || summary.CompletionTokens != 500 {
		t.Fatalf("summary = %+v", summary)
	}
	if summary.ByModel["model-a"].CostCNY != 0.02 {
		t.Fatalf("model summary = %+v", summary.ByModel["model-a"])
	}
	if summary.ByKB["kb-1"].Traces != 1 {
		t.Fatalf("kb summary = %+v", summary.ByKB["kb-1"])
	}
}

func TestStoreDoesNotCreateTraceOnFinishOnly(t *testing.T) {
	store := NewStore()
	ctx := types.WithSessionID(context.Background(), "session-empty")
	store.Finish(ctx)
	if got := len(store.Snapshots(10)); got != 0 {
		t.Fatalf("traces = %d, want 0", got)
	}
}

func TestFinishSessionClosesIMTraceWithoutCreatingMissingOnes(t *testing.T) {
	store := NewStore()
	ctx := context.Background() // IM workers have no HTTP request/session context
	store.Record(ctx, "Search", "input", map[string]interface{}{
		"session_id": "im-session-1",
	})

	traces := store.Snapshots(10)
	if len(traces) != 1 || traces[0].Status != "running" {
		t.Fatalf("before finish: %+v", traces)
	}

	store.FinishSession(ctx, "im-session-1")
	traces = store.Snapshots(10)
	if len(traces) != 1 || traces[0].Status != "completed" || traces[0].EndedAt.IsZero() {
		t.Fatalf("after finish: %+v", traces)
	}

	// A duplicate or unknown session must not create another trace.
	store.FinishSession(ctx, "im-session-1")
	store.FinishSession(ctx, "unknown")
	if got := len(store.Snapshots(10)); got != 1 {
		t.Fatalf("traces after duplicate/unknown finish = %d, want 1", got)
	}
}

func TestFinishSessionKeepsFailedStatus(t *testing.T) {
	store := NewStore()
	ctx := context.Background()
	store.Record(ctx, "Search", "error", map[string]interface{}{
		"session_id": "im-session-failed",
		"error":      "qa failed",
	})
	store.FinishSession(ctx, "im-session-failed")
	if got := store.Snapshots(1)[0].Status; got != "failed" {
		t.Fatalf("status = %q, want failed", got)
	}
}

func TestParsePrices(t *testing.T) {
	prices := ParsePrices("model-a=0.01:0.02, model-b=1:2")
	if prices["model-a"].InputCNY != 0.01 || prices["model-a"].OutputCNY != 0.02 {
		t.Fatalf("model-a = %+v", prices["model-a"])
	}
	if prices["model-b"].InputCNY != 1 || prices["model-b"].OutputCNY != 2 {
		t.Fatalf("model-b = %+v", prices["model-b"])
	}
}

func TestTenantIsolationAndMultiTurnRequestID(t *testing.T) {
	store := NewStore()
	ctx1 := context.WithValue(context.WithValue(types.WithSessionID(context.Background(), "same-sess"), types.RequestIDContextKey, "req-1"), types.TenantIDContextKey, uint64(101))
	ctx2 := context.WithValue(context.WithValue(types.WithSessionID(context.Background(), "same-sess"), types.RequestIDContextKey, "req-2"), types.TenantIDContextKey, uint64(101))
	ctxOther := context.WithValue(context.WithValue(types.WithSessionID(context.Background(), "other-sess"), types.RequestIDContextKey, "req-3"), types.TenantIDContextKey, uint64(202))

	store.Record(ctx1, "Search", "input", map[string]interface{}{"session_id": "same-sess", "chat_model": "m1"})
	store.Record(ctx2, "Search", "input", map[string]interface{}{"session_id": "same-sess", "chat_model": "m1"})
	store.Record(ctxOther, "Search", "input", map[string]interface{}{"session_id": "other-sess", "chat_model": "m2"})

	// 同会话多轮请求使用不同 RequestID 时必须生成两条独立 trace，不互相覆盖。
	t101 := store.SnapshotsForTenant(101, 10)
	if len(t101) != 2 {
		t.Fatalf("tenant 101 traces = %d, want 2", len(t101))
	}
	t202 := store.SnapshotsForTenant(202, 10)
	if len(t202) != 1 {
		t.Fatalf("tenant 202 traces = %d, want 1", len(t202))
	}
	sum101 := store.SummaryForTenant(101, 30)
	if sum101.Traces != 2 || sum101.ByModel["m2"].Traces != 0 {
		t.Fatalf("tenant 101 summary leaked other tenant: %+v", sum101)
	}
}

func TestTruncateRunesUTF8Safe(t *testing.T) {
	zh := "中"
	long := ""
	for i := 0; i < 600; i++ {
		long += zh
	}
	out := truncateRunes(long, 500)
	if len([]rune(out)) != 501 {
		t.Fatalf("rune len = %d, want 501", len([]rune(out)))
	}
}

func TestDefaultPricesPrefixAndIncrementalMultiModelCost(t *testing.T) {
	store := NewStore()
	ctx := types.WithSessionID(context.Background(), "multi-model-session")

	// 改写阶段用 deepseek-v4.1-flash (0.001/1K in, 0.002/1K out)
	store.RecordUsage(ctx, "deepseek-v4.1-flash", "id-ds", types.TokenUsage{PromptTokens: 1000, CompletionTokens: 500})
	// 生成阶段用 kimi-k3.1-pro (0.004/1K in, 0.016/1K out)
	store.RecordUsage(ctx, "kimi-k3.1-pro", "id-kimi", types.TokenUsage{PromptTokens: 2000, CompletionTokens: 500})
	// 本地模型应为 0 费用
	store.RecordUsage(ctx, "qwen3:4b", "id-local", types.TokenUsage{PromptTokens: 1000, CompletionTokens: 500})

	traces := store.Snapshots(10)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	got := traces[0]
	if got.PromptTok != 4000 || got.CompleteTok != 1500 {
		t.Fatalf("tokens = %d/%d, want 4000/1500", got.PromptTok, got.CompleteTok)
	}
	// deepseek: 0.001 + 0.001 = 0.002; kimi: 0.008 + 0.008 = 0.016; total = 0.018
	if diff := got.CostCNY - 0.018; diff < -1e-9 || diff > 1e-9 {
		t.Fatalf("cost = %v, want 0.018", got.CostCNY)
	}
}
