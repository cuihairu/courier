// Package croupieralt the support second implementation (batch 73, contract docs/contract/support.md).
//
// The same frozen contract as the default croupier, but the list organization and paging model are deliberately different — proving the
// contract constrains behavior, not implementation:
//   - croupier (organize at read time): a list read scans the whole table → filters by owner → sorts at read time; the cursor =
//     an offset index (nextCursor = the window's last index, echoed back verbatim by the client)
//   - this implementation (organize at write time + keyset cursor): each owner keeps a ticket-ID index maintained in the
//     total order (updatedAt ms descending, id ascending), re-ordered in place by the write paths (create/append/reply/close/
//     attachment registration); the cursor = an opaque keyset anchor `<updatedAt ms>|<ticket ID>`, a page = the window strictly
//     after the anchor — it does not drift under concurrent inserts (the classic flaw of offset cursors); the contract only requires
//     cursor opacity (primitives.md:55) and illegal → COMMON_INVALID_ARGUMENT (announcement.md:50)
//
// The two models are equivalent: over the same dataset and the same sort keys (updatedAt descending; millisecond precision matches the wire
// timestamps; the within-millisecond order is contract-unspecified behavior) they produce the same page content and the same last-page semantics
// (empty nextCursor = last page; an out-of-range/invalidated anchor = an empty page). The contract face (validation/state machine/ownership 404/
// FAQ/attachments/reports/appeals/push events) is verbatim-identical; conformance proof: e2e/support_conformance_test.go — the two
// implementations, same wire scenarios, same assertions (batch 18/64/67/68/69/70/71/72 precedents). An integrator switch =
// {"support":{"primary":"croupier-alt"}}, a one-line config change.
package croupieralt

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
)

// DefaultName registration name; the route table {"support":{"primary":"croupier-alt"}} swaps it in.
const DefaultName = "croupier-alt"

// EventTicketReplied push event type (contract messages.md event registry; sent on both reply and close).
const EventTicketReplied = "support.ticket_replied"

const prefixSupport = "/v1/support/"

// Options construction parameters (same shape as croupier.Options).
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// Clock current time (default time.Now).
	Clock func() time.Time
	// RequireAuth auth middleware (injected by main; nil = fail-closed, always 401).
	RequireAuth func(http.Handler) http.Handler
	// Notify push hook (support.ticket_replied, carrying replyEventDTO); nil = no push.
	Notify func(eventType string, data any)
	// TicketRatePerMinute / TicketRateBurst ticket-creation rate limiting (contract: default 5/minute).
	TicketRatePerMinute int
	TicketRateBurst     int

	// AttachmentSigner attachment direct-upload presigning (contract v1.1 F44; nil = the attachment capability fails closed with 501).
	AttachmentSigner Signer
	// MaxAttachmentsPerTicket per-ticket attachment cap (contract default 3).
	MaxAttachmentsPerTicket int
	// MaxAttachmentBytes per-file cap in bytes (contract default 10 MiB).
	MaxAttachmentBytes int64
	// AttachmentTypes allowed contentTypes (contract default 5 entries; nil = use the default table).
	AttachmentTypes map[string]bool
	// AttachmentTTL presign validity window (contract default 10 minutes).
	AttachmentTTL time.Duration

	// PenaltyStore the penalty projection source (contract v1.1 F45; nil = the penalty/appeal capability fails closed with 501).
	PenaltyStore PenaltyStore
}

// replyEventDTO the push event data (contract messages.md: {ticketId}).
type replyEventDTO struct {
	TicketID string `json:"ticketId"`
}

// ticketDTO the wire shape (contract data model).
type ticketDTO struct {
	ID        string         `json:"id"`
	Title     string         `json:"title"`
	Status    string         `json:"status"`
	Category  string         `json:"category"`
	Context   map[string]any `json:"context,omitempty"` // v1.1: pass-through echo with zero interpretation
	CreatedAt string         `json:"createdAt"`
	UpdatedAt string         `json:"updatedAt"`
}

type messageDTO struct {
	SenderType string `json:"senderType"`
	Body       string `json:"body"`
	CreatedAt  string `json:"createdAt"`
}

