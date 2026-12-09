package wecom

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/handler/dto"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/Tencent/WeKnora/internal/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	envOAuthFrontendBase = "WEKNORA_FRONTEND_BASE_URL"
	defaultFrontendBase  = "http://localhost"
)

// OAuthHandler 实现企微网页 OAuth（T-07，CL-10，ADR-008）。
// 沿用现有 OIDC 回调契约，使前端的
// #oidc_result= 处理逻辑无需改动（AC-03：无登录闪烁）。
type OAuthHandler struct {
	db        *gorm.DB
	userRepo  interfaces.UserRepository
	tokenRepo interfaces.AuthTokenRepository
	audit     interfaces.AuditLogService
}

func NewOAuthHandler(
	db *gorm.DB, userRepo interfaces.UserRepository,
	tokenRepo interfaces.AuthTokenRepository, audit interfaces.AuditLogService,
) *OAuthHandler {
	return &OAuthHandler{db: db, userRepo: userRepo, tokenRepo: tokenRepo, audit: audit}
}

// Start 把浏览器重定向到企微网页授权。
// GET /api/ext/wecom/oauth/start?redirect_uri=<前端回调>
func (h *OAuthHandler) Start(c *gin.Context) {
	cfg, err := loadConfig()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": err.Error()})
		return
	}
	redirectURI := strings.TrimSpace(c.Query("redirect_uri"))
	if redirectURI == "" {
		redirectURI = frontendBase() + "/"
	}
	// 签署短期 state 绑定当前浏览器（防 CSRF/重放）。
	state, err := utils.SignOIDCState(&utils.OIDCStatePayload{
		Nonce:       uuid.New().String(),
		RedirectURI: redirectURI,
		IssuedAt:    time.Now().Unix(),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": "state signing failed"})
		return
	}
	isSecure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie("wecom_oauth_state", state, 600, "/", "", isSecure, true)

	callbackURL := strings.TrimRight(frontendBase(), "/") + "/api/v1/ext/wecom/oauth/callback"
	target := BuildOAuthURL(cfg.CorpID, callbackURL, state)
	c.Redirect(http.StatusFound, target)
}

