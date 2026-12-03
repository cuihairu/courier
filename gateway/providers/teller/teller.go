// Package teller default payments provider (M5, contract docs/contract/payment.md).
//
// Capability domain payments (/v1/payments/*), player side (all Bearer):
//
//	GET  /v1/payments/skus                 list of purchasable SKUs (price table projection)
//	POST /v1/payments/orders               create order (server-side pricing; risk check first; returns CREATED + payToken)
//	GET  /v1/payments/orders               my orders (updatedAt descending)
//	GET  /v1/payments/orders/{orderId}     order detail (delivery awareness = polling)
//
// S2S channel callback (no Bearer, channel signature):
//
//	POST /v1/payments/callback             X-Payment-Signature = hex HMAC-SHA256(secret, rawBody)
//
// Security red lines enforced: server-side pricing (the request body carries only skuId); signature verification precedes body parsing, and any failure is
// 403 PAYMENT_INVALID_SIGNATURE (unconfigured secret = fail-closed, also 403); callbacks are idempotent
// (repeated acceptance of the same state returns 200 without a second delivery); on delivery failure the order stays PAID so nothing is lost, and the admin face's Reconcile
// redelivers during reconciliation (a broken delivery is recoverable). The four forms are only order annotations and produce no different state machine (contract payment.md).
package teller

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/scope"
)

// DefaultName registration name (the main.go default routing table points at it).
const DefaultName = "teller"

const prefixPayments = "/v1/payments/"

// Order status (contract state machine: CREATED → PAID → DELIVERED; CREATED/PAID → CLOSED).
const (
	StatusCreated   = "CREATED"
	StatusPaid      = "PAID"
	StatusDelivered = "DELIVERED"
	StatusClosed    = "CLOSED"
)

// Options constructor parameters.
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// Clock current time (order timestamps); default time.Now.
	Clock func() time.Time
	// RequireAuth auth middleware (main injects auth.RequireAuth(verifier));
	// nil = fail-closed (player endpoints always 401): forgetting to inject it must not turn into free access.
	RequireAuth func(http.Handler) http.Handler
	// ChannelSecret channel signature secret (S2S callback HMAC-SHA256; injected via environment at deployment).
	// Empty = fail-closed: callbacks always return 403 PAYMENT_INVALID_SIGNATURE.
	ChannelSecret string
	// AdminToken admin-face S2S credential (v1.2 admin endpoints /v1/payments/admin/*;
	// auth = Authorization: Bearer <token>, same convention as the in-repo warden S2S).
	// Empty = fail-closed: admin endpoints always 401 — unconfigured means not open (forgetting to inject it must not turn into an open admin face).
	AdminToken string
	// Deliver delivery hook (the integrator fulfills the order: items / credit / external confirmation; the contract requires per-order idempotency).
	// nil = the order is delivered as soon as it is recorded (bare sandbox run).
	Deliver func(Delivery) error
	// RiskCheck order-time risk check (large amounts / abnormal frequency; non-nil and returning err → 403 PAYMENT_RISK_REJECTED).
	// nil = no blocking.
	RiskCheck func(accountID string, amountCents int64) error
	// Notify push hook (v1.1 push events: payment.paid / payment.delivered, wired to chirp.Hub).
	// The payload carries only orderId (a broadcast hint; business fields belong to the pull endpoints); nil = no push.
	Notify func(eventType string, data any)
	// StateFile order state snapshot path (optional; empty = pure in-memory state, matching historical behavior).
	// When set: every order status change atomically writes a full snapshot (temp file + rename), and at construction an existing file is
	// replayed — restarts no longer lose unfinished orders (audit 2026-10-18 table 3 F77 phase 1,
	// zero external dependencies; phase 2 moves to the Options Store seam). A corrupted snapshot → HealthCheck
	// fail-closed, never silently starting from an empty state and losing orders. The SKU price table is not snapshotted: it is registered at admin-face startup.
	StateFile string
	// Store order state storage seam (F77 phase 2, decided 2026-10-19: byte-level full snapshot; optional,
	// nil = fall back to StateFile / pure in-memory). When set it takes precedence (with StateFile also set, the file is
	// neither read nor written): every order status change writes the full state via Save, and construction replays via Load — integrators wire
	// their deployment to DB / Redis / object storage. Returning ErrSnapshotMissing = first startup (equivalent to the file
	// not existing); other read errors and corrupted bytes are fail-closed the same way (HealthCheck → 503, never silently
	// starting from an empty state and losing orders). The seam only swaps bytes; the order structure stays inside the provider.
	Store OrderStore
}

