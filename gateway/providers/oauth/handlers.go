// handlers.go shared oauth-domain endpoint handling (contract oauth.md "Endpoint Contract").
//
// Both the account and accountalt implementations share this layer, guaranteeing the same wire behavior (consistency covered by e2e);
// auth (Bearer) and sensitive rate limiting are wrapped by the host provider; this layer only handles domain semantics:
//
//	POST   /v1/identity/oauth/exchange           anonymous, third-party credential for a session
//	POST   /v1/identity/oauth/bind               Bearer, bind a third-party identity
//	DELETE /v1/identity/oauth/bindings/{provider} Bearer, unbind (idempotent)
//	GET    /v1/identity/oauth/bindings            Bearer, list of bound identities
package oauth

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers/hooks"
	"github.com/cuihairu/courier/gateway/scope"
)

// Account account projection (oauth-domain read-only fields; exchange can hit an already-bound GUEST/EMAIL account).
type Account struct {
	ID        string
	Type      string
	Status    string
	Email     string
	CreatedAt time.Time
}

// Session session issuance result (the exchange response is isomorphic to the auth domain's POST /login).
type Session struct {
	Account          Account
	AccessToken      string
	AccessExpiresAt  time.Time
	RefreshToken     string
	RefreshExpiresAt time.Time
	DeviceID         string
}

// Store oauth-domain backend interface: each account storage implementation (account/accountalt) adapts to it;
// sentinel errors are this package's Err* values (dispatched via errors.Is).
type Store interface {
	// FindOAuth looks up the bound account by (provider, subject) (anonymized ones are not included — mapping rows
	// are cleaned up together with anonymization, so a miss means unbound).
	FindOAuth(provider, subject string) (Account, bool)
	// CreateOAuth registers a type=OAUTH account and writes the mapping; optionally binds a device
	// (over the limit → ErrDeviceLimit, registration rolled back).
	CreateOAuth(provider, subject, deviceID, platform string) (Account, error)
	// EnsureBindDevice device binding on the login path (idempotent; over the limit → ErrDeviceLimit).
	EnsureBindDevice(accountID, deviceID, platform string) error
	// FinalizeIfExpired lazily finalizes accounts whose grace period has expired (same semantics as auth.md v1.1).
	FinalizeIfExpired(accountID string) bool
	// BindOAuth binds a third-party identity to an account; rebinding the same provider → ErrProviderBound,
	// subject already owned by another account → ErrIdentityTaken, account in grace period → ErrPendingDelete.
	BindOAuth(accountID, provider, subject string) (IdentityRow, error)
	// UnbindOAuth unbinds and deletes the mapping row (idempotent); returns whether a row was deleted.
	UnbindOAuth(accountID, provider string) bool
	// ListBindings list of bound identities, createdAt ascending (subject is not returned, to prevent client-side leaks).
	ListBindings(accountID string) []IdentityRow
	// CreateOAuthSession issues a session (isomorphic to the auth domain's login; account not ACTIVE → ErrDisabled).
	CreateOAuthSession(accountID, gameID, env, deviceID string) (Session, error)
}

// Handlers oauth-domain endpoint handling.
type Handlers struct {
	Store Store
	// Disabled capability switch (the admin face can turn it off; contract oauth.md "Capabilities and Scope" allows swapping and disabling);
	// true → all endpoints return 501 COMMON_CAPABILITY_DISABLED. nil = enabled.
	Disabled func() bool
}

func (h *Handlers) guardDisabled(w http.ResponseWriter, r *http.Request) bool {
	if h.Disabled == nil || !h.Disabled() {
		return false
	}
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeCapabilityDisabled, "oauth disabled")
	return true
}

// --- request/response DTOs (fields camelCase, contract primitives.md) ---

type exchangeReq struct {
	Provider  string `json:"provider"`
	Token     string `json:"token"`
	TokenType string `json:"tokenType,omitempty"`
	DeviceID  string `json:"deviceId,omitempty"`
	Platform  string `json:"platform,omitempty"`
}

