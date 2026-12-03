// Package accountalt the second identity implementation (batch 18: swappability e2e proof).
//
// Same frozen contract as the self-built account implementation (docs/contract/auth.md Frozen v1), but the internal
// architecture is deliberately different — proving the contract constrains behavior, not implementation:
// self-built: opaque random token (64-hex) doubles as the session-table key, verification scans the whole table;
// this implementation: HMAC-signed self-verifying token, session facts embedded in the claim, storage keeps only the
// revocation state and the refresh generation count (a JWT-like model vs a session-table model).
//
// Acceptance of the second implementation: the e2e conformance suite runs the same wire scenarios against both
// implementations (same functions, same assertions) — all green = swappability holds; main switches by configuration via auth.SwitchableVerifier.
package accountalt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/providers/hooks"
	"github.com/cuihairu/courier/gateway/providers/oauth"
	"github.com/cuihairu/courier/gateway/scope"
)

// DefaultName registration name; the route table {"identity":{"primary":"courier-account-alt"}} swaps it in.
const DefaultName = "courier-account-alt"

const prefixIdentity = "/v1/identity/"

// Provider the second identity implementation.
type Provider struct {
	name     string
	store    *Store
	reqAuth  func(http.Handler) http.Handler
	limiter  *middleware.RateLimiter
	verifier *verifier
	oa       *oauth.Handlers
}

// oauthStore adapts oauth.Store: EnsureBindDevice's return shape is narrowed to a single error,
// with the device-limit case uniformly translated into the oauth-domain sentinel (Handlers maps it).
type oauthStore struct{ *Store }

func (a oauthStore) EnsureBindDevice(accountID, deviceID, platform string) error {
	if err := a.Store.EnsureBindDevice(accountID, deviceID, platform); err != nil {
		if errors.Is(err, ErrDeviceLimit) {
			return oauth.ErrDeviceLimit
		}
		return err
	}
	return nil
}

// New builds the second implementation (an illegal signing key panics, fail fast).
func New(opts Options) *Provider {
	opts.fillDefaults()
	p := &Provider{name: DefaultName, store: NewStore(&opts)}
	p.verifier = &verifier{p: p}
	p.reqAuth = auth.RequireAuth(p.verifier)
	p.limiter = middleware.NewRateLimiter(opts.RatePerMinute, opts.RateBurst)
	p.oa = &oauth.Handlers{
		Store:    oauthStore{p.store},
		Disabled: func() bool { return opts.OAuthDisabled },
	}
	return p
}

// Store exposes the storage (for ops observation/tests).
func (p *Provider) Store() *Store { return p.store }

// Verifier exposes the session verifier (the target a SwitchableVerifier re-points at).
func (p *Provider) Verifier() auth.Verifier { return p.verifier }

// Name provider identifier.
func (p *Provider) Name() string { return p.name }

// Capability capability domain: identity.
func (p *Provider) Capability() providers.Capability { return providers.CapIdentity }

// HealthCheck the in-memory storage is always available.
func (p *Provider) HealthCheck(_ context.Context) error { return nil }

type verifier struct {
	p *Provider
}

// Verify checks in the same order as the session package: not found (signature included) → revoked → expired → account status →
// scope binding (auth.md "Token model"); the signed token yields its claim without a table lookup, and status hits a small table.
func (v *verifier) Verify(ctx context.Context, accessToken string) (auth.Identity, error) {
	if accessToken == "" {
		return auth.Identity{}, auth.ErrUnauthenticated
	}
	claims, err := v.p.store.codec.parseAccess(accessToken)
	if err != nil {
		return auth.Identity{}, auth.ErrInvalidCredentials
	}
	sess, ok := v.p.store.Session(claims.sessionID)
	if !ok {
		return auth.Identity{}, auth.ErrInvalidCredentials
	}
	if sess.accessNonce != claims.nonce {
		// superseded by a newer access rotation (same semantics as self-built: the old token is unfindable).
		return auth.Identity{}, auth.ErrInvalidCredentials
	}
	if sess.revoked {
		return auth.Identity{}, auth.ErrTokenRevoked
	}
	if v.p.store.now().After(claims.expiresAt) {
		return auth.Identity{}, auth.ErrTokenExpired
	}
	acc, ok := v.p.store.GetAccount(claims.accountID)
	if !ok || acc.status == "DISABLED" {
		return auth.Identity{}, auth.ErrAccountDisabled
	}
	if acc.status == "PENDING_DELETE" {
		// sessions are revoked on acceptance, so normally unreachable; defends against a session-revocation/state-transition race (contract v1.1).
		return auth.Identity{}, auth.ErrAccountPendingDel
	}
	if sc, ok := scope.FromContext(ctx); ok && (sc.GameID != claims.gameID || sc.Env != claims.env) {
		return auth.Identity{}, auth.ErrScopeMismatch
	}
	return auth.Identity{
		AccountID: claims.accountID,
		SessionID: claims.sessionID,
		DeviceID:  claims.deviceID,
		GameID:    claims.gameID,
		Env:       claims.env,
	}, nil
}

