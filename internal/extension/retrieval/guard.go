// Package retrieval 实现唯一的检索 guard 漏斗（ADR-004/005）。
//
// 它装饰 interfaces.KnowledgeBaseService，对 HybridSearch /
// HybridSearchWithRerank 施加权限收窄——这是 Web、IM、Agent、FAQ 与
// HTTP API 的唯一汇聚点（已核实 12 处调用）。
// 其余接口方法通过 Go 嵌入自动转发，因此上游行为不受影响
// （纯增量，ADR-006）。
package retrieval

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// GuardService 为 KnowledgeBaseService 包装一层权限守卫。
// 嵌入接口意味着未重写的方法自动转发给内部实现；
// 这里只重写两个检索方法。
type GuardService struct {
	interfaces.KnowledgeBaseService // embedded: all other methods forward
	scope                           *ScopeGuard
	lifecycle                       LifecycleRule
	audit                           interfaces.AuditLogService
}

// NewGuardService 构造带守卫的服务。
func NewGuardService(
	inner interfaces.KnowledgeBaseService,
	scope *ScopeGuard,
	audit interfaces.AuditLogService,
) *GuardService {
	return &GuardService{
		KnowledgeBaseService: inner,
		scope:                scope,
		lifecycle:            noopLifecycleRule{}, // T-23/MS2: swap real rule when doc_lifecycle lands
		audit:                audit,
	}
}

// SetLifecycleRule 用真实规则替换空实现
// （T-23/T-24 基于 doc_lifecycle 的规则）。仅在 DI 接线处调用。
func (g *GuardService) SetLifecycleRule(rule LifecycleRule) {
	if rule != nil {
		g.lifecycle = rule
	}
}

// apply 在这个唯一漏斗中执行两类过滤：
// 1. 权限范围（当前已启用）
// 2. 生命周期状态 + 有效期（T-23/MS2 前仅有框架）
//
// 返回的 blocked 集合是本次请求局部变量，绝不共享给其他并发请求。
func (g *GuardService) apply(ctx context.Context, kbID string, params *types.SearchParams) (map[string]bool, error) {
	if err := g.scope.Apply(ctx, kbID, params); err != nil {
		// Warning（如 dept 模式未配置授权）仅审计、放行。
		if w, ok := err.(*Warning); ok {
			g.recordAudit(ctx, kbID, "retrieval.guard_warning", w.Message)
		} else if gd, ok := err.(*GroupDowngradeError); ok {
			MarkGroupDowngraded(ctx, kbID)
			g.recordAudit(ctx, kbID, "retrieval.group_downgrade_blocked", gd.Reason)
			return nil, err
		} else {
			MarkPermissionDenied(ctx, kbID)
			g.recordDenial(ctx, kbID, err)
			return nil, err
		}
	}
	blocked, err := g.lifecycle.Filter(ctx, kbID, params)
	if err != nil {
		g.recordDenial(ctx, kbID, err)
		return nil, err
	}
	return blocked, nil
}

// uniqueStrings 保持顺序去重，用于合并/规范化检索范围。
func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// scopedSearch 对一次检索涉及的所有 KB 逐一施加 guard。
//
// 上游 search pipeline 会把多个共享同一 embedding 模型的 KB 合并成一次
// HybridSearch：primaryKB 只是参数，params.KnowledgeBaseIDs 才是实际检索范围。
// 如果只校验 primaryKB，用户有第一个 KB 的权限就能越过第二个 KB 的部门限制。
// 这里必须校验每一个实际检索目标，并把无权限的 KB 从范围里剔除。
func (g *GuardService) scopedSearch(
	ctx context.Context, primaryKB string, params *types.SearchParams,
) (map[string]bool, string, *types.SearchParams, bool) {
	if params == nil {
		return nil, primaryKB, nil, false
	}

	scoped := *params
	requested := uniqueStrings(scoped.KnowledgeBaseIDs)
	if len(requested) == 0 {
		requested = []string{primaryKB}
	}

	// primaryKB 决定 embedding/KB 类型配置，即使它不在实际检索范围里也必须校验。
	toCheck := uniqueStrings(append([]string{primaryKB}, requested...))

	blocked := make(map[string]bool)
	denied := make(map[string]bool)
	for _, kbID := range toCheck {
		// 每个 KB 使用独立副本，防止多 KB 循环中 lifecycle.Filter 原地覆盖共享的 KnowledgeIDs。
		kbParams := scoped
		if len(scoped.KnowledgeIDs) > 0 {
			kbParams.KnowledgeIDs = append([]string(nil), scoped.KnowledgeIDs...)
		}
		kbBlocked, err := g.apply(ctx, kbID, &kbParams)
		if err != nil {
			denied[kbID] = true
			continue
		}
		for id := range kbBlocked {
			blocked[id] = true
		}
	}

	if len(scoped.KnowledgeIDs) > 0 && len(blocked) > 0 {
		kept := make([]string, 0, len(scoped.KnowledgeIDs))
		for _, id := range scoped.KnowledgeIDs {
			if !blocked[id] {
				kept = append(kept, id)
			}
		}
		scoped.KnowledgeIDs = kept
		if len(kept) == 0 {
			return blocked, "", nil, false
		}
	}

	allowed := make([]string, 0, len(requested))
	for _, kbID := range requested {
		if !denied[kbID] {
			allowed = append(allowed, kbID)
		}
	}
	if len(allowed) == 0 {
		return blocked, "", nil, false
	}

	effectivePrimary := primaryKB
	if denied[effectivePrimary] || !containsString(allowed, effectivePrimary) {
		effectivePrimary = allowed[0]
	}
	scoped.KnowledgeBaseIDs = allowed
	return blocked, effectivePrimary, &scoped, true
}

