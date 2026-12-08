package lexiangsync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newM5Service(t *testing.T, rec *SourceRecord, writer LexiangWriter, store *MemoryStore,
	uploader AttachmentUploader, reader AttachmentReader) (*ServiceImpl, *MemoryAuditSink) {
	t.Helper()
	audit := NewMemoryAuditSink()
	svc := NewService(store, &staticSource{record: rec}, NewNormalizer(), NewStaticGate(),
		writer, audit,
		WithRuntimeMode(RuntimeMode{SourceMode: ModeReal, WriterMode: ModeReal, Effective: ModeReal}),
		WithAttachments(uploader, reader))
	svc.Stop()
	return svc, audit
}

func attachmentRecord(t *testing.T, data []byte) *SourceRecord {
	t.Helper()
	rec := v2FixtureRecord()
	// One accepted source attachment with a resource handle that is NOT
	// hardcoded anywhere in the implementation.
	rec.AttachmentRefs = []AttachmentRef{{
		Name: "test-persist.txt", Ext: ".txt", SizeBytes: int64(len(data)),
		SourceRef: "resource://iNyMxmfsAgZwv3uLqR1fpQ",
	}}
	return rec
}

func readerFor(data []byte) AttachmentReader {
	return FuncAttachmentReader(func(_ context.Context, _ uint64, _ string) ([]byte, error) {
		return data, nil
	})
}

func TestCreateUploadsAttachmentsAndPersistsFileHash(t *testing.T) {
	data := []byte("test-persist 原始字节内容")
	rec := attachmentRecord(t, data)
	store := NewMemoryStore()
	store.SetMappings([]SyncTarget{v2Target(SourceKBDocument)})
	uploader := NewFakeAttachmentUploader()
	writer := NewFakeWriter()
	svc, _ := newM5Service(t, rec, writer, store, uploader, readerFor(data))

	_, st := enqueueV2(t, svc, store, SourceKBDocument, rec.SourceID)
	if st.State != StateSynced || st.Partial {
		t.Fatalf("create with healthy attachment must be synced (not partial): %+v", st)
	}
	calls := uploader.Calls()
	if len(calls) != 1 {
		t.Fatalf("expected one upload, got %d", len(calls))
	}
	if calls[0].ParentEntryID != st.TargetEntryID {
		t.Fatalf("create upload parent = %q want page %q", calls[0].ParentEntryID, st.TargetEntryID)
	}
	if calls[0].TargetFileID != "" {
		t.Fatalf("create upload must not set file_id: %+v", calls[0])
	}
	rows := store.SnapshotAttachments()
	if len(rows) != 1 {
		t.Fatalf("expected one sync_attachment row, got %d", len(rows))
	}
	if rows[0].State != StateSynced || rows[0].Result != ResultSuccess {
		t.Fatalf("attachment row state = %+v", rows[0])
	}
	if rows[0].FileHash != FileHash(data) || rows[0].TargetFileID == "" {
		t.Fatalf("file_hash/target_file_id missing: %+v", rows[0])
	}
}

func TestAttachmentFileHashDedupSkipsSecondUpload(t *testing.T) {
	data := []byte("unchanged bytes across two runs")
	rec := attachmentRecord(t, data)
	store := NewMemoryStore()
	store.SetMappings([]SyncTarget{v2Target(SourceKBDocument)})
	uploader := NewFakeAttachmentUploader()
	svc, _ := newM5Service(t, rec, NewFakeWriter(), store, uploader, readerFor(data))
	ctx := context.Background()

	payload := &SyncPayload{
		SourceType: rec.SourceType, SourceID: rec.SourceID, SourceVer: rec.Version,
		PageKey: PageKey(rec.TenantID, rec.KBID, rec.SourceType, rec.SourceID),
		TenantID: rec.TenantID, KBID: rec.KBID,
		Target: v2Target(SourceKBDocument),
	}
	job := &SyncJob{SourceType: rec.SourceType, SourceID: rec.SourceID, Trigger: TriggerReplay}
	if _, err := svc.syncAttachments(ctx, rec, payload, job, "page-1"); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	if _, err := svc.syncAttachments(ctx, rec, payload, job, "page-1"); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if got := len(uploader.Calls()); got != 1 {
		t.Fatalf("dedup by file_hash must upload once, got %d", got)
	}
}

