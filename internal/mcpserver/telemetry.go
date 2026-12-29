package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/extension/observability"
	"github.com/Tencent/WeKnora/internal/extension/qafeedback"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
)

const lowConfidenceGapThreshold = 0.55

type mcpTelemetryStateKey struct{}

// mcpTelemetryState 在单次 MCP 工具调用上下文中回传检索涉及的知识库、查询词与命中条数，
// 供 guardTool 统一写入 observability_traces。
type mcpTelemetryState struct {
	mu          sync.Mutex
	kbIDs       []string
	query       string
	hitCount    int
	hasHitCount bool
}

func withMCPTelemetryState(ctx context.Context) (context.Context, *mcpTelemetryState) {
	st := &mcpTelemetryState{}
	return context.WithValue(ctx, mcpTelemetryStateKey{}, st), st
}

func mcpTelemetryFromContext(ctx context.Context) *mcpTelemetryState {
	st, _ := ctx.Value(mcpTelemetryStateKey{}).(*mcpTelemetryState)
	return st
}

func (st *mcpTelemetryState) setSearchInfo(query string, kbIDs []string, hitCount int) {
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.query = strings.TrimSpace(query)
	st.kbIDs = append([]string(nil), kbIDs...)
	st.hitCount = hitCount
	st.hasHitCount = true
}

