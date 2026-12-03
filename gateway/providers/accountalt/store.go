// store.go flat-map storage (deliberately unlike the self-built "per-entity maps + session row table").
//
// Session facts (generation/revocation/refresh expiry) live in a single session row + the signed-token
// claim; accounts use one ID map + email index + guest-device index; devices are counted per account set (limit semantics matching self-built).
// Every read returns a value copy (safe to use outside the lock without races).
package accountalt

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/providers/oauth"
)

// Storage-layer errors (error codes are mapped by the upper layer; contract docs/contract/auth.md).
var (
	ErrEmailTaken         = errors.New("accountalt: 邮箱已被注册")
	ErrDeviceLimit        = errors.New("accountalt: 设备数超限")
	ErrAlreadyBound       = errors.New("accountalt: 账号已绑定邮箱")
	ErrDisabled           = errors.New("accountalt: 账号禁用")
	ErrNotFound           = errors.New("accountalt: 不存在")
	ErrDeleteTokenInvalid = errors.New("accountalt: 撤销 token 无效或过期")
)

// Options the same knobs as the self-built implementation (contract auth.md: TTLs/limits are integrator-configurable, values not frozen).
type Options struct {
	AccessTTL     time.Duration // default 15m
	RefreshTTL    time.Duration // default 30d
	MaxDevices    int           // default 5
	Iterations    int           // PBKDF2 iterations, default 600000 (tests lower it)
	RatePerMinute int           // per-IP rate limit on sensitive endpoints, default 10
	RateBurst     int           // default 10
	DeleteGrace   time.Duration // delete grace period (v1.1): negative = unset, falls back to default 14d; 0 = delete immediately; capped at 30d
	OAuthDisabled bool          // oauth domain off (v1.1, oauth.md "swappable and switchable"); true → oauth endpoints 501
	Clock         func() time.Time
	SigningKey    SigningKey // overrides the signing key (tests / instances sharing a key; an illegal one panics, fail fast)
}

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
		o.DeleteGrace = 30 * 24 * time.Hour
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
}

type altAccount struct {
	id          string
	typ         string    // EMAIL | GUEST | OAUTH (v1.1 oauth.md)
	email       string    // non-empty once bound
	status      string    // ACTIVE | DISABLED | PENDING_DELETE | DELETED
	deleteAfter time.Time // moment the PENDING_DELETE grace expires (v1.1)
	passHash    []byte
	passSalt    []byte
	createdAt   time.Time
}

// Status enums (same values as self-built; elsewhere accountalt conventionally uses literals, the delete flow goes through these constants).
const (
	StatusPendingDel   = "PENDING_DELETE"
	StatusDeleted      = "DELETED"
	DefaultDeleteGrace = 14 * 24 * time.Hour

	// DefaultIterations PBKDF2 iteration count default (OWASP 2023 password storage: 600,000 for PBKDF2-HMAC-SHA256).
	DefaultIterations = 600000
)

type altSession struct {
	id             string
	accountID      string
	deviceID       string
	gameID         string
	env            string
	gen            int    // current refresh generation (first issue = 1, rotation +1)
	accessNonce    string // marker of the current access token; rotation swaps it, voiding the old token
	revoked        bool
	refreshExpires time.Time
	createdAt      time.Time
}

type altDevice struct {
	id        string
	deviceID  string // client device identifier (distinct from the row id, same semantics as self-built)
	platform  string
	createdAt time.Time
}

type Store struct {
	mu         sync.RWMutex
	opts       *Options
	codec      *codec
	accounts   map[string]*altAccount
	byEmail    map[string]string
	byGuest    map[string]string // deviceID → guest account ID
	sessions   map[string]*altSession
	devices    map[string]map[string]*altDevice // accountID → deviceID → row
	pending    map[string]pendingDeleteRow      // tokenHash → grace row (v1.1; the token is stored as a hash only)
	identities *oauth.Identities                // account_identities (v1.1, oauth.md)
}

