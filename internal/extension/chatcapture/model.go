// Package chatcapture implements the enterprise group-chat knowledge capture
// pipeline supporting both text and ASR-transcribed voice messages, with
// per-group configurable capture modes (summary / per_message / both) and
// hybrid sensitivity routing integration (Stage 3).
package chatcapture

import (
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	// DefaultKnowledgeBaseID 仅保留作向后兼容常量（不再在生产强制锁死）。
	DefaultKnowledgeBaseID = "9c39eb00-646b-4fd3-9ce0-dd8500aaddd9"
	DefaultTenantID        uint64 = 10000

	CandidatePending  CandidateStatus = "pending"
	CandidateApproved CandidateStatus = "approved"
	CandidateRejected CandidateStatus = "rejected"
	CandidateBlocked  CandidateStatus = "blocked"

	MessageText  MessageType = "text"
	MessageVoice MessageType = "voice"
	MessageFile  MessageType = "file"
	MessageImage MessageType = "image"

	RecordKindMessage = "message"
	RecordKindSummary = "summary"

	CaptureModeSummary    = "summary"
	CaptureModePerMessage = "per_message"
	CaptureModeBoth       = "both"

	PublishModeManual = "manual_review"
	PublishModeAuto   = "auto_publish"

	PeriodDaily   = "daily"
	PeriodWeekly  = "weekly"
	PeriodMonthly = "monthly"

	DecisionApprove                = "approve"
	DecisionReject                 = "reject"
	defaultFailedParseHealCooldown = 15 * time.Minute
	DefaultMinImageBytes           = 15360 // 默认过滤 < 15KB 的小表情包/装饰图标
)

type CandidateStatus string
type MessageType string

func (Candidate) TableName() string       { return "chat_capture_candidates" }
func (Cursor) TableName() string          { return "chat_capture_cursors" }
func (GroupConfig) TableName() string     { return "chat_capture_group_config" }
func (PeriodArchive) TableName() string   { return "chat_capture_period_archives" }
func (SavedAttachment) TableName() string { return "chat_capture_saved_attachments" }

// SavedAttachment 记录已转存进知识库的群聊图片或文件，保证定时轮询与手动保存严格幂等去重。
type SavedAttachment struct {
	ID            string    `json:"id" gorm:"column:id;primaryKey;size:36"`
	TenantID      uint64    `json:"tenant_id" gorm:"column:tenant_id;uniqueIndex:idx_cc_saved_att_msg,priority:1;index:idx_cc_saved_att_kb_hash,priority:1"`
	ChatID        string    `json:"chat_id" gorm:"column:chat_id;size:128;uniqueIndex:idx_cc_saved_att_msg,priority:2"`
	MsgID         string    `json:"msgid" gorm:"column:msgid;size:128;uniqueIndex:idx_cc_saved_att_msg,priority:3"`
	MediaKind     string    `json:"media_kind" gorm:"column:media_kind;size:16"`
	FileName      string    `json:"file_name" gorm:"column:file_name;size:255;uniqueIndex:idx_cc_saved_att_msg,priority:4"`
	ContentSHA256 string    `json:"content_sha256" gorm:"column:content_sha256;size:64;index:idx_cc_saved_att_kb_hash,priority:3"`
	SizeBytes     int64     `json:"size_bytes" gorm:"column:size_bytes"`
	TargetKBID    string    `json:"target_kb_id" gorm:"column:target_kb_id;size:64;index:idx_cc_saved_att_kb_hash,priority:2"`
	FolderPath    string    `json:"folder_path" gorm:"column:folder_path;size:255"`
	KnowledgeID   string    `json:"knowledge_id" gorm:"column:knowledge_id;size:64"`
	SavedBy       string    `json:"saved_by" gorm:"column:saved_by;size:128"`
	CreatedAt     time.Time `json:"created_at" gorm:"column:created_at"`
}

