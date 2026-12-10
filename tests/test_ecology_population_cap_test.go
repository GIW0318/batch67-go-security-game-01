package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-ecology-population-cap"
)

func testEcoConfig() impl.EcoConfig {
	return impl.EcoConfig{
		MaxSpecies:   8,
		Growth:       5,
		SettleBudget: 2,
	}
}

func newEcologyBoard(t *testing.T, cfg impl.EcoConfig) *impl.EcologyBoard {
	t.Helper()
	return impl.NewEcologyBoard(cfg)
}

func addEcoSpecies(t *testing.T, board *impl.EcologyBoard, speciesID string, capacity int) impl.SpeciesView {
	t.Helper()
	view, err := board.AddSpecies(speciesID, capacity)
	if err != nil {
		t.Fatalf("AddSpecies(%s, %d): %v", speciesID, capacity, err)
	}
	return view
}

func breedEcoSpecies(t *testing.T, board *impl.EcologyBoard, speciesID string, count int) impl.SpeciesView {
	t.Helper()
	current, ok := board.Species(speciesID)
	if !ok {
		t.Fatalf("Species(%s) is not registered", speciesID)
	}
	view, err := board.Breed(speciesID, count, current.Generation)
	if err != nil {
		t.Fatalf("Breed(%s, %d, %d): %v", speciesID, count, current.Generation, err)
	}
	return view
}

func predateEcoSpecies(t *testing.T, board *impl.EcologyBoard, predatorID, preyID string, count int) impl.PredationReport {
	t.Helper()
	predator, ok := board.Species(predatorID)
	if !ok {
		t.Fatalf("Species(%s) is not registered", predatorID)
	}
	report, err := board.Predate(predatorID, preyID, count, predator.Generation)
	if err != nil {
		t.Fatalf("Predate(%s, %s, %d, %d): %v", predatorID, preyID, count, predator.Generation, err)
	}
	return report
}

func bindEcoSpecies(t *testing.T, board *impl.EcologyBoard, predatorID, preyID string) {
	t.Helper()
	if err := board.Bind(predatorID, preyID); err != nil {
		t.Fatalf("Bind(%s, %s): %v", predatorID, preyID, err)
	}
}

func advanceEco(t *testing.T, board *impl.EcologyBoard) impl.AdvanceReport {
	t.Helper()
	report, err := board.Advance()
	if err != nil {
		t.Fatalf("Advance: %v", err)
	}
	return report
}

func TestNewEcologyBoardStartsEmpty(t *testing.T) {
	cfg := testEcoConfig()
	board := newEcologyBoard(t, cfg)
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
	if stats.Species != 0 || stats.Population != 0 || stats.Relations != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	if _, ok := board.Species("wolf"); ok {
		t.Fatal("Species reported a species that was never registered")
	}
	if got := board.SpeciesList(); len(got) != 0 {
		t.Fatalf("SpeciesList() = %+v, want none", got)
	}
	if _, ok := board.Population("wolf"); ok {
		t.Fatal("Population reported a species that was never registered")
	}
	if _, ok := board.Capacity("wolf"); ok {
		t.Fatal("Capacity reported a species that was never registered")
	}
	if board.Extinct("wolf") {
		t.Fatal("Extinct(wolf) = true, want false for an unregistered species")
	}
	if board.Relation("wolf", "deer") {
		t.Fatal("Relation reported a relation that was never bound")
	}
	if got := board.Diet("wolf"); len(got) != 0 {
		t.Fatalf("Diet(wolf) = %+v, want none", got)
	}
	if got := board.Predators("deer"); len(got) != 0 {
		t.Fatalf("Predators(deer) = %+v, want none", got)
	}
	if got := board.Relations(); len(got) != 0 {
		t.Fatalf("Relations() = %+v, want none", got)
	}
	if got := board.TotalPopulation(); got != 0 {
		t.Fatalf("TotalPopulation() = %d, want 0", got)
	}
	view := addEcoSpecies(t, board, "wolf", 20)
	if view.SpeciesID != "wolf" || view.Population != 0 || view.Capacity != 20 || view.Extinct || view.Generation != 1 || view.Revision != 1 {
		t.Fatalf("AddSpecies = %+v, want a living empty first generation species at revision 1", view)
	}
	if got := board.SpeciesList(); len(got) != 1 || got[0].SpeciesID != "wolf" {
		t.Fatalf("SpeciesList() = %+v, want wolf", got)
	}
	if population, ok := board.Population("wolf"); !ok || population != 0 {
		t.Fatalf("Population(wolf) = %d/%v, want 0", population, ok)
	}
	if capacity, ok := board.Capacity("wolf"); !ok || capacity != 20 {
		t.Fatalf("Capacity(wolf) = %d/%v, want 20", capacity, ok)
	}
	if board.Extinct("wolf") {
		t.Fatal("Extinct(wolf) = true, want a living species with population 0")
	}
	stats = board.Stats()
	if stats.Species != 1 || stats.Population != 0 || stats.Extinct != 0 || stats.Relations != 0 || stats.Revision != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one living species at chain generation 2", stats)
	}
}

