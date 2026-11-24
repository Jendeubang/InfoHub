package wecom

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/im"
)

// WeCom web-app OAuth (not standard OIDC):
//  1. GET /cgi-bin/oauth2/authorize?corpid=&redirect_uri=&response_type=code&scope=snsapi_base&state=
//  2. GET /cgi-bin/oauth2/access_token?corpid=&corpsecret=&code=  -> access_token + userid
//  3. (scope=snsapi_userinfo only) GET /cgi-bin/user/getuserinfo -> userid
//
// We use snsapi_base: silent inside WeCom workbench, no consent page —
// matches SPEC-ID-01 "no login flash, <=2s to session".
const wecomOAuthBase = "https://open.weixin.qq.com"

type oauthTokenResponse struct {
	ErrCode     int    `json:"errcode"`
	ErrMsg      string `json:"errmsg"`
	AccessToken string `json:"access_token"`
	UserID      string `json:"userid"`
	ExpiresIn   int    `json:"expires_in"`
}

// BuildOAuthURL builds the WeCom web authorize URL with a signed state (CSRF).
func BuildOAuthURL(corpID, redirectURI, state string) string {
	q := url.Values{}
	q.Set("corpid", corpID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", "snsapi_base")
	q.Set("state", state)
	// WeCom authorize endpoint uses #wechat_redirect suffix.
	return wecomOAuthBase + "/connect/oauth2/authorize?" + q.Encode() + "#wechat_redirect"
}

// ExchangeOAuthCode exchanges an authorization code for the WeCom userid.
// Uses the SAME corpsecret as contacts sync (self-built app secret); access
// token here is short-lived and only used to resolve the userid.
func ExchangeOAuthCode(ctx context.Context, apiBase, corpID, corpSecret, code string) (string, error) {
	if apiBase == "" {
		apiBase = "https://qyapi.weixin.qq.com"
	}
	q := url.Values{}
	q.Set("corpid", corpID)
	q.Set("corpsecret", corpSecret)
	q.Set("code", code)
	u := strings.TrimRight(apiBase, "/") + "/cgi-bin/oauth2/access_token?" + q.Encode()

	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("create oauth token request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("oauth token request: %w", err)
	}
	defer resp.Body.Close()

	var result oauthTokenResponse
	if err := im.DecodeIMResponse(resp.Body, &result); err != nil {
		return "", fmt.Errorf("decode oauth token: %w", err)
	}
	if result.ErrCode != 0 {
		return "", fmt.Errorf("oauth token: code=%d msg=%s", result.ErrCode, result.ErrMsg)
	}
	if result.UserID == "" {
		return "", fmt.Errorf("oauth token: empty userid")
	}
	return result.UserID, nil
}

// MarshalTokens is a small helper for the callback JSON response.
func MarshalTokens(access, refresh string) string {
	b, _ := json.Marshal(map[string]string{"access_token": access, "refresh_token": refresh})
	return string(b)
}
