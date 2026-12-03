// Package scribe default remote config/app state provider (M3, contracts docs/contract/config.md, app.md).
//
// Capability domain app (/v1/app/*), player-side read-only projection:
//
//	GET /v1/app/config       Bearer; all key-values matching the conditions + configVersion
//	GET /v1/app/version      anonymous allowed; version gate decision (reported appVersion → forceUpdate)
//	GET /v1/app/maintenance  anonymous allowed; maintenance switch
//	GET /v1/app/environment  anonymous allowed; scope echo
//
// Key-value editing, condition rules, publish and rollback, version and maintenance switches all go through the admin face (methods exported by this package),
// the same pattern as announcements; a successful publish broadcasts config.updated via the Notify hook (wired to chirp.Hub; nil = no push).
// The maintenance gate lives in middleware.Maintenance (allowlists /v1/app/*; this provider does no ingress governance).
package scribe

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
	"github.com/cuihairu/courier/gateway/providers"
	"github.com/cuihairu/courier/gateway/scope"
)

// DefaultName registration name (the main.go default routing table points at it).
const DefaultName = "scribe"

// EventConfigUpdated push event type (contract config.md event registry).
const EventConfigUpdated = "config.updated"

// EventBrandingUpdated push event type (contract branding.md event registry).
const EventBrandingUpdated = "branding.updated"

const prefixApp = "/v1/app/"

// Contract limits (config.md "Capabilities and Scope").
const (
	maxKeys       = 200
	maxKeyLen     = 128
	maxValueBytes = 32 * 1024
)

var keyPattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// Options constructor parameters.
type Options struct {
	// Name provider identifier (default DefaultName).
	Name string
	// RequireAuth auth middleware (main injects auth.RequireAuth(verifier));
	// nil = fail-closed (config routes always 401): forgetting to inject it must not turn into free access.
	RequireAuth func(http.Handler) http.Handler
	// Notify push hook (config.updated, argument {"configVersion": n}); nil = no push.
	Notify func(eventType string, data any)
}

// Dimension condition dimension (contract: player-side request parameters are only these three; the rest are admin-face audiences and do not enter the projection).
type Dimension string

const (
	DimPlatform   Dimension = "platform"
	DimAppVersion Dimension = "appVersion"
	DimRegion     Dimension = "region"
)

var knownDimensions = map[Dimension]bool{DimPlatform: true, DimAppVersion: true, DimRegion: true}

// Condition single-dimension condition: when the request provides the dimension, it matches only if the value ∈ Values.
// If the request omits the dimension → the condition does not participate in filtering (contract "default dimensions do not participate in filtering").
type Condition struct {
	Dimension Dimension
	Values    []string
}

// Entry one config item (admin-face entity): conditions ANDed, Percent for canary rollout.
type Entry struct {
	Key        string
	Value      any // arbitrary JSON value; serialization validation and size limits at publish time
	Conditions []Condition
	Percent    int // 0 (default) and 100 = full rollout; 1-99 = stable bucketing canary via hash(accountId|key); "not delivered" = do not publish this key

	raw json.RawMessage // serialized at publish time (the projection writes it back directly; zero marshal on the read path)
}

// VersionInfo version gate (set by the admin face).
type VersionInfo struct {
	LatestVersion string
	MinVersion    string
	UpdateURL     string
}

// MaintenanceState maintenance switch (set by the admin face).
type MaintenanceState struct {
	InMaintenance       bool
	EstimatedRecoveryAt *time.Time
	Message             string
}

// AppProvider remote config/app state projection.
type AppProvider struct {
	name   string
	auth   func(http.Handler) http.Handler
	notify func(eventType string, data any)

	mu    sync.RWMutex
	ver   int64
	items []Entry

	version VersionInfo
	maint   MaintenanceState

	brandingVer int64
	branding    map[string]json.RawMessage // branding business fields (passed through, zero interpretation)
}

// New builds the app provider.
func New(opts Options) *AppProvider {
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	authMW := func(next http.Handler) http.Handler {
		// fail-closed: reject config routes when the auth middleware is not injected (contract: this route requires Bearer).
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			aggregation.WriteError(w, middleware.TraceID(r.Context()),
				aggregation.CodeUnauthenticated, "not authenticated")
		})
	}
	if opts.RequireAuth != nil {
		authMW = opts.RequireAuth
	}
	return &AppProvider{name: opts.Name, auth: authMW, notify: opts.Notify}
}

