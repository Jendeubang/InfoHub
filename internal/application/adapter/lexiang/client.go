package lexiang

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
)

const (
	mcpProtocolVersion = "2025-03-26"
	maxResponseBytes   = 4 << 20
	clientName         = "weknora-lexiang-sync"
	clientVersion      = "1.0.0"
)

// Client is a stateful MCP Streamable HTTP client. One Client owns one MCP
// session; it is safe for concurrent use and serializes session initialization.
type Client struct {
	cfg        *Config
	endpoint   string
	httpClient *http.Client
	circuit    *CircuitBreaker
	limiter    *RateLimiter

	initMu          sync.Mutex
	initialized     bool
	sessionID       string
	protocolVersion string

	idMu   sync.Mutex
	nextID int64
}

// NewClient validates the configuration and builds the HTTP transport. The
// request URL includes company_from as a query parameter only; it is never
// retained in a loggable field.
func NewClient(cfg *Config) (*Client, error) {
	if cfg == nil {
		return nil, fmt.Errorf("lexiang adapter: nil config")
	}
	if cfg.Token == "" || cfg.CompanyFrom == "" {
		return nil, fmt.Errorf("lexiang adapter: credentials required for real client")
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: cfg.ConnectTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   cfg.ConnectTimeout,
		ResponseHeaderTimeout: cfg.RequestTimeout,
		ExpectContinueTimeout: time.Second,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
	}
	return &Client{
		cfg:        cfg,
		endpoint:   cfg.EndpointURL(),
		httpClient: &http.Client{Transport: transport},
		circuit:    NewCircuitBreaker(cfg.CircuitThreshold, cfg.CircuitOpen),
		limiter:    NewRateLimiter(cfg.RateRPS),
	}, nil
}

// ensureInitialized performs initialize + notifications/initialized exactly
// once per session and captures Mcp-Session-Id plus the server protocol version.
func (c *Client) ensureInitialized(ctx context.Context) error {
	c.initMu.Lock()
	defer c.initMu.Unlock()
	if c.initialized {
		return nil
	}

	id := c.newID()
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": clientName, "version": clientVersion},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("lexiang adapter: marshal initialize")
	}
	msg, session, err := c.post(ctx, "initialize", raw, id, "")
	if err != nil {
		return err
	}
	if session != "" {
		c.sessionID = session
	}
	var initResult struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(msg.Result) > 0 {
		_ = json.Unmarshal(msg.Result, &initResult)
	}
	if initResult.ProtocolVersion != "" {
		c.protocolVersion = initResult.ProtocolVersion
	}

	notif, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
		"params":  map[string]any{"protocolVersion": c.protocolVersion},
	})
	if err != nil {
		return fmt.Errorf("lexiang adapter: marshal initialized notification")
	}
	if _, _, err := c.post(ctx, "notifications/initialized", notif, 0, c.sessionID); err != nil {
		return err
	}
	c.initialized = true
	return nil
}

func (c *Client) newID() int64 {
	c.idMu.Lock()
	defer c.idMu.Unlock()
	c.nextID++
	return c.nextID
}

