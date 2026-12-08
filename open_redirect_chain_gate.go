package task

import (
	"errors"
)

var errNotImplemented = errors.New("not implemented")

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

// OpenRedirectChainGate normalizes every hop of a redirect chain and judges
// host, port and scheme against one immutable allow-set generation.
type OpenRedirectChainGate struct{}

// NewOpenRedirectChainGate validates the configuration and site origin.
func NewOpenRedirectChainGate(cfg ChainConfig) (*OpenRedirectChainGate, error) {
	return nil, errNotImplemented
}

// SetAllowRules replaces one purpose's allow set and advances the generation.
func (g *OpenRedirectChainGate) SetAllowRules(purpose string, rules []AllowRule) (int64, error) {
	return 0, errNotImplemented
}

// AllowGeneration returns the current allow-set generation.
func (g *OpenRedirectChainGate) AllowGeneration() int64 {
	return 0
}

// AllowSnapshot returns one purpose's rules at the current generation.
func (g *OpenRedirectChainGate) AllowSnapshot(purpose string) (AllowedTargets, error) {
	return AllowedTargets{}, errNotImplemented
}

// NormalizeTarget resolves and normalizes one redirect destination.
func (g *OpenRedirectChainGate) NormalizeTarget(raw string) (Target, error) {
	return Target{}, errNotImplemented
}

// BeginChain starts a chain pinned to the current allow-set generation.
func (g *OpenRedirectChainGate) BeginChain(purpose string, start string) (string, error) {
	return "", errNotImplemented
}

// AppendHop judges one more location against the chain's pinned generation.
func (g *OpenRedirectChainGate) AppendHop(chainID string, location string) (HopCheck, error) {
	return HopCheck{}, errNotImplemented
}

// FinishChain returns the final verdict for a chain.
func (g *OpenRedirectChainGate) FinishChain(chainID string) (ChainResult, error) {
	return ChainResult{}, errNotImplemented
}

// EvaluateChain judges a complete list of targets against the current set.
func (g *OpenRedirectChainGate) EvaluateChain(purpose string, targets []string) (ChainResult, error) {
	return ChainResult{}, errNotImplemented
}

// ChainProgress returns the current hops of an unfinished chain.
func (g *OpenRedirectChainGate) ChainProgress(chainID string) (ChainResult, bool) {
	return ChainResult{}, false
}

// DropChain forgets an unfinished chain.
func (g *OpenRedirectChainGate) DropChain(chainID string) error {
	return errNotImplemented
}

// Stats returns cumulative chain counters.
func (g *OpenRedirectChainGate) Stats() ChainStats {
	return ChainStats{}
}

// Snapshot serializes the allow-set generations and counters.
func (g *OpenRedirectChainGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore reloads an allow-set snapshot and marks open chains stale.
func (g *OpenRedirectChainGate) Restore(data []byte) error {
	return errNotImplemented
}
