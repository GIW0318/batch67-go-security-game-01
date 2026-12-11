package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-healer-mana-assignment"
)

func testHealConfig() impl.HealConfig {
	return impl.HealConfig{
		MaxEncounters: 8,
		MaxHealers:    8,
		MaxTargets:    8,
		MaxHeal:       50,
	}
}

func newTestHealLedger(t *testing.T) *impl.HealerAssignmentLedger {
	t.Helper()
	return impl.NewHealerAssignmentLedger(testHealConfig())
}

func openTestEncounter(t *testing.T, l *impl.HealerAssignmentLedger, id string) impl.Encounter {
	t.Helper()
	encounter, err := l.OpenEncounter(id, "dragon")
	if err != nil {
		t.Fatalf("OpenEncounter(%q) failed: %v", id, err)
	}
	return encounter
}

func addTestHealer(t *testing.T, l *impl.HealerAssignmentLedger, encounterID, healerID string, mana int64) impl.Healer {
	t.Helper()
	healer, err := l.AddHealer(encounterID, healerID, mana)
	if err != nil {
		t.Fatalf("AddHealer(%q, %q) failed: %v", encounterID, healerID, err)
	}
	return healer
}

func addTestTarget(t *testing.T, l *impl.HealerAssignmentLedger, encounterID, targetID string, hp int64) impl.Target {
	t.Helper()
	target, err := l.AddTarget(encounterID, targetID, hp)
	if err != nil {
		t.Fatalf("AddTarget(%q, %q) failed: %v", encounterID, targetID, err)
	}
	return target
}

func assignTestHeal(t *testing.T, l *impl.HealerAssignmentLedger, encounterID, castID, healerID, targetID string, amount, at int64) impl.Assignment {
	t.Helper()
	assignment, err := l.Assign(encounterID, castID, healerID, targetID, amount, at)
	if err != nil {
		t.Fatalf("Assign(%q) failed: %v", castID, err)
	}
	return assignment
}

func TestOpenEncounterRecordsState(t *testing.T) {
	l := newTestHealLedger(t)
	encounter := openTestEncounter(t, l, "enc-1")
	if encounter.ID != "enc-1" || encounter.Name != "dragon" || encounter.State != impl.EncounterActive ||
		encounter.Healers != 0 || encounter.Targets != 0 {
		t.Fatalf("encounter = %+v, want an empty active encounter", encounter)
	}
	stored, ok := l.Encounter("enc-1")
	if !ok || stored.State != impl.EncounterActive {
		t.Fatalf("stored encounter = %+v/%v, want the active encounter", stored, ok)
	}
	if active := l.ActiveEncounters(); len(active) != 1 || active[0] != "enc-1" {
		t.Fatalf("active = %+v, want enc-1", active)
	}
	if stats := l.Stats(); stats.Encounters != 1 || stats.Assignments != 0 {
		t.Fatalf("stats = %+v, want one empty encounter", stats)
	}
}

func TestConfigureReplacesHealBounds(t *testing.T) {
	l := newTestHealLedger(t)
	cfg := impl.HealConfig{
		MaxEncounters: 12,
		MaxHealers:    12,
		MaxTargets:    12,
		MaxHeal:       80,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		openTestEncounter(t, l, fmt.Sprintf("enc-cfg-%02d", i))
	}
	if stats := l.Stats(); stats.Encounters != 12 {
		t.Fatalf("stats = %+v, want twelve encounters", stats)
	}
}

func TestAddHealerRegistersMana(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	healer := addTestHealer(t, l, "enc-1", "healer-1", 100)
	if healer.EncounterID != "enc-1" || healer.ID != "healer-1" || healer.Mana != 100 ||
		healer.MaxMana != 100 || healer.Effective != 0 || healer.Casts != 0 {
		t.Fatalf("healer = %+v, want a full-mana healer", healer)
	}
	stored, ok := l.Healer("enc-1", "healer-1")
	if !ok || stored.Mana != 100 {
		t.Fatalf("stored healer = %+v/%v, want 100 mana", stored, ok)
	}
	if healers := l.Healers("enc-1"); len(healers) != 1 {
		t.Fatalf("healers = %+v, want one", healers)
	}
}

func TestAddTargetRegistersHealth(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	target := addTestTarget(t, l, "enc-1", "target-1", 100)
	if target.EncounterID != "enc-1" || target.ID != "target-1" || target.HP != 100 || target.MaxHP != 100 || !target.Alive {
		t.Fatalf("target = %+v, want a full-health living target", target)
	}
	stored, ok := l.Target("enc-1", "target-1")
	if !ok || stored.HP != 100 || !stored.Alive {
		t.Fatalf("stored target = %+v/%v, want the full-health target", stored, ok)
	}
	if targets := l.Targets("enc-1"); len(targets) != 1 {
		t.Fatalf("targets = %+v, want one", targets)
	}
	if stats := l.Stats(); stats.Targets != 1 {
		t.Fatalf("stats = %+v, want one target", stats)
	}
}