// post performs one HTTP exchange. Logging is restricted to method label,
// HTTP status, cost, error class and credential fingerprint: no body, no
// markdown, no URL (the URL carries company_from) and no token.
func (c *Client) post(ctx context.Context, label string, body []byte, wantID int64, session string) (*rpcMessage, string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, "", fmt.Errorf("lexiang adapter: build request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}

	started := time.Now()
	resp, err := c.httpClient.Do(req)
	costMS := time.Since(started).Milliseconds()
	if err != nil {
		// The raw *url.Error carries the whole request URL (company_from
		// included). Keep only a sanitized classification and drop it here.
		transportErr := newTransportError(err)
		_, class := Classify(transportErr)
		logger.Warnf(ctx, "[lexiang] mcp_call method=%s status=0 cost_ms=%d cred=%s code=%s",
			label, costMS, c.cfg.Fingerprint, class)
		return nil, "", transportErr
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if readErr != nil {
		transportErr := newTransportError(readErr)
		_, class := Classify(transportErr)
		logger.Warnf(ctx, "[lexiang] mcp_call method=%s status=%d cost_ms=%d cred=%s code=%s",
			label, resp.StatusCode, costMS, c.cfg.Fingerprint, class)
		return nil, resp.Header.Get("Mcp-Session-Id"), transportErr
	}
	sessionHeader := resp.Header.Get("Mcp-Session-Id")
	ct := resp.Header.Get("Content-Type")

	if resp.StatusCode >= http.StatusBadRequest {
		code, message := extractWireError(respBody, ct)
		rpcErr := &RPCError{
			HTTPStatus: resp.StatusCode, Code: code, Tool: label,
			toolMissing: toolNotFound(code, message),
		}
		_, class := Classify(rpcErr)
		logger.Warnf(ctx, "[lexiang] mcp_call method=%s status=%d cost_ms=%d cred=%s code=%s",
			label, resp.StatusCode, costMS, c.cfg.Fingerprint, class)
		return nil, sessionHeader, rpcErr
	}
	// A notification may be answered with 202/204 and an empty body.
	if len(bytes.TrimSpace(respBody)) == 0 {
		logger.Infof(ctx, "[lexiang] mcp_call method=%s status=%d cost_ms=%d cred=%s code=OK",
			label, resp.StatusCode, costMS, c.cfg.Fingerprint)
		return &rpcMessage{}, sessionHeader, nil
	}
	msg, err := decodeRPCBody(ct, respBody, wantID)
	if err != nil {
		logger.Warnf(ctx, "[lexiang] mcp_call method=%s status=%d cost_ms=%d cred=%s code=PROTOCOL",
			label, resp.StatusCode, costMS, c.cfg.Fingerprint)
		return nil, sessionHeader, err
	}
	if msg.Error != nil {
		rpcErr := &RPCError{
			Code: msg.Error.Code, Tool: label,
			toolMissing: toolNotFound(msg.Error.Code, msg.Error.Message),
		}
		_, class := Classify(rpcErr)
		logger.Warnf(ctx, "[lexiang] mcp_call method=%s status=%d cost_ms=%d cred=%s code=%s",
			label, resp.StatusCode, costMS, c.cfg.Fingerprint, class)
		return nil, sessionHeader, rpcErr
	}
	logger.Infof(ctx, "[lexiang] mcp_call method=%s status=%d cost_ms=%d cred=%s code=OK",
		label, resp.StatusCode, costMS, c.cfg.Fingerprint)
	return msg, sessionHeader, nil
}

func extractWireError(body []byte, contentType string) (int, string) {
	msg, err := decodeRPCBody(contentType, body, 0)
	if err != nil || msg.Error == nil {
		return 0, ""
	}
	return msg.Error.Code, msg.Error.Message
}

// rpc performs one JSON-RPC call with a fresh id and returns its message.
func (c *Client) rpc(ctx context.Context, method string, params map[string]any, label string) (*rpcMessage, error) {
	id := c.newID()
	payload := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("lexiang adapter: marshal rpc params")
	}
	msg, _, err := c.post(ctx, methodLabel(label, method), raw, id, c.sessionID)
	if err != nil {
		return nil, err
	}
	return msg, nil
}

func methodLabel(label, method string) string {
	if label != "" {
		return label
	}
	return method
}

// CallTool calls a named MCP tool once. It falls back to the call_tool proxy
// exactly once in two cases:
//   - the direct call fails with -32601 / "Tool not found"; or
//   - the direct call returns HTTP 200 with result.isError=true and an
//     "is not allowed" rejection, which is how a restricted lxmcp token
//     answers a business tool that is only reachable through the proxy.
//
// The proxy fallback is budgeted to a single attempt (fellBack) so a second
// "not allowed" cannot loop. No retry happens here; callers use WithRetry
// around this method so write paths can reconcile before replay.
func (c *Client) CallTool(ctx context.Context, tool string, args map[string]any) (*ToolResult, error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}

	fellBack := false
	msg, err := c.callToolRPC(ctx, tool, args)
	if err != nil {
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) && rpcErr.toolMissing {
			msg, err = c.callToolProxy(ctx, tool, args)
			fellBack = true
		}
	}
	if err != nil {
		return nil, err
	}
	result, err := parseToolResult(msg)
	if err != nil {
		return nil, err
	}

	// A restricted token exposes only call_tool/lexiang_fetch in tools/list.
	// Calling a business tool directly returns isError=true with a
	// "tool is not allowed" text instead of a JSON-RPC error, so the existing
	// toolMissing branch above never fires. Route once through the proxy.
	if result.IsError && !fellBack && tool != toolProxy && toolResultNotAllowed(result) {
		msg, err = c.callToolProxy(ctx, tool, args)
		if err != nil {
			return nil, err
		}
		result, err = parseToolResult(msg)
		if err != nil {
			return nil, err
		}
	}

	if result.IsError {
		// Keep only a classification bit; the upstream rejection text is
		// never stored, logged or rendered by Error().
		return nil, &ToolError{Tool: tool, notAllowed: toolResultNotAllowed(result)}
	}
	return result, nil
}

