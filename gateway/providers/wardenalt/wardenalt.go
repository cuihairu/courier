// Package wardenalt second real-name implementation (batch 64, contract docs/contract/realname.md):
// managed verification shape — all verdicts come from the injected verification service (CloudVerifier: the integrator's adapter to
// Aliyun / Tencent Cloud HuiYan / Yidun / their own Webhook; the contract's "custom Webhook" row),
// this package does not parse ID numbers (not even the birth segment) and stores no fingerprints (only verdict results stay local), same contract as
// warden (self-hosted verification: local format checks, zero identity-derived data persisted — fingerprints removed, audit
// 2026-10-18 table 1 #6) with different internals:
// self-hosted always passes vs managed can return REJECTED/PENDING_REVIEW — that is the observable wire difference face.
//
// Consistency proof: e2e/realname_conformance_test.go — both implementations, same wire scenarios, same assertions
// (precedent: batch 18 accountalt). Integrator switch = {"realname":{"primary":"warden-alt"}},
// a one-line config; the verification service is injected via Options.Cloud (the Webhook shape can be assembled from environment variables, see main.go).
//
// Governance: cloudCore is mounted as primary in router.Router (fallback chain/breaker/hot reload reuse the batch-7
// governance engine); no verification service configured = fail-closed (HealthCheck fails and it stays out of routing).
//
// Red line (realname.md "Field Masking and Data Red Lines"): name/ID number live only on the call stack and
// are passed through solely to the verification service; local persistence holds zero identity-derived data (same semantics as warden; this
// implementation does not even persist the birth segment — an even narrower surface);
// logs and traces forbid plaintext — error messages never contain the raw input.
package wardenalt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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

// DefaultName registration name; the routing table entry {"realname":{"primary":"warden-alt"}} switches to it.
const DefaultName = "warden-alt"

const prefixRealname = "/v1/realname/"

// Real-name status (contract realname.md; same table as warden).
const (
	stateUnverified    = "UNVERIFIED"
	statePendingReview = "PENDING_REVIEW"
	stateVerified      = "VERIFIED"
	stateRejected      = "REJECTED"
)

// Verdict the verdict returned by the managed verification service (the contract does not describe verification details; verdict semantics belong to the service).
type Verdict struct {
	State   string `json:"state"` // VERIFIED / REJECTED / PENDING_REVIEW
	IsMinor bool   `json:"isMinor"`
	AgeBand string `json:"ageBand,omitempty"` // "<8"/"8-16"/"16-18"/"18+"; valid when VERIFIED
}

// CloudVerifier the managed verification service seam: integrators implement this interface against their cloud verification API
// (the Webhook shape is built in; cloud API adapters follow the same shape). Returning an error = a call failure that
// feeds the governance breaker; business verdicts (including REJECTED) always come back via Verdict.
type CloudVerifier interface {
	Verify(accountID, name, idNumber string) (Verdict, error)
}

// VerifierFunc function adapter (tests / integration scripting).
type VerifierFunc func(accountID, name, idNumber string) (Verdict, error)

// Verify implements CloudVerifier.
func (f VerifierFunc) Verify(accountID, name, idNumber string) (Verdict, error) {
	return f(accountID, name, idNumber)
}

// WebhookVerifier custom Webhook adapter (the last row of realname.md's provider table):
// POST JSON {accountId,name,idNumber} to the integrator's verification service; a 2xx response body is the Verdict;
// non-2xx / an illegal verdict = a call failure (feeds the governance breaker; fallback takes over).
type WebhookVerifier struct {
	// Endpoint the integrator's verification service URL (must be HTTPS — the realname.md transport red line;
	// validated fail-closed at call time; a plaintext address is rejected outright with no request sent).
	Endpoint string
	// Client the HTTP client; nil = the default 5s timeout (verification calls must be bounded so they cannot drag down the fallback chain).
	// When provided, the redirect policy is still overridden to HTTPS-only (the red line is unaffected by an injected Client).
	Client *http.Client
}

// httpsOnly redirect policy: every hop must stay https; downgrade redirects are fail-closed
// (audit 2026-10-18 table 1 #1: name/ID number must never leak through a plaintext hop).
func httpsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("wardenalt: webhook redirect downgrades to %q (HTTPS-only)", req.URL.Scheme)
	}
	if len(via) >= 3 {
		return fmt.Errorf("wardenalt: webhook too many redirects")
	}
	return nil
}

