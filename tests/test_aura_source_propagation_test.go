package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-aura-source-propagation"
)

func testAuraConfig() impl.AuraConfig {
	return impl.AuraConfig{
		MaxSources:  8,
		MaxEntities: 8,
		StackCap:    3,
		SweepBudget: 2,
	}
}

func newAuraBoard(t *testing.T, cfg impl.AuraConfig) *impl.AuraFieldBoard {
	t.Helper()
	return impl.NewAuraFieldBoard(cfg)
}

func addAuraSource(t *testing.T, board *impl.AuraFieldBoard, sourceID string, center, radius int, effect string) impl.SourceView {
	t.Helper()
	view, err := board.AddSource(sourceID, center, radius, effect)
	if err != nil {
		t.Fatalf("AddSource(%s, %d, %d, %s): %v", sourceID, center, radius, effect, err)
	}
	return view
}

func enterAuraEntity(t *testing.T, board *impl.AuraFieldBoard, entityID string, position int) impl.EntityView {
	t.Helper()
	view, err := board.Enter(entityID, position)
	if err != nil {
		t.Fatalf("Enter(%s, %d): %v", entityID, position, err)
	}
	return view
}

func propagateAura(t *testing.T, board *impl.AuraFieldBoard, sourceID, entityID string, generation uint64) impl.AuraReceipt {
	t.Helper()
	receipt, err := board.Propagate(sourceID, entityID, generation)
	if err != nil {
		t.Fatalf("Propagate(%s, %s, %d): %v", sourceID, entityID, generation, err)
	}
	return receipt
}

func moveAuraEntity(t *testing.T, board *impl.AuraFieldBoard, entityID string, position int) impl.EntityView {
	t.Helper()
	view, err := board.Move(entityID, position)
	if err != nil {
		t.Fatalf("Move(%s, %d): %v", entityID, position, err)
	}
	return view
}

func TestNewAuraBoardStartsEmpty(t *testing.T) {
	cfg := testAuraConfig()
	board := newAuraBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	stats := board.Stats()
	if stats.Sources != 0 || stats.Entities != 0 || stats.Effects != 0 || stats.Propagated != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	if _, ok := board.Source("source-a"); ok {
		t.Fatal("Source reported a source that was never registered")
	}
	if got := board.Sources(); len(got) != 0 {
		t.Fatalf("Sources() = %+v, want none", got)
	}
	if _, ok := board.Entity("entity-a"); ok {
		t.Fatal("Entity reported an entity that never entered")
	}
	if got := board.Entities(); len(got) != 0 {
		t.Fatalf("Entities() = %+v, want none", got)
	}
	if got := board.Coverage("entity-a"); len(got) != 0 {
		t.Fatalf("Coverage(entity-a) = %+v, want none", got)
	}
	if got := board.Affected("source-a"); len(got) != 0 {
		t.Fatalf("Affected(source-a) = %+v, want none", got)
	}
	if got := board.SourcesOf("entity-a"); len(got) != 0 {
		t.Fatalf("SourcesOf(entity-a) = %+v, want none", got)
	}
	if got := board.Trimmed("entity-a"); got != 0 {
		t.Fatalf("Trimmed(entity-a) = %d, want 0", got)
	}
	source := addAuraSource(t, board, "source-a", 0, 10, "haste")
	if source.SourceID != "source-a" || source.Center != 0 || source.Radius != 10 || source.Effect != "haste" || source.Generation != 1 || source.Covered != 0 || source.Revision != 1 {
		t.Fatalf("AddSource = %+v, want a first generation source at revision 1", source)
	}
	entity := enterAuraEntity(t, board, "entity-a", 5)
	if entity.EntityID != "entity-a" || entity.Position != 5 || entity.Effects != 0 || entity.Trimmed != 0 || entity.Revision != 2 {
		t.Fatalf("Enter = %+v, want an empty stack at revision 2", entity)
	}
	receipt := propagateAura(t, board, "source-a", "entity-a", source.Generation)
	if receipt.SourceID != "source-a" || receipt.EntityID != "entity-a" || receipt.Effect != "haste" || receipt.SourceGen != 1 || receipt.Position != 5 || receipt.Effects != 1 || receipt.Trimmed || receipt.Revision != 3 {
		t.Fatalf("Propagate = %+v, want one effect at revision 3", receipt)
	}
	coverage := board.Coverage("entity-a")
	if len(coverage) != 1 || coverage[0].SourceID != "source-a" || coverage[0].Effect != "haste" || coverage[0].SourceGen != 1 || coverage[0].Center != 0 || coverage[0].Radius != 10 {
		t.Fatalf("Coverage(entity-a) = %+v, want the source-a effect", coverage)
	}
	if got := board.Affected("source-a"); len(got) != 1 || got[0] != "entity-a" {
		t.Fatalf("Affected(source-a) = %+v, want entity-a", got)
	}
	if got := board.SourcesOf("entity-a"); len(got) != 1 || got[0] != "source-a" {
		t.Fatalf("SourcesOf(entity-a) = %+v, want source-a", got)
	}
	stats = board.Stats()
	if stats.Sources != 1 || stats.Entities != 1 || stats.Effects != 1 || stats.Propagated != 1 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one source covering one entity", stats)
	}
}

