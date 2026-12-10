package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-siege-engine-crew"
)

func testSiegeConfig() impl.SiegeConfig {
	return impl.SiegeConfig{
		MaxEngines:  8,
		MaxCrew:     4,
		EvictBudget: 4,
	}
}

func newWorkshop(t *testing.T, cfg impl.SiegeConfig) *impl.SiegeWorkshop {
	t.Helper()
	return impl.NewSiegeWorkshop(cfg)
}

func addEngine(t *testing.T, workshop *impl.SiegeWorkshop, engineID string, crewRequired, loadCapacity int) impl.Engine {
	t.Helper()
	engine, err := workshop.AddEngine(engineID, crewRequired, loadCapacity)
	if err != nil {
		t.Fatalf("AddEngine(%s, %d, %d): %v", engineID, crewRequired, loadCapacity, err)
	}
	return engine
}

func assignCrew(t *testing.T, workshop *impl.SiegeWorkshop, engineID, playerID string) impl.CrewMember {
	t.Helper()
	member, err := workshop.AssignCrew(engineID, playerID)
	if err != nil {
		t.Fatalf("AssignCrew(%s, %s): %v", engineID, playerID, err)
	}
	return member
}

func loadEngine(t *testing.T, workshop *impl.SiegeWorkshop, engineID string, amount int) impl.Engine {
	t.Helper()
	engine, err := workshop.Load(engineID, amount)
	if err != nil {
		t.Fatalf("Load(%s, %d): %v", engineID, amount, err)
	}
	return engine
}

func TestNewWorkshopStartsEmpty(t *testing.T) {
	cfg := testSiegeConfig()
	workshop := newWorkshop(t, cfg)
	if got := workshop.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := workshop.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh workshop", got)
	}
	if got := workshop.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh workshop", got)
	}
	if got := workshop.EvictPending(); got != 0 {
		t.Fatalf("EvictPending() = %d, want 0", got)
	}
	if got := workshop.Engines(); len(got) != 0 {
		t.Fatalf("Engines() = %+v, want no engines", got)
	}
	if got := workshop.Crew("engine-a"); len(got) != 0 {
		t.Fatalf("Crew(engine-a) = %+v, want no crew", got)
	}
	if got := workshop.CrewCount("engine-a"); got != 0 {
		t.Fatalf("CrewCount(engine-a) = %d, want 0", got)
	}
	if got := workshop.EnginesInState(impl.EngineIdle); len(got) != 0 {
		t.Fatalf("EnginesInState(idle) = %+v, want no engines", got)
	}
	if _, ok := workshop.Engine("engine-a"); ok {
		t.Fatal("Engine reported an engine that was never registered")
	}
	if engineID, ok := workshop.PlayerAssignment("player-a"); ok || engineID != "" {
		t.Fatalf("PlayerAssignment(player-a) = %q/%v, want no assignment", engineID, ok)
	}
	stats := workshop.Stats()
	if stats.Engines != 0 || stats.Crew != 0 || stats.Assigned != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty workshop at generation 1", stats)
	}
	engine := addEngine(t, workshop, "engine-a", 2, 10)
	if engine.EngineID != "engine-a" || engine.CrewRequired != 2 || engine.LoadCapacity != 10 || engine.Load != 0 || engine.Integrity != impl.EngineMaxIntegrity || engine.CrewCount != 0 || engine.State != impl.EngineIdle || engine.Generation != 1 {
		t.Fatalf("AddEngine = %+v, want a fresh engine at generation 1", engine)
	}
	if got := workshop.Revision(); got != 1 {
		t.Fatalf("Revision() after AddEngine = %d, want 1", got)
	}
	stored, ok := workshop.Engine("engine-a")
	if !ok || stored.CrewRequired != 2 || stored.LoadCapacity != 10 || stored.CrewCount != 0 {
		t.Fatalf("Engine(engine-a) = %+v/%v, want the registered engine", stored, ok)
	}
	stats = workshop.Stats()
	if stats.Engines != 1 || stats.Generation != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one engine at revision 1", stats)
	}
}

