// Package verify is the dynamic acceptance harness for the ASPA route leak
// gate. It drives only the exported API like an external verifier and adds an
// independent specification oracle, a deliberately defective model that
// reproduces the reported incident class, a 100k adversarial differential audit,
// cross-generation/rollback checks, a per-hop comparison budget probe, an edge
// matrix, a concurrent mixed workload and tail-latency sampling.
package verify

import (
	"fmt"
	"math/rand"

	impl "gsb/batch67-go-safety-net-11"
)

// HeadlineAdversarial is the acceptance corpus size from the task threshold.
const HeadlineAdversarial = 100_000

// HeadlineMaxHops is the hop bound used by the correctness runs. The generated
// paths stay inside it so every adversarial path reaches the hop loop.
const HeadlineMaxHops = 24

// HeadlineConfig is the fail-closed configuration used for the accuracy runs.
func HeadlineConfig() impl.AspaConfig {
	return impl.AspaConfig{
		MaxRelations:   1_000_000,
		MaxCandidates:  64,
		MaxHops:        HeadlineMaxHops,
		MaxUnknownHops: 0,
		UnknownPolicy:  impl.UnknownPolicyReject,
	}
}

// World is the independent view of one relation generation.
type World struct {
	Generation uint64
	Relations  []impl.AspaRelation
	Scopes     map[uint32]map[uint32]bool
	Scoped     map[uint32]bool
}

// NewWorld indexes a relation set into the oracle scope tables.
func NewWorld(generation uint64, relations []impl.AspaRelation) *World {
	world := &World{
		Generation: generation,
		Relations:  append([]impl.AspaRelation(nil), relations...),
		Scopes:     make(map[uint32]map[uint32]bool),
		Scoped:     make(map[uint32]bool),
	}
	for _, relation := range relations {
		scope := world.Scopes[relation.DownstreamAS]
		if scope == nil {
			scope = make(map[uint32]bool)
			world.Scopes[relation.DownstreamAS] = scope
		}
		scope[relation.UpstreamAS] = true
		world.Scoped[relation.DownstreamAS] = true
	}
	return world
}

const (
	backboneMaxAS = uint32(16) // backbone nodes 1..16, edges i -> i+1
	suffixAS      = uint32(70) // suffix chain 70 -> 71 -> 72 -> 73
	suffixEndAS   = uint32(73)
	prefixAAS     = uint32(30) // prefix chain 30 -> 31 -> 1
	prefixBAS     = uint32(31)
	badBaseAS     = uint32(900) // leak-gadget nodes B_k = 900+k
	badCount      = 24
	unknownBaseAS = uint32(800) // unscoped nodes U_k = 800+k
	unknownCount  = 16
	longBaseAS    = uint32(400) // long chain for hop-limit cases
	longCount     = 30
)

// BaseRelations returns the rich deterministic world used by the audits. Every
// gadget template below is built only from edges declared here.
func BaseRelations() []impl.AspaRelation {
	relations := make([]impl.AspaRelation, 0, 128)
	add := func(downstream, upstream, provider uint32) {
		relations = append(relations, impl.AspaRelation{
			DownstreamAS: downstream,
			UpstreamAS:   upstream,
			ProviderAS:   provider,
		})
	}
	for asn := uint32(1); asn < backboneMaxAS; asn++ {
		add(asn, asn+1, 1000+asn)
	}
	for asn := suffixAS; asn < suffixEndAS; asn++ {
		add(asn, asn+1, 2000+asn)
	}
	add(prefixAAS, prefixBAS, 3030)
	add(prefixBAS, 1, 3131)
	for k := uint32(0); k < badCount; k++ {
		add(badBaseAS+k, suffixAS, 9000+k)
	}
	for k := uint32(0); k < unknownCount; k++ {
		add(1, unknownBaseAS+k, 1001)
	}
	for _, connector := range []uint32{2, 3, 4} {
		add(connector, suffixAS, 1000+connector)
	}
	for k := uint32(0); k < longCount; k++ {
		add(longBaseAS+k, longBaseAS+k+1, 4000+k)
	}
	return relations
}

// SpecVerdict is the oracle's independent decision for one path.
type SpecVerdict struct {
	Accepted    bool
	Reason      string
	Leak        bool
	UnknownHops int
	Checks      int
}

