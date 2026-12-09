package chatpipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

// 权限回归矩阵：生成阶段的系统提示词必须在（且仅在）本轮发生过可见性拒绝时
// 注入 PermissionDeniedPromptNote，避免模型把“无权访问”误答成“知识库中没有”。

func permissionNoteManage() *types.ChatManage {
	return &types.ChatManage{
		PipelineRequest: types.PipelineRequest{
			Query:         "question",
			SummaryConfig: types.SummaryConfig{Prompt: "system"},
		},
		PipelineState: types.PipelineState{UserContent: "question"},
	}
}

func TestPrepareMessagesInjectsPermissionNoteWhenDenied(t *testing.T) {
	ctx := retrieval.WithPermissionState(context.Background())
	retrieval.MarkPermissionDenied(ctx, "kb-secret")

	messages, _ := prepareMessagesWithModelContext(ctx, permissionNoteManage())
	require.NotEmpty(t, messages)
	require.Equal(t, "system", messages[0].Role)
	require.Contains(t, messages[0].Content, retrieval.PermissionDeniedPromptNote)
	// 提示词内必须带有统一话术原文，模型才可能逐字回复。
	require.True(t, strings.Contains(messages[0].Content, retrieval.PermissionDeniedReply))
}

func TestPrepareMessagesInjectsPermissionNoteWithCitations(t *testing.T) {
	// 即使有可引用的有权来源，发生拒绝时提示词仍然存在；是否采用统一话术由
	// 模型依据“是否有有权来源支撑答案”自行判断。
	manage := permissionNoteManage()
	manage.MergeResult = []*types.SearchResult{{
		ID: "chunk-1", KnowledgeID: "doc-1", KnowledgeBaseID: "kb-allowed",
		KnowledgeTitle: "Doc", Content: "evidence",
	}}
	manage.RenderedContexts = `<context id="1">evidence</context>`

	ctx := retrieval.WithPermissionState(context.Background())
	retrieval.MarkPermissionDenied(ctx, "kb-secret")

	messages, _ := prepareMessagesWithModelContext(ctx, manage)
	require.Contains(t, messages[0].Content, retrieval.PermissionDeniedPromptNote)
}

func TestPrepareMessagesOmitsPermissionNoteWhenNotDenied(t *testing.T) {
	// 注入了权限状态但没有拒绝：不应出现提示词。
	ctx := retrieval.WithPermissionState(context.Background())
	messages, _ := prepareMessagesWithModelContext(ctx, permissionNoteManage())
	require.NotContains(t, messages[0].Content, "Permission boundary note")
	require.NotContains(t, messages[0].Content, retrieval.PermissionDeniedPromptNote)
}

func TestPrepareMessagesOmitsPermissionNoteWithoutState(t *testing.T) {
	// 没有权限状态的上下文（例如未经过 guard 的入口）同样不注入。
	messages, _ := prepareMessagesWithModelContext(context.Background(), permissionNoteManage())
	require.NotContains(t, messages[0].Content, "Permission boundary note")
	require.NotContains(t, messages[0].Content, retrieval.PermissionDeniedPromptNote)
}

func TestHasHighConfidenceEvidenceFallbackWithoutRerank(t *testing.T) {
	// 未配置 Rerank 时，高置信度 MergeResult（>=0.55）仍应被判定为有效证据；弱召回（0.4）仍应拦截。
	weak := &types.ChatManage{
		PipelineState: types.PipelineState{
			MergeResult: []*types.SearchResult{{ID: "c1", Score: 0.40}},
		},
	}
	require.False(t, hasHighConfidenceEvidence(weak))

	strong := &types.ChatManage{
		PipelineState: types.PipelineState{
			MergeResult: []*types.SearchResult{{ID: "c2", Score: 0.72}},
		},
	}
	require.True(t, hasHighConfidenceEvidence(strong))
}
