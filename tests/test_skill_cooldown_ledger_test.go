package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-skill-cooldown-ledger"
)

func testCooldownConfig() impl.CooldownConfig {
	return impl.CooldownConfig{
		MaxSkills:    16,
		MaxCharges:   3,
		RegenTicks:   10,
		MaxScanSteps: 32,
	}
}

func newCooldownLedger(t *testing.T) *impl.SkillCooldownLedger {
	t.Helper()
	l := impl.NewSkillCooldownLedger(testCooldownConfig())
	if err := l.AdvanceTo(100); err != nil {
		t.Fatalf("AdvanceTo(100): %v", err)
	}
	return l
}

func mustRegisterSkill(t *testing.T, l *impl.SkillCooldownLedger, spec impl.SkillSpec) {
	t.Helper()
	if err := l.RegisterSkill(spec); err != nil {
		t.Fatalf("RegisterSkill(%+v): %v", spec, err)
	}
}

func TestCooldownRegisterBindsSkillFields(t *testing.T) {
	l := newCooldownLedger(t)
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "fireball", MaxCharges: 2, RegenTicks: 5})

	stored, ok := l.Lookup("fireball")
	if !ok {
		t.Fatal("Lookup(fireball) = false, want the registered skill")
	}
	if stored.SkillID != "fireball" || stored.MaxCharges != 2 || stored.RegenTicks != 5 {
		t.Fatalf("stored skill = %+v, want the registered profile", stored)
	}
	if stored.Charges != 2 || !stored.Ready || stored.NextChargeTick != 0 {
		t.Fatalf("stored charges = %+v, want a full and ready skill", stored)
	}
	status, err := l.Ready("fireball")
	if err != nil {
		t.Fatalf("Ready(fireball): %v", err)
	}
	if status != stored {
		t.Fatalf("Ready(fireball) = %+v, want %+v", status, stored)
	}
	if stats := l.Stats(); stats.Skills != 1 || stats.ReadyChecks != 1 {
		t.Fatalf("stats = %+v, want one skill and one availability check", stats)
	}
}

func TestCooldownConfigureReplacesBounds(t *testing.T) {
	l := impl.NewSkillCooldownLedger(testCooldownConfig())
	next := impl.CooldownConfig{MaxSkills: 32, MaxCharges: 5, RegenTicks: 8, MaxScanSteps: 32}
	if err := l.Configure(next); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := l.Config(); got != next {
		t.Fatalf("Config() = %+v, want %+v", got, next)
	}
	if err := l.Configure(impl.CooldownConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := l.Config(); got != next {
		t.Fatalf("Config() after rejected configure = %+v, want %+v", got, next)
	}
}

func TestCooldownAdvanceMovesLedgerClock(t *testing.T) {
	l := impl.NewSkillCooldownLedger(testCooldownConfig())
	if err := l.AdvanceTo(50); err != nil {
		t.Fatalf("AdvanceTo(50): %v", err)
	}
	if got := l.NowTick(); got != 50 {
		t.Fatalf("NowTick() = %d, want 50", got)
	}
	if err := l.AdvanceTo(40); !errors.Is(err, impl.ErrTickRegression) {
		t.Fatalf("AdvanceTo(40) error = %v, want ErrTickRegression", err)
	}
	if got := l.NowTick(); got != 50 {
		t.Fatalf("NowTick() after rejected advance = %d, want 50", got)
	}
	if got := l.Stats().NowTick; got != 50 {
		t.Fatalf("stats tick = %d, want 50", got)
	}
}

func TestCooldownUseConsumesChargeAndSchedulesRecharge(t *testing.T) {
	l := newCooldownLedger(t)
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "fireball", MaxCharges: 2, RegenTicks: 10})

	result, err := l.Use("fireball")
	if err != nil {
		t.Fatalf("Use(fireball): %v", err)
	}
	if result.SkillID != "fireball" || result.MaxCharges != 2 || result.RegenTicks != 10 {
		t.Fatalf("use result = %+v, want the registered profile", result)
	}
	if result.Charges != 1 || !result.Ready || result.NextChargeTick != 110 {
		t.Fatalf("use result = %+v, want one charge left and the next charge at tick 110", result)
	}
	stored, ok := l.Lookup("fireball")
	if !ok || stored.Charges != 1 || stored.NextChargeTick != 110 {
		t.Fatalf("stored skill = %+v/%v, want one charge left", stored, ok)
	}
	if stats := l.Stats(); stats.Uses != 1 || stats.Skills != 1 {
		t.Fatalf("stats = %+v, want one use and one registered skill", stats)
	}
}

