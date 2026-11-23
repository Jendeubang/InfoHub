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

// Client is a minimal WeCom Contacts API client.
// Token caching logic mirrors internal/im/wecom/webhook_adapter.go:400-446,
// adapted for the address-book secret. Uses im.DecodeIMResponse for errcode handling.
type Client struct {
	config Config

	mu        sync.Mutex
	token     string
	tokenExp  time.Time
	http      *http.Client
}

// NewClient constructs a Contacts API client from the (decrypted) config.
func NewClient(config Config) *Client {
	return &Client{
		config: config,
		http:   &http.Client{Timeout: 20 * time.Second},
	}
}

// accessToken fetches and caches a token with a 5-minute safety margin.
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

// getJSON performs an authenticated GET and decodes the WeCom envelope.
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

// ListDepartments fetches the full department tree.
// Note: WeCom /department/list returns all departments in one call (no pagination).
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

// ListUsers fetches all users with full details. WeCom /user/list (no fetch_child)
// requires iterating departments; /user/simplelist is lighter but lacks mobile/status.
// We use /user/list with department_id per the API contract.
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
