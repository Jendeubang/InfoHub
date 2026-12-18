package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

type stubVisibility struct {
	levels map[string]string
}

func (s *stubVisibility) Level(_ context.Context, kbID string) (string, error) {
	if lv, ok := s.levels[kbID]; ok {
		return lv, nil
	}
	return "public", nil
}

type stubGrants struct {
	allowed map[string]map[string]bool // kbID -> userID -> allowed
}

func (s *stubGrants) CanAccess(_ context.Context, localUserID, kbID string) (bool, error) {
	return s.allowed[kbID][localUserID], nil
}

func (s *stubGrants) HasAnyGrant(_ context.Context, kbID string) (bool, error) {
	return len(s.allowed[kbID]) > 0, nil
}

type fakeAuditRecorder struct {
	interfaces.AuditLogService
	entries []*types.AuditLog
}

func (f *fakeAuditRecorder) Log(_ context.Context, entry *types.AuditLog) error {
	f.entries = append(f.entries, entry)
	return nil
}

type stubRBACKBService struct {
	interfaces.KnowledgeBaseService
	kbs []*types.KnowledgeBase
}

func (s *stubRBACKBService) ListKnowledgeBases(_ context.Context) ([]*types.KnowledgeBase, error) {
	return s.kbs, nil
}

func (s *stubRBACKBService) GetKnowledgeBaseByIDOnly(_ context.Context, id string) (*types.KnowledgeBase, error) {
	for _, kb := range s.kbs {
		if kb.ID == id {
			return kb, nil
		}
	}
	return nil, nil
}

type stubRBACKnowledgeService struct {
	interfaces.KnowledgeService
	docs map[string]*types.Knowledge
}

func (s *stubRBACKnowledgeService) GetKnowledgeByIDOnly(_ context.Context, id string) (*types.Knowledge, error) {
	return s.docs[id], nil
}

func (s *stubRBACKnowledgeService) GetKnowledgeByID(_ context.Context, id string) (*types.Knowledge, error) {
	return s.docs[id], nil
}

type stubRBACChunkRepo struct {
	interfaces.ChunkRepository
	chunks map[string][]*types.Chunk
}

func (r *stubRBACChunkRepo) ListPagedChunksByKnowledgeID(
	_ context.Context, _ uint64, knowledgeID string, _ *types.Pagination, _ []types.ChunkType,
	_ []string, _ string, _ string, _ string, _ string, _ *bool,
) ([]*types.Chunk, int64, error) {
	list := r.chunks[knowledgeID]
	return list, int64(len(list)), nil
}

func (r *stubRBACChunkRepo) ListChunksByParentIDs(context.Context, uint64, []string) ([]*types.Chunk, error) {
	return nil, nil
}

type stubRBACChunkService struct {
	interfaces.ChunkService
	repo *stubRBACChunkRepo
}

func (s *stubRBACChunkService) GetRepository() interfaces.ChunkRepository {
	return s.repo
}

type allowAllLifecycle struct{}

func (allowAllLifecycle) Filter(context.Context, string, *types.SearchParams) (map[string]bool, error) {
	return nil, nil
}

