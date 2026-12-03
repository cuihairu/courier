// Governance engine acceptance: fallback chain order, breaker open/half-open recovery, business results not counting toward the breaker,
// safe states (PENDING_REVIEW / not playable / not allowed), atomic routing table hot reload (in-flight finishes on the old table).
// Aligned with docs/contract/realname.md "Provider Hot Swapping" and architecture.md "Provider Governance".
package router

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fake programmable provider: non-nil err = call failure (counts toward the breaker); when block is non-nil it suspends until closed.
type fake struct {
	name  string
	mu    sync.Mutex
	err   error // guarded by mu (nil = healthy)
	calls atomic.Int32
	block chan struct{}
}

func newFake(name string) *fake {
	f := &fake{name: name, block: make(chan struct{})}
	close(f.block) // does not suspend by default
	return f
}

func (f *fake) failWith(err error) { f.mu.Lock(); f.err = err; f.mu.Unlock() }

func (f *fake) failed() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

func (f *fake) callCount() int32 { return f.calls.Load() }

func (f *fake) Name() string { return f.name }
func (f *fake) Verify(string, IdentityInput) (VerifyOutcome, error) {
	f.calls.Add(1)
	<-f.block
	if e := f.failed(); e != nil {
		return VerifyOutcome{}, e
	}
	return VerifyOutcome{State: "VERIFIED"}, nil
}
func (f *fake) Query(string) (StatusOutcome, error) {
	f.calls.Add(1)
	<-f.block
	if e := f.failed(); e != nil {
		return StatusOutcome{}, e
	}
	return StatusOutcome{State: "VERIFIED", HasVerified: true, VerifiedAt: time.Unix(0, 0)}, nil
}
func (f *fake) Curfew(string, time.Time) (CurfewOutcome, error) {
	f.calls.Add(1)
	if e := f.failed(); e != nil {
		return CurfewOutcome{}, e
	}
	return CurfewOutcome{Playable: true}, nil
}
func (f *fake) ChargeCheck(string, int) (ChargeOutcome, error) {
	f.calls.Add(1)
	if e := f.failed(); e != nil {
		return ChargeOutcome{}, e
	}
	return ChargeOutcome{Allowed: true}, nil
}
func (f *fake) HealthCheck() bool { return true }

var errDown = errors.New("provider down")

func TestPrimaryHealthy_AllCallsGoPrimary(t *testing.T) {
	p, f1 := newFake("primary"), newFake("fb1")
	r := New(Config{Primary: p, Fallbacks: []RealNameProvider{f1}})

	out := r.Verify("acc_1", IdentityInput{Name: "张三", IDNumber: "110101199001011234"})

	if out.State != "VERIFIED" {
		t.Fatalf("state = %q, want VERIFIED", out.State)
	}
	if got := p.callCount(); got != 1 {
		t.Errorf("primary calls = %d, want 1", got)
	}
	if got := f1.callCount(); got != 0 {
		t.Errorf("fallback calls = %d, want 0(主健康不碰 fallback)", got)
	}
}

func TestPrimaryFails_FallbackTriedInOrder(t *testing.T) {
	p, f1, f2 := newFake("primary"), newFake("fb1"), newFake("fb2")
	p.failWith(errDown)
	f1.failWith(errDown)
	r := New(Config{Primary: p, Fallbacks: []RealNameProvider{f1, f2}})

	out := r.Query("acc_1")

	if out.State != "VERIFIED" {
		t.Fatalf("state = %q, want VERIFIED(第二 fallback 命中)", out.State)
	}
	for name, want := range map[string]int32{"primary": 1, "fb1": 1, "fb2": 1} {
		var got int32
		switch name {
		case "primary":
			got = p.callCount()
		case "fb1":
			got = f1.callCount()
		case "fb2":
			got = f2.callCount()
		}
		if got != want {
			t.Errorf("%s calls = %d, want %d", name, got, want)
		}
	}
}

func TestAllFail_VerifyFallsToPendingReview(t *testing.T) {
	p, f1 := newFake("primary"), newFake("fb1")
	p.failWith(errDown)
	f1.failWith(errDown)
	r := New(Config{Primary: p, Fallbacks: []RealNameProvider{f1}})

	out := r.Verify("acc_1", IdentityInput{})

	// Contract safe state: neither pass nor reject volume; route to manual handling / deferred re-review.
	if out.State != "PENDING_REVIEW" {
		t.Fatalf("state = %q, want PENDING_REVIEW", out.State)
	}
	if r.Curfew("acc_1", time.Now()).Playable {
		t.Error("全链失败 curfew 应不可玩(保守面)")
	}
	if r.ChargeCheck("acc_1", 100).Allowed {
		t.Error("全链失败 charge 应不放行")
	}
}

