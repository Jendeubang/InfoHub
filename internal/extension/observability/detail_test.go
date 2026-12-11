package observability

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestGetTraceDetailExtractsQueryAndEnforcesTenantIsolation(t *testing.T) {
	store := NewStore()
	ctx := context.WithValue(
		context.WithValue(types.WithSessionID(context.Background(), "sess-detail-1"), types.RequestIDContextKey, "req-detail-1"),
		types.TenantIDContextKey, uint64(10000),
	)
	store.Record(ctx, "QueryUnderstand", "output", map[string]interface{}{
		"session_id":    "sess-detail-1",
		"query_preview": "昨天快速会议聊了什么？",
		"rewrite_query": "2026-12-10 快速会议 纪要 内容",
		"intent":        "kb_search",
	})

	detail, ok := store.GetTraceDetailForTenant(10000, "request-req-detail-1")
	if !ok || detail == nil {
		t.Fatal("expected trace detail found for owner tenant")
	}
	if detail.UserQuery != "昨天快速会议聊了什么？" || detail.Intent != "kb_search" {
		t.Fatalf("detail query=%q intent=%q", detail.UserQuery, detail.Intent)
	}
	if _, leaked := store.GetTraceDetailForTenant(20000, "request-req-detail-1"); leaked {
		t.Fatal("other tenant must not access trace detail")
	}
}
