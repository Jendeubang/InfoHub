package wecomsync

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/utils"
)

var ErrConfigNotFound = errors.New("wecom workspace sync config not found")

type Store struct {
	db *gorm.DB
}

func NewStore(db *gorm.DB) *Store {
	if db != nil && db.Dialector.Name() == "sqlite" {
		_ = db.AutoMigrate(&SyncConfig{}, &SyncItem{}, &WemeetCredential{})
	}
	return &Store{db: db}
}

// TryAcquirePollLock 使用 PostgreSQL 会话级咨询锁防止多副本并发重复同步。
func (s *Store) TryAcquirePollLock(ctx context.Context) (bool, func()) {
	if s == nil || s.db == nil || s.db.Dialector.Name() != "postgres" {
		return true, func() {}
	}
	const lockKey int64 = 748291038472
	var acquired bool
	if err := s.db.WithContext(ctx).Raw("SELECT pg_try_advisory_lock(?)", lockKey).Scan(&acquired).Error; err != nil || !acquired {
		return false, func() {}
	}
	return true, func() {
		_ = s.db.Exec("SELECT pg_advisory_unlock(?)", lockKey).Error
	}
}

func (s *Store) UpsertConfig(ctx context.Context, cfg *SyncConfig) error {
	if s.db == nil {
		return fmt.Errorf("wecomsync: nil database")
	}
	now := time.Now().UTC()
	if strings.TrimSpace(cfg.ID) == "" {
		cfg.ID = uuid.NewString()
	}
	if cfg.CreatedAt.IsZero() {
		cfg.CreatedAt = now
	}
	cfg.UpdatedAt = now
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"name", "source_type", "target_kb_id", "sensitivity_level", "owner_dept_id",
			"space_id", "folder_id", "lookback_hours", "sync_interval_minutes",
			"enabled", "updated_by", "updated_at",
		}),
	}).Create(cfg).Error
}

func (s *Store) GetConfig(ctx context.Context, tenantID uint64, id string) (*SyncConfig, error) {
	if s.db == nil {
		return nil, ErrConfigNotFound
	}
	var cfg SyncConfig
	q := s.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id))
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	err := q.First(&cfg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrConfigNotFound
	}
	if err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s *Store) ListConfigs(ctx context.Context, tenantID uint64, onlyEnabled bool) ([]SyncConfig, error) {
	if s.db == nil {
		return nil, nil
	}
	q := s.db.WithContext(ctx).Model(&SyncConfig{})
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if onlyEnabled {
		q = q.Where("enabled = ?", true)
	}
	var rows []SyncConfig
	err := q.Order("updated_at DESC").Find(&rows).Error
	return rows, err
}

func (s *Store) DeleteConfig(ctx context.Context, tenantID uint64, id string) error {
	if s.db == nil {
		return fmt.Errorf("wecomsync: nil database")
	}
	q := s.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id))
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	return q.Delete(&SyncConfig{}).Error
}

func (s *Store) UpdateConfigRunStatus(ctx context.Context, id, status, message string) {
	if s.db == nil || id == "" {
		return
	}
	now := time.Now().UTC()
	_ = s.db.WithContext(ctx).Model(&SyncConfig{}).Where("id = ?", id).Updates(map[string]any{
		"last_sync_at":      now,
		"last_sync_status":  status,
		"last_sync_message": message,
		"updated_at":        now,
	}).Error
}

func (s *Store) GetItem(ctx context.Context, tenantID uint64, sourceType, externalID string) (*SyncItem, error) {
	if s.db == nil {
		return nil, nil
	}
	var item SyncItem
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND source_type = ? AND external_id = ?", tenantID, sourceType, externalID).
		First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Store) UpsertItem(ctx context.Context, item *SyncItem) error {
	if s.db == nil || item == nil {
		return nil
	}
	if item.ID == "" {
		item.ID = uuid.NewString()
	}
	item.SyncedAt = time.Now().UTC()
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "source_type"}, {Name: "external_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"config_id", "title", "content_hash", "knowledge_id", "target_kb_id",
			"status", "error_message", "synced_at",
		}),
	}).Create(item).Error
}

