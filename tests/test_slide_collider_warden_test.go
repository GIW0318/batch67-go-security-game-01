package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-06"
)

var slideCfg = impl.SlideConfig{
	StandingHeight:   180,
	SlideHeight:      60,
	SlideWidth:       50,
	EntrySpeed:       240,
	Friction:         20,
	SlopeGain:        12,
	MaxSlopeGain:     40,
	EndSpeed:         100,
	MaxSlideFrames:   40,
	MinStandHeadroom: 180,
	JumpSpeed:        420,
	MaxSlopeDegrees:  60,
}

func newSlideWarden() *impl.SlideColliderWarden {
	return impl.NewSlideColliderWarden(slideCfg)
}

func mustBegin(t *testing.T, w *impl.SlideColliderWarden, frame, speed int) impl.SlideResult {
	t.Helper()
	result, err := w.BeginSlide(impl.SlideRequest{Frame: frame, Speed: speed, Sprinting: true})
	if err != nil {
		t.Fatalf("BeginSlide(frame=%d, speed=%d) failed: %v", frame, speed, err)
	}
	return result
}

func mustSlideTick(t *testing.T, w *impl.SlideColliderWarden, slope, headroom int) impl.SlideReport {
	t.Helper()
	report, err := w.Tick(impl.SlideTick{SlopeDegrees: slope, Headroom: headroom})
	if err != nil {
		t.Fatalf("Tick(slope=%d, headroom=%d) failed: %v", slope, headroom, err)
	}
	return report
}

func TestWardenConfigAndInitialState(t *testing.T) {
	w := newSlideWarden()
	cfg := w.Config()
	if cfg.StandingHeight != 180 || cfg.SlideHeight != 60 || cfg.MaxSlideFrames != 40 {
		t.Fatalf("Config() = %+v, want the configured collider heights and frame budget", cfg)
	}
	if w.Frame() != 0 || w.Phase() != impl.PhaseStanding || w.Speed() != 0 {
		t.Fatalf("initial frame/phase/speed = %d/%v/%d, want 0/standing/0", w.Frame(), w.Phase(), w.Speed())
	}
	collider := w.Collider()
	if collider.Height != 180 || collider.Width != 50 || collider.Lowered {
		t.Fatalf("initial collider = %+v, want upright 180x50", collider)
	}
}

func TestBeginSlideRequiresSprintAndEntrySpeed(t *testing.T) {
	w := newSlideWarden()
	if _, err := w.BeginSlide(impl.SlideRequest{Frame: 0, Speed: 300, Sprinting: false}); !errors.Is(err, impl.ErrNotSprinting) {
		t.Fatalf("non-sprint slide error = %v, want ErrNotSprinting", err)
	}
	if _, err := w.BeginSlide(impl.SlideRequest{Frame: 0, Speed: 200, Sprinting: true}); !errors.Is(err, impl.ErrTooSlow) {
		t.Fatalf("slow slide error = %v, want ErrTooSlow", err)
	}
	if w.Phase() != impl.PhaseStanding || w.Collider().Height != 180 {
		t.Fatalf("rejected slides changed state to %v height %d", w.Phase(), w.Collider().Height)
	}
}

func TestBeginSlideKeepsSpeedAndLowersCollider(t *testing.T) {
	w := newSlideWarden()
	result := mustBegin(t, w, 0, 300)
	if result.StartFrame != 0 || result.Speed != 300 || result.ColliderHeight != 60 || result.MaxFrames != 40 {
		t.Fatalf("result = %+v, want start 0, speed 300, height 60 and 40 frames", result)
	}
	if w.Speed() != 300 || w.Phase() != impl.PhaseSliding {
		t.Fatalf("after begin speed/phase = %d/%v, want 300/sliding", w.Speed(), w.Phase())
	}
	collider := w.Collider()
	if collider.Height != 60 || !collider.Lowered {
		t.Fatalf("collider = %+v, want lowered 60", collider)
	}
}

func TestSlideFrictionDecayPerTick(t *testing.T) {
	w := newSlideWarden()
	mustBegin(t, w, 0, 300)
	first := mustSlideTick(t, w, 0, 200)
	if first.Frame != 1 || first.Speed != 280 || first.Delta != -20 {
		t.Fatalf("first tick = %+v, want frame 1, speed 280 and delta -20", first)
	}
	second := mustSlideTick(t, w, 0, 200)
	if second.Speed != 260 {
		t.Fatalf("second tick speed = %d, want 260", second.Speed)
	}
	if w.Collider().Height != 60 || w.Phase() != impl.PhaseSliding {
		t.Fatalf("state after ticks = height %d phase %v", w.Collider().Height, w.Phase())
	}
}

