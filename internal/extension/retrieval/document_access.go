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

	"github.com/Tencent/WeKnora/internal/types"
)

// DocumentAccessGuard 校验「按 ID 读取某文档」是否被允许。
type DocumentAccessGuard struct {
	scope     *ScopeGuard
	lifecycle LifecycleRule
}

// NewDocumentAccessGuard 构造守卫。两个参数由 container 从现有 DI 注入，
// 与 DecorateKBService 用的是同一组实例，规则完全一致。
func NewDocumentAccessGuard(scope *ScopeGuard, lifecycle LifecycleRule) *DocumentAccessGuard {
	return &DocumentAccessGuard{scope: scope, lifecycle: lifecycle}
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
