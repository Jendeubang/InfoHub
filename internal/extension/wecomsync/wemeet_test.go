package wecomsync

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

func TestSignWemeetRequest_OfficialSpec(t *testing.T) {
	sig := SignWemeetRequest(
		"sk_test_secret_key",
		"ak_test_secret_id",
		"GET",
		"/v1/records?end_time=1700086400&page=1&page_size=20&start_time=1700000000",
		"",
		"123456",
		"1700086400",
	)
	expectedStr := "GET\nX-TC-Key=ak_test_secret_id&X-TC-Nonce=123456&X-TC-Timestamp=1700086400\n/v1/records?end_time=1700086400&page=1&page_size=20&start_time=1700000000\n"
	mac := hmac.New(sha256.New, []byte("sk_test_secret_key"))
	mac.Write([]byte(expectedStr))
	want := base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(mac.Sum(nil))))
	if sig != want {
		t.Fatalf("signature mismatch:\n got=%s\nwant=%s", sig, want)
	}
}

func TestWemeetClient_FetchRecordings_MinutesAndFallback(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 校验下载回退文件路由（不走 API 签名）
		if r.URL.Path == "/dl/summary.txt" {
			_, _ = w.Write([]byte("回退接口拉取的会议纪要摘要：确定 Q4 上线节奏。"))
			return
		}
		if r.URL.Path == "/dl/transcript.txt" {
			_, _ = w.Write([]byte("李四：周三完成压测。"))
			return
		}

		// 校验官方鉴权头与签名
		if r.Header.Get("AppId") != "app-001" || r.Header.Get("SdkId") != "sdk-002" || r.Header.Get("X-TC-Registered") != "1" {
			http.Error(w, `{"error_info":{"error_code":401,"message":"missing headers"}}`, http.StatusUnauthorized)
			return
		}
		wantSig := SignWemeetRequest(
			"sk-secret",
			"sid-key",
			r.Method,
			r.URL.RequestURI(),
			"",
			r.Header.Get("X-TC-Nonce"),
			r.Header.Get("X-TC-Timestamp"),
		)
		if r.Header.Get("X-TC-Signature") != wantSig {
			http.Error(w, `{"error_info":{"error_code":400,"message":"signature mismatch"}}`, http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/records":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":  2,
				"current_size": 2,
				"current_page": 1,
				"total_page":   1,
				"record_meetings": []map[string]any{
					{
						"meeting_record_id": "mr-1",
						"meeting_id":        "m-100",
						"meeting_code":      "123-456-789",
						"subject":           "小智蜂产品架构评审会",
						"host_user_id":      "zhangsan",
						"media_start_time":  1765760400000,
						"state":             3,
						"record_files": []map[string]any{
							{
								"record_file_id":    "rf-100",
								"record_start_time": 1765760400000,
								"record_end_time":   1765763100000,
							},
						},
					},
					{
						"meeting_record_id": "mr-2",
						"meeting_id":        "m-200",
						"meeting_code":      "987-654-321",
						"subject":           "客户交付复盘会",
						"host_user_id":      "lisi",
						"media_start_time":  1765764000000,
						"state":             3,
						"record_files": []map[string]any{
							{
								"record_file_id":    "rf-200",
								"record_start_time": 1765764000000,
								"record_end_time":   1765765800000,
							},
						},
					},
				},
			})
		case "/v1/records/transcripts/details":
			if r.URL.Query().Get("record_file_id") == "rf-100" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"minutes": map[string]any{
						"summary":  "完成腾讯云部署方案评审，确定采用 Caddy 自动 HTTPS。",
						"keywords": []string{"InfoHub", "腾讯云", "Caddy"},
						"chapters": []map[string]any{
							{"title": "部署架构", "summary": "4C4G 采用云端模型+容器限额。"},
						},
						"todos": []map[string]any{
							{"content": "完成域名 ICP 备案", "assignee": "叶振邦"},
						},
					},
					"paragraphs": []map[string]any{
						{
							"pid":        "p1",
							"start_time": 12000,
							"speaker_info": map[string]any{
								"userid":   "zhangsan",
								"username": "张三",
							},
							"sentences": []map[string]any{
								{"text": "大家确认一下腾讯云公网安全组端口。"},
							},
						},
					},
					"more": false,
				})
			} else {
				// 模拟 rf-200 在 transcripts/details 暂无结构化数据，触发 addresses 回退
				_ = json.NewEncoder(w).Encode(map[string]any{})
			}
		case "/v1/addresses/rf-200":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"record_file_id": "rf-200",
				"meeting_id":     "m-200",
				"meeting_summary": []map[string]any{
					{"download_address": srv.URL + "/dl/summary.txt", "file_type": "txt"},
				},
				"ai_meeting_transcripts": []map[string]any{
					{"download_address": srv.URL + "/dl/transcript.txt", "file_type": "txt"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewWemeetClient(WemeetCredential{
		AppID:          "app-001",
		SdkID:          "sdk-002",
		SecretID:       "sid-key",
		SecretKey:      "sk-secret",
		OperatorID:     "admin_op",
		OperatorIDType: 1,
		APIBase:        srv.URL,
	})
	client.skipBaseValidation = true

	testRes, err := client.TestConnection(context.Background())
	if err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	if !testRes.OK || testRes.TotalRecords24h != 2 {
		t.Fatalf("unexpected test result: %+v", testRes)
	}

	docs, err := client.FetchRecordings(context.Background(), 48, "")
	if err != nil {
		t.Fatalf("FetchRecordings failed: %v", err)
	}
	if len(docs) != 2 {
		t.Fatalf("expected 2 docs, got %d", len(docs))
	}
	md1 := string(docs[0].Content)
	if !strings.Contains(md1, "小智蜂产品架构评审会") || !strings.Contains(md1, "完成域名 ICP 备案") || !strings.Contains(md1, "**[00:12] 张三**") {
		t.Fatalf("unexpected markdown for doc[0]:\n%s", md1)
	}
	md2 := string(docs[1].Content)
	if !strings.Contains(md2, "回退接口拉取的会议纪要摘要") || !strings.Contains(md2, "李四：周三完成压测") {
		t.Fatalf("unexpected fallback markdown for doc[1]:\n%s", md2)
	}
}

func TestWemeetCredential_EncryptionAndSyncIdempotency(t *testing.T) {
	t.Setenv("SYSTEM_AES_KEY", "0123456789abcdef0123456789abcdef")

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	store := NewStore(db)
	ctx := context.Background()

	// 保存凭证并验证数据库内已加密存储
	saved, err := store.UpsertWemeetCredential(ctx, &WemeetCredential{
		TenantID:       1,
		AppID:          "corp-app-id",
		SdkID:          "corp-sdk-id",
		SecretID:       "corp-secret-id",
		SecretKey:      "super-secret-key-plain",
		OperatorID:     "admin01",
		OperatorIDType: 1,
		WebhookToken:   "wh-tok",
		WebhookAESKey:  "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG",
		UpdatedBy:      "tester",
	})
	if err != nil {
		t.Fatalf("UpsertWemeetCredential: %v", err)
	}
	if saved.SecretKey != "super-secret-key-plain" {
		t.Fatalf("decrypted secret mismatch: %q", saved.SecretKey)
	}

	var rawRow struct {
		SecretKey     string
		WebhookAESKey string
	}
	if err := db.Table("wemeet_credentials").Where("tenant_id = 1").Select("secret_key, webhook_aes_key").Scan(&rawRow).Error; err != nil {
		t.Fatalf("inspect raw row: %v", err)
	}
	if !strings.HasPrefix(rawRow.SecretKey, "enc:v1:") || strings.Contains(rawRow.SecretKey, "super-secret") {
		t.Fatalf("secret_key was NOT encrypted at rest: %q", rawRow.SecretKey)
	}
	if !strings.HasPrefix(rawRow.WebhookAESKey, "enc:v1:") {
		t.Fatalf("webhook_aes_key was NOT encrypted at rest: %q", rawRow.WebhookAESKey)
	}

	// 部分更新（SecretKey 留空）必须保留原有加密密钥
	updated, err := store.UpsertWemeetCredential(ctx, &WemeetCredential{
		TenantID:   1,
		AppID:      "corp-app-id",
		SecretID:   "corp-secret-id",
		OperatorID: "admin02",
	})
	if err != nil {
		t.Fatalf("partial UpsertWemeetCredential: %v", err)
	}
	if updated.SecretKey != "super-secret-key-plain" || updated.OperatorID != "admin02" {
		t.Fatalf("partial update did not preserve secret: %+v", updated)
	}

	// 端到端测试 SyncConfig(SourceTypeWemeet) 幂等入库
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/records":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count": 1, "current_page": 1, "total_page": 1,
				"record_meetings": []map[string]any{
					{
						"meeting_id": "m-999", "meeting_code": "111-222-333", "subject": "周会纪要",
						"record_files": []map[string]any{{"record_file_id": "rf-999"}},
					},
				},
			})
		case "/v1/records/transcripts/details":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"minutes": map[string]any{"summary": "本周计划推进 InfoHub 上线。"},
			})
		}
	}))
	defer srv.Close()

	_, _ = store.UpsertWemeetCredential(ctx, &WemeetCredential{
		TenantID: 1, AppID: "corp-app-id", SecretID: "corp-secret-id", APIBase: srv.URL,
	})

	fakeKS := &fakeKnowledge{}
	svc := NewService(store, fakeKS, NewFixtureProvider())
	svc.wemeetClientFactory = func(c WemeetCredential) *WemeetClient {
		cl := NewWemeetClient(c)
		cl.skipBaseValidation = true
		return cl
	}

	cfg := &SyncConfig{
		ID: "cfg-wemeet-1", TenantID: 1, Name: "全员腾讯会议", SourceType: SourceTypeWemeet,
		TargetKBID: "kb-1", SensitivityLevel: types.SensitivityInternal, LookbackHours: 24, Enabled: true,
	}
	if err := store.UpsertConfig(ctx, cfg); err != nil {
		t.Fatalf("UpsertConfig: %v", err)
	}

	res1, err := svc.SyncConfig(ctx, 1, cfg.ID)
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if res1.Fetched != 1 || res1.Created != 1 || res1.Skipped != 0 {
		t.Fatalf("unexpected first sync result: %+v", res1)
	}

	// 第二次同步内容未变必须跳过（真幂等）
	res2, err := svc.SyncConfig(ctx, 1, cfg.ID)
	if err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if res2.Created != 0 || res2.Skipped != 1 {
		t.Fatalf("expected second sync skipped=1, got: %+v", res2)
	}
}

