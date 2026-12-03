// Batch 8 (M3) gateway-level acceptance: editing remote config hot-applies to clients matching the condition (config.updated
// broadcast within 5s -> re-pull applies it), while non-matching clients see no content change; maintenance on -> new sessions all get
// 503 APP_MAINTENANCE, /v1/app/* and /healthz keep working, established push streams stay connected.
// Assembly is isomorphic to cmd/gateway/main.go (account + chirp + scribe, maintenance gate wrapping the entry).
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
	"github.com/cuihairu/courier/gateway/providers/scribe"
	"github.com/cuihairu/courier/gateway/routing"
)

// m3Harness is the M3 assembly: scribe (config/app) + chirp push + the maintenance gate.
type m3Harness struct {
	srv    *httptest.Server
	scribe *scribe.AppProvider
}

func newM3Harness(t *testing.T) *m3Harness {
	t.Helper()
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())
	chirpP := chirp.New(chirp.Options{RequireAuth: reqAuth})
	scribeP := scribe.New(scribe.Options{RequireAuth: reqAuth, Notify: chirpP.Hub().Publish})
	for _, h := range []providers.Handler{acc, chirpP, scribeP} {
		if err := reg.Register(h); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
	cfg := providers.Config{
		providers.CapIdentity: {Primary: account.DefaultName},
		providers.CapMessages: {Primary: chirp.DefaultName},
		providers.CapApp:      {Primary: scribe.DefaultName},
	}
	chain := middleware.Chain(middleware.NewRateLimiter(120, 60))
	handler := middleware.Maintenance(scribeP.InMaintenance)(routing.New(reg, cfg, chain))
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &m3Harness{srv: srv, scribe: scribeP}
}

