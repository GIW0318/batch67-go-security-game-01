package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-08"
)

var grappleCfg = impl.GrappleConfig{
	MaxRange:       300,
	MaxAngleDeg:    60,
	AnchorCapacity: 2,
	MinRope:        40,
	MaxRope:        320,
	PullBreakLimit: 150,
	CooldownFrames: 30,
	HookPriority:   1,
}

func newGrappleWarden() *impl.GrappleAnchorWarden {
	return impl.NewGrappleAnchorWarden(grappleCfg)
}

func mustRegisterAnchor(t *testing.T, w *impl.GrappleAnchorWarden, id string, x, y, priority, capacity int, visible bool) {
	t.Helper()
	spec := impl.AnchorSpec{ID: id, X: x, Y: y, Priority: priority, Capacity: capacity, Visible: visible}
	if err := w.RegisterAnchor(spec); err != nil {
		t.Fatalf("RegisterAnchor(%q) failed: %v", id, err)
	}
}

func mustFire(t *testing.T, w *impl.GrappleAnchorWarden, frame, aimX, aimY int) impl.FireResult {
	t.Helper()
	result, err := w.Fire(impl.FireRequest{Frame: frame, AimX: aimX, AimY: aimY})
	if err != nil {
		t.Fatalf("Fire(frame=%d, aim=(%d,%d)) failed: %v", frame, aimX, aimY, err)
	}
	return result
}

func mustReel(t *testing.T, w *impl.GrappleAnchorWarden, delta int) impl.RopeState {
	t.Helper()
	state, err := w.Reel(delta)
	if err != nil {
		t.Fatalf("Reel(%d) failed: %v", delta, err)
	}
	return state
}

func mustSwing(t *testing.T, w *impl.GrappleAnchorWarden, degrees int) impl.SwingState {
	t.Helper()
	state, err := w.Swing(degrees)
	if err != nil {
		t.Fatalf("Swing(%d) failed: %v", degrees, err)
	}
	return state
}

func TestWardenConfigAndInitialState(t *testing.T) {
	w := newGrappleWarden()
	cfg := w.Config()
	if cfg.MaxRange != 300 || cfg.MinRope != 40 || cfg.CooldownFrames != 30 {
		t.Fatalf("Config() = %+v, want the configured grapple bounds", cfg)
	}
	if w.Frame() != 0 || w.State() != impl.GrappleIdle || w.RopeLength() != 0 || w.PhaseDegrees() != 0 {
		t.Fatalf("initial frame/state/rope/phase = %d/%v/%d/%d, want idle zeros",
			w.Frame(), w.State(), w.RopeLength(), w.PhaseDegrees())
	}
	if w.CooldownRemaining() != 0 {
		t.Fatalf("initial cooldown = %d, want 0", w.CooldownRemaining())
	}
	if _, ok := w.AttachedAnchor(); ok {
		t.Fatal("fresh warden reports an attached anchor")
	}
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
}

func TestRegisterAnchorValidatesSpecs(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	if err := w.RegisterAnchor(impl.AnchorSpec{ID: "A", X: 5, Y: 0, Priority: 1, Capacity: 2, Visible: true}); !errors.Is(err, impl.ErrDuplicateAnchor) {
		t.Fatalf("duplicate anchor error = %v, want ErrDuplicateAnchor", err)
	}
	if err := w.RegisterAnchor(impl.AnchorSpec{ID: "", X: 5, Y: 0, Priority: 1, Capacity: 2, Visible: true}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank anchor error = %v, want ErrInvalidRequest", err)
	}
	if err := w.RegisterAnchor(impl.AnchorSpec{ID: "B", X: 5, Y: 0, Priority: -1, Capacity: 2, Visible: true}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative priority error = %v, want ErrInvalidRequest", err)
	}
	if err := w.RegisterAnchor(impl.AnchorSpec{ID: "C", X: 5, Y: 0, Priority: 1, Capacity: -2, Visible: true}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative capacity error = %v, want ErrInvalidRequest", err)
	}
}

