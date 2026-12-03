// Batch 72 payments domain second-implementation conformance e2e (isomorphic to the batch 18/64/67/68/69/70/71 precedents):
// the same wire scenarios run once each against teller (mutable state table) and teller-alt (append-only event ledger + projection
// replay), with identical assertions — "the payments provider is swappable" has behavioural proof, not just a frozen interface.
// The implementations' divergent faces are not asserted in this file; their unit tests carry them (teller is carried by e2e/m5 /
// providers/telleralt contains TestProjectionEquivalenceWithTeller as an explicit equivalence proof).
package e2e

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/cuihairu/courier/gateway/providers/teller"
	"github.com/cuihairu/courier/gateway/providers/telleralt"
	"github.com/cuihairu/courier/gateway/routing"
)

const (
	payConcSecret       = "e2e_pay_conc_secret"
	payConcAdminToken   = "e2e_admin_conc_token"
	payConcAdminMissing = ""
)

// paymentsHarness assembles account + one payments implementation (through the routes, isomorphic to main).
type paymentsHarness struct {
	srv        *httptest.Server
	tp         *teller.PaymentsProvider
	ap         *telleralt.PaymentsProvider
	deliveries int
	events     []string
	fail       *bool
}

// newPaymentsHarness assembles; an empty adminToken = the admin-endpoint fail-closed scenario.
func newPaymentsHarness(t *testing.T, useAlt bool, adminToken string) *paymentsHarness {
	t.Helper()
	h := &paymentsHarness{fail: new(bool)}
	reg := providers.NewRegistry()
	acc := account.New(account.Options{Iterations: 1000})
	reqAuth := auth.RequireAuth(acc.Verifier())

	var payP providers.Handler
	if useAlt {
		h.ap = telleralt.New(telleralt.Options{
			RequireAuth:   reqAuth,
			ChannelSecret: payConcSecret,
			AdminToken:    adminToken,
			Deliver: func(d telleralt.Delivery) error {
				h.deliveries++
				if *h.fail {
					return errConc("downstream down")
				}
				return nil
			},
			RiskCheck: func(accountID string, amountCents int64) error {
				if amountCents > 1000 {
					return errConc("large amount")
				}
				return nil
			},
			Notify: h.capture,
		})
		payP = h.ap
	} else {
		h.tp = teller.New(teller.Options{
			RequireAuth:   reqAuth,
			ChannelSecret: payConcSecret,
			AdminToken:    adminToken,
			Deliver: func(d teller.Delivery) error {
				h.deliveries++
				if *h.fail {
					return errConc("downstream down")
				}
				return nil
			},
			RiskCheck: func(accountID string, amountCents int64) error {
				if amountCents > 1000 {
					return errConc("large amount")
				}
				return nil
			},
			Notify: h.capture,
		})
		payP = h.tp
	}
	if err := reg.Register(payP); err != nil {
		t.Fatalf("register payments provider: %v", err)
	}
	if err := reg.Register(acc); err != nil {
		t.Fatalf("register acc: %v", err)
	}
	cfg := providers.Config{
		providers.CapIdentity: {Primary: account.DefaultName},
		providers.CapPayments: {Primary: payP.Name()},
	}
	chain := middleware.Chain(middleware.NewRateLimiter(120, 60))
	srv := httptest.NewServer(routing.New(reg, cfg, chain))
	t.Cleanup(srv.Close)
	h.srv = srv
	return h
}

type errConc string

func (e errConc) Error() string { return string(e) }

// capture records pushed events: type + payload JSON (v1.1 payload contains only orderId).
func (h *paymentsHarness) capture(typ string, data any) {
	b, _ := json.Marshal(data)
	h.events = append(h.events, typ+"|"+string(b))
}

func (h *paymentsHarness) login(t *testing.T, deviceId string) string {
	return h.loginWithHeaders(t, deviceId, nil)
}