func TestBreakerOpensAfterConsecutiveFailures(t *testing.T) {
	p, fb := newFake("primary"), newFake("fb")
	p.failWith(errDown)
	r := New(Config{Primary: p, Fallbacks: []RealNameProvider{fb},
		Breaker: BreakerConfig{Failures: 3, OpenCalls: 100}})

	for i := 0; i < 3; i++ {
		r.Verify("acc_1", IdentityInput{})
	}
	if got := p.callCount(); got != 3 {
		t.Fatalf("primary calls = %d, want 3(阈值内每链都打到主)", got)
	}
	// 3 consecutive failures already → open; later calls stop hitting primary and go straight to fallback.
	r.Verify("acc_1", IdentityInput{})
	r.Query("acc_1")
	if got := p.callCount(); got != 3 {
		t.Errorf("开路后 primary calls = %d, want 3(不再增长)", got)
	}
	if got := fb.callCount(); got != 5 {
		t.Errorf("fallback calls = %d, want 5", got)
	}
}

func TestBreakerHalfOpenRecoversOnSuccess(t *testing.T) {
	p, fb := newFake("primary"), newFake("fb")
	p.failWith(errDown)
	r := New(Config{Primary: p, Fallbacks: []RealNameProvider{fb},
		Breaker: BreakerConfig{Failures: 2, OpenCalls: 3}})

	for i := 0; i < 2; i++ {
		r.Verify("acc_1", IdentityInput{})
	} // 2 consecutive failures → open; p.calls = 2
	r.Query("acc_1")
	r.Query("acc_1") // ticks 1 and 2 while open: rejected, primary not hit
	if got := p.callCount(); got != 2 {
		t.Fatalf("开路期 tick<阈值不应打主:calls = %d, want 2", got)
	}

	p.failWith(nil) // primary recovers; the next call = tick 3 = half-open probe
	out := r.Query("acc_1")

	if got := p.callCount(); got != 3 {
		t.Fatalf("半开探测应打主一次:calls = %d, want 3", got)
	}
	if out.State != "VERIFIED" {
		t.Fatalf("探测成功应回 closed:state = %q", out.State)
	}
	// After recovery: subsequent calls go straight to primary.
	r.Verify("acc_1", IdentityInput{})
	if got := p.callCount(); got != 4 {
		t.Errorf("恢复后应直连主:calls = %d, want 4", got)
	}
}

func TestBusinessResultNotCountedAsFailure(t *testing.T) {
	p := newFake("primary")
	r := New(Config{Primary: p, Breaker: BreakerConfig{Failures: 2, OpenCalls: 100}})
	// Expressing a business "reject" as an error would be miscounted; the contract states business results are returned via Outcome and
	// error is reserved for call failures — five err=nil business results in a row must not open the breaker.
	for i := 0; i < 5; i++ {
		out := r.Query("acc_1")
		if out.State != "VERIFIED" {
			t.Fatalf("state = %q", out.State)
		}
	}
	if got := p.callCount(); got != 5 {
		t.Errorf("业务成功不应开路:calls = %d, want 5", got)
	}
}

func TestSnapshotReflectsChain(t *testing.T) {
	p, f1, dup := newFake("primary"), newFake("fb1"), newFake("primary")
	r := New(Config{Primary: p, Fallbacks: []RealNameProvider{f1, dup}})

	got := r.Snapshot()
	if len(got) != 2 || got[0] != "primary" || got[1] != "fb1" {
		t.Errorf("snapshot = %v, want [primary fb1](同名去重)", got)
	}
}

func TestReloadAtomic_InFlightCompletesOnOldTable(t *testing.T) {
	old := newFake("old-primary")
	old.block = make(chan struct{}) // suspend the in-flight call
	r := New(Config{Primary: old})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		out := r.Query("acc_1")
		if out.State != "VERIFIED" {
			t.Errorf("在途请求应按旧表完成:state = %q", out.State)
		}
		close(release)
	}()

	// Wait until the in-flight call has entered old (count already +1), then hot reload.
	for old.callCount() == 0 {
		time.Sleep(time.Millisecond)
	}
	r.Reload(Config{Primary: newFake("new-primary")})
	if got := r.Snapshot(); len(got) != 1 || got[0] != "new-primary" {
		t.Fatalf("snapshot after reload = %v", got)
	}
	close(old.block) // release the in-flight call
	<-release
	wg.Wait()

	// New requests use the new table (old is no longer hit).
	r.Query("acc_2")
	if got := old.callCount(); got != 1 {
		t.Errorf("old calls = %d, want 1(重载后不再触达)", got)
	}
}

func TestEmptyChain_AllSafeStates(t *testing.T) {
	r := New(Config{})
	if got := r.Verify("a", IdentityInput{}).State; got != "PENDING_REVIEW" {
		t.Errorf("empty verify = %q, want PENDING_REVIEW", got)
	}
	if r.Curfew("a", time.Now()).Playable {
		t.Error("empty curfew 应不可玩")
	}
	if r.ChargeCheck("a", 1).Allowed {
		t.Error("empty charge 应不放行")
	}
}

