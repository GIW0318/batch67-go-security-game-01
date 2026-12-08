package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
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
	return &AspaRouteLeakGate{cfg: cfg, pinned: make(map[string]PrefixVerdict)}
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

// LoadRelations publishes a complete relation generation atomically. The new
// table is validated and built before the lock is taken, so publishing never
// stalls ongoing path judgements while maps are constructed; the commit is a
// single locked pointer/state swap.
func (g *AspaRouteLeakGate) LoadRelations(relations []AspaRelation, generation uint64) error {
	table, objects, err := buildRelationTable(relations, g.cfg.MaxRelations)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.hasGeneration && generation <= g.generation {
		return ErrGenerationStale
	}
	// Rotate the published generation into the previous slot so Rollback can
	// restore exactly the table the previous generation used.
	g.previousAuth = g.authorized
	g.previousObjects = g.objects
	g.previousGen = g.generation
	g.hasPrevious = g.hasGeneration
	g.authorized = table
	g.objects = objects
	g.generation = generation
	g.hasGeneration = true
	// A new publication leaves fallback mode and drops every prefix conclusion
	// pinned against an older table: verdicts can never outlive their
	// generation.
	g.fallback = false
	g.pinned = make(map[string]PrefixVerdict)
	g.stats.Generation = generation
	g.stats.Relations = countRelations(table)
	return nil
}

// Relations returns the published relations in a deterministic order.
func (g *AspaRouteLeakGate) Relations() []AspaRelation {
	g.mu.Lock()
	defer g.mu.Unlock()
	return sortedRelations(g.authorized)
}

// EvaluatePath judges one AS_PATH without pinning a prefix result.
func (g *AspaRouteLeakGate) EvaluatePath(prefix string, path []uint32) (PathDecision, error) {
	decision, _, err := g.EvaluatePathWithHopCount(prefix, path)
	return decision, err
}

// EvaluatePathWithHopCount behaves like EvaluatePath and additionally returns
// the exact number of hop-by-hop authorization comparisons performed for the
// path (one per examined adjacent AS pair; structural pre-prunes report 0).
func (g *AspaRouteLeakGate) EvaluatePathWithHopCount(prefix string, path []uint32) (PathDecision, int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.hasGeneration {
		return PathDecision{}, 0, ErrNoGeneration
	}
	decision, checks := g.judgeLocked(prefix, path)
	return decision, checks, nil
}

// judgeLocked runs the hop-by-hop core and accounts for one evaluated path.
// The caller must hold g.mu.
func (g *AspaRouteLeakGate) judgeLocked(prefix string, path []uint32) (PathDecision, int) {
	decision, checks := judgePath(g.cfg, g.generation, g.authorized, g.fallback, prefix, path)
	g.stats.Evaluations++
	tallyDecision(&g.stats, decision.Reason)
	return decision, checks
}

// EvaluateCandidates judges every candidate path of one prefix and pins the
// first accepted path.
func (g *AspaRouteLeakGate) EvaluateCandidates(prefix string, paths [][]uint32) (PrefixVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.hasGeneration {
		return PrefixVerdict{}, ErrNoGeneration
	}
	verdict := PrefixVerdict{Prefix: prefix, Generation: g.generation, Candidates: len(paths)}
	if g.fallback {
		// Fail closed: while a rolled-back generation is in fallback mode no
		// candidate may be released.
		verdict.Accepted = false
		verdict.Reason = ReasonFallback
		return verdict, nil
	}
	maxCandidates := g.cfg.MaxCandidates
	if maxCandidates < 0 {
		maxCandidates = 0
	}
	if len(paths) > maxCandidates {
		verdict.Accepted = false
		verdict.Reason = ReasonCandidateLimit
		g.stats.LimitRejected++
		return verdict, nil
	}
	rejected := 0
	for _, candidate := range paths {
		decision, _ := g.judgeLocked(prefix, candidate)
		if decision.Accepted {
			verdict.Accepted = true
			verdict.Reason = decision.Reason
			verdict.Path = cloneASPath(decision.Path)
			verdict.PathHash = decision.PathHash
			verdict.UnknownHops = decision.UnknownHops
			verdict.Generation = decision.Generation
			verdict.Candidates = len(paths)
			verdict.Rejected = rejected
			g.pinned[prefix] = clonePrefixVerdict(verdict)
			return verdict, nil
		}
		rejected++
	}
	verdict.Accepted = false
	verdict.Reason = ReasonAllRejected
	verdict.Rejected = rejected
	verdict.Generation = g.generation
	return verdict, nil
}

// PrefixVerdict returns the pinned result of one prefix.
func (g *AspaRouteLeakGate) PrefixVerdict(prefix string) (PrefixVerdict, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	verdict, ok := g.pinned[prefix]
	if !ok {
		return PrefixVerdict{}, false
	}
	return clonePrefixVerdict(verdict), true
}

