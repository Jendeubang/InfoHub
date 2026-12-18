// Package hookbus is a tiny dependency-free registry that lets the knowledge
// lifecycle signal an "atomic completed" transition without importing the
// outbound sync extension (which itself imports application types).
package hookbus

import (
	"context"
	"sync"
)

// Hook receives completed knowledge transitions.
type Hook interface {
	OnCompleted(ctx context.Context, tenantID uint64, knowledgeID string) error
}

// LifecycleHook receives KB/document lifecycle mutations (rename, delete,
// sensitivity change, expiry/deprecation) so lexiangsync can automatically
// provision/rename folders or revoke previously synced remote copies.
type LifecycleHook interface {
	OnKBRenamed(ctx context.Context, tenantID uint64, kbID, newName string)
	OnKBLevelChanged(ctx context.Context, tenantID uint64, kbID, level string)
	OnDocDeleted(ctx context.Context, tenantID uint64, knowledgeID string)
	OnDocLevelChanged(ctx context.Context, tenantID uint64, knowledgeID, level string)
	OnDocStatusChanged(ctx context.Context, tenantID uint64, knowledgeID, status string)
}

var (
	mu             sync.RWMutex
	hooks          []Hook
	lifecycleHooks []LifecycleHook
)

// Register adds a hook. It is typically called once by the container.
func Register(h Hook) {
	if h == nil {
		return
	}
	mu.Lock()
	hooks = append(hooks, h)
	mu.Unlock()
}

// RegisterLifecycle adds a lifecycle hook.
func RegisterLifecycle(h LifecycleHook) {
	if h == nil {
		return
	}
	mu.Lock()
	lifecycleHooks = append(lifecycleHooks, h)
	mu.Unlock()
}

// Clear removes all hooks (test isolation).
func Clear() {
	mu.Lock()
	hooks = nil
	lifecycleHooks = nil
	mu.Unlock()
}

func snapshotLifecycle() []LifecycleHook {
	mu.RLock()
	defer mu.RUnlock()
	return append([]LifecycleHook(nil), lifecycleHooks...)
}

func NotifyKBRenamed(ctx context.Context, tenantID uint64, kbID, newName string) {
	if kbID == "" || newName == "" {
		return
	}
	for _, h := range snapshotLifecycle() {
		h.OnKBRenamed(ctx, tenantID, kbID, newName)
	}
}

func NotifyKBLevelChanged(ctx context.Context, tenantID uint64, kbID, level string) {
	if kbID == "" || level == "" {
		return
	}
	for _, h := range snapshotLifecycle() {
		h.OnKBLevelChanged(ctx, tenantID, kbID, level)
	}
}

func NotifyDocDeleted(ctx context.Context, tenantID uint64, knowledgeID string) {
	if knowledgeID == "" {
		return
	}
	for _, h := range snapshotLifecycle() {
		h.OnDocDeleted(ctx, tenantID, knowledgeID)
	}
}

func NotifyDocLevelChanged(ctx context.Context, tenantID uint64, knowledgeID, level string) {
	if knowledgeID == "" || level == "" {
		return
	}
	for _, h := range snapshotLifecycle() {
		h.OnDocLevelChanged(ctx, tenantID, knowledgeID, level)
	}
}

func NotifyDocStatusChanged(ctx context.Context, tenantID uint64, knowledgeID, status string) {
	if knowledgeID == "" || status == "" {
		return
	}
	for _, h := range snapshotLifecycle() {
		h.OnDocStatusChanged(ctx, tenantID, knowledgeID, status)
	}
}

// Notify delivers the completion event to all registered hooks. It is
// best-effort by design: a sync failure must not roll back a parse completion.
func Notify(ctx context.Context, tenantID uint64, knowledgeID string) {
	if knowledgeID == "" {
		return
	}
	mu.RLock()
	snapshot := append([]Hook(nil), hooks...)
	mu.RUnlock()
	for _, h := range snapshot {
		_ = h.OnCompleted(ctx, tenantID, knowledgeID)
	}
}