func TestConfigureEcologyBounds(t *testing.T) {
	cfg := testEcoConfig()
	board := newEcologyBoard(t, cfg)
	wider := cfg
	wider.MaxSpecies = 12
	wider.Growth = 6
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
		t.Fatalf("Revision() = %d, want 0 because configuration is not a settlement", got)
	}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted configurations", got)
	}
	narrow := wider
	narrow.MaxSpecies = 1
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure with a narrower species bound: %v", err)
	}
	if got := board.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	addEcoSpecies(t, board, "wolf", 20)
	if _, err := board.AddSpecies("deer", 20); !errors.Is(err, impl.ErrSpeciesLimit) {
		t.Fatalf("AddSpecies beyond the narrowed bound = %v, want ErrSpeciesLimit", err)
	}
}

func TestConfigureRejectsInvalidEcologyBounds(t *testing.T) {
	cfg := testEcoConfig()
	board := newEcologyBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.EcoConfig
	}{
		{"zero species", impl.EcoConfig{MaxSpecies: 0, Growth: 5, SettleBudget: 2}},
		{"negative species", impl.EcoConfig{MaxSpecies: -1, Growth: 5, SettleBudget: 2}},
		{"zero growth", impl.EcoConfig{MaxSpecies: 8, Growth: 0, SettleBudget: 2}},
		{"negative growth", impl.EcoConfig{MaxSpecies: 8, Growth: -3, SettleBudget: 2}},
		{"zero budget", impl.EcoConfig{MaxSpecies: 8, Growth: 5, SettleBudget: 0}},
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

func TestBreedRaisesPopulation(t *testing.T) {
	board := newEcologyBoard(t, testEcoConfig())
	addEcoSpecies(t, board, "deer", 50)
	first := breedEcoSpecies(t, board, "deer", 10)
	if first.Population != 10 || first.Capacity != 50 || first.Extinct || first.Generation != 2 || first.Revision != 2 {
		t.Fatalf("first Breed = %+v, want population 10 at species generation 2", first)
	}
	second := breedEcoSpecies(t, board, "deer", 5)
	if second.Population != 15 || second.Generation != 3 || second.Revision != 3 {
		t.Fatalf("second Breed = %+v, want population 15 at species generation 3", second)
	}
	if population, ok := board.Population("deer"); !ok || population != 15 {
		t.Fatalf("Population(deer) = %d/%v, want 15", population, ok)
	}
	stats := board.Stats()
	if stats.Species != 1 || stats.Population != 15 || stats.Births != 15 || stats.Rejected != 0 || stats.Revision != 3 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want 15 births at revision 3", stats)
	}
	if got := board.TotalPopulation(); got != 15 {
		t.Fatalf("TotalPopulation() = %d, want 15", got)
	}
}