func (h *paymentsHarness) loginWithHeaders(t *testing.T, deviceId string, hdr map[string]string) string {
	t.Helper()
	body := `{"deviceId":"` + deviceId + `","platform":"linux"}`
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/identity/guest", strings.NewReader(body))
	h.scopeHeaders(req)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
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

func (h *paymentsHarness) scopeHeaders(r *http.Request) {
	r.Header.Set("X-Courier-Game-Id", "game_demo")
	r.Header.Set("X-Courier-Env", "prod")
}

// do sends a JSON request with Bearer + scope; an empty token = anonymous.
func (h *paymentsHarness) do(t *testing.T, token, method, path, body string, hdr map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	h.scopeHeaders(req)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// sign signs per the contract algorithm: X-Payment-Signature = hex HMAC-SHA256(secret, rawBody).
func payConcSign(secret string, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

// doAdmin sends an admin-plane request: Authorization: Bearer <adminToken> (empty = anonymous/missing credentials) + scope.
func (h *paymentsHarness) doAdmin(t *testing.T, adminToken, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	h.scopeHeaders(req)
	if adminToken != "" {
		req.Header.Set("Authorization", "Bearer "+adminToken)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// addSku registers the price table via the admin plane (same semantics for both implementations).
func (h *paymentsHarness) addSku(useAlt bool, id, productID, form string, amountCents int64, currency string) {
	h.addSkuScoped(useAlt, id, productID, form, amountCents, currency, "", "")
}

// addSkuScoped registers a SKU scoped to (gameID, env) (v1.3 scope isolation; empty = global).
func (h *paymentsHarness) addSkuScoped(useAlt bool, id, productID, form string, amountCents int64, currency, gameID, env string) {
	if useAlt {
		h.ap.AddSkuScoped(id, productID, form, amountCents, currency, gameID, env)
		return
	}
	h.tp.AddSkuScoped(id, productID, form, amountCents, currency, gameID, env)
}

// create places a buyer order and returns the order ID.
func (h *paymentsHarness) create(t *testing.T, token, skuID string) string {
	return h.createWithHeaders(t, token, skuID, nil)
}

// createWithHeaders places an order with custom scope headers and returns the order ID.
func (h *paymentsHarness) createWithHeaders(t *testing.T, token, skuID string, hdr map[string]string) string {
	t.Helper()
	code, body := h.do(t, token, http.MethodPost, "/v1/payments/orders", `{"skuId":"`+skuID+`"}`, hdr)
	if code != http.StatusOK {
		t.Fatalf("create order: %d %s", code, body)
	}
	var out struct {
		Data struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Data.ID == "" {
		t.Fatalf("order decode: err=%v body=%s", err, body)
	}
	if out.Data.Status != "CREATED" {
		t.Fatalf("new order status = %s", body)
	}
	return out.Data.ID
}

// callback is the channel callback (signed per the contract algorithm).
func (h *paymentsHarness) callback(t *testing.T, orderID, paidAt string, secret string) (int, string) {
	t.Helper()
	body := `{"orderId":"` + orderID + `"`
	if paidAt != "" {
		body += `,"paidAt":"` + paidAt + `"`
	}
	body += `}`
	hdr := map[string]string{"X-Payment-Signature": payConcSign(secret, body)}
	return h.do(t, "", http.MethodPost, "/v1/payments/callback", body, hdr)
}

// getOrder fetches the order detail and returns the data section.
func (h *paymentsHarness) getOrder(t *testing.T, token, orderID string) map[string]any {
	t.Helper()
	code, body := h.do(t, token, http.MethodGet, "/v1/payments/orders/"+orderID, "", nil)
	if code != http.StatusOK {
		t.Fatalf("get order %s: %d %s", orderID, code, body)
	}
	var out struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode: %v body=%s", err, body)
	}
	return out.Data
}

// reconcile re-delivers via admin-plane reconciliation (same semantics for both implementations).
func (h *paymentsHarness) reconcile(useAlt bool) (int, int) {
	if useAlt {
		return h.ap.Reconcile()
	}
	return h.tp.Reconcile()
}

// closeOrder closes the order via the admin plane (same semantics for both implementations).
func (h *paymentsHarness) closeOrder(useAlt bool, orderID string) error {
	if useAlt {
		return h.ap.CloseOrder(orderID)
	}
	return h.tp.CloseOrder(orderID)
}

// runPaymentsContract is the payments contract chain: auth → route shape → price table → order creation (server pricing/
// risk control) → ownership 404 → callback signature fail-closed → state machine → idempotency → broken-order reconciliation → close
// → push events → list order.
func runPaymentsContract(t *testing.T, h *paymentsHarness, useAlt bool) {
	t.Helper()
	token := h.login(t, "buyer_conc")
	other := h.login(t, "other_conc")

	// anonymous → 401 COMMON_UNAUTHENTICATED (contract payment.md).
	if code, body := h.do(t, "", http.MethodGet, "/v1/payments/orders", "", nil); code != http.StatusUnauthorized ||
		!strings.Contains(body, "COMMON_UNAUTHENTICATED") {
		t.Fatalf("anon = %d %s, want 401 COMMON_UNAUTHENTICATED", code, body)
	}
	// route shape: unknown path → 404; callback with a non-POST method → 404.
	if code, _ := h.do(t, token, http.MethodGet, "/v1/payments/telemetry", "", nil); code != http.StatusNotFound {
		t.Fatalf("unknown path = %d, want 404", code)
	}
	if code, _ := h.do(t, token, http.MethodGet, "/v1/payments/callback", "", nil); code != http.StatusNotFound {
		t.Fatalf("callback GET = %d, want 404", code)
	}

	// price table: projected in registration order after registration.
	h.addSku(useAlt, "sku_gem_60", "com.demo.gem60", "DIRECT_PURCHASE", 600, "CNY")
	h.addSku(useAlt, "sku_pass", "com.demo.pass", "GAME_WALLET", 3000, "CNY")
	code, body := h.do(t, token, http.MethodGet, "/v1/payments/skus", "", nil)
	if code != http.StatusOK || !strings.Contains(body, `"id":"sku_gem_60"`) ||
		!strings.Contains(body, `"amountCents":600`) {
		t.Fatalf("skus = %d %s", code, body)
	}

	// unknown SKU → 404 PAYMENT_SKU_NOT_FOUND.
	code, body = h.do(t, token, http.MethodPost, "/v1/payments/orders", `{"skuId":"sku_nope"}`, nil)
	if code != http.StatusNotFound || !strings.Contains(body, "PAYMENT_SKU_NOT_FOUND") {
		t.Fatalf("unknown sku = %d %s", code, body)
	}

	// risk-control pre-check: 3000 > 1000 → 403 PAYMENT_RISK_REJECTED, the order is not persisted.
	code, body = h.do(t, token, http.MethodPost, "/v1/payments/orders", `{"skuId":"sku_pass"}`, nil)
	if code != http.StatusForbidden || !strings.Contains(body, "PAYMENT_RISK_REJECTED") {
		t.Fatalf("risk reject = %d %s", code, body)
	}
	if code, body = h.do(t, token, http.MethodGet, "/v1/payments/orders", "", nil); code != http.StatusOK ||
		!strings.Contains(body, `"items":[]`) {
		t.Fatalf("risk-rejected order must not exist: %d %s", code, body)
	}

	// order creation: server-priced (request body only skuId) + payToken appears exactly once.
	oid := h.create(t, token, "sku_gem_60")
	d := h.getOrder(t, token, oid)
	if d["status"] != "CREATED" || d["payToken"] == "" || d["amountCents"].(float64) != 600 ||
		d["currency"] != "CNY" || d["productId"] != "com.demo.gem60" {
		t.Fatalf("create snapshot = %v", d)
	}

	// ownership: another player gets 404 with no leak; the owner sees it.
	if code, body = h.do(t, other, http.MethodGet, "/v1/payments/orders/"+oid, "", nil); code != http.StatusNotFound ||
		!strings.Contains(body, "PAYMENT_ORDER_NOT_FOUND") {
		t.Fatalf("other get = %d %s", code, body)
	}
	if code, body = h.do(t, other, http.MethodGet, "/v1/payments/orders", "", nil); code != http.StatusOK ||
		strings.Contains(body, oid) {
		t.Fatalf("other list leaks order: %d %s", code, body)
	}

	// callback signature fail-closed: missing header / wrong key / tampered body all 403, the order stays CREATED.
	badBody := `{"orderId":"` + oid + `","paidAt":"2026-10-09T12:00:01Z"}`
	for _, tc := range []struct {
		name string
		hdr  map[string]string
		body string
	}{
		{"缺签名头", nil, badBody},
		{"错密钥", map[string]string{"X-Payment-Signature": payConcSign("wrong", badBody)}, badBody},
		{"篡改 body", map[string]string{"X-Payment-Signature": payConcSign(payConcSecret, badBody)}, `{"orderId":"` + oid + `","paidAt":"2026-10-09T99:99:99Z"}`},
	} {
		code, body = h.do(t, "", http.MethodPost, "/v1/payments/callback", tc.body, tc.hdr)
		if code != http.StatusForbidden || !strings.Contains(body, "PAYMENT_INVALID_SIGNATURE") {
			t.Fatalf("%s = %d %s", tc.name, code, body)
		}
		if d = h.getOrder(t, token, oid); d["status"] != "CREATED" {
			t.Fatalf("%s 后订单应停 CREATED: %v", tc.name, d)
		}
	}
	// callback for an unknown order → 404 PAYMENT_ORDER_NOT_FOUND.
	code, body = h.do(t, "", http.MethodPost, "/v1/payments/callback",
		`{"orderId":"order_nope"}`, map[string]string{"X-Payment-Signature": payConcSign(payConcSecret, `{"orderId":"order_nope"}`)})
	if code != http.StatusNotFound || !strings.Contains(body, "PAYMENT_ORDER_NOT_FOUND") {
		t.Fatalf("unknown order callback = %d %s", code, body)
	}

	// signed callback (delivery succeeds) → DELIVERED; paidAt comes from the callback body; the response carries no payToken.
	code, body = h.callback(t, oid, "2026-10-09T12:00:30Z", payConcSecret)
	if code != http.StatusOK {
		t.Fatalf("callback = %d %s", code, body)
	}
	var cbOut struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &cbOut); err != nil {
		t.Fatal(err)
	}
	if _, hasToken := cbOut.Data["payToken"]; cbOut.Data["status"] != "DELIVERED" ||
		cbOut.Data["paidAt"] == "" || cbOut.Data["deliveredAt"] == "" || hasToken {
		t.Fatalf("callback snapshot = %v", cbOut.Data)
	}
	if h.deliveries != 1 {
		t.Fatalf("deliveries = %d, want 1", h.deliveries)
	}
	// push events: paid + delivered in order, payload contains only orderId.
	if len(h.events) != 2 || h.events[0] != `payment.paid|{"orderId":"`+oid+`"}` ||
		h.events[1] != `payment.delivered|{"orderId":"`+oid+`"}` {
		t.Fatalf("events = %v", h.events)
	}

	// duplicate callback: idempotent 200 acceptance, no second delivery, no re-pushed events.
	code, body = h.callback(t, oid, "2026-10-09T12:00:30Z", payConcSecret)
	if code != http.StatusOK || h.deliveries != 1 || len(h.events) != 2 {
		t.Fatalf("replay = %d deliveries=%d events=%d", code, h.deliveries, len(h.events))
	}

	// broken order: delivery failure stays PAID without being lost; reconciliation re-delivery recovers it; a recovered order no longer enters reconciliation.
	*h.fail = true
	oid2 := h.create(t, token, "sku_gem_60")
	code, body = h.callback(t, oid2, "", payConcSecret)
	if code != http.StatusOK {
		t.Fatalf("stuck callback = %d %s", code, body)
	}
	if d = h.getOrder(t, token, oid2); d["status"] != "PAID" {
		t.Fatalf("stuck order = %v", d)
	}
	if len(h.events) != 3 || h.events[2] != `payment.paid|{"orderId":"`+oid2+`"}` {
		t.Fatalf("stuck events = %v", h.events)
	}
	*h.fail = false
	if attempted, delivered := h.reconcile(useAlt); attempted != 1 || delivered != 1 {
		t.Fatalf("reconcile = (%d,%d)", attempted, delivered)
	}
	if d = h.getOrder(t, token, oid2); d["status"] != "DELIVERED" {
		t.Fatalf("recovered = %v", d)
	}
	if len(h.events) != 4 || h.events[3] != `payment.delivered|{"orderId":"`+oid2+`"}` {
		t.Fatalf("recovered events = %v", h.events)
	}
	if attempted, delivered := h.reconcile(useAlt); attempted != 0 || delivered != 0 {
		t.Fatalf("second reconcile = (%d,%d)", attempted, delivered)
	}

	// close: CREATED → CLOSED; after closing, callbacks are accepted idempotently and stay CLOSED; DELIVERED cannot be closed.
	oid3 := h.create(t, token, "sku_gem_60")
	if err := h.closeOrder(useAlt, oid3); err != nil {
		t.Fatalf("close: %v", err)
	}
	if d = h.getOrder(t, token, oid3); d["status"] != "CLOSED" {
		t.Fatalf("closed = %v", d)
	}
	code, body = h.callback(t, oid3, "", payConcSecret)
	if code != http.StatusOK {
		t.Fatalf("callback after close = %d %s", code, body)
	}
	if d = h.getOrder(t, token, oid3); d["status"] != "CLOSED" {
		t.Fatalf("after close callback = %v", d)
	}
	if err := h.closeOrder(useAlt, oid); err == nil || err.Error() != "PAYMENT_ORDER_STATE" {
		t.Fatalf("close delivered = %v", err)
	}

	// list: updatedAt descending; payToken is never handed out.
	code, body = h.do(t, token, http.MethodGet, "/v1/payments/orders", "", nil)
	if code != http.StatusOK {
		t.Fatalf("list = %d %s", code, body)
	}
	var page struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data.Items) != 3 {
		t.Fatalf("list = %d items, want 3", len(page.Data.Items))
	}
	for i, it := range page.Data.Items {
		if _, ok := it["payToken"]; ok {
			t.Fatalf("list leaks payToken: %v", it)
		}
		if i > 0 && page.Data.Items[i-1]["updatedAt"].(string) < it["updatedAt"].(string) {
			t.Fatalf("list not desc: %v", page.Data.Items)
		}
	}
}

// TestPaymentsContractConformance: two implementations × one contract, identical assertions.
func TestPaymentsContractConformance(t *testing.T) {
	for _, impl := range []struct {
		name   string
		useAlt bool
	}{
		{"teller", false},
		{"teller-alt", true},
	} {
		t.Run(impl.name, func(t *testing.T) {
			runPaymentsContract(t, newPaymentsHarness(t, impl.useAlt, payConcAdminToken), impl.useAlt)
		})
	}
}

// runPaymentsAdmin is the admin-plane contract chain (v1.2): credentials fail-closed → SKU registration → global search
// (filtering + pagination) → admin detail → broken-order re-delivery → refund/correction (idempotent + amount semantics).
// The same scenarios are asserted identically against both implementations (isomorphic to the player-facing conformance).
func runPaymentsAdmin(t *testing.T, h *paymentsHarness, useAlt bool) {
	t.Helper()
	token := h.login(t, "admin_buyer_conc")

	// credentials fail-closed: missing/wrong credentials all 401, leaking nothing beyond endpoint existence.
	if code, body := h.doAdmin(t, "", http.MethodGet, "/v1/payments/admin/orders", ""); code != http.StatusUnauthorized ||
		!strings.Contains(body, "COMMON_UNAUTHENTICATED") {
		t.Fatalf("admin anon = %d %s, want 401", code, body)
	}
	if code, _ := h.doAdmin(t, "wrong-token", http.MethodGet, "/v1/payments/admin/orders", ""); code != http.StatusUnauthorized {
		t.Fatalf("admin wrong token = %d, want 401", code)
	}

	// route shape: unknown admin-plane path → 404 (with correct credentials).
	if code, _ := h.doAdmin(t, payConcAdminToken, http.MethodGet, "/v1/payments/admin/telemetry", ""); code != http.StatusNotFound {
		t.Fatalf("admin unknown path = %d, want 404", code)
	}

	// SKU registration: valid → 200 with the sku; visible on the player face right after; invalid body → 400.
	code, body := h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/skus",
		`{"skuId":"sku_admin_gem","productId":"com.demo.gem","form":"DIRECT_PURCHASE","amountCents":888,"currency":"CNY"}`)
	if code != http.StatusOK || !strings.Contains(body, `"amountCents":888`) {
		t.Fatalf("admin add sku = %d %s", code, body)
	}
	if code, body = h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/skus",
		`{"skuId":"","productId":"com.demo.gem","form":"DIRECT_PURCHASE","amountCents":1,"currency":"CNY"}`); code != http.StatusBadRequest {
		t.Fatalf("admin add sku bad = %d %s", code, body)
	}
	if code, body = h.do(t, token, http.MethodGet, "/v1/payments/skus", "", nil); code != http.StatusOK ||
		!strings.Contains(body, `"id":"sku_admin_gem"`) {
		t.Fatalf("player sees registered sku = %d %s", code, body)
	}

	// order + callback (DELIVERED) builds the material for the global search.
	oid := h.create(t, token, "sku_admin_gem")
	if code, body = h.callback(t, oid, "2026-10-09T12:00:30Z", payConcSecret); code != http.StatusOK {
		t.Fatalf("admin callback = %d %s", code, body)
	}

	// admin detail: DELIVERED + accountId + gameId, payToken is never handed out.
	code, body = h.doAdmin(t, payConcAdminToken, http.MethodGet, "/v1/payments/admin/orders/"+oid, "")
	if code != http.StatusOK || !strings.Contains(body, `"status":"DELIVERED"`) ||
		!strings.Contains(body, `"gameId":"game_demo"`) || !strings.Contains(body, `"accountId":"acc_`) ||
		strings.Contains(body, "payToken") {
		t.Fatalf("admin get order = %d %s", code, body)
	}
	// admin detail for an unknown order → 404.
	if code, _ = h.doAdmin(t, payConcAdminToken, http.MethodGet, "/v1/payments/admin/orders/order_nope", ""); code != http.StatusNotFound {
		t.Fatalf("admin get missing = %d, want 404", code)
	}

	// global search: gameId filter hits, accountId filter hits, status=CREATED is empty, no filter includes the order.
	code, body = h.doAdmin(t, payConcAdminToken, http.MethodGet, "/v1/payments/admin/orders?gameId=game_demo", "")
	if code != http.StatusOK || !strings.Contains(body, oid) {
		t.Fatalf("admin list by game = %d %s", code, body)
	}
	code, body = h.doAdmin(t, payConcAdminToken, http.MethodGet, "/v1/payments/admin/orders?status=CREATED", "")
	if code != http.StatusOK || strings.Contains(body, oid) {
		t.Fatalf("admin list by status CREATED should be empty: %d %s", code, body)
	}
	code, body = h.doAdmin(t, payConcAdminToken, http.MethodGet, "/v1/payments/admin/orders?accountId=nobody", "")
	if code != http.StatusOK || !strings.Contains(body, `"items":[]`) {
		t.Fatalf("admin list by account=nobody = %d %s", code, body)
	}

	// broken-order re-delivery: stuck at PAID (delivery failed) → re-delivery succeeds → DELIVERED; re-delivering DELIVERED again → 409.
	*h.fail = true
	oid2 := h.create(t, token, "sku_admin_gem")
	if code, body = h.callback(t, oid2, "", payConcSecret); code != http.StatusOK {
		t.Fatalf("stuck admin callback = %d %s", code, body)
	}
	*h.fail = false
	code, body = h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/orders/"+oid2+"/redeliver", "")
	if code != http.StatusOK || !strings.Contains(body, `"redelivered":true`) ||
		!strings.Contains(body, `"status":"DELIVERED"`) {
		t.Fatalf("admin redeliver = %d %s", code, body)
	}
	if code, body = h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/orders/"+oid2+"/redeliver", ""); code != http.StatusConflict ||
		!strings.Contains(body, "PAYMENT_ORDER_STATE") {
		t.Fatalf("admin redeliver delivered = %d %s, want 409", code, body)
	}

	// refund: REFUND for the full amount → registered; a repeated identical action is idempotent and returns the existing one; an amount over paid → 400;
	// an unpaid order (CREATED) → 409.
	code, body = h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/orders/"+oid+"/refund",
		`{"action":"REFUND","amountCents":888,"reason":"test refund"}`)
	if code != http.StatusOK || !strings.Contains(body, `"action":"REFUND"`) ||
		!strings.Contains(body, `"amountCents":888`) {
		t.Fatalf("admin refund = %d %s", code, body)
	}
	if code, body = h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/orders/"+oid+"/refund",
		`{"action":"REFUND","amountCents":888,"reason":"again"}`); code != http.StatusOK {
		t.Fatalf("admin refund idempotent = %d %s", code, body)
	}
	// the amount-over-paid case is triggered via the unregistered action (CORRECTION) → 400 (REFUND is already taken by the idempotent path).
	if code, body = h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/orders/"+oid+"/refund",
		`{"action":"CORRECTION","amountCents":9999,"reason":"over"}`); code != http.StatusBadRequest {
		t.Fatalf("admin refund over = %d %s, want 400", code, body)
	}
	if code, body = h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/orders/"+oid+"/refund",
		`{"action":"CORRECTION","amountCents":100,"reason":"adj"}`); code != http.StatusOK ||
		!strings.Contains(body, `"action":"CORRECTION"`) {
		t.Fatalf("admin correction = %d %s", code, body)
	}
	oid3 := h.create(t, token, "sku_admin_gem") // unpaid CREATED
	if code, body = h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/orders/"+oid3+"/refund",
		`{"action":"REFUND","amountCents":1,"reason":"nope"}`); code != http.StatusConflict ||
		!strings.Contains(body, "PAYMENT_ORDER_STATE") {
		t.Fatalf("admin refund unpaid = %d %s, want 409", code, body)
	}
}

