// Package imintent 在意图判定与 IM 最终兜底边界之间传递“本轮意图”。
//
// 背景：意图分类发生在 chat pipeline 内部（query_understand），而兜底守卫在
// IM service 的最终投递边界；两者之间只有 context（只读向下）和 eventbus。
// 用一个请求级、短 TTL 的并发安全映射记录 sessionID → 最新意图，
// 让守卫知道“这是问候/闲聊，零引用是正常的”，避免误判成无证据幻觉。
//
// ADR-006：纯增量，注册式接入；上游只在两个点各加一次调用。
package imintent

import (
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

const ttl = 5 * time.Minute

type record struct {
	intent types.QueryIntent
	at     time.Time
}

var (
	mu      sync.RWMutex
	records = make(map[string]record)
)

// Record 记录某会话本轮判定出的意图。
func Record(sessionID string, intent types.QueryIntent) {
	if sessionID == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	records[sessionID] = record{intent: intent, at: time.Now()}
	// 顺手清理过期项，避免长期运行内存增长。
	for k, r := range records {
		if time.Since(r.at) > ttl {
			delete(records, k)
		}
	}
}

// Current 返回该会话最近的意图；未记录或已过期返回空。
func Current(sessionID string) types.QueryIntent {
	mu.RLock()
	defer mu.RUnlock()
	r, ok := records[sessionID]
	if !ok || time.Since(r.at) > ttl {
		return ""
	}
	return r.intent
}

// NonKBAttempt 判断该会话本轮是否为“非知识库意图”（且确实记录过意图）。
func NonKBAttempt(sessionID string) bool {
	intent := Current(sessionID)
	return intent != "" && !NeedsKBEvidence(intent)
}

// NeedsKBEvidence 判断该意图是否必须有知识库引用。
// 问候/闲聊/图片/总结/追问等非检索意图天然没有 <kb/> 引用。
func NeedsKBEvidence(intent types.QueryIntent) bool {
	return intent == types.IntentKBSearch || intent == types.IntentClarification || intent == ""
	// 空意图按保守处理：需要证据（上游 NormalizeQueryIntent 把未知标签归空）。
}
