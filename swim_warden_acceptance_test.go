package task

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// accCfg mirrors the authoritative configuration used by tests/. It is kept
// local so the threshold suite at the module root runs under `go test ./...`
// without depending on the external tests package.
func accCfg() SwimConfig {
	return SwimConfig{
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
}

func accStep(t *testing.T, w *SwimBuoyancyWarden) {
	t.Helper()
	next := w.Frame() + 1
	if err := w.AdvanceTo(next); err != nil {
		t.Fatalf("AdvanceTo(%d) failed: %v", next, err)
	}
}

func accEnter(t *testing.T, w *SwimBuoyancyWarden, feetY, surfaceY int) {
	t.Helper()
	if err := w.EnterWater(feetY, surfaceY); err != nil {
		t.Fatalf("EnterWater(%d,%d) failed: %v", feetY, surfaceY, err)
	}
}

// TestAcceptGoal1_ZeroOxygenStartsDrowningSameFrame verifies the 0-frame
// deviation contract: the first frame oxygen reads 0 in deep water is exactly
// the first frame Drowning() reports true.
func TestAcceptGoal1_ZeroOxygenStartsDrowningSameFrame(t *testing.T) {
	cfg := accCfg()
	cfg.DeepDrainPerFrame = 50
	w := NewSwimBuoyancyWarden(cfg)
	accEnter(t, w, 40, 0)

	zeroFrame, drownFrame, healthAtOnset := -1, -1, -1
	var trace []string
	for frame := 1; frame <= 6; frame++ {
		accStep(t, w)
		oxygen, drowning := w.Oxygen(), w.Drowning()
		trace = append(trace, fmt.Sprintf("frame=%d oxygen=%d drowning=%v layer=%s feet=%d health=%d",
			frame, oxygen, drowning, w.Layer(), w.FeetY(), w.Health()))
		if oxygen == 0 && zeroFrame < 0 {
			zeroFrame = frame
		}
		if drowning && drownFrame < 0 {
			drownFrame = frame
			healthAtOnset = w.Health()
		}
	}
	t.Logf("frame trace:\n%s", strings.Join(trace, "\n"))

	if zeroFrame != 2 {
		t.Fatalf("oxygen first reached zero at frame %d, want 2", zeroFrame)
	}
	if drownFrame != zeroFrame {
		t.Fatalf("drowning started at frame %d while oxygen hit zero at frame %d (deviation %d frames)",
			drownFrame, zeroFrame, drownFrame-zeroFrame)
	}
	if healthAtOnset != 100 {
		t.Fatalf("health on drowning onset frame = %d, want 100 (no damage on onset)", healthAtOnset)
	}
	if starts := w.Stats().DrownStarts; starts != 1 {
		t.Fatalf("DrownStarts = %d, want exactly 1", starts)
	}
}

// TestAcceptGoal1_ShallowHeadUnderwaterNeverRecovers verifies zero recovery
// events while the head is still below the surface in the shallow layer.
func TestAcceptGoal1_ShallowHeadUnderwaterNeverRecovers(t *testing.T) {
	cfg := accCfg()
	cfg.RecoveryPerFrame = 9
	cfg.ShallowDrainPerFrame = 0
	w := NewSwimBuoyancyWarden(cfg)
	accEnter(t, w, 40, 0)
	accStep(t, w)
	accStep(t, w) // two deep frames: oxygen 92, feet drift to 28

	if err := w.SetFeetY(15); err != nil {
		t.Fatal(err)
	}
	if w.Layer() != LayerShallow {
		t.Fatalf("layer at feet 15 = %v, want shallow", w.Layer())
	}
	if headDepth := w.FeetY() - cfg.BodyHeight; headDepth <= 0 {
		t.Fatalf("test setup invalid: head depth %d is not underwater", headDepth)
	}

	before := w.Oxygen()
	recoveryEvents := 0
	for i := 0; i < 40; i++ {
		if w.Layer() != LayerShallow {
			t.Fatalf("iteration %d: layer = %v, want shallow (pose must be held)", i, w.Layer())
		}
		pre := w.Oxygen()
		accStep(t, w)
		post := w.Oxygen()
		if post > pre {
			recoveryEvents++
			t.Errorf("shallow recovery at iteration %d: oxygen %d -> %d", i, pre, post)
		}
		if post > cfg.MaxOxygen {
			t.Fatalf("oxygen %d exceeded MaxOxygen %d", post, cfg.MaxOxygen)
		}
		if err := w.SetFeetY(15); err != nil {
			t.Fatal(err)
		}
	}
	if recoveryEvents != 0 {
		t.Fatalf("shallow recovery events = %d, want 0", recoveryEvents)
	}
	if w.Oxygen() != before {
		t.Fatalf("oxygen drifted in shallow: %d -> %d", before, w.Oxygen())
	}

	// Control: the surface layer (head at/above surface) must still recover,
	// proving the shallow zero-recovery result is not a dead recovery branch.
	control := NewSwimBuoyancyWarden(accCfg())
	accEnter(t, control, 40, 0)
	accStep(t, control)
	accStep(t, control)
	accStep(t, control) // drain to 88 so the +5 recovery is not masked by the cap
	if err := control.SetFeetY(10); err != nil {
		t.Fatal(err)
	}
	if control.Layer() != LayerSurface {
		t.Fatalf("feet 10 with BodyHeight 10 must be surface, got %v", control.Layer())
	}
	pre := control.Oxygen()
	accStep(t, control)
	if got := control.Oxygen() - pre; got != 5 {
		t.Fatalf("surface recovery delta = %d, want 5", got)
	}
}

// TestAcceptGoal1_OxygenNeverAboveMax verifies the 100 cap under aggressive
// recovery and repeated surface frames.
func TestAcceptGoal1_OxygenNeverAboveMax(t *testing.T) {
	cfg := accCfg()
	cfg.RecoveryPerFrame = 50
	w := NewSwimBuoyancyWarden(cfg)
	accEnter(t, w, 40, 0)
	accStep(t, w) // deep drain: 100 -> 96
	if err := w.SetFeetY(10); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		accStep(t, w)
		if o := w.Oxygen(); o > cfg.MaxOxygen || o < 0 {
			t.Fatalf("oxygen out of bounds after frame %d: %d", i+2, o)
		}
	}
	if w.Oxygen() != cfg.MaxOxygen {
		t.Fatalf("oxygen = %d, want capped at %d", w.Oxygen(), cfg.MaxOxygen)
	}
}

