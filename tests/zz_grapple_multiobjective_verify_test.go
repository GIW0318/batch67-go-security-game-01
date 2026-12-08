package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-dev-08"
)

func gvCfg() impl.GrappleConfig {
	return impl.GrappleConfig{
		MaxRange:       300,
		MaxAngleDeg:    60,
		AnchorCapacity: 2,
		MinRope:        40,
		MaxRope:        320,
		PullBreakLimit: 150,
		CooldownFrames: 30,
		HookPriority:   1,
	}
}

func gvRegister(t *testing.T, w *impl.GrappleAnchorWarden, id string, x, y, priority, capacity int, visible bool) {
	t.Helper()
	err := w.RegisterAnchor(impl.AnchorSpec{ID: id, X: x, Y: y, Priority: priority, Capacity: capacity, Visible: visible})
	if err != nil {
		t.Fatalf("RegisterAnchor(%s): %v", id, err)
	}
}

func gvFire(t *testing.T, w *impl.GrappleAnchorWarden, frame, ax, ay int) impl.FireResult {
	t.Helper()
	res, err := w.Fire(impl.FireRequest{Frame: frame, AimX: ax, AimY: ay})
	if err != nil {
		t.Fatalf("Fire(frame=%d aim=%d,%d): %v", frame, ax, ay, err)
	}
	return res
}

// TestGVNarrativeFullTopFallsBackAndFailedLaunchHasNoBudget reproduces the
// prompt's headline failure chain and proves the corrected behaviour.
func TestGVNarrativeFullTopFallsBackAndFailedLaunchHasNoBudget(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w, "TOP", 100, 0, 9, 1, true)
	gvRegister(t, w, "MID", 150, 0, 5, 2, true)
	gvRegister(t, w, "LOW", 200, 0, 1, 2, true)

	if err := w.Occupy(impl.AnchorClaim{AnchorID: "TOP", OwnerID: "rival-top", Priority: 9}); err != nil {
		t.Fatalf("fill TOP: %v", err)
	}

	// Highest-score candidate TOP is full -> atomic next-best selection MID.
	res := gvFire(t, w, 0, 1, 0)
	if res.AnchorID != "MID" || res.RopeLength != 150 || res.Score != 350 || res.CooldownUntil != 30 {
		t.Fatalf("fallback fire = %+v, want MID rope150 score350 cdUntil30", res)
	}
	if id, ok := w.AttachedAnchor(); !ok || id != "MID" {
		t.Fatalf("attached = %q/%v, want MID", id, ok)
	}
	t.Logf("full top -> next best %s (score=%d rope=%d)", res.AnchorID, res.Score, res.RopeLength)

	if _, err := w.Detach("cycle"); err != nil {
		t.Fatalf("detach MID: %v", err)
	}

	// Fill every remaining slot so the next launch has no candidate.
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "MID", OwnerID: "m1", Priority: 1}); err != nil {
		t.Fatal(err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "MID", OwnerID: "m2", Priority: 1}); err != nil {
		t.Fatal(err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "LOW", OwnerID: "l1", Priority: 1}); err != nil {
		t.Fatal(err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "LOW", OwnerID: "l2", Priority: 1}); err != nil {
		t.Fatal(err)
	}

	// At frame 30 the previous cooldown has elapsed; selection now fails with
	// ErrNoAnchor because every anchor is full.
	if _, err := w.Fire(impl.FireRequest{Frame: 30, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrNoAnchor) {
		t.Fatalf("all-full fire error = %v, want ErrNoAnchor", err)
	}
	if st := w.Stats(); st.CooldownUntil != 30 || st.FireFailures != 1 || st.Fires != 1 {
		t.Fatalf("after failed launch stats = %+v, want cdUntil30 failures1 fires1", st)
	}
	if w.State() != impl.GrappleIdle {
		t.Fatalf("failed launch left state %v", w.State())
	}
	for _, id := range []string{"TOP", "MID", "LOW"} {
		if err := w.Occupy(impl.AnchorClaim{AnchorID: id, OwnerID: "intruder", Priority: 1}); !errors.Is(err, impl.ErrAnchorFull) {
			t.Fatalf("probe %s after failed fire: %v, want ErrAnchorFull (no leaked slot)", id, err)
		}
	}
	t.Log("all-full failure occupied 0 slots and did not move cooldown endpoint")

	// Empty warden: failure must leave cooldown at absolute zero.
	empty := impl.NewGrappleAnchorWarden(gvCfg())
	if _, err := empty.Fire(impl.FireRequest{Frame: 0, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrNoAnchor) {
		t.Fatalf("empty fire = %v, want ErrNoAnchor", err)
	}
	if empty.Stats().CooldownUntil != 0 || empty.CooldownRemaining() != 0 {
		t.Fatalf("empty failure advanced cooldown: stats=%+v remaining=%d", empty.Stats(), empty.CooldownRemaining())
	}
	gvRegister(t, empty, "A", 100, 0, 1, 2, true)
	ok := gvFire(t, empty, 1, 1, 0)
	if ok.CooldownUntil != 31 {
		t.Fatalf("fire at frame1 cdUntil=%d, want 31", ok.CooldownUntil)
	}
}

// TestGVGoal2CooldownWindowRejection verifies 100% rejection inside the
// cooldown window and an exact boundary opening at frame == CooldownUntil.
func TestGVGoal2CooldownWindowRejection(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w, "A", 100, 0, 1, 2, true)
	first := gvFire(t, w, 0, 1, 0)
	if first.CooldownUntil != 30 {
		t.Fatalf("cdUntil=%d want 30", first.CooldownUntil)
	}
	if _, err := w.Detach("manual"); err != nil {
		t.Fatal(err)
	}
	rejected := 0
	for frame := 1; frame < 30; frame++ {
		_, err := w.Fire(impl.FireRequest{Frame: frame, AimX: 1, AimY: 0})
		if !errors.Is(err, impl.ErrCooldown) {
			t.Fatalf("frame %d fire error = %v, want ErrCooldown", frame, err)
		}
		rejected++
		if got := w.CooldownRemaining(); got != 30-frame {
			t.Fatalf("frame %d remaining=%d want %d", frame, got, 30-frame)
		}
	}
	if rejected != 29 {
		t.Fatalf("rejected count=%d want 29", rejected)
	}
	if w.Stats().CooldownUntil != 30 {
		t.Fatalf("rejected requests moved cooldown endpoint to %d", w.Stats().CooldownUntil)
	}
	// Boundary is inclusive: frame 30 == CooldownUntil is ready.
	again := gvFire(t, w, 30, 1, 0)
	if again.AnchorID != "A" || again.CooldownUntil != 60 {
		t.Fatalf("boundary fire = %+v want A cdUntil60", again)
	}
	// The 29 rejected launches leaked no claim: warden holds one slot and a
	// single external claim still fits in capacity 2.
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "p", Priority: 1}); err != nil {
		t.Fatalf("occupy after cooldown window failed (possible leaked claim): %v", err)
	}
	t.Logf("cooldown window rejected %d/29 frames at 100%%; boundary fire accepted", rejected)
}

