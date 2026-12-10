// Package openapi 提供面向外部软件与业务系统（ERP/OA/CRM/BI/自研 Agent）的
// 标准数据中台开放网关（/api/open/v1/*），内置 API Key 能力校验、受控员工身份透传
// （X-Acting-User-ID）、令牌桶限流、external_id 幂等同步与全量元数据审计。
package openapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Tencent/WeKnora/internal/types"
)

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

// Store 封装开放网关的外部主键映射与员工身份核验查询。
type Store struct {
	db *gorm.DB
}

func NewStore(db *gorm.DB) *Store {
	if db != nil && db.Dialector.Name() == "sqlite" {
		_ = db.AutoMigrate(&ExternalDocMapping{})
	}
	return &Store{db: db}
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
		// 若该用户绑定了企微目录且已离职，同样拦截。
		var disabledCnt int64
		_ = s.db.WithContext(ctx).Table("wecom_user").
			Where("tenant_id = ? AND local_user_id = ? AND status != ? AND deleted_at IS NULL", tenantID, localUser.ID, "active").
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
		Where("tenant_id = ? AND userid = ? AND deleted_at IS NULL", tenantID, ident).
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