// OrderStore order persistence seam (F77 phase 2, decided: byte blob shape). Only full snapshot
// bytes are exchanged; the order structure / key order / ownership index stay inside the provider — order fragments or
// event shapes must not leak into the seam (rejected options in research/decisions.md D-002).
type OrderStore interface {
	// Load reads back the bytes of the most recent Save; returns ErrSnapshotMissing when there is no snapshot.
	Load() ([]byte, error)
	// Save fully overwrites; implementations must guarantee that a failed write leaves no half-state (atomic / transactional).
	Save(b []byte) error
}

// ErrSnapshotMissing sentinel for a Store without a snapshot (first startup); Load implementations signal it via errors.Is.
var ErrSnapshotMissing = errors.New("teller: order store snapshot missing")

// Push event type (contract payment.md v1.1 "Push Events"; registered in events.md).
const (
	EventPaid      = "payment.paid"
	EventDelivered = "payment.delivered"
)

// Delivery delivery instruction (admin-face hook argument; AmountCents is the server-side pricing fact).
type Delivery struct {
	OrderID     string
	AccountID   string
	SkuID       string
	ProductID   string
	Form        string
	AmountCents int64
	Currency    string
}

type skuRecord struct {
	ID          string
	ProductID   string
	Form        string
	AmountCents int64
	Currency    string
	GameID      string // scope isolation dimension (v1.3; empty = global, zero change to historical deployment behavior)
	Env         string // scope isolation dimension (v1.3; empty = global, zero change to historical deployment behavior)
}

type orderRecord struct {
	ID          string
	Owner       string
	Status      string
	Sku         skuRecord
	GameID      string // X-Courier-Game-Id of the order's scope (v1.2 admin-face global search filter)
	CreatedAt   time.Time
	UpdatedAt   time.Time
	PaidAt      *time.Time
	DeliveredAt *time.Time
	PayToken    string
	Refunds     []refundRecord // v1.2 admin-face refund/correction records (orthogonal to the state machine, does not change status)
}

// refundRecord refund/correction registration fact (v1.2 admin face; orthogonal to the order state machine — does not change
// status/timestamps, only records the offset fact for admin reconciliation; the amount-not-exceeding-paid is enforced by the endpoint).
type refundRecord struct {
	Action      string // REFUND / CORRECTION
	AmountCents int64
	Reason      string
	At          time.Time
}

// PaymentsProvider order-delivery core flow (sandbox channel; real channels integrate over the same callback signature surface).
type PaymentsProvider struct {
	name          string
	clock         func() time.Time
	auth          func(http.Handler) http.Handler
	channelSecret string
	adminToken    string
	deliver       func(Delivery) error
	riskCheck     func(string, int64) error
	notify        func(eventType string, data any)

	mu      sync.Mutex
	skus    map[string]skuRecord // skuID → price table (admin-face registration)
	skuSeq  []string             // registration order (list projection order)
	orders  map[string]*orderRecord
	byOwner map[string][]string // accountID → registration-order orderIDs

	// inflight registers per-order in-delivery semaphores: while the deliver hook runs outside the lock, a same-order
	// CloseOrder waits here for the final outcome and rules on it — preventing the close intent from being bypassed by the out-of-lock delivery window
	// (audit 2026-11-12 P1; externally observable behavior matches the original in-lock execution).
	inflight map[string]chan struct{}

	stateFile string     // StateFile snapshot path (empty = pure in-memory)
	store     OrderStore // phase-2 storage seam (nil = unconfigured; when non-nil it takes precedence over stateFile)
	stateErr  error      // snapshot replay/write failure (HealthCheck fail-closed, never silently loses orders)
}

