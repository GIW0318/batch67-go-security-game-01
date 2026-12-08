package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-07"
)

var wallCfg = impl.WallConfig{
	MaxSameWall:      3,
	WallLockFrames:   10,
	GapThreshold:     40,
	KickImpulse:      200,
	UpImpulse:        300,
	ContactRange:     30,
	MaxKicksPerFrame: 1,
}

func newArbiter() *impl.WallKickArbiter {
	return impl.NewWallKickArbiter(wallCfg)
}

func registerWall(t *testing.T, a *impl.WallKickArbiter, id string, posX, normalX int) {
	t.Helper()
	if err := a.RegisterWall(impl.WallSpec{ID: id, PosX: posX, NormalX: normalX}); err != nil {
		t.Fatalf("RegisterWall(%q, %d, %d) failed: %v", id, posX, normalX, err)
	}
}

func mustAirborne(t *testing.T, a *impl.WallKickArbiter, frame int) {
	t.Helper()
	if err := a.SetAirborne(true, frame); err != nil {
		t.Fatalf("SetAirborne(true, %d) failed: %v", frame, err)
	}
}

func mustKick(t *testing.T, a *impl.WallKickArbiter, frame int, wallID string, normalX, distance, inputX int) impl.KickResult {
	t.Helper()
	result, err := a.Kick(impl.KickRequest{Frame: frame, WallID: wallID, NormalX: normalX, Distance: distance, InputX: inputX})
	if err != nil {
		t.Fatalf("Kick(%d, %q, %d, %d, %d) failed: %v", frame, wallID, normalX, distance, inputX, err)
	}
	return result
}

func TestArbiterConfigAndInitialState(t *testing.T) {
	a := newArbiter()
	cfg := a.Config()
	if cfg.MaxSameWall != 3 || cfg.WallLockFrames != 10 || cfg.GapThreshold != 40 {
		t.Fatalf("Config() = %+v, want the configured wall bounds", cfg)
	}
	if a.Frame() != 0 || a.Airborne() {
		t.Fatalf("initial frame/airborne = %d/%v, want 0/false", a.Frame(), a.Airborne())
	}
	if states := a.WallStates(); len(states) != 0 {
		t.Fatalf("initial wall states = %+v, want none", states)
	}
	registerWall(t, a, "A", 0, 1)
	state, ok := a.WallState("A")
	if !ok || state.NormalX != 1 || state.PosX != 0 || state.Remaining != 3 {
		t.Fatalf("WallState(A) = %+v/%v, want a fresh right wall with 3 kicks", state, ok)
	}
}

