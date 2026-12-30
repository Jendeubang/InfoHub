package wecomnotify

import (
	"bytes"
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
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

type noopOpsGuards struct{}

func (noopOpsGuards) SystemAdmin() gin.HandlerFunc { return func(c *gin.Context) { c.Next() } }

func TestOpsHealthChecksFailedDocsAndTraceErrors(t *testing.T) {
	db := newNotifyTestDB(t)
	now := time.Now().UTC()
	_ = db.Exec(`INSERT INTO knowledges VALUES ('k-fail-1', 10000, 'ASR测试音频.wav', 'failed', 'dial tcp: connection refused', ?, NULL)`, now).Error
	_ = db.Exec(`INSERT INTO knowledges VALUES ('k-ok-1', 10000, '正常制度.md', 'completed', '', ?, NULL)`, now).Error
	_ = db.Exec(`INSERT INTO observability_traces VALUES ('t-1', 'failed', 1, ?)`, now.Add(-5*time.Minute)).Error
	_ = db.Exec(`INSERT INTO observability_traces VALUES ('t-2', 'completed', 2, ?)`, now.Add(-10*time.Minute)).Error
	_ = db.Exec(`INSERT INTO observability_traces VALUES ('t-3', 'failed', 1, ?)`, now.Add(-15*time.Minute)).Error

	sender := &fakeSender{}
	svc := NewService(db, sender, "fallback-ops", 30)
	svc.syncDispatch = true

	rep1 := svc.CheckOpsHealthOnce(context.Background())
	if rep1.FailedDocsCount != 1 || rep1.RecentErrorTraces != 3 || rep1.OpsAlertsSent != 2 {
		t.Fatalf("unexpected first ops report: %+v", rep1)
	}
	// 同日/同小时重复巡检应去重，不再轰炸告警
	rep2 := svc.CheckOpsHealthOnce(context.Background())
	if rep2.OpsAlertsSent != 0 {
		t.Fatalf("expected deduplicated second scan OpsAlertsSent=0, got %d", rep2.OpsAlertsSent)
	}
}

func TestHealTransientFailedDocsOnlyRetriesTransientOnce(t *testing.T) {
	db := newNotifyTestDB(t)
	now := time.Now().UTC()
	_ = db.Exec(`INSERT INTO knowledges VALUES ('k-transient', 10000, 'ASR测试音频.wav', 'failed', 'Post "http://host.docker.internal:9000": connection refused', ?, NULL)`, now).Error
	_ = db.Exec(`INSERT INTO knowledges VALUES ('k-corrupt', 10000, '损坏文件.pdf', 'failed', 'unsupported corrupt pdf header', ?, NULL)`, now).Error

	svc := NewService(db, &fakeSender{}, "", 30)
	var called []string
	reparseFn := func(_ context.Context, _ uint64, knowledgeID string) error {
		called = append(called, knowledgeID)
		return nil
	}

	n1 := svc.HealTransientFailedDocsOnce(context.Background(), reparseFn)
	n2 := svc.HealTransientFailedDocsOnce(context.Background(), reparseFn)
	if n1 != 1 || n2 != 0 || len(called) != 1 || called[0] != "k-transient" {
		t.Fatalf("unexpected transient heal result: n1=%d n2=%d called=%v", n1, n2, called)
	}
}

func TestOpsHandlerNotifyAlertAuthAndDispatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newNotifyTestDB(t)
	sender := &fakeSender{}
	svc := NewService(db, sender, "", 30)
	svc.syncDispatch = true

	r := gin.New()
	v1 := r.Group("/api/v1")
	RegisterOpsRoutes(v1, NewOpsHandler(svc, nil, "secret-ops-tok"), noopOpsGuards{})

	body, _ := json.Marshal(OpsAlertEvent{
		Level:      "critical",
		Category:   "backup",
		Title:      "每日定时备份失败",
		Detail:     "pg_dump exited with code 1",
		ActionHint: "请检查磁盘空间与 PostgreSQL 状态",
	})

	// 1. 无 token 拒绝 (401)
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/ext/ops/notify-alert", bytes.NewReader(body))
	req1.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", w1.Code)
	}

	// 2. 携带合法 X-Ops-Token 成功推送给所有活跃系统管理员
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/ext/ops/notify-alert", bytes.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Ops-Token", "secret-ops-tok")
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid token, got %d body=%s", w2.Code, w2.Body.String())
	}
	if len(sender.msgs) != 2 || !strings.Contains(sender.msgs[0].Content, "每日定时备份失败") {
		t.Fatalf("expected 2 admin alerts dispatched, got %+v", sender.msgs)
	}

	// 3. 系统管理员通过控制台直连（无 X-Ops-Token）也可触发通知
	rAdmin := gin.New()
	rAdmin.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.SystemAdminContextKey, true)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	RegisterOpsRoutes(rAdmin.Group("/api/v1"), NewOpsHandler(svc, nil, "secret-ops-tok"), noopOpsGuards{})
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/ext/ops/notify-alert", bytes.NewReader(body))
	req3.Header.Set("Content-Type", "application/json")
	rAdmin.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK {
		t.Fatalf("expected 200 for system admin without token, got %d body=%s", w3.Code, w3.Body.String())
	}
}

func TestProbeTLSCertStatus_ExpiringAndHealthy(t *testing.T) {
	makeServer := func(notAfter time.Time) (string, func()) {
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("gen key: %v", err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(2),
			Subject:      pkix.Name{CommonName: "xzfjs.test"},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     notAfter,
			KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
		if err != nil {
			t.Fatalf("create cert: %v", err)
		}
		ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
			Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
		})
		if err != nil {
			t.Fatalf("listen: %v", err)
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

	addrSoon, closeSoon := makeServer(time.Now().Add(10 * 24 * time.Hour))
	defer closeSoon()
	subj, _, daysLeft, err := ProbeTLSCertStatus(context.Background(), addrSoon, true)
	if err != nil || subj != "xzfjs.test" || daysLeft > 14 {
		t.Fatalf("expected expiring cert <=14d, got subj=%s days=%d err=%v", subj, daysLeft, err)
	}

	addrOK, closeOK := makeServer(time.Now().Add(60 * 24 * time.Hour))
	defer closeOK()
	_, _, daysOK, err := ProbeTLSCertStatus(context.Background(), addrOK, true)
	if err != nil || daysOK < 55 {
		t.Fatalf("expected healthy cert >=55d, got days=%d err=%v", daysOK, err)
	}
}
