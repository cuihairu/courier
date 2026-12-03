// Audit trail seam (in-process shared surface of contract F33 "audit and compliance trail"): key
// realname actions emit structured events handed via AuditSink to the integrator's audit storage.
// Only a seam — swapping the sink = swapping config; the gateway holds no storage; persistence (retention / queries / compliance export) is the implementer's responsibility.
//
// This package is a shared seam, not any one Provider's private part: both realname implementations (warden
// self-built verification / wardenalt hosted verification) trail through it — "same contract, swappable" requires
// behavioral parity across swappable implementations, audit events being one such surface (a Provider switch must
// not silently drop it). Providers never import each other (layers.md L4), so the seam must be its own package, not hung under either Provider.
//
// Red line (realname.md "field masking and data red lines"): AuditEvent carries account-level metadata only —
// no names / ID numbers in plaintext or fingerprint form. What to record, where to store it, and for how long are
// the implementer's decisions; this package only "notifies at action time". Pure reads (status) leave no trail — no compliance decision, no state change.
package audit

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

// Trail actions (account dimension; one-to-one with the endpoints, status excepted).
const (
	AuditActionVerify         = "verify"
	AuditActionCurfew         = "curfew"
	AuditActionChargeCheck    = "charge_check"
	AuditActionPlaytimeReport = "playtime_report"
)

// consent-group trail actions (realname.md v1.1; contract-verbatim names — unlike the v1
// short-name style, the v1.1 registration names carry the realname.consent prefix). Account
// dimension; birth date and parent identity inputs never enter events (same red line as v1).
const (
	AuditActionConsentDeclared        = "realname.consent.declared"
	AuditActionConsentParentRequested = "realname.consent.parent_requested"
	AuditActionConsentGranted         = "realname.consent.granted"
	AuditActionConsentDenied          = "realname.consent.denied"
	AuditActionConsentRevoked         = "realname.consent.revoked"
	AuditActionMailClaimed            = "mail.claimed"
	AuditActionCdkRedeemed            = "cdk.redeemed"
)

// Trail outcomes (verify echoes the realname state directly; the rest take values by action domain).
const (
	AuditOutcomePlayable = "playable"
	AuditOutcomeDenied   = "denied"
	AuditOutcomeAllowed  = "allowed"
	AuditOutcomeOK       = "ok"
	AuditOutcomeRepeated = "repeated"
)

// defaultHTTPTimeout HTTPSink default timeout: audit must stay bounded on the request path and never
// drag down the realname action itself (same idea as wardenalt.WebhookVerifier's 5s verify timeout, only shorter).
const defaultHTTPTimeout = 1 * time.Second

// AuditSink audit trail receiver. Implementations back onto the integrator's audit storage (log collection / DB / SIEM).
// Record runs synchronously on the request path: implementations must guarantee non-blocking themselves (buffer or async persistence).
type AuditSink interface {
	Record(event AuditEvent)
}

// AuditEvent audit event (account-level metadata, no identity inputs — red line).
type AuditEvent struct {
	TraceID   string    `json:"traceId"`   // gateway trace, correlated with the request/error envelope
	AccountID string    `json:"accountId"` // account
	Action    string    `json:"action"`    // AuditAction*
	Outcome   string    `json:"outcome"`   // AuditOutcome* or the realname state
	At        time.Time `json:"at"`        // event time (Clock semantics)
}

// LogSink logging half: one structured JSON line per event via the standard library logger; the
// integrator collects it by deployment surface (container stdout → log system). No AuditSink = no audit events produced at all.
type LogSink struct {
	// Logger output target (nil = standard log).
	Logger *log.Logger
}

func (s LogSink) Record(e AuditEvent) {
	l := s.Logger
	if l == nil {
		l = log.Default()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	l.Printf("courier realname audit %s", b)
}

// HTTPSink direct-write half: one POST per event to the integrator's endpoint (SIEM ingestion /
// self-built persistence proxy / log receiver) — the evidence surface of F33 "traceable logs"; the
// gateway still holds no storage. Endpoint and Bearer credential are deployment-injected; the shape is isomorphic to wardenalt.WebhookVerifier.
//
// Best-effort delivery: timeouts, network failures, and non-2xx are only logged — no retry, no
// blocking, no effect on the realname request outcome. Audit is a side-channel trail and must not
// turn around and break the compliance action itself; failure visibility rests on Logger (the integrator's monitoring collects that log). Synchronous but bounded:
// the request-path cost is capped by the Client timeout, default 1s.
type HTTPSink struct {
	// Endpoint integrator endpoint (empty = no events, equivalent to no sink configured).
	Endpoint string
	// Token optional Bearer credential.
	Token string
	// Client HTTP client; nil = default 1s timeout.
	Client *http.Client
	// Logger failure-log output target (nil = standard log).
	Logger *log.Logger
}

func (s HTTPSink) Record(e AuditEvent) {
	l := s.Logger
	if l == nil {
		l = log.Default()
	}
	if s.Endpoint == "" {
		return
	}
	body, err := json.Marshal(e)
	if err != nil {
		l.Printf("courier realname audit sink: marshal %v", err)
		return
	}
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	req, err := http.NewRequest(http.MethodPost, s.Endpoint, bytes.NewReader(body))
	if err != nil {
		l.Printf("courier realname audit sink: endpoint %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		l.Printf("courier realname audit sink: %v", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode > 299 {
		l.Printf("courier realname audit sink: status %d", resp.StatusCode)
	}
}
