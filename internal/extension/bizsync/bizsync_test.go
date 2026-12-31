package bizsync

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/extension/openapi"
	"github.com/Tencent/WeKnora/internal/types"
)

type fakeIngestor struct {
	reqs []openapi.IngestStructuredRequest
	fail bool
}

func (f *fakeIngestor) IngestStructuredItem(
	ctx context.Context, tenantID uint64, _ *types.TenantAPIKeyScope, req openapi.IngestStructuredRequest,
) openapi.IngestItemResult {
	f.reqs = append(f.reqs, req)
	if f.fail {
		return openapi.IngestItemResult{Success: false, Action: "failed", ErrorCode: "MOCK_ERR", ErrorMessage: "mock failure"}
	}
	return openapi.IngestItemResult{Success: true, Action: "created", KnowledgeID: "k-mock", KBID: req.KBID, ExternalID: req.ExternalID, Title: req.Title}
}

func newTestBizDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Exec(`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, tenant_id INTEGER, deleted_at DATETIME)`).Error
	_ = db.Exec(`INSERT INTO knowledge_bases (id, tenant_id) VALUES ('kb-1', 10000)`).Error
	_ = db.Exec(`INSERT INTO knowledge_bases (id, tenant_id) VALUES ('kb-other', 20000)`).Error
	return db
}

type staticAdminGuard struct{}

func (staticAdminGuard) Admin() gin.HandlerFunc { return func(c *gin.Context) { c.Next() } }

func TestValidateReadOnlySQLAndParameterize(t *testing.T) {
	allowed := []string{
		"SELECT id, title, updated_at FROM orders WHERE updated_at > {{cursor}} ORDER BY updated_at ASC",
		"WITH recent AS (SELECT id, name FROM orders) SELECT * FROM recent;",
		"SELECT id, 'DELETE FROM fake' AS note FROM items",
	}
	for _, q := range allowed {
		if err := ValidateReadOnlySQL(q); err != nil {
			t.Fatalf("expected SQL allowed: %q, err=%v", q, err)
		}
	}

	blocked := []string{
		"DELETE FROM orders WHERE id = 1",
		"SELECT * FROM orders; DROP TABLE users",
		"SELECT * FROM orders -- comment",
		"SELECT * FROM orders /* block */",
		"SELECT * FROM pg_read_file('/etc/passwd')",
		"COPY orders TO '/tmp/x.csv'",
		"UPDATE orders SET status = 'ok'",
	}
	for _, q := range blocked {
		if err := ValidateReadOnlySQL(q); err == nil {
			t.Fatalf("expected SQL blocked: %q", q)
		}
	}

	pgQ, pgArgs := PrepareParameterizedSQL("SELECT * FROM t WHERE updated_at > {{cursor}} AND updated_at != {{cursor}}", ConnectorTypePostgres, "2026-12-01")
	if !strings.Contains(pgQ, "$1") || len(pgArgs) != 1 || pgArgs[0] != "2026-12-01" {
		t.Fatalf("unexpected pg parameterized sql=%q args=%v", pgQ, pgArgs)
	}
	myQ, myArgs := PrepareParameterizedSQL("SELECT * FROM t WHERE updated_at > {{cursor}}", ConnectorTypeMySQL, "2026-12-01")
	if !strings.Contains(myQ, "?") || len(myArgs) != 1 || myArgs[0] != "2026-12-01" {
		t.Fatalf("unexpected mysql parameterized sql=%q args=%v", myQ, myArgs)
	}
}