// TestPaymentsAdminConformance is admin-plane v1.2: two implementations × one admin contract, identical assertions.
func TestPaymentsAdminConformance(t *testing.T) {
	for _, impl := range []struct {
		name   string
		useAlt bool
	}{
		{"teller", false},
		{"teller-alt", true},
	} {
		t.Run(impl.name, func(t *testing.T) {
			runPaymentsAdmin(t, newPaymentsHarness(t, impl.useAlt, payConcAdminToken), impl.useAlt)
		})
	}
}

// TestPaymentsAdminFailClosed: admin credentials unconfigured = admin endpoints always 401 (no exposed surface).
func TestPaymentsAdminFailClosed(t *testing.T) {
	for _, impl := range []struct {
		name   string
		useAlt bool
	}{
		{"teller", false},
		{"teller-alt", true},
	} {
		t.Run(impl.name, func(t *testing.T) {
			h := newPaymentsHarness(t, impl.useAlt, payConcAdminMissing)
			if code, body := h.doAdmin(t, payConcAdminToken, http.MethodGet, "/v1/payments/admin/orders", ""); code != http.StatusUnauthorized ||
				!strings.Contains(body, "COMMON_UNAUTHENTICATED") {
				t.Fatalf("admin unconfigured = %d %s, want 401", code, body)
			}
		})
	}
}

