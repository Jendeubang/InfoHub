package wecom

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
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
	envOAuthFrontendBase  = "WEKNORA_FRONTEND_BASE_URL"
	envFrontendBaseAlt    = "FRONTEND_BASE_URL"
	envDefaultTenantID    = "WEKNORA_DEFAULT_TENANT_ID"
	defaultFrontendBase   = "http://localhost"
	defaultEnterpriseTID  = uint64(10000)
)

// OAuthHandler 实现企业微信工作台静默 OAuth 与 PC 浏览器扫码免登（QR SSO）。
// 沿用现有 OIDC 回调契约（#oidc_result= / #oidc_error=），使前端无登录闪烁自动进入会话。
type OAuthHandler struct {
	db             *gorm.DB
	userRepo       interfaces.UserRepository
	tokenRepo      interfaces.AuthTokenRepository
	audit          interfaces.AuditLogService
	exchangeCodeFn func(ctx context.Context, apiBase, corpID, corpSecret, code string) (string, error)
}

func NewOAuthHandler(
	db *gorm.DB, userRepo interfaces.UserRepository,
	tokenRepo interfaces.AuthTokenRepository, audit interfaces.AuditLogService,
) *OAuthHandler {
	return &OAuthHandler{
		db:             db,
		userRepo:       userRepo,
		tokenRepo:      tokenRepo,
		audit:          audit,
		exchangeCodeFn: ExchangeOAuthCode,
	}
}

// Config 返回前端登录页渲染「企业微信扫码登录」所需的非敏感公开配置。
// GET /api/v1/ext/wecom/oauth/config
func (h *OAuthHandler) Config(c *gin.Context) {
	cfg, err := loadConfig()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"enabled":       false,
				"qr_enabled":    false,
				"oauth_enabled": false,
			},
		})
		return
	}
	qrEnabled := strings.TrimSpace(cfg.AgentID) != ""
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"enabled":       true,
			"qr_enabled":    qrEnabled,
			"oauth_enabled": true,
			"corp_id":       cfg.CorpID,
			"agent_id":      cfg.AgentID,
		},
	})
}

// Start 将浏览器重定向到企业微信扫码登录页（PC）或工作台静默授权页（企微客户端内）。
// GET /api/v1/ext/wecom/oauth/start?mode=qr|oauth&redirect_uri=<前端相对路径>
func (h *OAuthHandler) Start(c *gin.Context) {
	cfg, err := loadConfig()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": err.Error()})
		return
	}
	redirectPath := sanitizeRedirectPath(c.Query("redirect_uri"))
	// 签署短期 state 绑定当前浏览器（防 CSRF/重放）。
	state, err := utils.SignOIDCState(&utils.OIDCStatePayload{
		Nonce:       uuid.New().String(),
		RedirectURI: redirectPath,
		IssuedAt:    time.Now().Unix(),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": "state signing failed"})
		return
	}
	isSecure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie("wecom_oauth_state", state, 600, "/", "", isSecure, true)

	callbackURL := strings.TrimRight(frontendBaseFromReq(c), "/") + "/api/v1/ext/wecom/oauth/callback"
	mode := strings.ToLower(strings.TrimSpace(c.Query("mode")))
	if mode == "" {
		ua := strings.ToLower(c.GetHeader("User-Agent"))
		if strings.Contains(ua, "wxwork") {
			mode = "oauth"
		} else if strings.TrimSpace(cfg.AgentID) != "" {
			mode = "qr"
		} else {
			mode = "oauth"
		}
	}

	var target string
	if mode == "qr" && strings.TrimSpace(cfg.AgentID) != "" {
		target = BuildQRLoginURL(cfg.CorpID, cfg.AgentID, callbackURL, state)
	} else {
		target = BuildOAuthURL(cfg.CorpID, callbackURL, state)
	}
	c.Redirect(http.StatusFound, target)
}

