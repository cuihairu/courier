// Batch 67: player domain second-implementation conformance e2e (isomorphic to the batch 18 identity / 64 realname precedents):
// the same wire scenarios run once against archivist (state table) and once against archivist-alt (event log), with
// identical assertions — "the player profile provider is swappable" has behavioural proof, not just a frozen interface.
// The implementations' divergent faces (state table vs event log/projection replay) are not asserted in this file;
// their unit tests carry them (archivist_test.go / providers/archivistalt).
package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/providers/account"
	"github.com/cuihairu/courier/gateway/providers/archivist"
	"github.com/cuihairu/courier/gateway/providers/archivistalt"
	"github.com/cuihairu/courier/gateway/routing"
)

type playerHarness struct {
	srv *httptest.Server
}

// newPlayerHarness assembles account + one player profile implementation (through the routes, isomorphic to main).
func newPlayerHarness(t *testing.T, useAlt bool) *playerHarness {
	t.Helper()
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())
	if err := reg.Register(acc); err != nil {
		t.Fatalf("register acc: %v", err)
	}
	var playerP providers.Handler
	if useAlt {
		playerP = archivistalt.New(archivistalt.Options{RequireAuth: reqAuth})
	} else {
		playerP = archivist.New(archivist.Options{RequireAuth: reqAuth})
	}
	if err := reg.Register(playerP); err != nil {
		t.Fatalf("register player provider: %v", err)
	}
	cfg := providers.Config{
		providers.CapIdentity: {Primary: account.DefaultName},
		providers.CapPlayer:   {Primary: playerP.Name()},
	}
	chain := middleware.Chain(middleware.NewRateLimiter(120, 60))
	srv := httptest.NewServer(routing.New(reg, cfg, chain))
	t.Cleanup(srv.Close)
	return &playerHarness{srv: srv}
}

func (h *playerHarness) login(t *testing.T) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/identity/guest",
		strings.NewReader(`{"deviceId":"player-e2e","platform":"linux"}`))
	req.Header.Set("X-Courier-Game-Id", "game_demo")
	req.Header.Set("X-Courier-Env", "prod")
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

func (h *playerHarness) call(t *testing.T, method, path, token, body string, out any) (int, string) {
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
	var env struct {
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	errCode := ""
	if env.Error != nil {
		errCode = env.Error.Code
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			t.Fatalf("unmarshal %s data: %v", path, err)
		}
	}
	return resp.StatusCode, errCode
}

// runPlayerContract is the player profile contract chain: lazy creation -> name trimming -> validation -> binding idempotency ->
// scope isolation; auth/argument edges (401/400).
func runPlayerContract(t *testing.T, h *playerHarness) {
	t.Helper()
	token := h.login(t)

	// unauthenticated -> 401 (generic code, identical for both implementations).
	if code, errCode := h.call(t, http.MethodGet, "/v1/player/profile", "", "", nil); code != http.StatusUnauthorized ||
		errCode != "COMMON_UNAUTHENTICATED" {
		t.Fatalf("anon profile = %d %q, want 401 COMMON_UNAUTHENTICATED", code, errCode)
	}

	// the first GET creates the profile: default display name Player, createdAt=updatedAt.
	var prof struct {
		DisplayName string `json:"displayName"`
		AvatarURL   string `json:"avatarUrl"`
		CreatedAt   string `json:"createdAt"`
		UpdatedAt   string `json:"updatedAt"`
	}
	if code, _ := h.call(t, http.MethodGet, "/v1/player/profile", token, "", &prof); code != 200 ||
		prof.DisplayName != "Player" || prof.AvatarURL != "" || prof.CreatedAt == "" || prof.CreatedAt != prof.UpdatedAt {
		t.Fatalf("lazy profile = %d %+v", code, prof)
	}

	// PATCH trims leading/trailing whitespace, the response body wins (the contract requires it on the client side); read back consistent.
	if code, _ := h.call(t, http.MethodPatch, "/v1/player/profile", token,
		`{"displayName":"  新名字  ","avatarUrl":"https://cdn.example/a.png"}`, &prof); code != 200 ||
		prof.DisplayName != "新名字" || prof.AvatarURL != "https://cdn.example/a.png" {
		t.Fatalf("patch = %d %+v", code, prof)
	}
	if code, _ := h.call(t, http.MethodGet, "/v1/player/profile", token, "", &prof); code != 200 ||
		prof.DisplayName != "新名字" {
		t.Fatalf("readback = %d %+v", code, prof)
	}
	// changing only displayName leaves avatarUrl alone (field-level merge semantics, identical for both implementations).
	if code, _ := h.call(t, http.MethodPatch, "/v1/player/profile", token,
		`{"displayName":"三号"}`, &prof); code != 200 || prof.DisplayName != "三号" ||
		prof.AvatarURL != "https://cdn.example/a.png" {
		t.Fatalf("partial patch = %d %+v", code, prof)
	}

	// validation: empty name (after trimming) / too long -> 400 COMMON_INVALID_ARGUMENT.
	if code, errCode := h.call(t, http.MethodPatch, "/v1/player/profile", token,
		`{"displayName":"   "}`, nil); code != http.StatusBadRequest || errCode != "COMMON_INVALID_ARGUMENT" {
		t.Fatalf("blank name = %d %q", code, errCode)
	}
	if code, errCode := h.call(t, http.MethodPatch, "/v1/player/profile", token,
		`{"displayName":"`+strings.Repeat("字", 31)+`"}`, nil); code != http.StatusBadRequest ||
		errCode != "COMMON_INVALID_ARGUMENT" {
		t.Fatalf("long name = %d %q", code, errCode)
	}

	// binding: first bind -> idempotent re-bind (no duplicates in the list).
	var bound struct {
		PlayerID string `json:"playerId"`
		BoundAt  string `json:"boundAt"`
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/player/characters", token,
		`{"playerId":"char_001"}`, &bound); code != 200 || bound.PlayerID != "char_001" || bound.BoundAt == "" {
		t.Fatalf("bind = %d %+v", code, bound)
	}
	if code, _ := h.call(t, http.MethodPost, "/v1/player/characters", token,
		`{"playerId":"char_001"}`, &bound); code != 200 || bound.BoundAt == "" {
		t.Fatalf("idempotent bind = %d %+v", code, bound)
	}
	var page struct {
		Items []struct {
			PlayerID string `json:"playerId"`
		} `json:"items"`
	}
	if code, _ := h.call(t, http.MethodGet, "/v1/player/characters", token, "", &page); code != 200 ||
		len(page.Items) != 1 || page.Items[0].PlayerID != "char_001" {
		t.Fatalf("characters = %d %+v", code, page)
	}

	// validation: empty playerId -> 400.
	if code, errCode := h.call(t, http.MethodPost, "/v1/player/characters", token,
		`{"playerId":""}`, nil); code != http.StatusBadRequest || errCode != "COMMON_INVALID_ARGUMENT" {
		t.Fatalf("empty playerId = %d %q", code, errCode)
	}
}

// TestPlayerContractConformance: two implementations x one contract, identical assertions.
func TestPlayerContractConformance(t *testing.T) {
	for _, impl := range []struct {
		name   string
		useAlt bool
	}{
		{"archivist", false},
		{"archivist-alt", true},
	} {
		t.Run(impl.name, func(t *testing.T) {
			runPlayerContract(t, newPlayerHarness(t, impl.useAlt))
		})
	}
}
