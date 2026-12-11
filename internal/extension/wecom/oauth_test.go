package wecom

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type memUserRepo struct {
	interfaces.UserRepository
	byID       map[string]*types.User
	byUsername map[string]*types.User
}

func newMemUserRepo() *memUserRepo {
	return &memUserRepo{
		byID:       make(map[string]*types.User),
		byUsername: make(map[string]*types.User),
	}
}

func (m *memUserRepo) CreateUser(_ context.Context, user *types.User) error {
	cp := *user
	m.byID[cp.ID] = &cp
	m.byUsername[cp.Username] = &cp
	return nil
}

func (m *memUserRepo) GetUserByID(_ context.Context, id string) (*types.User, error) {
	u, ok := m.byID[id]
	if !ok {
		return nil, gorm.ErrRecordNotFound
	}
	cp := *u
	return &cp, nil
}

func (m *memUserRepo) GetUserByUsername(_ context.Context, username string) (*types.User, error) {
	u, ok := m.byUsername[username]
	if !ok {
		return nil, gorm.ErrRecordNotFound
	}
	cp := *u
	return &cp, nil
}

type memTokenRepo struct {
	interfaces.AuthTokenRepository
	tokens []*types.AuthToken
}

func (m *memTokenRepo) CreateToken(_ context.Context, token *types.AuthToken) error {
	cp := *token
	m.tokens = append(m.tokens, &cp)
	return nil
}

func newOAuthTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Exec(`CREATE TABLE tenants (id INTEGER PRIMARY KEY, deleted_at DATETIME)`).Error
	_ = db.Exec(`INSERT INTO tenants VALUES (10000, NULL)`).Error
	_ = db.Exec(`CREATE TABLE wecom_user (
		id TEXT PRIMARY KEY, userid TEXT UNIQUE, name TEXT, status TEXT,
		local_user_id TEXT, bound_at DATETIME, managed_by_sync INTEGER DEFAULT 1,
		synced_at DATETIME, updated_at DATETIME, deleted_at DATETIME
	)`).Error
	_ = db.Exec(`CREATE TABLE users (
		id TEXT PRIMARY KEY, is_active INTEGER, status TEXT, updated_at DATETIME
	)`).Error
	_ = db.Exec(`CREATE TABLE auth_tokens (
		id TEXT PRIMARY KEY, user_id TEXT
	)`).Error
	return db
}

func TestBuildQRAndOAuthURLsAndSanitizeRedirect(t *testing.T) {
	qr := BuildQRLoginURL("ww123", "1000002", "https://kb.corp.com/api/v1/ext/wecom/oauth/callback", "st-1")
	if !strings.HasPrefix(qr, "https://login.work.weixin.qq.com/wwlogin/sso/login?") ||
		!strings.Contains(qr, "login_type=CorpApp") ||
		!strings.Contains(qr, "appid=ww123") ||
		!strings.Contains(qr, "agentid=1000002") {
		t.Fatalf("unexpected QR URL: %s", qr)
	}
	oauth := BuildOAuthURL("ww123", "https://kb.corp.com/cb", "st-1")
	if !strings.HasPrefix(oauth, "https://open.weixin.qq.com/connect/oauth2/authorize?") || !strings.HasSuffix(oauth, "#wechat_redirect") {
		t.Fatalf("unexpected OAuth URL: %s", oauth)
	}
	if got := sanitizeRedirectPath("https://evil.com/phish"); got != "/" {
		t.Fatalf("open redirect not blocked: %s", got)
	}
	if got := sanitizeRedirectPath("//evil.com/phish"); got != "/" {
		t.Fatalf("protocol-relative redirect not blocked: %s", got)
	}
	if got := sanitizeRedirectPath("/platform/knowledge-bases"); got != "/platform/knowledge-bases" {
		t.Fatalf("valid relative path rejected: %s", got)
	}
}

