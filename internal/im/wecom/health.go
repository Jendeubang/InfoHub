package wecom

import (
	"time"

	"github.com/Tencent/WeKnora/internal/im"
)

// IsConnected reports whether the long connection currently holds a socket.
// IsConnected 报告长连接当前是否持有 socket。
func (c *LongConnClient) IsConnected() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed.Load() && c.conn != nil
}

// BotID returns the bot id for health logging (masked by caller if needed).
func (c *LongConnClient) BotID() string {
	if c == nil {
		return ""
	}
	return c.botID
}

// lastSeen 由监控器在采样成功时提供；这里仅在连接健康时返回当前时间，
// 否则返回零值，以便监控器区分「从未连接」与「健康」。
// here we return "now" only when connected, else zero so the monitor can tell
// a never-connected channel from a healthy one.
func (a *WSAdapter) ConnectionStatus() (bool, time.Time, string) {
	if a == nil || a.client == nil {
		return false, time.Time{}, "no client"
	}
	now := time.Now()
	if a.client.IsConnected() {
		return true, now, "websocket connected"
	}
	// Report the observation time (not zero) so audit logs show when the
	// disconnected state was last sampled rather than year 0001.
	return false, now, "websocket disconnected"
}

var _ im.ConnectionStatusProvider = (*WSAdapter)(nil)
