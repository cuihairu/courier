package account

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/providers/oauth"
	"github.com/cuihairu/courier/gateway/session"
)

// Storage-layer errors (error codes are mapped by the upper layer; see docs/contract/auth.md).
var (
	ErrEmailTaken         = errors.New("account: 邮箱已被注册")
	ErrDeviceLimit        = errors.New("account: 设备数超限")
	ErrNotFound           = errors.New("account: 不存在")
	ErrAlreadyBound       = errors.New("account: 账号已绑定邮箱")
	ErrDisabled           = errors.New("account: 账号禁用")
	ErrDeleteTokenInvalid = errors.New("account: 撤销 token 无效或过期")
)

// Options storage and session parameters (contract auth.md: TTLs/limits are integrator-configurable; the contract does not freeze the values).
type Options struct {
	AccessTTL     time.Duration // default 15m
	RefreshTTL    time.Duration // default 30d
	MaxDevices    int           // default 5
	Iterations    int           // PBKDF2 iterations, default 210000 (tests lower it)
	RatePerMinute int           // per-IP rate limit on sensitive endpoints, default 10
	RateBurst     int           // default 10
	DeleteGrace   time.Duration // delete grace period (v1.1): negative = unset, falls back to default 14d; 0 = EMAIL also deletes immediately; capped at 30d (clamped by the admin face)
	OAuthDisabled bool          // oauth domain off (v1.1, oauth.md "swappable and switchable"); true → oauth endpoints 501
	Clock         func() time.Time
}