func TestCooldownRechargeReplenishesAtInterval(t *testing.T) {
	l := newCooldownLedger(t)
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "fireball", MaxCharges: 2, RegenTicks: 10})
	if _, err := l.Use("fireball"); err != nil {
		t.Fatalf("first Use: %v", err)
	}
	if _, err := l.Use("fireball"); err != nil {
		t.Fatalf("second Use: %v", err)
	}
	status, err := l.Ready("fireball")
	if err != nil {
		t.Fatalf("Ready after two uses: %v", err)
	}
	if status.Charges != 0 || status.Ready || status.NextChargeTick != 110 {
		t.Fatalf("status = %+v, want an empty skill waiting for tick 110", status)
	}
	if err := l.AdvanceTo(105); err != nil {
		t.Fatalf("AdvanceTo(105): %v", err)
	}
	status, err = l.Ready("fireball")
	if err != nil {
		t.Fatalf("Ready at tick 105: %v", err)
	}
	if status.Charges != 0 || status.NextChargeTick != 110 {
		t.Fatalf("status at tick 105 = %+v, want no charge before tick 110", status)
	}
	if err := l.AdvanceTo(110); err != nil {
		t.Fatalf("AdvanceTo(110): %v", err)
	}
	status, err = l.Ready("fireball")
	if err != nil {
		t.Fatalf("Ready at tick 110: %v", err)
	}
	if status.Charges != 1 || !status.Ready || status.NextChargeTick != 120 {
		t.Fatalf("status at tick 110 = %+v, want one charge and the next at 120", status)
	}
	if err := l.AdvanceTo(120); err != nil {
		t.Fatalf("AdvanceTo(120): %v", err)
	}
	status, err = l.Ready("fireball")
	if err != nil {
		t.Fatalf("Ready at tick 120: %v", err)
	}
	if status.Charges != 2 || !status.Ready || status.NextChargeTick != 0 {
		t.Fatalf("status at tick 120 = %+v, want a full skill", status)
	}
	if stats := l.Stats(); stats.Recharged != 2 {
		t.Fatalf("recharge count = %d, want 2", stats.Recharged)
	}
}

func TestCooldownSkillsRechargeIndependently(t *testing.T) {
	l := newCooldownLedger(t)
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "blink", MaxCharges: 1, RegenTicks: 5})
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "shield", MaxCharges: 1, RegenTicks: 10})
	if _, err := l.Use("blink"); err != nil {
		t.Fatalf("Use(blink): %v", err)
	}
	if _, err := l.Use("shield"); err != nil {
		t.Fatalf("Use(shield): %v", err)
	}
	if err := l.AdvanceTo(105); err != nil {
		t.Fatalf("AdvanceTo(105): %v", err)
	}
	blink, err := l.Ready("blink")
	if err != nil {
		t.Fatalf("Ready(blink): %v", err)
	}
	if blink.Charges != 1 || !blink.Ready || blink.NextChargeTick != 0 {
		t.Fatalf("blink = %+v, want its fast recovery to be complete", blink)
	}
	shield, err := l.Ready("shield")
	if err != nil {
		t.Fatalf("Ready(shield): %v", err)
	}
	if shield.Charges != 0 || shield.Ready || shield.NextChargeTick != 110 {
		t.Fatalf("shield = %+v, want it still waiting for tick 110", shield)
	}
	if err := l.AdvanceTo(110); err != nil {
		t.Fatalf("AdvanceTo(110): %v", err)
	}
	shield, err = l.Ready("shield")
	if err != nil {
		t.Fatalf("Ready(shield) at tick 110: %v", err)
	}
	if shield.Charges != 1 || !shield.Ready || shield.NextChargeTick != 0 {
		t.Fatalf("shield at tick 110 = %+v, want its slow recovery to be complete", shield)
	}
}

