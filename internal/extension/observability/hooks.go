package observability

import (
	"context"
	"sync"

	"github.com/Tencent/WeKnora/internal/types"
)

var (
	defaultStoreMu sync.RWMutex
	defaultStore   *Store
)

// SetDefault 设置全局 store，由容器接线时调用。
func SetDefault(store *Store) {
	defaultStoreMu.Lock()
	defer defaultStoreMu.Unlock()
	defaultStore = store
}

func current() *Store {
	defaultStoreMu.RLock()
	defer defaultStoreMu.RUnlock()
	return defaultStore
}

// RecordPipelineEvent 由 chat pipeline 调用，记录一条 pipeline 事件。
func RecordPipelineEvent(ctx context.Context, stage, action string, fields map[string]interface{}) {
	if store := current(); store != nil {
		store.Record(ctx, stage, action, fields)
	}
}

// RecordModelUsage 由 chat completion 调用，记录 token 与成本。
func RecordModelUsage(ctx context.Context, model, modelID string, usage types.TokenUsage) {
	if store := current(); store != nil {
		store.RecordUsage(ctx, model, modelID, usage)
	}
}

// FinishRequest 由 HTTP 入口调用，标记请求结束。
func FinishRequest(ctx context.Context) {
	if store := current(); store != nil {
		store.Finish(ctx)
	}
}

// FinishSession 由 IM/异步入口调用，按会话 ID 标记链路结束。
func FinishSession(ctx context.Context, sessionID string) {
	if store := current(); store != nil {
		store.FinishSession(ctx, sessionID)
	}
}