// ServeHTTP dispatches /v1/identity/* (contract auth.md "endpoint overview"; same route table as self-built).
func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixIdentity)
	switch path {
	case "register":
		p.sensitive(http.HandlerFunc(p.handleRegister)).ServeHTTP(w, r)
	case "login":
		p.sensitive(http.HandlerFunc(p.handleLogin)).ServeHTTP(w, r)
	case "guest":
		p.sensitive(http.HandlerFunc(p.handleGuest)).ServeHTTP(w, r)
	case "bind":
		p.sensitive(p.reqAuth(http.HandlerFunc(p.handleBind))).ServeHTTP(w, r)
	case "refresh":
		p.sensitive(http.HandlerFunc(p.handleRefresh)).ServeHTTP(w, r)
	case "logout":
		p.reqAuth(http.HandlerFunc(p.handleLogout)).ServeHTTP(w, r)
	case "account/delete":
		p.reqAuth(http.HandlerFunc(p.handleDelete)).ServeHTTP(w, r)
	case "account/delete/cancel":
		http.HandlerFunc(p.handleDeleteCancel).ServeHTTP(w, r)
	case "session":
		p.reqAuth(http.HandlerFunc(p.handleSession)).ServeHTTP(w, r)
	case "devices":
		p.reqAuth(http.HandlerFunc(p.handleListDevices)).ServeHTTP(w, r)
	case "oauth/exchange":
		// v1.1 oauth.md: exchange third-party credentials for a session (anonymous, sensitive-endpoint rate limit).
		p.sensitive(http.HandlerFunc(p.oa.Exchange)).ServeHTTP(w, r)
	case "oauth/bind":
		// v1.1 oauth.md: bind a third-party identity (Bearer, sensitive-endpoint rate limit).
		p.sensitive(p.reqAuth(http.HandlerFunc(p.oa.Bind))).ServeHTTP(w, r)
	case "oauth/bindings":
		p.reqAuth(http.HandlerFunc(p.oa.ListBindings)).ServeHTTP(w, r)
	default:
		if devID, ok := strings.CutPrefix(path, "devices/"); ok && devID != "" {
			p.reqAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				p.handleUnbindDevice(w, r, devID)
			})).ServeHTTP(w, r)
			return
		}
		if prov, ok := strings.CutPrefix(path, "oauth/bindings/"); ok && prov != "" {
			// v1.1 oauth.md: unbind (Bearer, idempotent).
			p.reqAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				p.oa.Unbind(w, r, prov)
			})).ServeHTTP(w, r)
			return
		}
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeNotFound,
			"no route for "+r.URL.Path)
	}
}

// sensitive basic rate limiting on sensitive endpoints (contract auth.md "basic rate limiting": register/login/guest/bind/refresh).
func (p *Provider) sensitive(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.limiter != nil {
			if ok, retry := p.limiter.Allow(middleware.ClientIP(r)); !ok {
				seconds := int(retry.Seconds())
				if seconds < 1 {
					seconds = 1
				}
				w.Header().Set("Retry-After", itoa(seconds))
				aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeRateLimited, "rate limited")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// --- request/response DTOs (camelCase fields, contract primitives.md; shape matching self-built) ---

type registerReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	DeviceID string `json:"deviceId,omitempty"`
	Platform string `json:"platform,omitempty"`
}

type loginReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	DeviceID string `json:"deviceId,omitempty"`
	Platform string `json:"platform,omitempty"`
}

type guestReq struct {
	DeviceID string `json:"deviceId"`
	Platform string `json:"platform,omitempty"`
}

type bindReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type refreshReq struct {
	RefreshToken string `json:"refreshToken"`
}

type accountDTO struct {
	ID        string  `json:"id"`
	Type      string  `json:"type"`
	Email     *string `json:"email,omitempty"`
	Status    string  `json:"status"`
	CreatedAt string  `json:"createdAt"`
}

