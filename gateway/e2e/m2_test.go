// Batch 6 (M2) gateway-level acceptance: operations publishes an announcement → delivered over SSE within 5s + history fetch available;
// push channel off → 501 degradation with history fetch as the fallback; ticket → agent reply → visible to the player in real time.
// Assembly is isomorphic to cmd/gateway/main.go (account + herald/croupier/chirp sharing session verification).
package e2e

import (
	"bufio"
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
	"github.com/cuihairu/courier/gateway/providers/chirp"
	"github.com/cuihairu/courier/gateway/providers/croupier"
	"github.com/cuihairu/courier/gateway/providers/herald"
	"github.com/cuihairu/courier/gateway/routing"
)

// harness is the full-chain assembly (with messagesEnabled=false the routing table has no messages).
type harness struct {
	srv      *httptest.Server
	announce *herald.AnnouncementProvider
	croupier *croupier.SupportProvider
}

func newHarness(t *testing.T, messagesEnabled bool) *harness {
	t.Helper()
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())
	chirpP := chirp.New(chirp.Options{RequireAuth: reqAuth, Heartbeat: 25 * time.Second})
	heraldP := herald.New(herald.Options{RequireAuth: reqAuth, Notify: chirpP.Hub().Publish})
	croupierP := croupier.New(croupier.Options{RequireAuth: reqAuth, Notify: chirpP.Hub().Publish})
	for _, h := range []providers.Handler{acc, heraldP, croupierP, chirpP} {
		if err := reg.Register(h); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
	cfg := providers.Config{
		providers.CapIdentity:      {Primary: account.DefaultName},
		providers.CapAnnouncements: {Primary: herald.DefaultName},
		providers.CapSupport:       {Primary: croupier.DefaultName},
	}
	if messagesEnabled {
		cfg[providers.CapMessages] = providers.CapabilityConfig{Primary: chirp.DefaultName}
	}
	chain := middleware.Chain(middleware.NewRateLimiter(120, 60))
	srv := httptest.NewServer(routing.New(reg, cfg, chain))
	t.Cleanup(srv.Close)
	return &harness{srv: srv, croupier: croupierP, announce: heraldP}
}

// login performs guest login for a token.
func (h *harness) login(t *testing.T) string {
	t.Helper()
	body := `{"deviceId":"e2e-dev","platform":"linux"}`
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/identity/guest", strings.NewReader(body))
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

func (h *harness) scopeHeaders(r *http.Request) {
	r.Header.Set("X-Courier-Game-Id", "game_demo")
	r.Header.Set("X-Courier-Env", "prod")
}

// sseEvent is one SSE event (parsed from the frame).
type sseEvent struct {
	Type string
	Data string
}

// openStream opens the SSE stream; returns the event channel (once the first frame is read the caller can confirm the subscription is established).
func (h *harness) openStream(t *testing.T, token string) (<-chan sseEvent, <-chan error, context.CancelFunc) {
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
		t.Fatalf("stream status = %d, body = %s", resp.StatusCode, body)
	}
	events := make(chan sseEvent, 16)
	errs := make(chan error, 1)
	go func() {
		defer close(events)
		defer close(errs)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		var cur sseEvent
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case line == "":
				if cur.Type != "" {
					events <- cur
				}
				cur = sseEvent{}
			case strings.HasPrefix(line, "event: "):
				cur.Type = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.Data = strings.TrimPrefix(line, "data: ")
			}
		}
		if err := scanner.Err(); err != nil {
			errs <- err
		}
	}()
	return events, errs, cancel
}

// awaitEvent waits for an event of the given type (5s cap, contract acceptance "received within 5s").
func awaitEvent(t *testing.T, events <-chan sseEvent, typ string) sseEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("stream closed waiting %s", typ)
			}
			if ev.Type == typ {
				return ev
			}
		case <-deadline:
			t.Fatalf("超时未收到 %s(5s)", typ)
		}
	}
}