// New builds the payments provider.
func New(opts Options) *PaymentsProvider {
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	authMW := func(next http.Handler) http.Handler {
		// fail-closed: reject everything when the auth middleware is not injected (contract: player endpoints all require Bearer).
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeUnauthenticated, "not authenticated")
		})
	}
	if opts.RequireAuth != nil {
		authMW = opts.RequireAuth
	}
	if opts.Notify == nil {
		opts.Notify = func(string, any) {} // default no-op: no channel wired = no push (polling fallback)
	}
	p := &PaymentsProvider{
		name:          opts.Name,
		clock:         opts.Clock,
		auth:          authMW,
		channelSecret: opts.ChannelSecret,
		adminToken:    opts.AdminToken,
		deliver:       opts.Deliver,
		riskCheck:     opts.RiskCheck,
		notify:        opts.Notify,
		stateFile:     opts.StateFile,
		store:         opts.Store,
		skus:          make(map[string]skuRecord),
		orders:        make(map[string]*orderRecord),
		byOwner:       make(map[string][]string),
		inflight:      make(map[string]chan struct{}),
	}
	p.loadState()
	return p
}

// snapshot snapshot shape: all orders (a restart replay restores both unfinished and finished orders).
// The SKU price table is not snapshotted (registered at admin-face startup).
type snapshot struct {
	Orders map[string]*orderRecord `json:"orders"`
}

// loadState replays the snapshot (when StateFile is configured). Not existing = first startup; corrupted/unreadable =
// record stateErr → HealthCheck fail-closed, never silently starting from an empty state and losing orders; ops deletes the file and restarts.
func (p *PaymentsProvider) loadState() {
	if p.store != nil {
		b, err := p.store.Load()
		if err != nil {
			if !errors.Is(err, ErrSnapshotMissing) {
				p.stateErr = err // a storage fault must not silently start from an empty state
			}
			return
		}
		var s snapshot
		if err := json.Unmarshal(b, &s); err != nil {
			p.stateErr = err
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		p.restoreLocked(s.Orders)
		return
	}
	if p.stateFile == "" {
		return
	}
	b, err := os.ReadFile(p.stateFile)
	if err != nil {
		if !os.IsNotExist(err) {
			p.stateErr = err
		}
		return
	}
	var s snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		p.stateErr = err
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.restoreLocked(s.Orders)
}

// restoreLocked rebuilds the order table and ownership index from a snapshot (requires holding p.mu).
func (p *PaymentsProvider) restoreLocked(orders map[string]*orderRecord) {
	p.orders = make(map[string]*orderRecord, len(orders))
	p.byOwner = make(map[string][]string)
	for id, o := range orders {
		if o == nil {
			continue
		}
		o.ID = id // trust the snapshot key to guard against a key/record ID mismatch
		p.orders[id] = o
		p.byOwner[o.Owner] = append(p.byOwner[o.Owner], id)
	}
}

// persistLocked atomically writes the full snapshot (temp file + rename; requires holding p.mu). A failure records
// stateErr → HealthCheck fail-closed. Once stateErr is non-nil there are no more retries (to avoid repeatedly writing corrupt data);
// HealthCheck surfaces it to ops.
func (p *PaymentsProvider) persistLocked() {
	if p.stateErr != nil || (p.store == nil && p.stateFile == "") {
		return
	}
	b, err := json.Marshal(snapshot{Orders: p.orders})
	if err != nil {
		p.stateErr = err
		return
	}
	if p.store != nil {
		if serr := p.store.Save(b); serr != nil {
			p.stateErr = serr
		}
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(p.stateFile), ".courier-orders-*.tmp")
	if err != nil {
		p.stateErr = err
		return
	}
	name := tmp.Name()
	if _, werr := tmp.Write(b); werr != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		p.stateErr = werr
		return
	}
	if cerr := tmp.Close(); cerr != nil {
		_ = os.Remove(name)
		p.stateErr = cerr
		return
	}
	if ren := os.Rename(name, p.stateFile); ren != nil {
		_ = os.Remove(name)
		p.stateErr = ren
	}
}

