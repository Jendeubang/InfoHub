// Package lexiangsync implements the minimal WeKnora -> Lexiang one-way sync
// slice. It stays inside one cohesive extension package: domain models and
// ports are defined here, and both the fixture-backed and the real GORM-backed
// SourceReader are injected by the container. The real reader reads only from
// an explicit knowledge whitelist and tenant; no credentials are ever logged.
package lexiangsync

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SourceType is the authoritative source object kind. Only these two values
// are accepted; every other value is rejected with 40001.
type SourceType string

const (
	SourceKBDocument SourceType = "kb_document"
	SourceArtifact   SourceType = "message_artifact"
)

// Trigger is the authoritative trigger value. Manual HTTP triggers are
// reported as "replay" (there is no "manual" value).
type Trigger string

const (
	TriggerEvent    Trigger = "event"
	TriggerChecksum Trigger = "checksum"
	TriggerReplay   Trigger = "replay"
)

// State is the authoritative eight-state set. "running" and "success" are
// deprecated names and must never appear in a field value, DDL or assertion.
type State string

const (
	StatePending State = "pending"
	StateSyncing State = "syncing"
	StateSynced  State = "synced"
	StateFailed  State = "failed"
	StateSkipped State = "skipped"
	StateBlocked State = "blocked"
	StateDenied  State = "denied"
	StateDead    State = "dead"
)

// Decision is the compliance verdict stored in audit_logs.details.
type Decision string

const (
	DecisionAllow Decision = "allow"
	DecisionDeny  Decision = "deny"
)

// Result is the task result stored in sync_state.result / sync_job.result.
// Note: "skipped" is a state, never a result.
type Result string

const (
	ResultSuccess Result = "success"
	ResultBlocked Result = "blocked"
	ResultDenied  Result = "denied"
	ResultFailed  Result = "failed"
	ResultNone    Result = ""
)

// Fixed targets. company_from is deliberately absent: it is only a URL query
// parameter and must never enter configuration or a database field.
const (
	FixedSpaceID        = "5b0cd5742a304abf8a93c8c6b3b04d75"
	KBDocumentParentID  = "a378704bfd224be78ebe84621a15b9a5"
	ArtifactParentID    = "3dcf76f7dda841febcf7c7fed5844ffc"
	KBDocumentMappingID = "kb_document_fixed"
	ArtifactMappingID   = "message_artifact_fixed"
	FixedConflictPolicy = "overwrite"
	ChecksumAlgorithm   = "sha256"
	// PayloadVersion is the legacy single-body semantic hash. M1 introduced
	// PayloadVersionV2 for the four-section payload; v1 rows are never
	// automatically overwritten.
	PayloadVersion        = "v1"
	PayloadVersionV2      = "v2"
	AuditTargetType       = "lexiang_entry"
	ComplianceLabelPublic = "public"
	ControlLabelKey       = "control_label"

	// ClassificationPathDefault is the configurable classification field path.
	// Missing, malformed or non-PUBLIC values are RESTRICTED (fail-closed).
	ClassificationPathDefault = "custom_metadata.classification"
	ClassificationPublic      = "PUBLIC"
	ClassificationRestricted  = "RESTRICTED"

	// Attachment whitelist. Uploading bytes is a later workstream; metadata
	// validation and FormatReject classification live here.
	MaxAttachmentBytes = 20 * 1024 * 1024
	AuditRetentionDays = 180
)

// ContentType is one of the four authoritative mapped content sections.
// Every real-mode mapping must contain all four; subsets are a 40001.
type ContentType string

const (
	ContentTypeBody       ContentType = "body"
	ContentTypeSummary    ContentType = "summary"
	ContentTypeFAQ        ContentType = "faq"
	ContentTypeAttachment ContentType = "attachment"
)

// AllContentTypes is the exact set required by a real mapping.
var AllContentTypes = []ContentType{
	ContentTypeBody, ContentTypeSummary, ContentTypeFAQ, ContentTypeAttachment,
}