func TestWecomOAuthConfigStartAndCallbackAutoProvision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("WECOM_CORP_ID", "ww_corp_test")
	t.Setenv("WECOM_CORP_SECRET", "top_secret_never_leak")
	t.Setenv("WECOM_AGENT_ID", "1000009")
	t.Setenv("JWT_SECRET", "unit-test-jwt-secret-32bytes-minimum-ok")
	t.Setenv("WEKNORA_FRONTEND_BASE_URL", "https://kb.company.local")

	db := newOAuthTestDB(t)
	_ = db.Exec(`INSERT INTO wecom_user (id, userid, name, status, local_user_id) VALUES ('wu-1', 'ZhangSan', '张三', 'active', '')`).Error
	_ = db.Exec(`INSERT INTO wecom_user (id, userid, name, status, local_user_id) VALUES ('wu-2', 'LiSiOffboard', '李四', 'disabled', '')`).Error

	userRepo := newMemUserRepo()
	tokenRepo := &memTokenRepo{}
	h := NewOAuthHandler(db, userRepo, tokenRepo, nil)

	r := gin.New()
	v1 := r.Group("/api/v1")
	v1.GET("/ext/wecom/oauth/config", h.Config)
	v1.GET("/ext/wecom/oauth/start", h.Start)
	v1.GET("/ext/wecom/oauth/callback", h.Callback)

	// 1. /config 绝不泄露 corp_secret 且正确暴露 qr_enabled=true
	wCfg := httptest.NewRecorder()
	r.ServeHTTP(wCfg, httptest.NewRequest(http.MethodGet, "/api/v1/ext/wecom/oauth/config", nil))
	if wCfg.Code != http.StatusOK || !strings.Contains(wCfg.Body.String(), `"qr_enabled":true`) || strings.Contains(wCfg.Body.String(), "top_secret_never_leak") {
		t.Fatalf("unexpected config response: %d %s", wCfg.Code, wCfg.Body.String())
	}

	// 2. 桌面浏览器访问 /start 自动跳企微 PC 扫码页；企微客户端 UA 自动跳静默 OAuth 页
	wStartPC := httptest.NewRecorder()
	reqPC := httptest.NewRequest(http.MethodGet, "/api/v1/ext/wecom/oauth/start?redirect_uri=/platform/chat", nil)
	reqPC.Header.Set("User-Agent", "Mozilla/5.0 Chrome/126.0")
	r.ServeHTTP(wStartPC, reqPC)
	locPC := wStartPC.Header().Get("Location")
	if wStartPC.Code != http.StatusFound || !strings.HasPrefix(locPC, wecomQRLoginBase) {
		t.Fatalf("desktop start should redirect to QR login, got %d %s", wStartPC.Code, locPC)
	}
	cookies := wStartPC.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected state cookie set by /start")
	}
	stateVal := cookies[0].Value

	wStartWX := httptest.NewRecorder()
	reqWX := httptest.NewRequest(http.MethodGet, "/api/v1/ext/wecom/oauth/start", nil)
	reqWX.Header.Set("User-Agent", "Mozilla/5.0 wxwork/4.1.0")
	r.ServeHTTP(wStartWX, reqWX)
	if !strings.HasPrefix(wStartWX.Header().Get("Location"), wecomOAuthBase) {
		t.Fatalf("wxwork UA should redirect to silent OAuth, got %s", wStartWX.Header().Get("Location"))
	}

	// 3. 活跃员工首次扫码回调 -> 自动创建并绑定本地账号 + 签发 token + 跳转 #oidc_result=
	h.exchangeCodeFn = func(_ context.Context, _, _, _, _ string) (string, error) {
		return "ZhangSan", nil
	}
	wCb := httptest.NewRecorder()
	reqCb := httptest.NewRequest(http.MethodGet, "/api/v1/ext/wecom/oauth/callback?code=code-1&state="+stateVal, nil)
	reqCb.AddCookie(&http.Cookie{Name: "wecom_oauth_state", Value: stateVal})
	r.ServeHTTP(wCb, reqCb)
	locCb := wCb.Header().Get("Location")
	if wCb.Code != http.StatusFound || !strings.HasPrefix(locCb, "https://kb.company.local/platform/chat#oidc_result=") {
		t.Fatalf("active callback failed: %d loc=%s", wCb.Code, locCb)
	}
	if len(tokenRepo.tokens) != 2 {
		t.Fatalf("expected access+refresh tokens persisted, got %d", len(tokenRepo.tokens))
	}
	var boundID string
	_ = db.Table("wecom_user").Where("userid = ?", "ZhangSan").Select("local_user_id").Scan(&boundID).Error
	if boundID == "" {
		t.Fatal("expected wecom_user.local_user_id auto-bound on first QR login")
	}

	// 4. 离职停用员工扫码回调 -> fail-closed 拦截 account_disabled
	wStart2 := httptest.NewRecorder()
	r.ServeHTTP(wStart2, httptest.NewRequest(http.MethodGet, "/api/v1/ext/wecom/oauth/start", nil))
	state2 := wStart2.Result().Cookies()[0].Value
	h.exchangeCodeFn = func(_ context.Context, _, _, _, _ string) (string, error) {
		return "LiSiOffboard", nil
	}
	wCbOff := httptest.NewRecorder()
	reqCbOff := httptest.NewRequest(http.MethodGet, "/api/v1/ext/wecom/oauth/callback?code=code-2&state="+state2, nil)
	reqCbOff.AddCookie(&http.Cookie{Name: "wecom_oauth_state", Value: state2})
	r.ServeHTTP(wCbOff, reqCbOff)
	if !strings.Contains(wCbOff.Header().Get("Location"), "#oidc_error=account_disabled") {
		t.Fatalf("disabled employee should be blocked with account_disabled, got %s", wCbOff.Header().Get("Location"))
	}
}

func TestCascadeDisableLocalUsersOnOffboarding(t *testing.T) {
	db := newOAuthTestDB(t)
	_ = db.Exec(`INSERT INTO users VALUES ('u-off', 1, 'active', NULL)`).Error
	_ = db.Exec(`INSERT INTO auth_tokens VALUES ('tok-1', 'u-off')`).Error
	_ = db.Exec(`INSERT INTO wecom_user (id, userid, name, status, local_user_id) VALUES ('wu-off', 'OffUser', '离职人', 'disabled', 'u-off')`).Error

	repo := NewRepository(db)
	n, err := repo.CascadeDisableLocalUsers(context.Background(), time.Now().UTC())
	if err != nil || n != 1 {
		t.Fatalf("expected 1 cascaded user disabled, got n=%d err=%v", n, err)
	}
	var active int
	_ = db.Table("users").Where("id = ?", "u-off").Select("is_active").Scan(&active).Error
	var tokCnt int64
	_ = db.Table("auth_tokens").Where("user_id = ?", "u-off").Count(&tokCnt).Error
	if active != 0 || tokCnt != 0 {
		t.Fatalf("expected user inactive and tokens revoked, got active=%d tokCnt=%d", active, tokCnt)
	}
}