// pendingDeleteRow delete-grace row (v1.1): a one-shot cancel token.
type pendingDeleteRow struct {
	accountID string
	expiresAt time.Time
}

func NewStore(opts *Options) *Store {
	c, err := newCodec(opts.SigningKey)
	if err != nil {
		panic(fmt.Sprintf("accountalt: %v", err))
	}
	s := &Store{
		opts:       opts,
		codec:      c,
		accounts:   make(map[string]*altAccount),
		byEmail:    make(map[string]string),
		byGuest:    make(map[string]string),
		sessions:   make(map[string]*altSession),
		devices:    make(map[string]map[string]*altDevice),
		pending:    make(map[string]pendingDeleteRow),
		identities: oauth.NewIdentities(opts.Clock),
	}
	return s
}

func (s *Store) now() time.Time { return s.opts.Clock() }

func newID(prefix string, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("accountalt: rand: %v", err))
	}
	return prefix + "_" + hex.EncodeToString(b)
}

func (s *Store) CreateEmailAccount(email, password string) (altAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.byEmail[email]; dup {
		return altAccount{}, ErrEmailTaken
	}
	hash, salt, err := hashPassword(password, s.opts.Iterations)
	if err != nil {
		return altAccount{}, err
	}
	acc := &altAccount{
		id: newID("acctalt", 12), typ: "EMAIL", email: email, status: "ACTIVE",
		passHash: hash, passSalt: salt, createdAt: s.now(),
	}
	s.accounts[acc.id] = acc
	s.byEmail[email] = acc.id
	return *acc, nil
}

func (s *Store) CreateGuestAccount(deviceID, platform string) altAccount {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.byGuest[deviceID]; ok {
		return *s.accounts[id]
	}
	acc := &altAccount{
		id: newID("acctalt", 12), typ: "GUEST", status: "ACTIVE", createdAt: s.now(),
	}
	s.accounts[acc.id] = acc
	s.byGuest[deviceID] = acc.id
	return *acc
}

func (s *Store) FindGuestByDevice(deviceID string) (altAccount, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.byGuest[deviceID]
	if !ok {
		return altAccount{}, false
	}
	return *s.accounts[id], true
}

func (s *Store) GetAccount(id string) (altAccount, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	acc, ok := s.accounts[id]
	if !ok {
		return altAccount{}, false
	}
	return *acc, true
}

func (s *Store) BindEmail(accountID, email, password string) (altAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[accountID]
	if !ok {
		return altAccount{}, ErrNotFound
	}
	if acc.typ != "GUEST" || acc.email != "" {
		return altAccount{}, ErrAlreadyBound
	}
	if _, dup := s.byEmail[email]; dup {
		return altAccount{}, ErrEmailTaken
	}
	hash, salt, err := hashPassword(password, s.opts.Iterations)
	if err != nil {
		return altAccount{}, err
	}
	acc.typ = "EMAIL"
	acc.email = email
	acc.passHash = hash
	acc.passSalt = salt
	s.byEmail[email] = acc.id
	return *acc, nil
}

func (s *Store) VerifyEmailPassword(email, password string) (altAccount, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.byEmail[email]
	if !ok {
		return altAccount{}, false
	}
	acc := s.accounts[id]
	if !verifyPassword(password, acc.passSalt, acc.passHash, s.opts.Iterations) {
		return altAccount{}, false
	}
	return *acc, true
}

// EnsureBindDevice idempotent binding; a new device over the limit → ErrDeviceLimit (same semantics as self-built).
func (s *Store) EnsureBindDevice(accountID, deviceID, platform string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bindDeviceLocked(accountID, deviceID, platform)
}

// bindDeviceLocked idempotent binding, lock-held body (reused under the write lock when creating OAUTH accounts). The lock must be held.
func (s *Store) bindDeviceLocked(accountID, deviceID, platform string) error {
	set, ok := s.devices[accountID]
	if !ok {
		set = make(map[string]*altDevice)
		s.devices[accountID] = set
	}
	if _, exists := set[deviceID]; exists {
		return nil
	}
	if len(set) >= s.opts.MaxDevices {
		return ErrDeviceLimit
	}
	set[deviceID] = &altDevice{
		id: newID("devalt", 8), deviceID: deviceID, platform: platform, createdAt: s.now(),
	}
	return nil
}

