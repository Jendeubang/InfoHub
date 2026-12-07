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

var (
	mu    sync.RWMutex
	hooks []Hook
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

// Clear removes all hooks (test isolation).
func Clear() {
	mu.Lock()
	hooks = nil
	mu.Unlock()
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
