// consent.go consent group implementation (realname.md v1.1, F31) — same contract as warden, different internals:
// the six-state machine, anti-rollback, VPC TTL idempotency, the S2S decision face, audit, and SSE all share warden's
// shape (consistency is guarded by the consent scenarios of e2e/realname_conformance_test.go).
// This implementation's heterogeneity point: verification verdicts come from the injected managed service (no ID-number parsing), but consent's
// decision input is the declare-age birth-date argument directly, so the banding logic coincides with warden's.
package wardenalt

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

// Consent state (contract v1.1's six states; same table as warden).
const (
	consentUndeclared    = "UNDECLARED"
	consentAdult         = "ADULT"
	consentPendingParent = "PENDING_PARENT"
	consentGranted       = "GRANTED"
	consentDenied        = "DENIED"
	consentRevoked       = "REVOKED"
)

// S2S verdict action (provider ops channel, outside the contract).
const (
	consentVerdictGrant  = "grant"
	consentVerdictDeny   = "deny"
	consentVerdictRevoke = "revoke"
)

// ConsentConfig consent thresholds and VPC configuration (zero-value fields use defaults; switching jurisdictions = switching config).
type ConsentConfig struct {
	MinimumAge        int
	DigitalConsentAge int
	AdultAge          int
	RequestTTL        time.Duration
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

// consentAuditAction S2S verdict action → audit event (named verbatim in contract v1.1).
var consentAuditAction = map[string]string{
	consentVerdictGrant:  audit.AuditActionConsentGranted,
	consentVerdictDeny:   audit.AuditActionConsentDenied,
	consentVerdictRevoke: audit.AuditActionConsentRevoked,
}

// consentRank strictness order (anti-rollback): ADULT < GRANTED < PENDING_PARENT < DENIED
// = REVOKED; UNDECLARED is the loosest.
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

func consentTightens(from, to string) bool { return consentRank(to) >= consentRank(from) }

// verdictTarget parent verdict target state (same policy as warden): grant from
// PENDING_PARENT/DENIED/REVOKED; deny from PENDING_PARENT; revoke from
// GRANTED/PENDING_PARENT; same-state verdicts are idempotent; ADULT/UNDECLARED accept none.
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

// --- wire DTO (same shape as warden) ---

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

func formatUTC(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func (p *Provider) consentGate(resp http.ResponseWriter, req *http.Request) bool {
	if p.consent != nil {
		return true
	}
	aggregation.WriteError(resp, middleware.TraceID(req.Context()),
		aggregation.CodeCapabilityDisabled, "consent not enabled")
	return false
}

// --- consent player-side endpoints (v1.1, mounted under /v1/realname/consent/*) ---

func (p *Provider) handleConsentStatus(resp http.ResponseWriter, req *http.Request) {
	if !p.consentGate(resp, req) {
		return
	}
	id, ok := auth.FromContext(req.Context())
	if !ok {
		p.writeUnauthenticated(resp, req)
		return
	}
	p.writeConsentStatus(resp, p.rt.ConsentStatus(id.AccountID))
}

func (p *Provider) handleDeclareAge(resp http.ResponseWriter, req *http.Request) {
	if !p.consentGate(resp, req) {
		return
	}
	id, ok := auth.FromContext(req.Context())
	if !ok {
		p.writeUnauthenticated(resp, req)
		return
	}
	var body struct {
		BirthDate string `json:"birthDate"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil ||
		!datePattern(body.BirthDate) {
		p.writeInvalid(resp, req, "birthDate required (YYYY-MM-DD)")
		return
	}
	// Input shape and semantics validation stops at the edge (400, same as warden): the core's error semantics are "call failure"
	// (counts toward the breaker); illegal input must not take that path.
	if birth, err := time.Parse("2006-01-02", body.BirthDate); err != nil ||
		birth.Year() < 1900 || birth.After(p.clock()) {
		p.writeInvalid(resp, req, "birthDate out of range")
		return
	}
	out := p.rt.DeclareAge(id.AccountID, body.BirthDate)
	p.emitAudit(audit.AuditActionConsentDeclared, id.AccountID, out.State,
		middleware.TraceID(req.Context()))
	p.writeConsentStatus(resp, out)
}

func (p *Provider) handleParentConsentRequest(resp http.ResponseWriter, req *http.Request) {
	if !p.consentGate(resp, req) {
		return
	}
	id, ok := auth.FromContext(req.Context())
	if !ok {
		p.writeUnauthenticated(resp, req)
		return
	}
	out := p.rt.RequestParentConsent(id.AccountID)
	switch {
	case out.HasRequest:
		p.emitAudit(audit.AuditActionConsentParentRequested, id.AccountID, out.State,
			middleware.TraceID(req.Context()))
		aggregation.WriteData(resp, consentRequestDTO{
			RequestID:        out.RequestID,
			RequestExpiresAt: formatUTC(out.ExpiresAt),
		})
	case out.State == "":
		aggregation.WriteError(resp, middleware.TraceID(req.Context()),
			aggregation.CodeUnavailable, "consent chain unavailable")
	default:
		p.writeInvalid(resp, req, "parent consent request only from PENDING_PARENT")
	}
}

func (p *Provider) writeConsentStatus(resp http.ResponseWriter, out router.ConsentStatus) {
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

// --- S2S verdict endpoint (v1.1 provider ops channel; SDKs must not call it) ---

func (p *Provider) handleConsentVerdict(resp http.ResponseWriter, req *http.Request) {
	if !p.consentGate(resp, req) {
		return
	}
	action := strings.TrimPrefix(strings.TrimPrefix(req.URL.Path, prefixRealname), "consent/s2s/")
	auditAction, known := consentAuditAction[action]
	if !known {
		aggregation.WriteError(resp, middleware.TraceID(req.Context()),
			aggregation.CodeNotFound, "no route for "+req.URL.Path)
		return
	}
	if p.s2s == "" || req.Header.Get("Authorization") != "Bearer "+p.s2s {
		aggregation.WriteError(resp, middleware.TraceID(req.Context()),
			aggregation.CodeUnauthenticated, "s2s token required")
		return
	}
	var body struct {
		AccountID string `json:"accountId"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.AccountID == "" {
		p.writeInvalid(resp, req, "accountId required")
		return
	}
	out, ok := p.core.consentApplyVerdict(body.AccountID, action)
	if !ok {
		p.writeInvalid(resp, req, "verdict not applicable to current consent state")
		return
	}
	p.emitAudit(auditAction, body.AccountID, out.State, middleware.TraceID(req.Context()))
	p.writeConsentStatus(resp, out)
}

// --- cloudCore: consent state machine (same shape as the warden core) ---

type consentRecord struct {
	state            string
	declaredAt       time.Time
	hasDeclared      bool
	grantedAt        time.Time
	hasGranted       bool
	revokedAt        time.Time
	hasRevoked       bool
	requestID        string
	requestExpiresAt time.Time
}

func (c *cloudCore) ConsentStatus(accountID string) (router.ConsentStatus, error) {
	if c.consent == nil {
		return router.ConsentStatus{}, errConsentDisabled
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.consentStatusLocked(accountID), nil
}

func (c *cloudCore) DeclareAge(accountID, birthDate string) (router.ConsentStatus, error) {
	if c.consent == nil {
		return router.ConsentStatus{}, errConsentDisabled
	}
	birth, err := time.Parse("2006-01-02", birthDate)
	if err != nil || birth.Year() < 1900 || birth.After(c.clock()) {
		return router.ConsentStatus{}, errInvalid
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
			rec.declaredAt, rec.hasDeclared = c.clock(), true
		}
		if verdict != rec.state {
			rec.state = verdict
			rec.requestID, rec.requestExpiresAt = "", time.Time{}
			transition = verdict
		}
	}
	out := c.consentStatusLocked(accountID)
	c.mu.Unlock()
	if transition != "" {
		c.emitConsent(transition)
	}
	return out, nil
}

func (c *cloudCore) RequestParentConsent(accountID string) (router.ConsentRequestOutcome, error) {
	if c.consent == nil {
		return router.ConsentRequestOutcome{}, errConsentDisabled
	}
	c.mu.Lock()
	rec := c.consents[accountID]
	if rec == nil {
		c.mu.Unlock()
		return router.ConsentRequestOutcome{State: consentUndeclared}, nil
	}
	if rec.state != consentPendingParent {
		c.mu.Unlock()
		return router.ConsentRequestOutcome{State: rec.state}, nil
	}
	now := c.clock()
	if rec.requestID != "" && now.Before(rec.requestExpiresAt) {
		out := router.ConsentRequestOutcome{State: rec.state, RequestID: rec.requestID,
			ExpiresAt: rec.requestExpiresAt, HasRequest: true}
		c.mu.Unlock()
		return out, nil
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
	return out, nil
}

func (c *cloudCore) consentApplyVerdict(accountID, action string) (router.ConsentStatus, bool) {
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
	if rec == nil {
		rec = &consentRecord{state: consentUndeclared}
		c.consents[accountID] = rec
	}
	rec.state = to
	rec.requestID, rec.requestExpiresAt = "", time.Time{}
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

// consentVerdict threshold banding (verdict inputs = birthDate + provider threshold config).
func (c *cloudCore) consentVerdict(birth time.Time) string {
	age := ageAt(birth, c.clock())
	cc := c.consent
	switch {
	case age >= cc.AdultAge:
		return consentAdult
	case cc.MinimumAge > 0 && age < cc.MinimumAge:
		return consentDenied
	case age >= cc.DigitalConsentAge:
		return consentGranted
	default:
		return consentPendingParent
	}
}

func (c *cloudCore) consentStatusLocked(accountID string) router.ConsentStatus {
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

func (c *cloudCore) emitConsent(state string) {
	if c.notify == nil {
		return
	}
	c.notify(EventConsentUpdated, map[string]any{"state": state})
}

// ageAt age in full years (used for consent threshold banding; no ID-number parsing).
func ageAt(birth, now time.Time) int {
	age := now.Year() - birth.Year()
	if now.Month() < birth.Month() ||
		(now.Month() == birth.Month() && now.Day() < birth.Day()) {
		age--
	}
	return age
}

var errConsentDisabled = errors.New("wardenalt: consent not enabled")
