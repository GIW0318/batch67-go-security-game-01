package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-18"
)

func defaultLifestealConfig() impl.LifestealConfig {
	return impl.LifestealConfig{
		PerHitCap:           50,
		PerSecondCap:        60,
		WindowFrames:        3,
		MaxReductionPercent: 90,
	}
}

func mustRegisterLifestealActor(t *testing.T, w *impl.LifestealConversionWarden, id string, max int) {
	t.Helper()
	if err := w.RegisterActor(id, max); err != nil {
		t.Fatalf("RegisterActor(%q, %d) failed: %v", id, max, err)
	}
}

func mustRegisterLifestealSource(t *testing.T, w *impl.LifestealConversionWarden, id string, rate int) {
	t.Helper()
	if err := w.RegisterSource(id, rate); err != nil {
		t.Fatalf("RegisterSource(%q, %d) failed: %v", id, rate, err)
	}
}

func lifestealEvent(id string, sequence int) impl.DamageEvent {
	return impl.DamageEvent{
		EventID:    id,
		AttackerID: "hero",
		SourceID:   "blade",
		TargetID:   "dummy",
		Amount:     100,
		Shielded:   0,
		LifeBefore: 1000,
		Sequence:   sequence,
	}
}

func mustSettleLifesteal(t *testing.T, w *impl.LifestealConversionWarden, ev impl.DamageEvent) impl.LifestealResult {
	t.Helper()
	result, err := w.SettleDamage(ev)
	if err != nil {
		t.Fatalf("SettleDamage(%q) failed: %v", ev.EventID, err)
	}
	return result
}

func TestRegisterActorAndHealthValidation(t *testing.T) {
	w := impl.NewLifestealConversionWarden(defaultLifestealConfig())
	if err := w.RegisterActor("", 100); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank actor error = %v, want ErrInvalidRequest", err)
	}
	if err := w.RegisterActor("hero", 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero max health error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterLifestealActor(t, w, "hero", 100)
	if err := w.RegisterActor("hero", 100); !errors.Is(err, impl.ErrActorExists) {
		t.Fatalf("duplicate actor error = %v, want ErrActorExists", err)
	}
	health, err := w.Health("hero")
	if err != nil {
		t.Fatalf("Health(hero) failed: %v", err)
	}
	if health != 100 {
		t.Fatalf("initial health = %d, want 100", health)
	}
	if err := w.SetHealth("hero", 40); err != nil {
		t.Fatalf("SetHealth(40) failed: %v", err)
	}
	if health, err = w.Health("hero"); err != nil || health != 40 {
		t.Fatalf("health after set = %d, %v, want 40", health, err)
	}
	if err := w.SetHealth("hero", -1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative health error = %v, want ErrInvalidRequest", err)
	}
	if err := w.SetHealth("hero", 101); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("over max health error = %v, want ErrInvalidRequest", err)
	}
	if _, err := w.Health("ghost"); !errors.Is(err, impl.ErrActorUnknown) {
		t.Fatalf("unknown health error = %v, want ErrActorUnknown", err)
	}
}

func TestRegisterSourceValidation(t *testing.T) {
	w := impl.NewLifestealConversionWarden(defaultLifestealConfig())
	if err := w.RegisterSource("", 10); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank source error = %v, want ErrInvalidRequest", err)
	}
	if err := w.RegisterSource("blade", -1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative rate error = %v, want ErrInvalidRequest", err)
	}
	if err := w.RegisterSource("blade", 101); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("over rate error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterLifestealSource(t, w, "blade", 20)
	if err := w.RegisterSource("blade", 20); !errors.Is(err, impl.ErrSourceExists) {
		t.Fatalf("duplicate source error = %v, want ErrSourceExists", err)
	}
}

