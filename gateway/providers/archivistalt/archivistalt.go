// Package archivistalt the second player-profile implementation (batch 67, contract docs/contract/player.md).
//
// Same frozen contract as the self-built archivist, but the storage model is deliberately
// different — proving the contract constrains behavior, not implementation:
//   - archivist (state tables): two mutable maps updated in place; a read is a table lookup
//   - this implementation (event log): every change appends an event and a read is a projection replay; no "current state"
//     is stored — profile fields and binding order are entirely derived from history (event sourcing vs state
//     tables, isomorphic to the accountalt "HMAC token vs session table" second-implementation precedent)
//
// Conformance proof: e2e/player_conformance_test.go — both implementations, same wire scenarios, same assertions
// (following the batch 18 identity / 64 realname precedents). An integrator switch =
// {"player":{"primary":"archivist-alt"}}, a one-line config change.
//
// Red line same as archivist: character data belongs to each game (this package stores only the account↔character mapping); no
// email/phone/device/behavior fields are collected; character mappings are isolated by scope (game_id+env).
package archivistalt

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/scope"
)

// DefaultName registration name; the route table {"player":{"primary":"archivist-alt"}} swaps it in.
const DefaultName = "archivist-alt"

const prefixPlayer = "/v1/player/"

// Contract limits (player.md "data model", same source as archivist).
const (
	maxDisplayName = 30
	maxPlayerID    = 64
	maxCharacters  = 50
	maxAvatarURL   = 2048
	defaultName    = "Player"
)

// Options construction parameters (same shape as archivist.Options).
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// Clock current time (event time); default time.Now.
	Clock func() time.Time
	// RequireAuth auth middleware; nil = fail-closed (always 401).
	RequireAuth func(http.Handler) http.Handler
}

// Event kinds (a minimal complete set for the append log: open/patch/bind).
type eventKind int

const (
	evOpened  eventKind = iota // first touch opens the profile (lazy create, mirroring archivist ensureProfile)
	evPatched                  // PATCH profile (carries optional fields, matching the request's pointer semantics)
	evBound                    // bind character (carries the scope key and playerId)
)

type event struct {
	kind        eventKind
	at          time.Time
	displayName *string // evPatched
	avatarURL   *string // evPatched
	scopeKey    string  // evBound: gameID|env
	playerID    string  // evBound
}

// Provider the second player-profile implementation (event-log model).
type Provider struct {
	name  string
	clock func() time.Time
	auth  func(http.Handler) http.Handler

	mu   sync.Mutex
	logs map[string][]event // accountID → append log (append-only, never rewritten)
}

// New builds the second player-profile implementation.
func New(opts Options) *Provider {
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	authMW := func(next http.Handler) http.Handler {
		// fail-closed: refuse everything when no auth middleware is injected (contract: this domain requires Bearer everywhere).
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeUnauthenticated, "not authenticated")
		})
	}
	if opts.RequireAuth != nil {
		authMW = opts.RequireAuth
	}
	return &Provider{
		name:  opts.Name,
		clock: opts.Clock,
		auth:  authMW,
		logs:  make(map[string][]event),
	}
}

// Name provider identifier.
func (p *Provider) Name() string { return p.name }

// DeleteAccount account-deletion cascade (an OnAccountDeleted subscriber): the whole log is dropped —
// in an event-sourcing model history is the state, so discarding history = clearing the profile and all character bindings.
func (p *Provider) DeleteAccount(accountID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.logs, accountID)
}

// Capability capability domain: player.
func (p *Provider) Capability() providers.Capability { return providers.CapPlayer }

// HealthCheck the in-memory log is always available.
func (p *Provider) HealthCheck(_ context.Context) error { return nil }

// ServeHTTP dispatches /v1/player/* (all Bearer).
func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *Provider) route(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixPlayer)
	switch {
	case path == "profile" && r.Method == http.MethodGet:
		p.handleGetProfile(w, r)
	case path == "profile" && r.Method == http.MethodPatch:
		p.handlePatchProfile(w, r)
	case path == "characters" && r.Method == http.MethodGet:
		p.handleListCharacters(w, r)
	case path == "characters" && r.Method == http.MethodPost:
		p.handleBindCharacter(w, r)
	default:
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeNotFound, "no route for "+r.URL.Path)
	}
}

// touch opens the profile on first touch (lazy create; mirrors the state-table implementation's ensureProfile); the caller must hold the lock.
// now is only evaluated when a profile genuinely needs opening — same semantics as the state-table implementation's "no clock once it exists".
func (p *Provider) touch(accountID string, now func() time.Time) {
	if _, ok := p.logs[accountID]; ok {
		return
	}
	p.logs[accountID] = []event{{kind: evOpened, at: now()}}
}

func (p *Provider) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.FromContext(r.Context())
	p.mu.Lock()
	p.touch(id.AccountID, p.clock)
	dn, av, createdAt, updatedAt := p.projectProfile(id.AccountID)
	p.mu.Unlock()
	aggregation.WriteData(w, profileDTO{
		DisplayName: dn,
		AvatarURL:   av,
		CreatedAt:   formatMilli(createdAt),
		UpdatedAt:   formatMilli(updatedAt),
	})
}

