// consent.go consent group implementation (realname.md v1.1, F31; the design process is in
// research/consent-v1.1-draft.md; the frozen contract semantics govern):
//   - a six-state machine + anti-rollback (repeated declarations only tighten; corrections go through the ops face);
//   - decision thresholds live entirely in provider config (contract "jurisdiction-neutral": switching jurisdictions = switching config);
//   - VPC requests are idempotent within the TTL (same requestId while unexpired, a new one once expired);
//   - the S2S decision face = the provider ops channel (the contract states explicitly that "parent verification itself is outside this contract";
//     player credentials are invisible; it is not in the contract endpoint table and is documented for integrators);
//   - five audit events (named verbatim by the contract, account-level) + SSE realname.consent.updated
//     (pushed only on state transitions, data {"state": newState}; clients pull the full status).
//
// Data red line: the birth date travels exactly once through the declare-age argument — never persisted (after the decision only the state
// and timestamps remain), never audited, never traced, never collected by diagnostics; UI display shows the year only (the integrator's obligation).
package warden

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/audit"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers/router"
)

// EventConsentUpdated push event name for consent status changes (contract v1.1; the same frame shape as config.updated).
const EventConsentUpdated = "realname.consent.updated"

// Consent state (the contract v1.1's six states).
const (
	consentUndeclared    = "UNDECLARED"
	consentAdult         = "ADULT"
	consentPendingParent = "PENDING_PARENT"
	consentGranted       = "GRANTED"
	consentDenied        = "DENIED"
	consentRevoked       = "REVOKED"
)

// S2S verdict action (provider ops channel, outside the contract; maps to the audit actions granted/denied/revoked).
const (
	consentVerdictGrant  = "grant"
	consentVerdictDeny   = "deny"
	consentVerdictRevoke = "revoke"
)

// ConsentConfig consent thresholds and VPC configuration. Zero-value fields use defaults; switching jurisdictions = switching config;
// the contract and the six SDKs stay untouched (contract v1.1 "jurisdiction-neutral").
type ConsentConfig struct {
	// MinimumAge minimum play age: below it the verdict is always DENIED (the wording is up to the provider).
	// 0 = no lower bound.
	MinimumAge int
	// DigitalConsentAge digital consent age (default 13; GDPR-K ranges 13–16 by member state, COPPA 13):
	// a minor at or above it → their own consent is valid (GRANTED).
	DigitalConsentAge int
	// AdultAge age of majority (default 18): reaching it is the ADULT terminal state and consent is no longer required.
	AdultAge int
	// RequestTTL VPC request validity (default 72h): idempotent within the TTL; once expired a new requestId is issued.
	RequestTTL time.Duration
}

// withDefaults fills in defaults (returns a copy and never mutates the caller's config).
func (c ConsentConfig) withDefaults() *ConsentConfig {
	out := c
	if out.DigitalConsentAge <= 0 {
		out.DigitalConsentAge = 13
	}
	if out.AdultAge <= 0 {
		out.AdultAge = 18
	}
	if out.RequestTTL <= 0 {
		out.RequestTTL = 72 * time.Hour
	}
	return &out
}

// consentAuditAction S2S verdict action → audit event (named verbatim in the contract v1.1 audit section).
var consentAuditAction = map[string]string{
	consentVerdictGrant:  audit.AuditActionConsentGranted,
	consentVerdictDeny:   audit.AuditActionConsentDenied,
	consentVerdictRevoke: audit.AuditActionConsentRevoked,
}

// consentRank strictness order (anti-rollback, contract v1.1): ADULT < GRANTED < PENDING_PARENT
// < DENIED = REVOKED; later means stricter, UNDECLARED is the loosest (any verdict can apply).
func consentRank(state string) int {
	switch state {
	case consentUndeclared:
		return -1
	case consentAdult:
		return 0
	case consentGranted:
		return 1
	case consentPendingParent:
		return 2
	default:
		return 3 // DENIED / REVOKED
	}
}

// consentTightens anti-rollback: the target verdict applies only if it is not looser than the current one (a loosening declaration has no effect;
// contract v1.1 "adult→minor is allowed, the reverse is not; corrections go through the provider ops face").
func consentTightens(from, to string) bool {
	return consentRank(to) >= consentRank(from)
}