// TestGVGoal1Throughput is the quantitative gate: with usable candidates the
// success rate is 100% and effective successful attachments stay far above
// the 200/s acceptance threshold, including full-top next-best selection.
func TestGVGoal1Throughput(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w, "top", 100, 0, 9, 1, true)
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "top", OwnerID: "rival", Priority: 9}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		gvRegister(t, w, fmt.Sprintf("a%02d", i), 60+20*i, 0, 1+i%4, 16, true)
	}

	const cycles = 5000
	start := time.Now()
	for i := 0; i < cycles; i++ {
		frame := i * 30
		res, err := w.Fire(impl.FireRequest{Frame: frame, AimX: 1, AimY: 0})
		if err != nil {
			t.Fatalf("cycle %d fire failed (success rate must be 100%% with candidates): %v", i, err)
		}
		if res.AnchorID == "top" || res.AnchorID == "" {
			t.Fatalf("cycle %d selected invalid/full anchor %q", i, res.AnchorID)
		}
		if _, err := w.Detach("cycle"); err != nil {
			t.Fatalf("cycle %d detach: %v", i, err)
		}
	}
	elapsed := time.Since(start)
	rate := float64(cycles) / elapsed.Seconds()
	st := w.Stats()
	if st.Attachments != cycles || st.Fires != cycles || st.FireFailures != 0 {
		t.Fatalf("stats = %+v, want %d attachments/fires and 0 failures", st, cycles)
	}
	t.Logf("GOAL1 throughput: %d successful attachments in %s = %.0f attach/s (threshold 200)", cycles, elapsed, rate)
	if rate < 200 {
		t.Fatalf("throughput %.1f/s below 200/s threshold", rate)
	}
}

