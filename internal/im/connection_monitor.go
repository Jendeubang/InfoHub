package im

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const (
	defaultMonitorInterval  = 30 * time.Second
	defaultDownThreshold    = 2 * time.Minute // SPEC-CH-03 / NF-04: alert after >2min
	defaultAlertRepeatEvery = 5 * time.Minute // suppress alert storms
)

// healthSample 是监控器一轮采样中某通道的状态读数。
type healthSample struct {
	id        string
	tenantID  uint64
	platform  string
	connected bool
	lastSeen  time.Time
	detail    string
}

// channelHealth 是某通道的内存状态；从不做持久化。
type channelHealth struct {
	downSince   time.Time
	lastAlertAt time.Time
	wasDown     bool
	lastDetail  string
}

// ConnectionMonitor 周期性检查实现了 ConnectionStatusProvider
// 的 IM 适配器，并记录掉线/恢复事件（T-04）。
//
// 多副本说明：只有 leader 副本在 s.channels 中持有 websocket 通道；
// 其他副本看不到条目就直接跳过—— absence 绝不被视为
// 「掉线」（见 service.go 的 leader 选举）。
type ConnectionMonitor struct {
	svc       *Service
	audit     interfaces.AuditLogService
	interval  time.Duration
	threshold time.Duration

	mu        sync.Mutex
	states    map[string]*channelHealth
	stop      chan struct{}
	done      chan struct{}
	startOnce sync.Once
	stopOnce  sync.Once
	started   atomic.Bool
}

func NewConnectionMonitor(svc *Service, audit interfaces.AuditLogService) *ConnectionMonitor {
	return &ConnectionMonitor{
		svc:       svc,
		audit:     audit,
		interval:  defaultMonitorInterval,
		threshold: defaultDownThreshold,
		states:    make(map[string]*channelHealth),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
}

// Start 启动后台 ticker，严格幂等（重复调用不会泄漏协程）。
func (m *ConnectionMonitor) Start(ctx context.Context) {
	m.startOnce.Do(func() {
		m.started.Store(true)
		go func() {
			defer close(m.done)
			ticker := time.NewTicker(m.interval)
			defer ticker.Stop()
			// 启动时先检查一次，以便及时发现已经掉线的通道。
			m.check(ctx)
			for {
				select {
				case <-ticker.C:
					m.check(ctx)
				case <-m.stop:
					return
				}
			}
		}()
		logger.Infof(ctx, "[IMHealth] monitor started (interval=%s threshold=%s)", m.interval, m.threshold)
	})
}

// Stop 停止监控器并等待进行中的检查完成，严格幂等（重复调用或未启动调用均不会 panic/超时）。
func (m *ConnectionMonitor) Stop(ctx context.Context) {
	m.stopOnce.Do(func() {
		close(m.stop)
	})
	if !m.started.Load() {
		return
	}
	select {
	case <-m.done:
	case <-time.After(5 * time.Second):
		logger.Warnf(ctx, "[IMHealth] stop timed out")
	}
}

// check 对所有暴露连接状态的适配器采样。
func (m *ConnectionMonitor) check(ctx context.Context) {
	// 在读锁下快照适配器；网络/审计操作放到锁外执行。
	var samples []healthSample

	m.svc.mu.RLock()
	for id, cs := range m.svc.channels {
		provider, ok := cs.Adapter.(ConnectionStatusProvider)
		if !ok || cs.Channel == nil {
			continue // webhook mode / platform without health capability
		}
		connected, lastSeen, detail := provider.ConnectionStatus()
		samples = append(samples, healthSample{
			id: id, tenantID: cs.Channel.TenantID, platform: cs.Channel.Platform,
			connected: connected, lastSeen: lastSeen, detail: detail,
		})
	}
	m.svc.mu.RUnlock()

	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, s := range samples {
		h := m.states[s.id]
		if h == nil {
			h = &channelHealth{}
			m.states[s.id] = h
		}
		h.lastDetail = s.detail

		if s.connected {
			if h.wasDown {
				duration := now.Sub(h.downSince)
				logger.Infof(ctx, "[IMHealth] channel %s RECOVERED platform=%s down_duration=%s",
					s.id, s.platform, duration.Round(time.Second))
				m.writeAudit(ctx, s, "recovery", duration)
				m.clearState(h)
			} else {
				m.clearState(h) // keep healthy state clean
			}
			continue
		}

		// 未连接状态。
		if !h.wasDown {
			h.wasDown = true
			h.downSince = now
		}
		downFor := now.Sub(h.downSince)
		if downFor <= m.threshold {
			continue
		}
		// 掉线超过 2 分钟：首次跨越阈值告警，之后每 5 分钟重发。
		if h.lastAlertAt.IsZero() || now.Sub(h.lastAlertAt) >= defaultAlertRepeatEvery {
			h.lastAlertAt = now
			logger.WarnWithFields(ctx, map[string]any{
				"channel_id": s.id,
				"tenant_id":  s.tenantID,
				"platform":   s.platform,
				"down_since": h.downSince.Format(time.RFC3339),
				"down_for":   downFor.Round(time.Second).String(),
				"detail":     s.detail,
			}, "[IMHealth] channel connection DOWN > threshold")
			m.writeAudit(ctx, s, "down", downFor)
		}
	}

	// 清理已停止通道的状态（避免无界增长）。
	for id := range m.states {
		found := false
		for _, s := range samples {
			if s.id == id {
				found = true
				break
			}
		}
		if !found {
			delete(m.states, id)
		}
	}
}

func (m *ConnectionMonitor) clearState(h *channelHealth) {
	h.wasDown = false
	h.downSince = time.Time{}
	h.lastAlertAt = time.Time{}
}

// writeAudit 尽力而为：日志失败绝不影响监控本身。
func (m *ConnectionMonitor) writeAudit(ctx context.Context, s healthSample, event string, duration time.Duration) {
	if m.audit == nil {
		return
	}
	details, _ := json.Marshal(map[string]string{
		"event":     event,
		"platform":  s.platform,
		"tenant_id": fmt.Sprintf("%d", s.tenantID),
		"down_for":  duration.Round(time.Second).String(),
		"detail":    s.detail,
		"last_seen": s.lastSeen.Format(time.RFC3339),
	})
	entry := &types.AuditLog{
		Action:      types.AuditAction("im.connection." + event),
		ScopeType:   "im_channel",
		ScopeID:     s.id,
		TenantID:    s.tenantID,
		Outcome:     types.AuditOutcome("success"),
		Details:     types.JSON(details),
	}
	if err := m.audit.Log(ctx, entry); err != nil {
		logger.Warnf(ctx, "[IMHealth] audit %s failed: %v", event, err)
	}
}
