// teller admin-face HTTP (added in the v1.2 contract, additive only): /v1/payments/admin/*.
//
// Zero change to the player/callback faces; the admin face uses a separate credential (Authorization: Bearer <AdminToken>,
// fail-closed 401), never routed through player Bearer scopes. The four endpoints:
//
//	POST /v1/payments/admin/skus                  register / reprice an SKU (server-side pricing)
//	GET  /v1/payments/admin/orders                global search (gameId/status/accountId + bounded pagination)
//	GET  /v1/payments/admin/orders/{orderId}      admin detail (including the stalled PAID marker)
//	POST /v1/payments/admin/orders/{orderId}/redeliver  reconciliation redelivery of a stalled order (stuck at PAID)
//	POST /v1/payments/admin/orders/{orderId}/refund     refund/correction registration (REFUND/CORRECTION)
//
// Amount semantics: the refund amount never exceeds what was paid (enforced by the endpoint); the EXECUTED/REJECTED status mapping and the
// payout base belong to the integrator (spawn admin adapter); this domain only records the offset fact — orthogonal to the order state machine.
package teller

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/middleware"
)

// fourForms the contract's four forms (order delivery targets).
var fourForms = map[string]bool{
	"DIRECT_PURCHASE":  true,
	"ACCOUNT_WALLET":   true,
	"GAME_WALLET":      true,
	"EXTERNAL_PAYMENT": true,
}

// serveAdmin admin-face dispatch: validate the admin credential first (fail-closed), then dispatch by path/method.
func (p *PaymentsProvider) serveAdmin(w http.ResponseWriter, r *http.Request) {
	traceID := middleware.TraceID(r.Context())
	if !p.adminAuthorized(r) {
		aggregation.WriteError(w, traceID, aggregation.CodeUnauthenticated, "管理凭证缺失或无效")
		return
	}
	path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, prefixPayments), "admin")
	switch {
	case path == "/skus" && r.Method == http.MethodPost:
		p.handleAdminSku(w, r)
	case path == "/orders" && r.Method == http.MethodGet:
		p.handleAdminListOrders(w, r)
	case strings.HasPrefix(path, "/orders/") && r.Method == http.MethodGet:
		p.handleAdminGetOrder(w, r, strings.TrimPrefix(path, "/orders/"))
	case strings.HasPrefix(path, "/orders/") && strings.HasSuffix(path, "/redeliver") && r.Method == http.MethodPost:
		p.handleAdminRedeliver(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "/orders/"), "/redeliver"))
	case strings.HasPrefix(path, "/orders/") && strings.HasSuffix(path, "/refund") && r.Method == http.MethodPost:
		p.handleAdminRefund(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "/orders/"), "/refund"))
	default:
		aggregation.WriteError(w, traceID, aggregation.CodeNotFound, "no route for "+r.URL.Path)
	}
}

// adminAuthorized admin credential check: Authorization: Bearer <AdminToken>.
// Unconfigured / missing header / wrong value are all false (fail-closed); constant-time comparison guards the timing side channel.
func (p *PaymentsProvider) adminAuthorized(r *http.Request) bool {
	if p.adminToken == "" {
		return false
	}
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, prefix) {
		return false
	}
	got := strings.TrimSpace(h[len(prefix):])
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(p.adminToken)) == 1
}

