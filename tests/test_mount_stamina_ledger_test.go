package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-mount-stamina-ledger"
)

func testMountConfig() impl.MountConfig {
	return impl.MountConfig{
		MaxMounts:         64,
		MaxStamina:        100,
		SprintCost:        10,
		SprintCooldown:    2,
		RegenPerTick:      5,
		MaxMountsPerOwner: 8,
		SweepBudget:       16,
	}
}

func newMountLedger(t *testing.T) *impl.MountStaminaLedger {
	t.Helper()
	return impl.NewMountStaminaLedger(testMountConfig())
}

func mustRegisterMount(t *testing.T, ledger *impl.MountStaminaLedger, mountID, ownerID, speciesID string) impl.Mount {
	t.Helper()
	mount, err := ledger.RegisterMount(impl.MountRequest{
		MountID:   mountID,
		OwnerID:   ownerID,
		SpeciesID: speciesID,
	})
	if err != nil {
		t.Fatalf("RegisterMount(%s, %s, %s): %v", mountID, ownerID, speciesID, err)
	}
	return mount
}

func mustSprint(t *testing.T, ledger *impl.MountStaminaLedger, mountID string) impl.Sprint {
	t.Helper()
	sprint, err := ledger.Sprint(mountID)
	if err != nil {
		t.Fatalf("Sprint(%s): %v", mountID, err)
	}
	return sprint
}

func TestNewMountLedgerReportsEmptyState(t *testing.T) {
	ledger := newMountLedger(t)
	if got := ledger.Config(); got != testMountConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testMountConfig())
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if _, ok := ledger.Mount("mount-1"); ok {
		t.Fatal("Mount reported a mount that was never registered")
	}
	if got := ledger.Mounts(); len(got) != 0 {
		t.Fatalf("Mounts() = %+v, want no mounts", got)
	}
	if got := ledger.MountCount(); got != 0 {
		t.Fatalf("MountCount() = %d, want 0", got)
	}
	if _, ok := ledger.SprintRecord("sprint-1"); ok {
		t.Fatal("SprintRecord reported a sprint that was never run")
	}
	if got := ledger.Sprints("mount-1"); len(got) != 0 {
		t.Fatalf("Sprints(mount-1) = %+v, want no sprints", got)
	}
	if got := ledger.Stamina("mount-1"); got != 0 {
		t.Fatalf("Stamina(mount-1) = %d, want 0", got)
	}
	if _, ok := ledger.Cooldown("mount-1"); ok {
		t.Fatal("Cooldown reported a cooldown that was never started")
	}
	if got := ledger.Cooling(); len(got) != 0 {
		t.Fatalf("Cooling() = %+v, want no cooldowns", got)
	}
	if got := ledger.ReadyMounts(); len(got) != 0 {
		t.Fatalf("ReadyMounts() = %+v, want no ready mounts", got)
	}
	if got := ledger.OwnerUsage("owner-1"); got != 0 {
		t.Fatalf("OwnerUsage(owner-1) = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Mounts != 0 || stats.Sprints != 0 || stats.Cooldowns != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Registered != 0 || stats.Sprinted != 0 || stats.Regenerated != 0 || stats.Retired != 0 {
		t.Fatalf("Stats() = %+v, want zero activity counters", stats)
	}
	if stats.Swept != 0 || stats.StaminaRestored != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero maintenance counters", stats)
	}
	first := mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	if first.MountID != "mount-1" || first.OwnerID != "owner-1" || first.SpeciesID != "wolf" {
		t.Fatalf("first mount = %+v, want the registered identity", first)
	}
	if first.Stamina != 100 || first.Status != impl.MountActive || first.Sequence != 1 || first.Generation != 1 || first.CooldownUntil != 0 {
		t.Fatalf("first mount = %+v, want an active mount at full stamina", first)
	}
}

