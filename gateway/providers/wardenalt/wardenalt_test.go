// wardenalt acceptance: managed verification semantics (verdicts from the injected service / idempotency / REJECTED as a business result /
// illegal verdict fail-closed), per-age-band limits (service-issued semantics), idempotent S2S reporting, the HTTP projection,
// the Webhook adapter wire, and the red line (error messages never contain the raw input).
// Aligned with docs/contract/realname.md Frozen v1; the consistency e2e is e2e/realname_conformance_test.go.
package wardenalt

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/providers/router"
)

const (
	adultID = "110101199001011234" // scripted verdict: adult
	minorID = "110101201506201234" // scripted verdict: minor 8-16
)

type envelope struct {
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func post(t *testing.T, h http.Handler, path, token, body string) (int, envelope) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return do(t, h, req)
}

func get(t *testing.T, h http.Handler, path, token string) (int, envelope) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return do(t, h, req)
}

func do(t *testing.T, h http.Handler, req *http.Request) (int, envelope) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var env envelope
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	return rec.Code, env
}

// newAuth test auth middleware: fixed account acc_1 (simulating auth.RequireAuth having injected).
func newAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(auth.WithIdentity(r.Context(),
			auth.Identity{AccountID: "acc_1", GameID: "game_demo", Env: "prod"})))
	})
}

func fixedClock(t time.Time) func() time.Time { return func() time.Time { return t } }

// 2026-10-08 is a Thursday: a minor cannot play; the next window is Friday 20:00.
var nowThursday = time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC)

// scriptedVerdicts the regular script: adult/minor verdicts (keyed by idNumber, zero parsing).
func scriptedVerdicts() VerifierFunc {
	return VerifierFunc(func(_, _ string, idNumber string) (Verdict, error) {
		switch idNumber {
		case adultID:
			return Verdict{State: stateVerified, AgeBand: BandAdult}, nil
		case minorID:
			return Verdict{State: stateVerified, IsMinor: true, AgeBand: Band8To16}, nil
		}
		return Verdict{State: stateRejected}, nil
	})
}

func newProvider(cloud CloudVerifier, fallbacks ...router.RealNameProvider) *Provider {
	return New(Options{Clock: fixedClock(nowThursday), RequireAuth: newAuth,
		Cloud: cloud, Fallbacks: fallbacks, S2SToken: "s2s-secret"})
}

func verifyBody(idNumber string) string {
	return `{"name":"张三","idNumber":"` + idNumber + `"}`
}

func decodeStatus(t *testing.T, env envelope) (state string, isMinor *bool) {
	t.Helper()
	var d struct {
		State   string `json:"state"`
		IsMinor *bool  `json:"isMinor"`
	}
	if err := json.Unmarshal(env.Data, &d); err != nil {
		t.Fatalf("decode: %v (data=%s)", err, env.Data)
	}
	return d.State, d.IsMinor
}

func TestVerify_ScriptedVerdicts_AdultAndMinor(t *testing.T) {
	t.Run("adult", func(t *testing.T) {
		p := newProvider(scriptedVerdicts())
		code, env := post(t, p, "/v1/realname/verify", "player", verifyBody(adultID))
		if code != http.StatusOK {
			t.Fatalf("adult verify status = %d", code)
		}
		state, isMinor := decodeStatus(t, env)
		if state != stateVerified || isMinor == nil || *isMinor {
			t.Fatalf("adult = %q isMinor=%v, want VERIFIED false", state, isMinor)
		}
	})
	t.Run("minor", func(t *testing.T) {
		// Independent instance: an account already VERIFIED locks the verdict idempotently (no re-verification for another person; same semantics as warden).
		p := newProvider(scriptedVerdicts())
		code, env := post(t, p, "/v1/realname/verify", "player", verifyBody(minorID))
		if code != http.StatusOK {
			t.Fatalf("minor verify status = %d", code)
		}
		state, isMinor := decodeStatus(t, env)
		if state != stateVerified || isMinor == nil || !*isMinor {
			t.Fatalf("minor = %q isMinor=%v, want VERIFIED true", state, isMinor)
		}
	})
}