// webhookClient normalized HTTP client: an injected Client contributes only its transport face (timeout/Transport);
// the redirect policy is always httpsOnly.
func webhookClient(c *http.Client) *http.Client {
	if c == nil {
		return &http.Client{Timeout: 5 * time.Second, CheckRedirect: httpsOnly}
	}
	cc := *c // shallow copy: Transport/Jar are shared read-only; the original Client is never touched
	cc.CheckRedirect = httpsOnly
	return &cc
}

// Verify implements CloudVerifier.
func (w WebhookVerifier) Verify(accountID, name, idNumber string) (Verdict, error) {
	if u, err := url.Parse(w.Endpoint); err != nil || u.Scheme != "https" || u.Host == "" {
		return Verdict{}, fmt.Errorf(
			"wardenalt: webhook endpoint must be HTTPS (realname.md 传输红线): got %q", w.Endpoint)
	}
	body, err := json.Marshal(map[string]string{
		"accountId": accountID, "name": name, "idNumber": idNumber,
	})
	if err != nil {
		return Verdict{}, err
	}
	client := webhookClient(w.Client)
	resp, err := client.Post(w.Endpoint, "application/json", bytes.NewReader(body))
	if err != nil {
		return Verdict{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Verdict{}, fmt.Errorf("wardenalt: webhook status %d", resp.StatusCode)
	}
	var v Verdict
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return Verdict{}, err
	}
	if !validVerdict(v) {
		return Verdict{}, fmt.Errorf("wardenalt: webhook verdict state %q invalid", v.State)
	}
	return v, nil
}

func validVerdict(v Verdict) bool {
	switch v.State {
	case stateVerified, stateRejected, statePendingReview:
		return true
	}
	return false
}

// Window playable-time window (F28; policy config belongs to the provider — stated by the contract; the default matches the regulatory semantics).
type Window struct {
	Weekday   time.Weekday
	StartHour int
	EndHour   int
}

// ChargeLimits top-up limits per age band (in cents; the F29 regulatory semantics are the default, same table as warden).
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
	// Cloud the managed verification service; nil = fail-closed (HealthCheck fails and it stays out of routing).
	Cloud CloudVerifier
	// Fallbacks fallback chain (in order; the managed verification is always primary).
	Fallbacks []router.RealNameProvider
	// Breaker breaker parameters (zero value = the contract default 5 failures / 30 calls).
	Breaker router.BreakerConfig
	// CurfewWindows minor playable windows (default = Friday/Saturday/Sunday 20:00–21:00).
	CurfewWindows []Window
	// Limits per-age-band limits (default = the F29 regulatory semantics).
	Limits ChargeLimits
	// S2SToken integrator server credential (playtime-report only); empty = S2S endpoints fail-closed 401.
	S2SToken string
	// AuditSink audit trail sink (F33; nil = no audit events). The same shape as warden's
	// (the shared gateway/audit seam) — "same contract, swappable" requires that switching implementations never silently drops compliance trails.
	AuditSink audit.AuditSink
	// Consent consent management config (realname.md v1.1; nil = capability off, consent endpoints 501).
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

// Provider second real-name implementation: HTTP projection (/v1/realname/*) + governance routing (managed verification as primary).
type Provider struct {
	name   string
	clock  func() time.Time
	authMW func(http.Handler) http.Handler
	rt     *router.Router
	core   *cloudCore
	s2s    string
	// auditSink audit trail sink (F33; nil = no output).
	auditSink audit.AuditSink
	consent   *ConsentConfig // nil = consent capability off (endpoints 501)
}

// New assembles; injecting Fallbacks builds the fallback chain (managed verification is always primary).
func New(opts Options) *Provider {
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
	c := &cloudCore{cloud: opts.Cloud, clock: opts.Clock, windows: opts.CurfewWindows,
		limits: opts.Limits, consent: opts.Consent, notify: opts.Notify,
		records: make(map[string]*bandRecord), plays: make(map[playKey]playReport),
		consents: make(map[string]*consentRecord)}
	rt := router.New(router.Config{Primary: c, Fallbacks: opts.Fallbacks, Breaker: opts.Breaker})
	return &Provider{name: opts.Name, clock: opts.Clock,
		authMW: opts.RequireAuth, rt: rt, core: c, s2s: opts.S2SToken,
		auditSink: opts.AuditSink, consent: opts.Consent}
}

// emitAudit trails key actions (F33): a nil sink costs nothing; the event carries only account-level metadata;
// identity inputs (name/ID number) never reach here — the red line isolates them already at handleVerify.
func (p *Provider) emitAudit(action, accountID, outcome, traceID string) {
	if p.auditSink == nil {
		return
	}
	p.auditSink.Record(audit.AuditEvent{TraceID: traceID, AccountID: accountID,
		Action: action, Outcome: outcome, At: p.clock()})
}

