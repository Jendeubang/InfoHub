package batchimport

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// fakeKnowledgeService 只实现 CreateKnowledgeFromFile；其余方法由内嵌接口
// 自动满足（未调用到即不会触发 nil 接口 panic）。
type fakeKnowledgeService struct {
	interfaces.KnowledgeService
	calls []string
	fail  map[string]bool
}

func (f *fakeKnowledgeService) CreateKnowledgeFromFile(
	_ context.Context, _ string, file *multipart.FileHeader,
	_ map[string]string, _ *bool, customFileName string,
	_ []string, _ string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	f.calls = append(f.calls, customFileName)
	if f.fail != nil && f.fail[customFileName] {
		return nil, fmt.Errorf("simulated failure for %s", customFileName)
	}
	return &types.Knowledge{ID: "knowledge-" + file.Filename}, nil
}

func makeZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write zip entry %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func TestNewInMemoryFileHeader(t *testing.T) {
	// 生产路径传入的是 path.Base(item.Name)；multipart.Reader 本身会剥离目录前缀。
	for _, name := range []string{"a.txt", "spec design.md", "中文.md"} {
		t.Run(name, func(t *testing.T) {
			payload := []byte("file payload")
			h := newInMemoryFileHeader(name, payload)
			if h.Filename != name || h.Size != int64(len(payload)) {
				t.Fatalf("header = %q size=%d, want %q size=%d", h.Filename, h.Size, name, len(payload))
			}
			f, err := h.Open()
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer f.Close()
			got, err := io.ReadAll(f)
			if err != nil {
				t.Fatalf("ReadAll: %v", err)
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("content = %q, want %q", got, payload)
			}
		})
	}
}

