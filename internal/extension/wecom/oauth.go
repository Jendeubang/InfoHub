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

// 企微网页应用 OAuth（非标准 OIDC）：
// 1. GET /cgi-bin/oauth2/authorize?corpid=...&scope=snsapi_base&state=...
// 2. GET /cgi-bin/oauth2/access_token?corpid=...&code=... → access_token + userid
// 3.（仅 snsapi_userinfo）GET /cgi-bin/user/getuserinfo → userid
// 
// 采用 snsapi_base：企微工作台内静默授权、无确认页——
// 符合 SPEC-ID-01「无登录闪烁，≤2s 到达会话」。
const wecomOAuthBase = "https://open.weixin.qq.com"

type oauthTokenResponse struct {
	ErrCode     int    `json:"errcode"`
	ErrMsg      string `json:"errmsg"`
	AccessToken string `json:"access_token"`
	UserID      string `json:"userid"`
	ExpiresIn   int    `json:"expires_in"`
}

// BuildOAuthURL 构造带签名 state 的企微授权地址（防 CSRF）。
func BuildOAuthURL(corpID, redirectURI, state string) string {
	q := url.Values{}
	q.Set("corpid", corpID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", "snsapi_base")
	q.Set("state", state)
	// 企微授权端点需带 #wechat_redirect 后缀。
	return wecomOAuthBase + "/connect/oauth2/authorize?" + q.Encode() + "#wechat_redirect"
}

// ExchangeOAuthCode 用授权码换取企微 userid。
// 使用与通讯录同步相同的 corpsecret（自建应用 secret）；此处
// access_token 短期有效，仅用于解析 userid。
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

// MarshalTokens 是回调 JSON 响应的小工具。
func MarshalTokens(access, refresh string) string {
	b, _ := json.Marshal(map[string]string{"access_token": access, "refresh_token": refresh})
	return string(b)
}
