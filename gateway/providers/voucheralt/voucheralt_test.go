package voucheralt

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/auth"
)

func authStub(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(auth.WithIdentity(r.Context(),
			auth.Identity{AccountID: "acct1", SessionID: "ses_1"})))
	})
}

func TestRedeemIdempotent(t *testing.T) {
	p := New(Options{})
	p.Register("G1", "coin", 1)
	out, err := p.Redeem("a", "G1")
	if err != nil || out.Repeated {
		t.Fatal(out, err)
	}
	out2, err := p.Redeem("a", "G1")
	if err != nil || !out2.Repeated {
		t.Fatal("want repeated", out2, err)
	}
	// Second account: count already at 1 → exhausted
	_, err = p.Redeem("b", "G1")
	var ce *aggregation.CodeError
	if !errors.As(err, &ce) || ce.Code != aggregation.CodeCdkExhausted {
		t.Fatalf("want exhausted, got %v", err)
	}
}

// Audit regression (2026-11-12 P1): the grantHook runs outside the lock — a hook calling back into this provider
// (Register/Redeem both take p.mu) must not self-deadlock; the original implementation called integrator code while holding p.mu,
// so a callback self-deadlocked. A deadlock surfaces as a failure via the watchdog timeout.
func TestGrantHookReentrantNoDeadlock(t *testing.T) {
	var p *Provider
	var once sync.Once
	done := make(chan struct{})
	p = New(Options{
		RequireAuth: authStub,
		Grant: func(accountID, code, grant string) error {
			// the hook calls back into this provider along two p.mu-taking paths (registration / redemption).
			if err := p.Register("probe", "g", 1); err != nil {
				t.Errorf("钩子内 Register: %v", err)
			}
			if code != "probe" { // the probe's own redemption does not recurse into the hook
				if _, err := p.Redeem(accountID, "probe"); err != nil {
					t.Errorf("钩子内 Redeem: %v", err)
				}
			}
			once.Do(func() { close(done) })
			return nil
		},
	})
	p.Register("G1", "coin_100", 1)
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/cdk/redeem",
		strings.NewReader(`{"code":"G1"}`)))
	if rec.Code != 200 {
		t.Fatalf("redeem=%d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("grantHook 回调本 Provider 死锁(缺陷:钩子曾在 p.mu 内执行)")
	}
}

// Concurrent same-code redemptions are idempotent: exactly one real grant, the rest repeated; the limit does not double.
func TestRedeemConcurrentIdempotent(t *testing.T) {
	var grants atomic.Int32
	p := New(Options{
		RequireAuth: authStub,
		Grant:       func(_, _, _ string) error { grants.Add(1); return nil },
	})
	p.Register("RACE1", "coin", 10)

	const n = 8
	start := make(chan struct{})
	out := make(chan string, n)
	for i := 0; i < n; i++ {
		go func() {
			<-start
			rec := httptest.NewRecorder()
			p.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/cdk/redeem",
				strings.NewReader(`{"code":"RACE1"}`)))
			out <- rec.Body.String()
		}()
	}
	close(start)
	real := 0
	for i := 0; i < n; i++ {
		body := <-out
		if strings.Contains(body, `"repeated":true`) {
			continue
		}
		if strings.Contains(body, `"repeated":false`) {
			real++
			continue
		}
		t.Fatalf("意外响应: %s", body)
	}
	if real != 1 || grants.Load() != 1 {
		t.Fatalf("真实发放=%d grants=%d,期望恰好 1/1", real, grants.Load())
	}
}
