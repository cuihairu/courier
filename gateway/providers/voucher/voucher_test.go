package voucher

import (
	"errors"
	"fmt"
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

func newP() *Provider { return New(Options{RequireAuth: authStub}) }

func TestRedeem(t *testing.T) {
	p := newP()
	if err := p.Register("GIFT1", "coin_100", 1); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/cdk/redeem", strings.NewReader(`{"code":"GIFT1"}`))
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("redeem=%d %s", rec.Code, rec.Body.String())
	}
	// Same account again = idempotent, same result
	rec2 := httptest.NewRecorder()
	p.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/v1/cdk/redeem", strings.NewReader(`{"code":"GIFT1"}`)))
	if rec2.Code != 200 || !strings.Contains(rec2.Body.String(), `"repeated":true`) {
		t.Fatalf("repeat=%d %s", rec2.Code, rec2.Body.String())
	}
}

func TestRedeemExhausted(t *testing.T) {
	p := newP()
	p.Register("LIMIT1", "coin", 1)
	// acct1 consumes the only redemption
	out, err := p.Redeem("acct1", "LIMIT1")
	if err != nil || out.Repeated {
		t.Fatal(out, err)
	}
	// acct2 should find it exhausted
	_, err = p.Redeem("acct2", "LIMIT1")
	var ce *aggregation.CodeError
	if !errors.As(err, &ce) || ce.Code != aggregation.CodeCdkExhausted {
		t.Fatalf("want exhausted, got %v", err)
	}
}

func TestRedeemNotFound(t *testing.T) {
	p := newP()
	_, err := p.Redeem("acct1", "NOPE")
	var ce *aggregation.CodeError
	if !errors.As(err, &ce) || ce.Code != aggregation.CodeCdkNotFound {
		t.Fatalf("want notfound, got %v", err)
	}
}

// Audit regression (2026-11-11 P1): the grantHook runs outside the lock — a hook calling back into this provider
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
	p.Register("GIFT1", "coin_100", 1)
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/cdk/redeem",
		strings.NewReader(`{"code":"GIFT1"}`)))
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

// Race regression (2026-11-12): the grant value must be captured once inside the lock — while the hook runs outside the lock a concurrent
// Register overwrites Grant; the old implementation read c.Grant outside the lock twice (once to call the hook, once to assemble the response),
// which is both a data race (caught by -race) and can make the response value differ from what the hook received. After the capture, the hook and
// the response are guaranteed the same value.
func TestGrantValueStableDuringHook(t *testing.T) {
	var p *Provider
	hookIn := make(chan struct{})
	hookOut := make(chan struct{})
	hookGrant := make(chan string, 1)
	p = New(Options{
		RequireAuth: authStub,
		Grant: func(_, _, grant string) error {
			select {
			case <-hookIn:
			default:
				close(hookIn)
			}
			<-hookOut // widen the out-of-lock window: concurrent Register interleaves with the out-of-lock Grant read
			hookGrant <- grant
			return nil
		},
	})
	p.Register("G1", "coin_100", 1)
	stop := make(chan struct{})
	go func() { // keep Register-ing to overwrite Grant (all inside the lock)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			p.Register("G1", fmt.Sprintf("rewritten-%d", i), 10)
		}
	}()
	done := make(chan string, 1)
	go func() {
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/cdk/redeem",
			strings.NewReader(`{"code":"G1"}`)))
		done <- rec.Body.String()
	}()
	<-hookIn
	close(hookOut)
	body := <-done
	close(stop)
	hg := <-hookGrant
	if !strings.Contains(body, `"grant":"`+hg+`"`) {
		t.Fatalf("兑换结果 grant 应与钩子收到的一致(锁内单次捕获): hook=%q body=%s", hg, body)
	}
}