func encryptTestWemeetPayload(t *testing.T, encodingAESKey string, plain []byte) string {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(encodingAESKey + "=")
	if err != nil || len(key) != 32 {
		t.Fatalf("bad test aes key: %v", err)
	}
	var buf bytes.Buffer
	buf.WriteString("0123456789abcdef") // 16-byte random
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(plain)))
	buf.Write(lenBuf[:])
	buf.Write(plain)
	buf.WriteString("app-001")
	pad := 32 - (buf.Len() % 32)
	buf.Write(bytes.Repeat([]byte{byte(pad)}, pad))
	block, _ := aes.NewCipher(key)
	out := make([]byte, buf.Len())
	cipher.NewCBCEncrypter(block, key[:16]).CryptBlocks(out, buf.Bytes())
	return base64.StdEncoding.EncodeToString(out)
}

func makeTestWemeetSig(token, ts, nonce, data string) string {
	parts := []string{token, ts, nonce, data}
	sort.Strings(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	return hex.EncodeToString(sum[:])
}

func TestWemeetWebhook_VerifyAndRejectInvalid(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	store := NewStore(db)
	aesKey := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	token := "wemeet-wh-token-123"
	_, err = store.UpsertWemeetCredential(context.Background(), &WemeetCredential{
		TenantID: 1, AppID: "a", SecretID: "s", SecretKey: "k",
		WebhookToken: token, WebhookAESKey: aesKey,
	})
	if err != nil {
		t.Fatalf("save cred: %v", err)
	}

	svc := NewService(store, &fakeKnowledge{}, NewFixtureProvider())
	h := NewHandler(svc, store)
	r := gin.New()
	r.GET("/webhook", h.WemeetWebhookVerify)
	r.POST("/webhook", h.WemeetWebhookEvent)

	// 1. GET URL 校验成功
	encCheck := encryptTestWemeetPayload(t, aesKey, []byte("hello-wemeet-check"))
	ts := fmt.Sprintf("%d", time.Now().Unix())
	nonce := "998877"
	sig := makeTestWemeetSig(token, ts, nonce, encCheck)

	req := httptest.NewRequest(http.MethodGet, "/webhook?check_str="+url.QueryEscape(encCheck), nil)
	req.Header.Set("timestamp", ts)
	req.Header.Set("nonce", nonce)
	req.Header.Set("signature", sig)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello-wemeet-check" {
		t.Fatalf("webhook verify failed: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// 2. 篡改签名必须拒绝 403
	badReq := httptest.NewRequest(http.MethodGet, "/webhook?check_str="+url.QueryEscape(encCheck), nil)
	badReq.Header.Set("timestamp", ts)
	badReq.Header.Set("nonce", nonce)
	badReq.Header.Set("signature", "deadbeef")
	badRec := httptest.NewRecorder()
	r.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad signature, got %d", badRec.Code)
	}

	// 3. POST 事件推送验签通过返回 200
	encEv := encryptTestWemeetPayload(t, aesKey, []byte(`{"event":"recording.completed","payload":[]}`))
	evSig := makeTestWemeetSig(token, ts, nonce, encEv)
	bodyBytes, _ := json.Marshal(map[string]string{"data": encEv})
	evReq := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(bodyBytes))
	evReq.Header.Set("Content-Type", "application/json")
	evReq.Header.Set("timestamp", ts)
	evReq.Header.Set("nonce", nonce)
	evReq.Header.Set("signature", evSig)
	evRec := httptest.NewRecorder()
	r.ServeHTTP(evRec, evReq)
	if evRec.Code != http.StatusOK {
		t.Fatalf("webhook event failed: code=%d body=%q", evRec.Code, evRec.Body.String())
	}
}

