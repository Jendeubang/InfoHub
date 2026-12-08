package lexiang

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordedCall struct {
	Method      string
	Tool        string
	Args        map[string]any
	Auth        string
	Session     string
	Accept      string
	CompanyFrom string
}

type toolReply struct {
	result map[string]any
	status int
	rpcErr *rpcErrorWire
}

// testMCP is a minimal Streamable HTTP server: it answers initialize and the
// initialized notification itself and delegates tools/call to the test case.
type testMCP struct {
	mu      sync.Mutex
	calls   []recordedCall
	toolFn  func(tool string, args map[string]any, nth int) toolReply
	sse     bool
	session string
}

func (m *testMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params map[string]any  `json:"params"`
	}
	_ = json.Unmarshal(body, &req)

	call := recordedCall{
		Method:      req.Method,
		Auth:        r.Header.Get("Authorization"),
		Session:     r.Header.Get("Mcp-Session-Id"),
		Accept:      r.Header.Get("Accept"),
		CompanyFrom: r.URL.Query().Get("company_from"),
	}
	if req.Method == "tools/call" {
		call.Tool, _ = req.Params["name"].(string)
		call.Args, _ = req.Params["arguments"].(map[string]any)
	}
	m.mu.Lock()
	m.calls = append(m.calls, call)
	nth := -1 // zero-based attempt index for this method+tool
	for _, prior := range m.calls {
		if prior.Method == req.Method && prior.Tool == call.Tool {
			nth++
		}
	}
	m.mu.Unlock()

	switch req.Method {
	case "initialize":
		session := m.session
		if session == "" {
			session = "test-session-001"
		}
		w.Header().Set("Mcp-Session-Id", session)
		m.write(w, req.ID, map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"capabilities":    map[string]any{},
			"serverInfo":      map[string]any{"name": "stub", "version": "1"},
		}, nil, http.StatusOK)
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "tools/call":
		reply := toolReply{result: map[string]any{"ok": true}}
		if m.toolFn != nil {
			reply = m.toolFn(call.Tool, call.Args, nth)
		}
		if reply.status == 0 && reply.rpcErr == nil {
			reply.status = http.StatusOK
		}
		m.write(w, req.ID, reply.result, reply.rpcErr, reply.status)
	default:
		m.write(w, req.ID, nil, &rpcErrorWire{Code: -32601, Message: "Method not found"}, http.StatusOK)
	}
}

func (m *testMCP) write(w http.ResponseWriter, id json.RawMessage, result any, rpcErr *rpcErrorWire, status int) {
	if status == 0 {
		status = http.StatusOK
	}
	msg := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		msg["error"] = rpcErr
	} else {
		msg["result"] = result
	}
	payload, _ := json.Marshal(msg)
	if m.sse {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(status)
		// A distractor frame with an unrelated id proves id-based matching.
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", `{"jsonrpc":"2.0","id":99999,"result":{"noise":true}}`)
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func (m *testMCP) snapshot() []recordedCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]recordedCall(nil), m.calls...)
}

func (m *testMCP) count(method string) int {
	n := 0
	for _, call := range m.snapshot() {
		if call.Method == method {
			n++
		}
	}
	return n
}

const testToken = "lxmcp_test_secret_value_12345"

func testConfig(endpoint string) *Config {
	return &Config{
		Mode:             ModeReal,
		Endpoint:         endpoint,
		Token:            testToken,
		CompanyFrom:      "test-company-from",
		ConnectTimeout:   time.Second,
		RequestTimeout:   2 * time.Second,
		MaxRetries:       3,
		RetryBase:        time.Millisecond,
		RetryMax:         4 * time.Millisecond,
		CircuitThreshold: 1000,
		CircuitOpen:      time.Millisecond,
		RateRPS:          0,
		Fingerprint:      Fingerprint(testToken),
	}
}

func newTestClient(t *testing.T, m *testMCP) *Client {
	t.Helper()
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	client, err := NewClient(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client
}

func toolTextResult(text string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
	}
}