// Name provider identifier.
func (p *PaymentsProvider) Name() string { return p.name }

// Capability capability domain: payments.
func (p *PaymentsProvider) Capability() providers.Capability { return providers.CapPayments }

// HealthCheck in-memory storage is always available.
func (p *PaymentsProvider) HealthCheck(_ context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stateErr != nil {
		return fmt.Errorf("teller: order state snapshot unavailable: %w", p.stateErr)
	}
	return nil
}

// ---- admin face (price table registration / reconciliation; not routed through the player face) ----

// AddSku registers a price table entry (SKUs are defined by the integrator; re-registering overwrites = a price change, existing orders are unaffected).
// No scope = globally visible (zero change to historical deployment behavior); for isolation see AddSkuScoped.
func (p *PaymentsProvider) AddSku(id, productID, form string, amountCents int64, currency string) {
	p.AddSkuScoped(id, productID, form, amountCents, currency, "", "")
}

// AddSkuScoped registers a scope-isolated price table entry (gameID+env, the scope.md tuple).
// If either gameID or env is empty it registers as global (backward compatible: the integrator's legacy semantics without scope isolation).
func (p *PaymentsProvider) AddSkuScoped(id, productID, form string, amountCents int64, currency, gameID, env string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.skus[id]; !ok {
		p.skuSeq = append(p.skuSeq, id)
	}
	p.skus[id] = skuRecord{
		ID: id, ProductID: productID, Form: form,
		AmountCents: amountCents, Currency: currency, GameID: gameID, Env: env,
	}
}

// Reconcile reconciliation redelivery: enumerates orders stalled at PAID (paid but undelivered) and retries delivery one by one (delivery idempotency is
// guaranteed by the integrator's hook as fallback); returns (attempts, successes). This is where a broken delivery becomes reconciliation-recoverable.
// The delivery hook runs outside the lock (audit 2026-11-11 P1); the status is re-checked before committing, and orders closed by the admin face
// in the meantime are no longer advanced (the fulfillment fact is covered by the integrator's idempotency).
func (p *PaymentsProvider) Reconcile() (attempted, delivered int) {
	p.mu.Lock()
	type stuckOrder struct {
		id string
		at time.Time
	}
	var stuck []stuckOrder
	for _, o := range p.orders {
		if o.Status == StatusPaid {
			stuck = append(stuck, stuckOrder{id: o.ID, at: o.CreatedAt})
		}
	}
	sort.Slice(stuck, func(i, j int) bool { return stuck[i].at.Before(stuck[j].at) })
	now := p.clock()
	p.mu.Unlock()

	var recovered []string
	for _, s := range stuck {
		p.mu.Lock()
		o := p.orders[s.id]
		if o == nil || o.Status != StatusPaid {
			p.mu.Unlock()
			continue
		}
		p.mu.Unlock()
		attempted++
		if ok, _ := p.deliverAndAdvance(o, now); ok {
			delivered++
			recovered = append(recovered, s.id)
		}
	}
	// Deliveries recovered by reconciliation also push delivered (v1.1: including reconciliation-recovered redeliveries).
	for _, id := range recovered {
		p.notify(EventDelivered, orderEventDTO{OrderID: id})
	}
	return attempted, delivered
}

// CodeError admin-face error: carries the contract error code (the caller uses it to write the response envelope).
type CodeError struct{ Code string }

func (e *CodeError) Error() string { return e.Code }

