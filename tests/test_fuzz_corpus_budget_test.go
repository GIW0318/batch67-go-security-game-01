package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-fuzz-corpus-budget"
)

func testCorpusConfig() impl.FuzzConfig {
	return impl.FuzzConfig{
		MaxCorpus:    128,
		CoverageBits: 4096,
		DedupDepth:   4,
	}
}

func newCorpus(t *testing.T, cfg impl.FuzzConfig) *impl.FuzzCorpusIndex {
	t.Helper()
	return impl.NewFuzzCorpusIndex(cfg)
}

func addCorpusSeed(t *testing.T, corpus *impl.FuzzCorpusIndex, seedID string, edges []int) impl.CorpusEntry {
	t.Helper()
	entry, err := corpus.Add(seedID, edges)
	if err != nil {
		t.Fatalf("Add(%s, %v): %v", seedID, edges, err)
	}
	return entry
}

func beginCorpusImport(t *testing.T, corpus *impl.FuzzCorpusIndex, seedID string, edges []int) impl.ImportPlan {
	t.Helper()
	plan, err := corpus.BeginImport(seedID, edges)
	if err != nil {
		t.Fatalf("BeginImport(%s, %v): %v", seedID, edges, err)
	}
	return plan
}

func commitCorpusImport(t *testing.T, corpus *impl.FuzzCorpusIndex, planID string) impl.CorpusEntry {
	t.Helper()
	entry, err := corpus.CommitImport(planID)
	if err != nil {
		t.Fatalf("CommitImport(%s): %v", planID, err)
	}
	return entry
}

func TestNewCorpusStartsEmpty(t *testing.T) {
	cfg := testCorpusConfig()
	corpus := newCorpus(t, cfg)
	if got := corpus.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := corpus.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := corpus.CorpusCount(); got != 0 {
		t.Fatalf("CorpusCount() = %d, want 0", got)
	}
	if got := corpus.CoveredBits(); got != 0 {
		t.Fatalf("CoveredBits() = %d, want 0", got)
	}
	if got := corpus.BudgetLeft(); got != cfg.MaxCorpus {
		t.Fatalf("BudgetLeft() = %d, want %d", got, cfg.MaxCorpus)
	}
	if _, ok := corpus.Entry("seed-1"); ok {
		t.Fatal("Entry(seed-1) succeeded for an empty corpus")
	}
	if got := corpus.Entries(); len(got) != 0 {
		t.Fatalf("Entries() = %+v, want none", got)
	}
	if _, ok := corpus.Coverage("seed-1"); ok {
		t.Fatal("Coverage(seed-1) succeeded for an empty corpus")
	}
	if got := corpus.EntriesByEdge(1); len(got) != 0 {
		t.Fatalf("EntriesByEdge(1) = %+v, want none", got)
	}
	if got := corpus.EdgeCoverage(1); got != 0 {
		t.Fatalf("EdgeCoverage(1) = %d, want 0", got)
	}
	if corpus.HasEdge(1) {
		t.Fatal("HasEdge(1) succeeded for an empty corpus")
	}
	if got := corpus.PendingImports(); got != 0 {
		t.Fatalf("PendingImports() = %d, want 0", got)
	}
	stats := corpus.Stats()
	if stats.Entries != 0 || stats.Covered != 0 || stats.Imports != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty corpus at generation 1", stats)
	}
	addCorpusSeed(t, corpus, "seed-1", []int{1})
}

func TestConfigureCorpusBoundsAdvancesGeneration(t *testing.T) {
	cfg := testCorpusConfig()
	corpus := newCorpus(t, cfg)
	wider := cfg
	wider.MaxCorpus = 160
	wider.CoverageBits = 8192
	wider.DedupDepth = 6
	if err := corpus.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := corpus.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := corpus.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := corpus.BudgetLeft(); got != wider.MaxCorpus {
		t.Fatalf("BudgetLeft() = %d, want %d", got, wider.MaxCorpus)
	}
	if got := corpus.CoveredBits(); got != 0 {
		t.Fatalf("CoveredBits() after Configure = %d, want 0", got)
	}
}