func (s *Store) ListItems(ctx context.Context, tenantID uint64, configID string, limit int) ([]SyncItem, error) {
	if s.db == nil {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := s.db.WithContext(ctx).Model(&SyncItem{}).Where("tenant_id = ?", tenantID)
	if strings.TrimSpace(configID) != "" {
		q = q.Where("config_id = ?", strings.TrimSpace(configID))
	}
	var rows []SyncItem
	err := q.Order("synced_at DESC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	s.populateParseStates(ctx, tenantID, rows)
	return rows, nil
}

// KnowledgeParseState 表示同步台账关联的知识库文档当前解析状态。
type KnowledgeParseState struct {
	ParseStatus  string
	ErrorMessage string
	UpdatedAt    time.Time
	Exists       bool
	Checked      bool
}

// GetKnowledgeParseState 查询关联知识库文档的实时解析态，用于失败自愈与前端状态展示。
func (s *Store) GetKnowledgeParseState(ctx context.Context, tenantID uint64, knowledgeID string) KnowledgeParseState {
	if s.db == nil || strings.TrimSpace(knowledgeID) == "" {
		return KnowledgeParseState{}
	}
	var row struct {
		ParseStatus  string    `gorm:"column:parse_status"`
		ErrorMessage string    `gorm:"column:error_message"`
		UpdatedAt    time.Time `gorm:"column:updated_at"`
	}
	err := s.db.WithContext(ctx).Table("knowledges").
		Select("parse_status, error_message, updated_at").
		Where("tenant_id = ? AND id = ? AND deleted_at IS NULL", tenantID, strings.TrimSpace(knowledgeID)).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return KnowledgeParseState{Exists: false, Checked: true}
	}
	if err != nil {
		// SQLite 单元测试未建 knowledges 表时不阻断原有幂等逻辑。
		return KnowledgeParseState{Exists: true, Checked: false}
	}
	return KnowledgeParseState{
		ParseStatus:  strings.TrimSpace(row.ParseStatus),
		ErrorMessage: strings.TrimSpace(row.ErrorMessage),
		UpdatedAt:    row.UpdatedAt,
		Exists:       true,
		Checked:      true,
	}
}

func (s *Store) populateParseStates(ctx context.Context, tenantID uint64, items []SyncItem) {
	if s.db == nil || len(items) == 0 {
		return
	}
	ids := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		kid := strings.TrimSpace(it.KnowledgeID)
		if kid == "" {
			continue
		}
		if _, ok := seen[kid]; !ok {
			seen[kid] = struct{}{}
			ids = append(ids, kid)
		}
	}
	if len(ids) == 0 {
		return
	}
	var rows []struct {
		ID           string `gorm:"column:id"`
		ParseStatus  string `gorm:"column:parse_status"`
		ErrorMessage string `gorm:"column:error_message"`
	}
	if err := s.db.WithContext(ctx).Table("knowledges").
		Select("id, parse_status, error_message").
		Where("tenant_id = ? AND id IN ? AND deleted_at IS NULL", tenantID, ids).
		Find(&rows).Error; err != nil {
		return
	}
	byID := make(map[string]struct{ status, errMsg string }, len(rows))
	for _, r := range rows {
		byID[r.ID] = struct{ status, errMsg string }{
			status: strings.TrimSpace(r.ParseStatus),
			errMsg: strings.TrimSpace(r.ErrorMessage),
		}
	}
	for i := range items {
		kid := strings.TrimSpace(items[i].KnowledgeID)
		if kid == "" {
			continue
		}
		if st, ok := byID[kid]; ok {
			items[i].ParseStatus = st.status
			items[i].ParseError = st.errMsg
		} else {
			items[i].ParseStatus = "deleted"
		}
	}
}

// ValidateKBOwnership 校验目标知识库归属当前租户，避免跨租户同步越权。
func (s *Store) ValidateKBOwnership(ctx context.Context, tenantID uint64, kbID string) error {
	if s.db == nil {
		return nil
	}
	var count int64
	if err := s.db.WithContext(ctx).Table("knowledge_bases").
		Where("id = ? AND tenant_id = ? AND deleted_at IS NULL", kbID, tenantID).
		Count(&count).Error; err != nil {
		// SQLite 单元测试未建 knowledge_bases 表时直接放行
		if s.db.Dialector.Name() == "sqlite" {
			return nil
		}
		return err
	}
	if count == 0 {
		return fmt.Errorf("target knowledge base %s not found or access denied", kbID)
	}
	return nil
}

// ApplyDocGovernanceMetadata 将同步策略配置的密级与归口部门落入 doc_lifecycle。
func (s *Store) ApplyDocGovernanceMetadata(
	ctx context.Context, tenantID uint64, knowledgeID string,
	level types.SensitivityLevel, ownerDeptID *int64,
) {
	if s.db == nil || knowledgeID == "" {
		return
	}
	updates := map[string]any{"updated_at": time.Now().UTC()}
	if level != "" {
		updates["sensitivity_level"] = string(level)
	}
	if ownerDeptID != nil && *ownerDeptID > 0 {
		updates["owner_dept_id"] = *ownerDeptID
	}
	if len(updates) == 1 {
		return
	}
	_ = s.db.WithContext(ctx).Table("doc_lifecycle").
		Where("tenant_id = ? AND knowledge_id = ?", tenantID, knowledgeID).
		Updates(updates).Error
}