func TestConfigureAuraBounds(t *testing.T) {
	cfg := testAuraConfig()
	board := newAuraBoard(t, cfg)
	wider := cfg
	wider.MaxSources = 12
	wider.StackCap = 4
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 because configuration is not coverage activity", got)
	}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted configurations", got)
	}
	narrow := wider
	narrow.MaxEntities = 1
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure with a narrower entity bound: %v", err)
	}
	if got := board.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	addAuraSource(t, board, "source-a", 0, 5, "haste")
	enterAuraEntity(t, board, "entity-a", 0)
	if _, err := board.Enter("entity-b", 0); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("Enter beyond the narrowed entity bound = %v, want ErrEntityLimit", err)
	}
}

func TestConfigureRejectsInvalidAuraBounds(t *testing.T) {
	cfg := testAuraConfig()
	board := newAuraBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.AuraConfig
	}{
		{"zero sources", impl.AuraConfig{MaxSources: 0, MaxEntities: 8, StackCap: 3, SweepBudget: 2}},
		{"negative entities", impl.AuraConfig{MaxSources: 8, MaxEntities: -1, StackCap: 3, SweepBudget: 2}},
		{"zero stack cap", impl.AuraConfig{MaxSources: 8, MaxEntities: 8, StackCap: 0, SweepBudget: 2}},
		{"zero sweep budget", impl.AuraConfig{MaxSources: 8, MaxEntities: 8, StackCap: 3, SweepBudget: 0}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := board.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestPropagateAppliesSourceEffect(t *testing.T) {
	board := newAuraBoard(t, testAuraConfig())
	source := addAuraSource(t, board, "source-a", 0, 10, "haste")
	enterAuraEntity(t, board, "entity-a", 5)
	enterAuraEntity(t, board, "entity-b", 40)
	receipt := propagateAura(t, board, "source-a", "entity-a", source.Generation)
	if receipt.Effects != 1 || receipt.Position != 5 || receipt.Trimmed {
		t.Fatalf("Propagate = %+v, want one effect on entity-a", receipt)
	}
	if _, err := board.Propagate("source-a", "entity-b", source.Generation); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("Propagate outside the radius = %v, want ErrOutOfRange", err)
	}
	if got := board.Coverage("entity-b"); len(got) != 0 {
		t.Fatalf("Coverage(entity-b) = %+v, want none", got)
	}
	if _, err := board.Propagate("source-a", "entity-a", source.Generation); !errors.Is(err, impl.ErrAlreadyApplied) {
		t.Fatalf("repeated Propagate = %v, want ErrAlreadyApplied", err)
	}
	stats := board.Stats()
	if stats.Propagated != 1 || stats.Rejected != 2 || stats.Effects != 1 {
		t.Fatalf("Stats() = %+v, want one propagation and two rejections", stats)
	}
	entity, ok := board.Entity("entity-a")
	if !ok || entity.Effects != 1 || entity.Trimmed != 0 || entity.Revision != 3 {
		t.Fatalf("Entity(entity-a) = %+v/%v, want one effect at revision 3", entity, ok)
	}
}

func TestEntityMovesRecomputeCoverage(t *testing.T) {
	board := newAuraBoard(t, testAuraConfig())
	addAuraSource(t, board, "source-a", 0, 10, "haste")
	addAuraSource(t, board, "source-b", 20, 6, "chill")
	enterAuraEntity(t, board, "entity-a", 5)
	enterAuraEntity(t, board, "entity-b", 21)
	propagateAura(t, board, "source-a", "entity-a", 1)
	propagateAura(t, board, "source-b", "entity-b", 1)
	moved := moveAuraEntity(t, board, "entity-a", 15)
	if moved.Position != 15 || moved.Effects != 0 {
		t.Fatalf("Move(entity-a) = %+v, want the source-a effect retracted", moved)
	}
	if got := board.Coverage("entity-a"); len(got) != 0 {
		t.Fatalf("Coverage(entity-a) = %+v, want none after leaving the radius", got)
	}
	if got := board.Affected("source-a"); len(got) != 0 {
		t.Fatalf("Affected(source-a) = %+v, want none after the entity left", got)
	}
	back := moveAuraEntity(t, board, "entity-a", 5)
	if back.Effects != 0 {
		t.Fatalf("Move(entity-a) back = %+v, want no implicit reapply", back)
	}
	propagateAura(t, board, "source-a", "entity-a", 1)
	source, err := board.MoveSource("source-a", 5)
	if err != nil {
		t.Fatalf("MoveSource: %v", err)
	}
	if source.Center != 5 || source.Generation != 2 {
		t.Fatalf("MoveSource = %+v, want centre 5 at generation 2", source)
	}
	narrowed, err := board.SetRadius("source-a", 20)
	if err != nil {
		t.Fatalf("SetRadius: %v", err)
	}
	if narrowed.Radius != 20 || narrowed.Generation != 3 {
		t.Fatalf("SetRadius = %+v, want radius 20 at generation 3", narrowed)
	}
	stats := board.Stats()
	if stats.Propagated != 3 || stats.Retracted != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three propagations and one retraction", stats)
	}
	if got := board.Revision(); got != 11 {
		t.Fatalf("Revision() = %d, want 11 after eleven accepted changes", got)
	}
}

