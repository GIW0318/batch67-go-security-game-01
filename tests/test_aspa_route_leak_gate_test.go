package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-11"
)

func testGateConfig() impl.AspaConfig {
	return impl.AspaConfig{
		MaxRelations:   16,
		MaxCandidates:  3,
		MaxHops:        4,
		MaxUnknownHops: 0,
		UnknownPolicy:  impl.UnknownPolicyReject,
	}
}

func loadTestRelations(t *testing.T, g *impl.AspaRouteLeakGate, generation uint64) {
	t.Helper()
	relations := []impl.AspaRelation{
		{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 100},
		{DownstreamAS: 2, UpstreamAS: 3, ProviderAS: 200},
		{DownstreamAS: 1, UpstreamAS: 9, ProviderAS: 100},
	}
	if err := g.LoadRelations(relations, generation); err != nil {
		t.Fatalf("LoadRelations(generation=%d) failed: %v", generation, err)
	}
}

func TestLoadRelationsPublishesGeneration(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	if g.HasGeneration() {
		t.Fatal("fresh gate already reports a published generation")
	}
	if _, err := g.EvaluatePath("10.0.0.0/24", []uint32{1, 2}); !errors.Is(err, impl.ErrNoGeneration) {
		t.Fatalf("evaluate without generation error = %v, want ErrNoGeneration", err)
	}
	loadTestRelations(t, g, 7)
	if !g.HasGeneration() || g.Generation() != 7 {
		t.Fatalf("generation = %d/%v, want 7/true", g.Generation(), g.HasGeneration())
	}
	if got := len(g.Relations()); got != 3 {
		t.Fatalf("published relations = %d, want 3", got)
	}
	if err := g.LoadRelations([]impl.AspaRelation{{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 100}}, 7); !errors.Is(err, impl.ErrGenerationStale) {
		t.Fatalf("equal generation error = %v, want ErrGenerationStale", err)
	}
	if g.Generation() != 7 {
		t.Fatalf("generation after rejected load = %d, want 7", g.Generation())
	}
}

func TestLoadRelationsValidatesEntries(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	if err := g.LoadRelations([]impl.AspaRelation{{DownstreamAS: 0, UpstreamAS: 2, ProviderAS: 1}}, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero downstream error = %v, want ErrInvalidArgument", err)
	}
	if err := g.LoadRelations([]impl.AspaRelation{{DownstreamAS: 1, UpstreamAS: 1, ProviderAS: 1}}, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("self relation error = %v, want ErrInvalidArgument", err)
	}
	duplicate := []impl.AspaRelation{
		{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 1},
		{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 5},
	}
	if err := g.LoadRelations(duplicate, 1); !errors.Is(err, impl.ErrDuplicateRelation) {
		t.Fatalf("duplicate relation error = %v, want ErrDuplicateRelation", err)
	}
	cfg := testGateConfig()
	cfg.MaxRelations = 1
	small := impl.NewAspaRouteLeakGate(cfg)
	over := []impl.AspaRelation{
		{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 1},
		{DownstreamAS: 2, UpstreamAS: 3, ProviderAS: 2},
	}
	if err := small.LoadRelations(over, 1); !errors.Is(err, impl.ErrRelationBudget) {
		t.Fatalf("relation budget error = %v, want ErrRelationBudget", err)
	}
}

func TestEvaluatePathAcceptsAuthorizedChain(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	loadTestRelations(t, g, 1)
	decision, err := g.EvaluatePath("10.0.0.0/24", []uint32{1, 2, 3})
	if err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	if !decision.Accepted || decision.Reason != impl.ReasonAccepted {
		t.Fatalf("decision = %+v, want accepted", decision)
	}
	if len(decision.Hops) != 2 || decision.UnknownHops != 0 || decision.Generation != 1 {
		t.Fatalf("decision hops = %+v, want two authorized hops at generation 1", decision)
	}
	if !decision.Hops[0].Authorized || !decision.Hops[1].Authorized {
		t.Fatalf("hop verdicts = %+v, want both authorized", decision.Hops)
	}
	if decision.PathHash == "" || len(decision.Path) != 3 {
		t.Fatalf("decision path = %+v, want a recorded path and hash", decision)
	}
}