// fillDefaults fills in defaults.
func (o *Options) fillDefaults() {
	if o.AccessTTL <= 0 {
		o.AccessTTL = 15 * time.Minute
	}
	if o.RefreshTTL <= 0 {
		o.RefreshTTL = 30 * 24 * time.Hour
	}
	if o.MaxDevices <= 0 {
		o.MaxDevices = 5
	}
	if o.Iterations <= 0 {
		o.Iterations = DefaultIterations
	}
	if o.RatePerMinute <= 0 {
		o.RatePerMinute = 10
	}
	if o.RateBurst <= 0 {
		o.RateBurst = 10
	}
	if o.DeleteGrace < 0 {
		// negative = unset, falls back to the contract default; 0 is a legal setting (EMAIL also deletes immediately, contract 0-30d).
		o.DeleteGrace = DefaultDeleteGrace
	}
	if o.DeleteGrace > 30*24*time.Hour {
		o.DeleteGrace = 30 * 24 * time.Hour // contract cap, admin-face config clamp
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
}

// Account/session status enums (contract auth.md "data model"; the last two values are the v1.1
// delete flow; OAUTH is a v1.1 addition, frozen with oauth.md v1 — pure third-party login accounts, no credential row).
const (
	AccountEmail       = "EMAIL"
	AccountGuest       = "GUEST"
	AccountOauth       = "OAUTH"
	StatusActive       = "ACTIVE"
	StatusDisabled     = "DISABLED"
	StatusPendingDel   = "PENDING_DELETE"
	StatusDeleted      = "DELETED"
	DefaultDeleteGrace = 14 * 24 * time.Hour
)

// Row structures of the four tables; field semantics match docs/contract/auth.md "data model".
type accountRow struct {
	id          string    // acc_<uuidv7>
	typ         string    // EMAIL | GUEST
	email       string    // empty for GUEST
	status      string    // ACTIVE | DISABLED | PENDING_DELETE | DELETED
	deleteAfter time.Time // moment the PENDING_DELETE grace expires (v1.1)
	createdAt   time.Time
	updatedAt   time.Time
}

type credentialRow struct {
	accountID  string
	hash, salt []byte
	algo       string
	iterations int
	updatedAt  time.Time
}

type sessionRow struct {
	id               string // ses_<uuidv7>
	accountID        string
	gameID, env      string
	deviceID         string // optional
	accessHash       string // sha256 hex; the plaintext is never stored
	refreshHash      string
	prevRefreshHash  string // replay detection (contract auth.md "Token model")
	accessExpiresAt  time.Time
	refreshExpiresAt time.Time
	createdAt        time.Time
	revokedAt        *time.Time
}

type deviceRow struct {
	id         string // dev_<uuidv7>
	accountID  string
	deviceID   string
	platform   string
	createdAt  time.Time
	lastSeenAt time.Time
}

// pendingDeleteRow delete-grace row (v1.1): tokenHash stores the hash only, one-shot.
type pendingDeleteRow struct {
	accountID string
	tokenHash string
	expiresAt time.Time
}

// Store in-memory storage; the four-table structure is isomorphic to the auth.md appendix DDL
// (plus the v1.1 oauth-domain account_identities mapping table); coarse-grained mutex.
// Persistence (SQLite/Postgres) replaces it in later M1 work; the interface shape stays.
type Store struct {
	mu   sync.Mutex
	opts Options

	accounts       map[string]*accountRow
	credentials    map[string]*credentialRow
	sessions       map[string]*sessionRow
	devices        map[string]*deviceRow
	pendingDeletes map[string]*pendingDeleteRow // tokenHash → grace row (v1.1)
	identities     *oauth.Identities            // account_identities (v1.1, oauth.md)

	emailIndex     map[string]string // email → accountID
	guestDevIndex  map[string]string // deviceId → guest accountID (guest idempotency)
	deviceKeys     map[string]string // "accountID|deviceId" → row ID
	accessIndex    map[string]string // sha256(access) → sessionID
	refreshIndex   map[string]string // sha256(current refresh) → sessionID
	prevRefreshIdx map[string]string // sha256(previous refresh) → sessionID (replay detection)
}

// NewStore in-memory storage.
func NewStore(opts Options) *Store {
	opts.fillDefaults()
	s := &Store{
		opts:           opts,
		accounts:       make(map[string]*accountRow),
		credentials:    make(map[string]*credentialRow),
		sessions:       make(map[string]*sessionRow),
		devices:        make(map[string]*deviceRow),
		pendingDeletes: make(map[string]*pendingDeleteRow),
		emailIndex:     make(map[string]string),
		guestDevIndex:  make(map[string]string),
		deviceKeys:     make(map[string]string),
		accessIndex:    make(map[string]string),
		refreshIndex:   make(map[string]string),
		prevRefreshIdx: make(map[string]string),
	}
	s.identities = oauth.NewIdentities(s.now)
	return s
}

// Options read-only access.
func (s *Store) Options() Options { return s.opts }

func (s *Store) now() time.Time { return s.opts.Clock() }

func (s *Store) newID(prefix string, t time.Time) (string, error) {
	id, err := newUUIDv7(t)
	if err != nil {
		return "", err
	}
	return prefix + id, nil
}

// --- accounts ---

// CreateEmailAccount registers an EMAIL account; existing email → ErrEmailTaken.
func (s *Store) CreateEmailAccount(email, password string) (accountRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.now()
	if _, taken := s.emailIndex[email]; taken {
		return accountRow{}, ErrEmailTaken
	}
	hash, salt, err := hashPassword(password, s.opts.Iterations)
	if err != nil {
		return accountRow{}, err
	}
	id, err := s.newID("acc_", t)
	if err != nil {
		return accountRow{}, err
	}
	s.accounts[id] = &accountRow{id: id, typ: AccountEmail, email: email, status: StatusActive, createdAt: t, updatedAt: t}
	s.emailIndex[email] = id
	s.credentials[id] = &credentialRow{
		accountID: id, hash: hash, salt: salt,
		algo: AlgoPBKDF2SHA256, iterations: s.opts.Iterations, updatedAt: t,
	}
	return *s.accounts[id], nil
}

// EnsureGuestAccount guest idempotency per device (auth.md "data model: devices"; audit
// 2026-11-11 P1 fix: the old handler's "FindGuestByDevice→CreateGuestAccount" took the lock twice, so
// concurrent same-deviceId requests both found nothing and each created an account, yielding two GUEST
// accounts with the first one orphaned off the device index). Dedup check and account creation now share
// one critical section; if it exists → return the existing account (existed=true), otherwise create and bind the first device (first bind is exempt from the limit).
func (s *Store) EnsureGuestAccount(deviceID, platform string) (acc accountRow, existed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.guestDevIndex[deviceID]; ok {
		if cur, ok := s.accounts[id]; ok && cur.typ == AccountGuest {
			return *cur, true, nil
		}
	}
	t := s.now()
	id, err := s.newID("acc_", t)
	if err != nil {
		return accountRow{}, false, err
	}
	row := &accountRow{id: id, typ: AccountGuest, status: StatusActive, createdAt: t, updatedAt: t}
	s.accounts[id] = row
	if _, err := s.bindDeviceLocked(row, deviceID, platform, t); err != nil {
		delete(s.accounts, id)
		return accountRow{}, false, err
	}
	return *row, false, nil
}

// GetAccount looks up by ID.
func (s *Store) GetAccount(id string) (accountRow, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[id]
	if !ok {
		return accountRow{}, false
	}
	return *acc, true
}

// BindEmail guest-to-registered upgrade: writes email + credentials; non-guest → ErrAlreadyBound; taken → ErrEmailTaken.
func (s *Store) BindEmail(accountID, email, password string) (accountRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.now()
	acc, ok := s.accounts[accountID]
	if !ok {
		return accountRow{}, ErrNotFound
	}
	if acc.typ != AccountGuest {
		return accountRow{}, ErrAlreadyBound
	}
	if other, taken := s.emailIndex[email]; taken && other != accountID {
		return accountRow{}, ErrEmailTaken
	}
	hash, salt, err := hashPassword(password, s.opts.Iterations)
	if err != nil {
		return accountRow{}, err
	}
	acc.typ = AccountEmail
	acc.email = email
	acc.updatedAt = t
	s.emailIndex[email] = accountID
	s.credentials[accountID] = &credentialRow{
		accountID: accountID, hash: hash, salt: salt,
		algo: AlgoPBKDF2SHA256, iterations: s.opts.Iterations, updatedAt: t,
	}
	return *acc, nil
}

// VerifyEmailPassword login check; missing account or credentials and wrong password both return false (anti-enumeration).
func (s *Store) VerifyEmailPassword(email, password string) (accountRow, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.emailIndex[email]
	if !ok {
		return accountRow{}, false
	}
	cred, ok := s.credentials[id]
	if !ok {
		return accountRow{}, false
	}
	if !verifyPassword(password, cred.salt, cred.hash, cred.iterations) {
		return accountRow{}, false
	}
	return *s.accounts[id], true
}

// --- devices ---

func deviceKey(accountID, deviceID string) string { return accountID + "|" + deviceID }

func (s *Store) countDevicesLocked(accountID string) int {
	n := 0
	for _, d := range s.devices {
		if d.accountID == accountID {
			n++
		}
	}
	return n
}

// bindDeviceLocked touches lastSeenAt when already bound; new devices are subject to the limit.
func (s *Store) bindDeviceLocked(acc *accountRow, deviceID, platform string, t time.Time) (deviceRow, error) {
	key := deviceKey(acc.id, deviceID)
	if rowID, exists := s.deviceKeys[key]; exists {
		d := s.devices[rowID]
		d.platform = platform
		d.lastSeenAt = t
		return *d, nil
	}
	if s.countDevicesLocked(acc.id) >= s.opts.MaxDevices {
		return deviceRow{}, ErrDeviceLimit
	}
	devID, err := s.newID("dev_", t)
	if err != nil {
		return deviceRow{}, err
	}
	d := &deviceRow{
		id: devID, accountID: acc.id,
		deviceID: deviceID, platform: platform,
		createdAt: t, lastSeenAt: t,
	}
	s.devices[d.id] = d
	s.deviceKeys[key] = d.id
	if acc.typ == AccountGuest {
		s.guestDevIndex[deviceID] = acc.id
	}
	return *d, nil
}

// EnsureBindDevice binds a device at login.
func (s *Store) EnsureBindDevice(accountID, deviceID, platform string) (deviceRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[accountID]
	if !ok {
		return deviceRow{}, ErrNotFound
	}
	return s.bindDeviceLocked(acc, deviceID, platform, s.now())
}

// ListDevices device list (auth.md GET /devices).
func (s *Store) ListDevices(accountID string) []deviceRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]deviceRow, 0)
	for _, d := range s.devices {
		if d.accountID == accountID {
			out = append(out, *d)
		}
	}
	return out
}

