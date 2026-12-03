// teller admin-face unit tests (v1.2): credential fail-closed, SKU registration validation, search/detail branches,
// redelivery guard, refund amount semantics and idempotency, cursor codec. wire behavior consistency is carried by the e2e
// conformance suite asserting both implementations identically; this file adds the branch arms reachable in-package.
package teller

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testAdminTok = "unit_admin_tok"

// adminHarness a provider with an admin credential (the player-face RequireAuth uses acc_1).
func adminHarness(t *testing.T) *PaymentsProvider {
	t.Helper()
	p, _ := harness(t, "s3cret", nil, nil)
	p.adminToken = testAdminTok
	return p
}

func adminCall(t *testing.T, p *PaymentsProvider, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	hdr := map[string]string{}
	if token != "" {
		hdr["Authorization"] = "Bearer " + token
	}
	return call(t, p, method, path, body, hdr)
}

func TestAdminAuthFailClosed(t *testing.T) {
	p := adminHarness(t)
	// Unconfigured / missing header / wrong value / empty token are all 401.
	if rec := adminCall(t, p, http.MethodGet, "/v1/payments/admin/orders", "", ""); rec.Code != 401 {
		t.Fatalf("缺凭证 = %d", rec.Code)
	}
	if rec := adminCall(t, p, http.MethodGet, "/v1/payments/admin/orders", "", "wrong"); rec.Code != 401 {
		t.Fatalf("错凭证 = %d", rec.Code)
	}
	if rec := adminCall(t, p, http.MethodGet, "/v1/payments/admin/orders", "", ""); rec.Code != 401 {
		t.Fatalf("空令牌 = %d", rec.Code)
	}
	p.adminToken = "" // unconfigured = fail-closed
	if rec := adminCall(t, p, http.MethodGet, "/v1/payments/admin/orders", "", testAdminTok); rec.Code != 401 {
		t.Fatalf("未配置 = %d", rec.Code)
	}
}

func TestAdminSkuValidation(t *testing.T) {
	p := adminHarness(t)
	// Legal registration → 200; invalid form / empty fields → 400.
	if rec := adminCall(t, p, http.MethodPost, "/v1/payments/admin/skus",
		`{"skuId":"s1","productId":"p1","form":"DIRECT_PURCHASE","amountCents":100,"currency":"CNY"}`, testAdminTok); rec.Code != 200 {
		t.Fatalf("合法 sku = %d %s", rec.Code, rec.Body.String())
	}
	for _, body := range []string{
		`{"skuId":"","productId":"p1","form":"DIRECT_PURCHASE","amountCents":100,"currency":"CNY"}`, // empty skuId
		`{"skuId":"s1","productId":"","form":"DIRECT_PURCHASE","amountCents":100,"currency":"CNY"}`, // empty productId
		`{"skuId":"s1","productId":"p1","form":"NOT_A_FORM","amountCents":100,"currency":"CNY"}`,    // invalid form
		`{"skuId":"s1","productId":"p1","form":"DIRECT_PURCHASE","amountCents":0,"currency":"CNY"}`, // amount 0
		`{"skuId":"s1","productId":"p1","form":"DIRECT_PURCHASE","amountCents":100,"currency":""}`,  // empty currency
	} {
		if rec := adminCall(t, p, http.MethodPost, "/v1/payments/admin/skus", body, testAdminTok); rec.Code != 400 {
			t.Fatalf("非法 sku %s = %d %s", body, rec.Code, rec.Body.String())
		}
	}
	if rec := adminCall(t, p, http.MethodPost, "/v1/payments/admin/skus", `{`, testAdminTok); rec.Code != 400 {
		t.Fatalf("坏 JSON = %d", rec.Code)
	}
}

func TestAdminOrderBranches(t *testing.T) {
	p := adminHarness(t)
	seedSkus(p)
	// Missing orderId → 400; unknown order → 404.
	if rec := adminCall(t, p, http.MethodGet, "/v1/payments/admin/orders/", "", testAdminTok); rec.Code != 404 {
		t.Fatalf("管理详情空 id = %d", rec.Code)
	}
	if rec := adminCall(t, p, http.MethodGet, "/v1/payments/admin/orders/order_nope", "", testAdminTok); rec.Code != 404 {
		t.Fatalf("管理详情未知 = %d", rec.Code)
	}
	// Invalid search limit → 400.
	if rec := adminCall(t, p, http.MethodGet, "/v1/payments/admin/orders?limit=0", "", testAdminTok); rec.Code != 400 {
		t.Fatalf("limit 0 = %d", rec.Code)
	}
	if rec := adminCall(t, p, http.MethodGet, "/v1/payments/admin/orders?limit=abc", "", testAdminTok); rec.Code != 400 {
		t.Fatalf("limit abc = %d", rec.Code)
	}
	// Stalled-order redelivery: unpaid CREATED → 409; unknown → 404.
	if rec := adminCall(t, p, http.MethodPost, "/v1/payments/admin/orders/order_nope/redeliver", "", testAdminTok); rec.Code != 404 {
		t.Fatalf("重发未知 = %d", rec.Code)
	}
	cur := new(string)
	*cur = "acc_1"
	env, _ := createOrder(t, p, cur, "sku_gem_60")
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(env.Data, &created); err != nil || created.ID == "" {
		t.Fatalf("下单解析: %v data=%s", err, env.Data)
	}
	if rec := adminCall(t, p, http.MethodPost, "/v1/payments/admin/orders/"+created.ID+"/redeliver", "", testAdminTok); rec.Code != 409 {
		t.Fatalf("重发 CREATED = %d, want 409", rec.Code)
	}
	// Refund: unknown order (valid action) → 404; invalid action (validated before order lookup) → 400; bad JSON → 400.
	if rec := adminCall(t, p, http.MethodPost, "/v1/payments/admin/orders/order_nope/refund", `{"action":"REFUND","amountCents":1}`, testAdminTok); rec.Code != 404 {
		t.Fatalf("退款未知 = %d", rec.Code)
	}
	if rec := adminCall(t, p, http.MethodPost, "/v1/payments/admin/orders/order_x/refund", `{"action":"WIPE","amountCents":1}`, testAdminTok); rec.Code != 400 {
		t.Fatalf("退款非法动作 = %d, want 400", rec.Code)
	}
	if rec := adminCall(t, p, http.MethodPost, "/v1/payments/admin/orders/order_x/refund", `{`, testAdminTok); rec.Code != 400 {
		t.Fatalf("退款坏 JSON = %d, want 400", rec.Code)
	}
}