func TestStackCapTrimsWeakest(t *testing.T) {
	cfg := testAuraConfig()
	cfg.StackCap = 2
	board := newAuraBoard(t, cfg)
	addAuraSource(t, board, "source-a", 0, 5, "small")
	addAuraSource(t, board, "source-b", 0, 8, "big")
	addAuraSource(t, board, "source-c", 0, 3, "tiny")
	enterAuraEntity(t, board, "entity-a", 0)
	propagateAura(t, board, "source-a", "entity-a", 1)
	second := propagateAura(t, board, "source-b", "entity-a", 1)
	if second.Effects != 2 || second.Trimmed {
		t.Fatalf("second Propagate = %+v, want two effects without trimming", second)
	}
	third := propagateAura(t, board, "source-c", "entity-a", 1)
	if third.Effects != 2 || !third.Trimmed {
		t.Fatalf("third Propagate = %+v, want the weakest effect trimmed away", third)
	}
	coverage := board.Coverage("entity-a")
	if len(coverage) != 2 || coverage[0].SourceID != "source-b" || coverage[1].SourceID != "source-a" {
		t.Fatalf("Coverage(entity-a) = %+v, want source-b ranked before source-a", coverage)
	}
	if got := board.Trimmed("entity-a"); got != 1 {
		t.Fatalf("Trimmed(entity-a) = %d, want 1", got)
	}
	entity, ok := board.Entity("entity-a")
	if !ok || entity.Effects != 2 || entity.Trimmed != 1 {
		t.Fatalf("Entity(entity-a) = %+v/%v, want two effects and one trimmed", entity, ok)
	}
	if got := board.Affected("source-c"); len(got) != 0 {
		t.Fatalf("Affected(source-c) = %+v, want the trimmed effect removed", got)
	}
	if err := board.Retract("source-b", "entity-a"); err != nil {
		t.Fatalf("Retract: %v", err)
	}
	propagateAura(t, board, "source-c", "entity-a", 1)
	coverage = board.Coverage("entity-a")
	if len(coverage) != 2 || coverage[0].SourceID != "source-a" || coverage[1].SourceID != "source-c" {
		t.Fatalf("Coverage(entity-a) after the freed slot = %+v, want source-a and source-c", coverage)
	}
	stats := board.Stats()
	if stats.Trimmed != 1 || stats.Effects != 2 {
		t.Fatalf("Stats() = %+v, want one trimmed effect and two live effects", stats)
	}
}

