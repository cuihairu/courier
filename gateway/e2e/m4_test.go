// Batch 9 (M4) gateway-level acceptance: assistant lookup Q&A — a hit returns the knowledge entry as an as-is snapshot, a miss
// guides to a human agent via suggestTransfer; the handoff chain end to end: assistant miss -> file a support ticket ->
// agent reply (REPLIED) -> visible in the player detail (reusing the M2 chain).
// Assembly is isomorphic to cmd/gateway/main.go (account + croupier + sage).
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
	"github.com/cuihairu/courier/gateway/providers/croupier"
	"github.com/cuihairu/courier/gateway/providers/sage"
	"github.com/cuihairu/courier/gateway/routing"
)

// m4Harness is the M4 assembly: sage (assistant) + croupier (support) + account.
type m4Harness struct {
	srv      *httptest.Server
	sage     *sage.AssistantProvider
	croupier *croupier.SupportProvider
}

func newM4Harness(t *testing.T) *m4Harness {
	t.Helper()
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())
	croupierP := croupier.New(croupier.Options{RequireAuth: reqAuth})
	sageP := sage.New(sage.Options{RequireAuth: reqAuth})
	for _, h := range []providers.Handler{acc, croupierP, sageP} {
		if err := reg.Register(h); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
	cfg := providers.Config{
		providers.CapIdentity:  {Primary: account.DefaultName},
		providers.CapSupport:   {Primary: croupierP.Name()},
		providers.CapAssistant: {Primary: sageP.Name()},
	}
	chain := middleware.Chain(middleware.NewRateLimiter(120, 60))
	srv := httptest.NewServer(routing.New(reg, cfg, chain))
	t.Cleanup(srv.Close)
	return &m4Harness{srv: srv, sage: sageP, croupier: croupierP}
}

// login logs in as a guest to get a token (deviceId distinguishes clients).
func (h *m4Harness) login(t *testing.T, deviceId string) string {
	t.Helper()
	body := `{"deviceId":"` + deviceId + `","platform":"linux"}`
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/identity/guest", strings.NewReader(body))
	req.Header.Set("X-Courier-Game-Id", "game_demo")
	req.Header.Set("X-Courier-Env", "prod")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("guest login: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("guest login: status=%d body=%s", resp.StatusCode, b)
	}
	var out struct {
		Data struct {
			AccessToken string `json:"accessToken"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &out); err != nil || out.Data.AccessToken == "" {
		t.Fatalf("login decode: err=%v body=%s", err, b)
	}
	return out.Data.AccessToken
}

// m4Do sends a JSON request with Bearer + scope.
func (h *m4Harness) m4Do(t *testing.T, token, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	req.Header.Set("X-Courier-Game-Id", "game_demo")
	req.Header.Set("X-Courier-Env", "prod")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestM4AssistantQueryHitAndMiss(t *testing.T) {
	h := newM4Harness(t)
	token := h.login(t, "m4-device-1")

	// Register a knowledge entry on the admin plane (operational registration; contract: sage ships its own knowledge base).
	h.sage.AddEntry("怎么找回账号", "在登录页点击『忘记密码』,按提示验证即可。", []string{"找回", "账号"})

	// hit: matched=true + the answer as-is + suggestTransfer=false.
	code, body := h.m4Do(t, token, http.MethodPost, "/v1/assistant/query", `{"text":"账号怎么找回"}`)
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
		t.Fatalf("decode: %v", err)
	}
	if !hit.Data.Matched || hit.Data.SuggestTransfer {
		t.Fatalf("hit flags = %s", body)
	}
	if hit.Data.Answer.Question != "怎么找回账号" ||
		hit.Data.Answer.Answer != "在登录页点击『忘记密码』,按提示验证即可。" {
		t.Fatalf("answer 非原样快照: %s", body)
	}
	if !strings.HasPrefix(hit.Data.Answer.ID, "faq_") {
		t.Fatalf("id 前缀: %s", body)
	}

	// miss: 200 + matched=false + suggestTransfer=true (not an error).
	code, body = h.m4Do(t, token, http.MethodPost, "/v1/assistant/query", `{"text":"如何下载游戏"}`)
	if code != http.StatusOK {
		t.Fatalf("miss: %d %s", code, body)
	}
	if !strings.Contains(body, `"matched":false`) || !strings.Contains(body, `"suggestTransfer":true`) {
		t.Fatalf("miss flags = %s", body)
	}

	// validation: empty text -> 400 COMMON_INVALID_ARGUMENT (the contract adds no new error code).
	code, body = h.m4Do(t, token, http.MethodPost, "/v1/assistant/query", `{"text":"   "}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "COMMON_INVALID_ARGUMENT") {
		t.Fatalf("empty text: %d %s", code, body)
	}

	// hit rate is statable (admin plane): 2 valid queries, 1 hit.
	queries, hits := h.sage.QueryStats()
	if queries != 2 || hits != 1 {
		t.Fatalf("stats = %d/%d, want 2/1", queries, hits)
	}
}

func TestM4AssistantTransferToHuman(t *testing.T) {
	h := newM4Harness(t)
	token := h.login(t, "m4-device-2")

	// miss -> suggestTransfer -> the client files a ticket through the support domain (the human handoff reuses the M2 chain).
	_, body := h.m4Do(t, token, http.MethodPost, "/v1/assistant/query", `{"text":"充值没到账"}`)
	if !strings.Contains(body, `"suggestTransfer":true`) {
		t.Fatalf("应引导转人工: %s", body)
	}

	code, body := h.m4Do(t, token, http.MethodPost, "/v1/support/tickets",
		`{"title":"[助手转人工] 充值没到账","body":"助手未命中;玩家问题:充值没到账"}`)
	if code != http.StatusOK {
		t.Fatalf("create ticket: %d %s", code, body)
	}
	var created struct {
		Data struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil || created.Data.ID == "" {
		t.Fatalf("ticket decode: err=%v body=%s", err, body)
	}
	ticketID := created.Data.ID
	if created.Data.Status != "OPEN" {
		t.Fatalf("new ticket status = %s", body)
	}

	// agent side (croupier admin plane) replies -> REPLIED + support.ticket_replied broadcast (M2 chain).
	if err := h.croupier.AgentReply(ticketID, "您好,已为您补发,请查收。"); err != nil {
		t.Fatalf("agent reply: %v", err)
	}

	// visible in the player detail: status REPLIED + the agent message listed (the handoff chain end to end).
	code, body = h.m4Do(t, token, http.MethodGet, "/v1/support/tickets/"+ticketID, "")
	if code != http.StatusOK {
		t.Fatalf("detail: %d %s", code, body)
	}
	if !strings.Contains(body, `"status":"REPLIED"`) ||
		!strings.Contains(body, "已为您补发") {
		t.Fatalf("detail = %s", body)
	}
}