func TestSlopeAcceleratesDownhillAndDeceleratesUphill(t *testing.T) {
	down := newSlideWarden()
	mustBegin(t, down, 0, 300)
	downhill := mustSlideTick(t, down, 5, 200)
	if downhill.Delta != 20 || downhill.Speed != 320 {
		t.Fatalf("downhill tick = %+v, want delta +20 and speed 320", downhill)
	}

	up := newSlideWarden()
	mustBegin(t, up, 0, 300)
	uphill := mustSlideTick(t, up, -5, 200)
	if uphill.Delta != -60 || uphill.Speed != 240 {
		t.Fatalf("uphill tick = %+v, want delta -60 and speed 240", uphill)
	}

	capped := newSlideWarden()
	mustBegin(t, capped, 0, 300)
	steep := mustSlideTick(t, capped, 10, 200)
	if steep.Delta != 20 || steep.Speed != 320 {
		t.Fatalf("steep downhill tick = %+v, want slope gain capped at +40 before friction", steep)
	}
}

func TestAutoStandWhenSlowAndHeadroomClear(t *testing.T) {
	w := newSlideWarden()
	mustBegin(t, w, 0, 300)
	for i := 0; i < 9; i++ {
		mustSlideTick(t, w, 0, 200)
	}
	if w.Phase() != impl.PhaseSliding || w.Speed() != 120 {
		t.Fatalf("state after 9 ticks = %v speed %d, want sliding speed 120", w.Phase(), w.Speed())
	}
	final := mustSlideTick(t, w, 0, 200)
	if !final.StandAttempted || !final.Stood {
		t.Fatalf("final tick = %+v, want a successful stand attempt", final)
	}
	if w.Phase() != impl.PhaseStanding || w.Collider().Height != 180 || w.Speed() != 100 {
		t.Fatalf("after auto stand = phase %v height %d speed %d, want standing 180 100",
			w.Phase(), w.Collider().Height, w.Speed())
	}
}

func TestBeginSlideFrameAlignment(t *testing.T) {
	w := newSlideWarden()
	result := mustBegin(t, w, 7, 300)
	if result.StartFrame != 7 || w.Frame() != 7 {
		t.Fatalf("start/frame = %d/%d, want 7/7", result.StartFrame, w.Frame())
	}
	report := mustSlideTick(t, w, 0, 200)
	if report.Frame != 8 || w.Frame() != 8 {
		t.Fatalf("tick frame = %d/%d, want 8/8", report.Frame, w.Frame())
	}
}

func TestSlideJumpCancelsSlide(t *testing.T) {
	w := newSlideWarden()
	mustBegin(t, w, 0, 300)
	mustSlideTick(t, w, 0, 200)
	mustSlideTick(t, w, 0, 200)
	jump, err := w.Jump()
	if err != nil {
		t.Fatalf("Jump failed: %v", err)
	}
	if jump.VerticalSpeed != 420 || jump.Frame != 2 {
		t.Fatalf("jump = %+v, want vertical 420 at frame 2", jump)
	}
	if w.Phase() != impl.PhaseAirborne || w.Collider().Height != 180 {
		t.Fatalf("after jump = phase %v height %d, want airborne 180", w.Phase(), w.Collider().Height)
	}
	if err := w.Land(150); err != nil {
		t.Fatalf("Land failed: %v", err)
	}
	if w.Phase() != impl.PhaseStanding || w.Speed() != 150 {
		t.Fatalf("after land = phase %v speed %d, want standing 150", w.Phase(), w.Speed())
	}
}

func TestJumpRejectedWhileStunned(t *testing.T) {
	w := newSlideWarden()
	mustBegin(t, w, 0, 300)
	mustSlideTick(t, w, 0, 200)
	if _, err := w.ApplyHit(impl.HitEvent{HitID: "hit-1", Frame: 1, StunFrames: 4}); err != nil {
		t.Fatalf("ApplyHit failed: %v", err)
	}
	if _, err := w.Jump(); !errors.Is(err, impl.ErrStunned) {
		t.Fatalf("jump while stunned error = %v, want ErrStunned", err)
	}
	if w.Phase() != impl.PhaseStunned || w.Collider().Height != 60 {
		t.Fatalf("stunned state = phase %v height %d, want stunned 60", w.Phase(), w.Collider().Height)
	}
}

func TestHitStunEndsSlideThenStands(t *testing.T) {
	w := newSlideWarden()
	mustBegin(t, w, 0, 300)
	mustSlideTick(t, w, 0, 200)
	report, err := w.ApplyHit(impl.HitEvent{HitID: "hit-1", Frame: 1, StunFrames: 3})
	if err != nil {
		t.Fatalf("ApplyHit failed: %v", err)
	}
	if report.StunUntil != 4 || report.ColliderHeight != 60 || report.Phase != impl.PhaseStunned {
		t.Fatalf("hit report = %+v, want stun until 4 with a lowered collider", report)
	}
	if w.Phase() != impl.PhaseStunned || w.Collider().Height != 60 {
		t.Fatalf("stunned state = phase %v height %d, want stunned 60", w.Phase(), w.Collider().Height)
	}
	for i := 0; i < 3; i++ {
		mustSlideTick(t, w, 0, 200)
	}
	if w.Phase() != impl.PhaseStanding || w.Collider().Height != 180 {
		t.Fatalf("after stun expiry = phase %v height %d, want standing 180",
			w.Phase(), w.Collider().Height)
	}
}