func TestRegisterWallValidatesAndStores(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	registerWall(t, a, "B", 100, 1)
	if states := a.WallStates(); len(states) != 2 {
		t.Fatalf("WallStates length = %d, want 2", len(states))
	}
	if err := a.RegisterWall(impl.WallSpec{ID: "A", PosX: 5, NormalX: 1}); !errors.Is(err, impl.ErrDuplicateWall) {
		t.Fatalf("duplicate wall error = %v, want ErrDuplicateWall", err)
	}
	if err := a.RegisterWall(impl.WallSpec{ID: "C", PosX: 5, NormalX: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("bad normal error = %v, want ErrInvalidRequest", err)
	}
	if err := a.RegisterWall(impl.WallSpec{ID: "", PosX: 5, NormalX: 1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank wall id error = %v, want ErrInvalidRequest", err)
	}
	if _, ok := a.WallState("Z"); ok {
		t.Fatal("unknown wall reported as registered")
	}
}

func TestKickRequiresAirborneAndContact(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	registerWall(t, a, "D", 100, -1)
	if _, err := a.Kick(impl.KickRequest{Frame: 0, WallID: "A", NormalX: 1, Distance: 10, InputX: 1}); !errors.Is(err, impl.ErrGrounded) {
		t.Fatalf("grounded kick error = %v, want ErrGrounded", err)
	}
	mustAirborne(t, a, 0)
	if _, err := a.Kick(impl.KickRequest{Frame: 0, WallID: "A", NormalX: 1, Distance: 40, InputX: 1}); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("far contact error = %v, want ErrOutOfRange", err)
	}
	if _, err := a.Kick(impl.KickRequest{Frame: 1, WallID: "A", NormalX: 1, Distance: 10, InputX: -1}); !errors.Is(err, impl.ErrNoApproach) {
		t.Fatalf("away input error = %v, want ErrNoApproach", err)
	}
	if _, err := a.Kick(impl.KickRequest{Frame: 2, WallID: "A", NormalX: -1, Distance: 10, InputX: -1}); !errors.Is(err, impl.ErrNormalMismatch) {
		t.Fatalf("normal mismatch error = %v, want ErrNormalMismatch", err)
	}
	if _, err := a.Kick(impl.KickRequest{Frame: 3, WallID: "Z", NormalX: 1, Distance: 10, InputX: 1}); !errors.Is(err, impl.ErrUnknownWall) {
		t.Fatalf("unknown wall error = %v, want ErrUnknownWall", err)
	}
}

func TestKickWritesImpulseAndCounts(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	result := mustKick(t, a, 0, "A", 1, 20, 1)
	if result.ImpulseX != -200 || result.ImpulseY != 300 {
		t.Fatalf("impulse = (%d,%d), want (-200,300)", result.ImpulseX, result.ImpulseY)
	}
	if result.Used != 1 || result.Remaining != 2 || result.LockUntil != 10 {
		t.Fatalf("result = %+v, want used 1, remaining 2 and lock until 10", result)
	}
	state, ok := a.WallState("A")
	if !ok || state.Used != 1 || state.Remaining != 2 || state.LockUntil != 10 || state.LockRemaining != 10 {
		t.Fatalf("WallState(A) = %+v, want used 1 with a 10 frame lock", state)
	}
	if got := a.LockRemaining("A", 4); got != 6 {
		t.Fatalf("LockRemaining at frame 4 = %d, want 6", got)
	}
}

func TestSameWallBudgetExhausts(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	mustKick(t, a, 10, "A", 1, 20, 1)
	third := mustKick(t, a, 20, "A", 1, 20, 1)
	if third.Used != 3 || third.Remaining != 0 {
		t.Fatalf("third kick = %+v, want used 3 and no remaining kicks", third)
	}
	if _, err := a.Kick(impl.KickRequest{Frame: 30, WallID: "A", NormalX: 1, Distance: 20, InputX: 1}); !errors.Is(err, impl.ErrWallExhausted) {
		t.Fatalf("exhausted kick error = %v, want ErrWallExhausted", err)
	}
	state, _ := a.WallState("A")
	if state.Used != 3 || state.Remaining != 0 {
		t.Fatalf("state after exhausted attempt = %+v, want unchanged used 3", state)
	}
	if stats := a.Stats(); stats.Kicks != 3 || stats.Exhaustions != 1 {
		t.Fatalf("stats = %+v, want 3 kicks and 1 exhaustion", stats)
	}
}

func TestWallStatesReportCounts(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "B", 100, 1)
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	mustKick(t, a, 10, "A", 1, 20, 1)
	states := a.WallStates()
	if len(states) != 2 || states[0].ID != "A" || states[1].ID != "B" {
		t.Fatalf("wall states = %+v, want A and B ordered by identifier", states)
	}
	if states[0].Used != 2 || states[0].Remaining != 1 || states[0].LockUntil != 20 {
		t.Fatalf("wall A state = %+v, want used 2 and lock until 20", states[0])
	}
	if states[1].Used != 0 || states[1].Remaining != 3 || states[1].LockUntil != 0 {
		t.Fatalf("wall B state = %+v, want a fresh wall", states[1])
	}
}

