// Package carrieralt is the F62 mail second implementation (event-journal model).
//
// Same frozen contract as carrier but a different storage shape: mail state is
// derived by replaying an append-only event journal rather than a mutable map.
package carrieralt

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/audit"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
)

const (
	DefaultName  = "carrier-alt"
	EventUpdated = "mail.updated"
	prefixMail   = "/v1/mail/"
)

type Attachment struct {
	ID       string
	Type     string
	Amount   int64
	Currency string
}

type Mail struct {
	ID          string
	Owner       string
	Title       string
	Body        string
	Attachments []Attachment
	CreatedAt   time.Time
	ExpiresAt   *time.Time
}

type Options struct {
	Name        string
	Clock       func() time.Time
	RequireAuth func(http.Handler) http.Handler
	Notify      func(eventType string, data any)
	AuditSink   audit.AuditSink
	Claim       func(accountID, mailID string) error
}

type attachmentDTO struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency,omitempty"`
}

type mailDTO struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	Attachments []attachmentDTO `json:"attachments"`
	CreatedAt   string          `json:"createdAt"`
	ExpiresAt   *string         `json:"expiresAt,omitempty"`
}

type pageDTO struct {
	Items      []mailDTO `json:"items"`
	NextCursor string    `json:"nextCursor"`
}

type mailEventDTO struct {
	MailID string `json:"mailId"`
}

type journalEvent struct {
	Kind    string
	Mail    Mail
	Account string
	At      time.Time
}

type Provider struct {
	name      string
	clock     func() time.Time
	auth      func(http.Handler) http.Handler
	notify    func(string, any)
	auditSink audit.AuditSink
	claimHook func(accountID, mailID string) error

	mu      sync.RWMutex
	journal []journalEvent

	// inflight per-mail delivery-in-progress semaphore: while claimHook runs outside the lock, concurrent claims of
	// the same mail wait here and re-check once the outcome settles — externally identical to the original in-lock
	// execution; the hook itself takes no lock and may safely call back into this Provider (audit 2026-11-12 P1).
	inflight map[string]chan struct{}
}

func New(opts Options) *Provider {
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	authMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeUnauthenticated, "not authenticated")
		})
	}
	if opts.RequireAuth != nil {
		authMW = opts.RequireAuth
	}
	return &Provider{name: opts.Name, clock: opts.Clock, auth: authMW,
		notify: opts.Notify, auditSink: opts.AuditSink, claimHook: opts.Claim,
		journal: []journalEvent{}, inflight: map[string]chan struct{}{}}
}

func (p *Provider) Name() string                        { return p.name }
func (p *Provider) Capability() providers.Capability    { return providers.CapMail }
func (p *Provider) HealthCheck(_ context.Context) error { return nil }

func (p *Provider) Publish(owner, title, body string, attachments []Attachment, expiresAt *time.Time) (Mail, error) {
	if title == "" || len([]rune(title)) > 120 {
		return Mail{}, errInvalid("title 1-120")
	}
	if body == "" || len([]rune(body)) > 4000 {
		return Mail{}, errInvalid("body 1-4000")
	}
	for _, a := range attachments {
		if a.ID == "" || a.Type == "" || a.Amount < 0 {
			return Mail{}, errInvalid("attachment")
		}
	}
	mailID, err := newUUIDv7(p.clock())
	if err != nil {
		return Mail{}, err
	}
	m := Mail{ID: "mail_" + mailID, Owner: owner, Title: title, Body: body,
		Attachments: attachments, CreatedAt: p.clock(), ExpiresAt: expiresAt}
	p.mu.Lock()
	p.journal = append(p.journal, journalEvent{Kind: "publish", Mail: m, At: m.CreatedAt})
	p.mu.Unlock()
	return m, nil
}

func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *Provider) route(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixMail)
	if path == "" || path == "/" {
		if r.Method == http.MethodGet {
			p.handleList(w, r)
			return
		}
		p.writeInvalid(w, r, "list requires GET")
		return
	}
	if strings.HasSuffix(path, "/claim") && r.Method == http.MethodPost {
		p.handleClaim(w, r, strings.TrimSuffix(path, "/claim"))
		return
	}
	if !strings.Contains(path, "/") && r.Method == http.MethodGet {
		p.handleDetail(w, r, path)
		return
	}
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeNotFound, "no route for "+r.URL.Path)
}

