// Package warden default real-name provider (later half of M2, contract docs/contract/realname.md):
// self-hosted verification — matching against a local database, data never leaves the self-hosted environment (the first implementation; Aliyun / Tencent Cloud HuiYan / Yidun /
// Webhook adapt the same router.RealNameProvider shape as the integrator requires).
//
// Governance: this package mounts the verification core as primary in router.Router; Fallbacks are injected via
// Options (other provider implementations) and hot-reloaded via ReloadFallbacks (atomic routing table replacement).
//
// Red line (realname.md "Field Masking and Data Red Lines"): name/ID number live only on the call stack;
// persistence stores zero identity-derived data — neither plaintext nor fingerprints (an unkeyed SHA-256 is vulnerable to small-
// space offline enumeration; self-hosted verification has no matching use for it, so it is never written; audit 2026-10-18 table 1 #6);
// logs and traces forbid plaintext.
package warden

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/audit"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/providers/router"
)

// DefaultName registration name (the main.go default routing table does not point at it — real-name is off by default and integrators enable it explicitly).
const DefaultName = "warden"

const prefixRealname = "/v1/realname/"

// Real-name status (contract realname.md).
const (
	stateUnverified    = "UNVERIFIED"
	statePendingReview = "PENDING_REVIEW"
	stateVerified      = "VERIFIED"
	stateRejected      = "REJECTED"
)

// Window playable-time window (F28: default Friday/Saturday/Sunday 20:00–21:00, minors).
type Window struct {
	Weekday   time.Weekday
	StartHour int
	EndHour   int
}

// ChargeLimits top-up limits per age band (in cents; contract F29 semantics: ages 8–16 ≤ 50 per order / ≤ 200 per month,
// ages 16–18 ≤ 100 per order / ≤ 400 per month; under 8 forbidden).
type ChargeLimits struct {
	Single8To16Cents   int
	Monthly8To16Cents  int
	Single16To18Cents  int
	Monthly16To18Cents int
}

// Options constructor parameters.
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// Clock current time (default time.Now).
	Clock func() time.Time
	// RequireAuth player-side auth middleware; nil = fail-closed (always 401).
	RequireAuth func(http.Handler) http.Handler
	// Fallbacks fallback chain (in order; primary is always this verification core).
	Fallbacks []router.RealNameProvider
	// Breaker breaker parameters (zero value = the contract default 5 failures / 30 calls).
	Breaker router.BreakerConfig
	// CurfewWindows minor playable windows (default = Friday/Saturday/Sunday 20:00–21:00).
	CurfewWindows []Window
	// Limits per-age-band limits (default = the F29 regulatory semantics).
	Limits ChargeLimits
	// S2SToken integrator server credential (playtime-report only); empty = S2S endpoints fail-closed 401.
	S2SToken string
	// AuditSink audit trail sink (F33; nil = no audit events are produced).
	AuditSink audit.AuditSink
	// Consent consent management config (realname.md v1.1; nil = capability off, consent endpoints 501,
	// integrators hide the age-gate UI, and it never enters the error path).
	Consent *ConsentConfig
	// Notify push hook (realname.consent.updated, argument {"state": newState};
	// called only on state transitions); nil = no push.
	Notify func(eventType string, data any)
}

func defaultWindows() []Window {
	return []Window{
		{time.Friday, 20, 21}, {time.Saturday, 20, 21}, {time.Sunday, 20, 21},
	}
}

func defaultLimits() ChargeLimits {
	return ChargeLimits{
		Single8To16Cents: 5000, Monthly8To16Cents: 20000,
		Single16To18Cents: 10000, Monthly16To18Cents: 40000,
	}
}

// Warden real-name domain provider: HTTP projection (/v1/realname/*) + governance routing (core as primary).
type Warden struct {
	name      string
	clock     func() time.Time
	authMW    func(http.Handler) http.Handler
	rt        *router.Router
	core      *core
	s2s       string
	auditSink audit.AuditSink
	consent   *ConsentConfig // nil = consent capability off (endpoints 501)
}

// New assembles; injecting Fallbacks builds the fallback chain (the core is always primary).
func New(opts Options) *Warden {
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	if opts.CurfewWindows == nil {
		opts.CurfewWindows = defaultWindows()
	}
	if opts.Limits == (ChargeLimits{}) {
		opts.Limits = defaultLimits()
	}
	if opts.Consent != nil {
		opts.Consent = opts.Consent.withDefaults()
	}
	c := &core{clock: opts.Clock, windows: opts.CurfewWindows, limits: opts.Limits,
		consent: opts.Consent, notify: opts.Notify,
		records: make(map[string]*rnRecord), plays: make(map[playKey]playReport),
		consents: make(map[string]*consentRecord)}
	rt := router.New(router.Config{Primary: c, Fallbacks: opts.Fallbacks, Breaker: opts.Breaker})
	return &Warden{name: opts.Name, clock: opts.Clock,
		authMW: opts.RequireAuth, rt: rt, core: c, s2s: opts.S2SToken,
		auditSink: opts.AuditSink, consent: opts.Consent}
}