// postFilter 应用可选的结果级生命周期过滤（T-23/T-24）。
// 调用方未指定 KnowledgeIDs 时，仅靠前置过滤无法排除不可召回文档——
// 上游 SearchParams 没有排除字段。blocked 来自 apply 的请求级返回值。
func (g *GuardService) postFilter(blocked map[string]bool, results []*types.SearchResult) []*types.SearchResult {
	if len(blocked) == 0 {
		return results
	}
	if rf, ok := g.lifecycle.(ResultFilter); ok {
		return rf.FilterResults(blocked, results)
	}
	return results
}

// HybridSearch 是带守卫的重写方法。
func (g *GuardService) HybridSearch(
	ctx context.Context, id string, params types.SearchParams,
) ([]*types.SearchResult, error) {
	blocked, primary, scoped, ok := g.scopedSearch(ctx, id, &params)
	if !ok || scoped == nil {
		return []*types.SearchResult{}, nil
	}
	results, err := g.KnowledgeBaseService.HybridSearch(ctx, primary, *scoped)
	if err != nil {
		return nil, err
	}
	return g.postFilter(blocked, results), nil
}

// HybridSearchWithRerank 同样加守卫——HTTP API 直接调用它，
// 不设防会绕过整个漏斗。
func (g *GuardService) HybridSearchWithRerank(
	ctx context.Context, id string, params types.SearchParams,
) (*types.RetrievalResult, error) {
	blocked, primary, scoped, ok := g.scopedSearch(ctx, id, &params)
	if !ok || scoped == nil {
		return &types.RetrievalResult{Results: []*types.SearchResult{}}, nil
	}
	result, err := g.KnowledgeBaseService.HybridSearchWithRerank(ctx, primary, *scoped)
	if err != nil {
		return nil, err
	}
	if result != nil {
		result.Results = g.postFilter(blocked, result.Results)
	}
	return result, nil
}

// recordDenial 写入一条 access_denied 审计记录。
func (g *GuardService) recordDenial(ctx context.Context, kbID string, reason error) {
	g.recordAudit(ctx, kbID, "retrieval.access_denied", fmt.Sprintf("%v", reason))
}

// recordAudit 在审计服务可用时写入记录。审计尽力而为：
// 日志失败绝不能把一个正常判定变成 500 错误。
func (g *GuardService) recordAudit(ctx context.Context, kbID, action, message string) {
	if g.audit == nil {
		return
	}
	uid, _ := types.BoundLocalUserIDFromContext(ctx)
	if uid == "" {
		uid, _ = types.UserIDFromContext(ctx)
	}
	details, _ := json.Marshal(map[string]string{"reason": message})
	outcome := types.AuditOutcome("failure")
	if action == "retrieval.guard_warning" {
		outcome = types.AuditOutcome("success") // allowed, with warning
	}
	entry := &types.AuditLog{
		Action:      types.AuditAction(action),
		ActorUserID: uid,
		ScopeType:   "knowledge_base",
		ScopeID:     kbID,
		Outcome:     outcome,
		Details:     types.JSON(details),
	}
	if tid, ok := types.TenantIDFromContext(ctx); ok {
		entry.TenantID = tid
	}
	if err := g.audit.Log(ctx, entry); err != nil {
		logger.Warnf(ctx, "[Guard] audit %s failed: %v", action, err)
	}
}