func TestAttachmentUpdateUsesFileIDAndFileEntryID(t *testing.T) {
	data := []byte("changed bytes")
	rec := attachmentRecord(t, data)
	store := NewMemoryStore()
	store.SetMappings([]SyncTarget{v2Target(SourceKBDocument)})
	ctx := context.Background()
	// Seed an existing confirmed row: same source attachment, different hash.
	ref := rec.AttachmentRefs[0]
	aid := attachmentID(ref)
	if err := store.UpsertAttachment(ctx, &AttachmentRecord{
		TenantID: rec.TenantID, KBID: rec.KBID, SourceType: rec.SourceType,
		SourceID: rec.SourceID, AttachmentID: aid, FileName: ref.Name,
		FileHash: "old-hash", TargetFileID: "file-existing", TargetEntryID: "file-entry-9",
		State: StateSynced, Result: ResultSuccess,
	}); err != nil {
		t.Fatal(err)
	}
	uploader := NewFakeAttachmentUploader()
	svc, _ := newM5Service(t, rec, NewFakeWriter(), store, uploader, readerFor(data))
	payload := &SyncPayload{
		SourceType: rec.SourceType, SourceID: rec.SourceID, SourceVer: rec.Version,
		PageKey: PageKey(rec.TenantID, rec.KBID, rec.SourceType, rec.SourceID),
		TenantID: rec.TenantID, KBID: rec.KBID, Target: v2Target(SourceKBDocument),
	}
	job := &SyncJob{SourceType: rec.SourceType, SourceID: rec.SourceID, Trigger: TriggerReplay}
	if _, err := svc.syncAttachments(ctx, rec, payload, job, "page-1"); err != nil {
		t.Fatalf("update sync: %v", err)
	}
	calls := uploader.Calls()
	if len(calls) != 1 {
		t.Fatalf("expected one upload, got %d", len(calls))
	}
	if calls[0].TargetFileID != "file-existing" || calls[0].UpdateEntryID != "file-entry-9" ||
		calls[0].ParentEntryID != "page-1" {
		t.Fatalf("update mode args = %+v", calls[0])
	}
}

func TestAttachment50301FailsWholeJobNeverPartial(t *testing.T) {
	data := []byte("bytes")
	rec := attachmentRecord(t, data)
	store := NewMemoryStore()
	store.SetMappings([]SyncTarget{v2Target(SourceKBDocument)})
	uploader := NewFakeAttachmentUploader().WithToolsError(ErrUpstreamUnavailable)
	svc, _ := newM5Service(t, rec, NewFakeWriter(), store, uploader, readerFor(data))

	_, st := enqueueV2(t, svc, store, SourceKBDocument, rec.SourceID)
	if st.State != StateFailed || st.Partial {
		t.Fatalf("50301 must be failed/never-partial: %+v", st)
	}
	if st.ErrorCode != "50301" {
		t.Fatalf("error code = %q want 50301", st.ErrorCode)
	}
	rows := store.SnapshotAttachments()
	if len(rows) != 1 || rows[0].State != StateFailed {
		t.Fatalf("attachment row must record failed: %+v", rows)
	}
}

func TestAttachmentFormatRejectIsSkippedNoDeny(t *testing.T) {
	rec := v2FixtureRecord()
	// Only a rejected extension; no upload should happen.
	rec.AttachmentRefs = []AttachmentRef{{Name: "malware.exe", SizeBytes: 10, SourceRef: "resource://handle"}}
	store := NewMemoryStore()
	store.SetMappings([]SyncTarget{v2Target(SourceKBDocument)})
	uploader := NewFakeAttachmentUploader()
	readerCalled := false
	reader := FuncAttachmentReader(func(context.Context, uint64, string) ([]byte, error) {
		readerCalled = true
		return []byte("x"), nil
	})
	svc, audit := newM5Service(t, rec, NewFakeWriter(), store, uploader, reader)

	_, st := enqueueV2(t, svc, store, SourceKBDocument, rec.SourceID)
	if st.State != StateSynced || !st.Partial {
		t.Fatalf("format reject must be synced(partial): %+v", st)
	}
	if st.Decision == DecisionDeny {
		t.Fatal("format reject must never be a compliance deny")
	}
	if len(uploader.Calls()) != 0 || readerCalled {
		t.Fatal("rejected attachment must not be read or uploaded")
	}
	rows := store.SnapshotAttachments()
	if len(rows) != 1 || rows[0].State != StateSkipped || rows[0].Result != ResultNone {
		t.Fatalf("rejected attachment row = %+v", rows)
	}
	for _, rec := range audit.Records() {
		if rec.Action == AuditActionSyncDenied {
			t.Fatal("format reject produced a deny audit")
		}
	}
}