func TestConfigureMountBoundsTakeEffect(t *testing.T) {
	ledger := newMountLedger(t)
	tight := testMountConfig()
	tight.MaxMounts = 2
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	mustRegisterMount(t, ledger, "mount-2", "owner-2", "bear")
	if _, err := ledger.RegisterMount(impl.MountRequest{MountID: "mount-3", OwnerID: "owner-1", SpeciesID: "cat"}); !errors.Is(err, impl.ErrMountLimit) {
		t.Fatalf("RegisterMount past the configured headroom = %v, want ErrMountLimit", err)
	}
	if stats := ledger.Stats(); stats.Mounts != 2 || stats.Registered != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two mounts and one rejection", stats)
	}
	if err := ledger.RetireMount("mount-1"); err != nil {
		t.Fatalf("RetireMount: %v", err)
	}
	third := mustRegisterMount(t, ledger, "mount-3", "owner-1", "cat")
	if third.MountID != "mount-3" || third.Sequence != 3 || third.Status != impl.MountActive {
		t.Fatalf("third mount = %+v, want mount-3 at sequence 3", third)
	}
	if got := ledger.MountCount(); got != 2 {
		t.Fatalf("MountCount() = %d, want the freed slot reused", got)
	}
	if got := ledger.Mounts(); len(got) != 3 {
		t.Fatalf("Mounts() length = %d, want two live mounts and one retired record", len(got))
	}
	if got := ledger.OwnerUsage("owner-1"); got != 1 {
		t.Fatalf("OwnerUsage(owner-1) = %d, want the retired mount released", got)
	}
	stats := ledger.Stats()
	if stats.Mounts != 2 || stats.Registered != 3 || stats.Retired != 1 {
		t.Fatalf("Stats() = %+v, want two live mounts after one retirement", stats)
	}
}

func TestConfigureMountBoundsRejected(t *testing.T) {
	ledger := newMountLedger(t)
	base := ledger.Config()
	invalid := []impl.MountConfig{
		{MaxMounts: 0, MaxStamina: 100, SprintCost: 10, SprintCooldown: 2, RegenPerTick: 5, MaxMountsPerOwner: 8, SweepBudget: 16},
		{MaxMounts: 64, MaxStamina: 0, SprintCost: 10, SprintCooldown: 2, RegenPerTick: 5, MaxMountsPerOwner: 8, SweepBudget: 16},
		{MaxMounts: 64, MaxStamina: 100, SprintCost: 0, SprintCooldown: 2, RegenPerTick: 5, MaxMountsPerOwner: 8, SweepBudget: 16},
		{MaxMounts: 64, MaxStamina: 100, SprintCost: 10, SprintCooldown: 0, RegenPerTick: 5, MaxMountsPerOwner: 8, SweepBudget: 16},
		{MaxMounts: 64, MaxStamina: 100, SprintCost: 10, SprintCooldown: 2, RegenPerTick: 0, MaxMountsPerOwner: 8, SweepBudget: 16},
		{MaxMounts: 64, MaxStamina: 100, SprintCost: 10, SprintCooldown: 2, RegenPerTick: 5, MaxMountsPerOwner: 0, SweepBudget: 16},
		{MaxMounts: 64, MaxStamina: 100, SprintCost: 10, SprintCooldown: 2, RegenPerTick: 5, MaxMountsPerOwner: 8, SweepBudget: 0},
	}
	for i, cfg := range invalid {
		if err := ledger.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := ledger.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := ledger.AdvanceTo(0); !errors.Is(err, impl.ErrGenerationBackward) {
		t.Fatalf("AdvanceTo(0) = %v, want ErrGenerationBackward", err)
	}
	if err := ledger.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after advance = %d, want 2", got)
	}
	if err := ledger.AdvanceTo(1); !errors.Is(err, impl.ErrGenerationBackward) {
		t.Fatalf("AdvanceTo(1) = %v, want ErrGenerationBackward", err)
	}
	if got := ledger.RotateGeneration(); got != 3 {
		t.Fatalf("RotateGeneration() = %d, want 3", got)
	}
}

