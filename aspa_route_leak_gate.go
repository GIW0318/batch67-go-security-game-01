package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while loading relations and judging paths.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrRelationBudget    = errors.New("relation budget exhausted")
	ErrDuplicateRelation = errors.New("duplicate relation")
	ErrGenerationStale   = errors.New("generation is not newer than the published one")
	ErrNoGeneration      = errors.New("no relation generation published")
	ErrNoPrevious        = errors.New("no previous relation generation")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Unknown-hop policies. An empty policy means reject.
const (
	UnknownPolicyReject = "reject"
	UnknownPolicyAllow  = "allow"
)

// Reasons recorded on a path decision.
const (
	ReasonAccepted       = "accepted"
	ReasonLeak           = "leak"
	ReasonUnknownAS      = "unknown-as"
	ReasonLoop           = "loop"
	ReasonHopLimit       = "hop-limit"
	ReasonUnknownLimit   = "unknown-limit"
	ReasonCandidateLimit = "candidate-limit"
	ReasonAllRejected    = "all-rejected"
	ReasonFallback       = "fallback"
)

// AspaConfig bounds one gate. Non-positive limits are treated as zero
// capacity by the validator.
type AspaConfig struct {
	MaxRelations   int
	MaxCandidates  int
	MaxHops        int
	MaxUnknownHops int
	UnknownPolicy  string
}

// AspaRelation is one provider authorization: the downstream AS authorizes
// the upstream AS through the provider object identified by ProviderAS.
type AspaRelation struct {
	DownstreamAS uint32
	UpstreamAS   uint32
	ProviderAS   uint32
}

// HopVerdict is the disposition of one adjacent AS pair inside a path.
type HopVerdict struct {
	DownstreamAS uint32
	UpstreamAS   uint32
	Authorized   bool
	Unknown      bool
	Leak         bool
}

// PathDecision is the disposition of one whole AS_PATH.
type PathDecision struct {
	Prefix      string
	Path        []uint32
	PathHash    string
	Hops        []HopVerdict
	UnknownHops int
	Accepted    bool
	Reason      string
	Generation  uint64
}

// PrefixVerdict is the pinned snapshot kept for one prefix.
type PrefixVerdict struct {
	Prefix      string
	Path        []uint32
	PathHash    string
	UnknownHops int
	LeakSeen    bool
	Accepted    bool
	Reason      string
	Generation  uint64
	Candidates  int
	Rejected    int
}

// AspaStats counts the activity of one gate.
type AspaStats struct {
	Generation      uint64
	Relations       int
	Evaluations     int
	Accepted        int
	LeakRejected    int
	UnknownRejected int
	LoopRejected    int
	LimitRejected   int
	Rollbacks       int
}

// AspaRouteLeakGate judges AS paths against a generation of provider
// authorizations.
type AspaRouteLeakGate struct {
	cfg             AspaConfig
	mu              sync.Mutex
	authorized      map[uint32]map[uint32]AspaRelation
	objects         map[uint32]bool
	generation      uint64
	hasGeneration   bool
	previousAuth    map[uint32]map[uint32]AspaRelation
	previousObjects map[uint32]bool
	previousGen     uint64
	hasPrevious     bool
	fallback        bool
	pinned          map[string]PrefixVerdict
	stats           AspaStats
}

// NewAspaRouteLeakGate builds an empty gate with the given bounds.
func NewAspaRouteLeakGate(cfg AspaConfig) *AspaRouteLeakGate {
	if cfg.UnknownPolicy == "" {
		cfg.UnknownPolicy = UnknownPolicyReject
	}
	return &AspaRouteLeakGate{cfg: cfg}
}

// Config returns the bounds the gate was built with.
func (g *AspaRouteLeakGate) Config() AspaConfig {
	return g.cfg
}

// HasGeneration reports whether a relation generation has been published.
func (g *AspaRouteLeakGate) HasGeneration() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hasGeneration
}

// Generation returns the published relation generation, or zero when none has
// been published.
func (g *AspaRouteLeakGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// LoadRelations publishes a complete relation generation atomically.
func (g *AspaRouteLeakGate) LoadRelations(relations []AspaRelation, generation uint64) error {
	return errNotImplemented
}

// Relations returns the published relations in a deterministic order.
func (g *AspaRouteLeakGate) Relations() []AspaRelation {
	return nil
}

// EvaluatePath judges one AS_PATH without pinning a prefix result.
func (g *AspaRouteLeakGate) EvaluatePath(prefix string, path []uint32) (PathDecision, error) {
	return PathDecision{}, errNotImplemented
}

// EvaluateCandidates judges every candidate path of one prefix and pins the
// first accepted path.
func (g *AspaRouteLeakGate) EvaluateCandidates(prefix string, paths [][]uint32) (PrefixVerdict, error) {
	return PrefixVerdict{}, errNotImplemented
}

// PrefixVerdict returns the pinned result of one prefix.
func (g *AspaRouteLeakGate) PrefixVerdict(prefix string) (PrefixVerdict, bool) {
	return PrefixVerdict{}, false
}

// Invalidate drops every pinned prefix result and reports how many were
// dropped.
func (g *AspaRouteLeakGate) Invalidate() int {
	return 0
}

// Rollback restores the previous relation generation and enters fallback
// mode.
func (g *AspaRouteLeakGate) Rollback() error {
	return errNotImplemented
}

// InFallback reports whether the gate is in fallback mode.
func (g *AspaRouteLeakGate) InFallback() bool {
	return false
}

// Stats reports the counters of the gate.
func (g *AspaRouteLeakGate) Stats() AspaStats {
	return AspaStats{}
}

// Snapshot exports the relation generations, pinned results and counters.
func (g *AspaRouteLeakGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state with a snapshot.
func (g *AspaRouteLeakGate) Restore(data []byte) error {
	return errNotImplemented
}

// gateSnapshot is the serialized form written by Snapshot.
type gateSnapshot struct {
	Config             AspaConfig
	Generation         uint64
	HasGeneration      bool
	Relations          []AspaRelation
	PreviousGeneration uint64
	HasPrevious        bool
	PreviousRelations  []AspaRelation
	Fallback           bool
	Pinned             []PrefixVerdict
	Stats              AspaStats
}

// pathHash renders a path as a stable string.
func pathHash(path []uint32) string {
	return fmt.Sprint(path)
}

// sortedRelations flattens the authorization map into a stable slice.
func sortedRelations(auth map[uint32]map[uint32]AspaRelation) []AspaRelation {
	out := make([]AspaRelation, 0)
	for _, ups := range auth {
		for _, rel := range ups {
			out = append(out, rel)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DownstreamAS != out[j].DownstreamAS {
			return out[i].DownstreamAS < out[j].DownstreamAS
		}
		if out[i].UpstreamAS != out[j].UpstreamAS {
			return out[i].UpstreamAS < out[j].UpstreamAS
		}
		return out[i].ProviderAS < out[j].ProviderAS
	})
	return out
}

// marshalSnapshot encodes a snapshot.
func marshalSnapshot(snap gateSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