// verdictTarget the target state of a parent verdict (S2S ops-face policy, outside the contract):
//   - grant: PENDING_PARENT / DENIED / REVOKED → GRANTED (covers ops reversals and re-consent);
//     GRANTED is idempotent;
//   - deny: PENDING_PARENT → DENIED; DENIED is idempotent (GRANTED should go through revoke);
//   - revoke: GRANTED / PENDING_PARENT → REVOKED (in-flight requests are voided together); REVOKED is idempotent;
//   - ADULT / UNDECLARED accepts no verdict (an adult has no consent to withdraw; undeclared has no basis).
func verdictTarget(from, action string) (to string, ok bool) {
	switch action {
	case consentVerdictGrant:
		switch from {
		case consentGranted, consentPendingParent, consentDenied, consentRevoked:
			return consentGranted, true
		}
	case consentVerdictDeny:
		switch from {
		case consentDenied, consentPendingParent:
			return consentDenied, true
		}
	case consentVerdictRevoke:
		switch from {
		case consentRevoked, consentGranted, consentPendingParent:
			return consentRevoked, true
		}
	}
	return from, false
}

// --- wire DTO (same shape as wardenalt; the shared-assertion basis of the consistency e2e) ---

type consentStatusDTO struct {
	State            string  `json:"state"`
	DeclaredAt       *string `json:"declaredAt,omitempty"`
	GrantedAt        *string `json:"grantedAt,omitempty"`
	RevokedAt        *string `json:"revokedAt,omitempty"`
	RequestExpiresAt *string `json:"requestExpiresAt,omitempty"`
}

type consentRequestDTO struct {
	RequestID        string `json:"requestId"`
	RequestExpiresAt string `json:"requestExpiresAt"`
}

