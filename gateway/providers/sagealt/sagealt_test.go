// sagealt unit tests: wire face shares sage's shape (hit snapshot, miss guidance, scoring,
// statistics, validation, fail-closed, routing shape) plus the preprocessing heterogeneity face (write-time normalization: case/
// surrounding-whitespace entries are entry-for-entry equivalent to sage's read-time normalization).
package sagealt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/providers"
)

func withAccount(accountID string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := auth.WithIdentity(r.Context(), auth.Identity{AccountID: accountID, SessionID: "ses_1"})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func newP() *AssistantProvider {
	return New(Options{RequireAuth: withAccount("acc_1")})
}

func call(t *testing.T, p *AssistantProvider, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req, err := http.NewRequest(method, path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	return rec
}

func TestCapabilityAndName(t *testing.T) {
	p := newP()
	if p.Name() != DefaultName || p.Capability() != providers.CapAssistant {
		t.Fatalf("name/capability = %s/%v", p.Name(), p.Capability())
	}
	if err := p.HealthCheck(context.Background()); err != nil {
		t.Fatalf("health: %v", err)
	}
}

func TestQueryHit_ReturnsSnapshotVerbatim(t *testing.T) {
	p := newP()
	p.AddEntry("怎么找回账号", "在登录页点击『忘记密码』,按提示验证手机号即可。", []string{"找回", "账号"})

	rec := call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"账号怎么找回"}`)
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// hit: matched=true + suggestTransfer=false + verbatim answer
	if !strings.Contains(body, `"matched":true`) || !strings.Contains(body, `"suggestTransfer":false`) {
		t.Fatalf("hit flags = %s", body)
	}
	if !strings.Contains(body, `"question":"怎么找回账号"`) ||
		!strings.Contains(body, `"answer":"在登录页点击『忘记密码』,按提示验证手机号即可。"`) {
		t.Fatalf("answer 非原样快照: %s", body)
	}
	if !strings.Contains(body, `"id":"faq_`) {
		t.Fatalf("id 前缀应为 faq_: %s", body)
	}
}

func TestQueryMiss_NotAnError_SuggestTransfer(t *testing.T) {
	p := newP()
	p.AddEntry("怎么找回账号", "答案", []string{"找回"})

	rec := call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"如何下载游戏"}`)
	if rec.Code != 200 {
		t.Fatalf("未命中应 200,得 %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"matched":false`) || !strings.Contains(body, `"suggestTransfer":true`) {
		t.Fatalf("miss flags = %s", body)
	}
	if strings.Contains(body, `"answer"`) {
		t.Fatalf("未命中不应带 answer: %s", body)
	}
}

func TestQueryEmptyKB_AlwaysMiss(t *testing.T) {
	p := newP()
	if p.EntryCount() != 0 {
		t.Fatalf("空库 count = %d", p.EntryCount())
	}
	rec := call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"任意问题"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"matched":false`) {
		t.Fatalf("空库 = %d %s", rec.Code, rec.Body.String())
	}
}

func TestQueryScoring_QuestionBeatsAnswer(t *testing.T) {
	p := newP()
	// Both entries contain the campaign term; a question hit should outrank an answer hit (weights 3/2/1, shared origin with sage).
	p.AddEntry("活动怎么参加", "见公告", []string{"活动"}) // question contains the campaign term → 3 points
	p.AddEntry("充值比例", "活动期间双倍", nil)           // answer contains the campaign term → 1 point

	rec := call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"活动"}`)
	body := rec.Body.String()
	if !strings.Contains(body, `"question":"活动怎么参加"`) {
		t.Fatalf("应命中问题条目(高分): %s", body)
	}
}

func TestQueryStats_HitRateCountable(t *testing.T) {
	p := newP()
	p.AddEntry("怎么充值", "商店-充值页", []string{"充值"})

	call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"怎么充值"}`)  // hit
	call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"怎么充值?"}`) // hit
	call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"天气如何"}`)  // miss
	call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"  "}`)    // bad parameter, not counted

	q, h := p.QueryStats()
	if q != 3 || h != 2 {
		t.Fatalf("stats = %d/%d, want 3 queries 2 hits", q, h)
	}
}