type ticketPageDTO struct {
	Items      []ticketDTO `json:"items"`
	NextCursor string      `json:"nextCursor"`
}

type detailDTO struct {
	Ticket      ticketDTO       `json:"ticket"`
	Messages    []messageDTO    `json:"messages"`
	Attachments []attachmentDTO `json:"attachments"` // v1.1: additive extension, append order
}

type faqDTO struct {
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Answer   string   `json:"answer"`
	Keywords []string `json:"keywords"`
}

type faqPageDTO struct {
	Items      []faqDTO `json:"items"`
	NextCursor string   `json:"nextCursor"`
}

type messageRecord struct {
	senderType string
	body       string
	createdAt  time.Time
}

type ticketRecord struct {
	id          string
	owner       string // accountId
	title       string
	status      string
	category    string
	context     map[string]any // v1.1: ticket context (open set, zero server-side interpretation)
	messages    []messageRecord
	attachments []attachmentRecord // v1.1: attachment registration rows (append order)
	createdAt   time.Time
	updatedAt   time.Time
}

// SupportProvider the support tickets and FAQ second implementation (write-time owner index + keyset cursor).
type SupportProvider struct {
	name    string
	clock   func() time.Time
	auth    func(http.Handler) http.Handler
	notify  func(eventType string, data any)
	limiter *middleware.RateLimiter

	signer            Signer
	maxAttachments    int
	maxAttachmentSize int64
	attachmentTypes   map[string]bool
	uploadTTL         time.Duration

	mu        sync.RWMutex
	tickets   map[string]*ticketRecord
	byOwner   map[string][]string // per-owner ordered index (heterogeneity face): (updatedAt ms descending, id ascending)
	faqs      []faqRecord
	reports   []reportRecord // v1.1 F45: report registrations (player-side writes, consumed by the admin plane)
	penalties PenaltyStore   // v1.1 F45: the penalty projection source (nil = fail-closed 501)
}

type faqRecord struct {
	id       string
	question string
	answer   string
	keywords []string
}

// New builds the support Provider second implementation.
func New(opts Options) *SupportProvider {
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
	if opts.TicketRatePerMinute <= 0 {
		opts.TicketRatePerMinute = 5
	}
	if opts.TicketRateBurst <= 0 {
		opts.TicketRateBurst = 5
	}
	if opts.MaxAttachmentsPerTicket <= 0 {
		opts.MaxAttachmentsPerTicket = defaultMaxAttachmentsPerTicket
	}
	if opts.MaxAttachmentBytes <= 0 {
		opts.MaxAttachmentBytes = defaultMaxAttachmentBytes
	}
	if opts.AttachmentTTL <= 0 {
		opts.AttachmentTTL = defaultAttachmentTTL
	}
	return &SupportProvider{
		name:              opts.Name,
		clock:             opts.Clock,
		auth:              authMW,
		notify:            opts.Notify,
		limiter:           middleware.NewRateLimiter(opts.TicketRatePerMinute, opts.TicketRateBurst),
		signer:            opts.AttachmentSigner,
		maxAttachments:    opts.MaxAttachmentsPerTicket,
		maxAttachmentSize: opts.MaxAttachmentBytes,
		attachmentTypes:   opts.AttachmentTypes,
		uploadTTL:         opts.AttachmentTTL,
		penalties:         opts.PenaltyStore,
		tickets:           make(map[string]*ticketRecord),
		byOwner:           make(map[string][]string),
	}
}

// Name provider identifier.
func (p *SupportProvider) Name() string { return p.name }

// Capability capability domain: support.
func (p *SupportProvider) Capability() providers.Capability { return providers.CapSupport }

// HealthCheck the in-memory store is always available.
func (p *SupportProvider) HealthCheck(_ context.Context) error { return nil }

// CreateTicket a test/ops convenience entry outside the admin plane (equivalent to POST /tickets, does not consume rate limit).
func (p *SupportProvider) CreateTicket(owner, title, body, category string) (Ticket, error) {
	return p.createTicket(owner, title, body, category, nil)
}

