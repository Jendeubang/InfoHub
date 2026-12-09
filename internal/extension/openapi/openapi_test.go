package openapi

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type fakeKBService struct {
	interfaces.KnowledgeBaseService
	kbs []*types.KnowledgeBase
}

func (f *fakeKBService) ListKnowledgeBasesByTenantID(_ context.Context, _ uint64) ([]*types.KnowledgeBase, error) {
	return f.kbs, nil
}

type fakeKnowledgeService struct {
	interfaces.KnowledgeService
	created []string
	deleted []string
	seq     int
}

func (f *fakeKnowledgeService) CreateKnowledgeFromFile(
	_ context.Context, _ string, file *multipart.FileHeader,
	_ map[string]string, _ *bool, customFileName string, _ []string, _ string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	f.seq++
	id := "doc-" + string(rune('0'+f.seq))
	f.created = append(f.created, id)
	return &types.Knowledge{ID: id, Title: customFileName, ParseStatus: "completed"}, nil
}

func (f *fakeKnowledgeService) DeleteKnowledge(_ context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	return nil
}

type fakeSessionService struct {
	interfaces.SessionService
	lastUserID string
	lastKBIDs  []string
	searchRes  []*types.SearchResult
	qaAnswer   string
	qaRefs     []*types.SearchResult
	markDenied bool
}

func (f *fakeSessionService) SearchKnowledge(
	ctx context.Context, knowledgeBaseIDs []string, _ []string, _ []types.TagScope, _ string, _ *types.KnowledgeSearchOptions,
) (*types.RetrievalResult, error) {
	f.lastUserID, _ = types.UserIDFromContext(ctx)
	f.lastKBIDs = append([]string(nil), knowledgeBaseIDs...)
	if f.markDenied {
		retrieval.MarkPermissionDenied(ctx, "kb-secret")
		return &types.RetrievalResult{}, nil
	}
	return &types.RetrievalResult{Results: f.searchRes}, nil
}

func (f *fakeSessionService) KnowledgeQA(ctx context.Context, req *types.QARequest, bus *event.EventBus) error {
	f.lastUserID, _ = types.UserIDFromContext(ctx)
	f.lastKBIDs = append([]string(nil), req.KnowledgeBaseIDs...)
	if f.markDenied {
		retrieval.MarkPermissionDenied(ctx, "kb-secret")
	}
	if len(f.qaRefs) > 0 {
		_ = bus.Emit(ctx, event.Event{
			Type: event.EventAgentReferences,
			Data: event.AgentReferencesData{References: f.qaRefs},
		})
	}
	_ = bus.Emit(ctx, event.Event{
		Type: event.EventAgentFinalAnswer,
		Data: event.AgentFinalAnswerData{Content: f.qaAnswer, Done: true},
	})
	return nil
}

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	// 创建最小 users / wecom_user / doc_lifecycle 表以覆盖员工透传与离职拦截逻辑。
	_ = db.Exec(`CREATE TABLE users (id TEXT PRIMARY KEY, email TEXT, is_active INTEGER, status TEXT, deleted_at DATETIME)`).Error
	_ = db.Exec(`CREATE TABLE wecom_user (tenant_id INTEGER, userid TEXT, local_user_id TEXT, status TEXT, deleted_at DATETIME)`).Error
	_ = db.Exec(`CREATE TABLE doc_lifecycle (tenant_id INTEGER, knowledge_id TEXT, sensitivity_level TEXT, owner_dept_id INTEGER, updated_at DATETIME)`).Error
	_ = db.Exec(`INSERT INTO users (id, email, is_active, status) VALUES ('u-active', 'alice@corp.local', 1, 'active')`).Error
	_ = db.Exec(`INSERT INTO users (id, email, is_active, status) VALUES ('u-offboard', 'bob@corp.local', 0, 'disabled')`).Error
	_ = db.Exec(`INSERT INTO wecom_user (tenant_id, userid, local_user_id, status) VALUES (10000, 'wc-alice', 'u-active', 'active')`).Error
	return db
}

func withScopeMiddleware(tenantID uint64, scope types.TenantAPIKeyScope) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.TenantIDContextKey, tenantID)
		ctx = context.WithValue(ctx, types.UserIDContextKey, "api-key-principal")
		ctx = types.WithTenantAPIKeyScope(ctx, scope)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

func TestOpenAPISpecAndKBScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTestDB(t)
	h := NewHandler(
		NewStore(db),
		&fakeKBService{kbs: []*types.KnowledgeBase{{ID: "kb-1", Name: "制度库"}, {ID: "kb-2", Name: "机密库"}}},
		&fakeKnowledgeService{},
		&fakeSessionService{},
		nil,
	)

	r := gin.New()
	r.Use(withScopeMiddleware(10000, types.TenantAPIKeyScope{
		KeyID:            1,
		Capabilities:     types.StringArray{string(types.APIKeyCapabilityRetrieve)},
		KnowledgeBaseIDs: types.StringArray{"kb-1"},
	}))
	RegisterRoutes(r, h)

	// 1. OpenAPI 3.0.3 规范端点
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/open/v1/spec", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"openapi":"3.0.3"`) {
		t.Fatalf("spec response code=%d body=%s", w.Code, w.Body.String())
	}

	// 2. 知识库列表仅返回授权的 kb-1
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/open/v1/knowledge-bases", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "kb-1") || strings.Contains(w.Body.String(), "kb-2") {
		t.Fatalf("kb list leaked out-of-scope kb: code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestActingUserImpersonationAndOffboarding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTestDB(t)
	sessSvc := &fakeSessionService{
		searchRes: []*types.SearchResult{{ID: "c1", KnowledgeID: "k1", KnowledgeTitle: "SOP-01", KnowledgeBaseID: "kb-1", Score: 0.91, Content: "标准工艺参数"}},
	}
	h := NewHandler(NewStore(db), &fakeKBService{}, &fakeKnowledgeService{}, sessSvc, nil)

	// A. 未授权 impersonate 的受限 Key 传 X-Acting-User-ID 必须 403
	rNoImp := gin.New()
	rNoImp.Use(withScopeMiddleware(10000, types.TenantAPIKeyScope{
		KeyID:        2,
		Capabilities: types.StringArray{string(types.APIKeyCapabilityRetrieve)},
	}))
	RegisterRoutes(rNoImp, h)

	req := httptest.NewRequest(http.MethodPost, "/api/open/v1/retrieve", strings.NewReader(`{"query":"工艺参数","knowledge_base_ids":["kb-1"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Acting-User-ID", "wc-alice")
	w := httptest.NewRecorder()
	rNoImp.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "IMPERSONATE_DENIED") {
		t.Fatalf("expected IMPERSONATE_DENIED 403, got %d %s", w.Code, w.Body.String())
	}

	// B. 授权 impersonate 的服务 Key：离职员工直接 403 USER_DISABLED；在职企微员工自动切换上下文 UserID
	rImp := gin.New()
	rImp.Use(withScopeMiddleware(10000, types.TenantAPIKeyScope{
		KeyID:            3,
		Capabilities:     types.StringArray{string(types.APIKeyCapabilityRetrieve), string(types.APIKeyCapabilityImpersonate)},
		KnowledgeBaseIDs: types.StringArray{"kb-1"},
	}))
	RegisterRoutes(rImp, h)

	reqDisabled := httptest.NewRequest(http.MethodPost, "/api/open/v1/retrieve", strings.NewReader(`{"query":"工艺参数","knowledge_base_ids":["kb-1"]}`))
	reqDisabled.Header.Set("Content-Type", "application/json")
	reqDisabled.Header.Set("X-Acting-User-ID", "bob@corp.local")
	w = httptest.NewRecorder()
	rImp.ServeHTTP(w, reqDisabled)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "USER_DISABLED") {
		t.Fatalf("expected USER_DISABLED 403, got %d %s", w.Code, w.Body.String())
	}

	reqActive := httptest.NewRequest(http.MethodPost, "/api/open/v1/retrieve", strings.NewReader(`{"query":"工艺参数","knowledge_base_ids":["kb-1"]}`))
	reqActive.Header.Set("Content-Type", "application/json")
	reqActive.Header.Set("X-Acting-User-ID", "wc-alice")
	w = httptest.NewRecorder()
	rImp.ServeHTTP(w, reqActive)
	if w.Code != http.StatusOK || sessSvc.lastUserID != "u-active" {
		t.Fatalf("expected 200 with acting user u-active, got code=%d uid=%q body=%s", w.Code, sessSvc.lastUserID, w.Body.String())
	}
}

func TestExternalIDIdempotentUpsertAndCascadeDelete(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTestDB(t)
	kSvc := &fakeKnowledgeService{}
	h := NewHandler(NewStore(db), &fakeKBService{}, kSvc, &fakeSessionService{}, nil)

	r := gin.New()
	r.Use(withScopeMiddleware(10000, types.TenantAPIKeyScope{
		KeyID:            4,
		Capabilities:     types.StringArray{string(types.APIKeyCapabilityIngest)},
		KnowledgeBaseIDs: types.StringArray{"kb-1"},
	}))
	RegisterRoutes(r, h)

	postDoc := func(content string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{
			"kb_id":             "kb-1",
			"external_id":       "ERP-DOC-1001",
			"source_system":     "kingdee",
			"title":             "质量检验规范",
			"content":           content,
			"sensitivity_level": "SENSITIVE",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/open/v1/documents", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. 首次创建 -> 201 created
	w1 := postDoc("第一版检验规范正文")
	if w1.Code != http.StatusCreated || !strings.Contains(w1.Body.String(), `"action":"created"`) {
		t.Fatalf("first upsert = %d %s", w1.Code, w1.Body.String())
	}

	// 2. 相同内容重复推送 -> 200 unchanged，不重复创建文档
	w2 := postDoc("第一版检验规范正文")
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), `"action":"unchanged"`) || len(kSvc.created) != 1 {
		t.Fatalf("idempotent upsert = %d created=%d body=%s", w2.Code, len(kSvc.created), w2.Body.String())
	}

	// 3. 内容变更重新推送 -> 200 updated，创建新文档并删除旧文档
	w3 := postDoc("第二版修订后的检验规范正文")
	if w3.Code != http.StatusOK || !strings.Contains(w3.Body.String(), `"action":"updated"`) || len(kSvc.deleted) != 1 || kSvc.deleted[0] != "doc-1" {
		t.Fatalf("update upsert = %d deleted=%v body=%s", w3.Code, kSvc.deleted, w3.Body.String())
	}

	// 4. 按 external_id 级联删除
	wDel := httptest.NewRecorder()
	r.ServeHTTP(wDel, httptest.NewRequest(http.MethodDelete, "/api/open/v1/documents/by-external/ERP-DOC-1001?kb_id=kb-1", nil))
	if wDel.Code != http.StatusOK || len(kSvc.deleted) != 2 || kSvc.deleted[1] != "doc-2" {
		t.Fatalf("cascade delete = %d deleted=%v body=%s", wDel.Code, kSvc.deleted, wDel.Body.String())
	}
}

func TestRateLimiterAndAskPermissionBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTestDB(t)
	sessSvc := &fakeSessionService{
		qaAnswer:   "这是受限内容回答",
		markDenied: true,
	}
	h := NewHandler(NewStore(db), &fakeKBService{}, &fakeKnowledgeService{}, sessSvc, nil)
	h.SetRateLimiter(NewRateLimiter(60, 1)) // 突发额度 1

	r := gin.New()
	r.Use(withScopeMiddleware(10000, types.TenantAPIKeyScope{
		KeyID:            5,
		Capabilities:     types.StringArray{string(types.APIKeyCapabilityChat)},
		KnowledgeBaseIDs: types.StringArray{"kb-1"},
	}))
	RegisterRoutes(r, h)

	// 第 1 次请求放行，且权限拒绝边界生效
	req1 := httptest.NewRequest(http.MethodPost, "/api/open/v1/ask", strings.NewReader(`{"query":"薪资标准"}`))
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), `"permission_denied":true`) || !strings.Contains(w1.Body.String(), retrieval.PermissionDeniedReply) {
		t.Fatalf("ask permission boundary failed: %d %s", w1.Code, w1.Body.String())
	}

	// 立即发第 2 次请求触发令牌桶限流 429
	req2 := httptest.NewRequest(http.MethodPost, "/api/open/v1/ask", strings.NewReader(`{"query":"第二次"}`))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusTooManyRequests || w2.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d header=%q", w2.Code, w2.Header().Get("Retry-After"))
	}
}