// Callback 用授权码换取 userid，自动绑定或复用本地账号，签发 WeKnora JWT 并带 #oidc_result= 返回前端。
// GET /api/v1/ext/wecom/oauth/callback?code=&state=
func (h *OAuthHandler) Callback(c *gin.Context) {
	ctx := c.Request.Context()
	feBase := strings.TrimRight(frontendBaseFromReq(c), "/")
	fe := feBase + "/"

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
	statePayload, err := utils.VerifyOIDCState(state)
	if err != nil {
		h.redirectError(ctx, c, fe, "invalid_state", err.Error())
		return
	}
	targetFE := feBase + sanitizeRedirectPath(statePayload.RedirectURI)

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
	exchange := h.exchangeCodeFn
	if exchange == nil {
		exchange = ExchangeOAuthCode
	}
	wecomUserID, err := exchange(ctx, cfg.EffectiveAPIBase(), cfg.CorpID, cfg.CorpSecret, code)
	if err != nil {
		h.redirectError(ctx, c, fe, "login_failed", err.Error())
		return
	}

	localUserID, displayName, status, found, err := h.lookupWecomUser(ctx, wecomUserID)
	if err != nil {
		h.redirectError(ctx, c, fe, "login_failed", err.Error())
		return
	}
	if !found {
		h.redirectError(ctx, c, fe, "not_bound", "WeCom account not in enterprise directory")
		return
	}
	if status == "disabled" {
		h.redirectError(ctx, c, fe, "account_disabled", "account is disabled or offboarded")
		return
	}

	var user *types.User
	if localUserID == "" {
		// 活跃在职员工首次扫码免登：自动创建并幂等绑定本地影子账号，零门槛开箱即用。
		user, err = h.autoProvisionAndBind(ctx, wecomUserID, displayName)
		if err != nil {
			h.redirectError(ctx, c, fe, "login_failed", err.Error())
			return
		}
	} else {
		user, err = h.userRepo.GetUserByID(ctx, localUserID)
		if err != nil || user == nil {
			h.redirectError(ctx, c, fe, "login_failed", "local user not found")
			return
		}
		// 若已有企微自动建号的用户名仍为占位符 wecom_xxx，登录时自动同步为企业微信真实姓名
		if strings.HasPrefix(user.Username, "wecom_") && strings.TrimSpace(displayName) != "" {
			digest := sha256.Sum256([]byte(wecomUserID))
			short := hex.EncodeToString(digest[:])[:16]
			if desired := pickUniqueWecomUsername(ctx, h.userRepo, user.ID, displayName, short); desired != "" && desired != user.Username {
				user.Username = desired
				user.UpdatedAt = time.Now().UTC()
				_ = h.userRepo.UpdateUser(ctx, user)
			}
		}
	}

	if !user.IsActive || user.Status == string(types.UserStatusDisabled) {
		h.redirectError(ctx, c, fe, "account_disabled", "local account is disabled")
		return
	}

	// 兜底确保用户存在 tenant_members 记录（防止开启 RBAC 时首次登录 403）。
	// 注意：tenant_members.id 为自增整型序列（BIGSERIAL），绝不可传 UUID 字符串。
	if user.TenantID > 0 && h.db != nil && h.db.Migrator().HasTable("tenant_members") {
		var memberCnt int64
		_ = h.db.WithContext(ctx).Table("tenant_members").
			Where("tenant_id = ? AND user_id = ? AND deleted_at IS NULL", user.TenantID, user.ID).
			Count(&memberCnt).Error
		if memberCnt == 0 {
			now := time.Now().UTC()
			if mErr := h.db.WithContext(ctx).Table("tenant_members").
				Clauses(clause.OnConflict{DoNothing: true}).
				Create(&map[string]any{
					"tenant_id":  user.TenantID,
					"user_id":    user.ID,
					"role":       string(types.TenantRoleViewer),
					"status":     "active",
					"joined_at":  now,
					"created_at": now,
					"updated_at": now,
				}).Error; mErr != nil {
				logger.Warnf(ctx, "[WecomOAuth] ensure tenant_members failed: tenant=%d user=%s err=%v", user.TenantID, user.ID, mErr)
			}
		}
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
	// 企微 OAuth/扫码登录同步写入 HttpOnly 刷新令牌 Cookie（Path=/api/v1/auth）
	secure := c.Request.TLS != nil || strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")), "https")
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie("infohub_refresh_token", refresh, 7*24*60*60, "/api/v1/auth", "", secure, true)
	c.Redirect(http.StatusFound, targetFE+"#oidc_result="+url.QueryEscape(encoded))
}

func (h *OAuthHandler) lookupWecomUser(ctx context.Context, wecomUserID string) (localID, name, status string, found bool, err error) {
	var row struct {
		ID          string  `gorm:"column:id"`
		LocalUserID *string `gorm:"column:local_user_id"`
		Name        string  `gorm:"column:name"`
		Status      string  `gorm:"column:status"`
	}
	if err := h.db.WithContext(ctx).Table("wecom_user").
		Select("id, local_user_id, name, status").
		Where("userid = ? AND deleted_at IS NULL", wecomUserID).
		Scan(&row).Error; err != nil {
		return "", "", "", false, fmt.Errorf("resolve wecom user: %w", err)
	}
	if row.ID == "" {
		return "", "", "", false, nil
	}
	if row.LocalUserID != nil {
		localID = strings.TrimSpace(*row.LocalUserID)
	}
	return localID, strings.TrimSpace(row.Name), strings.TrimSpace(row.Status), true, nil
}

func pickUniqueWecomUsername(
	ctx context.Context,
	userRepo interfaces.UserRepository,
	selfID, displayName, shortHash string,
) string {
	clean := strings.TrimSpace(displayName)
	if clean == "" {
		return "wecom_" + shortHash
	}
	if userRepo == nil {
		return clean
	}
	if existing, err := userRepo.GetUserByUsername(ctx, clean); err != nil || existing == nil || existing.ID == selfID {
		return clean
	}
	suffix := shortHash
	if len(suffix) > 4 {
		suffix = suffix[:4]
	}
	alt := clean + "_" + suffix
	if existing, err := userRepo.GetUserByUsername(ctx, alt); err != nil || existing == nil || existing.ID == selfID {
		return alt
	}
	return "wecom_" + shortHash
}

func (h *OAuthHandler) autoProvisionAndBind(ctx context.Context, wecomUserID, displayName string) (*types.User, error) {
	tenantID := resolveDefaultTenantID(ctx, h.db)
	digest := sha256.Sum256([]byte(wecomUserID))
	short := hex.EncodeToString(digest[:])[:16]
	email := "wecom+" + short + "@local.invalid"
	username := pickUniqueWecomUsername(ctx, h.userRepo, "", displayName, short)
	local := &types.User{
		ID:           uuid.New().String(),
		Username:     username,
		Email:        email,
		PasswordHash: "!" + hex.EncodeToString(digest[:]),
		TenantID:     tenantID,
		IsActive:     true,
		Status:       string(types.UserStatusActive),
	}
	if err := h.userRepo.CreateUser(ctx, local); err != nil {
		existing, gErr := h.userRepo.GetUserByEmail(ctx, email)
		if gErr != nil || existing == nil {
			existing, gErr = h.userRepo.GetUserByUsername(ctx, username)
		}
		if gErr != nil || existing == nil {
			return nil, fmt.Errorf("auto-provision user for %s: %w", wecomUserID, err)
		}
		local = existing
	}

	res := h.db.WithContext(ctx).Table("wecom_user").
		Where("userid = ? AND (local_user_id IS NULL OR local_user_id = '')", wecomUserID).
		Updates(map[string]any{
			"local_user_id": local.ID,
			"bound_at":      time.Now().UTC(),
		})
	if res.Error != nil {
		return nil, fmt.Errorf("bind wecom user %s: %w", wecomUserID, res.Error)
	}
	if res.RowsAffected == 0 {
		var winner string
		if e := h.db.WithContext(ctx).Table("wecom_user").
			Where("userid = ?", wecomUserID).Select("local_user_id").Scan(&winner).Error; e == nil && winner != "" {
			if u, e2 := h.userRepo.GetUserByID(ctx, winner); e2 == nil && u != nil {
				return u, nil
			}
		}
	}
	return local, nil
}

// issueTokens 用 JWT_SECRET 签发 JWT 并持久化。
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

func sanitizeRedirectPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "/"
	}
	// 仅允许站内相对路径（以单斜杠开头且非 //evil.com），严格防开放重定向。
	if strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.Contains(p, "\\") {
		return p
	}
	return "/"
}

func frontendBaseFromReq(c *gin.Context) string {
	if v := strings.TrimSpace(os.Getenv(envOAuthFrontendBase)); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv(envFrontendBaseAlt)); v != "" {
		return v
	}
	if c != nil && c.Request != nil && c.Request.Host != "" {
		scheme := "http"
		if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		return scheme + "://" + c.Request.Host
	}
	return defaultFrontendBase
}

func resolveDefaultTenantID(ctx context.Context, db *gorm.DB) uint64 {
	if raw := strings.TrimSpace(os.Getenv(envDefaultTenantID)); raw != "" {
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil && v > 0 {
			return v
		}
	}
	if db != nil && db.Migrator().HasTable("tenants") {
		var tid uint64
		if err := db.WithContext(ctx).Table("tenants").
			Select("id").
			Where("deleted_at IS NULL").
			Order("id ASC").
			Limit(1).
			Scan(&tid).Error; err == nil && tid > 0 {
			return tid
		}
	}
	return defaultEnterpriseTID
}
