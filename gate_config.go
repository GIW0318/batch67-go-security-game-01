package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// keyEntry is one installed signing-key generation. The embedded SigningKey is
// treated as immutable once installed; rotation installs a fresh entry and
// retirement removes the entry.
type keyEntry struct {
	key SigningKey
}

type budgetState struct {
	used int
}

// gateCounters holds the cumulative process counters. The gauge-like values
// (replay ledger size, tracked clients) are derived from the maps in Stats.
type gateCounters struct {
	Exchanges         int
	Accepted          int
	Rejected          int
	ExpiredRejected   int
	AudienceRejected  int
	ResourceRejected  int
	ScopeRejected     int
	ChainRejected     int
	TenantRejected    int
	TokenTypeRejected int
	ReplayRejected    int
	BudgetRejected    int
	KeyRejected       int
	RevokedRejected   int
	IssuedTokens      int
	SnapshotSaves     int
	SnapshotRestores  int
	SnapshotFailures  int
}

// atomicStats holds cumulative counters with lock-free updates so the
// high-concurrency exchange path never blocks on a statistics mutex.
type atomicStats struct {
	Exchanges         atomic.Int64
	Accepted          atomic.Int64
	Rejected          atomic.Int64
	ExpiredRejected   atomic.Int64
	AudienceRejected  atomic.Int64
	ResourceRejected  atomic.Int64
	ScopeRejected     atomic.Int64
	ChainRejected     atomic.Int64
	TenantRejected    atomic.Int64
	TokenTypeRejected atomic.Int64
	ReplayRejected    atomic.Int64
	BudgetRejected    atomic.Int64
	KeyRejected       atomic.Int64
	RevokedRejected   atomic.Int64
	IssuedTokens      atomic.Int64
	SnapshotSaves     atomic.Int64
	SnapshotRestores  atomic.Int64
	SnapshotFailures  atomic.Int64
}

func (a *atomicStats) load() gateCounters {
	return gateCounters{
		Exchanges:         int(a.Exchanges.Load()),
		Accepted:          int(a.Accepted.Load()),
		Rejected:          int(a.Rejected.Load()),
		ExpiredRejected:   int(a.ExpiredRejected.Load()),
		AudienceRejected:  int(a.AudienceRejected.Load()),
		ResourceRejected:  int(a.ResourceRejected.Load()),
		ScopeRejected:     int(a.ScopeRejected.Load()),
		ChainRejected:     int(a.ChainRejected.Load()),
		TenantRejected:    int(a.TenantRejected.Load()),
		TokenTypeRejected: int(a.TokenTypeRejected.Load()),
		ReplayRejected:    int(a.ReplayRejected.Load()),
		BudgetRejected:    int(a.BudgetRejected.Load()),
		KeyRejected:       int(a.KeyRejected.Load()),
		RevokedRejected:   int(a.RevokedRejected.Load()),
		IssuedTokens:      int(a.IssuedTokens.Load()),
		SnapshotSaves:     int(a.SnapshotSaves.Load()),
		SnapshotRestores:  int(a.SnapshotRestores.Load()),
		SnapshotFailures:  int(a.SnapshotFailures.Load()),
	}
}

func (a *atomicStats) store(c gateCounters) {
	a.Exchanges.Store(int64(c.Exchanges))
	a.Accepted.Store(int64(c.Accepted))
	a.Rejected.Store(int64(c.Rejected))
	a.ExpiredRejected.Store(int64(c.ExpiredRejected))
	a.AudienceRejected.Store(int64(c.AudienceRejected))
	a.ResourceRejected.Store(int64(c.ResourceRejected))
	a.ScopeRejected.Store(int64(c.ScopeRejected))
	a.ChainRejected.Store(int64(c.ChainRejected))
	a.TenantRejected.Store(int64(c.TenantRejected))
	a.TokenTypeRejected.Store(int64(c.TokenTypeRejected))
	a.ReplayRejected.Store(int64(c.ReplayRejected))
	a.BudgetRejected.Store(int64(c.BudgetRejected))
	a.KeyRejected.Store(int64(c.KeyRejected))
	a.RevokedRejected.Store(int64(c.RevokedRejected))
	a.IssuedTokens.Store(int64(c.IssuedTokens))
	a.SnapshotSaves.Store(int64(c.SnapshotSaves))
	a.SnapshotRestores.Store(int64(c.SnapshotRestores))
	a.SnapshotFailures.Store(int64(c.SnapshotFailures))
}

