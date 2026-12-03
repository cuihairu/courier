// support.md v1.1 "ticket attachments" (F44) acceptance: requesting a direct upload returns a short-lived presigned URL, the detail
// echoes attachments[], with the per-ticket limit / size cap / ownership / status rules and the storage side failing closed. The storage side is a deterministic
// fake Signer (production main.go ships no fake storage).
package e2e

import (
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
	"github.com/cuihairu/courier/gateway/providers/croupier"
	"github.com/cuihairu/courier/gateway/routing"
)

// staticSigner is a deterministic presigner: the URL carries key and ttl, headers echo the signed fields.
type staticSigner struct {
	bases []string
}

func (s *staticSigner) SignPresign(base string, ttl time.Duration) (string, map[string]string) {
	s.bases = append(s.bases, base)
	return "https://storage.local/" + base + "?ttl=" + ttl.String() + "&sig=static",
		map[string]string{"X-Storage-Signature": "sig-" + base}
}

type attachmentHarness struct {
	srv      *httptest.Server
	croupier *croupier.SupportProvider
}

func newAttachmentHarness(t *testing.T, signer croupier.Signer) *attachmentHarness {
	t.Helper()
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())
	// Attachment limits take the contract defaults (3 / 10 MiB); the TTL is shortened to 2 minutes to make asserting the expiresAt offset easier.
	cp := croupier.New(croupier.Options{
		RequireAuth:      reqAuth,
		AttachmentSigner: signer,
		AttachmentTTL:    2 * time.Minute,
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
	return &attachmentHarness{srv: srv, croupier: cp}
}

// guestToken logs in as a guest to get a token (a different deviceID = a different account).
func (h *attachmentHarness) guestToken(t *testing.T, deviceID string) string {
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

func (h *attachmentHarness) scope(r *http.Request) {
	r.Header.Set("X-Courier-Game-Id", "game_demo")
	r.Header.Set("X-Courier-Env", "prod")
}

// call sends a request with scope and an optional Bearer, returning status code and response body.
func (h *attachmentHarness) call(t *testing.T, method, path, body, bearer string) (int, string) {
	t.Helper()
	var rd *strings.Reader
	if body == "" {
		rd = strings.NewReader("")
	} else {
		rd = strings.NewReader(body)
	}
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

type envBody struct {
	Data  json.RawMessage `json:"data"`
	Error struct {
		Code      string `json:"code"`
		Retryable bool   `json:"retryable"`
	} `json:"error"`
}

func mustEnv(t *testing.T, body string) envBody {
	t.Helper()
	var e envBody
	if err := json.Unmarshal([]byte(body), &e); err != nil {
		t.Fatalf("响应非 JSON: %v (raw=%s)", err, body)
	}
	return e
}

// TestAttachmentUpload_V11 is the attachment full chain: request a direct upload / detail echo / per-ticket limit / size cap /
// ownership / status / contentType validation.
func TestAttachmentUpload_V11(t *testing.T) {
	signer := &staticSigner{}
	h := newAttachmentHarness(t, signer)
	tok := h.guestToken(t, "att-dev-1")

	// Create a ticket (the carrier the attachments hang off).
	status, body := h.call(t, http.MethodPost, "/v1/support/tickets",
		`{"title":"闪退反馈","body":"启动即崩溃"}`, tok)
	if status != http.StatusOK {
		t.Fatalf("create status=%d body=%s", status, body)
	}
	e := mustEnv(t, body)
	var tkt struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(e.Data, &tkt); err != nil {
		t.Fatalf("create decode: %v", err)
	}
	base := "/v1/support/tickets/" + tkt.ID + "/attachments"

	// 1) request a direct upload: attachmentId / uploadUrl / method PUT / headers / expiresAt.
	status, body = h.call(t, http.MethodPost, base,
		`{"fileName":"crash.log","contentType":"text/plain","sizeBytes":1200,"kind":"LOG"}`, tok)
	if status != http.StatusOK {
		t.Fatalf("upload status=%d body=%s", status, body)
	}
	var up struct {
		AttachmentID string            `json:"attachmentId"`
		UploadURL    string            `json:"uploadUrl"`
		Method       string            `json:"method"`
		Headers      map[string]string `json:"headers"`
		ExpiresAt    string            `json:"expiresAt"`
	}
	if err := json.Unmarshal(mustEnv(t, body).Data, &up); err != nil {
		t.Fatalf("decode: %v (raw=%s)", err, body)
	}
	if !strings.HasPrefix(up.AttachmentID, "att_") {
		t.Fatalf("attachmentId = %s", up.AttachmentID)
	}
	if !strings.HasPrefix(up.UploadURL, "https://storage.local/support/uploads/") ||
		!strings.Contains(up.UploadURL, "?ttl=2m") {
		t.Fatalf("uploadUrl = %s", up.UploadURL)
	}
	if up.Method != "PUT" || len(up.Headers) == 0 || !strings.Contains(up.Headers["X-Storage-Signature"], "att_") {
		t.Fatalf("method/headers = %s / %v", up.Method, up.Headers)
	}
	if up.ExpiresAt == "" {
		t.Fatal("expiresAt 为空")
	}

	// 2) the detail echoes attachments[] (no storage path returned).
	status, body = h.call(t, http.MethodGet, "/v1/support/tickets/"+tkt.ID, "", tok)
	if status != http.StatusOK {
		t.Fatalf("detail status=%d", status)
	}
	var det struct {
		Ticket struct {
			Status string `json:"status"`
		} `json:"ticket"`
		Attachments []struct {
			ID          string `json:"id"`
			FileName    string `json:"fileName"`
			ContentType string `json:"contentType"`
			SizeBytes   int64  `json:"sizeBytes"`
			Kind        string `json:"kind"`
			CreatedAt   string `json:"createdAt"`
			DownloadURL string `json:"downloadUrl"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(mustEnv(t, body).Data, &det); err != nil {
		t.Fatalf("detail decode: %v", err)
	}
	if len(det.Attachments) != 1 || det.Attachments[0].ID != up.AttachmentID ||
		det.Attachments[0].FileName != "crash.log" || det.Attachments[0].ContentType != "text/plain" ||
		det.Attachments[0].SizeBytes != 1200 || det.Attachments[0].Kind != "LOG" {
		t.Fatalf("attachments[0] = %+v", det.Attachments[0])
	}
	if !strings.HasPrefix(det.Attachments[0].DownloadURL, "https://storage.local/") {
		t.Fatal("downloadUrl 应为预签名 URL")
	}

	// 3) at most 3 attachments per ticket: the 2nd/3rd succeed (the 1st already exists), the 4th gets 409 SUPPORT_ATTACHMENT_LIMIT.
	for i, size := range []int{100, 200} {
		req := `{"fileName":"shot` + string(rune('0'+i)) + `.png","contentType":"image/png","sizeBytes":` +
			strconv.Itoa(size) + `,"kind":"IMAGE"}`
		if st, b := h.call(t, http.MethodPost, base, req, tok); st != http.StatusOK {
			t.Fatalf("附件 #%d: status=%d body=%s", i+1, st, b)
		}
	}
	st, b := h.call(t, http.MethodPost, base,
		`{"fileName":"fourth.png","contentType":"image/png","sizeBytes":100}`, tok)
	if st != http.StatusConflict || !strings.Contains(b, "SUPPORT_ATTACHMENT_LIMIT") ||
		!strings.Contains(b, `"retryable":false`) {
		t.Fatalf("第 4 个: status=%d body=%s", st, b)
	}

	// 4) single-file cap (contract default 10 MiB): 413 SUPPORT_ATTACHMENT_TOO_LARGE.
	st, b = h.call(t, http.MethodPost, "/v1/support/tickets",
		`{"title":"大文件","body":"超限"}`, tok)
	if st != http.StatusOK {
		t.Fatalf("create2 status=%d", st)
	}
	tkt2 := mustEnv(t, b)
	var t2 struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(tkt2.Data, &t2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	st, b = h.call(t, http.MethodPost, "/v1/support/tickets/"+t2.ID+"/attachments",
		`{"fileName":"big.bin","contentType":"application/zip","sizeBytes":10485761}`, tok)
	if st != http.StatusRequestEntityTooLarge || !strings.Contains(b, "SUPPORT_ATTACHMENT_TOO_LARGE") ||
		!strings.Contains(b, `"retryable":false`) {
		t.Fatalf("超限: status=%d body=%s", st, b)
	}

	// 5) closed ticket: 409 SUPPORT_TICKET_CLOSED.
	if err := h.croupier.AgentClose(tkt.ID); err != nil {
		t.Fatalf("AgentClose: %v", err)
	}
	st, b = h.call(t, http.MethodPost, base,
		`{"fileName":"after-close.log","contentType":"text/plain","sizeBytes":10}`, tok)
	if st != http.StatusConflict || !strings.Contains(b, "SUPPORT_TICKET_CLOSED") {
		t.Fatalf("已关闭: status=%d body=%s", st, b)
	}

	// 6) someone else's ticket: 404 SUPPORT_TICKET_NOT_FOUND (no existence leak).
	st, b = h.call(t, http.MethodPost, base,
		`{"fileName":"hack.png","contentType":"image/png","sizeBytes":10}`,
		h.guestToken(t, "att-dev-2"))
	if st != http.StatusNotFound || !strings.Contains(b, "SUPPORT_TICKET_NOT_FOUND") {
		t.Fatalf("他人工单: status=%d body=%s", st, b)
	}

	// 7) contentType out of range: 400 COMMON_INVALID_ARGUMENT.
	st, b = h.call(t, http.MethodPost, base,
		`{"fileName":"x.exe","contentType":"application/x-executable","sizeBytes":10}`, tok)
	if st != http.StatusBadRequest || !strings.Contains(b, "COMMON_INVALID_ARGUMENT") {
		t.Fatalf("contentType 越界: status=%d body=%s", st, b)
	}
	// fileName out of range (>255) is also 400.
	st, b = h.call(t, http.MethodPost, base,
		`{"fileName":"`+strings.Repeat("f", 256)+`","contentType":"image/png","sizeBytes":10}`, tok)
	if st != http.StatusBadRequest || !strings.Contains(b, "COMMON_INVALID_ARGUMENT") {
		t.Fatalf("fileName 越界: status=%d body=%s", st, b)
	}

	// The direct-upload surface carries no gateway traffic: the whole test only requests through the attachment endpoints, no object PUT ever hits the gateway.
	seen := map[string]bool{}
	for _, b := range signer.bases { // sign one PUT and one GET per attachment, 3 keys in total
		seen[b] = true
	}
	if len(signer.bases) != 6 || len(seen) != 3 {
		t.Fatalf("签名次数 = %d / distinct key = %d,期望 6 / 3", len(signer.bases), len(seen))
	}
}

// TestAttachmentSignerMissing_V11: storage unconfigured -> fail-closed 501, nothing registered.
func TestAttachmentSignerMissing_V11(t *testing.T) {
	h := newAttachmentHarness(t, nil)
	tok := h.guestToken(t, "att-dev-3")

	st, b := h.call(t, http.MethodPost, "/v1/support/tickets",
		`{"title":"无存储","body":"验证 fail-closed"}`, tok)
	if st != http.StatusOK {
		t.Fatalf("create status=%d", st)
	}
	var t2 struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(mustEnv(t, b).Data, &t2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	st, b = h.call(t, http.MethodPost, "/v1/support/tickets/"+t2.ID+"/attachments",
		`{"fileName":"a.png","contentType":"image/png","sizeBytes":10}`, tok)
	if st != http.StatusNotImplemented || !strings.Contains(b, "COMMON_CAPABILITY_DISABLED") ||
		!strings.Contains(b, `"retryable":false`) {
		t.Fatalf("未配置存储: status=%d body=%s", st, b)
	}

	st, b = h.call(t, http.MethodGet, "/v1/support/tickets/"+t2.ID, "", tok)
	if st != http.StatusOK {
		t.Fatalf("detail status=%d", st)
	}
	var det struct {
		Attachments []any `json:"attachments"`
	}
	if err := json.Unmarshal(mustEnv(t, b).Data, &det); err != nil {
		t.Fatalf("detail decode: %v", err)
	}
	if len(det.Attachments) != 0 {
		t.Fatalf("fail-closed 不得落登记: %v", det.Attachments)
	}
}