func TestClientInitializeAndToolsCallJSON(t *testing.T) {
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		return toolReply{result: map[string]any{
			"structuredContent": map[string]any{"entry": map[string]any{"id": "entry-json-1"}},
			"content":           []map[string]any{{"type": "text", "text": "ok"}},
		}}
	}}
	client := newTestClient(t, m)
	result, err := client.CallTool(context.Background(), "entry_create_entry", map[string]any{
		"entry_type": "page",
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if got := result.EntryID(); got != "entry-json-1" {
		t.Fatalf("entry id = %q", got)
	}

	calls := m.snapshot()
	if len(calls) != 3 {
		t.Fatalf("expected initialize + notification + tools/call, got %d", len(calls))
	}
	if calls[0].Method != "initialize" || calls[1].Method != "notifications/initialized" ||
		calls[2].Method != "tools/call" {
		t.Fatalf("wrong call order: %+v", calls)
	}
	if calls[2].Tool != "entry_create_entry" {
		t.Fatalf("wrong tool: %q", calls[2].Tool)
	}
	if calls[2].Session != "test-session-001" {
		t.Fatalf("Mcp-Session-Id not propagated: %q", calls[2].Session)
	}
	for _, call := range calls {
		if call.Auth != "Bearer "+testToken {
			t.Fatal("Authorization header missing or wrong")
		}
		if !strings.Contains(call.Accept, "text/event-stream") || !strings.Contains(call.Accept, "application/json") {
			t.Fatalf("Accept header wrong: %q", call.Accept)
		}
		if call.CompanyFrom != "test-company-from" {
			t.Fatalf("company_from query missing: %q", call.CompanyFrom)
		}
	}
	if client.protocolVersion != mcpProtocolVersion {
		t.Fatalf("protocol version not captured: %q", client.protocolVersion)
	}
}

func TestClientSSEDataFrames(t *testing.T) {
	m := &testMCP{sse: true, toolFn: func(tool string, args map[string]any, nth int) toolReply {
		return toolReply{result: toolTextResult(`{"entry":{"id":"entry-sse-2"},"markdown":"# hi"}`)}
	}}
	client := newTestClient(t, m)
	result, err := client.CallTool(context.Background(), "block_fetch_page", map[string]any{"entry_id": "e"})
	if err != nil {
		t.Fatalf("CallTool SSE: %v", err)
	}
	if got := result.EntryID(); got != "entry-sse-2" {
		t.Fatalf("SSE entry id = %q", got)
	}
	if got := result.Text("markdown", "content", "text"); got != "# hi" {
		t.Fatalf("SSE markdown = %q", got)
	}
	if m.count("tools/call") != 1 {
		t.Fatalf("SSE distractor frame triggered extra call: %d", m.count("tools/call"))
	}
}

func TestClientCallToolFallbackOnce(t *testing.T) {
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		if tool == "entry_create_entry" {
			return toolReply{rpcErr: &rpcErrorWire{Code: -32601, Message: "Tool not found: entry_create_entry"}}
		}
		if tool == "call_tool" {
			if args["tool_name"] != "entry_create_entry" {
				t.Errorf("proxy tool_name = %v", args["tool_name"])
			}
			return toolReply{result: map[string]any{
				"structuredContent": map[string]any{"entry": map[string]any{"id": "entry-proxy-3"}},
			}}
		}
		return toolReply{result: map[string]any{}}
	}}
	client := newTestClient(t, m)
	result, err := client.CallTool(context.Background(), "entry_create_entry", map[string]any{"name": "x"})
	if err != nil {
		t.Fatalf("fallback CallTool: %v", err)
	}
	if result.EntryID() != "entry-proxy-3" {
		t.Fatalf("proxy entry id = %q", result.EntryID())
	}
	if m.count("tools/call") != 2 {
		t.Fatalf("expected exactly one fallback, got %d tool calls", m.count("tools/call"))
	}
}