// gateView is the immutable verification context used by the lock-free
// validation phase of an exchange. A new view is published whenever the clock
// or key set changes.
type gateView struct {
	cfg         GateConfig
	now         time.Time
	keys        map[string]SigningKey
	activeKey   SigningKey
	policyIndex map[string]ResourcePolicy
}

func (v *gateView) nowTime() time.Time {
	if v.now.IsZero() {
		return time.Now().UTC()
	}
	return v.now.UTC()
}

// OauthTokenExchangeGate owns the signing key set, replay ledger, per-client
// budgets, issued token records and snapshot generation for one token
// exchange endpoint.
type OauthTokenExchangeGate struct {
	cfg      GateConfig
	configFP string
	mu       sync.RWMutex
	now      time.Time
	keys     map[string]*keyEntry
	keyOrder []string
	activeID string
	maxGen   uint64
	mintJTIs map[string]string
	replay   map[string]*ReplayRecord
	budgets  map[string]*budgetState
	tokens   map[string]*TokenRecord
	stats    *atomicStats
	view     atomic.Pointer[gateView]
	snapGen  uint64
}

// NewOauthTokenExchangeGate validates cfg, applies defaults and builds an
// empty gate.
func NewOauthTokenExchangeGate(in GateConfig) (*OauthTokenExchangeGate, error) {
	cfg, err := normalizeConfig(in)
	if err != nil {
		return nil, err
	}
	g := &OauthTokenExchangeGate{
		cfg:      cfg,
		configFP: configFingerprint(cfg),
		keys:     make(map[string]*keyEntry),
		mintJTIs: make(map[string]string),
		replay:   make(map[string]*ReplayRecord),
		budgets:  make(map[string]*budgetState),
		tokens:   make(map[string]*TokenRecord),
		stats:    &atomicStats{},
	}
	g.publishViewLocked()
	return g, nil
}

// publishViewLocked builds an immutable verification snapshot from the
// current configuration, clock and key registry. Callers must hold g.mu.
func (g *OauthTokenExchangeGate) publishViewLocked() {
	keys := make(map[string]SigningKey, len(g.keys))
	var active SigningKey
	for id, entry := range g.keys {
		keys[id] = entry.key
		if id == g.activeID {
			active = entry.key
		}
	}
	policyIndex := make(map[string]ResourcePolicy, len(g.cfg.ResourcePolicies))
	for _, policy := range g.cfg.ResourcePolicies {
		policyIndex[policy.Resource] = policy
	}
	g.view.Store(&gateView{cfg: g.cfg, now: g.now, keys: keys, activeKey: active, policyIndex: policyIndex})
}

// Config returns the normalized gate configuration.
func (g *OauthTokenExchangeGate) Config() GateConfig {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return cloneConfig(g.cfg)
}

// SetNow replaces the gate clock for deterministic expiry, skew and key
// overlap checks.
func (g *OauthTokenExchangeGate) SetNow(now time.Time) error {
	g.mu.Lock()
	g.now = now
	g.publishViewLocked()
	g.mu.Unlock()
	return nil
}

// SnapshotGeneration returns the generation of the last successful snapshot
// or restore.
func (g *OauthTokenExchangeGate) SnapshotGeneration() uint64 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.snapGen
}

// ActorDepthLimit returns the configured actor chain depth limit.
func (g *OauthTokenExchangeGate) ActorDepthLimit() int {
	return g.cfg.MaxActorDepth
}

// ReplayLimit returns the configured replay ledger capacity.
func (g *OauthTokenExchangeGate) ReplayLimit() int {
	return g.cfg.MaxReplayEntries
}

func (g *OauthTokenExchangeGate) clockNowLocked() time.Time {
	if g.now.IsZero() {
		return time.Now().UTC()
	}
	return g.now.UTC()
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneConfig(c GateConfig) GateConfig {
	c.AllowedAudiences = cloneStrings(c.AllowedAudiences)
	c.AllowedResources = cloneStrings(c.AllowedResources)
	if c.AllowedSubjectTypes != nil {
		c.AllowedSubjectTypes = append([]TokenType(nil), c.AllowedSubjectTypes...)
	}
	if c.ResourcePolicies != nil {
		policies := make([]ResourcePolicy, len(c.ResourcePolicies))
		for i, p := range c.ResourcePolicies {
			p.Audiences = cloneStrings(p.Audiences)
			p.Scopes = cloneStrings(p.Scopes)
			policies[i] = p
		}
		c.ResourcePolicies = policies
	}
	return c
}

func configError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidConfig, fmt.Sprintf(format, args...))
}