// AllContentTypesSelected reports whether got contains exactly the four
// authoritative content types, without duplicates or unknowns.
func AllContentTypesSelected(got []ContentType) bool {
	if len(got) != len(AllContentTypes) {
		return false
	}
	seen := make(map[ContentType]bool, len(got))
	for _, ct := range got {
		if !seen[ct] && ct != ContentTypeBody && ct != ContentTypeSummary &&
			ct != ContentTypeFAQ && ct != ContentTypeAttachment {
			return false
		}
		seen[ct] = true
	}
	for _, ct := range AllContentTypes {
		if !seen[ct] {
			return false
		}
	}
	return true
}

// SectionReason values are stable, sanitized and never carry document text.
const (
	ReasonNoSourceArtifact = "no_source_artifact"
	ReasonFormatReject     = "format_reject"
	ReasonComplianceDeny   = "compliance_deny"
	ReasonUpstreamFailure  = "upstream_failure"
	ReasonWALFailure       = "wal_failure"
)

// Error codes use the frozen numeric set. 40902 is deliberately absent.
const (
	CodeRateLimit = 42901
	CodeWAL       = 50002
	CodeUpstream  = 50301

	ModeFake = "fake"
	ModeReal = "real"
)

var (
	ErrInvalidParam         = errors.New("lexiangsync: invalid parameter")
	ErrSourceNotFound       = errors.New("lexiangsync: source not found")
	ErrMappingNotFound      = errors.New("lexiangsync: sync target mapping not found")
	ErrStateNotFound        = errors.New("lexiangsync: sync state not found")
	ErrJobNotFound          = errors.New("lexiangsync: sync job not found")
	ErrComplianceDenied     = errors.New("lexiangsync: compliance denied (fail-closed)")
	ErrForbidden            = errors.New("lexiangsync: forbidden")
	ErrTargetOutOfWhitelist = errors.New("lexiangsync: target outside fixed whitelist")
	ErrInFlight             = errors.New("lexiangsync: sync job already in flight")
	ErrConflict             = errors.New("lexiangsync: optimistic lock conflict")
	ErrMappingUnconfirmed   = errors.New("lexiangsync: mapping is not sync_confirmed")
	ErrMappingConflict      = errors.New("lexiangsync: conflicting mapping")
	ErrFormatReject         = errors.New("lexiangsync: attachment format rejected")
	ErrUpstreamUnavailable  = errors.New("lexiangsync: upstream unavailable (50301)")
	ErrWALFailed            = errors.New("lexiangsync: WAL transaction failed (50002)")
	ErrRateLimited          = errors.New("lexiangsync: rate limited (42901)")
)

// SyncTarget is the destination of a source. The first three fields keep the
// original wire shape; the rest carry the KB-dimension mapping used by the
// multi-library extension. Zero TenantID/KBID means the legacy fixed target.
type SyncTarget struct {
	MappingID     string        `json:"mapping_id"`
	SpaceID       string        `json:"space_id"`
	ParentEntryID string        `json:"parent_entry_id"`
	SourceType    SourceType    `json:"source_type,omitempty"`
	TenantID      uint64        `json:"tenant_id,omitempty"`
	KBID          string        `json:"kb_id,omitempty"`
	ContentTypes  []ContentType `json:"content_types,omitempty"`
	SyncConfirmed bool          `json:"sync_confirmed,omitempty"`
	// KBName and confirmation fields are operator-facing projections. They are
	// optional on the wire so legacy fixed mappings remain compatible.
	KBName               string `json:"kb_name,omitempty"`
	Enabled              bool   `json:"enabled,omitempty"`
	SyncConfirmedAck     bool   `json:"sync_confirmed_ack,omitempty"`
	SyncConfirmedBy      string `json:"sync_confirmed_by,omitempty"`
	SyncConfirmedAt      string `json:"sync_confirmed_at,omitempty"`
	SyncConfirmBasis     string `json:"sync_confirm_basis,omitempty"`
	ComplianceConclusion string `json:"compliance_conclusion,omitempty"`
	CL02Signed           bool   `json:"cl02_signed,omitempty"`
	LastSyncState        State  `json:"last_sync_state,omitempty"`
	TargetEntryID        string `json:"target_entry_id,omitempty"`
	AttachmentCount      int    `json:"attachment_count,omitempty"`
	RowVersion           int64  `json:"row_version,omitempty"`
	// ClassificationPath overrides ClassificationPathDefault when non-empty.
	ClassificationPath string `json:"classification_path,omitempty"`
}