func (s *Store) ListDevices(accountID string) []altDevice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	set := s.devices[accountID]
	out := make([]altDevice, 0, len(set))
	for _, d := range set {
		out = append(out, *d)
	}
	return out
}

func (s *Store) UnbindDevice(accountID, deviceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.devices[accountID]
	if _, ok := set[deviceID]; !ok {
		return false
	}
	delete(set, deviceID)
	return true
}

// RevokeDeviceSessions revokes all sessions of that account on that device (unbind semantics: every device session dies).
func (s *Store) RevokeDeviceSessions(accountID, deviceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		if sess.accountID == accountID && sess.deviceID == deviceID {
			sess.revoked = true
		}
	}
}

// CreateSession first-generation session (gen=1) and issues both tokens (session facts live in the claim, storage keeps only state).
func (s *Store) CreateSession(accountID, gameID, env, deviceID string) (sessID, access, refresh string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[accountID]; !ok {
		return "", "", "", ErrNotFound
	}
	now := s.now()
	sess := &altSession{
		id: newID("sessalt", 12), accountID: accountID, deviceID: deviceID,
		gameID: gameID, env: env, gen: 1, refreshExpires: now.Add(s.opts.RefreshTTL),
		createdAt: now,
	}
	s.sessions[sess.id] = sess
	n := nonce()
	sess.accessNonce = n
	return sess.id,
		s.codec.issueAccess(sess.id, accountID, deviceID, gameID, env, now.Add(s.opts.AccessTTL), n),
		s.codec.issueRefresh(sess.id, 1, sess.refreshExpires),
		nil
}

// Rotate bumps the generation +1 and issues fresh tokens; the caller has already checked generation and expiry.
func (s *Store) Rotate(sessID string) (access, refresh string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessID]
	if !ok {
		return "", "", ErrNotFound
	}
	now := s.now()
	sess.gen++
	sess.refreshExpires = now.Add(s.opts.RefreshTTL)
	n := nonce()
	sess.accessNonce = n
	return s.codec.issueAccess(sess.id, sess.accountID, sess.deviceID, sess.gameID, sess.env, now.Add(s.opts.AccessTTL), n),
		s.codec.issueRefresh(sess.id, sess.gen, sess.refreshExpires),
		nil
}

// RefreshDecision the atomic verdict of ConsumeRefresh (contract auth.md POST /refresh table).
type RefreshDecision int

const (
	RefreshInvalid RefreshDecision = iota // session missing or generation ahead of the truth (forged)
	RefreshRotated                        // current generation, rotation completed with generation +1
	RefreshReused                         // previous-generation replay, the whole session already revoked in the same critical section
	RefreshRevoked                        // session revoked
	RefreshExpired                        // the refresh claim is past exp
)

// ConsumeRefresh session load + generation verdict + rotate/revoke all in one critical section (audit
// 2026-11-11 P1 fix: the old handler's "lock → read Session → verdict → Rotate/Revoke under a second lock"
// was two-phase, so concurrent refreshes of one session both read the current generation and both Rotated,
// bypassing replay detection and leaving the first arrival's freshly rotated token one generation behind —
// normal use got misjudged REUSED with the whole session revoked). Verdict order follows the old handler: not found → revoked → expired → generation.
func (s *Store) ConsumeRefresh(sessID string, gen int, expiresAt time.Time) (RefreshDecision, altSession, string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessID]
	if !ok {
		return RefreshInvalid, altSession{}, "", ""
	}
	if sess.revoked {
		return RefreshRevoked, *sess, "", ""
	}
	if s.now().After(expiresAt) {
		return RefreshExpired, *sess, "", ""
	}
	switch {
	case gen < sess.gen:
		// previous-generation replay = leaked token → revoke the whole session (auth.md POST /refresh table).
		sess.revoked = true
		return RefreshReused, *sess, "", ""
	case gen > sess.gen:
		return RefreshInvalid, *sess, "", ""
	}
	now := s.now()
	sess.gen++
	sess.refreshExpires = now.Add(s.opts.RefreshTTL)
	n := nonce()
	sess.accessNonce = n
	return RefreshRotated, *sess,
		s.codec.issueAccess(sess.id, sess.accountID, sess.deviceID, sess.gameID, sess.env, now.Add(s.opts.AccessTTL), n),
		s.codec.issueRefresh(sess.id, sess.gen, sess.refreshExpires)
}

