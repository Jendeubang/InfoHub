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
// 1. Filter()：计算本次请求不可召回的文档集合，并在调用方指定文档子集时
//    收窄 params.KnowledgeIDs；集合作为返回值交给 guard 局部持有。
// 2. FilterResults()：guard 把本次请求的集合传回来做结果后置剔除
//    （上游 SearchParams 没有排除字段，仅靠前置过滤无法保证 AC-06）。
//
// 集合必须请求级隔离：查询扩展会并发调用 HybridSearch，规则实例不能持有
// 共享可变 map，否则会触发 concurrent map writes 并跨请求串数据。
type LifecycleRule struct {
	db *gorm.DB
}

func NewLifecycleRule(db *gorm.DB) *LifecycleRule {
	return &LifecycleRule{db: db}
}

// Filter 计算本次请求不可召回的文档集合，并收窄显式指定的 KnowledgeIDs。
// 返回的 map 只属于本次请求，由 guard 局部持有；规则实例保持无状态，
// 因此查询扩展并发调用 HybridSearch 时不会互相覆盖。
func (r *LifecycleRule) Filter(ctx context.Context, kbID string, params *types.SearchParams) (map[string]bool, error) {
	if params == nil {
		return nil, nil
	}

	var rows []struct {
		KnowledgeID   string
		Status        string
		EffectiveFrom *time.Time
		EffectiveTo   *time.Time
	}
	query := r.db.WithContext(ctx).Table("doc_lifecycle").
		Where("knowledge_base_id = ?", kbID)
	if len(params.KnowledgeIDs) > 0 {
		query = query.Where("knowledge_id IN ?", params.KnowledgeIDs)
	}
	if err := query.
		Select("knowledge_id, status, effective_from, effective_to").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("lifecycle lookup: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil // no lifecycle enrollment -> no gating (legacy documents)
	}

	now := time.Now()
	blocked := make(map[string]bool)
	for _, row := range rows {
		lr := &LifecycleRow{Status: row.Status, EffectiveFrom: row.EffectiveFrom, EffectiveTo: row.EffectiveTo}
		if !IsRetrievable(lr, now) {
			blocked[row.KnowledgeID] = true
		}
	}
	if len(blocked) == 0 {
		return nil, nil
	}

	if len(params.KnowledgeIDs) > 0 {
		kept := make([]string, 0, len(params.KnowledgeIDs))
		for _, id := range params.KnowledgeIDs {
			if !blocked[id] {
				kept = append(kept, id)
			}
		}
		params.KnowledgeIDs = kept
		if len(kept) == 0 {
			return nil, fmt.Errorf("all requested documents are non-retrievable (draft/expired/superseded)")
		}
	}
	return blocked, nil
}

// IsBlocked 判断某文档 ID 是否需要从结果中移除。
func IsBlocked(blocked map[string]bool, knowledgeID string) bool {
	return blocked != nil && blocked[knowledgeID]
}

// FilterResults 从检索结果中剔除被拦截的文档（后置过滤）。
func (r *LifecycleRule) FilterResults(blocked map[string]bool, results []*types.SearchResult) []*types.SearchResult {
	if len(blocked) == 0 {
		return results
	}
	out := make([]*types.SearchResult, 0, len(results))
	for _, res := range results {
		if res != nil && !blocked[res.KnowledgeID] {
			out = append(out, res)
		}
	}
	return out
}