func TestBreakerIsOpenDiagnostic(t *testing.T) {
	p, fb := newFake("primary"), newFake("fb")
	p.failWith(errDown)
	r := New(Config{Primary: p, Fallbacks: []RealNameProvider{fb},
		Breaker: BreakerConfig{Failures: 2, OpenCalls: 100}})
	br := r.table.Load().breakers["primary"]
	if br.IsOpen() {
		t.Fatal("初始应闭合(IsOpen=false)")
	}
	for i := 0; i < 2; i++ {
		r.Verify("acc_1", IdentityInput{})
	}
	if !br.IsOpen() {
		t.Fatal("连续失败达阈值后应开路(IsOpen=true)")
	}
}

// --- consent group (v1.1, F31) ---

// fake additions: same semantics as the existing methods — non-nil err = call failure (counts toward the breaker); business results via Outcome.
func (f *fake) ConsentStatus(string) (ConsentStatus, error) {
	f.calls.Add(1)
	<-f.block
	if e := f.failed(); e != nil {
		return ConsentStatus{}, e
	}
	return ConsentStatus{State: "GRANTED"}, nil
}

func (f *fake) DeclareAge(string, string) (ConsentStatus, error) {
	f.calls.Add(1)
	<-f.block
	if e := f.failed(); e != nil {
		return ConsentStatus{}, e
	}
	return ConsentStatus{State: "ADULT"}, nil
}

func (f *fake) RequestParentConsent(string) (ConsentRequestOutcome, error) {
	f.calls.Add(1)
	<-f.block
	if e := f.failed(); e != nil {
		return ConsentRequestOutcome{}, e
	}
	return ConsentRequestOutcome{State: "PENDING_PARENT", RequestID: "req_1",
		ExpiresAt: time.Unix(0, 0).Add(72 * time.Hour), HasRequest: true}, nil
}

// TestConsentChain_SafeState whole-chain failure lands in the domain safe state (contract v1.1 "degradation safe state =
// PENDING_PARENT"); a VPC request has no safe state → zero value (HasRequest=false, State empty);
// the handler maps it to 503 — neither allowed nor with a fabricated request.
func TestConsentChain_SafeState(t *testing.T) {
	p, f1 := newFake("primary"), newFake("fb1")
	p.failWith(errDown)
	f1.failWith(errDown)
	r := New(Config{Primary: p, Fallbacks: []RealNameProvider{f1}})

	if out := r.ConsentStatus("acc_1"); out.State != "PENDING_PARENT" {
		t.Errorf("ConsentStatus 安全态 = %q, want PENDING_PARENT", out.State)
	}
	if out := r.DeclareAge("acc_1", "2016-03-01"); out.State != "PENDING_PARENT" {
		t.Errorf("DeclareAge 安全态 = %q, want PENDING_PARENT", out.State)
	}
	if out := r.RequestParentConsent("acc_1"); out.HasRequest || out.State != "" {
		t.Errorf("RequestParentConsent 安全态 = %+v, want 零值(handler 转 503)", out)
	}
}

// TestConsentChain_FallbackAndBreaker the three consent methods follow the same governance rules: primary down → fallback,
// consecutive failures open the breaker and primary is skipped (consistent with the v1 methods; breaker semantics do not vary by method).
func TestConsentChain_FallbackAndBreaker(t *testing.T) {
	p, f1 := newFake("primary"), newFake("fb1")
	p.failWith(errDown)
	r := New(Config{Primary: p, Fallbacks: []RealNameProvider{f1}})

	if out := r.ConsentStatus("acc_1"); out.State != "GRANTED" {
		t.Fatalf("consent status = %+v, want fallback 判定", out)
	}
	if out := r.DeclareAge("acc_1", "1990-01-01"); out.State != "ADULT" {
		t.Fatalf("declare = %+v, want fallback 判定", out)
	}
	if out := r.RequestParentConsent("acc_1"); !out.HasRequest || out.RequestID != "req_1" {
		t.Fatalf("parent consent = %+v, want fallback 请求", out)
	}
	// Default threshold is 5: two more failures (Declare/Request count 1 each) put the 5th failure at the open point.
	r.ConsentStatus("acc_1")
	r.ConsentStatus("acc_1")
	if got := p.callCount(); got != 5 {
		t.Fatalf("primary 计数 = %d, want 5(开路前)", got)
	}
	before := f1.callCount()
	r.ConsentStatus("acc_1") // 6th call: open, primary skipped
	if got := p.callCount(); got != 5 {
		t.Errorf("primary 计数 = %d, want 5(开路后跳过)", got)
	}
	if got := f1.callCount(); got != before+1 {
		t.Errorf("fallback 计数 = %d, want %d", got, before+1)
	}
}
