package bizsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/utils"
)

var ErrConnectorNotFound = errors.New("business sync connector not found")

// Store 维护租户级业务数据源连接器配置与同步批次记录（PostgreSQL & SQLite 双兼容）。
type Store struct {
	db      *gorm.DB
	initMu  sync.Mutex
	inited  bool
	initErr error
}

func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

func (s *Store) ensureSchema(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("bizsync store database is not configured")
	}
	s.initMu.Lock()
	defer s.initMu.Unlock()
	if s.inited {
		return s.initErr
	}
	ddls := []string{
		`CREATE TABLE IF NOT EXISTS biz_sync_connectors (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL,
			name TEXT NOT NULL,
			source_system TEXT NOT NULL DEFAULT '',
			connector_type TEXT NOT NULL,
			target_kb_id TEXT NOT NULL,
			sensitivity_level TEXT NOT NULL DEFAULT 'INTERNAL',
			owner_dept_id BIGINT,
			config_json TEXT NOT NULL DEFAULT '{}',
			secret_encrypted TEXT NOT NULL DEFAULT '',
			sync_interval_minutes INTEGER NOT NULL DEFAULT 60,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			last_cursor TEXT NOT NULL DEFAULT '',
			last_run_at TIMESTAMP,
			last_run_status TEXT NOT NULL DEFAULT '',
			last_run_message TEXT NOT NULL DEFAULT '',
			updated_by TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_biz_sync_connectors_tenant ON biz_sync_connectors (tenant_id, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS biz_sync_runs (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL,
			connector_id TEXT NOT NULL,
			connector_name TEXT NOT NULL DEFAULT '',
			source_system TEXT NOT NULL DEFAULT '',
			trigger_type TEXT NOT NULL DEFAULT 'connector_scheduled',
			status TEXT NOT NULL DEFAULT 'success',
			fetched_count INTEGER NOT NULL DEFAULT 0,
			created_count INTEGER NOT NULL DEFAULT 0,
			updated_count INTEGER NOT NULL DEFAULT 0,
			unchanged_count INTEGER NOT NULL DEFAULT 0,
			failed_count INTEGER NOT NULL DEFAULT 0,
			cursor_before TEXT NOT NULL DEFAULT '',
			cursor_after TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			duration_ms BIGINT NOT NULL DEFAULT 0,
			started_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			finished_at TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_biz_sync_runs_tenant_time ON biz_sync_runs (tenant_id, started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_biz_sync_runs_connector ON biz_sync_runs (tenant_id, connector_id, started_at DESC)`,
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

// TryAcquirePollLock 使用 PostgreSQL 会话级咨询锁防止多副本重复触发定时同步。
func (s *Store) TryAcquirePollLock(ctx context.Context) (bool, func()) {
	if s == nil || s.db == nil || s.db.Dialector.Name() != "postgres" {
		return true, func() {}
	}
	const lockKey int64 = 748291039511
	var acquired bool
	if err := s.db.WithContext(ctx).Raw("SELECT pg_try_advisory_lock(?)", lockKey).Scan(&acquired).Error; err != nil || !acquired {
		return false, func() {}
	}
	return true, func() {
		_ = s.db.Exec("SELECT pg_advisory_unlock(?)", lockKey).Error
	}
}

// ValidateKBOwnership 核验目标知识库归属当前租户且未被删除。
func (s *Store) ValidateKBOwnership(ctx context.Context, tenantID uint64, kbID string) error {
	if s == nil || s.db == nil || strings.TrimSpace(kbID) == "" {
		return fmt.Errorf("目标知识库 ID 不能为空")
	}
	var cnt int64
	if err := s.db.WithContext(ctx).Table("knowledge_bases").
		Where("id = ? AND tenant_id = ? AND deleted_at IS NULL", strings.TrimSpace(kbID), tenantID).
		Count(&cnt).Error; err != nil {
		return err
	}
	if cnt == 0 {
		return fmt.Errorf("目标知识库不存在或不属于当前工作空间")
	}
	return nil
}

func encryptSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	key := utils.GetAESKey()
	if key == nil {
		return plain, nil
	}
	return utils.EncryptAESGCM(plain, key)
}

func decryptSecret(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	return utils.DecryptStoredSecret(enc)
}

