// Package sagealt second assistant implementation (batch 70, contract docs/contract/assistant.md).
//
// Same frozen contract as the default sage, but deliberately different retrieval preprocessing — proof that the contract constrains behavior
// rather than implementation (assistant.md: "hit scoring rules, tie-breaking, and tokenization are all implementation details,
// outside the contract"):
//   - sage (read-time computation): repeats ToLower/Trim normalization for every entry on every query
//   - this implementation (write-time precomputation): normalizes text once at AddEntry; query matching does zero repeated computation
//
// Normalization is idempotent (ToLower introduces no whitespace and TrimSpace changes no case, so norm(norm(s)) =
// norm(s)); therefore the hit sets of both implementations match entry for entry. Scoring weights (3/2/1), tie-breaking (earlier
// registration order), and bidirectional containment semantics share sage's origin. The wire snapshot still takes the original text (contract "verbatim
// snapshot, never rewritten"); normalization only serves matching.
//
// Consistency proof: e2e/assistant_conformance_test.go — both implementations, same wire scenarios, same
// assertions (precedent: batches 18/64/67/68/69). Integrator switch =
// the one-line config {"assistant":{"primary":"sage-alt"}}.
//
// newID is isomorphic to the sage package implementation (no private cross-package imports, in-repo precedent; consistency guarded by contract tests).
package sagealt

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

// DefaultName registration name; the routing table entry {"assistant":{"primary":"sage-alt"}} switches to it.
const DefaultName = "sage-alt"

const prefixAssistant = "/v1/assistant/"

// Contract limits (assistant.md "POST /v1/assistant/query").
const maxQueryRunes = 500

// Options constructor parameters (same shape as sage.Options).
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// RequireAuth auth middleware; nil = fail-closed (always 401).
	RequireAuth func(http.Handler) http.Handler
}

// entry knowledge entry: original text feeds the verbatim wire snapshot; normalized text feeds matching with zero repeated computation.
type entry struct {
	ID       string
	Question string
	Answer   string
	Keywords []string

	normQuestion string
	normAnswer   string
	normKeywords []string // same length and order as Keywords; element = normalize(original)
}

// AssistantProvider second retrieval Q&A implementation (normalized text precomputed at write time).
type AssistantProvider struct {
	name string
	auth func(http.Handler) http.Handler

	mu      sync.RWMutex
	entries []entry // registration order; retrieval ranks by hit strength (same as sage)
	queries int64   // admin-face statistics (same as sage: in-process counter, reset on restart)
	hits    int64
}

// New builds the second assistant provider implementation.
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

// AddEntry admin face: add a knowledge entry (registration order is retrieval order). Normalized text is precomputed at write time
// (heterogeneity face: sage re-normalizes the same entry on every query, this implementation does it once).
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
	e.normQuestion = normalize(question)
	e.normAnswer = normalize(answer)
	if keywords != nil {
		e.normKeywords = make([]string, len(keywords))
		for i, k := range keywords {
			e.normKeywords[i] = normalize(k)
		}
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

// QueryStats admin face: query volume and hit rate (same semantics as sage).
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
	// The wire snapshot takes the original text (contract: returned verbatim, never rewritten).
	aggregation.WriteData(w, queryDTO{
		Matched:         true,
		Answer:          &answerDTO{ID: best.ID, Question: best.Question, Answer: best.Answer, Keywords: best.Keywords},
		SuggestTransfer: false,
	})
}

// bestMatch retrieval scoring (implementation detail, not in the contract): the same weights as sage (question 3 /
// keyword 2 / answer 1), the same tie-breaking (earlier registration order), the same bidirectional containment semantics;
// the only difference is reading the precomputed normalized fields — zero normalization computation on the query path.
func (p *AssistantProvider) bestMatch(text string) (entry, bool) {
	q := strings.ToLower(text)
	p.mu.RLock()
	defer p.mu.RUnlock()
	bestScore := 0
	var best entry
	for _, e := range p.entries {
		score := 0
		if containsNorm(q, e.normQuestion) {
			score += 3
		}
		for _, k := range e.normKeywords {
			if k != "" && containsNorm(q, k) {
				score += 2
				break
			}
		}
		if containsNorm(q, e.normAnswer) {
			score++
		}
		if score > bestScore {
			bestScore = score
			best = e
		}
	}
	return best, bestScore > 0
}

// normalize normalization (TrimSpace + ToLower). Idempotent: ToLower maps no non-whitespace to
// whitespace and TrimSpace changes no case, so normalize(normalize(s)) = normalize(s).
// Hence sage's "re-normalizing the original at read time" is equivalent to this implementation's "using the normalized value stored at write time".
func normalize(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// containsNorm bidirectional containment (same semantics as sage.contains; target is already normalized):
// the query contains entry text, or the entry contains the query terms (short question, long answer — matched both ways).
func containsNorm(queryLower, target string) bool {
	if target == "" {
		return false
	}
	return strings.Contains(queryLower, target) || strings.Contains(target, queryLower)
}

func (p *AssistantProvider) writeInvalid(w http.ResponseWriter, r *http.Request, msg string) {
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeInvalidArgument, msg)
}

// newID stable entry ID (isomorphic to sage: no external dependencies; registration order + question fingerprint).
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