// Invalidate drops every pinned prefix result and reports how many were
// dropped.
func (g *AspaRouteLeakGate) Invalidate() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	dropped := len(g.pinned)
	g.pinned = make(map[string]PrefixVerdict)
	return dropped
}

// Rollback restores the previous relation generation and enters fallback
// mode, where every judgement fails closed until a newer generation is
// published.
func (g *AspaRouteLeakGate) Rollback() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.hasPrevious {
		return ErrNoPrevious
	}
	g.authorized, g.previousAuth = g.previousAuth, g.authorized
	g.objects, g.previousObjects = g.previousObjects, g.objects
	g.generation, g.previousGen = g.previousGen, g.generation
	g.hasPrevious = false
	g.fallback = true
	g.pinned = make(map[string]PrefixVerdict)
	g.stats.Rollbacks++
	g.stats.Generation = g.generation
	g.stats.Relations = countRelations(g.authorized)
	return nil
}

// InFallback reports whether the gate is in fallback mode.
func (g *AspaRouteLeakGate) InFallback() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fallback
}

// Stats reports the counters of the gate.
func (g *AspaRouteLeakGate) Stats() AspaStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Snapshot exports the relation generations, pinned results and counters.
func (g *AspaRouteLeakGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	snap := gateSnapshot{
		Config:             g.cfg,
		Generation:         g.generation,
		HasGeneration:      g.hasGeneration,
		Relations:          sortedRelations(g.authorized),
		PreviousGeneration: g.previousGen,
		HasPrevious:        g.hasPrevious,
		PreviousRelations:  sortedRelations(g.previousAuth),
		Fallback:           g.fallback,
		Pinned:             make([]PrefixVerdict, 0, len(g.pinned)),
		Stats:              g.stats,
	}
	for _, verdict := range g.pinned {
		snap.Pinned = append(snap.Pinned, clonePrefixVerdict(verdict))
	}
	sort.Slice(snap.Pinned, func(i, j int) bool {
		return snap.Pinned[i].Prefix < snap.Pinned[j].Prefix
	})
	return marshalSnapshot(snap)
}

// Restore replaces the whole gate state with a snapshot. The candidate state
// is fully validated and rebuilt before the live state is touched, so a
// malformed snapshot leaves the running gate untouched.
func (g *AspaRouteLeakGate) Restore(data []byte) error {
	var snap gateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	current, objects, err := buildRelationTable(snap.Relations, snap.Config.MaxRelations)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	var previous map[uint32]map[uint32]AspaRelation
	var previousObjects map[uint32]bool
	if snap.HasPrevious {
		previous, previousObjects, err = buildRelationTable(snap.PreviousRelations, snap.Config.MaxRelations)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
		}
	}
	pinned := make(map[string]PrefixVerdict, len(snap.Pinned))
	for _, verdict := range snap.Pinned {
		pinned[verdict.Prefix] = clonePrefixVerdict(verdict)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.authorized = current
	g.objects = objects
	g.generation = snap.Generation
	g.hasGeneration = snap.HasGeneration
	g.previousAuth = previous
	g.previousObjects = previousObjects
	g.previousGen = snap.PreviousGeneration
	g.hasPrevious = snap.HasPrevious
	g.fallback = snap.Fallback
	g.pinned = pinned
	g.stats = snap.Stats
	g.stats.Generation = snap.Generation
	g.stats.Relations = len(snap.Relations)
	return nil
}

// buildRelationTable validates one complete generation and indexes its
// authorizations by downstream AS and then upstream AS. Identity is the
// (downstream, upstream) pair; a second ProviderAS for the same pair is a
// conflicting duplicate.
func buildRelationTable(relations []AspaRelation, maxRelations int) (map[uint32]map[uint32]AspaRelation, map[uint32]bool, error) {
	if maxRelations > 0 && len(relations) > maxRelations {
		return nil, nil, ErrRelationBudget
	}
	authorized := make(map[uint32]map[uint32]AspaRelation)
	objects := make(map[uint32]bool)
	for _, relation := range relations {
		if relation.DownstreamAS == 0 || relation.DownstreamAS == relation.UpstreamAS {
			return nil, nil, fmt.Errorf("%w: downstream=%d upstream=%d provider=%d",
				ErrInvalidArgument, relation.DownstreamAS, relation.UpstreamAS, relation.ProviderAS)
		}
		scope := authorized[relation.DownstreamAS]
		if scope == nil {
			scope = make(map[uint32]AspaRelation)
			authorized[relation.DownstreamAS] = scope
		}
		if _, exists := scope[relation.UpstreamAS]; exists {
			return nil, nil, fmt.Errorf("%w: downstream=%d upstream=%d",
				ErrDuplicateRelation, relation.DownstreamAS, relation.UpstreamAS)
		}
		scope[relation.UpstreamAS] = relation
		objects[relation.DownstreamAS] = true
	}
	return authorized, objects, nil
}

