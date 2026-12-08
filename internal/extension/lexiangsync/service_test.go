package lexiangsync

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func newTestSync(t *testing.T) (*ServiceImpl, *MemoryStore, *FakeWriter, *MemoryAuditSink) {
	t.Helper()
	store := NewMemoryStore()
	writer := NewFakeWriter()
	audit := NewMemoryAuditSink()
	svc := NewService(store, NewFakeSourceReader(), NewNormalizer(),
		NewStaticGate(), writer, audit)
	// Tests drive ProcessOne synchronously; stop the background worker so it
	// cannot race with the assertions.
	svc.Stop()
	return svc, store, writer, audit
}

func enqueueAndRun(t *testing.T, svc *ServiceImpl, store *MemoryStore,
	sType SourceType, id, version string) (*SyncJob, *SyncState) {
	t.Helper()
	ctx := context.Background()
	res, err := svc.Enqueue(ctx, TriggerRequest{SourceType: sType, SourceID: id, SourceVersion: version})
	if err != nil {
		t.Fatalf("enqueue %s/%s v%s: %v", sType, id, version, err)
	}
	var job *SyncJob
	for _, candidate := range store.SnapshotJobs() {
		if candidate.JobID == res.JobID {
			cp := candidate
			job = &cp
			break
		}
	}
	if job == nil {
		t.Fatalf("job %s not persisted", res.JobID)
	}
	if err := svc.ProcessOne(ctx, job); err != nil {
		t.Fatalf("process %s/%s v%s: %v", sType, id, version, err)
	}
	st, err := store.GetState(ctx, sType, id)
	if err != nil {
		t.Fatalf("read state %s/%s: %v", sType, id, err)
	}
	return job, st
}

func TestServiceCreateSuccess(t *testing.T) {
	svc, store, writer, audit := newTestSync(t)
	job, st := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")

	if st.State != StateSynced || st.Result != ResultSuccess {
		t.Fatalf("expected synced/success, got %s/%s", st.State, st.Result)
	}
	if st.SourceVersion != "3" || st.SourceHash == "" || st.TargetHash == "" {
		t.Fatalf("state not backfilled: %+v", st)
	}
	wantEntry := DeterministicEntryID(SourceKBDocument, "doc-public-001")
	if st.TargetEntryID != wantEntry || job.TargetEntryID != wantEntry {
		t.Fatalf("deterministic entry id mismatch: state=%s job=%s want=%s", st.TargetEntryID, job.TargetEntryID, wantEntry)
	}
	calls := writer.Calls()
	if len(calls.Creates) != 1 || len(calls.Updates) != 0 {
		t.Fatalf("expected exactly one create, got %d creates / %d updates", len(calls.Creates), len(calls.Updates))
	}
	if calls.Creates[0].Target.ParentEntryID != KBDocumentParentID || calls.Creates[0].Target.SpaceID != FixedSpaceID {
		t.Fatalf("wrong fixed target: %+v", calls.Creates[0].Target)
	}
	if audit.Count() != 1 || audit.Records()[0].Decision != DecisionAllow || audit.Records()[0].Result != ResultSuccess {
		t.Fatalf("missing allow/success audit: %+v", audit.Records())
	}
	status, err := svc.Status(context.Background(), StatusQuery{SourceType: SourceKBDocument, SourceID: "doc-public-001"})
	if err != nil || status.State != StateSynced || status.TargetEntryID != wantEntry {
		t.Fatalf("status query mismatch: %+v err=%v", status, err)
	}
}

func TestServiceDuplicateSameVersionSkipped(t *testing.T) {
	svc, store, writer, _ := newTestSync(t)
	_, first := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")
	_, second := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")

	if first.State != StateSynced || second.State != StateSkipped {
		t.Fatalf("expected synced then skipped, got %s then %s", first.State, second.State)
	}
	if calls := writer.Calls(); len(calls.Creates) != 1 || len(calls.Updates) != 0 {
		t.Fatalf("duplicate must not write: %+v", calls)
	}
	if second.SourceHash != first.SourceHash || second.TargetEntryID != first.TargetEntryID {
		t.Fatal("skipped duplicate must keep the original hashes and mapping")
	}
}

