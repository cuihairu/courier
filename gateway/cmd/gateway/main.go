// Courier Gateway — the player-facing API gateway.
//
// Entry governance (auth/session/scope/routing/aggregation/middleware); all business flows in through the providers/
// Provider interface, with no business directories of its own. Directory shape in docs/architecture.md
// ("Gateway: entry governance, no business code"). Capability domains and mount points live in providers/capability.go.
package main

import (
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/cuihairu/courier/gateway/audit"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/providers/account"
	"github.com/cuihairu/courier/gateway/providers/accountalt"
	"github.com/cuihairu/courier/gateway/providers/archivist"
	"github.com/cuihairu/courier/gateway/providers/archivistalt"
	"github.com/cuihairu/courier/gateway/providers/carrier"
	"github.com/cuihairu/courier/gateway/providers/carrieralt"
	"github.com/cuihairu/courier/gateway/providers/chirp"
	"github.com/cuihairu/courier/gateway/providers/chirpalt"
	"github.com/cuihairu/courier/gateway/providers/croupier"
	"github.com/cuihairu/courier/gateway/providers/croupieralt"
	"github.com/cuihairu/courier/gateway/providers/herald"
	"github.com/cuihairu/courier/gateway/providers/heraldalt"
	"github.com/cuihairu/courier/gateway/providers/hooks"
	"github.com/cuihairu/courier/gateway/providers/sage"
	"github.com/cuihairu/courier/gateway/providers/sagealt"
	"github.com/cuihairu/courier/gateway/providers/scribe"
	"github.com/cuihairu/courier/gateway/providers/scribealt"
	"github.com/cuihairu/courier/gateway/providers/teller"
	"github.com/cuihairu/courier/gateway/providers/telleralt"
	"github.com/cuihairu/courier/gateway/providers/voucher"
	"github.com/cuihairu/courier/gateway/providers/voucheralt"
	"github.com/cuihairu/courier/gateway/providers/warden"
	"github.com/cuihairu/courier/gateway/providers/wardenalt"
	"github.com/cuihairu/courier/gateway/routing"
)