// FixedTarget returns the frozen target for a validated source type. It is
// also the seed/compatibility target: all four content types are mandatory
// and the mapping is implicitly confirmed (legacy seed rows).
func FixedTarget(sType SourceType) (SyncTarget, error) {
	typesCopy := append([]ContentType(nil), AllContentTypes...)
	switch sType {
	case SourceKBDocument:
		return SyncTarget{
			MappingID: KBDocumentMappingID, SpaceID: FixedSpaceID,
			ParentEntryID: KBDocumentParentID, ContentTypes: typesCopy,
			SyncConfirmed: true,
		}, nil
	case SourceArtifact:
		return SyncTarget{
			MappingID: ArtifactMappingID, SpaceID: FixedSpaceID,
			ParentEntryID: ArtifactParentID, ContentTypes: typesCopy,
			SyncConfirmed: true,
		}, nil
	default:
		return SyncTarget{}, fmt.Errorf("%w: source_type=%q", ErrInvalidParam, sType)
	}
}

// ValidateSourceType accepts only the two authoritative source types.
func ValidateSourceType(sType SourceType) error {
	switch sType {
	case SourceKBDocument, SourceArtifact:
		return nil
	default:
		return fmt.Errorf("%w: unsupported source_type %q", ErrInvalidParam, sType)
	}
}

// FAQItem is the normalized question/answer pair extracted from a
// chunk_type=faq chunk. FAQ JSON keys are question/answer; no model call is
// involved anywhere in the sync chain.
type FAQItem struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// AttachmentRef is the metadata-only view of one attachment. Byte upload is
// a later workstream, but whitelist/size validation happens here so a
// disallowed file can never reach the writer as a FormatReject success.
type AttachmentRef struct {
	Name      string `json:"name"`
	Ext       string `json:"ext"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256,omitempty"`
	SourceRef string `json:"source_ref,omitempty"`
}

// ContentSection is one deterministic section of a v2 payload.
type ContentSection struct {
	Type ContentType `json:"type"`
	// Markdown is the normalized section body (without the heading).
	Markdown string `json:"markdown"`
	// Hash is sha256 of the section Markdown.
	Hash string `json:"hash"`
	// Present is false when the source had no artifact for this section.
	Present bool `json:"present"`
	// Items is used by FAQ/attachment sections.
	Items []string `json:"items,omitempty"`
}

// ContentResult is the per-section outcome attached to a job/state row.
// result is never "skipped": absence is a state with result="".
type ContentResult struct {
	Type          ContentType `json:"content_type"`
	State         State       `json:"state"`
	Result        Result      `json:"result"`
	Reason        string      `json:"reason,omitempty"`
	ErrorCode     string      `json:"error_code,omitempty"`
	TargetEntryID string      `json:"target_entry_id,omitempty"`
	TargetHash    string      `json:"target_hash,omitempty"`
}

// RuntimeMode is the effective fake/real mode triple reported by status and
// mapping endpoints. effective=real only when both source and writer are real.
type RuntimeMode struct {
	SourceMode string `json:"source_mode"`
	WriterMode string `json:"writer_mode"`
	Effective  string `json:"effective"`
}