func TestServiceLowVersionSkipped(t *testing.T) {
	svc, store, writer, _ := newTestSync(t)
	_, first := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")
	_, stale := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "1")

	if first.State != StateSynced || stale.State != StateSkipped {
		t.Fatalf("expected synced then skipped, got %s then %s", first.State, stale.State)
	}
	if stale.SourceVersion != "3" || stale.SourceHash != first.SourceHash {
		t.Fatal("stale version must not overwrite the current version/hash")
	}
	if calls := writer.Calls(); len(calls.Creates) != 1 {
		t.Fatalf("stale version caused extra writes: %+v", calls)
	}
}

func TestServiceSameHashNewVersionSkipped(t *testing.T) {
	svc, store, writer, _ := newTestSync(t)
	_, first := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "1")
	_, second := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "2")

	if second.State != StateSkipped || second.SourceHash != first.SourceHash {
		t.Fatalf("same body across versions should skip: %+v", second)
	}
	calls := writer.Calls()
	if len(calls.Creates) != 1 || len(calls.Reads) != 0 {
		t.Fatalf("same-hash path must not read back or write: %+v", calls)
	}
}

func TestServiceChangedHashOverwritesWithWAL(t *testing.T) {
	svc, store, writer, audit := newTestSync(t)
	_, first := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "1")
	job, second := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")

	if second.State != StateSynced || second.SourceHash == first.SourceHash {
		t.Fatalf("WAL overwrite must commit the new hash: %+v", second)
	}
	if job.Action != "update" || job.ErrorCode != "" {
		t.Fatalf("WAL overwrite job must be update/success: %+v", job)
	}
	calls := writer.Calls()
	if len(calls.Creates) != 1 || len(calls.Updates) != 1 || len(calls.Reads) != 1 {
		t.Fatalf("WAL overwrite must read back and update once: %+v", calls)
	}
	foundCommitted := false
	for _, rec := range audit.Records() {
		if rec.Action == AuditActionOverwriteCommitted && rec.Status == "committed" {
			foundCommitted = true
		}
	}
	if !foundCommitted {
		t.Fatalf("missing WAL committed audit: %+v", audit.Records())
	}
}

func TestServiceControlledSourceFailClosed(t *testing.T) {
	for _, id := range []string{"controlled-doc-001", "controlled-dynamic-001"} {
		t.Run(id, func(t *testing.T) {
			svc, store, writer, audit := newTestSync(t)
			job, st := enqueueAndRun(t, svc, store, SourceKBDocument, id, "")

			if st.State != StateDenied || st.Result != ResultDenied || job.Result != ResultDenied {
				t.Fatalf("controlled source must be denied, got state=%s result=%s", st.State, st.Result)
			}
			calls := writer.Calls()
			if len(calls.Creates) != 0 || len(calls.Updates) != 0 || len(calls.Reads) != 0 {
				t.Fatalf("controlled source must have zero writer calls: %+v", calls)
			}
			records := audit.Records()
			if len(records) != 1 || records[0].Decision != DecisionDeny ||
				records[0].Result != ResultDenied || records[0].AlertID == "" ||
				!hasDenyEvidence(st, &records[0]) {
				t.Fatalf("deny audit + alert evidence missing: %+v", records)
			}
		})
	}
}

