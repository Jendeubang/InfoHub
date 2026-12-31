// Package openapi 提供面向外部软件与业务系统（ERP/OA/CRM/BI/自研 Agent）的
// 标准数据中台开放网关（/api/open/v1/*），内置 API Key 能力校验、受控员工身份透传
// （X-Acting-User-ID）、令牌桶限流、external_id 幂等同步与全量元数据审计。
package openapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Tencent/WeKnora/internal/types"
)

const MaxIngestSnapshotBytes = 64 * 1024

var (
	ErrUserNotFound = errors.New("acting user not found")
	ErrUserDisabled = errors.New("acting user is disabled or offboarded")
)

// ExternalDocMapping 记录外部业务主键 external_id 与本平台 knowledge_id 的一一对应关系。
type ExternalDocMapping struct {
	ID           string    `gorm:"column:id;primaryKey;size:36" json:"id"`
	TenantID     uint64    `gorm:"column:tenant_id;uniqueIndex:idx_open_api_external_docs_unique,priority:1;index:idx_open_api_external_docs_lookup,priority:1" json:"tenant_id"`
	KBID         string    `gorm:"column:kb_id;size:64;uniqueIndex:idx_open_api_external_docs_unique,priority:2" json:"kb_id"`
	ExternalID   string    `gorm:"column:external_id;size:255;uniqueIndex:idx_open_api_external_docs_unique,priority:3;index:idx_open_api_external_docs_lookup,priority:2" json:"external_id"`
	KnowledgeID  string    `gorm:"column:knowledge_id;size:64" json:"knowledge_id"`
	SourceSystem string    `gorm:"column:source_system;size:128" json:"source_system"`
	ContentHash  string    `gorm:"column:content_hash;size:64" json:"content_hash"`
	CreatedAt    time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt    time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (ExternalDocMapping) TableName() string { return "open_api_external_docs" }

// IngestLog 记录每一次外部数据入湖流水（OpenAPI 单条/批量推送、定时/手动连接器同步、失败重放）。
type IngestLog struct {
	ID               string    `gorm:"column:id;primaryKey;size:36" json:"id"`
	TenantID         uint64    `gorm:"column:tenant_id" json:"tenant_id"`
	KBID             string    `gorm:"column:kb_id;size:64" json:"kb_id"`
	ExternalID       string    `gorm:"column:external_id;size:255" json:"external_id"`
	KnowledgeID      string    `gorm:"column:knowledge_id;size:64" json:"knowledge_id"`
	SourceSystem     string    `gorm:"column:source_system;size:128" json:"source_system"`
	ConnectorID      string    `gorm:"column:connector_id;size:64" json:"connector_id"`
	TriggerType      string    `gorm:"column:trigger_type;size:40" json:"trigger_type"`
	Action           string    `gorm:"column:action;size:32" json:"action"`
	Status           string    `gorm:"column:status;size:24" json:"status"`
	Title            string    `gorm:"column:title;size:512" json:"title"`
	SourceURL        string    `gorm:"column:source_url" json:"source_url"`
	ContentSnapshot  string    `gorm:"column:content_snapshot" json:"-"`
	HasSnapshot      bool      `gorm:"-" json:"has_snapshot"`
	Format           string    `gorm:"column:format;size:24" json:"format"`
	SensitivityLevel string    `gorm:"column:sensitivity_level;size:24" json:"sensitivity_level"`
	OwnerDeptID      *int64    `gorm:"column:owner_dept_id" json:"owner_dept_id,omitempty"`
	MetadataJSON     string    `gorm:"column:metadata_json" json:"metadata_json,omitempty"`
	ErrorCode        string    `gorm:"column:error_code;size:64" json:"error_code,omitempty"`
	ErrorMessage     string    `gorm:"column:error_message" json:"error_message,omitempty"`
	DurationMs       int64     `gorm:"column:duration_ms" json:"duration_ms"`
	CreatedAt        time.Time `gorm:"column:created_at" json:"created_at"`
}

func (IngestLog) TableName() string { return "open_api_ingest_logs" }

// IngestLogFilter 流水列表查询筛选条件。
type IngestLogFilter struct {
	TenantID     uint64
	SourceSystem string
	Status       string
	TriggerType  string
	ExternalID   string
	Limit        int
}

// SourceIngestStat 按来源系统汇总的入湖统计。
type SourceIngestStat struct {
	SourceSystem string    `json:"source_system"`
	Total        int64     `json:"total"`
	Success      int64     `json:"success"`
	Failed       int64     `json:"failed"`
	LastIngestAt time.Time `json:"last_ingest_at"`
}

// IngestStatsSummary 近窗口期入湖汇总统计。
type IngestStatsSummary struct {
	WindowDays   int                `json:"window_days"`
	Total        int64              `json:"total"`
	Success      int64              `json:"success"`
	Failed       int64              `json:"failed"`
	Replayable   int64              `json:"replayable"`
	SuccessRate  float64            `json:"success_rate"`
	BySource     []SourceIngestStat `json:"by_source"`
}

// Store 封装开放网关的外部主键映射、入湖流水与员工身份核验查询。
type Store struct {
	db       *gorm.DB
	initMu   sync.Mutex
	inited   bool
	initErr  error
}

func NewStore(db *gorm.DB) *Store {
	if db != nil && db.Dialector.Name() == "sqlite" {
		_ = db.AutoMigrate(&ExternalDocMapping{})
	}
	return &Store{db: db}
}

func (s *Store) ensureIngestSchema(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("openapi store database is not configured")
	}
	s.initMu.Lock()
	defer s.initMu.Unlock()
	if s.inited {
		return s.initErr
	}
	ddls := []string{
		`CREATE TABLE IF NOT EXISTS open_api_ingest_logs (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL,
			kb_id TEXT NOT NULL DEFAULT '',
			external_id TEXT NOT NULL DEFAULT '',
			knowledge_id TEXT NOT NULL DEFAULT '',
			source_system TEXT NOT NULL DEFAULT '',
			connector_id TEXT NOT NULL DEFAULT '',
			trigger_type TEXT NOT NULL DEFAULT 'openapi_push',
			action TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'success',
			title TEXT NOT NULL DEFAULT '',
			source_url TEXT NOT NULL DEFAULT '',
			content_snapshot TEXT NOT NULL DEFAULT '',
			format TEXT NOT NULL DEFAULT 'markdown',
			sensitivity_level TEXT NOT NULL DEFAULT '',
			owner_dept_id BIGINT,
			metadata_json TEXT NOT NULL DEFAULT '{}',
			error_code TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			duration_ms BIGINT NOT NULL DEFAULT 0,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_open_api_ingest_logs_tenant_time ON open_api_ingest_logs (tenant_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_open_api_ingest_logs_ext ON open_api_ingest_logs (tenant_id, external_id)`,
		`CREATE INDEX IF NOT EXISTS idx_open_api_ingest_logs_source_status ON open_api_ingest_logs (tenant_id, source_system, status)`,
	}
	for _, ddl := range ddls {
		if err := s.db.WithContext(ctx).Exec(ddl).Error; err != nil {
			s.initErr = err
			return err
		}
	}
	s.inited = true
	return nil
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	b := s[:maxBytes]
	for len(b) > 0 && !utf8.ValidString(b) {
		b = b[:len(b)-1]
	}
	return b
}

