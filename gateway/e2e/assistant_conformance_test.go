// Batch 70: assistant domain second-implementation conformance e2e (isomorphic to the batch 18/64/67/68/69 precedents):
// the same wire scenarios run once each against sage (normalizes at read time: repeated ToLower/Trim per entry per query)
// and sage-alt (precomputes at write time: normalized once on AddEntry, zero repeated work on queries), with identical assertions —
// "the assistant provider is swappable" has behavioural proof, not just a frozen interface. The two implementations'
// divergent faces are not asserted in this file; their unit tests carry them (sage in e2e/m4 /
// providers/sagealt).
package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/providers/account"
	"github.com/cuihairu/courier/gateway/providers/sage"
	"github.com/cuihairu/courier/gateway/providers/sagealt"
	"github.com/cuihairu/courier/gateway/routing"
)

// assistantHarness assembles account + one assistant implementation (through the routes, isomorphic to main).
type assistantHarness struct {
	srv     *httptest.Server
	sage    *sage.AssistantProvider
	sageAlt *sagealt.AssistantProvider
}

func newAssistantHarness(t *testing.T, useAlt bool) *assistantHarness {
	t.Helper()
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())

	var aP providers.Handler
	var sageP *sage.AssistantProvider
	var sageAltP *sagealt.AssistantProvider
	if useAlt {
		sageAltP = sagealt.New(sagealt.Options{RequireAuth: reqAuth})
		aP = sageAltP
	} else {
		sageP = sage.New(sage.Options{RequireAuth: reqAuth})
		aP = sageP
	}
	if err := reg.Register(aP); err != nil {
		t.Fatalf("register assistant provider: %v", err)
	}
	if err := reg.Register(acc); err != nil {
		t.Fatalf("register acc: %v", err)
	}
	cfg := providers.Config{
		providers.CapIdentity:  {Primary: account.DefaultName},
		providers.CapAssistant: {Primary: aP.Name()},
	}
	chain := middleware.Chain(middleware.NewRateLimiter(120, 60))
	srv := httptest.NewServer(routing.New(reg, cfg, chain))
	t.Cleanup(srv.Close)
	return &assistantHarness{srv: srv, sage: sageP, sageAlt: sageAltP}
}

func (h *assistantHarness) scopeHeaders(r *http.Request) {
	r.Header.Set("X-Courier-Game-Id", "game_demo")
	r.Header.Set("X-Courier-Env", "prod")
}