func TestRetractAndLeaveClearEffects(t *testing.T) {
	board := newAuraBoard(t, testAuraConfig())
	addAuraSource(t, board, "source-a", 0, 10, "haste")
	addAuraSource(t, board, "source-b", 0, 10, "ward")
	enterAuraEntity(t, board, "entity-a", 0)
	propagateAura(t, board, "source-a", "entity-a", 1)
	propagateAura(t, board, "source-b", "entity-a", 1)
	if err := board.Retract("source-a", "entity-a"); err != nil {
		t.Fatalf("Retract: %v", err)
	}
	coverage := board.Coverage("entity-a")
	if len(coverage) != 1 || coverage[0].SourceID != "source-b" {
		t.Fatalf("Coverage(entity-a) = %+v, want only source-b", coverage)
	}
	if got := board.Affected("source-a"); len(got) != 0 {
		t.Fatalf("Affected(source-a) = %+v, want none", got)
	}
	if got := board.SourcesOf("entity-a"); len(got) != 1 || got[0] != "source-b" {
		t.Fatalf("SourcesOf(entity-a) = %+v, want source-b", got)
	}
	if err := board.Retract("source-a", "entity-a"); !errors.Is(err, impl.ErrNotApplied) {
		t.Fatalf("repeated Retract = %v, want ErrNotApplied", err)
	}
	if err := board.Leave("entity-a"); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	if _, ok := board.Entity("entity-a"); ok {
		t.Fatal("Entity(entity-a) was reported after leaving")
	}
	if got := board.Coverage("entity-a"); len(got) != 0 {
		t.Fatalf("Coverage(entity-a) = %+v, want none after leaving", got)
	}
	if got := board.Affected("source-b"); len(got) != 0 {
		t.Fatalf("Affected(source-b) = %+v, want none after leaving", got)
	}
	enterAuraEntity(t, board, "entity-a", 0)
	if got := board.Coverage("entity-a"); len(got) != 0 {
		t.Fatalf("Coverage(entity-a) = %+v, want no implicit effect after re-entering", got)
	}
	propagateAura(t, board, "source-b", "entity-a", 1)
	stats := board.Stats()
	if stats.Entities != 1 || stats.Effects != 1 || stats.Propagated != 3 {
		t.Fatalf("Stats() = %+v, want one entity carrying one effect", stats)
	}
}

func TestAddSourceRejectsInvalidInput(t *testing.T) {
	board := newAuraBoard(t, testAuraConfig())
	if _, err := board.AddSource("", 0, 10, "haste"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddSource with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddSource("source-a", 0, 0, "haste"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddSource with a zero radius = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddSource("source-a", 0, 10, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddSource with an empty effect = %v, want ErrInvalidArgument", err)
	}
	addAuraSource(t, board, "source-a", 0, 10, "haste")
	if _, err := board.AddSource("source-a", 4, 6, "ward"); !errors.Is(err, impl.ErrSourceExists) {
		t.Fatalf("duplicate AddSource = %v, want ErrSourceExists", err)
	}
	stats := board.Stats()
	if stats.Rejected != 4 || stats.Sources != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one source", stats)
	}
}

func TestPropagateRejectsInvalidRequest(t *testing.T) {
	board := newAuraBoard(t, testAuraConfig())
	addAuraSource(t, board, "source-a", 0, 10, "haste")
	enterAuraEntity(t, board, "entity-a", 5)
	if _, err := board.Propagate("", "entity-a", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Propagate with an empty source = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Propagate("source-x", "entity-a", 1); !errors.Is(err, impl.ErrSourceUnknown) {
		t.Fatalf("Propagate from an unknown source = %v, want ErrSourceUnknown", err)
	}
	if _, err := board.Propagate("source-a", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Propagate to an empty entity = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Propagate("source-a", "entity-x", 1); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("Propagate to an unknown entity = %v, want ErrEntityUnknown", err)
	}
	propagateAura(t, board, "source-a", "entity-a", 1)
	stats := board.Stats()
	if stats.Rejected != 4 || stats.Propagated != 1 || stats.Effects != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one propagation", stats)
	}
}

func TestEnterRejectsDuplicateAndUnknown(t *testing.T) {
	board := newAuraBoard(t, testAuraConfig())
	if _, err := board.Enter("", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enter with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	enterAuraEntity(t, board, "entity-a", 0)
	if _, err := board.Enter("entity-a", 5); !errors.Is(err, impl.ErrEntityExists) {
		t.Fatalf("duplicate Enter = %v, want ErrEntityExists", err)
	}
	if err := board.Leave("entity-x"); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("Leave for an unknown entity = %v, want ErrEntityUnknown", err)
	}
	if _, err := board.Move("entity-x", 4); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("Move for an unknown entity = %v, want ErrEntityUnknown", err)
	}
	entity, ok := board.Entity("entity-a")
	if !ok || entity.Position != 0 || entity.Revision != 1 {
		t.Fatalf("Entity(entity-a) = %+v/%v, want position 0 at revision 1", entity, ok)
	}
	stats := board.Stats()
	if stats.Rejected != 4 || stats.Entities != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one entity", stats)
	}
}