func TestRegisterMountValidatesIdentity(t *testing.T) {
	ledger := newMountLedger(t)
	invalid := []impl.MountRequest{
		{MountID: "", OwnerID: "owner-1", SpeciesID: "wolf"},
		{MountID: "mount-1", OwnerID: "", SpeciesID: "wolf"},
		{MountID: "mount-1", OwnerID: "owner-1", SpeciesID: ""},
	}
	for i, req := range invalid {
		if _, err := ledger.RegisterMount(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterMount(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	mount := mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	if mount.Stamina != 100 || mount.Status != impl.MountActive {
		t.Fatalf("mount = %+v, want an active mount at full stamina", mount)
	}
	if _, err := ledger.RegisterMount(impl.MountRequest{MountID: "mount-1", OwnerID: "owner-2", SpeciesID: "bear"}); !errors.Is(err, impl.ErrMountExists) {
		t.Fatalf("duplicate RegisterMount = %v, want ErrMountExists", err)
	}
	stats := ledger.Stats()
	if stats.Registered != 1 || stats.Mounts != 1 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one mount and four rejections", stats)
	}
}

func TestSprintConsumesStaminaAndCoolsDown(t *testing.T) {
	ledger := newMountLedger(t)
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	sprint := mustSprint(t, ledger, "mount-1")
	if sprint.SprintID != "sprint-1" || sprint.MountID != "mount-1" || sprint.OwnerID != "owner-1" {
		t.Fatalf("sprint = %+v, want the first sprint of mount-1", sprint)
	}
	if sprint.Cost != 10 || sprint.StaminaAfter != 90 || sprint.Sequence != 1 || sprint.Generation != 1 || sprint.CooldownUntil != 3 {
		t.Fatalf("sprint = %+v, want ten stamina spent and a cooldown until generation 3", sprint)
	}
	if got := ledger.Stamina("mount-1"); got != 90 {
		t.Fatalf("Stamina(mount-1) = %d, want 90", got)
	}
	if stored, ok := ledger.Mount("mount-1"); !ok || stored.Stamina != 90 || stored.CooldownUntil != 3 {
		t.Fatalf("Mount(mount-1) = %+v/%v, want the post-sprint record", stored, ok)
	}
	if stored, ok := ledger.SprintRecord("sprint-1"); !ok || stored.StaminaAfter != 90 {
		t.Fatalf("SprintRecord(sprint-1) = %+v/%v, want the stored sprint", stored, ok)
	}
	if sprints := ledger.Sprints("mount-1"); len(sprints) != 1 || sprints[0].SprintID != "sprint-1" {
		t.Fatalf("Sprints(mount-1) = %+v, want sprint-1", sprints)
	}
	cooldown, ok := ledger.Cooldown("mount-1")
	if !ok || cooldown.MountID != "mount-1" || cooldown.ReadyAt != 3 || cooldown.Generation != 1 {
		t.Fatalf("Cooldown(mount-1) = %+v/%v, want readiness at generation 3", cooldown, ok)
	}
	if cooling := ledger.Cooling(); len(cooling) != 1 || cooling[0].MountID != "mount-1" {
		t.Fatalf("Cooling() = %+v, want the pending cooldown", cooling)
	}
	if ready := ledger.ReadyMounts(); len(ready) != 0 {
		t.Fatalf("ReadyMounts() = %+v, want the cooling mount excluded", ready)
	}
	stats := ledger.Stats()
	if stats.Mounts != 1 || stats.Sprints != 1 || stats.Cooldowns != 1 {
		t.Fatalf("Stats() = %+v, want one mount, one sprint and one cooldown", stats)
	}
	if stats.Registered != 1 || stats.Sprinted != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one registration and one sprint", stats)
	}
}

func TestSprintRequiresFreshStaminaAndNoCooldown(t *testing.T) {
	ledger := newMountLedger(t)
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	mustSprint(t, ledger, "mount-1")
	if _, err := ledger.Sprint("mount-1"); !errors.Is(err, impl.ErrCoolingDown) {
		t.Fatalf("sprint while cooling = %v, want ErrCoolingDown", err)
	}
	if err := ledger.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3): %v", err)
	}
	second := mustSprint(t, ledger, "mount-1")
	if second.SprintID != "sprint-2" || second.StaminaAfter != 80 || second.CooldownUntil != 5 {
		t.Fatalf("second sprint = %+v, want 80 stamina and a cooldown until generation 5", second)
	}
	low := testMountConfig()
	low.MaxStamina = 10
	low.SprintCost = 20
	weak := impl.NewMountStaminaLedger(low)
	mustRegisterMount(t, weak, "mount-1", "owner-1", "pony")
	if _, err := weak.Sprint("mount-1"); !errors.Is(err, impl.ErrStamina) {
		t.Fatalf("sprint without enough stamina = %v, want ErrStamina", err)
	}
	if got := weak.Stamina("mount-1"); got != 10 {
		t.Fatalf("Stamina(mount-1) after rejected sprint = %d, want 10", got)
	}
	if stats := weak.Stats(); stats.Sprinted != 0 || stats.Rejected != 1 {
		t.Fatalf("weak ledger stats = %+v, want no sprint and one rejection", stats)
	}
	if stats := ledger.Stats(); stats.Sprinted != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two sprints and one rejection", stats)
	}
}

