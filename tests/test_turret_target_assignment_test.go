package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-turret-target-assignment"
)

func testTurretConfig() impl.TurretConfig {
	return impl.TurretConfig{
		MaxTurrets:  8,
		MaxTargets:  16,
		EvictBudget: 2,
	}
}

func newTurretBoard(t *testing.T, cfg impl.TurretConfig) *impl.TurretTargetBoard {
	t.Helper()
	return impl.NewTurretTargetBoard(cfg)
}

func addTurret(t *testing.T, board *impl.TurretTargetBoard, turretID, sector string) impl.TurretView {
	t.Helper()
	view, err := board.AddTurret(turretID, sector)
	if err != nil {
		t.Fatalf("AddTurret(%s, %s): %v", turretID, sector, err)
	}
	return view
}

func addTarget(t *testing.T, board *impl.TurretTargetBoard, targetID, sector string, priority int) impl.TargetView {
	t.Helper()
	view, err := board.AddTarget(targetID, sector, priority)
	if err != nil {
		t.Fatalf("AddTarget(%s, %s, %d): %v", targetID, sector, priority, err)
	}
	return view
}

func assignTarget(t *testing.T, board *impl.TurretTargetBoard, turretID, targetID string) impl.Assignment {
	t.Helper()
	assignment, err := board.Assign(turretID, targetID)
	if err != nil {
		t.Fatalf("Assign(%s, %s): %v", turretID, targetID, err)
	}
	return assignment
}