// Ticket a ticket snapshot from the admin plane's perspective.
type Ticket struct {
	ID        string
	Status    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// AgentReply admin plane: an agent replies → status flips to REPLIED + broadcasts support.ticket_replied.
func (p *SupportProvider) AgentReply(ticketID, body string) error {
	return p.agentAppend(ticketID, "AGENT", body, "REPLIED")
}

// AgentClose admin plane: close the ticket (CLOSED) + broadcast (clients must learn it is no longer replyable).
func (p *SupportProvider) AgentClose(ticketID string) error {
	p.mu.Lock()
	rec, ok := p.tickets[ticketID]
	if !ok {
		p.mu.Unlock()
		return errNotFound
	}
	rec.status = "CLOSED"
	rec.updatedAt = p.clock()
	p.touchLocked(rec) // heterogeneity face: updatedAt changed → the owner index is re-ordered in place
	p.mu.Unlock()
	if p.notify != nil {
		p.notify(EventTicketReplied, replyEventDTO{TicketID: ticketID})
	}
	return nil
}

// AddFAQ admin plane: add a knowledge entry.
func (p *SupportProvider) AddFAQ(question, answer string, keywords []string) (faqDTO, error) {
	faqID, err := newUUIDv7(p.clock())
	if err != nil {
		return faqDTO{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f := faqRecord{
		id:       "faq_" + faqID,
		question: question,
		answer:   answer,
		keywords: keywords,
	}
	p.faqs = append(p.faqs, f)
	return faqDTO{ID: f.id, Question: f.question, Answer: f.answer, Keywords: f.keywords}, nil
}

// ServeHTTP dispatches /v1/support/* (all require Bearer).
func (p *SupportProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *SupportProvider) route(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixSupport)
	switch {
	case path == "faq" && r.Method == http.MethodGet:
		p.handleFAQ(w, r)
	case path == "tickets":
		switch r.Method {
		case http.MethodPost:
			p.handleCreate(w, r)
		case http.MethodGet:
			p.handleList(w, r)
		default:
			p.writeInvalid(w, r, "tickets requires POST/GET")
		}
	case strings.HasPrefix(path, "tickets/"):
		rest := strings.TrimPrefix(path, "tickets/")
		if i := strings.Index(rest, "/"); i >= 0 {
			id, action := rest[:i], rest[i+1:]
			if action == "messages" && r.Method == http.MethodPost {
				p.handleAppend(w, r, id)
				return
			}
			if action == "attachments" && r.Method == http.MethodPost {
				p.handleRequestUpload(w, r, id)
				return
			}
			p.writeNotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			p.handleDetail(w, r, rest)
			return
		}
		p.writeInvalid(w, r, "ticket detail requires GET")
	case path == "reports": // v1.1 F45: report acceptance
		if r.Method == http.MethodPost {
			p.handleReport(w, r)
			return
		}
		p.writeInvalid(w, r, "reports requires POST")
	case path == "penalties": // v1.1 F45: my penalties (projection)
		if r.Method == http.MethodGet {
			p.handleListPenalties(w, r)
			return
		}
		p.writeInvalid(w, r, "penalties requires GET")
	case strings.HasPrefix(path, "penalties/"):
		rest := strings.TrimPrefix(path, "penalties/")
		if i := strings.Index(rest, "/"); i >= 0 {
			id, action := rest[:i], rest[i+1:]
			if action == "appeal" && r.Method == http.MethodPost {
				p.handleAppeal(w, r, id)
				return
			}
			p.writeNotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			p.handleGetPenalty(w, r, rest)
			return
		}
		p.writeInvalid(w, r, "penalty detail requires GET")
	default:
		p.writeNotFound(w, r)
	}
}

func (p *SupportProvider) handleCreate(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		p.writeUnauthenticated(w, r)
		return
	}
	var req struct {
		Title    string         `json:"title"`
		Body     string         `json:"body"`
		Category string         `json:"category"`
		Context  map[string]any `json:"context"` // v1.1: optional, flat open set
	}
	if !p.decode(w, r, &req) {
		return
	}
	if req.Context != nil {
		if err := validContext(req.Context); err != nil {
			p.writeInvalid(w, r, err.Error())
			return
		}
	}
	if p.limiter != nil {
		if ok, retryAfter := p.limiter.Allow(id.AccountID); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeRateLimited, "too many tickets")
			return
		}
	}
	t, err := p.createTicket(id.AccountID, req.Title, req.Body, req.Category, req.Context)
	if err != nil {
		p.writeInvalid(w, r, err.Error())
		return
	}
	p.mu.RLock()
	rec := p.tickets[t.ID]
	dto := ticketDTOOf(rec)
	p.mu.RUnlock()
	aggregation.WriteData(w, dto)
}

