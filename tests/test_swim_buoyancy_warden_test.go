package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-05"
)

var swimCfg = impl.SwimConfig{
	MaxOxygen:             100,
	DeepDrainPerFrame:     4,
	ShallowDrainPerFrame:  1,
	RecoveryPerFrame:      5,
	SafeLine:              40,
	MaxHealth:             100,
	DrownDamage:           7,
	DrownTickFrames:       4,
	MaxDrownDamagePerTick: 10,
	BuoyancyPerFrame:      6,
	BodyHeight:            10,
}

func newSwimWarden(cfg impl.SwimConfig) *impl.SwimBuoyancyWarden {
	return impl.NewSwimBuoyancyWarden(cfg)
}

func mustEnterWater(t *testing.T, w *impl.SwimBuoyancyWarden, feetY, surfaceY int) {
	t.Helper()
	if err := w.EnterWater(feetY, surfaceY); err != nil {
		t.Fatalf("EnterWater(%d, %d) failed: %v", feetY, surfaceY, err)
	}
}

func mustAdvanceSwim(t *testing.T, w *impl.SwimBuoyancyWarden, frame int) {
	t.Helper()
	if err := w.AdvanceTo(frame); err != nil {
		t.Fatalf("AdvanceTo(%d) failed: %v", frame, err)
	}
}

func TestNewWardenInitialState(t *testing.T) {
	w := newSwimWarden(swimCfg)
	if got := w.Config(); got.MaxOxygen != 100 || got.SafeLine != 40 || got.DrownTickFrames != 4 {
		t.Fatalf("Config() = %+v, want the configured oxygen and drowning bounds", got)
	}
	if w.Frame() != 0 || w.Oxygen() != 100 || w.Health() != 100 {
		t.Fatalf("initial frame/oxygen/health = %d/%d/%d, want 0/100/100",
			w.Frame(), w.Oxygen(), w.Health())
	}
	if w.InWater() || w.Layer() != impl.LayerLand || w.Drowning() {
		t.Fatalf("initial water/layer/drowning = %v/%v/%v, want dry/land/healthy",
			w.InWater(), w.Layer(), w.Drowning())
	}
	if w.BreathingGear() || w.Sprinting() || w.VerticalVelocity() != 0 {
		t.Fatalf("initial gear/sprint/velocity = %v/%v/%d, want false/false/0",
			w.BreathingGear(), w.Sprinting(), w.VerticalVelocity())
	}
	mustAdvanceSwim(t, w, 0)
}

func TestEnterWaterClassifiesLayers(t *testing.T) {
	w := newSwimWarden(swimCfg)
	mustEnterWater(t, w, 10, 0)
	if !w.InWater() || w.Layer() != impl.LayerSurface {
		t.Fatalf("layer at depth 10 = %v in water %v, want surface", w.Layer(), w.InWater())
	}
	if err := w.SetFeetY(15); err != nil {
		t.Fatalf("SetFeetY(15) failed: %v", err)
	}
	if w.Layer() != impl.LayerShallow {
		t.Fatalf("layer at depth 15 = %v, want shallow", w.Layer())
	}
	if err := w.SetFeetY(30); err != nil {
		t.Fatalf("SetFeetY(30) failed: %v", err)
	}
	if w.Layer() != impl.LayerDeep {
		t.Fatalf("layer at depth 30 = %v, want deep", w.Layer())
	}
}

func TestEnterWaterClearsVerticalVelocity(t *testing.T) {
	w := newSwimWarden(swimCfg)
	if err := w.ApplyVerticalImpulse(-7); err != nil {
		t.Fatalf("ApplyVerticalImpulse failed: %v", err)
	}
	mustEnterWater(t, w, 30, 0)
	if w.VerticalVelocity() != 0 {
		t.Fatalf("vertical velocity after entering = %d, want 0", w.VerticalVelocity())
	}
}

func TestBuoyancyPushesTowardSurface(t *testing.T) {
	w := newSwimWarden(swimCfg)
	mustEnterWater(t, w, 40, 0)
	mustAdvanceSwim(t, w, 1)
	if w.FeetY() != 34 {
		t.Fatalf("feet after one buoyant frame = %d, want 34", w.FeetY())
	}
	if w.Layer() != impl.LayerDeep {
		t.Fatalf("layer after one buoyant frame = %v, want deep", w.Layer())
	}
}

