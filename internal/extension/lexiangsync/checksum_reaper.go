package lexiangsync

import (
	"context"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
)

const (
	// ReaperInterval is the authoritative checksum sweep interval.
	ReaperInterval = 5 * time.Minute
	// ReaperBatch bounds one sweep.
	ReaperBatch = 100
	// ReaperRPS bounds source reads; a single PG replica runs one reaper.
	ReaperRPS = 5.0
)

// tokenBucket is a minimal rate limiter: one token per ReaperRPS seconds,
// capped at ReaperRPS. It never sleeps longer than a single interval.
type tokenBucket struct {
	mu       sync.Mutex
	tokens   float64
	capacity float64
	rate     float64
	last     time.Time
}

func newTokenBucket(rate float64) *tokenBucket {
	if rate <= 0 {
		rate = ReaperRPS
	}
	return &tokenBucket{tokens: rate, capacity: rate, rate: rate, last: time.Now()}
}

func (b *tokenBucket) wait(ctx context.Context) error {
	for {
		b.mu.Lock()
		now := time.Now()
		b.tokens += now.Sub(b.last).Seconds() * b.rate
		if b.tokens > b.capacity {
			b.tokens = b.capacity
		}
		b.last = now
		if b.tokens >= 1 {
			b.tokens--
			b.mu.Unlock()
			return nil
		}
		delay := time.Duration((1 - b.tokens) / b.rate * float64(time.Second))
		b.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// ChecksumReaper re-checks source content revisions and enqueues work for
// rows whose source changed without a completion hook (e.g. clone bypass).
type ChecksumReaper struct {
	store    ExtendedStore
	source   SourceReader
	enqueuer Enqueuer
	tick     time.Duration
	bucket   *tokenBucket

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewChecksumReaper wires a reaper with the authoritative 5min/100/5rps policy.
func NewChecksumReaper(store ExtendedStore, source SourceReader, enqueuer Enqueuer) *ChecksumReaper {
	return &ChecksumReaper{
		store: store, source: source, enqueuer: enqueuer,
		tick: ReaperInterval, bucket: newTokenBucket(ReaperRPS),
	}
}

var _ Reaper = (*ChecksumReaper)(nil)

// RunOnce performs one bounded checksum sweep and returns the number of jobs
// it enqueued. It is safe to call repeatedly; state rows carry the check
// stamp so one sweep cannot spin on the same row.
func (r *ChecksumReaper) RunOnce(ctx context.Context, limit int) (int, error) {
	if limit <= 0 || limit > ReaperBatch {
		limit = ReaperBatch
	}
	states, err := r.store.ListStates(ctx, limit)
	if err != nil {
		return 0, err
	}
	now := time.Now()
	enqueued := 0
	for i := range states {
		st := states[i]
		// A failed/denied/blocked/dead row is an operator decision or an
		// explicit retry item. Automatically re-enqueueing it on every sweep
		// floods the worker and can reopen an upstream circuit. Checksum
		// reconciliation is only for healthy terminal rows.
		if st.State == StateFailed || st.State == StateDead ||
			st.State == StateDenied || st.State == StateBlocked {
			continue
		}
		if st.LastCheckedAt != nil && now.Sub(*st.LastCheckedAt) < r.tick {
			continue
		}
		if err := r.bucket.wait(ctx); err != nil {
			return enqueued, err
		}
		latest, err := r.source.LatestVersion(ctx, st.SourceType, st.SourceID)
		if err != nil {
			// An unreadable source is not proof of change; leave the check
			// stamp untouched so the next sweep still sees it.
			logger.Warnf(ctx, "[lexiangsync] reaper source read failed: %v", err)
			continue
		}
		if latest > 0 && CompareVersion(FormatVersion(latest), st.SourceVersion) > 0 {
			if _, err := r.enqueuer.Enqueue(ctx, TriggerRequest{
				SourceType: st.SourceType, SourceID: st.SourceID,
				SourceVersion: FormatVersion(latest),
			}); err == nil {
				enqueued++
			} else {
				logger.Warnf(ctx, "[lexiangsync] reaper enqueue failed: %v", err)
			}
		}
		if err := r.store.MarkChecked(ctx, st.SourceType, st.SourceID); err != nil {
			logger.Warnf(ctx, "[lexiangsync] reaper check stamp failed: %v", err)
		}
	}
	return enqueued, nil
}

// Start launches the periodic sweep on a single goroutine.
func (r *ChecksumReaper) Start(ctx context.Context) {
	r.mu.Lock()
	if r.cancel != nil {
		r.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	r.done = make(chan struct{})
	r.mu.Unlock()

	go func() {
		defer close(r.done)
		ticker := time.NewTicker(r.tick)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				if _, err := r.RunOnce(runCtx, ReaperBatch); err != nil && runCtx.Err() == nil {
					logger.Warnf(runCtx, "[lexiangsync] reaper sweep failed: %v", err)
				}
			}
		}
	}()
}

// Stop ends the sweep and waits for the goroutine to exit.
func (r *ChecksumReaper) Stop() {
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.cancel, r.done = nil, nil
	r.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}
