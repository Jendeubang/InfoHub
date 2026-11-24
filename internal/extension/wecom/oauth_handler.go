package wecom

import (
	"context"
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

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/Tencent/WeKnora/internal/utils"
	"gorm.io/gorm"
)

const (
	envOAuthFrontendBase = "WEKNORA_FRONTEND_BASE_URL"
	defaultFrontendBase  = "http://localhost"
)

// OAuthHandler implements WeCom web-app OAuth (T-07, CL-10, ADR-008).
// It mirrors the existing OIDC callback contract so the frontend's
// #oidc_result= handler works unchanged (AC-03: no login flash).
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

// Start redirects the browser to WeCom web authorization.
// GET /api/ext/wecom/oauth/start?redirect_uri=<frontend callback>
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
	// Sign a short-lived state to bind this browser (CSRF, replay protection).
	state, err := utils.SignOIDCState(&utils.OIDCStatePayload{
		Nonce:       uuid.New().String(),
		RedirectURI: redirectURI,
		IssuedAt:    time.Now().Unix(),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": "state signing failed"})
		return
	}
	c.SetCookie("wecom_oauth_state", state, 600, "/", "", false, true)

	callbackURL := strings.TrimRight(frontendBase(), "/") + "/api/ext/wecom/oauth/callback"
	target := BuildOAuthURL(cfg.CorpID, callbackURL, state)
	c.Redirect(http.StatusFound, target)
}

// Callback exchanges code for WeCom userid, resolves the bound local user,
// issues WeKnora tokens and redirects to the frontend with #oidc_result=.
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
	c.SetCookie("wecom_oauth_state", "", -1, "/", "", false, true)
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
		// Not bound yet: user must first @ the bot in WeCom (T-10 auto-binding),
		// or an admin binds them explicitly (future work). Fail closed.
		h.redirectError(ctx, c, fe, "not_bound", "WeCom account not linked to a local user")
		return
	}

	user, err := h.userRepo.GetUserByID(ctx, localUserID)
	if err != nil || user == nil {
		h.redirectError(ctx, c, fe, "login_failed", "local user not found")
		return
	}
	if !user.IsActive {
		h.redirectError(ctx, c, fe, "account_disabled", "local account is disabled")
		return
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
	payload, err := json.Marshal(resp)
	if err != nil {
		h.redirectError(ctx, c, fe, "payload_encode_failed", err.Error())
		return
	}
	c.Redirect(http.StatusFound, fe+"#oidc_result="+url.QueryEscape(string(payload)))
}

// resolveLocalUser looks up the bound local user for a WeCom userid.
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

// issueTokens signs JWTs with JWT_SECRET and persists them (mirrors upstream
// generateTokensForTenant; kept here to remain additive).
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
