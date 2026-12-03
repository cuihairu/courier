// Batch 64 realname domain second-implementation conformance e2e (isomorphic to the batch 18 identity precedent):
// the same wire scenarios run once each against warden (self-built verification) and warden-alt (hosted verification),
// with identical assertions — "the realname provider is swappable" has behavioural proof, not just a frozen interface.
// The implementations' divergent faces (verdict source / ID number format policy / persisted content) are not asserted in this file;
// their unit tests carry them (warden_test.go / providers/wardenalt).
package e2e

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/providers/account"
	"github.com/cuihairu/courier/gateway/providers/wardenalt"
	"github.com/cuihairu/courier/gateway/routing"
)

// runRealNameAdultContract is the adult chain: UNVERIFIED → verify VERIFIED → idempotent re-verification →
// always playable → charge without limit → status full fields; auth/input edges (401/400).
func runRealNameAdultContract(t *testing.T, h *rnHarness) {
	t.Helper()
	token := h.login(t)

	var st struct {
		State      string  `json:"state"`
		IsMinor    *bool   `json:"isMinor"`
		VerifiedAt *string `json:"verifiedAt"`
	}
	if code, _ := h.call(t, http.MethodGet, "/v1/realname/status", token, "", &st); code != 200 ||
		st.State != "UNVERIFIED" {
		t.Fatalf("initial status = %d %q", code, st.State)
	}

	// unauthenticated → 401 (generic code, identical for both implementations).
	if code, errCode := h.call(t, http.MethodPost, "/v1/realname/verify", "",
		`{"name":"张三","idNumber":"110101199001011234"}`, nil); code != http.StatusUnauthorized ||
		errCode != "COMMON_UNAUTHENTICATED" {
		t.Fatalf("anon verify = %d %q, want 401 COMMON_UNAUTHENTICATED", code, errCode)
	}

	// adult submission → VERIFIED, isMinor=false.
	var verify struct {
		State   string `json:"state"`
		IsMinor *bool  `json:"isMinor"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/verify", token,
		`{"name":"张三","idNumber":"110101199001011234"}`, &verify); code != 200 ||
		verify.State != "VERIFIED" || verify.IsMinor == nil || *verify.IsMinor {
		t.Fatalf("verify = %d %+v", code, verify)
	}

	// idempotent: a repeated submission returns the existing verdict (warden returns the local record / alt does not call the verification service again).
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/verify", token,
		`{"name":"张三","idNumber":"110101199001011234"}`, &verify); code != 200 ||
		verify.State != "VERIFIED" || verify.IsMinor == nil || *verify.IsMinor {
		t.Fatalf("re-verify = %d %+v, want 幂等 VERIFIED", code, verify)
	}

	// adult: always playable, charge without limit (F28/F29 adult semantics).
	var curfew struct {
		Playable bool `json:"playable"`
	}
	if code, _ := h.call(t, http.MethodGet, "/v1/realname/curfew", token, "", &curfew); code != 200 ||
		!curfew.Playable {
		t.Fatalf("curfew = %d %+v", code, curfew)
	}
	var charge struct {
		Allowed bool `json:"allowed"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/charge-check", token,
		`{"amountCents":999999}`, &charge); code != 200 || !charge.Allowed {
		t.Fatalf("charge = %d %+v", code, charge)
	}

	// status full fields: VERIFIED + isMinor + verifiedAt.
	if code, _ := h.call(t, http.MethodGet, "/v1/realname/status", token, "", &st); code != 200 ||
		st.State != "VERIFIED" || st.IsMinor == nil || *st.IsMinor || st.VerifiedAt == nil {
		t.Fatalf("status = %d %+v", code, st)
	}

	// input edge: empty name → 400 COMMON_INVALID_ARGUMENT.
	if code, errCode := h.call(t, http.MethodPost, "/v1/realname/verify", token,
		`{"name":"","idNumber":"110101199001011234"}`, nil); code != http.StatusBadRequest ||
		errCode != "COMMON_INVALID_ARGUMENT" {
		t.Fatalf("empty name = %d %q, want 400 COMMON_INVALID_ARGUMENT", code, errCode)
	}
}

