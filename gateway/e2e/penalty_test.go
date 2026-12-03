// support.md v1.1 "reports and penalty appeals" (F45) acceptance: report acceptance, the read-only penalty projection (pagination/reverse order),
// the appeal singleton semantics and no ownership leak, and the projection source failing closed. The projection source is a deterministic fake (production
// main.go ships no fake risk-control data; penalty adjudication and enforcement live entirely on the admin plane).
package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/providers/account"
	"github.com/cuihairu/courier/gateway/providers/croupier"
	"github.com/cuihairu/courier/gateway/routing"
)

// fakePenaltyStore is a deterministic projection source: preset penalties + appeal singleton bookkeeping.
type fakePenaltyStore struct {
	issued   map[string][]croupier.PenaltyItem
	appealed map[string]bool
}

// seed presets a penalty for an owner (test account ids come from login; look them back up by device after login).
func (s *fakePenaltyStore) seed(owner string, items ...croupier.PenaltyItem) {
	s.issued[owner] = items
}

func (s *fakePenaltyStore) List(owner string) []croupier.PenaltyItem {
	return s.issued[owner]
}

func (s *fakePenaltyStore) Get(owner, penaltyID string) (croupier.PenaltyItem, bool) {
	for _, it := range s.issued[owner] {
		if it.ID == penaltyID {
			return it, true
		}
	}
	return croupier.PenaltyItem{}, false
}

func (s *fakePenaltyStore) Appeal(owner, penaltyID string) (croupier.PenaltyItem, error) {
	items := s.issued[owner]
	for i, it := range items {
		if it.ID != penaltyID {
			continue
		}
		if s.appealed[penaltyID] {
			return croupier.PenaltyItem{}, croupier.ErrAppealExists
		}
		s.appealed[penaltyID] = true
		appeal := croupier.AppealItem{State: "PENDING", SubmittedAt: time.Now()}
		items[i].Appeal = &appeal
		return items[i], nil
	}
	return croupier.PenaltyItem{}, nil
}

type penaltyHarness struct {
	srv *httptest.Server
	acc *account.AccountProvider
}

func newPenaltyHarness(t *testing.T, store croupier.PenaltyStore) *penaltyHarness {
	t.Helper()
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())
	cp := croupier.New(croupier.Options{
		RequireAuth:  reqAuth,
		PenaltyStore: store,
	})
	if err := reg.Register(acc); err != nil {
		t.Fatalf("register account: %v", err)
	}
	if err := reg.Register(cp); err != nil {
		t.Fatalf("register croupier: %v", err)
	}
	cfg := providers.Config{
		providers.CapIdentity: {Primary: account.DefaultName},
		providers.CapSupport:  {Primary: croupier.DefaultName},
	}
	chain := middleware.Chain(middleware.NewRateLimiter(1000, 1000))
	srv := httptest.NewServer(routing.New(reg, cfg, chain))
	t.Cleanup(srv.Close)
	return &penaltyHarness{srv: srv, acc: acc}
}

// accountID looks the account id back up from an access token (to preset penalty data by owner).
func (h *penaltyHarness) accountID(t *testing.T, token string) string {
	t.Helper()
	sess, ok := h.acc.Store().SessionByAccessToken(context.Background(), token)
	if !ok {
		t.Fatalf("session not found for token")
	}
	return sess.AccountID
}