type bindReq struct {
	Provider string `json:"provider"`
	Token    string `json:"token"`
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

// bindingDTO list item: subject is not returned (contract GET bindings, to avoid client-side leaks).
type bindingDTO struct {
	Provider  string `json:"provider"`
	CreatedAt string `json:"createdAt"`
}

func fmtTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

func toAccountDTO(a Account) accountDTO {
	dto := accountDTO{ID: a.ID, Type: a.Type, Status: a.Status, CreatedAt: fmtTime(a.CreatedAt)}
	if a.Email != "" {
		dto.Email = &a.Email
	}
	return dto
}

func toSessionDTO(s Session) sessionDTO {
	return sessionDTO{
		Account:          toAccountDTO(s.Account),
		AccessToken:      s.AccessToken,
		AccessExpiresAt:  fmtTime(s.AccessExpiresAt),
		RefreshToken:     s.RefreshToken,
		RefreshExpiresAt: fmtTime(s.RefreshExpiresAt),
		DeviceID:         s.DeviceID,
	}
}

// decode strictly validates types only and tolerates unknown fields (contract versioning: unknown fields must be tolerated).
func decode[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var req T
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidArgument,
			"invalid JSON body")
		return req, false
	}
	return req, true
}

func badRequest(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidArgument, msg)
}

func validDeviceID(s string) bool {
	return utf8.RuneCountInString(s) >= 1 && utf8.RuneCountInString(s) <= 128
}

// writeStoreError storage sentinel → frozen error code (contract oauth.md "Error Codes").
func (h *Handlers) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	tid := middleware.TraceID(r.Context())
	switch {
	case errors.Is(err, ErrIdentityTaken):
		aggregation.WriteError(w, tid, aggregation.CodeOauthIdentityTaken, err.Error())
	case errors.Is(err, ErrProviderBound):
		aggregation.WriteError(w, tid, aggregation.CodeInvalidArgument, err.Error())
	case errors.Is(err, ErrPendingDelete):
		aggregation.WriteError(w, tid, aggregation.CodeAccountPending, err.Error())
	case errors.Is(err, ErrDisabled):
		aggregation.WriteError(w, tid, aggregation.CodeAccountDisabled, err.Error())
	case errors.Is(err, ErrDeviceLimit):
		aggregation.WriteError(w, tid, aggregation.CodeDeviceLimit, err.Error())
	default:
		aggregation.WriteError(w, tid, aggregation.CodeInternal, "internal error")
	}
}

// writeSession issues a session and writes the success envelope (the exchange response is isomorphic to the auth domain's login).
func (h *Handlers) writeSession(w http.ResponseWriter, r *http.Request, acc Account, deviceID string) {
	sc, ok := scope.FromContext(r.Context())
	if !ok {
		aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidArgument,
			scope.ErrInvalid.Error())
		return
	}
	sess, err := h.Store.CreateOAuthSession(acc.ID, sc.GameID, sc.Env, deviceID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	aggregation.WriteData(w, toSessionDTO(sess))
}

// verify validates a third-party credential → normalized subject; any failure is OAUTH_IDENTITY_INVALID (anti-enumeration).
func (h *Handlers) verify(w http.ResponseWriter, r *http.Request, provider, token, tokenType string) (string, bool) {
	v, ok := Lookup(provider)
	if !ok {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeOauthProviderUnknown, "provider unknown")
		return "", false
	}
	subject, err := v.Verify(provider, token, tokenType)
	if err != nil {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeOauthIdentityInvalid, "identity invalid")
		return "", false
	}
	return subject, true
}