// PageKey is the tenant/kb/source business key. It is computed in Go with
// SHA-256 (never MD5) and is stable across API, job and audit records.
func PageKey(tenantID uint64, kbID string, sType SourceType, sourceID string) string {
	canonical := fmt.Sprintf("%d|%s|%s|%s", tenantID, kbID, string(sType), sourceID)
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

// ValidateTarget enforces the fixed target whitelist. Any deviation from the
// seeded space/parent is rejected with 40901 at the API boundary.
func ValidateTarget(t SyncTarget) error {
	switch t.MappingID {
	case KBDocumentMappingID:
		if t.SpaceID == FixedSpaceID && t.ParentEntryID == KBDocumentParentID {
			return nil
		}
	case ArtifactMappingID:
		if t.SpaceID == FixedSpaceID && t.ParentEntryID == ArtifactParentID {
			return nil
		}
	default:
		// New KB mappings are validated by the write API through
		// validateConfiguredTarget before persistence. The general domain
		// validator keeps the legacy fixed-target contract only.
		return fmt.Errorf("%w: mapping=%s", ErrTargetOutOfWhitelist, t.MappingID)
	}
	return fmt.Errorf("%w: mapping=%s space=%s parent=%s", ErrTargetOutOfWhitelist, t.MappingID, t.SpaceID, t.ParentEntryID)
}

// validateRuntimeTarget applies the strict fixed-id contract to legacy fixed
// mappings and the configured-target contract to newer KB-derived mappings.
// The space/parent whitelist is enforced in both branches.
func validateRuntimeTarget(t SyncTarget) error { return ValidateRuntimeTarget(t) }

// ValidateRuntimeTarget applies the strict fixed-id contract to legacy fixed
// mappings and the configured-target contract to newer KB-derived mappings.
// It is exported for writer adapters that perform the last line of defence
// immediately before a remote write.
func ValidateRuntimeTarget(t SyncTarget) error {
	switch t.MappingID {
	case KBDocumentMappingID, ArtifactMappingID, "":
		return ValidateTarget(t)
	default:
		return validateConfiguredTarget(t)
	}
}

// validateConfiguredTarget accepts the fixed test space/parent pair by default
// (preserving legacy whitelist tests), and allows any non-empty customer-configured
// Lexiang space_id / parent_entry_id when LEXIANG_SYNC_AUTO_BY_SENSITIVITY=true.
func validateConfiguredTarget(t SyncTarget) error {
	if AutoBySensitivityFromEnv() {
		if strings.TrimSpace(t.SpaceID) == "" || strings.TrimSpace(t.ParentEntryID) == "" {
			return fmt.Errorf("%w: space_id and parent_entry_id are required", ErrInvalidParam)
		}
		if t.SourceType != "" && t.SourceType != SourceKBDocument && t.SourceType != SourceArtifact {
			return fmt.Errorf("%w: unsupported source_type %q", ErrInvalidParam, t.SourceType)
		}
		return nil
	}
	if t.SpaceID != FixedSpaceID {
		return fmt.Errorf("%w: space=%s", ErrTargetOutOfWhitelist, t.SpaceID)
	}
	switch t.SourceType {
	case SourceKBDocument:
		if t.ParentEntryID == KBDocumentParentID {
			return nil
		}
	case SourceArtifact:
		if t.ParentEntryID == ArtifactParentID {
			return nil
		}
	case "":
		// Legacy fixed targets may omit source_type; the mapping_id check in
		// ValidateTarget keeps that path constrained to the two seeded rows.
		if t.ParentEntryID == KBDocumentParentID || t.ParentEntryID == ArtifactParentID {
			return nil
		}
	default:
		return fmt.Errorf("%w: unsupported source_type %q", ErrInvalidParam, t.SourceType)
	}
	return fmt.Errorf("%w: parent=%s", ErrTargetOutOfWhitelist, t.ParentEntryID)
}

// ValidateState rejects the deprecated running/success names and any state
// outside the authoritative eight.
func ValidateState(s State) error {
	switch s {
	case StatePending, StateSyncing, StateSynced, StateFailed, StateSkipped,
		StateBlocked, StateDenied, StateDead:
		return nil
	default:
		return fmt.Errorf("%w: invalid state %q", ErrInvalidParam, s)
	}
}

// ParseVersion parses a decimal int64 version string. Empty means "latest"
// and resolves to 0. Non-decimal values are rejected with 40001.
func ParseVersion(raw string) (int64, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: source_version must be a non-negative decimal int64, got %q", ErrInvalidParam, raw)
	}
	return n, nil
}

// FormatVersion renders a version as the decimal string persisted in DDL.
func FormatVersion(v int64) string { return strconv.FormatInt(v, 10) }

// CompareVersion compares two decimal version strings numerically. Invalid
// values fall back to lexicographic comparison so an operator can still
// diagnose a bad legacy row instead of silently treating it as equal.
func CompareVersion(a, b string) int {
	av, aerr := ParseVersion(a)
	bv, berr := ParseVersion(b)
	if aerr == nil && berr == nil {
		switch {
		case av < bv:
			return -1
		case av > bv:
			return 1
		default:
			return 0
		}
	}
	return strings.Compare(a, b)
}

