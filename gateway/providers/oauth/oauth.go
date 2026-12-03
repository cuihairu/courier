// Package oauth third-party identity provider domain (contract docs/contract/oauth.md, Frozen v1).
//
// Routes are mounted under /v1/identity/oauth/* (a subpath of the identity capability domain, not a separate mount point; a disabled
// capability domain goes through Handlers.Disabled, bypassing the routing table). This package provides:
//
//   - the third-party credential verifier registry (registered per provider by the admin face; the contract does not describe verification details;
//     unregistered = OAUTH_PROVIDER_UNKNOWN, fail-closed);
//   - the account_identities mapping table (stores only provider + subject, never the raw credential);
//   - HTTP endpoint handling shared across implementations (account and accountalt share the same wire behavior,
//     consistency covered by e2e).
//
// Red line (contract "Data Red Lines"): never store raw third-party credentials; subject must come from third-party verification results,
// clients must not self-report; any verification failure is OAUTH_IDENTITY_INVALID, without distinguishing invalid from expired (anti-enumeration).
package oauth

import (
	"errors"
	"strings"
	"sync"
)

// ErrInvalidIdentity credential verification failure (uniform semantics: invalid/expired/forged all return the same error, anti-enumeration).
var ErrInvalidIdentity = errors.New("oauth: 第三方凭证验证失败")

// Verifier third-party credential verifier: registered under the third-party provider name; the verification method (JWKS signature check /
// introspection / code-for-token exchange) is up to the implementation; the contract does not describe it.
type Verifier interface {
	// Verify validates a third-party credential online and returns the normalized subject as verified by the third party;
	// failure returns a non-nil error (always mapped to OAUTH_IDENTITY_INVALID).
	Verify(provider, token, tokenType string) (subject string, err error)
}

var (
	regMu    sync.RWMutex
	registry = map[string]Verifier{}
	fallback Verifier // default verifier (providers not registered by name use it; nil = none)
)

// Register registers a verifier under a third-party provider name (admin-face registry; same name overwrites).
func Register(provider string, v Verifier) {
	regMu.Lock()
	defer regMu.Unlock()
	registry[provider] = v
}

// SetDefault registers the default verifier (integration/testing; production registers real implementations by name instead).
func SetDefault(v Verifier) {
	regMu.Lock()
	defer regMu.Unlock()
	fallback = v
}

// Lookup resolves a provider's verifier: by name first, falling back to the default; if neither exists (or the registered value is nil,
// i.e. explicitly deregistered by the admin face) = unregistered.
func Lookup(provider string) (Verifier, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	if v, ok := registry[provider]; ok && v != nil {
		return v, true
	}
	if fallback != nil {
		return fallback, true
	}
	return nil, false
}

// DeterministicVerifier deterministic verifier (e2e/integration): the token must have the form "ok.<subject>",
// and <subject> is taken as the normalized identifier; everything else fails verification. Production integrators register real
// JWKS/introspection implementations instead (the contract does not describe verification details).
type DeterministicVerifier struct{}

func (DeterministicVerifier) Verify(_, token, _ string) (string, error) {
	if subject, ok := strings.CutPrefix(token, "ok."); ok && subject != "" && len(token) <= 4096 {
		return subject, nil
	}
	return "", ErrInvalidIdentity
}

// ValidProvider contract: a provider identifier is lowercase alphanumeric plus hyphens, 1–32 chars
// (the admin-face registered collection, not enumerated by the contract); non-conforming = the same unregistered code OAUTH_PROVIDER_UNKNOWN.
func ValidProvider(s string) bool {
	if len(s) < 1 || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// ValidTokenType tokenType enumeration (contract oauth.md): ID_TOKEN / ACCESS_TOKEN / CODE;
// empty string = default ID_TOKEN.
func ValidTokenType(s string) bool {
	switch s {
	case "", "ID_TOKEN", "ACCESS_TOKEN", "CODE":
		return true
	}
	return false
}