func TestConfigureAppliesBoundsAndKeepsOverLimitCrew(t *testing.T) {
	workshop := newWorkshop(t, testSiegeConfig())
	addEngine(t, workshop, "engine-a", 2, 10)
	assignCrew(t, workshop, "engine-a", "player-1")
	assignCrew(t, workshop, "engine-a", "player-2")
	assignCrew(t, workshop, "engine-a", "player-3")
	tight := impl.SiegeConfig{MaxEngines: 8, MaxCrew: 2, EvictBudget: 4}
	if err := workshop.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := workshop.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := workshop.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := workshop.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	engine, ok := workshop.Engine("engine-a")
	if !ok || engine.CrewCount != 3 {
		t.Fatalf("Engine(engine-a) after shrinking = %+v/%v, want the three crew preserved", engine, ok)
	}
	if _, err := workshop.AssignCrew("engine-a", "player-4"); !errors.Is(err, impl.ErrCrewLimit) {
		t.Fatalf("AssignCrew beyond the narrowed bound = %v, want ErrCrewLimit", err)
	}
	if err := workshop.ReleaseCrew("engine-a", "player-3"); err != nil {
		t.Fatalf("ReleaseCrew: %v", err)
	}
	member := assignCrew(t, workshop, "engine-a", "player-4")
	if member.PlayerID != "player-4" || member.Slot != 3 {
		t.Fatalf("AssignCrew after freeing a slot = %+v, want slot 3", member)
	}
	engine, ok = workshop.Engine("engine-a")
	if !ok || engine.CrewCount != 3 || engine.State != impl.EngineIdle {
		t.Fatalf("Engine(engine-a) = %+v/%v, want three crew and an intact engine", engine, ok)
	}
	stats := workshop.Stats()
	if stats.Engines != 1 || stats.Crew != 3 || stats.Assigned != 4 || stats.Released != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want four assignments and one release", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testSiegeConfig()
	workshop := newWorkshop(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SiegeConfig
	}{
		{"zero engines", impl.SiegeConfig{MaxEngines: 0, MaxCrew: 2, EvictBudget: 2}},
		{"negative crew", impl.SiegeConfig{MaxEngines: 2, MaxCrew: -1, EvictBudget: 2}},
		{"zero evict budget", impl.SiegeConfig{MaxEngines: 2, MaxCrew: 2, EvictBudget: 0}},
		{"negative evict budget", impl.SiegeConfig{MaxEngines: 2, MaxCrew: 2, EvictBudget: -3}},
	}
	for _, testCase := range cases {
		if err := workshop.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := workshop.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := workshop.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := workshop.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.EvictBudget = 8
	if err := workshop.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := workshop.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := workshop.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	stats := workshop.Stats()
	if stats.Rejected != 4 {
		t.Fatalf("Stats().Rejected = %d, want four rejected configurations", stats.Rejected)
	}
}

func TestAddEnginesAndAssignCrew(t *testing.T) {
	workshop := newWorkshop(t, testSiegeConfig())
	first := addEngine(t, workshop, "engine-1", 2, 10)
	second := addEngine(t, workshop, "engine-2", 1, 5)
	if first.Generation != 1 || second.Generation != 1 {
		t.Fatalf("engine generations = %d/%d, want both at generation 1", first.Generation, second.Generation)
	}
	one := assignCrew(t, workshop, "engine-1", "player-1")
	two := assignCrew(t, workshop, "engine-1", "player-2")
	three := assignCrew(t, workshop, "engine-2", "player-3")
	if one.EngineID != "engine-1" || one.PlayerID != "player-1" || one.Slot != 1 {
		t.Fatalf("first AssignCrew = %+v, want player-1 in slot 1", one)
	}
	if two.Slot != 2 || three.EngineID != "engine-2" || three.Slot != 1 {
		t.Fatalf("AssignCrew = %+v and %+v, want slot 2 and slot 1", two, three)
	}
	engines := workshop.Engines()
	if len(engines) != 2 || engines[0].EngineID != "engine-1" || engines[1].EngineID != "engine-2" {
		t.Fatalf("Engines() = %+v, want ascending identifiers", engines)
	}
	if got := engines[0].CrewCount; got != 2 {
		t.Fatalf("Engine(engine-1).CrewCount = %d, want 2", got)
	}
	if got := workshop.CrewCount("engine-1"); got != 2 {
		t.Fatalf("CrewCount(engine-1) = %d, want 2", got)
	}
	if got := workshop.EnginesInState(impl.EngineIdle); len(got) != 2 || got[0] != "engine-1" || got[1] != "engine-2" {
		t.Fatalf("EnginesInState(idle) = %+v, want both engines", got)
	}
	if got := workshop.EnginesInState(impl.EngineDestroyed); len(got) != 0 {
		t.Fatalf("EnginesInState(destroyed) = %+v, want no destroyed engines", got)
	}
	if got := workshop.EnginesInState("unknown"); len(got) != 0 {
		t.Fatalf("EnginesInState(unknown) = %+v, want no engines", got)
	}
	stats := workshop.Stats()
	if stats.Engines != 2 || stats.Crew != 3 || stats.Assigned != 3 || stats.Rejected != 0 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two engines and three crew", stats)
	}
}

