// Package hooks account cascade hook registry (contract auth.md v1.1 "Extensions and Evolution").
//
// The data-cascade scope of account deletion is subscribed to by each downstream provider itself (OnAccountDeleted registry):
// the gateway knows nothing about downstream storage; onboarding a new provider = registering a hook, contract untouched.
// Process-level registry sharing the in-memory storage's lifetime; evolves with the storage face when persistent implementations replace it.
package hooks

import "sync"

// Event name (domain.event, contract events.md naming rule; hooks follow the same naming convention).
const AccountDeleted = "account.deleted"

type subscription struct {
	id uint64
	fn func(accountID string)
}

var (
	mu   sync.Mutex
	next uint64
	subs = map[string][]subscription{}
)

// Register subscribes to an event; returns a cancel function (for test isolation / provider unload).
func Register(event string, fn func(accountID string)) func() {
	mu.Lock()
	defer mu.Unlock()
	next++
	id := next
	subs[event] = append(subs[event], subscription{id: id, fn: fn})
	return func() {
		mu.Lock()
		defer mu.Unlock()
		list := subs[event]
		for i, s := range list {
			if s.id == id {
				subs[event] = append(list[:i], list[i+1:]...)
				return
			}
		}
	}
}

// Emit fires an event; a single subscriber's panic does not affect the others (cascade failure must not block accepting the deletion).
func Emit(event, accountID string) {
	mu.Lock()
	list := make([]subscription, len(subs[event]))
	copy(list, subs[event])
	mu.Unlock()
	for _, s := range list {
		run(s.fn, accountID)
	}
}

func run(fn func(string), accountID string) {
	defer func() { _ = recover() }()
	fn(accountID)
}