func TestAlternatingWallResetsCount(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	registerWall(t, a, "B", 100, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	mustKick(t, a, 10, "A", 1, 20, 1)
	result := mustKick(t, a, 20, "B", 1, 20, 1)
	if result.Used != 1 || result.Remaining != 2 {
		t.Fatalf("alternating kick = %+v, want the count reset to 1", result)
	}
	if stats := a.Stats(); stats.Alternations != 1 {
		t.Fatalf("alternations = %d, want 1", stats.Alternations)
	}
}

func TestLeftWallImpulseDirection(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "D", 100, -1)
	mustAirborne(t, a, 0)
	result := mustKick(t, a, 0, "D", -1, 20, -1)
	if result.ImpulseX != 200 || result.ImpulseY != 300 {
		t.Fatalf("left wall impulse = (%d,%d), want (200,300)", result.ImpulseX, result.ImpulseY)
	}
	if result.Used != 1 || result.Remaining != 2 || result.LockUntil != 10 {
		t.Fatalf("left wall result = %+v, want a fresh count and lock until 10", result)
	}
}

func TestWallLockWindow(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	if got := a.LockRemaining("A", 0); got != 10 {
		t.Fatalf("LockRemaining at frame 0 = %d, want 10", got)
	}
	if got := a.LockRemaining("A", 5); got != 5 {
		t.Fatalf("LockRemaining at frame 5 = %d, want 5", got)
	}
	if got := a.LockRemaining("A", 10); got != 0 {
		t.Fatalf("LockRemaining at frame 10 = %d, want 0", got)
	}
	result := mustKick(t, a, 10, "A", 1, 20, 1)
	if result.Used != 2 || result.LockUntil != 20 {
		t.Fatalf("kick after lock = %+v, want used 2 and lock until 20", result)
	}
}

func TestFrameBudgetOneKickPerFrame(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	if _, err := a.Kick(impl.KickRequest{Frame: 0, WallID: "A", NormalX: 1, Distance: 20, InputX: 1}); !errors.Is(err, impl.ErrFrameBudget) {
		t.Fatalf("second kick in one frame error = %v, want ErrFrameBudget", err)
	}
	if a.Stats().Kicks != 1 {
		t.Fatalf("kicks after frame budget reject = %d, want 1", a.Stats().Kicks)
	}
	result := mustKick(t, a, 10, "A", 1, 20, 1)
	if result.Used != 2 || result.LockUntil != 20 {
		t.Fatalf("kick after lock = %+v, want used 2 and lock until 20", result)
	}
}

func TestLandingClearsCountsAndLocks(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	mustKick(t, a, 10, "A", 1, 20, 1)
	mustKick(t, a, 20, "A", 1, 20, 1)
	if err := a.SetAirborne(false, 30); err != nil {
		t.Fatalf("landing failed: %v", err)
	}
	if a.Airborne() {
		t.Fatal("arbiter still reports airborne after landing")
	}
	state, _ := a.WallState("A")
	if state.Used != 0 || state.Remaining != 3 || state.LockUntil != 0 {
		t.Fatalf("wall state after landing = %+v, want all cleared", state)
	}
	if _, err := a.Kick(impl.KickRequest{Frame: 30, WallID: "A", NormalX: 1, Distance: 20, InputX: 1}); !errors.Is(err, impl.ErrGrounded) {
		t.Fatalf("grounded kick after landing error = %v, want ErrGrounded", err)
	}
	mustAirborne(t, a, 31)
	result := mustKick(t, a, 31, "A", 1, 20, 1)
	if result.Used != 1 {
		t.Fatalf("kick after re-airborne = %+v, want a fresh count", result)
	}
	if stats := a.Stats(); stats.Landings != 1 {
		t.Fatalf("landings = %d, want 1", stats.Landings)
	}
}