func TestLoadAndFireNeedCrew(t *testing.T) {
	workshop := newWorkshop(t, testSiegeConfig())
	addEngine(t, workshop, "engine-1", 2, 10)
	if _, err := workshop.Load("engine-1", 5); !errors.Is(err, impl.ErrNoCrew) {
		t.Fatalf("Load without crew = %v, want ErrNoCrew", err)
	}
	assignCrew(t, workshop, "engine-1", "player-1")
	assignCrew(t, workshop, "engine-1", "player-2")
	loaded := loadEngine(t, workshop, "engine-1", 5)
	if loaded.Load != 5 || loaded.CrewCount != 2 || loaded.Revision != 4 {
		t.Fatalf("Load = %+v, want five units at revision 4", loaded)
	}
	shot, err := workshop.Fire("engine-1")
	if err != nil {
		t.Fatalf("Fire: %v", err)
	}
	if shot.Crew != 2 || shot.Consumed != 2 || shot.Remaining != 3 || shot.Revision != 5 {
		t.Fatalf("Fire = %+v, want two units consumed at revision 5", shot)
	}
	unloaded, err := workshop.Unload("engine-1", 2)
	if err != nil {
		t.Fatalf("Unload: %v", err)
	}
	if unloaded.Load != 1 {
		t.Fatalf("Unload = %+v, want one unit left", unloaded)
	}
	if _, err := workshop.Fire("engine-1"); !errors.Is(err, impl.ErrNoLoad) {
		t.Fatalf("Fire without enough load = %v, want ErrNoLoad", err)
	}
	loadEngine(t, workshop, "engine-1", 4)
	second, err := workshop.Fire("engine-1")
	if err != nil {
		t.Fatalf("Fire second: %v", err)
	}
	if second.Remaining != 3 || second.Revision != 8 {
		t.Fatalf("Fire second = %+v, want three units left at revision 8", second)
	}
	engine, ok := workshop.Engine("engine-1")
	if !ok || engine.Load != 3 || engine.CrewCount != 2 {
		t.Fatalf("Engine(engine-1) = %+v/%v, want three units and two crew", engine, ok)
	}
	stats := workshop.Stats()
	if stats.Shots != 2 || stats.LoadConsumed != 4 || stats.Loads != 2 || stats.Unloads != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two shots and four units consumed", stats)
	}
}