// CloseOrder admin-face order close: CREATED/PAID → CLOSED; delivered orders cannot be closed (409 PAYMENT_ORDER_STATE).
// While a delivery is in flight, wait for the final outcome and rule on it (audit 2026-11-12 P1: the original implementation was mutually exclusive with delivery on
// p.mu, so the close intent could not be bypassed by the out-of-lock delivery window; the inflight wait restores that same semantics).
func (p *PaymentsProvider) CloseOrder(orderID string) error {
	for {
		p.mu.Lock()
		o, ok := p.orders[orderID]
		if !ok {
			p.mu.Unlock()
			return &CodeError{Code: aggregation.CodePaymentOrderNotFound}
		}
		if o.Status == StatusDelivered {
			p.mu.Unlock()
			return &CodeError{Code: aggregation.CodePaymentOrderState}
		}
		if f, busy := p.inflight[orderID]; busy {
			// Same-order delivery in progress: wait for the final outcome and rule on it (delivery succeeded → 409; failed → the order can be closed).
			p.mu.Unlock()
			<-f
			continue
		}
		o.Status = StatusClosed
		o.UpdatedAt = p.clock()
		p.persistLocked()
		p.mu.Unlock()
		return nil
	}
}

// ---- HTTP: player endpoints (all Bearer) + S2S callback (channel signature) ----

// ServeHTTP dispatches /v1/payments/*; callback carries no Bearer (channel signature); admin/* uses the admin
// credential (Authorization: Bearer <AdminToken>, fail-closed 401); everything else is wrapped by auth.
func (p *PaymentsProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixPayments)
	if path == "callback" {
		p.handleCallback(w, r) // S2S: the signature is the authentication, no Bearer chain
		return
	}
	if path == "admin" || strings.HasPrefix(path, "admin/") {
		p.serveAdmin(w, r) // S2S admin face: separate credential, not the player Bearer chain
		return
	}
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *PaymentsProvider) route(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixPayments)
	switch {
	case path == "skus" && r.Method == http.MethodGet:
		p.handleSkus(w, r)
	case path == "orders" && r.Method == http.MethodPost:
		p.handleCreateOrder(w, r)
	case path == "orders" && r.Method == http.MethodGet:
		p.handleListOrders(w, r)
	case strings.HasPrefix(path, "orders/") && r.Method == http.MethodGet:
		p.handleGetOrder(w, r, strings.TrimPrefix(path, "orders/"))
	default:
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeNotFound, "no route for "+r.URL.Path)
	}
}

func (p *PaymentsProvider) handleSkus(w http.ResponseWriter, r *http.Request) {
	gameID, env := r.Header.Get(scope.HeaderGameID), r.Header.Get(scope.HeaderEnv)
	p.mu.Lock()
	items := make([]skuDTO, 0, len(p.skuSeq))
	for _, id := range p.skuSeq {
		s := p.skus[id]
		if !skuVisibleInScope(s, gameID, env) {
			continue // scoped SKUs must not leak across game/env
		}
		items = append(items, skuDTO{
			ID: s.ID, ProductID: s.ProductID, Form: s.Form,
			AmountCents: s.AmountCents, Currency: s.Currency,
		})
	}
	p.mu.Unlock()
	aggregation.WriteData(w, skuPageDTO{Items: items, NextCursor: ""})
}

