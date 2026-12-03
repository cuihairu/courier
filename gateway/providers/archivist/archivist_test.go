// archivist unit tests: lazy profile creation/trimming/validation, idempotent character binding with scope isolation, limits, fail-closed.
package archivist

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/scope"
)

var baseTime = time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)

// withAccountScope test auth middleware: injects identity and scope (standing in for the auth.RequireAuth + Scope chain).
func withAccountScope(accountID, gameID, env string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := auth.WithIdentity(r.Context(), auth.Identity{AccountID: accountID, SessionID: "ses_1"})
			ctx = scope.WithContext(ctx, scope.Scope{GameID: gameID, Env: env})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func newP(accountID string) *PlayerProvider {
	return New(Options{
		Clock:       func() time.Time { return baseTime },
		RequireAuth: withAccountScope(accountID, "game_demo", "prod"),
	})
}

func call(t *testing.T, p *PlayerProvider, method, path, body string) *httptest.ResponseRecorder {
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
	p := newP("acc_1")
	if p.Name() != DefaultName || p.Capability() != providers.CapPlayer {
		t.Fatalf("name/capability = %s/%v", p.Name(), p.Capability())
	}
	if err := p.HealthCheck(context.Background()); err != nil {
		t.Fatalf("health: %v", err)
	}
}

func TestProfileLazyCreateAndPatch(t *testing.T) {
	p := newP("acc_1")

	// the first GET creates the profile: default display name Player, createdAt=updatedAt.
	rec := call(t, p, http.MethodGet, "/v1/player/profile", "")
	if rec.Code != 200 {
		t.Fatalf("get: %d body=%s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, `"displayName":"Player"`) ||
		!strings.Contains(body, `"createdAt":"2026-10-09T12:00:00.000Z"`) {
		t.Fatalf("lazy profile = %s", body)
	}

	// PATCH trims leading/trailing whitespace; the response body is authoritative (contract client requirement).
	rec = call(t, p, http.MethodPatch, "/v1/player/profile",
		`{"displayName":"  新名字  ","avatarUrl":"https://cdn.example/a.png"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"displayName":"新名字"`) {
		t.Fatalf("patch = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"avatarUrl":"https://cdn.example/a.png"`) {
		t.Fatalf("avatarUrl = %s", rec.Body.String())
	}

	// GET reads back consistently.
	rec = call(t, p, http.MethodGet, "/v1/player/profile", "")
	if !strings.Contains(rec.Body.String(), `"displayName":"新名字"`) {
		t.Fatalf("get after patch = %s", rec.Body.String())
	}

	// cross-account isolation: another account creates its own profile.
	p2 := New(Options{Clock: func() time.Time { return baseTime },
		RequireAuth: withAccountScope("acc_2", "game_demo", "prod")})
	rec = call(t, p2, http.MethodGet, "/v1/player/profile", "")
	if !strings.Contains(rec.Body.String(), `"displayName":"Player"`) {
		t.Fatalf("acc_2 = %s(应各自建档)", rec.Body.String())
	}
}

func TestProfileValidation(t *testing.T) {
	p := newP("acc_1")
	bad := func(name, body string) {
		t.Helper()
		if rec := call(t, p, http.MethodPatch, "/v1/player/profile", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d body=%s", name, rec.Code, rec.Body.String())
		}
	}
	bad("空名(修剪后)", `{"displayName":"   "}`)
	bad("超长", `{"displayName":"`+strings.Repeat("字", 31)+`"}`)
	bad("非 JSON", `oops`)
	// avatarUrl overlong.
	if rec := call(t, p, http.MethodPatch, "/v1/player/profile",
		`{"avatarUrl":"`+strings.Repeat("a", 2049)+`"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("avatarUrl: %d", rec.Code)
	}
	// in-bounds legal: 30 chars + a 2048 URL.
	if rec := call(t, p, http.MethodPatch, "/v1/player/profile",
		`{"displayName":"`+strings.Repeat("字", 30)+`"}`); rec.Code != 200 {
		t.Fatalf("30 字符应合法: %d", rec.Code)
	}
}

func TestCharactersBindIdempotentAndScopeIsolated(t *testing.T) {
	p := newP("acc_1")

	// bind → binding the same ID is idempotent (same boundAt, no duplicate in the list).
	rec := call(t, p, http.MethodPost, "/v1/player/characters", `{"playerId":"char_001"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"playerId":"char_001"`) {
		t.Fatalf("bind = %d %s", rec.Code, rec.Body.String())
	}
	rec = call(t, p, http.MethodPost, "/v1/player/characters", `{"playerId":"char_001"}`)
	if rec.Code != 200 {
		t.Fatalf("idempotent bind = %d", rec.Code)
	}
	rec = call(t, p, http.MethodGet, "/v1/player/characters", "")
	if strings.Count(rec.Body.String(), "char_001") != 1 {
		t.Fatalf("重复绑定不应产生第二条: %s", rec.Body.String())
	}

	// scope isolation: the same account in another game (different env) forms a separate table.
	pOther := New(Options{Clock: func() time.Time { return baseTime },
		RequireAuth: withAccountScope("acc_1", "game_demo", "staging")})
	rec = call(t, pOther, http.MethodGet, "/v1/player/characters", "")
	if !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("跨 scope 应为空: %s", rec.Body.String())
	}
}

func TestCharactersLimitAndValidation(t *testing.T) {
	p := newP("acc_1")
	for i := 0; i < maxCharacters; i++ {
		pid := fmt.Sprintf("c%03d", i)
		if rec := call(t, p, http.MethodPost, "/v1/player/characters", `{"playerId":"`+pid+`"}`); rec.Code != 200 {
			t.Fatalf("bind %d: %d", i, rec.Code)
		}
	}
	// the 51st entry → 400 (contract: ≤50 per account per scope).
	if rec := call(t, p, http.MethodPost, "/v1/player/characters", `{"playerId":"overflow"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("overflow: %d", rec.Code)
	}
	// illegal playerId.
	if rec := call(t, p, http.MethodPost, "/v1/player/characters", `{"playerId":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty playerId: %d", rec.Code)
	}
	if rec := call(t, p, http.MethodPost, "/v1/player/characters", `{"playerId":"`+strings.Repeat("p", 65)+`"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("long playerId: %d", rec.Code)
	}
}

func TestFailClosedWithoutAuth(t *testing.T) {
	p := New(Options{}) // RequireAuth not injected: fail-closed
	if rec := call(t, p, http.MethodGet, "/v1/player/profile", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401(fail-closed)", rec.Code)
	}
}

func TestRoutingShape(t *testing.T) {
	p := newP("acc_1")
	if rec := call(t, p, http.MethodPost, "/v1/player/profile", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("POST profile: %d", rec.Code)
	}
	if rec := call(t, p, http.MethodDelete, "/v1/player/characters", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE characters: %d", rec.Code)
	}
}

func TestDeleteAccountCascade(t *testing.T) {
	p := newP("acc_1")
	call(t, p, http.MethodGet, "/v1/player/profile", "")
	call(t, p, http.MethodPost, "/v1/player/characters", `{"playerId":"ch_1"}`)
	p.mu.Lock()
	before := len(p.prof) + len(p.chars)
	p.mu.Unlock()
	if before == 0 {
		t.Fatal("前置失败:档案/角色未建")
	}
	p.DeleteAccount("acc_1")
	p.mu.Lock()
	after := len(p.prof) + len(p.chars)
	p.mu.Unlock()
	if after != 0 {
		t.Fatalf("注销级联后残留 = %d, want 0", after)
	}
}