func TestDamageDestroysEngineAndFreesCrew(t *testing.T) {
	workshop := newWorkshop(t, testSiegeConfig())
	addEngine(t, workshop, "engine-1", 2, 10)
	addEngine(t, workshop, "engine-2", 1, 5)
	assignCrew(t, workshop, "engine-1", "player-1")
	assignCrew(t, workshop, "engine-1", "player-2")
	loadEngine(t, workshop, "engine-1", 5)
	damaged, err := workshop.Damage("engine-1", 40)
	if err != nil {
		t.Fatalf("Damage: %v", err)
	}
	if damaged.Integrity != 60 || damaged.State != impl.EngineIdle || damaged.CrewCount != 2 {
		t.Fatalf("Damage = %+v, want an intact engine at integrity 60", damaged)
	}
	wrecked, err := workshop.Damage("engine-1", 60)
	if err != nil {
		t.Fatalf("Damage to destruction: %v", err)
	}
	if wrecked.Integrity != 0 || wrecked.State != impl.EngineDestroyed || wrecked.CrewCount != 0 || wrecked.Load != 0 {
		t.Fatalf("Damage to destruction = %+v, want a wreck with no crew or load", wrecked)
	}
	if got := workshop.EvictPending(); got != 1 {
		t.Fatalf("EvictPending() = %d, want 1", got)
	}
	if got := workshop.EnginesInState(impl.EngineDestroyed); len(got) != 1 || got[0] != "engine-1" {
		t.Fatalf("EnginesInState(destroyed) = %+v, want engine-1", got)
	}
	assignCrew(t, workshop, "engine-2", "player-3")
	if _, err := workshop.RemoveEngine("engine-2"); !errors.Is(err, impl.ErrEngineIntact) {
		t.Fatalf("RemoveEngine on an intact engine = %v, want ErrEngineIntact", err)
	}
	if _, err := workshop.RemoveEngine("engine-1"); err != nil {
		t.Fatalf("RemoveEngine(engine-1): %v", err)
	}
	if got := workshop.EvictPending(); got != 0 {
		t.Fatalf("EvictPending() = %d, want 0", got)
	}
	engines := workshop.Engines()
	if len(engines) != 1 || engines[0].EngineID != "engine-2" || engines[0].CrewCount != 1 {
		t.Fatalf("Engines() = %+v, want engine-2 with one crew", engines)
	}
	stats := workshop.Stats()
	if stats.Engines != 1 || stats.Crew != 1 || stats.Destroyed != 0 || stats.Damaged != 2 || stats.Removed != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one engine removed after destruction", stats)
	}
}

func TestRepairRestoresIntegrity(t *testing.T) {
	workshop := newWorkshop(t, testSiegeConfig())
	addEngine(t, workshop, "engine-1", 1, 10)
	if _, err := workshop.Damage("engine-1", 40); err != nil {
		t.Fatalf("Damage: %v", err)
	}
	repaired, err := workshop.Repair("engine-1", 25)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if repaired.Integrity != 85 || repaired.State != impl.EngineIdle {
		t.Fatalf("Repair = %+v, want integrity 85", repaired)
	}
	capped, err := workshop.Repair("engine-1", 100)
	if err != nil {
		t.Fatalf("Repair to the ceiling: %v", err)
	}
	if capped.Integrity != impl.EngineMaxIntegrity {
		t.Fatalf("Repair to the ceiling = %+v, want integrity %d", capped, impl.EngineMaxIntegrity)
	}
	assignCrew(t, workshop, "engine-1", "player-1")
	loadEngine(t, workshop, "engine-1", 3)
	shot, err := workshop.Fire("engine-1")
	if err != nil {
		t.Fatalf("Fire: %v", err)
	}
	if shot.Consumed != 1 || shot.Remaining != 2 {
		t.Fatalf("Fire = %+v, want one unit consumed", shot)
	}
	stats := workshop.Stats()
	if stats.Repaired != 2 || stats.Damaged != 1 || stats.Shots != 1 || stats.LoadConsumed != 1 {
		t.Fatalf("Stats() = %+v, want two repairs and one shot", stats)
	}
}