func TestMaxSlideFramesForcesStandAttempt(t *testing.T) {
	w := newSlideWarden()
	mustBegin(t, w, 0, 1000)
	for i := 0; i < 39; i++ {
		mustSlideTick(t, w, 0, 200)
	}
	if w.Phase() != impl.PhaseSliding || w.Speed() != 220 {
		t.Fatalf("after 39 ticks = phase %v speed %d, want sliding 220", w.Phase(), w.Speed())
	}
	final := mustSlideTick(t, w, 0, 200)
	if !final.StandAttempted || !final.Stood {
		t.Fatalf("frame budget tick = %+v, want a forced stand attempt that succeeds", final)
	}
	if w.Phase() != impl.PhaseStanding || w.Speed() != 200 {
		t.Fatalf("after frame budget = phase %v speed %d, want standing 200", w.Phase(), w.Speed())
	}
}

func TestSlideStatsReportCounters(t *testing.T) {
	w := newSlideWarden()
	mustBegin(t, w, 0, 1000)
	mustSlideTick(t, w, 0, 200)
	mustSlideTick(t, w, 0, 200)
	stats := w.Stats()
	if stats.Slides != 1 || stats.Ticks != 2 {
		t.Fatalf("stats slides/ticks = %d/%d, want 1/2", stats.Slides, stats.Ticks)
	}
	if stats.Frame != 2 || stats.Speed != 960 || stats.Phase != impl.PhaseSliding {
		t.Fatalf("stats frame/speed/phase = %d/%d/%v, want 2/960/sliding", stats.Frame, stats.Speed, stats.Phase)
	}
	if stats.ColliderHeight != 60 {
		t.Fatalf("stats collider height = %d, want 60", stats.ColliderHeight)
	}
}

func TestSlideRejectsInvalidAndRegression(t *testing.T) {
	w := newSlideWarden()
	if _, err := w.BeginSlide(impl.SlideRequest{Frame: 0, Speed: -5, Sprinting: true}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative speed error = %v, want ErrInvalidRequest", err)
	}
	if _, err := w.BeginSlide(impl.SlideRequest{Frame: -2, Speed: 300, Sprinting: true}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative frame error = %v, want ErrInvalidRequest", err)
	}
	if _, err := w.Tick(impl.SlideTick{SlopeDegrees: 0, Headroom: 200}); !errors.Is(err, impl.ErrNotSliding) {
		t.Fatalf("standing tick error = %v, want ErrNotSliding", err)
	}
	if err := w.Land(100); !errors.Is(err, impl.ErrNotAirborne) {
		t.Fatalf("standing land error = %v, want ErrNotAirborne", err)
	}
	mustBegin(t, w, 5, 300)
	if _, err := w.BeginSlide(impl.SlideRequest{Frame: 5, Speed: 300, Sprinting: true}); !errors.Is(err, impl.ErrSlideActive) {
		t.Fatalf("second slide error = %v, want ErrSlideActive", err)
	}
	if _, err := w.BeginSlide(impl.SlideRequest{Frame: 4, Speed: 300, Sprinting: true}); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("regressed slide error = %v, want ErrFrameRegression", err)
	}
	if _, err := w.Tick(impl.SlideTick{SlopeDegrees: 90, Headroom: 200}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("steep slope error = %v, want ErrInvalidRequest", err)
	}
	if _, err := w.Tick(impl.SlideTick{SlopeDegrees: 0, Headroom: -1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative headroom error = %v, want ErrInvalidRequest", err)
	}
}

func TestSnapshotRestoreKeepsAbsoluteSlideState(t *testing.T) {
	w := newSlideWarden()
	mustBegin(t, w, 0, 300)
	for i := 0; i < 3; i++ {
		mustSlideTick(t, w, 0, 200)
	}
	data, err := w.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newSlideWarden()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Frame() != 3 || restored.Speed() != 240 || restored.Phase() != impl.PhaseSliding {
		t.Fatalf("restored frame/speed/phase = %d/%d/%v, want 3/240/sliding",
			restored.Frame(), restored.Speed(), restored.Phase())
	}
	if restored.Collider().Height != 60 {
		t.Fatalf("restored collider height = %d, want 60", restored.Collider().Height)
	}
	next := mustSlideTick(t, restored, 0, 200)
	if next.Speed != 220 {
		t.Fatalf("post-restore tick speed = %d, want 220 (no repeated decay)", next.Speed)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	w := newSlideWarden()
	mustBegin(t, w, 0, 300)
	mustSlideTick(t, w, 0, 200)
	mustSlideTick(t, w, 0, 200)
	if err := w.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if w.Frame() != 2 || w.Speed() != 260 || w.Phase() != impl.PhaseSliding {
		t.Fatalf("state after bad restore = %d/%d/%v, want 2/260/sliding",
			w.Frame(), w.Speed(), w.Phase())
	}
}