// scopeGet sends an authenticated GET; returns the status code and body.
func (h *harness) scopeGet(t *testing.T, path, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
	h.scopeHeaders(req)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// M2 acceptance one: operations publishes an announcement → the player receives the push within 5s and can fetch history.
func TestAnnouncementPublished_PushesWithin5s_ThenPullHistory(t *testing.T) {
	h := newHarness(t, true)
	token := h.login(t)
	events, _, cancel := h.openStream(t, token)
	defer cancel()

	// operations-side publish (admin-plane entry). chirp handleStream registers the subscriber synchronously
	// before WriteHeader; openStream returning 200 means the subscription is established, no extra wait needed.
	a, err := h.announce.Publish("版本 1.2 已发布", "新增公会战玩法", "INFO", nil, nil, nil, "", "")
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	ev := awaitEvent(t, events, "announcement.published")
	var data struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(ev.Data), &data); err != nil {
		t.Fatalf("event data: %v (%s)", err, ev.Data)
	}
	if data.ID != a.ID || data.Title != "版本 1.2 已发布" {
		t.Fatalf("event data mismatch: %+v", data)
	}

	// fetch history (the channel is only an optimization; the list is authoritative).
	status, body := h.scopeGet(t, "/v1/announcements?limit=20", token)
	if status != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", status, body)
	}
	var page struct {
		Data struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
			NextCursor string `json:"nextCursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatalf("list decode: %v", err)
	}
	if len(page.Data.Items) == 0 || page.Data.Items[0].ID != a.ID {
		t.Fatalf("拉取列表未含已发布公告: %s", body)
	}
}

// M2 acceptance one (negative): push channel off → stream degrades to 501, announcement history fetch remains available as the fallback.
func TestMessagesDisabled_StreamDegrades_PullFallbackWorks(t *testing.T) {
	h := newHarness(t, false)
	token := h.login(t)

	// channel degradation: 501 COMMON_CAPABILITY_DISABLED (structured envelope).
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/messages/stream", nil)
	h.scopeHeaders(req)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request stream: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("stream status = %d, body = %s", resp.StatusCode, body)
	}
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Error.Code != "COMMON_CAPABILITY_DISABLED" {
		t.Fatalf("stream body = %s, err = %v", body, err)
	}

	// fetch fallback: the announcement list works as usual.
	status, pullBody := h.scopeGet(t, "/v1/announcements", token)
	if status != http.StatusOK {
		t.Fatalf("pull fallback status = %d, body = %s", status, pullBody)
	}
}

// M2 acceptance two: player files a ticket → agent replies → visible to the player in real time (SSE) + detail contains the reply.
func TestTicketCreated_AgentReply_LiveVisibleInStreamAndDetail(t *testing.T) {
	h := newHarness(t, true)
	token := h.login(t)
	events, _, cancel := h.openStream(t, token)
	defer cancel()

	// player files a ticket.
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/support/tickets",
		strings.NewReader(`{"title":"充值未到账","body":"订单 123 未发货","category":"PAYMENT"}`))
	h.scopeHeaders(req)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	var created struct {
		Data struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("create decode: %v", err)
	}
	resp.Body.Close()
	if created.Data.Status != "OPEN" {
		t.Fatalf("提单后应为 OPEN, got %s", created.Data.Status)
	}

	// agent reply (admin plane).
	if err := h.croupier.AgentReply(created.Data.ID, "已补发,请重新登录查收"); err != nil {
		t.Fatalf("agent reply: %v", err)
	}

	// the player receives the event in real time.
	ev := awaitEvent(t, events, "support.ticket_replied")
	var data struct {
		TicketID string `json:"ticketId"`
	}
	if err := json.Unmarshal([]byte(ev.Data), &data); err != nil || data.TicketID != created.Data.ID {
		t.Fatalf("reply event data = %s, err = %v", ev.Data, err)
	}

	// detail: status REPLIED + the agent message listed.
	status, body := h.scopeGet(t, "/v1/support/tickets/"+created.Data.ID, token)
	if status != http.StatusOK {
		t.Fatalf("detail status = %d, body = %s", status, body)
	}
	var detail struct {
		Data struct {
			Ticket struct {
				Status string `json:"status"`
			} `json:"ticket"`
			Messages []struct {
				SenderType string `json:"senderType"`
			} `json:"messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatalf("detail decode: %v", err)
	}
	if detail.Data.Ticket.Status != "REPLIED" {
		t.Fatalf("回复后应为 REPLIED, got %s", detail.Data.Ticket.Status)
	}
	last := detail.Data.Messages[len(detail.Data.Messages)-1]
	if last.SenderType != "AGENT" {
		t.Fatalf("最后消息应为 AGENT, got %s", last.SenderType)
	}
}

