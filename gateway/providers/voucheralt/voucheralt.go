// Package voucheralt is the F62 redeem-code second implementation (append-only
// ledger projection). Same frozen contract as voucher but state is derived by
// replaying redemption events instead of a mutable counter.
package voucheralt

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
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
	DefaultName   = "voucher-alt"
	prefixCdk     = "/v1/cdk/"
	EventRedeemed = "cdk.redeemed"
)

type Code struct {
	Value          string
	MaxRedemptions int
	Grant          string
}

type Options struct {
	Name        string
	Clock       func() time.Time
	RequireAuth func(http.Handler) http.Handler
	Notify      func(eventType string, data any)
	AuditSink   audit.AuditSink
	Grant       func(accountID, code, grant string) error
}

type redeemDTO struct {
	Code     string `json:"code"`
	Grant    string `json:"grant"`
	Repeated bool   `json:"repeated"`
}

type ledgerEvent struct {
	Kind    string
	Code    string
	Account string
	Grant   string
	At      time.Time
}

type Provider struct {
	name      string
	clock     func() time.Time
	auth      func(http.Handler) http.Handler
	notify    func(string, any)
	auditSink audit.AuditSink
	grantHook func(accountID, code, grant string) error

	mu     sync.RWMutex
	codes  map[string]*Code
	ledger []ledgerEvent

	// inflight registers per-code in-delivery semaphores: while the grantHook runs outside the lock, concurrent redemptions of the same code
	// wait here and re-check after the outcome — externally observable behavior matches the original in-lock execution; the hook
	// itself holds zero locks and can safely call back into this provider (audit 2026-11-12 P1).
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
		notify: opts.Notify, auditSink: opts.AuditSink, grantHook: opts.Grant,
		codes: map[string]*Code{}, ledger: []ledgerEvent{},
		inflight: map[string]chan struct{}{}}
}

func (p *Provider) Name() string                        { return p.name }
func (p *Provider) Capability() providers.Capability    { return providers.CapCdk }
func (p *Provider) HealthCheck(_ context.Context) error { return nil }

func (p *Provider) Register(value, grant string, maxRedemptions int) error {
	if value == "" || grant == "" || maxRedemptions < 1 {
		return errInvalid("bad code")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.codes[value]; ok {
		c.Grant = grant
		c.MaxRedemptions = maxRedemptions
		return nil
	}
	p.codes[value] = &Code{Value: value, MaxRedemptions: maxRedemptions, Grant: grant}
	return nil
}

// redeemLocked ledger projection: same account again → repeated; count reached → exhausted.
func (p *Provider) redeemLocked(accountID, value string) (redeemDTO, bool, bool) {
	c, ok := p.codes[value]
	if !ok {
		return redeemDTO{}, false, false
	}
	count := 0
	seen := false
	for _, e := range p.ledger {
		if e.Kind != "redeem" || e.Code != value {
			continue
		}
		count++
		if e.Account == accountID {
			seen = true
		}
	}
	if seen {
		return redeemDTO{Code: value, Grant: c.Grant, Repeated: true}, true, false
	}
	if count >= c.MaxRedemptions {
		return redeemDTO{}, true, true
	}
	return redeemDTO{Code: value, Grant: c.Grant}, true, false
}

// Redeem redemption (idempotent: the same account redeeming the same code again = the same result, no second grant).
// The grantHook runs outside the lock (audit 2026-11-12 P1: the original implementation called integrator code while holding p.mu,
// so a hook calling back into this provider self-deadlocked). Concurrent redemptions of the same code are serialized via the inflight signal: latecomers
// wait for the delivery outcome and re-run the whole check — if the first arrival succeeded they idempotently get repeated; if it failed a latecomer
// takes over, matching the original in-lock execution's externally observable behavior.
func (p *Provider) Redeem(accountID, value string) (redeemDTO, error) {
	for {
		p.mu.Lock()
		out, known, exhausted := p.redeemLocked(accountID, value)
		if !known {
			p.mu.Unlock()
			return redeemDTO{}, &aggregation.CodeError{Code: aggregation.CodeCdkNotFound}
		}
		if exhausted {
			p.mu.Unlock()
			return redeemDTO{}, &aggregation.CodeError{Code: aggregation.CodeCdkExhausted}
		}
		if out.Repeated {
			p.mu.Unlock()
			return out, nil
		}
		if f, busy := p.inflight[value]; busy {
			// Same-code delivery in progress: wait for the outcome and re-check (while the hook runs outside the lock).
			p.mu.Unlock()
			<-f
			continue
		}
		f := make(chan struct{})
		p.inflight[value] = f
		grant := out.Grant
		p.mu.Unlock()

		err := error(nil)
		if p.grantHook != nil {
			err = p.grantHook(accountID, value, grant)
		}

		p.mu.Lock()
		delete(p.inflight, value)
		if err == nil {
			p.ledger = append(p.ledger, ledgerEvent{Kind: "redeem", Code: value, Account: accountID, Grant: grant, At: p.clock()})
		}
		p.mu.Unlock()
		close(f)

		if err != nil {
			return redeemDTO{}, &aggregation.CodeError{Code: aggregation.CodeUnavailable}
		}
		return out, nil
	}
}

func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *Provider) route(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixCdk)
	if path == "redeem" && r.Method == http.MethodPost {
		p.handleRedeem(w, r)
		return
	}
	aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeNotFound, "no route for "+r.URL.Path)
}

func (p *Provider) handleRedeem(w http.ResponseWriter, r *http.Request) {
	account, _ := auth.FromContext(r.Context())
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
	if err != nil {
		p.writeInvalid(w, r, "body 不可读")
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.Code == "" {
		p.writeInvalid(w, r, "body 须为 {code}")
		return
	}
	out, err := p.Redeem(account.AccountID, req.Code)
	if err != nil {
		if ce, ok := err.(*aggregation.CodeError); ok {
			aggregation.WriteError(w, middleware.TraceID(r.Context()), ce.Code, err.Error())
			return
		}
		p.writeInvalid(w, r, err.Error())
		return
	}
	p.emit(account.AccountID, req.Code, out.Repeated, r)
	aggregation.WriteData(w, out)
}

func (p *Provider) emit(accountID, code string, repeated bool, r *http.Request) {
	if p.auditSink != nil {
		outcome := audit.AuditOutcomeOK
		if repeated {
			outcome = audit.AuditOutcomeRepeated
		}
		p.auditSink.Record(audit.AuditEvent{TraceID: middleware.TraceID(r.Context()),
			AccountID: accountID, Action: audit.AuditActionCdkRedeemed, Outcome: outcome, At: p.clock()})
	}
	if !repeated && p.notify != nil {
		p.notify(EventRedeemed, map[string]string{"code": code})
	}
}

func (p *Provider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()), aggregation.CodeInvalidArgument, msg)
}

type invalidError string

func (e invalidError) Error() string { return string(e) }
func errInvalid(msg string) error    { return invalidError(msg) }