// TestPaymentsSkuScopeIsolation v1.3: global SKUs are visible and purchasable across scopes (zero history change);
// scoped SKUs are visible and purchasable only in the registered (gameID, env); hidden from cross-scope lists + order creation 404.
// Both implementations share the same wire scenarios and assertions.
func TestPaymentsSkuScopeIsolation(t *testing.T) {
	for _, impl := range []struct {
		name   string
		useAlt bool
	}{
		{"teller", false},
		{"teller-alt", true},
	} {
		t.Run(impl.name, func(t *testing.T) {
			h := newPaymentsHarness(t, impl.useAlt, payConcAdminToken)
			h.addSkuScoped(impl.useAlt, "sku_global", "com.demo.global", "DIRECT_PURCHASE", 100, "CNY", "", "")
			h.addSkuScoped(impl.useAlt, "sku_scoped", "com.demo.scoped", "DIRECT_PURCHASE", 200, "CNY", "game_demo", "prod")
			h.addSkuScoped(impl.useAlt, "sku_game_wide", "com.demo.gamewide", "DIRECT_PURCHASE", 300, "CNY", "game_demo", "")

			token := h.login(t, "scope_buyer")
			hdrOther := map[string]string{"X-Courier-Game-Id": "game_other", "X-Courier-Env": "prod"}
			otherToken := h.loginWithHeaders(t, "scope_buyer_other", hdrOther)
			hdrDev := map[string]string{"X-Courier-Game-Id": "game_demo", "X-Courier-Env": "dev"}
			devToken := h.loginWithHeaders(t, "scope_buyer_dev", hdrDev)
			// correct scope: all three SKU kinds visible; both global and scoped can be ordered.
			code, body := h.do(t, token, http.MethodGet, "/v1/payments/skus", "", nil)
			if code != http.StatusOK || !strings.Contains(body, `"id":"sku_global"`) ||
				!strings.Contains(body, `"id":"sku_scoped"`) || !strings.Contains(body, `"id":"sku_game_wide"`) {
				t.Fatalf("matching scope skus = %d %s", code, body)
			}
			h.create(t, token, "sku_global")
			h.create(t, token, "sku_scoped")

			// cross scope: the scoped SKU is hidden, global remains (zero historical behaviour change), ordering scoped = 404.
			hdr := hdrOther
			code, body = h.do(t, otherToken, http.MethodGet, "/v1/payments/skus", "", hdr)
			if code != http.StatusOK || strings.Contains(body, `"id":"sku_scoped"`) ||
				strings.Contains(body, `"id":"sku_game_wide"`) || !strings.Contains(body, `"id":"sku_global"`) {
				t.Fatalf("other game skus = %d %s", code, body)
			}
			code, body = h.do(t, otherToken, http.MethodPost, "/v1/payments/orders", `{"skuId":"sku_scoped"}`, hdr)
			if code != http.StatusNotFound || !strings.Contains(body, "PAYMENT_SKU_NOT_FOUND") {
				t.Fatalf("cross-game order = %d %s, want 404 sku not found", code, body)
			}

			// same game, different env: the env-exact scoped SKU is hidden; the game-wide SKU stays visible and purchasable.
			hdr = hdrDev
			code, body = h.do(t, devToken, http.MethodGet, "/v1/payments/skus", "", hdr)
			if code != http.StatusOK || strings.Contains(body, `"id":"sku_scoped"`) ||
				!strings.Contains(body, `"id":"sku_game_wide"`) {
				t.Fatalf("other env skus = %d %s", code, body)
			}
			h.createWithHeaders(t, devToken, "sku_game_wide", hdr)

			// scoped admin-plane registration: env without gameId → 400 (guards against accidentally registering as global).
			code, body = h.doAdmin(t, payConcAdminToken, http.MethodPost, "/v1/payments/admin/skus",
				`{"skuId":"sku_env_only","productId":"com.demo.bad","form":"DIRECT_PURCHASE","amountCents":100,"currency":"CNY","env":"prod"}`)
			if code != http.StatusBadRequest {
				t.Fatalf("env-only sku = %d %s, want 400", code, body)
			}
		})
	}
}
