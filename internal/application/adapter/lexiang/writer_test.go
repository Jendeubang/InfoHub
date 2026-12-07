package lexiang

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Tencent/WeKnora/internal/extension/lexiangsync"
)

func expectedHash(markdown string) string {
	sum := sha256.Sum256([]byte(lexiangsync.NormalizeMarkdown(markdown)))
	return hex.EncodeToString(sum[:])
}

func createReq(markdown string) *lexiangsync.CreateEntryReq {
	target, _ := lexiangsync.FixedTarget(lexiangsync.SourceKBDocument)
	return &lexiangsync.CreateEntryReq{
		Target: target, Title: "真实同步标题", Markdown: markdown,
		Source: lexiangsync.SourceRecord{
			SourceType: lexiangsync.SourceKBDocument, SourceID: "doc-real-001", Version: 1,
		},
		Hash: "source-hash",
	}
}

func TestCreateEntryTwoStepOrderAndHash(t *testing.T) {
	var mu sync.Mutex
	remote := ""
	steps := []string{}
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		mu.Lock()
		steps = append(steps, tool)
		mu.Unlock()
		switch tool {
		case "entry_create_entry":
			if args["entry_type"] != "page" || args["parent_entry_id"] != lexiangsync.KBDocumentParentID ||
				args["name"] != "真实同步标题" {
				t.Errorf("create args = %+v", args)
			}
			return toolReply{result: map[string]any{
				"structuredContent": map[string]any{"entry": map[string]any{"id": "lx-real-1"}},
			}}
		case "block_update_page":
			if args["entry_id"] != "lx-real-1" || args["command"] != "replace_content" ||
				args["content_format"] != "markdown" {
				t.Errorf("update args = %+v", args)
			}
			mu.Lock()
			remote, _ = args["new_str"].(string)
			mu.Unlock()
			return toolReply{result: map[string]any{"structuredContent": map[string]any{"ok": true}}}
		case "block_fetch_page":
			mu.Lock()
			content := remote
			mu.Unlock()
			return toolReply{result: map[string]any{"structuredContent": map[string]any{"markdown": content}}}
		default:
			return toolReply{rpcErr: &rpcErrorWire{Code: -32601, Message: "Tool not found"}}
		}
	}}
	client := newTestClient(t, m)
	writer := &Writer{client: client, cfg: testConfig("")}

	markdown := "# 标题\n\n正文  \r\n第二行\n"
	got, err := writer.CreateEntry(context.Background(), createReq(markdown))
	if err != nil {
		t.Fatalf("CreateEntry: %v", err)
	}
	if got.EntryID != "lx-real-1" {
		t.Fatalf("entry id = %q", got.EntryID)
	}
	if got.Markdown != lexiangsync.NormalizeMarkdown(markdown) {
		t.Fatalf("markdown not normalized: %q", got.Markdown)
	}
	if got.TargetHash != expectedHash(markdown) {
		t.Fatalf("target hash = %q want %q", got.TargetHash, expectedHash(markdown))
	}

	mu.Lock()
	defer mu.Unlock()
	if len(steps) != 2 || steps[0] != "entry_create_entry" || steps[1] != "block_update_page" {
		t.Fatalf("unexpected tool order: %v", steps)
	}
}

func TestCreateEntryPartialErrorCarriesRealEntryID(t *testing.T) {
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		switch tool {
		case "entry_create_entry":
			return toolReply{result: map[string]any{
				"structuredContent": map[string]any{"entry": map[string]any{"id": "lx-partial-9"}},
			}}
		case "block_update_page":
			// Tool-layer business error: never retried by the client.
			return toolReply{result: map[string]any{"isError": true, "content": []map[string]any{
				{"type": "text", "text": "secret body must not be logged"},
			}}}
		default:
			// Neither readback path can confirm the body.
			return toolReply{rpcErr: &rpcErrorWire{Code: -32603, Message: "read failed"}}
		}
	}}
	client := newTestClient(t, m)
	writer := &Writer{client: client, cfg: testConfig("")}

	result, err := writer.CreateEntry(context.Background(), createReq("# body"))
	if result != nil {
		t.Fatalf("partial create must not return a success result: %+v", result)
	}
	var partial *lexiangsync.PartialWriteError
	if !errors.As(err, &partial) || partial.EntryID != "lx-partial-9" {
		t.Fatalf("expected PartialWriteError with entry id, got %T %v", err, err)
	}
	if strings.Contains(err.Error(), "secret body must not be logged") {
		t.Fatalf("remote body leaked into error: %q", err.Error())
	}
}

