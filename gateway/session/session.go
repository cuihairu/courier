// Package session verifies sessions: access token → identity (contract docs/contract/auth.md "token model").
//
// Responsibility: unified validation of expiry/revocation/scope binding/account status;
// the data facts stay on the storage implementation side (providers/account), the gateway stores no business data.
package session

import (
	"context"
	"time"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/scope"
)

// SessionView is a read-only projection of a session (provided by the storage implementation).
type SessionView struct {
	ID            string
	AccountID     string
	AccountStatus string // ACTIVE | DISABLED | PENDING_DELETE | DELETED(auth.md v1.1)
	GameID        string
	Env           string
	DeviceID      string
	AccessExpires time.Time
	Revoked       bool
}

// SessionStore is the session repository abstraction (the consumer defines the interface, the storage side implements it).
type SessionStore interface {
	// SessionByAccessToken looks up a session by the raw access token (the implementation is responsible for hash comparison).
	SessionByAccessToken(ctx context.Context, accessToken string) (SessionView, bool)
}

// NewVerifier builds an auth.Verifier; clock and storage must share the same clock (tests inject a fake clock).
func NewVerifier(store SessionStore, clock func() time.Time) auth.Verifier {
	if clock == nil {
		clock = time.Now
	}
	return verifier{store: store, clock: clock}
}

type verifier struct {
	store SessionStore
	clock func() time.Time
}

// Verify validation order: not found → revoked → expired → account status → scope binding (auth.md).
func (v verifier) Verify(ctx context.Context, accessToken string) (auth.Identity, error) {
	if accessToken == "" {
		return auth.Identity{}, auth.ErrUnauthenticated
	}
	s, ok := v.store.SessionByAccessToken(ctx, accessToken)
	if !ok {
		return auth.Identity{}, auth.ErrInvalidCredentials
	}
	if s.Revoked {
		return auth.Identity{}, auth.ErrTokenRevoked
	}
	if v.clock().After(s.AccessExpires) {
		return auth.Identity{}, auth.ErrTokenExpired
	}
	if s.AccountStatus == "DISABLED" {
		return auth.Identity{}, auth.ErrAccountDisabled
	}
	if s.AccountStatus == "PENDING_DELETE" {
		// The session is revoked at acceptance time, so this is normally unreachable; defends against a race between revocation and status migration (auth.md v1.1).
		return auth.Identity{}, auth.ErrAccountPendingDel
	}
	if sc, ok := scope.FromContext(ctx); ok && (sc.GameID != s.GameID || sc.Env != s.Env) {
		return auth.Identity{}, auth.ErrScopeMismatch
	}
	return auth.Identity{
		AccountID: s.AccountID,
		SessionID: s.ID,
		DeviceID:  s.DeviceID,
		GameID:    s.GameID,
		Env:       s.Env,
	}, nil
}