type sessionDTO struct {
	Account          accountDTO `json:"account"`
	AccessToken      string     `json:"accessToken"`
	AccessExpiresAt  string     `json:"accessExpiresAt"`
	RefreshToken     string     `json:"refreshToken"`
	RefreshExpiresAt string     `json:"refreshExpiresAt"`
	DeviceID         string     `json:"deviceId,omitempty"`
}

type deviceDTO struct {
	ID        string `json:"id"`
	DeviceID  string `json:"deviceId"`
	Platform  string `json:"platform,omitempty"`
	CreatedAt string `json:"createdAt"`
}

// fmtTime RFC 3339 with milliseconds, UTC (contract primitives.md "Timestamp").
func fmtTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

func toAccountDTO(a altAccount) accountDTO {
	dto := accountDTO{ID: a.id, Type: a.typ, Status: a.status, CreatedAt: fmtTime(a.createdAt)}
	if a.email != "" {
		dto.Email = &a.email
	}
	return dto
}

// writeSession issues a session and writes the success envelope.
func (p *Provider) writeSession(w http.ResponseWriter, r *http.Request, acc altAccount, deviceID string) {
	sc, ok := scope.FromContext(r.Context())
	if !ok {
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidArgument,
			scope.ErrInvalid.Error())
		return
	}
	sessID, access, refresh, err := p.store.CreateSession(acc.id, sc.GameID, sc.Env, deviceID)
	if err != nil {
		p.writeStoreError(w, r, err)
		return
	}
	sess, _ := p.store.Session(sessID)
	aggregation.WriteData(w, sessionDTO{
		Account:          toAccountDTO(acc),
		AccessToken:      access,
		AccessExpiresAt:  fmtTime(p.store.now().Add(p.store.opts.AccessTTL)),
		RefreshToken:     refresh,
		RefreshExpiresAt: fmtTime(sess.refreshExpires),
		DeviceID:         deviceID,
	})
}

func (p *Provider) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	tid := middleware.TraceID(r.Context())
	switch {
	case errors.Is(err, ErrEmailTaken):
		aggregation.WriteError(w, tid, aggregation.CodeEmailTaken, err.Error())
	case errors.Is(err, ErrDeviceLimit):
		aggregation.WriteError(w, tid, aggregation.CodeDeviceLimit, err.Error())
	case errors.Is(err, ErrAlreadyBound):
		aggregation.WriteError(w, tid, aggregation.CodeInvalidArgument, err.Error())
	case errors.Is(err, ErrDisabled):
		aggregation.WriteError(w, tid, aggregation.CodeAccountDisabled, err.Error())
	case errors.Is(err, ErrDeleteTokenInvalid):
		aggregation.WriteError(w, tid, aggregation.CodeDeleteTokenInvalid, err.Error())
	case errors.Is(err, auth.ErrTokenExpired):
		aggregation.WriteError(w, tid, aggregation.CodeTokenExpired, err.Error())
	case errors.Is(err, auth.ErrTokenRevoked):
		aggregation.WriteError(w, tid, aggregation.CodeTokenRevoked, err.Error())
	default:
		aggregation.WriteError(w, tid, aggregation.CodeInternal, "internal error")
	}
}

// decode strictly checks only types and tolerates unknown fields (contract versioning: unknown fields must be tolerated).
func decode[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var req T
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidArgument,
			"invalid JSON body")
		return req, false
	}
	return req, true
}

// Validation rules (contract auth.md): email format, password 8-128 chars, deviceId 1-128 chars.
var emailOK = func(s string) bool {
	at := strings.IndexByte(s, '@')
	return at > 0 && at < len(s)-1 &&
		strings.IndexByte(s[at+1:], '.') > 0 &&
		!strings.ContainsAny(s, " \t\r\n")
}

func validPassword(s string) bool {
	return utf8.RuneCountInString(s) >= 8 && utf8.RuneCountInString(s) <= 128
}
func validDeviceID(s string) bool {
	return utf8.RuneCountInString(s) >= 1 && utf8.RuneCountInString(s) <= 128
}

func badRequest(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidArgument, msg)
}

// --- endpoint implementations (wire behavior matching self-built) ---

// POST /register
func (p *Provider) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	req, ok := decode[registerReq](w, r)
	if !ok {
		return
	}
	if !emailOK(req.Email) || !validPassword(req.Password) {
		badRequest(w, r, "invalid email or password (8-128 chars)")
		return
	}
	if req.DeviceID != "" && !validDeviceID(req.DeviceID) {
		badRequest(w, r, "invalid deviceId")
		return
	}
	acc, err := p.store.CreateEmailAccount(req.Email, req.Password)
	if err != nil {
		p.writeStoreError(w, r, err)
		return
	}
	if req.DeviceID != "" {
		if err := p.store.EnsureBindDevice(acc.id, req.DeviceID, req.Platform); err != nil {
			p.writeStoreError(w, r, err)
			return
		}
	}
	p.writeSession(w, r, acc, req.DeviceID)
}