func TestAssignCrewRejectsInvalidAndLimit(t *testing.T) {
	cfg := testSiegeConfig()
	cfg.MaxCrew = 2
	workshop := newWorkshop(t, cfg)
	addEngine(t, workshop, "engine-1", 2, 10)
	addEngine(t, workshop, "engine-2", 1, 5)
	if _, err := workshop.AssignCrew("", "player-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AssignCrew with an empty engine = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.AssignCrew("engine-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AssignCrew with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.AssignCrew("engine-x", "player-1"); !errors.Is(err, impl.ErrEngineUnknown) {
		t.Fatalf("AssignCrew on an unknown engine = %v, want ErrEngineUnknown", err)
	}
	assignCrew(t, workshop, "engine-1", "player-1")
	assignCrew(t, workshop, "engine-1", "player-2")
	if _, err := workshop.AssignCrew("engine-1", "player-3"); !errors.Is(err, impl.ErrCrewLimit) {
		t.Fatalf("AssignCrew beyond the crew bound = %v, want ErrCrewLimit", err)
	}
	if _, err := workshop.Damage("engine-1", impl.EngineMaxIntegrity); err != nil {
		t.Fatalf("Damage to destruction: %v", err)
	}
	if _, err := workshop.AssignCrew("engine-1", "player-4"); !errors.Is(err, impl.ErrEngineDestroyed) {
		t.Fatalf("AssignCrew on a destroyed engine = %v, want ErrEngineDestroyed", err)
	}
	if err := workshop.ReleaseCrew("engine-1", "player-1"); !errors.Is(err, impl.ErrCrewUnknown) {
		t.Fatalf("ReleaseCrew on a wreck = %v, want ErrCrewUnknown", err)
	}
	if err := workshop.ReleaseCrew("engine-x", "player-1"); !errors.Is(err, impl.ErrEngineUnknown) {
		t.Fatalf("ReleaseCrew on an unknown engine = %v, want ErrEngineUnknown", err)
	}
	stats := workshop.Stats()
	if stats.Engines != 2 || stats.Crew != 0 || stats.Rejected != 7 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want seven rejections and no crew", stats)
	}
}