// Heterogeneity point: ID-number format is not validated locally (the self-hosted 18-digit semantics are not copied) — non-ID-card forms
// are left to the verification service to decide.
func TestVerify_IDNumberFormatNotValidatedLocally(t *testing.T) {
	calls := 0
	p := newProvider(VerifierFunc(func(_, _ string, id string) (Verdict, error) {
		calls++
		return Verdict{State: stateVerified, AgeBand: BandAdult}, nil
	}))
	code, env := post(t, p, "/v1/realname/verify", "player", `{"name":"张三","idNumber":"E12345678"}`)
	if code != http.StatusOK {
		t.Fatalf("passport-style verify status = %d", code)
	}
	state, _ := decodeStatus(t, env)
	if state != stateVerified || calls != 1 {
		t.Fatalf("state=%q calls=%d, want VERIFIED 1", state, calls)
	}
}

// REJECTED is a valid business result (not a call failure, no breaker counting): persisted, visible in status, and
// blocked by charge-check's real-name precondition.
func TestVerify_Rejected_IsBusinessResult(t *testing.T) {
	p := newProvider(VerifierFunc(func(_, _, _ string) (Verdict, error) {
		return Verdict{State: stateRejected}, nil
	}))
	code, env := post(t, p, "/v1/realname/verify", "player", verifyBody(adultID))
	if code != http.StatusOK {
		t.Fatalf("verify status = %d, want 200(业务结果非错误)", code)
	}
	state, isMinor := decodeStatus(t, env)
	if state != stateRejected || isMinor != nil {
		t.Fatalf("verify = %q isMinor=%v, want REJECTED 无 isMinor", state, isMinor)
	}
	_, env = get(t, p, "/v1/realname/status", "player")
	if state, _ = decodeStatus(t, env); state != stateRejected {
		t.Fatalf("status = %q, want REJECTED", state)
	}
	code, env = post(t, p, "/v1/realname/charge-check", "player", `{"amountCents":100}`)
	var charge struct {
		Allowed bool `json:"allowed"`
	}
	_ = json.Unmarshal(env.Data, &charge)
	if code != http.StatusOK || charge.Allowed {
		t.Fatalf("charge = %d %+v, want 200 blocked(实名前置)", code, charge)
	}
}

// Idempotent: resubmitting an already VERIFIED account returns the existing verdict without calling the service (required by both the contract and the governance interface).
func TestVerify_Idempotent_AfterVerified_NoSecondCall(t *testing.T) {
	calls := 0
	p := newProvider(VerifierFunc(func(_, _ string, id string) (Verdict, error) {
		calls++
		return Verdict{State: stateVerified, AgeBand: BandAdult}, nil
	}))
	post(t, p, "/v1/realname/verify", "player", verifyBody(adultID))
	code, env := post(t, p, "/v1/realname/verify", "player", verifyBody(adultID))
	if code != http.StatusOK {
		t.Fatalf("re-verify status = %d", code)
	}
	state, isMinor := decodeStatus(t, env)
	if state != stateVerified || isMinor == nil || *isMinor || calls != 1 {
		t.Fatalf("re-verify = %q calls=%d, want VERIFIED false 1(幂等不二调)", state, calls)
	}
}

// After REJECTED, re-verification may call the service again (service verdicts can change; only VERIFIED locks the verdict).
func TestVerify_Rejected_Resubmit_CallsServiceAgain(t *testing.T) {
	verdict := stateRejected
	p := newProvider(VerifierFunc(func(_, _, _ string) (Verdict, error) {
		return Verdict{State: verdict, AgeBand: BandAdult}, nil
	}))
	post(t, p, "/v1/realname/verify", "player", verifyBody(adultID))
	verdict = stateVerified
	code, env := post(t, p, "/v1/realname/verify", "player", verifyBody(adultID))
	if code != http.StatusOK {
		t.Fatalf("resubmit status = %d", code)
	}
	if state, _ := decodeStatus(t, env); state != stateVerified {
		t.Fatalf("resubmit = %q, want VERIFIED(判定更新)", state)
	}
}

