// Package herald default announcements provider (M2, contract docs/contract/announcement.md).
//
// Capability domain announcements (/v1/announcements/*), player-side read-only projection:
// list (visibility-window filtering, publishedAt descending, limit/cursor pagination) + detail.
// Publishing goes through the admin face (integrator ops system) — this package's Publish is the admin entry point; after a successful publish it is
// broadcast via the Notify hook as announcement.published (wired to chirp.Hub; nil = no push).
package herald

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

// DefaultName registration name (the main.go default routing table points at it).
const DefaultName = "herald"

// EventPublished push event type (contract messages.md event registry).
const EventPublished = "announcement.published"

const prefixAnnouncements = "/v1/announcements/"

// Options constructor parameters.
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// Clock current time (visibility-window checks and publish time; default time.Now).
	Clock func() time.Time
	// RequireAuth auth middleware (main injects auth.RequireAuth(verifier));
	// nil = fail-closed (always 401): forgetting to inject it must not turn into free access.
	RequireAuth func(http.Handler) http.Handler
	// Notify push hook (announcement.published, argument is announcementDTO); nil = no push.
	Notify func(eventType string, data any)
}

// Announcement admin-face entity (ops side).
type Announcement struct {
	ID          string
	Title       string
	Body        string
	Severity    string
	StartAt     *time.Time
	EndAt       *time.Time
	PublishedAt time.Time
	// Filters targeted filter dimensions (v1.1): dimension → value-set open map; nil = no filtering, fully visible.
	// Server-side matching basis + read-only echo; SDKs do not interpret the content (contract announcement.md).
	Filters map[string][]string
	// Language language declaration (F76, RFC 5646 tag; empty = no language restriction, fully visible);
	// GroupKey admin-face link between multi-language entries of the same content (clients do not interpret). Both are metadata and do not participate in matching.
	Language string
	GroupKey string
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

// AnnouncementProvider read-only announcements projection.
type AnnouncementProvider struct {
	name   string
	clock  func() time.Time
	auth   func(http.Handler) http.Handler
	notify func(eventType string, data any)

	mu     sync.RWMutex
	nextID int
	items  []Announcement // publish order (ascending); sorted at read time
}

// New builds the announcements provider.
func New(opts Options) *AnnouncementProvider {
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
	return &AnnouncementProvider{
		name:   opts.Name,
		clock:  opts.Clock,
		auth:   authMW,
		notify: opts.Notify,
		nextID: 1,
	}
}

// Name provider identifier.
func (p *AnnouncementProvider) Name() string { return p.name }

// Capability capability domain: announcements.
func (p *AnnouncementProvider) Capability() providers.Capability { return providers.CapAnnouncements }

// HealthCheck in-memory storage is always available.
func (p *AnnouncementProvider) HealthCheck(_ context.Context) error { return nil }

// Publish admin-face publish (ops side): validate, assign ann_ ID, enqueue, broadcast.
// filters holds the targeted filter dimensions (v1.1, open map, nil = no filtering); the condition DSL does not enter the player contract.
// language/groupKey are multi-language declaration fields (F76, optional; language should be an RFC 5646 tag and does not participate in matching).
func (p *AnnouncementProvider) Publish(title, body, severity string, startAt, endAt *time.Time,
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
	p.items = append(p.items, a)
	p.nextID++
	p.mu.Unlock()

	if p.notify != nil {
		p.notify(EventPublished, p.dto(a))
	}
	return a, nil
}

// ServeHTTP dispatches /v1/announcements/* (read-only, all require Bearer).
func (p *AnnouncementProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *AnnouncementProvider) route(w http.ResponseWriter, r *http.Request) {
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

func (p *AnnouncementProvider) handleList(w http.ResponseWriter, r *http.Request) {
	limit, cursor, err := pageParams(r)
	if err != nil {
		p.writeInvalid(w, r, err.Error())
		return
	}
	dims := filterDims(r)
	now := p.clock()
	p.mu.RLock()
	visible := make([]Announcement, 0, len(p.items))
	for _, a := range p.items {
		if a.visible(now) && a.visibleTo(dims) {
			visible = append(visible, a)
		}
	}
	p.mu.RUnlock()

	// publishedAt descending; ties broken stably by ID.
	sort.Slice(visible, func(i, j int) bool {
		if !visible[i].PublishedAt.Equal(visible[j].PublishedAt) {
			return visible[i].PublishedAt.After(visible[j].PublishedAt)
		}
		return visible[i].ID > visible[j].ID
	})
	items := make([]announcementDTO, 0, limit)
	next := ""
	if cursor < len(visible) {
		end := cursor + limit
		if end > len(visible) {
			end = len(visible)
		}
		for _, a := range visible[cursor:end] {
			items = append(items, p.dto(a))
		}
		if end < len(visible) {
			next = strconv.Itoa(end)
		}
	}
	aggregation.WriteData(w, pageDTO{Items: items, NextCursor: next})
}

func (p *AnnouncementProvider) handleDetail(w http.ResponseWriter, r *http.Request, id string) {
	dims := filterDims(r)
	now := p.clock()
	p.mu.RLock()
	var found *Announcement
	for i := range p.items {
		if p.items[i].ID == id {
			found = &p.items[i]
			break
		}
	}
	p.mu.RUnlock()

	// missing/expired/startAt not yet reached/excluded by targeting all return the same code: no existence leak (contract).
	if found == nil || !found.visible(now) || !found.visibleTo(dims) {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeAnnouncementNotFound, "announcement not found")
		return
	}
	aggregation.WriteData(w, p.dto(*found))
}

func (p *AnnouncementProvider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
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

func (p *AnnouncementProvider) dto(a Announcement) announcementDTO {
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