func TestAssignConsumesManaAndHeals(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	addTestHealer(t, l, "enc-1", "healer-1", 100)
	addTestTarget(t, l, "enc-1", "target-1", 50)
	assignment := assignTestHeal(t, l, "enc-1", "cast-1", "healer-1", "target-1", 30, 1000)
	if assignment.CastID != "cast-1" || assignment.HealerID != "healer-1" || assignment.TargetID != "target-1" ||
		assignment.Amount != 30 || assignment.Effective != 30 || assignment.Overheal != 0 || assignment.At != 1000 {
		t.Fatalf("assignment = %+v, want a full thirty-point heal", assignment)
	}
	if got := l.Mana("enc-1", "healer-1"); got != 70 {
		t.Fatalf("mana = %d, want 70", got)
	}
	if got := l.Health("enc-1", "target-1"); got != 80 {
		t.Fatalf("health = %d, want 80", got)
	}
	if got := l.Effective("enc-1", "healer-1"); got != 30 {
		t.Fatalf("effective = %d, want 30", got)
	}
	if assignments := l.Assignments("enc-1"); len(assignments) != 1 {
		t.Fatalf("assignments = %+v, want one", assignments)
	}
	if stats := l.Stats(); stats.Assignments != 1 || stats.Effective != 30 || stats.Overheal != 0 {
		t.Fatalf("stats = %+v, want one thirty-point heal", stats)
	}
}

func TestAssignOverhealIsCapped(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	addTestHealer(t, l, "enc-1", "healer-1", 100)
	addTestTarget(t, l, "enc-1", "target-1", 90)
	assignment := assignTestHeal(t, l, "enc-1", "cast-1", "healer-1", "target-1", 30, 1000)
	if assignment.Effective != 10 || assignment.Overheal != 20 {
		t.Fatalf("assignment = %+v, want ten effective and twenty overheal", assignment)
	}
	if got := l.Health("enc-1", "target-1"); got != 100 {
		t.Fatalf("health = %d, want 100 capped at max", got)
	}
	if got := l.Mana("enc-1", "healer-1"); got != 70 {
		t.Fatalf("mana = %d, want the full thirty spent", got)
	}
	if stats := l.Stats(); stats.Effective != 10 || stats.Overheal != 20 {
		t.Fatalf("stats = %+v, want ten effective and twenty overheal", stats)
	}
}

func TestEndEncounterBlocksFurtherCasts(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	addTestHealer(t, l, "enc-1", "healer-1", 100)
	addTestTarget(t, l, "enc-1", "target-1", 50)
	encounter, err := l.EndEncounter("enc-1")
	if err != nil {
		t.Fatalf("EndEncounter failed: %v", err)
	}
	if encounter.State != impl.EncounterClosed {
		t.Fatalf("encounter = %+v, want closed", encounter)
	}
	if _, err := l.Assign("enc-1", "cast-1", "healer-1", "target-1", 30, 1000); !errors.Is(err, impl.ErrEncounterClosed) {
		t.Fatalf("cast after close error = %v, want ErrEncounterClosed", err)
	}
	if active := l.ActiveEncounters(); len(active) != 0 {
		t.Fatalf("active = %+v, want none", active)
	}
	if got := l.Mana("enc-1", "healer-1"); got != 100 {
		t.Fatalf("mana = %d, want 100 after the rejected cast", got)
	}
}

func TestAssignRejectsDuplicateCast(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	addTestHealer(t, l, "enc-1", "healer-1", 100)
	addTestTarget(t, l, "enc-1", "target-1", 50)
	assignTestHeal(t, l, "enc-1", "cast-1", "healer-1", "target-1", 30, 1000)
	if _, err := l.Assign("enc-1", "cast-1", "healer-1", "target-1", 30, 1010); !errors.Is(err, impl.ErrCastExists) {
		t.Fatalf("duplicate cast error = %v, want ErrCastExists", err)
	}
	if got := l.Mana("enc-1", "healer-1"); got != 70 {
		t.Fatalf("mana = %d, want only one cast charged", got)
	}
	if assignments := l.Assignments("enc-1"); len(assignments) != 1 {
		t.Fatalf("assignments = %+v, want one", assignments)
	}
}

func TestAssignRejectsInsufficientMana(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	addTestHealer(t, l, "enc-1", "healer-1", 10)
	addTestTarget(t, l, "enc-1", "target-1", 50)
	if _, err := l.Assign("enc-1", "cast-1", "healer-1", "target-1", 30, 1000); !errors.Is(err, impl.ErrMana) {
		t.Fatalf("insufficient mana error = %v, want ErrMana", err)
	}
	if got := l.Mana("enc-1", "healer-1"); got != 10 {
		t.Fatalf("mana = %d, want 10", got)
	}
	if got := l.Health("enc-1", "target-1"); got != 50 {
		t.Fatalf("health = %d, want 50", got)
	}
	if assignments := l.Assignments("enc-1"); len(assignments) != 0 {
		t.Fatalf("assignments = %+v, want none", assignments)
	}
}

