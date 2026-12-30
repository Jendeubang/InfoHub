package retrieval

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
)

// ScopeGuard 判断调用方是否可以检索知识库，并在允许时收窄检索范围。
// 这是 IM 与 Web 共用的唯一权限漏斗（ADR-004/005）。
type ScopeGuard struct {
	visibility VisibilityLookup
	grants     GrantLookup
}

// VisibilityLookup 读取知识库的可见性级别（public/dept/whitelist）。
type VisibilityLookup interface {
	Level(ctx context.Context, kbID string) (string, error)
}

// SensitivityLookup 是可选能力：读取知识库的密级（PUBLIC/INTERNAL/SENSITIVE/RESTRICTED）。
// 供群聊防串密降级守卫使用，避免高密级知识库即便被设为 public 也在群内泄密。
type SensitivityLookup interface {
	Sensitivity(ctx context.Context, kbID string) (string, error)
}

// GroupDowngradeError 表示群聊防串密策略拒绝了受控/涉密知识库。
type GroupDowngradeError struct {
	KBID   string
	Reason string
}

func (e *GroupDowngradeError) Error() string { return e.Reason }

// GrantLookup 判断该本地用户是否能通过部门授权访问此知识库。
type GrantLookup interface {
	CanAccess(ctx context.Context, localUserID, kbID string) (bool, error)
}

// GrantConfigured 是可选能力：判断知识库是否存在任何授权记录。
// 用于渐进式上线（仅在未配置授权时放行）。
type GrantConfigured interface {
	HasAnyGrant(ctx context.Context, kbID string) (bool, error)
}

// Warning 是非阻塞信号：guard 记录审计日志但放行检索。
// 用于「dept 模式但尚未配置授权」的场景。
type Warning struct{ Message string }

func (w *Warning) Error() string { return w.Message }

func warnUnconfigured(kbID, uid string) error {
	return &Warning{Message: fmt.Sprintf(
		"KB %s is in dept mode but has no grants configured; allowed for user %s (audit only)", kbID, uid)}
}

func NewScopeGuard(v VisibilityLookup, g GrantLookup) *ScopeGuard {
	return &ScopeGuard{visibility: v, grants: g}
}

// Apply 就地收窄检索参数；返回错误时表示拒绝（fail-closed）。
//
// 身份解析：IM 携带 BoundLocalUserID（T-10），Web 回退到 UserIDContextKey。
// 系统管理员跳过收窄（上游已完成授权，guard 不重复校验）。
func (g *ScopeGuard) Apply(ctx context.Context, kbID string, params *types.SearchParams) error {
	if params == nil {
		return nil
	}

	level, err := g.visibility.Level(ctx, kbID)
	if err != nil {
		return fmt.Errorf("visibility lookup: %w", err)
	}

	// 群聊防串密降级（最高优先级，早于 public 放行与系统管理员豁免）：
	// 群聊内 @机器人 时，即便是高管或管理员也绝不允许把部门限定/白名单/涉密库内容答进群聊，
	// 强制仅放行「全员公开 (public) 且非涉密 (PUBLIC/INTERNAL)」的知识库。
	if types.IsIMGroupChatFromContext(ctx) {
		if level != "public" {
			return &GroupDowngradeError{
				KBID:   kbID,
				Reason: fmt.Sprintf("group chat downgrade: KB %s visibility=%s is restricted to DM/Web", kbID, level),
			}
		}
		if sl, ok := g.visibility.(SensitivityLookup); ok {
			sens, sErr := sl.Sensitivity(ctx, kbID)
			if sErr != nil {
				return fmt.Errorf("sensitivity lookup: %w", sErr)
			}
			if sens == string(types.SensitivitySensitive) || sens == string(types.SensitivityRestricted) {
				return &GroupDowngradeError{
					KBID:   kbID,
					Reason: fmt.Sprintf("group chat downgrade: KB %s sensitivity=%s cannot be answered in group chat", kbID, sens),
				}
			}
		}
		return nil
	}

	// public：无需收窄。
	if level == "public" {
		return nil
	}

	// 系统管理员跳过部门可见性收窄（仍受文档生命周期约束）。
	if types.IsSystemAdminFromContext(ctx) {
		return nil
	}

	uid, _ := types.BoundLocalUserIDFromContext(ctx)
	if uid == "" {
		uid, _ = types.UserIDFromContext(ctx)
	}

	// whitelist 与 dept 模式默认均严格 fail-closed（未配置授权意味着禁止普通用户访问）。
	// 仅在显式设置 INFOHUB_ALLOW_UNCONFIGURED_DEPT_KB=true 时，dept 模式保留渐进式上线 warning 放行。
	if level == "dept" {
		if probe, ok := g.grants.(GrantConfigured); ok {
			configured, err := probe.HasAnyGrant(ctx, kbID)
			if err != nil {
				return fmt.Errorf("grant-configured lookup: %w", err)
			}
			if !configured {
				if strings.EqualFold(strings.TrimSpace(os.Getenv("INFOHUB_ALLOW_UNCONFIGURED_DEPT_KB")), "true") {
					return warnUnconfigured(kbID, uid)
				}
				return fmt.Errorf("KB %s is in dept mode with no grants configured (fail-closed)", kbID)
			}
		}
	}

	// 已配置授权——从此处开始严格拒绝（fail-closed）。
	if uid == "" {
		return fmt.Errorf("no local identity for scoped KB %s (fail-closed)", kbID)
	}
	// IM 合成用户（system-N）没有部门映射，直接拒绝。
	if types.IsSyntheticUserID(uid) {
		return fmt.Errorf("synthetic identity %s cannot access scoped KB %s", uid, kbID)
	}

	allowed, err := g.grants.CanAccess(ctx, uid, kbID)
	if err != nil {
		return fmt.Errorf("grant lookup: %w", err)
	}
	if !allowed {
		return fmt.Errorf("user %s denied access to KB %s (visibility=%s)", uid, kbID, level)
	}

	// 保留 id 在知识库集合中：上游 pickPrimary 依赖它（knowledgebase_search.go:261）。
	// 此处收窄 KnowledgeIDs 会经 buildRetrievalParams → RetrieveParams
	// 下推到各检索引擎的 WHERE 条件。
	return nil
}

// LifecycleRule 在 guard 漏斗中执行 status=published 与有效期过滤（ADR-005）。
// T-23 用基于 doc_lifecycle 的真实规则替换了原来的空实现。
//
// Filter 返回本次请求不可召回的文档集合，由 guard 局部持有并传给后置过滤。
// 禁止把该集合放到规则单例字段上：查询扩展会并发调用 HybridSearch，
// 共享 map 会触发 fatal error: concurrent map writes，且会跨请求串数据。
type LifecycleRule interface {
	Filter(ctx context.Context, kbID string, params *types.SearchParams) (map[string]bool, error)
}

// ResultFilter 是 LifecycleRule 的可选扩展：当 SearchParams 没有排除字段时
// （上游限制），对检索结果做后置过滤。
type ResultFilter interface {
	FilterResults(blocked map[string]bool, results []*types.SearchResult) []*types.SearchResult
}

type noopLifecycleRule struct{}

func (noopLifecycleRule) Filter(context.Context, string, *types.SearchParams) (map[string]bool, error) {
	return nil, nil
}