// SpecJudge evaluates a path against a world from the written specification:
// structural prunes first, then every adjacent pair is checked exactly once.
// A missing pair under a scope-announcing downstream is a leak; under a
// scope-less downstream it is unknown. Unknown relationships are never passes.
func SpecJudge(cfg impl.AspaConfig, world *World, fallback bool, path []uint32) SpecVerdict {
	verdict := SpecVerdict{}
	if fallback {
		verdict.Reason = impl.ReasonFallback
		return verdict
	}
	if len(path) == 0 {
		verdict.Reason = impl.ReasonUnknownAS
		return verdict
	}
	maxHops := cfg.MaxHops
	if maxHops < 0 {
		maxHops = 0
	}
	if len(path) > maxHops {
		verdict.Reason = impl.ReasonHopLimit
		return verdict
	}
	seen := make(map[uint32]struct{}, len(path))
	for _, asn := range path {
		if _, repeated := seen[asn]; repeated {
			verdict.Reason = impl.ReasonLoop
			return verdict
		}
		seen[asn] = struct{}{}
	}
	unknownHops := 0
	leakFound := false
	for index := 0; index+1 < len(path); index++ {
		verdict.Checks++
		downstream := path[index]
		upstream := path[index+1]
		if world.Scopes[downstream][upstream] {
			continue
		}
		if world.Scoped[downstream] {
			leakFound = true
		} else {
			unknownHops++
		}
	}
	verdict.UnknownHops = unknownHops
	verdict.Leak = leakFound
	if leakFound {
		verdict.Reason = impl.ReasonLeak
		return verdict
	}
	if unknownHops > 0 {
		if cfg.UnknownPolicy == impl.UnknownPolicyAllow && unknownHops <= cfg.MaxUnknownHops {
			verdict.Accepted = true
			verdict.Reason = impl.ReasonAccepted
			return verdict
		}
		if cfg.UnknownPolicy == impl.UnknownPolicyAllow {
			verdict.Reason = impl.ReasonUnknownLimit
		} else {
			verdict.Reason = impl.ReasonUnknownAS
		}
		return verdict
	}
	verdict.Accepted = true
	verdict.Reason = impl.ReasonAccepted
	return verdict
}

// CaseKind labels the generator's intended defect class.
type CaseKind int

const (
	KindMiddleLeak CaseKind = iota
	KindMissingRelation
	KindAuthorized
	KindUnknown
	KindLoop
	KindHopLimit
)

// Case is one generated routing request.
type Case struct {
	Prefix string
	Path   []uint32
	Kind   CaseKind
	Note   string
}

// GenerateAdversarial builds exactly n paths that each carry an interior
// over-authorization leak or a missing-relationship unknown while their
// terminal hop stays authorized — the precise shape a terminal-source-only
// judge would wrongly release.
func GenerateAdversarial(n int, seed int64) []Case {
	rng := rand.New(rand.NewSource(seed))
	cases := make([]Case, 0, n)
	for index := 0; index < n; index++ {
		prefix := fmt.Sprintf("10.%d.%d.%d/24", (index>>16)&0xff, (index>>8)&0xff, index&0xff)
		if index%2 == 0 {
			cases = append(cases, newMiddleLeakCase(rng, prefix))
		} else {
			cases = append(cases, newMissingRelationCase(rng, prefix))
		}
	}
	return cases
}

// newMiddleLeakCase builds [backbone segment ending at d, B_k, 70..70+t].
// The single defect is the interior hop (d, B_k): d announces a scope that
// does not contain B_k. Every other hop, including the terminal one, is an
// authorized edge from BaseRelations.
func newMiddleLeakCase(rng *rand.Rand, prefix string) Case {
	d := uint32(2 + rng.Intn(13)) // 2..14, a backbone downstream with scope {d+1}
	prefixLength := 1 + rng.Intn(int(d))
	start := d - uint32(prefixLength) + 1
	path := make([]uint32, 0, prefixLength+5)
	for asn := start; asn <= d; asn++ {
		path = append(path, asn)
	}
	bad := badBaseAS + uint32(rng.Intn(badCount))
	path = append(path, bad)
	tailDepth := rng.Intn(4) // append 70..70+tailDepth
	for tail := uint32(0); tail <= uint32(tailDepth); tail++ {
		path = append(path, suffixAS+tail)
	}
	return Case{
		Prefix: prefix,
		Path:   path,
		Kind:   KindMiddleLeak,
		Note:   fmt.Sprintf("interior leak hop (%d,%d); authorized terminal tail", d, bad),
	}
}