// TestAcceptGoal2_DrownCadenceAndDamageCap drives a long held-deep drowning
// for tick intervals 4 and the acceptance boundary 8.
func TestAcceptGoal2_DrownCadenceAndDamageCap(t *testing.T) {
	for _, tickFrames := range []int{4, 8} {
		t.Run(fmt.Sprintf("tick%d", tickFrames), func(t *testing.T) {
			cfg := accCfg()
			cfg.DeepDrainPerFrame = 50
			cfg.RecoveryPerFrame = 0
			cfg.SafeLine = 40
			cfg.DrownDamage = 25 // deliberately above the per-tick cap
			cfg.DrownTickFrames = tickFrames
			cfg.MaxDrownDamagePerTick = 10
			cfg.BuoyancyPerFrame = 0 // hold depth deterministically
			w := NewSwimBuoyancyWarden(cfg)
			accEnter(t, w, 40, 0)
			accStep(t, w)
			accStep(t, w) // frame 2: oxygen 0 and drowning onset

			if !w.Drowning() || w.Oxygen() != 0 || w.Health() != 100 {
				t.Fatalf("onset state = o2 %d drown %v hp %d", w.Oxygen(), w.Drowning(), w.Health())
			}

			var tickFramesSeen []int
			lastTickCount := 0
			lastHealth := 100
			maxSingleLoss := 0
			for frame := 3; frame <= 120; frame++ {
				accStep(t, w)
				health := w.Health()
				if health < 0 {
					t.Fatalf("health went negative at frame %d: %d", frame, health)
				}
				ticks := w.Stats().DrownTicks
				if ticks > lastTickCount {
					tickFramesSeen = append(tickFramesSeen, frame)
					if loss := lastHealth - health; loss > maxSingleLoss {
						maxSingleLoss = loss
					}
					lastTickCount = ticks
				}
				lastHealth = health
			}

			wantFirst := 2 + tickFrames
			if len(tickFramesSeen) == 0 || tickFramesSeen[0] != wantFirst {
				t.Fatalf("first damage tick at frames %v, want first at %d", tickFramesSeen, wantFirst)
			}
			for i := 1; i < len(tickFramesSeen); i++ {
				gap := tickFramesSeen[i] - tickFramesSeen[i-1]
				if gap > 8 {
					t.Fatalf("damage interval %d frames exceeds 8 at tick frames %v", gap, tickFramesSeen)
				}
				if gap != tickFrames {
					t.Fatalf("damage interval gap = %d, want fixed %d (frames %v)", gap, tickFrames, tickFramesSeen)
				}
			}
			if maxSingleLoss > 10 {
				t.Fatalf("single tick damage = %d, cap is 10", maxSingleLoss)
			}
			if w.Health() != 0 {
				t.Fatalf("health after long drowning = %d, want clamped at 0", w.Health())
			}
			if ticks := w.Stats().DrownTicks; ticks < 10 {
				t.Fatalf("drown ticks = %d after health floor, cadence must not stop", ticks)
			}
			if damageTaken := w.Stats().DamageTaken; damageTaken > cfg.MaxHealth {
				t.Fatalf("DamageTaken = %d exceeds MaxHealth %d", damageTaken, cfg.MaxHealth)
			}
		})
	}
}