// callToolProxy routes a business tool through the call_tool proxy. The
// arguments keep the adapter contract shape understood by the remote proxy.
func (c *Client) callToolProxy(ctx context.Context, tool string, args map[string]any) (*rpcMessage, error) {
	return c.callToolRPC(ctx, toolProxy, map[string]any{
		"tool_name": tool, "arguments": args,
	})
}

func (c *Client) callToolRPC(ctx context.Context, tool string, args map[string]any) (*rpcMessage, error) {
	msg, err := c.rpc(ctx, "tools/call", map[string]any{
		"name": tool, "arguments": args,
	}, tool)
	if err != nil {
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) {
			rpcErr.Tool = tool
		}
		return nil, err
	}
	return msg, nil
}

// WithRetry applies rate limiting, circuit breaking and bounded exponential
// backoff to an operation. Hooks run before each retry and may reconcile state
// (readback) to stop a non-idempotent replay.
func (c *Client) WithRetry(ctx context.Context, name string, fn func(context.Context) error, hooks ...RetryHook) error {
	var lastErr error
	for attempt := 0; attempt <= c.cfg.MaxRetries; attempt++ {
		if err := c.limiter.Wait(ctx); err != nil {
			return err
		}
		if !c.circuit.Allow() {
			return ErrCircuitOpen
		}
		err := fn(ctx)
		if err == nil {
			c.circuit.RecordSuccess()
			return nil
		}
		lastErr = err
		retryable, code := Classify(err)
		if isRemoteFailure(code) {
			c.circuit.RecordFailure()
		}
		if !retryable || attempt == c.cfg.MaxRetries {
			return err
		}
		for _, hook := range hooks {
			handled, hookErr := hook(ctx, attempt, lastErr)
			if handled {
				if hookErr == nil {
					c.circuit.RecordSuccess()
				}
				return hookErr
			}
		}
		if err := sleepCtx(ctx, Backoff(attempt, c.cfg.RetryBase, c.cfg.RetryMax)); err != nil {
			return err
		}
	}
	return lastErr
}

func isRemoteFailure(code string) bool {
	switch code {
	case "RATE_LIMIT", "REMOTE_5XX", "REMOTE_INTERNAL", "TIMEOUT", "TRANSPORT":
		return true
	default:
		return false
	}
}

// ToolResult is the unpacked tool payload. Both structuredContent and
// content[].text (parsed as JSON when possible) are searched by field name.
type ToolResult struct {
	IsError bool
	objects []map[string]any
	texts   []string
}

