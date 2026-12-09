// Package imintent 在意图判定与 IM 最终兜底边界之间传递“本轮意图”。
//
// 背景：意图分类发生在 chat pipeline 内部（query_understand），而兜底守卫在
// IM service 的最终投递边界；两者之间只有 context（只读向下）和 eventbus。
// 用一个请求级、短 TTL 且消费即删（consume-on-read）的并发安全映射记录
// sessionID → 最新意图，防止上一轮问候意图跨轮污染下一轮正式业务提问。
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

// Consume 原子读取并清除该会话本轮记录的意图，杜绝上一轮 greeting 跨轮绕过幻觉守卫。
func Consume(sessionID string) types.QueryIntent {
	if sessionID == "" {
		return ""
	}
	mu.Lock()
	defer mu.Unlock()
	r, ok := records[sessionID]
	if !ok {
		return ""
	}
	delete(records, sessionID)
	if time.Since(r.at) > ttl {
		return ""
	}
	return r.intent
}

// NonKBAttempt 消费本轮意图并判断是否为“非知识库意图”（消费即焚，绝不跨轮残留）。
func NonKBAttempt(sessionID string) bool {
	intent := Consume(sessionID)
	return intent != "" && !NeedsKBEvidence(intent)
}

// NeedsKBEvidence 判断该意图是否必须有知识库引用。
// 问候/闲聊/图片/总结/追问等非检索意图天然没有 <kb/> 引用。
func NeedsKBEvidence(intent types.QueryIntent) bool {
	return intent == types.IntentKBSearch || intent == types.IntentClarification || intent == ""
	// 空意图按保守处理：需要证据（上游 NormalizeQueryIntent 把未知标签归空）。
}
