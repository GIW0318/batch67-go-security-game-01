package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-terrain-deformation-crater"
)

func testCraterConfig() impl.CraterConfig {
	return impl.CraterConfig{
		MaxChunks:     3,
		Width:         8,
		BaseHeight:    100,
		MaxDeforms:    8,
		CompactBudget: 2,
	}
}

func newCraterLedger(t *testing.T, cfg impl.CraterConfig) *impl.TerrainCraterLedger {
	t.Helper()
	return impl.NewTerrainCraterLedger(cfg)
}

func loadChunk(t *testing.T, ledger *impl.TerrainCraterLedger, chunkID string) impl.ChunkView {
	t.Helper()
	view, err := ledger.LoadChunk(chunkID)
	if err != nil {
		t.Fatalf("LoadChunk(%s): %v", chunkID, err)
	}
	return view
}

func beginCrater(t *testing.T, ledger *impl.TerrainCraterLedger, chunkID, craterID string, center, radius, depth int) impl.CraterView {
	t.Helper()
	view, err := ledger.BeginDetonate(chunkID, craterID, center, radius, depth)
	if err != nil {
		t.Fatalf("BeginDetonate(%s, %s, %d, %d, %d): %v", chunkID, craterID, center, radius, depth, err)
	}
	return view
}

func commitCrater(t *testing.T, ledger *impl.TerrainCraterLedger, craterID string) impl.CommitReport {
	t.Helper()
	report, err := ledger.CommitDetonate(craterID)
	if err != nil {
		t.Fatalf("CommitDetonate(%s): %v", craterID, err)
	}
	return report
}

func chunkHeight(t *testing.T, ledger *impl.TerrainCraterLedger, chunkID string, cell int) int {
	t.Helper()
	height, err := ledger.Height(chunkID, cell)
	if err != nil {
		t.Fatalf("Height(%s, %d): %v", chunkID, cell, err)
	}
	return height
}

func containsChunkCrater(views []impl.CraterView, craterID string) bool {
	for _, view := range views {
		if view.CraterID == craterID {
			return true
		}
	}
	return false
}

func TestNewCraterLedgerStartsEmpty(t *testing.T) {
	cfg := testCraterConfig()
	ledger := newCraterLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", got)
	}
	if got := ledger.Chunks(); len(got) != 0 {
		t.Fatalf("Chunks() = %+v, want no chunk", got)
	}
	if _, ok := ledger.Chunk("chunk-a"); ok {
		t.Fatal("Chunk reported a chunk that was never loaded")
	}
	if _, ok := ledger.Crater("crater-a"); ok {
		t.Fatal("Crater reported a crater that was never begun")
	}
	if got := ledger.Pendings("chunk-a"); len(got) != 0 {
		t.Fatalf("Pendings(chunk-a) = %+v, want none", got)
	}
	if got := ledger.Deforms("chunk-a"); len(got) != 0 {
		t.Fatalf("Deforms(chunk-a) = %+v, want none", got)
	}
	if got := ledger.Order("chunk-a"); len(got) != 0 {
		t.Fatalf("Order(chunk-a) = %+v, want none", got)
	}
	if got := ledger.Profile("chunk-a"); len(got) != 0 {
		t.Fatalf("Profile(chunk-a) = %+v, want none", got)
	}
	if _, err := ledger.Height("chunk-a", 0); !errors.Is(err, impl.ErrChunkMissing) {
		t.Fatalf("Height on an unloaded chunk = %v, want ErrChunkMissing", err)
	}
	stats := ledger.Stats()
	if stats.Chunks != 0 || stats.Deforms != 0 || stats.Commits != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the empty ledger to agree with itself", err)
	}
	loaded := loadChunk(t, ledger, "chunk-a")
	if loaded.ChunkID != "chunk-a" || loaded.Width != cfg.Width || loaded.Generation != 1 || loaded.Deforms != 0 || loaded.Pending != 0 || loaded.Revision != 1 {
		t.Fatalf("LoadChunk = %+v, want a fresh chunk at generation 1", loaded)
	}
	if got := ledger.Chunks(); len(got) != 1 || got[0].ChunkID != "chunk-a" {
		t.Fatalf("Chunks() = %+v, want chunk-a", got)
	}
	if got := chunkHeight(t, ledger, "chunk-a", 0); got != cfg.BaseHeight {
		t.Fatalf("Height(chunk-a, 0) = %d, want the base height %d", got, cfg.BaseHeight)
	}
	if got := chunkHeight(t, ledger, "chunk-a", cfg.Width-1); got != cfg.BaseHeight {
		t.Fatalf("Height(chunk-a, last) = %d, want the base height %d", got, cfg.BaseHeight)
	}
	if _, err := ledger.Height("chunk-a", cfg.Width); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Height beyond the chunk = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Height("chunk-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Height before the chunk = %v, want ErrInvalidArgument", err)
	}
	profile := ledger.Profile("chunk-a")
	if len(profile) != cfg.Width {
		t.Fatalf("Profile(chunk-a) = %+v, want %d cells", profile, cfg.Width)
	}
	for cell, height := range profile {
		if height != cfg.BaseHeight {
			t.Fatalf("Profile(chunk-a)[%d] = %d, want the base height %d", cell, height, cfg.BaseHeight)
		}
	}
	stats = ledger.Stats()
	if stats.Chunks != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one chunk at revision 1", stats)
	}
}