func TestConfigureRejectsInvalidCorpusBounds(t *testing.T) {
	cfg := testCorpusConfig()
	corpus := newCorpus(t, cfg)
	cases := []struct {
		name string
		cfg  impl.FuzzConfig
	}{
		{"zero corpus", impl.FuzzConfig{MaxCorpus: 0, CoverageBits: 64, DedupDepth: 2}},
		{"negative coverage", impl.FuzzConfig{MaxCorpus: 2, CoverageBits: -8, DedupDepth: 2}},
		{"zero depth", impl.FuzzConfig{MaxCorpus: 2, CoverageBits: 64, DedupDepth: 0}},
		{"negative corpus", impl.FuzzConfig{MaxCorpus: -3, CoverageBits: 64, DedupDepth: 2}},
	}
	for _, testCase := range cases {
		if err := corpus.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := corpus.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := corpus.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.DedupDepth = 8
	if err := corpus.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := corpus.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestAddCorpusSeedBuildsCoverage(t *testing.T) {
	corpus := newCorpus(t, testCorpusConfig())
	entry := addCorpusSeed(t, corpus, "seed-1", []int{1, 2, 3})
	if entry.SeedID != "seed-1" || entry.Coverage != 3 || entry.Revision != 1 {
		t.Fatalf("Add = %+v, want seed-1 covering three edges at revision 1", entry)
	}
	if len(entry.Edges) != 3 || entry.Edges[0] != 1 || entry.Edges[1] != 2 || entry.Edges[2] != 3 {
		t.Fatalf("Add edges = %v, want the sorted edge list", entry.Edges)
	}
	stored, ok := corpus.Entry("seed-1")
	if !ok || stored.SeedID != "seed-1" || stored.Coverage != 3 {
		t.Fatalf("Entry(seed-1) = %+v/%v, want the accepted seed", stored, ok)
	}
	edges, ok := corpus.Coverage("seed-1")
	if !ok || len(edges) != 3 || edges[2] != 3 {
		t.Fatalf("Coverage(seed-1) = %v/%v, want the three edges", edges, ok)
	}
	if !corpus.HasEdge(2) || corpus.HasEdge(4) {
		t.Fatalf("HasEdge = %v for edge 2 and %v for edge 4, want true and false", corpus.HasEdge(2), corpus.HasEdge(4))
	}
	if got := corpus.EdgeCoverage(2); got != 1 {
		t.Fatalf("EdgeCoverage(2) = %d, want 1", got)
	}
	if got := corpus.EntriesByEdge(1); len(got) != 1 || got[0] != "seed-1" {
		t.Fatalf("EntriesByEdge(1) = %+v, want seed-1", got)
	}
	if got := corpus.CoveredBits(); got != 3 {
		t.Fatalf("CoveredBits() = %d, want 3", got)
	}
	if got := corpus.BudgetLeft(); got != 127 {
		t.Fatalf("BudgetLeft() = %d, want 127", got)
	}
	stats := corpus.Stats()
	if stats.Entries != 1 || stats.Covered != 3 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one seed covering three edges", stats)
	}
}

func TestAddCorpusSeedsKeepEdgeIndex(t *testing.T) {
	corpus := newCorpus(t, testCorpusConfig())
	addCorpusSeed(t, corpus, "seed-1", []int{1, 2})
	addCorpusSeed(t, corpus, "seed-2", []int{3, 4})
	if got := corpus.CorpusCount(); got != 2 {
		t.Fatalf("CorpusCount() = %d, want 2", got)
	}
	if got := corpus.CoveredBits(); got != 4 {
		t.Fatalf("CoveredBits() = %d, want 4", got)
	}
	entries := corpus.Entries()
	if len(entries) != 2 || entries[0].SeedID != "seed-1" || entries[1].SeedID != "seed-2" {
		t.Fatalf("Entries() = %+v, want seed-1 before seed-2", entries)
	}
	if got := corpus.EdgeCoverage(1); got != 1 {
		t.Fatalf("EdgeCoverage(1) = %d, want 1", got)
	}
	if got := corpus.EdgeCoverage(3); got != 1 {
		t.Fatalf("EdgeCoverage(3) = %d, want 1", got)
	}
	if got := corpus.EntriesByEdge(4); len(got) != 1 || got[0] != "seed-2" {
		t.Fatalf("EntriesByEdge(4) = %+v, want seed-2", got)
	}
	if got := corpus.BudgetLeft(); got != 126 {
		t.Fatalf("BudgetLeft() = %d, want 126", got)
	}
	stats := corpus.Stats()
	if stats.Entries != 2 || stats.Covered != 4 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want two seeds over four edges", stats)
	}
}

