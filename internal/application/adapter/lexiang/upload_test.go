package lexiang

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Tencent/WeKnora/internal/extension/lexiangsync"
)

// putCapture records the one direct HTTP PUT to the pre-signed URL. It is NOT
// an MCP endpoint: no Authorization header must ever reach it.
type putCapture struct {
	mu          sync.Mutex
	status      int
	body        []byte
	contentType string
	auth        string
	count       int
}

func (p *putCapture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	p.body = body
	p.contentType = r.Header.Get("Content-Type")
	p.auth = r.Header.Get("Authorization")
	p.count++
	status := p.status
	if status == 0 {
		status = http.StatusOK
	}
	p.mu.Unlock()
	w.WriteHeader(status)
}

func (p *putCapture) snapshot() (int, []byte, string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count, append([]byte(nil), p.body...), p.contentType, p.auth
}

func discoveryReply() toolReply {
	return toolReply{result: map[string]any{"structuredContent": map[string]any{
		"tools": []any{
			map[string]any{"name": toolApplyUpload},
			map[string]any{"name": toolCommitUpload},
		},
	}}}
}

func notAllowedReply(tool string) toolReply {
	return toolReply{result: map[string]any{
		"isError": true,
		"content": []map[string]any{{"type": "text", "text": "tool is not allowed: " + tool}},
	}}
}

func uploadReq(data []byte) *lexiangsync.AttachmentUploadReq {
	return &lexiangsync.AttachmentUploadReq{
		Name: "test-persist.txt", Ext: ".txt", MIMEType: "text/plain",
		SizeBytes: int64(len(data)), Bytes: data, ParentEntryID: "page-1",
	}
}

func TestUploadThreeStepsThroughCallToolProxy(t *testing.T) {
	put := &putCapture{}
	putSrv := httptest.NewServer(put)
	t.Cleanup(putSrv.Close)

	var mu sync.Mutex
	steps := []string{}
	var applyArgs, commitArgs map[string]any
	m := &testMCP{toolFn: func(tool string, args map[string]any, _ int) toolReply {
		mu.Lock()
		steps = append(steps, tool)
		mu.Unlock()
		switch tool {
		case toolSearchTools:
			return discoveryReply()
		case toolApplyUpload:
			// Restricted token: direct business call is rejected.
			return notAllowedReply(toolApplyUpload)
		case toolCommitUpload:
			return notAllowedReply(toolCommitUpload)
		case toolProxy:
			inner, _ := args["tool_name"].(string)
			innerArgs, _ := args["arguments"].(map[string]any)
			switch inner {
			case toolApplyUpload:
				applyArgs = innerArgs
				return toolReply{result: map[string]any{"structuredContent": map[string]any{
					"session": map[string]any{
						"session_id": "sess-1", "upload_url": putSrv.URL + "/presigned",
					},
				}}}
			case toolCommitUpload:
				commitArgs = innerArgs
				return toolReply{result: map[string]any{"structuredContent": map[string]any{
					"entry": map[string]any{"id": "entry-file-1", "target_id": "file-1"},
				}}}
			}
		}
		return toolReply{result: map[string]any{}}
	}}
	client := newTestClient(t, m)
	u := &Uploader{client: client, cfg: testConfig("")}

	if err := u.EnsureTools(context.Background()); err != nil {
		t.Fatalf("EnsureTools: %v", err)
	}
	data := []byte("test-persist original bytes 原始字节")
	result, err := u.Upload(context.Background(), uploadReq(data))
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if result.TargetFileID != "file-1" || result.EntryID != "entry-file-1" {
		t.Fatalf("result = %+v", result)
	}
	if result.FileHash != lexiangsync.FileHash(data) {
		t.Fatalf("file hash mismatch: %q", result.FileHash)
	}

	count, body, contentType, auth := put.snapshot()
	if count != 1 || string(body) != string(data) {
		t.Fatalf("PUT count=%d body=%q", count, body)
	}
	if contentType != "text/plain" {
		t.Fatalf("PUT content type = %q", contentType)
	}
	if auth != "" {
		t.Fatalf("pre-signed PUT must not carry Authorization: %q", auth)
	}

	if applyArgs["upload_type"] != uploadTypePreSign || applyArgs["file_id"] != nil ||
		applyArgs["parent_entry_id"] != "page-1" {
		t.Fatalf("create apply args = %+v", applyArgs)
	}
	if commitArgs["session_id"] != "sess-1" {
		t.Fatalf("commit args = %+v", commitArgs)
	}

	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(steps, ",")
	if !strings.Contains(joined, toolSearchTools) ||
		!strings.Contains(joined, toolApplyUpload+","+toolProxy) ||
		!strings.Contains(joined, toolCommitUpload+","+toolProxy) {
		t.Fatalf("unexpected tool order: %v", steps)
	}
}