func (h *assistantHarness) login(t *testing.T) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/identity/guest",
		strings.NewReader(`{"deviceId":"assistant-e2e","platform":"linux"}`))
	h.scopeHeaders(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("guest login: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Data struct {
			AccessToken string `json:"accessToken"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Data.AccessToken == "" {
		t.Fatalf("login decode: status=%d err=%v", resp.StatusCode, err)
	}
	return out.Data.AccessToken
}

// addEntry registers a knowledge entry on the admin plane (same signature for both implementations).
func (h *assistantHarness) addEntry(t *testing.T, useAlt bool, question, answer string, keywords []string) {
	t.Helper()
	if useAlt {
		h.sageAlt.AddEntry(question, answer, keywords)
		return
	}
	h.sage.AddEntry(question, answer, keywords)
}

// stats reports admin-plane lookup volume / hit rate (same semantics for both implementations).
func (h *assistantHarness) stats(t *testing.T, useAlt bool) (queries, hits int64) {
	t.Helper()
	if useAlt {
		return h.sageAlt.QueryStats()
	}
	return h.sage.QueryStats()
}

func (h *assistantHarness) do(t *testing.T, token, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	h.scopeHeaders(req)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// runAssistantContract is the assistant contract chain: auth -> route shape -> hit snapshot -> miss
// guidance -> scoring weights -> validation -> trimming -> case-insensitivity -> stats.
func runAssistantContract(t *testing.T, h *assistantHarness, useAlt bool) {
	t.Helper()
	token := h.login(t)

	// anonymous -> 401 COMMON_UNAUTHENTICATED (contract assistant.md).
	if code, body := h.do(t, "", http.MethodPost, "/v1/assistant/query", `{"text":"q"}`); code != http.StatusUnauthorized ||
		!strings.Contains(body, "COMMON_UNAUTHENTICATED") {
		t.Fatalf("anon = %d %s, want 401 COMMON_UNAUTHENTICATED", code, body)
	}
	// route shape: GET query -> 404; unknown path -> 404.
	if code, _ := h.do(t, token, http.MethodGet, "/v1/assistant/query", ""); code != http.StatusNotFound {
		t.Fatalf("GET query = %d, want 404", code)
	}
	if code, _ := h.do(t, token, http.MethodPost, "/v1/assistant/chat", `{"text":"q"}`); code != http.StatusNotFound {
		t.Fatalf("unknown path = %d, want 404", code)
	}

	// empty store -> miss (200, not an error).
	if code, body := h.do(t, token, http.MethodPost, "/v1/assistant/query", `{"text":"任意问题"}`); code != http.StatusOK ||
		!strings.Contains(body, `"matched":false`) {
		t.Fatalf("empty KB = %d %s", code, body)
	}

	// register: mixed case / leading-trailing whitespace (divergent faces behave equivalently: both implementations fold).
	h.addEntry(t, useAlt, "  How To Refund  ", " CLICK OK Button ", []string{" REFUND ", ""})
	h.addEntry(t, useAlt, "活动怎么参加", "见公告", []string{"活动"})
	h.addEntry(t, useAlt, "充值比例", "活动期间双倍", nil)

	// hit: matched=true + the answer as an as-is snapshot + suggestTransfer=false.
	code, body := h.do(t, token, http.MethodPost, "/v1/assistant/query", `{"text":"how to refund"}`)
	if code != http.StatusOK {
		t.Fatalf("hit: %d %s", code, body)
	}
	var hit struct {
		Data struct {
			Matched bool `json:"matched"`
			Answer  struct {
				ID       string `json:"id"`
				Question string `json:"question"`
				Answer   string `json:"answer"`
			} `json:"answer"`
			SuggestTransfer bool `json:"suggestTransfer"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &hit); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}
	if !hit.Data.Matched || hit.Data.SuggestTransfer {
		t.Fatalf("hit flags = %s", body)
	}
	// as-is snapshot: the wire returns the text exactly as registered (including case and leading/trailing whitespace), no rewriting.
	if hit.Data.Answer.Question != "  How To Refund  " ||
		hit.Data.Answer.Answer != " CLICK OK Button " {
		t.Fatalf("answer 非原样快照: %s", body)
	}
	if !strings.HasPrefix(hit.Data.Answer.ID, "faq_") {
		t.Fatalf("id 前缀: %s", body)
	}

	// scoring weights: a question hit (3) outranks an answer hit (1).
	_, body = h.do(t, token, http.MethodPost, "/v1/assistant/query", `{"text":"活动"}`)
	if !strings.Contains(body, `"question":"活动怎么参加"`) {
		t.Fatalf("应命中问题条目(高分): %s", body)
	}

	// miss: 200 + matched=false + suggestTransfer=true, with no answer.
	code, body = h.do(t, token, http.MethodPost, "/v1/assistant/query", `{"text":"如何下载游戏"}`)
	if code != http.StatusOK || !strings.Contains(body, `"matched":false`) ||
		!strings.Contains(body, `"suggestTransfer":true`) || strings.Contains(body, `"answer"`) {
		t.Fatalf("miss = %d %s", code, body)
	}

	// validation: empty / all whitespace / over 500 chars / non-JSON -> 400 COMMON_INVALID_ARGUMENT.
	for _, bad := range []string{`{"text":""}`, `{"text":"   "}`,
		`{"text":"` + strings.Repeat("字", 501) + `"}`, `oops`} {
		if code, body := h.do(t, token, http.MethodPost, "/v1/assistant/query", bad); code != http.StatusBadRequest ||
			!strings.Contains(body, "COMMON_INVALID_ARGUMENT") {
			t.Fatalf("bad %s = %d %s", bad, code, body)
		}
	}
	// leading/trailing whitespace trimmed + the 500-char boundary is legal.
	if code, body := h.do(t, token, http.MethodPost, "/v1/assistant/query", `{"text":"  活动  "}`); code != http.StatusOK ||
		!strings.Contains(body, `"matched":true`) {
		t.Fatalf("trim = %d %s", code, body)
	}
	if code, _ := h.do(t, token, http.MethodPost, "/v1/assistant/query",
		`{"text":"`+strings.Repeat("字", 500)+`"}`); code != http.StatusOK {
		t.Fatalf("500 字应合法: %d", code)
	}

	// stats: 6 valid queries (empty store / how to refund / activity / how to download the game /
	// trimmed activity / 500 chars), 3 hits; the 4 bad-argument calls do not count, 401/404 never reach lookup.
	queries, hits := h.stats(t, useAlt)
	if queries != 6 || hits != 3 {
		t.Fatalf("stats = %d/%d, want 6/3", queries, hits)
	}
}

// TestAssistantContractConformance: two implementations x one contract, identical assertions.
func TestAssistantContractConformance(t *testing.T) {
	for _, impl := range []struct {
		name   string
		useAlt bool
	}{
		{"sage", false},
		{"sage-alt", true},
	} {
		t.Run(impl.name, func(t *testing.T) {
			runAssistantContract(t, newAssistantHarness(t, impl.useAlt), impl.useAlt)
		})
	}
}
