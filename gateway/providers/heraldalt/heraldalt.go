// Package heraldalt second announcements implementation (batch 69, contract docs/contract/announcement.md).
//
// Same frozen contract as the default herald, but a deliberately different storage model — proof that the contract constrains behavior
// rather than implementation:
//   - herald (read-time computation): single slice append; list reads scan and filter linearly + sort at read time
//   - this implementation (write-time indexing): map indexed by ID (O(1) detail) + insert-time maintenance on publish
//     of a publishedAt-ascending slice (list traversal in reverse is the contract's descending output; no read-time sort)
//
// Visibility window / filters targeting / pagination / publish validation are verbatim identical to the source (contract behavior); consistency proof:
// e2e/announcements_conformance_test.go — both implementations, same wire scenarios, same assertions
// (precedent: batches 18/64/67/68). Integrator switch =
// the one-line config {"announcements":{"primary":"herald-alt"}}.
//
// The UUIDv7 generator is isomorphic to the herald/account packages (no private cross-package imports, in-repo precedent;
// consistency guarded by contract tests).
package heraldalt

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
)

// DefaultName registration name; the routing table entry {"announcements":{"primary":"herald-alt"}} switches to it.
const DefaultName = "herald-alt"

// EventPublished push event type (contract messages.md event registry, same value as herald).
const EventPublished = "announcement.published"

const prefixAnnouncements = "/v1/announcements/"

// Options constructor parameters (same shape as herald.Options).
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// Clock current time (visibility-window checks and publish time; default time.Now).
	Clock func() time.Time
	// RequireAuth auth middleware; nil = fail-closed (always 401).
	RequireAuth func(http.Handler) http.Handler
	// Notify push hook (announcement.published, argument is announcementDTO); nil = no push.
	Notify func(eventType string, data any)
}

// Announcement admin-face entity (same shape as herald).
type Announcement struct {
	ID          string
	Title       string
	Body        string
	Severity    string
	StartAt     *time.Time
	EndAt       *time.Time
	PublishedAt time.Time
	Filters     map[string][]string
	Language    string
	GroupKey    string
}

// announcementDTO wire shape (contract data model, camelCase; default boundary outputs null).
type announcementDTO struct {
	ID          string              `json:"id"`
	Title       string              `json:"title"`
	Body        string              `json:"body"`
	Severity    string              `json:"severity"`
	StartAt     *string             `json:"startAt"`
	EndAt       *string             `json:"endAt"`
	PublishedAt string              `json:"publishedAt"`
	Filters     map[string][]string `json:"filters,omitempty"`
	Language    string              `json:"language,omitempty"` // F76, language declaration metadata
	GroupKey    string              `json:"groupKey,omitempty"` // F76, multi-language entry link (clients do not interpret)
}

type pageDTO struct {
	Items      []announcementDTO `json:"items"`
	NextCursor string            `json:"nextCursor"`
}

// Provider second read-only announcements projection (write-time indexing model).
type Provider struct {
	name   string
	clock  func() time.Time
	auth   func(http.Handler) http.Handler
	notify func(eventType string, data any)

	mu      sync.RWMutex
	byID    map[string]Announcement // O(1) detail index
	ordered []Announcement          // publishedAt ascending (ties by ID ascending); reverse traversal = contract output order
	nextID  int
}

// New builds the second announcements provider implementation.
func New(opts Options) *Provider {
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	authMW := func(next http.Handler) http.Handler {
		// fail-closed: reject everything when the auth middleware is not injected (contract: this whole domain requires Bearer).
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeUnauthenticated, "not authenticated")
		})
	}
	if opts.RequireAuth != nil {
		authMW = opts.RequireAuth
	}
	return &Provider{
		name:   opts.Name,
		clock:  opts.Clock,
		auth:   authMW,
		notify: opts.Notify,
		byID:   make(map[string]Announcement),
		nextID: 1,
	}
}

// Name provider identifier.
func (p *Provider) Name() string { return p.name }

// Capability capability domain: announcements.
func (p *Provider) Capability() providers.Capability { return providers.CapAnnouncements }

// HealthCheck in-memory storage is always available.
func (p *Provider) HealthCheck(_ context.Context) error { return nil }

// Publish admin-face publish (ops side): validation verbatim identical to herald, assign ann_ ID, write-time index insert, broadcast.
func (p *Provider) Publish(title, body, severity string, startAt, endAt *time.Time,
	filters map[string][]string, language, groupKey string) (Announcement, error) {
	if title == "" || len([]rune(title)) > 120 {
		return Announcement{}, errInvalid("title 1-120 字符")
	}
	if body == "" || len([]rune(body)) > 4000 {
		return Announcement{}, errInvalid("body 1-4000 字符")
	}
	switch severity {
	case "INFO", "WARNING", "CRITICAL":
	default:
		return Announcement{}, errInvalid("severity 须为 INFO/WARNING/CRITICAL")
	}
	if startAt != nil && endAt != nil && endAt.Before(*startAt) {
		return Announcement{}, errInvalid("endAt 早于 startAt")
	}

	annID, err := newUUIDv7(p.clock())
	if err != nil {
		return Announcement{}, err
	}
	p.mu.Lock()
	a := Announcement{
		ID:          "ann_" + annID,
		Title:       title,
		Body:        body,
		Severity:    severity,
		StartAt:     startAt,
		EndAt:       endAt,
		PublishedAt: p.clock(),
		Filters:     filters,
		Language:    language,
		GroupKey:    groupKey,
	}
	p.byID[a.ID] = a
	// Write-time index: insert maintains publishedAt ascending (ties by ID ascending) — reverse traversal is
	// exactly herald's read-time sort output order (publishedAt descending, ties by ID descending).
	i := sort.Search(len(p.ordered), func(i int) bool {
		o := p.ordered[i]
		if o.PublishedAt.Equal(a.PublishedAt) {
			return o.ID > a.ID
		}
		return o.PublishedAt.After(a.PublishedAt)
	})
	p.ordered = append(p.ordered, Announcement{})
	copy(p.ordered[i+1:], p.ordered[i:])
	p.ordered[i] = a
	p.nextID++
	p.mu.Unlock()

	if p.notify != nil {
		p.notify(EventPublished, p.dto(a))
	}
	return a, nil
}