// UnbindDevice unbinds and revokes all sessions of that device; returns false if the device does not exist.
// After a guest account unbinds, the next guest login on the same device creates a new guest account (the idempotency key dies with the unbind).
func (s *Store) UnbindDevice(accountID, deviceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := deviceKey(accountID, deviceID)
	rowID, ok := s.deviceKeys[key]
	if !ok {
		return false
	}
	delete(s.devices, rowID)
	delete(s.deviceKeys, key)
	if s.guestDevIndex[deviceID] == accountID {
		delete(s.guestDevIndex, deviceID)
	}
	t := s.now()
	for _, sess := range s.sessions {
		if sess.accountID == accountID && sess.deviceID == deviceID && sess.revokedAt == nil {
			sess.revokedAt = &t
		}
	}
	return true
}

// --- sessions ---

// sha256Hex tokens are stored as hashes only (contract: never store the plaintext).
func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func genToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// CreateSession issues a session, returning the plaintext access/refresh (visible this once); disabled account → ErrDisabled.
func (s *Store) CreateSession(accountID, gameID, env, deviceID string) (sess sessionRow, access, refresh string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[accountID]
	if !ok {
		return sessionRow{}, "", "", ErrNotFound
	}
	if acc.status != StatusActive {
		return sessionRow{}, "", "", ErrDisabled
	}
	t := s.now()
	access, err = genToken()
	if err != nil {
		return sessionRow{}, "", "", err
	}
	refresh, err = genToken()
	if err != nil {
		return sessionRow{}, "", "", err
	}
	sessID, err := s.newID("ses_", t)
	if err != nil {
		return sessionRow{}, "", "", err
	}
	row := &sessionRow{
		id:               sessID,
		accountID:        accountID,
		gameID:           gameID,
		env:              env,
		deviceID:         deviceID,
		accessHash:       sha256Hex(access),
		refreshHash:      sha256Hex(refresh),
		accessExpiresAt:  t.Add(s.opts.AccessTTL),
		refreshExpiresAt: t.Add(s.opts.RefreshTTL),
		createdAt:        t,
	}
	s.sessions[row.id] = row
	s.accessIndex[row.accessHash] = row.id
	s.refreshIndex[row.refreshHash] = row.id
	return *row, access, refresh, nil
}