func TestNewTurretBoardStartsEmpty(t *testing.T) {
	cfg := testTurretConfig()
	board := newTurretBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if _, ok := board.Turret("turret-a"); ok {
		t.Fatal("Turret reported a turret that was never registered")
	}
	if got := board.Turrets(); len(got) != 0 {
		t.Fatalf("Turrets() = %+v, want none", got)
	}
	if _, ok := board.Target("target-1"); ok {
		t.Fatal("Target reported a target that was never registered")
	}
	if got := board.Targets(); len(got) != 0 {
		t.Fatalf("Targets() = %+v, want none", got)
	}
	if got := board.Alive(); len(got) != 0 {
		t.Fatalf("Alive() = %+v, want none", got)
	}
	if got := board.TargetsInSector("sector-90"); len(got) != 0 {
		t.Fatalf("TargetsInSector(sector-90) = %+v, want none", got)
	}
	if _, ok := board.TargetOf("turret-a"); ok {
		t.Fatal("TargetOf reported a target for a turret that was never registered")
	}
	if got := board.AssignedCount(); got != 0 {
		t.Fatalf("AssignedCount() = %d, want 0", got)
	}
	if got := board.EvictPending(); got != 0 {
		t.Fatalf("EvictPending() = %d, want 0", got)
	}
	turret := addTurret(t, board, "turret-a", "sector-90")
	if turret.TurretID != "turret-a" || turret.Sector != "sector-90" || turret.TargetID != "" || turret.Generation != 1 || turret.Revision != 1 {
		t.Fatalf("AddTurret = %+v, want an empty first generation turret", turret)
	}
	target := addTarget(t, board, "target-1", "sector-90", 5)
	if target.TargetID != "target-1" || target.Sector != "sector-90" || target.Priority != 5 || !target.Alive || target.AssignedTo != "" || target.Revision != 2 {
		t.Fatalf("AddTarget = %+v, want a live unassigned target at revision 2", target)
	}
	if got := board.Alive(); len(got) != 1 || got[0] != "target-1" {
		t.Fatalf("Alive() = %+v, want target-1", got)
	}
	if got := board.TargetsInSector("sector-90"); len(got) != 1 || got[0] != "target-1" {
		t.Fatalf("TargetsInSector(sector-90) = %+v, want target-1", got)
	}
	stats := board.Stats()
	if stats.Turrets != 1 || stats.Targets != 1 || stats.Alive != 1 || stats.Assigned != 0 || stats.Generation != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want one turret and one live target", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	board := newTurretBoard(t, testTurretConfig())
	wider := impl.TurretConfig{MaxTurrets: 16, MaxTargets: 32, EvictBudget: 4}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one configuration", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 because configuration leaves the turret generation alone", got)
	}
	narrow := wider
	narrow.MaxTurrets = 1
	narrow.MaxTargets = 1
	narrow.EvictBudget = 1
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2 after the second configuration", got)
	}
	addTurret(t, board, "turret-a", "sector-90")
	if _, err := board.AddTurret("turret-b", "sector-90"); !errors.Is(err, impl.ErrTurretLimit) {
		t.Fatalf("AddTurret beyond the narrowed bound = %v, want ErrTurretLimit", err)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testTurretConfig()
	board := newTurretBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.TurretConfig
	}{
		{"zero turrets", impl.TurretConfig{MaxTurrets: 0, MaxTargets: 4, EvictBudget: 2}},
		{"negative targets", impl.TurretConfig{MaxTurrets: 4, MaxTargets: -1, EvictBudget: 2}},
		{"zero budget", impl.TurretConfig{MaxTurrets: 4, MaxTargets: 4, EvictBudget: 0}},
		{"negative budget", impl.TurretConfig{MaxTurrets: 4, MaxTargets: 4, EvictBudget: -3}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxTargets = 24
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
}

func TestAddAssignAndRelease(t *testing.T) {
	board := newTurretBoard(t, testTurretConfig())
	addTurret(t, board, "turret-a", "sector-90")
	addTarget(t, board, "target-1", "sector-90", 5)
	assignment := assignTarget(t, board, "turret-a", "target-1")
	if assignment.TurretID != "turret-a" || assignment.TargetID != "target-1" || assignment.Sector != "sector-90" || assignment.Priority != 5 || assignment.TurretGeneration != 1 || assignment.Revision != 3 {
		t.Fatalf("Assign = %+v, want target-1 assigned at revision 3", assignment)
	}
	turret, ok := board.Turret("turret-a")
	if !ok || turret.TargetID != "target-1" {
		t.Fatalf("Turret(turret-a) = %+v/%v, want target-1", turret, ok)
	}
	assigned, ok := board.TargetOf("turret-a")
	if !ok || assigned.TargetID != "target-1" || assigned.AssignedTo != "turret-a" || !assigned.Alive {
		t.Fatalf("TargetOf(turret-a) = %+v/%v, want target-1 assigned to turret-a", assigned, ok)
	}
	if got := board.AssignedCount(); got != 1 {
		t.Fatalf("AssignedCount() = %d, want 1", got)
	}
	if err := board.Release("turret-a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, ok := board.TargetOf("turret-a"); ok {
		t.Fatal("TargetOf reported a target after the release")
	}
	released, ok := board.Target("target-1")
	if !ok || released.AssignedTo != "" || !released.Alive || released.Revision != 4 {
		t.Fatalf("Target(target-1) after the release = %+v/%v, want an unassigned live target", released, ok)
	}
	if got := board.AssignedCount(); got != 0 {
		t.Fatalf("AssignedCount() after the release = %d, want 0", got)
	}
	stats := board.Stats()
	if stats.Turrets != 1 || stats.Targets != 1 || stats.Assigns != 1 || stats.Releases != 1 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one assignment and one release", stats)
	}
}

