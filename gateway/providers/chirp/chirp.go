// Package chirp the default push-channel Provider (M2, contract docs/contract/messages.md).
//
// Capability domain messages (/v1/messages/stream), SSE (text/event-stream): one connection carries all domain
// events (connection reuse), at-most-once (drop when a subscription buffer is full, the client pulls as a fallback), 25s
// heartbeat comment frames keep it alive, and id = a per-connection monotonic sequence number (M2 does no catch-up after a disconnect).
// Auth goes through the injected RequireAuth (main uses auth.RequireAuth(verifier)); the Provider does not know the session implementation.
package chirp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
)

// DefaultName registration name (the main.go default route table points at it).
const DefaultName = "chirp"

const prefixMessages = "/v1/messages/"

const (
	defaultHeartbeat = 25 * time.Second
	defaultBuffer    = 64
)

// Options construction parameters.
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// RequireAuth auth middleware (contract: the channel serves authenticated players; anonymous = 401).
	RequireAuth func(http.Handler) http.Handler
	// Heartbeat heartbeat interval (contract 25s; tests may shorten it).
	Heartbeat time.Duration
	// SubBuffer per-subscriber buffer (when full, that subscriber's copy of this event is dropped: at-most-once).
	SubBuffer int
}

// MessageProvider the SSE push channel.
type MessageProvider struct {
	name      string
	hub       *Hub
	auth      func(http.Handler) http.Handler
	heartbeat time.Duration
	buffer    int
}

// New builds the push-channel Provider.
func New(opts Options) *MessageProvider {
	if opts.Heartbeat <= 0 {
		opts.Heartbeat = defaultHeartbeat
	}
	if opts.SubBuffer <= 0 {
		opts.SubBuffer = defaultBuffer
	}
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	pass := func(h http.Handler) http.Handler { return h }
	if opts.RequireAuth != nil {
		pass = opts.RequireAuth
	}
	return &MessageProvider{
		name:      opts.Name,
		hub:       NewHub(opts.SubBuffer),
		auth:      pass,
		heartbeat: opts.Heartbeat,
		buffer:    opts.SubBuffer,
	}
}

// Hub exposes the event hub (used by main/herald/croupier to wire up Notify).
func (p *MessageProvider) Hub() *Hub { return p.hub }

// Hub the event hub: domain Providers publish via the Notify hook, stream subscribers consume.
type Hub struct {
	mu   sync.RWMutex
	subs map[*subscriber]struct{}
	seq  atomic.Int64
}

type subscriber struct {
	ch chan outbound
}

// outbound a serialized single event frame payload.
type outbound struct {
	typ  string
	data []byte
}

// NewHub an empty hub (buffer is the per-subscriber buffer).
func NewHub(buffer int) *Hub {
	if buffer <= 0 {
		buffer = defaultBuffer
	}
	return &Hub{subs: make(map[*subscriber]struct{})}
}

// Publish broadcasts one event. Subscribers whose buffer is full simply drop that entry (at-most-once, contract semantics;
// the client falls back to pulling — the channel is an optimization, not a dependency).
func (h *Hub) Publish(eventType string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		return // a serialization failure of data is not broadcast (all domain DTOs are serializable structs; this is defensive)
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for sub := range h.subs {
		select {
		case sub.ch <- outbound{typ: eventType, data: payload}:
		default: // full: drop
		}
	}
}

// Name provider identifier.
func (p *MessageProvider) Name() string { return p.name }

// Capability capability domain: messages.
func (p *MessageProvider) Capability() providers.Capability { return providers.CapMessages }

// HealthCheck the in-memory hub is always available.
func (p *MessageProvider) HealthCheck(_ context.Context) error { return nil }

// ServeHTTP dispatches /v1/messages/* (the contract has the single stream endpoint).
func (p *MessageProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixMessages)
	switch {
	case path == "stream" && r.Method == http.MethodGet:
		p.auth(http.HandlerFunc(p.handleStream)).ServeHTTP(w, r)
	case path == "stream":
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeInvalidArgument, "stream requires GET")
	default:
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeNotFound, "no route for "+r.URL.Path)
	}
}

// handleStream the SSE long-lived connection.
func (p *MessageProvider) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeInternal, "streaming unsupported")
		return
	}
	sub := &subscriber{ch: make(chan outbound, p.buffer)}
	p.hub.mu.Lock()
	p.hub.subs[sub] = struct{}{}
	p.hub.mu.Unlock()
	defer func() {
		p.hub.mu.Lock()
		delete(p.hub.subs, sub)
		p.hub.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // pass-through for nginx, no buffering
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(p.heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev := <-sub.ch:
			if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n",
				p.hub.seq.Add(1), ev.typ, ev.data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
