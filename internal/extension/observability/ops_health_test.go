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
}
