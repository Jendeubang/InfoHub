package lexiangsync

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	glogger "gorm.io/gorm/logger"
)

// openRealSourceSQLite builds a minimal in-memory schema that mirrors only the
// columns the real reader touches. The pool is pinned to one connection so the
// :memory: database is stable across all queries in a test.
func openRealSourceSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: glogger.Discard})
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

	ddl := []string{
		`CREATE TABLE knowledges (
			id TEXT PRIMARY KEY,
			tenant_id INTEGER NOT NULL,
			knowledge_base_id TEXT,
			title TEXT,
			file_name TEXT,
			file_type TEXT,
			parse_status TEXT,
			enable_status TEXT,
			updated_at DATETIME,
			created_at DATETIME,
			deleted_at DATETIME
		)`,
		`CREATE TABLE chunks (
			id TEXT PRIMARY KEY,
			tenant_id INTEGER NOT NULL,
			knowledge_id TEXT,
			content TEXT,
			source_content TEXT,
			is_enabled INTEGER,
			chunk_index INTEGER,
			chunk_type TEXT,
			deleted_at DATETIME
		)`,
	}
	for _, stmt := range ddl {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("create table: %v", err)
		}
	}
	return db
}

type realTestKnowledge struct {
	ID           string
	TenantID     uint64
	KBID         string
	Title        string
	FileName     string
	FileType     string
	ParseStatus  string
	EnableStatus string
	UpdatedAt    time.Time
	Deleted      bool
}