type capturingKnowledgeService struct {
	interfaces.KnowledgeService
	db       *gorm.DB
	uploads  []capturedUpload
	seq      int
}

type capturedUpload struct {
	KBID     string
	FileName string
	Content  string
	Metadata map[string]string
	Channel  string
	DocID    string
}

func (c *capturingKnowledgeService) CreateKnowledgeFromFile(
	ctx context.Context, kbID string, file *multipart.FileHeader,
	metadata map[string]string, _ *bool, customFileName string, _ []string, channel string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	f, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	c.seq++
	docID := fmt.Sprintf("kb-doc-%d", c.seq)
	c.uploads = append(c.uploads, capturedUpload{
		KBID:     kbID,
		FileName: customFileName,
		Content:  string(raw),
		Metadata: metadata,
		Channel:  channel,
		DocID:    docID,
	})
	// 模拟真实入库写入 knowledges 与 doc_lifecycle 记录，供治理密级回写与台账解析态读取
	tenantID, _ := types.TenantIDFromContext(ctx)
	_ = c.db.Exec(
		`INSERT INTO knowledges (id, tenant_id, parse_status, error_message, updated_at, deleted_at) VALUES (?, ?, 'completed', '', CURRENT_TIMESTAMP, NULL)`,
		docID, tenantID,
	).Error
	_ = c.db.Exec(
		`INSERT INTO doc_lifecycle (knowledge_id, tenant_id, sensitivity_level, owner_dept_id, updated_at) VALUES (?, ?, 'INTERNAL', 0, CURRENT_TIMESTAMP)`,
		docID, tenantID,
	).Error
	return &types.Knowledge{ID: docID, Title: customFileName}, nil
}

