package lexiangsync

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/middleware"
)

type stubGuards struct{}

func (stubGuards) Admin() gin.HandlerFunc  { return func(c *gin.Context) { c.Next() } }
func (stubGuards) Viewer() gin.HandlerFunc { return func(c *gin.Context) { c.Next() } }

func newTestRouter(t *testing.T) (*gin.Engine, *ServiceImpl, *MemoryStore) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := NewMemoryStore()
	writer := NewFakeWriter()
	svc := NewService(store, NewFakeSourceReader(), NewNormalizer(),
		NewStaticGate(), writer, NewMemoryAuditSink())
	svc.Stop()
	r := gin.New()
	r.Use(middleware.RequestID())
	RegisterRoutes(r.Group("/api/v1"), NewHandler(svc), stubGuards{})
	return r, svc, store
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return body
}

func errorCode(t *testing.T, body map[string]any) float64 {
	t.Helper()
	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing error object: %v", body)
	}
	if _, ok := errObj["details"].(map[string]any); !ok {
		t.Fatalf("error envelope must carry details: %v", errObj)
	}
	code, ok := errObj["code"].(float64)
	if !ok {
		t.Fatalf("missing numeric code: %v", errObj)
	}
	return code
}

func TestRoutesRegistered(t *testing.T) {
	r, _, _ := newTestRouter(t)
	want := map[string]bool{
		"POST /api/v1/sync/trigger": false,
		"GET /api/v1/sync/status":   false,
	}
	for _, route := range r.Routes() {
		key := route.Method + " " + route.Path
		if _, ok := want[key]; ok {
			want[key] = true
		}
	}
	for key, found := range want {
		if !found {
			t.Errorf("route %s was not registered", key)
		}
	}
}

func TestTriggerValidationError(t *testing.T) {
	r, _, _ := newTestRouter(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sync/trigger",
		bytes.NewBufferString(`{"source_type":"bogus","source_id":"doc-public-001"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	if body["success"] != false || errorCode(t, body) != CodeInvalidParam {
		t.Fatalf("unexpected error body: %v", body)
	}
	data, _ := body["data"].(map[string]any)
	if data == nil || data["request_id"] == "" {
		t.Fatalf("request_id must be returned in data: %v", body)
	}
}

func TestTriggerAccepted(t *testing.T) {
	r, _, _ := newTestRouter(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sync/trigger",
		bytes.NewBufferString(`{"source_type":"kb_document","source_id":"doc-public-001","source_version":"3"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	data, ok := body["data"].(map[string]any)
	if !ok || body["success"] != true || data["accepted"] != true || data["job_id"] == "" {
		t.Fatalf("unexpected accepted body: %v", body)
	}
	if data["request_id"] == "" {
		t.Fatalf("request_id missing: %v", data)
	}
}

func TestStatusNotFound(t *testing.T) {
	r, _, _ := newTestRouter(t)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/sync/status?source_type=kb_document&source_id=missing-id", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	if errorCode(t, body) != CodeNotFound {
		t.Fatalf("unexpected code: %v", body)
	}
}

func TestStatusAfterSync(t *testing.T) {
	r, svc, store := newTestRouter(t)
	enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/sync/status?source_type=kb_document&source_id=doc-public-001", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	data, _ := body["data"].(map[string]any)
	if data == nil || data["state"] != string(StateSynced) || data["result"] != string(ResultSuccess) {
		t.Fatalf("unexpected status body: %v", body)
	}
	if data["request_id"] == "" {
		t.Fatalf("request_id missing in status data: %v", data)
	}
	// Keep the context import meaningful for the service-level status call.
	if _, err := svc.Status(context.Background(), StatusQuery{
		SourceType: SourceKBDocument, SourceID: "doc-public-001",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestJobListEndpointsUseSnakeCaseProjection(t *testing.T) {
	r, svc, store := newTestRouter(t)
	enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")
	now := time.Now().UTC()
	for _, job := range []*SyncJob{
		{JobID: "job-dead-test", SourceType: SourceKBDocument, SourceID: "doc-dead", State: StateDead, CreatedAt: now},
		{JobID: "job-blocked-test", SourceType: SourceKBDocument, SourceID: "doc-blocked", State: StateBlocked, CreatedAt: now},
	} {
		if err := store.InsertJob(context.Background(), job); err != nil {
			t.Fatal(err)
		}
	}

	for _, path := range []string{
		"/api/v1/sync/jobs", "/api/v1/sync/deadletter", "/api/v1/sync/blocked",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
			}
			body := decodeBody(t, w)
			data, ok := body["data"].(map[string]any)
			if !ok {
				t.Fatalf("missing data object: %v", body)
			}
			jobs, ok := data["jobs"].([]any)
			if !ok || len(jobs) == 0 {
				t.Fatalf("missing jobs array: %v", data)
			}
			job, ok := jobs[0].(map[string]any)
			if !ok {
				t.Fatalf("job is not object: %v", jobs[0])
			}
			for _, key := range []string{"job_id", "state", "source_type", "source_id", "created_at"} {
				if _, ok := job[key]; !ok {
					t.Fatalf("missing snake_case key %s in %v", key, job)
				}
			}
			if _, ok := job["JobID"]; ok {
				t.Fatalf("PascalCase field leaked into API response: %v", job)
			}
			if _, ok := data["runtime_mode"]; !ok {
				t.Fatalf("runtime_mode missing in %v", data)
			}
		})
	}
}
