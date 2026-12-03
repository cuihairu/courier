// Package router provider governance engine (batch 7): fallback chain + circuit breaker + routing table hot reload.
//
// Rule source of truth: docs/architecture.md "Provider Governance" and docs/contract/realname.md
// "Provider Hot Swapping" — RealName is the first domain to apply it fully; later domains (config/brand/diagnostics) reuse it.
// Only call failures (network/timeout/5xx, i.e. an error) count toward the breaker; business outcomes (REJECTED etc.) are valid
// outputs and do not count. A whole-chain failure falls back to the domain's safe state: Verify/Query → PENDING_REVIEW,
// Curfew → not playable, ChargeCheck → not allowed (neither a pass nor a rejection of volume; the conservative side).
package router

import (
	"sync"
	"sync/atomic"
	"time"
)

// IdentityInput real-name input submitted for verification.
//
// Red line (docs/contract/realname.md): this struct only lives on the call stack — implementations must not log it,
// must not put it in traces or diagnostics collection; persistence may only store the fingerprint (SHA-256), never the plaintext.
type IdentityInput struct {
	Name     string
	IDNumber string
}

// VerifyOutcome verification outcome. State ∈ UNVERIFIED / PENDING_REVIEW / VERIFIED / REJECTED.
type VerifyOutcome struct {
	State   string
	IsMinor bool
}

// StatusOutcome status query outcome (contract realname.md status data model).
type StatusOutcome struct {
	State       string
	IsMinor     bool
	VerifiedAt  time.Time
	HasVerified bool
}

// CurfewOutcome playable-window decision (contract F28).
type CurfewOutcome struct {
	Playable      bool
	NextWindowAt  time.Time
	HasNextWindow bool
}

// ChargeOutcome top-up allowance decision (contract F29; a limit field of 0 means unlimited / not issued).
type ChargeOutcome struct {
	Allowed           bool
	SingleLimitCents  int
	MonthlyLimitCents int
	MonthlyUsedCents  int
}

// ConsentStatus consent status query outcome (contract realname.md v1.1 status data model).
type ConsentStatus struct {
	State            string
	DeclaredAt       time.Time
	HasDeclared      bool
	GrantedAt        time.Time
	HasGranted       bool
	RevokedAt        time.Time
	HasRevoked       bool
	RequestExpiresAt time.Time
	HasRequest       bool
}

// ConsentRequestOutcome VPC request initiation outcome (contract realname.md v1.1).
// State is the current consent state from the provider's viewpoint: HasRequest=false with State=="" means whole-chain failure
// (safe, the handler maps it to 503); HasRequest=false with State!="" means the current state cannot initiate
// (only PENDING_PARENT may request; the handler maps it to 400).
type ConsentRequestOutcome struct {
	State      string
	RequestID  string
	ExpiresAt  time.Time
	HasRequest bool
}

// RealNameProvider real-name domain provider interface (self-built verification / Aliyun / Tencent Cloud HuiYan / Yidun / Webhook share one shape).
// Returning an error = a call failure (counts toward the breaker); business decisions are always returned via Outcome.
type RealNameProvider interface {
	Name() string
	// Verify submits a verification; implementations must be idempotent (resubmitting an already VERIFIED account returns its existing state).
	Verify(accountID string, id IdentityInput) (VerifyOutcome, error)
	// Query status query; not yet submitted → UNVERIFIED.
	Query(accountID string) (StatusOutcome, error)
	// Curfew playable-window decision; now is injected by the caller (testable).
	Curfew(accountID string, now time.Time) (CurfewOutcome, error)
	// ChargeCheck top-up allowance check.
	ChargeCheck(accountID string, amountCents int) (ChargeOutcome, error)
	// HealthCheck used by the routing table to evict unhealthy instances.
	HealthCheck() bool

	// --- consent group (realname.md v1.1; additive, v1 methods untouched) ---

	// ConsentStatus consent status query; not declared → UNDECLARED.
	ConsentStatus(accountID string) (ConsentStatus, error)
	// DeclareAge age declaration; anti-rollback: only tightening takes effect (a loosening declaration has no effect).
	DeclareAge(accountID, birthDate string) (ConsentStatus, error)
	// RequestParentConsent initiates a VPC request; only PENDING_PARENT may initiate,
	// idempotent within the TTL (an unexpired request returns the same request).
	RequestParentConsent(accountID string) (ConsentRequestOutcome, error)
}