func TestFireFiltersByRangeAngleAndVisibility(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	mustRegisterAnchor(t, w, "G", 400, 0, 9, 2, true)
	mustRegisterAnchor(t, w, "E", 0, 150, 9, 2, true)
	mustRegisterAnchor(t, w, "F", 50, 0, 9, 2, false)
	if _, err := w.Fire(impl.FireRequest{Frame: 0, AimX: 0, AimY: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero aim error = %v, want ErrInvalidRequest", err)
	}
	result := mustFire(t, w, 0, 1, 0)
	if result.AnchorID != "A" || result.RopeLength != 100 || result.Score != 0 {
		t.Fatalf("fire result = %+v, want anchor A at rope 100 and score 0", result)
	}
	if got, ok := w.AttachedAnchor(); !ok || got != "A" {
		t.Fatalf("attached anchor = %q/%v, want A", got, ok)
	}
}

func TestFirePicksHighestScore(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 3, 2, true)
	mustRegisterAnchor(t, w, "B", 200, 0, 1, 2, true)
	mustRegisterAnchor(t, w, "C", 150, 0, 2, 2, true)
	result := mustFire(t, w, 0, 1, 0)
	if result.AnchorID != "A" || result.Score != 200 || result.RopeLength != 100 {
		t.Fatalf("fire result = %+v, want the priority 3 anchor at score 200", result)
	}
	if stats := w.Stats(); stats.Attachments != 1 || stats.Fires != 1 {
		t.Fatalf("stats = %+v, want one fire and one attachment", stats)
	}
}

func TestFireFailsWithoutCandidate(t *testing.T) {
	w := newGrappleWarden()
	if _, err := w.Fire(impl.FireRequest{Frame: 0, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrNoAnchor) {
		t.Fatalf("empty fire error = %v, want ErrNoAnchor", err)
	}
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	result := mustFire(t, w, 1, 1, 0)
	if result.AnchorID != "A" || result.CooldownUntil != 31 {
		t.Fatalf("fire after failure = %+v, want anchor A with cooldown until 31", result)
	}
	if stats := w.Stats(); stats.FireFailures != 1 || stats.Fires != 1 {
		t.Fatalf("stats = %+v, want one failure and one fire", stats)
	}
}

func TestFireOccupiesAnchorAndStartsCooldown(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 1, true)
	result := mustFire(t, w, 0, 1, 0)
	if result.AnchorID != "A" || result.CooldownUntil != 30 {
		t.Fatalf("fire result = %+v, want anchor A and cooldown until 30", result)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "p2", Priority: 1}); !errors.Is(err, impl.ErrAnchorFull) {
		t.Fatalf("equal priority claim error = %v, want ErrAnchorFull", err)
	}
	if _, err := w.Detach("manual"); err != nil {
		t.Fatalf("Detach failed: %v", err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "p2", Priority: 1}); err != nil {
		t.Fatalf("claim after detach failed: %v", err)
	}
	if _, err := w.Fire(impl.FireRequest{Frame: 1, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrCooldown) {
		t.Fatalf("fire during cooldown error = %v, want ErrCooldown", err)
	}
	if err := w.Release("A", "p2"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	mustFire(t, w, 30, 1, 0)
}

func TestFireUsesNextBestWhenTopIsFull(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 3, 1, true)
	mustRegisterAnchor(t, w, "B", 200, 0, 1, 2, true)
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "p1", Priority: 5}); err != nil {
		t.Fatalf("first claim failed: %v", err)
	}
	result := mustFire(t, w, 0, 1, 0)
	if result.AnchorID != "B" || result.Score != -100 || result.RopeLength != 200 {
		t.Fatalf("fire result = %+v, want the next best anchor B", result)
	}
	if _, err := w.Detach("manual"); err != nil {
		t.Fatalf("Detach failed: %v", err)
	}
	if _, err := w.Fire(impl.FireRequest{Frame: 1, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrCooldown) {
		t.Fatalf("cooldown error = %v, want ErrCooldown", err)
	}
	if err := w.Release("A", "p1"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	again := mustFire(t, w, 30, 1, 0)
	if again.AnchorID != "A" {
		t.Fatalf("fire after release = %+v, want anchor A", again)
	}
}

func TestReelAdjustsRopeLengths(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	mustFire(t, w, 0, 1, 0)
	short := mustReel(t, w, 20)
	if short.RopeLength != 80 {
		t.Fatalf("reel 20 rope = %d, want 80", short.RopeLength)
	}
	long := mustReel(t, w, -50)
	if long.RopeLength != 130 {
		t.Fatalf("pay out rope = %d, want 130", long.RopeLength)
	}
	if long.AnchorID != "A" || w.RopeLength() != 130 {
		t.Fatalf("rope state = %+v current %d, want anchor A at 130", long, w.RopeLength())
	}
}

func TestSwingAdvancesPhase(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	mustFire(t, w, 0, 1, 0)
	first := mustSwing(t, w, 90)
	if first.PhaseDegrees != 90 || first.RopeLength != 100 {
		t.Fatalf("swing 90 = %+v, want phase 90 at rope 100", first)
	}
	wrapped := mustSwing(t, w, 300)
	if wrapped.PhaseDegrees != 30 {
		t.Fatalf("swing 300 = %d, want wrapped phase 30", wrapped.PhaseDegrees)
	}
	back := mustSwing(t, w, -60)
	if back.PhaseDegrees != 330 {
		t.Fatalf("swing -60 = %d, want phase 330", back.PhaseDegrees)
	}
	if _, err := w.Swing(400); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("oversized swing error = %v, want ErrInvalidRequest", err)
	}
	if w.PhaseDegrees() != 330 {
		t.Fatalf("phase after rejected swing = %d, want 330", w.PhaseDegrees())
	}
}