func TestTwoPhaseCorpusImportCommits(t *testing.T) {
	corpus := newCorpus(t, testCorpusConfig())
	plan := beginCorpusImport(t, corpus, "seed-1", []int{5, 6})
	if plan.SeedID != "seed-1" || len(plan.Edges) != 2 || plan.Revision != 0 {
		t.Fatalf("BeginImport = %+v, want seed-1 with two edges at revision 0", plan)
	}
	if got := corpus.PendingImports(); got != 1 {
		t.Fatalf("PendingImports() = %d, want 1", got)
	}
	if _, ok := corpus.Entry("seed-1"); ok {
		t.Fatal("BeginImport wrote the seed before commit")
	}
	entry := commitCorpusImport(t, corpus, plan.PlanID)
	if entry.SeedID != "seed-1" || entry.Coverage != 2 || entry.Revision != 1 {
		t.Fatalf("CommitImport = %+v, want seed-1 covering two edges", entry)
	}
	if got := corpus.PendingImports(); got != 0 {
		t.Fatalf("PendingImports() after commit = %d, want 0", got)
	}
	if got := corpus.CoveredBits(); got != 2 {
		t.Fatalf("CoveredBits() = %d, want 2", got)
	}
	if !corpus.HasEdge(5) || !corpus.HasEdge(6) {
		t.Fatalf("HasEdge = %v/%v, want both committed edges covered", corpus.HasEdge(5), corpus.HasEdge(6))
	}
}

func TestEvictCorpusRemovesLowestCoverage(t *testing.T) {
	corpus := newCorpus(t, testCorpusConfig())
	addCorpusSeed(t, corpus, "seed-1", []int{1, 2, 3})
	addCorpusSeed(t, corpus, "seed-2", []int{4})
	addCorpusSeed(t, corpus, "seed-3", []int{5, 6})
	report, err := corpus.Evict(2)
	if err != nil {
		t.Fatalf("Evict(2): %v", err)
	}
	if report.Target != 2 || report.Evicted != 1 {
		t.Fatalf("Evict = %+v, want one eviction down to the target", report)
	}
	if report.Examined < 1 || report.Examined > 128 {
		t.Fatalf("Evict examined %d seeds, want at most the corpus budget", report.Examined)
	}
	if report.BudgetLeft != 128-report.Examined {
		t.Fatalf("Evict budget left = %d, want %d", report.BudgetLeft, 128-report.Examined)
	}
	if report.Generation != 2 {
		t.Fatalf("Evict generation = %d, want 2", report.Generation)
	}
	if _, ok := corpus.Entry("seed-2"); ok {
		t.Fatal("seed-2 with the lowest coverage survived the eviction")
	}
	if _, ok := corpus.Entry("seed-1"); !ok {
		t.Fatal("seed-1 was evicted although it had more coverage")
	}
	if _, ok := corpus.Entry("seed-3"); !ok {
		t.Fatal("seed-3 was evicted although it had more coverage")
	}
	if got := corpus.CorpusCount(); got != 2 {
		t.Fatalf("CorpusCount() = %d, want 2", got)
	}
}