func TestQueryRowsWithSQLMock(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	rows := sqlmock.NewRows([]string{"id", "title", "updated_at"}).
		AddRow("SO-1", "华南订单", "2026-12-30T10:00:00Z").
		AddRow("SO-2", "华东订单", "2026-12-31T10:00:00Z")
	mock.ExpectQuery("SELECT id, title, updated_at FROM orders WHERE updated_at > \\$1").
		WithArgs("2026-12-01T00:00:00Z").
		WillReturnRows(rows)

	got, err := queryRowsWithDB(
		context.Background(),
		db,
		ConnectorTypePostgres,
		"SELECT id, title, updated_at FROM orders WHERE updated_at > {{cursor}}",
		"2026-12-01T00:00:00Z",
		10,
	)
	if err != nil || len(got) != 2 || got[0]["id"] != "SO-1" {
		t.Fatalf("queryRowsWithDB unexpected got=%v err=%v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPConnectorSyncCursorAndSecretRedaction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("SYSTEM_AES_KEY", "0123456789abcdef0123456789abcdef")

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": {
				"items": [
					{"id": "101", "name": "工单 A", "status": "已排产", "updated_at": "2026-12-31T08:00:00Z"},
					{"id": "102", "name": "工单 B", "status": "待齐套", "updated_at": "2026-12-31T09:00:00Z"}
				]
			}
		}`))
	}))
	defer srv.Close()

	db := newTestBizDB(t)
	store := NewStore(db)
	ingestStore := openapi.NewStore(db)
	ingestor := &fakeIngestor{}
	svc := NewService(store, ingestStore, ingestor)
	svc.testHTTPClient = srv.Client()
	svc.skipSSRFCheck = true
	h := NewHandler(store, svc, ingestStore)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.TenantIDContextKey, uint64(10000))
		ctx = context.WithValue(ctx, types.UserIDContextKey, "admin-1")
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	RegisterRoutes(r.Group("/api/v1"), h, staticAdminGuard{})

	// 1. 创建 HTTP API 连接器并确认响应不泄露密钥
	payload, _ := json.Marshal(map[string]any{
		"name":                  "ERP 工单同步",
		"source_system":         "erp",
		"connector_type":        ConnectorTypeHTTPAPI,
		"target_kb_id":          "kb-1",
		"sensitivity_level":     "SENSITIVE",
		"secret":                "super-secret-token",
		"sync_interval_minutes": 30,
		"config": map[string]any{
			"endpoint_url":        srv.URL + "/orders",
			"http_method":         "GET",
			"auth_type":           "bearer",
			"items_path":          "data.items",
			"external_id_field":   "id",
			"title_template":      "{{name}} ({{id}})",
			"source_url_template": "https://erp.local/orders/{{id}}",
			"cursor_field":        "updated_at",
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ext/biz-sync/connectors", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create connector = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "super-secret-token") || !strings.Contains(w.Body.String(), `"has_secret":true`) {
		t.Fatalf("secret redaction failed: %s", w.Body.String())
	}
	var createResp struct {
		Data ConnectorView `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &createResp); err != nil {
		t.Fatal(err)
	}
	connID := createResp.Data.ID

	// 2. 验证数据库确实为 enc:v1: 密文落库
	rawConn, err := store.GetConnector(context.Background(), 10000, connID)
	if err != nil || !strings.HasPrefix(rawConn.SecretEncrypted, "enc:v1:") {
		t.Fatalf("expected encrypted secret in db, got %q err=%v", rawConn.SecretEncrypted, err)
	}

	// 3. 测试预览不入库
	wTest := httptest.NewRecorder()
	testReq := httptest.NewRequest(http.MethodPost, "/api/v1/ext/biz-sync/connectors/test", bytes.NewReader(payload))
	testReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wTest, testReq)
	if wTest.Code != http.StatusOK || len(ingestor.reqs) != 0 || !strings.Contains(wTest.Body.String(), "工单 A (101)") {
		t.Fatalf("test connector unexpected code=%d reqs=%d body=%s", wTest.Code, len(ingestor.reqs), wTest.Body.String())
	}

	// 4. 手动触发同步并核验游标推进与鉴权头
	wRun := httptest.NewRecorder()
	r.ServeHTTP(wRun, httptest.NewRequest(http.MethodPost, "/api/v1/ext/biz-sync/connectors/"+connID+"/run", nil))
	if wRun.Code != http.StatusOK || gotAuth != "Bearer super-secret-token" || len(ingestor.reqs) != 2 {
		t.Fatalf("run connector failed code=%d auth=%q reqs=%d body=%s", wRun.Code, gotAuth, len(ingestor.reqs), wRun.Body.String())
	}
	if ingestor.reqs[1].SourceURL != "https://erp.local/orders/102" {
		t.Fatalf("expected rendered source_url, got %q", ingestor.reqs[1].SourceURL)
	}
	afterConn, _ := store.GetConnector(context.Background(), 10000, connID)
	if afterConn.LastCursor != "2026-12-31T09:00:00Z" {
		t.Fatalf("expected cursor advanced, got %q", afterConn.LastCursor)
	}

	// 5. 失败流水重放验证
	_ = ingestStore.RecordIngestLog(context.Background(), &openapi.IngestLog{
		ID:              "log-fail-1",
		TenantID:        10000,
		KBID:            "kb-1",
		ExternalID:      "ERR-1",
		SourceSystem:    "erp",
		TriggerType:     "openapi_push",
		Action:          "failed",
		Status:          "failed",
		Title:           "失败单据",
		ContentSnapshot: "这是待重放的正文内容",
		Format:          "markdown",
		ErrorCode:       "TEMP_ERR",
		ErrorMessage:    "temporary outage",
	})
	// 跨租户不可重放
	if _, err := svc.ReplayIngestLog(context.Background(), 20000, "log-fail-1"); err == nil {
		t.Fatalf("expected cross-tenant replay rejected")
	}
	wReplay := httptest.NewRecorder()
	r.ServeHTTP(wReplay, httptest.NewRequest(http.MethodPost, "/api/v1/ext/biz-sync/ingest-logs/log-fail-1/replay", nil))
	if wReplay.Code != http.StatusOK || !strings.Contains(wReplay.Body.String(), `"action":"created"`) || len(ingestor.reqs) != 3 {
		t.Fatalf("replay failed: code=%d reqs=%d body=%s", wReplay.Code, len(ingestor.reqs), wReplay.Body.String())
	}
}
