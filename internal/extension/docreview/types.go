// Package docreview implements the document lifecycle state machine
// (SPEC-DG-01 §6.1) and controlled-version filtering (SPEC-DG-02, T-23/T-24).
//
// Additive-only: independent doc_lifecycle table (migration 000144), no
// upstream knowledges changes; wired into retrieval/guard via LifecycleRule.
package docreview

import "time"

// Status values from SPEC §6.1.
const (
	StatusDraft      = "draft"
	StatusInReview   = "in_review"
	StatusPublished  = "published"
	StatusSuperseded = "superseded"
	StatusExpired    = "expired"
	StatusArchived   = "archived"
)

// LifecycleRow is one document's lifecycle record.
type LifecycleRow struct {
	ID              string     `json:"id"`
	KnowledgeID     string     `json:"knowledge_id"`
	KnowledgeBaseID string     `json:"knowledge_base_id"`
	TenantID        uint64     `json:"tenant_id"`
	DocNo           string     `json:"doc_no"`
	DocVersion      string     `json:"doc_version"`
	Status          string     `json:"status"`
	OwnerDeptID     *int64     `json:"owner_dept_id,omitempty"`
	EffectiveFrom   *time.Time `json:"effective_from,omitempty"`
	EffectiveTo     *time.Time `json:"effective_to,omitempty"`
	SupersedesID    string     `json:"supersedes_id,omitempty"`
	ReviewedBy      string     `json:"reviewed_by,omitempty"`
	ReviewedAt      *time.Time `json:"reviewed_at,omitempty"`
	RejectReason    string     `json:"reject_reason,omitempty"`
	DeactivateReason string    `json:"deactivate_reason,omitempty"`
	PublishedAt     *time.Time `json:"published_at,omitempty"`
}

// Transition events (SPEC §6.1 table).
const (
	EventSubmitReview  = "submit_review"
	EventReject        = "reject"
	EventApprove       = "approve"
	EventExpire        = "expire"
	EventDeactivate    = "deactivate"
	EventNewVersion    = "new_version"
	EventArchive       = "archive"
)

// TransitionRequest carries the event and the guard-condition data.
type TransitionRequest struct {
	KnowledgeID  string
	Event        string
	ActorID      string
	ActorDeptIDs []int64
	// Approve guards
	EffectiveFrom *time.Time
	// Reject / deactivate guards
	Reason string
	// New-version link
	SupersedesKnowledgeID string
}