func TestEvaluatePathRejectsLeakInMiddleHop(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	loadTestRelations(t, g, 2)
	decision, err := g.EvaluatePath("10.1.0.0/16", []uint32{1, 2, 9})
	if err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	if decision.Accepted || decision.Reason != impl.ReasonLeak {
		t.Fatalf("decision = %+v, want a leak rejection", decision)
	}
	if len(decision.Hops) != 2 || !decision.Hops[1].Leak {
		t.Fatalf("hop verdicts = %+v, want the second hop marked as a leak", decision.Hops)
	}
	stats := g.Stats()
	if stats.LeakRejected != 1 || stats.Evaluations != 1 {
		t.Fatalf("stats = %+v, want one evaluation and one leak rejection", stats)
	}
}

func TestEvaluatePathRejectsLoop(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	loadTestRelations(t, g, 1)
	decision, err := g.EvaluatePath("10.2.0.0/16", []uint32{1, 2, 1})
	if err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	if decision.Accepted || decision.Reason != impl.ReasonLoop {
		t.Fatalf("decision = %+v, want a loop rejection", decision)
	}
	stats := g.Stats()
	if stats.LoopRejected != 1 {
		t.Fatalf("loop rejections = %d, want 1", stats.LoopRejected)
	}
}

func TestEvaluatePathEnforcesHopLimit(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxHops = 2
	g := impl.NewAspaRouteLeakGate(cfg)
	loadTestRelations(t, g, 1)
	decision, err := g.EvaluatePath("10.3.0.0/16", []uint32{1, 2, 3})
	if err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	if decision.Accepted || decision.Reason != impl.ReasonHopLimit {
		t.Fatalf("decision = %+v, want a hop-limit rejection", decision)
	}
	if stats := g.Stats(); stats.LimitRejected != 1 {
		t.Fatalf("limit rejections = %d, want 1", stats.LimitRejected)
	}
}

func TestUnknownPolicyAllowWithinBudget(t *testing.T) {
	cfg := testGateConfig()
	cfg.UnknownPolicy = impl.UnknownPolicyAllow
	cfg.MaxUnknownHops = 1
	g := impl.NewAspaRouteLeakGate(cfg)
	loadTestRelations(t, g, 1)
	decision, err := g.EvaluatePath("10.4.0.0/16", []uint32{5, 6})
	if err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	if !decision.Accepted || decision.Reason != impl.ReasonAccepted {
		t.Fatalf("decision = %+v, want an explicit allow policy to accept one unknown hop", decision)
	}
	if decision.UnknownHops != 1 {
		t.Fatalf("unknown hops = %d, want 1", decision.UnknownHops)
	}
	if !decision.Hops[0].Unknown {
		t.Fatalf("hop verdicts = %+v, want the unknown hop flagged", decision.Hops)
	}
}

func TestUnknownHopBudgetRejectsPath(t *testing.T) {
	cfg := testGateConfig()
	cfg.UnknownPolicy = impl.UnknownPolicyAllow
	cfg.MaxUnknownHops = 1
	g := impl.NewAspaRouteLeakGate(cfg)
	loadTestRelations(t, g, 1)
	decision, err := g.EvaluatePath("10.5.0.0/16", []uint32{5, 6, 7})
	if err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	if decision.Accepted || decision.Reason != impl.ReasonUnknownLimit || decision.UnknownHops != 2 {
		t.Fatalf("decision = %+v, want a two-unknown-hop rejection", decision)
	}
	if stats := g.Stats(); stats.LimitRejected != 1 {
		t.Fatalf("limit rejections = %d, want 1", stats.LimitRejected)
	}
}