// snapshot replays the journal into a projection (owner filter + visibility).
func (p *Provider) snapshot(accountID string, now time.Time) []mailDTO {
	var mails []Mail
	for _, e := range p.journal {
		if e.Kind != "publish" {
			continue
		}
		m := e.Mail
		if !(m.Owner == "" || m.Owner == accountID) {
			continue
		}
		if m.ExpiresAt != nil && !now.Before(*m.ExpiresAt) {
			continue
		}
		mails = append(mails, m)
	}
	// contract mail.md: createdAt is the list sort key (newest first); within the same millisecond, ascending IDs form a
	// total order, keeping pagination stable under keyset cursors (opaque per primitives.md).
	sort.Slice(mails, func(i, j int) bool {
		if !mails[i].CreatedAt.Equal(mails[j].CreatedAt) {
			return mails[i].CreatedAt.After(mails[j].CreatedAt)
		}
		return mails[i].ID < mails[j].ID
	})
	items := make([]mailDTO, 0, len(mails))
	for _, m := range mails {
		items = append(items, dto(m))
	}
	return items
}

func (p *Provider) handleList(w http.ResponseWriter, r *http.Request) {
	account, _ := auth.FromContext(r.Context())
	limit, anchor, err := pageParams(r)
	if err != nil {
		p.writeInvalid(w, r, err.Error())
		return
	}
	p.mu.RLock()
	items := p.snapshot(account.AccountID, p.clock())
	p.mu.RUnlock()
	start := 0
	if anchor.id != "" {
		start = len(items) // anchor invalidated → empty page (same shape as the existing croupieralt out-of-range).
		for i, it := range items {
			if it.ID == anchor.id {
				// the snapshot holds DTOs only; creation-ms comparison needs a round-trip. The anchor matches on ID+ms.
				if anchor.ms != -1 && createdAtMs(it.CreatedAt) == anchor.ms {
					start = i + 1
					break
				}
			}
		}
	}
	end := start + limit
	if end > len(items) {
		end = len(items)
	}
	var next string
	if end < len(items) && end > start {
		next = encodeCursor(items[end-1])
	}
	aggregation.WriteData(w, pageDTO{Items: items[start:end], NextCursor: next})
}

func (p *Provider) handleDetail(w http.ResponseWriter, r *http.Request, id string) {
	account, _ := auth.FromContext(r.Context())
	p.mu.RLock()
	items := p.snapshot(account.AccountID, p.clock())
	p.mu.RUnlock()
	for _, it := range items {
		if it.ID == id {
			aggregation.WriteData(w, it)
			return
		}
	}
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeMailNotFound, "mail not found")
}

// handleClaim claim (one-shot fulfillment; the same account repeating the same mail = the same result).
// claimHook runs outside the lock (audit 2026-11-12 P1: the original implementation held p.mu while calling
// integrator code, so a hook calling back into this Provider self-deadlocked). Concurrent claims of the same mail
// are serialized by the inflight signal: later arrivals wait for the delivery to settle, then re-check the whole
// round — same externally observable behavior as the original in-lock execution.
func (p *Provider) handleClaim(w http.ResponseWriter, r *http.Request, id string) {
	account, _ := auth.FromContext(r.Context())
	for {
		p.mu.Lock()
		items := p.snapshot(account.AccountID, p.clock())
		var found *mailDTO
		for i := range items {
			if items[i].ID == id {
				found = &items[i]
				break
			}
		}
		if found == nil {
			p.mu.Unlock()
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeMailNotFound, "mail not found")
			return
		}
		snap := *found // snapshot captured inside the lock: the response value does not drift with events appended during the hook
		repeated := false
		for _, e := range p.journal {
			if e.Kind == "claim" && e.Mail.ID == id && e.Account == account.AccountID {
				repeated = true
			}
		}
		if repeated {
			p.mu.Unlock()
			p.emit(account.AccountID, id, true, r)
			aggregation.WriteData(w, snap)
			return
		}
		if f, busy := p.inflight[id]; busy {
			// delivery of the same mail in progress: wait for it to settle, then re-check (while the hook runs outside the lock).
			p.mu.Unlock()
			<-f
			continue
		}
		f := make(chan struct{})
		p.inflight[id] = f
		p.mu.Unlock()

		hookErr := error(nil)
		if p.claimHook != nil {
			hookErr = p.claimHook(account.AccountID, id)
		}

		p.mu.Lock()
		delete(p.inflight, id)
		if hookErr == nil {
			p.journal = append(p.journal, journalEvent{Kind: "claim", Account: account.AccountID, Mail: Mail{ID: id}, At: p.clock()})
		}
		p.mu.Unlock()
		close(f)

		if hookErr != nil {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeUnavailable, hookErr.Error())
			return
		}
		p.emit(account.AccountID, id, false, r)
		aggregation.WriteData(w, snap)
		return
	}
}