func TestPredateTransfersPopulation(t *testing.T) {
	board := newEcologyBoard(t, testEcoConfig())
	addEcoSpecies(t, board, "wolf", 20)
	addEcoSpecies(t, board, "deer", 50)
	bindEcoSpecies(t, board, "wolf", "deer")
	breedEcoSpecies(t, board, "deer", 10)
	report := predateEcoSpecies(t, board, "wolf", "deer", 4)
	if report.PredatorID != "wolf" || report.PreyID != "deer" || report.Taken != 4 || report.PredatorPopulation != 4 || report.PreyPopulation != 6 {
		t.Fatalf("Predate = %+v, want four taken leaving wolf 4 and deer 6", report)
	}
	if report.PredatorGeneration != 2 || report.PreyGeneration != 3 || report.Revision != 5 {
		t.Fatalf("Predate generations = %+v, want wolf generation 2 and deer generation 3 at revision 5", report)
	}
	if got := board.Diet("wolf"); len(got) != 1 || got[0] != "deer" {
		t.Fatalf("Diet(wolf) = %+v, want deer", got)
	}
	if got := board.Predators("deer"); len(got) != 1 || got[0] != "wolf" {
		t.Fatalf("Predators(deer) = %+v, want wolf", got)
	}
	if !board.Relation("wolf", "deer") {
		t.Fatal("Relation(wolf, deer) = false, want true")
	}
	stats := board.Stats()
	if stats.Predations != 4 || stats.Population != 10 || stats.Relations != 1 {
		t.Fatalf("Stats() = %+v, want four predations and ten animals", stats)
	}
	empty := predateEcoSpecies(t, board, "wolf", "deer", 6)
	if empty.PreyPopulation != 0 || empty.PredatorPopulation != 10 {
		t.Fatalf("Predate to extinction = %+v, want deer 0 and wolf 10", empty)
	}
	if !board.Extinct("deer") {
		t.Fatal("Extinct(deer) = false, want the prey to be extinct")
	}
	stats = board.Stats()
	if stats.Extinct != 1 || stats.Population != 10 || stats.Predations != 10 {
		t.Fatalf("Stats() = %+v, want one extinct species and ten predations", stats)
	}
}

func TestAdvanceRaisesPopulationWithinBudget(t *testing.T) {
	board := newEcologyBoard(t, testEcoConfig())
	for _, speciesID := range []string{"alpha", "bravo", "charlie"} {
		addEcoSpecies(t, board, speciesID, 100)
	}
	first := advanceEco(t, board)
	if first.Examined != 2 || first.Grown != 2 || first.Births != 10 || first.BudgetLeft != 0 || first.Cursor != 2 {
		t.Fatalf("first Advance = %+v, want two grown species ending at cursor 2", first)
	}
	if first.Generation != 5 || first.Revision != 4 {
		t.Fatalf("first Advance = %+v, want chain generation 5 at revision 4", first)
	}
	second := advanceEco(t, board)
	if second.Examined != 2 || second.Births != 10 || second.Cursor != 1 || second.Generation != 6 || second.Revision != 5 {
		t.Fatalf("second Advance = %+v, want the wrapped pass to end at cursor 1", second)
	}
	third := advanceEco(t, board)
	if third.Examined != 2 || third.Births != 10 || third.Cursor != 0 || third.Generation != 7 || third.Revision != 6 {
		t.Fatalf("third Advance = %+v, want the pass to wrap back to cursor 0", third)
	}
	for _, speciesID := range []string{"alpha", "bravo", "charlie"} {
		if population, _ := board.Population(speciesID); population != 10 {
			t.Fatalf("Population(%s) = %d, want 10 after two settled rounds", speciesID, population)
		}
	}
	stats := board.Stats()
	if stats.Births != 30 || stats.Population != 30 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want 30 births", stats)
	}
	if got := board.TotalPopulation(); got != 30 {
		t.Fatalf("TotalPopulation() = %d, want 30", got)
	}
}

func TestSpeciesAndRelationsAreOrdered(t *testing.T) {
	board := newEcologyBoard(t, testEcoConfig())
	addEcoSpecies(t, board, "wolf", 20)
	addEcoSpecies(t, board, "deer", 50)
	addEcoSpecies(t, board, "hare", 80)
	bindEcoSpecies(t, board, "wolf", "deer")
	bindEcoSpecies(t, board, "wolf", "hare")
	bindEcoSpecies(t, board, "deer", "hare")
	list := board.SpeciesList()
	if len(list) != 3 || list[0].SpeciesID != "deer" || list[1].SpeciesID != "hare" || list[2].SpeciesID != "wolf" {
		t.Fatalf("SpeciesList() = %+v, want deer, hare, wolf", list)
	}
	if got := board.Diet("wolf"); len(got) != 2 || got[0] != "deer" || got[1] != "hare" {
		t.Fatalf("Diet(wolf) = %+v, want deer and hare", got)
	}
	if got := board.Predators("hare"); len(got) != 2 || got[0] != "deer" || got[1] != "wolf" {
		t.Fatalf("Predators(hare) = %+v, want deer and wolf", got)
	}
	relations := board.Relations()
	if len(relations) != 3 || relations[0].PredatorID != "deer" || relations[0].PreyID != "hare" || relations[1].PredatorID != "wolf" || relations[1].PreyID != "deer" || relations[2].PreyID != "hare" {
		t.Fatalf("Relations() = %+v, want the three edges in predator then prey order", relations)
	}
	if !board.Relation("wolf", "deer") {
		t.Fatal("Relation(wolf, deer) = false, want true")
	}
	if board.Relation("deer", "wolf") {
		t.Fatal("Relation(deer, wolf) = true, want the reverse edge to be absent")
	}
	if err := board.Unbind("wolf", "hare"); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if got := board.Diet("wolf"); len(got) != 1 || got[0] != "deer" {
		t.Fatalf("Diet(wolf) = %+v, want deer only after the unbind", got)
	}
	stats := board.Stats()
	if stats.Relations != 2 || stats.Species != 3 {
		t.Fatalf("Stats() = %+v, want two relations among three species", stats)
	}
}