// ServeHTTP dispatches /v1/announcements/* (read-only, all require Bearer).
func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *Provider) route(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixAnnouncements)
	if path == "" || path == "/" {
		if r.Method == http.MethodGet {
			p.handleList(w, r)
			return
		}
		p.writeInvalid(w, r, "list requires GET")
		return
	}
	if !strings.Contains(path, "/") {
		if r.Method == http.MethodGet {
			p.handleDetail(w, r, path)
			return
		}
		p.writeInvalid(w, r, "detail requires GET")
		return
	}
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeNotFound, "no route for "+r.URL.Path)
}

// handleList traverses the write-time ordered slice in reverse: skips cursor visible items and takes limit of them;
// if visible items remain after a full page → next cursor (item-for-item identical to herald's collect-then-slice output).
func (p *Provider) handleList(w http.ResponseWriter, r *http.Request) {
	limit, cursor, err := pageParams(r)
	if err != nil {
		p.writeInvalid(w, r, err.Error())
		return
	}
	dims := filterDims(r)
	now := p.clock()
	p.mu.RLock()
	items := make([]announcementDTO, 0, limit)
	next := ""
	seen := 0
	for i := len(p.ordered) - 1; i >= 0; i-- {
		a := p.ordered[i]
		if !a.visible(now) || !a.visibleTo(dims) {
			continue
		}
		if seen < cursor {
			seen++
			continue
		}
		if len(items) < limit {
			items = append(items, p.dto(a))
			continue
		}
		next = strconv.Itoa(cursor + limit) // page full and visible items remain: there is a next page
		break
	}
	p.mu.RUnlock()
	aggregation.WriteData(w, pageDTO{Items: items, NextCursor: next})
}

// handleDetail map index O(1); missing/expired/startAt not yet reached/excluded by targeting
// all return the same code: no existence leak (contract).
func (p *Provider) handleDetail(w http.ResponseWriter, r *http.Request, id string) {
	dims := filterDims(r)
	now := p.clock()
	p.mu.RLock()
	a, ok := p.byID[id]
	p.mu.RUnlock()
	if !ok || !a.visible(now) || !a.visibleTo(dims) {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeAnnouncementNotFound, "announcement not found")
		return
	}
	aggregation.WriteData(w, p.dto(a))
}

func (p *Provider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeInvalidArgument, msg)
}

func (a Announcement) visible(now time.Time) bool {
	if a.PublishedAt.After(now) {
		return false
	}
	if a.StartAt != nil && now.Before(*a.StartAt) {
		return false
	}
	if a.EndAt != nil && now.After(*a.EndAt) {
		return false
	}
	return true
}

// filterDims targeted dimensions carried by the request (contract v1.1: platform/appVersion/region/language;
// unknown query parameters are tolerated and ignored; unknown dimension keys are an admin-face open set, matching follows the same rule).
func filterDims(r *http.Request) map[string]string {
	q := r.URL.Query()
	dims := make(map[string]string, 4)
	for _, k := range []string{"platform", "appVersion", "region", "language"} {
		if v := q.Get(k); v != "" {
			dims[k] = v
		}
	}
	return dims
}

// visibleTo targeted matching (contract v1.1): for every dimension present in filters, if the request carries the
// corresponding parameter and its value is not in the set → invisible; if the request lacks that dimension → the dimension does not exclude (default skip).
func (a Announcement) visibleTo(dims map[string]string) bool {
	for dim, allowed := range a.Filters {
		if len(allowed) == 0 {
			continue // empty set = dimension not active (default-skip semantics)
		}
		if v, ok := dims[dim]; ok && !containsStr(allowed, v) {
			return false
		}
	}
	return true
}

func containsStr(set []string, v string) bool {
	for _, s := range set {
		if s == v {
			return true
		}
	}
	return false
}

func (p *Provider) dto(a Announcement) announcementDTO {
	return announcementDTO{
		ID:          a.ID,
		Title:       a.Title,
		Body:        a.Body,
		Severity:    a.Severity,
		StartAt:     formatMilliPtr(a.StartAt),
		EndAt:       formatMilliPtr(a.EndAt),
		PublishedAt: formatMilli(a.PublishedAt),
		Filters:     a.Filters,
		Language:    a.Language,
		GroupKey:    a.GroupKey,
	}
}

// pageParams parses limit (default 20, max 100) and cursor (offset index; empty = 0).
func pageParams(r *http.Request) (limit, cursor int, err error) {
	limit = 20
	if v := r.URL.Query().Get("limit"); v != "" {
		limit, err = strconv.Atoi(v)
		if err != nil || limit < 1 || limit > 100 {
			return 0, 0, errInvalid("limit 须为 1-100")
		}
	}
	if v := r.URL.Query().Get("cursor"); v != "" {
		cursor, err = strconv.Atoi(v)
		if err != nil || cursor < 0 {
			return 0, 0, errInvalid("cursor 非法")
		}
	}
	return limit, cursor, nil
}

// errInvalid parameter-class error (envelope COMMON_INVALID_ARGUMENT).
type invalidError string

func (e invalidError) Error() string { return string(e) }

func errInvalid(msg string) error { return invalidError(msg) }

func formatMilli(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

func formatMilliPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := formatMilli(*t)
	return &s
}
