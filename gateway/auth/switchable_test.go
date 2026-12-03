// Batch 18: SwitchableVerifier redirection semantics (nil ignored / switch takes effect).
package auth

import (
	"context"
	"sync"
	"testing"
)

func TestSwitchableRedirect(t *testing.T) {
	v := NewSwitchable(stubVerifier{id: Identity{AccountID: "acc_1"}})
	if id, err := v.Verify(context.Background(), "tok"); err != nil || id.AccountID != "acc_1" {
		t.Fatalf("初始目标: %v %v", id, err)
	}

	v.SetTarget(stubVerifier{id: Identity{AccountID: "acc_2"}})
	if id, err := v.Verify(context.Background(), "tok"); err != nil || id.AccountID != "acc_2" {
		t.Fatalf("切换后: %v %v", id, err)
	}

	v.SetTarget(nil) // nil is ignored, the target survives
	if id, err := v.Verify(context.Background(), "tok"); err != nil || id.AccountID != "acc_2" {
		t.Fatalf("nil 后: %v %v", id, err)
	}
}

// Evidence for roadmap phase C ("disable/hot reload must not break in-flight requests") on the identity side:
// when switching races in-flight verifications, each in-flight call gets either the old target's or the new target's identity
// (the reference is captured once, no intermediate state exists, no panic / no race under -race); same bar as router.Reload's "in-flight finishes on the old table".
func TestSwitchableSetTarget_ConcurrentInFlightCompletes(t *testing.T) {
	a := stubVerifier{id: Identity{AccountID: "acc_a"}}
	b := stubVerifier{id: Identity{AccountID: "acc_b"}}
	v := NewSwitchable(a)

	const workers = 8
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() { // switcher: re-points repeatedly while verification is in progress
		defer wg.Done()
		for i := 0; i < 200; i++ {
			if i%2 == 0 {
				v.SetTarget(b)
			} else {
				v.SetTarget(a)
			}
		}
		close(stop)
	}()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				id, err := v.Verify(context.Background(), "tok")
				if err != nil || (id.AccountID != "acc_a" && id.AccountID != "acc_b") {
					t.Errorf("在途验证出现中间态: %v %v", id, err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
