// telleralt admin-face HTTP (added in the v1.2 contract, additive only): /v1/payments/admin/*.
// An admin face isomorphic to teller's (the heterogeneity face is the event-ledger projection); consistency is carried by
// e2e/payments_conformance_test.go admin-face scenarios asserting both implementations identically.
package telleralt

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

// handleAdminSku registers / reprices an SKU (re-registering overwrites = a price change, existing orders unaffected).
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

// handleAdminListOrders global order search: gameId/status/accountId filters + bounded pagination.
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

	type row struct {
		e *journalEntry
		v orderView
	}
	p.mu.Lock()
	rows := make([]row, 0, len(p.orders))
	for _, e := range p.orders {
		v := projectOrder(e)
		if gameID != "" && e.GameID != gameID {
			continue
		}
		if status != "" && v.Status != status {
			continue
		}
		if accountID != "" && e.Owner != accountID {
			continue
		}
		rows = append(rows, row{e: e, v: v})
	}
	p.mu.Unlock()

	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].v.UpdatedAt.Equal(rows[j].v.UpdatedAt) {
			return rows[i].v.UpdatedAt.After(rows[j].v.UpdatedAt)
		}
		return rows[i].e.ID > rows[j].e.ID
	})
	if hasCursor {
		filtered := rows[:0]
		for _, it := range rows {
			if afterAdminCursor(it.v.UpdatedAt, it.e.ID, curTime, curID) {
				filtered = append(filtered, it)
			}
		}
		rows = filtered
	}

	next := ""
	if len(rows) > limit {
		next = encodeAdminCursor(rows[limit-1].v.UpdatedAt, rows[limit-1].e.ID)
		rows = rows[:limit]
	}
	dtos := make([]adminOrderDTO, 0, len(rows))
	for _, it := range rows {
		dtos = append(dtos, adminOrderDTOOf(it.e, it.v))
	}
	aggregation.WriteData(w, adminOrderPageDTO{Items: dtos, NextCursor: next})
}

// handleAdminGetOrder admin order detail (including the stalled PAID marker and refund registration facts).
func (p *PaymentsProvider) handleAdminGetOrder(w http.ResponseWriter, r *http.Request, orderID string) {
	traceID := middleware.TraceID(r.Context())
	p.mu.Lock()
	e, ok := p.orders[orderID]
	if !ok {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderNotFound, "订单不存在")
		return
	}
	dto := adminOrderDTOOf(e, projectOrder(e))
	p.mu.Unlock()
	aggregation.WriteData(w, dto)
}

// handleAdminRedeliver reconciliation redelivery of a stalled order: only PAID-stalled can be redelivered; DELIVERED/CLOSED return 409
// with no second delivery; unpaid CREATED returns 409. The delivery hook runs synchronously; the outcome goes to DELIVERED / stays PAID.
func (p *PaymentsProvider) handleAdminRedeliver(w http.ResponseWriter, r *http.Request, orderID string) {
	traceID := middleware.TraceID(r.Context())
	if orderID == "" {
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "orderId 缺失")
		return
	}
	p.mu.Lock()
	e, ok := p.orders[orderID]
	if !ok {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderNotFound, "订单不存在")
		return
	}
	status := projectOrder(e).Status
	p.mu.Unlock()
	if status != StatusPaid {
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderState,
			"仅停 PAID(已付未发)可重发,当前 "+status)
		return
	}
	now := p.clock()
	advanced, snap := p.deliverAndAdvance(e, now)
	if advanced {
		p.notify(EventDelivered, orderEventDTO{OrderID: e.ID}) // reconciliation-recovered redeliveries push too (v1.1)
	}
	aggregation.WriteData(w, map[string]any{"order": snap, "redelivered": advanced})
}

// handleAdminRefund refund/correction registration: REFUND / CORRECTION; the order must already be paid (paidAt non-
// empty); amount ≤ paid, ≤0 records the full amount; re-registering the same action = idempotent return of the existing record. Does not change the order status.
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
	e, ok := p.orders[orderID]
	if !ok {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderNotFound, "订单不存在")
		return
	}
	view := projectOrder(e)
	if view.PaidAt == nil {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderState, "订单未付款,不可退款")
		return
	}
	for _, rf := range e.Refunds {
		if rf.Action == action { // idempotent: re-registering the same action returns the existing record, no stacking
			agg := aggregateRefund(rf)
			p.mu.Unlock()
			aggregation.WriteData(w, adminRefundDTO{OrderID: orderID, Refund: agg})
			return
		}
	}
	amount := req.AmountCents
	if amount <= 0 {
		amount = e.Sku.AmountCents // ≤0 = record the full amount (what was paid)
	}
	if amount > e.Sku.AmountCents {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "退款金额不能超过实付")
		return
	}
	rf := refundRecord{Action: action, AmountCents: amount, Reason: req.Reason, At: p.clock()}
	e.Refunds = append(e.Refunds, rf)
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

func adminOrderDTOOf(e *journalEntry, v orderView) adminOrderDTO {
	dto := adminOrderDTO{
		ID:          e.ID,
		Status:      v.Status,
		AccountID:   e.Owner,
		GameID:      e.GameID,
		SkuID:       e.Sku.ID,
		ProductID:   e.Sku.ProductID,
		Form:        e.Sku.Form,
		AmountCents: e.Sku.AmountCents,
		Currency:    e.Sku.Currency,
		CreatedAt:   formatMilli(v.CreatedAt),
		UpdatedAt:   formatMilli(v.UpdatedAt),
	}
	if v.PaidAt != nil {
		dto.PaidAt = formatMilli(*v.PaidAt)
	}
	if v.DeliveredAt != nil {
		dto.DeliveredAt = formatMilli(*v.DeliveredAt)
	}
	if len(e.Refunds) > 0 {
		dto.Refunds = make([]adminRefundDTO, 0, len(e.Refunds))
		for _, rf := range e.Refunds {
			dto.Refunds = append(dto.Refunds, adminRefundDTO{OrderID: e.ID, Refund: aggregateRefund(rf)})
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
func afterAdminCursor(updatedAt time.Time, id string, curTime time.Time, curID string) bool {
	if !updatedAt.Equal(curTime) {
		return updatedAt.Before(curTime)
	}
	return id < curID
}