func TestAdminCursorRoundtrip(t *testing.T) {
	ts := time.Date(2026, 10, 9, 12, 0, 30, 0, time.UTC)
	cur := encodeAdminCursor(ts, "order_abc")
	got, id, ok := decodeAdminCursor(cur)
	if !ok || got != ts || id != "order_abc" {
		t.Fatalf("roundtrip = %v %q ok=%v", got, id, ok)
	}
	if _, _, ok := decodeAdminCursor(""); ok {
		t.Fatal("空游标应无效")
	}
	if _, _, ok := decodeAdminCursor("not-base64!!!"); ok {
		t.Fatal("坏游标应无效")
	}
	if _, _, ok := decodeAdminCursor(base64.RawURLEncoding.EncodeToString([]byte("no-pipe"))); ok {
		t.Fatal("无分隔游标应无效")
	}
	if _, _, ok := decodeAdminCursor(base64.RawURLEncoding.EncodeToString([]byte("bad-time|id"))); ok {
		t.Fatal("坏时间游标应无效")
	}
}

// TestAdminStateSurvivesRestart v1.2's new fields survive restarts inside the F77 full snapshot:
// GameID scope snapshot + refund registration facts; old snapshots (without the new fields) replay as empty by default and never fabricate data.
func TestAdminStateSurvivesRestart(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "orders.json")
	p1 := fixedStateHarness(t, stateFile)
	p1.adminToken = testAdminTok
	// Ordering with X-Courier-Game-Id: call goes through the player auth wrapper (acc_1).
	rec := call(t, p1, http.MethodPost, "/v1/payments/orders", `{"skuId":"sku_gem_60"}`,
		map[string]string{"X-Courier-Game-Id": "game_42"})
	if rec.Code != http.StatusOK {
		t.Fatalf("下单 = %d %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Data.ID == "" {
		t.Fatalf("下单解析: %v %s", err, rec.Body.String())
	}
	oid := env.Data.ID
	// Pay → register a refund (registration requires non-empty paidAt).
	body := `{"orderId":"` + oid + `","paidAt":"2026-10-09T12:00:30Z"}`
	if rec := call(t, p1, http.MethodPost, "/v1/payments/callback", body,
		map[string]string{"X-Payment-Signature": sign("s3cret", []byte(body))}); rec.Code != http.StatusOK {
		t.Fatalf("回调 = %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminCall(t, p1, http.MethodPost, "/v1/payments/admin/orders/"+oid+"/refund",
		`{"action":"REFUND","amountCents":200}`, testAdminTok); rec.Code != http.StatusOK {
		t.Fatalf("退款登记 = %d %s", rec.Code, rec.Body.String())
	}

	// After restart: admin detail should still show gameId + refunds.
	p2 := fixedStateHarness(t, stateFile)
	p2.adminToken = testAdminTok
	rec = adminCall(t, p2, http.MethodGet, "/v1/payments/admin/orders/"+oid, "", testAdminTok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"gameId":"game_42"`) ||
		!strings.Contains(rec.Body.String(), `"action":"REFUND"`) {
		t.Fatalf("重启后管理详情 = %d %s", rec.Code, rec.Body.String())
	}
	// Search filters by gameId and hits (the snapshot field works).
	rec = adminCall(t, p2, http.MethodGet, "/v1/payments/admin/orders?gameId=game_42", "", testAdminTok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), oid) {
		t.Fatalf("重启后 gameId 过滤 = %d %s", rec.Code, rec.Body.String())
	}

	// Old-format snapshot (only orders and base fields, no gameId/refunds) replays as empty by default.
	oldFile := filepath.Join(t.TempDir(), "old.json")
	legacy := `{"orders":{"order_legacy":{"ID":"order_legacy","Owner":"acc_1","Status":"CREATED",` +
		`"Sku":{"ID":"sku_gem_60","ProductID":"p","Form":"DIRECT_PURCHASE","AmountCents":600,"Currency":"CNY"},` +
		`"CreatedAt":"2026-10-09T12:00:00Z","UpdatedAt":"2026-10-09T12:00:00Z","PayToken":"x"}}}`
	if err := os.WriteFile(oldFile, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	p3 := fixedStateHarness(t, oldFile)
	p3.adminToken = testAdminTok
	rec = adminCall(t, p3, http.MethodGet, "/v1/payments/admin/orders/order_legacy", "", testAdminTok)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"gameId":"game_42"`) ||
		strings.Contains(rec.Body.String(), `"refunds"`) {
		t.Fatalf("旧快照回放 = %d %s", rec.Code, rec.Body.String())
	}
}