// projectProfile replays the log into the profile's current state: fields = last write wins, createdAt = the open
// moment, updatedAt = the last profile-event moment; the caller must hold the lock.
func (p *Provider) projectProfile(accountID string) (displayName, avatarURL string, createdAt, updatedAt time.Time) {
	displayName = defaultName
	for _, e := range p.logs[accountID] {
		switch e.kind {
		case evOpened:
			createdAt = e.at
			updatedAt = e.at
		case evPatched:
			if e.displayName != nil {
				displayName = *e.displayName
			}
			if e.avatarURL != nil {
				avatarURL = *e.avatarURL
			}
			updatedAt = e.at
		}
	}
	return
}

func (p *Provider) handlePatchProfile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DisplayName *string `json:"displayName"`
		AvatarURL   *string `json:"avatarUrl"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		p.writeInvalid(w, r, "body 须为 JSON")
		return
	}
	if req.DisplayName != nil {
		name := strings.TrimSpace(*req.DisplayName)
		if n := len([]rune(name)); n < 1 || n > maxDisplayName {
			p.writeInvalid(w, r, "displayName 须为 1-30 字符(修剪首尾后)")
			return
		}
		req.DisplayName = &name
	}
	if req.AvatarURL != nil && len(*req.AvatarURL) > maxAvatarURL {
		p.writeInvalid(w, r, "avatarUrl 过长")
		return
	}

	id, _ := auth.FromContext(r.Context())
	p.mu.Lock()
	p.touch(id.AccountID, p.clock) // the first patch opens the profile (same semantics as the state-table implementation)
	p.logs[id.AccountID] = append(p.logs[id.AccountID], event{
		kind: evPatched, at: p.clock(), displayName: req.DisplayName, avatarURL: req.AvatarURL,
	})
	dn, av, createdAt, updatedAt := p.projectProfile(id.AccountID)
	p.mu.Unlock()

	aggregation.WriteData(w, profileDTO{
		DisplayName: dn,
		AvatarURL:   av,
		CreatedAt:   formatMilli(createdAt),
		UpdatedAt:   formatMilli(updatedAt),
	})
}

func (p *Provider) handleListCharacters(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.FromContext(r.Context())
	key := characterKey(id.AccountID, r)
	p.mu.Lock()
	items := []characterDTO{}
	for _, e := range p.logs[id.AccountID] { // append order = boundAt ascending
		if e.kind == evBound && e.scopeKey == key {
			items = append(items, characterDTO{PlayerID: e.playerID, BoundAt: formatMilli(e.at)})
		}
	}
	p.mu.Unlock()
	aggregation.WriteData(w, pageDTO{Items: items, NextCursor: ""})
}

func (p *Provider) handleBindCharacter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PlayerID string `json:"playerId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		p.writeInvalid(w, r, "body 须为 JSON")
		return
	}
	if n := len([]rune(req.PlayerID)); n < 1 || n > maxPlayerID {
		p.writeInvalid(w, r, "playerId 须为 1-64 字符")
		return
	}

	id, _ := auth.FromContext(r.Context())
	key := characterKey(id.AccountID, r)
	p.mu.Lock()
	// Idempotent: already bound returns the existing row (the first bind event's moment, not the current time; same semantics as the
	// state-table implementation returning the existing record).
	for _, e := range p.logs[id.AccountID] {
		if e.kind == evBound && e.scopeKey == key && e.playerID == req.PlayerID {
			p.mu.Unlock()
			aggregation.WriteData(w, characterDTO{PlayerID: e.playerID, BoundAt: formatMilli(e.at)})
			return
		}
	}
	// Limit: the bound count in this scope (log count; idempotency guarantees no duplicate events, so the count is the binding count).
	n := 0
	for _, e := range p.logs[id.AccountID] {
		if e.kind == evBound && e.scopeKey == key {
			n++
		}
	}
	if n >= maxCharacters {
		p.mu.Unlock()
		p.writeInvalid(w, r, "绑定上限 50(每账号每游戏);请先解绑(v1.1 预留)")
		return
	}
	e := event{kind: evBound, at: p.clock(), scopeKey: key, playerID: req.PlayerID}
	p.logs[id.AccountID] = append(p.logs[id.AccountID], e)
	p.mu.Unlock()
	aggregation.WriteData(w, characterDTO{PlayerID: e.playerID, BoundAt: formatMilli(e.at)})
}

// characterKey account + scope (game_id+env) composite key: the same account forms separate tables in different games.
func characterKey(accountID string, r *http.Request) string {
	if s, ok := scope.FromContext(r.Context()); ok {
		return accountID + "|" + s.GameID + "|" + s.Env
	}
	return accountID + "||"
}

func (p *Provider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeInvalidArgument, msg)
}

// wire DTOs (contract data model, same shapes as archivist).

type profileDTO struct {
	DisplayName string `json:"displayName"`
	AvatarURL   string `json:"avatarUrl"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

type characterDTO struct {
	PlayerID string `json:"playerId"`
	BoundAt  string `json:"boundAt"`
}

type pageDTO struct {
	Items      []characterDTO `json:"items"`
	NextCursor string         `json:"nextCursor"`
}

func formatMilli(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}
