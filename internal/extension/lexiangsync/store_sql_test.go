package lexiangsync

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// openMigratedSQLite runs the real v1 migration DDL against an in-memory DB so
// the thin GORM repository is verified against the authoritative column names,
// CHECK constraints and unique keys instead of a hand-written test schema.
func openMigratedSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	// An in-memory SQLite database is per-connection: without pinning the
	// pool, a later query can land on a fresh, empty database.
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxLifetime(0)
	t.Cleanup(func() { _ = sqlDB.Close() })
	path := filepath.Join("..", "..", "..", "migrations", "sqlite", "000061_lexiang_sync.up.sql")
	ddl, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migration %s: %v", path, err)
	}
	if err := db.Exec(string(ddl)).Error; err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	return db
}

func TestSQLStoreAgainstRealMigration(t *testing.T) {
	ctx := context.Background()
	db := openMigratedSQLite(t)
	store := NewSQLStore(db)

	target, err := store.GetMapping(ctx, SourceKBDocument)
	if err != nil {
		t.Fatal(err)
	}
	if target.MappingID != KBDocumentMappingID || target.ParentEntryID != KBDocumentParentID {
		t.Fatalf("wrong seeded mapping: %+v", target)
	}

	st, err := store.UpsertPending(ctx, SourceKBDocument, "doc-public-001", "3",
		*target, TriggerReplay, "req-sql-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StatePending || st.RowVersion != 0 {
		t.Fatalf("unexpected pending state: %+v", st)
	}
	job := &SyncJob{
		JobID: "job-sql-1", SourceType: SourceKBDocument, SourceID: "doc-public-001",
		SourceVersion: "3", MappingID: target.MappingID, Trigger: TriggerReplay,
		State: StatePending, Attempt: 1, RequestID: "req-sql-1",
	}
	if err := store.InsertJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	if job.ID == 0 {
		t.Fatal("InsertJob must propagate the generated physical id")
	}

	claimed, err := store.CASClaim(ctx, job)
	if err != nil || !claimed {
		t.Fatalf("first CAS must win: claimed=%v err=%v", claimed, err)
	}
	claimed, err = store.CASClaim(ctx, job)
	if err != nil || claimed {
		t.Fatalf("second CAS must lose: claimed=%v err=%v", claimed, err)
	}
	job.RowVersion++

	st.State, st.Result, st.Decision = StateSynced, ResultSuccess, DecisionAllow
	st.SourceHash, st.TargetHash = "source-hash", "target-hash"
	st.TargetEntryID = "lx-test-entry"
	st.AttemptCount = 1
	job.State, job.Result, job.Decision = StateSynced, ResultSuccess, DecisionAllow
	job.SourceHash, job.TargetHash, job.TargetEntryID = "source-hash", "target-hash", "lx-test-entry"
	if err := store.MarkDone(ctx, job, st); err != nil {
		t.Fatal(err)
	}

	var got struct {
		State        string
		Result       string
		Decision     string
		TargetEntry  string `gorm:"column:target_entry_id"`
		SourceVer    string `gorm:"column:source_version"`
		AttemptCount int    `gorm:"column:attempt_count"`
		Version      int64  `gorm:"column:row_version"`
	}
	if err := db.Table("sync_state").
		Select("state, result, decision, target_entry_id, source_version, attempt_count, row_version").
		Where("source_type = ? AND source_id = ?", string(SourceKBDocument), "doc-public-001").
		First(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.State != "synced" || got.Result != "success" || got.Decision != "allow" ||
		got.TargetEntry != "lx-test-entry" || got.SourceVer != "3" || got.AttemptCount != 1 || got.Version != 1 {
		t.Fatalf("persisted columns mismatch: %+v", got)
	}
	pending, err := store.GetPendingJob(ctx)
	if err != nil || pending != nil {
		t.Fatalf("no pending job should remain: %+v err=%v", pending, err)
	}
}

func TestSQLServiceCreateAndDenyAgainstRealMigration(t *testing.T) {
	ctx := context.Background()
	db := openMigratedSQLite(t)
	store := NewSQLStore(db)
	writer := NewFakeWriter()
	audit := NewMemoryAuditSink()
	svc := NewService(store, NewFakeSourceReader(), NewNormalizer(),
		NewStaticGate(), writer, audit)
	svc.Stop()

	res, err := svc.Enqueue(ctx, TriggerRequest{
		SourceType: SourceKBDocument, SourceID: "doc-public-001", SourceVersion: "3",
	})
	if err != nil {
		t.Fatal(err)
	}
	var job SyncJob
	if err := db.Table("sync_job").Where("job_id = ?", res.JobID).First(&job).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.ProcessOne(ctx, &job); err != nil {
		t.Fatal(err)
	}
	status, err := svc.Status(ctx, StatusQuery{SourceType: SourceKBDocument, SourceID: "doc-public-001"})
	if err != nil || status.State != StateSynced || status.Decision != DecisionAllow {
		t.Fatalf("create path not persisted: %+v err=%v", status, err)
	}
	if calls := writer.Calls(); len(calls.Creates) != 1 {
		t.Fatalf("expected one create: %+v", calls)
	}

	// Controlled source: deny must be persisted in the decision column with
	// zero writer calls.
	res, err = svc.Enqueue(ctx, TriggerRequest{
		SourceType: SourceKBDocument, SourceID: "controlled-doc-001", SourceVersion: "1",
	})
	if err != nil {
		t.Fatal(err)
	}
	var controlledJob SyncJob
	if err := db.Table("sync_job").Where("job_id = ?", res.JobID).First(&controlledJob).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.ProcessOne(ctx, &controlledJob); err != nil {
		t.Fatal(err)
	}
	status, err = svc.Status(ctx, StatusQuery{SourceType: SourceKBDocument, SourceID: "controlled-doc-001"})
	if err != nil || status.State != StateDenied || status.Decision != DecisionDeny {
		t.Fatalf("deny path not persisted: %+v err=%v", status, err)
	}
	if calls := writer.Calls(); len(calls.Creates) != 1 {
		t.Fatalf("controlled source caused a writer call: %+v", calls)
	}
}

func TestContentSectionsJSONRoundTrip(t *testing.T) {
	encoded := contentSectionsJSON([]ContentType{ContentTypeBody, ContentTypeSummary, ContentTypeFAQ, ContentTypeAttachment})
	want := `{"body":true,"summary":true,"faq":true,"attachment":true}`
	if encoded != want {
		t.Fatalf("content sections JSON = %s, want %s", encoded, want)
	}
	got := parseContentSections(encoded)
	if !AllContentTypesSelected(got) {
		t.Fatalf("round trip lost content types: %v", got)
	}
	if legacy := parseContentSections(`["body","summary","faq","attachment"]`); !AllContentTypesSelected(legacy) {
		t.Fatalf("legacy array no longer parses: %v", legacy)
	}
}

func TestResolveMappingSpecificWinsOverFixedCandidate(t *testing.T) {
	ctx := context.Background()
	db := openMigratedSQLite(t)
	ddl62, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "sqlite", "000062_lexiang_sync_kb.up.sql"))
	if err != nil {
		t.Fatalf("read migration 000062: %v", err)
	}
	if err := db.Exec(string(ddl62)).Error; err != nil {
		t.Fatalf("apply migration 000062: %v", err)
	}
	store := NewSQLStore(db)

	fixed, err := FixedTarget(SourceKBDocument)
	if err != nil {
		t.Fatal(err)
	}
	fixed.SyncConfirmed = true
	if err := store.UpsertMapping(ctx, &fixed, 0); err != nil {
		t.Fatal(err)
	}
	specific := SyncTarget{
		MappingID: "kb-specific", SourceType: SourceKBDocument, TenantID: 10000,
		KBID: "kb-specific-1", SpaceID: FixedSpaceID, ParentEntryID: KBDocumentParentID,
		ContentTypes: append([]ContentType(nil), AllContentTypes...), SyncConfirmed: true,
	}
	if err := store.UpsertMapping(ctx, &specific, 0); err != nil {
		t.Fatal(err)
	}
	got, err := store.ResolveMapping(ctx, 10000, "kb-specific-1", SourceKBDocument, "doc-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.MappingID != "kb-specific" {
		t.Fatalf("specific mapping must win over fixed fallback, got %+v", got)
	}

	storeMemory := NewMemoryStore()
	storeMemory.SetMappings([]SyncTarget{fixed, specific})
	gotMemory, err := storeMemory.ResolveMapping(ctx, 10000, "kb-specific-1", SourceKBDocument, "doc-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotMemory.MappingID != "kb-specific" {
		t.Fatalf("memory specific mapping must win, got %+v", gotMemory)
	}
}