// A restricted lxmcp token answers a direct business-tool call with HTTP 200,
// result.isError=true and a "tool is not allowed" text. The tool is reachable
// only via call_tool, so the adapter must route once through the proxy.
func TestClientCallToolNotAllowedFallsBackToProxy(t *testing.T) {
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		if tool == "entry_create_entry" {
			return toolReply{result: map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": "tool is not allowed: entry_create_entry"}},
			}}
		}
		if tool == "call_tool" {
			if args["tool_name"] != "entry_create_entry" {
				t.Errorf("proxy tool_name = %v", args["tool_name"])
			}
			proxyArgs, _ := args["arguments"].(map[string]any)
			if proxyArgs["name"] != "proxied-page" {
				t.Errorf("proxy arguments.name = %v", proxyArgs["name"])
			}
			return toolReply{result: map[string]any{
				"structuredContent": map[string]any{"entry": map[string]any{"id": "entry-proxy-whitelist-4"}},
			}}
		}
		return toolReply{result: map[string]any{}}
	}}
	client := newTestClient(t, m)
	result, err := client.CallTool(context.Background(), "entry_create_entry", map[string]any{"name": "proxied-page"})
	if err != nil {
		t.Fatalf("not-allowed fallback CallTool: %v", err)
	}
	if got := result.EntryID(); got != "entry-proxy-whitelist-4" {
		t.Fatalf("proxy entry id = %q", got)
	}

	calls := m.snapshot()
	if len(calls) != 4 {
		t.Fatalf("expected initialize + notification + direct + proxy, got %d calls", len(calls))
	}
	if calls[2].Method != "tools/call" || calls[2].Tool != "entry_create_entry" {
		t.Fatalf("direct call missing or out of order: %+v", calls[2])
	}
	if calls[3].Method != "tools/call" || calls[3].Tool != "call_tool" {
		t.Fatalf("proxy call missing or out of order: %+v", calls[3])
	}
	if got := m.count("tools/call"); got != 2 {
		t.Fatalf("expected exactly one fallback, got %d tool calls", got)
	}
}

// If the proxy itself answers with the same whitelist rejection, the adapter
// must not fall back a second time and must not leak the upstream text.
func TestClientCallToolNotAllowedProxyStillFailsOnce(t *testing.T) {
	const upstreamText = "tool is not allowed: entry_create_entry"
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		return toolReply{result: map[string]any{
			"isError": true,
			"content": []map[string]any{{"type": "text", "text": upstreamText}},
		}}
	}}
	client := newTestClient(t, m)
	err := client.WithRetry(context.Background(), "entry_create_entry", func(ctx context.Context) error {
		_, callErr := client.CallTool(ctx, "entry_create_entry", map[string]any{"name": "x"})
		return callErr
	})
	if err == nil {
		t.Fatal("expected tool error after the single fallback")
	}
	var toolErr *ToolError
	if !asToolError(err, &toolErr) {
		t.Fatalf("expected ToolError, got %T %v", err, err)
	}
	if !toolErr.notAllowed {
		t.Fatal("expected internal notAllowed classification on ToolError")
	}
	retryable, code := Classify(err)
	if retryable || code != "TOOL_NOT_ALLOWED" {
		t.Fatalf("Classify = %v/%s, want false/TOOL_NOT_ALLOWED", retryable, code)
	}
	if got := m.count("tools/call"); got != 2 {
		t.Fatalf("expected exactly one fallback (2 calls total), got %d", got)
	}
	for _, rendered := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%+v", toolErr)} {
		if strings.Contains(rendered, upstreamText) || strings.Contains(strings.ToLower(rendered), "not allowed") {
			t.Fatalf("upstream rejection text leaked: %q", rendered)
		}
	}
}

func TestClientNoRetryOn401AndNoCredentialLeak(t *testing.T) {
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		return toolReply{
			status: http.StatusUnauthorized,
			rpcErr: &rpcErrorWire{Code: -32001, Message: "Bearer " + testToken + " rejected"},
		}
	}}
	client := newTestClient(t, m)
	err := client.WithRetry(context.Background(), "block_update_page", func(ctx context.Context) error {
		_, err := client.CallTool(ctx, "block_update_page", map[string]any{"entry_id": "e"})
		return err
	})
	if err == nil {
		t.Fatal("expected auth error")
	}
	if got := m.count("tools/call"); got != 1 {
		t.Fatalf("401 must not retry, got %d tool calls", got)
	}
	var rpcErr *RPCError
	if !asRPCError(err, &rpcErr) || rpcErr.HTTPStatus != http.StatusUnauthorized {
		t.Fatalf("expected RPCError 401, got %T %v", err, err)
	}
	// No formatting verb may expose the token or the upstream message.
	for _, rendered := range []string{err.Error(), fmt.Sprintf("%+v", rpcErr)} {
		if strings.Contains(rendered, testToken) || strings.Contains(rendered, "rejected") {
			t.Fatalf("credential/upstream text leaked: %q", rendered)
		}
	}
	if got := Fingerprint(testToken); len(got) != 8 || got != client.cfg.Fingerprint {
		t.Fatalf("fingerprint = %q", got)
	}
}

