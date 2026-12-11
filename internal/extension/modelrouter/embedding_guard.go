package modelrouter

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
)

// ErrCloudEmbeddingForbiddenForSensitiveKB 表示涉密或核心机密知识库不允许绑定或使用云端向量模型。
var ErrCloudEmbeddingForbiddenForSensitiveKB = errors.New("敏感/机密知识库禁止使用云端向量模型")

// KBEmbeddingReader 为 Store 的可选扩展接口，用于读取知识库当前绑定的向量模型 ID。
type KBEmbeddingReader interface {
	GetKBEmbeddingModelID(ctx context.Context, kbID string) (string, error)
	ListKBEmbeddingModelIDs(ctx context.Context) (map[string]string, error)
}

// GetKBEmbeddingModelID 查询指定知识库当前绑定的 embedding_model_id。
func (s *SQLStore) GetKBEmbeddingModelID(ctx context.Context, kbID string) (string, error) {
	if s == nil || s.db == nil || strings.TrimSpace(kbID) == "" {
		return "", nil
	}
	var embID string
	err := s.db.WithContext(ctx).Table("knowledge_bases").
		Select("embedding_model_id").
		Where("id = ? AND deleted_at IS NULL", strings.TrimSpace(kbID)).
		Scan(&embID).Error
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(embID), nil
}

// ListKBEmbeddingModelIDs 批量返回全部未删除知识库的 embedding_model_id 映射，供混合部署台展示与前置校验。
func (s *SQLStore) ListKBEmbeddingModelIDs(ctx context.Context) (map[string]string, error) {
	out := make(map[string]string)
	if s == nil || s.db == nil {
		return out, nil
	}
	var rows []struct {
		ID               string `gorm:"column:id"`
		EmbeddingModelID string `gorm:"column:embedding_model_id"`
	}
	if err := s.db.WithContext(ctx).Table("knowledge_bases").
		Select("id, embedding_model_id").
		Where("deleted_at IS NULL").
		Find(&rows).Error; err != nil {
		return out, err
	}
	for _, r := range rows {
		out[r.ID] = strings.TrimSpace(r.EmbeddingModelID)
	}
	return out, nil
}

// ValidateEmbeddingModelForLevel 校验指定向量模型是否满足目标数据密级的本地化要求。
// 仅当目标密级为 SENSITIVE / RESTRICTED（仅限本地AI）时强制要求 source=local。
func ValidateEmbeddingModelForLevel(
	ctx context.Context,
	modelSvc ModelCatalogLister,
	level types.SensitivityLevel,
	embeddingModelID string,
) error {
	if !level.RequiresLocal() {
		return nil
	}
	if modelSvc == nil {
		return nil
	}
	id := strings.TrimSpace(embeddingModelID)
	if id == "" {
		return fmt.Errorf("%w：当前未绑定向量模型，请先绑定本地向量模型（如 bge-m3）", ErrCloudEmbeddingForbiddenForSensitiveKB)
	}
	m, err := modelSvc.GetModelByID(ctx, id)
	if err != nil || m == nil {
		return fmt.Errorf("%w：无法核验向量模型(%s)，请改用本地向量模型（source=local）", ErrCloudEmbeddingForbiddenForSensitiveKB, id)
	}
	if !types.IsLocalModel(m) {
		return fmt.Errorf(
			"%w：知识库密级为「%s」，禁止使用云端向量模型「%s」，请先切换为内网本地向量模型（如 bge-m3）",
			ErrCloudEmbeddingForbiddenForSensitiveKB,
			sensitivityDisplayName(level),
			m.Name,
		)
	}
	return nil
}

// ValidateKBUpgradeToLevel 在调整知识库密级前校验：升级为内部敏感/核心机密时，该知识库当前绑定的向量模型必须为本地模型。
func (r *Router) ValidateKBUpgradeToLevel(
	ctx context.Context,
	modelSvc ModelCatalogLister,
	kbID string,
	nextLevel types.SensitivityLevel,
) error {
	if r == nil || r.store == nil || !nextLevel.RequiresLocal() {
		return nil
	}
	reader, ok := r.store.(KBEmbeddingReader)
	if !ok {
		return nil
	}
	embID, err := reader.GetKBEmbeddingModelID(ctx, kbID)
	if err != nil {
		return fmt.Errorf("核验知识库向量模型失败: %w", err)
	}
	if embID == "" {
		return nil
	}
	return ValidateEmbeddingModelForLevel(ctx, modelSvc, nextLevel, embID)
}

// ValidateKBEmbeddingForSensitivity 在修改知识库向量模型或文档入库前执行硬拦截：
// 若该知识库已显式标为「内部敏感 / 核心机密」，禁止绑定或使用云端向量模型，防止文档原文在向量化阶段出域。
func (r *Router) ValidateKBEmbeddingForSensitivity(
	ctx context.Context,
	modelSvc ModelCatalogLister,
	kbID string,
	embeddingModelID string,
) error {
	if r == nil || r.store == nil || strings.TrimSpace(kbID) == "" {
		return nil
	}
	kbLevels, err := r.store.GetKBLevels(ctx, []string{strings.TrimSpace(kbID)})
	if err != nil {
		return nil
	}
	lv, exists := kbLevels[strings.TrimSpace(kbID)]
	if !exists || !lv.RequiresLocal() {
		return nil
	}
	return ValidateEmbeddingModelForLevel(ctx, modelSvc, lv, embeddingModelID)
}

func sensitivityDisplayName(level types.SensitivityLevel) string {
	switch level {
	case types.SensitivityPublic:
		return "公开 · 可用云端AI"
	case types.SensitivityInternal:
		return "内部普通 · 可用云端AI"
	case types.SensitivitySensitive:
		return "内部敏感 · 仅限本地AI"
	case types.SensitivityRestricted:
		return "核心机密 · 仅限本地AI"
	default:
		return string(level)
	}
}