// TriggerRequest is the POST /api/v1/sync/trigger body. A trigger addresses
// either one document (source_id) or a whole knowledge base (kb_id); at least
// one of them must be present. SourceVersion may be omitted; the fake
// SourceReader then resolves the latest version. The UI mapping page still
// sends the KB id in source_id, which the service expands when a mapping
// claims that KB (see ServiceImpl.Enqueue).
type TriggerRequest struct {
	SourceType    SourceType `json:"source_type" binding:"required"`
	SourceID      string     `json:"source_id,omitempty"`
	KBID          string     `json:"kb_id,omitempty"`
	SourceVersion string     `json:"source_version,omitempty"`
}

// StatusQuery is the GET /api/v1/sync/status query.
type StatusQuery struct {
	SourceType SourceType `form:"source_type" binding:"required"`
	SourceID   string     `form:"source_id" binding:"required"`
}

// MappingResult is the GET /sync/mapping projection. It exposes the effective
// target per source type plus the runtime mode; no credential ever appears.
type MappingResult struct {
	RuntimeMode RuntimeMode  `json:"runtime_mode"`
	Mappings    []SyncTarget `json:"mappings"`
	ModifiedAt  *time.Time   `json:"modified_at,omitempty"`
}

// TriggerResult is returned immediately after enqueue (before processing).
// A whole-KB trigger expands into many jobs: JobIDs/AcceptedCount carry the
// full set while JobID keeps the first one for backward compatibility.
type TriggerResult struct {
	Accepted      bool     `json:"accepted"`
	JobID         string   `json:"job_id"`
	JobIDs        []string `json:"job_ids,omitempty"`
	AcceptedCount int      `json:"accepted_count"`
	Dedup         bool     `json:"dedup"`
	State         State    `json:"state"`
	RequestID     string   `json:"request_id"`
}