func TestClientRetryOn429And5xx(t *testing.T) {
	statuses := []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusOK}
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		if nth < len(statuses) && statuses[nth] != http.StatusOK {
			return toolReply{status: statuses[nth], rpcErr: &rpcErrorWire{Code: -32603, Message: "transient"}}
		}
		return toolReply{result: map[string]any{"structuredContent": map[string]any{"ok": true}}}
	}}
	client := newTestClient(t, m)
	err := client.WithRetry(context.Background(), "block_fetch_page", func(ctx context.Context) error {
		_, err := client.CallTool(ctx, "block_fetch_page", map[string]any{"entry_id": "e"})
		return err
	})
	if err != nil {
		t.Fatalf("retry should eventually succeed: %v", err)
	}
	if got := m.count("tools/call"); got != 4 {
		t.Fatalf("expected 4 attempts, got %d", got)
	}
}

func TestClientToolBusinessErrorNotRetried(t *testing.T) {
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		return toolReply{result: map[string]any{"isError": true, "content": []map[string]any{
			{"type": "text", "text": "invalid markdown"},
		}}}
	}}
	client := newTestClient(t, m)
	err := client.WithRetry(context.Background(), "block_update_page", func(ctx context.Context) error {
		_, err := client.CallTool(ctx, "block_update_page", map[string]any{})
		return err
	})
	var toolErr *ToolError
	if err == nil || !asToolError(err, &toolErr) {
		t.Fatalf("expected ToolError, got %v", err)
	}
	if strings.Contains(err.Error(), "invalid markdown") {
		t.Fatalf("tool error leaked remote text: %q", err.Error())
	}
	if got := m.count("tools/call"); got != 1 {
		t.Fatalf("business error must not retry, got %d", got)
	}
}

func TestLoadConfigFailFastAndDefaults(t *testing.T) {
	t.Setenv(EnvWriterMode, "real")
	t.Setenv(EnvToken, "")
	t.Setenv(EnvCompanyFrom, "")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("real mode without credentials must fail")
	}
	t.Setenv(EnvToken, testToken)
	if _, err := LoadConfig(); err == nil {
		t.Fatal("real mode without company_from must fail")
	}
	t.Setenv(EnvCompanyFrom, "abc")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ConnectTimeout != DefaultConnectTimeout || cfg.MaxRetries != DefaultMaxRetries ||
		cfg.RetryBase != DefaultRetryBase || cfg.RetryMax != DefaultRetryMax {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	if !strings.Contains(cfg.EndpointURL(), "company_from=abc") {
		t.Fatalf("company_from query missing: %q", cfg.EndpointURL())
	}
}

func TestBackoffCaps(t *testing.T) {
	if got := Backoff(0, 5*time.Second, 15*time.Minute); got != 5*time.Second {
		t.Fatalf("backoff(0) = %v", got)
	}
	if got := Backoff(50, 5*time.Second, 15*time.Minute); got != 15*time.Minute {
		t.Fatalf("backoff cap = %v", got)
	}
}