func TestAssignRejectsUnknownTarget(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	addTestHealer(t, l, "enc-1", "healer-1", 100)
	if _, err := l.Assign("enc-1", "cast-1", "healer-1", "target-missing", 30, 1000); !errors.Is(err, impl.ErrTargetNotFound) {
		t.Fatalf("unknown target error = %v, want ErrTargetNotFound", err)
	}
	if _, err := l.Assign("enc-1", "cast-1", "healer-missing", "target-missing", 30, 1000); !errors.Is(err, impl.ErrHealerNotFound) {
		t.Fatalf("unknown healer error = %v, want ErrHealerNotFound", err)
	}
	if got := l.Mana("enc-1", "healer-1"); got != 100 {
		t.Fatalf("mana = %d, want 100", got)
	}
}

func TestOpenEncounterEnforcesCap(t *testing.T) {
	cfg := testHealConfig()
	cfg.MaxEncounters = 2
	l := impl.NewHealerAssignmentLedger(cfg)
	openTestEncounter(t, l, "enc-1")
	openTestEncounter(t, l, "enc-2")
	if _, err := l.OpenEncounter("enc-3", "dragon"); !errors.Is(err, impl.ErrEncounterCap) {
		t.Fatalf("encounter cap error = %v, want ErrEncounterCap", err)
	}
	if stats := l.Stats(); stats.Encounters != 2 {
		t.Fatalf("stats = %+v, want two encounters", stats)
	}
}

func TestAddHealerEnforcesCap(t *testing.T) {
	cfg := testHealConfig()
	cfg.MaxHealers = 2
	l := impl.NewHealerAssignmentLedger(cfg)
	openTestEncounter(t, l, "enc-1")
	addTestHealer(t, l, "enc-1", "healer-1", 100)
	addTestHealer(t, l, "enc-1", "healer-2", 100)
	if _, err := l.AddHealer("enc-1", "healer-3", 100); !errors.Is(err, impl.ErrHealerCap) {
		t.Fatalf("healer cap error = %v, want ErrHealerCap", err)
	}
	if healers := l.Healers("enc-1"); len(healers) != 2 {
		t.Fatalf("healers = %+v, want two", healers)
	}
}

func TestSnapshotRestoresManaAndHealth(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	addTestHealer(t, l, "enc-1", "healer-1", 100)
	addTestTarget(t, l, "enc-1", "target-1", 50)
	assignTestHeal(t, l, "enc-1", "cast-1", "healer-1", "target-1", 30, 1000)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewHealerAssignmentLedger(testHealConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Mana("enc-1", "healer-1"); got != 70 {
		t.Fatalf("mana = %d, want 70 after restore", got)
	}
	if got := restored.Health("enc-1", "target-1"); got != 80 {
		t.Fatalf("health = %d, want 80 after restore", got)
	}
	if got := restored.Effective("enc-1", "healer-1"); got != 30 {
		t.Fatalf("effective = %d, want 30 after restore", got)
	}
	assignment, err := restored.Assign("enc-1", "cast-2", "healer-1", "target-1", 50, 1010)
	if err != nil {
		t.Fatalf("Assign after restore failed: %v", err)
	}
	if assignment.Effective != 20 || assignment.Overheal != 30 {
		t.Fatalf("assignment = %+v, want twenty effective and thirty overheal", assignment)
	}
	if got := restored.Health("enc-1", "target-1"); got != 100 {
		t.Fatalf("health = %d, want 100", got)
	}
	if got := restored.Mana("enc-1", "healer-1"); got != 20 {
		t.Fatalf("mana = %d, want 20", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestHealLedger(t)
	openTestEncounter(t, l, "enc-1")
	addTestHealer(t, l, "enc-1", "healer-1", 100)
	addTestTarget(t, l, "enc-1", "target-1", 50)
	assignTestHeal(t, l, "enc-1", "cast-1", "healer-1", "target-1", 30, 1000)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := l.Mana("enc-1", "healer-1"); got != 70 {
		t.Fatalf("mana after rejected restore = %d, want 70", got)
	}
	if got := l.Health("enc-1", "target-1"); got != 80 {
		t.Fatalf("health after rejected restore = %d, want 80", got)
	}
}

func TestConcurrentDistinctEncountersAreIsolated(t *testing.T) {
	cfg := testHealConfig()
	cfg.MaxEncounters = 16
	l := impl.NewHealerAssignmentLedger(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("enc-%02d", i)
		openTestEncounter(t, l, id)
		addTestHealer(t, l, id, "healer-1", 100)
		addTestTarget(t, l, id, "target-1", 50)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.Assign(fmt.Sprintf("enc-%02d", i), "cast-1", "healer-1", "target-1", 30, 1000)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("encounter %d cast failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("enc-%02d", i)
		if got := l.Mana(id, "healer-1"); got != 70 {
			t.Fatalf("%s mana = %d, want 70", id, got)
		}
		if got := l.Health(id, "target-1"); got != 80 {
			t.Fatalf("%s health = %d, want 80", id, got)
		}
	}
	if stats := l.Stats(); stats.Assignments != workers || stats.Effective != 30*workers {
		t.Fatalf("stats = %+v, want %d heals", stats, workers)
	}
}