// RefreshOutcome the atomic verdict of ConsumeRefresh (contract auth.md POST /refresh table).
type RefreshOutcome int

const (
	RefreshInvalid RefreshOutcome = iota // unknown token
	RefreshRotated                       // current generation, rotation done
	RefreshReused                        // previous-generation replay, the whole session already revoked in the same critical section
	RefreshRevoked                       // current generation but the session is revoked (err=auth.ErrTokenRevoked)
	RefreshExpired                       // current generation but past the refresh TTL (err=auth.ErrTokenExpired)
)

// ConsumeRefresh locate + verdict + mutation all in one critical section (audit 2026-11-11 P1 fix:
// the old two-phase lock LookupRefresh→RotateSession/ReuseDetected took the lock twice, so concurrent
// refreshes of one session both read the current generation and both rotated, bypassing replay detection
// and leaving the first arrival's freshly rotated token one generation behind — normal use got misjudged
// REUSED and the whole session revoked). The current-generation path keeps the original pre-rotation checks
// and generation turnover (old refresh into previous, old access dies immediately); the previous-generation path
// revokes synchronously. err carries a sentinel only for Revoked/Expired for error-code mapping; RefreshInvalid+err is an internal genToken error.
func (s *Store) ConsumeRefresh(refresh string) (out RefreshOutcome, sess sessionRow, access, newRefresh string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := sha256Hex(refresh)
	id, ok := s.refreshIndex[h]
	if !ok {
		id, ok = s.prevRefreshIdx[h]
		if !ok {
			return RefreshInvalid, sessionRow{}, "", "", nil
		}
		// previous-generation replay = leaked token → revoke the whole session (auth.md POST /refresh table).
		if row, ok := s.sessions[id]; ok && row.revokedAt == nil {
			t := s.now()
			row.revokedAt = &t
		}
		return RefreshReused, sessionRow{}, "", "", nil
	}
	row, ok := s.sessions[id]
	if !ok {
		return RefreshInvalid, sessionRow{}, "", "", nil
	}
	if row.revokedAt != nil {
		return RefreshRevoked, sessionRow{}, "", "", auth.ErrTokenRevoked
	}
	t := s.now()
	if t.After(row.refreshExpiresAt) {
		return RefreshExpired, sessionRow{}, "", "", auth.ErrTokenExpired // the client should re-login
	}
	access, err = genToken()
	if err != nil {
		return RefreshInvalid, sessionRow{}, "", "", err
	}
	newRefresh, err = genToken()
	if err != nil {
		return RefreshInvalid, sessionRow{}, "", "", err
	}
	if row.prevRefreshHash != "" {
		delete(s.prevRefreshIdx, row.prevRefreshHash) // keep only the previous generation
	}
	delete(s.refreshIndex, row.refreshHash)
	delete(s.accessIndex, row.accessHash) // the old access dies immediately (auth.md "Token model")
	row.prevRefreshHash = row.refreshHash
	s.prevRefreshIdx[row.prevRefreshHash] = row.id

	row.accessHash = sha256Hex(access)
	row.refreshHash = sha256Hex(newRefresh)
	s.accessIndex[row.accessHash] = row.id
	s.refreshIndex[row.refreshHash] = row.id
	row.accessExpiresAt = t.Add(s.opts.AccessTTL)
	row.refreshExpiresAt = t.Add(s.opts.RefreshTTL)
	return RefreshRotated, *row, access, newRefresh, nil
}