func TestAddCorpusRejectsInvalidAndDuplicate(t *testing.T) {
	cfg := testCorpusConfig()
	cfg.CoverageBits = 16
	corpus := newCorpus(t, cfg)
	if _, err := corpus.Add("", []int{1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty seed = %v, want ErrInvalidArgument", err)
	}
	if _, err := corpus.Add("seed-1", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with no edges = %v, want ErrInvalidArgument", err)
	}
	if _, err := corpus.Add("seed-1", []int{-1}); !errors.Is(err, impl.ErrEdgeRange) {
		t.Fatalf("Add with a negative edge = %v, want ErrEdgeRange", err)
	}
	if _, err := corpus.Add("seed-1", []int{cfg.CoverageBits}); !errors.Is(err, impl.ErrEdgeRange) {
		t.Fatalf("Add with an edge at CoverageBits = %v, want ErrEdgeRange", err)
	}
	if _, err := corpus.Add("seed-1", []int{1, 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with a repeated edge = %v, want ErrInvalidArgument", err)
	}
	addCorpusSeed(t, corpus, "seed-1", []int{1, 2})
	if _, err := corpus.Add("seed-1", []int{3}); !errors.Is(err, impl.ErrSeedExists) {
		t.Fatalf("duplicate seed = %v, want ErrSeedExists", err)
	}
	if _, err := corpus.Add("seed-2", []int{1, 2}); !errors.Is(err, impl.ErrCoverageDuplicate) {
		t.Fatalf("duplicate coverage = %v, want ErrCoverageDuplicate", err)
	}
	if got := corpus.CorpusCount(); got != 1 {
		t.Fatalf("CorpusCount() = %d, want 1", got)
	}
	if got := corpus.CoveredBits(); got != 2 {
		t.Fatalf("CoveredBits() = %d, want 2", got)
	}
	stats := corpus.Stats()
	if stats.Rejected != 7 || stats.Duplicates != 1 || stats.Covered != 2 {
		t.Fatalf("Stats() = %+v, want seven rejections and one duplicate", stats)
	}
}

func TestAbortAndConsumeCorpusImport(t *testing.T) {
	corpus := newCorpus(t, testCorpusConfig())
	if err := corpus.AbortImport("plan-x"); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("AbortImport of an unknown plan = %v, want ErrPlanUnknown", err)
	}
	aborted := beginCorpusImport(t, corpus, "seed-1", []int{1})
	if err := corpus.AbortImport(aborted.PlanID); err != nil {
		t.Fatalf("AbortImport: %v", err)
	}
	if got := corpus.PendingImports(); got != 0 {
		t.Fatalf("PendingImports() = %d, want 0", got)
	}
	if _, ok := corpus.Entry("seed-1"); ok {
		t.Fatal("an aborted import wrote the seed")
	}
	if _, err := corpus.CommitImport(aborted.PlanID); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("CommitImport of an aborted plan = %v, want ErrPlanUnknown", err)
	}
	plan := beginCorpusImport(t, corpus, "seed-2", []int{2})
	commitCorpusImport(t, corpus, plan.PlanID)
	if _, err := corpus.CommitImport(plan.PlanID); !errors.Is(err, impl.ErrPlanConsumed) {
		t.Fatalf("repeated CommitImport = %v, want ErrPlanConsumed", err)
	}
	if got := corpus.CorpusCount(); got != 1 {
		t.Fatalf("CorpusCount() = %d, want 1", got)
	}
	if got := corpus.CoveredBits(); got != 1 {
		t.Fatalf("CoveredBits() = %d, want 1", got)
	}
}