// An illegal verdict = fail-closed: counted as a call failure by the governance chain; with no fallback → safe state.
func TestVerify_InvalidVerdictState_SafeState(t *testing.T) {
	p := newProvider(VerifierFunc(func(_, _, _ string) (Verdict, error) {
		return Verdict{State: "SURE_OK"}, nil
	}))
	code, env := post(t, p, "/v1/realname/verify", "player", verifyBody(adultID))
	if code != http.StatusOK {
		t.Fatalf("verify status = %d, want 200(安全态非错误)", code)
	}
	if state, _ := decodeStatus(t, env); state != statePendingReview {
		t.Fatalf("state = %q, want PENDING_REVIEW(不通过也不拒绝放量)", state)
	}
}

// A service call failure = a governance-chain call failure: fallback takes over (breaker/fallback reuse the batch-7 engine).
func TestVerify_CloudError_FallbackTakesOver(t *testing.T) {
	p := newProvider(VerifierFunc(func(_, _, _ string) (Verdict, error) {
		return Verdict{}, errCloudUnavail
	}), stubFallback{verdict: Verdict{State: stateVerified, AgeBand: BandAdult}})
	code, env := post(t, p, "/v1/realname/verify", "player", verifyBody(adultID))
	if code != http.StatusOK {
		t.Fatalf("verify status = %d", code)
	}
	if state, _ := decodeStatus(t, env); state != stateVerified {
		t.Fatalf("state = %q, want VERIFIED(fallback 接管对玩家透明)", state)
	}
	if got := p.Chain(); len(got) != 2 || got[0] != DefaultName || got[1] != "stub-fallback" {
		t.Fatalf("chain = %v", got)
	}
}

type stubFallback struct{ verdict Verdict }

func (s stubFallback) Name() string { return "stub-fallback" }
func (s stubFallback) Verify(accountID string, in router.IdentityInput) (router.VerifyOutcome, error) {
	return router.VerifyOutcome{State: s.verdict.State, IsMinor: s.verdict.IsMinor}, nil
}
func (s stubFallback) Query(accountID string) (router.StatusOutcome, error) {
	return router.StatusOutcome{State: s.verdict.State}, nil
}
func (s stubFallback) Curfew(accountID string, now time.Time) (router.CurfewOutcome, error) {
	return router.CurfewOutcome{Playable: true}, nil
}
func (s stubFallback) ChargeCheck(accountID string, amountCents int) (router.ChargeOutcome, error) {
	return router.ChargeOutcome{Allowed: true}, nil
}
func (s stubFallback) HealthCheck() bool { return true }
func (s stubFallback) ConsentStatus(string) (router.ConsentStatus, error) {
	return router.ConsentStatus{State: "PENDING_PARENT"}, nil
}
func (s stubFallback) DeclareAge(string, string) (router.ConsentStatus, error) {
	return router.ConsentStatus{State: "PENDING_PARENT"}, nil
}
func (s stubFallback) RequestParentConsent(string) (router.ConsentRequestOutcome, error) {
	return router.ConsentRequestOutcome{}, nil
}

// No verification service configured = not ready (HealthCheck fails; routing dispatch stays out).
func TestNilCloud_HealthCheckFails(t *testing.T) {
	p := newProvider(nil)
	if err := p.HealthCheck(context.Background()); err == nil {
		t.Fatal("HealthCheck = nil, want error(fail-closed 不进路由)")
	}
}