func (p *Provider) emit(accountID, mailID string, repeated bool, r *http.Request) {
	if p.auditSink != nil {
		outcome := audit.AuditOutcomeOK
		if repeated {
			outcome = audit.AuditOutcomeRepeated
		}
		p.auditSink.Record(audit.AuditEvent{TraceID: middleware.TraceID(r.Context()),
			AccountID: accountID, Action: audit.AuditActionMailClaimed, Outcome: outcome, At: p.clock()})
	}
	if !repeated && p.notify != nil {
		p.notify(EventUpdated, mailEventDTO{MailID: mailID})
	}
}

func dto(m Mail) mailDTO {
	atts := make([]attachmentDTO, 0, len(m.Attachments))
	for _, a := range m.Attachments {
		atts = append(atts, attachmentDTO{ID: a.ID, Type: a.Type, Amount: a.Amount, Currency: a.Currency})
	}
	out := mailDTO{ID: m.ID, Title: m.Title, Body: m.Body, Attachments: atts,
		CreatedAt: m.CreatedAt.UTC().Format(time.RFC3339Nano)}
	if m.ExpiresAt != nil {
		s := m.ExpiresAt.UTC().Format(time.RFC3339Nano)
		out.ExpiresAt = &s
	}
	return out
}

type cursorAnchor struct {
	ms int64
	id string
}

func createdAtMs(s string) int64 {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return -1
	}
	return t.UnixMilli()
}

// encodeCursor anchor encoding: `<ms>|<ID>` (opaque on the wire, contract primitives.md).
func encodeCursor(it mailDTO) string {
	return strconv.FormatInt(createdAtMs(it.CreatedAt), 10) + "|" + it.ID
}

// decodeCursor anchor decoding: illegal format → COMMON_INVALID_ARGUMENT.
func decodeCursor(v string) (cursorAnchor, error) {
	i := strings.Index(v, "|")
	if i <= 0 || i == len(v)-1 {
		return cursorAnchor{}, errInvalid("cursor 非法")
	}
	ms, err := strconv.ParseInt(v[:i], 10, 64)
	if err != nil {
		return cursorAnchor{}, errInvalid("cursor 非法")
	}
	return cursorAnchor{ms: ms, id: v[i+1:]}, nil
}

func pageParams(r *http.Request) (int, cursorAnchor, error) {
	limit := 20
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 100 {
			return 0, cursorAnchor{}, errInvalid("limit 1-100")
		}
		limit = n
	}
	var anchor cursorAnchor
	if s := r.URL.Query().Get("cursor"); s != "" {
		var err error
		anchor, err = decodeCursor(s)
		if err != nil {
			return 0, cursorAnchor{}, err
		}
	}
	return limit, anchor, nil
}

func (p *Provider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidArgument, msg)
}

type invalidError string

func (e invalidError) Error() string { return string(e) }
func errInvalid(msg string) error    { return invalidError(msg) }

// newUUIDv7 generates an RFC 9562 UUIDv7 (time-ordered); entropy failure returns an error, never a zero-fill degrade (audit 2026-12-03).
func newUUIDv7(t time.Time) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("uuidv7: crypto/rand: %w", err)
	}
	ms := t.UnixMilli()
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	b[6] = (b[6] & 0x0f) | 0x70 // version 7
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10xx
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