// Exchange POST /v1/identity/oauth/exchange (anonymous): a third-party credential for a Courier session
// (no match creates a type=OAUTH account; a hit is a login, and a new session is issued each time).
func (h *Handlers) Exchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	if h.guardDisabled(w, r) {
		return
	}
	req, ok := decode[exchangeReq](w, r)
	if !ok {
		return
	}
	if !ValidProvider(req.Provider) {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeOauthProviderUnknown, "provider unknown")
		return
	}
	if req.Token == "" || !ValidTokenType(req.TokenType) {
		badRequest(w, r, "token required; tokenType in ID_TOKEN/ACCESS_TOKEN/CODE")
		return
	}
	if req.DeviceID != "" && !validDeviceID(req.DeviceID) {
		badRequest(w, r, "invalid deviceId")
		return
	}
	subject, ok := h.verify(w, r, req.Provider, req.Token, req.TokenType)
	if !ok {
		return
	}
	acc, found := h.Store.FindOAuth(req.Provider, subject)
	if found {
		switch acc.Status {
		case "PENDING_DELETE":
			// grace-period account: after lazy finalization the mapping is cleared with anonymization → register as a miss;
			// not expired yet → login rejected (same semantics as the auth domain's PENDING signup rejection, auth.md v1.1).
			if h.Store.FinalizeIfExpired(acc.ID) {
				hooks.Emit(hooks.AccountDeleted, acc.ID)
				found = false
			} else {
				aggregation.WriteError(w, middleware.TraceID(r.Context()),
					aggregation.CodeAccountPending, "account pending delete")
				return
			}
		case "ACTIVE":
			if req.DeviceID != "" {
				if err := h.Store.EnsureBindDevice(acc.ID, req.DeviceID, req.Platform); err != nil {
					h.writeStoreError(w, r, err)
					return
				}
			}
			h.writeSession(w, r, acc, req.DeviceID)
			return
		default:
			h.writeStoreError(w, r, ErrDisabled)
			return
		}
	}
	acc, err := h.Store.CreateOAuth(req.Provider, subject, req.DeviceID, req.Platform)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	h.writeSession(w, r, acc, req.DeviceID)
}

// Bind POST /v1/identity/oauth/bind (Bearer): bind a third-party identity to the current account,
// enabling one-click login next time; rebinding the same provider → COMMON_INVALID_ARGUMENT,
// subject already owned by another account → OAUTH_IDENTITY_TAKEN.
func (h *Handlers) Bind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		badRequest(w, r, "use POST")
		return
	}
	if h.guardDisabled(w, r) {
		return
	}
	req, ok := decode[bindReq](w, r)
	if !ok {
		return
	}
	if !ValidProvider(req.Provider) {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeOauthProviderUnknown, "provider unknown")
		return
	}
	if req.Token == "" {
		badRequest(w, r, "token required")
		return
	}
	subject, ok := h.verify(w, r, req.Provider, req.Token, "")
	if !ok {
		return
	}
	id, _ := auth.FromContext(r.Context())
	row, err := h.Store.BindOAuth(id.AccountID, req.Provider, subject)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	aggregation.WriteData(w, bindingDTO{Provider: row.Provider, CreatedAt: fmtTime(row.CreatedAt)})
}

// Unbind DELETE /v1/identity/oauth/bindings/{provider} (Bearer): unbind and delete the
// mapping row; idempotent (deleting a non-existent binding still returns 200); unbinding does not affect the account itself.
func (h *Handlers) Unbind(w http.ResponseWriter, r *http.Request, provider string) {
	if r.Method != http.MethodDelete {
		badRequest(w, r, "use DELETE")
		return
	}
	if h.guardDisabled(w, r) {
		return
	}
	id, _ := auth.FromContext(r.Context())
	h.Store.UnbindOAuth(id.AccountID, provider)
	aggregation.WriteData(w, struct{}{})
}

// ListBindings GET /v1/identity/oauth/bindings (Bearer): list of bound identities,
// createdAt ascending; subject is not returned (to avoid leaking third-party identifiers to the client).
func (h *Handlers) ListBindings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		badRequest(w, r, "use GET")
		return
	}
	if h.guardDisabled(w, r) {
		return
	}
	id, _ := auth.FromContext(r.Context())
	rows := h.Store.ListBindings(id.AccountID)
	items := make([]bindingDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, bindingDTO{Provider: row.Provider, CreatedAt: fmtTime(row.CreatedAt)})
	}
	// List envelope: data.items; a missing nextCursor means the last page (contract primitives.md).
	aggregation.WriteData(w, map[string]any{"items": items})
}