// TestAcceptGoal2_BatchedAdvancePreservesCadence verifies that a single large
// AdvanceTo jump settles every frame and keeps the same fixed cadence.
func TestAcceptGoal2_BatchedAdvancePreservesCadence(t *testing.T) {
	cfg := accCfg()
	cfg.DeepDrainPerFrame = 50
	cfg.RecoveryPerFrame = 0
	cfg.DrownTickFrames = 4
	cfg.BuoyancyPerFrame = 0
	w := NewSwimBuoyancyWarden(cfg)
	accEnter(t, w, 40, 0)
	if err := w.AdvanceTo(2); err != nil {
		t.Fatal(err)
	}
	if !w.Drowning() {
		t.Fatal("expected drowning after batched advance to frame 2")
	}
	if err := w.AdvanceTo(6); err != nil {
		t.Fatal(err)
	}
	if w.Health() != 93 || w.Stats().DrownTicks != 1 {
		t.Fatalf("batched jump to frame 6: hp/ticks = %d/%d want 93/1", w.Health(), w.Stats().DrownTicks)
	}
	if err := w.AdvanceTo(6); err != nil {
		t.Fatal(err)
	}
	if w.Stats().DrownTicks != 1 || w.Frame() != 6 {
		t.Fatalf("duplicate advance to same frame changed state: frame=%d ticks=%d", w.Frame(), w.Stats().DrownTicks)
	}
}

