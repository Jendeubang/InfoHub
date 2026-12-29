package modelrouter

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RoutingConfig 全局混合部署路由配置（单行持久化）。
type RoutingConfig struct {
	ID                    int                    `gorm:"column:id;primaryKey" json:"id"`
	CloudEnabled          bool                   `gorm:"column:cloud_enabled" json:"cloud_enabled"`
	CloudAllowedMaxLevel  types.SensitivityLevel `gorm:"column:cloud_allowed_max_level" json:"cloud_allowed_max_level"`
	LocalChatModelID      string                 `gorm:"column:local_chat_model_id" json:"local_chat_model_id"`
	LocalRerankModelID    string                 `gorm:"column:local_rerank_model_id" json:"local_rerank_model_id"`
	LocalVLMModelID       string                 `gorm:"column:local_vlm_model_id" json:"local_vlm_model_id"`
	LocalASRModelID       string                 `gorm:"column:local_asr_model_id" json:"local_asr_model_id"`
	CloudWhitelistDomains string                 `gorm:"column:cloud_whitelist_domains" json:"cloud_whitelist_domains"`
	UpdatedBy             string                 `gorm:"column:updated_by" json:"updated_by"`
	UpdatedAt             time.Time              `gorm:"column:updated_at" json:"updated_at"`
}

func (RoutingConfig) TableName() string { return "hybrid_routing_config" }

type DeptSensitivityRow struct {
	DeptID    int64                  `gorm:"column:dept_id;primaryKey" json:"dept_id"`
	Level     types.SensitivityLevel `gorm:"column:level" json:"level"`
	UpdatedBy string                 `gorm:"column:updated_by" json:"updated_by"`
	UpdatedAt time.Time              `gorm:"column:updated_at" json:"updated_at"`
}

func (DeptSensitivityRow) TableName() string { return "dept_sensitivity" }

type KBSensitivityRow struct {
	KBID      string                 `gorm:"column:kb_id;primaryKey" json:"kb_id"`
	Level     types.SensitivityLevel `gorm:"column:level" json:"level"`
	UpdatedBy string                 `gorm:"column:updated_by" json:"updated_by"`
	UpdatedAt time.Time              `gorm:"column:updated_at" json:"updated_at"`
}

func (KBSensitivityRow) TableName() string { return "kb_sensitivity" }

// Store 抽象敏感级别与路由策略的读写，便于单测注入内存实现。
type Store interface {
	GetConfig(ctx context.Context) (*RoutingConfig, error)
	SaveConfig(ctx context.Context, cfg *RoutingConfig) error
	GetDeptLevels(ctx context.Context, deptIDs []int64) (map[int64]types.SensitivityLevel, error)
	ListDeptLevels(ctx context.Context) ([]DeptSensitivityRow, error)
	SetDeptLevel(ctx context.Context, deptID int64, level types.SensitivityLevel, actor string) error
	GetKBLevels(ctx context.Context, kbIDs []string) (map[string]types.SensitivityLevel, error)
	ListKBLevels(ctx context.Context) ([]KBSensitivityRow, error)
	SetKBLevel(ctx context.Context, kbID string, level types.SensitivityLevel, actor string) error
	GetDocLevels(ctx context.Context, docIDs []string) (map[string]types.SensitivityLevel, error)
	SetDocLevel(ctx context.Context, knowledgeID string, level types.SensitivityLevel) error
	GetUserDeptIDs(ctx context.Context, userID string) ([]int64, error)
	GetKBGrantedDeptIDs(ctx context.Context, kbID string) ([]int64, error)
}

type SQLStore struct {
	db *gorm.DB
}

func NewSQLStore(db *gorm.DB) *SQLStore {
	return &SQLStore{db: db}
}

func defaultRoutingConfig() *RoutingConfig {
	return &RoutingConfig{
		ID:                   1,
		CloudEnabled:         false,
		CloudAllowedMaxLevel: types.SensitivityInternal,
	}
}

func (s *SQLStore) GetConfig(ctx context.Context) (*RoutingConfig, error) {
	if s == nil || s.db == nil {
		return defaultRoutingConfig(), nil
	}
	var cfg RoutingConfig
	err := s.db.WithContext(ctx).Where("id = 1").First(&cfg).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return defaultRoutingConfig(), nil
		}
		return nil, err
	}
	return &cfg, nil
}

func (s *SQLStore) SaveConfig(ctx context.Context, cfg *RoutingConfig) error {
	if cfg == nil {
		return errors.New("config is nil")
	}
	if cfg.CloudAllowedMaxLevel != types.SensitivityPublic && cfg.CloudAllowedMaxLevel != types.SensitivityInternal {
		return fmt.Errorf("cloud_allowed_max_level must be PUBLIC or INTERNAL, got %q", cfg.CloudAllowedMaxLevel)
	}
	cfg.ID = 1
	cfg.UpdatedAt = time.Now().UTC()
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		UpdateAll: true,
	}).Create(cfg).Error
}

func (s *SQLStore) GetDeptLevels(ctx context.Context, deptIDs []int64) (map[int64]types.SensitivityLevel, error) {
	out := make(map[int64]types.SensitivityLevel)
	if len(deptIDs) == 0 || s == nil || s.db == nil {
		return out, nil
	}
	var rows []DeptSensitivityRow
	if err := s.db.WithContext(ctx).Where("dept_id IN ?", deptIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.DeptID] = r.Level
	}
	return out, nil
}

