package observability

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

func startSelfSignedTLSServer(t *testing.T, notAfter time.Time) (string, func()) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test.infohub.local"},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost", "test.infohub.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatalf("tls listen: %v", err)
	}
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			_ = c.(*tls.Conn).Handshake()
			_ = c.Close()
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func TestProbeTLSHealth_CriticalAndOK(t *testing.T) {
	ctx := context.Background()
	addrSoon, closeSoon := startSelfSignedTLSServer(t, time.Now().Add(10*24*time.Hour))
	defer closeSoon()
	hSoon := ProbeTLSHealth(ctx, addrSoon, true)
	if hSoon.Status != "critical" || hSoon.DaysLeft > 14 {
		t.Fatalf("expected critical TLS status for 10d cert, got %+v", hSoon)
	}

	addrOK, closeOK := startSelfSignedTLSServer(t, time.Now().Add(60*24*time.Hour))
	defer closeOK()
	hOK := ProbeTLSHealth(ctx, addrOK, true)
	if hOK.Status != "ok" || hOK.DaysLeft < 55 {
		t.Fatalf("expected ok TLS status for 60d cert, got %+v", hOK)
	}
}

func TestInspectBackupHealth_ManifestAndHostManaged(t *testing.T) {
	missing := inspectBackupHealth(filepath.Join(t.TempDir(), "not-exist"))
	if missing.Status != "host_managed" {
		t.Fatalf("expected host_managed for missing dir, got %+v", missing)
	}

	tmp := t.TempDir()
	snapDir := filepath.Join(tmp, "backup-20261228-020000")
	if err := os.MkdirAll(snapDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	manifest := map[string]any{
		"created_at":       time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339),
		"data_files_count": 42,
		"table_counts":     map[string]int64{"knowledges": 120},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(snapDir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	ok := inspectBackupHealth(tmp)
	if ok.Status != "ok" || ok.DataFilesCount != 42 || ok.SnapshotName != "backup-20261228-020000" {
		t.Fatalf("unexpected backup health: %+v", ok)
	}
}

func TestOpsHealth_TraceSLATenantIsolationAndEndpoint(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	stmts := []string{
		`CREATE TABLE observability_traces (id TEXT PRIMARY KEY, tenant_id INTEGER, user_id TEXT, duration_ms INTEGER, status TEXT, error_count INTEGER, models TEXT, started_at DATETIME);`,
		`CREATE TABLE knowledges (id TEXT PRIMARY KEY, tenant_id INTEGER, parse_status TEXT, title TEXT, file_type TEXT, deleted_at DATETIME);`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
	now := time.Now().UTC()
	durations := []int64{100, 200, 300, 400, 1200}
	for i, d := range durations {
		errCnt := 0
		status := "completed"
		if i == 4 {
			errCnt = 1
			status = "failed"
		}
		db.Exec(`INSERT INTO observability_traces VALUES (?,?,?,?,?,?,?,?)`,
			"t-"+string(rune('a'+i)), 10000, "u1", d, status, errCnt, `["qwen"]`, now.Add(-time.Duration(i)*time.Minute))
	}
	// 另一租户高耗时 trace，不得混入租户 10000 视角
	db.Exec(`INSERT INTO observability_traces VALUES ('t-other', 20000, 'u2', 99999, 'completed', 0, '["gpt"]', ?)`, now)
	db.Exec(`INSERT INTO knowledges VALUES ('k1', 10000, 'failed', '规范文档', 'md', NULL), ('k2', 10000, 'completed', '群聊图片-20261223', 'png', NULL), ('k3', 10000, 'completed', '报价截图', 'jpg', NULL)`)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.TenantIDContextKey, uint64(10000))
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	RegisterRoutes(r.Group("/api/v1"), NewHandler(NewStoreWithDB(db)), stubObsGuards{})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ext/observability/ops-health?days=7", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Success bool              `json:"success"`
		Data    OpsHealthOverview `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode resp: %v", err)
	}
	sla := resp.Data.TraceSLA
	if sla.TotalTraces != 5 || sla.ErrorTraces != 1 || sla.P50MS != 300 || sla.P95MS != 1200 {
		t.Fatalf("unexpected SLA metrics: %+v", sla)
	}
	if len(sla.SlowTraces) == 0 || sla.SlowTraces[0].ID != "t-e" {
		t.Fatalf("expected t-e as slowest trace for tenant 10000, got %+v", sla.SlowTraces)
	}
	if resp.Data.Governance.FailedDocsCount != 1 || resp.Data.Governance.TotalDocsCount != 3 || resp.Data.Governance.OCRImageDocsCount != 2 {
		t.Fatalf("expected Failed=1 Total=3 OCRImages=2, got %+v", resp.Data.Governance)
	}
	if resp.Data.Database.Driver != "sqlite" || len(resp.Data.Database.TableStats) == 0 {
		t.Fatalf("expected sqlite table stats, got %+v", resp.Data.Database)
	}
	// 非系统管理员视角只能看到本租户行（不得包含租户 20000 的 t-other）
	for _, ts := range resp.Data.Database.TableStats {
		if ts.TableName == "observability_traces" && ts.RowCount != 5 {
			t.Fatalf("expected tenant-scoped trace count 5, got %d", ts.RowCount)
		}
	}
}

func TestCoreTableStaticSpecsUseRealTableNames(t *testing.T) {
	found := map[string]bool{}
	for _, spec := range coreTableStaticSpecs {
		found[spec.name] = true
	}
	for _, want := range []string{"qa_feedback_records", "chat_capture_candidates"} {
		if !found[want] {
			t.Fatalf("missing corrected table name %q in coreTableStaticSpecs", want)
		}
	}
	for _, bad := range []string{"qa_feedbacks", "chat_capture_messages"} {
		if found[bad] {
			t.Fatalf("stale wrong table name %q still present in coreTableStaticSpecs", bad)
		}
	}
}

func TestMCPRenewalReminderAPI_GetUpdateReset(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.TenantIDContextKey, uint64(10000))
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	RegisterRoutes(r.Group("/api/v1"), NewHandler(NewStoreWithDB(db)), stubObsGuards{})

	// 1. GET 自动初始化默认 6 天/10 点提醒
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api/v1/ext/observability/reminders/mcp-renewal", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("GET expected 200, got %d body=%s", w1.Code, w1.Body.String())
	}
	var getResp struct {
		Success bool `json:"success"`
		Data    struct {
			IntervalDays int    `json:"interval_days"`
			NotifyHour   int    `json:"notify_hour"`
			Enabled      bool   `json:"enabled"`
			TargetChatID string `json:"target_chat_ids"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w1.Body.Bytes(), &getResp); err != nil || !getResp.Success || getResp.Data.IntervalDays != 6 || getResp.Data.NotifyHour != 10 {
		t.Fatalf("unexpected GET resp: %s err=%v", w1.Body.String(), err)
	}

	// 2. PUT 修改接收人与提醒时间
	body := `{"enabled":true,"interval_days":6,"notify_hour":9,"target_chat_ids":"YeZhenBang","webhook_url":""}`
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPut, "/api/v1/ext/observability/reminders/mcp-renewal", strings.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), `"target_chat_ids":"YeZhenBang"`) {
		t.Fatalf("PUT expected 200 with YeZhenBang, got %d body=%s", w2.Code, w2.Body.String())
	}

	// 3. POST reset 重置倒计时
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, httptest.NewRequest(http.MethodPost, "/api/v1/ext/observability/reminders/mcp-renewal/reset", nil))
	if w3.Code != http.StatusOK || !strings.Contains(w3.Body.String(), `"success":true`) {
		t.Fatalf("RESET expected 200, got %d body=%s", w3.Code, w3.Body.String())
	}

	// 4. Webhook URL 保存后 GET/PUT 必须脱敏回传，且回填脱敏串不得覆盖真实密钥
	secretHook := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=supersecret12345678"
	bodyHook := `{"enabled":true,"interval_days":6,"notify_hour":9,"target_chat_ids":"YeZhenBang","webhook_url":"` + secretHook + `"}`
	w4 := httptest.NewRecorder()
	req4 := httptest.NewRequest(http.MethodPut, "/api/v1/ext/observability/reminders/mcp-renewal", strings.NewReader(bodyHook))
	req4.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w4, req4)
	if w4.Code != http.StatusOK || strings.Contains(w4.Body.String(), "supersecret12345678") || !strings.Contains(w4.Body.String(), `"webhook_configured":true`) {
		t.Fatalf("expected masked webhook response, got %d body=%s", w4.Code, w4.Body.String())
	}
	var maskedResp struct {
		Data struct {
			WebhookURL string `json:"webhook_url"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w4.Body.Bytes(), &maskedResp)
	bodyPreserve := `{"enabled":true,"interval_days":6,"notify_hour":10,"target_chat_ids":"YeZhenBang","webhook_url":"` + maskedResp.Data.WebhookURL + `"}`
	w5 := httptest.NewRecorder()
	req5 := httptest.NewRequest(http.MethodPut, "/api/v1/ext/observability/reminders/mcp-renewal", strings.NewReader(bodyPreserve))
	req5.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w5, req5)
	if w5.Code != http.StatusOK {
		t.Fatalf("expected preserve masked webhook PUT 200, got %d body=%s", w5.Code, w5.Body.String())
	}
	var stored struct {
		WebhookURL string `gorm:"column:webhook_url"`
	}
	if err := db.Table("ops_periodic_reminders").Select("webhook_url").Take(&stored).Error; err != nil || stored.WebhookURL != secretHook {
		t.Fatalf("expected real webhook preserved in DB, got %q err=%v", stored.WebhookURL, err)
	}
}