func (s *Store) RevokeSession(sessID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessID]; ok {
		sess.revoked = true
	}
}

func (s *Store) Session(sessID string) (altSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[sessID]
	if !ok {
		return altSession{}, false
	}
	return *sess, true
}

func (s *Store) SetAccountStatus(accountID, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if acc, ok := s.accounts[accountID]; ok {
		acc.status = status
	}
}

// --- delete flow (v1.1, auth.md POST /account/delete; semantics matching self-built, storage shape differs) ---

// RequestDelete delete acceptance: EMAIL + grace > 0 → PENDING_DELETE + revoke all sessions +
// a one-shot cancel token (repeated acceptance re-issues); otherwise anonymize and delete immediately.
func (s *Store) RequestDelete(accountID string, grace time.Duration) (pending bool, cancelToken string, deletedAt *time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.accounts[accountID]
	if !ok {
		return false, "", nil, ErrNotFound
	}
	if acc.status != "ACTIVE" && acc.status != StatusPendingDel {
		return false, "", nil, ErrDisabled
	}
	t := s.now()
	s.revokeAccountSessionsLocked(accountID, t) // revoked upon acceptance (the immediate-delete path included)
	if acc.typ == "EMAIL" && grace > 0 {
		acc.status = StatusPendingDel
		acc.deleteAfter = t.Add(grace)
		token := newID("deltok", 24)
		for h, row := range s.pending { // re-issuing invalidates the old token
			if row.accountID == accountID {
				delete(s.pending, h)
			}
		}
		s.pending[tokenHash(token)] = pendingDeleteRow{accountID: accountID, expiresAt: acc.deleteAfter}
		return true, token, nil, nil
	}
	if !s.anonymizeLocked(acc, t) {
		return false, "", nil, ErrNotFound
	}
	d := t
	return false, "", &d, nil
}

