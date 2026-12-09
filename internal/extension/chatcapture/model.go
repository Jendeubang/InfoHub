// Package chatcapture implements the operator-controlled path that turns
// whitelisted WeCom group chat messages into reviewable knowledge candidates.
//
// This package is deliberately additive (ADR-006): it only depends on narrow
// ports and is wired from the container/router registration points.
package chatcapture

import (
	"time"
)

const (
	// DefaultKnowledgeBaseID is the team-level KB reserved for QA chat capture.
	// The operator explicitly created it for non-controlled test groups.
	DefaultKnowledgeBaseID = "9c39eb00-646b-4fd3-9ce0-dd8500aaddd9"
	// DefaultTenantID matches the workspace where the KB was created.
	DefaultTenantID uint64 = 10000

	CandidatePending  CandidateStatus = "pending"
	CandidateApproved CandidateStatus = "approved"
	CandidateRejected CandidateStatus = "rejected"
	CandidateBlocked  CandidateStatus = "blocked"

	MessageText  MessageType = "text"
	MessageVoice MessageType = "voice"

	DecisionApprove = "approve"
	DecisionReject  = "reject"
)

type CandidateStatus string
type MessageType string

func (Candidate) TableName() string { return "chat_capture_candidates" }
func (Cursor) TableName() string    { return "chat_capture_cursors" }

// Candidate is the reviewable projection of one chat message.
type Candidate struct {
	ID          string          `json:"id" gorm:"column:id;primaryKey;size:36"`
	TenantID    uint64          `json:"-" gorm:"column:tenant_id;index;uniqueIndex:idx_chat_capture_msg,priority:1"`
	GroupID     string          `json:"group_id" gorm:"column:group_id;size:128;index;uniqueIndex:idx_chat_capture_msg,priority:2"`
	MsgID       string          `json:"msgid" gorm:"column:msgid;size:128;index;uniqueIndex:idx_chat_capture_msg,priority:3"`
	Sender      string          `json:"sender" gorm:"column:sender;size:128"`
	MessageType MessageType     `json:"message_type" gorm:"column:message_type;size:16"`
	Text        string          `json:"text" gorm:"column:text;type:text"`
	ASRText     string          `json:"asr_text" gorm:"column:asr_text;type:text"`
	Status      CandidateStatus `json:"status" gorm:"column:status;size:16;index"`
	Blocked     bool            `json:"blocked" gorm:"column:blocked"`
	Reason      string          `json:"reason,omitempty" gorm:"column:reason;type:text"`
	Reviewer    string          `json:"reviewer,omitempty" gorm:"column:reviewer;size:128"`
	TargetKBID  string          `json:"target_kb_id,omitempty" gorm:"column:target_kb_id;size:36"`
	CreatedAt   time.Time       `json:"created_at" gorm:"column:created_at"`
	UpdatedAt   time.Time       `json:"updated_at" gorm:"column:updated_at"`
}

// Cursor records the last processed position of a group. The MVP uses an
// insertion sequence; a future archive-SDK adapter can reuse it as msg seq.
type Cursor struct {
	TenantID  uint64    `json:"-" gorm:"column:tenant_id;primaryKey"`
	GroupID   string    `json:"group_id" gorm:"column:group_id;primaryKey;size:128"`
	LastSeq   int64     `json:"last_seq" gorm:"column:last_seq"`
	UpdatedAt time.Time `json:"updated_at" gorm:"column:updated_at"`
}

// ImportRequest triggers a bounded manual import.
type ImportRequest struct {
	GroupID string `json:"group_id" binding:"required"`
	Hours   int    `json:"hours"`
	KBID    string `json:"kb_id,omitempty"`
}

// ReviewRequest approves or rejects selected candidates.
type ReviewRequest struct {
	CandidateIDs []string `json:"candidate_ids" binding:"required,min=1"`
	Decision     string   `json:"decision" binding:"required,oneof=approve reject"`
	Reviewer     string   `json:"reviewer" binding:"required"`
	Reason       string   `json:"reason,omitempty"`
}
