package chat

import (
	"context"

	"github.com/Tencent/WeKnora/internal/extension/observability"
	"github.com/Tencent/WeKnora/internal/types"
)

// observabilityChat 统一拦截所有 Chat / ChatStream 调用（含意图改写、知识库问答、
// 模型兜底与 Agent 推理），自动将真实 Token 用量上报给系统监控，避免调用点遗漏或重复计费。
type observabilityChat struct {
	inner Chat
}

func (o *observabilityChat) GetModelName() string { return o.inner.GetModelName() }
func (o *observabilityChat) GetModelID() string   { return o.inner.GetModelID() }

func (o *observabilityChat) Chat(ctx context.Context, messages []Message, opts *ChatOptions) (*types.ChatResponse, error) {
	resp, err := o.inner.Chat(ctx, messages, opts)
	if err == nil && resp != nil && (resp.Usage.PromptTokens > 0 || resp.Usage.CompletionTokens > 0) {
		observability.RecordModelUsage(ctx, o.inner.GetModelName(), o.inner.GetModelID(), resp.Usage)
	}
	return resp, err
}

func (o *observabilityChat) ChatStream(ctx context.Context, messages []Message, opts *ChatOptions) (<-chan types.StreamResponse, error) {
	ch, err := o.inner.ChatStream(ctx, messages, opts)
	if err != nil || ch == nil {
		return ch, err
	}

	wrapped := make(chan types.StreamResponse)
	go func() {
		defer close(wrapped)
		var lastUsage *types.TokenUsage
		for resp := range ch {
			if resp.Usage != nil && (resp.Usage.PromptTokens > 0 || resp.Usage.CompletionTokens > 0) {
				u := *resp.Usage
				lastUsage = &u
			}
			wrapped <- resp
		}
		if lastUsage != nil {
			observability.RecordModelUsage(ctx, o.inner.GetModelName(), o.inner.GetModelID(), *lastUsage)
		}
	}()
	return wrapped, nil
}

func wrapChatObservability(c Chat, err error) (Chat, error) {
	if err != nil || c == nil {
		return c, err
	}
	return &observabilityChat{inner: c}, nil
}
