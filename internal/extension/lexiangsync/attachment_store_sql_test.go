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

// openAttachmentSQLite applies the real SQLite 000063 sync_attachment DDL.
func openAttachmentSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxLifetime(0)
	t.Cleanup(func() { _ = sqlDB.Close() })
	ddl, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "sqlite",
		"000063_lexiang_sync_attachment.up.sql"))
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	if err := db.Exec(string(ddl)).Error; err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	return db
}

func TestSQLAttachmentStoreAgainstRealMigration(t *testing.T) {
	ctx := context.Background()
	store := NewSQLStore(openAttachmentSQLite(t))
	rec := &AttachmentRecord{
		TenantID: 10000, KBID: "kb-alpha", SourceType: SourceKBDocument,
		SourceID: "kb-v2-doc", AttachmentID: attachmentID(AttachmentRef{
			Name: "test-persist.txt", SourceRef: "resource://iNyMxmfsAgZwv3uLqR1fpQ",
		}),
		FileName: "test-persist.txt", FileType: ".txt", FileSize: 12,
		FileHash: "abc123", TargetFileID: "file-1", TargetEntryID: "entry-1",
		State: StateSynced, Result: ResultSuccess, Decision: DecisionAllow,
	}
	if err := store.UpsertAttachment(ctx, rec); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := store.GetAttachment(ctx, 10000, SourceKBDocument, "kb-v2-doc", rec.AttachmentID)
	if err != nil || got == nil {
		t.Fatalf("get: %v %+v", err, got)
	}
	if got.FileHash != "abc123" || got.TargetFileID != "file-1" || got.State != StateSynced {
		t.Fatalf("round trip mismatch: %+v", got)
	}

	// Upsert by the same source key updates the row instead of duplicating it.
	rec.FileHash = "def456"
	rec.TargetFileID = "file-2"
	if err := store.UpsertAttachment(ctx, rec); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, _ = store.GetAttachment(ctx, 10000, SourceKBDocument, "kb-v2-doc", rec.AttachmentID)
	if got == nil || got.FileHash != "def456" {
		t.Fatalf("upsert did not update: %+v", got)
	}
	// target_file_id must be unique across rows (partial unique index).
	duplicate := *rec
	duplicate.AttachmentID = "another-attachment"
	if err := store.UpsertAttachment(ctx, &duplicate); err == nil {
		t.Fatal("duplicate target_file_id must be rejected by the unique index")
	}
}