func TestConfigureTightensChunkBounds(t *testing.T) {
	cfg := testCraterConfig()
	ledger := newCraterLedger(t, cfg)
	loadChunk(t, ledger, "chunk-a")
	tight := cfg
	tight.MaxChunks = 1
	tight.MaxDeforms = 2
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := ledger.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want the configuration to leave revision 1", got)
	}
	if _, err := ledger.LoadChunk("chunk-b"); !errors.Is(err, impl.ErrChunkLimit) {
		t.Fatalf("LoadChunk beyond the chunk bound = %v, want ErrChunkLimit", err)
	}
	beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	beginCrater(t, ledger, "chunk-a", "crater-b", 4, 1, 5)
	if _, err := ledger.BeginDetonate("chunk-a", "crater-c", 5, 1, 5); !errors.Is(err, impl.ErrDeformLimit) {
		t.Fatalf("BeginDetonate beyond the deformation bound = %v, want ErrDeformLimit", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 2 || stats.Pending != 2 || stats.Chunks != 1 {
		t.Fatalf("Stats() = %+v, want two pending records and two rejections", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCraterConfig()
	ledger := newCraterLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CraterConfig
	}{
		{"zero chunk bound", impl.CraterConfig{MaxChunks: 0, Width: 8, BaseHeight: 100, MaxDeforms: 8, CompactBudget: 2}},
		{"negative width", impl.CraterConfig{MaxChunks: 3, Width: -1, BaseHeight: 100, MaxDeforms: 8, CompactBudget: 2}},
		{"zero base height", impl.CraterConfig{MaxChunks: 3, Width: 8, BaseHeight: 0, MaxDeforms: 8, CompactBudget: 2}},
		{"zero deform bound", impl.CraterConfig{MaxChunks: 3, Width: 8, BaseHeight: 100, MaxDeforms: 0, CompactBudget: 2}},
		{"zero compaction budget", impl.CraterConfig{MaxChunks: 3, Width: 8, BaseHeight: 100, MaxDeforms: 8, CompactBudget: 0}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after the rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after the rejected configurations = %d, want 1", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() after the rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.Width = 16
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestLoadChunkAndCommitCrater(t *testing.T) {
	cfg := testCraterConfig()
	ledger := newCraterLedger(t, cfg)
	loadChunk(t, ledger, "chunk-a")
	crater := beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	if crater.ChunkID != "chunk-a" || crater.Center != 3 || crater.Radius != 1 || crater.Depth != 5 || crater.Sequence != 1 || crater.ChunkEpoch != 1 || crater.Committed || crater.Voided || crater.Revision != 2 {
		t.Fatalf("BeginDetonate = %+v, want a pending crater on the first chunk generation", crater)
	}
	if got := ledger.Pendings("chunk-a"); len(got) != 1 || got[0].CraterID != "crater-a" {
		t.Fatalf("Pendings(chunk-a) = %+v, want crater-a", got)
	}
	if stored, ok := ledger.Chunk("chunk-a"); !ok || stored.Pending != 1 || stored.Deforms != 0 {
		t.Fatalf("Chunk(chunk-a) = %+v/%v, want one pending crater", stored, ok)
	}
	if got := chunkHeight(t, ledger, "chunk-a", 3); got != cfg.BaseHeight {
		t.Fatalf("Height before the commit = %d, want the base height %d", got, cfg.BaseHeight)
	}
	report := commitCrater(t, ledger, "crater-a")
	if report.CraterID != "crater-a" || report.ChunkID != "chunk-a" || report.ChunkEpoch != 1 || report.Deforms != 1 || report.Height != 95 || report.Revision != 3 {
		t.Fatalf("CommitDetonate = %+v, want height 95 at revision 3", report)
	}
	for _, cell := range []int{2, 3, 4} {
		if got := chunkHeight(t, ledger, "chunk-a", cell); got != 95 {
			t.Fatalf("Height(chunk-a, %d) = %d, want 95 inside the crater", cell, got)
		}
	}
	for _, cell := range []int{1, 5} {
		if got := chunkHeight(t, ledger, "chunk-a", cell); got != cfg.BaseHeight {
			t.Fatalf("Height(chunk-a, %d) = %d, want the base height outside the crater", cell, got)
		}
	}
	deforms := ledger.Deforms("chunk-a")
	if len(deforms) != 1 || deforms[0].CraterID != "crater-a" || !deforms[0].Committed {
		t.Fatalf("Deforms(chunk-a) = %+v, want the committed crater", deforms)
	}
	if got := ledger.Order("chunk-a"); len(got) != 1 || got[0] != "crater-a" {
		t.Fatalf("Order(chunk-a) = %+v, want crater-a", got)
	}
	if stored, ok := ledger.Chunk("chunk-a"); !ok || stored.Deforms != 1 || stored.Pending != 0 {
		t.Fatalf("Chunk(chunk-a) = %+v/%v, want one committed crater", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Begins != 1 || stats.Commits != 1 || stats.Deforms != 1 || stats.Pending != 0 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one crater committed", stats)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the records to agree with the heights", err)
	}
}

func TestOverlappingCratersStackHeights(t *testing.T) {
	cfg := testCraterConfig()
	ledger := newCraterLedger(t, cfg)
	loadChunk(t, ledger, "chunk-a")
	beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	commitCrater(t, ledger, "crater-a")
	beginCrater(t, ledger, "chunk-a", "crater-b", 4, 1, 3)
	commitCrater(t, ledger, "crater-b")
	wants := map[int]int{
		2: 95,
		3: 92,
		4: 92,
		5: 97,
		6: cfg.BaseHeight,
	}
	for cell, want := range wants {
		if got := chunkHeight(t, ledger, "chunk-a", cell); got != want {
			t.Fatalf("Height(chunk-a, %d) = %d, want %d after the overlapping craters", cell, got, want)
		}
	}
	deforms := ledger.Deforms("chunk-a")
	if len(deforms) != 2 || !containsChunkCrater(deforms, "crater-a") || !containsChunkCrater(deforms, "crater-b") {
		t.Fatalf("Deforms(chunk-a) = %+v, want both craters", deforms)
	}
	if got := ledger.Order("chunk-a"); len(got) != 2 {
		t.Fatalf("Order(chunk-a) = %+v, want two entries", got)
	}
	if got := ledger.Stats().Commits; got != 2 {
		t.Fatalf("Stats().Commits = %d, want 2", got)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the records to agree with the heights", err)
	}
}

func TestReloadReplaysCommittedCraters(t *testing.T) {
	cfg := testCraterConfig()
	ledger := newCraterLedger(t, cfg)
	loadChunk(t, ledger, "chunk-a")
	beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	commitCrater(t, ledger, "crater-a")
	beginCrater(t, ledger, "chunk-a", "crater-b", 6, 1, 4)
	commitCrater(t, ledger, "crater-b")
	if got := chunkHeight(t, ledger, "chunk-a", 3); got != 95 {
		t.Fatalf("Height(chunk-a, 3) = %d, want 95 before the reload", got)
	}
	if got := chunkHeight(t, ledger, "chunk-a", 6); got != 96 {
		t.Fatalf("Height(chunk-a, 6) = %d, want 96 before the reload", got)
	}
	reloaded, err := ledger.ReloadChunk("chunk-a")
	if err != nil {
		t.Fatalf("ReloadChunk: %v", err)
	}
	if reloaded.Generation != 2 || reloaded.Deforms != 2 || reloaded.Pending != 0 || reloaded.Revision != 6 {
		t.Fatalf("ReloadChunk = %+v, want generation 2 with both craters replayed at revision 6", reloaded)
	}
	if got := chunkHeight(t, ledger, "chunk-a", 3); got != 95 {
		t.Fatalf("Height(chunk-a, 3) after the reload = %d, want the replayed 95", got)
	}
	if got := chunkHeight(t, ledger, "chunk-a", 6); got != 96 {
		t.Fatalf("Height(chunk-a, 6) after the reload = %d, want the replayed 96", got)
	}
	if got := ledger.Order("chunk-a"); len(got) != 2 {
		t.Fatalf("Order(chunk-a) after the reload = %+v, want two entries", got)
	}
	next := beginCrater(t, ledger, "chunk-a", "crater-c", 0, 1, 2)
	if next.ChunkEpoch != 2 || next.Sequence != 3 || next.Revision != 7 {
		t.Fatalf("BeginDetonate after the reload = %+v, want the second chunk generation", next)
	}
	report := commitCrater(t, ledger, "crater-c")
	if report.Height != 98 || report.Deforms != 3 || report.ChunkEpoch != 2 {
		t.Fatalf("CommitDetonate after the reload = %+v, want height 98 at generation 2", report)
	}
	stats := ledger.Stats()
	if stats.Reloads != 1 || stats.Commits != 3 || stats.Deforms != 3 {
		t.Fatalf("Stats() = %+v, want one reload and three commits", stats)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the records to agree with the heights", err)
	}
}

func TestAbortAndPendingQueries(t *testing.T) {
	cfg := testCraterConfig()
	ledger := newCraterLedger(t, cfg)
	loadChunk(t, ledger, "chunk-a")
	beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	beginCrater(t, ledger, "chunk-a", "crater-b", 4, 1, 5)
	beginCrater(t, ledger, "chunk-a", "crater-c", 5, 1, 5)
	pending := ledger.Pendings("chunk-a")
	if len(pending) != 3 || pending[0].CraterID != "crater-a" || pending[1].CraterID != "crater-b" || pending[2].CraterID != "crater-c" {
		t.Fatalf("Pendings(chunk-a) = %+v, want the three records in begin order", pending)
	}
	if err := ledger.AbortDetonate("crater-a"); err != nil {
		t.Fatalf("AbortDetonate: %v", err)
	}
	pending = ledger.Pendings("chunk-a")
	if len(pending) != 2 || pending[0].CraterID != "crater-b" {
		t.Fatalf("Pendings(chunk-a) after the abort = %+v, want crater-b and crater-c", pending)
	}
	stored, ok := ledger.Crater("crater-a")
	if !ok || stored.Committed || !stored.Voided {
		t.Fatalf("Crater(crater-a) = %+v/%v, want a voided record", stored, ok)
	}
	if err := ledger.AbortDetonate("crater-a"); !errors.Is(err, impl.ErrDeformMissing) {
		t.Fatalf("repeated AbortDetonate = %v, want ErrDeformMissing", err)
	}
	commitCrater(t, ledger, "crater-c")
	if err := ledger.AbortDetonate("crater-c"); !errors.Is(err, impl.ErrDeformExists) {
		t.Fatalf("AbortDetonate on a committed crater = %v, want ErrDeformExists", err)
	}
	if got := ledger.Deforms("chunk-a"); len(got) != 1 || got[0].CraterID != "crater-c" {
		t.Fatalf("Deforms(chunk-a) = %+v, want crater-c only", got)
	}
	stats := ledger.Stats()
	if stats.Aborts != 1 || stats.Commits != 1 || stats.Rejected != 2 || stats.Pending != 1 || stats.Voided != 1 {
		t.Fatalf("Stats() = %+v, want one abort, one commit and two rejections", stats)
	}
}

func TestBeginRejectsInvalidInput(t *testing.T) {
	ledger := newCraterLedger(t, testCraterConfig())
	loadChunk(t, ledger, "chunk-a")
	if _, err := ledger.BeginDetonate("", "crater-a", 3, 1, 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginDetonate with an empty chunk = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginDetonate("chunk-a", "", 3, 1, 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginDetonate with an empty crater = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginDetonate("chunk-z", "crater-a", 3, 1, 5); !errors.Is(err, impl.ErrChunkMissing) {
		t.Fatalf("BeginDetonate on an unloaded chunk = %v, want ErrChunkMissing", err)
	}
	if _, err := ledger.BeginDetonate("chunk-a", "crater-a", 8, 1, 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginDetonate beyond the chunk = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginDetonate("chunk-a", "crater-a", -1, 1, 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginDetonate before the chunk = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginDetonate("chunk-a", "crater-a", 3, 0, 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginDetonate with radius zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginDetonate("chunk-a", "crater-a", 3, 1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginDetonate with depth zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginDetonate("chunk-a", "crater-a", 3, 1, -2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginDetonate with a negative depth = %v, want ErrInvalidArgument", err)
	}
	beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	if _, err := ledger.BeginDetonate("chunk-a", "crater-a", 4, 1, 5); !errors.Is(err, impl.ErrDeformExists) {
		t.Fatalf("duplicate BeginDetonate = %v, want ErrDeformExists", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 9 || stats.Begins != 1 || stats.Pending != 1 {
		t.Fatalf("Stats() = %+v, want nine rejections and one pending record", stats)
	}
}

func TestCommitAndAbortRejections(t *testing.T) {
	ledger := newCraterLedger(t, testCraterConfig())
	loadChunk(t, ledger, "chunk-a")
	if _, err := ledger.CommitDetonate("crater-x"); !errors.Is(err, impl.ErrDeformMissing) {
		t.Fatalf("CommitDetonate for an unknown crater = %v, want ErrDeformMissing", err)
	}
	if err := ledger.AbortDetonate("crater-x"); !errors.Is(err, impl.ErrDeformMissing) {
		t.Fatalf("AbortDetonate for an unknown crater = %v, want ErrDeformMissing", err)
	}
	if _, err := ledger.CommitDetonate(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CommitDetonate with an empty crater = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.AbortDetonate(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AbortDetonate with an empty crater = %v, want ErrInvalidArgument", err)
	}
	beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	commitCrater(t, ledger, "crater-a")
	if _, err := ledger.CommitDetonate("crater-a"); !errors.Is(err, impl.ErrDeformExists) {
		t.Fatalf("repeated CommitDetonate = %v, want ErrDeformExists", err)
	}
	if err := ledger.AbortDetonate("crater-a"); !errors.Is(err, impl.ErrDeformExists) {
		t.Fatalf("AbortDetonate on a committed crater = %v, want ErrDeformExists", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 6 || stats.Commits != 1 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want six rejections and one commit", stats)
	}
}

func TestChunkBoundaries(t *testing.T) {
	cfg := testCraterConfig()
	cfg.MaxChunks = 1
	ledger := newCraterLedger(t, cfg)
	loadChunk(t, ledger, "chunk-a")
	if _, err := ledger.LoadChunk("chunk-a"); !errors.Is(err, impl.ErrChunkExists) {
		t.Fatalf("duplicate LoadChunk = %v, want ErrChunkExists", err)
	}
	if _, err := ledger.LoadChunk("chunk-b"); !errors.Is(err, impl.ErrChunkLimit) {
		t.Fatalf("LoadChunk beyond the chunk bound = %v, want ErrChunkLimit", err)
	}
	if _, ok := ledger.Chunk("chunk-z"); ok {
		t.Fatal("Chunk reported an unloaded chunk")
	}
	if got := ledger.Chunks(); len(got) != 1 || got[0].ChunkID != "chunk-a" {
		t.Fatalf("Chunks() = %+v, want chunk-a only", got)
	}
	if _, err := ledger.ReloadChunk("chunk-z"); !errors.Is(err, impl.ErrChunkMissing) {
		t.Fatalf("ReloadChunk for an unloaded chunk = %v, want ErrChunkMissing", err)
	}
	if got := ledger.Pendings("chunk-z"); len(got) != 0 {
		t.Fatalf("Pendings(chunk-z) = %+v, want none", got)
	}
	if got := ledger.Deforms("chunk-z"); len(got) != 0 {
		t.Fatalf("Deforms(chunk-z) = %+v, want none", got)
	}
	if got := ledger.Order("chunk-z"); len(got) != 0 {
		t.Fatalf("Order(chunk-z) = %+v, want none", got)
	}
	if got := ledger.Profile("chunk-z"); len(got) != 0 {
		t.Fatalf("Profile(chunk-z) = %+v, want none", got)
	}
	if _, err := ledger.Height("chunk-z", 0); !errors.Is(err, impl.ErrChunkMissing) {
		t.Fatalf("Height on an unloaded chunk = %v, want ErrChunkMissing", err)
	}
	if got := ledger.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestChunkAndDeformQuota(t *testing.T) {
	cfg := testCraterConfig()
	cfg.MaxChunks = 2
	cfg.MaxDeforms = 3
	ledger := newCraterLedger(t, cfg)
	loadChunk(t, ledger, "chunk-a")
	loadChunk(t, ledger, "chunk-b")
	if _, err := ledger.LoadChunk("chunk-c"); !errors.Is(err, impl.ErrChunkLimit) {
		t.Fatalf("LoadChunk beyond the chunk quota = %v, want ErrChunkLimit", err)
	}
	beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	beginCrater(t, ledger, "chunk-a", "crater-b", 4, 1, 5)
	beginCrater(t, ledger, "chunk-a", "crater-c", 5, 1, 5)
	if _, err := ledger.BeginDetonate("chunk-a", "crater-d", 6, 1, 5); !errors.Is(err, impl.ErrDeformLimit) {
		t.Fatalf("BeginDetonate beyond the deformation quota = %v, want ErrDeformLimit", err)
	}
	if err := ledger.AbortDetonate("crater-c"); err != nil {
		t.Fatalf("AbortDetonate: %v", err)
	}
	beginCrater(t, ledger, "chunk-a", "crater-d", 6, 1, 5)
	commitCrater(t, ledger, "crater-d")
	stats := ledger.Stats()
	if stats.Chunks != 2 || stats.Deforms != 1 || stats.Pending != 2 || stats.Voided != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two chunks and the quota handed back by the abort", stats)
	}
	if got := chunkHeight(t, ledger, "chunk-a", 4); got != 100 {
		t.Fatalf("Height(chunk-a, 4) = %d, want the base height from the aborted craters", got)
	}
	if got := chunkHeight(t, ledger, "chunk-a", 6); got != 95 {
		t.Fatalf("Height(chunk-a, 6) = %d, want 95 from the committed crater", got)
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testCraterConfig()
	cfg.CompactBudget = 2
	ledger := newCraterLedger(t, cfg)
	loadChunk(t, ledger, "chunk-a")
	for _, craterID := range []string{"crater-a", "crater-b", "crater-c"} {
		beginCrater(t, ledger, "chunk-a", craterID, 3, 1, 5)
	}
	for _, craterID := range []string{"crater-a", "crater-b", "crater-c"} {
		if err := ledger.AbortDetonate(craterID); err != nil {
			t.Fatalf("AbortDetonate(%s): %v", craterID, err)
		}
	}
	first, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.BudgetLeft != 0 || first.Generation != 2 || first.Revision != 8 {
		t.Fatalf("first Compact = %+v, want two voided records dropped at generation 2", first)
	}
	second, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if second.Examined != 1 || second.Dropped != 1 || second.BudgetLeft != 1 || second.Generation != 3 || second.Revision != 9 {
		t.Fatalf("second Compact = %+v, want the last voided record dropped at generation 3", second)
	}
	third, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if third.Examined != 0 || third.Dropped != 0 || third.BudgetLeft != cfg.CompactBudget || third.Generation != 3 || third.Revision != 9 {
		t.Fatalf("empty Compact = %+v, want no change at generation 3", third)
	}
	if _, ok := ledger.Crater("crater-a"); ok {
		t.Fatal("Crater still reports a voided record after the compaction")
	}
	stats := ledger.Stats()
	if stats.Dropped != 3 || stats.Voided != 0 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want three dropped records", stats)
	}
}

func TestSnapshotRoundTripKeepsCraters(t *testing.T) {
	cfg := testCraterConfig()
	ledger := newCraterLedger(t, cfg)
	loadChunk(t, ledger, "chunk-a")
	beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	commitCrater(t, ledger, "crater-a")
	beginCrater(t, ledger, "chunk-a", "crater-b", 6, 1, 4)
	commitCrater(t, ledger, "crater-b")
	beginCrater(t, ledger, "chunk-a", "crater-c", 0, 1, 2)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTerrainCraterLedger(impl.CraterConfig{MaxChunks: 1, Width: 2, BaseHeight: 1, MaxDeforms: 1, CompactBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after the restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after the restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 6 {
		t.Fatalf("Revision() after the restore = %d, want 6", got)
	}
	stored, ok := fresh.Chunk("chunk-a")
	if !ok || stored.Generation != 1 || stored.Deforms != 2 || stored.Pending != 1 || stored.Width != cfg.Width {
		t.Fatalf("Chunk(chunk-a) after the restore = %+v/%v, want two craters and one pending record", stored, ok)
	}
	if got := chunkHeight(t, fresh, "chunk-a", 3); got != 95 {
		t.Fatalf("Height(chunk-a, 3) after the restore = %d, want 95", got)
	}
	if got := chunkHeight(t, fresh, "chunk-a", 6); got != 96 {
		t.Fatalf("Height(chunk-a, 6) after the restore = %d, want 96", got)
	}
	if got := fresh.Deforms("chunk-a"); len(got) != 2 {
		t.Fatalf("Deforms(chunk-a) after the restore = %+v, want two craters", got)
	}
	if got := fresh.Order("chunk-a"); len(got) != 2 {
		t.Fatalf("Order(chunk-a) after the restore = %+v, want two entries", got)
	}
	pending, ok := fresh.Crater("crater-c")
	if !ok || pending.Committed || pending.Voided || pending.ChunkEpoch != 1 {
		t.Fatalf("Crater(crater-c) after the restore = %+v/%v, want the pending record", pending, ok)
	}
	report := commitCrater(t, fresh, "crater-c")
	if report.Height != 98 || report.Deforms != 3 || report.Revision != 7 {
		t.Fatalf("CommitDetonate after the restore = %+v, want height 98 at revision 7", report)
	}
	reloaded, err := fresh.ReloadChunk("chunk-a")
	if err != nil {
		t.Fatalf("ReloadChunk: %v", err)
	}
	if reloaded.Generation != 2 || reloaded.Deforms != 3 {
		t.Fatalf("ReloadChunk after the restore = %+v, want generation 2 with three craters", reloaded)
	}
	if got := chunkHeight(t, fresh, "chunk-a", 0); got != 98 {
		t.Fatalf("Height(chunk-a, 0) after the reload = %d, want the replayed 98", got)
	}
	if got := chunkHeight(t, fresh, "chunk-a", 3); got != 95 {
		t.Fatalf("Height(chunk-a, 3) after the reload = %d, want the replayed 95", got)
	}
	stats := fresh.Stats()
	if stats.Commits != 3 || stats.Reloads != 1 || stats.Deforms != 3 {
		t.Fatalf("Stats() after the restore = %+v, want three commits and one reload", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newCraterLedger(t, testCraterConfig())
	loadChunk(t, ledger, "chunk-a")
	beginCrater(t, ledger, "chunk-a", "crater-a", 3, 1, 5)
	commitCrater(t, ledger, "crater-a")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		{},
		[]byte("not-a-terrain-crater-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if _, ok := ledger.Chunk("chunk-a"); !ok {
			t.Fatalf("Chunk after the rejected payload %d is gone, want the live chunk", index)
		}
		if got := chunkHeight(t, ledger, "chunk-a", 3); got != 95 {
			t.Fatalf("Height after the rejected payload %d = %d, want the live 95", index, got)
		}
		if got := ledger.Revision(); got != 3 {
			t.Fatalf("Revision() after the rejected payload %d = %d, want 3", index, got)
		}
	}
	beginCrater(t, ledger, "chunk-a", "crater-b", 0, 1, 2)
	commitCrater(t, ledger, "crater-b")
	if got := chunkHeight(t, ledger, "chunk-a", 0); got != 98 {
		t.Fatalf("Height(chunk-a, 0) after the rejected payloads = %d, want 98", got)
	}
	if got := ledger.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want the rejected payloads not to count as operations", got)
	}
}

func TestParallelDeformDistinctChunks(t *testing.T) {
	cfg := testCraterConfig()
	ledger := newCraterLedger(t, cfg)
	chunks := []string{"chunk-a", "chunk-b", "chunk-c"}
	for _, chunkID := range chunks {
		loadChunk(t, ledger, chunkID)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 3)
	for index, chunkID := range chunks {
		wg.Add(1)
		go func(position int, target string) {
			defer wg.Done()
			craterID := fmt.Sprintf("crater-%d", position)
			if _, err := ledger.BeginDetonate(target, craterID, 2, 1, 4); err != nil {
				failures <- fmt.Errorf("BeginDetonate(%s): %w", target, err)
				return
			}
			if _, err := ledger.CommitDetonate(craterID); err != nil {
				failures <- fmt.Errorf("CommitDetonate(%s): %w", craterID, err)
			}
		}(index, chunkID)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel deformation: %v", err)
	}
	for _, chunkID := range chunks {
		if got := chunkHeight(t, ledger, chunkID, 2); got != 96 {
			t.Fatalf("Height(%s, 2) = %d, want 96", chunkID, got)
		}
		if got := chunkHeight(t, ledger, chunkID, 4); got != cfg.BaseHeight {
			t.Fatalf("Height(%s, 4) = %d, want the base height", chunkID, got)
		}
		if got := ledger.Deforms(chunkID); len(got) != 1 {
			t.Fatalf("Deforms(%s) = %+v, want one crater", chunkID, got)
		}
	}
	stats := ledger.Stats()
	if stats.Chunks != 3 || stats.Deforms != 3 || stats.Commits != 3 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three independent deformations", stats)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the records to agree with the heights", err)
	}
}
