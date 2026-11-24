package wecom

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/im"
	"github.com/Tencent/WeKnora/internal/logger"
)

// Client 是精简的企微通讯录 API 客户端。
// Token 缓存逻辑参照 internal/im/wecom/webhook_adapter.go:400-446，
// 适配通讯录 secret；用 im.DecodeIMResponse 处理 errcode。
type Client struct {
	config Config

	mu        sync.Mutex
	token     string
	tokenExp  time.Time
	http      *http.Client
}

// NewClient 用（已解密的）配置构造通讯录 API 客户端。
func NewClient(config Config) *Client {
	return &Client{
		config: config,
		http:   &http.Client{Timeout: 20 * time.Second},
	}
}

// accessToken 获取并缓存 token，预留 5 分钟安全边际。
func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.token != "" && time.Now().Before(c.tokenExp) {
		return c.token, nil
	}

	u := fmt.Sprintf("%s/cgi-bin/gettoken?corpid=%s&corpsecret=%s",
		c.config.EffectiveAPIBase(),
		url.QueryEscape(c.config.CorpID),
		url.QueryEscape(c.config.CorpSecret))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("create token request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("request access token: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := im.DecodeIMResponse(resp.Body, &result); err != nil {
		return "", fmt.Errorf("decode token response: %w", err)
	}
	if result.ErrCode != 0 {
		return "", fmt.Errorf("get token: code=%d msg=%s", result.ErrCode, result.ErrMsg)
	}
	if result.AccessToken == "" {
		return "", fmt.Errorf("get token: empty access_token")
	}

	c.token = result.AccessToken
	ttl := time.Duration(result.ExpiresIn) * time.Second
	if ttl > 5*time.Minute {
		ttl -= 5 * time.Minute
	}
	c.tokenExp = time.Now().Add(ttl)
	logger.Infof(ctx, "[WecomDir] access token cached for %s", ttl)
	return c.token, nil
}

// getJSON 发起带鉴权的 GET 并解析企微响应信封。
func (c *Client) getJSON(ctx context.Context, path string, query url.Values, target any) error {
	token, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	if query == nil {
		query = url.Values{}
	}
	query.Set("access_token", token)

	u := c.config.EffectiveAPIBase() + path + "?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", path, err)
	}
	defer resp.Body.Close()

	if err := im.DecodeIMResponse(resp.Body, target); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

// ListDepartments 拉取完整部门树。
// 注意：企微 /department/list 一次返回全部部门（无分页）。
func (c *Client) ListDepartments(ctx context.Context) ([]Department, error) {
	var result struct {
		ErrCode    int          `json:"errcode"`
		ErrMsg     string       `json:"errmsg"`
		Department []Department `json:"department"`
	}
	if err := c.getJSON(ctx, "/cgi-bin/department/list", nil, &result); err != nil {
		return nil, err
	}
	if result.ErrCode != 0 {
		return nil, fmt.Errorf("list departments: code=%d msg=%s", result.ErrCode, result.ErrMsg)
	}
	return result.Department, nil
}

// ListUsers 拉取成员详情。企微 /user/list（不设 fetch_child）
// 需要遍历部门；/user/simplelist 更轻量但缺少 mobile/status。
// 按 API 约定使用 /user/list + department_id。
func (c *Client) ListUsers(ctx context.Context, deptID int64) ([]User, error) {
	q := url.Values{}
	q.Set("department_id", fmt.Sprintf("%d", deptID))
	q.Set("fetch_child", "0")

	var result struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
		UserList []User `json:"userlist"`
	}
	if err := c.getJSON(ctx, "/cgi-bin/user/list", q, &result); err != nil {
		return nil, err
	}
	if result.ErrCode != 0 {
		return nil, fmt.Errorf("list users dept=%d: code=%d msg=%s", deptID, result.ErrCode, result.ErrMsg)
	}
	return result.UserList, nil
}