// TestAcceptGoal2_ReleaseOnlyAtSafeLineAndSprintGate exercises the full
// deep -> drown -> surface recovery -> safe-line release arc with the pinned
// values from tests/ and asserts both goals hold at the same time.
func TestAcceptGoal2_ReleaseOnlyAtSafeLineAndSprintGate(t *testing.T) {
	cfg := accCfg()
	cfg.DeepDrainPerFrame = 50
	cfg.RecoveryPerFrame = 10
	cfg.SafeLine = 25
	w := NewSwimBuoyancyWarden(cfg)
	accEnter(t, w, 40, 0)

	releasedFrame, releaseOxygen, releaseHealth, releaseTicks := -1, -1, -1, -1
	sawDrowning := false
	for frame := 1; frame <= 12; frame++ {
		accStep(t, w)
		if w.Drowning() {
			sawDrowning = true
			if err := w.SetSprinting(true); !errors.Is(err, ErrDrownSprint) {
				t.Fatalf("frame %d: SetSprinting(true) while drowning error = %v, want ErrDrownSprint", frame, err)
			}
			if w.Sprinting() {
				t.Fatalf("frame %d: sprint stayed active while drowning", frame)
			}
			if w.Oxygen() >= cfg.SafeLine {
				t.Fatalf("frame %d: drowning active despite oxygen %d >= safe line %d",
					frame, w.Oxygen(), cfg.SafeLine)
			}
		} else if sawDrowning && releasedFrame == -1 {
			releasedFrame = frame
			releaseOxygen = w.Oxygen()
			releaseHealth = w.Health()
			releaseTicks = w.Stats().DrownTicks
			if w.Oxygen() < cfg.SafeLine {
				t.Fatalf("drowning released at frame %d with oxygen %d below safe line %d",
					frame, w.Oxygen(), cfg.SafeLine)
			}
			if err := w.SetSprinting(true); err != nil {
				t.Fatalf("sprint after safe-line release failed: %v", err)
			}
			if !w.Sprinting() {
				t.Fatal("sprint not enabled after release")
			}
		}
		if w.Health() < 0 {
			t.Fatalf("health negative at frame %d", frame)
		}
	}

	if releasedFrame != 8 {
		t.Fatalf("release frame = %d, want 8 (oxygen 30 >= safe line 25 after surface recoveries)", releasedFrame)
	}
	if releaseOxygen != 30 || releaseHealth != 93 || releaseTicks != 1 {
		t.Fatalf("state at release = oxygen %d/health %d/ticks %d, want 30/93/1",
			releaseOxygen, releaseHealth, releaseTicks)
	}
	if w.Drowning() {
		t.Fatal("warden still drowning after the release frame")
	}
}

// TestAcceptGoal2_DefaultCfgSurvivalArc uses the production-like cfg
// (recovery 5, safe line 40) with forced deep exhaustion and natural buoyancy
// rise, proving the thresholds are simultaneously satisfiable with the
// allowed recovery trade-off.
func TestAcceptGoal2_DefaultCfgSurvivalArc(t *testing.T) {
	cfg := accCfg()
	cfg.DeepDrainPerFrame = 50
	w := NewSwimBuoyancyWarden(cfg)
	accEnter(t, w, 40, 0)

	tickFrames := []int{}
	lastTicks := 0
	released := false
	sawDrown := false
	for frame := 1; frame <= 60; frame++ {
		accStep(t, w)
		if n := w.Stats().DrownTicks; n > lastTicks {
			tickFrames = append(tickFrames, frame)
			lastTicks = n
		}
		if w.Drowning() {
			sawDrown = true
		}
		if sawDrown && !w.Drowning() && !released {
			released = true
			if w.Oxygen() < cfg.SafeLine {
				t.Fatalf("released at frame %d with oxygen %d < safe %d", frame, w.Oxygen(), cfg.SafeLine)
			}
		}
		if w.Oxygen() > cfg.MaxOxygen || w.Health() < 0 {
			t.Fatalf("invariant break at frame %d: o2=%d hp=%d", frame, w.Oxygen(), w.Health())
		}
	}
	if !released {
		t.Fatalf("drowning never cleared within 60 frames: o2=%d hp=%d ticks=%d", w.Oxygen(), w.Health(), lastTicks)
	}
	if !sawDrown {
		t.Fatal("scenario never entered drowning; arc is invalid")
	}
	for i := 1; i < len(tickFrames); i++ {
		if gap := tickFrames[i] - tickFrames[i-1]; gap > 8 {
			t.Fatalf("cadence gap %d > 8 at %v", gap, tickFrames)
		}
	}
	if w.Health() <= 0 {
		t.Fatalf("character did not survive the arc: health=%d", w.Health())
	}
}