func (s *SQLStore) ListDeptLevels(ctx context.Context) ([]DeptSensitivityRow, error) {
	var rows []DeptSensitivityRow
	if err := s.db.WithContext(ctx).Order("dept_id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *SQLStore) SetDeptLevel(ctx context.Context, deptID int64, level types.SensitivityLevel, actor string) error {
	if _, ok := types.ParseSensitivityLevel(string(level)); !ok {
		return fmt.Errorf("invalid sensitivity level: %q", level)
	}
	row := DeptSensitivityRow{
		DeptID:    deptID,
		Level:     level,
		UpdatedBy: actor,
		UpdatedAt: time.Now().UTC(),
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "dept_id"}},
		UpdateAll: true,
	}).Create(&row).Error
}

func (s *SQLStore) GetKBLevels(ctx context.Context, kbIDs []string) (map[string]types.SensitivityLevel, error) {
	out := make(map[string]types.SensitivityLevel)
	if len(kbIDs) == 0 || s == nil || s.db == nil {
		return out, nil
	}
	var rows []KBSensitivityRow
	if err := s.db.WithContext(ctx).Where("kb_id IN ?", kbIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.KBID] = r.Level
	}
	return out, nil
}

func (s *SQLStore) ListKBLevels(ctx context.Context) ([]KBSensitivityRow, error) {
	var rows []KBSensitivityRow
	if err := s.db.WithContext(ctx).Order("kb_id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *SQLStore) SetKBLevel(ctx context.Context, kbID string, level types.SensitivityLevel, actor string) error {
	if _, ok := types.ParseSensitivityLevel(string(level)); !ok {
		return fmt.Errorf("invalid sensitivity level: %q", level)
	}
	// 强校验：知识库密级不得低于已授权部门基线的最高密级。
	deptIDs, err := s.GetKBGrantedDeptIDs(ctx, kbID)
	if err != nil {
		return err
	}
	if len(deptIDs) > 0 {
		deptLevels, err := s.GetDeptLevels(ctx, deptIDs)
		if err != nil {
			return err
		}
		for deptID, deptLv := range deptLevels {
			if level.Rank() < deptLv.Rank() {
				return fmt.Errorf("KB sensitivity %s cannot be lower than granted department %d baseline %s", level, deptID, deptLv)
			}
		}
	}
	row := KBSensitivityRow{
		KBID:      kbID,
		Level:     level,
		UpdatedBy: actor,
		UpdatedAt: time.Now().UTC(),
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "kb_id"}},
		UpdateAll: true,
	}).Create(&row).Error
}

func (s *SQLStore) GetDocLevels(ctx context.Context, docIDs []string) (map[string]types.SensitivityLevel, error) {
	out := make(map[string]types.SensitivityLevel)
	if len(docIDs) == 0 || s == nil || s.db == nil {
		return out, nil
	}
	var rows []struct {
		KnowledgeID      string
		SensitivityLevel *string
	}
	if err := s.db.WithContext(ctx).Table("doc_lifecycle").
		Where("knowledge_id IN ?", docIDs).
		Select("knowledge_id, sensitivity_level").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.SensitivityLevel != nil && *r.SensitivityLevel != "" {
			lv, _ := types.FailClosedSensitivityLevel(*r.SensitivityLevel)
			out[r.KnowledgeID] = lv
		}
	}
	return out, nil
}

func (s *SQLStore) SetDocLevel(ctx context.Context, knowledgeID string, level types.SensitivityLevel) error {
	if _, ok := types.ParseSensitivityLevel(string(level)); !ok {
		return fmt.Errorf("invalid sensitivity level: %q", level)
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	isSysAdmin := types.IsSystemAdminFromContext(ctx)
	if tenantID == 0 && !isSysAdmin {
		return fmt.Errorf("tenant_id is required to update document sensitivity")
	}
	q := s.db.WithContext(ctx).Table("doc_lifecycle").Where("knowledge_id = ?", knowledgeID)
	if tenantID > 0 && !isSysAdmin {
		q = q.Where("tenant_id = ?", tenantID)
	}
	res := q.Updates(map[string]any{"sensitivity_level": string(level), "updated_at": time.Now().UTC()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("doc_lifecycle row not found for knowledge %s", knowledgeID)
	}
	return nil
}

func (s *SQLStore) GetUserDeptIDs(ctx context.Context, userID string) ([]int64, error) {
	if userID == "" || s == nil || s.db == nil {
		return nil, nil
	}
	var ids []int64
	err := s.db.WithContext(ctx).Table("user_dept_map m").
		Joins("JOIN wecom_user u ON u.id = m.user_id").
		Where("(u.local_user_id = ? OR u.userid = ?) AND u.status = ? AND u.deleted_at IS NULL",
			userID, userID, "active").
		Pluck("m.dept_id", &ids).Error
	return ids, err
}

func (s *SQLStore) GetKBGrantedDeptIDs(ctx context.Context, kbID string) ([]int64, error) {
	if kbID == "" || s == nil || s.db == nil {
		return nil, nil
	}
	var ids []int64
	err := s.db.WithContext(ctx).Table("kb_dept_grant").
		Where("kb_id = ?", kbID).
		Pluck("dept_id", &ids).Error
	return ids, err
}
