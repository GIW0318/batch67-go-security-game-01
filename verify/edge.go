package verify

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	impl "gsb/batch67-go-safety-net-11"
)

// edgeConfig gives every edge gate generous bounds except where a probe
// deliberately shrinks one limit.
func edgeConfig() impl.AspaConfig {
	return impl.AspaConfig{
		MaxRelations:   4096,
		MaxCandidates:  16,
		MaxHops:        16,
		MaxUnknownHops: 0,
		UnknownPolicy:  impl.UnknownPolicyReject,
	}
}

type edgeChecker struct {
	failures []string
}

func (c *edgeChecker) check(condition bool, format string, args ...any) {
	if !condition {
		c.failures = append(c.failures, fmt.Sprintf(format, args...))
	}
}

func (c *edgeChecker) must(err error, format string, args ...any) {
	if err != nil {
		c.failures = append(c.failures, fmt.Sprintf(format+": %v", append(args, err)...))
	}
}

// RunEdgeChecks exercises null/empty/duplicate/out-of-range/timing-adjacent
// boundaries and returns a list of human-readable violations (empty = pass).
func RunEdgeChecks() []string {
	c := &edgeChecker{}

	// 1. Fresh gate contract and error sentinels.
	fresh := impl.NewAspaRouteLeakGate(edgeConfig())
	c.check(!fresh.HasGeneration(), "fresh gate should have no generation")
	_, err := fresh.EvaluatePath("p", []uint32{1, 2})
	c.check(errors.Is(err, impl.ErrNoGeneration), "fresh EvaluatePath err=%v want ErrNoGeneration", err)
	_, err = fresh.EvaluateCandidates("p", [][]uint32{{1, 2}})
	c.check(errors.Is(err, impl.ErrNoGeneration), "fresh EvaluateCandidates err=%v want ErrNoGeneration", err)
	c.check(errors.Is(fresh.Rollback(), impl.ErrNoPrevious), "fresh Rollback err want ErrNoPrevious")
	c.check(fresh.Stats().Evaluations == 0, "fresh stats should be zero")
	if _, ok := fresh.PrefixVerdict("p"); ok {
		c.failures = append(c.failures, "fresh PrefixVerdict unexpectedly present")
	}
	if data, err := fresh.Snapshot(); err != nil || len(data) == 0 {
		c.failures = append(c.failures, fmt.Sprintf("fresh Snapshot failed: %v len=%d", err, len(data)))
	}

	// 2. Load validation and atomic rejection of bad generations.
	g := impl.NewAspaRouteLeakGate(edgeConfig())
	c.check(errors.Is(g.LoadRelations([]impl.AspaRelation{{DownstreamAS: 0, UpstreamAS: 2, ProviderAS: 1}}, 1), impl.ErrInvalidArgument), "zero downstream want ErrInvalidArgument")
	c.check(errors.Is(g.LoadRelations([]impl.AspaRelation{{DownstreamAS: 1, UpstreamAS: 1, ProviderAS: 1}}, 1), impl.ErrInvalidArgument), "self relation want ErrInvalidArgument")
	dups := []impl.AspaRelation{
		{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 1},
		{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 5},
	}
	c.check(errors.Is(g.LoadRelations(dups, 1), impl.ErrDuplicateRelation), "duplicate pair want ErrDuplicateRelation")
	budgetCfg := edgeConfig()
	budgetCfg.MaxRelations = 1
	budgetGate := impl.NewAspaRouteLeakGate(budgetCfg)
	c.check(errors.Is(budgetGate.LoadRelations(BaseRelations()[:2], 1), impl.ErrRelationBudget), "budget want ErrRelationBudget")
	c.must(g.LoadRelations(BaseRelations(), 1), "base load")
	c.check(g.Generation() == 1 && len(g.Relations()) == len(BaseRelations()), "base publication state wrong")
	c.check(errors.Is(g.LoadRelations(BaseRelations(), 1), impl.ErrGenerationStale), "equal generation want ErrGenerationStale")
	c.check(errors.Is(g.LoadRelations(BaseRelations(), 0), impl.ErrGenerationStale), "older generation want ErrGenerationStale")
	c.check(g.Generation() == 1, "failed stale load mutated generation to %d", g.Generation())

	// 3. Null/empty/single/zero paths never panic and never release.
	for _, path := range [][]uint32{nil, {}, {1}, {0, 1}, {1, 0}, {0, 0}, {1, 1, 2}, {1, 2, 1}} {
		decision, checks, err := g.EvaluatePathWithHopCount("edge/null", path)
		c.must(err, "EvaluatePath path=%v", path)
		c.check(checks <= edgeConfig().MaxHops, "checks=%d exceeds cap for path=%v", checks, path)
		if len(path) == 1 {
			c.check(decision.Accepted && decision.Reason == impl.ReasonAccepted, "single-AS path=%v decision=%+v want accepted", path, decision)
			c.check(checks == 0, "single-AS checks=%d want 0", checks)
			continue
		}
		if len(path) == 0 {
			c.check(!decision.Accepted, "empty path must be rejected, got %+v", decision)
			continue
		}
		c.check(!decision.Accepted, "boundary path %v was falsely accepted: %+v", path, decision)
	}

	// 4. Exact limit boundaries (non-positive limits mean zero capacity).
	hopCfg := edgeConfig()
	hopCfg.MaxHops = 1
	hopGate := impl.NewAspaRouteLeakGate(hopCfg)
	c.must(hopGate.LoadRelations(BaseRelations(), 1), "hop gate load")
	d, err := hopGate.EvaluatePath("edge/hop", []uint32{1, 2})
	c.must(err, "hop-boundary eval")
	c.check(!d.Accepted && d.Reason == impl.ReasonHopLimit, "MaxHops=1 with 2-AS path got reason=%s want hop-limit", d.Reason)
	zeroHopCfg := edgeConfig()
	zeroHopCfg.MaxHops = 0
	zeroHopGate := impl.NewAspaRouteLeakGate(zeroHopCfg)
	c.must(zeroHopGate.LoadRelations(BaseRelations(), 1), "zero-hop gate load")
	d, _ = zeroHopGate.EvaluatePath("edge/zerohop", []uint32{1})
	c.check(d.Reason == impl.ReasonHopLimit, "MaxHops=0 with one AS got reason=%s want hop-limit", d.Reason)

	candCfg := edgeConfig()
	candCfg.MaxCandidates = 0
	candGate := impl.NewAspaRouteLeakGate(candCfg)
	c.must(candGate.LoadRelations(BaseRelations(), 1), "candidate gate load")
	verdict, err := candGate.EvaluateCandidates("edge/cand", [][]uint32{{1, 2}})
	c.must(err, "candidate-limit call")
	c.check(!verdict.Accepted && verdict.Reason == impl.ReasonCandidateLimit, "MaxCandidates=0 got reason=%s", verdict.Reason)
	c.check(candGate.Stats().Evaluations == 0, "candidate-limit refusal must not evaluate paths, got %d", candGate.Stats().Evaluations)

	unkCfg := edgeConfig()
	unkCfg.UnknownPolicy = impl.UnknownPolicyAllow
	unkCfg.MaxUnknownHops = 0
	unkGate := impl.NewAspaRouteLeakGate(unkCfg)
	c.must(unkGate.LoadRelations(BaseRelations(), 1), "unknown gate load")
	d, _ = unkGate.EvaluatePath("edge/unkbudget", []uint32{500, 600})
	c.check(!d.Accepted && d.Reason == impl.ReasonUnknownLimit, "MaxUnknownHops=0 allow-policy unknown got reason=%s", d.Reason)

	// 5. Full uint32 ASN range and uint64 generation range.
	maxCfg := edgeConfig()
	maxGate := impl.NewAspaRouteLeakGate(maxCfg)
	maxRel := []impl.AspaRelation{{DownstreamAS: 4294967295, UpstreamAS: 4294967294, ProviderAS: 4294967295}}
	c.must(maxGate.LoadRelations(maxRel, ^uint64(0)), "max-range load")
	d, checks, err := maxGate.EvaluatePathWithHopCount("edge/maxasn", []uint32{4294967295, 4294967294})
	c.must(err, "max ASN eval")
	c.check(d.Accepted && d.Generation == ^uint64(0) && checks == 1, "max-range decision=%+v checks=%d", d, checks)

	// 6. Empty prefix is a valid map key; invalidation counts pins.
	pinGate := impl.NewAspaRouteLeakGate(edgeConfig())
	c.must(pinGate.LoadRelations(BaseRelations(), 1), "pin gate load")
	if _, err := pinGate.EvaluateCandidates("", [][]uint32{{30, 31, 1}}); err != nil {
		c.failures = append(c.failures, fmt.Sprintf("empty-prefix candidates: %v", err))
	}
	if _, ok := pinGate.PrefixVerdict(""); !ok {
		c.failures = append(c.failures, "empty prefix pin missing")
	}
	if _, err := pinGate.EvaluateCandidates("p2", [][]uint32{{1, 2, 3}}); err != nil {
		c.failures = append(c.failures, fmt.Sprintf("p2 candidates: %v", err))
	}
	c.check(pinGate.Invalidate() == 2, "Invalidate want 2 dropped pins")
	c.check(pinGate.Invalidate() == 0, "second Invalidate want 0")
	if _, ok := pinGate.PrefixVerdict(""); ok {
		c.failures = append(c.failures, "pin survived Invalidate")
	}

	// 7. Caller mutation of input slices must not alias stored decisions/pins.
	aliasPath := []uint32{1, 2, 3}
	aliasDecision, _ := g.EvaluatePath("edge/alias", aliasPath)
	aliasPath[0] = 99
	aliasPath[2] = 99
	c.check(aliasDecision.Path[0] == 1 && aliasDecision.Path[2] == 3, "decision aliases caller path: %v", aliasDecision.Path)
	candidates := [][]uint32{{1, 2, 3}}
	aliasVerdict, _ := g.EvaluateCandidates("edge/alias-pin", candidates)
	candidates[0][2] = 99
	pinned, ok := g.PrefixVerdict("edge/alias-pin")
	c.check(ok && pinned.Path[2] == 3 && aliasVerdict.Path[2] == 3, "pinned verdict aliases caller candidate: %+v", pinned)
	published := g.Relations()
	published[0] = impl.AspaRelation{}
	c.check(len(g.Relations()) == len(BaseRelations()), "Relations() returned aliased internal slice")

	// 8. Rollback lifecycle incl. re-rollback after a fresh publication.
	rbGate := impl.NewAspaRouteLeakGate(edgeConfig())
	c.must(rbGate.LoadRelations(BaseRelations(), 1), "rb load1")
	c.must(rbGate.LoadRelations(BaseRelations()[:5], 2), "rb load2")
	c.must(rbGate.Rollback(), "rollback1")
	c.check(rbGate.Generation() == 1 && rbGate.InFallback(), "after rollback gen=%d fb=%v want 1/true", rbGate.Generation(), rbGate.InFallback())
	d, _ = rbGate.EvaluatePath("edge/rbfb", []uint32{1, 2, 3})
	c.check(!d.Accepted && d.Reason == impl.ReasonFallback, "fallback decision=%+v want ReasonFallback", d)
	c.check(errors.Is(rbGate.Rollback(), impl.ErrNoPrevious), "double rollback want ErrNoPrevious")
	c.must(rbGate.LoadRelations(BaseRelations(), 3), "post-rb reload")
	c.check(!rbGate.InFallback() && rbGate.Generation() == 3, "reload did not clear fallback/advance gen")
	c.must(rbGate.Rollback(), "rollback after reload")
	c.check(rbGate.Generation() == 1 && rbGate.InFallback(), "second rollback gen=%d fb=%v want 1/true", rbGate.Generation(), rbGate.InFallback())

	// 9. Snapshot garbage is rejected atomically; valid snapshot round-trips,
	// including fallback state and pinned verdicts.
	snapGate := impl.NewAspaRouteLeakGate(edgeConfig())
	c.must(snapGate.LoadRelations(BaseRelations(), 5), "snap load")
	if _, err := snapGate.EvaluateCandidates("snap/pin", [][]uint32{{1, 2, 3}}); err != nil {
		c.failures = append(c.failures, fmt.Sprintf("snap candidates: %v", err))
	}
	data, err := snapGate.Snapshot()
	c.must(err, "Snapshot")
	restored := impl.NewAspaRouteLeakGate(edgeConfig())
	c.check(errors.Is(restored.Restore([]byte("not-json")), impl.ErrBadSnapshot), "garbage json want ErrBadSnapshot")
	c.check(errors.Is(restored.Restore([]byte(`{"Generation":1,"Relations":[{"DownstreamAS":0}]}`)), impl.ErrBadSnapshot), "malformed snapshot want ErrBadSnapshot")
	c.check(restored.Generation() == 0, "failed Restore mutated fresh gate")
	c.must(restored.Restore(data), "valid Restore")
	c.check(restored.Generation() == 5 && len(restored.Relations()) == len(BaseRelations()), "restore gen/relations wrong")
	if pin, ok := restored.PrefixVerdict("snap/pin"); !ok || !pin.Accepted || pin.Generation != 5 {
		c.failures = append(c.failures, fmt.Sprintf("restored pin wrong: %+v ok=%v", pin, ok))
	}
	// Snapshot of a fallback gate restores fallback mode.
	fbGate := impl.NewAspaRouteLeakGate(edgeConfig())
	c.must(fbGate.LoadRelations(BaseRelations(), 1), "fb snap load1")
	c.must(fbGate.LoadRelations(BaseRelations()[:3], 2), "fb snap load2")
	c.must(fbGate.Rollback(), "fb rollback")
	fbData, err := fbGate.Snapshot()
	c.must(err, "fb Snapshot")
	fbRestored := impl.NewAspaRouteLeakGate(edgeConfig())
	c.must(fbRestored.Restore(fbData), "fb Restore")
	c.check(fbRestored.InFallback() && fbRestored.Generation() == 1, "fallback state not restored: gen=%d fb=%v", fbRestored.Generation(), fbRestored.InFallback())

	// 10. Timing interleaving burst: concurrent evaluate/load/rollback/snapshot
	// must not panic (race detector separately catches data races).
	var panics int64
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
					c.failures = append(c.failures, fmt.Sprintf("interleave worker %d panic: %v", id, recovered))
				}
			}()
			burstGate := impl.NewAspaRouteLeakGate(edgeConfig())
			_ = burstGate.LoadRelations(BaseRelations(), 1)
			for iteration := 0; iteration < 100; iteration++ {
				switch iteration % 5 {
				case 0:
					_, _ = burstGate.EvaluatePath("interleave", []uint32{1, 2, 3})
				case 1:
					_ = burstGate.LoadRelations(EpochRelations(iteration), uint64(2+iteration))
				case 2:
					_, _ = burstGate.Snapshot()
				case 3:
					_, _ = burstGate.PrefixVerdict("missing")
				case 4:
					_ = burstGate.Stats()
				}
			}
		}(worker)
	}
	wg.Wait()
	c.check(atomic.LoadInt64(&panics) == 0, "interleave burst panics=%d", panics)

	return c.failures
}