func TestStatus_UnverifiedThenVerified_WithVerifiedAt(t *testing.T) {
	p := newProvider(scriptedVerdicts())
	_, env := get(t, p, "/v1/realname/status", "player")
	var st struct {
		State      string  `json:"state"`
		IsMinor    *bool   `json:"isMinor"`
		VerifiedAt *string `json:"verifiedAt"`
	}
	if err := json.Unmarshal(env.Data, &st); err != nil || st.State != stateUnverified {
		t.Fatalf("initial = %s %v, want UNVERIFIED", env.Data, err)
	}
	post(t, p, "/v1/realname/verify", "player", verifyBody(adultID))
	_, env = get(t, p, "/v1/realname/status", "player")
	if err := json.Unmarshal(env.Data, &st); err != nil {
		t.Fatal(err)
	}
	if st.State != stateVerified || st.IsMinor == nil || *st.IsMinor ||
		st.VerifiedAt == nil || *st.VerifiedAt != "2026-10-08T15:00:00.000Z" {
		t.Fatalf("status = %+v, want VERIFIED isMinor=false verifiedAt=2026-10-08T15:00:00.000Z", st)
	}
}

// F28: a minor at Thursday 15:00 cannot play; the next window is Friday 20:00 (same window defaults as warden).
func TestCurfew_Minor_Blocked_WithNextWindow(t *testing.T) {
	p := newProvider(scriptedVerdicts())
	post(t, p, "/v1/realname/verify", "player", verifyBody(minorID))
	code, env := get(t, p, "/v1/realname/curfew", "player")
	var curfew struct {
		Playable     bool    `json:"playable"`
		NextWindowAt *string `json:"nextWindowAt"`
	}
	if err := json.Unmarshal(env.Data, &curfew); err != nil {
		t.Fatal(err)
	}
	if code != http.StatusOK || curfew.Playable || curfew.NextWindowAt == nil ||
		*curfew.NextWindowAt != "2026-10-09T20:00:00.000Z" {
		t.Fatalf("curfew = %d %+v, want blocked nextWindow=周五20:00", code, curfew)
	}
}

// Audit regression (2026-11-11 P1): on a window day before the window has started, "next window" must be that
// start (the original implementation searched from tomorrow, skipping windows that had not started that day, reporting "next playable time" up to
// a week late); once the day's window has passed it returns to tomorrow's window, and a past moment must never be the next window.
func TestCurfew_Minor_SameDayNextWindow(t *testing.T) {
	cases := []struct {
		name string
		now  time.Time
		want string
	}{
		{"周五10:00_窗口未开始", time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC), "2026-10-09T20:00:00.000Z"},
		{"周五22:00_窗口已过", time.Date(2026, 10, 9, 22, 0, 0, 0, time.UTC), "2026-10-10T20:00:00.000Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Options{Clock: fixedClock(tc.now), RequireAuth: newAuth,
				Cloud: scriptedVerdicts(), S2SToken: "s2s-secret"})
			post(t, p, "/v1/realname/verify", "player", verifyBody(minorID))
			code, env := get(t, p, "/v1/realname/curfew", "player")
			var curfew struct {
				Playable     bool    `json:"playable"`
				NextWindowAt *string `json:"nextWindowAt"`
			}
			if err := json.Unmarshal(env.Data, &curfew); err != nil {
				t.Fatal(err)
			}
			if code != http.StatusOK || curfew.Playable || curfew.NextWindowAt == nil ||
				*curfew.NextWindowAt != tc.want {
				t.Fatalf("curfew = %d %+v, want blocked nextWindow=%s", code, curfew, tc.want)
			}
		})
	}
}