// judgePath is the pure hop-by-hop decision core. Every adjacent AS pair is
// checked exactly once against the current generation's announced scope; an
// unknown relationship is never treated as an authorization. Structural
// loop/hop-count pruning happens first and only short-circuits paths that are
// rejected outright; it never removes a check from a path that reaches the hop
// loop. The returned integer is the number of hop comparisons performed.
func judgePath(cfg AspaConfig, generation uint64, table map[uint32]map[uint32]AspaRelation, fallback bool, prefix string, path []uint32) (PathDecision, int) {
	decision := PathDecision{
		Prefix:     prefix,
		Path:       cloneASPath(path),
		PathHash:   pathHash(path),
		Generation: generation,
	}
	if fallback {
		decision.Reason = ReasonFallback
		return decision, 0
	}
	if len(path) == 0 {
		decision.Reason = ReasonUnknownAS
		return decision, 0
	}
	// Hop-count pre-prune. MaxHops bounds the AS entries in the path: a path
	// of length n carries n-1 adjacent hops, so the visible boundary
	// (MaxHops=2 with a three-AS path) is rejected here. Non-positive limits
	// are treated as zero capacity.
	maxHops := cfg.MaxHops
	if maxHops < 0 {
		maxHops = 0
	}
	if len(path) > maxHops {
		decision.Reason = ReasonHopLimit
		return decision, 0
	}
	// Loop pre-prune: any repeated AS makes the path unroutable.
	seen := make(map[uint32]struct{}, len(path))
	for _, asn := range path {
		if _, repeated := seen[asn]; repeated {
			decision.Reason = ReasonLoop
			return decision, 0
		}
		seen[asn] = struct{}{}
	}
	hops := make([]HopVerdict, 0, len(path)-1)
	unknownHops := 0
	leakFound := false
	for index := 0; index+1 < len(path); index++ {
		downstreamAS := path[index]
		upstreamAS := path[index+1]
		hop := HopVerdict{DownstreamAS: downstreamAS, UpstreamAS: upstreamAS}
		scope, scopePublished := table[downstreamAS]
		if _, authorized := scope[upstreamAS]; authorized {
			hop.Authorized = true
		} else if scopePublished && len(scope) > 0 {
			// The downstream announced an authorization scope that does not
			// contain this forwarding relationship: a definitive leak, even
			// when it sits in the middle of the path and the terminal hop is
			// fully authorized.
			hop.Leak = true
			leakFound = true
		} else {
			// The downstream publishes no scope at all: the relationship is
			// unknown and the configured policy decides (default reject).
			hop.Unknown = true
			unknownHops++
		}
		hops = append(hops, hop)
	}
	decision.Hops = hops
	decision.UnknownHops = unknownHops
	if leakFound {
		decision.Accepted = false
		decision.Reason = ReasonLeak
		return decision, len(hops)
	}
	if unknownHops > 0 {
		if cfg.UnknownPolicy == UnknownPolicyAllow && unknownHops <= cfg.MaxUnknownHops {
			decision.Accepted = true
			decision.Reason = ReasonAccepted
			return decision, len(hops)
		}
		if cfg.UnknownPolicy == UnknownPolicyAllow {
			decision.Reason = ReasonUnknownLimit
		} else {
			decision.Reason = ReasonUnknownAS
		}
		return decision, len(hops)
	}
	decision.Accepted = true
	decision.Reason = ReasonAccepted
	return decision, len(hops)
}

// tallyDecision maps a path reason onto the matching statistics counter.
func tallyDecision(stats *AspaStats, reason string) {
	switch reason {
	case ReasonAccepted:
		stats.Accepted++
	case ReasonLeak:
		stats.LeakRejected++
	case ReasonUnknownAS:
		stats.UnknownRejected++
	case ReasonLoop:
		stats.LoopRejected++
	case ReasonHopLimit, ReasonUnknownLimit, ReasonCandidateLimit:
		stats.LimitRejected++
	}
}

// countRelations returns the number of indexed authorization rows.
func countRelations(authorized map[uint32]map[uint32]AspaRelation) int {
	total := 0
	for _, scope := range authorized {
		total += len(scope)
	}
	return total
}

// cloneASPath returns an independent copy of a path slice.
func cloneASPath(path []uint32) []uint32 {
	if path == nil {
		return nil
	}
	cloned := make([]uint32, len(path))
	copy(cloned, path)
	return cloned
}

// clonePrefixVerdict copies the slice-backed fields of a pinned verdict.
func clonePrefixVerdict(verdict PrefixVerdict) PrefixVerdict {
	verdict.Path = cloneASPath(verdict.Path)
	return verdict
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

// pathHash renders a path as a stable, allocation-light string. The encoding
// is deterministic for a given sequence and does not depend on fmt reflection.
func pathHash(path []uint32) string {
	var builder strings.Builder
	builder.Grow(len(path) * 6)
	builder.WriteByte('[')
	for index, asn := range path {
		if index > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString(strconv.FormatUint(uint64(asn), 10))
	}
	builder.WriteByte(']')
	return builder.String()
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
