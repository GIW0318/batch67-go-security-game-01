package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-moving-hazard-sweep"
)

func testHazardConfig() impl.HazardConfig {
	return impl.HazardConfig{
		MaxHazards:    8,
		MaxPathCells:  8,
		MaxEntities:   8,
		CompactBudget: 8,
	}
}

func newHazardIndex(t *testing.T, cfg impl.HazardConfig) *impl.HazardSweepIndex {
	t.Helper()
	return impl.NewHazardSweepIndex(cfg)
}

func addHazardPath(t *testing.T, index *impl.HazardSweepIndex, hazardID string, path []string, speed int) impl.HazardView {
	t.Helper()
	hazard, err := index.AddHazard(hazardID, path, speed)
	if err != nil {
		t.Fatalf("AddHazard(%s, %v, %d): %v", hazardID, path, speed, err)
	}
	return hazard
}

func addHazardEntity(t *testing.T, index *impl.HazardSweepIndex, entityID, cellID string) impl.EntityView {
	t.Helper()
	entity, err := index.AddEntity(entityID, cellID)
	if err != nil {
		t.Fatalf("AddEntity(%s, %s): %v", entityID, cellID, err)
	}
	return entity
}

func TestNewHazardIndexStartsEmpty(t *testing.T) {
	cfg := testHazardConfig()
	index := newHazardIndex(t, cfg)
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh index", got)
	}
	if got := index.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh index", got)
	}
	if got := index.HazardList(); len(got) != 0 {
		t.Fatalf("Hazards() = %+v, want none", got)
	}
	if got := index.Entities(); len(got) != 0 {
		t.Fatalf("Entities() = %+v, want none", got)
	}
	if got := index.Occupied("hazard-a"); len(got) != 0 {
		t.Fatalf("Occupied(hazard-a) = %+v, want no cells", got)
	}
	if got := index.Occupant("cell-a"); len(got) != 0 {
		t.Fatalf("Occupant(cell-a) = %+v, want no hazard", got)
	}
	if got := index.Hits("entity-a"); len(got) != 0 {
		t.Fatalf("Hits(entity-a) = %+v, want no hits", got)
	}
	if _, ok := index.Hazard("hazard-a"); ok {
		t.Fatal("Hazard reported a hazard that was never registered")
	}
	if _, ok := index.Entity("entity-a"); ok {
		t.Fatal("Entity reported an entity that was never registered")
	}
	stats := index.Stats()
	if stats.Hazards != 0 || stats.Cells != 0 || stats.Entities != 0 || stats.Hits != 0 || stats.Ticks != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty index at generation 1", stats)
	}
	hazard := addHazardPath(t, index, "hazard-a", []string{"cell-a", "cell-b", "cell-c"}, 1)
	if hazard.ID != "hazard-a" || len(hazard.Path) != 3 || hazard.Speed != 1 || hazard.Index != 0 || !hazard.Forward || hazard.Occupied != 1 {
		t.Fatalf("AddHazard = %+v, want a forward hazard on its first cell", hazard)
	}
	if got := index.Occupied("hazard-a"); len(got) != 1 || got[0] != "cell-a" {
		t.Fatalf("Occupied(hazard-a) = %+v, want the starting cell", got)
	}
	stats = index.Stats()
	if stats.Hazards != 1 || stats.Cells != 3 || stats.Occupied != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one hazard over three cells", stats)
	}
}