// guestToken logs in as a guest to get a token (a different deviceID = a different account).
func (h *penaltyHarness) guestToken(t *testing.T, deviceID string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/identity/guest",
		strings.NewReader(`{"deviceId":"`+deviceID+`"}`))
	h.scope(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("guest: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Data struct {
			AccessToken string `json:"accessToken"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("guest decode: %v", err)
	}
	if resp.StatusCode != http.StatusOK || out.Data.AccessToken == "" {
		t.Fatalf("guest status=%d", resp.StatusCode)
	}
	return out.Data.AccessToken
}

func (h *penaltyHarness) scope(r *http.Request) {
	r.Header.Set("X-Courier-Game-Id", "game_demo")
	r.Header.Set("X-Courier-Env", "prod")
}

// call sends a request with scope and an optional Bearer, returning status code and response body.
func (h *penaltyHarness) call(t *testing.T, method, path, body, bearer string) (int, string) {
	t.Helper()
	rd := strings.NewReader(body)
	req, _ := http.NewRequest(method, h.srv.URL+path, rd)
	h.scope(req)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读响应: %v", err)
	}
	return resp.StatusCode, string(raw)
}

// TestReportAndAppeal_V11: report acceptance + penalty projection + appeal singleton + no ownership leak.
func TestReportAndAppeal_V11(t *testing.T) {
	store := &fakePenaltyStore{issued: map[string][]croupier.PenaltyItem{}, appealed: map[string]bool{}}
	h := newPenaltyHarness(t, store)
	tok := h.guestToken(t, "pen-dev-1")
	store.seed(h.accountID(t, tok),
		croupier.PenaltyItem{ID: "pen_1", Type: "MUTE", Reason: "禁言 7 天", State: "ACTIVE",
			IssuedAt: time.Now().Add(-2 * time.Hour)},
		croupier.PenaltyItem{ID: "pen_2", Type: "SUSPENSION", Reason: "停权 30 天", State: "ACTIVE",
			IssuedAt: time.Now().Add(-1 * time.Hour)},
	)

	// 1) report accepted: returns an rpt_ id, the id only (no progress feedback).
	st, body := h.call(t, http.MethodPost, "/v1/support/reports",
		`{"targetType":"PLAYER","targetId":"acc_evil","reason":"CHEATING","detail":"自瞄"}`, tok)
	if st != http.StatusOK {
		t.Fatalf("report status=%d body=%s", st, body)
	}
	var rep struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(mustEnv(t, body).Data, &rep); err != nil {
		t.Fatalf("report decode: %v", err)
	}
	if !strings.HasPrefix(rep.ID, "rpt_") {
		t.Fatalf("report id = %s", rep.ID)
	}

	// 2) my penalties list: issuedAt descending (pen_2 first).
	st, body = h.call(t, http.MethodGet, "/v1/support/penalties?limit=10", "", tok)
	if st != http.StatusOK {
		t.Fatalf("list status=%d body=%s", st, body)
	}
	var page struct {
		Items []struct {
			ID     string `json:"id"`
			Type   string `json:"type"`
			State  string `json:"state"`
			Reason string `json:"reason"`
		} `json:"items"`
	}
	if err := json.Unmarshal(mustEnv(t, body).Data, &page); err != nil {
		t.Fatalf("list decode: %v", err)
	}
	if len(page.Items) != 2 || page.Items[0].ID != "pen_2" || page.Items[1].ID != "pen_1" {
		t.Fatalf("list order = %+v", page.Items)
	}

	// 3) pagination: limit=1 -> first item + nextCursor.
	st, body = h.call(t, http.MethodGet, "/v1/support/penalties?limit=1", "", tok)
	if st != http.StatusOK {
		t.Fatalf("page1 status=%d", st)
	}
	var p1 struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		NextCursor string `json:"nextCursor"`
	}
	if err := json.Unmarshal(mustEnv(t, body).Data, &p1); err != nil {
		t.Fatalf("page1 decode: %v", err)
	}
	if len(p1.Items) != 1 || p1.Items[0].ID != "pen_2" || p1.NextCursor == "" {
		t.Fatalf("page1 = %+v", p1)
	}

	// 4) detail includes appeal status: no appeal first -> submit -> PENDING; a repeat -> 409 SUPPORT_APPEAL_EXISTS.
	st, body = h.call(t, http.MethodGet, "/v1/support/penalties/pen_1", "", tok)
	if st != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", st, body)
	}
	var det struct {
		ID     string `json:"id"`
		Appeal *struct {
			State string `json:"state"`
		} `json:"appeal"`
	}
	if err := json.Unmarshal(mustEnv(t, body).Data, &det); err != nil {
		t.Fatalf("detail decode: %v", err)
	}
	if det.ID != "pen_1" || det.Appeal != nil {
		t.Fatalf("detail = %+v", det)
	}
	st, body = h.call(t, http.MethodPost, "/v1/support/penalties/pen_1/appeal", "", tok)
	if st != http.StatusOK {
		t.Fatalf("appeal status=%d body=%s", st, body)
	}
	var appealed struct {
		Appeal struct {
			State       string `json:"state"`
			SubmittedAt string `json:"submittedAt"`
		} `json:"appeal"`
	}
	if err := json.Unmarshal(mustEnv(t, body).Data, &appealed); err != nil {
		t.Fatalf("appeal decode: %v", err)
	}
	if appealed.Appeal.State != "PENDING" || appealed.Appeal.SubmittedAt == "" {
		t.Fatalf("appeal = %+v", appealed)
	}
	st, body = h.call(t, http.MethodPost, "/v1/support/penalties/pen_1/appeal", "", tok)
	if st != http.StatusConflict || !strings.Contains(body, "SUPPORT_APPEAL_EXISTS") ||
		!strings.Contains(body, `"retryable":false`) {
		t.Fatalf("重复申诉: status=%d body=%s", st, body)
	}

	// 5) missing / someone else's penalty: 404 SUPPORT_PENALTY_NOT_FOUND (no existence leak).
	st, body = h.call(t, http.MethodGet, "/v1/support/penalties/pen_nope", "", tok)
	if st != http.StatusNotFound || !strings.Contains(body, "SUPPORT_PENALTY_NOT_FOUND") {
		t.Fatalf("不存在: status=%d body=%s", st, body)
	}
	st, body = h.call(t, http.MethodGet, "/v1/support/penalties/pen_1", "",
		h.guestToken(t, "pen-dev-2"))
	if st != http.StatusNotFound || !strings.Contains(body, "SUPPORT_PENALTY_NOT_FOUND") {
		t.Fatalf("他人处罚: status=%d body=%s", st, body)
	}

	// 6) argument validation: targetType / reason / targetId / detail out of range -> 400.
	for _, tc := range []struct{ name, body string }{
		{"targetType", `{"targetType":"GUILD","targetId":"x","reason":"SPAM"}`},
		{"reason", `{"targetType":"PLAYER","targetId":"x","reason":"HACK"}`},
		{"targetId", `{"targetType":"PLAYER","targetId":"","reason":"SPAM"}`},
		{"detail", `{"targetType":"PLAYER","targetId":"x","reason":"SPAM","detail":"` +
			strings.Repeat("d", 1001) + `"}`},
	} {
		st, body = h.call(t, http.MethodPost, "/v1/support/reports", tc.body, tok)
		if st != http.StatusBadRequest || !strings.Contains(body, "COMMON_INVALID_ARGUMENT") {
			t.Fatalf("%s: status=%d body=%s", tc.name, st, body)
		}
	}
}

// TestPenaltyStoreMissing_V11: projection source unconfigured -> penalties/appeals fail closed with 501, reporting unaffected.
func TestPenaltyStoreMissing_V11(t *testing.T) {
	h := newPenaltyHarness(t, nil)
	tok := h.guestToken(t, "pen-dev-3")

	// reporting does not depend on the projection source: accepted normally.
	st, body := h.call(t, http.MethodPost, "/v1/support/reports",
		`{"targetType":"TICKET","targetId":"tkt_x","reason":"ABUSE"}`, tok)
	if st != http.StatusOK {
		t.Fatalf("report status=%d body=%s", st, body)
	}

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/support/penalties"},
		{http.MethodGet, "/v1/support/penalties/pen_1"},
		{http.MethodPost, "/v1/support/penalties/pen_1/appeal"},
	} {
		st, body = h.call(t, tc.method, tc.path, "", tok)
		if st != http.StatusNotImplemented || !strings.Contains(body, "COMMON_CAPABILITY_DISABLED") ||
			!strings.Contains(body, `"retryable":false`) {
			t.Fatalf("%s %s: status=%d body=%s", tc.method, tc.path, st, body)
		}
	}
}