func TestRegenerateRefillsStamina(t *testing.T) {
	ledger := newMountLedger(t)
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	mustSprint(t, ledger, "mount-1")
	refilled, err := ledger.Regenerate("mount-1", 3)
	if err != nil {
		t.Fatalf("Regenerate: %v", err)
	}
	if refilled.Stamina != 100 || refilled.CooldownUntil != 3 {
		t.Fatalf("regenerated mount = %+v, want stamina capped at 100 without touching the cooldown", refilled)
	}
	if _, err := ledger.Regenerate("mount-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Regenerate(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Regenerate("mount-9", 1); !errors.Is(err, impl.ErrMountMissing) {
		t.Fatalf("Regenerate of an unknown mount = %v, want ErrMountMissing", err)
	}
	if err := ledger.RetireMount("mount-1"); err != nil {
		t.Fatalf("RetireMount: %v", err)
	}
	if _, err := ledger.Regenerate("mount-1", 1); !errors.Is(err, impl.ErrMountRetired) {
		t.Fatalf("Regenerate of a retired mount = %v, want ErrMountRetired", err)
	}
	stats := ledger.Stats()
	if stats.Regenerated != 1 || stats.StaminaRestored != 10 || stats.Retired != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one regeneration and three rejections", stats)
	}
}

func TestOwnerQuotaLimitsMountRegistration(t *testing.T) {
	cfg := testMountConfig()
	cfg.MaxMountsPerOwner = 1
	ledger := impl.NewMountStaminaLedger(cfg)
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	if _, err := ledger.RegisterMount(impl.MountRequest{MountID: "mount-2", OwnerID: "owner-1", SpeciesID: "bear"}); !errors.Is(err, impl.ErrOwnerLimit) {
		t.Fatalf("second mount for the same owner = %v, want ErrOwnerLimit", err)
	}
	mustRegisterMount(t, ledger, "mount-3", "owner-2", "cat")
	if err := ledger.SetOwnerLimit("owner-1", 2); err != nil {
		t.Fatalf("SetOwnerLimit: %v", err)
	}
	mustRegisterMount(t, ledger, "mount-2", "owner-1", "bear")
	if got := ledger.OwnerUsage("owner-1"); got != 2 {
		t.Fatalf("OwnerUsage(owner-1) = %d, want 2", got)
	}
	if err := ledger.SetOwnerLimit("owner-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetOwnerLimit(0) = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Registered != 3 || stats.Rejected != 2 || stats.Mounts != 3 {
		t.Fatalf("Stats() = %+v, want three mounts and two rejections", stats)
	}
}