// POST /login
func (p *Provider) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	req, ok := decode[loginReq](w, r)
	if !ok {
		return
	}
	acc, ok := p.store.VerifyEmailPassword(req.Email, req.Password)
	if !ok {
		// Anti account-enumeration: unknown account and wrong password answer identically (auth.md POST /login).
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidCredentials,
			"invalid email or password")
		return
	}
	if acc.status == StatusPendingDel {
		if p.store.FinalizeIfExpired(acc.id) {
			// Grace expired and already anonymized: cascade hooks fire synchronously; treated as unknown account (same answer as anti-enumeration).
			hooks.Emit(hooks.AccountDeleted, acc.id)
			aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidCredentials,
				"invalid email or password")
			return
		}
		// PENDING cannot log in: prevents "login revives the account"; undo goes through cancelToken (contract auth.md v1.1).
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeAccountPending,
			"account pending delete")
		return
	}
	if acc.status != "ACTIVE" {
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeAccountDisabled,
			"account disabled")
		return
	}
	if req.DeviceID != "" {
		if !validDeviceID(req.DeviceID) {
			badRequest(w, r, "invalid deviceId")
			return
		}
		if err := p.store.EnsureBindDevice(acc.id, req.DeviceID, req.Platform); err != nil {
			p.writeStoreError(w, r, err)
			return
		}
	}
	p.writeSession(w, r, acc, req.DeviceID)
}

// POST /guest — idempotent per device.
func (p *Provider) handleGuest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	req, ok := decode[guestReq](w, r)
	if !ok {
		return
	}
	if !validDeviceID(req.DeviceID) {
		badRequest(w, r, "deviceId required")
		return
	}
	acc, found := p.store.FindGuestByDevice(req.DeviceID)
	if !found {
		acc = p.store.CreateGuestAccount(req.DeviceID, req.Platform)
		p.writeSession(w, r, acc, req.DeviceID)
		return
	}
	if acc.status != "ACTIVE" {
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeAccountDisabled,
			"account disabled")
		return
	}
	p.writeSession(w, r, acc, req.DeviceID)
}

// POST /bind (Bearer, guest-to-registered upgrade)
func (p *Provider) handleBind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	req, ok := decode[bindReq](w, r)
	if !ok {
		return
	}
	if !emailOK(req.Email) || !validPassword(req.Password) {
		badRequest(w, r, "invalid email or password (8-128 chars)")
		return
	}
	id, _ := auth.FromContext(r.Context())
	if acc, ok := p.store.GetAccount(id.AccountID); ok && acc.status == StatusPendingDel {
		// The session was revoked with the acceptance, so this is normally unreachable; contract rule: bind also rejects PENDING (defense against races).
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeAccountPending,
			"account pending delete")
		return
	}
	acc, err := p.store.BindEmail(id.AccountID, req.Email, req.Password)
	if err != nil {
		p.writeStoreError(w, r, err)
		return
	}
	aggregation.WriteData(w, toAccountDTO(acc))
}

// POST /refresh — generation rotation and replay detection (contract auth.md POST /refresh table).
func (p *Provider) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	req, ok := decode[refreshReq](w, r)
	if !ok {
		return
	}
	tid := middleware.TraceID(r.Context())
	if req.RefreshToken == "" {
		badRequest(w, r, "refreshToken required")
		return
	}
	claims, err := p.store.codec.parseRefresh(req.RefreshToken)
	if err != nil {
		aggregation.WriteError(w, tid, aggregation.CodeInvalidCredentials, "invalid refresh token")
		return
	}
	switch d, sess, access, refresh := p.store.ConsumeRefresh(claims.sessionID, claims.gen, claims.expiresAt); d {
	case RefreshRotated:
		acc, ok := p.store.GetAccount(sess.accountID)
		if !ok {
			aggregation.WriteError(w, tid, aggregation.CodeInternal, "internal error")
			return
		}
		aggregation.WriteData(w, sessionDTO{
			Account:          toAccountDTO(acc),
			AccessToken:      access,
			AccessExpiresAt:  fmtTime(p.store.now().Add(p.store.opts.AccessTTL)),
			RefreshToken:     refresh,
			RefreshExpiresAt: fmtTime(sess.refreshExpires),
			DeviceID:         sess.deviceID,
		})
	case RefreshReused:
		// A rotated refresh token reappearing = leaked token → revoke the whole session
		// (the revocation already completed in ConsumeRefresh's same critical section, removing the old two-phase-lock window).
		aggregation.WriteError(w, tid, aggregation.CodeRefreshReused,
			"refresh token replay detected; session revoked")
	case RefreshRevoked:
		aggregation.WriteError(w, tid, aggregation.CodeTokenRevoked, "session revoked")
	case RefreshExpired:
		aggregation.WriteError(w, tid, aggregation.CodeTokenExpired, "refresh token expired")
	default:
		aggregation.WriteError(w, tid, aggregation.CodeInvalidCredentials, "invalid refresh token")
	}
}