func TestDeepWaterDrainsOxygenFaster(t *testing.T) {
	w := newSwimWarden(swimCfg)
	mustEnterWater(t, w, 40, 0)
	mustAdvanceSwim(t, w, 2)
	if w.Oxygen() != 92 {
		t.Fatalf("oxygen after two deep frames = %d, want 92", w.Oxygen())
	}
	if w.FeetY() != 28 {
		t.Fatalf("feet after two deep frames = %d, want 28", w.FeetY())
	}
	if w.Drowning() {
		t.Fatal("drowning started while oxygen was still positive")
	}
}

func TestSurfaceLayerRecoversOxygen(t *testing.T) {
	w := newSwimWarden(swimCfg)
	mustEnterWater(t, w, 40, 0)
	mustAdvanceSwim(t, w, 4)
	if w.Oxygen() != 84 {
		t.Fatalf("oxygen after four deep frames = %d, want 84", w.Oxygen())
	}
	if err := w.SetFeetY(5); err != nil {
		t.Fatalf("SetFeetY(5) failed: %v", err)
	}
	mustAdvanceSwim(t, w, 6)
	if w.Oxygen() != 94 {
		t.Fatalf("oxygen after two surface frames = %d, want 94", w.Oxygen())
	}
	if w.Layer() != impl.LayerSurface {
		t.Fatalf("layer after recovery = %v, want surface", w.Layer())
	}
}

func TestOxygenZeroStartsDrowningInSameStep(t *testing.T) {
	cfg := swimCfg
	cfg.DeepDrainPerFrame = 50
	w := newSwimWarden(cfg)
	mustEnterWater(t, w, 40, 0)
	mustAdvanceSwim(t, w, 2)
	if w.Oxygen() != 0 {
		t.Fatalf("oxygen after two draining frames = %d, want 0", w.Oxygen())
	}
	if !w.Drowning() {
		t.Fatal("drowning did not start on the frame oxygen reached zero")
	}
	if w.Health() != 100 {
		t.Fatalf("health on the drowning start frame = %d, want 100", w.Health())
	}
	if w.Stats().DrownStarts != 1 {
		t.Fatalf("drown starts = %d, want 1", w.Stats().DrownStarts)
	}
}

func TestDrowningTickDamagesAtInterval(t *testing.T) {
	cfg := swimCfg
	cfg.DeepDrainPerFrame = 50
	w := newSwimWarden(cfg)
	mustEnterWater(t, w, 40, 0)
	mustAdvanceSwim(t, w, 2)
	mustAdvanceSwim(t, w, 5)
	if w.Health() != 100 {
		t.Fatalf("health before the first drown tick = %d, want 100", w.Health())
	}
	mustAdvanceSwim(t, w, 6)
	if w.Health() != 93 {
		t.Fatalf("health after the first drown tick = %d, want 93", w.Health())
	}
	if w.Stats().DrownTicks != 1 {
		t.Fatalf("drown ticks = %d, want 1", w.Stats().DrownTicks)
	}
}

func TestSprintBlockedWhileDrowning(t *testing.T) {
	cfg := swimCfg
	cfg.DeepDrainPerFrame = 50
	w := newSwimWarden(cfg)
	mustEnterWater(t, w, 40, 0)
	mustAdvanceSwim(t, w, 2)
	if err := w.SetSprinting(true); !errors.Is(err, impl.ErrDrownSprint) {
		t.Fatalf("sprint while drowning error = %v, want ErrDrownSprint", err)
	}
	if w.Sprinting() {
		t.Fatal("sprint stayed active while drowning")
	}
}

func TestDrowningClearsAtSafeLine(t *testing.T) {
	cfg := swimCfg
	cfg.DeepDrainPerFrame = 50
	cfg.RecoveryPerFrame = 10
	cfg.SafeLine = 25
	w := newSwimWarden(cfg)
	mustEnterWater(t, w, 40, 0)
	mustAdvanceSwim(t, w, 2)
	mustAdvanceSwim(t, w, 7)
	if !w.Drowning() {
		t.Fatalf("drowning cleared before the safe line, oxygen %d", w.Oxygen())
	}
	if w.Oxygen() != 20 {
		t.Fatalf("oxygen at frame 7 = %d, want 20", w.Oxygen())
	}
	mustAdvanceSwim(t, w, 8)
	if w.Drowning() {
		t.Fatalf("drowning stayed active at oxygen %d, want it cleared at the safe line", w.Oxygen())
	}
	if w.Oxygen() != 30 || w.Health() != 93 {
		t.Fatalf("oxygen/health after clearing = %d/%d, want 30/93", w.Oxygen(), w.Health())
	}
}