func TestSettleDamageValidatesAndOrdersEvents(t *testing.T) {
	w := impl.NewLifestealConversionWarden(defaultLifestealConfig())
	mustRegisterLifestealActor(t, w, "hero", 200)
	mustRegisterLifestealSource(t, w, "blade", 20)
	blank := lifestealEvent("", 1)
	if _, err := w.SettleDamage(blank); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank event error = %v, want ErrInvalidRequest", err)
	}
	zero := lifestealEvent("e0", 1)
	zero.Amount = 0
	if _, err := w.SettleDamage(zero); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero amount error = %v, want ErrInvalidRequest", err)
	}
	unknownSource := lifestealEvent("e1", 1)
	unknownSource.SourceID = "ghost"
	if _, err := w.SettleDamage(unknownSource); !errors.Is(err, impl.ErrSourceUnknown) {
		t.Fatalf("unknown source error = %v, want ErrSourceUnknown", err)
	}
	mustRegisterLifestealSource(t, w, "other", 10)
	unknownActor := lifestealEvent("e2", 1)
	unknownActor.SourceID = "other"
	unknownActor.AttackerID = "ghost"
	if _, err := w.SettleDamage(unknownActor); !errors.Is(err, impl.ErrActorUnknown) {
		t.Fatalf("unknown actor error = %v, want ErrActorUnknown", err)
	}
	mustSettleLifesteal(t, w, lifestealEvent("e3", 1))
	older := lifestealEvent("e4", 1)
	if _, err := w.SettleDamage(older); !errors.Is(err, impl.ErrEventOrder) {
		t.Fatalf("older sequence error = %v, want ErrEventOrder", err)
	}
	mustSettleLifesteal(t, w, lifestealEvent("e5", 2))
	if stats := w.Stats(); stats.Events != 2 {
		t.Fatalf("events = %d, want 2", stats.Events)
	}
}

func TestBasicConversionWritesHealing(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 100
	cfg.PerSecondCap = 1000
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 100)
	if err := w.SetHealth("hero", 50); err != nil {
		t.Fatalf("SetHealth failed: %v", err)
	}
	mustRegisterLifestealSource(t, w, "blade", 20)
	result := mustSettleLifesteal(t, w, lifestealEvent("e1", 1))
	if result.Base != 100 || result.Converted != 20 || result.Reduced != 20 || result.Applied != 20 {
		t.Fatalf("result = %+v, want base 100 and 20 healing", result)
	}
	if result.Healing != 20 {
		t.Fatalf("healing = %d, want 20", result.Healing)
	}
	health, err := w.Health("hero")
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if health != 70 {
		t.Fatalf("health = %d, want 70", health)
	}
}

func TestDuplicateEventReturnsFirstResult(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 100
	cfg.PerSecondCap = 1000
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 100)
	if err := w.SetHealth("hero", 50); err != nil {
		t.Fatalf("SetHealth failed: %v", err)
	}
	mustRegisterLifestealSource(t, w, "blade", 20)
	first := mustSettleLifesteal(t, w, lifestealEvent("e1", 1))
	second := mustSettleLifesteal(t, w, lifestealEvent("e1", 1))
	if second != first {
		t.Fatalf("duplicate result = %+v, want the first result %+v", second, first)
	}
	health, err := w.Health("hero")
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if health != 70 {
		t.Fatalf("health after duplicate = %d, want 70", health)
	}
	if stats := w.Stats(); stats.Duplicates != 1 || stats.Events != 1 {
		t.Fatalf("stats after duplicate = %+v, want one duplicate and one event", stats)
	}
}

func TestPerHitCapDropsExcess(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 10
	cfg.PerSecondCap = 1000
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 100)
	if err := w.SetHealth("hero", 50); err != nil {
		t.Fatalf("SetHealth failed: %v", err)
	}
	mustRegisterLifestealSource(t, w, "blade", 50)
	result := mustSettleLifesteal(t, w, lifestealEvent("e1", 1))
	if result.Converted != 50 {
		t.Fatalf("converted = %d, want 50", result.Converted)
	}
	if result.Applied != 10 || result.Dropped != 40 {
		t.Fatalf("result = %+v, want applied 10 and dropped 40", result)
	}
	health, err := w.Health("hero")
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if health != 60 {
		t.Fatalf("health = %d, want 60", health)
	}
}