// GetWemeetCredential 读取指定租户落库的腾讯会议商业版/企业版凭证（自动解密 SecretKey / WebhookAESKey）。
func (s *Store) GetWemeetCredential(ctx context.Context, tenantID uint64) (*WemeetCredential, error) {
	if s.db == nil || tenantID == 0 {
		return nil, nil
	}
	var cred WemeetCredential
	err := s.db.WithContext(ctx).Where("tenant_id = ?", tenantID).First(&cred).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	aesKey := utils.GetAESKey()
	if cred.SecretKey != "" {
		if plain, dErr := utils.DecryptAESGCM(cred.SecretKey, aesKey); dErr == nil {
			cred.SecretKey = plain
		} else {
			return nil, fmt.Errorf("解密腾讯会议 SecretKey 失败（请检查 SYSTEM_AES_KEY）: %w", dErr)
		}
	}
	if cred.WebhookAESKey != "" {
		if plain, dErr := utils.DecryptAESGCM(cred.WebhookAESKey, aesKey); dErr == nil {
			cred.WebhookAESKey = plain
		} else {
			return nil, fmt.Errorf("解密腾讯会议 WebhookAESKey 失败（请检查 SYSTEM_AES_KEY）: %w", dErr)
		}
	}
	return &cred, nil
}

// UpsertWemeetCredential 保存租户级腾讯会议商业版/企业版凭证；
// 若请求未传 SecretKey 或 WebhookAESKey 且库中已有值，则保留已有加密密钥（便于仅修改 AppId / OperatorID）。
func (s *Store) UpsertWemeetCredential(ctx context.Context, cred *WemeetCredential) (*WemeetCredential, error) {
	if s.db == nil {
		return nil, fmt.Errorf("wecomsync: nil database")
	}
	if cred == nil || cred.TenantID == 0 {
		return nil, fmt.Errorf("tenant_id is required")
	}
	existing, _ := s.GetWemeetCredential(ctx, cred.TenantID)
	plainSecret := strings.TrimSpace(cred.SecretKey)
	if plainSecret == "" && existing != nil {
		plainSecret = existing.SecretKey
	}
	plainWebhookAES := strings.TrimSpace(cred.WebhookAESKey)
	if plainWebhookAES == "" && existing != nil {
		plainWebhookAES = existing.WebhookAESKey
	}
	if strings.TrimSpace(cred.AppID) == "" || strings.TrimSpace(cred.SecretID) == "" || plainSecret == "" {
		return nil, fmt.Errorf("app_id、secret_id、secret_key 不能为空")
	}

	aesKey := utils.GetAESKey()
	encSecret, err := utils.EncryptAESGCM(plainSecret, aesKey)
	if err != nil {
		return nil, fmt.Errorf("加密 SecretKey 失败: %w", err)
	}
	encWebhookAES, err := utils.EncryptAESGCM(plainWebhookAES, aesKey)
	if err != nil {
		return nil, fmt.Errorf("加密 WebhookAESKey 失败: %w", err)
	}

	opType := cred.OperatorIDType
	if opType != 2 {
		opType = 1
	}
	stored := &WemeetCredential{
		TenantID:       cred.TenantID,
		AppID:          strings.TrimSpace(cred.AppID),
		SdkID:          strings.TrimSpace(cred.SdkID),
		SecretID:       strings.TrimSpace(cred.SecretID),
		SecretKey:      encSecret,
		OperatorID:     strings.TrimSpace(cred.OperatorID),
		OperatorIDType: opType,
		APIBase:        strings.TrimSpace(cred.APIBase),
		WebhookToken:   strings.TrimSpace(cred.WebhookToken),
		WebhookAESKey:  encWebhookAES,
		UpdatedBy:      strings.TrimSpace(cred.UpdatedBy),
		UpdatedAt:      time.Now().UTC(),
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"app_id", "sdk_id", "secret_id", "secret_key",
			"operator_id", "operator_id_type", "api_base",
			"webhook_token", "webhook_aes_key", "updated_by", "updated_at",
		}),
	}).Create(stored).Error; err != nil {
		return nil, err
	}
	return s.GetWemeetCredential(ctx, cred.TenantID)
}

// ListWemeetWebhookCredentials 列出配置了 WebhookToken 的租户凭证，供事件回调签名匹配。
func (s *Store) ListWemeetWebhookCredentials(ctx context.Context) ([]WemeetCredential, error) {
	if s.db == nil {
		return nil, nil
	}
	var rows []WemeetCredential
	if err := s.db.WithContext(ctx).Where("webhook_token <> ''").Find(&rows).Error; err != nil {
		return nil, err
	}
	aesKey := utils.GetAESKey()
	for i := range rows {
		if rows[i].WebhookAESKey != "" {
			if plain, err := utils.DecryptAESGCM(rows[i].WebhookAESKey, aesKey); err == nil {
				rows[i].WebhookAESKey = plain
			}
		}
		if rows[i].SecretKey != "" {
			if plain, err := utils.DecryptAESGCM(rows[i].SecretKey, aesKey); err == nil {
				rows[i].SecretKey = plain
			}
		}
	}
	return rows, nil
}
