// SIGHUP config hot reload (F78 phase 1, batch 99; decision made: signal driven, zero new attack surface —
// no admin endpoint; file watching and admin endpoints (prerequisite = admin-plane auth contract) wait for phase 2).
//
// Startup assembly and the SIGHUP reload share one mergeConfig + followTargets.apply path: the startup code only
// re-pointed default→alt one-way on the first config read, but reloading back to the default primary must be able to point back,
// otherwise the verifier/push source/maintenance gate stay stuck on the old implementation after a table switch.
package main

import (
	"sync/atomic"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/providers/account"
	"github.com/cuihairu/courier/gateway/providers/accountalt"
	"github.com/cuihairu/courier/gateway/providers/chirp"
	"github.com/cuihairu/courier/gateway/providers/chirpalt"
	"github.com/cuihairu/courier/gateway/providers/scribe"
	"github.com/cuihairu/courier/gateway/providers/scribealt"
)

// atomicFn is an atomic function pointer: the seam for runtime re-pointing (same precedent as auth.Switchable;
// a closure capturing a plain variable would race if rewritten at runtime).
type atomicFn[T any] struct{ v atomic.Pointer[T] }

func newAtomicFn[T any](initial T) *atomicFn[T] {
	a := &atomicFn[T]{}
	a.Set(initial)
	return a
}

func (a *atomicFn[T]) Set(f T) { a.v.Store(&f) }

func (a *atomicFn[T]) Get() T { return *a.v.Load() }

// followTargets holds the runtime seams that follow their capability domain's primary: the identity verifier (identity), the
// push source (messages), the maintenance gate (app). The verifier is co-located with the primary store, the push source
// with the stream endpoint, and the maintenance gate reads the same source — switching primary without re-pointing makes the new implementation exist in name only.
type followTargets struct {
	identity      *auth.Switchable
	idVerifier    auth.Verifier // courier-account
	idAltVerifier auth.Verifier // courier-account-alt
	publish       *atomicFn[func(string, any)]
	pubDefault    func(string, any) // chirp
	pubAlt        func(string, any) // chirp-alt
	maint         *atomicFn[func() bool]
	maintDefault  func() bool // scribe
	maintAlt      func() bool // scribe-alt
}

// apply re-points the three seams per the user routing table; it only honours the two implementations' registered
// names — Disabled, empty primary and unknown names leave things untouched (same rules as startup assembly, fallbacks not involved).
func (ft *followTargets) apply(user providers.Config) {
	if cc, ok := user[providers.CapIdentity]; ok {
		switch cc.Primary {
		case accountalt.DefaultName:
			ft.identity.SetTarget(ft.idAltVerifier)
		case account.DefaultName:
			ft.identity.SetTarget(ft.idVerifier)
		}
	}
	if cc, ok := user[providers.CapMessages]; ok {
		switch cc.Primary {
		case chirpalt.DefaultName:
			ft.publish.Set(ft.pubAlt)
		case chirp.DefaultName:
			ft.publish.Set(ft.pubDefault)
		}
	}
	if cc, ok := user[providers.CapApp]; ok {
		switch cc.Primary {
		case scribealt.DefaultName:
			ft.maint.Set(ft.maintAlt)
		case scribe.DefaultName:
			ft.maint.Set(ft.maintDefault)
		}
	}
}

// mergeConfig overlays the user table on the built-in defaults (domains absent from the user table keep the default).
func mergeConfig(defaults, user providers.Config) providers.Config {
	merged := make(providers.Config, len(defaults)+len(user))
	for cap, cc := range defaults {
		merged[cap] = cc
	}
	for cap, cc := range user {
		merged[cap] = cc
	}
	return merged
}