func TestHealingReductionIsAppliedAndClamped(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 100
	cfg.PerSecondCap = 1000
	cfg.MaxReductionPercent = 90
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 200)
	if err := w.SetHealth("hero", 50); err != nil {
		t.Fatalf("SetHealth failed: %v", err)
	}
	mustRegisterLifestealSource(t, w, "blade", 50)
	if err := w.SetHealReduction("hero", 95); err != nil {
		t.Fatalf("SetHealReduction failed: %v", err)
	}
	first := mustSettleLifesteal(t, w, lifestealEvent("e1", 1))
	if first.Reduced != 5 || first.Applied != 5 {
		t.Fatalf("clamped reduction result = %+v, want 5 healing at the 90 percent ceiling", first)
	}
	if err := w.SetHealReduction("hero", 80); err != nil {
		t.Fatalf("SetHealReduction failed: %v", err)
	}
	second := mustSettleLifesteal(t, w, lifestealEvent("e2", 2))
	if second.Reduced != 10 || second.Applied != 10 {
		t.Fatalf("reduced result = %+v, want 10 healing at 80 percent reduction", second)
	}
	health, err := w.Health("hero")
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if health != 65 {
		t.Fatalf("health = %d, want 65", health)
	}
}

func TestHealthIsClampedAtMaximum(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 100
	cfg.PerSecondCap = 1000
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 100)
	if err := w.SetHealth("hero", 90); err != nil {
		t.Fatalf("SetHealth failed: %v", err)
	}
	mustRegisterLifestealSource(t, w, "blade", 50)
	result := mustSettleLifesteal(t, w, lifestealEvent("e1", 1))
	if result.Applied != 50 {
		t.Fatalf("applied = %d, want 50 before the health ceiling", result.Applied)
	}
	health, err := w.Health("hero")
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if health != 100 {
		t.Fatalf("health = %d, want the maximum 100", health)
	}
}

func TestWindowRolloverResetsAppliedBudget(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 100
	cfg.PerSecondCap = 1000
	cfg.WindowFrames = 3
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 1000)
	mustRegisterLifestealSource(t, w, "blade", 10)
	mustSettleLifesteal(t, w, lifestealEvent("e1", 1))
	mustSettleLifesteal(t, w, lifestealEvent("e2", 2))
	if stats := w.Stats(); stats.WindowApplied != 20 {
		t.Fatalf("window applied = %d, want 20", stats.WindowApplied)
	}
	if _, err := w.AdvanceFrame(2); err != nil {
		t.Fatalf("AdvanceFrame failed: %v", err)
	}
	if stats := w.Stats(); stats.WindowApplied != 20 {
		t.Fatalf("window applied before rollover = %d, want 20", stats.WindowApplied)
	}
	rolled, err := w.AdvanceFrame(1)
	if err != nil {
		t.Fatalf("AdvanceFrame failed: %v", err)
	}
	if rolled != 1 {
		t.Fatalf("rolled windows = %d, want 1", rolled)
	}
	if stats := w.Stats(); stats.WindowApplied != 0 {
		t.Fatalf("window applied after rollover = %d, want 0", stats.WindowApplied)
	}
	mustSettleLifesteal(t, w, lifestealEvent("e3", 3))
	if stats := w.Stats(); stats.WindowApplied != 10 {
		t.Fatalf("window applied after new event = %d, want 10", stats.WindowApplied)
	}
}

func TestStatsTrackEventsAndHealing(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 100
	cfg.PerSecondCap = 1000
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 1000)
	mustRegisterLifestealSource(t, w, "blade", 20)
	event := lifestealEvent("e1", 1)
	event.Amount = 50
	mustSettleLifesteal(t, w, event)
	event = lifestealEvent("e2", 2)
	event.Amount = 50
	mustSettleLifesteal(t, w, event)
	stats := w.Stats()
	if stats.Events != 2 || stats.Applied != 20 || stats.TotalHealing != 20 {
		t.Fatalf("stats = %+v, want two events and 20 total healing", stats)
	}
}