func TestSprintLogKeepsSequence(t *testing.T) {
	ledger := newMountLedger(t)
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	first := mustSprint(t, ledger, "mount-1")
	if err := ledger.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3): %v", err)
	}
	second := mustSprint(t, ledger, "mount-1")
	if err := ledger.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo(5): %v", err)
	}
	third := mustSprint(t, ledger, "mount-1")
	if first.SprintID != "sprint-1" || second.SprintID != "sprint-2" || third.SprintID != "sprint-3" {
		t.Fatalf("sprint identifiers = %s, %s, %s, want sprint-1 through sprint-3", first.SprintID, second.SprintID, third.SprintID)
	}
	if second.Sequence != 2 || third.Sequence != 3 {
		t.Fatalf("sprint sequences = %d and %d, want 2 and 3", second.Sequence, third.Sequence)
	}
	sprints := ledger.Sprints("mount-1")
	if len(sprints) != 3 {
		t.Fatalf("Sprints(mount-1) length = %d, want 3", len(sprints))
	}
	if sprints[0].SprintID != "sprint-1" || sprints[1].SprintID != "sprint-2" || sprints[2].SprintID != "sprint-3" {
		t.Fatalf("Sprints(mount-1) = %+v, want sequence order", sprints)
	}
	if stored, ok := ledger.SprintRecord("sprint-2"); !ok || stored.StaminaAfter != 80 {
		t.Fatalf("SprintRecord(sprint-2) = %+v/%v, want the second sprint", stored, ok)
	}
	if _, ok := ledger.SprintRecord("sprint-9"); ok {
		t.Fatal("SprintRecord reported a sprint that was never run")
	}
	stats := ledger.Stats()
	if stats.Sprinted != 3 || stats.Sprints != 3 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three accepted sprints", stats)
	}
}

func TestCooldownIndexReportsReadiness(t *testing.T) {
	ledger := newMountLedger(t)
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	mustRegisterMount(t, ledger, "mount-2", "owner-2", "bear")
	mustSprint(t, ledger, "mount-1")
	mustSprint(t, ledger, "mount-2")
	if got := ledger.Cooling(); len(got) != 2 {
		t.Fatalf("Cooling() = %+v, want two pending cooldowns", got)
	}
	if got := ledger.ReadyMounts(); len(got) != 0 {
		t.Fatalf("ReadyMounts() = %+v, want both mounts cooling", got)
	}
	if err := ledger.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3): %v", err)
	}
	if got := ledger.Cooling(); len(got) != 0 {
		t.Fatalf("Cooling() = %+v, want no pending cooldowns at generation 3", got)
	}
	if _, ok := ledger.Cooldown("mount-1"); ok {
		t.Fatal("Cooldown reported a cooldown that already ran out")
	}
	ready := ledger.ReadyMounts()
	if len(ready) != 2 || ready[0].MountID != "mount-1" || ready[1].MountID != "mount-2" {
		t.Fatalf("ReadyMounts() = %+v, want both mounts ready in identifier order", ready)
	}
	report, err := ledger.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 2 || report.Cleared != 2 || report.Remaining != 0 || report.BudgetLeft != 14 {
		t.Fatalf("Sweep = %+v, want both cooldowns cleared", report)
	}
	if got := ledger.LastSweep(); got != report {
		t.Fatalf("LastSweep() = %+v, want %+v", got, report)
	}
	if stats := ledger.Stats(); stats.Swept != 1 || stats.Cooldowns != 0 {
		t.Fatalf("Stats() = %+v, want one sweep and no pending cooldown", stats)
	}
}