// Name provider identifier.
func (p *AppProvider) Name() string { return p.name }

// Capability capability domain: app.
func (p *AppProvider) Capability() providers.Capability { return providers.CapApp }

// HealthCheck in-memory storage is always available.
func (p *AppProvider) HealthCheck(_ context.Context) error { return nil }

// Publish admin-face publish: fully replaces the config set and yields a new configVersion (globally monotonic; rollback =
// republishing historical content); on success broadcasts config.updated (version only).
func (p *AppProvider) Publish(entries []Entry) (int64, error) {
	if err := validateEntries(entries); err != nil {
		return 0, err
	}
	// Serialization and size-limit validation happen outside the lock (pure computation); inside the lock only the slice is replaced.
	stored := make([]Entry, len(entries))
	for i, e := range entries {
		raw, err := json.Marshal(e.Value)
		if err != nil {
			return 0, errInvalid(fmt.Sprintf("entries[%d].Value 非可序列化 JSON:%v", i, err))
		}
		if len(raw) > maxValueBytes {
			return 0, errInvalid(fmt.Sprintf("entries[%d].Value 超 32 KiB 上限", i))
		}
		e.raw = raw
		stored[i] = e
	}
	p.mu.Lock()
	p.ver++
	p.items = stored
	v := p.ver
	p.mu.Unlock()

	if p.notify != nil {
		p.notify(EventConfigUpdated, map[string]any{"configVersion": v})
	}
	return v, nil
}

// ConfigVersion current global version (tests and observability).
func (p *AppProvider) ConfigVersion() int64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.ver
}

// SetVersion admin-face setter for the version gate.
func (p *AppProvider) SetVersion(v VersionInfo) {
	p.mu.Lock()
	p.version = v
	p.mu.Unlock()
}

// SetMaintenance admin-face setter for the maintenance switch; once enabled, middleware.Maintenance blocks new sessions.
func (p *AppProvider) SetMaintenance(m MaintenanceState) {
	p.mu.Lock()
	p.maint = m
	p.mu.Unlock()
}

// InMaintenance maintenance-gate reading (the enabled callback of middleware.Maintenance).
func (p *AppProvider) InMaintenance() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.maint.InMaintenance
}

// ServeHTTP dispatches /v1/app/* (config requires Bearer; version/maintenance/environment allow anonymous).
func (p *AppProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, prefixApp)
	switch {
	case path == "config":
		if r.Method == http.MethodGet {
			p.auth(http.HandlerFunc(p.handleConfig)).ServeHTTP(w, r)
			return
		}
	case path == "version" && r.Method == http.MethodGet:
		p.handleVersion(w, r)
		return
	case path == "maintenance" && r.Method == http.MethodGet:
		p.handleMaintenance(w, r)
		return
	case path == "branding" && r.Method == http.MethodGet:
		p.handleBranding(w, r)
		return
	case path == "environment" && r.Method == http.MethodGet:
		p.handleEnvironment(w, r)
		return
	}
	aggregation.WriteError(w, middleware.TraceID(r.Context()),
		aggregation.CodeNotFound, "no route for "+r.URL.Path)
}

// handleConfig projection: conditions (request-provided dimensions participate in filtering) + canary (stable account bucketing).
func (p *AppProvider) handleConfig(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeUnauthenticated, "not authenticated")
		return
	}
	q := r.URL.Query()
	dims := map[Dimension]string{}
	for _, d := range []Dimension{DimPlatform, DimAppVersion, DimRegion} {
		if v := q.Get(string(d)); v != "" {
			dims[d] = v
		}
	}

	p.mu.RLock()
	v := p.ver
	items := make(map[string]json.RawMessage, len(p.items))
	for _, e := range p.items {
		if matchEntry(e, dims) && inGrayBucket(id.AccountID, e.Key, e.Percent) {
			items[e.Key] = e.raw
		}
	}
	p.mu.RUnlock()

	aggregation.WriteData(w, configDTO{ConfigVersion: v, Items: items})
}

