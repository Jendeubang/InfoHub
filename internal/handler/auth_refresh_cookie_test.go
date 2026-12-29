package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

type stubCookieAuthUserService struct {
	interfaces.UserService
	lastRefreshInput string
	logoutCalled     bool
}

func (s *stubCookieAuthUserService) Login(_ context.Context, req *types.LoginRequest) (*types.LoginResponse, error) {
	return &types.LoginResponse{
		Success:      true,
		Message:      "ok",
		User:         &types.User{ID: "u-1", Email: req.Email, TenantID: 1},
		Token:        "access-login-1",
		RefreshToken: "refresh-login-1",
	}, nil
}

func (s *stubCookieAuthUserService) RefreshToken(_ context.Context, refreshToken string) (string, string, error) {
	s.lastRefreshInput = refreshToken
	return "access-refreshed-2", "refresh-refreshed-2", nil
}

func (s *stubCookieAuthUserService) Logout(_ context.Context, _ string) error {
	s.logoutCalled = true
	return nil
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, ck := range cookies {
		if ck.Name == name {
			return ck
		}
	}
	return nil
}

func TestAuthRefreshTokenHttpOnlyCookieLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &stubCookieAuthUserService{}
	h := &AuthHandler{userService: svc}

	r := gin.New()
	r.POST("/api/v1/auth/login", h.Login)
	r.POST("/api/v1/auth/refresh", h.RefreshToken)
	r.POST("/api/v1/auth/logout", h.Logout)

	// 1. Login 在 HTTPS（X-Forwarded-Proto: https）下应下发 HttpOnly + Secure + SameSite=Lax + Path=/api/v1/auth Cookie
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"email":"a@b.com","password":"Password1!"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, loginReq)
	if w.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", w.Code, w.Body.String())
	}
	var loginBody map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &loginBody)
	if _, leaked := loginBody["refresh_token"]; leaked {
		t.Fatalf("browser login JSON must not leak refresh_token, got %v", loginBody)
	}
	ck := findCookie(w.Result().Cookies(), RefreshTokenCookieName)
	if ck == nil {
		t.Fatalf("expected %s Set-Cookie header on login", RefreshTokenCookieName)
	}
	if !ck.HttpOnly || !ck.Secure || ck.Path != RefreshTokenCookiePath || ck.SameSite != http.SameSiteLaxMode || ck.Value != "refresh-login-1" {
		t.Fatalf("unexpected login refresh cookie attributes: %+v", ck)
	}

	// 2. Refresh 仅携带 HttpOnly Cookie（空 JSON body）即可成功刷新并轮转 Cookie
	refReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", bytes.NewBufferString(`{}`))
	refReq.Header.Set("Content-Type", "application/json")
	refReq.Header.Set("X-Forwarded-Proto", "https")
	refReq.AddCookie(&http.Cookie{Name: RefreshTokenCookieName, Value: "refresh-login-1"})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, refReq)
	if w.Code != http.StatusOK {
		t.Fatalf("cookie refresh failed: %d %s", w.Code, w.Body.String())
	}
	if svc.lastRefreshInput != "refresh-login-1" {
		t.Fatalf("expected service to receive cookie refresh token, got %q", svc.lastRefreshInput)
	}
	var refBody map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &refBody)
	if refBody["access_token"] != "access-refreshed-2" {
		t.Fatalf("unexpected refresh body: %v", refBody)
	}
	if _, leaked := refBody["refresh_token"]; leaked {
		t.Fatalf("browser cookie refresh JSON must not leak refresh_token, got %v", refBody)
	}
	ck2 := findCookie(w.Result().Cookies(), RefreshTokenCookieName)
	if ck2 == nil || ck2.Value != "refresh-refreshed-2" || !ck2.HttpOnly {
		t.Fatalf("expected rotated HttpOnly refresh cookie, got %+v", ck2)
	}

	// 3. 向后兼容：旧客户端仅传 JSON body refreshToken（无 Cookie）仍可刷新
	legacyReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", bytes.NewBufferString(`{"refreshToken":"legacy-rt"}`))
	legacyReq.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, legacyReq)
	if w.Code != http.StatusOK || svc.lastRefreshInput != "legacy-rt" {
		t.Fatalf("legacy body refresh failed: code=%d input=%q", w.Code, svc.lastRefreshInput)
	}
	var legacyBody map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &legacyBody)
	if legacyBody["refresh_token"] != "refresh-refreshed-2" {
		t.Fatalf("legacy body refresh should keep backward-compat refresh_token, got %v", legacyBody)
	}

	// 4. Logout 应清除刷新令牌 Cookie（MaxAge < 0）
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	logoutReq.Header.Set("Authorization", "Bearer access-refreshed-2")
	logoutReq.Header.Set("X-Forwarded-Proto", "https")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, logoutReq)
	if w.Code != http.StatusOK || !svc.logoutCalled {
		t.Fatalf("logout failed: code=%d called=%v", w.Code, svc.logoutCalled)
	}
	clearCk := findCookie(w.Result().Cookies(), RefreshTokenCookieName)
	if clearCk == nil || clearCk.MaxAge >= 0 || !strings.EqualFold(clearCk.Path, RefreshTokenCookiePath) {
		t.Fatalf("expected logout to expire refresh cookie, got %+v", clearCk)
	}
}
