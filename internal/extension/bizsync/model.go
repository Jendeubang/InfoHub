// Package bizsync 提供面向 ERP / MES / CRM / 经营系统的通用业务数据源连接器，
// 支持只读 PostgreSQL / MySQL 查询与 REST HTTP API 定时增量拉取、模板化入湖及接入流水重放。
package bizsync

import "time"

const (
	ConnectorTypePostgres = "sql_postgres"
	ConnectorTypeMySQL    = "sql_mysql"
	ConnectorTypeHTTPAPI  = "http_api"

	AuthTypeNone         = "none"
	AuthTypeBearer       = "bearer"
	AuthTypeAPIKeyHeader = "api_key_header"
	AuthTypeBasic        = "basic"

	DefaultMaxRows      = 200
	HardMaxRows         = 500
	DefaultIntervalMins = 60
)

// Connector 描述一条租户级业务数据源同步配置。
type Connector struct {
	ID                  string     `gorm:"column:id;primaryKey;size:36" json:"id"`
	TenantID            uint64     `gorm:"column:tenant_id" json:"tenant_id"`
	Name                string     `gorm:"column:name;size:128" json:"name"`
	SourceSystem        string     `gorm:"column:source_system;size:64" json:"source_system"`
	ConnectorType       string     `gorm:"column:connector_type;size:32" json:"connector_type"`
	TargetKBID          string     `gorm:"column:target_kb_id;size:64" json:"target_kb_id"`
	SensitivityLevel    string     `gorm:"column:sensitivity_level;size:24" json:"sensitivity_level"`
	OwnerDeptID         *int64     `gorm:"column:owner_dept_id" json:"owner_dept_id,omitempty"`
	ConfigJSON          string     `gorm:"column:config_json" json:"-"`
	SecretEncrypted     string     `gorm:"column:secret_encrypted" json:"-"`
	SyncIntervalMinutes int        `gorm:"column:sync_interval_minutes" json:"sync_interval_minutes"`
	Enabled             bool       `gorm:"column:enabled" json:"enabled"`
	LastCursor          string     `gorm:"column:last_cursor;size:255" json:"last_cursor"`
	LastRunAt           *time.Time `gorm:"column:last_run_at" json:"last_run_at,omitempty"`
	LastRunStatus       string     `gorm:"column:last_run_status;size:24" json:"last_run_status"`
	LastRunMessage      string     `gorm:"column:last_run_message" json:"last_run_message"`
	UpdatedBy           string     `gorm:"column:updated_by;size:64" json:"updated_by"`
	CreatedAt           time.Time  `gorm:"column:created_at" json:"created_at"`
	UpdatedAt           time.Time  `gorm:"column:updated_at" json:"updated_at"`
}

func (Connector) TableName() string { return "biz_sync_connectors" }