func (p *PaymentsProvider) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SkuID string `json:"skuId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.SkuID) == "" {
		p.writeInvalid(w, r, "body 须为 {\"skuId\":\"...\"}")
		return
	}
	p.mu.Lock()
	sku, ok := p.skus[req.SkuID]
	if !ok || !skuVisibleInScope(sku, r.Header.Get(scope.HeaderGameID), r.Header.Get(scope.HeaderEnv)) {
		p.mu.Unlock()
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodePaymentSkuNotFound, "sku 不可购: "+req.SkuID)
		return
	}
	// The risk check reads pricing inside the lock and executes outside it? Contract semantics: a rejection means no order. It runs after the pricing facts are taken.
	amount := sku.AmountCents
	p.mu.Unlock()

	id, _ := auth.FromContext(r.Context())
	if p.riskCheck != nil {
		if err := p.riskCheck(id.AccountID, amount); err != nil {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodePaymentRiskRejected, "风控前置拒绝: "+err.Error())
			return
		}
	}

	now := p.clock()
	o := &orderRecord{
		Owner:     id.AccountID,
		Status:    StatusCreated,
		Sku:       sku,
		GameID:    r.Header.Get("X-Courier-Game-Id"), // order-time scope snapshot (admin-face global search filter)
		CreatedAt: now,
		UpdatedAt: now,
		PayToken:  "sbox_" + hexfnv(now, id.AccountID+"|"+req.SkuID),
	}
	p.mu.Lock()
	// The ID is generated and checked for collision inside the lock, atomic with persistence (audit 2026-10-18 table 1 #5: the old hexfnv 16-hex
	// could collide and overwrite an existing order; with UUIDv7 + the collision check overwriting is impossible).
	oid, err := p.nextOrderID(now)
	if err != nil {
		p.mu.Unlock()
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeInternal, "internal error")
		return
	}
	o.ID = oid
	p.orders[o.ID] = o
	p.byOwner[o.Owner] = append(p.byOwner[o.Owner], o.ID)
	dto := orderDTOOf(o, true) // response snapshot taken inside the lock (audit 2026-11-11 P1: reading order fields after Unlock races with callback writes from another endpoint)
	p.persistLocked()
	p.mu.Unlock()
	aggregation.WriteData(w, dto)
}

func (p *PaymentsProvider) handleListOrders(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.FromContext(r.Context())
	p.mu.Lock()
	items := make([]orderDTO, 0)
	for _, oid := range p.byOwner[id.AccountID] {
		items = append(items, orderDTOOf(p.orders[oid], false))
	}
	p.mu.Unlock()
	sort.SliceStable(items, func(i, j int) bool { return items[i].UpdatedAt > items[j].UpdatedAt })
	aggregation.WriteData(w, orderPageDTO{Items: items, NextCursor: ""})
}

func (p *PaymentsProvider) handleGetOrder(w http.ResponseWriter, r *http.Request, orderID string) {
	id, _ := auth.FromContext(r.Context())
	p.mu.Lock()
	o, ok := p.orders[orderID]
	if !ok || o.Owner != id.AccountID {
		// Ownership check: anything not owned by the caller is 404, no existence leak (contract red line 4).
		p.mu.Unlock()
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodePaymentOrderNotFound, "订单不存在")
		return
	}
	dto := orderDTOOf(o, false)
	p.mu.Unlock()
	aggregation.WriteData(w, dto)
}

// handleCallback S2S channel callback: signature verification precedes body parsing (the raw body feeds the HMAC);
// unconfigured secret / missing or mismatched signature = always 403 PAYMENT_INVALID_SIGNATURE (all forgeries rejected).
func (p *PaymentsProvider) handleCallback(w http.ResponseWriter, r *http.Request) {
	traceID := middleware.TraceID(r.Context())
	if r.Method != http.MethodPost {
		aggregation.WriteError(w, traceID, aggregation.CodeNotFound, "callback 须 POST")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		aggregation.WriteError(w, traceID, aggregation.CodePaymentInvalidSign, "body 不可读")
		return
	}
	if p.channelSecret == "" || !hmacEqual(p.channelSecret, raw, r.Header.Get("X-Payment-Signature")) {
		aggregation.WriteError(w, traceID, aggregation.CodePaymentInvalidSign, "签名校验失败")
		return
	}

	var req struct {
		OrderID string `json:"orderId"`
		PaidAt  string `json:"paidAt"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.OrderID == "" {
		aggregation.WriteError(w, traceID, aggregation.CodeInvalidArgument, "body 须为 {orderId,...}")
		return
	}

	p.mu.Lock()
	o, ok := p.orders[req.OrderID]
	if !ok {
		p.mu.Unlock()
		aggregation.WriteError(w, traceID, aggregation.CodePaymentOrderNotFound, "订单不存在")
		return
	}
	switch o.Status {
	case StatusPaid, StatusDelivered, StatusClosed:
		// Idempotent acceptance: repeated callbacks do not roll back and do not deliver twice (contract red line 3).
		dto := orderDTOOf(o, false) // snapshot taken inside the lock (audit 2026-11-11 P1: reading order fields after Unlock races with delivery writes)
		p.mu.Unlock()
		aggregation.WriteData(w, dto)
		return
	}
	paidAt := p.clock()
	if t, err := time.Parse(time.RFC3339, req.PaidAt); err == nil {
		paidAt = t
	}
	o.Status = StatusPaid
	o.PaidAt = &paidAt
	o.UpdatedAt = paidAt
	// The PAID acceptance fact is persisted before the delivery hook is released: delivery runs outside the lock, and on failure the order stays PAID awaiting reconciliation (contract red line 6);
	// a mid-way crash is repaired by reconciliation redelivery.
	p.persistLocked()
	p.mu.Unlock()

	deliveredNow, snap := p.deliverAndAdvance(o, paidAt) // delivery failure does not roll back PAID: stay PAID awaiting reconciliation (contract red line 6)

	// Pushes report only state transitions, not acceptance (idempotent repeated callbacks take the early return above and do not re-emit the event).
	p.notify(EventPaid, orderEventDTO{OrderID: o.ID})
	if deliveredNow {
		p.notify(EventDelivered, orderEventDTO{OrderID: o.ID})
	}

	// The callback itself has been accepted (200); delivery progress is observed via the order status (polling).
	aggregation.WriteData(w, snap)
}