// TestGVReelBoundsAreAtomic reproduces the "reel past minimum hard-pulls the
// character" defect class: boundary crossings are rejected and length stays.
func TestGVReelBoundsAreAtomic(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w, "A", 100, 0, 1, 2, true)
	gvFire(t, w, 0, 1, 0)

	edge, err := w.Reel(60) // 100 -> exactly MinRope 40
	if err != nil || edge.RopeLength != 40 {
		t.Fatalf("reel to min = %+v err=%v, want length 40", edge, err)
	}
	if _, err := w.Reel(1); !errors.Is(err, impl.ErrRopeTooShort) {
		t.Fatalf("reel below min error = %v, want ErrRopeTooShort", err)
	}
	if w.RopeLength() != 40 || w.State() != impl.GrappleAttached {
		t.Fatalf("rope/state after rejected short reel = %d/%v, want 40/attached", w.RopeLength(), w.State())
	}
	if _, err := w.Reel(-280); err != nil || w.RopeLength() != 320 { // 40 -> MaxRope
		t.Fatalf("payout to max: rope=%d err=%v", w.RopeLength(), err)
	}
	if _, err := w.Reel(-1); !errors.Is(err, impl.ErrRopeTooLong) {
		t.Fatalf("payout past max error = %v, want ErrRopeTooLong", err)
	}
	if w.RopeLength() != 320 {
		t.Fatalf("rope after rejected long payout = %d, want 320", w.RopeLength())
	}
	ok, err := w.Reel(100)
	if err != nil || ok.RopeLength != 220 {
		t.Fatalf("reel back = %+v err=%v want 220", ok, err)
	}
}

// TestGVDiagonalScoringAndBearing locks the integer distance/score/phase
// derivation for non-axis anchors.
func TestGVDiagonalScoringAndBearing(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w, "D", 100, 100, 1, 2, true) // hypot = 141.42 -> integer 141
	res := gvFire(t, w, 0, 1, 0)
	if res.RopeLength != 141 || res.Score != -41 {
		t.Fatalf("diagonal fire = %+v, want rope141 score -41", res)
	}
	if w.PhaseDegrees() != 45 {
		t.Fatalf("initial bearing = %d, want 45", w.PhaseDegrees())
	}

	w2 := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w2, "E", 3, 4, 2, 2, true) // exact 5
	r2 := gvFire(t, w2, 0, 1, 0)
	if r2.RopeLength != 5 || r2.Score != 195 || w2.PhaseDegrees() != 53 { // atan2(4,3)=53.13 -> 53
		t.Fatalf("3-4-5 fire rope=%d score=%d phase=%d, want 5/195/53", r2.RopeLength, r2.Score, w2.PhaseDegrees())
	}
}

