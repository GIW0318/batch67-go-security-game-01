package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

var (
	ErrInvalidConfig   = errors.New("invalid chain gate config")
	ErrInvalidRule     = errors.New("invalid allow rule")
	ErrInvalidTarget   = errors.New("invalid redirect target")
	ErrUserInfoPresent = errors.New("target carries user information")
	ErrHostAmbiguity   = errors.New("host changed during normalization")
	ErrTargetTooLong   = errors.New("target exceeds the length budget")
	ErrBadScheme       = errors.New("target scheme is not supported")
	ErrUnknownPurpose  = errors.New("unknown redirect purpose")
	ErrTooManyHops     = errors.New("redirect chain exceeds the hop budget")
	ErrTooManyRules    = errors.New("allow rule set exceeds the candidate budget")
	ErrUnknownChain    = errors.New("unknown chain identifier")
	ErrChainStale      = errors.New("chain must be judged against a newer generation")
	ErrBadSnapshot     = errors.New("bad snapshot payload")
)

var (
	ReasonAllowed        = "allowed"
	ReasonHostDenied     = "host_not_allowed"
	ReasonPortDenied     = "port_not_allowed"
	ReasonSchemeDenied   = "scheme_not_allowed"
	ReasonTooManyHops    = "too_many_hops"
	ReasonTargetTooLong  = "target_too_long"
	ReasonUserInfo       = "userinfo_present"
	ReasonHostAmbiguity  = "host_ambiguity"
	ReasonBadTarget      = "bad_target"
	ReasonBadScheme      = "bad_scheme"
	ReasonUnknownPurpose = "unknown_purpose"
)

// ChainConfig pins the site origin and the per-chain budgets.
type ChainConfig struct {
	SiteOrigin    string
	MaxHops       int
	MaxURLLength  int
	MaxCandidates int
}

// AllowRule is one allowed scheme, host and port triple.
type AllowRule struct {
	Host   string
	Port   string
	Scheme string
}

// AllowedTargets is one purpose snapshot of the allow set.
type AllowedTargets struct {
	Purpose    string
	Generation int64
	Rules      []AllowRule
}

// Target is one normalized redirect destination.
type Target struct {
	Raw        string
	Normalized string
	Scheme     string
	Host       string
	Port       string
	Path       string
}

// HopCheck is the verdict for one position in the chain.
type HopCheck struct {
	Index   int
	Raw     string
	Target  Target
	Allowed bool
	Reason  string
}

// ChainResult is a detached view of one chain judgement.
type ChainResult struct {
	ChainID    string
	Purpose    string
	Generation int64
	Start      string
	Hops       []HopCheck
	Allowed    bool
	Reason     string
	HopCount   int
}

// ChainStats is a cumulative counter view.
type ChainStats struct {
	Chains        int
	Allowed       int
	Rejected      int
	Hops          int
	TooManyHops   int
	TooLong       int
	AmbiguousHost int
	UserInfo      int
	HostDenied    int
	SchemeDenied  int
	PortDenied    int
	Unknown       int
	Stale         int
	Dropped       int
}

// chainState is the live, mutable record of one interactive chain.
type chainState struct {
	id        string
	purpose   string
	gen       int64
	snapshot  *allowSnapshot
	start     string
	hops      []HopCheck
	stale     bool
	budgetHit bool
}

// OpenRedirectChainGate normalizes every hop of a redirect chain and judges
// host, port and scheme against one immutable allow-set generation.
type OpenRedirectChainGate struct {
	cfg      ChainConfig
	origin   siteOrigin
	mu       sync.RWMutex
	gen      int64
	purposes map[string]*allowSnapshot
	chains   map[string]*chainState
	stats    ChainStats
	seq      atomic.Uint64
}

// NewOpenRedirectChainGate validates the configuration and site origin.
func NewOpenRedirectChainGate(cfg ChainConfig) (*OpenRedirectChainGate, error) {
	origin, err := parseSiteOrigin(cfg.SiteOrigin)
	if err != nil {
		return nil, err
	}
	if cfg.MaxHops < 0 {
		return nil, fmt.Errorf("%w: MaxHops must not be negative", ErrInvalidConfig)
	}
	if cfg.MaxURLLength <= 0 {
		return nil, fmt.Errorf("%w: MaxURLLength must be positive", ErrInvalidConfig)
	}
	if cfg.MaxCandidates <= 0 {
		return nil, fmt.Errorf("%w: MaxCandidates must be positive", ErrInvalidConfig)
	}
	return &OpenRedirectChainGate{
		cfg:      cfg,
		origin:   origin,
		purposes: make(map[string]*allowSnapshot),
		chains:   make(map[string]*chainState),
	}, nil
}

