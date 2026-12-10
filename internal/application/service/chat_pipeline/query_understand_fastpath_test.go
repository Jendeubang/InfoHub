package chatpipeline

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/extension/imintent"
	"github.com/Tencent/WeKnora/internal/types"
)

func TestPluginQueryUnderstand_FastPathSkipsLLMAndRetrievalForArithmeticAndGreeting(t *testing.T) {
	cfg := &config.Config{
		Conversation: &config.ConversationConfig{
			IntentSystemPrompts: map[string]string{
				"greeting": "greeting-prompt",
				"chitchat": "chitchat-prompt",
			},
		},
	}
	// modelService 传 nil：若走快路成功，绝不应触发任何模型调用（零 Token）。
	plugin := &PluginQueryUnderstand{config: cfg}

	cases := []struct {
		query      string
		wantIntent types.QueryIntent
		wantPrompt string
	}{
		{query: "1+1等于几", wantIntent: types.IntentChitchat, wantPrompt: "chitchat-prompt"},
		{query: "1+1等于几？", wantIntent: types.IntentChitchat, wantPrompt: "chitchat-prompt"},
		{query: "你好", wantIntent: types.IntentGreeting, wantPrompt: "greeting-prompt"},
		{query: "你是谁", wantIntent: types.IntentChitchat, wantPrompt: "chitchat-prompt"},
	}

	for _, tc := range cases {
		cm := &types.ChatManage{
			PipelineRequest: types.PipelineRequest{
				SessionID:     "sess-fast-" + tc.query,
				Query:         tc.query,
				EnableRewrite: true,
			},
		}
		nextCalled := false
		if err := plugin.OnEvent(context.Background(), types.QUERY_UNDERSTAND, cm, func() *PluginError {
			nextCalled = true
			return nil
		}); err != nil {
			t.Fatalf("OnEvent(%q) unexpected error: %v", tc.query, err)
		}
		if !nextCalled {
			t.Fatalf("OnEvent(%q) did not call next()", tc.query)
		}
		if cm.Intent != tc.wantIntent {
			t.Fatalf("OnEvent(%q) intent = %q, want %q", tc.query, cm.Intent, tc.wantIntent)
		}
		if cm.NeedsRetrieval() {
			t.Fatalf("OnEvent(%q) NeedsRetrieval() = true, want false", tc.query)
		}
		if cm.SystemPromptOverride != tc.wantPrompt {
			t.Fatalf("OnEvent(%q) SystemPromptOverride = %q, want %q", tc.query, cm.SystemPromptOverride, tc.wantPrompt)
		}
		if !imintent.NonKBAttempt(cm.SessionID) {
			t.Fatalf("OnEvent(%q) expected imintent.NonKBAttempt=true", tc.query)
		}
	}
}