func (p *SupportProvider) handleAppend(w http.ResponseWriter, r *http.Request, ticketID string) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		p.writeUnauthenticated(w, r)
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if !p.decode(w, r, &req) {
		return
	}
	p.mu.Lock()
	rec, ok := p.tickets[ticketID]
	if !ok || rec.owner != id.AccountID {
		p.mu.Unlock()
		p.writeNotFound(w, r)
		return
	}
	if rec.status == "CLOSED" {
		p.mu.Unlock()
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeSupportTicketClosed, "ticket closed")
		return
	}
	if req.Body == "" || len([]rune(req.Body)) > 4000 {
		p.mu.Unlock()
		p.writeInvalid(w, r, "body 1-4000 字符")
		return
	}
	now := p.clock()
	rec.messages = append(rec.messages, messageRecord{senderType: "PLAYER", body: req.Body, createdAt: now})
	rec.updatedAt = now
	// a player message does not change the status (contract: only an agent reply flips it to REPLIED).
	p.touchLocked(rec) // heterogeneity face: updatedAt changed → the owner index is re-ordered in place
	dto := messageDTO{SenderType: "PLAYER", Body: req.Body, CreatedAt: formatMilli(now)}
	p.mu.Unlock()

	aggregation.WriteData(w, dto)
}

// handleList takes the window directly from the per-owner ordered index (heterogeneity face: zero scans, zero sorts) + keyset-cursor paging.
func (p *SupportProvider) handleList(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		p.writeUnauthenticated(w, r)
		return
	}
	limit, anchor, err := pageParams(r)
	if err != nil {
		p.writeInvalid(w, r, err.Error())
		return
	}
	p.mu.RLock()
	lst := p.byOwner[id.AccountID]
	start := 0
	if anchor.id != "" {
		start = len(lst) // anchor invalidated → empty page (same shape as the read-side offset going out of range)
		for i, tid := range lst {
			if tid == anchor.id && p.tickets[tid].updatedAt.UnixMilli() == anchor.ms {
				start = i + 1
				break
			}
		}
	}
	end := start + limit
	if end > len(lst) {
		end = len(lst)
	}
	items := make([]ticketDTO, 0, limit)
	for _, tid := range lst[start:end] {
		items = append(items, ticketDTOOf(p.tickets[tid]))
	}
	var next string
	if end < len(lst) && end > start {
		next = encodeCursor(p.tickets[lst[end-1]])
	}
	p.mu.RUnlock()
	aggregation.WriteData(w, ticketPageDTO{Items: items, NextCursor: next})
}

func (p *SupportProvider) handleDetail(w http.ResponseWriter, r *http.Request, ticketID string) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		p.writeUnauthenticated(w, r)
		return
	}
	p.mu.RLock()
	rec, owned := p.tickets[ticketID]
	if !owned || rec.owner != id.AccountID {
		p.mu.RUnlock()
		p.writeNotFound(w, r)
		return
	}
	dto := detailDTO{
		Ticket:      ticketDTOOf(rec),
		Messages:    make([]messageDTO, 0, len(rec.messages)),
		Attachments: p.attachmentsOf(rec), // v1.1: append order
	}
	for _, m := range rec.messages { // createdAt ascending (append order)
		dto.Messages = append(dto.Messages, messageDTO{
			SenderType: m.senderType, Body: m.body, CreatedAt: formatMilli(m.createdAt),
		})
	}
	p.mu.RUnlock()
	aggregation.WriteData(w, dto)
}