func main() {
	addr := os.Getenv("COURIER_GATEWAY_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	// Provider registry: each provider hangs off via reg.Register (provided by default, swappable and disable-able).
	// M1: our own AccountProvider; M2: herald (announcements) / croupier (support) / chirp (push).
	// An integrator can swap or switch off any of them through config.
	reg := providers.NewRegistry()
	// oauth domain switch (oauth.md v1.1 "swappable and disable-able"): COURIER_OAUTH_DISABLED=1 turns it off
	// (501 COMMON_CAPABILITY_DISABLED); third-party credential verifiers are assembled by the integrator via the
	// providers/oauth registry (admin-plane registry; unregistered = OAUTH_PROVIDER_UNKNOWN, fail-closed).
	oauthDisabled := os.Getenv("COURIER_OAUTH_DISABLED") == "1"
	acc := account.New(account.Options{DeleteGrace: account.DefaultDeleteGrace, OAuthDisabled: oauthDisabled})
	// Second implementation of identity (batch 18): signed self-verifying token design; the routing table
	// {"identity":{"primary":"courier-account-alt"}} switches the whole domain over (conformance e2e is
	// e2e/identity_conformance_test.go: both implementations go green on the same wire scenarios).
	accAlt := accountalt.New(accountalt.Options{DeleteGrace: accountalt.DefaultDeleteGrace, OAuthDisabled: oauthDisabled})
	// Session verifier: wrapped in a redirectable form so M2+ domains share it (channels and tickets both
	// serve authenticated players); it is re-pointed when the identity source switches (startup assembly and
	// the SIGHUP reload share reload.go's apply path), otherwise M2 domains could not verify new tokens.
	idVerifier := acc.Verifier()
	sessVerifier := auth.NewSwitchable(idVerifier)
	reqAuth := auth.RequireAuth(sessVerifier)
	chirpP := chirp.New(chirp.Options{RequireAuth: reqAuth})
	// Second implementation of the push domain (batch 68): chirp-alt (shared ring log + per-connection cursor pull) versus chirp
	// (independent per-subscriber buffer fan-out); switch over with {"messages":{"primary":"chirp-alt"}}
	// (conformance e2e is e2e/messages_conformance_test.go: both implementations go green on the same wire scenarios).
	chirpAltP := chirpalt.New(chirpalt.Options{RequireAuth: reqAuth})
	// A domain provider's Notify hook is re-pointed through an atomic function pointer (same precedent as sessVerifier.SetTarget;
	// re-pointable at runtime since F78 phase 1, a closure capturing a plain variable would race): when primary switches to
	// chirp-alt, events go to the second hub and the stream endpoint and event source stay co-located.
	notifyFn := newAtomicFn(chirpP.Hub().Publish)
	publish := func(eventType string, data any) { notifyFn.Get()(eventType, data) }
	heraldP := herald.New(herald.Options{RequireAuth: reqAuth, Notify: publish})
	// Second implementation of the announcement domain (batch 69): herald-alt (index at write time — map for O(1) details +
	// a publishedAt-ascending slice maintained on publish, walked in reverse for the list) versus herald (read-time linear
	// scan + read-time sort); switch over with {"announcements":{"primary":"herald-alt"}}
	// (conformance e2e is e2e/announcements_conformance_test.go: both implementations go green on the same wire scenarios).
	heraldAltP := heraldalt.New(heraldalt.Options{RequireAuth: reqAuth, Notify: publish})
	// Support (M2, batch 4): Notify broadcasts support.ticket_replied to chirp.Hub.
	// For direct attachment upload (F44, support.md v1.1) the integrator injects the storage side via
	// croupier.Options.AttachmentSigner (switching to S3 / OSS / a local static server = config change, contract untouched);
	// unconfigured = 501 COMMON_CAPABILITY_DISABLED (no fake storage baked into production).
	croupierP := croupier.New(croupier.Options{RequireAuth: reqAuth, Notify: publish})
	// Second implementation of the support domain (batch 73): croupier-alt (owner-ordered index at write time + key-set cursor)
	// versus croupier (full table scan at read time + offset cursor) — contract isomorphic but structurally
	// different; switch over with {"support":{"primary":"croupier-alt"}}. Same rules as the penalty projection source:
	// the integrator injects the same-named fields of croupieralt.Options; unconfigured = 501 (no fake data baked into production).
	croupierAltP := croupieralt.New(croupieralt.Options{RequireAuth: reqAuth, Notify: publish})
	// Realname (later M2, batch 7): warden (self-hosted verification) is registered, but the default routing table has no
	// realname entry — the contract red line "off by default"; an integrator turns it on by explicitly configuring
	// {"realname":{"primary":"warden"}} in COURIER_GATEWAY_CONFIG; the S2S reporting credential comes from
	// COURIER_REALNAME_S2S_TOKEN (unset = S2S endpoint fail-closed).
	// Audit trail (F33): the gateway is only responsible for "notifying that an action happened"; what is kept, where it is
	// stored and for how long belong to the integrator's storage implementation. Two built-in receive surfaces, chosen by env:
	//  1) COURIER_REALNAME_AUDIT_WEBHOOK (+ optional _TOKEN) → HTTPSink writes straight out; events are POSTed to a SIEM
	//     ingestion endpoint / self-hosted DB proxy / log receiver (same shape as the wardenalt WebhookVerifier;
	//     best-effort delivery, failures do not block realname requests);
	//  2) COURIER_REALNAME_AUDIT=log → LogSink writes to stdout (picked up on the container side);
	//  3) neither configured → no audit events are produced.
	var auditSink audit.AuditSink
	if ep := os.Getenv("COURIER_REALNAME_AUDIT_WEBHOOK"); ep != "" {
		auditSink = audit.HTTPSink{
			Endpoint: ep,
			Token:    os.Getenv("COURIER_REALNAME_AUDIT_TOKEN"),
		}
	} else if os.Getenv("COURIER_REALNAME_AUDIT") == "log" {
		auditSink = audit.LogSink{}
	}
	// Consent group assembly (v1.1, F31): jurisdiction thresholds are injected via env (any COURIER_REALNAME_
	// CONSENT* variable set turns it on; all unset = Consent nil = consent endpoints 501, contract
	// "off by default", integrator hides the age-gate UI). Thresholds are not part of the contract (jurisdiction
	// neutral: changing jurisdiction = changing env); invalid values are refused at startup like loadConfig.
	consentCfg, consentOn := consentFromEnv()
	var wardenConsent *warden.ConsentConfig
	var altConsent *wardenalt.ConsentConfig
	if consentOn {
		wardenConsent = &warden.ConsentConfig{
			MinimumAge:        consentCfg.minimumAge,
			DigitalConsentAge: consentCfg.digitalConsentAge,
			AdultAge:          consentCfg.adultAge,
			RequestTTL:        consentCfg.requestTTL,
		}
		altConsent = &wardenalt.ConsentConfig{
			MinimumAge:        consentCfg.minimumAge,
			DigitalConsentAge: consentCfg.digitalConsentAge,
			AdultAge:          consentCfg.adultAge,
			RequestTTL:        consentCfg.requestTTL,
		}
	}
	wardenP := warden.New(warden.Options{
		RequireAuth: reqAuth,
		S2SToken:    os.Getenv("COURIER_REALNAME_S2S_TOKEN"),
		AuditSink:   auditSink,
		Consent:     wardenConsent,
		// consent SSE push rides the messages primary channel (like config.updated, a SIGHUP primary switch
		// is followed automatically).
		Notify: publish,
	})
	// Second implementation of realname (batch 64): warden-alt (hosted verification) — the verdict comes from
	// an injected verification service (the contract's "custom Webhook" shape) instead of local ID-number
	// parsing; the gateway only stores the verdict state (no fingerprint/date of birth, tighter than the red
	// line). The verification service address is injected via COURIER_REALNAME_VERIFY_WEBHOOK; unset = the
	// provider registers but HealthCheck is not ready and the route fails closed with 503 (no silently
	// half-available state). Switch over with {"realname":{"primary":"warden-alt"}} (conformance e2e is
	// e2e/realname_conformance_test.go: both implementations go green on the same wire scenarios).
	var cloud wardenalt.CloudVerifier
	if ep := os.Getenv("COURIER_REALNAME_VERIFY_WEBHOOK"); ep != "" {
		cloud = wardenalt.WebhookVerifier{Endpoint: ep}
	}
	wardenAltP := wardenalt.New(wardenalt.Options{
		RequireAuth: reqAuth,
		Cloud:       cloud,
		S2SToken:    os.Getenv("COURIER_REALNAME_S2S_TOKEN"),
		AuditSink:   auditSink,
		Consent:     altConsent,
		Notify:      publish,
	})
	// Config/app state (M3, batch 8): scribe (self-hosted); config/branding/app share one pipeline;
	// the player side is a read-only projection, publish/version/maintenance switches go through the admin plane.
	scribeP := scribe.New(scribe.Options{RequireAuth: reqAuth, Notify: publish})
	// Second implementation of the config domain (batch 71): scribe-alt (dimension index at write time — Publish converts the
	// condition slice into a dimension→allowed-values set, projection filters stage by stage on the request's dimensions)
	// versus scribe (per-entry condition AND with short-circuit at read time); switch over with {"app":{"primary":"scribe-alt"}}
	// (conformance e2e is e2e/config_conformance_test.go: both implementations go green on the same wire scenarios).
	scribeAltP := scribealt.New(scribealt.Options{RequireAuth: reqAuth, Notify: publish})
	// The maintenance gate callback follows the app domain's primary (same precedent as the push source) via an atomic function
	// pointer (re-pointable at runtime since F78 phase 1); without the re-point the switch still reads the old source.
	maintFn := newAtomicFn(scribeP.InMaintenance)
	maintEnabled := func() bool { return maintFn.Get()() }
	// Player profile (M3, batch 8): archivist (self-hosted, lightweight) — account profile + account↔character mapping
	// (isolated by scope; character data belongs to each game, this domain stores none of it).
	archivistP := archivist.New(archivist.Options{RequireAuth: reqAuth})
	// Deletion cascade hooks (contract auth.md v1.1 registry style): the gateway knows nothing about downstream storage, each
	// provider subscribes to its own cleanup (archivist clears profiles and character bindings); onboarding = registering a hook.
	hooks.Register(hooks.AccountDeleted, archivistP.DeleteAccount)
	// Second implementation of the player profile (batch 67): archivist-alt (event-log model — changes append events, reads =
	// replaying the projection) versus archivist (state table); each subscribes to its own deletion cascade (dropping history =
	// clearing profiles and bindings); switch over with {"player":{"primary":"archivist-alt"}}.
	archivistAltP := archivistalt.New(archivistalt.Options{RequireAuth: reqAuth})
	hooks.Register(hooks.AccountDeleted, archivistAltP.DeleteAccount)
	// Assistant (M4, batch 9): sage (self-hosted FAQ lookup) — answer on hit, otherwise guide the player to a human agent
	// (reuses the support ticket flow, assembled by the client; LLM vendors are replaced behind the same interface, no default dependency).
	sageP := sage.New(sage.Options{RequireAuth: reqAuth})
	// Second implementation of the assistant domain (batch 70): sage-alt (precomputed normalized text at write time — normalized
	// once on AddEntry, zero repeated work on queries) versus sage (re-normalizing every entry at read time); switch over with
	// {"assistant":{"primary":"sage-alt"}} (conformance e2e is
	// e2e/assistant_conformance_test.go: both implementations go green on the same wire scenarios).
	sageAltP := sagealt.New(sagealt.Options{RequireAuth: reqAuth})
	// Payments (M5, batch 10): teller (self-hosted sandbox channel) — server-side pricing + HMAC verification on
	// channel callbacks (signature as authentication, no Bearer; unset secret = callbacks fail closed with 403);
	// real channels plug into the same callback-signature surface, fulfilment lands via the Deliver hook.
	// v1.1: paid/delivered state transitions are broadcast through Notify (payload carries only orderId, with pull as fallback).
	tellerP := teller.New(teller.Options{
		RequireAuth:   reqAuth,
		ChannelSecret: os.Getenv("COURIER_PAYMENTS_CHANNEL_SECRET"),
		AdminToken:    os.Getenv("COURIER_PAYMENTS_ADMIN_TOKEN"),
		Notify:        publish,
		StateFile:     os.Getenv("COURIER_PAYMENTS_STATE"),
	})
	// Second implementation of the payments domain (batch 72): teller-alt (append-only event ledger — every state transition
	// appends an immutable event, status/timestamps = projection replay) versus teller (mutable state table); switch over with
	// {"payments":{"primary":"teller-alt"}} (conformance e2e is
	// e2e/payments_conformance_test.go: both implementations go green on the same wire scenarios).
	tellerAltP := telleralt.New(telleralt.Options{
		RequireAuth:   reqAuth,
		ChannelSecret: os.Getenv("COURIER_PAYMENTS_CHANNEL_SECRET"),
		AdminToken:    os.Getenv("COURIER_PAYMENTS_ADMIN_TOKEN"),
		Notify:        publish,
		StateFile:     os.Getenv("COURIER_PAYMENTS_STATE_ALT"),
	})
	for _, h := range []providers.Handler{acc, accAlt, heraldP, heraldAltP, croupierP, croupierAltP, chirpP, chirpAltP, wardenP, wardenAltP, scribeP, scribeAltP, archivistP, archivistAltP, sageP, sageAltP, tellerP, tellerAltP} {
		if err := reg.Register(h); err != nil {
			log.Fatalf("courier gateway: 注册 %s 失败: %v", h.Name(), err)
		}
	}
	carrierP := carrier.New(carrier.Options{RequireAuth: reqAuth, Notify: publish, AuditSink: auditSink})
	carrierAltP := carrieralt.New(carrieralt.Options{RequireAuth: reqAuth, Notify: publish, AuditSink: auditSink})
	voucherP := voucher.New(voucher.Options{RequireAuth: reqAuth, Notify: publish, AuditSink: auditSink})
	voucherAltP := voucheralt.New(voucheralt.Options{RequireAuth: reqAuth, Notify: publish, AuditSink: auditSink})
	for _, h := range []providers.Handler{carrierP, carrierAltP, voucherP, voucherAltP} {
		if err := reg.Register(h); err != nil {
			log.Fatalf("courier gateway: 注册 %s 失败: %v", h.Name(), err)
		}
	}

	// Config-driven routing table (primary + fallbacks[]): built-in defaults (identity → our own account
	// provider, announcements/support/messages → their default providers) plus
	// COURIER_GATEWAY_CONFIG (optional, JSON, overrides the defaults); domains left unconfigured stay degraded
	// (501 COMMON_CAPABILITY_DISABLED), see the routing package docs.
	defaults := providers.Config{
		providers.CapIdentity:      {Primary: account.DefaultName},
		providers.CapAnnouncements: {Primary: herald.DefaultName},
		providers.CapSupport:       {Primary: croupier.DefaultName},
		providers.CapMessages:      {Primary: chirp.DefaultName},
		providers.CapApp:           {Primary: scribe.DefaultName},
		providers.CapPlayer:        {Primary: archivist.DefaultName},
		providers.CapAssistant:     {Primary: sage.DefaultName},
		providers.CapPayments:      {Primary: teller.DefaultName},
		providers.CapMail:          {Primary: carrier.DefaultName},
		providers.CapCdk:           {Primary: voucher.DefaultName},
	}
	userCfg, err := loadConfig()
	if err != nil {
		log.Fatalf("courier gateway: 加载路由表配置失败: %v", err)
	}
	// Runtime seams that follow primary (identity verifier / push source / maintenance gate): startup assembly
	// and the SIGHUP reload share the same apply path (reload.go) — reloading back to the default primary
	// must be able to point back; one-way re-pointing would leave the old implementation behind after a table switch.
	targets := &followTargets{
		identity:      sessVerifier,
		idVerifier:    idVerifier,
		idAltVerifier: accAlt.Verifier(),
		publish:       notifyFn,
		pubDefault:    chirpP.Hub().Publish,
		pubAlt:        chirpAltP.Publish,
		maint:         maintFn,
		maintDefault:  scribeP.InMaintenance,
		maintAlt:      scribeAltP.InMaintenance,
	}
	targets.apply(userCfg)

	// Middleware chain: trace → structured error → rate limit → scope (frozen order, batch 2);
	// the maintenance gate wraps the whole entry (app.md: maintenance on → /v1/* except this domain's endpoints always 503, whitelist built in);
	// MaxBody is the outermost layer so oversized requests hit 400 at body read and never reach business code (audit 2026-10-18 table 1 item #2).
	chain := middleware.Chain(middleware.NewRateLimiter(120, 60))
	hot := routing.NewHot(reg, chain, mergeConfig(defaults, userCfg))
	handler := middleware.MaxBody(middleware.MaxBodyBytes)(
		middleware.Maintenance(maintEnabled)(hot))

	// SIGHUP hot reload (F78 phase 1, decision made): re-reads COURIER_GATEWAY_CONFIG; on failure it
	// keeps the old table and only logs (fail-safe); on success it re-points the seams + atomically swaps the
	// table (routing.Hot, in-flight requests finish on the old table). Signal driven, zero new attack surface —
	// no admin endpoint; file watching and admin endpoints (prerequisite = admin-plane auth contract) wait for phase 2.
	sigHup := make(chan os.Signal, 1)
	signal.Notify(sigHup, syscall.SIGHUP)
	go func() {
		for range sigHup {
			cfg, err := loadConfig()
			if err != nil {
				log.Printf("courier gateway: reload skipped, keep old config: %v", err)
				continue
			}
			targets.apply(cfg)
			hot.Reload(mergeConfig(defaults, cfg))
			log.Printf("courier gateway: config reloaded")
		}
	}()

	log.Printf("courier gateway listening on %s", addr)
	log.Fatal(newServer(addr, handler).ListenAndServe())
}

// newServer returns an http.Server with explicit timeouts (audit 2026-10-18 table 1 item #3: ListenAndServe
// defaults to all-zero timeouts = slow connections can hold fds forever). WriteTimeout is deliberately 0:
// SSE streaming endpoints are long-lived writers and a write deadline would cut live streams; the read-side
// timeouts are enough to shed slow connections, and SSE heartbeats are managed by each streaming endpoint.
func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// loadConfig reads the JSON routing table pointed to by COURIER_GATEWAY_CONFIG (optional); unset = all capabilities degraded.
func loadConfig() (providers.Config, error) {
	path := os.Getenv("COURIER_GATEWAY_CONFIG")
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return providers.LoadConfig(data)
}

// consentEnv holds the raw parsed consent-group jurisdiction config (zero-valued fields = unset, the provider
// fills defaults: digital consent 13 / adult 18 / VPC 72h; minimumAge unset = no DENIED tier).
type consentEnv struct {
	minimumAge        int
	digitalConsentAge int
	adultAge          int
	requestTTL        time.Duration
}

// consentFromEnv reads the consent group switch and jurisdiction thresholds (realname.md v1.1, F31).
// Any non-empty COURIER_REALNAME_CONSENT* variable turns it on (=on runs on pure default thresholds); all
// unset → ok=false = Consent nil = consent endpoints 501 (contract "off by default").
// Thresholds are not part of the contract (jurisdiction neutral); changing jurisdiction = changing env; invalid values = config error,
// rejected on the startup path the same way loadConfig does (fail-fast, no silent fallback).
func consentFromEnv() (consentEnv, bool) {
	var c consentEnv
	enabled := os.Getenv("COURIER_REALNAME_CONSENT") != ""
	envInt := func(name string, dst *int) {
		v, ok := os.LookupEnv(name)
		if !ok || v == "" {
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			log.Fatalf("courier gateway: %s 需非负整数,得到 %q", name, v)
		}
		*dst, enabled = n, true
	}
	envInt("COURIER_REALNAME_CONSENT_MINIMUM_AGE", &c.minimumAge)
	envInt("COURIER_REALNAME_CONSENT_DIGITAL_CONSENT_AGE", &c.digitalConsentAge)
	envInt("COURIER_REALNAME_CONSENT_ADULT_AGE", &c.adultAge)
	if v, ok := os.LookupEnv("COURIER_REALNAME_CONSENT_REQUEST_TTL"); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			log.Fatalf("courier gateway: COURIER_REALNAME_CONSENT_REQUEST_TTL 需非负时长(如 72h),得到 %q", v)
		}
		c.requestTTL, enabled = d, true
	}
	return c, enabled
}