func uniqueNonEmpty(values []string, label string) (map[string]struct{}, error) {
	seen := make(map[string]struct{}, len(values))
	for _, v := range values {
		if v == "" {
			return nil, configError("%s contains an empty entry", label)
		}
		if _, dup := seen[v]; dup {
			return nil, configError("%s contains a duplicate entry %q", label, v)
		}
		seen[v] = struct{}{}
	}
	return seen, nil
}

// normalizeConfig applies documented defaults and rejects every configuration
// that would weaken or exceed a hard boundary.
func normalizeConfig(in GateConfig) (GateConfig, error) {
	c := cloneConfig(in)

	if c.Tenant == "" {
		return c, configError("tenant is required")
	}
	if c.Issuer == "" {
		return c, configError("issuer is required")
	}
	if c.TokenEndpointAudience == "" {
		return c, configError("token endpoint audience is required")
	}

	if len(c.AllowedAudiences) == 0 {
		return c, configError("AllowedAudiences must be non-empty")
	}
	if _, err := uniqueNonEmpty(c.AllowedAudiences, "AllowedAudiences"); err != nil {
		return c, err
	}
	if len(c.AllowedResources) == 0 {
		return c, configError("AllowedResources must be non-empty")
	}
	allowedResources, err := uniqueNonEmpty(c.AllowedResources, "AllowedResources")
	if err != nil {
		return c, err
	}
	if len(c.AllowedSubjectTypes) == 0 {
		return c, configError("AllowedSubjectTypes must be non-empty")
	}
	subjectTypeSeen := make(map[TokenType]struct{}, len(c.AllowedSubjectTypes))
	for _, tt := range c.AllowedSubjectTypes {
		if tt == "" {
			return c, configError("AllowedSubjectTypes contains an empty type")
		}
		if _, dup := subjectTypeSeen[tt]; dup {
			return c, configError("AllowedSubjectTypes contains duplicate %q", tt)
		}
		subjectTypeSeen[tt] = struct{}{}
	}

	if len(c.ResourcePolicies) == 0 {
		return c, configError("ResourcePolicies must be non-empty")
	}
	policyResources := make(map[string]struct{}, len(c.ResourcePolicies))
	for i := range c.ResourcePolicies {
		p := &c.ResourcePolicies[i]
		if p.Resource == "" {
			return c, configError("resource policy %d has an empty resource", i)
		}
		if _, ok := allowedResources[p.Resource]; !ok {
			return c, configError("resource policy %q is not in AllowedResources", p.Resource)
		}
		if _, dup := policyResources[p.Resource]; dup {
			return c, configError("duplicate resource policy for %q", p.Resource)
		}
		policyResources[p.Resource] = struct{}{}
		if len(p.Audiences) == 0 {
			return c, configError("resource policy %q requires audiences", p.Resource)
		}
		if _, err := uniqueNonEmpty(p.Audiences, "policy "+p.Resource+" audiences"); err != nil {
			return c, err
		}
		if len(p.Scopes) == 0 {
			return c, configError("resource policy %q requires scopes", p.Resource)
		}
		if _, err := uniqueNonEmpty(p.Scopes, "policy "+p.Resource+" scopes"); err != nil {
			return c, err
		}
	}
	if len(policyResources) != len(allowedResources) {
		return c, configError("every allowed resource must have exactly one policy")
	}

	if c.MaxActorDepth == 0 {
		c.MaxActorDepth = ActorChainMaxHops
	}
	if c.MaxActorDepth < 0 || c.MaxActorDepth > ActorChainMaxHops {
		return c, configError("MaxActorDepth %d outside [1,%d]", c.MaxActorDepth, ActorChainMaxHops)
	}

	if c.MaxReplayEntries == 0 {
		c.MaxReplayEntries = ReplayLedgerMaxEntries
	}
	if c.MaxReplayEntries < 0 || c.MaxReplayEntries > ReplayLedgerMaxEntries {
		return c, configError("MaxReplayEntries %d outside [1,%d]", c.MaxReplayEntries, ReplayLedgerMaxEntries)
	}

	if c.PerClientExchangeBudget == 0 {
		c.PerClientExchangeBudget = DefaultClientExchangeBudget
	}
	if c.PerClientExchangeBudget < 0 || c.PerClientExchangeBudget > ClientExchangeBudgetCeiling {
		return c, configError("PerClientExchangeBudget %d outside [1,%d]", c.PerClientExchangeBudget, ClientExchangeBudgetCeiling)
	}

	if c.MaxClockSkew == 0 {
		c.MaxClockSkew = 30 * time.Second
	}
	if c.MaxClockSkew < 0 {
		return c, configError("MaxClockSkew must be non-negative")
	}

	if c.MaxTokenLifetime == 0 {
		c.MaxTokenLifetime = 5 * time.Minute
	}
	if c.MaxTokenLifetime < 0 {
		return c, configError("MaxTokenLifetime must be non-negative")
	}
	if c.MinTokenLifetime == 0 {
		c.MinTokenLifetime = time.Second
	}
	if c.MinTokenLifetime < 0 {
		return c, configError("MinTokenLifetime must be non-negative")
	}
	if c.MinTokenLifetime > c.MaxTokenLifetime {
		return c, configError("MinTokenLifetime exceeds MaxTokenLifetime")
	}

	if c.MaxScopes == 0 {
		c.MaxScopes = 16
	}
	if c.MaxScopes < 0 {
		return c, configError("MaxScopes must be non-negative")
	}
	if c.MaxScopeBytes == 0 {
		c.MaxScopeBytes = 64
	}
	if c.MaxScopeBytes < 0 {
		return c, configError("MaxScopeBytes must be non-negative")
	}
	if c.MaxAudienceCount == 0 {
		c.MaxAudienceCount = 8
	}
	if c.MaxAudienceCount < 0 {
		return c, configError("MaxAudienceCount must be non-negative")
	}
	if c.MaxResourceCount == 0 {
		c.MaxResourceCount = 8
	}
	if c.MaxResourceCount < 0 {
		return c, configError("MaxResourceCount must be non-negative")
	}
	if c.MaxSubjectTokenBytes == 0 {
		c.MaxSubjectTokenBytes = 4096
	}
	if c.MaxSubjectTokenBytes < 0 {
		return c, configError("MaxSubjectTokenBytes must be non-negative")
	}
	if c.MaxActorTokenBytes == 0 {
		c.MaxActorTokenBytes = 4096
	}
	if c.MaxActorTokenBytes < 0 {
		return c, configError("MaxActorTokenBytes must be non-negative")
	}
	if c.MaxIssuedTokens == 0 {
		c.MaxIssuedTokens = 1_000_000
	}
	if c.MaxIssuedTokens < 0 {
		return c, configError("MaxIssuedTokens must be non-negative")
	}

	return c, nil
}