// Small adapters keep the assertions free of reflect imports.
func asRPCError(err error, target **RPCError) bool {
	for err != nil {
		if e, ok := err.(*RPCError); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func asToolError(err error, target **ToolError) bool {
	for err != nil {
		if e, ok := err.(*ToolError); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestSafeSummaryShowsEffectiveValuesWithoutSecrets(t *testing.T) {
	cfg := testConfig("http://unused.invalid")
	cfg.ConnectTimeout = 7 * time.Second
	cfg.RateRPS = 2
	summary := cfg.SafeSummary()
	if !strings.Contains(summary, "connect_timeout=7s") || !strings.Contains(summary, "rate_rps=2") ||
		!strings.Contains(summary, "max_retries=3") {
		t.Fatalf("effective values missing from summary: %q", summary)
	}
	if strings.Contains(summary, testToken) || strings.Contains(summary, cfg.CompanyFrom) ||
		strings.Contains(summary, cfg.Endpoint) || strings.Contains(summary, "company_from") {
		t.Fatalf("summary leaked a secret: %q", summary)
	}
}

func TestTransportErrorDoesNotLeakEndpoint(t *testing.T) {
	srv := httptest.NewServer(&testMCP{})
	cfg := testConfig(srv.URL)
	company := cfg.CompanyFrom
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	// Force a connection-refused URL error whose text normally embeds the
	// full request URL including company_from.
	srv.Close()

	err = client.WithRetry(context.Background(), "block_fetch_page", func(ctx context.Context) error {
		_, callErr := client.CallTool(ctx, "block_fetch_page", map[string]any{"entry_id": "e"})
		return callErr
	})
	if err == nil {
		t.Fatal("expected transport error")
	}
	var transportErr *TransportError
	if !asTransportError(err, &transportErr) {
		t.Fatalf("expected sanitized TransportError, got %T %v", err, err)
	}
	u, parseErr := url.Parse(srv.URL)
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	forlabel := []string{"http://", "https://", "dial tcp", "company_from", company, u.Hostname(), u.Host}
	for _, rendered := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%v", transportErr)} {
		for _, needle := range forlabel {
			if strings.Contains(rendered, needle) {
				t.Fatalf("transport error leaked %q: %q", needle, rendered)
			}
		}
	}
}

func TestTransportErrorClassification(t *testing.T) {
	cases := []struct {
		err       *TransportError
		retryable bool
		code      string
	}{
		{&TransportError{Canceled: true}, false, "CANCELED"},
		{&TransportError{Timeout: true}, true, "TIMEOUT"},
		{&TransportError{}, true, "TRANSPORT"},
	}
	for _, tc := range cases {
		retryable, code := Classify(tc.err)
		if retryable != tc.retryable || code != tc.code {
			t.Fatalf("Classify(%v) = %v/%s, want %v/%s", tc.err, retryable, code, tc.retryable, tc.code)
		}
	}
}

func asTransportError(err error, target **TransportError) bool {
	for err != nil {
		if e, ok := err.(*TransportError); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// V-15: a transport-level 200 carrying a JSON-RPC -32603 body error must be
// retried just like a 5xx status.
func TestClientRetriesBodyInternalErrorOnHTTP200(t *testing.T) {
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		if nth < 2 {
			return toolReply{status: http.StatusOK, rpcErr: &rpcErrorWire{Code: -32603, Message: "internal"}}
		}
		return toolReply{result: map[string]any{"structuredContent": map[string]any{"ok": true}}}
	}}
	client := newTestClient(t, m)
	err := client.WithRetry(context.Background(), "block_update_page", func(ctx context.Context) error {
		_, err := client.CallTool(ctx, "block_update_page", map[string]any{"entry_id": "e"})
		return err
	})
	if err != nil {
		t.Fatalf("body -32603 should be retried: %v", err)
	}
	if got := m.count("tools/call"); got != 3 {
		t.Fatalf("expected 3 attempts, got %d", got)
	}
}

// V-16: auth/parameter 4xx statuses must never be replayed.
func TestClientNoRetryOn403404422(t *testing.T) {
	for _, status := range []int{
		http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity,
	} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
				return toolReply{status: status, rpcErr: &rpcErrorWire{Code: -32000, Message: "rejected"}}
			}}
			client := newTestClient(t, m)
			err := client.WithRetry(context.Background(), "block_update_page", func(ctx context.Context) error {
				_, err := client.CallTool(ctx, "block_update_page", map[string]any{"entry_id": "e"})
				return err
			})
			if err == nil {
				t.Fatalf("status %d must fail", status)
			}
			if got := m.count("tools/call"); got != 1 {
				t.Fatalf("status %d must not retry, got %d calls", status, got)
			}
			var rpcErr *RPCError
			if !asRPCError(err, &rpcErr) || rpcErr.HTTPStatus != status {
				t.Fatalf("expected RPCError %d, got %T %v", status, err, err)
			}
		})
	}
}

func TestToolResultSessionFromRealApplyUploadShape(t *testing.T) {
	raw := `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"{\"code\":0,\"message\":\"ok\",\"data\":{\"session\":{\"session_id\":\"sess-1\",\"type\":\"PRE_SIGNED_URL\",\"objects\":[{\"key\":\"k\",\"mime_type\":\"text/plain\",\"upload_url\":\"https://upload.example.invalid/put\"}]}},\"request_id\":\"req-1\"}"}],"structuredContent":{"session":{"session_id":"sess-1","type":"PRE_SIGNED_URL","objects":[{"key":"k","mime_type":"text/plain","upload_url":"https://upload.example.invalid/put"}]}}}}`
	msg := &rpcMessage{Result: json.RawMessage(raw[0:0])}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		t.Fatal(err)
	}
	msg.Result = envelope.Result
	result, err := parseToolResult(msg)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, uploadURL := result.Session()
	if sessionID != "sess-1" || uploadURL != "https://upload.example.invalid/put" {
		t.Fatalf("session=%q url=%q", sessionID, uploadURL)
	}
}