// RevokeSession revokes a single session (logout); idempotent.
func (s *Store) RevokeSession(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if row, ok := s.sessions[sessionID]; ok && row.revokedAt == nil {
		t := s.now()
		row.revokedAt = &t
	}
}

// SessionByAccessToken implements session.SessionStore (hash table lookup).
func (s *Store) SessionByAccessToken(_ context.Context, accessToken string) (session.SessionView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.sessions[s.accessIndex[sha256Hex(accessToken)]]
	if !ok {
		return session.SessionView{}, false
	}
	return session.SessionView{
		ID:            row.id,
		AccountID:     row.accountID,
		AccountStatus: s.accounts[row.accountID].status,
		GameID:        row.gameID,
		Env:           row.env,
		DeviceID:      row.deviceID,
		AccessExpires: row.accessExpiresAt,
		Revoked:       row.revokedAt != nil,
	}, true
}

// --- delete flow (v1.1, auth.md POST /account/delete) ---

// RequestDelete delete acceptance: EMAIL + grace > 0 → enter PENDING_DELETE, revoke all sessions,
// issue a one-shot cancel token (repeated acceptance re-issues; the old token dies immediately);
// otherwise anonymize and delete at once (GUEST always immediate; EMAIL follows the admin-face grace=0 setting).
// Returns: whether the grace period was entered, the plaintext cancelToken (non-empty only in the grace period), deletedAt (only for immediate deletes).
func (s *Store) RequestDelete(accountID string, grace time.Duration) (pending bool, cancelToken string, deletedAt *time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[accountID]
	if !ok {
		return false, "", nil, ErrNotFound
	}
	if acc.status != StatusActive && acc.status != StatusPendingDel {
		return false, "", nil, ErrDisabled
	}
	t := s.now()
	if acc.typ == AccountEmail && grace > 0 {
		acc.status = StatusPendingDel
		acc.deleteAfter = t.Add(grace)
		acc.updatedAt = t
		s.revokeAccountSessionsLocked(accountID, t)
		token, err := genToken()
		if err != nil {
			return false, "", nil, err
		}
		for h, row := range s.pendingDeletes { // re-issuing invalidates the old token
			if row.accountID == accountID {
				delete(s.pendingDeletes, h)
			}
		}
		s.pendingDeletes[sha256Hex(token)] = &pendingDeleteRow{accountID: accountID, expiresAt: acc.deleteAfter}
		return true, token, nil, nil
	}
	if !s.anonymizeLocked(acc, t) {
		return false, "", nil, ErrNotFound
	}
	d := t
	return false, "", &d, nil
}