func TestCreateEntryReadbackConfirmsAmbiguousWrite(t *testing.T) {
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		switch tool {
		case "entry_create_entry":
			return toolReply{result: map[string]any{
				"structuredContent": map[string]any{"entry": map[string]any{"id": "lx-confirm-1"}},
			}}
		case "block_update_page":
			return toolReply{rpcErr: &rpcErrorWire{Code: -32603, Message: "timeout"}}
		case "block_fetch_page":
			return toolReply{result: map[string]any{
				"structuredContent": map[string]any{"markdown": "# body\n"},
			}}
		default:
			return toolReply{rpcErr: &rpcErrorWire{Code: -32603, Message: "no fallback"}}
		}
	}}
	client := newTestClient(t, m)
	writer := &Writer{client: client, cfg: testConfig("")}

	got, err := writer.CreateEntry(context.Background(), createReq("# body"))
	if err != nil {
		t.Fatalf("confirmed readback should be a success: %v", err)
	}
	if got.EntryID != "lx-confirm-1" || got.TargetHash != expectedHash("# body") {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestReadPageMarkdownFallsBackOnce(t *testing.T) {
	fallbacks := 0
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		if tool == "block_fetch_page" {
			return toolReply{status: http.StatusServiceUnavailable, rpcErr: &rpcErrorWire{Code: -32603, Message: "busy"}}
		}
		if tool == "entry_describe_ai_parse_content" {
			fallbacks++
			return toolReply{result: toolTextResult(`{"content":"# 回读正文"}`)}
		}
		return toolReply{result: map[string]any{}}
	}}
	client := newTestClient(t, m)
	writer := &Writer{client: client, cfg: testConfig("")}

	md, hash, err := writer.ReadPageMarkdown(context.Background(), "lx-confirm-1")
	if err != nil {
		t.Fatalf("fallback read failed: %v", err)
	}
	if md != "# 回读正文\n" || hash != expectedHash(md) {
		t.Fatalf("fallback markdown/hash = %q / %q", md, hash)
	}
	if fallbacks != 1 {
		t.Fatalf("fallback called %d times, want 1", fallbacks)
	}
}

func TestUpdatePageReplaysOnlyAfterReadback(t *testing.T) {
	var mu sync.Mutex
	updates := 0
	remote := ""
	m := &testMCP{toolFn: func(tool string, args map[string]any, nth int) toolReply {
		switch tool {
		case "block_update_page":
			mu.Lock()
			updates++
			remote, _ = args["new_str"].(string)
			mu.Unlock()
			// The first call times out at the transport layer; the retry hook
			// must read back before another update is issued.
			if nth == 0 {
				return toolReply{status: http.StatusGatewayTimeout, rpcErr: &rpcErrorWire{Code: -32603, Message: "gateway timeout"}}
			}
			return toolReply{result: map[string]any{"structuredContent": map[string]any{"ok": true}}}
		case "block_fetch_page":
			mu.Lock()
			content := remote
			mu.Unlock()
			return toolReply{result: map[string]any{"structuredContent": map[string]any{"markdown": content}}}
		default:
			return toolReply{rpcErr: &rpcErrorWire{Code: -32601, Message: "Tool not found"}}
		}
	}}
	client := newTestClient(t, m)
	writer := &Writer{client: client, cfg: testConfig("")}

	got, err := writer.UpdatePage(context.Background(), &lexiangsync.UpdatePageReq{
		EntryID: "lx-update-1", Markdown: "# 覆盖\n",
	})
	if err != nil {
		t.Fatalf("UpdatePage: %v", err)
	}
	if got.TargetHash != expectedHash("# 覆盖\n") {
		t.Fatalf("hash = %q", got.TargetHash)
	}
	mu.Lock()
	defer mu.Unlock()
	if updates != 1 {
		t.Fatalf("readback should stop the replay, got %d update calls", updates)
	}
}

func TestCreateEntryRejectsOutOfWhitelistTargetBeforeAnyRemoteCall(t *testing.T) {
	client := newTestClient(t, &testMCP{})
	writer := &Writer{client: client, cfg: testConfig("")}
	req := createReq("# body")
	req.Target.ParentEntryID = lexiangsync.ArtifactParentID
	_, err := writer.CreateEntry(context.Background(), req)
	if !errors.Is(err, lexiangsync.ErrTargetOutOfWhitelist) {
		t.Fatalf("expected whitelist error, got %v", err)
	}
	if got := len(client.sessionID) + len(client.protocolVersion); got != 0 {
		t.Fatal("validate target must happen before session initialization")
	}
}

func TestNewWriterFromEnvDefaultsToFake(t *testing.T) {
	t.Setenv(EnvWriterMode, "")
	writer, err := NewWriterFromEnv()
	if err != nil {
		t.Fatalf("fake mode should not fail: %v", err)
	}
	if _, ok := writer.(*lexiangsync.FakeWriter); !ok {
		t.Fatalf("default writer = %T, want *lexiangsync.FakeWriter", writer)
	}
}

func TestNewWriterFromEnvRealModeFailsWithoutCredentials(t *testing.T) {
	t.Setenv(EnvWriterMode, "real")
	t.Setenv(EnvToken, "")
	t.Setenv(EnvCompanyFrom, "")
	if _, err := NewWriterFromEnv(); err == nil {
		t.Fatal("real mode without credentials must fail construction")
	}
}