func TestSourceAndEntityCapacity(t *testing.T) {
	cfg := testAuraConfig()
	cfg.MaxSources = 2
	cfg.MaxEntities = 3
	board := newAuraBoard(t, cfg)
	addAuraSource(t, board, "source-a", 0, 5, "haste")
	addAuraSource(t, board, "source-b", 10, 5, "ward")
	if _, err := board.AddSource("source-c", 20, 5, "chill"); !errors.Is(err, impl.ErrSourceLimit) {
		t.Fatalf("AddSource beyond the source bound = %v, want ErrSourceLimit", err)
	}
	for index := 0; index < 3; index++ {
		enterAuraEntity(t, board, fmt.Sprintf("entity-%d", index), index)
	}
	if _, err := board.Enter("entity-3", 3); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("Enter beyond the entity bound = %v, want ErrEntityLimit", err)
	}
	stats := board.Stats()
	if stats.Sources != 2 || stats.Entities != 3 || stats.Rejected != 2 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two sources and three entities at revision 5", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testAuraConfig()
	cfg.MaxSources = 6
	cfg.SweepBudget = 2
	board := newAuraBoard(t, cfg)
	for index := 0; index < 5; index++ {
		sourceID := fmt.Sprintf("source-%d", index)
		entityID := fmt.Sprintf("entity-%d", index)
		addAuraSource(t, board, sourceID, index*10, 1, fmt.Sprintf("effect-%d", index))
		enterAuraEntity(t, board, entityID, index*10)
		propagateAura(t, board, sourceID, entityID, 1)
	}
	first, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Retracted != 0 || first.BudgetLeft != 0 || first.Cursor != 2 {
		t.Fatalf("first Sweep = %+v, want two examined sources and cursor 2", first)
	}
	second, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if second.Examined != 2 || second.Cursor != 4 || second.BudgetLeft != 0 {
		t.Fatalf("second Sweep = %+v, want cursor 4", second)
	}
	third, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if third.Examined != 1 || third.Cursor != 0 || third.BudgetLeft != 1 {
		t.Fatalf("third Sweep = %+v, want the last source and a wrapped cursor", third)
	}
	fourth, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if fourth.Examined != 2 || fourth.Cursor != 2 {
		t.Fatalf("fourth Sweep = %+v, want the pass to wrap around", fourth)
	}
	stats := board.Stats()
	if stats.Propagated != 5 || stats.Retracted != 0 || stats.Effects != 5 {
		t.Fatalf("Stats() = %+v, want five live effects", stats)
	}
}