func TestAssignNextPicksHighestPriority(t *testing.T) {
	board := newTurretBoard(t, testTurretConfig())
	addTurret(t, board, "turret-a", "sector-90")
	addTarget(t, board, "target-low", "sector-90", 1)
	addTarget(t, board, "target-high", "sector-90", 9)
	addTarget(t, board, "target-mid", "sector-90", 5)
	first, err := board.AssignNext("turret-a")
	if err != nil {
		t.Fatalf("AssignNext: %v", err)
	}
	if first.TargetID != "target-high" || first.Priority != 9 || first.Revision != 5 {
		t.Fatalf("first AssignNext = %+v, want target-high at revision 5", first)
	}
	if err := board.Release("turret-a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	second, err := board.AssignNext("turret-a")
	if err != nil {
		t.Fatalf("second AssignNext: %v", err)
	}
	if second.TargetID != "target-mid" || second.Priority != 5 || second.Revision != 7 {
		t.Fatalf("second AssignNext = %+v, want target-mid at revision 7", second)
	}
	if err := board.Release("turret-a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	third, err := board.AssignNext("turret-a")
	if err != nil {
		t.Fatalf("third AssignNext: %v", err)
	}
	if third.TargetID != "target-low" || third.Priority != 1 || third.Revision != 9 {
		t.Fatalf("third AssignNext = %+v, want target-low at revision 9", third)
	}
	stats := board.Stats()
	if stats.AutoAssigns != 3 || stats.Releases != 2 || stats.Assigned != 1 || stats.Rejected != 0 || stats.Revision != 9 {
		t.Fatalf("Stats() = %+v, want three automatic assignments", stats)
	}
}

func TestRebuildTurretStartsEmpty(t *testing.T) {
	board := newTurretBoard(t, testTurretConfig())
	addTurret(t, board, "turret-a", "sector-90")
	rebuilt, err := board.RebuildTurret("turret-a")
	if err != nil {
		t.Fatalf("RebuildTurret: %v", err)
	}
	if rebuilt.Generation != 2 || rebuilt.TargetID != "" || rebuilt.Revision != 2 {
		t.Fatalf("RebuildTurret = %+v, want a second generation turret without a target", rebuilt)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() after the rebuild = %d, want 2", got)
	}
	if _, ok := board.TargetOf("turret-a"); ok {
		t.Fatal("TargetOf reported a target on a rebuilt turret")
	}
	addTarget(t, board, "target-1", "sector-90", 5)
	assignment := assignTarget(t, board, "turret-a", "target-1")
	if assignment.TurretGeneration != 2 || assignment.Revision != 4 {
		t.Fatalf("Assign after the rebuild = %+v, want the second turret generation at revision 4", assignment)
	}
	stats := board.Stats()
	if stats.Rebuilds != 1 || stats.Assigns != 1 || stats.Generation != 2 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one rebuild and one assignment", stats)
	}
}

func TestMoveChangesSector(t *testing.T) {
	board := newTurretBoard(t, testTurretConfig())
	addTurret(t, board, "turret-a", "sector-90")
	addTarget(t, board, "target-1", "sector-90", 5)
	moved, err := board.Move("target-1", "sector-180")
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if moved.Sector != "sector-180" || !moved.Alive || moved.AssignedTo != "" || moved.Revision != 3 {
		t.Fatalf("Move = %+v, want the target in sector-180 at revision 3", moved)
	}
	if got := board.TargetsInSector("sector-90"); len(got) != 0 {
		t.Fatalf("TargetsInSector(sector-90) = %+v, want none", got)
	}
	if got := board.TargetsInSector("sector-180"); len(got) != 1 || got[0] != "target-1" {
		t.Fatalf("TargetsInSector(sector-180) = %+v, want target-1", got)
	}
	if _, err := board.Assign("turret-a", "target-1"); !errors.Is(err, impl.ErrTargetOutOfSector) {
		t.Fatalf("Assign after the move = %v, want ErrTargetOutOfSector", err)
	}
	stats := board.Stats()
	if stats.Moves != 1 || stats.Rejected != 1 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one move and one rejection", stats)
	}
}