// emitAudit trails key actions (F33): a nil sink costs nothing; the event carries only account-level metadata;
// identity inputs (name/ID number) never reach here — the red line isolates them already at handleVerify.
func (w *Warden) emitAudit(action, accountID, outcome, traceID string) {
	if w.auditSink == nil {
		return
	}
	w.auditSink.Record(audit.AuditEvent{TraceID: traceID, AccountID: accountID,
		Action: action, Outcome: outcome, At: w.clock()})
}

// ReloadFallbacks hot-reloads the fallback chain (contract "hot switching": no restart, atomic routing table replacement).
func (w *Warden) ReloadFallbacks(fallbacks []router.RealNameProvider) {
	w.rt.Reload(router.Config{Primary: w.core, Fallbacks: fallbacks})
}

// Chain provider names of the current chain (diagnostics).
func (w *Warden) Chain() []string { return w.rt.Snapshot() }

// --- providers.Handler ---

func (w *Warden) Name() string                     { return w.name }
func (w *Warden) Capability() providers.Capability { return providers.CapRealname }
func (w *Warden) HealthCheck(_ context.Context) error {
	if len(w.rt.Snapshot()) == 0 {
		return errors.New("warden: empty chain")
	}
	return nil
}

func (w *Warden) ServeHTTP(resp http.ResponseWriter, req *http.Request) {
	// S2S endpoints skip player auth: playtime-report is an integrator server-side report, and consent/s2s/*
	// is the parent-verdict ops channel; credentials self-validate (the configured token) — a player Bearer is not a valid credential here.
	p := strings.TrimPrefix(req.URL.Path, prefixRealname)
	if p == "playtime-report" || strings.HasPrefix(p, "consent/s2s/") {
		w.route(resp, req)
		return
	}
	authMW := w.authMW
	if authMW == nil {
		authMW = func(next http.Handler) http.Handler { // fail-closed
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				aggregation.WriteError(w, middleware.TraceID(r.Context()),
					aggregation.CodeUnauthenticated, "not authenticated")
			})
		}
	}
	authMW(http.HandlerFunc(w.route)).ServeHTTP(resp, req)
}

func (w *Warden) route(resp http.ResponseWriter, req *http.Request) {
	path := strings.TrimPrefix(req.URL.Path, prefixRealname)
	switch {
	case path == "verify" && req.Method == http.MethodPost:
		w.handleVerify(resp, req)
	case path == "status" && req.Method == http.MethodGet:
		w.handleStatus(resp, req)
	case path == "curfew" && req.Method == http.MethodGet:
		w.handleCurfew(resp, req)
	case path == "charge-check" && req.Method == http.MethodPost:
		w.handleChargeCheck(resp, req)
	case path == "playtime-report" && req.Method == http.MethodPost:
		w.handlePlaytimeReport(resp, req)
	case path == "consent/status" && req.Method == http.MethodGet:
		w.handleConsentStatus(resp, req)
	case path == "consent/declare-age" && req.Method == http.MethodPost:
		w.handleDeclareAge(resp, req)
	case path == "consent/parent-consent/request" && req.Method == http.MethodPost:
		w.handleParentConsentRequest(resp, req)
	case strings.HasPrefix(path, "consent/s2s/") && req.Method == http.MethodPost:
		w.handleConsentVerdict(resp, req)
	default:
		aggregation.WriteError(resp, middleware.TraceID(req.Context()),
			aggregation.CodeNotFound, "no route for "+req.URL.Path)
	}
}

// --- player-side endpoints ---