// RecordIngestLog 写入一条外部入湖流水记录；仅在失败时保存截断后的正文快照供一键重放。
func (s *Store) RecordIngestLog(ctx context.Context, entry *IngestLog) error {
	if s == nil || s.db == nil || entry == nil || entry.TenantID == 0 {
		return nil
	}
	if err := s.ensureIngestSchema(ctx); err != nil {
		return err
	}
	cp := *entry
	if cp.ID == "" {
		cp.ID = uuid.NewString()
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now().UTC()
	}
	if cp.TriggerType == "" {
		cp.TriggerType = "openapi_push"
	}
	if cp.MetadataJSON == "" {
		cp.MetadataJSON = "{}"
	}
	if cp.Status == "failed" {
		cp.ContentSnapshot = truncateUTF8Bytes(cp.ContentSnapshot, MaxIngestSnapshotBytes)
	} else {
		cp.ContentSnapshot = ""
	}
	cp.ErrorMessage = truncateUTF8Bytes(cp.ErrorMessage, 2048)
	cp.Title = truncateUTF8Bytes(cp.Title, 500)
	cp.SourceURL = truncateUTF8Bytes(cp.SourceURL, 2000)
	return s.db.WithContext(ctx).Create(&cp).Error
}

// ListIngestLogs 查询租户下的入湖流水列表（不返回正文快照内容，仅标记 has_snapshot）。
func (s *Store) ListIngestLogs(ctx context.Context, filter IngestLogFilter) ([]IngestLog, error) {
	if s == nil || s.db == nil || filter.TenantID == 0 {
		return []IngestLog{}, nil
	}
	if err := s.ensureIngestSchema(ctx); err != nil {
		return nil, err
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	q := s.db.WithContext(ctx).Model(&IngestLog{}).
		Select("id, tenant_id, kb_id, external_id, knowledge_id, source_system, connector_id, trigger_type, action, status, title, source_url, format, sensitivity_level, owner_dept_id, metadata_json, error_code, error_message, duration_ms, created_at, CASE WHEN content_snapshot <> '' THEN 1 ELSE 0 END AS has_snapshot_int").
		Where("tenant_id = ?", filter.TenantID)
	if v := strings.TrimSpace(filter.SourceSystem); v != "" {
		q = q.Where("source_system = ?", v)
	}
	if v := strings.TrimSpace(filter.Status); v != "" {
		q = q.Where("status = ?", v)
	}
	if v := strings.TrimSpace(filter.TriggerType); v != "" {
		q = q.Where("trigger_type = ?", v)
	}
	if v := strings.TrimSpace(filter.ExternalID); v != "" {
		q = q.Where("external_id LIKE ?", "%"+v+"%")
	}
	type logRow struct {
		IngestLog
		HasSnapshotInt int `gorm:"column:has_snapshot_int"`
	}
	var rawRows []logRow
	if err := q.Order("created_at DESC").Limit(limit).Scan(&rawRows).Error; err != nil {
		return nil, err
	}
	out := make([]IngestLog, 0, len(rawRows))
	for _, r := range rawRows {
		item := r.IngestLog
		item.HasSnapshot = r.HasSnapshotInt > 0
		out = append(out, item)
	}
	return out, nil
}

// GetIngestLogByID 按租户与流水 ID 查询完整流水（含失败正文快照，仅限后端重放使用）。
func (s *Store) GetIngestLogByID(ctx context.Context, tenantID uint64, id string) (*IngestLog, error) {
	if s == nil || s.db == nil || tenantID == 0 || strings.TrimSpace(id) == "" {
		return nil, nil
	}
	if err := s.ensureIngestSchema(ctx); err != nil {
		return nil, err
	}
	var item IngestLog
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", tenantID, strings.TrimSpace(id)).
		First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item.HasSnapshot = item.ContentSnapshot != ""
	return &item, nil
}

// GetLatestIngestLogByExternalID 查询某外部主键最近一次入湖流水。
func (s *Store) GetLatestIngestLogByExternalID(ctx context.Context, tenantID uint64, kbID, externalID string) (*IngestLog, error) {
	if s == nil || s.db == nil || tenantID == 0 || strings.TrimSpace(externalID) == "" {
		return nil, nil
	}
	if err := s.ensureIngestSchema(ctx); err != nil {
		return nil, err
	}
	q := s.db.WithContext(ctx).
		Select("id, tenant_id, kb_id, external_id, knowledge_id, source_system, connector_id, trigger_type, action, status, title, source_url, format, sensitivity_level, owner_dept_id, metadata_json, error_code, error_message, duration_ms, created_at").
		Where("tenant_id = ? AND external_id = ?", tenantID, strings.TrimSpace(externalID))
	if strings.TrimSpace(kbID) != "" {
		q = q.Where("kb_id = ?", strings.TrimSpace(kbID))
	}
	var item IngestLog
	err := q.Order("created_at DESC").First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

// SummarizeIngestStats 汇总近 N 天入湖总量、成功/失败数、可重放失败数及来源系统分布。
func (s *Store) SummarizeIngestStats(ctx context.Context, tenantID uint64, windowDays int) (*IngestStatsSummary, error) {
	if windowDays <= 0 {
		windowDays = 7
	}
	summary := &IngestStatsSummary{
		WindowDays: windowDays,
		BySource:   []SourceIngestStat{},
	}
	if s == nil || s.db == nil || tenantID == 0 {
		return summary, nil
	}
	if err := s.ensureIngestSchema(ctx); err != nil {
		return nil, err
	}
	since := time.Now().UTC().Add(-time.Duration(windowDays) * 24 * time.Hour)
	var rows []struct {
		SourceSystem string `gorm:"column:source_system"`
		Status       string `gorm:"column:status"`
		ContentFlag  int    `gorm:"column:has_snap"`
		CreatedAt    time.Time
	}
	if err := s.db.WithContext(ctx).Table("open_api_ingest_logs").
		Select("source_system, status, CASE WHEN content_snapshot <> '' THEN 1 ELSE 0 END AS has_snap, created_at").
		Where("tenant_id = ? AND created_at >= ?", tenantID, since).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	bySrc := make(map[string]*SourceIngestStat)
	for _, r := range rows {
		summary.Total++
		if r.Status == "success" {
			summary.Success++
		} else {
			summary.Failed++
			if r.ContentFlag > 0 {
				summary.Replayable++
			}
		}
		src := strings.TrimSpace(r.SourceSystem)
		if src == "" {
			src = "unknown"
		}
		st, ok := bySrc[src]
		if !ok {
			st = &SourceIngestStat{SourceSystem: src}
			bySrc[src] = st
		}
		st.Total++
		if r.Status == "success" {
			st.Success++
		} else {
			st.Failed++
		}
		if r.CreatedAt.After(st.LastIngestAt) {
			st.LastIngestAt = r.CreatedAt
		}
	}
	if summary.Total > 0 {
		summary.SuccessRate = float64(summary.Success) / float64(summary.Total)
	}
	for _, st := range bySrc {
		summary.BySource = append(summary.BySource, *st)
	}
	return summary, nil
}

func (s *Store) GetByExternalID(ctx context.Context, tenantID uint64, kbID, externalID string) (*ExternalDocMapping, error) {
	if s.db == nil || strings.TrimSpace(externalID) == "" {
		return nil, nil
	}
	var m ExternalDocMapping
	q := s.db.WithContext(ctx).Where("tenant_id = ? AND external_id = ?", tenantID, strings.TrimSpace(externalID))
	if strings.TrimSpace(kbID) != "" {
		q = q.Where("kb_id = ?", strings.TrimSpace(kbID))
	}
	err := q.Order("updated_at DESC").First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) UpsertMapping(ctx context.Context, m *ExternalDocMapping) error {
	if s.db == nil || m == nil {
		return nil
	}
	now := time.Now().UTC()
	if m.ID == "" {
		m.ID = uuid.NewString()
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = now
	}
	m.UpdatedAt = now
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "tenant_id"}, {Name: "kb_id"}, {Name: "external_id"},
		},
		DoUpdates: clause.AssignmentColumns([]string{"knowledge_id", "source_system", "content_hash", "updated_at"}),
	}).Create(m).Error
}

