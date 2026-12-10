package service

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/event"
	retrievalext "github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
)

type stubFallbackEventBus struct {
	types.EventBusInterface
	emitted []event.AgentFinalAnswerData
}

func (b *stubFallbackEventBus) Emit(_ context.Context, e types.Event) error {
	if d, ok := e.Data.(event.AgentFinalAnswerData); ok {
		b.emitted = append(b.emitted, d)
	}
	return nil
}

func TestHandleFallbackResponse_PermissionDeniedShortCircuitsBeforeModelCall(t *testing.T) {
	// modelService 故意传 nil：一旦进入 handleModelFallback 就会 panic 或降级调用模型；
	// 命中 PermissionDenied 必须直接短路下发权限拒绝文案，绝不流式吐出任何模型回答。
	svc := &sessionService{}
	bus := &stubFallbackEventBus{}

	ctx := retrievalext.WithPermissionState(context.Background())
	retrievalext.MarkPermissionDenied(ctx, "kb-ceo")

	cm := &types.ChatManage{
		PipelineRequest: types.PipelineRequest{
			SessionID:        "sess-perm-denied-fallback",
			Query:            "年度目标分解管理办法",
			FallbackStrategy: types.FallbackStrategyModel,
			FallbackPrompt:   "answer using general knowledge: {{query}}",
		},
		PipelineContext: types.PipelineContext{
			EventBus: bus,
		},
	}

	svc.handleFallbackResponse(ctx, cm)

	if cm.ChatResponse == nil || cm.ChatResponse.Content != retrievalext.PermissionDeniedReply {
		t.Fatalf("ChatResponse = %+v, want %q", cm.ChatResponse, retrievalext.PermissionDeniedReply)
	}
	if len(bus.emitted) != 1 {
		t.Fatalf("expected exactly 1 emitted event, got %d", len(bus.emitted))
	}
	if bus.emitted[0].Content != retrievalext.PermissionDeniedReply || !bus.emitted[0].Done {
		t.Fatalf("unexpected emitted payload: %+v", bus.emitted[0])
	}
}