func TestDetachKeepsVelocityAndCooldown(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	mustFire(t, w, 0, 1, 0)
	if err := w.SetVelocity(impl.Velocity{X: 12, Y: -4}); err != nil {
		t.Fatalf("SetVelocity failed: %v", err)
	}
	if _, err := w.Reel(10); err != nil {
		t.Fatalf("Reel failed: %v", err)
	}
	report, err := w.Detach("manual")
	if err != nil {
		t.Fatalf("Detach failed: %v", err)
	}
	if report.Reason != "manual" || report.Broke || report.Velocity != (impl.Velocity{X: 12, Y: -4}) {
		t.Fatalf("detach report = %+v, want manual release with the current velocity", report)
	}
	if w.State() != impl.GrappleIdle || w.RopeLength() != 0 {
		t.Fatalf("after detach = state %v rope %d, want idle and zero rope", w.State(), w.RopeLength())
	}
	if _, err := w.Fire(impl.FireRequest{Frame: 5, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrCooldown) {
		t.Fatalf("fire during cooldown error = %v, want ErrCooldown", err)
	}
	if got := w.CooldownRemaining(); got != 25 {
		t.Fatalf("cooldown remaining at frame 5 = %d, want 25", got)
	}
	again := mustFire(t, w, 30, 1, 0)
	if again.AnchorID != "A" || again.CooldownUntil != 60 {
		t.Fatalf("fire after cooldown = %+v, want anchor A with cooldown until 60", again)
	}
	second, err := w.Detach("manual")
	if err != nil {
		t.Fatalf("second Detach after cooldown expired failed: %v", err)
	}
	if second.Reason != "manual" || second.Broke || second.Velocity != (impl.Velocity{X: 12, Y: -4}) {
		t.Fatalf("second detach report = %+v, want manual release keeping the velocity", second)
	}
	if _, err := w.Detach("manual"); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("third detach error = %v, want ErrNotAttached", err)
	}
}

func TestRemoveAnchorDetaches(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	mustFire(t, w, 0, 1, 0)
	if err := w.RemoveAnchor("A"); err != nil {
		t.Fatalf("RemoveAnchor failed: %v", err)
	}
	if w.State() != impl.GrappleIdle {
		t.Fatalf("state after anchor removal = %v, want idle", w.State())
	}
	if _, ok := w.AttachedAnchor(); ok {
		t.Fatal("anchor removal kept the attachment record")
	}
	if err := w.RemoveAnchor("A"); !errors.Is(err, impl.ErrUnknownAnchor) {
		t.Fatalf("second removal error = %v, want ErrUnknownAnchor", err)
	}
	if _, err := w.Fire(impl.FireRequest{Frame: 30, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrNoAnchor) {
		t.Fatalf("fire after removal error = %v, want ErrNoAnchor", err)
	}
}

func TestHigherPriorityClaimEvictsAttachment(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	mustFire(t, w, 0, 1, 0)
	if err := w.SetVelocity(impl.Velocity{X: 7, Y: 0}); err != nil {
		t.Fatalf("SetVelocity failed: %v", err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "p2", Priority: 5}); err != nil {
		t.Fatalf("high priority claim failed: %v", err)
	}
	if w.State() != impl.GrappleIdle {
		t.Fatalf("state after eviction = %v, want idle", w.State())
	}
	if _, ok := w.AttachedAnchor(); ok {
		t.Fatal("eviction kept the attachment record")
	}
	if w.Velocity() != (impl.Velocity{X: 7, Y: 0}) {
		t.Fatalf("velocity after eviction = %+v, want it preserved", w.Velocity())
	}
	again := mustFire(t, w, 30, 1, 0)
	if again.AnchorID != "A" {
		t.Fatalf("fire after eviction = %+v, want anchor A with a free slot", again)
	}
}

func TestApplyPullBreaksAboveLimit(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	mustFire(t, w, 0, 1, 0)
	if err := w.SetVelocity(impl.Velocity{X: 30, Y: -5}); err != nil {
		t.Fatalf("SetVelocity failed: %v", err)
	}
	soft, err := w.ApplyPull(100)
	if err != nil {
		t.Fatalf("ApplyPull(100) failed: %v", err)
	}
	if soft.Broke || w.State() != impl.GrappleAttached {
		t.Fatalf("soft pull = %+v state %v, want a still attached rope", soft, w.State())
	}
	report, err := w.ApplyPull(200)
	if err != nil {
		t.Fatalf("ApplyPull(200) failed: %v", err)
	}
	if !report.Broke || report.Reason != "pull" {
		t.Fatalf("pull report = %+v, want a pull break", report)
	}
	if w.State() != impl.GrappleIdle || w.Velocity() != (impl.Velocity{X: 30, Y: -5}) {
		t.Fatalf("after pull break = state %v velocity %+v, want idle with velocity kept", w.State(), w.Velocity())
	}
	if got := w.CooldownRemaining(); got != 30 {
		t.Fatalf("cooldown after break = %d, want 30 without a refund", got)
	}
	if _, err := w.ApplyPull(1); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("pull after break error = %v, want ErrNotAttached", err)
	}
}

