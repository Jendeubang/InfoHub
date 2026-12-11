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

// 企微网页应用标准 OAuth 流程：
// 1. 浏览器跳转 https://open.weixin.qq.com/connect/oauth2/authorize?corpid=...&scope=snsapi_base&state=...#wechat_redirect
// 2. 服务端调用 GET /cgi-bin/gettoken?corpid=...&corpsecret=... 获取应用 access_token
// 3. 服务端调用 GET /cgi-bin/auth/getuserinfo?access_token=...&code=... 用 code 换取成员 userid
//
// 采用 snsapi_base：企微工作台内静默授权、无确认页——
// 符合 SPEC-ID-01「无登录闪烁，≤2s 到达会话」。
const (
	wecomOAuthBase   = "https://open.weixin.qq.com"
	wecomQRLoginBase = "https://login.work.weixin.qq.com"
)

type wecomAccessTokenResponse struct {
	ErrCode     int    `json:"errcode"`
	ErrMsg      string `json:"errmsg"`
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

type wecomUserInfoResponse struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
	UserID  string `json:"userid"`
	OpenID  string `json:"openid"`
}

// BuildOAuthURL 构造带签名 state 的企微工作台静默授权地址（防 CSRF）。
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

// BuildQRLoginURL 构造企业微信官方 PC 浏览器扫码免登（Web SSO）地址。
// 协议文档：https://developer.work.weixin.qq.com/document/path/98152
func BuildQRLoginURL(corpID, agentID, redirectURI, state string) string {
	q := url.Values{}
	q.Set("login_type", "CorpApp")
	q.Set("appid", corpID)
	q.Set("agentid", agentID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	return wecomQRLoginBase + "/wwlogin/sso/login?" + q.Encode()
}

// ExchangeOAuthCode 按企微官方标准协议（gettoken → auth/getuserinfo）用授权码换取企微 userid。
func ExchangeOAuthCode(ctx context.Context, apiBase, corpID, corpSecret, code string) (string, error) {
	if apiBase == "" {
		apiBase = "https://qyapi.weixin.qq.com"
	}
	base := strings.TrimRight(apiBase, "/")
	client := &http.Client{Timeout: 15 * time.Second}

	// Step 1: 获取应用 access_token
	tokenQuery := url.Values{}
	tokenQuery.Set("corpid", corpID)
	tokenQuery.Set("corpsecret", corpSecret)
	tokenURL := base + "/cgi-bin/gettoken?" + tokenQuery.Encode()

	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
	if err != nil {
		return "", fmt.Errorf("create wecom gettoken request: %w", err)
	}
	tokenResp, err := client.Do(tokenReq)
	if err != nil {
		return "", fmt.Errorf("wecom gettoken request: %w", err)
	}
	defer tokenResp.Body.Close()

	var tok wecomAccessTokenResponse
	if err := im.DecodeIMResponse(tokenResp.Body, &tok); err != nil {
		return "", fmt.Errorf("decode wecom gettoken: %w", err)
	}
	if tok.ErrCode != 0 || tok.AccessToken == "" {
		return "", fmt.Errorf("wecom gettoken failed: code=%d msg=%s", tok.ErrCode, tok.ErrMsg)
	}

	// Step 2: 用 access_token + code 换取成员 userid
	infoQuery := url.Values{}
	infoQuery.Set("access_token", tok.AccessToken)
	infoQuery.Set("code", code)
	infoURL := base + "/cgi-bin/auth/getuserinfo?" + infoQuery.Encode()

	infoReq, err := http.NewRequestWithContext(ctx, http.MethodGet, infoURL, nil)
	if err != nil {
		return "", fmt.Errorf("create wecom getuserinfo request: %w", err)
	}
	infoResp, err := client.Do(infoReq)
	if err != nil {
		return "", fmt.Errorf("wecom getuserinfo request: %w", err)
	}
	defer infoResp.Body.Close()

	var info wecomUserInfoResponse
	if err := im.DecodeIMResponse(infoResp.Body, &info); err != nil {
		return "", fmt.Errorf("decode wecom getuserinfo: %w", err)
	}
	if info.ErrCode != 0 {
		return "", fmt.Errorf("wecom getuserinfo failed: code=%d msg=%s", info.ErrCode, info.ErrMsg)
	}
	if info.UserID == "" {
		return "", fmt.Errorf("wecom getuserinfo: non-enterprise user or empty userid")
	}
	return info.UserID, nil
}

// MarshalTokens 是回调 JSON 响应的小工具。
func MarshalTokens(access, refresh string) string {
	b, _ := json.Marshal(map[string]string{"access_token": access, "refresh_token": refresh})
	return string(b)
}
