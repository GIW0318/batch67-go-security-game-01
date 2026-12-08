package task

import (
	"math/rand"
	"testing"
)

// TestAcceptanceHopComparisonBudgetInternal verifies at the implementation
// package boundary that every path performs at most MaxHops hop comparisons
// and that every non-pruned hop is examined exactly once (no skipped middle
// hop, no per-hop table scan). It drives the real production method.
func TestAcceptanceHopComparisonBudgetInternal(t *testing.T) {
	relations := []AspaRelation{
		{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 100},
		{DownstreamAS: 2, UpstreamAS: 3, ProviderAS: 200},
		{DownstreamAS: 1, UpstreamAS: 9, ProviderAS: 100},
		{DownstreamAS: 9, UpstreamAS: 3, ProviderAS: 900},
	}
	completedReasons := map[string]bool{
		ReasonAccepted: true, ReasonLeak: true, ReasonUnknownAS: true, ReasonUnknownLimit: true,
	}
	for maxHops := 1; maxHops <= 12; maxHops++ {
		cfg := AspaConfig{
			MaxRelations:   10_000,
			MaxCandidates:  64,
			MaxHops:        maxHops,
			MaxUnknownHops: 0,
			UnknownPolicy:  UnknownPolicyReject,
		}
		gate := NewAspaRouteLeakGate(cfg)
		if err := gate.LoadRelations(relations, uint64(maxHops)); err != nil {
			t.Fatalf("LoadRelations(maxHops=%d): %v", maxHops, err)
		}
		rng := rand.New(rand.NewSource(int64(9000 + maxHops)))
		for iteration := 0; iteration < 200_000; iteration++ {
			length := rng.Intn(maxHops + 4) // 0 .. MaxHops+3, forcing prune and judge branches
			path := make([]uint32, length)
			for index := range path {
				path[index] = uint32(rng.Intn(12)) // ASNs 0..11, including zero and table keys
			}
			decision, checks, err := gate.EvaluatePathWithHopCount("internal-budget", path)
			if err != nil {
				t.Fatalf("maxHops=%d iteration=%d path=%v error=%v", maxHops, iteration, path, err)
			}
			if checks > maxHops {
				t.Fatalf("comparisons=%d exceed hop cap MaxHops=%d path=%v decision=%+v",
					checks, maxHops, path, decision)
			}
			if len(path) > 0 && completedReasons[decision.Reason] && checks != len(decision.Path)-1 {
				t.Fatalf("maxHops=%d path=%v reason=%s checks=%d want %d (every hop once)",
					maxHops, path, decision.Reason, checks, len(path)-1)
			}
			if decision.Generation != uint64(maxHops) {
				t.Fatalf("decision generation=%d want %d", decision.Generation, maxHops)
			}
		}
	}
}

// TestAcceptanceMiddleHopCheckedAcrossGenerations is a focused regression for
// the reported incident: a path whose terminal hop is authorized but whose
// interior hop is unauthorized must be rejected where the interior
// authorization is absent and accepted where it is present.
func TestAcceptanceMiddleHopCheckedAcrossGenerations(t *testing.T) {
	path := []uint32{1, 2, 9, 3} // (1,2) ok; (2,9) interior; (9,3) ok via {9,3}
	withoutInterior := []AspaRelation{
		{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 100},
		{DownstreamAS: 2, UpstreamAS: 3, ProviderAS: 200}, // AS2 announces scope {3}
		{DownstreamAS: 9, UpstreamAS: 3, ProviderAS: 900},
	}
	withInterior := append(append([]AspaRelation(nil), withoutInterior...),
		AspaRelation{DownstreamAS: 2, UpstreamAS: 9, ProviderAS: 200}) // adds 9 to AS2 scope
	gate := NewAspaRouteLeakGate(AspaConfig{
		MaxRelations: 16, MaxCandidates: 4, MaxHops: 8,
		MaxUnknownHops: 0, UnknownPolicy: UnknownPolicyReject,
	})
	if err := gate.LoadRelations(withInterior, 1); err != nil {
		t.Fatal(err)
	}
	first, err := gate.EvaluatePath("10.0.0.0/24", path)
	if err != nil || !first.Accepted || first.Reason != ReasonAccepted {
		t.Fatalf("gen1 decision=%+v err=%v want accepted", first, err)
	}
	if err := gate.LoadRelations(withoutInterior, 2); err != nil {
		t.Fatal(err)
	}
	second, err := gate.EvaluatePath("10.0.0.0/24", path)
	if err != nil {
		t.Fatal(err)
	}
	if second.Accepted || second.Reason != ReasonLeak || second.Generation != 2 || len(second.Hops) != 3 {
		t.Fatalf("gen2 decision=%+v want leak at gen2 with all 3 hop verdicts", second)
	}
	if !second.Hops[1].Leak || !second.Hops[0].Authorized || !second.Hops[2].Authorized {
		t.Fatalf("hop verdicts wrong: %+v", second.Hops)
	}
}
