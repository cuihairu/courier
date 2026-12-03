// Package routing assembles the routes: healthz + /v1/{capability}/ per capability domain.
//
// Degradation semantics (batch 2 acceptance):
//
//   - known capability domain unconfigured / explicitly disabled / no registered handler → the route is still
//     mounted and returns 501 COMMON_CAPABILITY_DISABLED (capability off, not a fault; SDKs hide the UI on this);
//   - provider configured but the whole degradation chain fails its health check → 503 COMMON_UNAVAILABLE (dependency unavailable);
//   - unknown prefixes (business names such as accounts) are not mounted → structured 404 COMMON_NOT_FOUND.
package routing

import (
	"fmt"
	"net/http"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
)

// New assembles the gateway handler:
//
//   - /healthz         operator endpoint, outside the business chain (no scope requirement), GET only;
//   - /v1/{capability} known capability domains, after chain (trace → structured error → rate limit → scope)
//     dispatch down the degradation chain to registered providers;
//   - /v1/* anything else structured 404.
//
// A nil chain means no middleware (tests only).
func New(reg *providers.Registry, cfg providers.Config, chain middleware.Middleware) http.Handler {
	if reg == nil {
		reg = providers.NewRegistry()
	}
	if chain == nil {
		chain = func(next http.Handler) http.Handler { return next }
	}

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	for _, cap := range providers.AllCapabilities() {
		d := dispatcher(reg.Chain(cap, cfg[cap]), cap)
		h := chain(http.HandlerFunc(d))
		root.Handle("/v1/"+string(cap)+"/", h)
		// The slash-less root (the contract-registered shape, e.g. GET /v1/announcements) is re-dispatched internally with a
		// trailing slash instead of answering 307: some clients (measured .NET HttpClient) drop Authorization after a redirect.
		capRoot := "/v1/" + string(cap)
		root.HandleFunc(capRoot, func(w http.ResponseWriter, r *http.Request) {
			r2 := r.Clone(r.Context())
			r2.URL.Path = capRoot + "/"
			h.ServeHTTP(w, r2)
		})
	}
	// Unknown /v1 prefixes: structured 404, not going through the business chain (an unknown route has no scope to validate).
	root.Handle("/v1/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeNotFound,
			"no route for "+r.URL.Path)
	}))
	return root
}

// dispatcher holds the pre-resolved degradation chain; health checks run per request (health caching and circuit breaking arrived in batch 7).
func dispatcher(chain []providers.Handler, cap providers.Capability) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if len(chain) == 0 {
			aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeCapabilityDisabled,
				fmt.Sprintf("capability %q not configured", cap))
			return
		}
		ctx := r.Context()
		for _, h := range chain {
			if h.HealthCheck(ctx) == nil {
				h.ServeHTTP(w, r)
				return
			}
		}
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeUnavailable,
			fmt.Sprintf("capability %q providers unavailable", cap))
	}
}