// handleVersion version gate decision: appVersion omitted = no decision (forceUpdate false).
func (p *AppProvider) handleVersion(w http.ResponseWriter, r *http.Request) {
	force := false
	if av := r.URL.Query().Get("appVersion"); av != "" {
		p.mu.RLock()
		min := p.version.MinVersion
		p.mu.RUnlock()
		if min != "" {
			c, err := compareVersion(av, min)
			if err != nil {
				aggregation.WriteError(w, middleware.TraceID(r.Context()),
					aggregation.CodeInvalidArgument, "appVersion 非法(点分数字)")
				return
			}
			force = c < 0
		}
	}
	p.mu.RLock()
	dto := versionDTO{
		LatestVersion: p.version.LatestVersion,
		MinVersion:    p.version.MinVersion,
		UpdateURL:     p.version.UpdateURL,
		ForceUpdate:   force,
	}
	p.mu.RUnlock()
	aggregation.WriteData(w, dto)
}

// handleMaintenance maintenance state (still reachable while under maintenance: the maintenance gate allowlists this domain).
func (p *AppProvider) handleMaintenance(w http.ResponseWriter, _ *http.Request) {
	p.mu.RLock()
	dto := maintenanceDTO{
		InMaintenance:       p.maint.InMaintenance,
		EstimatedRecoveryAt: formatMilliPtr(p.maint.EstimatedRecoveryAt),
	}
	// Copy locally before taking the address: prevent the field pointer from escaping the read lock (race hazard).
	if msg := p.maint.Message; msg != "" {
		dto.Message = &msg
	}
	p.mu.RUnlock()
	aggregation.WriteData(w, dto)
}

// SetBranding admin-face setter for branding assets (contract branding.md: business fields pass through as a JSON object;
// version is assigned by this method and must not be used by business fields); on success broadcasts branding.updated (version only).
func (p *AppProvider) SetBranding(data []byte) (int64, error) {
	fields := make(map[string]json.RawMessage)
	if err := json.Unmarshal(data, &fields); err != nil {
		return 0, errInvalid("branding 须为 JSON 对象:" + err.Error())
	}
	if fields == nil { // "null" deserializes to a nil map; reject it the same way
		return 0, errInvalid("branding 须为 JSON 对象")
	}
	if _, reserved := fields["version"]; reserved {
		return 0, errInvalid(`branding 业务字段不得占用 "version" 键`)
	}
	p.mu.Lock()
	p.brandingVer++
	p.branding = fields
	v := p.brandingVer
	p.mu.Unlock()

	if p.notify != nil {
		p.notify(EventBrandingUpdated, map[string]any{"version": v})
	}
	return v, nil
}

// handleBranding branding projection (anonymous allowed: the login page must display branding; version is merged into the delivered business fields).
func (p *AppProvider) handleBranding(w http.ResponseWriter, _ *http.Request) {
	p.mu.RLock()
	v := p.brandingVer
	out := make(map[string]json.RawMessage, len(p.branding)+1)
	for k, raw := range p.branding {
		out[k] = raw
	}
	p.mu.RUnlock()
	out["version"] = json.RawMessage(strconv.FormatInt(v, 10))
	aggregation.WriteData(w, out)
}

// handleEnvironment scope echo (init validation; the scope is injected by middleware in the chain).
func (p *AppProvider) handleEnvironment(w http.ResponseWriter, r *http.Request) {
	s, ok := scope.FromContext(r.Context())
	if !ok {
		aggregation.WriteError(w, middleware.TraceID(r.Context()),
			aggregation.CodeInvalidArgument, "scope 缺失")
		return
	}
	aggregation.WriteData(w, environmentDTO{GameID: s.GameID, Env: s.Env})
}

// matchEntry condition projection: all conditions are decided by "filter only if the request provides it" (AND).
func matchEntry(e Entry, dims map[Dimension]string) bool {
	for _, c := range e.Conditions {
		v, provided := dims[c.Dimension]
		if !provided {
			continue // contract: default dimensions do not participate in filtering
		}
		if !contains(c.Values, v) {
			return false
		}
	}
	return true
}

