package lexiangsync

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const leakedCompanyValue = "TEST_COMPANY_FROM_VALUE_9f3a"

func leakyError() error {
	return errors.New(`Post "https://mcp.lexiang-app.com/mcp?company_from=` + leakedCompanyValue +
		`": dial tcp 10.1.2.3:443: connect: connection refused`)
}

func assertNoCompanyLeak(t *testing.T, text string) {
	t.Helper()
	for _, needle := range []string{
		"company_from", leakedCompanyValue, "https://", "http://", "mcp.lexiang-app.com",
	} {
		if strings.Contains(text, needle) {
			t.Fatalf("persisted error leaked %q: %q", needle, text)
		}
	}
}

func TestSanitizeErrorRedactsURLAndCompanyFrom(t *testing.T) {
	assertNoCompanyLeak(t, sanitizeError(leakyError()))
}

// leakingWriter reproduces the DEF-01 shape: a raw transport-style error
// reaches the service with the full endpoint URL inside its message.
type leakingWriter struct{ *FakeWriter }

func (w *leakingWriter) CreateEntry(context.Context, *CreateEntryReq) (*WriteResult, error) {
	return nil, leakyError()
}

func TestStatusLastErrorNeverExposesCompanyFromOnWriteFailure(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store, NewFakeSourceReader(), NewNormalizer(), NewStaticGate(),
		&leakingWriter{FakeWriter: NewFakeWriter()}, NewMemoryAuditSink())
	svc.Stop()

	job, st := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")
	if st.State != StateFailed || job.ErrorCode != "WRITE" {
		t.Fatalf("write failure should be failed/WRITE: job=%+v state=%+v", job, st)
	}
	assertNoCompanyLeak(t, job.LastError)
	assertNoCompanyLeak(t, st.LastError)

	status, err := svc.Status(context.Background(), StatusQuery{
		SourceType: SourceKBDocument, SourceID: "doc-public-001",
	})
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	assertNoCompanyLeak(t, status.LastError)
}