func TestSnapshotRoundTripKeepsAura(t *testing.T) {
	cfg := testAuraConfig()
	board := newAuraBoard(t, cfg)
	addAuraSource(t, board, "source-a", 0, 10, "haste")
	addAuraSource(t, board, "source-b", 5, 4, "ward")
	enterAuraEntity(t, board, "entity-a", 2)
	enterAuraEntity(t, board, "entity-b", 30)
	propagateAura(t, board, "source-a", "entity-a", 1)
	propagateAura(t, board, "source-b", "entity-a", 1)
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewAuraFieldBoard(impl.AuraConfig{
		MaxSources:  2,
		MaxEntities: 2,
		StackCap:    1,
		SweepBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Revision(); got != 6 {
		t.Fatalf("Revision() after restore = %d, want 6", got)
	}
	if got := fresh.Sources(); len(got) != 2 || got[0].SourceID != "source-a" || got[1].SourceID != "source-b" {
		t.Fatalf("Sources() after restore = %+v, want both sources in order", got)
	}
	source, ok := fresh.Source("source-a")
	if !ok || source.Center != 0 || source.Radius != 10 || source.Effect != "haste" || source.Generation != 1 || source.Covered != 1 {
		t.Fatalf("Source(source-a) after restore = %+v/%v, want the stored source", source, ok)
	}
	entity, ok := fresh.Entity("entity-a")
	if !ok || entity.Position != 2 || entity.Effects != 2 || entity.Trimmed != 0 {
		t.Fatalf("Entity(entity-a) after restore = %+v/%v, want two effects", entity, ok)
	}
	coverage := fresh.Coverage("entity-a")
	if len(coverage) != 2 || coverage[0].SourceID != "source-a" || coverage[1].SourceID != "source-b" {
		t.Fatalf("Coverage(entity-a) after restore = %+v, want both effects ranked by radius", coverage)
	}
	if got := fresh.Affected("source-a"); len(got) != 1 || got[0] != "entity-a" {
		t.Fatalf("Affected(source-a) after restore = %+v, want entity-a", got)
	}
	entered := enterAuraEntity(t, fresh, "entity-c", 1)
	if entered.Effects != 0 || entered.Revision != 7 {
		t.Fatalf("Enter(entity-c) after restore = %+v, want an empty stack at revision 7", entered)
	}
	extra := propagateAura(t, fresh, "source-a", "entity-c", 1)
	if extra.Effects != 1 || extra.SourceGen != 1 || extra.Revision != 8 {
		t.Fatalf("Propagate after restore = %+v, want one effect at revision 8", extra)
	}
	stats := fresh.Stats()
	if stats.Sources != 2 || stats.Entities != 3 || stats.Effects != 3 || stats.Propagated != 3 || stats.Retracted != 0 {
		t.Fatalf("Stats() after restore = %+v, want three live effects", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newAuraBoard(t, testAuraConfig())
	addAuraSource(t, board, "source-a", 0, 10, "haste")
	enterAuraEntity(t, board, "entity-a", 5)
	propagateAura(t, board, "source-a", "entity-a", 1)
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-aura-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if got := board.Coverage("entity-a"); len(got) != 1 || got[0].SourceID != "source-a" {
			t.Fatalf("Coverage(entity-a) after rejected payload %d = %+v, want the live effect", index, got)
		}
		if got := board.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", index, got)
		}
		if got := board.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", index, got)
		}
	}
	if _, err := board.Propagate("source-a", "entity-a", 1); !errors.Is(err, impl.ErrAlreadyApplied) {
		t.Fatalf("Propagate after rejected payloads = %v, want ErrAlreadyApplied", err)
	}
	enterAuraEntity(t, board, "entity-b", 4)
	propagateAura(t, board, "source-a", "entity-b", 1)
	stats := board.Stats()
	if stats.Sources != 1 || stats.Entities != 2 || stats.Effects != 2 || stats.Propagated != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live records untouched", stats)
	}
}

func TestParallelSourcesPropagateIndependently(t *testing.T) {
	cfg := testAuraConfig()
	cfg.MaxSources = 6
	cfg.MaxEntities = 6
	board := newAuraBoard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			sourceID := fmt.Sprintf("source-%d", position)
			entityID := fmt.Sprintf("entity-%d", position)
			if _, err := board.AddSource(sourceID, position*10, 5, fmt.Sprintf("effect-%d", position)); err != nil {
				failures <- fmt.Errorf("AddSource(%s): %w", sourceID, err)
				return
			}
			if _, err := board.Enter(entityID, position*10); err != nil {
				failures <- fmt.Errorf("Enter(%s): %w", entityID, err)
				return
			}
			if _, err := board.Propagate(sourceID, entityID, 1); err != nil {
				failures <- fmt.Errorf("Propagate(%s, %s): %w", sourceID, entityID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel source: %v", err)
	}
	for index := 0; index < 6; index++ {
		sourceID := fmt.Sprintf("source-%d", index)
		entityID := fmt.Sprintf("entity-%d", index)
		coverage := board.Coverage(entityID)
		if len(coverage) != 1 || coverage[0].SourceID != sourceID {
			t.Fatalf("Coverage(%s) = %+v, want the source-%d effect", entityID, coverage, index)
		}
		if got := board.Affected(sourceID); len(got) != 1 || got[0] != entityID {
			t.Fatalf("Affected(%s) = %+v, want %s", sourceID, got, entityID)
		}
	}
	stats := board.Stats()
	if stats.Sources != 6 || stats.Entities != 6 || stats.Effects != 6 || stats.Propagated != 6 || stats.Rejected != 0 || stats.Revision != 18 {
		t.Fatalf("Stats() = %+v, want six independent effects at revision 18", stats)
	}
}