func insertKnowledgeRow(t *testing.T, db *gorm.DB, k realTestKnowledge) {
	t.Helper()
	var deletedAt any
	if k.Deleted {
		ts := k.UpdatedAt.Add(time.Hour)
		deletedAt = ts
	}
	if err := db.Exec(`INSERT INTO knowledges
		(id, tenant_id, knowledge_base_id, title, file_name, file_type, parse_status, enable_status, updated_at, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		k.ID, k.TenantID, k.KBID, k.Title, k.FileName, k.FileType,
		k.ParseStatus, k.EnableStatus, k.UpdatedAt, deletedAt).Error; err != nil {
		t.Fatalf("insert knowledge %s: %v", k.ID, err)
	}
}

func insertChunkRow(t *testing.T, db *gorm.DB, id, knowledgeID string, tenantID uint64,
	index int, chunkType, sourceContent, content string, enabled, deleted bool) {
	t.Helper()
	var deletedAt any
	if deleted {
		deletedAt = time.Now().UTC()
	}
	if err := db.Exec(`INSERT INTO chunks
		(id, tenant_id, knowledge_id, content, source_content, is_enabled, chunk_index, chunk_type, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, tenantID, knowledgeID, content, sourceContent, enabled, index, chunkType, deletedAt).Error; err != nil {
		t.Fatalf("insert chunk %s: %v", id, err)
	}
}

func defaultKnowledge(id string, updatedAt time.Time) realTestKnowledge {
	return realTestKnowledge{
		ID: id, TenantID: 10000, KBID: "kb-real-1", Title: "Real Public Document",
		FileName: "real.md", FileType: "markdown",
		ParseStatus: types.ParseStatusCompleted, EnableStatus: knowledgeEnableStatusEnabled,
		UpdatedAt: updatedAt,
	}
}

func realReaderFor(db *gorm.DB, tenant uint64, ids ...string) *RealSourceReader {
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return NewRealSourceReader(db, RealSourceConfig{TenantID: tenant, SourceIDs: set})
}

func TestRealSourceReaderReadLatest(t *testing.T) {
	ctx := context.Background()
	db := openRealSourceSQLite(t)
	ts := time.Unix(1700000000, 0).UTC()
	insertKnowledgeRow(t, db, defaultKnowledge("kb-doc-1", ts))
	insertChunkRow(t, db, "c0", "kb-doc-1", 10000, 0, types.ChunkTypeText, "Alpha source", "Alpha content", true, false)
	insertChunkRow(t, db, "c1", "kb-doc-1", 10000, 1, types.ChunkTypeText, "  ", "Beta content", true, false)
	insertChunkRow(t, db, "c2", "kb-doc-1", 10000, 2, types.ChunkTypeSummary, "SUMMARY MUST NOT APPEAR", "", true, false)
	insertChunkRow(t, db, "c3", "kb-doc-1", 10000, 3, types.ChunkTypeText, "", "disabled chunk", false, false)
	insertChunkRow(t, db, "c4", "kb-doc-1", 10000, 4, types.ChunkTypeText, "", "deleted chunk", true, true)
	insertChunkRow(t, db, "c5", "kb-doc-1", 10000, 5, types.ChunkTypeText, "Gamma source", "Gamma content", true, false)

	reader := realReaderFor(db, 10000, "kb-doc-1")

	latest, err := reader.LatestVersion(ctx, SourceKBDocument, "kb-doc-1")
	if err != nil {
		t.Fatal(err)
	}
	if latest != 1700000000 {
		t.Fatalf("latest = %d, want updated_at.Unix() 1700000000", latest)
	}

	rec, err := reader.Read(ctx, SourceKBDocument, "kb-doc-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Version != latest || !rec.UpdatedAt.Equal(ts) {
		t.Fatalf("version/updated_at mismatch: %+v", rec)
	}
	if rec.Title != "Real Public Document" {
		t.Fatalf("title = %q", rec.Title)
	}
	wantBody := "Alpha source\n\nBeta content\n\nGamma source"
	if rec.Body != wantBody {
		t.Fatalf("body = %q, want %q", rec.Body, wantBody)
	}
	if strings.Contains(rec.Body, "SUMMARY") || strings.Contains(rec.Body, "disabled") || strings.Contains(rec.Body, "deleted") {
		t.Fatalf("body contains excluded chunk: %q", rec.Body)
	}
	if rec.Controlled {
		t.Fatal("clean document must not be marked controlled")
	}
	checks := map[string]string{
		ControlLabelKey:     ComplianceLabelPublic,
		"source_ref":        "weknora://10000/knowledges/kb-doc-1",
		"knowledge_base_id": "kb-real-1",
		"file_type":         "markdown",
	}
	for k, want := range checks {
		if got, ok := rec.Metadata[k].(string); !ok || got != want {
			t.Fatalf("metadata[%s] = %v, want %q", k, rec.Metadata[k], want)
		}
	}

	// An explicit version equal to latest is accepted.
	rec2, err := reader.Read(ctx, SourceKBDocument, "kb-doc-1", latest)
	if err != nil || rec2.Body != rec.Body {
		t.Fatalf("explicit latest read mismatch: rec=%+v err=%v", rec2, err)
	}

	// The whole service pipeline must allow this clean document.
	target, err := FixedTarget(SourceKBDocument)
	if err != nil {
		t.Fatal(err)
	}
	payload, _, err := NewNormalizer().Normalize(ctx, rec, target)
	if err != nil {
		t.Fatal(err)
	}
	decision, reason, err := NewStaticGate().Check(ctx, payload)
	if err != nil || decision != DecisionAllow {
		t.Fatalf("clean document denied: decision=%s reason=%s err=%v", decision, reason, err)
	}
}

func TestRealSourceReaderTitleFallsBackToFileName(t *testing.T) {
	ctx := context.Background()
	db := openRealSourceSQLite(t)
	k := defaultKnowledge("kb-doc-2", time.Unix(1700000100, 0).UTC())
	k.Title = "   "
	insertKnowledgeRow(t, db, k)
	reader := realReaderFor(db, 10000, "kb-doc-2")
	rec, err := reader.Read(ctx, SourceKBDocument, "kb-doc-2", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Title != "real.md" {
		t.Fatalf("title fallback = %q, want file_name", rec.Title)
	}
}

func TestRealSourceReaderRejectsStaleVersion(t *testing.T) {
	ctx := context.Background()
	db := openRealSourceSQLite(t)
	insertKnowledgeRow(t, db, defaultKnowledge("kb-doc-3", time.Unix(1700000200, 0).UTC()))
	reader := realReaderFor(db, 10000, "kb-doc-3")
	for _, v := range []int64{1, 1699999999, 1700000201} {
		if _, err := reader.Read(ctx, SourceKBDocument, "kb-doc-3", v); err == nil {
			t.Fatalf("version %d must be rejected (no historical versions)", v)
		}
	}
}

func TestRealSourceReaderWhitelistAndSourceType(t *testing.T) {
	ctx := context.Background()
	db := openRealSourceSQLite(t)
	insertKnowledgeRow(t, db, defaultKnowledge("kb-doc-4", time.Unix(1700000300, 0).UTC()))
	// Whitelist contains a different id: kb-doc-4 must not be reachable.
	reader := realReaderFor(db, 10000, "kb-doc-allowed")

	if _, err := reader.LatestVersion(ctx, SourceKBDocument, "kb-doc-4"); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("non-whitelisted id: got %v, want ErrSourceNotFound", err)
	}
	if _, err := reader.Read(ctx, SourceKBDocument, "kb-doc-4", 0); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("non-whitelisted read: got %v, want ErrSourceNotFound", err)
	}
	if _, err := reader.Read(ctx, SourceKBDocument, "", 0); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("empty id: got %v, want ErrInvalidParam", err)
	}
	if _, err := reader.LatestVersion(ctx, SourceArtifact, "kb-doc-4"); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("artifact LatestVersion: got %v, want ErrInvalidParam", err)
	}
	_, err := reader.Read(ctx, SourceArtifact, "kb-doc-4", 0)
	if !errors.Is(err, ErrInvalidParam) || !strings.Contains(err.Error(), "kb_document") {
		t.Fatalf("artifact read: got %v, want ErrInvalidParam with reason", err)
	}
}