// Callback 用 code 换 userid，解析已绑定的本地用户，
// 签发 WeKnora token 并带 #oidc_result= 重定向回前端。
// GET /api/ext/wecom/oauth/callback?code=&state=
func (h *OAuthHandler) Callback(c *gin.Context) {
	ctx := c.Request.Context()
	fe := frontendBase() + "/"

	if providerErr := strings.TrimSpace(c.Query("error")); providerErr != "" {
		c.Redirect(http.StatusFound, fe+"#oidc_error="+url.QueryEscape(providerErr))
		return
	}
	state := strings.TrimSpace(c.Query("state"))
	stateCookie, cookieErr := c.Cookie("wecom_oauth_state")
	isSecure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie("wecom_oauth_state", "", -1, "/", "", isSecure, true)
	if cookieErr != nil || state == "" || state != stateCookie {
		h.redirectError(ctx, c, fe, "invalid_state", "state mismatch")
		return
	}
	if _, err := utils.VerifyOIDCState(state); err != nil {
		h.redirectError(ctx, c, fe, "invalid_state", err.Error())
		return
	}

	code := strings.TrimSpace(c.Query("code"))
	if code == "" {
		h.redirectError(ctx, c, fe, "missing_code", "no code from WeCom")
		return
	}

	cfg, err := loadConfig()
	if err != nil {
		h.redirectError(ctx, c, fe, "login_failed", err.Error())
		return
	}
	wecomUserID, err := ExchangeOAuthCode(ctx, cfg.EffectiveAPIBase(), cfg.CorpID, cfg.CorpSecret, code)
	if err != nil {
		h.redirectError(ctx, c, fe, "login_failed", err.Error())
		return
	}

	localUserID, status, err := h.resolveLocalUser(ctx, wecomUserID)
	if err != nil {
		h.redirectError(ctx, c, fe, "login_failed", err.Error())
		return
	}
	if status == "disabled" {
		h.redirectError(ctx, c, fe, "account_disabled", "account is disabled")
		return
	}
	if localUserID == "" {
		// 尚未绑定：用户须先在企微 @ 机器人（T-10 自动绑定），
		// 或由管理员显式绑定（后续工作）。此处 fail-closed。
		h.redirectError(ctx, c, fe, "not_bound", "WeCom account not linked to a local user")
		return
	}

	user, err := h.userRepo.GetUserByID(ctx, localUserID)
	if err != nil || user == nil {
		h.redirectError(ctx, c, fe, "login_failed", "local user not found")
		return
	}
	if !user.IsActive || user.Status == string(types.UserStatusDisabled) {
		h.redirectError(ctx, c, fe, "account_disabled", "local account is disabled")
		return
	}

	// 兜底确保用户存在 tenant_members 记录（防止开启 RBAC 时首次登录 403）。
	if user.TenantID > 0 {
		now := time.Now().UTC()
		_ = h.db.WithContext(ctx).Table("tenant_members").
			Clauses(clause.OnConflict{DoNothing: true}).
			Create(&map[string]any{
				"id":         uuid.New().String(),
				"tenant_id":  user.TenantID,
				"user_id":    user.ID,
				"role":       string(types.TenantRoleViewer),
				"created_at": now,
				"updated_at": now,
			}).Error
	}

	access, refresh, err := h.issueTokens(ctx, user)
	if err != nil {
		h.redirectError(ctx, c, fe, "login_failed", err.Error())
		return
	}

	resp := &types.OIDCCallbackResponse{
		Success:      true,
		User:         user,
		Token:        access,
		RefreshToken: refresh,
	}
	raw, err := json.Marshal(dto.NewAuthOIDCCallbackResponse(resp))
	if err != nil {
		h.redirectError(ctx, c, fe, "payload_encode_failed", err.Error())
		return
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	c.Redirect(http.StatusFound, fe+"#oidc_result="+url.QueryEscape(encoded))
}

// resolveLocalUser 按企微 userid 查找已绑定的本地用户。
func (h *OAuthHandler) resolveLocalUser(ctx context.Context, wecomUserID string) (string, string, error) {
	var localID, status string
	err := h.db.WithContext(ctx).Table("wecom_user").
		Where("userid = ? AND deleted_at IS NULL", wecomUserID).
		Select("COALESCE(local_user_id,'')", "status").
		Row().Scan(&localID, &status)
	if err != nil {
		return "", "", fmt.Errorf("resolve wecom user: %w", err)
	}
	return localID, status, nil
}

// issueTokens 用 JWT_SECRET 签发 JWT 并持久化（参照上游
// generateTokensForTenant；保留在此以保持纯增量）。
func (h *OAuthHandler) issueTokens(ctx context.Context, user *types.User) (string, string, error) {
	secret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if secret == "" {
		return "", "", fmt.Errorf("JWT_SECRET not configured")
	}
	now := time.Now()

	accessClaims := jwt.MapClaims{
		"user_id":   user.ID,
		"email":     user.Email,
		"tenant_id": user.TenantID,
		"exp":       now.Add(24 * time.Hour).Unix(),
		"iat":       now.Unix(),
		"type":      "access",
	}
	access, err := jwt.NewWithClaims(jwt.SigningMethodHS256, accessClaims).SignedString([]byte(secret))
	if err != nil {
		return "", "", err
	}
	refreshClaims := jwt.MapClaims{
		"user_id": user.ID,
		"exp":     now.Add(7 * 24 * time.Hour).Unix(),
		"iat":     now.Unix(),
		"type":    "refresh",
	}
	refresh, err := jwt.NewWithClaims(jwt.SigningMethodHS256, refreshClaims).SignedString([]byte(secret))
	if err != nil {
		return "", "", err
	}

	for _, rec := range []*types.AuthToken{
		{ID: uuid.New().String(), UserID: user.ID, Token: access, TokenType: "access_token", ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now, UpdatedAt: now},
		{ID: uuid.New().String(), UserID: user.ID, Token: refresh, TokenType: "refresh_token", ExpiresAt: now.Add(7 * 24 * time.Hour), CreatedAt: now, UpdatedAt: now},
	} {
		if err := h.tokenRepo.CreateToken(ctx, rec); err != nil {
			return "", "", fmt.Errorf("persist token: %w", err)
		}
	}
	return access, refresh, nil
}

func (h *OAuthHandler) redirectError(ctx context.Context, c *gin.Context, fe, code, detail string) {
	logger.Warnf(ctx, "[WecomOAuth] %s: %s", code, detail)
	c.Redirect(http.StatusFound, fe+"#oidc_error="+url.QueryEscape(code)+"&oidc_error_description="+url.QueryEscape(detail))
}

func frontendBase() string {
	if v := strings.TrimSpace(os.Getenv(envOAuthFrontendBase)); v != "" {
		return v
	}
	return defaultFrontendBase
}