// TestGVAnchorDestroyDetachesSameFrameAndKeepsVelocity covers the anchor
// destruction defect: no lingering rope, velocity not zeroed, cooldown kept.
func TestGVAnchorDestroyDetachesSameFrameAndKeepsVelocity(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w, "A", 100, 0, 1, 2, true)
	gvFire(t, w, 0, 1, 0)
	if err := w.SetVelocity(impl.Velocity{X: -25, Y: 9}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Swing(30); err != nil {
		t.Fatal(err)
	}
	if err := w.RemoveAnchor("A"); err != nil {
		t.Fatalf("RemoveAnchor: %v", err)
	}
	if w.State() != impl.GrappleIdle {
		t.Fatalf("state after destroy = %v, want idle (rope must not linger)", w.State())
	}
	if id, ok := w.AttachedAnchor(); ok || id != "" {
		t.Fatalf("attached anchor after destroy = %q/%v, want none", id, ok)
	}
	if v := w.Velocity(); v != (impl.Velocity{X: -25, Y: 9}) {
		t.Fatalf("velocity after destroy = %+v, want preserved (-25,9), not zeroed", v)
	}
	if w.RopeLength() != 0 || w.PhaseDegrees() != 0 {
		t.Fatalf("rope/phase after destroy = %d/%d, want 0/0", w.RopeLength(), w.PhaseDegrees())
	}
	if w.CooldownRemaining() != 30 {
		t.Fatalf("cooldown after destroy remaining=%d, want 30 unchanged", w.CooldownRemaining())
	}
	if st := w.Stats(); st.Breaks != 1 {
		t.Fatalf("breaks=%d want 1", st.Breaks)
	}
	if err := w.RemoveAnchor("A"); !errors.Is(err, impl.ErrUnknownAnchor) {
		t.Fatalf("second remove = %v want ErrUnknownAnchor", err)
	}
	if _, err := w.Fire(impl.FireRequest{Frame: 30, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrNoAnchor) {
		t.Fatalf("fire after destroy at frame30 = %v want ErrNoAnchor", err)
	}
}

// TestGVPriorityEvictionAndCapacityPreemption covers high-priority claim
// eviction of the hook plus strict no-preemption of external holders.
func TestGVPriorityEvictionAndCapacityPreemption(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w, "A", 100, 0, 1, 2, true)
	gvFire(t, w, 0, 1, 0)
	if err := w.SetVelocity(impl.Velocity{X: 7, Y: 0}); err != nil {
		t.Fatal(err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "p2", Priority: 5}); err != nil {
		t.Fatalf("high-priority occupy: %v", err)
	}
	if w.State() != impl.GrappleIdle {
		t.Fatalf("state after eviction = %v want idle", w.State())
	}
	if v := w.Velocity(); v != (impl.Velocity{X: 7, Y: 0}) {
		t.Fatalf("velocity after eviction = %+v want (7,0)", v)
	}
	// The evicted hook slot is free again: one more claim fits capacity 2.
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "p3", Priority: 1}); err != nil {
		t.Fatalf("claim after eviction should fit: %v", err)
	}
	if err := w.Release("A", "p3"); err != nil {
		t.Fatal(err)
	}
	again := gvFire(t, w, 30, 1, 0)
	if again.AnchorID != "A" {
		t.Fatalf("refire after eviction = %+v want A (p2 still holds one slot)", again)
	}

	// Capacity-1 anchor: a higher-priority claim evicts the hook, but a later
	// external claim cannot preempt the new external holder.
	w2 := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w2, "B", 100, 0, 1, 1, true)
	gvFire(t, w2, 0, 1, 0)
	if err := w2.Occupy(impl.AnchorClaim{AnchorID: "B", OwnerID: "rival", Priority: 5}); err != nil {
		t.Fatalf("cap1 preempt occupy: %v", err)
	}
	if w2.State() != impl.GrappleIdle {
		t.Fatal("cap1 eviction did not detach")
	}
	if err := w2.Occupy(impl.AnchorClaim{AnchorID: "B", OwnerID: "intruder", Priority: 9}); !errors.Is(err, impl.ErrAnchorFull) {
		t.Fatalf("external preemption attempt = %v want ErrAnchorFull", err)
	}
}

// TestGVSnapshotRestoreContinuesAbsoluteState verifies rope/phase/claims and
// all scalar budgets survive restore and keep advancing instead of relaunch.
func TestGVSnapshotRestoreContinuesAbsoluteState(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w, "A", 100, 0, 1, 2, true)
	gvFire(t, w, 0, 1, 0)
	if _, err := w.Reel(20); err != nil { // 100 -> 80
		t.Fatal(err)
	}
	if _, err := w.Swing(45); err != nil { // phase 45
		t.Fatal(err)
	}
	if err := w.SetVelocity(impl.Velocity{X: 3, Y: 4}); err != nil {
		t.Fatal(err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "p9", Priority: 1}); err != nil {
		t.Fatal(err)
	}
	snap1, err := w.Snapshot()
	if err != nil || len(snap1) == 0 {
		t.Fatalf("snapshot: %d bytes err=%v", len(snap1), err)
	}
	snap2, _ := w.Snapshot()
	if string(snap1) != string(snap2) {
		t.Fatal("snapshots of unchanged state are not deterministic")
	}

	restored := impl.NewGrappleAnchorWarden(gvCfg())
	if err := restored.Restore(snap1); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.State() != impl.GrappleAttached || restored.RopeLength() != 80 || restored.PhaseDegrees() != 45 {
		t.Fatalf("restored = %v rope%d phase%d, want attached/80/45", restored.State(), restored.RopeLength(), restored.PhaseDegrees())
	}
	if id, ok := restored.AttachedAnchor(); !ok || id != "A" {
		t.Fatalf("restored anchor = %q/%v want A", id, ok)
	}
	if v := restored.Velocity(); v != (impl.Velocity{X: 3, Y: 4}) {
		t.Fatalf("restored velocity = %+v", v)
	}
	if restored.CooldownRemaining() != 30 || restored.Stats().Attachments != 1 {
		t.Fatalf("restored cd=%d stats=%+v", restored.CooldownRemaining(), restored.Stats())
	}
	// Continue swinging/reeling from the absolute restored values.
	if s, err := restored.Swing(10); err != nil || s.PhaseDegrees != 55 {
		t.Fatalf("swing after restore = %+v err=%v want phase55", s, err)
	}
	if r, err := restored.Reel(1); err != nil || r.RopeLength != 79 {
		t.Fatalf("reel after restore = %+v err=%v want 79", r, err)
	}
	// Bad snapshots must be rejected without mutating the live restored warden.
	before := restored.RopeLength()
	for _, bad := range [][]byte{nil, []byte("bad-grapple"), []byte(`{"magic":"nope"}`), []byte(`{"magic":"gsb-batch67-go-game-dev-08-grapple","version":99}`)} {
		if err := restored.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) = %v want ErrBadSnapshot", string(bad), err)
		}
	}
	if restored.RopeLength() != before || restored.PhaseDegrees() != 55 || restored.State() != impl.GrappleAttached {
		t.Fatal("bad restore mutated the warden")
	}
}