// BreakerConfig breaker parameters (zero value = defaults: open after 5 consecutive failures; half-open probe after 30 calls while open).
type BreakerConfig struct {
	Failures  int // consecutive-failure threshold to open (contract default 5)
	OpenCalls int // once this many calls have passed while open, allow one half-open probe (contract default 30)
}

func (c BreakerConfig) withDefaults() BreakerConfig {
	if c.Failures <= 0 {
		c.Failures = 5
	}
	if c.OpenCalls <= 0 {
		c.OpenCalls = 30
	}
	return c
}

// Config routing table configuration: primary + fallbacks[] (contract "Hot Switching" section).
type Config struct {
	Primary   RealNameProvider
	Fallbacks []RealNameProvider // order-preserving and deduplicated (entries whose name repeats primary are silently dropped)
	Breaker   BreakerConfig
}

// Router real-name domain governance router: atomically loads a routing table snapshot at the start of every call —
// Reload replacing the table does not affect in-flight requests (contract: in-flight requests finish on the old table, new requests use the new one).
type Router struct {
	table atomic.Pointer[routingTable]
}

type routingTable struct {
	chain    []RealNameProvider
	breakers map[string]*Breaker
}

// New assembles the router; a nil Primary is treated as an empty chain (every call falls to the safe state).
func New(cfg Config) *Router {
	r := &Router{}
	r.Reload(cfg)
	return r
}

// Reload atomically replaces the routing table; breakers are rebuilt with it (new provider, new breaker; old state is not carried across tables).
func (r *Router) Reload(cfg Config) {
	t := &routingTable{breakers: make(map[string]*Breaker)}
	seen := make(map[string]bool)
	add := func(p RealNameProvider) {
		if p == nil || seen[p.Name()] {
			return
		}
		seen[p.Name()] = true
		t.chain = append(t.chain, p)
	}
	add(cfg.Primary)
	for _, f := range cfg.Fallbacks {
		add(f)
	}
	for _, p := range t.chain {
		t.breakers[p.Name()] = NewBreaker(cfg.Breaker)
	}
	r.table.Store(t)
}

// Snapshot provider names of the current chain (diagnostics/testing; primary first).
func (r *Router) Snapshot() []string {
	t := r.table.Load()
	names := make([]string, 0, len(t.chain))
	for _, p := range t.chain {
		names = append(names, p.Name())
	}
	return names
}

// Verify governance-chain verification; whole-chain failure → PENDING_REVIEW (safe state).
func (r *Router) Verify(accountID string, id IdentityInput) VerifyOutcome {
	return route(r, func(p RealNameProvider) (VerifyOutcome, error) {
		return p.Verify(accountID, id)
	}, VerifyOutcome{State: "PENDING_REVIEW"})
}

// Query governance-chain status query; whole-chain failure → PENDING_REVIEW.
func (r *Router) Query(accountID string) StatusOutcome {
	return route(r, func(p RealNameProvider) (StatusOutcome, error) {
		return p.Query(accountID)
	}, StatusOutcome{State: "PENDING_REVIEW"})
}

// Curfew governance-chain window decision; whole-chain failure → not playable (conservative, contract F28 safe state).
func (r *Router) Curfew(accountID string, now time.Time) CurfewOutcome {
	return route(r, func(p RealNameProvider) (CurfewOutcome, error) {
		return p.Curfew(accountID, now)
	}, CurfewOutcome{Playable: false})
}