// F29: limits follow the service-issued age band (not local parsing); a per-order over-limit reply carries the limit fields.
func TestCharge_Minor_SingleLimitByBand(t *testing.T) {
	p := newProvider(scriptedVerdicts())
	post(t, p, "/v1/realname/verify", "player", verifyBody(minorID))
	code, env := post(t, p, "/v1/realname/charge-check", "player", `{"amountCents":6000}`)
	var charge struct {
		Allowed          bool `json:"allowed"`
		SingleLimitCents *int `json:"singleLimitCents"`
	}
	_ = json.Unmarshal(env.Data, &charge)
	if code != http.StatusOK || charge.Allowed || charge.SingleLimitCents == nil ||
		*charge.SingleLimitCents != 5000 {
		t.Fatalf("charge = %d %+v, want blocked single=5000(8-16 档)", code, charge)
	}
	code, env = post(t, p, "/v1/realname/charge-check", "player", `{"amountCents":3000}`)
	_ = json.Unmarshal(env.Data, &charge)
	if code != http.StatusOK || !charge.Allowed {
		t.Fatalf("charge = %d %+v, want allowed(3000 ≤ 单次 5000)", code, charge)
	}
}

// A minor with an undelivered age band / under 8: conservatively forbidden, no limit fields.
func TestCharge_Minor_UnknownOrUnder8Band_BlockedConservative(t *testing.T) {
	for _, band := range []string{"", BandUnder8} {
		p := newProvider(VerifierFunc(func(_, _, _ string) (Verdict, error) {
			return Verdict{State: stateVerified, IsMinor: true, AgeBand: band}, nil
		}))
		post(t, p, "/v1/realname/verify", "player", verifyBody(minorID))
		code, env := post(t, p, "/v1/realname/charge-check", "player", `{"amountCents":100}`)
		var charge struct {
			Allowed           bool `json:"allowed"`
			SingleLimitCents  *int `json:"singleLimitCents"`
			MonthlyLimitCents *int `json:"monthlyLimitCents"`
		}
		_ = json.Unmarshal(env.Data, &charge)
		if code != http.StatusOK || charge.Allowed || charge.SingleLimitCents != nil {
			t.Fatalf("band=%q charge = %d %+v, want blocked 无限额字段", band, code, charge)
		}
	}
}

// F30: a player token gets an S2S 401; the integrator credential reports; month-total blocking (idempotency key accountId+date).
func TestS2S_Report_MonthlyAccumulation(t *testing.T) {
	p := newProvider(scriptedVerdicts())
	post(t, p, "/v1/realname/verify", "player", verifyBody(minorID))
	if code, _ := post(t, p, "/v1/realname/playtime-report", "player",
		`{"accountId":"acc_1","date":"2026-10-07","playMinutes":1,"chargeAmountCents":0}`); code != http.StatusUnauthorized {
		t.Fatalf("player token on s2s = %d, want 401", code)
	}
	report := `{"accountId":"acc_1","date":"2026-10-07","playMinutes":90,"chargeAmountCents":18000}`
	if code, _ := post(t, p, "/v1/realname/playtime-report", "s2s-secret", report); code != http.StatusOK {
		t.Fatalf("s2s report = %d, want 200", code)
	}
	// A same-day re-report takes the newest (idempotent): the amount is overwritten, not accumulated.
	if code, _ := post(t, p, "/v1/realname/playtime-report", "s2s-secret", report); code != http.StatusOK {
		t.Fatalf("s2s re-report = %d, want 200", code)
	}
	code, env := post(t, p, "/v1/realname/charge-check", "player", `{"amountCents":3000}`)
	var charge struct {
		Allowed           bool `json:"allowed"`
		MonthlyUsedCents  *int `json:"monthlyUsedCents"`
		MonthlyLimitCents *int `json:"monthlyLimitCents"`
	}
	_ = json.Unmarshal(env.Data, &charge)
	if code != http.StatusOK || charge.Allowed || charge.MonthlyUsedCents == nil ||
		*charge.MonthlyUsedCents != 18000 || charge.MonthlyLimitCents == nil ||
		*charge.MonthlyLimitCents != 20000 {
		t.Fatalf("charge = %d %+v, want blocked 月已用 18000/限 20000(重报覆盖不累计)", code, charge)
	}
}