func TestLoadFireAndRepairRejectInvalidInput(t *testing.T) {
	workshop := newWorkshop(t, testSiegeConfig())
	addEngine(t, workshop, "engine-1", 2, 5)
	if _, err := workshop.Load("engine-1", 1); !errors.Is(err, impl.ErrNoCrew) {
		t.Fatalf("Load without crew = %v, want ErrNoCrew", err)
	}
	assignCrew(t, workshop, "engine-1", "player-1")
	assignCrew(t, workshop, "engine-1", "player-2")
	if _, err := workshop.Load("engine-1", 6); !errors.Is(err, impl.ErrLoadLimit) {
		t.Fatalf("Load beyond the load bound = %v, want ErrLoadLimit", err)
	}
	loadEngine(t, workshop, "engine-1", 5)
	if _, err := workshop.Unload("engine-1", 6); !errors.Is(err, impl.ErrNoLoad) {
		t.Fatalf("Unload beyond the current load = %v, want ErrNoLoad", err)
	}
	if _, err := workshop.Unload("engine-1", 1); err != nil {
		t.Fatalf("Unload: %v", err)
	}
	if _, err := workshop.Fire("engine-1"); err != nil {
		t.Fatalf("Fire: %v", err)
	}
	if _, err := workshop.Load("engine-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with zero weight = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.Load("engine-1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with negative weight = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.Unload("engine-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Unload with zero weight = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.SetRequirement("engine-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetRequirement with zero crew = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.Damage("engine-1", 10); err != nil {
		t.Fatalf("Damage: %v", err)
	}
	if _, err := workshop.Damage("engine-1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Damage with a negative amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.Repair("engine-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Repair with zero amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.Damage("engine-1", impl.EngineMaxIntegrity); err != nil {
		t.Fatalf("Damage to destruction: %v", err)
	}
	if _, err := workshop.Fire("engine-1"); !errors.Is(err, impl.ErrEngineDestroyed) {
		t.Fatalf("Fire on a wreck = %v, want ErrEngineDestroyed", err)
	}
	if _, err := workshop.Load("engine-1", 1); !errors.Is(err, impl.ErrEngineDestroyed) {
		t.Fatalf("Load on a wreck = %v, want ErrEngineDestroyed", err)
	}
	if _, err := workshop.Repair("engine-1", 1); !errors.Is(err, impl.ErrEngineDestroyed) {
		t.Fatalf("Repair on a wreck = %v, want ErrEngineDestroyed", err)
	}
	stats := workshop.Stats()
	if stats.Rejected != 12 || stats.Damaged != 2 || stats.Revision != 8 {
		t.Fatalf("Stats() = %+v, want twelve rejections after the wreck", stats)
	}
}

func TestEngineAndCrewCapacity(t *testing.T) {
	cfg := impl.SiegeConfig{MaxEngines: 3, MaxCrew: 2, EvictBudget: 2}
	workshop := newWorkshop(t, cfg)
	addEngine(t, workshop, "engine-1", 2, 10)
	addEngine(t, workshop, "engine-2", 1, 5)
	addEngine(t, workshop, "engine-3", 1, 5)
	if _, err := workshop.AddEngine("engine-4", 1, 5); !errors.Is(err, impl.ErrEngineLimit) {
		t.Fatalf("AddEngine beyond the engine bound = %v, want ErrEngineLimit", err)
	}
	assignCrew(t, workshop, "engine-1", "player-1")
	assignCrew(t, workshop, "engine-1", "player-2")
	if _, err := workshop.AssignCrew("engine-1", "player-3"); !errors.Is(err, impl.ErrCrewLimit) {
		t.Fatalf("AssignCrew beyond the crew bound = %v, want ErrCrewLimit", err)
	}
	if _, err := workshop.Damage("engine-1", impl.EngineMaxIntegrity); err != nil {
		t.Fatalf("Damage to destruction: %v", err)
	}
	assignCrew(t, workshop, "engine-2", "player-3")
	assignCrew(t, workshop, "engine-2", "player-4")
	if _, err := workshop.AssignCrew("engine-2", "player-5"); !errors.Is(err, impl.ErrCrewLimit) {
		t.Fatalf("AssignCrew beyond the crew bound = %v, want ErrCrewLimit", err)
	}
	if _, err := workshop.RemoveEngine("engine-1"); err != nil {
		t.Fatalf("RemoveEngine: %v", err)
	}
	addEngine(t, workshop, "engine-4", 1, 5)
	if got := workshop.Engines(); len(got) != 3 || got[0].EngineID != "engine-2" || got[1].EngineID != "engine-3" || got[2].EngineID != "engine-4" {
		t.Fatalf("Engines() = %+v, want engine-2, engine-3 and engine-4", got)
	}
	stats := workshop.Stats()
	if stats.Engines != 3 || stats.Crew != 2 || stats.Rejected != 3 || stats.Revision != 10 {
		t.Fatalf("Stats() = %+v, want three engines and two crew", stats)
	}
}

func TestEvictRespectsBudget(t *testing.T) {
	cfg := impl.SiegeConfig{MaxEngines: 12, MaxCrew: 2, EvictBudget: 4}
	workshop := newWorkshop(t, cfg)
	for i := 0; i < 12; i++ {
		addEngine(t, workshop, fmt.Sprintf("engine-%02d", i), 1, 5)
	}
	for i := 0; i < 12; i++ {
		if _, err := workshop.Damage(fmt.Sprintf("engine-%02d", i), impl.EngineMaxIntegrity); err != nil {
			t.Fatalf("Damage(engine-%02d): %v", i, err)
		}
	}
	if got := workshop.EvictPending(); got != 12 {
		t.Fatalf("EvictPending() = %d, want 12", got)
	}
	evicted := 0
	passes := 0
	for workshop.EvictPending() > 0 && passes < 10 {
		report, err := workshop.Evict()
		if err != nil {
			t.Fatalf("Evict pass %d: %v", passes, err)
		}
		if report.Examined < 1 || report.Examined > cfg.EvictBudget {
			t.Fatalf("Evict pass %d examined %d engines, want between 1 and %d", passes, report.Examined, cfg.EvictBudget)
		}
		if report.Evicted != report.Examined {
			t.Fatalf("Evict pass %d evicted %d of %d examined", passes, report.Evicted, report.Examined)
		}
		if report.BudgetLeft != cfg.EvictBudget-report.Examined {
			t.Fatalf("Evict pass %d budget left = %d, want %d", passes, report.BudgetLeft, cfg.EvictBudget-report.Examined)
		}
		if report.Remaining != workshop.EvictPending() {
			t.Fatalf("Evict pass %d remaining = %d, want %d", passes, report.Remaining, workshop.EvictPending())
		}
		evicted += report.Evicted
		passes++
	}
	if evicted != 12 || passes != 3 || workshop.EvictPending() != 0 {
		t.Fatalf("evicted %d engines over %d passes with %d pending, want 12 over 3 with none pending", evicted, passes, workshop.EvictPending())
	}
	if got := workshop.Revision(); got != 27 {
		t.Fatalf("Revision() after eviction = %d, want 27", got)
	}
	empty, err := workshop.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.EvictBudget {
		t.Fatalf("empty Evict = %+v, want no work", empty)
	}
	stats := workshop.Stats()
	if stats.Evicts != 3 || stats.Evicted != 12 || stats.Engines != 0 || stats.Destroyed != 0 {
		t.Fatalf("Stats() = %+v, want three eviction passes over twelve wrecks", stats)
	}
}

func TestSnapshotRoundTripKeepsWorkshop(t *testing.T) {
	cfg := testSiegeConfig()
	workshop := newWorkshop(t, cfg)
	addEngine(t, workshop, "engine-1", 2, 10)
	assignCrew(t, workshop, "engine-1", "player-1")
	assignCrew(t, workshop, "engine-1", "player-2")
	loadEngine(t, workshop, "engine-1", 5)
	addEngine(t, workshop, "engine-2", 1, 5)
	assignCrew(t, workshop, "engine-2", "player-3")
	if _, err := workshop.Damage("engine-1", 40); err != nil {
		t.Fatalf("Damage: %v", err)
	}
	data, err := workshop.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSiegeWorkshop(impl.SiegeConfig{MaxEngines: 1, MaxCrew: 1, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 7 {
		t.Fatalf("Revision() after restore = %d, want 7", got)
	}
	first, ok := fresh.Engine("engine-1")
	if !ok || first.CrewCount != 2 || first.Load != 5 || first.Integrity != 60 || first.State != impl.EngineIdle {
		t.Fatalf("Engine(engine-1) after restore = %+v/%v, want the damaged loaded engine", first, ok)
	}
	second, ok := fresh.Engine("engine-2")
	if !ok || second.CrewCount != 1 || second.Load != 0 {
		t.Fatalf("Engine(engine-2) after restore = %+v/%v, want the unloaded engine", second, ok)
	}
	assignCrew(t, fresh, "engine-1", "player-4")
	if err := fresh.ReleaseCrew("engine-1", "player-1"); err != nil {
		t.Fatalf("ReleaseCrew after restore: %v", err)
	}
	shot, err := fresh.Fire("engine-1")
	if err != nil {
		t.Fatalf("Fire after restore: %v", err)
	}
	if shot.Crew != 2 || shot.Consumed != 2 || shot.Remaining != 3 {
		t.Fatalf("Fire after restore = %+v, want two crew and three units left", shot)
	}
	stats := fresh.Stats()
	if stats.Engines != 2 || stats.Crew != 3 || stats.Assigned != 4 || stats.Released != 1 || stats.Shots != 1 || stats.Revision != 10 {
		t.Fatalf("Stats() after restore = %+v, want the restored workshop plus one assignment and one shot", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	workshop := newWorkshop(t, testSiegeConfig())
	addEngine(t, workshop, "engine-1", 1, 5)
	assignCrew(t, workshop, "engine-1", "player-1")
	good, err := workshop.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-siege-workshop-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := workshop.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		engine, ok := workshop.Engine("engine-1")
		if !ok || engine.CrewCount != 1 || engine.State != impl.EngineIdle {
			t.Fatalf("Engine(engine-1) after rejected payload %d = %+v/%v, want the live engine", i, engine, ok)
		}
		if got := workshop.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := workshop.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	addEngine(t, workshop, "engine-2", 1, 5)
	stats := workshop.Stats()
	if stats.Rejected != 0 || stats.Engines != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live workshop untouched", stats)
	}
}

func TestDamageAndRepairRejectInvalidInput(t *testing.T) {
	workshop := newWorkshop(t, testSiegeConfig())
	addEngine(t, workshop, "engine-1", 1, 5)
	if _, err := workshop.Damage("engine-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Damage with zero amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.Damage("engine-1", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Damage with a negative amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.Damage("engine-1", impl.EngineMaxIntegrity); err != nil {
		t.Fatalf("Damage to destruction: %v", err)
	}
	if _, err := workshop.Damage("engine-1", 1); !errors.Is(err, impl.ErrEngineDestroyed) {
		t.Fatalf("Damage on a wreck = %v, want ErrEngineDestroyed", err)
	}
	if _, err := workshop.Repair("engine-1", 1); !errors.Is(err, impl.ErrEngineDestroyed) {
		t.Fatalf("Repair on a wreck = %v, want ErrEngineDestroyed", err)
	}
	if _, err := workshop.RemoveEngine("engine-1"); err != nil {
		t.Fatalf("RemoveEngine: %v", err)
	}
	if _, err := workshop.RemoveEngine("engine-1"); !errors.Is(err, impl.ErrEngineUnknown) {
		t.Fatalf("repeated RemoveEngine = %v, want ErrEngineUnknown", err)
	}
	if _, err := workshop.Repair("engine-1", 1); !errors.Is(err, impl.ErrEngineUnknown) {
		t.Fatalf("Repair on an unknown engine = %v, want ErrEngineUnknown", err)
	}
	addEngine(t, workshop, "engine-2", 1, 5)
	if _, err := workshop.Repair("engine-2", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Repair with zero amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := workshop.Repair("engine-2", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Repair with a negative amount = %v, want ErrInvalidArgument", err)
	}
	repaired, err := workshop.Repair("engine-2", 10)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if repaired.Integrity != impl.EngineMaxIntegrity {
		t.Fatalf("Repair = %+v, want the integrity ceiling", repaired)
	}
	stats := workshop.Stats()
	if stats.Rejected != 8 || stats.Damaged != 1 || stats.Repaired != 1 || stats.Removed != 1 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want eight rejections", stats)
	}
}

func TestParallelCrewSeparateEngines(t *testing.T) {
	cfg := impl.SiegeConfig{MaxEngines: 8, MaxCrew: 4, EvictBudget: 4}
	workshop := newWorkshop(t, cfg)
	for i := 0; i < 6; i++ {
		addEngine(t, workshop, fmt.Sprintf("engine-%d", i), 1, 5)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			engineID := fmt.Sprintf("engine-%d", index)
			if _, err := workshop.AssignCrew(engineID, fmt.Sprintf("player-%d", index)); err != nil {
				failures <- fmt.Errorf("AssignCrew(%s): %w", engineID, err)
				return
			}
			if _, err := workshop.Load(engineID, 1); err != nil {
				failures <- fmt.Errorf("Load(%s): %w", engineID, err)
				return
			}
			if _, err := workshop.Fire(engineID); err != nil {
				failures <- fmt.Errorf("Fire(%s): %w", engineID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel engine: %v", err)
	}
	if got := workshop.Revision(); got != 24 {
		t.Fatalf("Revision() = %d, want 24 after six engines, assignments, loads and shots", got)
	}
	for i := 0; i < 6; i++ {
		engine, ok := workshop.Engine(fmt.Sprintf("engine-%d", i))
		if !ok || engine.CrewCount != 1 || engine.Load != 0 || engine.State != impl.EngineIdle {
			t.Fatalf("Engine(engine-%d) = %+v/%v, want one crew and an empty load", i, engine, ok)
		}
	}
	stats := workshop.Stats()
	if stats.Engines != 6 || stats.Crew != 6 || stats.Assigned != 6 || stats.Shots != 6 || stats.LoadConsumed != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six crewed engines and six shots", stats)
	}
}
