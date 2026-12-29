package qafeedback

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

type noopGuards struct{}

func (noopGuards) Viewer() gin.HandlerFunc { return func(c *gin.Context) { c.Next() } }
func (noopGuards) Admin() gin.HandlerFunc  { return func(c *gin.Context) { c.Next() } }

type fakeFAQCreator struct {
	kbID     string
	fileName string
	content  string
}

func (f *fakeFAQCreator) CreateKnowledgeFromFile(
	_ context.Context, kbID string, file *multipart.FileHeader, _ map[string]string,
	_ *bool, customFileName string, _ []string, _ string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	f.kbID = kbID
	f.fileName = customFileName
	rc, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	f.content = string(b)
	return &types.Knowledge{ID: "kg-faq-001", KnowledgeBaseID: kbID, Title: customFileName}, nil
}

func newFeedbackTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Exec(`CREATE TABLE qa_feedback_records (
		id TEXT PRIMARY KEY, tenant_id INTEGER NOT NULL, session_id TEXT DEFAULT '',
		message_id TEXT DEFAULT '', request_id TEXT DEFAULT '', user_id TEXT DEFAULT '',
		user_name TEXT DEFAULT '', channel TEXT DEFAULT 'web', rating TEXT NOT NULL,
		reason_category TEXT DEFAULT '', comment TEXT DEFAULT '', query_text TEXT DEFAULT '',
		answer_text TEXT DEFAULT '', knowledge_base_id TEXT DEFAULT '', status TEXT DEFAULT 'open',
		resolved_knowledge_id TEXT DEFAULT '', resolved_by TEXT DEFAULT '', resolved_at DATETIME,
		created_at DATETIME, updated_at DATETIME
	)`).Error
	_ = db.Exec(`CREATE TABLE messages (
		id TEXT PRIMARY KEY, session_id TEXT, request_id TEXT, role TEXT, content TEXT,
		created_at DATETIME, deleted_at DATETIME
	)`).Error
	_ = db.Exec(`CREATE TABLE knowledge_bases (
		id TEXT PRIMARY KEY, tenant_id INTEGER, name TEXT, deleted_at DATETIME
	)`).Error
	_ = db.Exec(`INSERT INTO knowledge_bases VALUES ('kb-prod', 10000, '生产工艺库', NULL)`).Error

	now := time.Now().UTC()
	_ = db.Exec(`INSERT INTO messages VALUES ('m-u1', 'sess-1', 'req-1', 'user', 'ABS 烘料温度是多少？', ?, NULL)`, now.Add(-10*time.Second)).Error
	_ = db.Exec(`INSERT INTO messages VALUES ('m-a1', 'sess-1', 'req-1', 'assistant', 'ABS 烘料温度为 60 度', ?, NULL)`, now.Add(-5*time.Second)).Error
	return db
}

func TestFeedbackLifecycleAndResolveFAQ(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newFeedbackTestDB(t)
	store := NewStore(db)
	creator := &fakeFAQCreator{}
	h := NewHandler(store, creator)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(types.TenantIDContextKey.String(), uint64(10000))
		c.Set(types.UserContextKey.String(), &types.User{ID: "u-1", Username: "张三"})
		c.Next()
	})
	RegisterRoutes(r.Group("/api/v1"), h, noopGuards{})

	// 1. 提交点赞 -> 再切换为点踩（应幂等更新同一条记录，自动从 messages 补全问答正文）
	postJSON := func(path string, payload any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}

	wUp := postJSON("/api/v1/ext/qa-feedback", SubmitRequest{SessionID: "sess-1", MessageID: "m-a1", Rating: "up"})
	if wUp.Code != http.StatusOK {
		t.Fatalf("submit up failed: %d %s", wUp.Code, wUp.Body.String())
	}
	var upResp struct {
		Data FeedbackRecord `json:"data"`
	}
	_ = json.Unmarshal(wUp.Body.Bytes(), &upResp)
	if upResp.Data.Status != StatusPositive {
		t.Fatalf("expected positive status for upvote, got %+v", upResp.Data)
	}

	wDown := postJSON("/api/v1/ext/qa-feedback", SubmitRequest{
		SessionID: "sess-1", MessageID: "m-a1", Rating: "down",
		ReasonCategory: "inaccurate", Comment: "ABS 烘料温度应为 80℃，时间 2 小时",
	})
	if wDown.Code != http.StatusOK {
		t.Fatalf("submit down failed: %d %s", wDown.Code, wDown.Body.String())
	}
	var downResp struct {
		Data FeedbackRecord `json:"data"`
	}
	_ = json.Unmarshal(wDown.Body.Bytes(), &downResp)
	if downResp.Data.QueryText != "ABS 烘料温度是多少？" || downResp.Data.Status != StatusOpen {
		t.Fatalf("expected hydrated query & open status, got %+v", downResp.Data)
	}

	// 2. 查询我的评价映射
	wMine := httptest.NewRecorder()
	r.ServeHTTP(wMine, httptest.NewRequest(http.MethodGet, "/api/v1/ext/qa-feedback/mine?message_ids=m-a1,m-other", nil))
	if wMine.Code != http.StatusOK || !strings.Contains(wMine.Body.String(), `"m-a1":"down"`) {
		t.Fatalf("mine lookup failed: %d %s", wMine.Code, wMine.Body.String())
	}

	// 3. 查询坏例台账
	wGaps := httptest.NewRecorder()
	r.ServeHTTP(wGaps, httptest.NewRequest(http.MethodGet, "/api/v1/ext/qa-feedback/gaps?rating=down&status=open", nil))
	if wGaps.Code != http.StatusOK || !strings.Contains(wGaps.Body.String(), `"open_gap_count":1`) {
		t.Fatalf("list gaps failed: %d %s", wGaps.Code, wGaps.Body.String())
	}

	// 4. 一键沉淀为标准 FAQ
	wRes := postJSON("/api/v1/ext/qa-feedback/"+downResp.Data.ID+"/resolve-faq", ResolveFAQRequest{
		TargetKBID: "kb-prod",
		Question:   "ABS 原材料烘料温度与时间要求是多少？",
		Answer:     "根据《原材料烘料作业工艺规定》，ABS 烘料温度为 80°C，烘料时间为 2 小时。",
	})
	if wRes.Code != http.StatusOK {
		t.Fatalf("resolve faq failed: %d %s", wRes.Code, wRes.Body.String())
	}
	if creator.kbID != "kb-prod" || !strings.Contains(creator.content, "80°C") {
		t.Fatalf("unexpected created FAQ doc: kb=%s content=%s", creator.kbID, creator.content)
	}

	// 5. 核验台账状态已闭环为 resolved_faq
	updated, err := store.GetByID(context.Background(), 10000, downResp.Data.ID)
	if err != nil || updated.Status != StatusResolvedFAQ || updated.ResolvedKnowledgeID != "kg-faq-001" {
		t.Fatalf("expected resolved_faq status, got %+v err=%v", updated, err)
	}
}