func TestEvictCorpusRejectsInvalidTarget(t *testing.T) {
	corpus := newCorpus(t, testCorpusConfig())
	if _, err := corpus.Evict(-1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Evict(-1) = %v, want ErrInvalidArgument", err)
	}
	empty, err := corpus.Evict(1)
	if err != nil {
		t.Fatalf("Evict on an empty corpus: %v", err)
	}
	if empty.Evicted != 0 || empty.Target != 1 || empty.Generation != 1 {
		t.Fatalf("empty Evict = %+v, want a no-op at generation 1", empty)
	}
	addCorpusSeed(t, corpus, "seed-1", []int{1})
	addCorpusSeed(t, corpus, "seed-2", []int{2})
	noop, err := corpus.Evict(5)
	if err != nil {
		t.Fatalf("Evict above the current count: %v", err)
	}
	if noop.Evicted != 0 || noop.Generation != 1 {
		t.Fatalf("Evict above the current count = %+v, want no change", noop)
	}
	if got := corpus.CorpusCount(); got != 2 {
		t.Fatalf("CorpusCount() = %d, want 2", got)
	}
}

func TestCorpusBudgetRejectsExtraSeeds(t *testing.T) {
	cfg := testCorpusConfig()
	cfg.MaxCorpus = 4
	corpus := newCorpus(t, cfg)
	for i := 1; i <= 4; i++ {
		addCorpusSeed(t, corpus, fmt.Sprintf("seed-%d", i), []int{i})
	}
	if _, err := corpus.Add("seed-5", []int{5}); !errors.Is(err, impl.ErrCorpusFull) {
		t.Fatalf("Add beyond MaxCorpus = %v, want ErrCorpusFull", err)
	}
	if got := corpus.CorpusCount(); got != 4 {
		t.Fatalf("CorpusCount() = %d, want 4", got)
	}
	if got := corpus.BudgetLeft(); got != 0 {
		t.Fatalf("BudgetLeft() = %d, want 0", got)
	}
	if got := corpus.CoveredBits(); got != 4 {
		t.Fatalf("CoveredBits() = %d, want 4", got)
	}
	stats := corpus.Stats()
	if stats.Entries != 4 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want four entries and one rejection", stats)
	}
}

func TestEvictCorpusStaysWithinBudget(t *testing.T) {
	cfg := testCorpusConfig()
	cfg.MaxCorpus = 8
	corpus := newCorpus(t, cfg)
	for i := 1; i <= 8; i++ {
		addCorpusSeed(t, corpus, fmt.Sprintf("seed-%d", i), []int{i})
	}
	report, err := corpus.Evict(4)
	if err != nil {
		t.Fatalf("Evict(4): %v", err)
	}
	if report.Examined < 1 || report.Examined > cfg.MaxCorpus {
		t.Fatalf("Evict examined %d seeds, want between 1 and %d", report.Examined, cfg.MaxCorpus)
	}
	if report.Evicted != 4 || report.Target != 4 {
		t.Fatalf("Evict = %+v, want four evictions down to target 4", report)
	}
	if report.BudgetLeft != cfg.MaxCorpus-report.Examined {
		t.Fatalf("Evict budget left = %d, want %d", report.BudgetLeft, cfg.MaxCorpus-report.Examined)
	}
	if report.Generation != 2 {
		t.Fatalf("Evict generation = %d, want 2", report.Generation)
	}
	if got := corpus.CorpusCount(); got != 4 {
		t.Fatalf("CorpusCount() = %d, want 4", got)
	}
	again, err := corpus.Evict(4)
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if again.Evicted != 0 || again.Generation != 2 {
		t.Fatalf("empty Evict = %+v, want no change at generation 2", again)
	}
}

