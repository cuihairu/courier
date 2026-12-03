// Package scope extracts and validates game_id + env (contract: docs/contract/scope.md).
//
// The isolation unit is the pair game_id + env; scope travels only in headers, never in the URL path or payload.
package scope

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
)

// Contract header names (scope.md "transport").
const (
	HeaderGameID = "X-Courier-Game-Id"
	HeaderEnv    = "X-Courier-Env"
)

// Scope is the isolation-unit pair.
type Scope struct {
	GameID string
	Env    string
}

// ErrInvalid means the scope is missing or invalid; the gateway maps it to COMMON_INVALID_ARGUMENT (scope.md "gateway validation" 1).
var ErrInvalid = errors.New("scope: 缺失或不合法的 scope header")

var (
	envMu   sync.RWMutex
	envEnvs = map[string]bool{"dev": true, "staging": true, "prod": true}
)

// RegisterEnv extends the env registry (contract: registry-based, extensible).
func RegisterEnv(env string) {
	if env == "" {
		return
	}
	envMu.Lock()
	defer envMu.Unlock()
	envEnvs[env] = true
}

// ValidEnv reports whether env is registered.
func ValidEnv(env string) bool {
	envMu.RLock()
	defer envMu.RUnlock()
	return envEnvs[env]
}

// FromRequest extracts and validates: both headers are mandatory and env must be
// registered; a violation returns ErrInvalid (scope.md "gateway validation" 1).
func FromRequest(r *http.Request) (Scope, error) {
	gameID := strings.TrimSpace(r.Header.Get(HeaderGameID))
	env := strings.TrimSpace(r.Header.Get(HeaderEnv))
	if gameID == "" || env == "" || !ValidEnv(env) {
		return Scope{}, ErrInvalid
	}
	return Scope{GameID: gameID, Env: env}, nil
}

type ctxKey struct{}

// WithContext injects the validated scope into the request context (the gateway injects headers as the single source of truth downstream).
func WithContext(ctx context.Context, s Scope) context.Context {
	return context.WithValue(ctx, ctxKey{}, s)
}

// FromContext reads the scope from the context; false when absent.
func FromContext(ctx context.Context) (Scope, bool) {
	s, ok := ctx.Value(ctxKey{}).(Scope)
	return s, ok
}