func (s *Store) DeleteByExternalID(ctx context.Context, tenantID uint64, kbID, externalID string) ([]ExternalDocMapping, error) {
	if s.db == nil {
		return nil, nil
	}
	q := s.db.WithContext(ctx).Where("tenant_id = ? AND external_id = ?", tenantID, strings.TrimSpace(externalID))
	if strings.TrimSpace(kbID) != "" {
		q = q.Where("kb_id = ?", strings.TrimSpace(kbID))
	}
	var rows []ExternalDocMapping
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	if err := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&ExternalDocMapping{}).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ResolveActingUser 解析外部系统传入的 X-Acting-User-ID（支持本地 UserID / 邮箱 / 企微 userid），
// 并严格核验该账号处于激活态，离职或禁用成员直接返回 ErrUserDisabled。
func (s *Store) ResolveActingUser(ctx context.Context, tenantID uint64, identifier string) (string, error) {
	ident := strings.TrimSpace(identifier)
	if ident == "" {
		return "", ErrUserNotFound
	}
	if s.db == nil {
		return "", ErrUserNotFound
	}

	// 1) 优先按本地 users 表（id 或 email）查找。
	var localUser struct {
		ID       string `gorm:"column:id"`
		IsActive bool   `gorm:"column:is_active"`
		Status   string `gorm:"column:status"`
	}
	err := s.db.WithContext(ctx).Table("users").
		Select("id, is_active, status").
		Where("(id = ? OR email = ?) AND deleted_at IS NULL", ident, ident).
		First(&localUser).Error
	if err == nil && localUser.ID != "" {
		if !localUser.IsActive || strings.EqualFold(localUser.Status, string(types.UserStatusDisabled)) {
			return "", ErrUserDisabled
		}
		// 若该用户绑定了企微目录且已离职，同样拦截（wecom_user 为单企业通讯录表，不含 tenant_id 列）。
		var disabledCnt int64
		_ = s.db.WithContext(ctx).Table("wecom_user").
			Where("local_user_id = ? AND status != ? AND deleted_at IS NULL", localUser.ID, "active").
			Count(&disabledCnt).Error
		if disabledCnt > 0 {
			return "", ErrUserDisabled
		}
		return localUser.ID, nil
	}

	// 2) 回退按企微 wecom_user.userid 查找并解析关联 local_user_id。
	var wcUser struct {
		LocalUserID string `gorm:"column:local_user_id"`
		UserID      string `gorm:"column:userid"`
		Status      string `gorm:"column:status"`
	}
	err = s.db.WithContext(ctx).Table("wecom_user").
		Select("local_user_id, userid, status").
		Where("userid = ? AND deleted_at IS NULL", ident).
		First(&wcUser).Error
	if err == nil && wcUser.UserID != "" {
		if !strings.EqualFold(wcUser.Status, "active") {
			return "", ErrUserDisabled
		}
		if wcUser.LocalUserID != "" {
			return wcUser.LocalUserID, nil
		}
		return wcUser.UserID, nil
	}

	return "", ErrUserNotFound
}

