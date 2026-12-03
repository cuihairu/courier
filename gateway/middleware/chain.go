// Package middleware is the gateway middleware chain. Frozen order (batch 2):
//
//	trace → structured error (panic recovery) → rate limit → scope
//
// Middleware deals only with cross-cutting concerns and knows nothing about business fields (docs/layers.md L5 boundary).
package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/scope"
)

// Middleware is the standard middleware signature.
type Middleware func(http.Handler) http.Handler

// compose wraps in order: mws[0] ends up outermost.
func compose(mws ...Middleware) Middleware {
	return func(next http.Handler) http.Handler {
		for i := len(mws) - 1; i >= 0; i-- {
			next = mws[i](next)
		}
		return next
	}
}

// Chain builds the chain in frozen order: trace → structured error → rate limit → scope.
// A nil limiter makes the rate-limit step pass through (not configured = no rate limiting; basic rate-limit config arrives in a later batch).
func Chain(limiter *RateLimiter) Middleware {
	return compose(Trace(), Recovery(), RateLimit(limiter), Scope())
}

// Trace injects a 32-hex traceId (primitives.md "TraceID": 32 hex chars, W3C-compatible);
// when the request carries X-Request-Id the gateway echoes it back verbatim (it is not reused as traceId: it is the client's idempotency/correlation ID).
func Trace() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if id := r.Header.Get("X-Request-Id"); id != "" {
				w.Header().Set("X-Request-Id", id)
			}
			ctx := withTraceID(r.Context(), newTraceID())
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Recovery is the structured error exit: panic → 500 COMMON_INTERNAL envelope (errors.md frozen code).
// Note: if the handler already wrote response headers, a later panic cannot change the status; only a best-effort error body is appended.
func Recovery() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					fmt.Printf("gateway: panic recovered: %v\n", rec)
					aggregation.WriteError(w, TraceID(r.Context()), aggregation.CodeInternal, "internal error")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// Scope enforces the contract check (scope.md "gateway validation" 1): both headers missing or invalid → COMMON_INVALID_ARGUMENT;
// otherwise the scope is injected into the context for downstream readers.
func Scope() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s, err := scope.FromRequest(r)
			if err != nil {
				aggregation.WriteError(w, TraceID(r.Context()), aggregation.CodeInvalidArgument, err.Error())
				return
			}
			next.ServeHTTP(w, r.WithContext(scope.WithContext(r.Context(), s)))
		})
	}
}

type traceKey struct{}

// TraceID reads the traceId from the context; it generates one on the spot when the Trace middleware was not passed (guaranteeing failure envelopes always carry a traceId).
func TraceID(ctx context.Context) string {
	if id, ok := ctx.Value(traceKey{}).(string); ok && id != "" {
		return id
	}
	return newTraceID()
}

func withTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, traceKey{}, id)
}

// newTraceID returns 32 lowercase hex chars (crypto/rand, 16 bytes).
func newTraceID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand being unavailable is a fatal environment problem; fall back to a fixed string so the envelope shape is preserved.
		return "00000000000000000000000000000000"
	}
	return hex.EncodeToString(b[:])
}