func (c *capturingKnowledgeService) DeleteKnowledge(_ context.Context, _ string) error { return nil }

type passthroughAdminGuard struct{}

func (passthroughAdminGuard) Admin() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.TenantIDContextKey, uint64(10001))
		ctx = context.WithValue(ctx, types.UserIDContextKey, "admin-tester")
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// TestWemeetEndToEnd_HTTPAPI_Credential_Sync_KnowledgeAndGovernance 模拟完整生产链路：
// 前端保存加密凭证 -> 测试连通性 -> 创建腾讯会议同步策略 -> 立即同步 -> 校验 Markdown 纪要真实写入知识库
// -> 校验密级与归口部门落盘 doc_lifecycle -> 校验台账已入库且解析态=completed -> 二次同步幂等跳过。
func TestWemeetEndToEnd_HTTPAPI_Credential_Sync_KnowledgeAndGovernance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("SYSTEM_AES_KEY", "abcdef0123456789abcdef0123456789")

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	// 创建校验链路所需的最小表结构
	for _, ddl := range []string{
		`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, tenant_id INTEGER, deleted_at DATETIME)`,
		`CREATE TABLE knowledges (id TEXT PRIMARY KEY, tenant_id INTEGER, parse_status TEXT, error_message TEXT, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE doc_lifecycle (knowledge_id TEXT PRIMARY KEY, tenant_id INTEGER, sensitivity_level TEXT, owner_dept_id INTEGER, updated_at DATETIME)`,
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("create table: %v", err)
		}
	}
	if err := db.Exec(`INSERT INTO knowledge_bases (id, tenant_id, deleted_at) VALUES ('kb-tech', 10001, NULL)`).Error; err != nil {
		t.Fatalf("seed kb: %v", err)
	}

	// 启动模拟腾讯会议商业版/企业版云端服务器
	mockWemeet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantSig := SignWemeetRequest("demo-secret-key", "demo-secret-id", r.Method, r.URL.RequestURI(), "", r.Header.Get("X-TC-Nonce"), r.Header.Get("X-TC-Timestamp"))
		if r.Header.Get("X-TC-Signature") != wantSig {
			http.Error(w, `{"error_info":{"error_code":401,"message":"invalid signature"}}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/records":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count": 1, "current_page": 1, "total_page": 1,
				"record_meetings": []map[string]any{
					{
						"meeting_record_id": "rec-001",
						"meeting_id":        "mtg-e2e-001",
						"meeting_code":      "556-778-990",
						"subject":           "小智蜂技术研发周例会",
						"host_user_id":      "yezhenbang",
						"media_start_time":  1765760400000,
						"state":             3,
						"record_files": []map[string]any{
							{"record_file_id": "file-e2e-001", "record_start_time": 1765760400000, "record_end_time": 1765762200000},
						},
					},
				},
			})
		case "/v1/records/transcripts/details":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"minutes": map[string]any{
					"summary":  "确认了 InfoHub 腾讯云上线排期与部门权限隔离规则。",
					"keywords": []string{"InfoHub", "部门隔离", "腾讯会议"},
					"chapters": []map[string]any{
						{"title": "权限方案", "summary": "按企微 5 个部门分别隔离知识库。"},
					},
					"todos": []map[string]any{
						{"content": "完成域名备案与 SSL 证书绑定", "assignee": "技术开发部"},
					},
				},
				"paragraphs": []map[string]any{
					{
						"pid": "p1", "start_time": 5000,
						"speaker_info": map[string]any{"userid": "yezhenbang", "username": "叶振邦"},
						"sentences":    []map[string]any{{"text": "独立版腾讯会议的智能纪要也要自动沉淀进技术部知识库。"}},
					},
				},
				"more": false,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockWemeet.Close()

	store := NewStore(db)
	capKS := &capturingKnowledgeService{db: db}
	svc := NewService(store, capKS, NewFixtureProvider())
	svc.skipBaseValidation = true
	svc.wemeetClientFactory = func(c WemeetCredential) *WemeetClient {
		cl := NewWemeetClient(c)
		cl.skipBaseValidation = true
		return cl
	}
	h := NewHandler(svc, store)
	h.skipBaseValidation = true

	router := gin.New()
	v1 := router.Group("/api/v1")
	RegisterRoutes(v1, h, passthroughAdminGuard{})

	doJSON := func(method, path string, payload any) *httptest.ResponseRecorder {
		var body io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			body = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, body)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Step 1: 前端保存凭证
	rec := doJSON(http.MethodPut, "/api/v1/ext/wecom-workspace/wemeet/credential", map[string]any{
		"app_id": "corp-xiaozhifeng", "sdk_id": "sdk-001",
		"secret_id": "demo-secret-id", "secret_key": "demo-secret-key",
		"operator_id": "yezhenbang", "operator_id_type": 1, "api_base": mockWemeet.URL,
	})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "demo-secret-key") {
		t.Fatalf("save credential failed or leaked secret: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Step 2: 测试连通性
	rec = doJSON(http.MethodPost, "/api/v1/ext/wecom-workspace/wemeet/test", map[string]any{})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total_records_24h":1`) {
		t.Fatalf("test connection failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Step 3: 新建腾讯会议同步策略（归口部门=2、密级=RESTRICTED）
	deptID := int64(2)
	rec = doJSON(http.MethodPut, "/api/v1/ext/wecom-workspace/configs", map[string]any{
		"name": "技术部腾讯会议自动沉淀", "source_type": "wemeet", "target_kb_id": "kb-tech",
		"sensitivity_level": "RESTRICTED", "owner_dept_id": deptID, "lookback_hours": 72, "sync_interval_minutes": 30,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("upsert config failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	var cfgResp struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cfgResp)
	if cfgResp.Data.ID == "" {
		t.Fatalf("missing config id: %s", rec.Body.String())
	}

	// Step 4: 触发立即同步
	rec = doJSON(http.MethodPost, "/api/v1/ext/wecom-workspace/configs/"+cfgResp.Data.ID+"/sync", map[string]any{})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"created":1`) {
		t.Fatalf("sync failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Step 5: 校验真实传入知识库的 Markdown 文件内容
	if len(capKS.uploads) != 1 {
		t.Fatalf("expected 1 uploaded doc, got %d", len(capKS.uploads))
	}
	up := capKS.uploads[0]
	if up.KBID != "kb-tech" || !strings.HasSuffix(up.FileName, "小智蜂技术研发周例会.md") {
		t.Fatalf("unexpected upload target/filename: %+v", up)
	}
	for _, want := range []string{"腾讯会议（商业版/企业版）", "556-778-990", "AI 智能纪要", "完成域名备案与 SSL 证书绑定", "**[00:05] 叶振邦**"} {
		if !strings.Contains(up.Content, want) {
			t.Fatalf("uploaded markdown missing %q:\n%s", want, up.Content)
		}
	}

	// Step 6: 校验 doc_lifecycle 密级与归口部门已自动回写
	var gov struct {
		SensitivityLevel string
		OwnerDeptID      int64
	}
	if err := db.Table("doc_lifecycle").Where("knowledge_id = ?", up.DocID).Scan(&gov).Error; err != nil {
		t.Fatalf("query doc_lifecycle: %v", err)
	}
	if gov.SensitivityLevel != "RESTRICTED" || gov.OwnerDeptID != 2 {
		t.Fatalf("unexpected governance metadata: %+v", gov)
	}

	// Step 7: 校验同步台账已入库且 parse_status=completed
	rec = doJSON(http.MethodGet, "/api/v1/ext/wecom-workspace/items", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"synced"`) || !strings.Contains(rec.Body.String(), `"parse_status":"completed"`) {
		t.Fatalf("unexpected items response: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Step 8: 再次触发同步必须幂等跳过，不重复建文档
	rec = doJSON(http.MethodPost, "/api/v1/ext/wecom-workspace/configs/"+cfgResp.Data.ID+"/sync", map[string]any{})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"skipped":1`) || len(capKS.uploads) != 1 {
		t.Fatalf("expected idempotent skip: code=%d body=%s uploads=%d", rec.Code, rec.Body.String(), len(capKS.uploads))
	}
}
