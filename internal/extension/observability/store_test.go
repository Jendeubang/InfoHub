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