// TestGVEdgeInputs covers null-ish, duplicate, out-of-range and ordering edges.
func TestGVEdgeInputs(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	if err := w.RegisterAnchor(impl.AnchorSpec{ID: "", X: 1, Y: 0, Priority: 1, Capacity: 2}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank id = %v want ErrInvalidRequest", err)
	}
	if err := w.RegisterAnchor(impl.AnchorSpec{ID: "N", Priority: -1, Capacity: 2}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative priority = %v", err)
	}
	if err := w.RegisterAnchor(impl.AnchorSpec{ID: "N", Priority: 1, Capacity: -1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative capacity = %v", err)
	}
	gvRegister(t, w, "A", 100, 0, 1, 2, true)
	if err := w.RegisterAnchor(impl.AnchorSpec{ID: "A", X: 100, Y: 0, Priority: 1, Capacity: 2, Visible: true}); !errors.Is(err, impl.ErrDuplicateAnchor) {
		t.Fatalf("duplicate anchor = %v want ErrDuplicateAnchor", err)
	}

	if _, err := w.Fire(impl.FireRequest{Frame: -1, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative frame = %v", err)
	}
	if _, err := w.Fire(impl.FireRequest{Frame: 0, AimX: 0, AimY: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero aim = %v", err)
	}
	gvFire(t, w, 5, 1, 0)
	if _, err := w.Fire(impl.FireRequest{Frame: 4, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("regression = %v", err)
	}
	if _, err := w.Fire(impl.FireRequest{Frame: 6, AimX: 1, AimY: 0}); !errors.Is(err, impl.ErrAlreadyAttached) {
		t.Fatalf("re-fire while attached = %v want ErrAlreadyAttached", err)
	}

	if err := w.Occupy(impl.AnchorClaim{AnchorID: "", OwnerID: "o"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("occupy blank anchor = %v", err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: ""}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("occupy blank owner = %v", err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "GHOST", OwnerID: "o"}); !errors.Is(err, impl.ErrUnknownAnchor) {
		t.Fatalf("occupy unknown = %v", err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "dup", Priority: 1}); err != nil {
		t.Fatal(err)
	}
	if err := w.Occupy(impl.AnchorClaim{AnchorID: "A", OwnerID: "dup", Priority: 2}); !errors.Is(err, impl.ErrDuplicateClaim) {
		t.Fatalf("duplicate claim = %v want ErrDuplicateClaim", err)
	}
	if err := w.Release("GHOST", "o"); !errors.Is(err, impl.ErrUnknownAnchor) {
		t.Fatalf("release unknown anchor = %v", err)
	}
	if err := w.Release("A", "nobody"); !errors.Is(err, impl.ErrClaimNotFound) {
		t.Fatalf("release missing claim = %v want ErrClaimNotFound", err)
	}
	if err := w.Release("", "o"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("release blank = %v", err)
	}

	// Swing budget boundary: one full turn is legal and normalises; beyond is rejected atomically.
	if s, err := w.Swing(360); err != nil || s.PhaseDegrees != 0 {
		t.Fatalf("swing +360 = %+v err=%v want phase0", s, err)
	}
	if _, err := w.Swing(361); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("swing +361 = %v want ErrInvalidRequest", err)
	}
	if _, err := w.Swing(-361); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("swing -361 = %v want ErrInvalidRequest", err)
	}
	if w.PhaseDegrees() != 0 {
		t.Fatalf("phase after rejected swings = %d want 0", w.PhaseDegrees())
	}

	// Pull threshold is strict and soft pulls never detach.
	if soft, err := w.ApplyPull(150); err != nil || soft.Broke {
		t.Fatalf("pull at limit = %+v err=%v want soft", soft, err)
	}
	if soft, err := w.ApplyPull(0); err != nil || soft.Broke {
		t.Fatalf("pull zero = %+v err=%v want soft", soft, err)
	}
	if hard, err := w.ApplyPull(151); err != nil || !hard.Broke || hard.Reason != "pull" {
		t.Fatalf("pull over limit = %+v err=%v want break", hard, err)
	}
	if w.State() != impl.GrappleIdle {
		t.Fatal("over-limit pull did not detach")
	}
}

// TestGVConcurrentPerWardenCycles runs many independent wardens in parallel
// through full fire/detach cycles plus random rope/swing/claim operations.
func TestGVConcurrentPerWardenCycles(t *testing.T) {
	const workers = 16
	const cycles = 300
	var wg sync.WaitGroup
	var totalAttach int64
	for g := 0; g < workers; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			w := impl.NewGrappleAnchorWarden(gvCfg())
			gvRegister(t, w, "A", 100, 0, 1, 4, true)
			for i := 0; i < cycles; i++ {
				frame := i * 30
				res, err := w.Fire(impl.FireRequest{Frame: frame, AimX: 1, AimY: 0})
				if err != nil {
					t.Errorf("worker %d cycle %d fire: %v", worker, i, err)
					return
				}
				atomic.AddInt64(&totalAttach, 1)
				if _, err := w.Reel(10); err != nil {
					t.Errorf("worker %d reel: %v", worker, err)
					return
				}
				if _, err := w.Swing(7); err != nil {
					t.Errorf("worker %d swing: %v", worker, err)
					return
				}
				if _, err := w.Detach("cycle"); err != nil {
					t.Errorf("worker %d detach: %v", worker, err)
					return
				}
				if i%17 == 0 {
					if data, err := w.Snapshot(); err == nil {
						w2 := impl.NewGrappleAnchorWarden(gvCfg())
						if err := w2.Restore(data); err != nil {
							t.Errorf("worker %d restore: %v", worker, err)
							return
						}
					}
				}
				_ = res
			}
		}(g)
	}
	wg.Wait()
	if got := atomic.LoadInt64(&totalAttach); got != int64(workers*cycles) {
		t.Fatalf("parallel attachments = %d want %d", got, workers*cycles)
	}
}

// TestGVSharedWardenReaderStorm hammers one shared warden with readers and
// snapshots while a single driver runs cycles; only safety is asserted here
// (the white-box test checks internal invariants under race).
func TestGVSharedWardenReaderStorm(t *testing.T) {
	w := impl.NewGrappleAnchorWarden(gvCfg())
	gvRegister(t, w, "A", 100, 0, 1, 8, true)
	var stop int64
	var readers sync.WaitGroup
	for r := 0; r < 8; r++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for atomic.LoadInt64(&stop) == 0 {
				_ = w.State()
				_, _ = w.AttachedAnchor()
				_ = w.RopeLength()
				_ = w.PhaseDegrees()
				_ = w.CooldownRemaining()
				_ = w.Stats()
				if _, err := w.Snapshot(); err != nil {
					t.Errorf("concurrent snapshot: %v", err)
					return
				}
			}
		}()
	}
	var driver sync.WaitGroup
	driver.Add(1)
	go func() {
		defer driver.Done()
		for i := 0; i < 1000; i++ {
			if _, err := w.Fire(impl.FireRequest{Frame: i * 30, AimX: 1, AimY: 0}); err == nil {
				_, _ = w.Reel(5)
				_, _ = w.Detach("storm")
			}
		}
	}()
	driver.Wait()
	atomic.StoreInt64(&stop, 1)
	readers.Wait()
	if _, err := w.Snapshot(); err != nil {
		t.Fatalf("final snapshot: %v", err)
	}
}
