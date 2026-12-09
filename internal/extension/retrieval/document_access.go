// 按 ID 读取接口（详情 / 预览 / 下载 / 分块详情）的权限守卫。
//
// 这些接口此前只校验知识库级 Viewer/Editor（internal/middleware/kb_access.go），
// 完全不经过 retrieval.guard 的部门可见性与文档生命周期过滤——检索时被拦住的
// draft/expired/superseded/无部门授权文档，猜到 ID 就能直接读原文。
//
// 本文件不新写任何过滤逻辑，直接复用检索漏斗的同一套规则：
//   - ScopeGuard.Apply          部门可见性 / 白名单（含未配置授权时的 fail-open 审计）
//   - LifecycleRule.Filter      status=published + 有效期
//
// 通过 SetDocumentAccessGuard 注册；nil 时保持上游行为（未接线不生效）。
package retrieval

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/Tencent/WeKnora/internal/types"
)

var globalDocAccessGuard atomic.Pointer[DocumentAccessGuard]

// SetGlobalDocumentGuard 注册进程级文档访问守卫（供 handler / agent tools / mcpserver 共用）。
func SetGlobalDocumentGuard(g *DocumentAccessGuard) {
	globalDocAccessGuard.Store(g)
}

// GetGlobalDocumentGuard 返回已注册的文档访问守卫，未注册时返回 nil。
func GetGlobalDocumentGuard() *DocumentAccessGuard {
	return globalDocAccessGuard.Load()
}

// DocumentAccessGuard 校验「按 ID 读取某文档」或「访问某知识库列表」是否被允许。
type DocumentAccessGuard struct {
	scope     *ScopeGuard
	lifecycle LifecycleRule
}

// NewDocumentAccessGuard 构造守卫。两个参数由 container 从现有 DI 注入，
// 与 DecorateKBService 用的是同一组实例，规则完全一致。
func NewDocumentAccessGuard(scope *ScopeGuard, lifecycle LifecycleRule) *DocumentAccessGuard {
	return &DocumentAccessGuard{scope: scope, lifecycle: lifecycle}
}

// CheckKB 校验当前调用者是否满足 kbID 的部门可见性 / 白名单约束。
func (g *DocumentAccessGuard) CheckKB(ctx context.Context, kbID string) error {
	if g == nil || kbID == "" {
		return nil
	}
	params := &types.SearchParams{}
	if err := g.scope.Apply(ctx, kbID, params); err != nil {
		if _, isWarning := err.(*Warning); !isWarning {
			return fmt.Errorf("knowledge base access denied: %w", err)
		}
	}
	return nil
}

// Check 返回 nil 表示允许读取；错误表示应拒绝（403/404）。
// knowledgeID 属于 kbID 由调用方（handler 的 KB 访问校验）保证。
func (g *DocumentAccessGuard) Check(ctx context.Context, kbID, knowledgeID string) error {
	if g == nil || kbID == "" || knowledgeID == "" {
		return nil
	}

	// 用与检索完全相同的参数形态：单文档显式指定。
	params := &types.SearchParams{KnowledgeIDs: []string{knowledgeID}}

	// 1. 部门可见性 / 白名单。Warning（未配置授权）仅审计、放行，
	//    与 retrieval.guard.apply 的语义保持一致。
	if err := g.scope.Apply(ctx, kbID, params); err != nil {
		if _, isWarning := err.(*Warning); !isWarning {
			return fmt.Errorf("document access denied: %w", err)
		}
	}

	// 2. 生命周期：Filter 在请求的所有 KnowledgeIDs 都不可召回时返回错误，
	//    且会收窄 params.KnowledgeIDs——这里正是我们要的「草稿/过期不可读」。
	_, err := g.lifecycle.Filter(ctx, kbID, params)
	return err
}

// FilterKnowledgeList 对文档列表施加 KB 可见性与生命周期过滤（用于 Agent/MCP/批量读接口）。
func (g *DocumentAccessGuard) FilterKnowledgeList(
	ctx context.Context, kbID string, items []*types.Knowledge,
) ([]*types.Knowledge, error) {
	if g == nil || len(items) == 0 {
		return items, nil
	}
	if kbID != "" {
		if err := g.CheckKB(ctx, kbID); err != nil {
			return nil, err
		}
	}
	out := make([]*types.Knowledge, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		targetKB := kbID
		if targetKB == "" {
			targetKB = item.KnowledgeBaseID
		}
		if err := g.Check(ctx, targetKB, item.ID); err == nil {
			out = append(out, item)
		}
	}
	return out, nil
}