// SetAllowRules replaces one purpose's allow set and advances the global
// generation. Every replacement publishes a fresh immutable snapshot;
// chains already in flight keep pinning the snapshot they began with.
func (g *OpenRedirectChainGate) SetAllowRules(purpose string, rules []AllowRule) (int64, error) {
	canonicalRules := make([]AllowRule, 0, len(rules))
	for _, rule := range rules {
		canonicalRuleValue, err := canonicalRule(rule)
		if err != nil {
			return 0, err
		}
		canonicalRules = append(canonicalRules, canonicalRuleValue)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if len(canonicalRules) > g.cfg.MaxCandidates {
		return 0, fmt.Errorf("%w: %d rules exceed MaxCandidates=%d", ErrTooManyRules, len(canonicalRules), g.cfg.MaxCandidates)
	}
	g.gen++
	snapshot := &allowSnapshot{
		Purpose:    purpose,
		Generation: g.gen,
		Rules:      canonicalRules,
		Index:      make(map[string]struct{}, len(canonicalRules)),
	}
	for _, rule := range canonicalRules {
		snapshot.Index[ruleKey(rule.Scheme, rule.Host, rule.Port)] = struct{}{}
	}
	g.purposes[purpose] = snapshot
	return g.gen, nil
}

// AllowGeneration returns the current global allow-set generation.
func (g *OpenRedirectChainGate) AllowGeneration() int64 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.gen
}

// AllowSnapshot returns one purpose's rules at the current generation as a
// detached copy.
func (g *OpenRedirectChainGate) AllowSnapshot(purpose string) (AllowedTargets, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	snapshot, ok := g.purposes[purpose]
	if !ok {
		return AllowedTargets{}, fmt.Errorf("%w: %q", ErrUnknownPurpose, purpose)
	}
	rules := append([]AllowRule(nil), snapshot.Rules...)
	return AllowedTargets{
		Purpose:    snapshot.Purpose,
		Generation: snapshot.Generation,
		Rules:      rules,
	}, nil
}

// Stats returns a detached cumulative counter view.
func (g *OpenRedirectChainGate) Stats() ChainStats {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.stats
}

type snapshotFile struct {
	Version    int                    `json:"version"`
	Generation int64                  `json:"generation"`
	Stats      ChainStats             `json:"stats"`
	Purposes   map[string]snapshotSet `json:"purposes"`
}

type snapshotSet struct {
	Generation int64       `json:"generation"`
	Rules      []AllowRule `json:"rules"`
}

// Snapshot serializes the allow-set generations and counters.
func (g *OpenRedirectChainGate) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	file := snapshotFile{
		Version:    1,
		Generation: g.gen,
		Stats:      g.stats,
		Purposes:   make(map[string]snapshotSet, len(g.purposes)),
	}
	for purpose, snapshot := range g.purposes {
		file.Purposes[purpose] = snapshotSet{
			Generation: snapshot.Generation,
			Rules:      append([]AllowRule(nil), snapshot.Rules...),
		}
	}
	return json.MarshalIndent(file, "", "  ")
}

// Restore reloads an allow-set snapshot and marks every open chain stale so
// no chain can silently continue against a different generation.
func (g *OpenRedirectChainGate) Restore(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: empty payload", ErrBadSnapshot)
	}
	var file snapshotFile
	if err := json.Unmarshal(data, &file); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if file.Version != 1 {
		return fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, file.Version)
	}
	purposes := make(map[string]*allowSnapshot, len(file.Purposes))
	for purpose, set := range file.Purposes {
		rules := make([]AllowRule, 0, len(set.Rules))
		for _, rule := range set.Rules {
			canonicalRuleValue, err := canonicalRule(rule)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
			}
			rules = append(rules, canonicalRuleValue)
		}
		if len(rules) > g.cfg.MaxCandidates {
			return fmt.Errorf("%w: restored rule set exceeds candidate budget", ErrBadSnapshot)
		}
		snapshot := &allowSnapshot{
			Purpose:    purpose,
			Generation: set.Generation,
			Rules:      rules,
			Index:      make(map[string]struct{}, len(rules)),
		}
		for _, rule := range rules {
			snapshot.Index[ruleKey(rule.Scheme, rule.Host, rule.Port)] = struct{}{}
		}
		purposes[purpose] = snapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.purposes = purposes
	g.gen = file.Generation
	g.stats = file.Stats
	for _, chain := range g.chains {
		chain.stale = true
	}
	return nil
}

func (g *OpenRedirectChainGate) newChainID() string {
	return fmt.Sprintf("chain-%d", g.seq.Add(1))
}