func TestBreathingGearHalvesDrain(t *testing.T) {
	w := newSwimWarden(swimCfg)
	mustEnterWater(t, w, 40, 0)
	if err := w.SetBreathingGear(true); err != nil {
		t.Fatalf("SetBreathingGear failed: %v", err)
	}
	mustAdvanceSwim(t, w, 2)
	if w.Oxygen() != 96 {
		t.Fatalf("oxygen with breathing gear = %d, want 96", w.Oxygen())
	}
	if !w.BreathingGear() {
		t.Fatal("breathing gear reported off after being enabled")
	}
}

func TestExitWaterClearsLayerAndVelocity(t *testing.T) {
	w := newSwimWarden(swimCfg)
	mustEnterWater(t, w, 40, 0)
	if err := w.ApplyVerticalImpulse(9); err != nil {
		t.Fatalf("ApplyVerticalImpulse failed: %v", err)
	}
	if err := w.ExitWater(0); err != nil {
		t.Fatalf("ExitWater failed: %v", err)
	}
	if w.InWater() || w.Layer() != impl.LayerLand {
		t.Fatalf("after exiting water in water/layer = %v/%v, want false/land", w.InWater(), w.Layer())
	}
	if w.VerticalVelocity() != 0 {
		t.Fatalf("vertical velocity after exiting = %d, want 0", w.VerticalVelocity())
	}
	if w.Stats().Exits != 1 {
		t.Fatalf("exits = %d, want 1", w.Stats().Exits)
	}
}

func TestFrameRegressionAndWaterBoundaries(t *testing.T) {
	w := newSwimWarden(swimCfg)
	mustAdvanceSwim(t, w, 3)
	if err := w.AdvanceTo(2); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("backward advance error = %v, want ErrFrameRegression", err)
	}
	if w.Frame() != 3 {
		t.Fatalf("frame = %d, want 3 after rejected advance", w.Frame())
	}
	if err := w.SetFeetY(5); !errors.Is(err, impl.ErrNotInWater) {
		t.Fatalf("depth update on land error = %v, want ErrNotInWater", err)
	}
	if err := w.ExitWater(0); !errors.Is(err, impl.ErrNotInWater) {
		t.Fatalf("exit on land error = %v, want ErrNotInWater", err)
	}
	mustEnterWater(t, w, 5, 0)
	if err := w.EnterWater(5, 0); !errors.Is(err, impl.ErrAlreadyInWater) {
		t.Fatalf("second entry error = %v, want ErrAlreadyInWater", err)
	}
}

func TestSnapshotRestoreKeepsDrownCounter(t *testing.T) {
	cfg := swimCfg
	cfg.DeepDrainPerFrame = 50
	w := newSwimWarden(cfg)
	mustEnterWater(t, w, 40, 0)
	mustAdvanceSwim(t, w, 4)
	data, err := w.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newSwimWarden(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Frame() != 4 || restored.Oxygen() != 0 || !restored.Drowning() {
		t.Fatalf("restored frame/oxygen/drowning = %d/%d/%v, want 4/0/true",
			restored.Frame(), restored.Oxygen(), restored.Drowning())
	}
	if restored.Health() != 100 || restored.FeetY() != 16 {
		t.Fatalf("restored health/feet = %d/%d, want 100/16", restored.Health(), restored.FeetY())
	}
	mustAdvanceSwim(t, restored, 5)
	if restored.Health() != 100 {
		t.Fatalf("health at frame 5 = %d, want 100", restored.Health())
	}
	mustAdvanceSwim(t, restored, 6)
	if restored.Health() != 93 {
		t.Fatalf("health at frame 6 after restore = %d, want 93 from the preserved counter", restored.Health())
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	cfg := swimCfg
	cfg.DeepDrainPerFrame = 50
	w := newSwimWarden(cfg)
	mustEnterWater(t, w, 40, 0)
	mustAdvanceSwim(t, w, 2)
	if err := w.Restore([]byte("not-a-swim-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if w.Oxygen() != 0 || !w.Drowning() || w.Health() != 100 || w.Frame() != 2 {
		t.Fatalf("state after bad restore = oxygen %d drown %v health %d frame %d, want 0/true/100/2",
			w.Oxygen(), w.Drowning(), w.Health(), w.Frame())
	}
}