// TestAcceptGear_HalvesDrainNotImmunity checks the gear halves consumption
// and that a positive rate of 1 is reduced to 1, never to zero.
func TestAcceptGear_HalvesDrainNotImmunity(t *testing.T) {
	cfg := accCfg()
	w := NewSwimBuoyancyWarden(cfg)
	accEnter(t, w, 40, 0)
	if err := w.SetBreathingGear(true); err != nil {
		t.Fatal(err)
	}
	accStep(t, w)
	accStep(t, w)
	if w.Oxygen() != 96 {
		t.Fatalf("geared oxygen after 2 deep frames = %d, want 96", w.Oxygen())
	}

	tight := accCfg()
	tight.DeepDrainPerFrame = 1
	g := NewSwimBuoyancyWarden(tight)
	accEnter(t, g, 40, 0)
	if err := g.SetBreathingGear(true); err != nil {
		t.Fatal(err)
	}
	accStep(t, g)
	if g.Oxygen() != 99 {
		t.Fatalf("gear with drain 1 must still consume 1 per frame, oxygen=%d want 99", g.Oxygen())
	}
	long := NewSwimBuoyancyWarden(cfg)
	accEnter(t, long, 40, 0)
	if err := long.SetBreathingGear(true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		accStep(t, long)
		if err := long.SetFeetY(40); err != nil {
			t.Fatal(err)
		}
	}
	if long.Oxygen() != 40 {
		t.Fatalf("geared held-deep oxygen after 30 frames = %d, want 40 (2/frame)", long.Oxygen())
	}
}

// TestAcceptEdges_InterleavingAndMalformed covers null/duplicate/out-of-range
// and time-order interleavings that must never panic or corrupt state.
func TestAcceptEdges_InterleavingAndMalformed(t *testing.T) {
	w := NewSwimBuoyancyWarden(accCfg())

	if err := w.AdvanceTo(3); err != nil {
		t.Fatal(err)
	}
	if err := w.AdvanceTo(2); !errors.Is(err, ErrFrameRegression) {
		t.Fatalf("regression error = %v, want ErrFrameRegression", err)
	}
	if w.Frame() != 3 {
		t.Fatalf("frame after rejected advance = %d, want 3", w.Frame())
	}
	if err := w.SetFeetY(5); !errors.Is(err, ErrNotInWater) {
		t.Fatalf("SetFeetY on land = %v, want ErrNotInWater", err)
	}
	if err := w.ExitWater(0); !errors.Is(err, ErrNotInWater) {
		t.Fatalf("ExitWater on land = %v, want ErrNotInWater", err)
	}

	accEnter(t, w, 5, 0)
	if err := w.EnterWater(5, 0); !errors.Is(err, ErrAlreadyInWater) {
		t.Fatalf("duplicate Enter = %v, want ErrAlreadyInWater", err)
	}

	if err := w.SetFeetY(math.MaxInt); err != nil {
		t.Fatal(err)
	}
	accStep(t, w)
	if err := w.SetFeetY(math.MinInt); err != nil {
		t.Fatal(err)
	}
	accStep(t, w)
	if o := w.Oxygen(); o < 0 || o > accCfg().MaxOxygen {
		t.Fatalf("oxygen out of bounds after extreme coords: %d", o)
	}
	if err := w.ApplyVerticalImpulse(math.MaxInt); err != nil {
		t.Fatal(err)
	}
	if w.VerticalVelocity() != math.MaxInt {
		t.Fatalf("impulse not stored: %d", w.VerticalVelocity())
	}

	cfg := accCfg()
	cfg.DeepDrainPerFrame = 50
	drowner := NewSwimBuoyancyWarden(cfg)
	accEnter(t, drowner, 40, 0)
	accStep(t, drowner)
	accStep(t, drowner) // onset at frame 2
	accStep(t, drowner) // counter 1
	accStep(t, drowner) // counter 2
	data, err := drowner.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("snapshot failed: %d bytes/%v", len(data), err)
	}
	restored := NewSwimBuoyancyWarden(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	if restored.Frame() != 4 || !restored.Drowning() || restored.Stats().DrownTicks != 0 {
		t.Fatalf("restored state wrong: frame=%d drown=%v ticks=%d",
			restored.Frame(), restored.Drowning(), restored.Stats().DrownTicks)
	}
	accStep(t, restored) // counter 3, no damage
	if restored.Health() != 100 {
		t.Fatalf("health at restored frame 5 = %d, want 100", restored.Health())
	}
	accStep(t, restored) // counter 4 -> tick
	if restored.Health() != 93 || restored.Stats().DrownTicks != 1 {
		t.Fatalf("after restored frame 6 health/ticks = %d/%d, want 93/1",
			restored.Health(), restored.Stats().DrownTicks)
	}

	beforeO2, beforeDrown, beforeFrame := drowner.Oxygen(), drowner.Drowning(), drowner.Frame()
	for _, bad := range [][]byte{nil, {}, []byte("not-a-swim-snapshot"), []byte(`{"magic":"nope"}`), []byte(`{bad json`)} {
		if err := drowner.Restore(bad); !errors.Is(err, ErrBadSnapshot) {
			t.Fatalf("Restore(%q) = %v, want ErrBadSnapshot", string(bad), err)
		}
	}
	if drowner.Oxygen() != beforeO2 || drowner.Drowning() != beforeDrown || drowner.Frame() != beforeFrame {
		t.Fatal("receiver mutated by failed Restore")
	}

	healthy := NewSwimBuoyancyWarden(accCfg())
	accEnter(t, healthy, 40, 0)
	accStep(t, healthy)
	if err := healthy.ExitWater(0); err != nil {
		t.Fatal(err)
	}
	if healthy.InWater() || healthy.Layer() != LayerLand || healthy.VerticalVelocity() != 0 {
		t.Fatal("exit state not cleared")
	}
	accEnter(t, healthy, 30, 0)
	if got := healthy.Stats(); got.Entries != 2 || got.Exits != 1 {
		t.Fatalf("transition stats = %+v, want Entries=2 Exits=1", got)
	}
}