func TestWecomFeedbackCommandHook(t *testing.T) {
	db := newFeedbackTestDB(t)
	store := NewStore(db)
	SetGlobalStore(store)
	defer SetGlobalStore(nil)

	if _, ok := ParseWecomFeedbackCommand("ABS 烘料温度是多少"); ok {
		t.Fatal("normal question must not be matched as feedback command")
	}
	reply, handled := TryHandleWecomFeedback(context.Background(), 10000, "sess-1", "YeZhenBang", "叶振邦", "纠偏：ABS 烘料温度是 80 度不是 60 度")
	if !handled || !strings.Contains(reply, "已收到您的纠偏反馈") {
		t.Fatalf("expected handled wecom feedback, got handled=%v reply=%q", handled, reply)
	}
	items, stats, err := store.ListGaps(context.Background(), 10000, RatingDown, StatusOpen, "all", 10)
	if err != nil || len(items) != 1 || stats.OpenGapCount != 1 {
		t.Fatalf("expected 1 open wecom gap, got len=%d stats=%+v err=%v", len(items), stats, err)
	}
	if items[0].Channel != ChannelWecom || items[0].QueryText != "ABS 烘料温度是多少？" {
		t.Fatalf("expected wecom channel and hydrated query, got %+v", items[0])
	}
}

func TestRecordZeroHitGapDedupeAndUserNameLookup(t *testing.T) {
	db := newFeedbackTestDB(t)
	_ = db.Exec(`CREATE TABLE wecom_user (id TEXT PRIMARY KEY, userid TEXT, name TEXT, local_user_id TEXT, deleted_at DATETIME)`).Error
	_ = db.Exec(`INSERT INTO wecom_user VALUES ('wu-1', 'yezb', '叶振邦', 'local-ye', NULL)`).Error
	store := NewStore(db)
	ctx := context.Background()

	// 1. 单字提问跳过不登记
	recShort, err := store.RecordZeroHitGap(ctx, 10000, "local-ye", "", "kb-prod", "啊", ChannelWecom)
	if err != nil || recShort != nil {
		t.Fatalf("expected short query skipped, got rec=%+v err=%v", recShort, err)
	}

	// 2. 正常零命中提问自动登记并反查企微姓名
	rec1, err := store.RecordZeroHitGap(ctx, 10000, "local-ye", "", "kb-prod", "公司年假怎么休？", ChannelWecom)
	if err != nil || rec1 == nil {
		t.Fatalf("first RecordZeroHitGap failed: %v", err)
	}
	if rec1.UserName != "叶振邦" || rec1.ReasonCategory != "missing_knowledge" || rec1.Status != StatusOpen {
		t.Fatalf("unexpected gap record: %+v", rec1)
	}

	// 3. 相同问题再次零命中应去重，不重复插表
	rec2, err := store.RecordZeroHitGap(ctx, 10000, "local-ye", "", "kb-prod", "  公司年假怎么休？ ", ChannelWecom)
	if err != nil || rec2 == nil || rec2.ID != rec1.ID {
		t.Fatalf("expected deduped gap id=%s, got %+v err=%v", rec1.ID, rec2, err)
	}
	items, stats, err := store.ListGaps(ctx, 10000, RatingDown, StatusOpen, "missing_knowledge", 10)
	if err != nil || len(items) != 1 || stats.OpenGapCount != 1 {
		t.Fatalf("expected exactly 1 deduped gap, got len=%d stats=%+v err=%v", len(items), stats, err)
	}
}
