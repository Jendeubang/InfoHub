package lexiangsync

import (
	"context"
	"testing"

	"gorm.io/gorm"
)

type toggleWALStore struct {
	*MemoryStore
	fail bool
}

func (s *toggleWALStore) BeginOverwrite(ctx context.Context, st *SyncState, before, after string) error {
	if s.fail {
		return ErrWALFailed
	}
	return s.MemoryStore.BeginOverwrite(ctx, st, before, after)
}

func (s *toggleWALStore) BeginOverwriteTx(ctx context.Context, st *SyncState, before, after string,
	writeAudit func(tx *gorm.DB) error) error {
	if s.fail {
		return ErrWALFailed
	}
	return s.MemoryStore.BeginOverwrite(ctx, st, before, after)
}

func TestWALT1FailureIs50002WithZeroLexiangCalls(t *testing.T) {
	ctx := context.Background()
	store := &toggleWALStore{MemoryStore: NewMemoryStore()}
	writer := NewFakeWriter()
	audit := NewMemoryAuditSink()
	svc := NewService(store, NewFakeSourceReader(), NewNormalizer(),
		NewStaticGate(), writer, audit)
	svc.Stop()

	if _, err := svc.Enqueue(ctx, TriggerRequest{
		SourceType: SourceKBDocument, SourceID: "doc-public-001", SourceVersion: "1",
	}); err != nil {
		t.Fatal(err)
	}
	first := store.SnapshotJobs()[0]
	if err := svc.ProcessOne(ctx, &first); err != nil {
		t.Fatal(err)
	}
	writer.Reset()

	store.fail = true
	if _, err := svc.Enqueue(ctx, TriggerRequest{
		SourceType: SourceKBDocument, SourceID: "doc-public-001", SourceVersion: "3",
	}); err != nil {
		t.Fatal(err)
	}
	jobs := store.SnapshotJobs()
	second := jobs[len(jobs)-1]
	if err := svc.ProcessOne(ctx, &second); err != nil {
		t.Fatal(err)
	}
	st, err := store.GetState(ctx, SourceKBDocument, "doc-public-001")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateFailed || st.ErrorCode != "50002" {
		t.Fatalf("T1 failure must be failed/50002: %+v", st)
	}
	calls := writer.Calls()
	if len(calls.Creates) != 0 || len(calls.Updates) != 0 || len(calls.Reads) != 0 {
		t.Fatalf("T1 failure must make zero Lexiang calls: %+v", calls)
	}
	found := false
	for _, rec := range audit.Records() {
		if rec.Action == AuditActionOverwriteAborted {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing aborted audit: %+v", audit.Records())
	}
}

func TestReplayPendingAuditsCompletesT3(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	writer := NewFakeWriter()
	audit := NewMemoryAuditSink()
	svc := NewService(store, NewFakeSourceReader(), NewNormalizer(),
		NewStaticGate(), writer, audit)
	svc.Stop()

	if _, err := svc.Enqueue(ctx, TriggerRequest{
		SourceType: SourceKBDocument, SourceID: "doc-public-001", SourceVersion: "1",
	}); err != nil {
		t.Fatal(err)
	}
	first := store.SnapshotJobs()[0]
	if err := svc.ProcessOne(ctx, &first); err != nil {
		t.Fatal(err)
	}
	st, err := store.GetState(ctx, SourceKBDocument, "doc-public-001")
	if err != nil {
		t.Fatal(err)
	}
	newMarkdown := "replayed body"
	newHash := markdownHash(newMarkdown)
	before := st.SourceHash
	if err := store.BeginOverwrite(ctx, st, before, newHash); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after T2: the remote page already has the new body.
	if _, err := writer.UpdatePage(ctx, &UpdatePageReq{
		EntryID: st.TargetEntryID, Markdown: newMarkdown,
		BeforeHash: before, AfterHash: newHash,
	}); err != nil {
		t.Fatal(err)
	}
	pending, err := store.PendingOverwrites(ctx, 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected one pending WAL row: %+v err=%v", pending, err)
	}
	done, err := svc.ReplayPending(ctx, 10)
	if err != nil || done != 1 {
		t.Fatalf("replay done=%d err=%v", done, err)
	}
	pending, err = store.PendingOverwrites(ctx, 10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending row must be cleared: %+v err=%v", pending, err)
	}
	found := false
	for _, rec := range audit.Records() {
		if rec.Action == AuditActionOverwriteCommitted && rec.Status == "committed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("replay must write a committed audit: %+v", audit.Records())
	}
}