func TestServiceReadbackControlledBlocksOverwrite(t *testing.T) {
	svc, store, writer, audit := newTestSync(t)
	_, first := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "1")
	// Simulate a human edit on the Lexiang side that is later judged controlled.
	if _, err := writer.UpdatePage(context.Background(), &UpdatePageReq{
		EntryID: first.TargetEntryID, Markdown: "[CONTROLLED] human edit before overwrite",
		BeforeHash: first.TargetHash, AfterHash: "test",
	}); err != nil {
		t.Fatal(err)
	}
	_, second := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")

	if second.State != StateDenied || second.Result != ResultDenied {
		t.Fatalf("readback deny must deny: %+v", second)
	}
	calls := writer.Calls()
	if len(calls.Creates) != 1 || len(calls.Updates) != 1 {
		// The only update is the simulated human edit; the sync must never
		// add an overwrite after the readback deny.
		t.Fatalf("readback deny must not add an overwrite: %+v", calls)
	}
	var last *AuditRecord
	for i := range audit.Records() {
		if audit.Records()[i].Action == AuditActionSyncDenied {
			cp := audit.Records()[i]
			last = &cp
		}
	}
	if last == nil || !hasDenyEvidence(second, last) {
		t.Fatalf("readback deny evidence missing: %+v last=%+v", second, last)
	}
}

func TestServiceCrossTypeSameSourceIDDoesNotCrossTalk(t *testing.T) {
	svc, store, writer, _ := newTestSync(t)
	_, doc := enqueueAndRun(t, svc, store, SourceKBDocument, "shared-id-001", "1")
	_, art := enqueueAndRun(t, svc, store, SourceArtifact, "shared-id-001", "1")

	if doc.State != StateSynced || art.State != StateSynced {
		t.Fatalf("both types should sync: doc=%s artifact=%s", doc.State, art.State)
	}
	if doc.TargetEntryID == art.TargetEntryID {
		t.Fatal("same source_id under different source_types must not share a target entry")
	}
	if doc.SourceHash == art.SourceHash {
		t.Fatal("different semantic content across types must produce different hashes")
	}
	calls := writer.Calls()
	if len(calls.Creates) != 2 || calls.Creates[0].Target.ParentEntryID == calls.Creates[1].Target.ParentEntryID {
		t.Fatalf("each source type must use its own fixed parent: %+v", calls.Creates)
	}
	states := store.SnapshotStates()
	if len(states) != 2 {
		t.Fatalf("expected two mapping rows, got %d", len(states))
	}
}

func TestServiceOmittedVersionUsesLatest(t *testing.T) {
	svc, store, _, _ := newTestSync(t)
	_, st := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "")

	if st.State != StateSynced || st.SourceVersion != "3" {
		t.Fatalf("omitted version should resolve to fixture latest (3): %+v", st)
	}
}

func TestServiceRejectsOutOfWhitelistAndMissingSource(t *testing.T) {
	if err := ValidateTarget(SyncTarget{
		MappingID: KBDocumentMappingID, SpaceID: FixedSpaceID, ParentEntryID: ArtifactParentID,
	}); !errors.Is(err, ErrTargetOutOfWhitelist) {
		t.Fatalf("mismatched parent must be out of whitelist, got %v", err)
	}
	if err := ValidateTarget(SyncTarget{
		MappingID: "kb_document_default", SpaceID: FixedSpaceID, ParentEntryID: KBDocumentParentID,
	}); !errors.Is(err, ErrTargetOutOfWhitelist) {
		t.Fatal("the retired _default mapping id must no longer be accepted")
	}
	if err := ValidateTarget(SyncTarget{
		MappingID: KBDocumentMappingID, SpaceID: FixedSpaceID, ParentEntryID: KBDocumentParentID,
	}); err != nil {
		t.Fatalf("canonical _fixed mapping must be accepted: %v", err)
	}
	gate := NewStaticGate()
	decision, _, err := gate.Check(context.Background(), &SyncPayload{
		SourceType: SourceKBDocument, SourceID: "doc-public-001",
		Title: "x", Markdown: "x",
		Meta:   map[string]any{ControlLabelKey: ComplianceLabelPublic},
		Target: SyncTarget{MappingID: KBDocumentMappingID, SpaceID: FixedSpaceID, ParentEntryID: ArtifactParentID},
	})
	if err != nil || decision != DecisionDeny {
		t.Fatalf("tampered target must be denied by gate, got %s err=%v", decision, err)
	}

	svc, store, writer, _ := newTestSync(t)
	_, st := enqueueAndRun(t, svc, store, SourceKBDocument, "does-not-exist", "1")
	if st.State != StateFailed || !strings.Contains(st.LastError, "source not found") {
		t.Fatalf("unknown source must fail cleanly: %+v", st)
	}
	if calls := writer.Calls(); len(calls.Creates) != 0 {
		t.Fatalf("unknown source must not write: %+v", calls)
	}
}