// revokeAccountSessionsLocked revokes all sessions of an account (revoked upon acceptance, grace period included); the lock must be held.
func (s *Store) revokeAccountSessionsLocked(accountID string, t time.Time) {
	for _, sess := range s.sessions {
		if sess.accountID == accountID && sess.revokedAt == nil {
			sess.revokedAt = &t
		}
	}
}

// ConsumeCancelToken validates and consumes the cancel token (one-shot): match and not expired →
// returns accountID; mismatch / used / expired → ErrDeleteTokenInvalid (auth.md v1.1).
func (s *Store) ConsumeCancelToken(token string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.pendingDeletes[sha256Hex(token)]
	if !ok {
		return "", ErrDeleteTokenInvalid
	}
	delete(s.pendingDeletes, sha256Hex(token))
	if s.now().After(row.expiresAt) {
		return "", ErrDeleteTokenInvalid
	}
	return row.accountID, nil
}

// CancelDelete undoes the deletion: the account returns to ACTIVE; already-revoked sessions are not
// restored (re-login required); no state beyond the grace timer survives (a new delete request walks acceptance again).
func (s *Store) CancelDelete(accountID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if acc, ok := s.accounts[accountID]; ok && acc.status == StatusPendingDel {
		acc.status = StatusActive
		acc.deleteAfter = time.Time{}
		acc.updatedAt = s.now()
	}
	for h, row := range s.pendingDeletes {
		if row.accountID == accountID {
			delete(s.pendingDeletes, h)
		}
	}
}

// anonymizeLocked anonymization (auth.md v1.1 execution semantics = anonymize, not physically delete rows):
// clears PII (email, credentials, device rows and all indexes); the id survives for foreign keys and audit,
// status=DELETED; the guest idempotency index is cleared too — the same device entering after deletion = a new guest account. The lock must be held.
func (s *Store) anonymizeLocked(acc *accountRow, t time.Time) bool {
	if acc.status == StatusDeleted {
		return false
	}
	if acc.email != "" {
		delete(s.emailIndex, acc.email)
	}
	acc.email = ""
	acc.status = StatusDeleted
	acc.deleteAfter = time.Time{}
	acc.updatedAt = t
	delete(s.credentials, acc.id)
	for h, row := range s.pendingDeletes { // the grace dies with the terminal state
		if row.accountID == acc.id {
			delete(s.pendingDeletes, h)
		}
	}
	for key, rowID := range s.deviceKeys {
		if row := s.devices[rowID]; row != nil && row.accountID == acc.id {
			delete(s.devices, rowID)
			delete(s.deviceKeys, key)
			if s.guestDevIndex[row.deviceID] == acc.id {
				delete(s.guestDevIndex, row.deviceID)
			}
		}
	}
	s.identities.RemoveAccount(acc.id) // v1.1 oauth: mapping rows are cleaned up by anonymization (reserved by oauth.md extension)
	return true
}

// FinalizeIfExpired finalizes an expired grace period (PENDING_DELETE → anonymized DELETED); the trigger
// timing is a server implementation detail (the contract does not constrain it) — here it is lazy:
// opportunistically before login/bind/guest. Returns whether finalization ran.
func (s *Store) FinalizeIfExpired(accountID string) bool {
	s.mu.Lock()
	acc, ok := s.accounts[accountID]
	if !ok || acc.status != StatusPendingDel {
		s.mu.Unlock()
		return false
	}
	deadline := acc.deleteAfter
	s.mu.Unlock()
	if deadline.IsZero() || s.now().Before(deadline) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.accounts[accountID]
	if !ok || cur.status != StatusPendingDel || s.now().Before(cur.deleteAfter) {
		return false
	}
	return s.anonymizeLocked(cur, s.now())
}

// --- third-party identity (v1.1, oauth.md; oauth.Store adapter, oauth.Handlers shared endpoint handling) ---

func toOAuthAccount(a accountRow) oauth.Account {
	return oauth.Account{ID: a.id, Type: a.typ, Status: a.status, Email: a.email, CreatedAt: a.createdAt}
}

