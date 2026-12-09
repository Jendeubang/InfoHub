package openapi

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultOpenAPIRPM   = 60
	defaultOpenAPIBurst = 20
)

type bucket struct {
	tokens     float64
	lastRefill time.Time
}

// RateLimiter 提供按 API Key / 调用主体的内存令牌桶限流，防止外部系统突发流量击垮中台。
type RateLimiter struct {
	mu           sync.Mutex
	buckets      map[string]*bucket
	ratePerSec   float64
	burst        float64
	lastCleanup  time.Time
}

func NewRateLimiter(rpm, burst int) *RateLimiter {
	if rpm <= 0 {
		rpm = envInt("WEKNORA_OPENAPI_RATE_LIMIT_RPM", defaultOpenAPIRPM)
	}
	if burst <= 0 {
		burst = envInt("WEKNORA_OPENAPI_RATE_LIMIT_BURST", defaultOpenAPIBurst)
	}
	return &RateLimiter{
		buckets:     make(map[string]*bucket),
		ratePerSec:  float64(rpm) / 60.0,
		burst:       float64(burst),
		lastCleanup: time.Now(),
	}
}

// Allow 尝试消费 1 个令牌；被限流时返回 false 及建议重试等待秒数。
func (l *RateLimiter) Allow(key string) (bool, int) {
	if l == nil {
		return true, 0
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastCleanup) > 5*time.Minute {
		for k, b := range l.buckets {
			if now.Sub(b.lastRefill) > 10*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastCleanup = now
	}

	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, lastRefill: now}
		l.buckets[key] = b
	}
	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * l.ratePerSec
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.lastRefill = now
	}
	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0
	}
	waitSec := int((1.0-b.tokens)/l.ratePerSec) + 1
	if waitSec < 1 {
		waitSec = 1
	}
	return false, waitSec
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}