func TestSafeEntryName(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "plain", input: "a.txt", want: "a.txt"},
		{name: "nested", input: "docs/spec/design.md", want: "docs/spec/design.md"},
		{name: "backslash normalized", input: `docs\spec\a.md`, want: "docs/spec/a.md"},
		{name: "dot segment", input: "docs/./a.md", want: "docs/./a.md"},
		{name: "parent traversal", input: "../evil.txt", wantErr: true},
		{name: "nested traversal", input: "docs/../../evil.txt", wantErr: true},
		{name: "backslash traversal", input: `..\evil.txt`, wantErr: true},
		{name: "absolute unix", input: "/etc/passwd", wantErr: true},
		{name: "absolute windows drive", input: "C:/secret.txt", wantErr: true},
		{name: "empty", input: "", wantErr: true},
		{name: "only directory", input: "docs/", wantErr: true},
		{name: "null byte", input: "a\x00.txt", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := safeEntryName(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("safeEntryName(%q) = %q, want error", tt.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("safeEntryName(%q) unexpected error: %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("safeEntryName(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestParseZipRejectsPathTraversal(t *testing.T) {
	s := &Service{maxFiles: 10, maxTotalBytes: 1 << 20}
	data := makeZip(t, map[string]string{"ok.txt": "hello", "../evil.txt": "bad"})
	_, err := s.parseZip(bytes.NewReader(data), int64(len(data)))
	if err == nil || !strings.Contains(err.Error(), "traversal") {
		t.Fatalf("expected traversal error, got %v", err)
	}
}

func TestParseZipExtensionWhitelist(t *testing.T) {
	s := &Service{maxFiles: 10, maxTotalBytes: 1 << 20}
	data := makeZip(t, map[string]string{
		"a.txt":     "a",
		"docs/b.md": "b",
		"skip.exe":  "x",
		"noext":     "n",
	})
	files, err := s.parseZip(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("parseZip: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2: %+v", len(files), files)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f.Name] = true
	}
	if !got["a.txt"] || !got["docs/b.md"] {
		t.Fatalf("unexpected files: %v", got)
	}
}

func TestParseZipFileCountLimit(t *testing.T) {
	s := &Service{maxFiles: 2, maxTotalBytes: 1 << 20}
	data := makeZip(t, map[string]string{"a.txt": "a", "b.md": "b", "c.csv": "c"})
	_, err := s.parseZip(bytes.NewReader(data), int64(len(data)))
	if err == nil || !strings.Contains(err.Error(), "too many files") {
		t.Fatalf("expected file count error, got %v", err)
	}
}

func TestStoreStateFlow(t *testing.T) {
	store := NewStore()
	id := store.Create(42, "kb-1", []Entry{
		{Name: "a.txt", Data: []byte("a")},
		{Name: "b.txt", Data: []byte("b")},
	})

	snap, ok := store.Snapshot(id, 42)
	if !ok || snap.Status != TaskPending || snap.Total != 2 {
		t.Fatalf("unexpected initial snapshot: %+v ok=%v", snap, ok)
	}
	if _, ok := store.Snapshot(id, 99); ok {
		t.Fatal("cross-tenant snapshot must fail")
	}
	for _, e := range snap.Entries {
		if e.Data != nil {
			t.Fatal("snapshot must not expose file data")
		}
	}

	if !store.Start(id) {
		t.Fatal("Start failed")
	}
	if store.Start(id) {
		t.Fatal("Start must be idempotent-invalid while running")
	}
	store.SetResult(id, 0, nil)
	store.SetResult(id, 1, errors.New("boom"))
	if !store.Finish(id) {
		t.Fatal("Finish failed")
	}
	snap, _ = store.Snapshot(id, 42)
	if snap.Status != TaskCompleted || snap.Success != 1 || snap.Failed != 1 {
		t.Fatalf("unexpected final snapshot: %+v", snap)
	}
	if snap.Entries[1].Error != "boom" || snap.Entries[1].Name != "b.txt" {
		t.Fatalf("failure detail not preserved: %+v", snap.Entries[1])
	}
	if store.Finish(id) {
		t.Fatal("Finish must not re-finish a completed task")
	}

	items, err := store.PrepareRetry(id)
	if err != nil || len(items) != 1 || items[0].Index != 1 || string(items[0].Data) != "b" {
		t.Fatalf("unexpected retry items: %+v err=%v", items, err)
	}
	snap, _ = store.Snapshot(id, 42)
	if snap.Status != TaskPending || snap.Failed != 0 || snap.Success != 1 {
		t.Fatalf("unexpected post-retry-reset snapshot: %+v", snap)
	}
	store.SetResult(id, 1, nil)
	store.Finish(id)
	snap, _ = store.Snapshot(id, 42)
	if snap.Success != 2 || snap.Failed != 0 {
		t.Fatalf("unexpected post-retry snapshot: %+v", snap)
	}
	if empty, err := store.PrepareRetry(id); !errors.Is(err, ErrNoFailed) || len(empty) != 0 {
		t.Fatalf("retry on clean task should return ErrNoFailed: %+v err=%v", empty, err)
	}
}

func TestStorePrepareRetryErrors(t *testing.T) {
	store := NewStore()
	id := store.Create(1, "kb-1", []Entry{{Name: "a.txt", Data: []byte("a")}})

	if _, err := store.PrepareRetry("missing"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("PrepareRetry(missing) err = %v, want ErrTaskNotFound", err)
	}
	// pending 且没有失败条目时也不能重试。
	if _, err := store.PrepareRetry(id); !errors.Is(err, ErrNoFailed) {
		t.Fatalf("PrepareRetry(pending) err = %v, want ErrNoFailed", err)
	}
	if !store.Start(id) {
		t.Fatal("Start failed")
	}
	if _, err := store.PrepareRetry(id); !errors.Is(err, ErrTaskRunning) {
		t.Fatalf("PrepareRetry(running) err = %v, want ErrTaskRunning", err)
	}
}

func TestServiceCreateAndRetry(t *testing.T) {
	fake := &fakeKnowledgeService{fail: map[string]bool{"bad.txt": true}}
	store := NewStore()
	s := NewService(fake, store)
	s.maxFiles = 10
	s.maxTotalBytes = 1 << 20

	data := makeZip(t, map[string]string{"good.txt": "good", "bad.txt": "bad"})
	taskID, err := s.CreateTask(context.Background(), 7, "kb-1", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	waitTask(t, store, taskID)

	snap, _ := store.Snapshot(taskID, 7)
	if snap.Status != TaskCompleted || snap.Success != 1 || snap.Failed != 1 {
		t.Fatalf("unexpected task result: %+v", snap)
	}
	if snap.Entries[0].Name != "bad.txt" && snap.Entries[1].Name != "bad.txt" {
		t.Fatalf("original filename not preserved: %+v", snap.Entries)
	}

	// 第一次失败后允许重试。
	delete(fake.fail, "bad.txt")
	if err := s.Retry(context.Background(), taskID); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	waitTask(t, store, taskID)
	snap, _ = store.Snapshot(taskID, 7)
	if snap.Success != 2 || snap.Failed != 0 {
		t.Fatalf("unexpected retry result: %+v", snap)
	}
	for _, e := range snap.Entries {
		if e.Error != "" {
			t.Fatalf("error not cleared after retry: %+v", e)
		}
	}
	if err := s.Retry(context.Background(), taskID); !errors.Is(err, ErrNoFailed) {
		t.Fatalf("retry clean task error = %v, want ErrNoFailed", err)
	}
}

func waitTask(t *testing.T, store *Store, id string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := store.Snapshot(id, 7)
		if ok && snap.Status == TaskCompleted {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("task %s did not complete in time", id)
}

func handlerTestContext(method, path string, tenantID uint64, body *bytes.Buffer) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader(body.Bytes())
	}
	req := httptest.NewRequest(method, path, reader)
	if tenantID != 0 {
		ctx := context.WithValue(context.Background(), types.TenantIDContextKey, tenantID)
		req = req.WithContext(ctx)
	}
	c.Request = req
	return c, w
}

func TestHandlerCreateGetAndRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := NewStore()
	s := NewService(&fakeKnowledgeService{}, store)
	s.maxFiles = 10
	s.maxTotalBytes = 1 << 20
	h := NewHandler(s, store)

	// 缺少租户身份时所有端点均拒绝。
	c, w := handlerTestContext(http.MethodGet, "/ext/batch-import/x", 0, nil)
	h.Get(c)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("Get without tenant = %d, want 401", w.Code)
	}

	// 构造 multipart 请求体。
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("kb_id", "kb-1"); err != nil {
		t.Fatalf("WriteField: %v", err)
	}
	part, err := mw.CreateFormFile("file", "batch.zip")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write(makeZip(t, map[string]string{"a.txt": "hello"})); err != nil {
		t.Fatalf("write zip: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	c, w = handlerTestContext(http.MethodPost, "/ext/batch-import", 7, &body)
	c.Request.Header.Set("Content-Type", mw.FormDataContentType())
	h.Create(c)
	if w.Code != http.StatusAccepted {
		t.Fatalf("Create = %d, want 202: %s", w.Code, w.Body.String())
	}
	var created struct {
		Success bool `json:"success"`
		Data    struct {
			TaskID string `json:"task_id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal Create response: %v", err)
	}
	taskID := created.Data.TaskID
	if !created.Success || taskID == "" || created.Data.Status != string(TaskRunning) {
		t.Fatalf("unexpected Create response: %+v", created)
	}
	waitTask(t, store, taskID)

	// 查询进度，并验证租户隔离。
	c, w = handlerTestContext(http.MethodGet, "/ext/batch-import/"+taskID, 7, nil)
	c.Params = gin.Params{{Key: "task_id", Value: taskID}}
	h.Get(c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), taskID) {
		t.Fatalf("Get = %d body=%s", w.Code, w.Body.String())
	}
	c, w = handlerTestContext(http.MethodGet, "/ext/batch-import/"+taskID, 99, nil)
	c.Params = gin.Params{{Key: "task_id", Value: taskID}}
	h.Get(c)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant Get = %d, want 404", w.Code)
	}

	// 没有失败条目时 retry 返回 400。
	c, w = handlerTestContext(http.MethodPost, "/ext/batch-import/"+taskID+"/retry", 7, nil)
	c.Params = gin.Params{{Key: "task_id", Value: taskID}}
	h.Retry(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("Retry clean task = %d, want 400: %s", w.Code, w.Body.String())
	}

	// 仍在运行的任务 retry 必须返回 409，而不是 404。
	runningID := store.Create(7, "kb-1", []Entry{{Name: "b.txt", Data: []byte("b")}})
	if !store.Start(runningID) {
		t.Fatal("Start failed")
	}
	c, w = handlerTestContext(http.MethodPost, "/ext/batch-import/"+runningID+"/retry", 7, nil)
	c.Params = gin.Params{{Key: "task_id", Value: runningID}}
	h.Retry(c)
	if w.Code != http.StatusConflict {
		t.Fatalf("Retry running task = %d, want 409: %s", w.Code, w.Body.String())
	}

	// 不存在的任务 retry 返回 404。
	c, w = handlerTestContext(http.MethodPost, "/ext/batch-import/missing/retry", 7, nil)
	c.Params = gin.Params{{Key: "task_id", Value: "missing"}}
	h.Retry(c)
	if w.Code != http.StatusNotFound {
		t.Fatalf("Retry missing task = %d, want 404", w.Code)
	}
}

type panicKnowledgeService struct {
	interfaces.KnowledgeService
}

func (p *panicKnowledgeService) CreateKnowledgeFromFile(
	_ context.Context, _ string, _ *multipart.FileHeader,
	_ map[string]string, _ *bool, _ string,
	_ []string, _ string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	panic("simulated downstream panic")
}

func TestWorkerPanicStillFinishesTaskAndReleasesMemory(t *testing.T) {
	// 1. 验证 panic 后任务不会永远卡死在 running。
	store := NewStore()
	s := NewService(&panicKnowledgeService{}, store)
	s.maxFiles = 5
	s.maxTotalBytes = 1 << 20
	zipBytes := makeZip(t, map[string]string{"boom.txt": "payload"})
	taskID, err := s.CreateTask(context.Background(), 7, "kb-1", bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	waitTask(t, store, taskID)

	// 2. 验证导入成功后条目的 Data 字节切片被立即释放，防止 OOM。
	store2 := NewStore()
	id := store2.Create(7, "kb-1", []Entry{{Name: "ok.txt", Data: []byte("large-payload")}})
	store2.Start(id)
	store2.SetResult(id, 0, nil)
	store2.mu.RLock()
	remaining := store2.tasks[id].Entries[0].Data
	store2.mu.RUnlock()
	if remaining != nil {
		t.Fatalf("expected entry Data to be released on success, got %d bytes", len(remaining))
	}
}
