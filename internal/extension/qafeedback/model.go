// Package qafeedback 实现问答点赞/点踩反馈闭环、企微快捷纠偏登记与坏例一键沉淀 FAQ 台账。
package qafeedback

import "time"

const (
	RatingUp   = "up"
	RatingDown = "down"

	StatusOpen        = "open"
	StatusPositive    = "positive"
	StatusResolvedFAQ = "resolved_faq"
	StatusIgnored     = "ignored"

	ChannelWeb     = "web"
	ChannelWecom   = "wecom"
	ChannelOpenAPI = "openapi"
)

// FeedbackRecord 对应 qa_feedback_records 表，记录每条问答评价及后续知识补齐闭环状态。
type FeedbackRecord struct {
	ID                  string     `gorm:"column:id;primaryKey" json:"id"`
	TenantID            uint64     `gorm:"column:tenant_id" json:"tenant_id"`
	SessionID           string     `gorm:"column:session_id" json:"session_id"`
	MessageID           string     `gorm:"column:message_id" json:"message_id"`
	RequestID           string     `gorm:"column:request_id" json:"request_id"`
	UserID              string     `gorm:"column:user_id" json:"user_id"`
	UserName            string     `gorm:"column:user_name" json:"user_name"`
	Channel             string     `gorm:"column:channel" json:"channel"`
	Rating              string     `gorm:"column:rating" json:"rating"`
	ReasonCategory      string     `gorm:"column:reason_category" json:"reason_category"`
	Comment             string     `gorm:"column:comment" json:"comment"`
	QueryText           string     `gorm:"column:query_text" json:"query_text"`
	AnswerText          string     `gorm:"column:answer_text" json:"answer_text"`
	KnowledgeBaseID     string     `gorm:"column:knowledge_base_id" json:"knowledge_base_id"`
	Status              string     `gorm:"column:status" json:"status"`
	ResolvedKnowledgeID string     `gorm:"column:resolved_knowledge_id" json:"resolved_knowledge_id"`
	ResolvedBy          string     `gorm:"column:resolved_by" json:"resolved_by"`
	ResolvedAt          *time.Time `gorm:"column:resolved_at" json:"resolved_at,omitempty"`
	CreatedAt           time.Time  `gorm:"column:created_at" json:"created_at"`
	UpdatedAt           time.Time  `gorm:"column:updated_at" json:"updated_at"`
}

func (FeedbackRecord) TableName() string { return "qa_feedback_records" }

// SubmitRequest 前端或企微提交点赞/点踩请求体。
type SubmitRequest struct {
	SessionID       string `json:"session_id"`
	MessageID       string `json:"message_id"`
	RequestID       string `json:"request_id"`
	Rating          string `json:"rating"`          // up | down
	ReasonCategory  string `json:"reason_category"` // inaccurate | missing_knowledge | outdated | irrelevant | permission_issue | other
	Comment         string `json:"comment"`
	QueryText       string `json:"query_text"`
	AnswerText      string `json:"answer_text"`
	KnowledgeBaseID string `json:"knowledge_base_id"`
	Channel         string `json:"channel"`
}

// SummaryStats 反馈满意度与知识盲区统计概览。
type SummaryStats struct {
	TotalCount       int64   `json:"total_count"`
	UpCount          int64   `json:"up_count"`
	DownCount        int64   `json:"down_count"`
	SatisfactionRate float64 `json:"satisfaction_rate"`
	OpenGapCount     int64   `json:"open_gap_count"`
	ResolvedFAQCount int64   `json:"resolved_faq_count"`
}

// ResolveFAQRequest 管理员将坏例一键沉淀为知识库 FAQ 文档的请求体。
type ResolveFAQRequest struct {
	TargetKBID string `json:"target_kb_id"`
	Question   string `json:"question"`
	Answer     string `json:"answer"`
	Title      string `json:"title"`
}

// UpdateStatusRequest 更新坏例处置状态（ignored / open）。
type UpdateStatusRequest struct {
	Status string `json:"status"`
}