func TestAddTurretRejectsInvalid(t *testing.T) {
	cfg := testTurretConfig()
	cfg.MaxTurrets = 2
	board := newTurretBoard(t, cfg)
	addTurret(t, board, "turret-a", "sector-90")
	addTurret(t, board, "turret-b", "sector-180")
	if _, err := board.AddTurret("turret-a", "sector-90"); !errors.Is(err, impl.ErrTurretExists) {
		t.Fatalf("duplicate AddTurret = %v, want ErrTurretExists", err)
	}
	if _, err := board.AddTurret("", "sector-90"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddTurret with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddTurret("turret-c", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddTurret with an empty sector = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddTurret("turret-c", "sector-90"); !errors.Is(err, impl.ErrTurretLimit) {
		t.Fatalf("AddTurret beyond the bound = %v, want ErrTurretLimit", err)
	}
	stats := board.Stats()
	if stats.Turrets != 2 || stats.Rejected != 4 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want two turrets and four rejections", stats)
	}
}

func TestAddTargetRejectsInvalid(t *testing.T) {
	cfg := testTurretConfig()
	cfg.MaxTargets = 2
	board := newTurretBoard(t, cfg)
	addTarget(t, board, "target-1", "sector-90", 5)
	addTarget(t, board, "target-2", "sector-180", 5)
	if _, err := board.AddTarget("target-1", "sector-90", 5); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("duplicate AddTarget = %v, want ErrTargetExists", err)
	}
	if _, err := board.AddTarget("", "sector-90", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddTarget with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddTarget("target-3", "", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddTarget with an empty sector = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddTarget("target-3", "sector-90", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddTarget with zero priority = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddTarget("target-3", "sector-90", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddTarget with a negative priority = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddTarget("target-3", "sector-90", 5); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("AddTarget beyond the bound = %v, want ErrTargetLimit", err)
	}
	stats := board.Stats()
	if stats.Targets != 2 || stats.Rejected != 6 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want two targets and six rejections", stats)
	}
}

func TestAssignAndReleaseRejectWrongState(t *testing.T) {
	board := newTurretBoard(t, testTurretConfig())
	addTurret(t, board, "turret-a", "sector-90")
	addTurret(t, board, "turret-b", "sector-empty")
	addTarget(t, board, "target-1", "sector-90", 5)
	addTarget(t, board, "target-2", "sector-180", 5)
	addTarget(t, board, "target-3", "sector-90", 5)
	if _, err := board.Kill("target-3"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if _, err := board.Assign("turret-a", "target-3"); !errors.Is(err, impl.ErrTargetDead) {
		t.Fatalf("Assign on a dead target = %v, want ErrTargetDead", err)
	}
	if _, err := board.Assign("turret-a", "target-2"); !errors.Is(err, impl.ErrTargetOutOfSector) {
		t.Fatalf("Assign on an out of sector target = %v, want ErrTargetOutOfSector", err)
	}
	if _, err := board.Assign("turret-a", "target-x"); !errors.Is(err, impl.ErrTargetUnknown) {
		t.Fatalf("Assign on an unknown target = %v, want ErrTargetUnknown", err)
	}
	if _, err := board.Assign("turret-x", "target-1"); !errors.Is(err, impl.ErrTurretUnknown) {
		t.Fatalf("Assign on an unknown turret = %v, want ErrTurretUnknown", err)
	}
	assignTarget(t, board, "turret-a", "target-1")
	if _, err := board.Assign("turret-a", "target-1"); !errors.Is(err, impl.ErrTargetAssigned) {
		t.Fatalf("repeated Assign = %v, want ErrTargetAssigned", err)
	}
	if err := board.Release("turret-a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := board.Release("turret-a"); !errors.Is(err, impl.ErrNotAssigned) {
		t.Fatalf("repeated Release = %v, want ErrNotAssigned", err)
	}
	if _, err := board.AssignNext("turret-b"); !errors.Is(err, impl.ErrNoTarget) {
		t.Fatalf("AssignNext without candidates = %v, want ErrNoTarget", err)
	}
	stats := board.Stats()
	if stats.Assigns != 1 || stats.Releases != 1 || stats.Kills != 1 || stats.Rejected != 7 || stats.Revision != 8 {
		t.Fatalf("Stats() = %+v, want one assignment and seven rejections", stats)
	}
}

func TestTurretAndTargetCapacity(t *testing.T) {
	cfg := testTurretConfig()
	cfg.MaxTurrets = 2
	cfg.MaxTargets = 2
	board := newTurretBoard(t, cfg)
	addTurret(t, board, "turret-a", "sector-90")
	addTurret(t, board, "turret-b", "sector-180")
	if _, err := board.AddTurret("turret-c", "sector-90"); !errors.Is(err, impl.ErrTurretLimit) {
		t.Fatalf("AddTurret beyond the bound = %v, want ErrTurretLimit", err)
	}
	addTarget(t, board, "target-1", "sector-90", 5)
	addTarget(t, board, "target-2", "sector-180", 5)
	if _, err := board.AddTarget("target-3", "sector-90", 5); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("AddTarget beyond the bound = %v, want ErrTargetLimit", err)
	}
	stats := board.Stats()
	if stats.Turrets != 2 || stats.Targets != 2 || stats.Rejected != 2 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want two turrets, two targets and two rejections", stats)
	}
}

func TestEvictRespectsBudget(t *testing.T) {
	cfg := testTurretConfig()
	cfg.MaxTargets = 8
	cfg.EvictBudget = 2
	board := newTurretBoard(t, cfg)
	for index := 0; index < 5; index++ {
		addTarget(t, board, fmt.Sprintf("target-%d", index), "sector-90", 5)
	}
	for index := 0; index < 5; index++ {
		if _, err := board.Kill(fmt.Sprintf("target-%d", index)); err != nil {
			t.Fatalf("Kill(target-%d): %v", index, err)
		}
	}
	if got := board.EvictPending(); got != 5 {
		t.Fatalf("EvictPending() = %d, want 5", got)
	}
	first, err := board.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if first.Examined != 2 || first.Evicted != 2 || first.Remaining != 3 || first.BudgetLeft != 0 || first.Generation != 1 {
		t.Fatalf("first Evict = %+v, want two of five dead targets removed", first)
	}
	second, err := board.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if second.Examined != 2 || second.Evicted != 2 || second.Remaining != 1 || second.BudgetLeft != 0 {
		t.Fatalf("second Evict = %+v, want the next two dead targets removed", second)
	}
	third, err := board.Evict()
	if err != nil {
		t.Fatalf("third Evict: %v", err)
	}
	if third.Examined != 1 || third.Evicted != 1 || third.Remaining != 0 || third.BudgetLeft != 1 {
		t.Fatalf("third Evict = %+v, want the last dead target removed", third)
	}
	fourth, err := board.Evict()
	if err != nil {
		t.Fatalf("fourth Evict: %v", err)
	}
	if fourth.Examined != 0 || fourth.Evicted != 0 || fourth.Remaining != 0 || fourth.BudgetLeft != cfg.EvictBudget {
		t.Fatalf("fourth Evict = %+v, want no work on an empty table", fourth)
	}
	if got := board.Targets(); len(got) != 0 {
		t.Fatalf("Targets() = %+v, want none after the evictions", got)
	}
	stats := board.Stats()
	if stats.Kills != 5 || stats.Evictions != 5 || stats.Targets != 0 || stats.Revision != 13 {
		t.Fatalf("Stats() = %+v, want five kills and five evictions", stats)
	}
}

func TestSnapshotRoundTripKeepsAssignment(t *testing.T) {
	cfg := testTurretConfig()
	board := newTurretBoard(t, cfg)
	addTurret(t, board, "turret-a", "sector-90")
	addTarget(t, board, "target-1", "sector-90", 5)
	assignTarget(t, board, "turret-a", "target-1")
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTurretTargetBoard(impl.TurretConfig{MaxTurrets: 1, MaxTargets: 1, EvictBudget: 1})
	if err := fresh.Restore(payload); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after Restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after Restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after Restore = %d, want 3", got)
	}
	turret, ok := fresh.Turret("turret-a")
	if !ok || turret.TargetID != "target-1" || turret.Generation != 1 {
		t.Fatalf("Turret after Restore = %+v/%v, want target-1", turret, ok)
	}
	assigned, ok := fresh.TargetOf("turret-a")
	if !ok || assigned.TargetID != "target-1" || assigned.AssignedTo != "turret-a" || assigned.Priority != 5 {
		t.Fatalf("TargetOf after Restore = %+v/%v, want the saved assignment", assigned, ok)
	}
	if got := fresh.Alive(); len(got) != 1 || got[0] != "target-1" {
		t.Fatalf("Alive() after Restore = %+v, want target-1", got)
	}
	if err := fresh.Release("turret-a"); err != nil {
		t.Fatalf("Release after Restore: %v", err)
	}
	released, ok := fresh.Target("target-1")
	if !ok || released.AssignedTo != "" || released.Revision != 4 {
		t.Fatalf("Target after the release = %+v/%v, want an unassigned target at revision 4", released, ok)
	}
	stats := fresh.Stats()
	if stats.Turrets != 1 || stats.Targets != 1 || stats.Assigns != 1 || stats.Releases != 1 || stats.Assigned != 0 || stats.Revision != 4 {
		t.Fatalf("Stats() after Restore = %+v, want the saved assignment and one release", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newTurretBoard(t, testTurretConfig())
	addTurret(t, board, "turret-a", "sector-90")
	addTarget(t, board, "target-1", "sector-90", 5)
	assignTarget(t, board, "turret-a", "target-1")
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-turret-target-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := board.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
		if got := board.Turrets(); len(got) != 1 {
			t.Fatalf("Turrets() after rejected payload %d = %+v, want the live turret", index, got)
		}
		if got := board.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", index, got)
		}
		if got := board.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", index, got)
		}
		assigned, ok := board.TargetOf("turret-a")
		if !ok || assigned.TargetID != "target-1" {
			t.Fatalf("TargetOf after rejected payload %d = %+v/%v, want the live assignment", index, assigned, ok)
		}
	}
	addTarget(t, board, "target-2", "sector-90", 4)
	if got := board.Revision(); got != 4 {
		t.Fatalf("Revision() after rejected payloads = %d, want 4", got)
	}
}