// ChargeCheck governance-chain allowance check; whole-chain failure → not allowed (contract F29 safe state).
func (r *Router) ChargeCheck(accountID string, amountCents int) ChargeOutcome {
	return route(r, func(p RealNameProvider) (ChargeOutcome, error) {
		return p.ChargeCheck(accountID, amountCents)
	}, ChargeOutcome{Allowed: false})
}

// ConsentStatus governance-chain consent status; whole-chain failure → PENDING_PARENT (degradation safe state, contract
// v1.1: neither allow nor reject; route to manual handling).
func (r *Router) ConsentStatus(accountID string) ConsentStatus {
	return route(r, func(p RealNameProvider) (ConsentStatus, error) {
		return p.ConsentStatus(accountID)
	}, ConsentStatus{State: "PENDING_PARENT"})
}

// DeclareAge governance-chain age declaration; whole-chain failure → PENDING_PARENT (same as above; the declaration result is
// settled by a follow-up query).
func (r *Router) DeclareAge(accountID, birthDate string) ConsentStatus {
	return route(r, func(p RealNameProvider) (ConsentStatus, error) {
		return p.DeclareAge(accountID, birthDate)
	}, ConsentStatus{State: "PENDING_PARENT"})
}

// RequestParentConsent governance-chain VPC request; whole-chain failure → zero value (State="", HasRequest
// =false; the handler maps it to 503 — a request must not be fabricated, the safe state carries no request semantics).
func (r *Router) RequestParentConsent(accountID string) ConsentRequestOutcome {
	return route(r, func(p RealNameProvider) (ConsentRequestOutcome, error) {
		return p.RequestParentConsent(accountID)
	}, ConsentRequestOutcome{})
}

// route runs one call through the chain: an open-breaker provider is skipped outright; a call failure counts toward the breaker and falls to the next provider;
// whole-chain failure returns the safe state (domain safe state). A business result (error == nil) is a success and does not count toward the breaker.
func route[T any](r *Router, fn func(RealNameProvider) (T, error), safe T) T {
	t := r.table.Load() // in-flight requests finish on this snapshot
	for _, p := range t.chain {
		b := t.breakers[p.Name()]
		allowed, _ := b.Allow()
		if !allowed {
			continue // open: during the breaker window go straight to fallback (contract)
		}
		out, err := fn(p)
		if err == nil {
			b.OnSuccess()
			return out
		}
		b.OnFailure()
	}
	return safe
}

// Breaker call-count-driven circuit breaker (no background timers, platform-independent, testable):
// closed → (Failures consecutive failures) → open → (after OpenCalls calls) → half-open allows one probe
// → success returns to closed / failure returns to open.
type Breaker struct {
	mu        sync.Mutex
	threshold int
	openCalls int
	failures  int
	open      bool
	ticks     int
	probing   bool
}

// NewBreaker with a zero-value BreakerConfig uses the defaults (open after 5 / half-open after 30 calls).
func NewBreaker(cfg BreakerConfig) *Breaker {
	c := cfg.withDefaults()
	return &Breaker{threshold: c.Failures, openCalls: c.OpenCalls}
}

// Allow whether to let this call through; probe = this call is the half-open probe.
func (b *Breaker) Allow() (allowed, probe bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return true, false
	}
	b.ticks++
	if b.ticks >= b.openCalls {
		b.ticks = 0
		b.probing = true
		return true, true
	}
	return false, false
}

// OnSuccess call succeeded: reset the consecutive-failure count; a successful half-open probe → close the breaker.
func (b *Breaker) OnSuccess() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
	if b.probing {
		b.open = false
		b.probing = false
	}
}

// OnFailure call failed: count it; open at the threshold; a failed half-open probe → stay open.
func (b *Breaker) OnFailure() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open {
		b.probing = false
		return
	}
	b.failures++
	if b.failures >= b.threshold {
		b.open = true
		b.probing = false
		b.ticks = 0
	}
}

// IsOpen for diagnostics/tests.
func (b *Breaker) IsOpen() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.open
}