// formatUTC consent-domain timestamp (the same format as the v1 DTOs).
func formatUTC(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// consentGate capability-off semantics (contract v1.1 "off by default"): Consent unconfigured = endpoints return
// 501 COMMON_CAPABILITY_DISABLED; this route-level degradation precedes auth and business logic and never enters the error path (same as v1).
func (w *Warden) consentGate(resp http.ResponseWriter, req *http.Request) bool {
	if w.consent != nil {
		return true
	}
	aggregation.WriteError(resp, middleware.TraceID(req.Context()),
		aggregation.CodeCapabilityDisabled, "consent not enabled")
	return false
}

// --- consent player-side endpoints (v1.1, mounted under /v1/realname/consent/*) ---

func (w *Warden) handleConsentStatus(resp http.ResponseWriter, req *http.Request) {
	if !w.consentGate(resp, req) {
		return
	}
	id, ok := auth.FromContext(req.Context())
	if !ok {
		w.writeUnauthenticated(resp, req)
		return
	}
	w.writeConsentStatus(resp, w.rt.ConsentStatus(id.AccountID))
}

func (w *Warden) handleDeclareAge(resp http.ResponseWriter, req *http.Request) {
	if !w.consentGate(resp, req) {
		return
	}
	id, ok := auth.FromContext(req.Context())
	if !ok {
		w.writeUnauthenticated(resp, req)
		return
	}
	var body struct {
		BirthDate string `json:"birthDate"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil ||
		!datePattern(body.BirthDate) {
		w.writeInvalid(resp, req, "birthDate required (YYYY-MM-DD)")
		return
	}
	// Input shape and semantics validation stops at the edge (400): only legal shapes enter the governance chain — the core's error semantics
	// are "call failure" (counts toward the breaker; whole-chain failure lands in the PENDING_PARENT safe state), and illegal input
	// must not take that path (same semantics as the v1 verify). Future dates and prehistoric dates are both illegal declarations.
	if birth, err := time.Parse("2006-01-02", body.BirthDate); err != nil ||
		birth.Year() < 1900 || birth.After(w.clock()) {
		w.writeInvalid(resp, req, "birthDate out of range")
		return
	}
	out := w.rt.DeclareAge(id.AccountID, body.BirthDate)
	w.emitAudit(audit.AuditActionConsentDeclared, id.AccountID, out.State,
		middleware.TraceID(req.Context()))
	w.writeConsentStatus(resp, out)
}

func (w *Warden) handleParentConsentRequest(resp http.ResponseWriter, req *http.Request) {
	if !w.consentGate(resp, req) {
		return
	}
	id, ok := auth.FromContext(req.Context())
	if !ok {
		w.writeUnauthenticated(resp, req)
		return
	}
	out := w.rt.RequestParentConsent(id.AccountID)
	switch {
	case out.HasRequest:
		w.emitAudit(audit.AuditActionConsentParentRequested, id.AccountID, out.State,
			middleware.TraceID(req.Context()))
		aggregation.WriteData(resp, consentRequestDTO{
			RequestID:        out.RequestID,
			RequestExpiresAt: formatUTC(out.ExpiresAt),
		})
	case out.State == "":
		// Whole-chain failure: no safe request semantics → 503 (no fabricated request, route to manual handling; zero new error codes).
		aggregation.WriteError(resp, middleware.TraceID(req.Context()),
			aggregation.CodeUnavailable, "consent chain unavailable")
	default:
		// Only PENDING_PARENT may initiate (contract v1.1); other states return 400 with existing codes.
		w.writeInvalid(resp, req, "parent consent request only from PENDING_PARENT")
	}
}

// writeConsentStatus status DTO projection: declaredAt is kept from the declaration; grantedAt/revokedAt are
// delivered only in their own terminal states; requestExpiresAt only when PENDING_PARENT (contract v1.1 data model).
func (w *Warden) writeConsentStatus(resp http.ResponseWriter, out router.ConsentStatus) {
	d := consentStatusDTO{State: out.State}
	if out.HasDeclared {
		at := formatUTC(out.DeclaredAt)
		d.DeclaredAt = &at
	}
	if out.HasGranted && out.State == consentGranted {
		at := formatUTC(out.GrantedAt)
		d.GrantedAt = &at
	}
	if out.HasRevoked && out.State == consentRevoked {
		at := formatUTC(out.RevokedAt)
		d.RevokedAt = &at
	}
	if out.HasRequest && out.State == consentPendingParent {
		at := formatUTC(out.RequestExpiresAt)
		d.RequestExpiresAt = &at
	}
	aggregation.WriteData(resp, d)
}

// --- S2S verdict endpoint (v1.1 provider ops channel; SDKs must not call it; documented for integrators) ---

func (w *Warden) handleConsentVerdict(resp http.ResponseWriter, req *http.Request) {
	if !w.consentGate(resp, req) {
		return
	}
	action := strings.TrimPrefix(strings.TrimPrefix(req.URL.Path, prefixRealname), "consent/s2s/")
	auditAction, known := consentAuditAction[action]
	if !known {
		aggregation.WriteError(resp, middleware.TraceID(req.Context()),
			aggregation.CodeNotFound, "no route for "+req.URL.Path)
		return
	}
	// A player Bearer is not a valid credential (same as playtime-report): only the configured integrator server token counts.
	if w.s2s == "" || req.Header.Get("Authorization") != "Bearer "+w.s2s {
		aggregation.WriteError(resp, middleware.TraceID(req.Context()),
			aggregation.CodeUnauthenticated, "s2s token required")
		return
	}
	var body struct {
		AccountID string `json:"accountId"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.AccountID == "" {
		w.writeInvalid(resp, req, "accountId required")
		return
	}
	out, ok := w.core.consentApplyVerdict(body.AccountID, action)
	if !ok {
		w.writeInvalid(resp, req, "verdict not applicable to current consent state")
		return
	}
	w.emitAudit(auditAction, body.AccountID, out.State, middleware.TraceID(req.Context()))
	w.writeConsentStatus(resp, out)
}

// --- core: consent state machine (router.RealNameProvider consent methods) ---

// consentRecord consent record: contract v1.1 "consent records and identity data are stored separately, with independent retention";
// hence a separate map (never mixed with rnRecord identity records) storing only the state and verdict timestamps;
// the birth date is never persisted.
type consentRecord struct {
	state            string
	declaredAt       time.Time
	hasDeclared      bool
	grantedAt        time.Time
	hasGranted       bool
	revokedAt        time.Time
	hasRevoked       bool
	requestID        string // in-flight VPC request (exists only while PENDING_PARENT; voided on transition)
	requestExpiresAt time.Time
}

func (c *core) ConsentStatus(accountID string) (router.ConsentStatus, error) {
	if c.consent == nil {
		return router.ConsentStatus{}, errConsentDisabled
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.consentStatusLocked(accountID), nil
}

func (c *core) DeclareAge(accountID, birthDate string) (router.ConsentStatus, error) {
	if c.consent == nil {
		return router.ConsentStatus{}, errConsentDisabled
	}
	birth, err := time.Parse("2006-01-02", birthDate)
	if err != nil || birth.Year() < 1900 || birth.After(c.clock()) {
		return router.ConsentStatus{}, errInvalid // the HTTP layer already rejects bad formats; this is the second line of defense
	}
	verdict := c.consentVerdict(birth)
	c.mu.Lock()
	rec := c.consents[accountID]
	if rec == nil {
		rec = &consentRecord{state: consentUndeclared}
		c.consents[accountID] = rec
	}
	transition := ""
	if consentTightens(rec.state, verdict) {
		if !rec.hasDeclared {
			rec.declaredAt, rec.hasDeclared = c.clock(), true // time of the first declaration; a loosening declaration leaves no trace
		}
		if verdict != rec.state {
			rec.state = verdict
			rec.requestID, rec.requestExpiresAt = "", time.Time{} // a transition voids the in-flight request
			transition = verdict
		}
	}
	out := c.consentStatusLocked(accountID)
	c.mu.Unlock()
	if transition != "" {
		c.emitConsent(transition) // the notification does not hold the state lock (broadcasts can block)
	}
	return out, nil
}

func (c *core) RequestParentConsent(accountID string) (router.ConsentRequestOutcome, error) {
	if c.consent == nil {
		return router.ConsentRequestOutcome{}, errConsentDisabled
	}
	c.mu.Lock()
	rec := c.consents[accountID]
	if rec == nil {
		c.mu.Unlock()
		// Undeclared: State=UNDECLARED (the handler returns 400); only the whole-chain-failure safe outcome is the zero-value State.
		return router.ConsentRequestOutcome{State: consentUndeclared}, nil
	}
	if rec.state != consentPendingParent {
		c.mu.Unlock()
		return router.ConsentRequestOutcome{State: rec.state}, nil // the current state cannot initiate (the handler returns 400)
	}
	now := c.clock()
	if rec.requestID != "" && now.Before(rec.requestExpiresAt) {
		out := router.ConsentRequestOutcome{State: rec.state, RequestID: rec.requestID,
			ExpiresAt: rec.requestExpiresAt, HasRequest: true}
		c.mu.Unlock()
		return out, nil // idempotent within the TTL: the same requestId (contract v1.1)
	}
	reqID, err := newUUIDv7(now)
	if err != nil {
		c.mu.Unlock()
		return router.ConsentRequestOutcome{}, err
	}
	rec.requestID = reqID
	rec.requestExpiresAt = now.Add(c.consent.RequestTTL)
	out := router.ConsentRequestOutcome{State: rec.state, RequestID: rec.requestID,
		ExpiresAt: rec.requestExpiresAt, HasRequest: true}
	c.mu.Unlock()
	return out, nil // initiating a request is not a state transition: no push
}

// consentApplyVerdict parent verdict (S2S ops channel): returns the post-transition state and whether it applied
// (a non-applicable verdict is turned into 400 by the handler); same-state verdicts are idempotent — no transition, no notification.
func (c *core) consentApplyVerdict(accountID, action string) (router.ConsentStatus, bool) {
	c.mu.Lock()
	rec := c.consents[accountID]
	from := consentUndeclared
	if rec != nil {
		from = rec.state
	}
	c.mu.Unlock()
	to, ok := verdictTarget(from, action)
	if !ok {
		return router.ConsentStatus{}, false
	}
	c.mu.Lock()
	if rec == nil { // UNDECLARED never accepts a verdict, so this is always non-nil; defensive fallback
		rec = &consentRecord{state: consentUndeclared}
		c.consents[accountID] = rec
	}
	rec.state = to
	rec.requestID, rec.requestExpiresAt = "", time.Time{} // the in-flight request is voided with the verdict
	now := c.clock()
	switch to {
	case consentGranted:
		rec.grantedAt, rec.hasGranted = now, true
	case consentRevoked:
		rec.revokedAt, rec.hasRevoked = now, true
	}
	out := c.consentStatusLocked(accountID)
	c.mu.Unlock()
	if to != from {
		c.emitConsent(to)
	}
	return out, true
}

// consentVerdict threshold banding (contract v1.1 "verdict inputs = birthDate + provider threshold config").
func (c *core) consentVerdict(birth time.Time) string {
	age := ageAt(birth, c.clock())
	cc := c.consent
	switch {
	case age >= cc.AdultAge:
		return consentAdult
	case cc.MinimumAge > 0 && age < cc.MinimumAge:
		return consentDenied
	case age >= cc.DigitalConsentAge:
		return consentGranted // minor but at the digital consent age: their own consent is valid
	default:
		return consentPendingParent
	}
}

// consentStatusLocked the lock-free variant (the caller holds c.mu); granted/revoked/requestExpiresAt are
// delivered only in their own states (contract v1.1 data model).
func (c *core) consentStatusLocked(accountID string) router.ConsentStatus {
	rec := c.consents[accountID]
	if rec == nil {
		return router.ConsentStatus{State: consentUndeclared}
	}
	out := router.ConsentStatus{State: rec.state}
	if rec.hasDeclared {
		out.DeclaredAt, out.HasDeclared = rec.declaredAt, true
	}
	if rec.hasGranted && rec.state == consentGranted {
		out.GrantedAt, out.HasGranted = rec.grantedAt, true
	}
	if rec.hasRevoked && rec.state == consentRevoked {
		out.RevokedAt, out.HasRevoked = rec.revokedAt, true
	}
	if rec.requestID != "" && rec.state == consentPendingParent {
		out.RequestExpiresAt, out.HasRequest = rec.requestExpiresAt, true
	}
	return out
}

// emitConsent push on state change (contract v1.1: SSE realname.consent.updated with data
// {"state": newState}; nil hook costs nothing; called only on state transitions).
func (c *core) emitConsent(state string) {
	if c.notify == nil {
		return
	}
	c.notify(EventConsentUpdated, map[string]any{"state": state})
}

var errConsentDisabled = errors.New("warden: consent not enabled")