// inGrayBucket canary bucketing: 0 and 100 (including out-of-range clamping) mean full rollout; 1-99 use
// fnv64(accountId|key) % 100 < percent. Depends only on account and key, not on version —
// stable for the same account across versions (the canary does not flap) and monotonically increasing (only adds, never removes).
func inGrayBucket(accountID, key string, percent int) bool {
	if percent <= 0 || percent >= 100 {
		return true
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(accountID + "|" + key))
	return h.Sum64()%100 < uint64(percent)
}

func contains(values []string, v string) bool {
	for _, s := range values {
		if s == v {
			return true
		}
	}
	return false
}

// validateEntries admin-face publish validation (contract limits and guard rails).
func validateEntries(entries []Entry) error {
	if len(entries) > maxKeys {
		return errInvalid(fmt.Sprintf("配置集 ≤%d 键", maxKeys))
	}
	seen := make(map[string]bool, len(entries))
	for i, e := range entries {
		if n := len(e.Key); n < 1 || n > maxKeyLen || !keyPattern.MatchString(e.Key) {
			return errInvalid(fmt.Sprintf("entries[%d].key 须为 1-%d 字符 [a-zA-Z0-9_.-]", i, maxKeyLen))
		}
		if seen[e.Key] {
			return errInvalid(fmt.Sprintf("重复键 %q", e.Key))
		}
		seen[e.Key] = true
		if e.Percent < 0 || e.Percent > 100 {
			return errInvalid(fmt.Sprintf("entries[%d].Percent 须为 0-100", i))
		}
		for _, c := range e.Conditions {
			if !knownDimensions[c.Dimension] {
				return errInvalid(fmt.Sprintf("entries[%d] 未知条件维度 %q(玩家侧仅 platform/appVersion/region)", i, c.Dimension))
			}
			if len(c.Values) == 0 {
				return errInvalid(fmt.Sprintf("entries[%d] 条件 %s 缺 Values", i, c.Dimension))
			}
		}
	}
	return nil
}

// compareVersion dotted numeric version comparison (a<b → -1, a=b → 0, a>b → 1); missing segments are padded with 0.
func compareVersion(a, b string) (int, error) {
	as, err := versionSegments(a)
	if err != nil {
		return 0, err
	}
	bs, err := versionSegments(b)
	if err != nil {
		return 0, err
	}
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		x, y := 0, 0
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		if x != y {
			if x < y {
				return -1, nil
			}
			return 1, nil
		}
	}
	return 0, nil
}

func versionSegments(v string) ([]int, error) {
	if v == "" {
		return nil, errInvalid("版本号为空")
	}
	parts := strings.Split(v, ".")
	out := make([]int, len(parts))
	for i, s := range parts {
		n := 0
		if s == "" {
			return nil, errInvalid(fmt.Sprintf("版本段 %q 非法", s))
		}
		for _, ch := range s {
			if ch < '0' || ch > '9' {
				return nil, errInvalid(fmt.Sprintf("版本段 %q 非数字", s))
			}
			n = n*10 + int(ch-'0')
		}
		out[i] = n
	}
	return out, nil
}

// errInvalid parameter-class error (envelope COMMON_INVALID_ARGUMENT).
type invalidError string

func (e invalidError) Error() string { return string(e) }

func errInvalid(msg string) error { return invalidError(msg) }

// wire DTO (contract data model, camelCase).

type configDTO struct {
	ConfigVersion int64                      `json:"configVersion"`
	Items         map[string]json.RawMessage `json:"items"`
}

type versionDTO struct {
	LatestVersion string `json:"latestVersion"`
	MinVersion    string `json:"minVersion"`
	UpdateURL     string `json:"updateUrl,omitempty"`
	ForceUpdate   bool   `json:"forceUpdate"`
}

type maintenanceDTO struct {
	InMaintenance       bool    `json:"inMaintenance"`
	EstimatedRecoveryAt *string `json:"estimatedRecoveryAt,omitempty"`
	Message             *string `json:"message,omitempty"`
}

type environmentDTO struct {
	GameID string `json:"gameId"`
	Env    string `json:"env"`
}

func formatMilliPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
	return &s
}
