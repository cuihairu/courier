package middleware

import (
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
)

// RateLimiter is in-process token-bucket rate limiting (single node; multi-node coordination and the basic rate-limit config are integrated in batch 3).
type RateLimiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64 // bucket capacity
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

// maxBuckets is the upper bound: past the limit idle buckets (>10 minutes) are pruned to prevent unbounded memory growth.
const maxBuckets = 10000

// NewRateLimiter builds a token bucket: perMinute tokens per minute, bucket capacity burst.
func NewRateLimiter(perMinute, burst int) *RateLimiter {
	if perMinute <= 0 || burst <= 0 {
		return nil // invalid parameters = no rate limiting (same as nil)
	}
	return &RateLimiter{
		rate:    float64(perMinute) / 60.0,
		burst:   float64(burst),
		buckets: make(map[string]*bucket),
	}
}

// Allow takes one token; (false, retryAfter) reports how long to wait.
func (l *RateLimiter) Allow(key string) (bool, time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxBuckets {
			l.prune(now)
			// Still full after pruning = every bucket is active (e.g. tens of thousands of IPs requesting continuously);
			// pruning cannot stop the growth, so evict the least recently active bucket to hold the cap (audit 2026-10-18 table 1 item #4).
			// The evicted key rebuilds a full bucket on its next request, which is equivalent to a brief reset and buys a bounded bucket count.
			if len(l.buckets) >= maxBuckets {
				l.evictOldest()
			}
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	// refill the tokens corresponding to the elapsed time
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now

	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	need := (1 - b.tokens) / l.rate
	return false, time.Duration(need * float64(time.Second))
}

// prune removes idle buckets.
func (l *RateLimiter) prune(now time.Time) {
	for k, b := range l.buckets {
		if now.Sub(b.last) > 10*time.Minute {
			delete(l.buckets, k)
		}
	}
}

// evictOldest drops the least recently active bucket. It triggers only when the table is full and nothing idle can be pruned;
// an O(n) scan in exchange for a bounded bucket count, at very low frequency.
func (l *RateLimiter) evictOldest() {
	var oldestKey string
	var oldest time.Time
	first := true
	for k, b := range l.buckets {
		if first || b.last.Before(oldest) {
			oldestKey, oldest, first = k, b.last, false
		}
	}
	if !first {
		delete(l.buckets, oldestKey)
	}
}

// RateLimit is the rate-limit middleware: the key is the client IP; over the limit → 429 RATE_LIMITED + Retry-After
// (errors.md: retryable=true, the client must honour Retry-After). A nil limiter passes everything through.
func RateLimit(limiter *RateLimiter) Middleware {
	if limiter == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ok, retry := limiter.Allow(ClientIP(r))
			if !ok {
				seconds := int(retry.Seconds())
				if seconds < 1 {
					seconds = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(seconds))
				aggregation.WriteError(w, TraceID(r.Context()), aggregation.CodeRateLimited, "rate limited")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ClientIP extracts the client IP (the host part of RemoteAddr; 127.0.0.1 in test environments).
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