func (p *SupportProvider) handleFAQ(w http.ResponseWriter, r *http.Request) {
	keyword := strings.ToLower(r.URL.Query().Get("keyword"))
	if keyword == "" && r.URL.Query().Has("keyword") {
		p.writeInvalid(w, r, "keyword 不能为空串")
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 50 {
			p.writeInvalid(w, r, "limit 须为 1-50")
			return
		}
		limit = n
	}
	p.mu.RLock()
	items := make([]faqDTO, 0)
	for _, f := range p.faqs {
		if keyword == "" || faqMatch(f, keyword) {
			items = append(items, faqDTO{ID: f.id, Question: f.question, Answer: f.answer, Keywords: f.keywords})
		}
	}
	p.mu.RUnlock()
	// at most limit entries (the FAQ corpus is small, no cross-page paging; nextCursor is always empty = last page).
	if len(items) > limit {
		items = items[:limit]
	}
	aggregation.WriteData(w, faqPageDTO{Items: items, NextCursor: ""})
}

func faqMatch(f faqRecord, keywordLower string) bool {
	if strings.Contains(strings.ToLower(f.question), keywordLower) ||
		strings.Contains(strings.ToLower(f.answer), keywordLower) {
		return true
	}
	for _, k := range f.keywords {
		if strings.Contains(strings.ToLower(k), keywordLower) {
			return true
		}
	}
	return false
}

func (p *SupportProvider) createTicket(owner, title, body, category string, context map[string]any) (Ticket, error) {
	if title == "" || len([]rune(title)) > 120 {
		return Ticket{}, errInvalid("title 1-120 字符")
	}
	if body == "" || len([]rune(body)) > 4000 {
		return Ticket{}, errInvalid("body 1-4000 字符")
	}
	if category == "" {
		category = "OTHER"
	}
	now := p.clock()
	ticketID, err := newUUIDv7(now)
	if err != nil {
		return Ticket{}, err
	}
	rec := &ticketRecord{
		id:        "tkt_" + ticketID,
		owner:     owner,
		title:     title,
		status:    "OPEN",
		category:  category,
		context:   context,
		messages:  []messageRecord{{senderType: "PLAYER", body: body, createdAt: now}},
		createdAt: now,
		updatedAt: now,
	}
	p.mu.Lock()
	p.tickets[rec.id] = rec
	p.touchLocked(rec) // heterogeneity face: a created ticket enters the owner index
	p.mu.Unlock()
	return Ticket{ID: rec.id, Status: rec.status, CreatedAt: rec.createdAt, UpdatedAt: rec.updatedAt}, nil
}

func (p *SupportProvider) agentAppend(ticketID, senderType, body, status string) error {
	if body == "" || len([]rune(body)) > 4000 {
		return errInvalid("body 1-4000 字符")
	}
	p.mu.Lock()
	rec, ok := p.tickets[ticketID]
	if !ok {
		p.mu.Unlock()
		return errNotFound
	}
	now := p.clock()
	rec.messages = append(rec.messages, messageRecord{senderType: senderType, body: body, createdAt: now})
	rec.status = status
	rec.updatedAt = now
	p.touchLocked(rec) // heterogeneity face: updatedAt changed → the owner index is re-ordered in place
	p.mu.Unlock()
	if p.notify != nil {
		p.notify(EventTicketReplied, replyEventDTO{TicketID: ticketID})
	}
	return nil
}

// touchLocked re-orders the owner index (heterogeneity face): removed from its old position, then binary-inserted by
// (updatedAt ms descending, id ascending). The caller must hold the write lock; the index and the tickets table share one lock.
func (p *SupportProvider) touchLocked(rec *ticketRecord) {
	lst := p.byOwner[rec.owner]
	for i, tid := range lst {
		if tid == rec.id {
			lst = append(lst[:i], lst[i+1:]...)
			break
		}
	}
	ms := rec.updatedAt.UnixMilli()
	pos := sort.Search(len(lst), func(i int) bool {
		o := p.tickets[lst[i]]
		if oms := o.updatedAt.UnixMilli(); oms != ms {
			return oms < ms // strictly older → placed after rec
		}
		return lst[i] > rec.id // same millisecond: id ascending (within-millisecond order is contract-unspecified; a stable total order is chosen)
	})
	lst = append(lst, "")
	copy(lst[pos+1:], lst[pos:])
	lst[pos] = rec.id
	p.byOwner[rec.owner] = lst
}

