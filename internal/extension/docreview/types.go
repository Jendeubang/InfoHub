// Package docreview 实现文档生命周期状态机
// （SPEC-DG-01 §6.1）与受控版本过滤（SPEC-DG-02，T-23/T-24）。
// 
// 纯增量实现：独立的 doc_lifecycle 表（迁移 000144），不改动
// 上游 knowledges 表；通过 LifecycleRule 接入 retrieval/guard。
package docreview

import "time"

// 状态取值来自 SPEC §6.1。
const (
	StatusDraft      = "draft"
	StatusInReview   = "in_review"
	StatusPublished  = "published"
	StatusSuperseded = "superseded"
	StatusExpired    = "expired"
	StatusArchived   = "archived"
)

// LifecycleRow 是单篇文档的生命周期记录。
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
	DeactivateReason string     `json:"deactivate_reason,omitempty"`
	PublishedAt      *time.Time `json:"published_at,omitempty"`
	// Title / FileName / FileType / KBName / FolderPath 由 knowledges & knowledge_bases 表关联带出。
	Title      string `json:"title,omitempty"`
	FileName   string `json:"file_name,omitempty"`
	FileType   string `json:"file_type,omitempty"`
	KBName     string `json:"kb_name,omitempty"`
	FolderPath string `json:"folder_path,omitempty"`
	// 第 4 步增强：知识 Owner（具体企微责任人）、归口部门名、以及检索拦截显性证明字段。
	OwnerDeptName        string `json:"owner_dept_name,omitempty"`
	OwnerWecomUserID     string `json:"owner_wecom_userid,omitempty"`
	OwnerName            string `json:"owner_name,omitempty"`
	Retrievable          bool   `json:"retrievable"`
	RetrievalStatusLabel string `json:"retrieval_status_label,omitempty"`
}

// 状态转换事件（SPEC §6.1 表格）。
const (
	EventSubmitReview  = "submit_review"
	EventReject        = "reject"
	EventApprove       = "approve"
	EventExpire        = "expire"
	EventDeactivate    = "deactivate"
	EventNewVersion    = "new_version"
	EventArchive       = "archive"
)

// TransitionRequest 携带事件及守卫条件所需的数据。
type TransitionRequest struct {
	KnowledgeID  string
	Event        string
	ActorID      string
	ActorDeptIDs []int64
	// 批准发布的守卫条件
	EffectiveFrom *time.Time
	// 驳回 / 停用的守卫条件
	Reason string
	// 新版本关联
	SupersedesKnowledgeID string
}