// login logs in as a guest to get a token (deviceId distinguishes clients).
func (h *m3Harness) login(t *testing.T, deviceId string) string {
	t.Helper()
	body := `{"deviceId":"` + deviceId + `","platform":"linux"}`
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/identity/guest", strings.NewReader(body))
	h.scopeHeaders(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("guest login: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("guest login: status=%d body=%s", resp.StatusCode, b)
	}
	var out struct {
		Data struct {
			AccessToken string `json:"accessToken"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Data.AccessToken == "" {
		t.Fatalf("login decode: err=%v", err)
	}
	return out.Data.AccessToken
}

func (h *m3Harness) scopeHeaders(r *http.Request) {
	r.Header.Set("X-Courier-Game-Id", "game_demo")
	r.Header.Set("X-Courier-Env", "prod")
}

// openM3Stream opens the SSE stream (Bearer + scope), returns an event channel (parsing as in m2).
func (h *m3Harness) openM3Stream(t *testing.T, token string) (<-chan sseEvent, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.srv.URL+"/v1/messages/stream", nil)
	h.scopeHeaders(req)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("open stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		t.Fatalf("open stream: status=%d body=%s", resp.StatusCode, body)
	}
	events := make(chan sseEvent, 16)
	go func() {
		defer close(events)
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
	}()
	return events, cancel
}

// getConfig pulls the config projection.
func (h *m3Harness) getConfig(t *testing.T, token, query string) (int64, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/app/config"+query, nil)
	h.scopeHeaders(req)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("get config: status=%d body=%s", resp.StatusCode, b)
	}
	var out struct {
		Data struct {
			ConfigVersion int64          `json:"configVersion"`
			Items         map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	return out.Data.ConfigVersion, out.Data.Items
}

// getJSON does an anonymous GET (maintenance/version/env endpoints), returning status code and the parsed data.
func (h *m3Harness) getJSON(t *testing.T, path string, out any) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
	h.scopeHeaders(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || out == nil {
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return resp.StatusCode
}

// errorCode reads error.code from a failure envelope.
func errorCode(t *testing.T, resp *http.Response) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	return env.Error.Code
}

// TestM3ConfigHotEffect acceptance: editing remote config -> hot-applies to matching clients, non-matching ones unaffected.
func TestM3ConfigHotEffect(t *testing.T) {
	h := newM3Harness(t)
	token := h.login(t, "e2e-ios")

	// v1: no gate keys + one iOS-conditioned key.
	if _, err := h.scribe.Publish([]scribe.Entry{
		{Key: "shop_switch", Value: false},
		{Key: "ios_banner", Value: "summer_a", Conditions: []scribe.Condition{
			{Dimension: scribe.DimPlatform, Values: []string{"ios"}},
		}},
	}); err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	v, iosItems := h.getConfig(t, token, "?platform=ios")
	if v != 1 || iosItems["shop_switch"] != false || iosItems["ios_banner"] != "summer_a" {
		t.Fatalf("ios v1 = %d %v", v, iosItems)
	}
	androidToken := h.login(t, "e2e-android")
	_, androidItems := h.getConfig(t, androidToken, "?platform=android")
	if _, has := androidItems["ios_banner"]; has {
		t.Fatalf("android 不应命中 ios_banner: %v", androidItems)
	}

	// open the stream only after v1: the first config.updated must belong to v2 (keeps historical events out of the hot-effect acceptance).
	events, cancel := h.openM3Stream(t, token)
	defer cancel()

	// v2: only change the iOS-conditioned key's value.
	if _, err := h.scribe.Publish([]scribe.Entry{
		{Key: "shop_switch", Value: false},
		{Key: "ios_banner", Value: "summer_b", Conditions: []scribe.Condition{
			{Dimension: scribe.DimPlatform, Values: []string{"ios"}},
		}},
	}); err != nil {
		t.Fatalf("publish v2: %v", err)
	}

	// hot effect: config.updated broadcast within 5s, carrying only the version.
	ev := awaitEvent(t, events, "config.updated")
	var data struct {
		ConfigVersion int64 `json:"configVersion"`
	}
	if err := json.Unmarshal([]byte(ev.Data), &data); err != nil || data.ConfigVersion != 2 {
		t.Fatalf("config.updated data = %q", ev.Data)
	}

	// the matching client re-pulls and it hot-applies.
	v, iosItems = h.getConfig(t, token, "?platform=ios")
	if v != 2 || iosItems["ios_banner"] != "summer_b" {
		t.Fatalf("ios v2 = %d %v(应热生效)", v, iosItems)
	}
	// the non-matching client: content identical to v1 (version advances globally, items unchanged).
	v2, androidItems2 := h.getConfig(t, androidToken, "?platform=android")
	if v2 != 2 {
		t.Fatalf("android v2 = %d, want 2(全局 version 前进)", v2)
	}
	if len(androidItems2) != len(androidItems) || androidItems2["shop_switch"] != androidItems["shop_switch"] {
		t.Fatalf("android items 不应变: v1=%v v2=%v", androidItems, androidItems2)
	}
}

// TestM3MaintenanceBlocksNewSessions acceptance: maintenance on -> new sessions get 503 APP_MAINTENANCE;
// this domain's endpoints and the liveness probe keep working; after recovery they let traffic through.
func TestM3MaintenanceBlocksNewSessions(t *testing.T) {
	h := newM3Harness(t)
	token := h.login(t, "e2e-m3") // login before maintenance (the session is already established)

	// maintenance on (with an expected recovery time).
	recAt := time.Date(2026, 10, 10, 2, 0, 0, 0, time.UTC)
	h.scribe.SetMaintenance(scribe.MaintenanceState{InMaintenance: true, EstimatedRecoveryAt: &recAt})

	// new session (login) -> 503 APP_MAINTENANCE.
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/identity/guest", strings.NewReader(`{"deviceId":"e2e-new"}`))
	h.scopeHeaders(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("new session status = %d, want 503", resp.StatusCode)
	}
	if code := errorCode(t, resp); code != "APP_MAINTENANCE" {
		t.Fatalf("code = %s, want APP_MAINTENANCE", code)
	}
	resp.Body.Close()

	// during maintenance this domain's endpoints and the liveness probe keep working (otherwise clients could never learn of recovery).
	var maint struct {
		Data struct {
			InMaintenance       bool    `json:"inMaintenance"`
			EstimatedRecoveryAt *string `json:"estimatedRecoveryAt"`
		} `json:"data"`
	}
	if code := h.getJSON(t, "/v1/app/maintenance", &maint); code != http.StatusOK || !maint.Data.InMaintenance {
		t.Fatalf("maintenance endpoint: code=%d data=%+v", code, maint.Data)
	}
	if maint.Data.EstimatedRecoveryAt == nil {
		t.Fatal("estimatedRecoveryAt 应下发")
	}
	if code := h.getJSON(t, "/healthz", nil); code != http.StatusOK {
		t.Fatalf("healthz: %d", code)
	}

	// during maintenance: the config endpoint is inside this domain's whitelist, authenticated clients can still pull.
	if v, _ := h.getConfig(t, token, ""); v != 0 {
		t.Fatalf("config in maintenance: v=%d(应可用)", v)
	}

	// maintenance off -> new sessions work again.
	h.scribe.SetMaintenance(scribe.MaintenanceState{})
	if tok := h.login(t, "e2e-new2"); tok == "" {
		t.Fatal("恢复后登录失败")
	}
}

// TestM3MaintenanceKeepsEstablishedStream: established push streams are unaffected by maintenance (not forcefully kicked).
func TestM3MaintenanceKeepsEstablishedStream(t *testing.T) {
	h := newM3Harness(t)
	token := h.login(t, "e2e-stream")
	events, cancel := h.openM3Stream(t, token)
	defer cancel()

	h.scribe.SetMaintenance(scribe.MaintenanceState{InMaintenance: true})

	// config.updated still arrives on the established stream (a kick would cut it off).
	if _, err := h.scribe.Publish([]scribe.Entry{{Key: "k", Value: 1}}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	ev := awaitEvent(t, events, "config.updated")
	if !strings.Contains(ev.Data, `"configVersion":1`) {
		t.Fatalf("event data = %q", ev.Data)
	}

	// but a newly opened stream is blocked by the maintenance gate (503, not 401/200).
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/messages/stream", nil)
	h.scopeHeaders(req)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("new stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || errorCode(t, resp) != "APP_MAINTENANCE" {
		t.Fatalf("new stream in maintenance: status=%d", resp.StatusCode)
	}
}

// TestM3AppEndpoints covers version/maintenance/environment through the full gateway chain.
func TestM3AppEndpoints(t *testing.T) {
	h := newM3Harness(t)
	h.scribe.SetVersion(scribe.VersionInfo{
		LatestVersion: "2.1.0", MinVersion: "2.0.0", UpdateURL: "https://example.com/dl",
	})
	var ver struct {
		Data struct {
			ForceUpdate   bool   `json:"forceUpdate"`
			LatestVersion string `json:"latestVersion"`
			UpdateURL     string `json:"updateUrl"`
		} `json:"data"`
	}
	if code := h.getJSON(t, "/v1/app/version?appVersion=1.5.0", &ver); code != 200 || !ver.Data.ForceUpdate {
		t.Fatalf("version: code=%d data=%+v", code, ver.Data)
	}
	if code := h.getJSON(t, "/v1/app/version", &ver); code != 200 || ver.Data.ForceUpdate {
		t.Fatalf("version 缺省不判定: code=%d data=%+v", code, ver.Data)
	}

	var env struct {
		Data struct {
			GameID string `json:"gameId"`
			Env    string `json:"env"`
		} `json:"data"`
	}
	if code := h.getJSON(t, "/v1/app/environment", &env); code != 200 || env.Data.GameID != "game_demo" || env.Data.Env != "prod" {
		t.Fatalf("environment: code=%d data=%+v", code, env.Data)
	}
}

// TestM3BrandingHotSwitch acceptance: a branding config change -> branding.updated broadcast -> re-pull hot-switches;
// the branding endpoint is reachable anonymously (the login page already needs the branding).
func TestM3BrandingHotSwitch(t *testing.T) {
	h := newM3Harness(t)
	token := h.login(t, "e2e-brand")
	events, cancel := h.openM3Stream(t, token)
	defer cancel()

	// reachable anonymously (no Bearer), initially empty assets + version 0.
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/app/branding", nil)
	h.scopeHeaders(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("anonymous branding: %v", err)
	}
	var initial struct {
		Data map[string]any `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&initial); err != nil {
		t.Fatalf("decode: %v", err)
	}
	resp.Body.Close()
	if initial.Data["version"] != float64(0) {
		t.Fatalf("initial branding = %v", initial.Data)
	}

	// admin-plane change -> event + re-pull hot-switches.
	if _, err := h.scribe.SetBranding([]byte(
		`{"companyName":"示例互娱","theme":{"primaryColor":"#4C8DFF"}}`)); err != nil {
		t.Fatalf("set branding: %v", err)
	}
	ev := awaitEvent(t, events, "branding.updated")
	if !strings.Contains(ev.Data, `"version":1`) {
		t.Fatalf("event data = %q", ev.Data)
	}

	req2, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/app/branding", nil)
	h.scopeHeaders(req2)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("refetch branding: %v", err)
	}
	defer resp2.Body.Close()
	var out struct {
		Data map[string]any `json:"data"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Data["version"] != float64(1) || out.Data["companyName"] != "示例互娱" {
		t.Fatalf("updated branding = %v", out.Data)
	}
	theme, ok := out.Data["theme"].(map[string]any)
	if !ok || theme["primaryColor"] != "#4C8DFF" {
		t.Fatalf("theme = %v", out.Data["theme"])
	}
}