func ticketDTOOf(rec *ticketRecord) ticketDTO {
	return ticketDTO{
		ID:        rec.id,
		Title:     rec.title,
		Status:    rec.status,
		Category:  rec.category,
		Context:   rec.context,
		CreatedAt: formatMilli(rec.createdAt),
		UpdatedAt: formatMilli(rec.updatedAt),
	}
}

// validContext ticket-context validation (contract support.md v1.1): a flat open-set map of primitive values only
// (string/number/boolean); keys 1–32 chars of [a-zA-Z0-9_.], ≤10 keys, single values ≤256 chars,
// the whole thing ≤1 KiB; over the limit → COMMON_INVALID_ARGUMENT. Server-side zero interpretation: no business-meaning allowlist.
func validContext(ctx map[string]any) error {
	if len(ctx) > 10 {
		return errInvalid("context ≤10 keys")
	}
	raw, err := json.Marshal(ctx)
	if err != nil || len(raw) > 1024 {
		return errInvalid("context ≤1KiB")
	}
	for k, v := range ctx {
		if n := len(k); n < 1 || n > 32 {
			return errInvalid("context key 1-32 chars")
		}
		for _, c := range k {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.') {
				return errInvalid("context key 仅限 [a-zA-Z0-9_.]")
			}
		}
		switch tv := v.(type) {
		case string:
			if utf8.RuneCountInString(tv) > 256 {
				return errInvalid("context string value ≤256 chars")
			}
		case float64, bool:
		default:
			return errInvalid("context value 须为 string/number/boolean")
		}
	}
	return nil
}

func (p *SupportProvider) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeInvalidArgument, "invalid JSON body")
		return false
	}
	return true
}

func (p *SupportProvider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeInvalidArgument, msg)
}

func (p *SupportProvider) writeUnauthenticated(w http.ResponseWriter, r *http.Request) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeUnauthenticated, "not authenticated")
}

func (p *SupportProvider) writeNotFound(w http.ResponseWriter, r *http.Request) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeSupportTicketNotFound, "ticket not found")
}

// cursorAnchor the keyset-cursor anchor (heterogeneity face): (updatedAt/issuedAt ms, the entry ID).
type cursorAnchor struct {
	ms int64
	id string
}

// encodeCursor anchor encoding: `<ms>|<ID>` (opaque on the wire, contract primitives.md:55).
func encodeCursor(rec *ticketRecord) string {
	return strconv.FormatInt(rec.updatedAt.UnixMilli(), 10) + "|" + rec.id
}

// decodeCursor anchor decoding: illegal format → COMMON_INVALID_ARGUMENT (contract announcement.md:50).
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

// pageParams parses limit (default 20, max 100) and the keyset cursor (heterogeneity face; empty = first page).
func pageParams(r *http.Request) (limit int, anchor cursorAnchor, err error) {
	limit = 20
	if v := r.URL.Query().Get("limit"); v != "" {
		limit, err = strconv.Atoi(v)
		if err != nil || limit < 1 || limit > 100 {
			return 0, cursorAnchor{}, errInvalid("limit 须为 1-100")
		}
	}
	if v := r.URL.Query().Get("cursor"); v != "" {
		anchor, err = decodeCursor(v)
		if err != nil {
			return 0, cursorAnchor{}, err
		}
	}
	return limit, anchor, nil
}

// attachment limit accessors (Options defaults are normalized in New, so no zero checks here).
func (p *SupportProvider) maxAttachmentLimit() int { return p.maxAttachments }

func (p *SupportProvider) maxAttachmentBytes() int64 { return p.maxAttachmentSize }

func (p *SupportProvider) attachmentTTL() time.Duration { return p.uploadTTL }

func (p *SupportProvider) allowedAttachmentTypes() map[string]bool { return p.attachmentTypes }

// errInvalid / errNotFound: argument-class and not-found (internal sentinels).
type invalidError string

func (e invalidError) Error() string { return string(e) }

func errInvalid(msg string) error { return invalidError(msg) }

var errNotFound = invalidError("not found")

func formatMilli(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}