// ReloadFallbacks hot-reloads the fallback chain (contract "hot switching": no restart, atomic routing table replacement).
func (p *Provider) ReloadFallbacks(fallbacks []router.RealNameProvider) {
	p.rt.Reload(router.Config{Primary: p.core, Fallbacks: fallbacks})
}

// Chain provider names of the current chain (diagnostics).
func (p *Provider) Chain() []string { return p.rt.Snapshot() }

// --- providers.Handler ---

func (p *Provider) Name() string                     { return p.name }
func (p *Provider) Capability() providers.Capability { return providers.CapRealname }

// HealthCheck no verification service configured = not ready (routing dispatch skips it outright; never silently half-available).
func (p *Provider) HealthCheck(_ context.Context) error {
	if p.core.cloud == nil {
		return errors.New("wardenalt: no cloud verifier configured")
	}
	return nil
}

func (p *Provider) ServeHTTP(resp http.ResponseWriter, req *http.Request) {
	// S2S endpoints skip player auth (same as warden): credentials self-validate, and a player Bearer is not a valid credential.
	// consent/s2s/* is the parent-verdict ops channel, same semantics.
	path := strings.TrimPrefix(req.URL.Path, prefixRealname)
	if path == "playtime-report" || strings.HasPrefix(path, "consent/s2s/") {
		p.route(resp, req)
		return
	}
	authMW := p.authMW
	if authMW == nil {
		authMW = func(next http.Handler) http.Handler { // fail-closed
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				aggregation.WriteError(w, middleware.TraceID(r.Context()),
					aggregation.CodeUnauthenticated, "not authenticated")
			})
		}
	}
	authMW(http.HandlerFunc(p.route)).ServeHTTP(resp, req)
}

func (p *Provider) route(resp http.ResponseWriter, req *http.Request) {
	path := strings.TrimPrefix(req.URL.Path, prefixRealname)
	switch {
	case path == "verify" && req.Method == http.MethodPost:
		p.handleVerify(resp, req)
	case path == "status" && req.Method == http.MethodGet:
		p.handleStatus(resp, req)
	case path == "curfew" && req.Method == http.MethodGet:
		p.handleCurfew(resp, req)
	case path == "charge-check" && http.MethodPost == req.Method:
		p.handleChargeCheck(resp, req)
	case path == "playtime-report" && req.Method == http.MethodPost:
		p.handlePlaytimeReport(resp, req)
	case path == "consent/status" && req.Method == http.MethodGet:
		p.handleConsentStatus(resp, req)
	case path == "consent/declare-age" && req.Method == http.MethodPost:
		p.handleDeclareAge(resp, req)
	case path == "consent/parent-consent/request" && req.Method == http.MethodPost:
		p.handleParentConsentRequest(resp, req)
	case strings.HasPrefix(path, "consent/s2s/") && req.Method == http.MethodPost:
		p.handleConsentVerdict(resp, req)
	default:
		aggregation.WriteError(resp, middleware.TraceID(req.Context()),
			aggregation.CodeNotFound, "no route for "+req.URL.Path)
	}
}

// --- player-side endpoints ---

