// Package sage default assistant provider (M4, contract docs/contract/assistant.md).
//
// Capability domain assistant (/v1/assistant/*), player side:
//
//	POST /v1/assistant/query   Bearer; knowledge-base retrieval Q&A
//
// hit → return a verbatim snapshot of the knowledge entry; miss → 200 + matched:false + suggestTransfer:true
// (a miss is not an error, same philosophy as an empty support FAQ search result).
// Knowledge-base registration goes through the admin face (this package exports AddEntry), the same pattern as herald/croupier; this domain has **no push events**.
// An LLM interface is reserved but not depended on by default: the v1 implementation is retrieval (zero external dependencies, answers are auditable rather than generated);
// integrators can swap in an LLM implementation behind the same Provider interface without changing contract semantics.
package sage

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
)

// DefaultName registration name (the main.go default routing table points at it).
const DefaultName = "sage"

const prefixAssistant = "/v1/assistant/"

// Contract limits (assistant.md "POST /v1/assistant/query").
const maxQueryRunes = 500

// Options constructor parameters.
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// RequireAuth auth middleware (main injects auth.RequireAuth(verifier));
	// nil = fail-closed (always 401): forgetting to inject it must not turn into free access.
	RequireAuth func(http.Handler) http.Handler
}

// entry knowledge entry (contract: a hit returns a verbatim snapshot, never rewritten).
type entry struct {
	ID       string
	Question string
	Answer   string
	Keywords []string
}

// AssistantProvider retrieval-based assistant.
type AssistantProvider struct {
	name string
	auth func(http.Handler) http.Handler

	mu      sync.RWMutex
	entries []entry // registration order; retrieval ranks by hit strength
	queries int64   // admin-face statistics (roadmap M4 acceptance: hit rate must be countable); in-memory counter, reset on restart
	hits    int64
}

// New builds the assistant provider.
func New(opts Options) *AssistantProvider {
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	authMW := func(next http.Handler) http.Handler {
		// fail-closed: reject everything when the auth middleware is not injected (contract: this whole domain requires Bearer).
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeUnauthenticated, "not authenticated")
		})
	}
	if opts.RequireAuth != nil {
		authMW = opts.RequireAuth
	}
	return &AssistantProvider{
		name: opts.Name,
		auth: authMW,
	}
}

// Name provider identifier.
func (p *AssistantProvider) Name() string { return p.name }

// Capability capability domain: assistant.
func (p *AssistantProvider) Capability() providers.Capability { return providers.CapAssistant }

// HealthCheck the in-memory knowledge base is always available.
func (p *AssistantProvider) HealthCheck(_ context.Context) error { return nil }

// AddEntry admin face: add a knowledge entry (registration order is retrieval order).
// Returns the entry snapshot for the admin face to echo back.
func (p *AssistantProvider) AddEntry(question, answer string, keywords []string) entry {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := entry{
		ID:       "faq_" + newID(len(p.entries), question),
		Question: question,
		Answer:   answer,
		Keywords: keywords,
	}
	p.entries = append(p.entries, e)
	return e
}

// EntryCount admin face: knowledge-base entry count (tests/ops).
func (p *AssistantProvider) EntryCount() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.entries)
}

// QueryStats admin face: query volume and hit rate (roadmap M4 "FAQ hit rate must be countable";
// counted in-process; persistence and cross-instance aggregation belong to the deployment face).
func (p *AssistantProvider) QueryStats() (queries, hits int64) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.queries, p.hits
}

// ServeHTTP dispatches /v1/assistant/* (all Bearer).
func (p *AssistantProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.auth(http.HandlerFunc(p.route)).ServeHTTP(w, r)
}

func (p *AssistantProvider) route(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixAssistant)
	switch {
	case path == "query" && r.Method == http.MethodPost:
		p.handleQuery(w, r)
	default:
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeNotFound, "no route for "+r.URL.Path)
	}
}

func (p *AssistantProvider) handleQuery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		p.writeInvalid(w, r, "body 须为 JSON")
		return
	}
	text := strings.TrimSpace(req.Text)
	if n := len([]rune(text)); n < 1 || n > maxQueryRunes {
		p.writeInvalid(w, r, "text 须为 1-500 字符(修剪首尾后)")
		return
	}

	best, ok := p.bestMatch(text)
	p.mu.Lock()
	p.queries++
	if ok {
		p.hits++
	}
	p.mu.Unlock()
	if !ok {
		// A miss is not an error: 200 + matched:false + suggestTransfer:true.
		aggregation.WriteData(w, queryDTO{Matched: false, SuggestTransfer: true})
		return
	}
	aggregation.WriteData(w, queryDTO{
		Matched:         true,
		Answer:          &answerDTO{ID: best.ID, Question: best.Question, Answer: best.Answer, Keywords: best.Keywords},
		SuggestTransfer: false,
	})
}

// bestMatch retrieval scoring (implementation detail, not in the contract): returns the highest-scoring entry; no hits at all = ok=false.
// Scoring: question substring hit 3 points, keyword hit 2 points, answer substring hit 1 point; ties go to the earlier registration order.
func (p *AssistantProvider) bestMatch(text string) (entry, bool) {
	q := strings.ToLower(text)
	p.mu.RLock()
	defer p.mu.RUnlock()
	bestScore := 0
	var best entry
	for _, e := range p.entries {
		score := 0
		if contains(q, e.Question) {
			score += 3
		}
		for _, k := range e.Keywords {
			if k != "" && contains(q, k) {
				score += 2
				break
			}
		}
		if contains(q, e.Answer) {
			score++
		}
		if score > bestScore {
			bestScore = score
			best = e
		}
	}
	return best, bestScore > 0
}

// contains bidirectional containment: the query contains entry text, or the entry contains the query terms (short question, long answer — matched both ways).
func contains(queryLower, target string) bool {
	t := strings.ToLower(strings.TrimSpace(target))
	if t == "" {
		return false
	}
	return strings.Contains(queryLower, t) || strings.Contains(t, queryLower)
}

func (p *AssistantProvider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeInvalidArgument, msg)
}

// newID stable entry ID (no external dependencies; registration order + question fingerprint).
func newID(seq int, question string) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	h := uint64(1469598103934665603)
	for i := 0; i < len(question); i++ {
		h ^= uint64(question[i])
		h *= 1099511628211
	}
	var b [8]byte
	for i := 7; i >= 0; i-- {
		b[i] = alphabet[h%uint64(len(alphabet))]
		h /= uint64(len(alphabet))
	}
	return string(b[:]) + strconv.Itoa(seq)
}

// wire DTO (contract data model, camelCase; on a miss the answer field is omitted by default).

type answerDTO struct {
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Answer   string   `json:"answer"`
	Keywords []string `json:"keywords,omitempty"`
}

type queryDTO struct {
	Matched         bool       `json:"matched"`
	Answer          *answerDTO `json:"answer,omitempty"`
	SuggestTransfer bool       `json:"suggestTransfer"`
}