func TestInvalidFramesAndStateTransitions(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	if err := a.SetAirborne(true, -1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative air frame error = %v, want ErrInvalidRequest", err)
	}
	mustAirborne(t, a, 0)
	if err := a.SetAirborne(true, 0); !errors.Is(err, impl.ErrAlreadyAirborne) {
		t.Fatalf("double airborne error = %v, want ErrAlreadyAirborne", err)
	}
	if err := a.SetAirborne(false, 0); err != nil {
		t.Fatalf("landing at frame 0 failed: %v", err)
	}
	if err := a.SetAirborne(false, 0); !errors.Is(err, impl.ErrAlreadyGrounded) {
		t.Fatalf("double landing error = %v, want ErrAlreadyGrounded", err)
	}
	mustAirborne(t, a, 5)
	if _, err := a.Kick(impl.KickRequest{Frame: 4, WallID: "A", NormalX: 1, Distance: 20, InputX: 1}); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("regressed kick error = %v, want ErrFrameRegression", err)
	}
	if _, err := a.Kick(impl.KickRequest{Frame: 5, WallID: "A", NormalX: 1, Distance: -1, InputX: 1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative distance error = %v, want ErrInvalidRequest", err)
	}
}

func TestSnapshotRestoreKeepsAbsoluteLocks(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	mustKick(t, a, 10, "A", 1, 20, 1)
	data, err := a.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newArbiter()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Frame() != 10 || !restored.Airborne() {
		t.Fatalf("restored frame/airborne = %d/%v, want 10/true", restored.Frame(), restored.Airborne())
	}
	state, ok := restored.WallState("A")
	if !ok || state.Used != 2 || state.Remaining != 1 || state.LockUntil != 20 {
		t.Fatalf("restored wall state = %+v/%v, want used 2 and lock until 20", state, ok)
	}
	if _, err := restored.Kick(impl.KickRequest{Frame: 11, WallID: "A", NormalX: 1, Distance: 20, InputX: 1}); !errors.Is(err, impl.ErrWallLocked) {
		t.Fatalf("restored lock error = %v, want ErrWallLocked", err)
	}
	result := mustKick(t, restored, 20, "A", 1, 20, 1)
	if result.Used != 3 || result.LockUntil != 30 {
		t.Fatalf("kick after restored lock = %+v, want used 3 and lock until 30", result)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	mustKick(t, a, 10, "A", 1, 20, 1)
	if err := a.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := a.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if a.Frame() != 10 || !a.Airborne() {
		t.Fatalf("state after bad restore = frame %d airborne %v, want 10/true", a.Frame(), a.Airborne())
	}
	state, _ := a.WallState("A")
	if state.Used != 2 || state.LockUntil != 20 {
		t.Fatalf("wall state after bad restore = %+v, want used 2 and lock 20", state)
	}
}

func TestStatsReportKicksAndRejects(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	if _, err := a.Kick(impl.KickRequest{Frame: 0, WallID: "A", NormalX: 1, Distance: 20, InputX: 1}); !errors.Is(err, impl.ErrFrameBudget) {
		t.Fatalf("same-frame kick error = %v, want ErrFrameBudget", err)
	}
	if err := a.SetAirborne(false, 2); err != nil {
		t.Fatalf("landing failed: %v", err)
	}
	if _, err := a.Kick(impl.KickRequest{Frame: 3, WallID: "A", NormalX: 1, Distance: 20, InputX: 1}); !errors.Is(err, impl.ErrGrounded) {
		t.Fatalf("grounded kick error = %v, want ErrGrounded", err)
	}
	stats := a.Stats()
	if stats.Kicks != 1 || stats.Rejected != 2 || stats.Landings != 1 {
		t.Fatalf("stats = %+v, want 1 kick, 2 rejects and 1 landing", stats)
	}
	if stats.Frame != 3 || stats.Airborne {
		t.Fatalf("stats frame/airborne = %d/%v, want 3/false", stats.Frame, stats.Airborne)
	}
}
