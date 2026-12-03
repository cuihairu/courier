package routing

import (
	"net/http"
	"sync/atomic"

	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
)

// Hot is the hot-reload route wrapper (F78 phase 1, batch 99): a SIGHUP config reload swaps the new routing table in atomically.
// Reload rebuilds the root handler and replaces it via atomic.Pointer — in-flight requests finish on the old handler,
// new requests take the new table (same contract semantics as the realname domain's router.Reload "in-flight finishes on the old table");
// registered provider instances are not rebuilt, only the degradation chain is re-resolved, and session/SSE/in-memory state is all preserved.
type Hot struct {
	reg   *providers.Registry
	chain middleware.Middleware
	root  atomic.Pointer[http.Handler]
}

// NewHot assembles and initializes with cfg (reg/chain semantics as in New).
func NewHot(reg *providers.Registry, chain middleware.Middleware, cfg providers.Config) *Hot {
	h := &Hot{reg: reg, chain: chain}
	h.Reload(cfg)
	return h
}

// Reload rebuilds the routes and swaps them in atomically; cfg is already validated by the caller (LoadConfig), so this never fails.
func (h *Hot) Reload(cfg providers.Config) {
	var handler http.Handler = New(h.reg, cfg, h.chain)
	h.root.Store(&handler)
}

func (h *Hot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	(*h.root.Load()).ServeHTTP(w, r)
}