// handleAdminSku registers / reprices an SKU (re-registering overwrites = a price change, existing orders unaffected — the same
// semantics as AddSku, only adding the HTTP face). Server-side pricing facts; the integrator registers them per game ownership.
func (p *PaymentsProvider) handleAdminSku(w http.ResponseWriter, r *http.Request) {
	traceID := middleware.TraceID(r.Context())
	var req struct {
		SkuID       string `json:"skuId"`
		ProductID   string `json:"productId"`
		Form        string `json:"form"`
		AmountCents int64  `json:"amountCents"`
		Currency    string `json:"currency"`
		GameID      string `json:"gameId"`
		Env         string `json:"env"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "body 不可解析")
		return
	}
	if strings.TrimSpace(req.SkuID) == "" || strings.TrimSpace(req.ProductID) == "" ||
		strings.TrimSpace(req.Currency) == "" || !fourForms[req.Form] || req.AmountCents <= 0 {
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument,
			"sku 须为 {skuId,productId,form∈四形态,amountCents>0,currency}")
		return
	}
	req.GameID, req.Env = strings.TrimSpace(req.GameID), strings.TrimSpace(req.Env)
	if req.Env != "" && req.GameID == "" {
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument,
			"env 须与 gameId 同时给出(只给 env 会误登记为全局)")
		return
	}
	p.AddSkuScoped(req.SkuID, req.ProductID, req.Form, req.AmountCents, req.Currency, req.GameID, req.Env)
	aggregation.WriteData(w, map[string]any{
		"sku": skuDTO{
			ID: req.SkuID, ProductID: req.ProductID, Form: req.Form,
			AmountCents: req.AmountCents, Currency: req.Currency,
		},
		"gameId": req.GameID, "env": req.Env,
	})
}

// handleAdminListOrders global order search: gameId/status/accountId filters + bounded pagination
// (limit default 20 / max 100; nextCursor keyset = updatedAt+orderID base64).
// Sorted by updatedAt descending (consistent with the player-side list); payToken is not delivered.
func (p *PaymentsProvider) handleAdminListOrders(w http.ResponseWriter, r *http.Request) {
	traceID := middleware.TraceID(r.Context())
	q := r.URL.Query()
	gameID := q.Get("gameId")
	status := q.Get("status")
	accountID := q.Get("accountId")
	limit := 20
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "limit 须为正整数")
			return
		}
		if n > 100 {
			n = 100
		}
		limit = n
	}
	curTime, curID, hasCursor := decodeAdminCursor(q.Get("cursor"))

	p.mu.Lock()
	items := make([]orderRecord, 0, len(p.orders))
	for _, o := range p.orders {
		if gameID != "" && o.GameID != gameID {
			continue
		}
		if status != "" && o.Status != status {
			continue
		}
		if accountID != "" && o.Owner != accountID {
			continue
		}
		items = append(items, *o)
	}
	p.mu.Unlock()

	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
			return items[i].UpdatedAt.After(items[j].UpdatedAt)
		}
		return items[i].ID > items[j].ID
	})
	if hasCursor {
		filtered := items[:0]
		for _, it := range items {
			if afterAdminCursor(it, curTime, curID) {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}

	next := ""
	if len(items) > limit {
		next = encodeAdminCursor(items[limit-1].UpdatedAt, items[limit-1].ID)
		items = items[:limit]
	}
	dtos := make([]adminOrderDTO, 0, len(items))
	for i := range items {
		dtos = append(dtos, adminOrderDTOOf(&items[i]))
	}
	aggregation.WriteData(w, adminOrderPageDTO{Items: dtos, NextCursor: next})
}

// handleAdminGetOrder admin order detail (including the stalled PAID marker and refund registration facts).
func (p *PaymentsProvider) handleAdminGetOrder(w http.ResponseWriter, r *http.Request, orderID string) {
	traceID := middleware.TraceID(r.Context())
	p.mu.Lock()
	o, ok := p.orders[orderID]
	if !ok {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderNotFound, "订单不存在")
		return
	}
	dto := adminOrderDTOOf(o)
	p.mu.Unlock()
	aggregation.WriteData(w, dto)
}

// handleAdminRedeliver reconciliation redelivery of a stalled order: only PAID-stalled (paid, undelivered) orders can be redelivered; DELIVERED/CLOSED
// return 409 with no second delivery (idempotency red line); unpaid CREATED returns 409. The delivery hook runs synchronously, and the outcome goes to
// DELIVERED / stays PAID (the redelivered flag reports the fact honestly).
func (p *PaymentsProvider) handleAdminRedeliver(w http.ResponseWriter, r *http.Request, orderID string) {
	traceID := middleware.TraceID(r.Context())
	if orderID == "" {
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "orderId 缺失")
		return
	}
	p.mu.Lock()
	o, ok := p.orders[orderID]
	if !ok {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderNotFound, "订单不存在")
		return
	}
	status := o.Status
	p.mu.Unlock()
	if status != StatusPaid {
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderState,
			"仅停 PAID(已付未发)可重发,当前 "+status)
		return
	}
	now := p.clock()
	advanced, snap := p.deliverAndAdvance(o, now)
	if advanced {
		p.notify(EventDelivered, orderEventDTO{OrderID: o.ID}) // reconciliation-recovered redeliveries push too (v1.1)
	}
	aggregation.WriteData(w, map[string]any{"order": snap, "redelivered": advanced})
}

// handleAdminRefund refund/correction registration: REFUND / CORRECTION; the order must already be paid (paidAt non-
// empty, i.e. PAID/DELIVERED); amount ≤ paid, ≤0 records the full amount; re-registering the same action = idempotent return of the existing record.
// Only records the offset fact and never changes the order status (state-machine orthogonal); the EXECUTED/REJECTED mapping belongs to the integrator.
func (p *PaymentsProvider) handleAdminRefund(w http.ResponseWriter, r *http.Request, orderID string) {
	traceID := middleware.TraceID(r.Context())
	if orderID == "" {
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "orderId 缺失")
		return
	}
	var req struct {
		Action      string `json:"action"`
		AmountCents int64  `json:"amountCents"`
		Reason      string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "body 不可解析")
		return
	}
	action := strings.ToUpper(strings.TrimSpace(req.Action))
	if action == "" {
		action = "REFUND"
	}
	if action != "REFUND" && action != "CORRECTION" {
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "action 仅支持 REFUND/CORRECTION")
		return
	}

	p.mu.Lock()
	o, ok := p.orders[orderID]
	if !ok {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderNotFound, "订单不存在")
		return
	}
	if o.PaidAt == nil {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderState, "订单未付款,不可退款")
		return
	}
	for _, rf := range o.Refunds {
		if rf.Action == action { // idempotent: re-registering the same action returns the existing record, no stacking
			agg := aggregateRefund(rf)
			p.mu.Unlock()
			aggregation.WriteData(w, adminRefundDTO{OrderID: orderID, Refund: agg})
			return
		}
	}
	amount := req.AmountCents
	if amount <= 0 {
		amount = o.Sku.AmountCents // ≤0 = record the full amount (what was paid)
	}
	if amount > o.Sku.AmountCents {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "退款金额不能超过实付")
		return
	}
	rf := refundRecord{Action: action, AmountCents: amount, Reason: req.Reason, At: p.clock()}
	o.Refunds = append(o.Refunds, rf)
	o.UpdatedAt = rf.At
	p.persistLocked()
	p.mu.Unlock()

	aggregation.WriteData(w, adminRefundDTO{OrderID: orderID, Refund: aggregateRefund(rf)})
}

// ---- admin wire DTO (admin-face data model; payToken is not delivered) ----

type adminOrderDTO struct {
	ID          string           `json:"id"`
	Status      string           `json:"status"`
	AccountID   string           `json:"accountId"`
	GameID      string           `json:"gameId"`
	SkuID       string           `json:"skuId"`
	ProductID   string           `json:"productId"`
	Form        string           `json:"form"`
	AmountCents int64            `json:"amountCents"`
	Currency    string           `json:"currency"`
	CreatedAt   string           `json:"createdAt"`
	UpdatedAt   string           `json:"updatedAt"`
	PaidAt      string           `json:"paidAt,omitempty"`
	DeliveredAt string           `json:"deliveredAt,omitempty"`
	Refunds     []adminRefundDTO `json:"refunds,omitempty"`
}

type adminOrderPageDTO struct {
	Items      []adminOrderDTO `json:"items"`
	NextCursor string          `json:"nextCursor"`
}

type adminRefundDTO struct {
	OrderID string    `json:"orderId"`
	Refund  refundDTO `json:"refund"`
}

type refundDTO struct {
	Action      string `json:"action"`
	AmountCents int64  `json:"amountCents"`
	Reason      string `json:"reason"`
	At          string `json:"at"`
}

func adminOrderDTOOf(o *orderRecord) adminOrderDTO {
	dto := adminOrderDTO{
		ID:          o.ID,
		Status:      o.Status,
		AccountID:   o.Owner,
		GameID:      o.GameID,
		SkuID:       o.Sku.ID,
		ProductID:   o.Sku.ProductID,
		Form:        o.Sku.Form,
		AmountCents: o.Sku.AmountCents,
		Currency:    o.Sku.Currency,
		CreatedAt:   formatMilli(o.CreatedAt),
		UpdatedAt:   formatMilli(o.UpdatedAt),
	}
	if o.PaidAt != nil {
		dto.PaidAt = formatMilli(*o.PaidAt)
	}
	if o.DeliveredAt != nil {
		dto.DeliveredAt = formatMilli(*o.DeliveredAt)
	}
	if len(o.Refunds) > 0 {
		dto.Refunds = make([]adminRefundDTO, 0, len(o.Refunds))
		for _, rf := range o.Refunds {
			dto.Refunds = append(dto.Refunds, adminRefundDTO{OrderID: o.ID, Refund: aggregateRefund(rf)})
		}
	}
	return dto
}

func aggregateRefund(rf refundRecord) refundDTO {
	return refundDTO{Action: rf.Action, AmountCents: rf.AmountCents, Reason: rf.Reason, At: formatMilli(rf.At)}
}

// ---- pagination cursor (keyset = updatedAt + orderID, opaque base64) ----

func encodeAdminCursor(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(t.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func decodeAdminCursor(s string) (time.Time, string, bool) {
	if s == "" {
		return time.Time{}, "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", false
	}
	parts := strings.SplitN(string(b), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, "", false
	}
	t, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", false
	}
	return t, parts[1], true
}

// afterAdminCursor decides whether an order sorts strictly after the cursor (updatedAt descending, id descending as tiebreak).
func afterAdminCursor(o orderRecord, curTime time.Time, curID string) bool {
	if !o.UpdatedAt.Equal(curTime) {
		return o.UpdatedAt.Before(curTime)
	}
	return o.ID < curID
}