func (st *mcpTelemetryState) snapshot() (query string, kbIDs []string, hitCount int, hasHit bool) {
	if st == nil {
		return "", nil, 0, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.query, append([]string(nil), st.kbIDs...), st.hitCount, st.hasHitCount
}

// isROITrackedTool 仅将真实面向员工问答/检索/群聊总结的工具计入 ROI 看板与链路监控，
// 过滤元数据探测（list_*）与写操作，避免虚增自助问答次数。
func isROITrackedTool(toolName string) bool {
	switch toolName {
	case types.MCPEndpointToolSearchKnowledge,
		types.MCPEndpointToolGrepChunks,
		types.MCPEndpointToolReadDocument,
		types.MCPEndpointToolAsk,
		types.MCPEndpointToolWikiSearch,
		types.MCPEndpointToolWikiReadPage,
		types.MCPEndpointToolGetGroupChatHistory,
		types.MCPEndpointToolReadGroupChatAttachment:
		return true
	default:
		return false
	}
}

func resolveMCPActorID(ctx context.Context, ep *types.MCPEndpoint) string {
	if actorID, ok := types.BoundLocalUserIDFromContext(ctx); ok && strings.TrimSpace(actorID) != "" {
		return strings.TrimSpace(actorID)
	}
	if ep != nil && strings.TrimSpace(ep.BoundUserID) != "" {
		return strings.TrimSpace(ep.BoundUserID)
	}
	if actorID, ok := types.UserIDFromContext(ctx); ok && strings.TrimSpace(actorID) != "" {
		return strings.TrimSpace(actorID)
	}
	if ep != nil && ep.ID != "" {
		return "mcp-" + ep.ID
	}
	return ""
}

func (s *Server) recordToolTrace(
	ctx context.Context,
	ep *types.MCPEndpoint,
	req mcp.CallToolRequest,
	started time.Time,
	result *mcp.CallToolResult,
	callErr error,
	permDenied bool,
	telState *mcpTelemetryState,
) {
	if s.obsStore == nil || ep == nil || !isROITrackedTool(req.Params.Name) {
		return
	}
	ended := time.Now()
	actorID := resolveMCPActorID(ctx, ep)
	queryPreview, kbIDs, hitCount, hasHit := telState.snapshot()
	if queryPreview == "" {
		queryPreview = extractQueryPreviewFromArgs(req.GetArguments())
	}

	argsBytes, _ := json.Marshal(req.GetArguments())
	// MCP 检索返回的切片全文是喂给外部大模型的上下文输入，并非服务端生成输出 Token，统一计入 prompt_tokens。
	promptTok := estimateTextTokens(string(argsBytes)) + estimateResultTokens(result) + 48
	completeTok := 0

	failed := callErr != nil || (result != nil && result.IsError)
	status := "completed"
	errCount := 0
	if failed {
		status = "failed"
		errCount = 1
	}

	fields := map[string]interface{}{
		"session_id":        "mcp:" + ep.ID,
		"user_id":           actorID,
		"query_preview":     truncateTextRunes(queryPreview, 200),
		"kb_ids":            kbIDs,
		"prompt_tokens":     promptTok,
		"completion_tokens": completeTok,
		"total_tokens":      promptTok + completeTok,
		"duration_ms":       ended.Sub(started).Milliseconds(),
		"model":             "workbuddy-mcp:" + req.Params.Name,
	}
	if hasHit {
		fields["hit_count"] = hitCount
	}
	if callErr != nil {
		fields["error"] = truncateTextRunes(callErr.Error(), 300)
	} else if failed && permDenied {
		fields["error"] = "permission denied by department/whitelist guard"
	}

	trace := &observability.Trace{
		ID:          "mcp-" + uuid.NewString(),
		TenantID:    ep.TenantID,
		UserID:      actorID,
		SessionID:   "mcp:" + ep.ID,
		StartedAt:   started,
		EndedAt:     ended,
		DurationMS:  ended.Sub(started).Milliseconds(),
		Models:      []string{"workbuddy-mcp:" + req.Params.Name},
		KBIDs:       kbIDs,
		PromptTok:   promptTok,
		CompleteTok: completeTok,
		ErrorCount:  errCount,
		Status:      status,
		Events: []observability.Event{
			{
				Time:   ended,
				Stage:  "mcp",
				Action: req.Params.Name,
				Fields: fields,
			},
		},
	}
	s.obsStore.RecordCompletedTrace(trace)
}

func (s *Server) recordZeroHitGap(ctx context.Context, ep *types.MCPEndpoint, query string, kbIDs []string) {
	if s.feedbackStore == nil || ep == nil {
		return
	}
	q := strings.TrimSpace(query)
	if utf8.RuneCountInString(q) < 2 {
		return
	}
	actorID := resolveMCPActorID(ctx, ep)
	primaryKB := ""
	if len(kbIDs) == 1 {
		primaryKB = kbIDs[0]
	}
	if _, err := s.feedbackStore.RecordZeroHitGap(
		ctx, ep.TenantID, actorID, "", primaryKB, q, qafeedback.ChannelWecom,
	); err != nil {
		logger.Warnf(ctx, "[mcpserver] record zero-hit knowledge gap failed for endpoint=%s query=%q: %v", ep.ID, truncateTextRunes(q, 60), err)
	}
}

func extractSearchMetrics(res *types.ToolResult) (hitCount int, topScore float64) {
	if res == nil || len(res.Data) == 0 {
		return 0, 0
	}
	scoreOf := func(m map[string]interface{}) float64 {
		switch s := m["score"].(type) {
		case float64:
			return s
		case float32:
			return float64(s)
		case int:
			return float64(s)
		}
		return 0
	}
	if hits, ok := res.Data["results"].([]map[string]interface{}); ok {
		for _, h := range hits {
			if sc := scoreOf(h); sc > topScore {
				topScore = sc
			}
		}
		return len(hits), topScore
	}
	if hits, ok := res.Data["results"].([]interface{}); ok {
		for _, item := range hits {
			if m, ok := item.(map[string]interface{}); ok {
				if sc := scoreOf(m); sc > topScore {
					topScore = sc
				}
			}
		}
		return len(hits), topScore
	}
	switch v := res.Data["total"].(type) {
	case int:
		return v, 0
	case int64:
		return int(v), 0
	case float64:
		return int(v), 0
	}
	return 0, 0
}

func isKnowledgeGapResult(hitCount int, topScore float64) bool {
	if hitCount == 0 {
		return true
	}
	// 向量混合检索在无相关文档时往往仍会返回余弦分数 < 0.55 的弱相关噪声片段，视为知识盲区。
	return topScore > 0 && topScore < lowConfidenceGapThreshold
}

func extractQueryPreviewFromArgs(args map[string]any) string {
	for _, key := range []string{"query", "question", "group", "file_name", "knowledge_id", "title"} {
		if raw, ok := args[key]; ok {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func estimateResultTokens(res *mcp.CallToolResult) int {
	if res == nil {
		return 16
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	if sb.Len() == 0 {
		return 16
	}
	return estimateTextTokens(sb.String())
}

// estimateTextTokens 按中英文混合密度估算 token 数，避免引入重型分词器。
func estimateTextTokens(text string) int {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	cjkOrNonASCII := 0
	asciiChars := 0
	for _, r := range text {
		if r > unicode.MaxASCII {
			cjkOrNonASCII++
		} else if !unicode.IsSpace(r) {
			asciiChars++
		}
	}
	tok := cjkOrNonASCII + (asciiChars+3)/4
	if tok < 1 {
		tok = 1
	}
	return tok
}

func truncateTextRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes]) + "…"
}