func TestSweepClearsCooldownsWithinBudget(t *testing.T) {
	cfg := testMountConfig()
	cfg.MaxMounts = 100
	cfg.SweepBudget = 16
	ledger := impl.NewMountStaminaLedger(cfg)
	for i := 0; i < 40; i++ {
		mountID := fmt.Sprintf("mount-%02d", i)
		mustRegisterMount(t, ledger, mountID, fmt.Sprintf("owner-%02d", i), "wolf")
		mustSprint(t, ledger, mountID)
	}
	if err := ledger.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3): %v", err)
	}
	cleared := 0
	rounds := 0
	for cleared < 40 && rounds < 8 {
		report, err := ledger.Sweep()
		if err != nil {
			t.Fatalf("Sweep round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep round %d examined %d cooldowns, want at most %d", rounds, report.Examined, cfg.SweepBudget)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep round %d left %d of the budget, want %d", rounds, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		if report.Remaining != 40-cleared-report.Cleared {
			t.Fatalf("Sweep round %d = %+v, want the pending remainder after the pass", rounds, report)
		}
		cleared += report.Cleared
		rounds++
	}
	if cleared != 40 {
		t.Fatalf("sweep cleared %d cooldowns, want 40", cleared)
	}
	if rounds < 3 {
		t.Fatalf("40 cooldowns were cleared in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := ledger.Cooling(); len(got) != 0 {
		t.Fatalf("Cooling() = %+v, want no pending cooldowns", got)
	}
	stats := ledger.Stats()
	if stats.Cooldowns != 0 || stats.Swept != int64(rounds) || stats.Sprinted != 40 {
		t.Fatalf("Stats() = %+v, want 40 sprints and %d sweeps", stats, rounds)
	}
}

func TestRetireMountReleasesResources(t *testing.T) {
	ledger := newMountLedger(t)
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	mustSprint(t, ledger, "mount-1")
	if err := ledger.RetireMount("mount-1"); err != nil {
		t.Fatalf("RetireMount: %v", err)
	}
	retired, ok := ledger.Mount("mount-1")
	if !ok || retired.Status != impl.MountRetired || retired.Stamina != 90 {
		t.Fatalf("Mount(mount-1) = %+v/%v, want the retired record", retired, ok)
	}
	if got := ledger.MountCount(); got != 0 {
		t.Fatalf("MountCount() = %d, want 0 live mounts", got)
	}
	if got := ledger.OwnerUsage("owner-1"); got != 0 {
		t.Fatalf("OwnerUsage(owner-1) = %d, want the budget released", got)
	}
	if _, err := ledger.Sprint("mount-1"); !errors.Is(err, impl.ErrMountRetired) {
		t.Fatalf("Sprint of a retired mount = %v, want ErrMountRetired", err)
	}
	if _, ok := ledger.Cooldown("mount-1"); ok {
		t.Fatal("Cooldown still reports a retired mount")
	}
	if got := ledger.Cooling(); len(got) != 0 {
		t.Fatalf("Cooling() = %+v, want no cooldown after retirement", got)
	}
	if sprints := ledger.Sprints("mount-1"); len(sprints) != 1 {
		t.Fatalf("Sprints(mount-1) = %+v, want the retained sprint", sprints)
	}
	if _, err := ledger.RegisterMount(impl.MountRequest{MountID: "mount-1", OwnerID: "owner-1", SpeciesID: "wolf"}); !errors.Is(err, impl.ErrMountExists) {
		t.Fatalf("re-registering a retired mount = %v, want ErrMountExists", err)
	}
	stats := ledger.Stats()
	if stats.Mounts != 0 || stats.Retired != 1 || stats.Rejected != 2 || stats.Sprinted != 1 {
		t.Fatalf("Stats() = %+v, want one retired mount and two rejections", stats)
	}
}

