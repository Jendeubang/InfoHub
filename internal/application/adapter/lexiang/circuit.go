package lexiang

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrCircuitOpen is returned without touching the network while the breaker
// is open. It is a local error: no remote body or credential is attached.
var ErrCircuitOpen = errors.New("lexiang adapter: circuit open")

// CircuitBreaker is a minimal consecutive-failure breaker. It transitions
// closed -> open after threshold consecutive remote failures, and open ->
// closed after the configured open window. It is safe for concurrent use.
type CircuitBreaker struct {
	mu        sync.Mutex
	threshold int
	openFor   time.Duration
	failures  int
	openedAt  time.Time
	now       func() time.Time
}

func NewCircuitBreaker(threshold int, openFor time.Duration) *CircuitBreaker {
	return &CircuitBreaker{
		threshold: threshold, openFor: openFor,
		now: time.Now,
	}
}

// Allow reports whether a remote call may proceed. Calling Allow also closes
// an expired open circuit so a single probe can pass through.
func (c *CircuitBreaker) Allow() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.openedAt.IsZero() {
		return true
	}
	if c.now().Sub(c.openedAt) >= c.openFor {
		c.openedAt = time.Time{}
		c.failures = 0
		return true
	}
	return false
}

// RecordFailure counts one consecutive remote failure and opens the circuit
// once the threshold is reached.
func (c *CircuitBreaker) RecordFailure() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures++
	if c.failures >= c.threshold {
		c.openedAt = c.now()
	}
}

// RecordSuccess resets the consecutive failure streak and closes the circuit.
func (c *CircuitBreaker) RecordSuccess() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures = 0
	c.openedAt = time.Time{}
}

// Snapshot is useful for health reporting; it exposes no secrets.
func (c *CircuitBreaker) Snapshot() (failures int, open bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failures, !c.openedAt.IsZero() && c.now().Sub(c.openedAt) < c.openFor
}

// RateLimiter is a token bucket. A non-positive rate disables throttling.
type RateLimiter struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
	now    func() time.Time
}

func NewRateLimiter(rps float64) *RateLimiter {
	if rps <= 0 {
		return &RateLimiter{}
	}
	now := time.Now
	return &RateLimiter{
		rate: rps, burst: rps, tokens: rps, last: now(), now: now,
	}
}

// Wait blocks until one token is available or ctx is cancelled.
func (r *RateLimiter) Wait(ctx context.Context) error {
	if r == nil || r.rate <= 0 {
		return ctx.Err()
	}
	for {
		r.mu.Lock()
		now := r.now()
		r.tokens += now.Sub(r.last).Seconds() * r.rate
		if r.tokens > r.burst {
			r.tokens = r.burst
		}
		r.last = now
		var wait time.Duration
		if r.tokens >= 1 {
			r.tokens--
			r.mu.Unlock()
			return nil
		}
		wait = time.Duration((1 - r.tokens) / r.rate * float64(time.Second))
		r.mu.Unlock()
		if wait <= 0 {
			wait = time.Millisecond
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}
