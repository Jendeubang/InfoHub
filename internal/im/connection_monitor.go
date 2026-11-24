package im

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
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

// healthSample is one channel's status reading from a monitor pass.
type healthSample struct {
	id        string
	tenantID  uint64
	platform  string
	connected bool
	lastSeen  time.Time
	detail    string
}

// channelHealth is in-memory state for one channel; never persisted.
type channelHealth struct {
	downSince   time.Time
	lastAlertAt time.Time
	wasDown     bool
	lastDetail  string
}

// ConnectionMonitor periodically checks IM adapters that implement
// ConnectionStatusProvider and logs down/recovery events (T-04).
//
// Multi-replica note: only the leader replica holds a websocket channel in
// s.channels; other replicas see no entry and simply skip it — absence is
// never treated as "down" (service.go leader election).
type ConnectionMonitor struct {
	svc       *Service
	audit     interfaces.AuditLogService
	interval  time.Duration
	threshold time.Duration

	mu     sync.Mutex
	states map[string]*channelHealth
	stop   chan struct{}
	done   chan struct{}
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

// Start begins the background ticker. Idempotent-safe when called once at wiring.
func (m *ConnectionMonitor) Start(ctx context.Context) {
	go func() {
		defer close(m.done)
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()
		// Check once on start so a channel already down is caught promptly.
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
}

// Stop halts the monitor and waits for the in-flight check to finish.
func (m *ConnectionMonitor) Stop(ctx context.Context) {
	close(m.stop)
	select {
	case <-m.done:
	case <-time.After(5 * time.Second):
		logger.Warnf(ctx, "[IMHealth] stop timed out")
	}
}

// check samples every adapter that exposes connection status.
func (m *ConnectionMonitor) check(ctx context.Context) {
	// Snapshot adapters under read lock; do network/audit work outside the lock.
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

		// Not connected.
		if !h.wasDown {
			h.wasDown = true
			h.downSince = now
		}
		downFor := now.Sub(h.downSince)
		if downFor <= m.threshold {
			continue
		}
		// >2min down: alert on first crossing, then every repeat interval.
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

	// Drop states for channels no longer running (avoid unbounded growth).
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

// writeAudit is best-effort: a logging failure never affects monitoring.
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
