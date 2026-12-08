package verify

import (
	"strconv"
	"sync"

	impl "gsb/batch67-go-safety-net-11"
)

// DefectiveVerdict is the stale-capable conclusion of the defective model.
type DefectiveVerdict struct {
	Accepted   bool
	Reason     string
	Generation uint64
}

// DefectiveGate models the exact incident class described in the task:
//
//  1. adjudication lands only on the terminal source hop: only the last
//     adjacent AS pair is checked, so an interior over-authorization or a
//     missing relationship behind an authorized terminal tail is released;
//  2. pinned prefix conclusions are never invalidated by a generation swap,
//     so stale verdicts keep carrying the old generation number and operators
//     cannot tell which generation a conclusion belongs to.
//
// It is a standalone "model of the bug" used to prove the corpus discriminates
// the defect; the implementation under test is impl.AspaRouteLeakGate.
type DefectiveGate struct {
	mu     sync.Mutex
	gen    uint64
	scopes map[uint32]map[uint32]bool
	pinned map[string]DefectiveVerdict
}

// NewDefectiveGate builds the bug-reproducing model.
func NewDefectiveGate() *DefectiveGate {
	return &DefectiveGate{pinned: make(map[string]DefectiveVerdict)}
}

// Load installs a generation. The deliberate defect is that pinned results
// are retained across the swap and the generation counter used by cached
// verdicts is never reconciled.
func (d *DefectiveGate) Load(world *World, generation uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gen = generation
	d.scopes = world.Scopes
}

// Evaluate checks only the terminal adjacent pair — the path end's source hop.
func (d *DefectiveGate) Evaluate(_ string, path []uint32) (bool, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(path) < 2 {
		// Terminal-source-only logic has no pair to inspect and defaults to
		// release, exactly the fail-open behaviour of the reported bug.
		return true, impl.ReasonAccepted
	}
	lastDownstream := path[len(path)-2]
	lastUpstream := path[len(path)-1]
	if d.scopes[lastDownstream][lastUpstream] {
		return true, impl.ReasonAccepted
	}
	return false, impl.ReasonLeak
}

// Pin stores a prefix conclusion together with the generation it was made in.
func (d *DefectiveGate) Pin(prefix string, verdict DefectiveVerdict) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pinned[prefix] = verdict
}

// PrefixVerdict returns the cached conclusion even after later generations.
func (d *DefectiveGate) PrefixVerdict(prefix string) (DefectiveVerdict, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	verdict, ok := d.pinned[prefix]
	return verdict, ok
}

// NarrativeResult captures one end-to-end reproduction of the task's story.
type NarrativeResult struct {
	Name          string
	RealPass      bool
	BugReproduced bool
	RealDetail    string
	BugDetail     string
}

// RunNarrative replays the same path across two generations on the real gate
// and on the defective model. The path is
//
//	[1, 2, B_0=900, 70, 71]
//
// whose interior hop (2,900) is authorized in generation A but removed in
// generation B, while the terminal hop (70,71) stays authorized throughout.
func RunNarrative() []NarrativeResult {
	path := []uint32{1, 2, badBaseAS, suffixAS, suffixAS + 1}
	prefix := "10.0.0.0/24"

	generationA := append(BaseRelations(), impl.AspaRelation{
		DownstreamAS: 2, UpstreamAS: badBaseAS, ProviderAS: 1002,
	})
	worldA := NewWorld(1, generationA)
	generationB := BaseRelations()
	worldB := NewWorld(2, generationB)

	gate := impl.NewAspaRouteLeakGate(HeadlineConfig())
	if err := gate.LoadRelations(generationA, 1); err != nil {
		return []NarrativeResult{{Name: "cross-generation flip", RealDetail: "load A failed: " + err.Error()}}
	}
	before, err := gate.EvaluatePath(prefix, path)
	if err != nil {
		return []NarrativeResult{{Name: "cross-generation flip", RealDetail: "evaluate A failed: " + err.Error()}}
	}
	pinnedA, err := gate.EvaluateCandidates(prefix, [][]uint32{path})
	if err != nil {
		return []NarrativeResult{{Name: "cross-generation flip", RealDetail: "candidates A failed: " + err.Error()}}
	}
	if err := gate.LoadRelations(generationB, 2); err != nil {
		return []NarrativeResult{{Name: "cross-generation flip", RealDetail: "load B failed: " + err.Error()}}
	}
	after, err := gate.EvaluatePath(prefix, path)
	if err != nil {
		return []NarrativeResult{{Name: "cross-generation flip", RealDetail: "evaluate B failed: " + err.Error()}}
	}
	_, pinStillThere := gate.PrefixVerdict(prefix)

	realPass := before.Accepted && before.Reason == impl.ReasonAccepted && before.Generation == 1 &&
		pinnedA.Accepted && pinnedA.Generation == 1 &&
		!after.Accepted && after.Reason == impl.ReasonLeak && after.Generation == 2 &&
		!pinStillThere
	realDetail := "genA decision=" + before.Reason + "/accept=" + boolStr(before.Accepted) +
		"/gen=" + uint64Str(before.Generation) +
		" | genB decision=" + after.Reason + "/accept=" + boolStr(after.Accepted) +
		"/gen=" + uint64Str(after.Generation) +
		" | pinnedAfterSwap=" + boolStr(pinStillThere)

	defective := NewDefectiveGate()
	defective.Load(worldA, 1)
	bugBefore, _ := defective.Evaluate(prefix, path)
	defective.Pin(prefix, DefectiveVerdict{Accepted: bugBefore, Reason: impl.ReasonAccepted, Generation: 1})
	defective.Load(worldB, 2)
	bugAfter, bugReason := defective.Evaluate(prefix, path)
	stale, staleOK := defective.PrefixVerdict(prefix)
	bugReproduced := bugAfter && bugReason == impl.ReasonAccepted &&
		staleOK && stale.Accepted && stale.Generation == 1
	bugDetail := "defective genB terminal-only accept=" + boolStr(bugAfter) + "/" + bugReason +
		" | cached pin returned ok=" + boolStr(staleOK) +
		" accept=" + boolStr(stale.Accepted) + " generation=" + uint64Str(stale.Generation)

	return []NarrativeResult{{
		Name:          "same path allowed then leak across generations",
		RealPass:      realPass,
		BugReproduced: bugReproduced,
		RealDetail:    realDetail,
		BugDetail:     bugDetail,
	}}
}

func boolStr(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func uint64Str(value uint64) string {
	return strconv.FormatUint(value, 10)
}