// Webhook adapter wire: request body shape / verdict parsing / non-2xx / an illegal verdict = a call failure.
func TestWebhookVerifier_Wire(t *testing.T) {
	var mu sync.Mutex
	var gotBody string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBody = string(b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"VERIFIED","isMinor":true,"ageBand":"8-16"}`))
	}))
	defer srv.Close()

	v, err := (WebhookVerifier{Endpoint: srv.URL, Client: insecureClient()}).Verify("acc_9", "张三", "X123")
	if err != nil || v.State != stateVerified || !v.IsMinor || v.AgeBand != Band8To16 {
		t.Fatalf("verdict = %+v err=%v", v, err)
	}
	mu.Lock()
	body := gotBody
	mu.Unlock()
	for _, key := range []string{`"accountId":"acc_9"`, `"name":"张三"`, `"idNumber":"X123"`} {
		if !strings.Contains(body, key) {
			t.Fatalf("webhook body %q missing %s", body, key)
		}
	}

	// Non-2xx = a call failure.
	srv500 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv500.Close()
	if _, err := (WebhookVerifier{Endpoint: srv500.URL, Client: insecureClient()}).Verify("a", "n", "i"); err == nil {
		t.Fatal("webhook 500: want error(进治理熔断)")
	}
	// An illegal verdict = a call failure (fail-closed, not persisted).
	srvBad := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"state":"MAYBE"}`))
	}))
	defer srvBad.Close()
	if _, err := (WebhookVerifier{Endpoint: srvBad.URL, Client: insecureClient()}).Verify("a", "n", "i"); err == nil {
		t.Fatal("webhook bad verdict: want error")
	}
	// A connection failure = a call failure (port 1 does not exist; HTTPS shape).
	if _, err := (WebhookVerifier{Endpoint: "https://127.0.0.1:1/nope"}).Verify("a", "n", "i"); err == nil {
		t.Fatal("webhook unreachable: want error")
	}
}

// insecureClient test-only: trusts the httptest self-signed certificate; not for production (transport security is carried by
// WebhookVerifier's HTTPS-only policy and the system certificate stack).
func insecureClient() *http.Client {
	return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
}

// Red line (audit 2026-10-18 table 1 #1): a plaintext HTTP endpoint is rejected fail-closed with no request sent.
func TestWebhookVerifier_PlainHTTPRejected(t *testing.T) {
	_, err := (WebhookVerifier{Endpoint: "http://example.invalid/webhook"}).Verify("a", "n", "i")
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("plain http endpoint: want HTTPS rejection, got %v", err)
	}
}

// Red line: an https → http downgrade redirect is fail-closed (zero requests to a plaintext target).
func TestWebhookVerifier_DowngradeRedirectBlocked(t *testing.T) {
	var plainHits int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&plainHits, 1)
		_, _ = w.Write([]byte(`{"state":"VERIFIED"}`))
	}))
	defer plain.Close()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", plain.URL+"/leak")
		w.WriteHeader(http.StatusFound)
	}))
	defer tlsSrv.Close()
	_, err := (WebhookVerifier{Endpoint: tlsSrv.URL, Client: insecureClient()}).Verify("a", "n", "i")
	if err == nil || !strings.Contains(err.Error(), "downgrades") {
		t.Fatalf("downgrade redirect: want error, got %v", err)
	}
	if n := atomic.LoadInt32(&plainHits); n != 0 {
		t.Fatalf("plain target received %d requests, want 0", n)
	}
}

