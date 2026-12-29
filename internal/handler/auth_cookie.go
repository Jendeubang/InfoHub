package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	// RefreshTokenCookieName 存储刷新令牌的 HttpOnly Cookie 名称（防止前端 JS / XSS 窃取长效刷新凭证）。
	RefreshTokenCookieName = "infohub_refresh_token"
	// RefreshTokenCookiePath 将 Cookie 作用域限定在认证端点，普通业务 API 不会附带该 Cookie。
	RefreshTokenCookiePath = "/api/v1/auth"
	// RefreshTokenCookieMaxAge 与后端刷新令牌 7 天有效期保持一致。
	RefreshTokenCookieMaxAge = 7 * 24 * 60 * 60
)

func isHTTPSRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	if c.Request.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")), "https")
}

// SetRefreshTokenCookie 下发 HttpOnly + SameSite=Lax 的刷新令牌 Cookie。
func SetRefreshTokenCookie(c *gin.Context, token string) {
	token = strings.TrimSpace(token)
	if c == nil || token == "" {
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(
		RefreshTokenCookieName,
		token,
		RefreshTokenCookieMaxAge,
		RefreshTokenCookiePath,
		"",
		isHTTPSRequest(c),
		true,
	)
}

// ClearRefreshTokenCookie 在登出或刷新失败时立即使浏览器中的刷新令牌 Cookie 失效。
func ClearRefreshTokenCookie(c *gin.Context) {
	if c == nil {
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(
		RefreshTokenCookieName,
		"",
		-1,
		RefreshTokenCookiePath,
		"",
		isHTTPSRequest(c),
		true,
	)
}

// ReadRefreshTokenCookie 读取浏览器自动携带的 HttpOnly 刷新令牌 Cookie。
func ReadRefreshTokenCookie(c *gin.Context) string {
	if c == nil {
		return ""
	}
	val, err := c.Cookie(RefreshTokenCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

// shouldExposeRefreshTokenInBody 仅向显式非浏览器客户端或旧版 JSON body 刷新请求
// 返回明文 refresh_token；普通 Web 浏览器统一由 HttpOnly Cookie 托管，防止 XSS 窃取。
func shouldExposeRefreshTokenInBody(c *gin.Context, usedLegacyBodyToken bool) bool {
	if usedLegacyBodyToken {
		return true
	}
	if c == nil || c.Request == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(c.GetHeader("X-Client-Type"))) {
	case "cli", "desktop", "native", "api":
		return true
	}
	if c.GetHeader("Origin") == "" && c.GetHeader("Sec-Fetch-Site") == "" {
		ua := strings.ToLower(c.GetHeader("User-Agent"))
		if strings.Contains(ua, "weknora-cli") || strings.Contains(ua, "infohub-cli") || strings.Contains(ua, "go-http-client") {
			return true
		}
	}
	return false
}
