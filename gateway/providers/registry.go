package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
)

// Handler is a capability-domain processor: mounted into the registry via Register, serving under the /v1/{capability}/ prefix.
//
// Governance semantics (docs/architecture.md, "Provider governance"): on dispatch the request walks the
// degrade chain HealthCheck-ing each provider in turn and falls through to the next one on failure;
// the health cache and the breaker date from batch 7, batch 2 probed per request.
type Handler interface {
	// Name is the provider identifier (e.g. "herald"), unique within the registry.
	Name() string
	// Capability is the capability domain; one capability may register several Handlers (primary + fallbacks).
	Capability() Capability
	// HealthCheck is a single availability probe; return a non-nil error when unavailable.
	HealthCheck(ctx context.Context) error
	// ServeHTTP serves requests under /v1/{capability}/ (the capability prefix stays in the Path).
	ServeHTTP(w http.ResponseWriter, r *http.Request)
}

// ErrDuplicateName is returned when a Provider registers under an already-registered name (the first registration wins).
var ErrDuplicateName = errors.New("providers: 重复注册同名 Provider")

// Registry is the Provider registry: implementers mount in via Register (default providers, self-built,
// and third-party share the same entry point); route assembly only sees the registry plus config,
// it knows nothing about specific providers.
type Registry struct {
	mu     sync.RWMutex
	byName map[string]Handler
	byCap  map[Capability][]Handler
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		byName: make(map[string]Handler),
		byCap:  make(map[Capability][]Handler),
	}
}

// Register mounts a Handler. A duplicate name is an error; several registrations for one
// capability become that capability's degrade-chain candidates.
func (r *Registry) Register(h Handler) error {
	if h == nil {
		return errors.New("providers: 注册 nil Handler")
	}
	name := h.Name()
	if name == "" {
		return errors.New("providers: Handler.Name 为空")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byName[name]; dup {
		return fmt.Errorf("%w: %q", ErrDuplicateName, name)
	}
	r.byName[name] = h
	r.byCap[h.Capability()] = append(r.byCap[h.Capability()], h)
	return nil
}

// Lookup queries a Handler by provider name.
func (r *Registry) Lookup(name string) (Handler, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.byName[name]
	return h, ok
}

// Chain resolves a capability domain's degrade chain: primary + fallbacks[] (order kept,
// duplicates dropped), filtering names absent from the registry (not-yet-integrated providers are
// skipped silently rather than left broken);
// Disabled or no registered candidate at all -> nil (capability unconfigured, returns COMMON_CAPABILITY_DISABLED).
func (r *Registry) Chain(cap Capability, cfg CapabilityConfig) []Handler {
	if cfg.Disabled {
		return nil
	}
	names := make([]string, 0, 1+len(cfg.Fallbacks))
	if cfg.Primary != "" {
		names = append(names, cfg.Primary)
	}
	names = append(names, cfg.Fallbacks...)
	if len(names) == 0 {
		return nil
	}

	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := make(map[string]bool, len(names))
	chain := make([]Handler, 0, len(names))
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		if h, ok := r.byName[n]; ok {
			chain = append(chain, h)
		}
	}
	if len(chain) == 0 {
		return nil
	}
	return chain
}

// CapabilityHandlers returns every Handler registered for a capability domain (for tests and ops observation).
func (r *Registry) CapabilityHandlers(cap Capability) []Handler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Handler, len(r.byCap[cap]))
	copy(out, r.byCap[cap])
	return out
}