// ApplyDocGovernanceMetadata 将外部推送的密级和归口部门写入 doc_lifecycle。
// 若该文档尚未生成受控生命周期行（非受控普通文档），自动补建一条 published 记录，
// 确保文档级 sensitivity_level 能立即被混合部署 Phase B 路由守卫识别。
func (s *Store) ApplyDocGovernanceMetadata(
	ctx context.Context, tenantID uint64, kbID, knowledgeID string,
	sensitivity types.SensitivityLevel, ownerDeptID *int64,
) {
	if s.db == nil || knowledgeID == "" {
		return
	}
	now := time.Now().UTC()
	updates := map[string]interface{}{"updated_at": now}
	if sensitivity != "" {
		updates["sensitivity_level"] = string(sensitivity)
	}
	if ownerDeptID != nil && *ownerDeptID > 0 {
		updates["owner_dept_id"] = *ownerDeptID
	}
	if len(updates) == 1 {
		return
	}
	res := s.db.WithContext(ctx).Table("doc_lifecycle").
		Where("tenant_id = ? AND knowledge_id = ?", tenantID, knowledgeID).
		Updates(updates)
	if res.Error != nil || res.RowsAffected > 0 || kbID == "" {
		return
	}
	row := map[string]interface{}{
		"id":                uuid.NewString(),
		"knowledge_id":      knowledgeID,
		"knowledge_base_id": kbID,
		"tenant_id":         tenantID,
		"doc_no":            "EXT-" + knowledgeID,
		"doc_version":       "A/0",
		"status":            "published",
		"published_at":      now,
		"created_at":        now,
		"updated_at":        now,
	}
	if sensitivity != "" {
		row["sensitivity_level"] = string(sensitivity)
	}
	if ownerDeptID != nil && *ownerDeptID > 0 {
		row["owner_dept_id"] = *ownerDeptID
	}
	_ = s.db.WithContext(ctx).Table("doc_lifecycle").Create(row).Error
}