// deliverAndAdvance delivers and advances the status. The delivery hook runs outside the lock (audit 2026-11-11
// P1: the original deliverOrderLocked called integrator code while holding p.mu, so a hook calling back into this provider self-deadlocked);
// after success it re-acquires the lock, advances to DELIVERED and persists, returning (whether this call moved it to DELIVERED,
// and the response's order snapshot — snapshots are always taken inside the lock). During delivery the order is registered in inflight, and a same-order
// CloseOrder waits for the final outcome and rules on it (audit 2026-11-12 P1: the close intent must not be bypassed by the
// out-of-lock delivery window); the pre-commit StatusPaid recheck stays as defense in depth (the normal path is already excluded via inflight).
func (p *PaymentsProvider) deliverAndAdvance(o *orderRecord, now time.Time) (bool, orderDTO) {
	p.mu.Lock()
	f := make(chan struct{})
	p.inflight[o.ID] = f
	p.mu.Unlock()

	err := error(nil)
	if p.deliver != nil {
		err = p.deliver(Delivery{ // the argument is a snapshot of creation-time immutable fields
			OrderID:     o.ID,
			AccountID:   o.Owner,
			SkuID:       o.Sku.ID,
			ProductID:   o.Sku.ProductID,
			Form:        o.Sku.Form,
			AmountCents: o.Sku.AmountCents,
			Currency:    o.Sku.Currency,
		})
	}

	p.mu.Lock()
	delete(p.inflight, o.ID)
	advanced := err == nil && o.Status == StatusPaid
	if advanced {
		o.Status = StatusDelivered
		o.DeliveredAt = &now
		o.UpdatedAt = now
		p.persistLocked()
	}
	snap := orderDTOOf(o, false) // snapshots are always taken inside the lock
	p.mu.Unlock()
	close(f)
	return advanced, snap
}

func (p *PaymentsProvider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeInvalidArgument, msg)
}

// hmacEqual constant-time comparison of hex(HMAC-SHA256(secret, rawBody)) against the request-header signature.
func hmacEqual(secret string, raw []byte, sig string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw)
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(strings.ToLower(strings.TrimSpace(sig))))
}