// newMissingRelationCase builds [optional 30,31, 1, U_k, Y, 70..70+t]. The
// defect is the interior hop (U_k, Y): U_k publishes no scope, while the
// entering hop (1,U_k) and the terminal tail are authorized.
func newMissingRelationCase(rng *rand.Rand, prefix string) Case {
	unknown := unknownBaseAS + uint32(rng.Intn(unknownCount))
	connector := []uint32{2, 3, 4}[rng.Intn(3)]
	tailDepth := rng.Intn(4)
	path := make([]uint32, 0, 9)
	if rng.Intn(2) == 0 {
		path = append(path, prefixAAS, prefixBAS)
	}
	path = append(path, 1, unknown, connector)
	for tail := uint32(0); tail <= uint32(tailDepth); tail++ {
		path = append(path, suffixAS+tail)
	}
	return Case{
		Prefix: prefix,
		Path:   path,
		Kind:   KindMissingRelation,
		Note:   fmt.Sprintf("interior unknown hop (%d,%d); authorized terminal tail", unknown, connector),
	}
}

// GenerateControls builds non-adversarial control cases covering authorized
// chains, plain unknown hops, loops and hop-limit overflow.
func GenerateControls(seed int64) []Case {
	rng := rand.New(rand.NewSource(seed ^ 0x5eed))
	cases := make([]Case, 0, 34_000)
	for index := 0; index < 20_000; index++ {
		prefix := fmt.Sprintf("172.%d.%d.%d/24", (index>>16)&0xff, (index>>8)&0xff, index&0xff)
		cases = append(cases, newAuthorizedCase(rng, prefix))
	}
	for index := 0; index < 10_000; index++ {
		prefix := fmt.Sprintf("192.168.%d.%d/24", index&0xff, (index>>8)&0xff)
		path := []uint32{500 + uint32(rng.Intn(40)), 600 + uint32(rng.Intn(40))}
		cases = append(cases, Case{Prefix: prefix, Path: path, Kind: KindUnknown, Note: "scope-less pair"})
	}
	for index := 0; index < 2_000; index++ {
		prefix := fmt.Sprintf("198.51.%d.%d/24", index&0xff, (index>>8)&0xff)
		base := []uint32{1, 2, 3, 4, 5}
		repeated := base[rng.Intn(len(base))]
		path := append(append([]uint32(nil), base...), repeated)
		cases = append(cases, Case{Prefix: prefix, Path: path, Kind: KindLoop, Note: "repeated AS"})
	}
	for index := 0; index < 2_000; index++ {
		prefix := fmt.Sprintf("203.0.%d.%d/24", index&0xff, (index>>8)&0xff)
		length := HeadlineMaxHops + 1 + rng.Intn(3) // 25..27 AS entries
		path := make([]uint32, length)
		for i := range path {
			path[i] = longBaseAS + uint32(i)
		}
		cases = append(cases, Case{Prefix: prefix, Path: path, Kind: KindHopLimit, Note: "path exceeds MaxHops"})
	}
	return cases
}

// newAuthorizedCase picks one of several graph templates whose every adjacent
// pair is a declared authorization.
func newAuthorizedCase(rng *rand.Rand, prefix string) Case {
	switch rng.Intn(3) {
	case 0:
		hops := 1 + rng.Intn(10)
		start := uint32(1 + rng.Intn(int(backboneMaxAS-1-uint32(hops))))
		path := make([]uint32, 0, hops+1)
		for asn := start; asn <= start+uint32(hops); asn++ {
			path = append(path, asn)
		}
		return Case{Prefix: prefix, Path: path, Kind: KindAuthorized, Note: "backbone chain"}
	case 1:
		bad := badBaseAS + uint32(rng.Intn(badCount))
		tailDepth := rng.Intn(4)
		path := []uint32{bad}
		for tail := uint32(0); tail <= uint32(tailDepth); tail++ {
			path = append(path, suffixAS+tail)
		}
		return Case{Prefix: prefix, Path: path, Kind: KindAuthorized, Note: "bad-node suffix chain"}
	default:
		unknown := unknownBaseAS + uint32(rng.Intn(unknownCount))
		path := []uint32{prefixAAS, prefixBAS, 1, unknown}
		return Case{Prefix: prefix, Path: path, Kind: KindAuthorized, Note: "prefix into unscoped-but-authorized upstream"}
	}
}
