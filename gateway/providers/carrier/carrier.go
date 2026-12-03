// Package carrier is the default F62 mail Provider.
//
// Mail is an operations-to-player projection: individual mail is owned by one
// account, server-wide mail is owned by nobody and projected for everyone.
// Attachments are opaque item descriptors; granting stays in the integrator's
// fulfillment hook and mail is only the carrier (no second unit of value).
package carrier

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
	// DefaultName registration name (the main.go default route table points at it).
	DefaultName = "carrier"
	// EventUpdated push event type (contract messages.md event registry).
	EventUpdated = "mail.updated"

	prefixMail = "/v1/mail/"
)

// Attachment an attachment (the grant carrier, not a second unit of value; granting semantics belong to the integrator's hook).
type Attachment struct {
	ID       string
	Type     string
	Amount   int64
	Currency string
}

// Mail a mail item (admin-plane entity; empty Owner = server-wide mail).
type Mail struct {
	ID          string
	Owner       string
	Title       string
	Body        string
	Attachments []Attachment
	CreatedAt   time.Time
	ExpiresAt   *time.Time
}

// Options construction parameters.
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// Clock current time (creation timestamps and expiry checks); default time.Now.
	Clock func() time.Time
	// RequireAuth auth middleware; nil = fail-closed (always 401).
	RequireAuth func(http.Handler) http.Handler
	// Notify push hook (mail.updated); nil = no pushes.
	Notify func(eventType string, data any)
	// AuditSink audit trail seam (F33); nil = no audit events produced.
	AuditSink audit.AuditSink
	// Claim fulfillment hook (idempotent per account+mail; nil = sandbox bare-run books success).
	Claim func(accountID, mailID string) error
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

// Provider the read-only mail projection (default implementation: owner-indexed, read-time projection).
type Provider struct {
	name      string
	clock     func() time.Time
	auth      func(http.Handler) http.Handler
	notify    func(string, any)
	auditSink audit.AuditSink
	claimHook func(accountID, mailID string) error

	mu      sync.RWMutex
	byID    map[string]Mail
	byOwner map[string][]string
	claimed map[string]map[string]bool

	// inflight per-mail delivery-in-progress semaphore: while claimHook runs outside the lock, concurrent claims of
	// the same mail wait here and re-check once the outcome settles — externally identical to the original in-lock
	// execution; the hook itself takes no lock and may safely call back into this Provider (audit 2026-11-11 P1).
	inflight map[string]chan struct{}
}

// New builds the mail Provider.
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
	return &Provider{
		name: opts.Name, clock: opts.Clock, auth: authMW,
		notify: opts.Notify, auditSink: opts.AuditSink, claimHook: opts.Claim,
		byID: map[string]Mail{}, byOwner: map[string][]string{},
		claimed:  map[string]map[string]bool{},
		inflight: map[string]chan struct{}{},
	}
}

// Name provider identifier.
func (p *Provider) Name() string { return p.name }

// Capability capability domain: mail.
func (p *Provider) Capability() providers.Capability { return providers.CapMail }

// HealthCheck the in-memory store is always available.
func (p *Provider) HealthCheck(_ context.Context) error { return nil }

// Publish admin-plane delivery (operations side): empty owner = server-wide, otherwise targeted at one account.
func (p *Provider) Publish(owner, title, body string, attachments []Attachment, expiresAt *time.Time) (Mail, error) {
	if title == "" || len([]rune(title)) > 120 {
		return Mail{}, errInvalid("title 1-120 字符")
	}
	if body == "" || len([]rune(body)) > 4000 {
		return Mail{}, errInvalid("body 1-4000 字符")
	}
	for _, a := range attachments {
		if a.ID == "" || a.Type == "" || a.Amount < 0 {
			return Mail{}, errInvalid("attachment 须 id/type/amount>=0")
		}
	}
	mailID, err := newUUIDv7(p.clock())
	if err != nil {
		return Mail{}, err
	}
	p.mu.Lock()
	m := Mail{
		ID: "mail_" + mailID, Owner: owner, Title: title, Body: body,
		Attachments: attachments, CreatedAt: p.clock(), ExpiresAt: expiresAt,
	}
	p.byID[m.ID] = m
	p.byOwner[owner] = append(p.byOwner[owner], m.ID)
	p.mu.Unlock()
	return m, nil
}

// ServeHTTP dispatches /v1/mail/* (all require Bearer).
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