func TestRealSourceReaderVisibilityFilters(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		mut  func(*realTestKnowledge)
	}{
		{"wrong tenant", func(k *realTestKnowledge) { k.TenantID = 99999 }},
		{"deleted", func(k *realTestKnowledge) { k.Deleted = true }},
		{"not completed", func(k *realTestKnowledge) { k.ParseStatus = types.ParseStatusProcessing }},
		{"not enabled", func(k *realTestKnowledge) { k.EnableStatus = "disabled" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openRealSourceSQLite(t)
			k := defaultKnowledge("kb-doc-filter", time.Unix(1700000400, 0).UTC())
			tc.mut(&k)
			insertKnowledgeRow(t, db, k)
			// The reader is configured with tenant=10000 regardless of the row.
			reader := realReaderFor(db, 10000, "kb-doc-filter")
			if _, err := reader.Read(ctx, SourceKBDocument, "kb-doc-filter", 0); !errors.Is(err, ErrSourceNotFound) {
				t.Fatalf("got %v, want ErrSourceNotFound", err)
			}
		})
	}
}

func TestRealSourceReaderChunkTenantIsolation(t *testing.T) {
	ctx := context.Background()
	db := openRealSourceSQLite(t)
	insertKnowledgeRow(t, db, defaultKnowledge("kb-doc-tenant-chunks", time.Unix(1700000500, 0).UTC()))
	insertChunkRow(t, db, "c-ok", "kb-doc-tenant-chunks", 10000, 0, types.ChunkTypeText, "", "visible", true, false)
	insertChunkRow(t, db, "c-other", "kb-doc-tenant-chunks", 99999, 1, types.ChunkTypeText, "", "other tenant", true, false)
	reader := realReaderFor(db, 10000, "kb-doc-tenant-chunks")
	rec, err := reader.Read(ctx, SourceKBDocument, "kb-doc-tenant-chunks", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Body != "visible" {
		t.Fatalf("body = %q, want only the tenant-scoped chunk", rec.Body)
	}
}

func TestRealSourceReaderControlledMarkers(t *testing.T) {
	ctx := context.Background()
	markers := []string{"[CONTROLLED]", "受控", "机密", "SECRET", "CL-02"}
	for _, marker := range markers {
		for _, where := range []string{"title", "body"} {
			t.Run(marker+"/"+where, func(t *testing.T) {
				db := openRealSourceSQLite(t)
				k := defaultKnowledge("kb-doc-controlled", time.Unix(1700000600, 0).UTC())
				body := "Safe public body"
				if where == "title" {
					k.Title = "Document " + marker
				} else {
					body = "Document contains " + marker
				}
				insertKnowledgeRow(t, db, k)
				insertChunkRow(t, db, "c-controlled", "kb-doc-controlled", 10000, 0,
					types.ChunkTypeText, "", body, true, false)

				reader := realReaderFor(db, 10000, "kb-doc-controlled")
				rec, err := reader.Read(ctx, SourceKBDocument, "kb-doc-controlled", 0)
				if err != nil {
					t.Fatal(err)
				}
				if !rec.Controlled || rec.Metadata[ControlLabelKey] != "controlled" {
					t.Fatalf("marker %q in %s must be controlled: %+v", marker, where, rec)
				}
				target, _ := FixedTarget(SourceKBDocument)
				payload, _, err := NewNormalizer().Normalize(ctx, rec, target)
				if err != nil {
					t.Fatal(err)
				}
				decision, reason, err := NewStaticGate().Check(ctx, payload)
				if err != nil || decision != DecisionDeny {
					t.Fatalf("controlled document must be denied: decision=%s reason=%s err=%v", decision, reason, err)
				}
			})
		}
	}
}

func TestParseRealSourceIDs(t *testing.T) {
	got := ParseRealSourceIDs(" doc-a , doc-b ,,  doc-c  ,,")
	want := []string{"doc-a", "doc-b", "doc-c"}
	if len(got) != len(want) {
		t.Fatalf("parsed %d ids: %v, want %v", len(got), got, want)
	}
	for _, id := range want {
		if _, ok := got[id]; !ok {
			t.Fatalf("missing id %q in %v", id, got)
		}
	}
	if len(ParseRealSourceIDs("   ")) != 0 {
		t.Fatal("empty whitelist must stay empty")
	}
}

func TestNewSourceReaderFromEnv(t *testing.T) {
	db := openRealSourceSQLite(t)

	t.Setenv(EnvSourceMode, "")
	t.Setenv(EnvRealSourceIDs, "")
	t.Setenv(EnvRealSourceTenantID, "")
	r, err := NewSourceReaderFromEnv(nil)
	if err != nil {
		t.Fatalf("default fake mode: %v", err)
	}
	if _, ok := r.(*FakeSourceReader); !ok {
		t.Fatalf("default mode must be fake, got %T", r)
	}

	// In fake mode, stray real env vars are ignored completely.
	t.Setenv(EnvSourceMode, " FAKE ")
	t.Setenv(EnvRealSourceIDs, "not-parsed")
	r, err = NewSourceReaderFromEnv(nil)
	if err != nil {
		t.Fatalf("explicit fake mode: %v", err)
	}
	if _, ok := r.(*FakeSourceReader); !ok {
		t.Fatalf("explicit fake mode must be fake, got %T", r)
	}

	t.Setenv(EnvSourceMode, "REAL") // case-insensitive
	t.Setenv(EnvRealSourceIDs, "  ")
	t.Setenv(EnvRealSourceTenantID, "10000")
	if _, err := NewSourceReaderFromEnv(db); err == nil {
		t.Fatal("real mode without source ids must fail fast")
	}

	t.Setenv(EnvRealSourceIDs, "doc-a,doc-b")
	t.Setenv(EnvRealSourceTenantID, "")
	if _, err := NewSourceReaderFromEnv(db); err == nil {
		t.Fatal("real mode without tenant must fail fast")
	}

	t.Setenv(EnvRealSourceTenantID, "not-a-number")
	if _, err := NewSourceReaderFromEnv(db); err == nil {
		t.Fatal("real mode with invalid tenant must fail fast")
	}

	t.Setenv(EnvRealSourceTenantID, "10000")
	r, err = NewSourceReaderFromEnv(db)
	if err != nil {
		t.Fatalf("valid real mode: %v", err)
	}
	if _, ok := r.(*RealSourceReader); !ok {
		t.Fatalf("real mode must build the real reader, got %T", r)
	}

	if _, err := NewSourceReaderFromEnv(nil); err == nil {
		t.Fatal("real mode without a database must fail fast")
	}

	t.Setenv(EnvSourceMode, "bogus")
	if _, err := NewSourceReaderFromEnv(db); err == nil {
		t.Fatal("unknown source mode must fail fast, not downgrade to fake")
	}
}

func TestClassificationFromKnowledgeAcceptsFlatCustomMetadataColumn(t *testing.T) {
	tests := []struct {
		name string
		raw  types.JSON
		want string
	}{
		{"flat public", types.JSON(`{"classification":"PUBLIC"}`), ClassificationPublic},
		{"nested public", types.JSON(`{"custom_metadata":{"classification":"PUBLIC"}}`), ClassificationPublic},
		{"flat restricted", types.JSON(`{"classification":"RESTRICTED"}`), ClassificationRestricted},
		{"missing", types.JSON(`{}`), ClassificationRestricted},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classificationFromKnowledge(&types.Knowledge{CustomMetadata: tc.raw}, ClassificationPathDefault)
			if got != tc.want {
				t.Fatalf("classification = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRealSourceReaderKBWhitelistAndListing(t *testing.T) {
	ctx := context.Background()
	db := openRealSourceSQLite(t)
	ts := time.Unix(1700000400, 0).UTC()
	insertKnowledgeRow(t, db, defaultKnowledge("kb-allowed-1", ts))
	insertKnowledgeRow(t, db, defaultKnowledge("kb-allowed-2", ts.Add(time.Second)))
	blocked := defaultKnowledge("kb-blocked-1", ts)
	blocked.KBID = "kb-other"
	insertKnowledgeRow(t, db, blocked)

	reader := NewRealSourceReader(db, RealSourceConfig{
		TenantID: 10000,
		KBIDs:    map[string]struct{}{"kb-real-1": {}},
	})
	if _, err := reader.Read(ctx, SourceKBDocument, "kb-allowed-1", 0); err != nil {
		t.Fatalf("KB whitelist must allow same-KB document: %v", err)
	}
	if _, err := reader.LatestVersion(ctx, SourceKBDocument, "kb-blocked-1"); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("other KB must stay denied: %v", err)
	}
	ids, err := reader.ListKnowledgeIDs(ctx, 10000, "kb-real-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "kb-allowed-1" || ids[1] != "kb-allowed-2" {
		t.Fatalf("listed IDs = %v, want two ordered KB documents", ids)
	}
	if _, err := reader.ListKnowledgeIDs(ctx, 10000, "kb-other"); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("non-whitelisted KB listing must be denied: %v", err)
	}
}
