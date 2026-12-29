package mcpserver

import (
	"context"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/observability"
	"github.com/Tencent/WeKnora/internal/extension/qafeedback"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestMCPTelemetryRecordsROITraceAndSkipsMetadataTools(t *testing.T) {
	obsStore := observability.NewStore()
	srv := &Server{}
	srv.SetObservabilityStore(obsStore)

	ep := &types.MCPEndpoint{
		ID:          "ep-cloud-1",
		Name:        "WorkBuddy-Cloud",
		TenantID:    10000,
		BoundUserID: "user-ye-001",
		Tools:       types.StringArray{types.MCPEndpointToolSearchKnowledge, types.MCPEndpointToolListKnowledgeBases},
	}
	ctx := context.WithValue(context.Background(), types.MCPEndpointContextKey, ep)
	ctx = types.WithBoundLocalUserID(ctx, "user-ye-001")
	ctx, telState := withMCPTelemetryState(ctx)
	telState.setSearchInfo("光大we谷 wifi密码", []string{"kb-public"}, 2)

	// 1. 元数据探测工具 list_knowledge_bases 不应写入 ROI 问答链路
	listReq := mcp.CallToolRequest{}
	listReq.Params.Name = types.MCPEndpointToolListKnowledgeBases
	srv.recordToolTrace(ctx, ep, listReq, time.Now().Add(-5*time.Millisecond), mcp.NewToolResultText(`{"total":2}`), nil, false, telState)
	if snaps := obsStore.SnapshotsForTenant(10000, 10); len(snaps) != 0 {
		t.Fatalf("expected metadata tool skipped from ROI traces, got %d", len(snaps))
	}

	// 2. search_knowledge 应写入完整 trace（含绑定员工 ID、KBIDs、估算 tokens）
	searchReq := mcp.CallToolRequest{}
	searchReq.Params.Name = types.MCPEndpointToolSearchKnowledge
	searchReq.Params.Arguments = map[string]any{"query": "光大we谷 wifi密码"}
	res := mcp.NewToolResultText("光大We谷无线网络账号为 XZF-Office，密码详见前厅提示牌。")
	srv.recordToolTrace(ctx, ep, searchReq, time.Now().Add(-45*time.Millisecond), res, nil, false, telState)

	snaps := obsStore.SnapshotsForTenant(10000, 10)
	if len(snaps) != 1 {
		t.Fatalf("expected 1 MCP trace recorded, got %d", len(snaps))
	}
	tr := snaps[0]
	if tr.UserID != "user-ye-001" || tr.TenantID != 10000 || tr.Status != "completed" {
		t.Fatalf("unexpected trace attribution: %+v", tr)
	}
	if tr.PromptTok <= 0 || tr.CompleteTok != 0 {
		t.Fatalf("expected MCP retrieval tokens counted as prompt_tokens with complete=0, got prompt=%d complete=%d", tr.PromptTok, tr.CompleteTok)
	}
	if len(tr.KBIDs) != 1 || tr.KBIDs[0] != "kb-public" {
		t.Fatalf("expected kb-public in trace KBIDs, got %+v", tr.KBIDs)
	}
	if len(tr.Models) != 1 || tr.Models[0] != "workbuddy-mcp:search_knowledge" {
		t.Fatalf("unexpected trace models: %+v", tr.Models)
	}
}

func TestRecordZeroHitGapRespectsPermissionGuard(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.Exec(`CREATE TABLE qa_feedback_records (
		id TEXT PRIMARY KEY, tenant_id INTEGER NOT NULL, session_id TEXT DEFAULT '',
		message_id TEXT DEFAULT '', request_id TEXT DEFAULT '', user_id TEXT DEFAULT '',
		user_name TEXT DEFAULT '', channel TEXT DEFAULT 'web', rating TEXT NOT NULL,
		reason_category TEXT DEFAULT '', comment TEXT DEFAULT '', query_text TEXT DEFAULT '',
		answer_text TEXT DEFAULT '', knowledge_base_id TEXT DEFAULT '', status TEXT DEFAULT 'open',
		resolved_knowledge_id TEXT DEFAULT '', resolved_by TEXT DEFAULT '', resolved_at DATETIME,
		created_at DATETIME, updated_at DATETIME
	)`).Error; err != nil {
		t.Fatalf("create table: %v", err)
	}
	fbStore := qafeedback.NewStore(db)
	srv := &Server{}
	srv.SetFeedbackStore(fbStore)

	ep := &types.MCPEndpoint{
		ID:          "ep-cloud-1",
		TenantID:    10000,
		BoundUserID: "user-ye-001",
	}
	ctx := retrieval.WithPermissionState(context.Background())
	ctx = types.WithBoundLocalUserID(ctx, "user-ye-001")

	// 正常零命中应落库
	srv.recordZeroHitGap(ctx, ep, "火星基地班车时刻表", []string{"kb-public"})
	items, stats, err := fbStore.ListGaps(ctx, 10000, qafeedback.RatingDown, qafeedback.StatusOpen, "missing_knowledge", 10)
	if err != nil || len(items) != 1 || stats.OpenGapCount != 1 {
		t.Fatalf("expected 1 auto-recorded zero-hit gap, got len=%d stats=%+v err=%v", len(items), stats, err)
	}
	if items[0].QueryText != "火星基地班车时刻表" || items[0].KnowledgeBaseID != "kb-public" {
		t.Fatalf("unexpected gap content: %+v", items[0])
	}

	// 验证 extractSearchMetrics 与 isKnowledgeGapResult 能准确区分高分命中、弱相关噪声与零命中
	if cnt, sc := extractSearchMetrics(&types.ToolResult{Data: map[string]interface{}{"results": []map[string]interface{}{{"id": "1", "score": 0.845}}}}); cnt != 1 || sc != 0.845 || isKnowledgeGapResult(cnt, sc) {
		t.Fatalf("expected high-score hit not treated as gap, got cnt=%d sc=%v", cnt, sc)
	}
	if cnt, sc := extractSearchMetrics(&types.ToolResult{Data: map[string]interface{}{"results": []map[string]interface{}{{"id": "1", "score": 0.48}}}}); cnt != 1 || !isKnowledgeGapResult(cnt, sc) {
		t.Fatalf("expected low-score noise treated as gap, got cnt=%d sc=%v", cnt, sc)
	}
	if cnt, sc := extractSearchMetrics(&types.ToolResult{Data: map[string]interface{}{"results": []map[string]interface{}{}}}); cnt != 0 || !isKnowledgeGapResult(cnt, sc) {
		t.Fatalf("expected zero hit treated as gap, got cnt=%d sc=%v", cnt, sc)
	}
}

func TestHandleSubmitQAFeedbackUpAndDown(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	for _, ddl := range []string{
		`CREATE TABLE qa_feedback_records (
			id TEXT PRIMARY KEY, tenant_id INTEGER NOT NULL, session_id TEXT DEFAULT '',
			message_id TEXT DEFAULT '', request_id TEXT DEFAULT '', user_id TEXT DEFAULT '',
			user_name TEXT DEFAULT '', channel TEXT DEFAULT 'web', rating TEXT NOT NULL,
			reason_category TEXT DEFAULT '', comment TEXT DEFAULT '', query_text TEXT DEFAULT '',
			answer_text TEXT DEFAULT '', knowledge_base_id TEXT DEFAULT '', status TEXT DEFAULT 'open',
			resolved_knowledge_id TEXT DEFAULT '', resolved_by TEXT DEFAULT '', resolved_at DATETIME,
			created_at DATETIME, updated_at DATETIME
		)`,
		`CREATE TABLE wecom_user (id TEXT PRIMARY KEY, userid TEXT, name TEXT, local_user_id TEXT, deleted_at DATETIME)`,
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("ddl: %v", err)
		}
	}
	db.Exec(`INSERT INTO wecom_user VALUES ('wu-1', 'YeZhenBang', '叶振邦', 'user-ye-001', NULL)`)

	fbStore := qafeedback.NewStore(db)
	srv := &Server{}
	srv.SetFeedbackStore(fbStore)

	ep := &types.MCPEndpoint{
		ID:          "ep-cloud-1",
		TenantID:    10000,
		BoundUserID: "user-ye-001",
	}
	ctx := context.WithValue(context.Background(), types.MCPEndpointContextKey, ep)
	ctx = types.WithBoundLocalUserID(ctx, "user-ye-001")

	// 1. 对话式点赞
	upReq := mcp.CallToolRequest{}
	upReq.Params.Name = types.MCPEndpointToolSubmitQAFeedback
	upReq.Params.Arguments = map[string]any{
		"rating":  "up",
		"query":   "光大we谷 wifi密码是多少？",
		"answer":  "SSID 为 XZF-Office，详见前厅提示。",
		"comment": "非常准确",
	}
	resUp, err := srv.handleSubmitQAFeedback(ctx, upReq)
	if err != nil || resUp == nil || resUp.IsError {
		t.Fatalf("submit up failed: res=%+v err=%v", resUp, err)
	}

	// 2. 对话式纠偏点踩
	downReq := mcp.CallToolRequest{}
	downReq.Params.Name = types.MCPEndpointToolSubmitQAFeedback
	downReq.Params.Arguments = map[string]any{
		"rating":  "down",
		"query":   "差旅住宿上限是多少？",
		"answer":  "400 元",
		"comment": "一线城市实际应为 600 元",
	}
	resDown, err := srv.handleSubmitQAFeedback(ctx, downReq)
	if err != nil || resDown == nil || resDown.IsError {
		t.Fatalf("submit down failed: res=%+v err=%v", resDown, err)
	}

	items, stats, err := fbStore.ListGaps(ctx, 10000, "all", "all", "all", 10)
	if err != nil || stats.TotalCount != 2 || stats.UpCount != 1 || stats.DownCount != 1 || stats.OpenGapCount != 1 {
		t.Fatalf("unexpected feedback stats: len=%d stats=%+v err=%v", len(items), stats, err)
	}
	for _, it := range items {
		if it.UserName != "叶振邦" || it.Channel != qafeedback.ChannelWecom {
			t.Fatalf("expected auto-resolved userName=叶振邦 and channel=wecom, got %+v", it)
		}
	}
}