// TestWorkerPollsPendingToTerminal exercises the real ticker-driven worker:
// enqueue only writes rows, and the worker must CAS and reach a terminal state.
// It waits with short polling rather than a fixed sleep.
func TestWorkerPollsPendingToTerminal(t *testing.T) {
	store := NewMemoryStore()
	writer := NewFakeWriter()
	ctx, cancel := context.WithCancel(context.Background())
	svc := &ServiceImpl{
		store: store, source: NewFakeSourceReader(), normalizer: NewNormalizer(),
		gate: NewStaticGate(), writer: writer, audit: NewMemoryAuditSink(),
		ctx: ctx, cancel: cancel, done: make(chan struct{}), tick: 10 * time.Millisecond,
	}
	go svc.run()
	defer svc.Stop()

	if _, err := svc.Enqueue(ctx, TriggerRequest{
		SourceType: SourceKBDocument, SourceID: "doc-public-001", SourceVersion: "3",
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, err := store.GetState(ctx, SourceKBDocument, "doc-public-001")
		if err == nil && st.State == StateSynced {
			if st.Decision != DecisionAllow {
				t.Fatalf("decision column not written: %s", st.Decision)
			}
			if calls := writer.Calls(); len(calls.Creates) != 1 {
				t.Fatalf("worker should create exactly one entry: %+v", calls)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker did not reach terminal state in time: state=%+v err=%v", st, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestServiceKBTriggerExpandsAllDocuments(t *testing.T) {
	ctx := context.Background()
	db := openRealSourceSQLite(t)
	ts := time.Unix(1700000500, 0).UTC()
	insertKnowledgeRow(t, db, defaultKnowledge("kb-doc-a", ts))
	insertKnowledgeRow(t, db, defaultKnowledge("kb-doc-b", ts.Add(time.Second)))
	reader := NewRealSourceReader(db, RealSourceConfig{
		TenantID: 10000,
		KBIDs:    map[string]struct{}{"kb-real-1": {}},
	})

	store := NewMemoryStore()
	target := v2Target(SourceKBDocument)
	target.MappingID = "kb-trigger-map"
	target.TenantID = 10000
	target.KBID = "kb-real-1"
	target.SyncConfirmed = true
	if err := store.UpsertMapping(ctx, &target, 0); err != nil {
		t.Fatal(err)
	}
	svc := NewService(store, reader, NewNormalizer(), NewStaticGate(),
		NewFakeWriter(), NewMemoryAuditSink())
	svc.Stop()

	result, err := svc.Enqueue(ctx, TriggerRequest{
		SourceType: SourceKBDocument,
		SourceID:   "kb-real-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.AcceptedCount != 2 || len(result.JobIDs) != 2 || result.JobID == "" {
		t.Fatalf("KB trigger result = %+v, want 2 expanded jobs", result)
	}
	jobs := store.SnapshotJobs()
	if len(jobs) != 2 {
		t.Fatalf("jobs = %d, want 2", len(jobs))
	}
	for _, job := range jobs {
		if job.SourceID != "kb-doc-a" && job.SourceID != "kb-doc-b" {
			t.Fatalf("unexpected expanded source id %q", job.SourceID)
		}
		if job.MappingID != "kb-trigger-map" || job.KBID != "kb-real-1" {
			t.Fatalf("expanded job lacks KB mapping: %+v", job)
		}
	}
}