// runRealNameMinorContract is the minor chain: VERIFIED isMinor=true → F28 not playable with
// the next window → F29 single-charge limit → S2S reporting (player token 401 / monthly accumulation blocking).
func runRealNameMinorContract(t *testing.T, h *rnHarness) {
	t.Helper()
	token := h.login(t)

	var verify struct {
		State   string `json:"state"`
		IsMinor *bool  `json:"isMinor"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/verify", token,
		`{"name":"小明","idNumber":"110101201506201234"}`, &verify); code != 200 ||
		verify.State != "VERIFIED" || verify.IsMinor == nil || !*verify.IsMinor {
		t.Fatalf("minor verify = %d %+v", code, verify)
	}

	// Thursday 15:00: not playable, next window Friday 20:00 (F28).
	var curfew struct {
		Playable     bool    `json:"playable"`
		NextWindowAt *string `json:"nextWindowAt"`
	}
	if code, _ := h.call(t, http.MethodGet, "/v1/realname/curfew", token, "", &curfew); code != 200 ||
		curfew.Playable || curfew.NextWindowAt == nil ||
		*curfew.NextWindowAt != "2026-10-09T20:00:00.000Z" {
		t.Fatalf("curfew = %d %+v, want blocked 周五20:00", code, curfew)
	}

	// single-charge over limit (the 8-16 bracket's 50 yuan): rejected with the single-charge limit echoed back (F29).
	var charge struct {
		Allowed          bool `json:"allowed"`
		SingleLimitCents *int `json:"singleLimitCents"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/charge-check", token,
		`{"amountCents":6000}`, &charge); code != 200 || charge.Allowed ||
		charge.SingleLimitCents == nil || *charge.SingleLimitCents != 5000 {
		t.Fatalf("charge = %d %+v, want blocked 单次限 5000", code, charge)
	}

	// S2S: player credentials → 401 (player-side reporting would double-count; aggregation is server-side only).
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/playtime-report", token,
		`{"accountId":"x","date":"2026-10-07","playMinutes":1,"chargeAmountCents":0}`, nil); code != 401 {
		t.Fatalf("player token on s2s = %d, want 401", code)
	}
	// the integrator's credentials report 180 yuan of monthly spend.
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/playtime-report", rnS2SToken,
		`{"accountId":"`+rnAccountID(t, h, token)+`","date":"2026-10-07","playMinutes":90,"chargeAmountCents":18000}`,
		nil); code != 200 {
		t.Fatalf("s2s report = %d, want 200", code)
	}

	// monthly accumulation 180 → charging 30 more exceeds the 200 monthly cap: rejected with monthly accumulated/monthly cap echoed back (F29+F30).
	var monthly struct {
		Allowed           bool `json:"allowed"`
		MonthlyUsedCents  *int `json:"monthlyUsedCents"`
		MonthlyLimitCents *int `json:"monthlyLimitCents"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/charge-check", token,
		`{"amountCents":3000}`, &monthly); code != 200 || monthly.Allowed ||
		monthly.MonthlyUsedCents == nil || *monthly.MonthlyUsedCents != 18000 ||
		monthly.MonthlyLimitCents == nil || *monthly.MonthlyLimitCents != 20000 {
		t.Fatalf("charge = %d %+v, want blocked 月已用 18000/限 20000", code, monthly)
	}
}

// TestRealNameContractConformance: two implementations × two chains, identical assertions.
func TestRealNameContractConformance(t *testing.T) {
	for _, impl := range []struct {
		name string
		mode int
	}{
		{"warden", rnWarden},
		{"warden-alt", rnWardenAlt},
	} {
		t.Run(impl.name+"/adult", func(t *testing.T) {
			runRealNameAdultContract(t, newRealNameHarness(t, impl.mode))
		})
		t.Run(impl.name+"/minor", func(t *testing.T) {
			runRealNameMinorContract(t, newRealNameHarness(t, impl.mode))
		})
	}
}

// warden-alt without a configured verification service = not ready: the router skips it in HealthCheck → 503
// (fail-closed, never silently half-available; a different code from "default off 501", signalling missing configuration rather than a disabled capability).
func TestRealNameWardenAlt_NoCloud_NotReady(t *testing.T) {
	h := newRealNameHarnessNoCloud(t)
	if code, errCode := h.call(t, http.MethodPost, "/v1/realname/verify", "",
		`{"name":"张三","idNumber":"110101199001011234"}`, nil); code != http.StatusServiceUnavailable ||
		errCode != "COMMON_UNAVAILABLE" {
		t.Fatalf("no-cloud verify = %d %q, want 503 COMMON_UNAVAILABLE", code, errCode)
	}
}

// newRealNameHarnessNoCloud assembles with only the "zero-Cloud" warden-alt registered (constructed directly,
// bypassing the rnWardenAlt script): registry/account/routing are isomorphic to the main assembly.
func newRealNameHarnessNoCloud(t *testing.T) *rnHarness {
	t.Helper()
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())
	if err := reg.Register(acc); err != nil {
		t.Fatalf("register acc: %v", err)
	}
	alt := wardenalt.New(wardenalt.Options{RequireAuth: reqAuth}) // no Cloud = verification service unconfigured
	if err := reg.Register(alt); err != nil {
		t.Fatalf("register wardenalt: %v", err)
	}
	cfg := providers.Config{
		providers.CapIdentity: {Primary: account.DefaultName},
		providers.CapRealname: {Primary: wardenalt.DefaultName},
	}
	chain := middleware.Chain(middleware.NewRateLimiter(120, 60))
	srv := httptest.NewServer(routing.New(reg, cfg, chain))
	t.Cleanup(srv.Close)
	return &rnHarness{srv: srv}
}

// --- consent group conformance (realname.md v1.1, F31): the same wire scenarios run against both implementations.
// Thresholds use the pure default values (digital consent 13 / adult 18 / VPC 72h); jurisdictional brackets are carried by the two implementations' unit tests.

// runRealNameConsentAdultContract is the consent adult chain: UNDECLARED → declare ADULT →
// idempotent re-declaration; input edges (future date / illegal shape → 400); S2S not applicable to ADULT; anti-rollback
// in both directions (reporting a younger age later tightens legitimately; re-reporting an adult date never loosens back).
func runRealNameConsentAdultContract(t *testing.T, h *rnHarness) {
	t.Helper()
	token := h.login(t)

	// unauthenticated → 401 (consent/status goes through player auth, same as verify).
	if code, errCode := h.call(t, http.MethodGet, "/v1/realname/consent/status", "",
		"", nil); code != http.StatusUnauthorized || errCode != "COMMON_UNAUTHENTICATED" {
		t.Fatalf("anon consent status = %d %q", code, errCode)
	}
	var st struct {
		State      string  `json:"state"`
		DeclaredAt *string `json:"declaredAt"`
	}
	if code, _ := h.call(t, http.MethodGet, "/v1/realname/consent/status", token, "", &st); code != 200 ||
		st.State != "UNDECLARED" {
		t.Fatalf("initial consent = %d %q", code, st.State)
	}

	// adult declaration (1990-01-01, age 36 ≥ 18) → ADULT + declaredAt (frozen clock).
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/declare-age", token,
		`{"birthDate":"1990-01-01"}`, &st); code != 200 || st.State != "ADULT" ||
		st.DeclaredAt == nil || *st.DeclaredAt != "2026-10-08T15:00:00.000Z" {
		t.Fatalf("declare adult = %d %+v", code, st)
	}
	// idempotent re-declaration: same verdict and same declaredAt (the declaration timestamp is one-shot).
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/declare-age", token,
		`{"birthDate":"1990-01-01"}`, &st); code != 200 || st.State != "ADULT" ||
		st.DeclaredAt == nil || *st.DeclaredAt != "2026-10-08T15:00:00.000Z" {
		t.Fatalf("re-declare = %d %+v, want 幂等 ADULT", code, st)
	}

	// input edges: future birth date / illegal shape → 400 (the core error semantics is "invocation failed";
	// semantic validation is blocked at the edge, identical for both implementations).
	for _, bad := range []string{`{"birthDate":"2027-01-01"}`, `{"birthDate":"1990-1-1"}`} {
		if code, errCode := h.call(t, http.MethodPost, "/v1/realname/consent/declare-age", token,
			bad, nil); code != http.StatusBadRequest || errCode != "COMMON_INVALID_ARGUMENT" {
			t.Fatalf("bad birthDate %s = %d %q", bad, code, errCode)
		}
	}

	// S2S applicability boundary: grant is not applicable to ADULT → 400.
	id := rnAccountID(t, h, token)
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/s2s/grant", rnS2SToken,
		`{"accountId":"`+id+`"}`, nil); code != http.StatusBadRequest {
		t.Fatalf("grant on ADULT = %d, want 400", code)
	}

	// anti-rollback tightening: after ADULT, reporting a young age (2020-01-01, age 6 < 13) → tightened to
	// PENDING_PARENT (declare only tightens, never loosens).
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/declare-age", token,
		`{"birthDate":"2020-01-01"}`, &st); code != 200 || st.State != "PENDING_PARENT" {
		t.Fatalf("tighten declare = %d %+v", code, st)
	}
	// anti-rollback loosening: re-reporting an adult date → the verdict is not recorded, PENDING_PARENT holds.
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/declare-age", token,
		`{"birthDate":"1990-01-01"}`, &st); code != 200 || st.State != "PENDING_PARENT" {
		t.Fatalf("loosen declare = %d %+v, want 维持 PENDING_PARENT", code, st)
	}
}

// runRealNameConsentMinorContract is the consent minor chain: declare → PENDING_PARENT →
// parent request (TTL 72h, idempotent on the same requestId) → S2S grant → GRANTED → revoke →
// REVOKED; S2S with player credentials → 401, deny on GRANTED is not applicable.
func runRealNameConsentMinorContract(t *testing.T, h *rnHarness) {
	t.Helper()
	token := h.login(t)

	// young-age declaration → PENDING_PARENT.
	var st struct {
		State            string  `json:"state"`
		RequestExpiresAt *string `json:"requestExpiresAt"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/declare-age", token,
		`{"birthDate":"2020-01-01"}`, &st); code != 200 || st.State != "PENDING_PARENT" {
		t.Fatalf("declare child = %d %+v", code, st)
	}

	// parent request: TTL 72h (frozen clock → 2026-10-11T15:00), idempotent on the same requestId within the request window.
	var req1 struct {
		RequestID        string `json:"requestId"`
		RequestExpiresAt string `json:"requestExpiresAt"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/parent-consent/request",
		token, "", &req1); code != 200 || req1.RequestID == "" ||
		req1.RequestExpiresAt != "2026-10-11T15:00:00.000Z" {
		t.Fatalf("parent request = %d %+v", code, req1)
	}
	var req2 struct {
		RequestID string `json:"requestId"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/parent-consent/request",
		token, "", &req2); code != 200 || req2.RequestID != req1.RequestID {
		t.Fatalf("parent request again = %d %q, want 幂等 %q", code, req2.RequestID, req1.RequestID)
	}
	// status echoes requestExpiresAt back (only in the PENDING_PARENT state).
	if code, _ := h.call(t, http.MethodGet, "/v1/realname/consent/status", token, "", &st); code != 200 ||
		st.State != "PENDING_PARENT" || st.RequestExpiresAt == nil ||
		*st.RequestExpiresAt != "2026-10-11T15:00:00.000Z" {
		t.Fatalf("status = %d %+v", code, st)
	}

	// S2S: player credentials → 401 (the verdict face is an operations channel; the SDK must not call it).
	id := rnAccountID(t, h, token)
	if code, errCode := h.call(t, http.MethodPost, "/v1/realname/consent/s2s/grant", token,
		`{"accountId":"`+id+`"}`, nil); code != http.StatusUnauthorized || errCode != "COMMON_UNAUTHENTICATED" {
		t.Fatalf("player token on s2s = %d %q, want 401", code, errCode)
	}
	// grant -> GRANTED + grantedAt.
	var granted struct {
		State     string  `json:"state"`
		GrantedAt *string `json:"grantedAt"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/s2s/grant", rnS2SToken,
		`{"accountId":"`+id+`"}`, &granted); code != 200 || granted.State != "GRANTED" ||
		granted.GrantedAt == nil || *granted.GrantedAt != "2026-10-08T15:00:00.000Z" {
		t.Fatalf("s2s grant = %d %+v", code, granted)
	}
	// deny is not applicable to GRANTED → 400.
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/s2s/deny", rnS2SToken,
		`{"accountId":"`+id+`"}`, nil); code != http.StatusBadRequest {
		t.Fatalf("deny on GRANTED = %d, want 400", code)
	}
	// revoke → REVOKED + revokedAt; status stays visible throughout.
	var revoked struct {
		State     string  `json:"state"`
		RevokedAt *string `json:"revokedAt"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/s2s/revoke", rnS2SToken,
		`{"accountId":"`+id+`"}`, &revoked); code != 200 || revoked.State != "REVOKED" ||
		revoked.RevokedAt == nil {
		t.Fatalf("s2s revoke = %d %+v", code, revoked)
	}
	if code, _ := h.call(t, http.MethodGet, "/v1/realname/consent/status", token, "", &st); code != 200 ||
		st.State != "REVOKED" {
		t.Fatalf("final status = %d %q", code, st.State)
	}
}