func (p *Provider) handleVerify(resp http.ResponseWriter, req *http.Request) {
	id, ok := auth.FromContext(req.Context())
	if !ok {
		p.writeUnauthenticated(resp, req)
		return
	}
	var body struct {
		Name     string `json:"name"`
		IDNumber string `json:"idNumber"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		p.writeInvalid(resp, req, "invalid json body")
		return
	}
	// Input shape validation stops at the edge (400). The semantic difference from warden (heterogeneity point): ID-number format
	// is not validated locally — the 18-digit mainland ID is the self-hosted database's matching semantics; the managed verification's format policy belongs to
	// the verification service (passports / HK-Macao-Taiwan documents and the like are decided server-side); locally only non-empty and bounded are required.
	if body.Name == "" || len([]rune(body.Name)) > 30 {
		p.writeInvalid(resp, req, "name required (1-30 chars)")
		return
	}
	if body.IDNumber == "" || len([]rune(body.IDNumber)) > 64 {
		p.writeInvalid(resp, req, "idNumber required (1-64 chars)")
		return
	}
	out := p.rt.Verify(id.AccountID, router.IdentityInput{Name: body.Name, IDNumber: body.IDNumber})
	p.emitAudit(audit.AuditActionVerify, id.AccountID, out.State, middleware.TraceID(req.Context()))
	d := statusDTO{State: out.State}
	if out.State == stateVerified {
		d.IsMinor = &out.IsMinor
	}
	aggregation.WriteData(resp, d)
}

func (p *Provider) handleStatus(resp http.ResponseWriter, req *http.Request) {
	id, ok := auth.FromContext(req.Context())
	if !ok {
		p.writeUnauthenticated(resp, req)
		return
	}
	out := p.rt.Query(id.AccountID)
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

func (p *Provider) handleCurfew(resp http.ResponseWriter, req *http.Request) {
	id, ok := auth.FromContext(req.Context())
	if !ok {
		p.writeUnauthenticated(resp, req)
		return
	}
	out := p.rt.Curfew(id.AccountID, p.clock())
	outcome := audit.AuditOutcomeDenied
	if out.Playable {
		outcome = audit.AuditOutcomePlayable
	}
	p.emitAudit(audit.AuditActionCurfew, id.AccountID, outcome, middleware.TraceID(req.Context()))
	d := curfewDTO{Playable: out.Playable}
	if out.HasNextWindow {
		at := out.NextWindowAt.UTC().Format("2006-01-02T15:04:05.000Z")
		d.NextWindowAt = &at
	}
	aggregation.WriteData(resp, d)
}

func (p *Provider) handleChargeCheck(resp http.ResponseWriter, req *http.Request) {
	id, ok := auth.FromContext(req.Context())
	if !ok {
		p.writeUnauthenticated(resp, req)
		return
	}
	var body struct {
		AmountCents int64 `json:"amountCents"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.AmountCents <= 0 {
		p.writeInvalid(resp, req, "amountCents must be a positive integer")
		return
	}
	out := p.rt.ChargeCheck(id.AccountID, int(body.AmountCents))
	outcome := audit.AuditOutcomeDenied
	if out.Allowed {
		outcome = audit.AuditOutcomeAllowed
	}
	p.emitAudit(audit.AuditActionChargeCheck, id.AccountID, outcome, middleware.TraceID(req.Context()))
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

func (p *Provider) handlePlaytimeReport(resp http.ResponseWriter, req *http.Request) {
	if p.s2s == "" || req.Header.Get("Authorization") != "Bearer "+p.s2s {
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
		p.writeInvalid(resp, req, "accountId/date/playMinutes/chargeAmountCents required")
		return
	}
	p.core.report(body.AccountID, body.Date, int(body.PlayMinutes), int(body.ChargeAmountCents))
	p.emitAudit(audit.AuditActionPlaytimeReport, body.AccountID, audit.AuditOutcomeOK, middleware.TraceID(req.Context()))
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

// --- wire DTO (same shape as warden; the shared-assertion basis of the consistency e2e) ---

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

func (p *Provider) writeUnauthenticated(resp http.ResponseWriter, req *http.Request) {
	aggregation.WriteError(resp, middleware.TraceID(req.Context()),
		aggregation.CodeUnauthenticated, "not authenticated")
}

func (p *Provider) writeInvalid(resp http.ResponseWriter, req *http.Request, msg string) {
	aggregation.WriteError(resp, middleware.TraceID(req.Context()),
		aggregation.CodeInvalidArgument, msg)
}

// --- cloudCore: managed verification (router.RealNameProvider primary) ---

// bandRecord verdict record: stores only the service's verdict (state/isMinor/age band) and zero identity-derived
// data (this implementation never even persists the birth segment; warden's zero-derivation semantics and this are each other's heterogeneity faces).
type bandRecord struct {
	state      string
	isMinor    bool
	band       string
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

type cloudCore struct {
	cloud   CloudVerifier
	clock   func() time.Time
	windows []Window
	limits  ChargeLimits
	consent *ConsentConfig // nil = consent off (core methods refuse defensively)
	notify  func(string, any)

	mu       sync.Mutex
	records  map[string]*bandRecord
	plays    map[playKey]playReport
	consents map[string]*consentRecord // consent records stored separately (contract v1.1)
}

var (
	errInvalid      = errors.New("wardenalt: invalid input")
	errCloudMissing = errors.New("wardenalt: no cloud verifier")
	errCloudVerdict = errors.New("wardenalt: invalid verdict")
	errCloudUnavail = errors.New("wardenalt: cloud verifier unavailable")
)

func (c *cloudCore) Name() string { return DefaultName }

// Verify all verdicts come from the verification service: idempotent (an already VERIFIED account does not call the service again — required both by the contract and the governance
// interface); a service call failure / illegal verdict = a call failure (feeds the governance breaker; fallback takes over);
// REJECTED is a valid business result, persisted as usual; re-verification is allowed (service verdicts can change).
func (c *cloudCore) Verify(accountID string, in router.IdentityInput) (router.VerifyOutcome, error) {
	if c.cloud == nil {
		return router.VerifyOutcome{}, errCloudMissing
	}
	if in.Name == "" || len([]rune(in.Name)) > 30 || in.IDNumber == "" || len([]rune(in.IDNumber)) > 64 {
		return router.VerifyOutcome{}, errInvalid
	}
	c.mu.Lock()
	if rec := c.records[accountID]; rec != nil && rec.state == stateVerified {
		out := router.VerifyOutcome{State: rec.state, IsMinor: rec.isMinor}
		c.mu.Unlock()
		return out, nil // idempotent: resubmitting an already-passed account returns the existing verdict (no re-verification for another person)
	}
	c.mu.Unlock()
	v, err := c.cloud.Verify(accountID, in.Name, in.IDNumber)
	if err != nil {
		return router.VerifyOutcome{}, errCloudUnavail // call-failure semantics (breaker counting)
	}
	if !validVerdict(v) {
		return router.VerifyOutcome{}, errCloudVerdict
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records[accountID] = &bandRecord{state: v.State, isMinor: v.IsMinor,
		band: v.AgeBand, verifiedAt: c.clock()}
	return router.VerifyOutcome{State: v.State, IsMinor: v.IsMinor}, nil
}

func (c *cloudCore) Query(accountID string) (router.StatusOutcome, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec := c.records[accountID]
	if rec == nil {
		return router.StatusOutcome{State: stateUnverified}, nil
	}
	return router.StatusOutcome{State: rec.state, IsMinor: rec.isMinor,
		VerifiedAt: rec.verifiedAt, HasVerified: rec.state == stateVerified}, nil
}

func (c *cloudCore) Curfew(accountID string, now time.Time) (router.CurfewOutcome, error) {
	rec := c.lookup(accountID)
	if rec == nil || rec.state != stateVerified || !rec.isMinor {
		return router.CurfewOutcome{Playable: true}, nil // adult/undecided: always playable
	}
	windows := c.sortedWindows()
	for _, win := range windows {
		if now.Weekday() == win.Weekday &&
			now.Hour() >= win.StartHour && now.Hour() < win.EndHour {
			return router.CurfewOutcome{Playable: true}, nil
		}
	}
	// Search for the next window starting from today (i=0): only a window that has not yet started today is truly the "next window";
	// the original implementation searched from tomorrow, so a window that had not started today was skipped entirely; "next playable time" could be
	// reported up to a week late (audit 2026-11-11 P1). Windows that have already started or passed today are skipped.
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

// ChargeCheck limits are decided by the service-issued age band (not local parsing): a minor with a missing age band
// = conservatively forbidden (neither a pass nor letting volume through; the F29 safety side).
func (c *cloudCore) ChargeCheck(accountID string, amountCents int) (router.ChargeOutcome, error) {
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
	single, monthly := c.limitsFor(rec.band)
	if single <= 0 { // under 8: forbidden; an undelivered age band = conservatively forbidden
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

func (c *cloudCore) HealthCheck() bool { return c.cloud != nil }

// report persists an S2S report (idempotent: same account, same day takes the newest; amounts accumulate per the report semantics).
func (c *cloudCore) report(accountID, date string, playMinutes, chargeCents int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.plays[playKey{accountID, date}] = playReport{playMinutes: playMinutes, chargeAmountCents: chargeCents}
}

func (c *cloudCore) lookup(accountID string) *bandRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.records[accountID]
}

func (c *cloudCore) monthlyUsed(accountID string) int {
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

func (c *cloudCore) sortedWindows() []Window {
	out := append([]Window(nil), c.windows...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Weekday != out[j].Weekday {
			return out[i].Weekday < out[j].Weekday
		}
		return out[i].StartHour < out[j].StartHour
	})
	return out
}

// AgeBand the service-issued semantics: valid when VERIFIED; missing for a minor = conservatively forbidden.
const (
	BandUnder8 = "<8"
	Band8To16  = "8-16"
	Band16To18 = "16-18"
	BandAdult  = "18+"
)

func (c *cloudCore) limitsFor(band string) (single, monthly int) {
	l := c.limits
	switch band {
	case Band8To16:
		return l.Single8To16Cents, l.Monthly8To16Cents
	case Band16To18:
		return l.Single16To18Cents, l.Monthly16To18Cents
	default:
		return 0, 0
	}
}

var _ router.RealNameProvider = (*cloudCore)(nil)
var _ providers.Handler = (*Provider)(nil)
