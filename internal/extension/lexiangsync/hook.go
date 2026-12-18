package lexiangsync

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/lexiangsync/hookbus"
	"github.com/Tencent/WeKnora/internal/logger"
)

const completionHookDedupWindow = 5 * time.Minute

// CompletionHookImpl converts an atomic parse-completed transition into one
// sync job. It is idempotent per (tenant, knowledge) within a short window so
// the three hook sites (subtask promote, zero-subtask completion and indexed
// state completion) cannot enqueue three jobs for one document.
type CompletionHookImpl struct {
	enqueuer Enqueuer
	mu       sync.Mutex
	seen     map[string]time.Time
}

// NewCompletionHook wires the hook to a service/enqueuer.
func NewCompletionHook(enqueuer Enqueuer) *CompletionHookImpl {
	return &CompletionHookImpl{enqueuer: enqueuer, seen: make(map[string]time.Time)}
}

var _ CompletionHook = (*CompletionHookImpl)(nil)

// OnCompleted implements CompletionHook.
func (h *CompletionHookImpl) OnCompleted(ctx context.Context, tenantID uint64, knowledgeID string) error {
	if h == nil || h.enqueuer == nil {
		return nil
	}
	if knowledgeID == "" {
		return fmt.Errorf("%w: empty knowledge id", ErrInvalidParam)
	}
	key := fmt.Sprintf("%d|%s", tenantID, knowledgeID)
	h.mu.Lock()
	now := time.Now()
	if last, ok := h.seen[key]; ok && now.Sub(last) < completionHookDedupWindow {
		h.mu.Unlock()
		return nil
	}
	h.seen[key] = now
	// Bound memory without a sweeper goroutine.
	if len(h.seen) > 1024 {
		for k, at := range h.seen {
			if now.Sub(at) > completionHookDedupWindow {
				delete(h.seen, k)
			}
		}
	}
	h.mu.Unlock()

	_, err := h.enqueuer.Enqueue(ctx, TriggerRequest{
		SourceType: SourceKBDocument, SourceID: knowledgeID,
	})
	if err != nil {
		h.mu.Lock()
		delete(h.seen, key)
		h.mu.Unlock()
		// 未绑定乐享映射的知识库（例如纯本地涉密库）属于正常跳过，不视作 Hook 失败。
		if errors.Is(err, ErrMappingNotFound) {
			return nil
		}
	}
	return err
}

var (
	hooksMu sync.RWMutex
	hooks   []CompletionHook
)

// RegisterCompletionHook is called once by the container in real mode.
func RegisterCompletionHook(h CompletionHook) {
	if h == nil {
		return
	}
	hooksMu.Lock()
	hooks = append(hooks, h)
	hooksMu.Unlock()
	// Lifecycle packages depend on hookbus to avoid importing this extension.
	hookbus.Register(h)
}

// ClearCompletionHooks is only used by tests to isolate global state.
func ClearCompletionHooks() {
	hooksMu.Lock()
	hooks = nil
	hooksMu.Unlock()
	hookbus.Clear()
}

// NotifyKnowledgeCompleted is called from the three atomic "completed"
// transition points in the knowledge lifecycle. It is deliberately
// best-effort: a sync hook failure must never roll back a parse completion.
// KB transfer clones intentionally do not call this; the checksum reaper
// covers that bypass path.
func NotifyKnowledgeCompleted(ctx context.Context, tenantID uint64, knowledgeID string) {
	if knowledgeID == "" {
		return
	}
	hooksMu.RLock()
	snapshot := append([]CompletionHook(nil), hooks...)
	hooksMu.RUnlock()
	for _, h := range snapshot {
		if err := h.OnCompleted(ctx, tenantID, knowledgeID); err != nil {
			logger.Warnf(ctx, "[lexiangsync] completion hook failed: %v", err)
		}
	}
}
