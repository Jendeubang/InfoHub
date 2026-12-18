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

// KnowledgeLister is an OPTIONAL SourceReader capability used by whole-KB
// triggers: it enumerates the visible document IDs of one knowledge base.
// Readers that cannot enumerate (fixtures, narrow test doubles) simply do not
// implement it, so a kb trigger fails closed instead of guessing document IDs.
type KnowledgeLister interface {
	ListKnowledgeIDs(ctx context.Context, tenantID uint64, kbID string) ([]string, error)
}

// SourceTenantProvider is an OPTIONAL SourceReader capability exposing the
// tenant scope of real reads. A KB trigger uses it when the operator mapping
// does not carry a tenant_id, which is the case for UI-created mappings.
type SourceTenantProvider interface {
	SourceTenantID() uint64
}

// KnowledgeKBLookup is an OPTIONAL SourceReader capability that resolves a
// document's owning knowledge base and tenant ID so single-document hooks can
// route directly to the KB's configured Lexiang mapping.
type KnowledgeKBLookup interface {
	LookupKnowledgeKB(ctx context.Context, tenantID uint64, knowledgeID string) (kbID string, resolvedTenantID uint64, err error)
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

// FolderManager is an OPTIONAL outbound capability on LexiangWriter for
// creating/renaming remote folders and revoking previously synced entries
// when a document is deleted, expired, or upgraded to sensitive/restricted.
type FolderManager interface {
	CreateFolder(ctx context.Context, spaceID, parentEntryID, name string) (entryID string, err error)
	RenameEntry(ctx context.Context, entryID, newName string) error
	RevokeEntry(ctx context.Context, entryID, reason string) error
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
	Mapping(ctx context.Context) (*MappingResult, error)
	Jobs(ctx context.Context, limit int) ([]SyncJob, error)
	Retry(ctx context.Context, jobID string) (*TriggerResult, error)
	DeadLetters(ctx context.Context, limit int) ([]SyncJob, error)
	Blocked(ctx context.Context, limit int) ([]SyncJob, error)
	UpsertMapping(ctx context.Context, req *MappingUpsertRequest) (*MappingUpsertResult, error)
	ReplayDeadLetters(ctx context.Context, req *ReplayDeadRequest) (*ReplayDeadResult, error)
	DecideBlocked(ctx context.Context, req *DecideBlockedRequest) (*DecideBlockedResult, error)
	RuntimeMode() RuntimeMode
}

// ContentComposer creates the deterministic four-section Markdown and the
// v2 semantic hash. It never calls a model and never emits credentials.
type ContentComposer interface {
	Compose(ctx context.Context, rec *SourceRecord, target SyncTarget) (*ComposeResult, error)
}

// ComposeResult carries the composed payload and the per-section raw data.
type ComposeResult struct {
	Payload        *SyncPayload
	Hash           string
	PayloadVersion string
}

// MappingResolver resolves a KB-dimension mapping. It is fail-closed:
// unconfirmed, conflicting and missing mappings all return an error and
// produce zero writer calls.
type MappingResolver interface {
	Resolve(ctx context.Context, tenantID uint64, kbID string, sType SourceType, sourceID string) (*SyncTarget, error)
	All(ctx context.Context) ([]SyncTarget, error)
}

// ClassificationGate resolves the configurable classification path and
// returns PUBLIC only for an explicit PUBLIC value; everything else is
// RESTRICTED with a deny decision.
type ClassificationGate interface {
	Resolve(ctx context.Context, path string, meta map[string]any, declared string) (string, error)
}

// AttachmentGate validates attachment metadata only. A rejected file is
// FormatReject (skipped), never a deny; byte upload is a separate port below.
type AttachmentGate interface {
	Validate(ctx context.Context, refs []AttachmentRef) ([]AttachmentRef, []AttachmentRef, error)
}

// AttachmentUploader is the M5 outbound port. It is fail-closed: a tool that
// cannot be discovered or an upstream failure maps to ErrUpstreamUnavailable
// (50301), never to a silent success.
type AttachmentUploader interface {
	// EnsureTools confirms the apply/commit tools are reachable. It returns
	// ErrUpstreamUnavailable when discovery fails or a tool is missing.
	EnsureTools(ctx context.Context) error
	// Upload performs apply -> HTTP PUT -> commit for one attachment.
	Upload(ctx context.Context, req *AttachmentUploadReq) (*AttachmentUploadResult, error)
}

// AttachmentReader resolves one source reference to its raw bytes. The real
// implementation delegates to the process FileService, which resolves
// resource:// handles through the resource catalog; no handle is hardcoded.
type AttachmentReader interface {
	ReadBytes(ctx context.Context, tenantID uint64, sourceRef string) ([]byte, error)
}

// AttachmentStore persists one row per source attachment. The unique key is
// (tenant_id, source_type, source_id, attachment_id) and is reused for dedup.
type AttachmentStore interface {
	GetAttachment(ctx context.Context, tenantID uint64, sType SourceType,
		sourceID, attachmentID string) (*AttachmentRecord, error)
	UpsertAttachment(ctx context.Context, rec *AttachmentRecord) error
}

// Enqueuer is the narrow surface used by hooks and the reaper to create work
// without depending on the whole Service interface.
type Enqueuer interface {
	Enqueue(ctx context.Context, req TriggerRequest) (*TriggerResult, error)
}

// CompletionHook is called after an atomic completed transition. It enqueues
// exactly one sync job per (tenant, knowledge) and is idempotent.
type CompletionHook interface {
	OnCompleted(ctx context.Context, tenantID uint64, knowledgeID string) error
}

// IntegrityResolver reconciles a pending WAL audit after a crash by reading
// back the target page and deciding whether T2/T3 already landed.
type IntegrityResolver interface {
	Resolve(ctx context.Context, auditID, entryID, beforeHash, afterHash string) (bool, error)
}

// Reaper periodically re-checks source checksums and enqueues missing work.
type Reaper interface {
	RunOnce(ctx context.Context, limit int) (int, error)
	Start(ctx context.Context)
	Stop()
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