func TestAddSpeciesRejectsInvalidInput(t *testing.T) {
	board := newEcologyBoard(t, testEcoConfig())
	if _, err := board.AddSpecies("", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddSpecies with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddSpecies("species-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddSpecies with zero capacity = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddSpecies("species-a", -4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddSpecies with negative capacity = %v, want ErrInvalidArgument", err)
	}
	addEcoSpecies(t, board, "species-a", 10)
	if _, err := board.AddSpecies("species-a", 20); !errors.Is(err, impl.ErrSpeciesExists) {
		t.Fatalf("duplicate AddSpecies = %v, want ErrSpeciesExists", err)
	}
	stats := board.Stats()
	if stats.Rejected != 4 || stats.Species != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one species", stats)
	}
}

func TestSettlementsRejectInvalidInput(t *testing.T) {
	board := newEcologyBoard(t, testEcoConfig())
	addEcoSpecies(t, board, "wolf", 20)
	addEcoSpecies(t, board, "deer", 50)
	bindEcoSpecies(t, board, "wolf", "deer")
	breedEcoSpecies(t, board, "deer", 10)
	if _, err := board.Breed("", 1, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Breed with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Breed("deer", 0, 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Breed with zero members = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Breed("deer", -2, 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Breed with negative members = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Breed("ghost", 1, 2); !errors.Is(err, impl.ErrSpeciesUnknown) {
		t.Fatalf("Breed for an unknown species = %v, want ErrSpeciesUnknown", err)
	}
	if _, err := board.Breed("deer", 45, 2); !errors.Is(err, impl.ErrCapacityFull) {
		t.Fatalf("Breed beyond the species capacity = %v, want ErrCapacityFull", err)
	}
	if _, err := board.Predate("wolf", "ghost", 1, 1); !errors.Is(err, impl.ErrSpeciesUnknown) {
		t.Fatalf("Predate on an unknown prey = %v, want ErrSpeciesUnknown", err)
	}
	if _, err := board.Predate("wolf", "deer", 0, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Predate with zero members = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Predate("deer", "wolf", 1, 2); !errors.Is(err, impl.ErrNoRelation) {
		t.Fatalf("Predate without a registered relation = %v, want ErrNoRelation", err)
	}
	if _, err := board.Predate("wolf", "deer", 11, 1); !errors.Is(err, impl.ErrPreyShort) {
		t.Fatalf("Predate beyond the prey population = %v, want ErrPreyShort", err)
	}
	if err := board.Bind("wolf", "wolf"); !errors.Is(err, impl.ErrSelfPredation) {
		t.Fatalf("Bind of a self relation = %v, want ErrSelfPredation", err)
	}
	if err := board.Bind("wolf", "deer"); !errors.Is(err, impl.ErrRelationExists) {
		t.Fatalf("duplicate Bind = %v, want ErrRelationExists", err)
	}
	if err := board.Unbind("wolf", "ghost"); !errors.Is(err, impl.ErrSpeciesUnknown) {
		t.Fatalf("Unbind with an unknown prey = %v, want ErrSpeciesUnknown", err)
	}
	stats := board.Stats()
	if stats.Rejected != 12 || stats.Species != 2 || stats.Population != 10 || stats.Relations != 1 {
		t.Fatalf("Stats() = %+v, want twelve rejections with the records untouched", stats)
	}
}

func TestExtinctSpeciesRejectsSettlements(t *testing.T) {
	board := newEcologyBoard(t, testEcoConfig())
	addEcoSpecies(t, board, "wolf", 20)
	addEcoSpecies(t, board, "deer", 10)
	bindEcoSpecies(t, board, "wolf", "deer")
	breedEcoSpecies(t, board, "deer", 5)
	predateEcoSpecies(t, board, "wolf", "deer", 5)
	if !board.Extinct("deer") {
		t.Fatal("Extinct(deer) = false, want the last prey to be gone")
	}
	if population, _ := board.Population("deer"); population != 0 {
		t.Fatalf("Population(deer) = %d, want 0", population)
	}
	if _, err := board.Breed("deer", 1, 3); !errors.Is(err, impl.ErrSpeciesExtinct) {
		t.Fatalf("Breed on an extinct species = %v, want ErrSpeciesExtinct", err)
	}
	if _, err := board.Predate("wolf", "deer", 1, 2); !errors.Is(err, impl.ErrSpeciesExtinct) {
		t.Fatalf("Predate on an extinct prey = %v, want ErrSpeciesExtinct", err)
	}
	stats := board.Stats()
	if stats.Rejected != 2 || stats.Extinct != 1 || stats.Population != 5 {
		t.Fatalf("Stats() = %+v, want two rejections and one extinct species", stats)
	}
}

func TestSpeciesAndPopulationCapacity(t *testing.T) {
	cfg := testEcoConfig()
	cfg.MaxSpecies = 3
	board := newEcologyBoard(t, cfg)
	for _, speciesID := range []string{"alpha", "bravo", "charlie"} {
		addEcoSpecies(t, board, speciesID, 5)
	}
	if _, err := board.AddSpecies("delta", 5); !errors.Is(err, impl.ErrSpeciesLimit) {
		t.Fatalf("AddSpecies beyond the species bound = %v, want ErrSpeciesLimit", err)
	}
	breedEcoSpecies(t, board, "alpha", 5)
	if _, err := board.Breed("alpha", 1, 2); !errors.Is(err, impl.ErrCapacityFull) {
		t.Fatalf("Breed at the population capacity = %v, want ErrCapacityFull", err)
	}
	stats := board.Stats()
	if stats.Species != 3 || stats.Population != 5 || stats.Rejected != 2 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want three species and one rejection", stats)
	}
}

func TestAdvanceStaysWithinBudget(t *testing.T) {
	cfg := testEcoConfig()
	cfg.SettleBudget = 2
	board := newEcologyBoard(t, cfg)
	for index := 0; index < 5; index++ {
		addEcoSpecies(t, board, fmt.Sprintf("species-%d", index), 20)
	}
	first := advanceEco(t, board)
	if first.Examined != 2 || first.Grown != 2 || first.Births != 10 || first.Cursor != 2 || first.BudgetLeft != 0 {
		t.Fatalf("first Advance = %+v, want two examined species at cursor 2", first)
	}
	if first.Generation != 7 || first.Revision != 6 {
		t.Fatalf("first Advance = %+v, want chain generation 7 at revision 6", first)
	}
	second := advanceEco(t, board)
	if second.Examined != 2 || second.Cursor != 4 || second.Births != 10 || second.Generation != 8 || second.Revision != 7 {
		t.Fatalf("second Advance = %+v, want cursor 4", second)
	}
	third := advanceEco(t, board)
	if third.Examined != 1 || third.Cursor != 0 || third.BudgetLeft != 1 || third.Births != 5 || third.Generation != 9 || third.Revision != 8 {
		t.Fatalf("third Advance = %+v, want the last species and a wrapped cursor", third)
	}
	fourth := advanceEco(t, board)
	if fourth.Examined != 2 || fourth.Cursor != 2 || fourth.Births != 10 {
		t.Fatalf("fourth Advance = %+v, want the round to wrap around", fourth)
	}
	if got := board.TotalPopulation(); got != 35 {
		t.Fatalf("TotalPopulation() = %d, want 35", got)
	}
	stats := board.Stats()
	if stats.Births != 35 || stats.Population != 35 {
		t.Fatalf("Stats() = %+v, want 35 births", stats)
	}
}

func TestSnapshotRoundTripKeepsPopulations(t *testing.T) {
	cfg := testEcoConfig()
	board := newEcologyBoard(t, cfg)
	addEcoSpecies(t, board, "wolf", 20)
	addEcoSpecies(t, board, "deer", 50)
	bindEcoSpecies(t, board, "wolf", "deer")
	breedEcoSpecies(t, board, "deer", 10)
	predateEcoSpecies(t, board, "wolf", "deer", 4)
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewEcologyBoard(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the live bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after restore = %d, want 5", got)
	}
	list := fresh.SpeciesList()
	if len(list) != 2 || list[0].SpeciesID != "deer" || list[1].SpeciesID != "wolf" {
		t.Fatalf("SpeciesList() after restore = %+v, want deer and wolf", list)
	}
	deer, ok := fresh.Species("deer")
	if !ok || deer.Population != 6 || deer.Capacity != 50 || deer.Extinct || deer.Generation != 3 {
		t.Fatalf("Species(deer) after restore = %+v/%v, want population 6 at species generation 3", deer, ok)
	}
	wolf, ok := fresh.Species("wolf")
	if !ok || wolf.Population != 4 || wolf.Capacity != 20 || wolf.Extinct || wolf.Generation != 2 {
		t.Fatalf("Species(wolf) after restore = %+v/%v, want population 4 at species generation 2", wolf, ok)
	}
	if got := fresh.TotalPopulation(); got != 10 {
		t.Fatalf("TotalPopulation() after restore = %d, want 10", got)
	}
	grown := breedEcoSpecies(t, fresh, "deer", 4)
	if grown.Population != 10 || grown.Generation != 4 || grown.Revision != 6 {
		t.Fatalf("Breed after restore = %+v, want population 10 at revision 6", grown)
	}
	stats := fresh.Stats()
	if stats.Species != 2 || stats.Population != 14 || stats.Births != 14 || stats.Predations != 4 {
		t.Fatalf("Stats() after restore = %+v, want two species and fourteen animals", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newEcologyBoard(t, testEcoConfig())
	addEcoSpecies(t, board, "wolf", 20)
	addEcoSpecies(t, board, "deer", 50)
	bindEcoSpecies(t, board, "wolf", "deer")
	breedEcoSpecies(t, board, "deer", 5)
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-ecology-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if population, ok := board.Population("deer"); !ok || population != 5 {
			t.Fatalf("Population(deer) after rejected payload %d = %d/%v, want 5", index, population, ok)
		}
		if population, ok := board.Population("wolf"); !ok || population != 0 {
			t.Fatalf("Population(wolf) after rejected payload %d = %d/%v, want 0", index, population, ok)
		}
		if got := board.Revision(); got != 4 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 4", index, got)
		}
		if got := board.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", index, got)
		}
	}
	grown := breedEcoSpecies(t, board, "deer", 5)
	if grown.Population != 10 || grown.Generation != 3 || grown.Revision != 5 {
		t.Fatalf("Breed after rejected payloads = %+v, want population 10 at revision 5", grown)
	}
	stats := board.Stats()
	if stats.Species != 2 || stats.Population != 10 || stats.Births != 10 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live records untouched", stats)
	}
}

func TestParallelSpeciesSettleIndependently(t *testing.T) {
	cfg := testEcoConfig()
	cfg.MaxSpecies = 6
	board := newEcologyBoard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			speciesID := fmt.Sprintf("species-%d", position)
			if _, err := board.AddSpecies(speciesID, 20); err != nil {
				failures <- fmt.Errorf("AddSpecies(%s): %w", speciesID, err)
				return
			}
			if _, err := board.Breed(speciesID, 5, 1); err != nil {
				failures <- fmt.Errorf("Breed(%s): %w", speciesID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel species: %v", err)
	}
	for index := 0; index < 6; index++ {
		speciesID := fmt.Sprintf("species-%d", index)
		view, ok := board.Species(speciesID)
		if !ok || view.Population != 5 || view.Generation != 2 || view.Extinct {
			t.Fatalf("Species(%s) = %+v/%v, want population 5 at species generation 2", speciesID, view, ok)
		}
	}
	stats := board.Stats()
	if stats.Species != 6 || stats.Population != 30 || stats.Births != 30 || stats.Rejected != 0 || stats.Revision != 12 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent species at revision 12", stats)
	}
}
