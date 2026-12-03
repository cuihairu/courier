// Package chirpalt the push-channel second implementation (batch 68, contract docs/contract/messages.md).
//
// The same frozen contract as the default chirp, but the hub model is deliberately different — proving the contract
// constrains behavior, not implementation:
//   - chirp (fan-out push): an independent buffered channel per subscriber; Publish delivers to each, full = drop
//   - this implementation (shared ring log + cursor pull): a publish appends once to a bounded ring log, and each
//     connection holds its own cursor polling to catch up; falling behind past the ring window = skipping the missing
//     segment (same at-most-once semantics, converging with chirp's "full = drop" — neither backs slow consumers,
//     the client pulls as a fallback). Isomorphic to the archivist-alt "event log vs state table" second-implementation precedent.
//
// Conformance proof: e2e/messages_conformance_test.go — the two implementations, same wire scenarios, same assertions
// (batch 18/64/67 precedents). An integrator switch = {"messages":{"primary":"chirp-alt"}},
// a one-line config change (the domain Providers' Notify hooks are re-pointed together with primary in main).
//
// The wire face is verbatim-identical to chirp: frame format id/event/data, the `: connected` opening line, the 25s `: ping`
// heartbeat comment frame, id as a per-connection monotonic sequence number (M2 performs no catch-up after a disconnect).
// Auth goes through the injected RequireAuth; not injected = fail-closed, always 401 (same discipline as wardenalt/archivistalt).
package chirpalt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
)

// DefaultName registration name; the route table {"messages":{"primary":"chirp-alt"}} swaps it in.
const DefaultName = "chirp-alt"

const prefixMessages = "/v1/messages/"

const (
	defaultHeartbeat = 25 * time.Second
	defaultPoll      = 25 * time.Millisecond // cursor pull interval (upper bound on delivery latency)
	defaultRingSize  = 256
)

// Options construction parameters (same shape as chirp.Options, plus ring-log and pull parameters).
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// RequireAuth auth middleware (contract: the channel serves authenticated players); nil = fail-closed.
	RequireAuth func(http.Handler) http.Handler
	// Heartbeat heartbeat interval (contract 25s; tests may shorten it).
	Heartbeat time.Duration
	// Poll cursor pull interval (tests may shorten it; default 25ms).
	Poll time.Duration
	// RingSize ring-log capacity (the oldest is evicted when exceeded; a slow consumer left behind past the window skips ahead).
	RingSize int
}

// entry a serialized single event (append-only, final the moment it is published).
type entry struct {
	seq  uint64 // globally monotonic sequence number, starting at 1
	typ  string
	data []byte
}

// Provider the push-channel second implementation (shared ring log + cursor pull).
type Provider struct {
	name      string
	auth      func(http.Handler) http.Handler
	heartbeat time.Duration
	poll      time.Duration
	ringSize  int

	mu    sync.Mutex
	ring  []entry // fixed-size circular buffer (oldest at head)
	head  int
	count int
	next  uint64 // the global sequence of the next publish (largest published = next-1)
}

// New builds the push-channel second implementation.
func New(opts Options) *Provider {
	if opts.Heartbeat <= 0 {
		opts.Heartbeat = defaultHeartbeat
	}
	if opts.Poll <= 0 {
		opts.Poll = defaultPoll
	}
	if opts.RingSize <= 0 {
		opts.RingSize = defaultRingSize
	}
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	authMW := func(next http.Handler) http.Handler {
		// fail-closed: refuse everything when no auth middleware is injected (contract: this domain requires Bearer everywhere).
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeUnauthenticated, "not authenticated")
		})
	}
	if opts.RequireAuth != nil {
		authMW = opts.RequireAuth
	}
	return &Provider{
		name:      opts.Name,
		auth:      authMW,
		heartbeat: opts.Heartbeat,
		poll:      opts.Poll,
		ringSize:  opts.RingSize,
		ring:      make([]entry, opts.RingSize),
	}
}

// Name provider identifier.
func (p *Provider) Name() string { return p.name }

// Capability capability domain: messages.
func (p *Provider) Capability() providers.Capability { return providers.CapMessages }

// HealthCheck the in-memory ring log is always available.
func (p *Provider) HealthCheck(_ context.Context) error { return nil }

// Publish appends one event to the ring log (main wires the domain Providers' Notify hooks here;
// same shape as chirp.Hub.Publish, interchangeable). A serialization failure is not published (all domain
// DTOs are serializable structs; this is defensive).
func (p *Provider) Publish(eventType string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ring[(p.head+p.count)%p.ringSize] = entry{seq: p.next + 1, typ: eventType, data: payload}
	p.next++
	if p.count < p.ringSize {
		p.count++
	} else {
		p.head = (p.head + 1) % p.ringSize // full: evict the oldest
	}
}

// ServeHTTP dispatches /v1/messages/* (the contract has the single stream endpoint).
func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *Provider) route(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixMessages)
	switch {
	case path == "stream" && r.Method == http.MethodGet:
		p.handleStream(w, r)
	case path == "stream":
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeInvalidArgument, "stream requires GET")
	default:
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeNotFound, "no route for "+r.URL.Path)
	}
}

// nextBatch cursor advancement: takes the available segment in (cursor, published]; a cursor left behind the window start
// jumps to the window start (at-most-once: missing segments are not re-sent). cursor is advanced exclusively by the
// connection goroutine; the caller serializes. Returns nil = no new events yet.
func (p *Provider) nextBatch(cursor *uint64) []entry {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.count == 0 {
		return nil
	}
	oldest := p.ring[p.head].seq
	if *cursor+1 < oldest { // behind the window: skip the missing segment
		*cursor = oldest - 1
	}
	var batch []entry
	for i := 0; i < p.count; i++ {
		e := p.ring[(p.head+i)%p.ringSize]
		if e.seq > *cursor {
			batch = append(batch, e)
			*cursor = e.seq
		}
	}
	return batch
}

// handleStream the SSE long-lived connection (cursor pull loop; frame format verbatim-identical to chirp).
func (p *Provider) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeInternal, "streaming unsupported")
		return
	}
	// the subscription point = the current published tail: only events that happen after the subscription are delivered (same semantics as chirp).
	// sequence numbers start at 1, next = the number published, cursor takes next (empty log = 0, the first event's sequence 1 is deliverable).
	p.mu.Lock()
	cursor := p.next
	p.mu.Unlock()
	idSeq := uint64(0) // per-connection monotonic sequence number (contract's gauge; chirp uses a global atomic counter — the observable face is the same)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // pass-through for nginx, no buffering
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	heartbeat := time.NewTicker(p.heartbeat)
	defer heartbeat.Stop()
	poll := time.NewTicker(p.poll)
	defer poll.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-poll.C:
			for _, ev := range p.nextBatch(&cursor) {
				idSeq++
				if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n",
					idSeq, ev.typ, ev.data); err != nil {
					return
				}
			}
			flusher.Flush()
		}
	}
}
