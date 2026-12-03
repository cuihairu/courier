// Batch 68: push domain second-implementation conformance e2e (isomorphic to the batch 18 identity / 64 realname / 67 player precedents):
// the same wire scenarios run once against chirp (fan-out push) and once against chirp-alt (shared ring log + cursor pull), with
// identical assertions — "the push channel provider is swappable" has behavioural proof, not just a frozen interface.
// The implementations' divergent faces (independently buffered channel vs ring-log eviction) are not asserted in this file;
// their unit tests carry them (chirp_test.go carried by e2e/m2 / providers/chirpalt).
package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/providers/account"
	"github.com/cuihairu/courier/gateway/providers/chirp"
	"github.com/cuihairu/courier/gateway/providers/chirpalt"
	"github.com/cuihairu/courier/gateway/providers/croupier"
	"github.com/cuihairu/courier/gateway/providers/herald"
	"github.com/cuihairu/courier/gateway/routing"
)

// messagesHarness assembles account + herald + croupier + one push implementation
// (through the routes, isomorphic to main; the domain providers' Notify hooks point at that implementation's publish port).
type messagesHarness struct {
	srv      *httptest.Server
	announce *herald.AnnouncementProvider
	croupier *croupier.SupportProvider
}

func newMessagesHarness(t *testing.T, useAlt bool) *messagesHarness {
	t.Helper()
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())

	var messageP providers.Handler
	var publish func(eventType string, data any)
	if useAlt {
		alt := chirpalt.New(chirpalt.Options{RequireAuth: reqAuth})
		messageP = alt
		publish = alt.Publish
	} else {
		chirpP := chirp.New(chirp.Options{RequireAuth: reqAuth})
		messageP = chirpP
		publish = chirpP.Hub().Publish
	}
	if err := reg.Register(messageP); err != nil {
		t.Fatalf("register message provider: %v", err)
	}
	heraldP := herald.New(herald.Options{RequireAuth: reqAuth, Notify: publish})
	croupierP := croupier.New(croupier.Options{RequireAuth: reqAuth, Notify: publish})
	for _, h := range []providers.Handler{acc, heraldP, croupierP} {
		if err := reg.Register(h); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
	cfg := providers.Config{
		providers.CapIdentity:      {Primary: account.DefaultName},
		providers.CapAnnouncements: {Primary: herald.DefaultName},
		providers.CapSupport:       {Primary: croupier.DefaultName},
		providers.CapMessages:      {Primary: messageP.Name()},
	}
	chain := middleware.Chain(middleware.NewRateLimiter(120, 60))
	srv := httptest.NewServer(routing.New(reg, cfg, chain))
	t.Cleanup(srv.Close)
	return &messagesHarness{srv: srv, announce: heraldP, croupier: croupierP}
}

func (h *messagesHarness) scopeHeaders(r *http.Request) {
	r.Header.Set("X-Courier-Game-Id", "game_demo")
	r.Header.Set("X-Courier-Env", "prod")
}

func (h *messagesHarness) login(t *testing.T) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/identity/guest",
		strings.NewReader(`{"deviceId":"messages-e2e","platform":"linux"}`))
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

// msgEvent is a single SSE event (parsed from a frame).
type msgEvent struct {
	ID   int
	Type string
	Data string
}

// openStream opens the SSE stream; returns an event channel (the opening `: connected` already consumed).
func (h *messagesHarness) openStream(t *testing.T, token string) (<-chan msgEvent, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.srv.URL+"/v1/messages/stream", nil)
	h.scopeHeaders(req)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		t.Fatalf("stream status = %d, body = %s", resp.StatusCode, body)
	}
	events := make(chan msgEvent, 16)
	go func() {
		defer close(events)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		var cur msgEvent
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case line == "":
				if cur.Type != "" {
					events <- cur
				}
				cur = msgEvent{}
			case strings.HasPrefix(line, "id: "):
				cur.ID, _ = strconv.Atoi(strings.TrimPrefix(line, "id: "))
			case strings.HasPrefix(line, "event: "):
				cur.Type = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.Data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return events, cancel
}