func (s *Store) ListConnectors(ctx context.Context, tenantID uint64, onlyEnabled bool) ([]Connector, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	q := s.db.WithContext(ctx).Model(&Connector{})
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if onlyEnabled {
		q = q.Where("enabled = ?", true)
	}
	var rows []Connector
	if err := q.Order("updated_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Store) GetConnector(ctx context.Context, tenantID uint64, id string) (*Connector, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	var row Connector
	q := s.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id))
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	err := q.First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrConnectorNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Store) SaveConnector(ctx context.Context, c *Connector) error {
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	now := time.Now().UTC()
	if strings.TrimSpace(c.ID) == "" {
		c.ID = uuid.NewString()
		c.CreatedAt = now
		c.UpdatedAt = now
		return s.db.WithContext(ctx).Create(c).Error
	}
	c.UpdatedAt = now
	return s.db.WithContext(ctx).Model(&Connector{}).
		Where("tenant_id = ? AND id = ?", c.TenantID, c.ID).
		Updates(map[string]any{
			"name":                  c.Name,
			"source_system":         c.SourceSystem,
			"connector_type":        c.ConnectorType,
			"target_kb_id":          c.TargetKBID,
			"sensitivity_level":     c.SensitivityLevel,
			"owner_dept_id":         c.OwnerDeptID,
			"config_json":           c.ConfigJSON,
			"secret_encrypted":      c.SecretEncrypted,
			"sync_interval_minutes": c.SyncIntervalMinutes,
			"enabled":               c.Enabled,
			"last_cursor":           c.LastCursor,
			"updated_by":            c.UpdatedBy,
			"updated_at":            c.UpdatedAt,
		}).Error
}

func (s *Store) DeleteConnector(ctx context.Context, tenantID uint64, id string) error {
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	return s.db.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", tenantID, strings.TrimSpace(id)).
		Delete(&Connector{}).Error
}

func (s *Store) UpdateConnectorRunState(ctx context.Context, tenantID uint64, id, status, message, newCursor string) {
	if err := s.ensureSchema(ctx); err != nil {
		return
	}
	now := time.Now().UTC()
	if len(message) > 1000 {
		message = message[:1000]
	}
	updates := map[string]any{
		"last_run_at":      now,
		"last_run_status":  status,
		"last_run_message": message,
		"updated_at":       now,
	}
	if newCursor != "" {
		updates["last_cursor"] = newCursor
	}
	_ = s.db.WithContext(ctx).Model(&Connector{}).
		Where("tenant_id = ? AND id = ?", tenantID, id).
		Updates(updates).Error
}

func (s *Store) CreateRun(ctx context.Context, run *SyncRun) error {
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	if run.ID == "" {
		run.ID = uuid.NewString()
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}
	return s.db.WithContext(ctx).Create(run).Error
}

func (s *Store) ListRuns(ctx context.Context, tenantID uint64, connectorID string, limit int) ([]SyncRun, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	q := s.db.WithContext(ctx).Where("tenant_id = ?", tenantID)
	if strings.TrimSpace(connectorID) != "" {
		q = q.Where("connector_id = ?", strings.TrimSpace(connectorID))
	}
	var rows []SyncRun
	if err := q.Order("started_at DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func toConnectorView(c *Connector) ConnectorView {
	var cfg ConnectorConfig
	_ = json.Unmarshal([]byte(c.ConfigJSON), &cfg)
	cfg.Normalize(c.ConnectorType)
	return ConnectorView{
		ID:                  c.ID,
		TenantID:            c.TenantID,
		Name:                c.Name,
		SourceSystem:        c.SourceSystem,
		ConnectorType:       c.ConnectorType,
		TargetKBID:          c.TargetKBID,
		SensitivityLevel:    c.SensitivityLevel,
		OwnerDeptID:         c.OwnerDeptID,
		Config:              cfg,
		HasSecret:           c.SecretEncrypted != "",
		SyncIntervalMinutes: c.SyncIntervalMinutes,
		Enabled:             c.Enabled,
		LastCursor:          c.LastCursor,
		LastRunAt:           c.LastRunAt,
		LastRunStatus:       c.LastRunStatus,
		LastRunMessage:      c.LastRunMessage,
		UpdatedBy:           c.UpdatedBy,
		CreatedAt:           c.CreatedAt,
		UpdatedAt:           c.UpdatedAt,
	}
}