func TestComplianceDenyPerformsZeroAttachmentUploads(t *testing.T) {
	data := []byte("bytes")
	rec := attachmentRecord(t, data)
	rec.SourceID = "controlled-m5-doc" // StaticGate denies controlled- prefix
	store := NewMemoryStore()
	store.SetMappings([]SyncTarget{v2Target(SourceKBDocument)})
	uploader := NewFakeAttachmentUploader()
	writer := NewFakeWriter()
	svc, audit := newM5Service(t, rec, writer, store, uploader, readerFor(data))

	_, st := enqueueV2(t, svc, store, SourceKBDocument, rec.SourceID)
	if st.State != StateDenied || st.Result != ResultDenied {
		t.Fatalf("controlled source must be denied: %+v", st)
	}
	if len(uploader.Calls()) != 0 {
		t.Fatal("compliance deny must perform zero attachment uploads")
	}
	if len(writer.Calls().Creates) != 0 {
		t.Fatal("compliance deny must perform zero writer calls")
	}
	var deny *AuditRecord
	for i := range audit.Records() {
		if audit.Records()[i].Action == AuditActionSyncDenied {
			cp := audit.Records()[i]
			deny = &cp
		}
	}
	if !hasDenyEvidence(st, deny) {
		t.Fatalf("compliance deny three-piece evidence missing: %+v", deny)
	}
}

func TestSensitiveFieldsNeverReachStoredErrors(t *testing.T) {
	data := []byte("bytes")
	rec := attachmentRecord(t, data)
	store := NewMemoryStore()
	store.SetMappings([]SyncTarget{v2Target(SourceKBDocument)})
	const secretURL = "https://upload.example.com/put?token=SECRET&session=sess-1"
	uploader := NewFakeAttachmentUploader().WithUploadError(
		errors.New("PUT " + secretURL + " failed company_from=corp-secret"))
	svc, _ := newM5Service(t, rec, NewFakeWriter(), store, uploader, readerFor(data))

	_, st := enqueueV2(t, svc, store, SourceKBDocument, rec.SourceID)
	if st.State != StateFailed {
		t.Fatalf("upload failure must fail the job: %+v", st)
	}
	for _, needle := range []string{"SECRET", "sess-1", "company_from", "corp-secret", "https://"} {
		if strings.Contains(st.LastError, needle) {
			t.Fatalf("stored error leaked %q: %q", needle, st.LastError)
		}
	}
	for _, row := range store.SnapshotAttachments() {
		if strings.Contains(row.LastError, "SECRET") || strings.Contains(row.LastError, "https://") {
			t.Fatalf("attachment row leaked sensitive data: %+v", row)
		}
	}
}

func TestLocalAttachmentReaderResolvesHandleViaConfigurableResolver(t *testing.T) {
	dir := t.TempDir()
	physical := filepath.Join(dir, "10000", "kb-alpha", "test-persist.txt")
	if err := os.MkdirAll(filepath.Dir(physical), 0o755); err != nil {
		t.Fatal(err)
	}
	want := []byte("original bytes from disk")
	if err := os.WriteFile(physical, want, 0o644); err != nil {
		t.Fatal(err)
	}
	reader := NewLocalAttachmentReader(dir).WithPathResolver(
		func(tenantID uint64, sourceRef string) (string, error) {
			if tenantID != 10000 || sourceRef != "resource://iNyMxmfsAgZwv3uLqR1fpQ" {
				return "", errors.New("unexpected handle")
			}
			return physical, nil
		})
	got, err := reader.ReadBytes(context.Background(), 10000, "resource://iNyMxmfsAgZwv3uLqR1fpQ")
	if err != nil {
		t.Fatalf("ReadBytes: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("bytes = %q want %q", got, want)
	}
}