// TestAcceptEdges_DegenerateConfigDoesNotPanic ensures zero-valued configs
// (rate/tick/cap/body bounds) never crash or violate account bounds.
func TestAcceptEdges_DegenerateConfigDoesNotPanic(t *testing.T) {
	cfg := SwimConfig{}
	w := NewSwimBuoyancyWarden(cfg)
	accEnter(t, w, 10, 0)
	for i := 0; i < 200; i++ {
		accStep(t, w)
		if w.Oxygen() < 0 || w.Oxygen() > cfg.MaxOxygen {
			t.Fatalf("oxygen bound broken at %d: %d", i, w.Oxygen())
		}
		if w.Health() < 0 || w.Health() > cfg.MaxHealth {
			t.Fatalf("health bound broken at %d: %d", i, w.Health())
		}
		if _, err := w.Snapshot(); err != nil {
			t.Fatalf("snapshot at %d: %v", i, err)
		}
	}
	data, err := w.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Restore(data); err != nil {
		t.Fatalf("restore degenerate snapshot: %v", err)
	}
}

// TestAcceptConcurrent_IndependentWardens runs many online sessions in
// parallel, each executing the full threshold arc.
func TestAcceptConcurrent_IndependentWardens(t *testing.T) {
	const lanes = 32
	const rounds = 24
	var wg sync.WaitGroup
	var failures int64
	for lane := 0; lane < lanes; lane++ {
		wg.Add(1)
		go func(lane int) {
			defer wg.Done()
			for round := 0; round < rounds; round++ {
				cfg := accCfg()
				cfg.DeepDrainPerFrame = 50
				cfg.RecoveryPerFrame = 10
				cfg.SafeLine = 25
				w := NewSwimBuoyancyWarden(cfg)
				if err := w.EnterWater(40, 0); err != nil {
					atomic.AddInt64(&failures, 1)
					return
				}
				tickCount := 0
				lastTicks := 0
				sawDrown := false
				released := false
				releaseO2, releaseHP := -1, -1
				for frame := 1; frame <= 12; frame++ {
					if err := w.AdvanceTo(w.Frame() + 1); err != nil {
						atomic.AddInt64(&failures, 1)
						return
					}
					if n := w.Stats().DrownTicks; n > lastTicks {
						tickCount++
						lastTicks = n
					}
					if w.Oxygen() > cfg.MaxOxygen || w.Health() < 0 {
						atomic.AddInt64(&failures, 1)
						return
					}
					if w.Drowning() {
						sawDrown = true
						if err := w.SetSprinting(true); !errors.Is(err, ErrDrownSprint) {
							atomic.AddInt64(&failures, 1)
							return
						}
					} else if sawDrown && !released {
						released = true
						releaseO2, releaseHP = w.Oxygen(), w.Health()
						if w.Oxygen() < cfg.SafeLine {
							atomic.AddInt64(&failures, 1)
							return
						}
					}
					if _, err := w.Snapshot(); err != nil {
						atomic.AddInt64(&failures, 1)
						return
					}
				}
				if !sawDrown || !released || releaseO2 != 30 || releaseHP != 93 || tickCount != 1 {
					atomic.AddInt64(&failures, 1)
					return
				}
			}
		}(lane)
	}
	wg.Wait()
	if failures != 0 {
		t.Fatalf("concurrent independent warden failures: %d", failures)
	}
}