// configFingerprint returns a stable hash of the normalized configuration so a
// snapshot can be rejected when it was produced by a different gate identity.
func configFingerprint(c GateConfig) string {
	canonical := struct {
		Tenant                string           `json:"tenant"`
		Issuer                string           `json:"issuer"`
		TokenEndpointAudience string           `json:"token_endpoint_audience"`
		AllowedAudiences      []string         `json:"allowed_audiences"`
		AllowedResources      []string         `json:"allowed_resources"`
		ResourcePolicies      []ResourcePolicy `json:"resource_policies"`
		AllowedSubjectTypes   []TokenType      `json:"allowed_subject_types"`
		MaxActorDepth         int              `json:"max_actor_depth"`
		MaxReplayEntries      int              `json:"max_replay_entries"`
		PerClientBudget       int              `json:"per_client_budget"`
		MaxClockSkewNanos     int64            `json:"max_clock_skew_nanos"`
		MaxTokenLifeNanos     int64            `json:"max_token_lifetime_nanos"`
		MinTokenLifeNanos     int64            `json:"min_token_lifetime_nanos"`
		MaxScopes             int              `json:"max_scopes"`
		MaxScopeBytes         int              `json:"max_scope_bytes"`
		MaxAudienceCount      int              `json:"max_audience_count"`
		MaxResourceCount      int              `json:"max_resource_count"`
		MaxSubjectBytes       int              `json:"max_subject_bytes"`
		MaxActorBytes         int              `json:"max_actor_bytes"`
		MaxIssuedTokens       int              `json:"max_issued_tokens"`
	}{
		Tenant:                c.Tenant,
		Issuer:                c.Issuer,
		TokenEndpointAudience: c.TokenEndpointAudience,
		AllowedAudiences:      c.AllowedAudiences,
		AllowedResources:      c.AllowedResources,
		ResourcePolicies:      c.ResourcePolicies,
		AllowedSubjectTypes:   c.AllowedSubjectTypes,
		MaxActorDepth:         c.MaxActorDepth,
		MaxReplayEntries:      c.MaxReplayEntries,
		PerClientBudget:       c.PerClientExchangeBudget,
		MaxClockSkewNanos:     int64(c.MaxClockSkew),
		MaxTokenLifeNanos:     int64(c.MaxTokenLifetime),
		MinTokenLifeNanos:     int64(c.MinTokenLifetime),
		MaxScopes:             c.MaxScopes,
		MaxScopeBytes:         c.MaxScopeBytes,
		MaxAudienceCount:      c.MaxAudienceCount,
		MaxResourceCount:      c.MaxResourceCount,
		MaxSubjectBytes:       c.MaxSubjectTokenBytes,
		MaxActorBytes:         c.MaxActorTokenBytes,
		MaxIssuedTokens:       c.MaxIssuedTokens,
	}
	body, err := json.Marshal(canonical)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// InstallSigningKey installs the next signing-key generation. The generation
// must increase by exactly one; a repeated or lower generation is rejected as
// a rollback and a gap is rejected as a generation mismatch.
func (g *OauthTokenExchangeGate) InstallSigningKey(key SigningKey) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if key.KeyID == "" {
		return fmt.Errorf("%w: key id is empty", ErrInvalidRequest)
	}
	if len(key.Secret) == 0 {
		return fmt.Errorf("%w: signing secret is empty", ErrInvalidConfig)
	}
	if key.Generation == 0 {
		return fmt.Errorf("%w: generation must be >= 1", ErrKeyGeneration)
	}
	if _, exists := g.keys[key.KeyID]; exists {
		return fmt.Errorf("%w: key id %q already installed", ErrKeyGeneration, key.KeyID)
	}
	if key.Generation <= g.maxGen {
		return fmt.Errorf("%w: requested generation %d <= current %d", ErrKeyGenerationRollback, key.Generation, g.maxGen)
	}
	if key.Generation != g.maxGen+1 {
		return fmt.Errorf("%w: requested generation %d does not follow %d", ErrKeyGeneration, key.Generation, g.maxGen)
	}

	g.keys[key.KeyID] = &keyEntry{key: key}
	g.keyOrder = append(g.keyOrder, key.KeyID)
	g.activeID = key.KeyID
	g.maxGen = key.Generation
	g.publishViewLocked()
	return nil
}