func TestImmuneTargetGetsNoHealing(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 100
	cfg.PerSecondCap = 1000
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 100)
	if err := w.SetHealth("hero", 50); err != nil {
		t.Fatalf("SetHealth failed: %v", err)
	}
	mustRegisterLifestealSource(t, w, "blade", 20)
	if err := w.SetTargetImmune("warden", true); err != nil {
		t.Fatalf("SetTargetImmune failed: %v", err)
	}
	event := lifestealEvent("e1", 1)
	event.TargetID = "warden"
	result := mustSettleLifesteal(t, w, event)
	if !result.Immune {
		t.Fatalf("result = %+v, want the immune flag", result)
	}
	if result.Healing != 0 || result.Applied != 0 {
		t.Fatalf("immune result = %+v, want no healing", result)
	}
	health, err := w.Health("hero")
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if health != 50 {
		t.Fatalf("health = %d, want 50", health)
	}
}

func TestSnapshotRestorePreservesWindow(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 100
	cfg.PerSecondCap = 1000
	cfg.WindowFrames = 3
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 100)
	if err := w.SetHealth("hero", 50); err != nil {
		t.Fatalf("SetHealth failed: %v", err)
	}
	mustRegisterLifestealSource(t, w, "blade", 20)
	mustSettleLifesteal(t, w, lifestealEvent("e1", 1))
	if _, err := w.AdvanceFrame(2); err != nil {
		t.Fatalf("AdvanceFrame failed: %v", err)
	}
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewLifestealConversionWarden(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if health, err := restored.Health("hero"); err != nil || health != 70 {
		t.Fatalf("restored health = %d, %v, want 70", health, err)
	}
	if restored.Stats() != w.Stats() {
		t.Fatalf("restored stats = %+v, want %+v", restored.Stats(), w.Stats())
	}
	if restored.Stats().WindowApplied != 20 {
		t.Fatalf("restored window applied = %d, want 20", restored.Stats().WindowApplied)
	}
	if _, err := restored.AdvanceFrame(1); err != nil {
		t.Fatalf("AdvanceFrame after restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.WindowApplied != 0 {
		t.Fatalf("window after restored rollover = %d, want 0", stats.WindowApplied)
	}
	mustSettleLifesteal(t, restored, lifestealEvent("e2", 2))
	if health, err := restored.Health("hero"); err != nil || health != 90 {
		t.Fatalf("health after restored event = %d, %v, want 90", health, err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	cfg := defaultLifestealConfig()
	cfg.PerHitCap = 100
	cfg.PerSecondCap = 1000
	w := impl.NewLifestealConversionWarden(cfg)
	mustRegisterLifestealActor(t, w, "hero", 100)
	if err := w.SetHealth("hero", 50); err != nil {
		t.Fatalf("SetHealth failed: %v", err)
	}
	mustRegisterLifestealSource(t, w, "blade", 20)
	mustSettleLifesteal(t, w, lifestealEvent("e1", 1))
	if err := w.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if health, err := w.Health("hero"); err != nil || health != 70 {
		t.Fatalf("health after bad restore = %d, %v, want 70", health, err)
	}
	mustSettleLifesteal(t, w, lifestealEvent("e2", 2))
	if health, err := w.Health("hero"); err != nil || health != 90 {
		t.Fatalf("health after follow-up event = %d, %v, want 90", health, err)
	}
}

func TestConcurrentAdvanceFramesAreAtomic(t *testing.T) {
	w := impl.NewLifestealConversionWarden(defaultLifestealConfig())
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := w.AdvanceFrame(1)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent AdvanceFrame error = %v, want nil", err)
		}
	}
	if stats := w.Stats(); stats.Frames != workers {
		t.Fatalf("frames = %d, want %d", stats.Frames, workers)
	}
}

func TestAdvanceFrameRejectsNegativeFrames(t *testing.T) {
	w := impl.NewLifestealConversionWarden(defaultLifestealConfig())
	if _, err := w.AdvanceFrame(-1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative frame error = %v, want ErrInvalidRequest", err)
	}
	if stats := w.Stats(); stats.Frames != 0 {
		t.Fatalf("frames after rejected advance = %d, want 0", stats.Frames)
	}
}