// PeriodArchive 记录每个群按自然日/自然周/自然月的唯一归档映射，用于免审核幂等覆盖更新。
type PeriodArchive struct {
	ID              string    `json:"id" gorm:"column:id;primaryKey;size:36"`
	TenantID        uint64    `json:"tenant_id" gorm:"column:tenant_id;uniqueIndex:idx_chat_capture_period_unique,priority:1"`
	ChatID          string    `json:"chat_id" gorm:"column:chat_id;size:128;uniqueIndex:idx_chat_capture_period_unique,priority:2"`
	GroupName       string    `json:"group_name" gorm:"column:group_name;size:255"`
	PeriodType      string    `json:"period_type" gorm:"column:period_type;size:16;uniqueIndex:idx_chat_capture_period_unique,priority:3"`
	PeriodKey       string    `json:"period_key" gorm:"column:period_key;size:32;uniqueIndex:idx_chat_capture_period_unique,priority:4"`
	TargetKBID      string    `json:"target_kb_id" gorm:"column:target_kb_id;size:64"`
	KnowledgeID     string    `json:"knowledge_id" gorm:"column:knowledge_id;size:64"`
	ContentHash     string    `json:"content_hash" gorm:"column:content_hash;size:64"`
	SummaryMarkdown string    `json:"summary_markdown" gorm:"column:summary_markdown;type:text"`
	SourceCount     int       `json:"source_count" gorm:"column:source_count"`
	UpdatedAt       time.Time `json:"updated_at" gorm:"column:updated_at"`
	// ParseStatus / ParseError 为关联知识库文档的实时解析态（仅查询展示，不落归档表）。
	ParseStatus string `json:"parse_status,omitempty" gorm:"-"`
	ParseError  string `json:"parse_error,omitempty" gorm:"-"`
}

// RollupRequest 触发指定群的日/周/月分层归档刷新请求。
type RollupRequest struct {
	Days int `json:"days"`
}

// RollupResult 返回一次分层归档刷新的统计结果。
type RollupResult struct {
	ChatID         string   `json:"chat_id"`
	GroupName      string   `json:"group_name"`
	DailyUpdated   int      `json:"daily_updated"`
	WeeklyUpdated  int      `json:"weekly_updated"`
	MonthlyUpdated int      `json:"monthly_updated"`
	Skipped        int      `json:"skipped"`
	Titles         []string `json:"titles,omitempty"`
}

// GroupConfig 定义单个群聊的沉淀策略与目标知识库。
type GroupConfig struct {
	ChatID               string                 `json:"chat_id" gorm:"column:chat_id;primaryKey;size:128"`
	TenantID             uint64                 `json:"tenant_id" gorm:"column:tenant_id;index"`
	GroupName            string                 `json:"group_name" gorm:"column:group_name;size:255"`
	TargetKBID           string                 `json:"target_kb_id" gorm:"column:target_kb_id;size:64"`
	SensitivityLevel     types.SensitivityLevel `json:"sensitivity_level" gorm:"column:sensitivity_level;size:16"`
	CaptureMode          string                 `json:"capture_mode" gorm:"column:capture_mode;size:24"`
	PublishMode          string                 `json:"publish_mode" gorm:"column:publish_mode;size:24"`
	SummaryWindowMinutes int                    `json:"summary_window_minutes" gorm:"column:summary_window_minutes"`
	AutoSaveImages       bool                   `json:"auto_save_images" gorm:"column:auto_save_images;default:false"`
	AutoSaveFiles        bool                   `json:"auto_save_files" gorm:"column:auto_save_files;default:false"`
	MinImageBytes        int                    `json:"min_image_bytes" gorm:"column:min_image_bytes;default:15360"`
	Enabled              bool                   `json:"enabled" gorm:"column:enabled"`
	UpdatedBy            string                 `json:"updated_by" gorm:"column:updated_by;size:64"`
	UpdatedAt            time.Time              `json:"updated_at" gorm:"column:updated_at"`
}