// TestRealNameConsentContractConformance: two implementations × two chains, identical assertions.
func TestRealNameConsentContractConformance(t *testing.T) {
	for _, impl := range []struct {
		name string
		mode int
	}{
		{"warden", rnWardenConsent},
		{"warden-alt", rnWardenAltConsent},
	} {
		t.Run(impl.name+"/adult", func(t *testing.T) {
			runRealNameConsentAdultContract(t, newRealNameHarness(t, impl.mode))
		})
		t.Run(impl.name+"/minor", func(t *testing.T) {
			runRealNameConsentMinorContract(t, newRealNameHarness(t, impl.mode))
		})
	}
}

// consent is off by default: without Consent configured → 501 COMMON_CAPABILITY_DISABLED (contract v1.1
// "default off"); consent/status goes through player auth: anonymous 401 first, 501 after login.
func TestRealNameConsent_DisabledByDefault_501(t *testing.T) {
	h := newRealNameHarness(t, rnWarden) // Consent = nil
	if code, errCode := h.call(t, http.MethodGet, "/v1/realname/consent/status", "",
		"", nil); code != http.StatusUnauthorized {
		t.Fatalf("anon disabled status = %d %q, want 401", code, errCode)
	}
	token := h.login(t)
	if code, errCode := h.call(t, http.MethodGet, "/v1/realname/consent/status", token,
		"", nil); code != http.StatusNotImplemented || errCode != "COMMON_CAPABILITY_DISABLED" {
		t.Fatalf("consent disabled status = %d %q, want 501 COMMON_CAPABILITY_DISABLED", code, errCode)
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/realname/consent/declare-age", token,
		`{"birthDate":"1990-01-01"}`, nil); code != http.StatusNotImplemented {
		t.Fatalf("consent disabled declare = %d, want 501", code)
	}
}
