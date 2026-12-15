// Package wecomsync 实现企微会议纪要与微盘文档自动同步可插拔插件（extension.wecom_workspace）。
//
// 数据安全与治理原则：
//   - 通过容器化 wecom-cli Sidecar（Bearer 鉴权）拉取企微会议纪要/转写原文与微盘受支持文档；
//   - 基于 (tenant_id, source_type, external_id) + SHA-256 content_hash 实现真幂等增量同步；
//   - 入库后自动落盘 doc_lifecycle.sensitivity_level 与 owner_dept_id，确保 Stage 1 部门权限守卫与 Stage 2 混合路由生效。
package wecomsync

import (
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	SourceTypeMeeting = "meeting"
	SourceTypeWeDrive = "wedrive"
	SourceTypeWemeet  = "wemeet"

	ItemStatusSynced = "synced"
	ItemStatusFailed = "failed"

	channelWecomWorkspace          = "wecom-workspace"
	defaultFailedParseHealCooldown = 15 * time.Minute
)

// SyncConfig 定义单个企微会议或微盘目录的自动同步策略。
type SyncConfig struct {
	ID                  string                 `json:"id" gorm:"column:id;primaryKey;size:36"`
	TenantID            uint64                 `json:"tenant_id" gorm:"column:tenant_id;index"`
	Name                string                 `json:"name" gorm:"column:name;size:128"`
	SourceType          string                 `json:"source_type" gorm:"column:source_type;size:24"`
	TargetKBID          string                 `json:"target_kb_id" gorm:"column:target_kb_id;size:64"`
	SensitivityLevel    types.SensitivityLevel `json:"sensitivity_level" gorm:"column:sensitivity_level;size:16"`
	OwnerDeptID         *int64                 `json:"owner_dept_id,omitempty" gorm:"column:owner_dept_id"`
	SpaceID             string                 `json:"space_id,omitempty" gorm:"column:space_id;size:128"`
	FolderID            string                 `json:"folder_id,omitempty" gorm:"column:folder_id;size:128"`
	LookbackHours       int                    `json:"lookback_hours" gorm:"column:lookback_hours"`
	SyncIntervalMinutes int                    `json:"sync_interval_minutes" gorm:"column:sync_interval_minutes"`
	Enabled             bool                   `json:"enabled" gorm:"column:enabled"`
	LastSyncAt          *time.Time             `json:"last_sync_at,omitempty" gorm:"column:last_sync_at"`
	LastSyncStatus      string                 `json:"last_sync_status,omitempty" gorm:"column:last_sync_status;size:32"`
	LastSyncMessage     string                 `json:"last_sync_message,omitempty" gorm:"column:last_sync_message;type:text"`
	UpdatedBy           string                 `json:"updated_by,omitempty" gorm:"column:updated_by;size:64"`
	CreatedAt           time.Time              `json:"created_at" gorm:"column:created_at"`
	UpdatedAt           time.Time              `json:"updated_at" gorm:"column:updated_at"`
}

func (SyncConfig) TableName() string { return "wecom_workspace_sync_configs" }

// SyncItem 记录单篇会议纪要或微盘文件的幂等同步台账。
type SyncItem struct {
	ID           string    `json:"id" gorm:"column:id;primaryKey;size:36"`
	TenantID     uint64    `json:"tenant_id" gorm:"column:tenant_id;uniqueIndex:idx_wecom_ws_sync_item_unique,priority:1;index"`
	ConfigID     string    `json:"config_id" gorm:"column:config_id;size:36;index"`
	SourceType   string    `json:"source_type" gorm:"column:source_type;size:24;uniqueIndex:idx_wecom_ws_sync_item_unique,priority:2"`
	ExternalID   string    `json:"external_id" gorm:"column:external_id;size:255;uniqueIndex:idx_wecom_ws_sync_item_unique,priority:3"`
	Title        string    `json:"title" gorm:"column:title;size:255"`
	ContentHash  string    `json:"content_hash" gorm:"column:content_hash;size:64"`
	KnowledgeID  string    `json:"knowledge_id" gorm:"column:knowledge_id;size:64"`
	TargetKBID   string    `json:"target_kb_id" gorm:"column:target_kb_id;size:64"`
	Status       string    `json:"status" gorm:"column:status;size:24"`
	ErrorMessage string    `json:"error_message,omitempty" gorm:"column:error_message;type:text"`
	SyncedAt     time.Time `json:"synced_at" gorm:"column:synced_at"`
	// ParseStatus / ParseError 为关联知识库文档的实时解析态（仅查询展示，不落 SyncItem 表）。
	ParseStatus string `json:"parse_status,omitempty" gorm:"-"`
	ParseError  string `json:"parse_error,omitempty" gorm:"-"`
}

func (SyncItem) TableName() string { return "wecom_workspace_sync_items" }

// WorkspaceDocument 是 Provider 返回的标准化会议纪要或微盘文件载荷。
type WorkspaceDocument struct {
	ExternalID string            `json:"external_id"`
	SourceType string            `json:"source_type"`
	Title      string            `json:"title"`
	FileName   string            `json:"file_name"`
	Content    []byte            `json:"-"`
	Text       string            `json:"text,omitempty"`
	ContentB64 string            `json:"content_base64,omitempty"`
	UpdatedAt  string            `json:"updated_at,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

// SyncResult 汇总单次同步执行结果。
type SyncResult struct {
	ConfigID string `json:"config_id"`
	Fetched  int    `json:"fetched"`
	Created  int    `json:"created"`
	Updated  int    `json:"updated"`
	Skipped  int    `json:"skipped"`
	Failed   int    `json:"failed"`
}

// UpsertConfigRequest 创建或更新同步策略的 HTTP 请求体。
type UpsertConfigRequest struct {
	ID                  string `json:"id"`
	Name                string `json:"name" binding:"required"`
	SourceType          string `json:"source_type" binding:"required"`
	TargetKBID          string `json:"target_kb_id" binding:"required"`
	SensitivityLevel    string `json:"sensitivity_level"`
	OwnerDeptID         *int64 `json:"owner_dept_id"`
	SpaceID             string `json:"space_id"`
	FolderID            string `json:"folder_id"`
	LookbackHours       int    `json:"lookback_hours"`
	SyncIntervalMinutes int    `json:"sync_interval_minutes"`
	Enabled             *bool  `json:"enabled"`
}