// StatusResult is the terminal-state projection exposed by GET /sync/status.
type StatusResult struct {
	SourceType    SourceType `json:"source_type"`
	SourceID      string     `json:"source_id"`
	State         State      `json:"state"`
	SourceVersion string     `json:"source_version"`
	SourceHash    string     `json:"source_hash"`
	TargetHash    string     `json:"target_hash"`
	TargetEntryID string     `json:"target_entry_id"`
	Result        Result     `json:"result"`
	Decision      Decision   `json:"decision"`
	LastAuditID   *uint64    `json:"last_audit_id,omitempty"`
	LastSyncAt    *time.Time `json:"last_sync_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	Trigger       Trigger    `json:"trigger"`
	RequestID     string     `json:"request_id"`

	RuntimeMode     RuntimeMode     `json:"runtime_mode"`
	ContentResults  []ContentResult `json:"content_results,omitempty"`
	Partial         bool            `json:"partial,omitempty"`
	ContentRevision int             `json:"content_revision,omitempty"`
	PageKey         string          `json:"page_key,omitempty"`
	KBID            string          `json:"kb_id,omitempty"`
	ErrorCode       string          `json:"error_code,omitempty"`
}

// SourceRecord is a read-only view returned by a SourceReader, backed either
// by non-production fixtures or by real knowledge rows in real source mode.
type SourceRecord struct {
	SourceType SourceType
	SourceID   string
	Version    int64
	Title      string
	Body       string
	Metadata   map[string]any
	UpdatedAt  time.Time
	Controlled bool

	// v2 fields. Zero values mean the record is a legacy v1 record and must
	// keep the original single-body behaviour (no automatic overwrite).
	TenantID        uint64
	KBID            string
	Summary         string
	FAQs            []FAQItem
	AttachmentRefs  []AttachmentRef
	ContentRevision int
	Classification  string
}

// IsV2 reports whether a record carries the four-section source semantics.
func (r *SourceRecord) IsV2() bool {
	return r != nil && (r.KBID != "" || r.ContentRevision > 0 || len(r.FAQs) > 0 ||
		len(r.AttachmentRefs) > 0 || r.Classification != "")
}

// SyncPayload is the normalized, compliance-checked input to the writer.
// CompanyFrom is intentionally not part of this slice's persistence path.
type SyncPayload struct {
	SourceType SourceType
	SourceID   string
	SourceVer  int64
	Title      string
	Markdown   string
	References []string
	Meta       map[string]any
	Target     SyncTarget
	Policy     string

	// v2 fields. Sections are ordered body/summary/faq/attachment.
	PayloadVersion string
	TenantID       uint64
	KBID           string
	PageKey        string
	TargetEntryID  string
	Sections       []ContentSection
	ContentResults []ContentResult
	Classification string
}

// WriteResult is the writer's return value (fake and real adapters alike).
type WriteResult struct {
	EntryID    string
	Markdown   string
	TargetHash string
}

// PartialWriteError reports a create whose target entry really exists but
// whose body could not be confirmed written. EntryID is the authoritative
// remote id and must be persisted by Service.ProcessOne so a later replay can
// resume with UpdatePage instead of creating a duplicate entry. The error
// text never carries markdown, credentials or raw remote bodies.
type PartialWriteError struct {
	EntryID string
	Err     error
}

func (e *PartialWriteError) Error() string {
	if e == nil {
		return "lexiangsync: partial write"
	}
	if e.Err == nil {
		return "lexiangsync: partial write entry=" + e.EntryID
	}
	return "lexiangsync: partial write entry=" + e.EntryID + ": " + e.Err.Error()
}

func (e *PartialWriteError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// NewPartialWriteError wraps a writer failure with the confirmed entry id.
func NewPartialWriteError(entryID string, err error) error {
	return &PartialWriteError{EntryID: entryID, Err: err}
}

// AsPartialWriteError extracts the confirmed entry id from a writer error.
func AsPartialWriteError(err error) (*PartialWriteError, bool) {
	var partial *PartialWriteError
	if errors.As(err, &partial) && partial != nil && partial.EntryID != "" {
		return partial, true
	}
	return nil, false
}

// AuditRecord is the sink-agnostic audit payload; the GORM sink maps it into
// the existing audit_logs.details JSON.
type AuditRecord struct {
	SourceType SourceType
	SourceID   string
	TargetType string
	TargetID   string
	Action     string
	Decision   Decision
	Result     Result
	Reason     string
	State      State
	Trigger    Trigger
	RequestID  string
	AuditID    *uint64
	AlertID    string
	Details    map[string]any
	CreatedAt  time.Time

	// Status is the WAL lifecycle of the audit row: pending/committed/aborted.
	// Watermark is the before-hash of an overwrite; deny rows never carry it.
	Status                string
	Watermark             string
	CredentialFingerprint string
	TenantID              uint64
}

// SyncState mirrors the authoritative sync_state row shape.
type SyncState struct {
	ID             uint64
	SourceType     SourceType
	SourceID       string
	MappingID      string
	SourceVersion  string
	SourceHash     string
	TargetHash     string
	TargetSpaceID  string
	TargetParentID string
	TargetEntryID  string
	State          State
	Trigger        Trigger
	ConflictPolicy string
	Result         Result
	Decision       Decision
	LastError      string
	LastAuditID    *uint64
	LastSyncAt     *time.Time
	RowVersion     int64
	RetryCount     int
	AttemptCount   int
	CreatedAt      time.Time
	UpdatedAt      time.Time

	ContentResults  []ContentResult `gorm:"-"`
	Partial         bool            `gorm:"-"`
	PageKey         string          `gorm:"-"`
	KBID            string          `gorm:"-"`
	ErrorCode       string          `gorm:"-"`
	OverwriteBefore string          `gorm:"-"`
	OverwriteAfter  string          `gorm:"-"`
	LastCheckedAt   *time.Time      `gorm:"-"`
}

// SyncJob mirrors the authoritative sync_job row shape.
type SyncJob struct {
	ID            uint64
	JobID         string
	SourceType    SourceType
	SourceID      string
	MappingID     string
	SourceVersion string
	Action        string
	Trigger       Trigger
	State         State
	Result        Result
	Decision      Decision
	Attempt       int
	RetryCount    int
	SourceHash    string
	TargetHash    string
	TargetEntryID string
	LastError     string
	ErrorCode     string
	RequestID     string
	CostMS        int64
	RowVersion    int64
	CreatedAt     time.Time
	FinishedAt    *time.Time

	ContentResults []ContentResult `gorm:"-"`
	Partial        bool            `gorm:"-"`
	PageKey        string          `gorm:"-"`
	KBID           string          `gorm:"-"`
}
