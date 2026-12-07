package lexiangsync

import (
	"context"
	"time"
)

// SourceReader abstracts source content. The fake implementation serves
// in-repo fixtures; the real implementation queries knowledges/chunks under
// an explicit whitelist and tenant scope.
type SourceReader interface {
	// Read returns one source version. version <= 0 resolves to the latest.
	Read(ctx context.Context, sType SourceType, sourceID string, version int64) (*SourceRecord, error)
	// LatestVersion returns the newest decimal version for a source object.
	LatestVersion(ctx context.Context, sType SourceType, sourceID string) (int64, error)
}

// Normalizer produces the normalized Markdown payload and its semantic hash.
type Normalizer interface {
	Normalize(ctx context.Context, rec *SourceRecord, target SyncTarget) (*SyncPayload, string, error)
}

// ComplianceGate is fail-closed: unknown or controlled input is denied.
type ComplianceGate interface {
	Check(ctx context.Context, payload *SyncPayload) (Decision, string, error)
	// CheckReadback is the second, independent gate used before any overwrite.
	// The minimal slice exercises it on the WAL seam path.
	CheckReadback(ctx context.Context, markdown string, meta map[string]any) (Decision, string, error)
}

// CreateEntryReq is the create-side writer request.
type CreateEntryReq struct {
	Target   SyncTarget
	Title    string
	Markdown string
	Source   SourceRecord
	Hash     string
}

// UpdatePageReq is reserved for the WAL overwrite path (out of this slice).
type UpdatePageReq struct {
	EntryID    string
	Markdown   string
	BeforeHash string
	AfterHash  string
}

// LexiangWriter is injected as a recording fake in this slice. No real
// OpenAPI call, credential read or network timeout handling lives here.
type LexiangWriter interface {
	CreateEntry(ctx context.Context, req *CreateEntryReq) (*WriteResult, error)
	UpdatePage(ctx context.Context, req *UpdatePageReq) (*WriteResult, error)
	ReadPageMarkdown(ctx context.Context, entryID string) (markdown, hash string, err error)
}

// AuditSink writes the existing audit_logs table (GORM) or an in-memory
// recorder (tests). It must never persist body text or credentials.
type AuditSink interface {
	Record(ctx context.Context, rec *AuditRecord) error
}

// Service is the API-facing surface. ProcessOne is exported so unit tests can
// drive the state machine synchronously without waiting for the worker.
type Service interface {
	Enqueue(ctx context.Context, req TriggerRequest) (*TriggerResult, error)
	Status(ctx context.Context, q StatusQuery) (*StatusResult, error)
	ProcessOne(ctx context.Context, job *SyncJob) error
}

// ---- Seams only: signatures retained, no implementation / no call sites in
// the minimal slice. They document where the full WAL/review/retry design
// plugs in without pulling those dependencies into this build.

// WALCoordinator is the future T1 (pending audit + row lock) / T2 (remote
// UpdatePage) / T3 (committed backfill) coordinator.
type WALCoordinator interface {
	BeginOverwrite(ctx context.Context, payload *SyncPayload, beforeHash string) (auditID string, err error)
	Overwrite(ctx context.Context, payload *SyncPayload, req *UpdatePageReq, auditID string) (*WriteResult, error)
	CommitOverwrite(ctx context.Context, auditID, afterHash string) error
	ReplayPendingAudits(ctx context.Context, limit int) (int, error)
}

// ReviewGate is the reserved two-person approval gate (disabled in MVP).
type ReviewGate interface {
	Required(ctx context.Context, payload *SyncPayload) (bool, error)
	Await(ctx context.Context, reviewID string) (Decision, error)
}

// RetryScheduler is the reserved backoff / dead-letter policy.
type RetryScheduler interface {
	Next(ctx context.Context, job *SyncJob, attempt int, cause error) (nextAt time.Time, dead bool)
	IsRetryable(err error) bool
}