func TestUploadUpdateModeSendsFileIDAndFileEntryID(t *testing.T) {
	put := &putCapture{}
	putSrv := httptest.NewServer(put)
	t.Cleanup(putSrv.Close)

	var applyArgs map[string]any
	m := &testMCP{toolFn: func(tool string, args map[string]any, _ int) toolReply {
		switch tool {
		case toolSearchTools:
			return discoveryReply()
		case toolApplyUpload, toolCommitUpload:
			return notAllowedReply(tool)
		case toolProxy:
			inner, _ := args["tool_name"].(string)
			innerArgs, _ := args["arguments"].(map[string]any)
			if inner == toolApplyUpload {
				applyArgs = innerArgs
				return toolReply{result: map[string]any{"structuredContent": map[string]any{
					"session_id": "sess-update", "upload_url": putSrv.URL + "/u",
				}}}
			}
			return toolReply{result: toolTextResult(`{"entry":{"id":"entry-upd","target_id":"file-existing"}}`)}
		}
		return toolReply{result: map[string]any{}}
	}}
	u := &Uploader{client: newTestClient(t, m), cfg: testConfig("")}
	data := []byte("updated bytes")
	req := uploadReq(data)
	req.TargetFileID = "file-existing"
	req.UpdateEntryID = "file-entry-9" // the file entry's own id, not the page
	req.ParentEntryID = "page-SHOULD-NOT-BE-USED"

	result, err := u.Upload(context.Background(), req)
	if err != nil {
		t.Fatalf("Upload update: %v", err)
	}
	if result.TargetFileID != "file-existing" {
		t.Fatalf("update result file id = %q", result.TargetFileID)
	}
	if applyArgs["file_id"] != "file-existing" || applyArgs["parent_entry_id"] != "file-entry-9" {
		t.Fatalf("update apply args = %+v", applyArgs)
	}
}

func TestEnsureTools50301WhenToolsMissing(t *testing.T) {
	const upstreamLeak = "internal detail file_apply_upload SECRET"
	m := &testMCP{toolFn: func(tool string, _ map[string]any, _ int) toolReply {
		if tool == toolSearchTools {
			return toolReply{result: map[string]any{"structuredContent": map[string]any{
				"tools":  []any{map[string]any{"name": "unrelated_tool"}},
				"secret": upstreamLeak,
			}}}
		}
		return toolReply{result: map[string]any{}}
	}}
	u := &Uploader{client: newTestClient(t, m), cfg: testConfig("")}
	err := u.EnsureTools(context.Background())
	if err == nil {
		t.Fatal("expected 50301 when upload tools are absent")
	}
	if !errors.Is(err, lexiangsync.ErrUpstreamUnavailable) {
		t.Fatalf("expected ErrUpstreamUnavailable, got %v", err)
	}
	for _, rendered := range []string{err.Error(), fmt.Sprintf("%+v", err)} {
		if strings.Contains(rendered, upstreamLeak) || strings.Contains(rendered, "SECRET") {
			t.Fatalf("upstream detail leaked: %q", rendered)
		}
	}
}

func TestUploadDoesNotLeakSessionURLOrTokenOnFailure(t *testing.T) {
	const secretSession = "sess-SUPER-SECRET"
	const secretURL = "https://presigned.example.com/put?X-Amz-Signature=SECRET"
	put := &putCapture{status: http.StatusInternalServerError}
	putSrv := httptest.NewServer(put)
	t.Cleanup(putSrv.Close)

	// The PUT target is the httptest server, so the secret URL never actually
	// goes on the wire; it only exists in the apply result to test redaction.
	m := &testMCP{toolFn: func(tool string, args map[string]any, _ int) toolReply {
		switch tool {
		case toolSearchTools:
			return discoveryReply()
		case toolApplyUpload, toolCommitUpload:
			return notAllowedReply(tool)
		case toolProxy:
			inner, _ := args["tool_name"].(string)
			if inner == toolApplyUpload {
				return toolReply{result: map[string]any{"structuredContent": map[string]any{
					"session": map[string]any{"session_id": secretSession, "upload_url": putSrv.URL + "/u"},
				}}}
			}
			return toolReply{result: map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text",
					"text": "signed url " + secretURL + " expired session " + secretSession}},
			}}
		}
		return toolReply{result: map[string]any{}}
	}}
	u := &Uploader{client: newTestClient(t, m), cfg: testConfig("")}
	_, err := u.Upload(context.Background(), uploadReq([]byte("bytes")))
	if err == nil {
		t.Fatal("expected upload failure on PUT 500")
	}
	for _, rendered := range []string{err.Error(), fmt.Sprintf("%+v", err)} {
		if strings.Contains(rendered, secretURL) || strings.Contains(rendered, secretSession) ||
			strings.Contains(rendered, testToken) {
			t.Fatalf("sensitive value leaked: %q", rendered)
		}
	}
}

func TestPutRejectsNonHTTPTarget(t *testing.T) {
	u := &Uploader{client: newTestClient(t, &testMCP{}), cfg: testConfig("")}
	err := u.put(context.Background(), "file:///etc/passwd", []byte("x"), "text/plain")
	if err == nil || !errors.Is(err, lexiangsync.ErrUpstreamUnavailable) {
		t.Fatalf("expected 50301 for non-http target, got %v", err)
	}
	if strings.Contains(err.Error(), "file:///etc/passwd") {
		t.Fatalf("target leaked: %q", err.Error())
	}
}

func TestNewUploaderFromEnvFakeIsSocketFree(t *testing.T) {
	t.Setenv(EnvWriterMode, ModeFake)
	uploader, err := NewUploaderFromEnv()
	if err != nil {
		t.Fatalf("fake uploader: %v", err)
	}
	if _, ok := uploader.(*lexiangsync.FakeAttachmentUploader); !ok {
		t.Fatalf("fake uploader = %T", uploader)
	}
}