func parseToolResult(msg *rpcMessage) (*ToolResult, error) {
	if msg == nil || len(msg.Result) == 0 {
		return nil, fmt.Errorf("lexiang adapter: empty tool result")
	}
	var wire struct {
		IsError           bool `json:"isError"`
		StructuredContent any  `json:"structuredContent"`
		Content           []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(msg.Result, &wire); err != nil {
		return nil, fmt.Errorf("lexiang adapter: malformed tool result")
	}
	out := &ToolResult{IsError: wire.IsError}
	if obj, ok := wire.StructuredContent.(map[string]any); ok {
		out.objects = append(out.objects, obj)
	}
	for _, item := range wire.Content {
		if item.Text == "" {
			continue
		}
		out.texts = append(out.texts, item.Text)
		var obj map[string]any
		if json.Unmarshal([]byte(item.Text), &obj) == nil && obj != nil {
			out.objects = append(out.objects, obj)
		}
	}
	return out, nil
}

// toolResultNotAllowed reports the business-level whitelist rejection used by
// tokens whose tools/list exposes only the call_tool proxy. It inspects the
// unpacked content text internally and returns only a boolean, so the raw
// upstream message can never reach an error, a log line or an audit row.
func toolResultNotAllowed(result *ToolResult) bool {
	if result == nil || !result.IsError {
		return false
	}
	for _, text := range result.texts {
		if strings.Contains(strings.ToLower(text), "not allowed") {
			return true
		}
	}
	return false
}

// Text returns the first string value among keys, including entry.id nested
// under an "entry" object. It falls back to the first raw content text.
func (r *ToolResult) Text(keys ...string) string {
	if r == nil {
		return ""
	}
	for _, obj := range r.objects {
		for _, key := range keys {
			if value, ok := obj[key]; ok {
				if text, ok := value.(string); ok && text != "" {
					return text
				}
			}
		}
		if entry, ok := obj["entry"].(map[string]any); ok {
			for _, key := range keys {
				if value, ok := entry[key]; ok {
					if text, ok := value.(string); ok && text != "" {
						return text
					}
				}
			}
		}
	}
	if len(r.texts) > 0 {
		return r.texts[0]
	}
	return ""
}

// EntryID extracts an entry id from structuredContent, a nested entry object
// or a JSON-encoded content text.
func (r *ToolResult) EntryID() string {
	return r.Text("id", "entry_id")
}

// stringField returns the first non-empty string for keys at the top level of
// structuredContent / parsed content objects. Unlike Text it never falls back
// to a raw content blob, so a JSON envelope cannot be mistaken for a value.
func (r *ToolResult) stringField(keys ...string) string {
	if r == nil {
		return ""
	}
	for _, obj := range r.objects {
		for _, key := range keys {
			if value, ok := obj[key]; ok {
				if text, ok := value.(string); ok && text != "" {
					return text
				}
			}
		}
	}
	return ""
}

// nestedString returns the first non-empty string for keys under a nested
// object (e.g. session.upload_url or entry.target_id).
func (r *ToolResult) nestedString(parent string, keys ...string) string {
	if r == nil {
		return ""
	}
	for _, obj := range r.objects {
		if child, ok := obj[parent].(map[string]any); ok {
			for _, key := range keys {
				if text, ok := child[key].(string); ok && text != "" {
					return text
				}
			}
		}
	}
	return ""
}

func (r *ToolResult) nestedMapString(parent, child string, keys ...string) string {
	if r == nil {
		return ""
	}
	for _, obj := range r.objects {
		outer, ok := obj[parent].(map[string]any)
		if !ok {
			continue
		}
		inner, ok := outer[child].(map[string]any)
		if !ok {
			continue
		}
		for _, key := range keys {
			if text, ok := inner[key].(string); ok && text != "" {
				return text
			}
		}
	}
	return ""
}

// Session returns the upload session id and pre-signed URL. Accepted shapes:
//   - flat {session_id,upload_url}
//   - nested {session:{session_id,upload_url}}
//   - real MCP {data:{session:{session_id}}} / {session:{session_id}} plus
//     {session:{objects:[{upload_url}]}}
func (r *ToolResult) Session() (sessionID, uploadURL string) {
	if r == nil {
		return "", ""
	}
	sessionID = r.stringField("session_id")
	if sessionID == "" {
		sessionID = r.nestedString("session", "session_id")
	}
	if sessionID == "" {
		sessionID = r.nestedString("data", "session_id")
	}
	if sessionID == "" {
		sessionID = r.nestedMapString("data", "session", "session_id")
	}
	uploadURL = r.stringField("upload_url")
	if uploadURL == "" {
		uploadURL = r.nestedString("session", "upload_url")
	}
	if uploadURL == "" {
		uploadURL = r.sessionObjectURL()
	}
	return sessionID, uploadURL
}

// sessionObjectURL extracts the pre-signed URL from the real apply_upload
// session.objects array. It never returns any other object field.
func (r *ToolResult) sessionObjectURL() string {
	if r == nil {
		return ""
	}
	for _, obj := range r.objects {
		session, ok := obj["session"].(map[string]any)
		if !ok {
			if data, ok := obj["data"].(map[string]any); ok {
				session, _ = data["session"].(map[string]any)
			}
		}
		if session == nil {
			continue
		}
		objects, ok := session["objects"].([]any)
		if !ok {
			continue
		}
		for _, item := range objects {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if text, ok := entry["upload_url"].(string); ok && text != "" {
				return text
			}
		}
	}
	return ""
}

// TargetID returns the file_id (target_id) from a file_commit_upload reply.
func (r *ToolResult) TargetID() string {
	if id := r.nestedString("entry", "target_id", "file_id", "id"); id != "" {
		return id
	}
	return r.stringField("target_id", "file_id")
}

// ToolNames returns the tool names from a search_tools reply, accepting both
// structuredContent.tools and a JSON-encoded content text.
func (r *ToolResult) ToolNames() []string {
	out := make([]string, 0)
	if r == nil {
		return out
	}
	seen := make(map[string]bool)
	for _, obj := range r.objects {
		raw, ok := obj["tools"]
		if !ok {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if name, ok := m["name"].(string); ok && name != "" && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

// Stringify is exposed for tests that assert id normalization.
func Stringify(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(value)
	}
}