func TestEvaluateCandidatesPinsFirstAcceptedPath(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	loadTestRelations(t, g, 3)
	candidates := [][]uint32{
		{1, 2, 9},
		{1, 2, 3},
		{1, 2},
	}
	verdict, err := g.EvaluateCandidates("10.6.0.0/16", candidates)
	if err != nil {
		t.Fatalf("EvaluateCandidates failed: %v", err)
	}
	if !verdict.Accepted || verdict.Reason != impl.ReasonAccepted {
		t.Fatalf("verdict = %+v, want an accepted candidate", verdict)
	}
	if len(verdict.Path) != 3 || verdict.Path[2] != 3 {
		t.Fatalf("pinned path = %v, want the first accepted path 1 2 3", verdict.Path)
	}
	if verdict.Candidates != 3 || verdict.Rejected != 1 {
		t.Fatalf("candidate counts = %+v, want three candidates and one rejection", verdict)
	}
	pinned, ok := g.PrefixVerdict("10.6.0.0/16")
	if !ok || pinned.PathHash != verdict.PathHash {
		t.Fatalf("pinned verdict = %+v/%v, want the same path hash", pinned, ok)
	}
}

func TestEvaluateCandidatesEnforcesCandidateLimit(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxCandidates = 2
	g := impl.NewAspaRouteLeakGate(cfg)
	loadTestRelations(t, g, 1)
	candidates := [][]uint32{{1, 2}, {1, 2, 3}, {1, 9}}
	verdict, err := g.EvaluateCandidates("10.7.0.0/16", candidates)
	if err != nil {
		t.Fatalf("EvaluateCandidates failed: %v", err)
	}
	if verdict.Accepted || verdict.Reason != impl.ReasonCandidateLimit {
		t.Fatalf("verdict = %+v, want a candidate-limit rejection", verdict)
	}
	if stats := g.Stats(); stats.LimitRejected != 1 || stats.Evaluations != 0 {
		t.Fatalf("stats = %+v, want one limit rejection without per-path evaluation", stats)
	}
}

func TestGenerationSwapInvalidatesPinnedResults(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	loadTestRelations(t, g, 1)
	if _, err := g.EvaluateCandidates("10.8.0.0/16", [][]uint32{{1, 2, 3}}); err != nil {
		t.Fatalf("EvaluateCandidates failed: %v", err)
	}
	if _, ok := g.PrefixVerdict("10.8.0.0/16"); !ok {
		t.Fatal("candidate result was not pinned")
	}
	next := []impl.AspaRelation{
		{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 100},
		{DownstreamAS: 2, UpstreamAS: 8, ProviderAS: 200},
	}
	if err := g.LoadRelations(next, 2); err != nil {
		t.Fatalf("second LoadRelations failed: %v", err)
	}
	if _, ok := g.PrefixVerdict("10.8.0.0/16"); ok {
		t.Fatal("pinned result survived the generation swap")
	}
	decision, err := g.EvaluatePath("10.8.0.0/16", []uint32{1, 2, 3})
	if err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	if decision.Accepted || decision.Reason != impl.ReasonLeak || decision.Generation != 2 {
		t.Fatalf("decision after swap = %+v, want a leak rejection at generation 2", decision)
	}
}