func TestSnapshotRestoreKeepsSwing(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	mustFire(t, w, 0, 1, 0)
	if _, err := w.Reel(20); err != nil {
		t.Fatalf("Reel failed: %v", err)
	}
	if _, err := w.Swing(45); err != nil {
		t.Fatalf("Swing failed: %v", err)
	}
	if err := w.SetVelocity(impl.Velocity{X: 3, Y: 4}); err != nil {
		t.Fatalf("SetVelocity failed: %v", err)
	}
	data, err := w.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newGrappleWarden()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.State() != impl.GrappleAttached || restored.RopeLength() != 80 || restored.PhaseDegrees() != 45 {
		t.Fatalf("restored state/rope/phase = %v/%d/%d, want attached/80/45",
			restored.State(), restored.RopeLength(), restored.PhaseDegrees())
	}
	if id, ok := restored.AttachedAnchor(); !ok || id != "A" {
		t.Fatalf("restored anchor = %q/%v, want A", id, ok)
	}
	if restored.Velocity() != (impl.Velocity{X: 3, Y: 4}) || restored.CooldownRemaining() != 30 {
		t.Fatalf("restored velocity/cooldown = %+v/%d, want (3,4)/30", restored.Velocity(), restored.CooldownRemaining())
	}
	if _, err := restored.Fire(impl.FireRequest{Frame: 10, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrAlreadyAttached) {
		t.Fatalf("restored fire error = %v, want ErrAlreadyAttached", err)
	}
	short := mustReel(t, restored, 1)
	if short.RopeLength != 79 {
		t.Fatalf("restored reel rope = %d, want 79", short.RopeLength)
	}
	if err := restored.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "p9", Priority: 1}); err != nil {
		t.Fatalf("restored occupancy claim failed: %v", err)
	}
}

func TestInvalidFramesAndMalformedSnapshot(t *testing.T) {
	w := newGrappleWarden()
	mustRegisterAnchor(t, w, "A", 100, 0, 1, 2, true)
	if _, err := w.Fire(impl.FireRequest{Frame: -1, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative frame error = %v, want ErrInvalidRequest", err)
	}
	mustFire(t, w, 5, 1, 0)
	if _, err := w.Fire(impl.FireRequest{Frame: 4, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("regressed fire error = %v, want ErrFrameRegression", err)
	}
	if _, err := w.Fire(impl.FireRequest{Frame: 5, AimX: 0, AimY: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero aim error = %v, want ErrInvalidRequest", err)
	}
	if err := w.Restore([]byte("bad-grapple")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if w.Frame() != 5 || w.State() != impl.GrappleAttached || w.RopeLength() != 100 {
		t.Fatalf("state after bad restore = %d/%v/%d, want 5/attached/100", w.Frame(), w.State(), w.RopeLength())
	}
	idle := newGrappleWarden()
	if _, err := idle.Reel(1); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("idle reel error = %v, want ErrNotAttached", err)
	}
	if _, err := idle.Swing(1); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("idle swing error = %v, want ErrNotAttached", err)
	}
	if _, err := idle.Detach("manual"); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("idle detach error = %v, want ErrNotAttached", err)
	}
	if _, err := idle.ApplyPull(1); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("idle pull error = %v, want ErrNotAttached", err)
	}
}