// RetireSigningKey removes a non-active key once it no longer protects any
// unexpired issued token. The active signing generation is always in use.
func (g *OauthTokenExchangeGate) RetireSigningKey(keyID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.keys[keyID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrKeyUnknown, keyID)
	}
	if keyID == g.activeID {
		return fmt.Errorf("%w: active generation %d cannot be retired", ErrKeyInUse, entry.key.Generation)
	}
	now := g.clockNowLocked()
	for _, record := range g.tokens {
		if record.KeyID == keyID && record.ExpiresAt.After(now) {
			return fmt.Errorf("%w: key %q still protects unexpired token %s", ErrKeyInUse, keyID, record.JTI)
		}
	}

	delete(g.keys, keyID)
	next := g.keyOrder[:0]
	for _, id := range g.keyOrder {
		if id != keyID {
			next = append(next, id)
		}
	}
	g.keyOrder = next
	g.publishViewLocked()
	return nil
}

// KeyInfo returns the installed keys without their secret material.
func (g *OauthTokenExchangeGate) KeyInfo() []KeyInfo {
	g.mu.RLock()
	defer g.mu.RUnlock()

	infos := make([]KeyInfo, 0, len(g.keyOrder))
	for _, id := range g.keyOrder {
		entry := g.keys[id]
		infos = append(infos, KeyInfo{
			KeyID:      entry.key.KeyID,
			Generation: entry.key.Generation,
			NotBefore:  entry.key.NotBefore,
			NotAfter:   entry.key.NotAfter,
			Active:     id == g.activeID,
		})
	}
	return infos
}

func (g *OauthTokenExchangeGate) activeKeyLocked() (SigningKey, error) {
	if g.activeID == "" || len(g.keys) == 0 {
		return SigningKey{}, ErrKeyUnknown
	}
	entry := g.keys[g.activeID]
	if entry == nil {
		return SigningKey{}, ErrKeyUnknown
	}
	return entry.key, nil
}