func TestCooldownRemoveSkillDropsLedgerEntry(t *testing.T) {
	l := newCooldownLedger(t)
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "fireball", MaxCharges: 2, RegenTicks: 10})
	if err := l.RemoveSkill("fireball"); err != nil {
		t.Fatalf("RemoveSkill(fireball): %v", err)
	}
	if _, ok := l.Lookup("fireball"); ok {
		t.Fatal("removed skill is still visible")
	}
	if err := l.RemoveSkill("fireball"); !errors.Is(err, impl.ErrSkillNotFound) {
		t.Fatalf("second RemoveSkill error = %v, want ErrSkillNotFound", err)
	}
	if _, err := l.Use("fireball"); !errors.Is(err, impl.ErrSkillNotFound) {
		t.Fatalf("Use after removal error = %v, want ErrSkillNotFound", err)
	}
	if stats := l.Stats(); stats.Skills != 0 {
		t.Fatalf("skill count = %d, want 0 after removal", stats.Skills)
	}
}

func TestCooldownRejectsUnknownSkill(t *testing.T) {
	l := newCooldownLedger(t)
	if _, err := l.Use("ghost"); !errors.Is(err, impl.ErrSkillNotFound) {
		t.Fatalf("Use(ghost) error = %v, want ErrSkillNotFound", err)
	}
	if _, err := l.Ready("ghost"); !errors.Is(err, impl.ErrSkillNotFound) {
		t.Fatalf("Ready(ghost) error = %v, want ErrSkillNotFound", err)
	}
	if stats := l.Stats(); stats.Skills != 0 || stats.RejectedUses != 1 {
		t.Fatalf("stats = %+v, want no skills and one rejected use", stats)
	}
}

func TestCooldownRejectsDuplicateRegistration(t *testing.T) {
	l := newCooldownLedger(t)
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "fireball", MaxCharges: 2, RegenTicks: 10})
	if err := l.RegisterSkill(impl.SkillSpec{SkillID: "fireball", MaxCharges: 3, RegenTicks: 5}); !errors.Is(err, impl.ErrSkillExists) {
		t.Fatalf("duplicate RegisterSkill error = %v, want ErrSkillExists", err)
	}
	if stats := l.Stats(); stats.Skills != 1 {
		t.Fatalf("skill count = %d, want 1", stats.Skills)
	}
	stored, ok := l.Lookup("fireball")
	if !ok || stored.MaxCharges != 2 || stored.RegenTicks != 10 {
		t.Fatalf("stored skill = %+v/%v, want the original registration", stored, ok)
	}
}

func TestCooldownRejectsBlankSkillIdentity(t *testing.T) {
	l := newCooldownLedger(t)
	cases := []impl.SkillSpec{
		{SkillID: "", MaxCharges: 1, RegenTicks: 5},
		{SkillID: "   ", MaxCharges: 1, RegenTicks: 5},
		{SkillID: "fireball", MaxCharges: -1, RegenTicks: 5},
		{SkillID: "frost", MaxCharges: 9, RegenTicks: 5},
	}
	for _, spec := range cases {
		if err := l.RegisterSkill(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterSkill(%+v) error = %v, want ErrInvalidArgument", spec, err)
		}
	}
	if stats := l.Stats(); stats.Skills != 0 {
		t.Fatalf("skill count = %d, want no skill after rejected registrations", stats.Skills)
	}
}

func TestCooldownReadyStaysWithinComparisonBudget(t *testing.T) {
	cfg := testCooldownConfig()
	cfg.MaxSkills = 8192
	l := impl.NewSkillCooldownLedger(cfg)
	if err := l.AdvanceTo(100); err != nil {
		t.Fatalf("AdvanceTo(100): %v", err)
	}
	for i := 0; i < 8192; i++ {
		id := fmt.Sprintf("skill-%04d", i)
		if err := l.RegisterSkill(impl.SkillSpec{SkillID: id, MaxCharges: 1, RegenTicks: 10}); err != nil {
			t.Fatalf("RegisterSkill(%s): %v", id, err)
		}
	}
	for i := 0; i < 8192; i++ {
		id := fmt.Sprintf("skill-%04d", i)
		status, err := l.Ready(id)
		if err != nil {
			t.Fatalf("Ready(%s): %v", id, err)
		}
		if status.Charges != 1 || !status.Ready {
			t.Fatalf("status of %s = %+v, want a full ready skill", id, status)
		}
		if got := l.Stats().LastReadyComparisons; got > cfg.MaxScanSteps {
			t.Fatalf("availability check for %s inspected %d entries, want at most %d", id, got, cfg.MaxScanSteps)
		}
	}
	if stats := l.Stats(); stats.Skills != 8192 || stats.ReadyChecks != 8192 {
		t.Fatalf("stats = %+v, want 8192 skills and 8192 availability checks", stats)
	}
}