func TestConfigureWidensHazardBudget(t *testing.T) {
	cfg := testHazardConfig()
	cfg.MaxHazards = 4
	index := newHazardIndex(t, cfg)
	for i := 0; i < 2; i++ {
		addHazardPath(t, index, fmt.Sprintf("hazard-%d", i), []string{fmt.Sprintf("cell-%d", i), fmt.Sprintf("cell-%d", i+1)}, 1)
	}
	wider := cfg
	wider.MaxHazards = 8
	wider.CompactBudget = 12
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := index.Generation(); got < 2 {
		t.Fatalf("Generation() = %d, want an advanced generation after Configure", got)
	}
	for i := 2; i < 8; i++ {
		addHazardPath(t, index, fmt.Sprintf("hazard-%d", i), []string{fmt.Sprintf("cell-%d", i), fmt.Sprintf("cell-%d", i+1)}, 1)
	}
	if got := index.Stats().Hazards; got != 8 {
		t.Fatalf("Stats().Hazards = %d, want 8", got)
	}
	generation := index.Generation()
	if _, err := index.AddHazard("hazard-99", []string{"cell-x", "cell-y"}, 1); !errors.Is(err, impl.ErrHazardLimit) {
		t.Fatalf("AddHazard beyond the budget = %v, want ErrHazardLimit", err)
	}
	if got := index.Generation(); got != generation {
		t.Fatalf("Generation() after a rejected hazard = %d, want %d", got, generation)
	}
	if got := index.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
	if got := index.HazardList(); len(got) != 8 {
		t.Fatalf("Hazards() = %d hazards, want 8", len(got))
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testHazardConfig()
	index := newHazardIndex(t, cfg)
	cases := []struct {
		name string
		cfg  impl.HazardConfig
	}{
		{"zero hazards", impl.HazardConfig{MaxHazards: 0, MaxPathCells: 2, MaxEntities: 2, CompactBudget: 2}},
		{"negative path", impl.HazardConfig{MaxHazards: 2, MaxPathCells: -1, MaxEntities: 2, CompactBudget: 2}},
		{"zero entities", impl.HazardConfig{MaxHazards: 2, MaxPathCells: 2, MaxEntities: 0, CompactBudget: 2}},
		{"zero compact budget", impl.HazardConfig{MaxHazards: 2, MaxPathCells: 2, MaxEntities: 2, CompactBudget: 0}},
	}
	for _, testCase := range cases {
		if err := index.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxPathCells = 12
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAddHazardAndAdvanceOccupancy(t *testing.T) {
	index := newHazardIndex(t, testHazardConfig())
	addHazardPath(t, index, "hazard-a", []string{"cell-0", "cell-1", "cell-2", "cell-3", "cell-4"}, 2)
	first, err := index.Advance("hazard-a", 1)
	if err != nil {
		t.Fatalf("Advance: %v", err)
	}
	if first.Index != 2 || first.Occupied != 3 {
		t.Fatalf("first Advance = %+v, want index 2 and three occupied cells", first)
	}
	if got := index.Occupied("hazard-a"); len(got) != 3 || got[0] != "cell-0" || got[1] != "cell-1" || got[2] != "cell-2" {
		t.Fatalf("Occupied after the first step = %+v, want the swept segment", got)
	}
	second, err := index.Advance("hazard-a", 1)
	if err != nil {
		t.Fatalf("second Advance: %v", err)
	}
	if second.Index != 4 || second.Occupied != 3 {
		t.Fatalf("second Advance = %+v, want index 4", second)
	}
	if got := index.Occupied("hazard-a"); len(got) != 3 || got[0] != "cell-2" || got[2] != "cell-4" {
		t.Fatalf("Occupied after the second step = %+v, want cell-2 through cell-4", got)
	}
	third, err := index.Advance("hazard-a", 1)
	if err != nil {
		t.Fatalf("third Advance: %v", err)
	}
	if third.Index != 4 || third.Occupied != 1 {
		t.Fatalf("third Advance = %+v, want the hazard resting on cell-4", third)
	}
	if got := index.Occupied("hazard-a"); len(got) != 1 || got[0] != "cell-4" {
		t.Fatalf("Occupied after the resting step = %+v, want cell-4", got)
	}
	if got := index.Stats().Ticks; got != 3 {
		t.Fatalf("Stats().Ticks = %d, want 3", got)
	}
}

func TestTickSweepsHazardsAndRecordsHits(t *testing.T) {
	index := newHazardIndex(t, testHazardConfig())
	addHazardPath(t, index, "hazard-a", []string{"cell-0", "cell-1", "cell-2"}, 1)
	addHazardPath(t, index, "hazard-b", []string{"cell-9", "cell-8"}, 1)
	addHazardEntity(t, index, "entity-a", "cell-1")
	addHazardEntity(t, index, "entity-b", "cell-9")
	report, err := index.Tick(1)
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if report.Hazards != 2 || report.Steps != 2 || report.Hits != 2 || report.Cells != 4 {
		t.Fatalf("Tick = %+v, want two hazards over four cells with two hits", report)
	}
	hits := index.Hits("entity-a")
	if len(hits) != 1 || hits[0].HazardID != "hazard-a" || hits[0].CellID != "cell-1" {
		t.Fatalf("Hits(entity-a) = %+v, want one hit on cell-1", hits)
	}
	if got := index.Hits("entity-b"); len(got) != 1 || got[0].HazardID != "hazard-b" {
		t.Fatalf("Hits(entity-b) = %+v, want one hit from hazard-b", got)
	}
	if _, err := index.Tick(1); err != nil {
		t.Fatalf("second Tick: %v", err)
	}
	if got := index.Hits("entity-a"); len(got) != 2 {
		t.Fatalf("Hits(entity-a) after the second tick = %+v, want two hits", got)
	}
	if got := index.Hits("entity-b"); len(got) != 1 {
		t.Fatalf("Hits(entity-b) after the second tick = %+v, want the first hit only", got)
	}
	stats := index.Stats()
	if stats.Hits != 3 || stats.Ticks != 4 || stats.Hazards != 2 || stats.Entities != 2 {
		t.Fatalf("Stats() = %+v, want three hits over four steps", stats)
	}
}

func TestReverseAndSpeedStopAtBounds(t *testing.T) {
	index := newHazardIndex(t, testHazardConfig())
	addHazardPath(t, index, "hazard-a", []string{"cell-0", "cell-1", "cell-2", "cell-3", "cell-4"}, 2)
	if _, err := index.Advance("hazard-a", 4); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	reversed, err := index.Reverse("hazard-a")
	if err != nil {
		t.Fatalf("Reverse: %v", err)
	}
	if reversed.Forward || reversed.Index != 4 {
		t.Fatalf("Reverse = %+v, want a backward hazard on the last cell", reversed)
	}
	if got := index.Occupied("hazard-a"); len(got) != 1 || got[0] != "cell-4" {
		t.Fatalf("Occupied after reversing = %+v, want cell-4 only", got)
	}
	back, err := index.Advance("hazard-a", 1)
	if err != nil {
		t.Fatalf("Advance after reversing: %v", err)
	}
	if back.Index != 2 {
		t.Fatalf("Advance after reversing = %+v, want index 2", back)
	}
	if got := index.Occupied("hazard-a"); len(got) != 3 || got[0] != "cell-2" || got[2] != "cell-4" {
		t.Fatalf("Occupied while travelling back = %+v, want cell-2 through cell-4", got)
	}
	if _, err := index.Advance("hazard-a", 2); err != nil {
		t.Fatalf("Advance to the start: %v", err)
	}
	if got := index.Occupied("hazard-a"); len(got) != 1 || got[0] != "cell-0" {
		t.Fatalf("Occupied at the start = %+v, want cell-0 only", got)
	}
	slowed, err := index.SetSpeed("hazard-a", 1)
	if err != nil {
		t.Fatalf("SetSpeed: %v", err)
	}
	if slowed.Speed != 1 || slowed.Index != 0 {
		t.Fatalf("SetSpeed = %+v, want speed 1 at the start", slowed)
	}
	forward, err := index.Reverse("hazard-a")
	if err != nil {
		t.Fatalf("Reverse before the last step: %v", err)
	}
	if !forward.Forward {
		t.Fatalf("Reverse before the last step = %+v, want a forward hazard", forward)
	}
	moved, err := index.Advance("hazard-a", 1)
	if err != nil {
		t.Fatalf("Advance after slowing: %v", err)
	}
	if moved.Index != 1 || moved.Occupied != 2 {
		t.Fatalf("Advance after slowing = %+v, want index 1 over two cells", moved)
	}
}

func TestOccupantAndHazardsListing(t *testing.T) {
	index := newHazardIndex(t, testHazardConfig())
	addHazardPath(t, index, "hazard-a", []string{"cell-a0", "cell-a1"}, 1)
	addHazardPath(t, index, "hazard-b", []string{"cell-a1", "cell-a2"}, 1)
	addHazardPath(t, index, "hazard-c", []string{"cell-b0", "cell-b1"}, 1)
	if _, err := index.Tick(1); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if got := index.Occupant("cell-a1"); len(got) != 2 {
		t.Fatalf("Occupant(cell-a1) = %+v, want both hazards", got)
	}
	if got := index.Occupant("cell-b1"); len(got) != 1 || got[0] != "hazard-c" {
		t.Fatalf("Occupant(cell-b1) = %+v, want hazard-c", got)
	}
	if got := index.Occupant("cell-z"); len(got) != 0 {
		t.Fatalf("Occupant(cell-z) = %+v, want none", got)
	}
	hazards := index.HazardList()
	if len(hazards) != 3 || hazards[0].ID != "hazard-a" || hazards[2].ID != "hazard-c" {
		t.Fatalf("Hazards() = %+v, want three hazards in ascending order", hazards)
	}
	stats := index.Stats()
	if stats.Hazards != 3 || stats.Cells != 5 || stats.Occupied != 6 {
		t.Fatalf("Stats() = %+v, want three hazards over five cells", stats)
	}
	first, err := index.Advance("hazard-a", 1)
	if err != nil {
		t.Fatalf("Advance at the end: %v", err)
	}
	if first.Index != 1 || first.Occupied != 1 {
		t.Fatalf("Advance at the end = %+v, want the hazard resting on cell-a1", first)
	}
	if got := index.Occupant("cell-a0"); len(got) != 0 {
		t.Fatalf("Occupant(cell-a0) = %+v, want none", got)
	}
}

func TestAddHazardRejectsBadPaths(t *testing.T) {
	cfg := testHazardConfig()
	cfg.MaxPathCells = 4
	index := newHazardIndex(t, cfg)
	if _, err := index.AddHazard("", []string{"cell-a", "cell-b"}, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddHazard with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.AddHazard("hazard-a", []string{"cell-a", "cell-b"}, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddHazard with zero speed = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.AddHazard("hazard-a", []string{"cell-a", "cell-b"}, -2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddHazard with negative speed = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.AddHazard("hazard-a", nil, 1); !errors.Is(err, impl.ErrPathInvalid) {
		t.Fatalf("AddHazard with no path = %v, want ErrPathInvalid", err)
	}
	if _, err := index.AddHazard("hazard-a", []string{"cell-a"}, 1); !errors.Is(err, impl.ErrPathInvalid) {
		t.Fatalf("AddHazard with a single cell = %v, want ErrPathInvalid", err)
	}
	if _, err := index.AddHazard("hazard-a", []string{"cell-a", ""}, 1); !errors.Is(err, impl.ErrPathInvalid) {
		t.Fatalf("AddHazard with an empty cell = %v, want ErrPathInvalid", err)
	}
	if _, err := index.AddHazard("hazard-a", []string{"cell-a", "cell-a"}, 1); !errors.Is(err, impl.ErrPathInvalid) {
		t.Fatalf("AddHazard with a repeated cell = %v, want ErrPathInvalid", err)
	}
	if _, err := index.AddHazard("hazard-a", []string{"cell-a", "cell-b", "cell-c", "cell-d", "cell-e"}, 1); !errors.Is(err, impl.ErrPathInvalid) {
		t.Fatalf("AddHazard with an oversized path = %v, want ErrPathInvalid", err)
	}
	addHazardPath(t, index, "hazard-a", []string{"cell-a", "cell-b"}, 1)
	if _, err := index.AddHazard("hazard-a", []string{"cell-c", "cell-d"}, 1); !errors.Is(err, impl.ErrHazardExists) {
		t.Fatalf("duplicate AddHazard = %v, want ErrHazardExists", err)
	}
	if got := index.Stats().Rejected; got != 9 {
		t.Fatalf("Stats().Rejected = %d, want 9", got)
	}
	if got := index.Stats().Hazards; got != 1 {
		t.Fatalf("Stats().Hazards = %d, want 1", got)
	}
}

func TestEntityAndSweepRejections(t *testing.T) {
	index := newHazardIndex(t, testHazardConfig())
	addHazardPath(t, index, "hazard-a", []string{"cell-a", "cell-b"}, 1)
	if _, err := index.AddEntity("", "cell-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEntity with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.AddEntity("entity-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEntity with an empty cell = %v, want ErrInvalidArgument", err)
	}
	addHazardEntity(t, index, "entity-a", "cell-a")
	if _, err := index.AddEntity("entity-a", "cell-b"); !errors.Is(err, impl.ErrEntityExists) {
		t.Fatalf("duplicate AddEntity = %v, want ErrEntityExists", err)
	}
	if _, err := index.MoveEntity("entity-b", "cell-a"); !errors.Is(err, impl.ErrEntityMissing) {
		t.Fatalf("MoveEntity for an unknown entity = %v, want ErrEntityMissing", err)
	}
	if _, err := index.MoveEntity("entity-a", "cell-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("MoveEntity to the same cell = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.MoveEntity("entity-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("MoveEntity to an empty cell = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Tick(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Tick with zero steps = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Advance("hazard-z", 1); !errors.Is(err, impl.ErrHazardMissing) {
		t.Fatalf("Advance for an unknown hazard = %v, want ErrHazardMissing", err)
	}
	if _, err := index.BeginSweep("hazard-z"); !errors.Is(err, impl.ErrHazardMissing) {
		t.Fatalf("BeginSweep for an unknown hazard = %v, want ErrHazardMissing", err)
	}
	if _, err := index.CommitSweep(impl.SweepDraft{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CommitSweep with an empty draft = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.CommitSweep(impl.SweepDraft{Sequence: 99}); !errors.Is(err, impl.ErrSweepMissing) {
		t.Fatalf("CommitSweep with an unknown draft = %v, want ErrSweepMissing", err)
	}
	draft, err := index.BeginSweep("hazard-a")
	if err != nil {
		t.Fatalf("BeginSweep: %v", err)
	}
	if draft.HazardID != "hazard-a" || draft.From != 0 || draft.To != 1 || len(draft.Cells) != 2 {
		t.Fatalf("BeginSweep = %+v, want the next step over two cells", draft)
	}
	if _, err := index.CommitSweep(draft); err != nil {
		t.Fatalf("CommitSweep: %v", err)
	}
	if _, err := index.CommitSweep(draft); !errors.Is(err, impl.ErrSweepCommitted) {
		t.Fatalf("repeated CommitSweep = %v, want ErrSweepCommitted", err)
	}
	discarded, err := index.BeginSweep("hazard-a")
	if err != nil {
		t.Fatalf("second BeginSweep: %v", err)
	}
	if err := index.AbortSweep(discarded); err != nil {
		t.Fatalf("AbortSweep: %v", err)
	}
	if _, err := index.CommitSweep(discarded); !errors.Is(err, impl.ErrSweepAborted) {
		t.Fatalf("CommitSweep after abort = %v, want ErrSweepAborted", err)
	}
	if err := index.AbortSweep(discarded); !errors.Is(err, impl.ErrSweepAborted) {
		t.Fatalf("repeated AbortSweep = %v, want ErrSweepAborted", err)
	}
	if got := index.Stats().Rejected; got != 14 {
		t.Fatalf("Stats().Rejected = %d, want 14", got)
	}
	if got, _ := index.Hazard("hazard-a"); got.Index != 1 || got.Speed != 1 {
		t.Fatalf("Hazard(hazard-a) = %+v, want the committed index 1", got)
	}
}

func TestRemoveHazardClearsOccupancy(t *testing.T) {
	index := newHazardIndex(t, testHazardConfig())
	addHazardPath(t, index, "hazard-a", []string{"cell-a", "cell-b"}, 1)
	addHazardEntity(t, index, "entity-a", "cell-b")
	if _, err := index.Tick(1); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if got := index.Hits("entity-a"); len(got) != 1 {
		t.Fatalf("Hits(entity-a) = %+v, want one hit", got)
	}
	removed, err := index.RemoveHazard("hazard-a")
	if err != nil {
		t.Fatalf("RemoveHazard: %v", err)
	}
	if removed.ID != "hazard-a" {
		t.Fatalf("RemoveHazard = %+v, want hazard-a", removed)
	}
	if got := index.Occupied("hazard-a"); len(got) != 0 {
		t.Fatalf("Occupied after removal = %+v, want none", got)
	}
	if got := index.Occupant("cell-b"); len(got) != 0 {
		t.Fatalf("Occupant(cell-b) after removal = %+v, want none", got)
	}
	if got := index.Hits("entity-a"); len(got) != 0 {
		t.Fatalf("Hits after removal = %+v, want none", got)
	}
	if got := index.HazardList(); len(got) != 0 {
		t.Fatalf("Hazards() after removal = %+v, want none", got)
	}
	if _, err := index.RemoveHazard("hazard-a"); !errors.Is(err, impl.ErrHazardMissing) {
		t.Fatalf("repeated RemoveHazard = %v, want ErrHazardMissing", err)
	}
	stats := index.Stats()
	if stats.Hazards != 0 || stats.Occupied != 0 || stats.Hits != 0 || stats.Removed != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one removed hazard", stats)
	}
}

func TestHazardQuotaEnforced(t *testing.T) {
	cfg := testHazardConfig()
	cfg.MaxHazards = 3
	cfg.MaxEntities = 2
	index := newHazardIndex(t, cfg)
	for i := 0; i < 3; i++ {
		addHazardPath(t, index, fmt.Sprintf("hazard-%d", i), []string{fmt.Sprintf("cell-%d", i), fmt.Sprintf("cell-%d", i+1)}, 1)
	}
	if _, err := index.AddHazard("hazard-3", []string{"cell-x", "cell-y"}, 1); !errors.Is(err, impl.ErrHazardLimit) {
		t.Fatalf("AddHazard beyond the quota = %v, want ErrHazardLimit", err)
	}
	addHazardEntity(t, index, "entity-0", "cell-0")
	addHazardEntity(t, index, "entity-1", "cell-1")
	if _, err := index.AddEntity("entity-2", "cell-2"); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("AddEntity beyond the quota = %v, want ErrEntityLimit", err)
	}
	stats := index.Stats()
	if stats.Hazards != 3 || stats.Entities != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want three hazards and two entities", stats)
	}
	if _, ok := index.Entity("entity-2"); ok {
		t.Fatal("Entity reported an entity that was rejected")
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testHazardConfig()
	cfg.MaxHazards = 20
	cfg.CompactBudget = 8
	index := newHazardIndex(t, cfg)
	for i := 0; i < 20; i++ {
		addHazardPath(t, index, fmt.Sprintf("hazard-%02d", i), []string{"cell-0", "cell-1", "cell-2"}, 1)
	}
	if _, err := index.Tick(2); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	before := 60
	dropped := 0
	passes := 0
	for passes < 12 {
		report, err := index.Compact()
		if err != nil {
			t.Fatalf("Compact: %v", err)
		}
		if report.EntriesBefore != before-dropped {
			t.Fatalf("Compact entries before = %d, want %d", report.EntriesBefore, before-dropped)
		}
		if report.Examined > cfg.CompactBudget {
			t.Fatalf("Compact examined %d records, want at most %d", report.Examined, cfg.CompactBudget)
		}
		if report.BudgetLeft != cfg.CompactBudget-report.Examined {
			t.Fatalf("Compact budget left = %d, want %d", report.BudgetLeft, cfg.CompactBudget-report.Examined)
		}
		dropped += report.Dropped
		passes++
		if report.Dropped == 0 {
			break
		}
		if report.EntriesAfter != before-dropped {
			t.Fatalf("Compact entries after = %d, want %d", report.EntriesAfter, before-dropped)
		}
	}
	if dropped != 40 {
		t.Fatalf("compaction dropped %d records, want 40", dropped)
	}
	if passes > 12 {
		t.Fatalf("compaction took %d passes, want a bounded sequence", passes)
	}
	final, err := index.Compact()
	if err != nil {
		t.Fatalf("final Compact: %v", err)
	}
	if final.EntriesBefore != 20 || final.EntriesAfter != 20 || final.Dropped != 0 {
		t.Fatalf("final Compact = %+v, want a stable ledger of 20 records", final)
	}
	for i := 0; i < 20; i++ {
		if got := index.Occupied(fmt.Sprintf("hazard-%02d", i)); len(got) != 2 {
			t.Fatalf("Occupied(hazard-%02d) = %+v, want the latest two cells", i, got)
		}
	}
}

func TestSnapshotRoundTripKeepsSweep(t *testing.T) {
	cfg := testHazardConfig()
	index := newHazardIndex(t, cfg)
	addHazardPath(t, index, "hazard-a", []string{"cell-0", "cell-1", "cell-2"}, 1)
	addHazardPath(t, index, "hazard-b", []string{"cell-9", "cell-8"}, 1)
	addHazardEntity(t, index, "entity-a", "cell-1")
	if _, err := index.Tick(2); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	data, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewHazardSweepIndex(impl.HazardConfig{MaxHazards: 2, MaxPathCells: 2, MaxEntities: 2, CompactBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != index.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, index.Generation())
	}
	if got := fresh.Revision(); got != index.Revision() {
		t.Fatalf("Revision() after restore = %d, want %d", got, index.Revision())
	}
	if got := fresh.HazardList(); len(got) != 2 {
		t.Fatalf("Hazards() after restore = %+v, want two hazards", got)
	}
	if got := fresh.Occupied("hazard-a"); len(got) != 2 || got[0] != "cell-1" || got[1] != "cell-2" {
		t.Fatalf("Occupied(hazard-a) after restore = %+v, want cell-1 and cell-2", got)
	}
	if got := fresh.Hits("entity-a"); len(got) != 2 {
		t.Fatalf("Hits(entity-a) after restore = %+v, want two hits", got)
	}
	if _, err := fresh.Advance("hazard-a", 1); err != nil {
		t.Fatalf("Advance after restore: %v", err)
	}
	draft, err := fresh.BeginSweep("hazard-b")
	if err != nil {
		t.Fatalf("BeginSweep after restore: %v", err)
	}
	if _, err := fresh.CommitSweep(draft); err != nil {
		t.Fatalf("CommitSweep after restore: %v", err)
	}
	if _, err := fresh.Reverse("hazard-a"); err != nil {
		t.Fatalf("Reverse after restore: %v", err)
	}
	stats := fresh.Stats()
	if stats.Hazards != 2 || stats.Entities != 1 || stats.Hits != 2 || stats.Ticks < 4 {
		t.Fatalf("Stats() after restore = %+v, want the restored counts", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	index := newHazardIndex(t, testHazardConfig())
	addHazardPath(t, index, "hazard-a", []string{"cell-a", "cell-b"}, 1)
	addHazardEntity(t, index, "entity-a", "cell-b")
	if _, err := index.Tick(1); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	good, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	generation := index.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-hazard-index"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := index.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := index.HazardList(); len(got) != 1 || got[0].ID != "hazard-a" {
			t.Fatalf("Hazards() after rejected payload %d = %+v, want the live hazard", i, got)
		}
		if got := index.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	if _, err := index.Tick(1); err != nil {
		t.Fatalf("Tick after rejected payloads: %v", err)
	}
	if got := index.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestParallelAdvanceSeparateHazards(t *testing.T) {
	cfg := testHazardConfig()
	cfg.MaxHazards = 8
	index := newHazardIndex(t, cfg)
	for i := 0; i < 6; i++ {
		addHazardPath(t, index, fmt.Sprintf("hazard-%d", i), []string{fmt.Sprintf("cell-%d-a", i), fmt.Sprintf("cell-%d-b", i), fmt.Sprintf("cell-%d-c", i)}, 1)
	}
	var group sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		group.Add(1)
		go func(position int) {
			defer group.Done()
			hazardID := fmt.Sprintf("hazard-%d", position)
			if _, err := index.Advance(hazardID, 1); err != nil {
				failures <- fmt.Errorf("Advance(%s): %w", hazardID, err)
			}
		}(i)
	}
	group.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel advance: %v", err)
	}
	stats := index.Stats()
	if stats.Hazards != 6 || stats.Ticks != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent steps", stats)
	}
	for i := 0; i < 6; i++ {
		stored, ok := index.Hazard(fmt.Sprintf("hazard-%d", i))
		if !ok || stored.Index != 1 || stored.Occupied != 2 {
			t.Fatalf("Hazard(hazard-%d) = %+v/%v, want index 1 over two cells", i, stored, ok)
		}
	}
}
