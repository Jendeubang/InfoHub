package chat

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/extension/observability"
	"github.com/Tencent/WeKnora/internal/types"
)

type stubUsageChat struct {
	modelName string
	modelID   string
	chatResp  *types.ChatResponse
	stream    []types.StreamResponse
}

func (s *stubUsageChat) GetModelName() string { return s.modelName }
func (s *stubUsageChat) GetModelID() string   { return s.modelID }

func (s *stubUsageChat) Chat(_ context.Context, _ []Message, _ *ChatOptions) (*types.ChatResponse, error) {
	return s.chatResp, nil
}

func (s *stubUsageChat) ChatStream(_ context.Context, _ []Message, _ *ChatOptions) (<-chan types.StreamResponse, error) {
	ch := make(chan types.StreamResponse, len(s.stream))
	for _, item := range s.stream {
		ch <- item
	}
	close(ch)
	return ch, nil
}

func TestObservabilityWrapperRecordsChatAndStreamUsageOnce(t *testing.T) {
	store := observability.NewStore()
	observability.SetDefault(store)
	defer observability.SetDefault(nil)

	stub := &stubUsageChat{
		modelName: "kimi-k3.1-pro",
		modelID:   "model-kimi-1",
		chatResp: &types.ChatResponse{
			Content: "ok",
			Usage:   types.TokenUsage{PromptTokens: 200, CompletionTokens: 50},
		},
		stream: []types.StreamResponse{
			{ResponseType: types.ResponseTypeAnswer, Content: "hello "},
			{ResponseType: types.ResponseTypeAnswer, Content: "world", Done: true},
			{
				ResponseType: types.ResponseTypeAnswer,
				Done:         true,
				Usage:        &types.TokenUsage{PromptTokens: 800, CompletionTokens: 150},
			},
		},
	}
	wrapped, err := wrapChatObservability(stub, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx := types.WithSessionID(context.Background(), "obs-wrap-session")
	if _, err := wrapped.Chat(ctx, []Message{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatal(err)
	}
	ch, err := wrapped.ChatStream(ctx, []Message{{Role: "user", Content: "hi"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}

	traces := store.Snapshots(10)
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	got := traces[0]
	if got.PromptTok != 1000 || got.CompleteTok != 200 {
		t.Fatalf("tokens = %d/%d, want 1000/200", got.PromptTok, got.CompleteTok)
	}
	if got.CostCNY <= 0 {
		t.Fatalf("expected positive cost for kimi-k3.1-pro, got %v", got.CostCNY)
	}
}