func (s *Store) revokeAccountSessionsLocked(accountID string, t time.Time) {
	for _, sess := range s.sessions {
		if sess.accountID == accountID {
			sess.revoked = true
		}
	}
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ConsumeCancelToken validates and consumes the cancel token (one-shot); invalid/used/expired → ErrDeleteTokenInvalid.
func (s *Store) ConsumeCancelToken(token string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := tokenHash(token)
	row, ok := s.pending[h]
	if !ok {
		return "", ErrDeleteTokenInvalid
	}
	delete(s.pending, h)
	if s.now().After(row.expiresAt) {
		return "", ErrDeleteTokenInvalid
	}
	return row.accountID, nil
}

// CancelDelete undoes the deletion: back to ACTIVE; already-revoked sessions are not restored (re-login required).
func (s *Store) CancelDelete(accountID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if acc, ok := s.accounts[accountID]; ok && acc.status == StatusPendingDel {
		acc.status = "ACTIVE"
		acc.deleteAfter = time.Time{}
	}
	for h, row := range s.pending {
		if row.accountID == accountID {
			delete(s.pending, h)
		}
	}
}

// anonymizeLocked anonymization: clears PII (email, credentials, device rows and indexes); the id survives,
// status=DELETED; the guest idempotency index is cleared (the same device entering after deletion = a new guest account). The lock must be held.
func (s *Store) anonymizeLocked(acc *altAccount, t time.Time) bool {
	if acc.status == StatusDeleted {
		return false
	}
	if acc.email != "" {
		delete(s.byEmail, acc.email)
	}
	acc.email = ""
	acc.passHash = nil
	acc.passSalt = nil
	acc.status = StatusDeleted
	acc.deleteAfter = time.Time{}
	delete(s.devices, acc.id)
	for dev, id := range s.byGuest {
		if id == acc.id {
			delete(s.byGuest, dev)
		}
	}
	for h, row := range s.pending {
		if row.accountID == acc.id {
			delete(s.pending, h)
		}
	}
	s.identities.RemoveAccount(acc.id) // v1.1 oauth: mapping rows are cleaned up by anonymization (reserved by oauth.md extension)
	return true
}

// FinalizeIfExpired finalizes an expired grace period (lazy, opportunistic before login/bind); returns whether finalization ran.
func (s *Store) FinalizeIfExpired(accountID string) bool {
	s.mu.RLock()
	acc, ok := s.accounts[accountID]
	if !ok || acc.status != StatusPendingDel {
		s.mu.RUnlock()
		return false
	}
	deadline := acc.deleteAfter
	s.mu.RUnlock()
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

func toOAuthAccount(a altAccount) oauth.Account {
	return oauth.Account{ID: a.id, Type: a.typ, Status: a.status, Email: a.email, CreatedAt: a.createdAt}
}

// FindOAuth looks up a bound account by (provider, subject); an anonymized account's mapping rows
// were cleaned up with the anonymization, so it is naturally unfindable (the same subject exchanging again = a new OAUTH account, same semantics as guests).
func (s *Store) FindOAuth(provider, subject string) (oauth.Account, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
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

// CreateOAuth registers a type=OAUTH account and writes the mapping (contract oauth.md: a miss means create;
// no credential row, behavior aligned with the GUEST minimal-credential shape); optionally binds a device, rolling the whole thing back when over the limit.
func (s *Store) CreateOAuth(provider, subject, deviceID, platform string) (oauth.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc := &altAccount{
		id: newID("acctalt", 12), typ: "OAUTH", status: "ACTIVE", createdAt: s.now(),
	}
	s.accounts[acc.id] = acc
	if err := s.identities.Bind(acc.id, provider, subject); err != nil {
		delete(s.accounts, acc.id)
		return oauth.Account{}, err
	}
	if deviceID != "" {
		if err := s.bindDeviceLocked(acc.id, deviceID, platform); err != nil {
			s.identities.Unbind(acc.id, provider)
			delete(s.accounts, acc.id)
			return oauth.Account{}, oauth.ErrDeviceLimit
		}
	}
	return toOAuthAccount(*acc), nil
}

// CreateOAuthSession issues a session in the oauth domain (reuses CreateSession, projects oauth.Session;
// the access expiry lives in the claim, the projection derives it from the same TTL).
func (s *Store) CreateOAuthSession(accountID, gameID, env, deviceID string) (oauth.Session, error) {
	sessID, access, refresh, err := s.CreateSession(accountID, gameID, env, deviceID)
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
	sess, ok := s.Session(sessID)
	if !ok {
		return oauth.Session{}, ErrNotFound
	}
	return oauth.Session{
		Account:          toOAuthAccount(acc),
		AccessToken:      access,
		AccessExpiresAt:  sess.createdAt.Add(s.opts.AccessTTL),
		RefreshToken:     refresh,
		RefreshExpiresAt: sess.refreshExpires,
		DeviceID:         deviceID,
	}, nil
}

// BindOAuth binds a third-party identity to an account (contract oauth.md POST bind): rebinding
// the same provider → oauth.ErrProviderBound (COMMON_INVALID_ARGUMENT); a subject already owned
// by another account → oauth.ErrIdentityTaken (OAUTH_IDENTITY_TAKEN); grace-period accounts are rejected (race defense).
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.identities.ByAccount(accountID)
}