// ConnectorConfig 保存连接器非敏感连接参数、只读查询/请求定义与文档渲染模板。
type ConnectorConfig struct {
	// SQL 连接参数（sql_postgres / sql_mysql）
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Database string `json:"database,omitempty"`
	Username string `json:"username,omitempty"`
	SSLMode  string `json:"ssl_mode,omitempty"`
	SQLQuery string `json:"sql_query,omitempty"`

	// HTTP API 参数（http_api）
	EndpointURL   string            `json:"endpoint_url,omitempty"`
	HTTPMethod    string            `json:"http_method,omitempty"`
	AuthType      string            `json:"auth_type,omitempty"`
	AuthHeader    string            `json:"auth_header,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	RequestBody   string            `json:"request_body,omitempty"`
	ItemsPath     string            `json:"items_path,omitempty"`
	CursorParam   string            `json:"cursor_param,omitempty"`
	CursorInQuery bool              `json:"cursor_in_query,omitempty"`

	// 公共字段映射与增量配置
	ExternalIDField   string `json:"external_id_field,omitempty"`
	TitleTemplate     string `json:"title_template,omitempty"`
	ContentTemplate   string `json:"content_template,omitempty"`
	SourceURLTemplate string `json:"source_url_template,omitempty"`
	CursorField       string `json:"cursor_field,omitempty"`
	MaxRows           int    `json:"max_rows,omitempty"`
}

// Normalize 规范化默认值与上限。
func (c *ConnectorConfig) Normalize(connectorType string) {
	if c.MaxRows <= 0 {
		c.MaxRows = DefaultMaxRows
	}
	if c.MaxRows > HardMaxRows {
		c.MaxRows = HardMaxRows
	}
	if connectorType == ConnectorTypeHTTPAPI {
		if c.HTTPMethod == "" {
			c.HTTPMethod = "GET"
		}
		if c.AuthType == "" {
			c.AuthType = AuthTypeNone
		}
	} else if connectorType == ConnectorTypePostgres && c.Port <= 0 {
		c.Port = 5432
	} else if connectorType == ConnectorTypeMySQL && c.Port <= 0 {
		c.Port = 3306
	}
}

// ConnectorView 为前端返回的脱敏 DTO，严禁回传明文或密文密钥。
type ConnectorView struct {
	ID                  string          `json:"id"`
	TenantID            uint64          `json:"tenant_id"`
	Name                string          `json:"name"`
	SourceSystem        string          `json:"source_system"`
	ConnectorType       string          `json:"connector_type"`
	TargetKBID          string          `json:"target_kb_id"`
	SensitivityLevel    string          `json:"sensitivity_level"`
	OwnerDeptID         *int64          `json:"owner_dept_id,omitempty"`
	Config              ConnectorConfig `json:"config"`
	HasSecret           bool            `json:"has_secret"`
	SyncIntervalMinutes int             `json:"sync_interval_minutes"`
	Enabled             bool            `json:"enabled"`
	LastCursor          string          `json:"last_cursor"`
	LastRunAt           *time.Time      `json:"last_run_at,omitempty"`
	LastRunStatus       string          `json:"last_run_status"`
	LastRunMessage      string          `json:"last_run_message"`
	UpdatedBy           string          `json:"updated_by"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

// ConnectorInput 为新建/更新/测试连接器的请求结构。
type ConnectorInput struct {
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	SourceSystem        string          `json:"source_system"`
	ConnectorType       string          `json:"connector_type"`
	TargetKBID          string          `json:"target_kb_id"`
	SensitivityLevel    string          `json:"sensitivity_level"`
	OwnerDeptID         *int64          `json:"owner_dept_id"`
	Config              ConnectorConfig `json:"config"`
	Secret              string          `json:"secret"`
	ClearSecret         bool            `json:"clear_secret"`
	SyncIntervalMinutes int             `json:"sync_interval_minutes"`
	Enabled             *bool           `json:"enabled"`
	Cursor              string          `json:"cursor"`
}

// SyncRun 记录一次连接器定时或手动同步批次结果。
type SyncRun struct {
	ID            string     `gorm:"column:id;primaryKey;size:36" json:"id"`
	TenantID      uint64     `gorm:"column:tenant_id" json:"tenant_id"`
	ConnectorID   string     `gorm:"column:connector_id;size:36" json:"connector_id"`
	ConnectorName string     `gorm:"column:connector_name;size:128" json:"connector_name"`
	SourceSystem  string     `gorm:"column:source_system;size:64" json:"source_system"`
	TriggerType   string     `gorm:"column:trigger_type;size:32" json:"trigger_type"`
	Status        string     `gorm:"column:status;size:24" json:"status"`
	FetchedCount  int        `gorm:"column:fetched_count" json:"fetched_count"`
	CreatedCount  int        `gorm:"column:created_count" json:"created_count"`
	UpdatedCount  int        `gorm:"column:updated_count" json:"updated_count"`
	UnchangedCnt  int        `gorm:"column:unchanged_count" json:"unchanged_count"`
	FailedCount   int        `gorm:"column:failed_count" json:"failed_count"`
	CursorBefore  string     `gorm:"column:cursor_before;size:255" json:"cursor_before"`
	CursorAfter   string     `gorm:"column:cursor_after;size:255" json:"cursor_after"`
	ErrorMessage  string     `gorm:"column:error_message" json:"error_message"`
	DurationMs    int64      `gorm:"column:duration_ms" json:"duration_ms"`
	StartedAt     time.Time  `gorm:"column:started_at" json:"started_at"`
	FinishedAt    *time.Time `gorm:"column:finished_at" json:"finished_at,omitempty"`
}

func (SyncRun) TableName() string { return "biz_sync_runs" }

// TestPreviewItem 为测试连接时返回的渲染预览样本。
type TestPreviewItem struct {
	ExternalID string `json:"external_id"`
	Title      string `json:"title"`
	Content    string `json:"content"`
	SourceURL  string `json:"source_url"`
	Cursor     string `json:"cursor,omitempty"`
}

// TestResult 为测试连接响应体。
type TestResult struct {
	SampleCount int               `json:"sample_count"`
	Fields      []string          `json:"fields"`
	Previews    []TestPreviewItem `json:"previews"`
}
