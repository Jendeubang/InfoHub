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
	byID    map[string]*types.Knowledge
	lastMeta map[string]string
	seq     int
}

func (f *fakeKnowledgeService) CreateKnowledgeFromFile(
	_ context.Context, _ string, file *multipart.FileHeader,
	meta map[string]string, _ *bool, customFileName string, _ []string, _ string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	f.seq++
	id := "doc-" + string(rune('0'+f.seq))
	f.created = append(f.created, id)
	f.lastMeta = meta
	k := &types.Knowledge{ID: id, Title: customFileName, ParseStatus: "completed", EnableStatus: "enabled"}
	if f.byID == nil {
		f.byID = map[string]*types.Knowledge{}
	}
	f.byID[id] = k
	return k, nil
}

func (f *fakeKnowledgeService) GetKnowledgeByID(_ context.Context, id string) (*types.Knowledge, error) {
	if f.byID != nil {
		if k, ok := f.byID[id]; ok {
			return k, nil
		}
	}
	return nil, nil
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
	_ = db.Exec(`CREATE TABLE wecom_user (userid TEXT, local_user_id TEXT, status TEXT, deleted_at DATETIME)`).Error
	_ = db.Exec(`CREATE TABLE doc_lifecycle (tenant_id INTEGER, knowledge_id TEXT, sensitivity_level TEXT, owner_dept_id INTEGER, updated_at DATETIME)`).Error
	_ = db.Exec(`INSERT INTO users (id, email, is_active, status) VALUES ('u-active', 'alice@corp.local', 1, 'active')`).Error
	_ = db.Exec(`INSERT INTO users (id, email, is_active, status) VALUES ('u-offboard', 'bob@corp.local', 0, 'disabled')`).Error
	_ = db.Exec(`INSERT INTO wecom_user (userid, local_user_id, status) VALUES ('wc-alice', 'u-active', 'active')`).Error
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

func TestBatchUpsertStatusAndIngestLogs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTestDB(t)
	store := NewStore(db)
	kSvc := &fakeKnowledgeService{}
	h := NewHandler(store, &fakeKBService{}, kSvc, &fakeSessionService{}, nil)

	r := gin.New()
	r.Use(withScopeMiddleware(10000, types.TenantAPIKeyScope{
		KeyID:            6,
		Capabilities:     types.StringArray{string(types.APIKeyCapabilityIngest)},
		KnowledgeBaseIDs: types.StringArray{"kb-1"},
	}))
	RegisterRoutes(r, h)

	// 1. OpenAPI spec 包含新增批量与状态端点
	wSpec := httptest.NewRecorder()
	r.ServeHTTP(wSpec, httptest.NewRequest(http.MethodGet, "/api/open/v1/spec", nil))
	if wSpec.Code != http.StatusOK ||
		!strings.Contains(wSpec.Body.String(), "/documents/batch") ||
		!strings.Contains(wSpec.Body.String(), "/documents/by-external/{external_id}/status") {
		t.Fatalf("spec missing new endpoints: code=%d", wSpec.Code)
	}

	// 2. 批量入湖：1 条新建 + 1 条无变更 + 1 条缺正文失败 + 1 条越权 KB 失败
	batchBody, _ := json.Marshal(map[string]any{
		"kb_id":         "kb-1",
		"source_system": "erp",
		"items": []map[string]any{
			{
				"external_id": "PO-1",
				"source_url":  "https://erp.example.com/po/1",
				"title":       "采购单 PO-1",
				"content":     "供应商 A 交货期 2026-12-31",
			},
			{
				"external_id": "PO-1",
				"source_url":  "https://erp.example.com/po/1",
				"title":       "采购单 PO-1",
				"content":     "供应商 A 交货期 2026-12-31",
			},
			{
				"external_id": "PO-BAD",
				"title":       "空正文单据",
				"content":     "",
			},
			{
				"kb_id":       "kb-other",
				"external_id": "PO-DENY",
				"title":       "越权知识库",
				"content":     "不允许写入",
			},
		},
	})
	reqBatch := httptest.NewRequest(http.MethodPost, "/api/open/v1/documents/batch", bytes.NewReader(batchBody))
	reqBatch.Header.Set("Content-Type", "application/json")
	wBatch := httptest.NewRecorder()
	r.ServeHTTP(wBatch, reqBatch)
	if wBatch.Code != http.StatusOK {
		t.Fatalf("batch expected 200, got %d %s", wBatch.Code, wBatch.Body.String())
	}
	var batchResp struct {
		Data struct {
			Total     int `json:"total"`
			Created   int `json:"created"`
			Updated   int `json:"updated"`
			Unchanged int `json:"unchanged"`
			Failed    int `json:"failed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wBatch.Body.Bytes(), &batchResp); err != nil {
		t.Fatal(err)
	}
	if batchResp.Data.Total != 4 || batchResp.Data.Created != 1 || batchResp.Data.Unchanged != 1 || batchResp.Data.Failed != 2 {
		t.Fatalf("unexpected batch stats: %+v", batchResp.Data)
	}
	if kSvc.lastMeta["source_url"] != "https://erp.example.com/po/1" {
		t.Fatalf("expected source_url metadata, got %+v", kSvc.lastMeta)
	}

	// 3. 超过 100 条直接拦截 400
	tooMany := make([]map[string]any, 101)
	for i := range tooMany {
		tooMany[i] = map[string]any{"title": "t", "content": "c"}
	}
	bigBody, _ := json.Marshal(map[string]any{"kb_id": "kb-1", "items": tooMany})
	reqBig := httptest.NewRequest(http.MethodPost, "/api/open/v1/documents/batch", bytes.NewReader(bigBody))
	reqBig.Header.Set("Content-Type", "application/json")
	wBig := httptest.NewRecorder()
	r.ServeHTTP(wBig, reqBig)
	if wBig.Code != http.StatusBadRequest || !strings.Contains(wBig.Body.String(), "BATCH_TOO_LARGE") {
		t.Fatalf("expected BATCH_TOO_LARGE 400, got %d %s", wBig.Code, wBig.Body.String())
	}

	// 4. Ingest-only Key 允许回查状态；404 不存在映射；跨 KB 被拒
	wStatus := httptest.NewRecorder()
	r.ServeHTTP(wStatus, httptest.NewRequest(http.MethodGet, "/api/open/v1/documents/by-external/PO-1/status?kb_id=kb-1", nil))
	if wStatus.Code != http.StatusOK ||
		!strings.Contains(wStatus.Body.String(), `"parse_status":"completed"`) ||
		!strings.Contains(wStatus.Body.String(), `"source_url":"https://erp.example.com/po/1"`) {
		t.Fatalf("status lookup failed: %d %s", wStatus.Code, wStatus.Body.String())
	}

	wNotFound := httptest.NewRecorder()
	r.ServeHTTP(wNotFound, httptest.NewRequest(http.MethodGet, "/api/open/v1/documents/by-external/MISSING/status?kb_id=kb-1", nil))
	if wNotFound.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing external_id, got %d", wNotFound.Code)
	}

	wScopeDeny := httptest.NewRecorder()
	r.ServeHTTP(wScopeDeny, httptest.NewRequest(http.MethodGet, "/api/open/v1/documents/by-external/PO-1/status?kb_id=kb-other", nil))
	if wScopeDeny.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for out-of-scope kb, got %d", wScopeDeny.Code)
	}

	// 5. 校验入湖流水与统计
	logs, err := store.ListIngestLogs(context.Background(), IngestLogFilter{TenantID: 10000, Limit: 20})
	if err != nil || len(logs) != 4 {
		t.Fatalf("expected 4 ingest logs, got len=%d err=%v", len(logs), err)
	}
	stats, err := store.SummarizeIngestStats(context.Background(), 10000, 7)
	if err != nil || stats.Total != 4 || stats.Success != 2 || stats.Failed != 2 || stats.Replayable != 1 {
		t.Fatalf("unexpected ingest stats: %+v err=%v", stats, err)
	}
}