func (p *Provider) handleList(w http.ResponseWriter, r *http.Request) {
	account, _ := auth.FromContext(r.Context())
	limit, anchor, err := pageParams(r)
	if err != nil {
		p.writeInvalid(w, r, err.Error())
		return
	}
	now := p.clock()
	p.mu.RLock()
	ids := make([]string, 0, len(p.byOwner[account.AccountID])+len(p.byOwner[""]))
	ids = append(ids, p.byOwner[account.AccountID]...)
	ids = append(ids, p.byOwner[""]...)
	mails := make([]Mail, 0, len(ids))
	for _, mid := range ids {
		m := p.byID[mid]
		if m.visible(now) {
			mails = append(mails, m)
		}
	}
	p.mu.RUnlock()
	// contract mail.md: createdAt is the list sort key (newest first); within the same millisecond, ascending IDs form a
	// total order, keeping pagination stable under keyset cursors (opaque per primitives.md).
	sort.Slice(mails, func(i, j int) bool {
		if !mails[i].CreatedAt.Equal(mails[j].CreatedAt) {
			return mails[i].CreatedAt.After(mails[j].CreatedAt)
		}
		return mails[i].ID < mails[j].ID
	})
	start := 0
	if anchor.id != "" {
		start = len(mails) // anchor invalidated → empty page (same shape as the existing croupieralt out-of-range).
		for i, m := range mails {
			if m.ID == anchor.id && m.CreatedAt.UnixMilli() == anchor.ms {
				start = i + 1
				break
			}
		}
	}
	end := start + limit
	if end > len(mails) {
		end = len(mails)
	}
	items := make([]mailDTO, 0, end-start)
	for _, m := range mails[start:end] {
		items = append(items, dto(m))
	}
	var next string
	if end < len(mails) && end > start {
		next = encodeCursor(mails[end-1])
	}
	aggregation.WriteData(w, pageDTO{Items: items, NextCursor: next})
}

func (p *Provider) handleDetail(w http.ResponseWriter, r *http.Request, id string) {
	account, _ := auth.FromContext(r.Context())
	p.mu.RLock()
	m, ok := p.byID[id]
	p.mu.RUnlock()
	if !ok || !m.ownedBy(account.AccountID) || !m.visible(p.clock()) {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeMailNotFound, "mail not found")
		return
	}
	aggregation.WriteData(w, dto(m))
}

// handleClaim claim (one-shot fulfillment; the same account repeating the same mail = the same result).
// claimHook runs outside the lock (audit 2026-11-11 P1: the original implementation held p.mu while calling
// integrator code, so a hook calling back into this Provider self-deadlocked). Concurrent claims of the same mail
// are serialized by the inflight signal: later arrivals wait for the delivery to settle, then re-check the whole
// round — same externally observable behavior as the original in-lock execution.
func (p *Provider) handleClaim(w http.ResponseWriter, r *http.Request, id string) {
	account, _ := auth.FromContext(r.Context())
	for {
		// write lock: registering in inflight is a map write; concurrent registration under the read lock would be a concurrent map write.
		p.mu.Lock()
		m, ok := p.byID[id]
		if ok && (!m.ownedBy(account.AccountID) || !m.visible(p.clock())) {
			ok = false
		}
		if !ok {
			p.mu.Unlock()
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeMailNotFound, "mail not found")
			return
		}
		if p.claimed[account.AccountID][id] {
			p.mu.Unlock()
			p.emit(account.AccountID, id, true, r)
			aggregation.WriteData(w, dto(m))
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
			if p.claimed[account.AccountID] == nil {
				p.claimed[account.AccountID] = map[string]bool{}
			}
			p.claimed[account.AccountID][id] = true
		}
		p.mu.Unlock()
		close(f)

		if hookErr != nil {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeUnavailable, hookErr.Error())
			return
		}
		p.emit(account.AccountID, id, false, r)
		aggregation.WriteData(w, dto(m))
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

func (m Mail) ownedBy(accountID string) bool { return m.Owner == "" || m.Owner == accountID }
func (m Mail) visible(now time.Time) bool    { return m.ExpiresAt == nil || now.Before(*m.ExpiresAt) }

func dto(m Mail) mailDTO {
	atts := make([]attachmentDTO, 0, len(m.Attachments))
	for _, a := range m.Attachments {
		atts = append(atts, attachmentDTO{ID: a.ID, Type: a.Type, Amount: a.Amount, Currency: a.Currency})
	}
	out := mailDTO{ID: m.ID, Title: m.Title, Body: m.Body,
		Attachments: atts, CreatedAt: m.CreatedAt.UTC().Format(time.RFC3339Nano)}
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

// encodeCursor anchor encoding: `<ms>|<ID>` (opaque on the wire, contract primitives.md).
func encodeCursor(m Mail) string {
	return strconv.FormatInt(m.CreatedAt.UnixMilli(), 10) + "|" + m.ID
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
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeInvalidArgument, msg)
}

// errInvalid argument-class error (COMMON_INVALID_ARGUMENT envelope).
type invalidError string

func (e invalidError) Error() string { return string(e) }

func errInvalid(msg string) error { return invalidError(msg) }

// newUUIDv7 generates an RFC 9562 UUIDv7 (time-ordered; contract mail.md "ID").
// Entropy failure returns an error, never a zero-fill degrade (audit 2026-12-03).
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
