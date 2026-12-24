// Package retrieval 的权限状态帮助器：把“本轮检索是否发生过可见性拒绝”
// 记录到请求级 context，供生成阶段和兜底话术使用。
package retrieval

import (
	"context"
	"sync"

	"github.com/Tencent/WeKnora/internal/types"
)

// PermissionDeniedReply 是权限守卫拒绝后对用户的统一话术。
// 只在确实发生可见性拒绝且没有有权来源支撑答案时使用。
const PermissionDeniedReply = "当前问题涉及你没有权限访问的知识库。若需检索，请联系管理员申请相应权限。"

// GroupDowngradedReply 是群聊防串密降级拦截后的统一话术，引导用户在私聊中按个人权限检索。
const GroupDowngradedReply = "为防止跨部门泄密，群聊 @机器人 仅允许回答全员公开且非涉密知识库内容；涉及部门限定或内部敏感资料，请私聊机器人按您的个人权限查询。"

// PermissionDeniedPromptNote 在发生权限拒绝时注入系统提示词。
// 目的：避免模型把“无权限”误表述成“知识库中没有相关内容”。
const PermissionDeniedPromptNote = `

## Permission boundary note (system-owned)
At least one requested knowledge base was denied to this user by the visibility guard.
If no cited source from an authorized knowledge base supports the answer, do not say that the knowledge base has no relevant content.
Reply with this exact sentence: 当前问题涉及你没有权限访问的知识库。若需检索，请联系管理员申请相应权限。
`

// PermissionState 是请求级可变状态；只由当前请求读写，不跨请求共享。
type PermissionState struct {
	mu              sync.Mutex
	denied          bool
	groupDowngraded bool
	kbIDs           map[string]struct{}
}

// WithPermissionState 把权限状态注入 context。重复调用复用已有状态。
func WithPermissionState(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if state, ok := ctx.Value(types.PermissionStateContextKey).(*PermissionState); ok && state != nil {
		return ctx
	}
	return context.WithValue(ctx, types.PermissionStateContextKey, &PermissionState{kbIDs: make(map[string]struct{})})
}

// WithFreshPermissionState 强制绑定全新的权限状态，用于隔离外层枚举裁剪与内层实际检索的拒绝标记。
func WithFreshPermissionState(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, types.PermissionStateContextKey, &PermissionState{kbIDs: make(map[string]struct{})})
}

// MarkPermissionDenied 记录一次可见性拒绝。
func MarkPermissionDenied(ctx context.Context, kbID string) {
	if ctx == nil {
		return
	}
	state, ok := ctx.Value(types.PermissionStateContextKey).(*PermissionState)
	if !ok || state == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	state.denied = true
	if state.kbIDs == nil {
		state.kbIDs = make(map[string]struct{})
	}
	if kbID != "" {
		state.kbIDs[kbID] = struct{}{}
	}
}

// PermissionDenied 返回本轮是否发生过可见性拒绝。
func PermissionDenied(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	state, ok := ctx.Value(types.PermissionStateContextKey).(*PermissionState)
	if !ok || state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.denied
}

// MarkGroupDowngraded 记录本轮检索因群聊防串密降级而拦截了受控/涉密知识库。
func MarkGroupDowngraded(ctx context.Context, kbID string) {
	if ctx == nil {
		return
	}
	state, ok := ctx.Value(types.PermissionStateContextKey).(*PermissionState)
	if !ok || state == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	state.denied = true
	state.groupDowngraded = true
	if state.kbIDs == nil {
		state.kbIDs = make(map[string]struct{})
	}
	if kbID != "" {
		state.kbIDs[kbID] = struct{}{}
	}
}

// GroupDowngraded 返回本轮是否因群聊防串密降级拦截过知识库。
func GroupDowngraded(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	state, ok := ctx.Value(types.PermissionStateContextKey).(*PermissionState)
	if !ok || state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.groupDowngraded
}