func TestParallelAssignmentsOnSeparateTurrets(t *testing.T) {
	cfg := testTurretConfig()
	cfg.MaxTurrets = 8
	cfg.MaxTargets = 8
	board := newTurretBoard(t, cfg)
	for index := 0; index < 6; index++ {
		addTurret(t, board, fmt.Sprintf("turret-%d", index), fmt.Sprintf("sector-%d", index))
		addTarget(t, board, fmt.Sprintf("target-%d", index), fmt.Sprintf("sector-%d", index), 5)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			turretID := fmt.Sprintf("turret-%d", slot)
			targetID := fmt.Sprintf("target-%d", slot)
			assignment, err := board.Assign(turretID, targetID)
			if err != nil {
				failures <- fmt.Errorf("Assign(%s, %s): %w", turretID, targetID, err)
				return
			}
			if assignment.TargetID != targetID || assignment.TurretGeneration != 1 {
				failures <- fmt.Errorf("Assign(%s, %s) = %+v, want the named target", turretID, targetID, assignment)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel assignment: %v", err)
	}
	for index := 0; index < 6; index++ {
		turretID := fmt.Sprintf("turret-%d", index)
		targetID := fmt.Sprintf("target-%d", index)
		assigned, ok := board.TargetOf(turretID)
		if !ok || assigned.TargetID != targetID || assigned.AssignedTo != turretID {
			t.Fatalf("TargetOf(%s) = %+v/%v, want %s", turretID, assigned, ok, targetID)
		}
	}
	stats := board.Stats()
	if stats.Turrets != 6 || stats.Targets != 6 || stats.Assigned != 6 || stats.Assigns != 6 || stats.Rejected != 0 || stats.Revision != 18 {
		t.Fatalf("Stats() = %+v, want six independent assignments at revision 18", stats)
	}
}