func TestRollbackRestoresPreviousGeneration(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	loadTestRelations(t, g, 1)
	if _, err := g.EvaluatePath("10.9.0.0/16", []uint32{1, 2, 3}); err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	next := []impl.AspaRelation{{DownstreamAS: 1, UpstreamAS: 2, ProviderAS: 100}}
	if err := g.LoadRelations(next, 2); err != nil {
		t.Fatalf("second LoadRelations failed: %v", err)
	}
	if err := g.Rollback(); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if g.Generation() != 1 || !g.InFallback() {
		t.Fatalf("state after rollback = generation %d fallback %v, want 1/true", g.Generation(), g.InFallback())
	}
	decision, err := g.EvaluatePath("10.9.0.0/16", []uint32{1, 2, 3})
	if err != nil {
		t.Fatalf("EvaluatePath in fallback failed: %v", err)
	}
	if decision.Accepted || decision.Reason != impl.ReasonFallback {
		t.Fatalf("fallback decision = %+v, want a fallback rejection", decision)
	}
	if stats := g.Stats(); stats.Rollbacks != 1 {
		t.Fatalf("rollbacks = %d, want 1", stats.Rollbacks)
	}
	loadTestRelations(t, g, 3)
	if g.InFallback() {
		t.Fatal("fallback mode survived a successful relation load")
	}
	decision, err = g.EvaluatePath("10.9.0.0/16", []uint32{1, 2, 3})
	if err != nil {
		t.Fatalf("EvaluatePath after reload failed: %v", err)
	}
	if !decision.Accepted {
		t.Fatalf("decision after reload = %+v, want accepted", decision)
	}
}

func TestStatsCountsDecisions(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	loadTestRelations(t, g, 1)
	if _, err := g.EvaluatePath("10.10.0.0/16", []uint32{1, 2, 3}); err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	if _, err := g.EvaluatePath("10.11.0.0/16", []uint32{1, 2, 9}); err != nil {
		t.Fatalf("EvaluatePath failed: %v", err)
	}
	stats := g.Stats()
	if stats.Generation != 1 || stats.Relations != 3 {
		t.Fatalf("stats = %+v, want generation 1 with three relations", stats)
	}
	if stats.Evaluations != 2 || stats.Accepted != 1 || stats.LeakRejected != 1 {
		t.Fatalf("stats = %+v, want two evaluations, one accepted and one leak rejection", stats)
	}
	if got := g.Invalidate(); got != 0 {
		t.Fatalf("Invalidate returned %d, want 0 for an empty pinned set", got)
	}
}

func TestSnapshotRestorePreservesGate(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	loadTestRelations(t, g, 5)
	if _, err := g.EvaluateCandidates("10.12.0.0/16", [][]uint32{{1, 2, 3}}); err != nil {
		t.Fatalf("EvaluateCandidates failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAspaRouteLeakGate(testGateConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Generation() != 5 || len(restored.Relations()) != 3 {
		t.Fatalf("restored gate = generation %d with %d relations, want 5 with 3", restored.Generation(), len(restored.Relations()))
	}
	if _, ok := restored.PrefixVerdict("10.12.0.0/16"); !ok {
		t.Fatal("restored gate lost the pinned prefix verdict")
	}
	decision, err := restored.EvaluatePath("10.12.0.0/16", []uint32{1, 2, 3})
	if err != nil {
		t.Fatalf("restored EvaluatePath failed: %v", err)
	}
	if !decision.Accepted || decision.Generation != 5 {
		t.Fatalf("restored decision = %+v, want an accepted path at generation 5", decision)
	}
}

func TestConcurrentEvaluationIsAtomic(t *testing.T) {
	g := impl.NewAspaRouteLeakGate(testGateConfig())
	loadTestRelations(t, g, 1)

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	decisions := make(chan impl.PathDecision, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			decision, err := g.EvaluatePath("10.13.0.0/16", []uint32{1, 2, 3})
			errs <- err
			decisions <- decision
		}()
	}
	wg.Wait()
	close(errs)
	close(decisions)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent evaluation error = %v, want nil", err)
		}
	}
	for decision := range decisions {
		if !decision.Accepted || decision.Generation != 1 {
			t.Fatalf("concurrent decision = %+v, want an accepted path at generation 1", decision)
		}
	}
	if stats := g.Stats(); stats.Evaluations != workers {
		t.Fatalf("evaluations = %d, want %d", stats.Evaluations, workers)
	}
}
