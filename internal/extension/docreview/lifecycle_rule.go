package docreview

import (
	"context"
	"fmt"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// LifecycleRule 实现 retrieval.LifecycleRule：过滤掉未发布或不有效期内
// 的文档（ADR-005）。
// 
// 两阶段执行（均在唯一 guard 漏斗内）：
// 1. Filter()：调用方指定文档子集时收窄 params.KnowledgeIDs。
// 2. BlockedKnowledgeIDs()：不可召回的 ID 集合；guard 将其作为
//    检索结果后置过滤（上游 SearchParams 没有排除字段，
//    仅靠前置过滤无法保证 AC-06）。
type LifecycleRule struct {
	db      *gorm.DB
	blocked map[string]bool // per-request blocked set (set by Filter, read by guard)
}

func NewLifecycleRule(db *gorm.DB) *LifecycleRule {
	return &LifecycleRule{db: db, blocked: make(map[string]bool)}
}

// Filter 计算本知识库不可召回的文档集合，并收窄显式指定的
// KnowledgeIDs。线程安全：T-24 接线时 guard 为每次请求创建一个规则；
// 若共享实例，guard 必须串行化（接线处已说明）。
func (r *LifecycleRule) Filter(ctx context.Context, kbID string, params *types.SearchParams) error {
	if params == nil {
		return nil
	}

	var rows []struct {
		KnowledgeID   string
		Status        string
		EffectiveFrom *time.Time
		EffectiveTo   *time.Time
	}
	if err := r.db.WithContext(ctx).Table("doc_lifecycle").
		Where("knowledge_base_id = ?", kbID).
		Select("knowledge_id, status, effective_from, effective_to").
		Scan(&rows).Error; err != nil {
		return fmt.Errorf("lifecycle lookup: %w", err)
	}
	if len(rows) == 0 {
		return nil // no lifecycle enrollment -> no gating (legacy documents)
	}

	now := time.Now()
	allowed := make(map[string]bool, len(rows))
	r.blocked = make(map[string]bool)
	for _, row := range rows {
		lr := &LifecycleRow{Status: row.Status, EffectiveFrom: row.EffectiveFrom, EffectiveTo: row.EffectiveTo}
		if IsRetrievable(lr, now) {
			allowed[row.KnowledgeID] = true
		} else {
			r.blocked[row.KnowledgeID] = true
		}
	}
	if len(r.blocked) == 0 {
		return nil
	}

	if len(params.KnowledgeIDs) > 0 {
		kept := make([]string, 0, len(params.KnowledgeIDs))
		for _, id := range params.KnowledgeIDs {
			if !r.blocked[id] {
				kept = append(kept, id)
			}
		}
		params.KnowledgeIDs = kept
		if len(kept) == 0 {
			return fmt.Errorf("all requested documents are non-retrievable (draft/expired/superseded)")
		}
	}
	return nil
}

// IsBlocked 判断某文档 ID 是否需要从结果中移除。
func (r *LifecycleRule) IsBlocked(knowledgeID string) bool {
	return r.blocked != nil && r.blocked[knowledgeID]
}

// FilterResults 从检索结果中剔除被拦截的文档（后置过滤）。
func (r *LifecycleRule) FilterResults(results []*types.SearchResult) []*types.SearchResult {
	if len(r.blocked) == 0 {
		return results
	}
	out := make([]*types.SearchResult, 0, len(results))
	for _, res := range results {
		if res != nil && !r.blocked[res.KnowledgeID] {
			out = append(out, res)
		}
	}
	return out
}
