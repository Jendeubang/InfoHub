package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/gin-gonic/gin"
)

// auth_public_ratelimit.go — sliding-window IP rate limiter for the
// unauthenticated share-link endpoints (/auth/invitations/lookup and
// /auth/register-by-invite). Both surfaces accept a plaintext token
// from the request and either reveal tenant context (lookup) or
// create an account (register-by-invite); without a limiter an
// attacker can brute-force token guesses and hammer registration.
//
// The token is 256-bit so guessing the space is infeasible regardless,
// but the limiter still narrows the abuse window for partial-token
// leaks (e.g. via referrer / clipboard managers / accidental commits)
// and bounds the noise this endpoint can add to the user-create path.
//
// Local in-memory only — fine for typical deployments since both
// endpoints handle low absolute volumes; if/when WeKnora horizontally
// scales the auth surface, swap to the Redis-backed limiter in
// internal/ratelimit (shared with IM + embed surfaces).

// publicAuthRateLimitWindow is the rolling window length per IP.
const publicAuthRateLimitWindow = 60 * time.Second

// publicAuthRateLimitMax is the request budget per IP per window for
// each endpoint instance. 30/min comfortably covers a real user
// retrying a failed registration while clamping enumeration
// throughput to ~half a request per second.
const publicAuthRateLimitMax = 30

// publicAuthRateLimitCleanupInterval bounds map growth from one-off
// IPs that never come back.
const publicAuthRateLimitCleanupInterval = 2 * time.Minute

// 登录与令牌刷新防爆破限流阈值（60s 滑动窗口）
const (
	loginIPRateLimitMax      = 20
	loginAccountRateLimitMax = 10
	refreshTokenRateLimitMax = 60
	maxLoginBodyPeekBytes    = 64 * 1024
)

type ipBucket struct {
	mu         sync.Mutex
	timestamps []time.Time
}

type ipRateLimiter struct {
	window  time.Duration
	max     int
	buckets sync.Map // string (IP) -> *ipBucket
}

func newIPRateLimiter(window time.Duration, max int) *ipRateLimiter {
	l := &ipRateLimiter{window: window, max: max}
	go l.cleanupLoop()
	return l
}

// allow returns true if the IP is within budget for the current
// window. Empty IP (proxy stripped X-Forwarded-For) is treated as a
// shared bucket — slightly over-restrictive vs. dropping the limit
// entirely, which would let a misconfigured proxy bypass the gate.
func (l *ipRateLimiter) allow(ip string) bool {
	if ip == "" {
		ip = "_unknown_"
	}
	now := time.Now()
	cutoff := now.Add(-l.window)

	val, _ := l.buckets.LoadOrStore(ip, &ipBucket{})
	b := val.(*ipBucket)
	b.mu.Lock()
	defer b.mu.Unlock()

	kept := b.timestamps[:0]
	for _, t := range b.timestamps {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	b.timestamps = kept
	if len(b.timestamps) >= l.max {
		return false
	}
	b.timestamps = append(b.timestamps, now)
	return true
}

func (l *ipRateLimiter) cleanupLoop() {
	t := time.NewTicker(publicAuthRateLimitCleanupInterval)
	defer t.Stop()
	for range t.C {
		cutoff := time.Now().Add(-l.window)
		l.buckets.Range(func(k, v any) bool {
			b := v.(*ipBucket)
			b.mu.Lock()
			drop := len(b.timestamps) == 0 ||
				b.timestamps[len(b.timestamps)-1].Before(cutoff)
			b.mu.Unlock()
			if drop {
				l.buckets.Delete(k)
			}
			return true
		})
	}
}

// publicAuthLimiter — package-singleton so each route registration
// shares a single bucket map per process. Each route still gets its
// own Gin handler that calls into this same limiter; per-route
// isolation isn't important here (real users don't hit both
// endpoints in the same window) but the shared state makes total
// budget per IP intuitive: 30/min across all share-link surfaces.
var publicAuthLimiter = newIPRateLimiter(
	publicAuthRateLimitWindow, publicAuthRateLimitMax)

// PublicAuthRateLimit returns a Gin middleware that rate-limits the
// unauthenticated share-link endpoints by client IP. 429 is mapped
// through the project's AppError type so it flows through the same
// error middleware as the rest of the auth surface.
func PublicAuthRateLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := c.ClientIP()
		if !publicAuthLimiter.allow(ip) {
			c.Error(&apperrors.AppError{
				Code:     apperrors.ErrTooManyRequests,
				Message:  "too many requests; please retry shortly",
				HTTPCode: http.StatusTooManyRequests,
			})
			c.Abort()
			return
		}
		c.Next()
	}
}

var (
	loginIPLimiter      = newIPRateLimiter(publicAuthRateLimitWindow, loginIPRateLimitMax)
	loginAccountLimiter = newIPRateLimiter(publicAuthRateLimitWindow, loginAccountRateLimitMax)
	refreshTokenLimiter = newIPRateLimiter(publicAuthRateLimitWindow, refreshTokenRateLimitMax)
)

// newLoginRateLimit 对登录接口执行「单 IP + 单规范化邮箱」双维度滑动窗口限流。
// 读取请求体时有 64KB 嗅探上限且无损恢复 c.Request.Body，不影响后续 JSON 绑定。
func newLoginRateLimit(ipLimiter, accountLimiter *ipRateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !ipLimiter.allow(c.ClientIP()) {
			abortTooManyAuthRequests(c, "too many login attempts; please retry shortly")
			return
		}

		if c.Request.Body != nil {
			body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxLoginBodyPeekBytes+1))
			if err == nil {
				if len(body) <= maxLoginBodyPeekBytes {
					c.Request.Body = io.NopCloser(bytes.NewReader(body))
					var payload struct {
						Email string `json:"email"`
					}
					if json.Unmarshal(body, &payload) == nil {
						normalizedEmail := strings.ToLower(strings.TrimSpace(payload.Email))
						if normalizedEmail != "" && !accountLimiter.allow(normalizedEmail) {
							abortTooManyAuthRequests(c, "too many login attempts; please retry shortly")
							return
						}
					}
				} else {
					c.Request.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), c.Request.Body))
				}
			}
		}

		c.Next()
	}
}

// LoginRateLimit 返回用于 POST /auth/login 的双维度防爆破限流中间件。
func LoginRateLimit() gin.HandlerFunc {
	return newLoginRateLimit(loginIPLimiter, loginAccountLimiter)
}

func newRefreshTokenRateLimit(limiter *ipRateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !limiter.allow(c.ClientIP()) {
			abortTooManyAuthRequests(c, "too many token refresh requests; please retry shortly")
			return
		}
		c.Next()
	}
}

// RefreshTokenRateLimit 返回用于 POST /auth/refresh 的单 IP 防刷限流中间件。
func RefreshTokenRateLimit() gin.HandlerFunc {
	return newRefreshTokenRateLimit(refreshTokenLimiter)
}

func abortTooManyAuthRequests(c *gin.Context, msg string) {
	c.Header("Retry-After", "60")
	c.Error(&apperrors.AppError{
		Code:     apperrors.ErrTooManyRequests,
		Message:  msg,
		HTTPCode: http.StatusTooManyRequests,
	})
	c.Abort()
}