// Candidate is the reviewable projection of one chat message or window summary.
type Candidate struct {
	ID               string                 `json:"id" gorm:"column:id;primaryKey;size:36"`
	TenantID         uint64                 `json:"-" gorm:"column:tenant_id;index;uniqueIndex:idx_chat_capture_msg,priority:1"`
	GroupID          string                 `json:"group_id" gorm:"column:group_id;size:128;index;uniqueIndex:idx_chat_capture_msg,priority:2"`
	MsgID            string                 `json:"msgid" gorm:"column:msgid;size:128;index;uniqueIndex:idx_chat_capture_msg,priority:3"`
	Sender           string                 `json:"sender" gorm:"column:sender;size:128"`
	MessageType      MessageType            `json:"message_type" gorm:"column:message_type;size:16"`
	RecordKind       string                 `json:"record_kind" gorm:"column:record_kind;size:24;default:message"`
	SensitivityLevel types.SensitivityLevel `json:"sensitivity_level" gorm:"column:sensitivity_level;size:16;default:SENSITIVE"`
	Text             string                 `json:"text" gorm:"column:text;type:text"`
	ASRText          string                 `json:"asr_text" gorm:"column:asr_text;type:text"`
	Status           CandidateStatus        `json:"status" gorm:"column:status;size:16;index"`
	Blocked          bool                   `json:"blocked" gorm:"column:blocked"`
	Reason           string                 `json:"reason,omitempty" gorm:"column:reason;type:text"`
	Reviewer         string                 `json:"reviewer,omitempty" gorm:"column:reviewer;size:128"`
	TargetKBID       string                 `json:"target_kb_id,omitempty" gorm:"column:target_kb_id;size:64"`
	CreatedAt        time.Time              `json:"created_at" gorm:"column:created_at"`
	UpdatedAt        time.Time              `json:"updated_at" gorm:"column:updated_at"`
}

// Cursor records the last processed position of a group.
type Cursor struct {
	TenantID  uint64    `json:"-" gorm:"column:tenant_id;primaryKey"`
	GroupID   string    `json:"group_id" gorm:"column:group_id;primaryKey;size:128"`
	LastSeq   int64     `json:"last_seq" gorm:"column:last_seq"`
	UpdatedAt time.Time `json:"updated_at" gorm:"column:updated_at"`
}

// ImportRequest triggers a bounded manual import.
type ImportRequest struct {
	GroupID     string `json:"group_id" binding:"required"`
	Hours       int    `json:"hours"`
	KBID        string `json:"kb_id,omitempty"`
	CaptureMode string `json:"capture_mode,omitempty"`
}

// ReviewRequest approves or rejects selected candidates.
// Reviewer 由服务端从登录态强制填充，客户端传入将被忽略。
type ReviewRequest struct {
	CandidateIDs []string `json:"candidate_ids" binding:"required,min=1"`
	Decision     string   `json:"decision" binding:"required,oneof=approve reject"`
	Reviewer     string   `json:"reviewer,omitempty"`
	Reason       string   `json:"reason,omitempty"`
}

// UpsertGroupConfigRequest 创建或更新群沉淀策略。
type UpsertGroupConfigRequest struct {
	ChatID               string `json:"chat_id" binding:"required"`
	GroupName            string `json:"group_name"`
	TargetKBID           string `json:"target_kb_id" binding:"required"`
	SensitivityLevel     string `json:"sensitivity_level"`
	CaptureMode          string `json:"capture_mode"`
	PublishMode          string `json:"publish_mode"`
	SummaryWindowMinutes int    `json:"summary_window_minutes"`
	AutoSaveImages       *bool  `json:"auto_save_images"`
	AutoSaveFiles        *bool  `json:"auto_save_files"`
	MinImageBytes        *int   `json:"min_image_bytes"`
	Enabled              *bool  `json:"enabled"`
}