// FindOAuth looks up a bound account by (provider, subject); an anonymized account's mapping rows
// were cleaned up with the anonymization, so it is naturally unfindable (the same subject exchanging again = a new OAUTH account, same semantics as guests).
func (s *Store) FindOAuth(provider, subject string) (oauth.Account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.identities.Find(provider, subject)
	if !ok {
		return oauth.Account{}, false
	}
	acc, ok := s.accounts[row.AccountID]
	if !ok {
		return oauth.Account{}, false
	}
	return toOAuthAccount(*acc), true
}

// CreateOAuth registers a type=OAUTH account and writes the mapping (contract oauth.md: a miss means
// create; no credential row, behavior aligned with the GUEST minimal-credential shape); optionally binds
// a device, rolling the whole thing back when over the limit. A device over-limit uniformly returns oauth.ErrDeviceLimit (oauth-domain sentinel, uniformly mapped by Handlers).
func (s *Store) CreateOAuth(provider, subject, deviceID, platform string) (oauth.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.now()
	id, err := s.newID("acc_", t)
	if err != nil {
		return oauth.Account{}, err
	}
	acc := &accountRow{id: id, typ: AccountOauth, status: StatusActive, createdAt: t, updatedAt: t}
	s.accounts[id] = acc
	if err := s.identities.Bind(id, provider, subject); err != nil {
		delete(s.accounts, id)
		return oauth.Account{}, err
	}
	if deviceID != "" {
		if _, err := s.bindDeviceLocked(acc, deviceID, platform, t); err != nil {
			s.identities.Unbind(id, provider)
			delete(s.accounts, id)
			if errors.Is(err, ErrDeviceLimit) {
				return oauth.Account{}, oauth.ErrDeviceLimit
			}
			return oauth.Account{}, err
		}
	}
	return toOAuthAccount(*acc), nil
}

// CreateOAuthSession issues a session in the oauth domain (reuses CreateSession, projects oauth.Session).
func (s *Store) CreateOAuthSession(accountID, gameID, env, deviceID string) (oauth.Session, error) {
	sess, access, refresh, err := s.CreateSession(accountID, gameID, env, deviceID)
	if err != nil {
		if errors.Is(err, ErrDisabled) {
			return oauth.Session{}, oauth.ErrDisabled
		}
		return oauth.Session{}, err
	}
	acc, ok := s.GetAccount(accountID)
	if !ok {
		return oauth.Session{}, ErrNotFound
	}
	return oauth.Session{
		Account:          toOAuthAccount(acc),
		AccessToken:      access,
		AccessExpiresAt:  sess.accessExpiresAt,
		RefreshToken:     refresh,
		RefreshExpiresAt: sess.refreshExpiresAt,
		DeviceID:         deviceID,
	}, nil
}

// BindOAuth binds a third-party identity to an account (contract oauth.md POST bind): rebinding
// the same provider → oauth.ErrProviderBound (COMMON_INVALID_ARGUMENT); a subject already owned
// by another account → oauth.ErrIdentityTaken (OAUTH_IDENTITY_TAKEN); grace-period accounts are
// rejected (race defense — sessions are revoked on acceptance, so normally unreachable).
func (s *Store) BindOAuth(accountID, provider, subject string) (oauth.IdentityRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[accountID]
	if !ok {
		return oauth.IdentityRow{}, ErrNotFound
	}
	if acc.status == StatusPendingDel {
		return oauth.IdentityRow{}, oauth.ErrPendingDelete
	}
	if err := s.identities.Bind(accountID, provider, subject); err != nil {
		return oauth.IdentityRow{}, err
	}
	row, _ := s.identities.Find(provider, subject)
	return row, nil
}

// UnbindOAuth unbinds and deletes the mapping row (idempotent); unbinding does not affect the account itself (oauth.md).
func (s *Store) UnbindOAuth(accountID, provider string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.identities.Unbind(accountID, provider)
}

// ListBindings the bound list, createdAt ascending (does not return subject).
func (s *Store) ListBindings(accountID string) []oauth.IdentityRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.identities.ByAccount(accountID)
}
