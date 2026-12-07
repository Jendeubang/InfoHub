// Package lexiangsync implements the minimal WeKnora -> Lexiang one-way sync
// slice. It stays inside one cohesive extension package: domain models and
// ports are defined here, and both the fixture-backed and the real GORM-backed
// SourceReader are injected by the container. The real reader reads only from
// an explicit knowledge whitelist and tenant; no credentials are ever logged.
package lexiangsync

import (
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
	FixedSpaceID          = "5b0cd5742a304abf8a93c8c6b3b04d75"
	KBDocumentParentID    = "a378704bfd224be78ebe84621a15b9a5"
	ArtifactParentID      = "3dcf76f7dda841febcf7c7fed5844ffc"
	KBDocumentMappingID   = "kb_document_fixed"
	ArtifactMappingID     = "message_artifact_fixed"
	FixedConflictPolicy   = "overwrite"
	ChecksumAlgorithm     = "sha256"
	PayloadVersion        = "v1"
	AuditTargetType       = "lexiang_entry"
	ComplianceLabelPublic = "public"
	ControlLabelKey       = "control_label"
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
)

// SyncTarget is the fixed destination of a source type.
type SyncTarget struct {
	MappingID     string `json:"mapping_id"`
	SpaceID       string `json:"space_id"`
	ParentEntryID string `json:"parent_entry_id"`
}

// FixedTarget returns the frozen target for a validated source type.
func FixedTarget(sType SourceType) (SyncTarget, error) {
	switch sType {
	case SourceKBDocument:
		return SyncTarget{KBDocumentMappingID, FixedSpaceID, KBDocumentParentID}, nil
	case SourceArtifact:
		return SyncTarget{ArtifactMappingID, FixedSpaceID, ArtifactParentID}, nil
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
	}
	return fmt.Errorf("%w: mapping=%s space=%s parent=%s", ErrTargetOutOfWhitelist, t.MappingID, t.SpaceID, t.ParentEntryID)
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

// TriggerRequest is the POST /api/v1/sync/trigger body. SourceVersion may be
// omitted; the fake SourceReader then resolves the latest version.
type TriggerRequest struct {
	SourceType    SourceType `json:"source_type" binding:"required"`
	SourceID      string     `json:"source_id" binding:"required"`
	SourceVersion string     `json:"source_version,omitempty"`
}

// StatusQuery is the GET /api/v1/sync/status query.
type StatusQuery struct {
	SourceType SourceType `form:"source_type" binding:"required"`
	SourceID   string     `form:"source_id" binding:"required"`
}

// TriggerResult is returned immediately after enqueue (before processing).
type TriggerResult struct {
	Accepted  bool   `json:"accepted"`
	JobID     string `json:"job_id"`
	Dedup     bool   `json:"dedup"`
	State     State  `json:"state"`
	RequestID string `json:"request_id"`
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
}