// An https → https same-protocol hop is allowed (the redirect policy only blocks downgrades and excessive depth).
func TestWebhookVerifier_SameSchemeRedirectAllowed(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jump" {
			w.Header().Set("Location", "/ok")
			w.WriteHeader(http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"state":"VERIFIED","isMinor":false}`))
	}))
	defer tlsSrv.Close()
	v, err := (WebhookVerifier{Endpoint: tlsSrv.URL + "/jump", Client: insecureClient()}).Verify("a", "n", "i")
	if err != nil || v.State != stateVerified {
		t.Fatalf("same-scheme redirect verdict = %+v err=%v", v, err)
	}
}

// Red line: the edge 400's error message contains no raw input (name/ID number never enter the response/log face).
func TestVerify_RedLine_NoInputEchoInErrors(t *testing.T) {
	p := newProvider(scriptedVerdicts())
	for _, body := range []string{
		`{"name":"","idNumber":"110101199001011234"}`,
		`{"name":"verylongnameverylongnameverylongname","idNumber":"110101199001011234"}`,
		`{"name":"张三","idNumber":""}`,
		`{"name":"张三","idNumber":"` + strings.Repeat("x", 65) + `"}`,
		`not json`,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/realname/verify", strings.NewReader(body))
		req = req.WithContext(auth.WithIdentity(req.Context(),
			auth.Identity{AccountID: "acc_1", GameID: "g", Env: "prod"}))
		newAuth(p).ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%q status = %d, want 400", body, rec.Code)
		}
		respBody := rec.Body.String()
		if strings.Contains(respBody, "verylongname") || strings.Contains(respBody, "110101199001011234") ||
			strings.Contains(respBody, strings.Repeat("x", 65)) {
			t.Fatalf("error body echoes input: %s", respBody)
		}
	}
}

// Boundary: amountCents ≤ 0 → 400; unknown path → 404.
func TestHTTP_EdgeValidation(t *testing.T) {
	p := newProvider(scriptedVerdicts())
	if code, _ := post(t, p, "/v1/realname/charge-check", "player", `{"amountCents":0}`); code != http.StatusBadRequest {
		t.Fatalf("charge 0 = %d, want 400", code)
	}
	if code, _ := post(t, p, "/v1/realname/nope", "player", `{}`); code != http.StatusNotFound {
		t.Fatalf("no route = %d, want 404", code)
	}
	if code, _ := post(t, p, "/v1/realname/playtime-report", "", `{"accountId":"a","date":"2026-10-07","playMinutes":1,"chargeAmountCents":0}`); code != http.StatusUnauthorized {
		t.Fatalf("s2s no token = %d, want 401(fail-closed)", code)
	}
}

func TestWritePathsWithoutIdentity(t *testing.T) {
	passThrough := func(next http.Handler) http.Handler { return next } // lets requests through but injects no identity
	p := New(Options{Clock: fixedClock(nowThursday), RequireAuth: passThrough, S2SToken: "s2s-secret"})
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v1/realname/verify"},
		{http.MethodGet, "/v1/realname/status"},
	} {
		code, env := post(t, p, tc.path, "", "")
		if tc.method == http.MethodGet {
			code, env = get(t, p, tc.path, "")
		}
		if code != http.StatusUnauthorized || env.Error == nil ||
			env.Error.Code != aggregation.CodeUnauthenticated {
			t.Fatalf("%s %s: %d %+v, want 401/%s", tc.method, tc.path, code, env.Error,
				aggregation.CodeUnauthenticated)
		}
	}
}

func TestReloadFallbacksSwapsChain(t *testing.T) {
	p := newProvider(scriptedVerdicts())
	before := p.Chain()
	if len(before) != 1 || before[0] != DefaultName {
		t.Fatalf("初始链 = %v", before)
	}
	p.ReloadFallbacks([]router.RealNameProvider{stubFallback{verdict: Verdict{State: stateVerified, AgeBand: BandAdult}}})
	if chain := p.Chain(); len(chain) != 2 || chain[0] != DefaultName || chain[1] != "stub-fallback" {
		t.Fatalf("热重载后链 = %v", chain)
	}
	p.ReloadFallbacks(nil)
	if got := p.Chain(); len(got) != 1 || got[0] != DefaultName {
		t.Fatalf("清空后链 = %v", got)
	}
}

func TestCloudCoreHealthCheckFollowsCloud(t *testing.T) {
	if newProvider(nil).core.HealthCheck() {
		t.Fatal("未配 cloud 应不健康")
	}
	if !newProvider(scriptedVerdicts()).core.HealthCheck() {
		t.Fatal("已配 cloud 应健康")
	}
}