func TestSnapshotRestoresMountLedger(t *testing.T) {
	ledger := newMountLedger(t)
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	mustRegisterMount(t, ledger, "mount-2", "owner-1", "bear")
	mustSprint(t, ledger, "mount-1")
	mustSprint(t, ledger, "mount-2")
	if _, err := ledger.Regenerate("mount-2", 1); err != nil {
		t.Fatalf("Regenerate: %v", err)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMountStaminaLedger(impl.MountConfig{
		MaxMounts:         4,
		MaxStamina:        10,
		SprintCost:        1,
		SprintCooldown:    9,
		RegenPerTick:      1,
		MaxMountsPerOwner: 1,
		SweepBudget:       2,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testMountConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.MountCount(); got != 2 {
		t.Fatalf("MountCount() after restore = %d, want 2", got)
	}
	if got := fresh.Stamina("mount-1"); got != 90 {
		t.Fatalf("Stamina(mount-1) after restore = %d, want 90", got)
	}
	if got := fresh.Stamina("mount-2"); got != 95 {
		t.Fatalf("Stamina(mount-2) after restore = %d, want 95", got)
	}
	cooldown, ok := fresh.Cooldown("mount-1")
	if !ok || cooldown.ReadyAt != 3 {
		t.Fatalf("Cooldown(mount-1) after restore = %+v/%v, want readiness at generation 3", cooldown, ok)
	}
	if sprints := fresh.Sprints("mount-1"); len(sprints) != 1 || sprints[0].SprintID != "sprint-1" {
		t.Fatalf("Sprints(mount-1) after restore = %+v, want sprint-1", sprints)
	}
	if err := fresh.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3) after restore: %v", err)
	}
	third := mustSprint(t, fresh, "mount-1")
	if third.SprintID != "sprint-3" || third.StaminaAfter != 80 {
		t.Fatalf("sprint after restore = %+v, want sprint-3 at 80 stamina", third)
	}
	stats := fresh.Stats()
	if stats.Sprinted != 3 || stats.Sprints != 3 || stats.Mounts != 2 {
		t.Fatalf("Stats() after restore = %+v, want the counters to continue", stats)
	}
}

func TestRestoreRejectsUnreadableMountPayload(t *testing.T) {
	ledger := newMountLedger(t)
	mustRegisterMount(t, ledger, "mount-1", "owner-1", "wolf")
	mustSprint(t, ledger, "mount-1")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := ledger.Stamina("mount-1"); got != 90 {
			t.Fatalf("Stamina(mount-1) after rejected payload %d = %d, want 90", i, got)
		}
		if cooldown, ok := ledger.Cooldown("mount-1"); !ok || cooldown.ReadyAt != 3 {
			t.Fatalf("Cooldown(mount-1) after rejected payload %d = %+v/%v, want readiness at generation 3", i, cooldown, ok)
		}
		if sprints := ledger.Sprints("mount-1"); len(sprints) != 1 {
			t.Fatalf("Sprints(mount-1) after rejected payload %d = %+v, want one sprint", i, sprints)
		}
	}
	if err := ledger.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3): %v", err)
	}
	second := mustSprint(t, ledger, "mount-1")
	if second.StaminaAfter != 80 {
		t.Fatalf("sprint after rejected payloads = %+v, want 80 stamina", second)
	}
	if stats := ledger.Stats(); stats.Sprinted != 2 || stats.Mounts != 1 {
		t.Fatalf("Stats() = %+v, want the ledger still usable", stats)
	}
}

func TestParallelSprintsForSeparateMounts(t *testing.T) {
	ledger := newMountLedger(t)
	const mounts = 6
	for i := 0; i < mounts; i++ {
		mustRegisterMount(t, ledger, fmt.Sprintf("mount-%d", i), fmt.Sprintf("owner-%d", i), fmt.Sprintf("species-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, mounts)
	for i := 0; i < mounts; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			if _, err := ledger.Sprint(fmt.Sprintf("mount-%d", worker)); err != nil {
				failures <- err
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("Sprint: %v", err)
	}
	for i := 0; i < mounts; i++ {
		if got := ledger.Stamina(fmt.Sprintf("mount-%d", i)); got != 90 {
			t.Fatalf("Stamina(mount-%d) = %d, want 90", i, got)
		}
		if sprints := ledger.Sprints(fmt.Sprintf("mount-%d", i)); len(sprints) != 1 {
			t.Fatalf("Sprints(mount-%d) = %+v, want one sprint", i, sprints)
		}
	}
	if got := ledger.Cooling(); len(got) != mounts {
		t.Fatalf("Cooling() length = %d, want %d pending cooldowns", len(got), mounts)
	}
	stats := ledger.Stats()
	if stats.Mounts != mounts || stats.Sprints != mounts || stats.Cooldowns != mounts {
		t.Fatalf("Stats() = %+v, want %d mounts with one sprint each", stats, mounts)
	}
	if stats.Sprinted != mounts || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d accepted sprints and no rejection", stats, mounts)
	}
}
