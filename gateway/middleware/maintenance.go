package middleware

import (
	"net/http"
	"strings"

	"github.com/cuihairu/courier/gateway/aggregation"
)

// Maintenance is the maintenance-mode gate (app.md contract: maintenance on → authentication/business requests
// of new sessions get 503 APP_MAINTENANCE).
//
// The whitelist is fixed by the contract, not configurable:
//   - /v1/app/*: during maintenance the client must still be able to query /v1/app/maintenance to learn when service recovers, otherwise deadlock;
//   - non-/v1 paths (/healthz): the operator liveness probe must keep working during maintenance.
//
// Only new requests are gated; already-established connections (SSE streams) do not pass through this gate and are therefore not dropped.
// (contract: established sessions are not forcefully kicked). enabled == nil = never intercept (not assembled).
func Maintenance(enabled func() bool) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if enabled != nil && enabled() &&
				strings.HasPrefix(r.URL.Path, "/v1/") && !strings.HasPrefix(r.URL.Path, "/v1/app/") {
				aggregation.WriteError(w, TraceID(r.Context()),
					aggregation.CodeMaintenance, "server under maintenance")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
