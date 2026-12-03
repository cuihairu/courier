// SwitchableVerifier: a redirectable session verifier (the seam that makes the identity provider swappable).
//
// Current problem: main hard-wires reqAuth to the default account provider's Verifier at assembly time;
// after an integrator switches the identity routing table to a second implementation (e.g. accountalt),
// M2+ domains still hold the old Verifier, so every token the new provider issues fails validation — "swappable" exists in name only.
// This wrapper lets the config layer re-point after the switch: verifier.SetTarget(alternative.Verifier()).
//
// Boundary: redirection happens only at assembly time (once, after reading COURIER_GATEWAY_CONFIG); it follows the
// primary of the identity domain in the routing table; fallbacks do not participate (same source as the primary store, never switched per request).
package auth

import (
	"context"
	"sync"
)

// Switchable is a redirectable Verifier (implements the Verifier interface; SetTarget is available at assembly time).
type Switchable struct {
	mu     sync.RWMutex
	target Verifier
}

// NewSwitchable wraps the initial Verifier.
func NewSwitchable(initial Verifier) *Switchable {
	return &Switchable{target: initial}
}

// SetTarget re-points the target (called at assembly time; nil is ignored so the original target stays intact).
func (s *Switchable) SetTarget(v Verifier) {
	if v == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.target = v
}

// Verify delegates to the current target.
func (s *Switchable) Verify(ctx context.Context, accessToken string) (Identity, error) {
	s.mu.RLock()
	v := s.target
	s.mu.RUnlock()
	return v.Verify(ctx, accessToken)
}