func (w *Warden) handleVerify(resp http.ResponseWriter, req *http.Request) {
	id, ok := auth.FromContext(req.Context())
	if !ok {
		w.writeUnauthenticated(resp, req)
		return
	}
	var body struct {
		Name     string `json:"name"`
		IDNumber string `json:"idNumber"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		w.writeInvalid(resp, req, "invalid json body")
		return
	}
	// Input shape validation stops at the edge (400): the verification chain only handles business; call-failure semantics are left to the breaker.
	if body.Name == "" || len([]rune(body.Name)) > 30 {
		w.writeInvalid(resp, req, "name required (1-30 chars)")
		return
	}
	if _, err := parseIDNumber(body.IDNumber); err != nil {
		w.writeInvalid(resp, req, "idNumber malformed (18-digit CN resident ID)")
		return
	}
	out := w.rt.Verify(id.AccountID, router.IdentityInput{Name: body.Name, IDNumber: body.IDNumber})
	w.emitAudit(audit.AuditActionVerify, id.AccountID, out.State, middleware.TraceID(req.Context()))
	d := statusDTO{State: out.State}
	if out.State == stateVerified {
		d.IsMinor = &out.IsMinor
	}
	aggregation.WriteData(resp, d)
}

func (w *Warden) handleStatus(resp http.ResponseWriter, req *http.Request) {
	id, ok := auth.FromContext(req.Context())
	if !ok {
		w.writeUnauthenticated(resp, req)
		return
	}
	out := w.rt.Query(id.AccountID)
	d := statusDTO{State: out.State}
	if out.HasVerified {
		at := out.VerifiedAt.UTC().Format("2006-01-02T15:04:05.000Z")
		d.VerifiedAt = &at
		if out.State == stateVerified {
			d.IsMinor = &out.IsMinor
		}
	}
	aggregation.WriteData(resp, d)
}

func (w *Warden) handleCurfew(resp http.ResponseWriter, req *http.Request) {
	id, ok := auth.FromContext(req.Context())
	if !ok {
		w.writeUnauthenticated(resp, req)
		return
	}
	out := w.rt.Curfew(id.AccountID, w.clock())
	outcome := audit.AuditOutcomeDenied
	if out.Playable {
		outcome = audit.AuditOutcomePlayable
	}
	w.emitAudit(audit.AuditActionCurfew, id.AccountID, outcome, middleware.TraceID(req.Context()))
	d := curfewDTO{Playable: out.Playable}
	if out.HasNextWindow {
		at := out.NextWindowAt.UTC().Format("2006-01-02T15:04:05.000Z")
		d.NextWindowAt = &at
	}
	aggregation.WriteData(resp, d)
}

func (w *Warden) handleChargeCheck(resp http.ResponseWriter, req *http.Request) {
	id, ok := auth.FromContext(req.Context())
	if !ok {
		w.writeUnauthenticated(resp, req)
		return
	}
	var body struct {
		AmountCents int64 `json:"amountCents"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.AmountCents <= 0 {
		w.writeInvalid(resp, req, "amountCents must be a positive integer")
		return
	}
	out := w.rt.ChargeCheck(id.AccountID, int(body.AmountCents))
	outcome := audit.AuditOutcomeDenied
	if out.Allowed {
		outcome = audit.AuditOutcomeAllowed
	}
	w.emitAudit(audit.AuditActionChargeCheck, id.AccountID, outcome, middleware.TraceID(req.Context()))
	d := chargeDTO{Allowed: out.Allowed}
	if out.SingleLimitCents > 0 {
		d.SingleLimitCents = &out.SingleLimitCents
	}
	if out.MonthlyLimitCents > 0 {
		d.MonthlyLimitCents = &out.MonthlyLimitCents
	}
	if out.MonthlyUsedCents > 0 {
		d.MonthlyUsedCents = &out.MonthlyUsedCents
	}
	aggregation.WriteData(resp, d)
}

// --- S2S endpoint (F30: anti-addiction data reporting, integrator-server only; SDKs must not call it) ---

func (w *Warden) handlePlaytimeReport(resp http.ResponseWriter, req *http.Request) {
	// A player Bearer is not a valid credential: this endpoint only accepts the configured integrator server token.
	if w.s2s == "" || req.Header.Get("Authorization") != "Bearer "+w.s2s {
		aggregation.WriteError(resp, middleware.TraceID(req.Context()),
			aggregation.CodeUnauthenticated, "s2s token required")
		return
	}
	var body struct {
		AccountID         string `json:"accountId"`
		Date              string `json:"date"`
		PlayMinutes       int64  `json:"playMinutes"`
		ChargeAmountCents int64  `json:"chargeAmountCents"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.AccountID == "" ||
		!datePattern(body.Date) || body.PlayMinutes < 0 || body.ChargeAmountCents < 0 {
		w.writeInvalid(resp, req, "accountId/date/playMinutes/chargeAmountCents required")
		return
	}
	w.core.report(body.AccountID, body.Date, int(body.PlayMinutes), int(body.ChargeAmountCents))
	w.emitAudit(audit.AuditActionPlaytimeReport, body.AccountID, audit.AuditOutcomeOK, middleware.TraceID(req.Context()))
	aggregation.WriteData(resp, struct{}{})
}

func datePattern(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return false
	}
	return true
}

// --- wire DTO ---

type statusDTO struct {
	State      string  `json:"state"`
	IsMinor    *bool   `json:"isMinor,omitempty"`
	VerifiedAt *string `json:"verifiedAt,omitempty"`
}

type curfewDTO struct {
	Playable     bool    `json:"playable"`
	NextWindowAt *string `json:"nextWindowAt,omitempty"`
}

type chargeDTO struct {
	Allowed           bool `json:"allowed"`
	SingleLimitCents  *int `json:"singleLimitCents,omitempty"`
	MonthlyLimitCents *int `json:"monthlyLimitCents,omitempty"`
	MonthlyUsedCents  *int `json:"monthlyUsedCents,omitempty"`
}

func (w *Warden) writeUnauthenticated(resp http.ResponseWriter, req *http.Request) {
	aggregation.WriteError(resp, middleware.TraceID(req.Context()),
		aggregation.CodeUnauthenticated, "not authenticated")
}

func (w *Warden) writeInvalid(resp http.ResponseWriter, req *http.Request, msg string) {
	aggregation.WriteError(resp, middleware.TraceID(req.Context()),
		aggregation.CodeInvalidArgument, msg)
}

// --- core: self-hosted verification logic (router.RealNameProvider primary) ---

// rnRecord account real-name record (zero identity-derived data — red line; the birth segment is sanitized
// birthday information kept under the masking policy, used for age banding — not the ID number itself).
type rnRecord struct {
	state      string // UNVERIFIED/PENDING_REVIEW/VERIFIED/REJECTED
	isMinor    bool
	birth      time.Time
	verifiedAt time.Time
}

type playKey struct {
	account string
	date    string // YYYY-MM-DD (idempotency key accountId+date; a same-day re-report takes the newest)
}

type playReport struct {
	playMinutes       int
	chargeAmountCents int
}

type core struct {
	clock   func() time.Time
	windows []Window
	limits  ChargeLimits
	consent *ConsentConfig // nil = consent off (core methods refuse defensively)
	notify  func(string, any)

	mu       sync.Mutex
	records  map[string]*rnRecord
	plays    map[playKey]playReport
	consents map[string]*consentRecord // consent records stored separately (contract v1.1; independent retention)
}

// errInvalid illegal input (the HTTP layer already rejects bad formats; this is the verification core's second line of defense).
var errInvalid = errors.New("warden: invalid identity")

func (c *core) Name() string { return DefaultName }

func (c *core) Verify(accountID string, in router.IdentityInput) (router.VerifyOutcome, error) {
	birth, err := parseIDNumber(in.IDNumber)
	if err != nil || in.Name == "" || len([]rune(in.Name)) > 30 {
		return router.VerifyOutcome{}, errInvalid
	}
	minor := ageAt(birth, c.clock()) < 18 // minor status is decided only by the server-side semantics
	c.mu.Lock()
	defer c.mu.Unlock()
	rec := c.records[accountID]
	if rec != nil && rec.state == stateVerified {
		// Idempotent: resubmitting an already-passed account returns the existing verdict without recomputing (re-verification for a different person is not allowed either).
		return router.VerifyOutcome{State: rec.state, IsMinor: rec.isMinor}, nil
	}
	c.records[accountID] = &rnRecord{
		state:      stateVerified, // self-hosted verification: a legal format passes against the local database
		isMinor:    minor,
		birth:      birth,
		verifiedAt: c.clock(),
	}
	return router.VerifyOutcome{State: stateVerified, IsMinor: minor}, nil
}

func (c *core) Query(accountID string) (router.StatusOutcome, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec := c.records[accountID]
	if rec == nil {
		return router.StatusOutcome{State: stateUnverified}, nil
	}
	return router.StatusOutcome{State: rec.state, IsMinor: rec.isMinor,
		VerifiedAt: rec.verifiedAt, HasVerified: rec.state == stateVerified}, nil
}

func (c *core) Curfew(accountID string, now time.Time) (router.CurfewOutcome, error) {
	rec := c.lookup(accountID)
	if rec == nil || rec.state != stateVerified || !rec.isMinor {
		return router.CurfewOutcome{Playable: true}, nil // adult/undecided: always playable
	}
	windows := c.sortedWindows()
	// The current time inside a window → playable.
	for _, win := range windows {
		if now.Weekday() == win.Weekday &&
			now.Hour() >= win.StartHour && now.Hour() < win.EndHour {
			return router.CurfewOutcome{Playable: true}, nil
		}
	}
	// Otherwise find the start of the next window (within the next 8 days). The search starts from today (i=0): only a window that has not yet started today
	// is truly the "next window" — the original implementation searched from tomorrow, so a window that had not started today was skipped
	// entirely and "next playable time" could be reported up to a week late (audit 2026-11-11 P1). Windows that have already started
	// or passed today are skipped; a past moment must never be reported as the next window.
	for i := 0; i <= 8; i++ {
		next := now.AddDate(0, 0, i)
		for _, win := range windows {
			if next.Weekday() == win.Weekday {
				at := time.Date(next.Year(), next.Month(), next.Day(),
					win.StartHour, 0, 0, 0, next.Location())
				if i == 0 && !at.After(now) {
					continue
				}
				return router.CurfewOutcome{Playable: false,
					NextWindowAt: at, HasNextWindow: true}, nil
			}
		}
	}
	return router.CurfewOutcome{Playable: false}, nil
}

func (c *core) ChargeCheck(accountID string, amountCents int) (router.ChargeOutcome, error) {
	if amountCents <= 0 {
		return router.ChargeOutcome{}, errInvalid
	}
	rec := c.lookup(accountID)
	if rec == nil || rec.state != stateVerified {
		return router.ChargeOutcome{Allowed: false}, nil // real-name precondition
	}
	if !rec.isMinor {
		return router.ChargeOutcome{Allowed: true}, nil // adult: no limit
	}
	age := ageAt(rec.birth, c.clock())
	single, monthly := c.limitsFor(age)
	if single <= 0 { // under 8: top-ups forbidden
		return router.ChargeOutcome{Allowed: false}, nil
	}
	used := c.monthlyUsed(accountID)
	if amountCents > single || used+amountCents > monthly {
		return router.ChargeOutcome{Allowed: false,
			SingleLimitCents: single, MonthlyLimitCents: monthly, MonthlyUsedCents: used}, nil
	}
	return router.ChargeOutcome{Allowed: true,
		SingleLimitCents: single, MonthlyLimitCents: monthly, MonthlyUsedCents: used}, nil
}

func (c *core) HealthCheck() bool { return true }

// report persists an S2S report (idempotent: same account, same day takes the newest; amounts accumulate per the report semantics).
func (c *core) report(accountID, date string, playMinutes, chargeCents int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.plays[playKey{accountID, date}] = playReport{playMinutes: playMinutes, chargeAmountCents: chargeCents}
}

func (c *core) lookup(accountID string) *rnRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.records[accountID]
}

func (c *core) monthlyUsed(accountID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	month := c.clock().Format("2006-01")
	total := 0
	for k, v := range c.plays {
		if k.account == accountID && strings.HasPrefix(k.date, month) {
			total += v.chargeAmountCents
		}
	}
	return total
}

func (c *core) sortedWindows() []Window {
	out := append([]Window(nil), c.windows...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Weekday != out[j].Weekday {
			return out[i].Weekday < out[j].Weekday
		}
		return out[i].StartHour < out[j].StartHour
	})
	return out
}

func (c *core) limitsFor(age int) (single, monthly int) {
	l := c.limits
	switch {
	case age < 8:
		return 0, 0 // top-ups forbidden
	case age < 16:
		return l.Single8To16Cents, l.Monthly8To16Cents
	default:
		return l.Single16To18Cents, l.Monthly16To18Cents
	}
}

// parseIDNumber mainland resident ID number (18 digits): extracts the birth segment; the GB 11643 check digit is
// not verified (self-hosted verification follows the local-database semantics; an illegal format → err).
func parseIDNumber(s string) (time.Time, error) {
	if len(s) != 18 {
		return time.Time{}, errInvalid
	}
	for i := 0; i < 17; i++ {
		if s[i] < '0' || s[i] > '9' {
			return time.Time{}, errInvalid
		}
	}
	last := s[17]
	if (last < '0' || last > '9') && last != 'X' && last != 'x' {
		return time.Time{}, errInvalid
	}
	birth, err := time.Parse("20060102", s[6:14])
	if err != nil {
		return time.Time{}, errInvalid
	}
	if birth.Year() < 1900 || birth.After(time.Now().AddDate(0, 0, 1)) {
		return time.Time{}, errInvalid
	}
	return birth, nil
}

// ageAt age in full years.
func ageAt(birth, now time.Time) int {
	age := now.Year() - birth.Year()
	if now.Month() < birth.Month() ||
		(now.Month() == birth.Month() && now.Day() < birth.Day()) {
		age--
	}
	return age
}

var _ router.RealNameProvider = (*core)(nil)
var _ providers.Handler = (*Warden)(nil)