func TestSnapshotRoundTripKeepsCorpusCoverage(t *testing.T) {
	cfg := testCorpusConfig()
	corpus := newCorpus(t, cfg)
	addCorpusSeed(t, corpus, "seed-1", []int{1, 2})
	addCorpusSeed(t, corpus, "seed-2", []int{3, 4})
	plan := beginCorpusImport(t, corpus, "seed-3", []int{5})
	commitCorpusImport(t, corpus, plan.PlanID)
	data, err := corpus.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewFuzzCorpusIndex(impl.FuzzConfig{MaxCorpus: 4, CoverageBits: 4096, DedupDepth: 2})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.CorpusCount(); got != 3 {
		t.Fatalf("CorpusCount() after restore = %d, want 3", got)
	}
	if got := fresh.CoveredBits(); got != 5 {
		t.Fatalf("CoveredBits() after restore = %d, want 5", got)
	}
	if !fresh.HasEdge(1) || !fresh.HasEdge(5) || fresh.HasEdge(6) {
		t.Fatalf("HasEdge after restore = %v/%v/%v, want edges 1 and 5 only", fresh.HasEdge(1), fresh.HasEdge(5), fresh.HasEdge(6))
	}
	if got := fresh.EntriesByEdge(3); len(got) != 1 || got[0] != "seed-2" {
		t.Fatalf("EntriesByEdge(3) after restore = %+v, want seed-2", got)
	}
	edges, ok := fresh.Coverage("seed-1")
	if !ok || len(edges) != 2 || edges[0] != 1 || edges[1] != 2 {
		t.Fatalf("Coverage(seed-1) after restore = %v/%v, want the two edges", edges, ok)
	}
	addCorpusSeed(t, fresh, "seed-4", []int{6})
	if got := fresh.CorpusCount(); got != 4 {
		t.Fatalf("CorpusCount() after a post-restore add = %d, want 4", got)
	}
	if got := fresh.CoveredBits(); got != 6 {
		t.Fatalf("CoveredBits() after a post-restore add = %d, want 6", got)
	}
}

func TestRestoreRejectsUnreadableCorpusPayload(t *testing.T) {
	corpus := newCorpus(t, testCorpusConfig())
	addCorpusSeed(t, corpus, "seed-1", []int{1, 2})
	good, err := corpus.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-corpus-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := corpus.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d) = %v, want ErrBadSnapshot", i, err)
		}
		if got := corpus.CorpusCount(); got != 1 {
			t.Fatalf("CorpusCount() after payload %d = %d, want 1", i, got)
		}
		if got := corpus.CoveredBits(); got != 2 {
			t.Fatalf("CoveredBits() after payload %d = %d, want 2", i, got)
		}
		if _, ok := corpus.Entry("seed-1"); !ok {
			t.Fatalf("seed-1 disappeared after payload %d", i)
		}
	}
	addCorpusSeed(t, corpus, "seed-2", []int{3})
	if got := corpus.CoveredBits(); got != 3 {
		t.Fatalf("CoveredBits() after the rejected payloads = %d, want 3", got)
	}
}

func TestParallelCorpusAddsUseDistinctSeeds(t *testing.T) {
	cfg := testCorpusConfig()
	corpus := newCorpus(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			seedID := fmt.Sprintf("seed-%d", index)
			if _, err := corpus.Add(seedID, []int{index + 1}); err != nil {
				failures <- fmt.Errorf("Add(%s): %w", seedID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel corpus add: %v", err)
	}
	if got := corpus.CorpusCount(); got != 6 {
		t.Fatalf("CorpusCount() = %d, want 6", got)
	}
	if got := corpus.CoveredBits(); got != 6 {
		t.Fatalf("CoveredBits() = %d, want 6", got)
	}
	if got := corpus.BudgetLeft(); got != cfg.MaxCorpus-6 {
		t.Fatalf("BudgetLeft() = %d, want %d", got, cfg.MaxCorpus-6)
	}
	entries := corpus.Entries()
	if len(entries) != 6 {
		t.Fatalf("Entries() has %d entries, want 6", len(entries))
	}
	for i := 1; i < len(entries); i++ {
		if entries[i-1].SeedID >= entries[i].SeedID {
			t.Fatalf("Entries() is not sorted: %+v", entries)
		}
	}
	stats := corpus.Stats()
	if stats.Entries != 6 || stats.Covered != 6 || stats.Rejected != 0 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want six accepted seeds", stats)
	}
}