// TestAcceptConcurrent_SharedWarden hammers one warden from many goroutines;
// the mutex must keep the state race-free and consistent. Run with -race.
func TestAcceptConcurrent_SharedWarden(t *testing.T) {
	cfg := accCfg()
	cfg.DeepDrainPerFrame = 50
	w := NewSwimBuoyancyWarden(cfg)
	accEnter(t, w, 40, 0)

	const readers = 8
	const writers = 4
	const clockFrames = 1500
	var wg sync.WaitGroup
	stop := make(chan struct{})

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = w.Frame()
				_ = w.Oxygen()
				_ = w.Health()
				_ = w.Layer()
				_ = w.Drowning()
				_ = w.VerticalVelocity()
				_ = w.Stats()
				_ = w.Config()
				_, _ = w.Snapshot()
			}
		}()
	}
	for wr := 0; wr < writers; wr++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			i := 0
			for {
				select {
				case <-stop:
					return
				default:
				}
				switch i % 4 {
				case 0:
					_ = w.SetFeetY(20 + (i % 25))
				case 1:
					_ = w.SetBreathingGear(i%2 == 0)
				case 2:
					_ = w.ApplyVerticalImpulse((i % 13) - 6)
				case 3:
					_ = w.SetSprinting(false)
				}
				i++
			}
		}(wr)
	}

	for frame := 1; frame <= clockFrames; frame++ {
		if err := w.AdvanceTo(frame); err != nil {
			t.Fatalf("clock advance to %d: %v", frame, err)
		}
	}
	close(stop)
	wg.Wait()

	if w.Frame() != clockFrames {
		t.Fatalf("frame = %d, want %d", w.Frame(), clockFrames)
	}
	c := w.Config()
	if o := w.Oxygen(); o < 0 || o > c.MaxOxygen {
		t.Fatalf("oxygen invariant broken: %d", o)
	}
	if h := w.Health(); h < 0 || h > c.MaxHealth {
		t.Fatalf("health invariant broken: %d", h)
	}
}

// BenchmarkSwimAdvance measures steady-state per-frame settlement throughput.
func BenchmarkSwimAdvance(b *testing.B) {
	w := NewSwimBuoyancyWarden(accCfg())
	if err := w.EnterWater(40, 0); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := w.AdvanceTo(w.Frame() + 1); err != nil {
			b.Fatal(err)
		}
	}
}