func TestCooldownRejectsSkillTableOverflow(t *testing.T) {
	cfg := testCooldownConfig()
	cfg.MaxSkills = 2
	l := impl.NewSkillCooldownLedger(cfg)
	if err := l.AdvanceTo(100); err != nil {
		t.Fatalf("AdvanceTo(100): %v", err)
	}
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "blink", MaxCharges: 1, RegenTicks: 5})
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "shield", MaxCharges: 1, RegenTicks: 10})
	if err := l.RegisterSkill(impl.SkillSpec{SkillID: "heal", MaxCharges: 1, RegenTicks: 5}); !errors.Is(err, impl.ErrSkillTableFull) {
		t.Fatalf("over-capacity RegisterSkill error = %v, want ErrSkillTableFull", err)
	}
	if stats := l.Stats(); stats.Skills != 2 {
		t.Fatalf("skill count = %d, want 2", stats.Skills)
	}
}

func TestCooldownHandoverKeepsChargeProfile(t *testing.T) {
	l := newCooldownLedger(t)
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "ember", MaxCharges: 2, RegenTicks: 10})
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "frost", MaxCharges: 2, RegenTicks: 10})
	if _, err := l.Use("ember"); err != nil {
		t.Fatalf("Use(ember): %v", err)
	}
	if err := l.AdvanceTo(130); err != nil {
		t.Fatalf("AdvanceTo(130): %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := impl.NewSkillCooldownLedger(impl.CooldownConfig{MaxSkills: 32, MaxCharges: 5, RegenTicks: 4, MaxScanSteps: 32})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.NowTick(); got != 130 {
		t.Fatalf("restored tick = %d, want 130", got)
	}
	if got := restored.Generation(); got != l.Generation()+1 {
		t.Fatalf("restored generation = %d, want %d", got, l.Generation()+1)
	}
	frost, ok := restored.Lookup("frost")
	if !ok || frost.MaxCharges != 2 || frost.RegenTicks != 10 || frost.Charges != 2 {
		t.Fatalf("restored frost = %+v/%v, want a full two charge skill", frost, ok)
	}
	if err := restored.RegisterSkill(impl.SkillSpec{SkillID: "spark", MaxCharges: 1, RegenTicks: 10}); err != nil {
		t.Fatalf("RegisterSkill(spark) after restore: %v", err)
	}
	spark, ok := restored.Lookup("spark")
	if !ok || spark.MaxCharges != 1 || spark.Charges != 1 || !spark.Ready || spark.NextChargeTick != 0 {
		t.Fatalf("spark after restore = %+v/%v, want a newly registered ready skill", spark, ok)
	}
	if stats := restored.Stats(); stats.NowTick != 130 || stats.Skills != 3 || stats.Uses != 1 {
		t.Fatalf("restored stats = %+v, want tick 130, three skills and one use", stats)
	}
}

func TestCooldownRejectsUnreadableArchive(t *testing.T) {
	l := newCooldownLedger(t)
	mustRegisterSkill(t, l, impl.SkillSpec{SkillID: "fireball", MaxCharges: 2, RegenTicks: 10})
	if _, err := l.Use("fireball"); err != nil {
		t.Fatalf("Use(fireball): %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(truncated) error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(bad json) error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := l.Lookup("fireball"); !ok {
		t.Fatal("rejected restore removed the registered skill")
	}
	if stats := l.Stats(); stats.NowTick != 100 || stats.Skills != 1 || stats.Uses != 1 {
		t.Fatalf("stats after rejected restores = %+v, want the original tick, skill and use count", stats)
	}
}

func TestCooldownUseOnSeparateSkillsStaysIndependent(t *testing.T) {
	l := newCooldownLedger(t)
	for i := 0; i < 8; i++ {
		mustRegisterSkill(t, l, impl.SkillSpec{
			SkillID:    fmt.Sprintf("skill-%d", i),
			MaxCharges: 3,
			RegenTicks: 10,
		})
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			if _, err := l.Use(fmt.Sprintf("skill-%d", index)); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Use: %v", err)
	}
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("skill-%d", i)
		stored, ok := l.Lookup(id)
		if !ok || stored.Charges != 2 {
			t.Fatalf("stored %s = %+v/%v, want two charges left", id, stored, ok)
		}
	}
	if stats := l.Stats(); stats.Uses != 8 || stats.Skills != 8 {
		t.Fatalf("stats = %+v, want eight uses across eight skills", stats)
	}
}