// POST /logout (Bearer) — revokes the current session, idempotent.
func (p *Provider) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	id, _ := auth.FromContext(r.Context())
	p.store.RevokeSession(id.SessionID)
	aggregation.WriteData(w, struct{}{})
}

// GET /session(Bearer)
func (p *Provider) handleSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		badRequest(w, r, "use GET")
		return
	}
	id, _ := auth.FromContext(r.Context())
	acc, ok := p.store.GetAccount(id.AccountID)
	if !ok {
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInternal, "internal error")
		return
	}
	aggregation.WriteData(w, map[string]any{
		"account":   toAccountDTO(acc),
		"sessionId": id.SessionID,
		"deviceId":  id.DeviceID,
	})
}

// GET /devices(Bearer)
func (p *Provider) handleListDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		badRequest(w, r, "use GET")
		return
	}
	id, _ := auth.FromContext(r.Context())
	rows := p.store.ListDevices(id.AccountID)
	items := make([]deviceDTO, 0, len(rows))
	for _, d := range rows {
		items = append(items, deviceDTO{
			ID: d.id, DeviceID: d.deviceID, Platform: d.platform, CreatedAt: fmtTime(d.createdAt),
		})
	}
	// List envelope: data.items; a missing nextCursor means the last page (contract primitives.md).
	aggregation.WriteData(w, map[string]any{"items": items})
}

// DELETE /devices/{deviceId} (Bearer) — unbinds and revokes all sessions of that device.
func (p *Provider) handleUnbindDevice(w http.ResponseWriter, r *http.Request, deviceID string) {
	if r.Method != http.MethodDelete {
		badRequest(w, r, "use DELETE")
		return
	}
	id, _ := auth.FromContext(r.Context())
	if !p.store.UnbindDevice(id.AccountID, deviceID) {
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeNotFound,
			"device not found")
		return
	}
	p.store.RevokeDeviceSessions(id.AccountID, deviceID)
	aggregation.WriteData(w, struct{}{})
}

// deleteDTO delete-request acceptance response (v1.1: cancelToken only when PENDING, deletedAt only when DELETED).
type deleteDTO struct {
	Status        string  `json:"status"`
	CancelToken   string  `json:"cancelToken,omitempty"`
	PendingDelete bool    `json:"pendingDelete,omitempty"`
	DeletedAt     *string `json:"deletedAt,omitempty"`
}

func strPtr(s string) *string { return &s }

// POST /account/delete (Bearer, v1.1) — same semantics as self-built (revoked on acceptance; EMAIL
// gets the grace period, GUEST is immediate; idempotent acceptance re-issues the cancelToken).
func (p *Provider) handleDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	id, _ := auth.FromContext(r.Context())
	pending, token, deletedAt, err := p.store.RequestDelete(id.AccountID, p.store.opts.DeleteGrace)
	if err != nil {
		p.writeStoreError(w, r, err)
		return
	}
	if pending {
		aggregation.WriteData(w, deleteDTO{Status: StatusPendingDel, CancelToken: token, PendingDelete: true})
		return
	}
	// Immediate delete: cascade hooks fire synchronously (downstream Providers subscribe and clean up on their own; contract registry model).
	hooks.Emit(hooks.AccountDeleted, id.AccountID)
	aggregation.WriteData(w, deleteDTO{Status: StatusDeleted, DeletedAt: strPtr(fmtTime(*deletedAt))})
}

// POST /account/delete/cancel (anonymous, v1.1) — undo within the grace period; one-shot cancelToken.
func (p *Provider) handleDeleteCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	req, ok := decode[struct {
		CancelToken string `json:"cancelToken"`
	}](w, r)
	if !ok {
		return
	}
	accountID, err := p.store.ConsumeCancelToken(req.CancelToken)
	if err != nil {
		p.writeStoreError(w, r, err)
		return
	}
	p.store.CancelDelete(accountID)
	aggregation.WriteData(w, struct{}{})
}