// TokenRecord returns the gate-side record of an issued token.
func (g *OauthTokenExchangeGate) TokenRecord(jti string) (TokenRecord, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	record, ok := g.tokens[jti]
	if !ok {
		return TokenRecord{}, false
	}
	return cloneTokenRecord(record), true
}

// ReplayRecord returns the consumed-jti record for a subject token.
func (g *OauthTokenExchangeGate) ReplayRecord(jti string) (ReplayRecord, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	record, ok := g.replay[jti]
	if !ok {
		return ReplayRecord{}, false
	}
	return *record, true
}

// ClientBudget reports the remaining and consumed exchange budget of one
// client. An unknown client reports the configured ceiling with ok=false.
func (g *OauthTokenExchangeGate) ClientBudget(clientID string) (remaining, used int, ok bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	budget := g.cfg.PerClientExchangeBudget
	state := g.budgets[clientID]
	if state == nil {
		return budget, 0, false
	}
	return budget - state.used, state.used, true
}

// Stats returns a consistent snapshot of the gate counters and gauges.
func (g *OauthTokenExchangeGate) Stats() GateStats {
	g.mu.RLock()
	defer g.mu.RUnlock()

	c := g.stats.load()
	return GateStats{
		Exchanges:          c.Exchanges,
		Accepted:           c.Accepted,
		Rejected:           c.Rejected,
		ExpiredRejected:    c.ExpiredRejected,
		AudienceRejected:   c.AudienceRejected,
		ResourceRejected:   c.ResourceRejected,
		ScopeRejected:      c.ScopeRejected,
		ChainRejected:      c.ChainRejected,
		TenantRejected:     c.TenantRejected,
		TokenTypeRejected:  c.TokenTypeRejected,
		ReplayRejected:     c.ReplayRejected,
		BudgetRejected:     c.BudgetRejected,
		KeyRejected:        c.KeyRejected,
		RevokedRejected:    c.RevokedRejected,
		IssuedTokens:       c.IssuedTokens,
		ReplayEntries:      len(g.replay),
		ClientsTracked:     len(g.budgets),
		SnapshotSaves:      c.SnapshotSaves,
		SnapshotRestores:   c.SnapshotRestores,
		SnapshotFailures:   c.SnapshotFailures,
		SnapshotGeneration: g.snapGen,
	}
}

func cloneTokenRecord(in *TokenRecord) TokenRecord {
	out := *in
	out.Audience = cloneStrings(in.Audience)
	out.Resource = cloneStrings(in.Resource)
	out.Scopes = cloneStrings(in.Scopes)
	if in.ActorChain != nil {
		out.ActorChain = make([]ActorRef, len(in.ActorChain))
		for i, hop := range in.ActorChain {
			hop.Audience = cloneStrings(hop.Audience)
			hop.Scopes = cloneStrings(hop.Scopes)
			out.ActorChain[i] = hop
		}
	}
	return out
}

func sortedUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func stringSet(in []string) map[string]struct{} {
	out := make(map[string]struct{}, len(in))
	for _, v := range in {
		out[v] = struct{}{}
	}
	return out
}

func intersectSet(base map[string]struct{}, values []string) {
	next := make(map[string]struct{}, len(base))
	for _, v := range values {
		if _, ok := base[v]; ok {
			next[v] = struct{}{}
		}
	}
	for k := range base {
		delete(base, k)
	}
	for k := range next {
		base[k] = struct{}{}
	}
}

func setContains(set map[string]struct{}, v string) bool {
	_, ok := set[v]
	return ok
}

// intersectStringSlices returns the unique values from base that occur in
// every other slice. The claim and policy lists on the exchange path are
// bounded and tiny, so linear membership avoids the map allocations that a
// set intersection would otherwise require per request.
func intersectStringSlices(base []string, others ...[]string) []string {
	out := make([]string, 0, len(base))
	for _, value := range base {
		if containsString(out, value) {
			continue
		}
		allowed := true
		for _, other := range others {
			if !containsString(other, value) {
				allowed = false
				break
			}
		}
		if allowed {
			out = append(out, value)
		}
	}
	return out
}

// sortedUniqueSlice returns a sorted, deduplicated copy of in. The returned
// slice is always non-nil so empty claims keep their representation.
func sortedUniqueSlice(in []string) []string {
	out := make([]string, 0, len(in))
	out = append(out, in...)
	sort.Strings(out)
	write := 0
	for _, value := range out {
		if write > 0 && out[write-1] == value {
			continue
		}
		out[write] = value
		write++
	}
	return out[:write]
}