func TestMCPBoundUserDepartmentIsolationAndAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 构造两个知识库：财务涉密报价库（仅限 emp-finance）与全员公开库
	prevGuard := retrieval.GetGlobalDocumentGuard()
	scope := retrieval.NewScopeGuard(
		&stubVisibility{levels: map[string]string{
			"kb-finance-secret": "dept",
			"kb-public":         "public",
		}},
		&stubGrants{allowed: map[string]map[string]bool{
			"kb-finance-secret": {"emp-finance": true},
		}},
	)
	retrieval.SetGlobalDocumentGuard(retrieval.NewDocumentAccessGuard(scope, allowAllLifecycle{}))
	t.Cleanup(func() { retrieval.SetGlobalDocumentGuard(prevGuard) })

	kbSvc := &stubRBACKBService{
		kbs: []*types.KnowledgeBase{
			{ID: "kb-finance-secret", TenantID: 1, Name: "财务核心报价库", EmbeddingModelID: "emb-local"},
			{ID: "kb-public", TenantID: 1, Name: "公开产品资料库", EmbeddingModelID: "emb-local"},
		},
	}
	knSvc := &stubRBACKnowledgeService{
		docs: map[string]*types.Knowledge{
			"doc-quote": {ID: "doc-quote", TenantID: 1, KnowledgeBaseID: "kb-finance-secret", Title: "2026大客户底价表"},
		},
	}
	chSvc := &stubRBACChunkService{
		repo: &stubRBACChunkRepo{
			chunks: map[string][]*types.Chunk{
				"doc-quote": {{ID: "c1", TenantID: 1, KnowledgeID: "doc-quote", KnowledgeBaseID: "kb-finance-secret", Content: "大客户核心底价为 88000 元。", ChunkIndex: 0, ChunkType: types.ChunkTypeText, IsEnabled: true}},
			},
		},
	}

	audit := &fakeAuditRecorder{}
	repo := &recordingEndpointRepo{touched: make(chan string, 16)}
	srv := NewServer(kbSvc, knSvc, chSvc, nil, nil, nil, nil, nil, nil, repo, nil, nil, nil, nil, nil, nil)
	srv.SetAuditService(audit)

	mountForUser := func(epID, userID string) *gin.Engine {
		ep := &types.MCPEndpoint{
			ID:          epID,
			TenantID:    1,
			Name:        "WorkBuddy-" + userID,
			Enabled:     true,
			BoundUserID: userID,
			Tools: types.StringArray{
				types.MCPEndpointToolListKnowledgeBases,
				types.MCPEndpointToolReadDocument,
			},
		}
		r := gin.New()
		r.POST("/mcp/:endpoint_id", func(c *gin.Context) {
			ctx := context.WithValue(c.Request.Context(), types.MCPEndpointContextKey, ep)
			ctx = context.WithValue(ctx, types.TenantIDContextKey, uint64(1))
			ctx = context.WithValue(ctx, types.UserIDContextKey, userID)
			ctx = context.WithValue(ctx, types.BoundLocalUserIDContextKey, userID)
			ctx = context.WithValue(ctx, types.SystemAdminContextKey, false)
			ctx = types.WithCaller(ctx, types.Caller{TenantID: 1, UserID: userID, Role: types.TenantRoleViewer})
			c.Request = c.Request.WithContext(ctx)
			c.Next()
		}, gin.WrapH(srv.Handler()))
		return r
	}

	// 1. 财务授权员工：list_knowledge_bases 可见财务涉密库，read_document 可拿到原文片段
	rFin := mountForUser("ep-fin", "emp-finance")
	respFinList := rpc(t, rFin, "tools/call", map[string]any{
		"name":      types.MCPEndpointToolListKnowledgeBases,
		"arguments": map[string]any{},
	})
	rawFinList, _ := json.Marshal(respFinList)
	if !strings.Contains(string(rawFinList), "kb-finance-secret") {
		t.Fatalf("authorized finance user must see kb-finance-secret, got %s", string(rawFinList))
	}

	respFinRead := rpc(t, rFin, "tools/call", map[string]any{
		"name":      types.MCPEndpointToolReadDocument,
		"arguments": map[string]any{"knowledge_id": "doc-quote"},
	})
	rawFinRead, _ := json.Marshal(respFinRead)
	if !strings.Contains(string(rawFinRead), "88000") {
		t.Fatalf("authorized finance user must read confidential quote chunk, got %s", string(rawFinRead))
	}

	// 2. 技术部无权限员工：list_knowledge_bases 看不到财务涉密库，read_document 被拦截且绝不泄漏原文
	rTech := mountForUser("ep-tech", "emp-tech")
	respTechList := rpc(t, rTech, "tools/call", map[string]any{
		"name":      types.MCPEndpointToolListKnowledgeBases,
		"arguments": map[string]any{},
	})
	rawTechList, _ := json.Marshal(respTechList)
	if strings.Contains(string(rawTechList), "kb-finance-secret") {
		t.Fatalf("unauthorized tech user must NOT see kb-finance-secret, got %s", string(rawTechList))
	}
	if !strings.Contains(string(rawTechList), "kb-public") {
		t.Fatalf("tech user should still see kb-public, got %s", string(rawTechList))
	}

	respTechRead := rpc(t, rTech, "tools/call", map[string]any{
		"name":      types.MCPEndpointToolReadDocument,
		"arguments": map[string]any{"knowledge_id": "doc-quote"},
	})
	rawTechRead, _ := json.Marshal(respTechRead)
	if strings.Contains(string(rawTechRead), "88000") {
		t.Fatalf("unauthorized tech user must NEVER receive confidential content, got %s", string(rawTechRead))
	}
	resultMap, _ := respTechRead["result"].(map[string]any)
	if isErr, _ := resultMap["isError"].(bool); !isErr {
		t.Fatalf("unauthorized read_document must return MCP error result, got %s", string(rawTechRead))
	}

	// 3. 验证审计日志留痕（4 次工具调用全部留痕，含授权成功与越权拦截）
	if len(audit.entries) != 4 {
		t.Fatalf("expected 4 MCP audit entries, got %d", len(audit.entries))
	}
	last := audit.entries[3]
	if last.ActorUserID != "emp-tech" || last.Action != "mcp.tool.read_document" || last.Outcome != "failure" {
		t.Fatalf("unexpected last audit entry: %+v", last)
	}
}