func TestQueryTrimAndValidation(t *testing.T) {
	p := newP()
	p.AddEntry("q", "a", nil)

	bad := func(name, body string) {
		t.Helper()
		if rec := call(t, p, http.MethodPost, "/v1/assistant/query", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d body=%s", name, rec.Code, rec.Body.String())
		}
	}
	bad("空 text", `{"text":""}`)
	bad("全空白", `{"text":"   "}`)
	bad("超 500 字", `{"text":"`+strings.Repeat("字", 501)+`"}`)
	bad("非 JSON", `oops`)

	// Trim both ends: surrounding whitespace does not participate in matching.
	rec := call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"  q  "}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"matched":true`) {
		t.Fatalf("trim = %d %s", rec.Code, rec.Body.String())
	}
	// 500 chars at the boundary is legal.
	rec = call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"`+strings.Repeat("字", 500)+`"}`)
	if rec.Code != 200 {
		t.Fatalf("500 字应合法: %d", rec.Code)
	}
}

// TestWriteTimeNormalization heterogeneity face: normalized fields are precomputed at AddEntry (case/
// surrounding-whitespace folding); the query path reads the precomputed values; matching behavior is entry-for-entry equivalent to sage's read-time normalization.
func TestWriteTimeNormalization(t *testing.T) {
	p := newP()
	p.AddEntry("  How To Refund  ", " CLICK OK Button ", []string{" REFUND ", "", "  "})

	p.mu.RLock()
	e := p.entries[0]
	p.mu.RUnlock()
	// Write-time precomputation: normalized fields fold case and surrounding whitespace.
	if e.normQuestion != "how to refund" || e.normAnswer != "click ok button" {
		t.Fatalf("normQuestion/normAnswer = %q/%q", e.normQuestion, e.normAnswer)
	}
	if len(e.normKeywords) != 3 || e.normKeywords[0] != "refund" ||
		e.normKeywords[1] != "" || e.normKeywords[2] != "" {
		t.Fatalf("normKeywords = %q", e.normKeywords)
	}
	// The wire snapshot is still the original text (contract: returned verbatim, never rewritten).
	rec := call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"how to refund"}`)
	body := rec.Body.String()
	if !strings.Contains(body, `"matched":true`) ||
		!strings.Contains(body, `"question":"  How To Refund  "`) {
		t.Fatalf("大小写不敏感命中 + 原样快照: %s", body)
	}

	// Normalization is idempotent: normalizing an already-normalized value is a no-op (the basis of the equivalence).
	if normalize(normalize("  MiXeD  ")) != normalize("  MiXeD  ") {
		t.Fatal("normalize 应幂等")
	}
}

// TestKeywordEmptySemanticsSameAsSage empty keywords do not participate in scoring: sage checks k != "" on the original
// value, this implementation on the normalized value — a whitespace-only keyword normalizes to empty, so neither side
// contributes points (behaviorally equivalent).
func TestKeywordEmptySemanticsSameAsSage(t *testing.T) {
	p := newP()
	// The only way to hit is the question substring; all keywords are empty/whitespace-only.
	p.AddEntry("绑定手机", "答案文本", []string{"", "  "})
	rec := call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"绑定手机"}`)
	if !strings.Contains(rec.Body.String(), `"matched":true`) {
		t.Fatalf("问题命中不受空关键词影响: %s", rec.Body.String())
	}
	// The reverse: when only whitespace keywords could "match", it must not false-positive.
	p2 := newP()
	p2.AddEntry("无关问题", "无关答案", []string{"   "})
	rec = call(t, p2, http.MethodPost, "/v1/assistant/query", `{"text":"  "}`)
	if rec.Code != http.StatusBadRequest { // whitespace-only text is rejected by validation first
		t.Fatalf("空白 text = %d", rec.Code)
	}
	rec = call(t, p2, http.MethodPost, "/v1/assistant/query", `{"text":"x"}`)
	if !strings.Contains(rec.Body.String(), `"matched":false`) {
		t.Fatalf("纯空白关键词不应命中: %s", rec.Body.String())
	}
}

func TestFailClosedWithoutAuth(t *testing.T) {
	p := New(Options{}) // RequireAuth not injected: fail-closed
	if rec := call(t, p, http.MethodPost, "/v1/assistant/query", `{"text":"q"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401(fail-closed)", rec.Code)
	}
}

func TestRoutingShape(t *testing.T) {
	p := newP()
	if rec := call(t, p, http.MethodGet, "/v1/assistant/query", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET query: %d", rec.Code)
	}
	if rec := call(t, p, http.MethodPost, "/v1/assistant/chat", `{"text":"q"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("未知路径: %d", rec.Code)
	}
}
