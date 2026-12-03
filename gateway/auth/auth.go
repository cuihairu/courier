// Package auth is gateway authentication: credentials → identity injection (M1, contract docs/contract/auth.md).
//
// Responsibility: validate the access token and inject the identity into the request context;
// boundary: registration/login go through AccountProvider (providers/account), session verification lives in the session package.
package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/middleware"
)

// Identity is an authenticated identity (session-scoped, see auth.md "data model: sessions").
type Identity struct {
	AccountID string
	SessionID string
	DeviceID  string // optional: sessions not bound to a device
	GameID    string
	Env       string
}

// Authentication failure sentinels (error codes frozen in docs/contract/errors.md; RequireAuth maps envelopes from them).
var (
	ErrUnauthenticated    = errors.New("auth: missing or malformed credentials")
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrTokenExpired       = errors.New("auth: token expired")
	ErrTokenRevoked       = errors.New("auth: token revoked")
	ErrScopeMismatch      = errors.New("auth: token scope mismatch")
	ErrAccountDisabled    = errors.New("auth: account disabled")
	ErrAccountPendingDel  = errors.New("auth: account pending delete") // auth.md v1.1 deletion grace period
	ErrDeleteTokenInvalid = errors.New("auth: invalid delete token")   // auth.md v1.1 revocation token invalid
)

// Verifier is the access token validation abstraction; provided by the session implementation (session package + storage side).
// Implementations read the scope from ctx (the scope middleware precedes auth on the chain) to do the binding comparison.
type Verifier interface {
	Verify(ctx context.Context, accessToken string) (Identity, error)
}

// BearerToken extracts Authorization: Bearer <token>; false when missing or malformed.
func BearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(h[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}

// RequireAuth is the authentication middleware: Bearer token → Verifier → identity injected into ctx.
// On failure it writes a structured error with the frozen code: missing/malformed → COMMON_UNAUTHENTICATED;
// expired → AUTH_TOKEN_EXPIRED; revoked → AUTH_TOKEN_REVOKED; invalid → AUTH_INVALID_CREDENTIALS;
// scope mismatch → SCOPE_MISMATCH; account disabled → AUTH_ACCOUNT_DISABLED.
func RequireAuth(v Verifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := BearerToken(r)
			if !ok {
				aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeUnauthenticated, ErrUnauthenticated.Error())
				return
			}
			id, err := v.Verify(r.Context(), token)
			if err != nil {
				aggregation.WriteError(w, middleware.TraceID(r.Context()), codeFor(err), err.Error())
				return
			}
			next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
		})
	}
}

func codeFor(err error) string {
	switch {
	case errors.Is(err, ErrTokenExpired):
		return aggregation.CodeTokenExpired
	case errors.Is(err, ErrTokenRevoked):
		return aggregation.CodeTokenRevoked
	case errors.Is(err, ErrScopeMismatch):
		return aggregation.CodeScopeMismatch
	case errors.Is(err, ErrAccountDisabled):
		return aggregation.CodeAccountDisabled
	case errors.Is(err, ErrAccountPendingDel):
		return aggregation.CodeAccountPending
	case errors.Is(err, ErrDeleteTokenInvalid):
		return aggregation.CodeDeleteTokenInvalid
	case errors.Is(err, ErrInvalidCredentials):
		return aggregation.CodeInvalidCredentials
	default:
		return aggregation.CodeUnauthenticated
	}
}

type ctxKey struct{}

// WithIdentity injects the identity into the request context.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// FromContext reads the identity; false when unauthenticated.
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(ctxKey{}).(Identity)
	return id, ok
}