func hexfnv(t time.Time, seed string) string {
	h := uint64(1469598103934665603)
	s := t.UTC().Format(time.RFC3339Nano) + "|" + seed
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return hex.EncodeToString([]byte{
		byte(h >> 56), byte(h >> 48), byte(h >> 40), byte(h >> 32),
		byte(h >> 24), byte(h >> 16), byte(h >> 8), byte(h),
	})
}

// nextOrderID generates an unclaimed order ID (UUIDv7, contract payment.md "Order IDs";
// audit remediation 2026-10-18 table 1 #5). Must be called holding p.mu; the retry is only a fallback — with UUIDv7's
// 74 random bits, collision probability is negligible.
func (p *PaymentsProvider) nextOrderID(t time.Time) (string, error) {
	for i := 0; i < 5; i++ {
		raw, err := newUUIDv7(t)
		if err != nil {
			return "", err
		}
		id := "order_" + raw
		if _, exists := p.orders[id]; !exists {
			return id, nil
		}
	}
	raw, err := newUUIDv7(t.Add(time.Millisecond))
	if err != nil {
		return "", err
	}
	return "order_" + raw, nil // theoretically unreachable; never overwrites
}

// ---- wire DTO (contract data model, camelCase; default boundary outputs null / omits the field) ----

type skuDTO struct {
	ID          string `json:"id"`
	ProductID   string `json:"productId"`
	Form        string `json:"form"`
	AmountCents int64  `json:"amountCents"`
	Currency    string `json:"currency"`
}

type skuPageDTO struct {
	Items      []skuDTO `json:"items"`
	NextCursor string   `json:"nextCursor"`
}

// skuVisibleInScope a scoped SKU is visible and purchasable only under its registered (gameID, env); empty gameId =
// global (historical registration, visible to all scopes); non-empty gameId + empty env = visible across the whole game.
// Cross-scope is always treated as non-existent, without leaking SKU existence (same semantics as the order-ownership 404).
func skuVisibleInScope(s skuRecord, gameID, env string) bool {
	if s.GameID == "" {
		return s.Env == "" // env-only registrations are rejected at the admin face; treated as invisible here as fallback
	}
	if s.GameID != gameID {
		return false
	}
	return s.Env == "" || s.Env == env
}

type orderDTO struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	SkuID       string `json:"skuId"`
	ProductID   string `json:"productId"`
	Form        string `json:"form"`
	AmountCents int64  `json:"amountCents"`
	Currency    string `json:"currency"`
	PayToken    string `json:"payToken,omitempty"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
	PaidAt      string `json:"paidAt,omitempty"`
	DeliveredAt string `json:"deliveredAt,omitempty"`
}

type orderPageDTO struct {
	Items      []orderDTO `json:"items"`
	NextCursor string     `json:"nextCursor"`
}

// orderEventDTO push event payload (v1.1 minimal hint: orderId only; the broadcast channel has no ownership and business fields are not delivered).
type orderEventDTO struct {
	OrderID string `json:"orderId"`
}

// orderDTOOf order snapshot; withToken controls whether payToken is returned (contract: it appears only once).
func orderDTOOf(o *orderRecord, withToken bool) orderDTO {
	dto := orderDTO{
		ID:          o.ID,
		Status:      o.Status,
		SkuID:       o.Sku.ID,
		ProductID:   o.Sku.ProductID,
		Form:        o.Sku.Form,
		AmountCents: o.Sku.AmountCents,
		Currency:    o.Sku.Currency,
		CreatedAt:   formatMilli(o.CreatedAt),
		UpdatedAt:   formatMilli(o.UpdatedAt),
	}
	if withToken {
		dto.PayToken = o.PayToken
	}
	if o.PaidAt != nil {
		dto.PaidAt = formatMilli(*o.PaidAt)
	}
	if o.DeliveredAt != nil {
		dto.DeliveredAt = formatMilli(*o.DeliveredAt)
	}
	return dto
}

func formatMilli(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}
