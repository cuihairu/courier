// identities.go the account_identities mapping table (contract oauth.md "Data Model").
//
// Stores only the provider + subject mapping — never the raw credential, and no Courier data flows back to the third party;
// (provider, subject) is globally unique and (accountId, provider) is unique.
package oauth

import (
	"errors"
	"sync"
	"time"
)

// Storage-layer errors (error codes are mapped uniformly by Handlers, contract oauth.md "Endpoint Contract").
var (
	ErrIdentityTaken = errors.New("oauth: 该第三方身份已绑定其他账号")
	ErrProviderBound = errors.New("oauth: 账号已绑定该提供方")
	ErrPendingDelete = errors.New("oauth: 账号注销宽限期内")
	ErrDisabled      = errors.New("oauth: 账号禁用")
	ErrDeviceLimit   = errors.New("oauth: 设备数超限")
)

// IdentityRow mapping row: accountId → accounts.id; provider is an open-set string from the
// admin-face registered collection; subject is obtained through third-party verification (clients must not self-report).
type IdentityRow struct {
	AccountID string
	Provider  string
	Subject   string
	CreatedAt time.Time
}

func identityKey(a, b string) string { return a + "\x00" + b }

// Identities in-memory account_identities table (persistence is replaced by storage engineering; the interface shape does not change).
// Independent lock domain: the host storage (account/accountalt) calls in while holding its own lock, and table operations spin-lock themselves —
// read/write ordering is orchestrated by the host (accounts first, then identities), and cross-table atomicity is the caller's responsibility.
type Identities struct {
	mu     sync.RWMutex
	byPair map[string]string            // provider\x00subject → accountID
	byAcct map[string]map[string]string // accountID → provider → subject
	rows   map[string]IdentityRow       // accountID\x00provider → row
	now    func() time.Time
}

// NewIdentities creates an empty table; now is the time injection point (test clock).
func NewIdentities(now func() time.Time) *Identities {
	if now == nil {
		now = time.Now
	}
	return &Identities{
		byPair: make(map[string]string),
		byAcct: make(map[string]map[string]string),
		rows:   make(map[string]IdentityRow),
		now:    now,
	}
}

// Find locates a mapping row by (provider, subject).
func (t *Identities) Find(provider, subject string) (IdentityRow, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	id, ok := t.byPair[identityKey(provider, subject)]
	if !ok {
		return IdentityRow{}, false
	}
	return t.rows[identityKey(id, provider)], true
}

// Bind creates a mapping: the account already bound to this provider → ErrProviderBound;
// (provider, subject) already owned by another account → ErrIdentityTaken.
func (t *Identities) Bind(accountID, provider, subject string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, dup := t.byAcct[accountID][provider]; dup {
		return ErrProviderBound
	}
	if other, taken := t.byPair[identityKey(provider, subject)]; taken && other != accountID {
		return ErrIdentityTaken
	}
	row := IdentityRow{AccountID: accountID, Provider: provider, Subject: subject, CreatedAt: t.now()}
	t.byPair[identityKey(provider, subject)] = accountID
	if t.byAcct[accountID] == nil {
		t.byAcct[accountID] = make(map[string]string)
	}
	t.byAcct[accountID][provider] = subject
	t.rows[identityKey(accountID, provider)] = row
	return nil
}

// ByAccount all mapping rows of an account, createdAt ascending (contract GET bindings).
func (t *Identities) ByAccount(accountID string) []IdentityRow {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]IdentityRow, 0, len(t.byAcct[accountID]))
	for _, row := range t.rows {
		if row.AccountID == accountID {
			out = append(out, row)
		}
	}
	for i := 1; i < len(out); i++ { // insertion sort: few rows (bindings per account are bounded)
		for j := i; j > 0 && out[j].CreatedAt.Before(out[j-1].CreatedAt); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Unbind deletes the (accountID, provider) mapping; returns whether a row was deleted (idempotent).
func (t *Identities) Unbind(accountID, provider string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := identityKey(accountID, provider)
	row, ok := t.rows[key]
	if !ok {
		return false
	}
	delete(t.rows, key)
	delete(t.byAcct[accountID], provider)
	if len(t.byAcct[accountID]) == 0 {
		delete(t.byAcct, accountID)
	}
	delete(t.byPair, identityKey(row.Provider, row.Subject))
	return true
}

// RemoveAccount account anonymization cascade: clears all mapping rows of the account (contract oauth.md "Extensions and Evolution":
// account_identities rows are cleaned up with account anonymization while accounts.id is preserved).
func (t *Identities) RemoveAccount(accountID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for key, row := range t.rows {
		if row.AccountID == accountID {
			delete(t.rows, key)
			delete(t.byPair, identityKey(row.Provider, row.Subject))
		}
	}
	delete(t.byAcct, accountID)
}
