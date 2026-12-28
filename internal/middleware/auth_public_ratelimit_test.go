package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/gin-gonic/gin"
)

func setupAuthRateLimitRouter(mw gin.HandlerFunc, handler gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Next()
		if len(c.Errors) > 0 && !c.Writer.Written() {
			if appErr, ok := c.Errors.Last().Err.(*apperrors.AppError); ok {
				c.JSON(appErr.HTTPCode, gin.H{"code": appErr.Code, "message": appErr.Message})
			}
		}
	})
	r.POST("/test", mw, handler)
	return r
}

func TestPublicAuthRateLimit_AllowsThenBlocks(t *testing.T) {
	orig := publicAuthLimiter
	publicAuthLimiter = newIPRateLimiter(time.Minute, 2)
	defer func() { publicAuthLimiter = orig }()

	r := setupAuthRateLimitRouter(PublicAuthRateLimit(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/test", nil)
		req.RemoteAddr = "203.0.113.10:1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: expected 200, got %d", i+1, w.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/test", nil)
	req.RemoteAddr = "203.0.113.10:1234"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("attempt 3: expected 429, got %d", w.Code)
	}
}

func TestLoginRateLimit_SameIPSameAccountAndBodyPreserved(t *testing.T) {
	ipLim := newIPRateLimiter(time.Minute, loginIPRateLimitMax)
	accLim := newIPRateLimiter(time.Minute, loginAccountRateLimitMax)

	var seenBody string
	r := setupAuthRateLimitRouter(newLoginRateLimit(ipLim, accLim), func(c *gin.Context) {
		b, err := io.ReadAll(c.Request.Body)
		if err != nil {
			t.Errorf("failed reading body downstream: %v", err)
		}
		seenBody = string(b)
		c.Status(http.StatusOK)
	})

	bodyJSON := `{"email":"user@example.com","password":"secret"}`
	for i := 0; i < loginAccountRateLimitMax; i++ {
		req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString(bodyJSON))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "198.51.100.1:4567"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: expected 200, got %d", i+1, w.Code)
		}
		if seenBody != bodyJSON {
			t.Fatalf("attempt %d: downstream body mismatch: got %q, want %q", i+1, seenBody, bodyJSON)
		}
	}

	// 第 11 次触发账号维度限流
	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.1:4567"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("attempt 11: expected 429, got %d", w.Code)
	}
	if w.Header().Get("Retry-After") != "60" {
		t.Fatalf("expected Retry-After: 60, got %q", w.Header().Get("Retry-After"))
	}
}

func TestLoginRateLimit_DistributedIPsSameNormalizedEmail(t *testing.T) {
	ipLim := newIPRateLimiter(time.Minute, loginIPRateLimitMax)
	accLim := newIPRateLimiter(time.Minute, loginAccountRateLimitMax)

	r := setupAuthRateLimitRouter(newLoginRateLimit(ipLim, accLim), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	variants := []string{
		"victim@example.com",
		" Victim@Example.com ",
		"VICTIM@EXAMPLE.COM",
	}
	for i := 0; i < loginAccountRateLimitMax; i++ {
		payload, _ := json.Marshal(map[string]string{"email": variants[i%len(variants)]})
		req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader(payload))
		req.RemoteAddr = "198.51.100." + string(rune('1'+i)) + ":9000"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: expected 200, got %d", i+1, w.Code)
		}
	}

	payload := `{"email":" victim@example.com "}`
	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString(payload))
	req.RemoteAddr = "203.0.113.99:9000"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("distributed attempt 11: expected 429, got %d", w.Code)
	}
}

func TestLoginRateLimit_SharedNATDifferentEmails(t *testing.T) {
	ipLim := newIPRateLimiter(time.Minute, loginIPRateLimitMax)
	accLim := newIPRateLimiter(time.Minute, loginAccountRateLimitMax)

	r := setupAuthRateLimitRouter(newLoginRateLimit(ipLim, accLim), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	for i := 0; i < loginIPRateLimitMax; i++ {
		email := "emp" + string(rune('a'+i)) + "@example.com"
		payload, _ := json.Marshal(map[string]string{"email": email})
		req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader(payload))
		req.RemoteAddr = "192.0.2.50:8080"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("nat user %d: expected 200, got %d", i+1, w.Code)
		}
	}

	// 第 21 次同一出口 IP 触发 IP 维度限流
	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString(`{"email":"other@example.com"}`))
	req.RemoteAddr = "192.0.2.50:8080"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("nat attempt 21: expected 429, got %d", w.Code)
	}
}

func TestLoginRateLimit_InvalidBodyLargeBodyAndRefreshLimit(t *testing.T) {
	ipLim := newIPRateLimiter(time.Minute, 3)
	accLim := newIPRateLimiter(time.Minute, loginAccountRateLimitMax)

	var seenLen int
	r := setupAuthRateLimitRouter(newLoginRateLimit(ipLim, accLim), func(c *gin.Context) {
		b, _ := io.ReadAll(c.Request.Body)
		seenLen = len(b)
		c.Status(http.StatusOK)
	})

	// 1. 非 JSON body 不崩溃
	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString("not-json"))
	req.RemoteAddr = "192.0.2.10:1111"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || seenLen != len("not-json") {
		t.Fatalf("invalid json: expected 200 and intact body, got code=%d len=%d", w.Code, seenLen)
	}

	// 2. 空 body 不崩溃
	req = httptest.NewRequest(http.MethodPost, "/test", nil)
	req.RemoteAddr = "192.0.2.10:1111"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("empty body: expected 200, got %d", w.Code)
	}

	// 3. 超大 body（>64KB）仍完整透传下游，且受 IP 限流保护
	bigBody := strings.Repeat("x", maxLoginBodyPeekBytes+128)
	req = httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString(bigBody))
	req.RemoteAddr = "192.0.2.10:1111"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || seenLen != len(bigBody) {
		t.Fatalf("oversized body: expected 200 and len=%d, got code=%d len=%d", len(bigBody), w.Code, seenLen)
	}

	// 4. 第 4 次触发 IP 限流
	req = httptest.NewRequest(http.MethodPost, "/test", nil)
	req.RemoteAddr = "192.0.2.10:1111"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("attempt 4: expected 429, got %d", w.Code)
	}

	// 5. RefreshTokenRateLimit 超限 429 + Retry-After
	refLim := newIPRateLimiter(time.Minute, 2)
	rr := setupAuthRateLimitRouter(newRefreshTokenRateLimit(refLim), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	for i := 0; i < 3; i++ {
		req = httptest.NewRequest(http.MethodPost, "/test", nil)
		req.RemoteAddr = "192.0.2.20:2222"
		w = httptest.NewRecorder()
		rr.ServeHTTP(w, req)
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		if w.Code != want {
			t.Fatalf("refresh attempt %d: expected %d, got %d", i+1, want, w.Code)
		}
		if i == 2 && w.Header().Get("Retry-After") != "60" {
			t.Fatalf("refresh attempt 3: expected Retry-After: 60, got %q", w.Header().Get("Retry-After"))
		}
	}
}