// Contract endpoint coverage: announcement detail (GET /v1/announcements/{id}) and support FAQ (GET /v1/support/faq).
// Both previously had neither provider unit tests nor e2e coverage (herald/croupier had no *_test.go); covered here.
func TestAnnouncementDetailAndSupportFAQ_ContractEndpoints(t *testing.T) {
	h := newHarness(t, true)
	token := h.login(t)

	// announcement detail: a hit returns the DTO; missing/expired use the same code with no existence leak (announcement.md).
	a, err := h.announce.Publish("维护通知", "周三 03:00-05:00 停服", "WARNING", nil, nil, nil, "", "")
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	status, body := h.scopeGet(t, "/v1/announcements/"+a.ID, token)
	if status != http.StatusOK {
		t.Fatalf("detail status = %d, body = %s", status, body)
	}
	var detail struct {
		Data struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatalf("detail decode: %v", err)
	}
	if detail.Data.ID != a.ID || detail.Data.Title != "维护通知" {
		t.Fatalf("detail mismatch: %+v", detail.Data)
	}

	// detail negative: a nonexistent id → 404 ANNOUNCEMENT_NOT_FOUND.
	status, body = h.scopeGet(t, "/v1/announcements/ann_missing", token)
	if status != http.StatusNotFound || !strings.Contains(body, "ANNOUNCEMENT_NOT_FOUND") {
		t.Fatalf("missing detail: status = %d, body = %s", status, body)
	}

	// support FAQ: keyword search hits the items injected via AddFAQ.
	if _, err := h.croupier.AddFAQ("如何充值", "在商城页点击充值按钮", []string{"充值", "商城"}); err != nil {
		t.Fatalf("add faq: %v", err)
	}
	status, body = h.scopeGet(t, "/v1/support/faq?keyword=%E5%85%85%E5%80%BC", token)
	if status != http.StatusOK {
		t.Fatalf("faq status = %d, body = %s", status, body)
	}
	var faqPage struct {
		Data struct {
			Items []struct {
				Question string `json:"question"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &faqPage); err != nil {
		t.Fatalf("faq decode: %v", err)
	}
	if len(faqPage.Data.Items) == 0 || faqPage.Data.Items[0].Question != "如何充值" {
		t.Fatalf("faq 未命中注入项: %s", body)
	}
}

// channel authentication: anonymous → 401 (contract messages.md).
func TestStreamRequiresAuth_Anonymous401(t *testing.T) {
	h := newHarness(t, true)
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/messages/stream", nil)
	h.scopeHeaders(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "COMMON_UNAUTHENTICATED") {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
}

// scopePost sends an authenticated POST; returns the status code and body.
func (h *harness) scopePost(t *testing.T, path, body, token string) (int, string) {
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

// v1.1 targeted announcement filtering (announcement.md "targeted filtering match rules"): visible only when every dimension matches;
// a request missing the dimension = not excluded; an empty filters value set = the dimension is disabled; a missed detail is 404 with the same code and no existence leak.
func TestAnnouncementTargetedFilters_V11(t *testing.T) {
	h := newHarness(t, true)
	token := h.login(t)

	targeted, err := h.announce.Publish("iOS 专属活动", "仅 iOS 中国区可见", "INFO", nil, nil,
		map[string][]string{"platform": {"ios"}, "region": {"CN"}}, "", "")
	if err != nil {
		t.Fatalf("publish targeted: %v", err)
	}
	open, err := h.announce.Publish("全量公告", "所有人均可见", "INFO", nil, nil, nil, "", "")
	if err != nil {
		t.Fatalf("publish open: %v", err)
	}
	emptyDim, err := h.announce.Publish("空维度公告", "platform 空集合 = 不过滤", "INFO", nil, nil,
		map[string][]string{"platform": {}}, "", "")
	if err != nil {
		t.Fatalf("publish emptyDim: %v", err)
	}

	assertIDs := func(listStatus int, listBody string, want ...string) {
		t.Helper()
		if listStatus != http.StatusOK {
			t.Fatalf("list status = %d, body = %s", listStatus, listBody)
		}
		var page struct {
			Data struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(listBody), &page); err != nil {
			t.Fatalf("list decode: %v (body=%s)", err, listBody)
		}
		got := map[string]bool{}
		for _, it := range page.Data.Items {
			got[it.ID] = true
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("应含 %s, got %v (body=%s)", id, got, listBody)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("条数不符: got %v, 期望 %v", got, want)
		}
	}

	// all dimensions matched: all three visible.
	st, bd := h.scopeGet(t, "/v1/announcements?limit=20&platform=ios&region=CN", token)
	assertIDs(st, bd, targeted.ID, open.ID, emptyDim.ID)
	// dimension miss (platform=android): the targeted announcement is excluded; open is unfiltered; an empty-set dimension is disabled.
	st, bd = h.scopeGet(t, "/v1/announcements?limit=20&platform=android", token)
	assertIDs(st, bd, open.ID, emptyDim.ID)
	// request missing the dimension = that dimension does not exclude (no parameters → the full set).
	st, bd = h.scopeGet(t, "/v1/announcements?limit=20", token)
	assertIDs(st, bd, targeted.ID, open.ID, emptyDim.ID)
	// region given (match) but platform missing: the targeted announcement does not exclude on a missing dimension → still visible.
	st, bd = h.scopeGet(t, "/v1/announcements?limit=20&region=CN", token)
	assertIDs(st, bd, targeted.ID, open.ID, emptyDim.ID)

	// detail: dimension miss → 404 ANNOUNCEMENT_NOT_FOUND (same code, no existence leak); hit → 200.
	status, body := h.scopeGet(t, "/v1/announcements/"+targeted.ID+"?platform=android", token)
	if status != http.StatusNotFound || !strings.Contains(body, "ANNOUNCEMENT_NOT_FOUND") {
		t.Fatalf("未命中详情: status = %d, body = %s", status, body)
	}
	status, body = h.scopeGet(t, "/v1/announcements/"+targeted.ID+"?platform=ios&region=CN", token)
	if status != http.StatusOK {
		t.Fatalf("命中详情: status = %d, body = %s", status, body)
	}
}

// v1.1 multilingual content (announcement.md "multilingual content" F76): one announcement = single-language content, multiple languages = separate admin-plane entries;
// visibility is still decided by the filters language dimension (zero new mechanisms); the inline language/groupKey are language-declaration
// metadata, echoed read-only and not participating in matching; absent fields do not appear (omitempty).
func TestAnnouncementLanguages_V11(t *testing.T) {
	h := newHarness(t, true)
	token := h.login(t)

	zh, err := h.announce.Publish("维护公告", "今晚 03:00 停机", "WARNING", nil, nil,
		map[string][]string{"language": {"zh-CN"}}, "zh-CN", "maint")
	if err != nil {
		t.Fatalf("publish zh: %v", err)
	}
	en, err := h.announce.Publish("Maintenance", "Downtime at 03:00 UTC+8", "WARNING", nil, nil,
		map[string][]string{"language": {"en"}}, "en", "maint")
	if err != nil {
		t.Fatalf("publish en: %v", err)
	}
	plain, err := h.announce.Publish("全量公告", "所有语种可见", "INFO", nil, nil, nil, "", "")
	if err != nil {
		t.Fatalf("publish plain: %v", err)
	}

	ids := func(body string) []string {
		var page struct {
			Data struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &page); err != nil {
			t.Fatalf("list decode: %v (body=%s)", err, body)
		}
		got := []string{}
		for _, it := range page.Data.Items {
			got = append(got, it.ID)
		}
		return got
	}
	hasAll := func(got []string, want ...string) {
		t.Helper()
		g := map[string]bool{}
		for _, id := range got {
			g[id] = true
		}
		if len(got) != len(want) {
			t.Fatalf("条数 = %v,期望 %d 条", got, len(want))
		}
		for _, id := range want {
			if !g[id] {
				t.Fatalf("应含 %s,got %v", id, got)
			}
		}
	}

	// without the language parameter: all three visible (a defaulting dimension does not participate in filtering).
	st, bd := h.scopeGet(t, "/v1/announcements?limit=20", token)
	if st != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", st, bd)
	}
	hasAll(ids(bd), zh.ID, en.ID, plain.ID)

	// language=zh-CN: hits the Chinese entry + the undeclared-language entry; the English entry is excluded by filters.
	st, bd = h.scopeGet(t, "/v1/announcements?limit=20&language=zh-CN", token)
	hasAll(ids(bd), zh.ID, plain.ID)

	// language=ja: both the Chinese and English entries are excluded, only the undeclared-language entry remains.
	st, bd = h.scopeGet(t, "/v1/announcements?limit=20&language=ja", token)
	hasAll(ids(bd), plain.ID)

	// detail: language hit → 200 and language/groupKey echoed; declaration fields are read-only, never interpreted.
	st, bd = h.scopeGet(t, "/v1/announcements/"+zh.ID+"?language=zh-CN", token)
	if st != http.StatusOK || !strings.Contains(bd, `"language":"zh-CN"`) ||
		!strings.Contains(bd, `"groupKey":"maint"`) {
		t.Fatalf("命中详情: status = %d, body = %s", st, bd)
	}
	// detail: language miss → 404 ANNOUNCEMENT_NOT_FOUND (same code, no existence leak).
	st, bd = h.scopeGet(t, "/v1/announcements/"+zh.ID+"?language=ja", token)
	if st != http.StatusNotFound || !strings.Contains(bd, "ANNOUNCEMENT_NOT_FOUND") {
		t.Fatalf("未命中详情: status = %d, body = %s", st, bd)
	}
	// detail: on an undeclared-language entry the language/groupKey fields do not appear (omitempty).
	st, bd = h.scopeGet(t, "/v1/announcements/"+plain.ID, token)
	if st != http.StatusOK || strings.Contains(bd, `"language"`) || strings.Contains(bd, `"groupKey"`) {
		t.Fatalf("无声明详情: status = %d, body = %s", st, bd)
	}
}

// v1.1 ticket context (support.md POST /tickets context): the server passes the value back through with zero interpretation into
// ticket.context (consistent between list and detail); shape violations → 400 COMMON_INVALID_ARGUMENT.
func TestTicketContextEcho_V11(t *testing.T) {
	h := newHarness(t, true)
	token := h.login(t)

	status, body := h.scopePost(t, "/v1/support/tickets",
		`{"title":"充值没到账","body":"订单未发货","context":{"orderId":"o-1","vip":true,"level":42}}`,
		token)
	if status != http.StatusOK {
		t.Fatalf("create status = %d, body = %s", status, body)
	}
	var created struct {
		Data struct {
			ID      string         `json:"id"`
			Context map[string]any `json:"context"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatalf("create decode: %v", err)
	}
	if created.Data.Context["orderId"] != "o-1" || created.Data.Context["vip"] != true || created.Data.Context["level"] != float64(42) {
		t.Fatalf("context 回显不符: %v", created.Data.Context)
	}

	// detail re-read: the passed-through value is consistent.
	status, body = h.scopeGet(t, "/v1/support/tickets/"+created.Data.ID, token)
	if status != http.StatusOK {
		t.Fatalf("detail status = %d, body = %s", status, body)
	}
	var detail struct {
		Data struct {
			Ticket struct {
				Context map[string]any `json:"context"`
			} `json:"ticket"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatalf("detail decode: %v", err)
	}
	if detail.Data.Ticket.Context["orderId"] != "o-1" {
		t.Fatalf("详情 context 不一致: %v", detail.Data.Ticket.Context)
	}

	// violating shapes → 400 (illegal character in a key / more than 10 keys / nested object as a value).
	bad := []string{
		`{"title":"t","body":"b","context":{"bad-key!":1}}`,
		`{"title":"t","body":"b","context":{"k1":1,"k2":1,"k3":1,"k4":1,"k5":1,"k6":1,"k7":1,"k8":1,"k9":1,"k10":1,"k11":1}}`,
		`{"title":"t","body":"b","context":{"nested":{"a":1}}}`,
	}
	for _, b := range bad {
		if st, _ := h.scopePost(t, "/v1/support/tickets", b, token); st != http.StatusBadRequest {
			t.Fatalf("违规 context 应 400, got %d: %s", st, b)
		}
	}
}
