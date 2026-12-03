// Package archivist the default player-profile Provider (M3, contract docs/contract/player.md).
//
// Capability domain player (/v1/player/*), all endpoints require Bearer:
//
//	GET   /v1/player/profile     account profile (display name/avatar URL; lazily created, default display name Player)
//	PATCH /v1/player/profile     update display name (the response body is authoritative; trimmed server-side)
//	GET   /v1/player/characters  character mappings bound in this scope (boundAt ascending)
//	POST  /v1/player/characters  bind a character (idempotent; ≤50 per account per scope)
//
// Red line: character data belongs to each game (this package stores only the account↔character mapping); no email/phone/device/behavior fields are collected.
// Character mappings are isolated by scope (game_id+env) — the same account forms separate tables in different games.
package archivist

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

// DefaultName registration name (the main.go default route table points at it).
const DefaultName = "archivist"

const prefixPlayer = "/v1/player/"

// Contract limits (player.md "data model").
const (
	maxDisplayName = 30
	maxPlayerID    = 64
	maxCharacters  = 50
	maxAvatarURL   = 2048
	defaultName    = "Player"
)

// Options construction parameters.
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// Clock current time (profile/binding timestamps); default time.Now.
	Clock func() time.Time
	// RequireAuth auth middleware (main injects auth.RequireAuth(verifier));
	// nil = fail-closed (always 401): forgetting to inject it must not mean running naked.
	RequireAuth func(http.Handler) http.Handler
}

type profile struct {
	DisplayName string
	AvatarURL   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type character struct {
	PlayerID string
	BoundAt  time.Time
}

// PlayerProvider player profiles and character mappings.
type PlayerProvider struct {
	name  string
	clock func() time.Time
	auth  func(http.Handler) http.Handler

	mu    sync.Mutex
	prof  map[string]*profile    // accountID → profile (cross-game)
	chars map[string][]character // accountID|gameID|env → binding order (boundAt ascending)
}

// New builds the player-profile Provider.
func New(opts Options) *PlayerProvider {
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
	return &PlayerProvider{
		name:  opts.Name,
		clock: opts.Clock,
		auth:  authMW,
		prof:  make(map[string]*profile),
		chars: make(map[string][]character),
	}
}

// Name provider identifier.
func (p *PlayerProvider) Name() string { return p.name }

// DeleteAccount account-deletion cascade (an OnAccountDeleted subscriber; contract auth.md v1.1 registry model):
// clears the profile and all character bindings (character data itself belongs to each game backend, not this domain).
func (p *PlayerProvider) DeleteAccount(accountID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.prof, accountID)
	prefix := accountID + "|"
	for k := range p.chars {
		if strings.HasPrefix(k, prefix) {
			delete(p.chars, k)
		}
	}
}

// Capability capability domain: player.
func (p *PlayerProvider) Capability() providers.Capability { return providers.CapPlayer }

// HealthCheck the in-memory storage is always available.
func (p *PlayerProvider) HealthCheck(_ context.Context) error { return nil }

// ServeHTTP dispatches /v1/player/* (all Bearer).
func (p *PlayerProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *PlayerProvider) route(w http.ResponseWriter, r *http.Request) {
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

func (p *PlayerProvider) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.FromContext(r.Context())
	p.mu.Lock()
	prof := p.ensureProfile(id.AccountID) // lazy create: default display name, the first GET creates the profile
	p.mu.Unlock()
	aggregation.WriteData(w, profileDTO{
		DisplayName: prof.DisplayName,
		AvatarURL:   prof.AvatarURL,
		CreatedAt:   formatMilli(prof.CreatedAt),
		UpdatedAt:   formatMilli(prof.UpdatedAt),
	})
}

func (p *PlayerProvider) handlePatchProfile(w http.ResponseWriter, r *http.Request) {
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
	prof := p.ensureProfile(id.AccountID)
	if req.DisplayName != nil {
		prof.DisplayName = *req.DisplayName
	}
	if req.AvatarURL != nil {
		prof.AvatarURL = *req.AvatarURL
	}
	prof.UpdatedAt = p.clock()
	snapshot := *prof
	p.mu.Unlock()

	aggregation.WriteData(w, profileDTO{
		DisplayName: snapshot.DisplayName,
		AvatarURL:   snapshot.AvatarURL,
		CreatedAt:   formatMilli(snapshot.CreatedAt),
		UpdatedAt:   formatMilli(snapshot.UpdatedAt),
	})
}

func (p *PlayerProvider) handleListCharacters(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.FromContext(r.Context())
	key := characterKey(id.AccountID, r)
	p.mu.Lock()
	list := p.chars[key]
	items := make([]characterDTO, 0, len(list))
	for _, c := range list { // binding order is boundAt ascending (append-only)
		items = append(items, characterDTO{PlayerID: c.PlayerID, BoundAt: formatMilli(c.BoundAt)})
	}
	p.mu.Unlock()
	aggregation.WriteData(w, pageDTO{Items: items, NextCursor: ""})
}

func (p *PlayerProvider) handleBindCharacter(w http.ResponseWriter, r *http.Request) {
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
	for _, c := range p.chars[key] { // idempotent: already bound returns the existing row (200, not an error)
		if c.PlayerID == req.PlayerID {
			p.mu.Unlock()
			aggregation.WriteData(w, characterDTO{PlayerID: c.PlayerID, BoundAt: formatMilli(c.BoundAt)})
			return
		}
	}
	if len(p.chars[key]) >= maxCharacters {
		p.mu.Unlock()
		p.writeInvalid(w, r, "绑定上限 50(每账号每游戏);请先解绑(v1.1 预留)")
		return
	}
	c := character{PlayerID: req.PlayerID, BoundAt: p.clock()}
	p.chars[key] = append(p.chars[key], c)
	p.mu.Unlock()
	aggregation.WriteData(w, characterDTO{PlayerID: c.PlayerID, BoundAt: formatMilli(c.BoundAt)})
}

// ensureProfile the caller must hold the lock.
func (p *PlayerProvider) ensureProfile(accountID string) *profile {
	if prof, ok := p.prof[accountID]; ok {
		return prof
	}
	now := p.clock()
	prof := &profile{DisplayName: defaultName, CreatedAt: now, UpdatedAt: now}
	p.prof[accountID] = prof
	return prof
}

// characterKey account + scope (game_id+env) composite key: the same account forms separate tables in different games.
func characterKey(accountID string, r *http.Request) string {
	if s, ok := scope.FromContext(r.Context()); ok {
		return accountID + "|" + s.GameID + "|" + s.Env
	}
	return accountID + "||"
}

func (p *PlayerProvider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeInvalidArgument, msg)
}

// wire DTOs (contract data model, camelCase; unset boundary values serialize as null).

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