// awaitMsgEvent waits for an event of the given type (5s cap, contract acceptance "received within 5s"); asserts ids increase monotonically.
func awaitMsgEvent(t *testing.T, events <-chan msgEvent, lastID int, typ string) msgEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("stream closed waiting %s", typ)
			}
			if ev.Type != typ {
				continue
			}
			if ev.ID <= lastID {
				t.Fatalf("id = %d, want > %d(连接内单调)", ev.ID, lastID)
			}
			return ev
		case <-deadline:
			t.Fatalf("超时未收到 %s(5s)", typ)
		}
	}
}

func (h *messagesHarness) post(t *testing.T, path, body, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+path, strings.NewReader(body))
	h.scopeHeaders(req)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// runMessagesContract is the push channel contract chain: auth (anonymous 401) -> shape (POST 400 /
// unknown path 404) -> subscription opening -> domain events delivered via Notify (announcements, ticket replies) -> monotonic ids.
func runMessagesContract(t *testing.T, h *messagesHarness) {
	t.Helper()
	token := h.login(t)

	// anonymous -> 401 COMMON_UNAUTHENTICATED (contract messages.md).
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/messages/stream", nil)
	h.scopeHeaders(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("anon stream: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "COMMON_UNAUTHENTICATED") {
		t.Fatalf("anon = %d %s, want 401 COMMON_UNAUTHENTICATED", resp.StatusCode, body)
	}

	// shape: non-GET -> 400; unknown path -> 404.
	if code, _ := h.post(t, "/v1/messages/stream", "", token); code != http.StatusBadRequest {
		t.Fatalf("POST stream = %d, want 400", code)
	}
	req2, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/messages/other", nil)
	h.scopeHeaders(req2)
	req2.Header.Set("Authorization", "Bearer "+token)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("GET other: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("GET other = %d, want 404", resp2.StatusCode)
	}

	// subscription established + domain events delivered.
	events, cancel := h.openStream(t, token)
	defer cancel()

	a, err := h.announce.Publish("版本 1.2 已发布", "新增公会战玩法", "INFO", nil, nil, nil, "", "")
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	ev := awaitMsgEvent(t, events, 0, "announcement.published")
	var data struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(ev.Data), &data); err != nil || data.ID != a.ID || data.Title != "版本 1.2 已发布" {
		t.Fatalf("announcement event data = %+v (%s)", data, ev.Data)
	}

	// ticket reply event (via croupier.Notify -> the same publish port).
	status, bodyStr := h.post(t, "/v1/support/tickets",
		`{"title":"充值未到账","body":"订单 123 未发货","category":"PAYMENT"}`, token)
	if status != http.StatusOK {
		t.Fatalf("create ticket = %d %s", status, bodyStr)
	}
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(bodyStr), &created); err != nil {
		t.Fatalf("create decode: %v", err)
	}
	if err := h.croupier.AgentReply(created.Data.ID, "已补发,请重新登录查收"); err != nil {
		t.Fatalf("agent reply: %v", err)
	}
	ev = awaitMsgEvent(t, events, ev.ID, "support.ticket_replied")
	var reply struct {
		TicketID string `json:"ticketId"`
	}
	if err := json.Unmarshal([]byte(ev.Data), &reply); err != nil || reply.TicketID != created.Data.ID {
		t.Fatalf("reply event data = %+v (%s)", reply, ev.Data)
	}
}

// TestMessagesContractConformance: two implementations x one contract, identical assertions.
func TestMessagesContractConformance(t *testing.T) {
	for _, impl := range []struct {
		name   string
		useAlt bool
	}{
		{"chirp", false},
		{"chirp-alt", true},
	} {
		t.Run(impl.name, func(t *testing.T) {
			runMessagesContract(t, newMessagesHarness(t, impl.useAlt))
		})
	}
}
