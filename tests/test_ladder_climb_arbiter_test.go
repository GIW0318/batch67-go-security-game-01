package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-04"
)

var ladderCfg = impl.LadderConfig{
	MaxClimbPerFrame: 2,
	TopWaitFrames:    3,
	AlignTolerance:   6,
}

var mainLadder = impl.LadderSpec{
	ID:      "ladder",
	CenterX: 100,
	BottomY: 0,
	TopY:    40,
	Quota:   1,
}

func newLadderArbiter(cfg impl.LadderConfig) *impl.LadderClimbArbiter {
	return impl.NewLadderClimbArbiter(cfg)
}

func mustAddLadder(t *testing.T, a *impl.LadderClimbArbiter, spec impl.LadderSpec) {
	t.Helper()
	if err := a.AddLadder(spec); err != nil {
		t.Fatalf("AddLadder(%q) failed: %v", spec.ID, err)
	}
}

func mustAddClimber(t *testing.T, a *impl.LadderClimbArbiter, id string, x, y int) {
	t.Helper()
	if err := a.AddEntity(id, x, y); err != nil {
		t.Fatalf("AddEntity(%q) failed: %v", id, err)
	}
}

func mustEnter(t *testing.T, a *impl.LadderClimbArbiter, entityID, ladderID string) impl.ClimbState {
	t.Helper()
	state, err := a.Enter(entityID, ladderID)
	if err != nil {
		t.Fatalf("Enter(%q, %q) failed: %v", entityID, ladderID, err)
	}
	return state
}

func mustClimb(t *testing.T, a *impl.LadderClimbArbiter, entityID string, direction, distance int) impl.ClimbState {
	t.Helper()
	state, err := a.Climb(entityID, direction, distance)
	if err != nil {
		t.Fatalf("Climb(%q, %d, %d) failed: %v", entityID, direction, distance, err)
	}
	return state
}

func mustClimberState(t *testing.T, a *impl.LadderClimbArbiter, id string) impl.ClimbState {
	t.Helper()
	state, err := a.Entity(id)
	if err != nil {
		t.Fatalf("Entity(%q) failed: %v", id, err)
	}
	return state
}

func TestAddLadderValidation(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	if got := a.Config(); got.MaxClimbPerFrame != 2 || got.TopWaitFrames != 3 || got.AlignTolerance != 6 {
		t.Fatalf("Config() = %+v, want the configured climb bounds", got)
	}
	if a.Frame() != 0 {
		t.Fatalf("initial frame = %d, want 0", a.Frame())
	}
	mustAddLadder(t, a, mainLadder)
	if err := a.AddLadder(mainLadder); !errors.Is(err, impl.ErrLadderExists) {
		t.Fatalf("duplicate ladder error = %v, want ErrLadderExists", err)
	}
	if err := a.AddLadder(impl.LadderSpec{ID: "empty", CenterX: 0, BottomY: 0, TopY: 10, Quota: 0}); !errors.Is(err, impl.ErrInvalidSpec) {
		t.Fatalf("zero quota error = %v, want ErrInvalidSpec", err)
	}
	if err := a.AddLadder(impl.LadderSpec{ID: "short", CenterX: 0, BottomY: 10, TopY: 10, Quota: 1}); !errors.Is(err, impl.ErrInvalidSpec) {
		t.Fatalf("inverted segment error = %v, want ErrInvalidSpec", err)
	}
	ladder, err := a.Ladder("ladder")
	if err != nil {
		t.Fatalf("Ladder failed: %v", err)
	}
	if ladder.Quota != 1 || ladder.Used != 0 || ladder.ExitClear {
		t.Fatalf("ladder = %+v, want quota 1, no occupancy and a blocked exit", ladder)
	}
}

func TestEnterAlignsAndClaimsSlot(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 105, 0)
	state := mustEnter(t, a, "a", "ladder")
	if state.Phase != impl.PhaseClimbing || state.X != 100 || state.Y != 0 {
		t.Fatalf("entered state = %+v, want climbing at the centre 100 on the bottom", state)
	}
	if state.Progress != 0 || state.Waiting || state.VX != 0 || state.Height != 40 {
		t.Fatalf("entered state = %+v, want zero progress, no waiting, zero horizontal speed", state)
	}
	used, err := a.QuotaUsed("ladder")
	if err != nil || used != 1 {
		t.Fatalf("QuotaUsed = %d/%v, want 1", used, err)
	}
	ladder, _ := a.Ladder("ladder")
	if ladder.Used != 1 {
		t.Fatalf("ladder used = %d, want 1", ladder.Used)
	}
}

func TestEnterTooFarIsAtomic(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 120, 0)
	if _, err := a.Enter("a", "ladder"); !errors.Is(err, impl.ErrAlignTooFar) {
		t.Fatalf("far entry error = %v, want ErrAlignTooFar", err)
	}
	state := mustClimberState(t, a, "a")
	if state.X != 120 || state.Phase != impl.PhaseFree {
		t.Fatalf("state after rejected entry = %+v, want free at x 120", state)
	}
	if used, _ := a.QuotaUsed("ladder"); used != 0 {
		t.Fatalf("quota used = %d, want 0 after rejected entry", used)
	}
}

func TestQuotaFullQueuesWithoutAligning(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustAddClimber(t, a, "b", 112, 0)
	mustEnter(t, a, "a", "ladder")
	state := mustEnter(t, a, "b", "ladder")
	if !state.Waiting || state.Phase != impl.PhaseWaiting {
		t.Fatalf("queued state = %+v, want waiting", state)
	}
	if state.X != 112 || state.WaitOrder != 1 {
		t.Fatalf("queued state = %+v, want x 112 untouched and wait order 1", state)
	}
	waiters, err := a.Waiters("ladder")
	if err != nil || len(waiters) != 1 || waiters[0] != "b" {
		t.Fatalf("Waiters = %+v/%v, want [b]", waiters, err)
	}
	if used, _ := a.QuotaUsed("ladder"); used != 1 {
		t.Fatalf("quota used = %d, want 1", used)
	}
}

func TestSlotReleasePromotesFirstWaiter(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustAddClimber(t, a, "b", 112, 0)
	mustEnter(t, a, "a", "ladder")
	mustEnter(t, a, "b", "ladder")
	if _, err := a.Leave("a", 0); err != nil {
		t.Fatalf("Leave failed: %v", err)
	}
	state := mustClimberState(t, a, "b")
	if state.Phase != impl.PhaseClimbing || state.X != 100 || state.Y != 0 || state.Waiting {
		t.Fatalf("promoted state = %+v, want climbing at the centre on the bottom", state)
	}
	if waiters, _ := a.Waiters("ladder"); len(waiters) != 0 {
		t.Fatalf("waiters = %+v, want an empty wait order", waiters)
	}
	if used, _ := a.QuotaUsed("ladder"); used != 1 {
		t.Fatalf("quota used = %d, want 1 after promotion", used)
	}
	if a.Stats().Promotions != 1 {
		t.Fatalf("promotions = %d, want 1", a.Stats().Promotions)
	}
}

func TestClimbClampsPerFrame(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustEnter(t, a, "a", "ladder")
	state := mustClimb(t, a, "a", 1, 5)
	if state.Progress != 2 || state.Y != 2 {
		t.Fatalf("climb state = %+v, want progress 2 at y 2", state)
	}
	state = mustClimb(t, a, "a", 1, 1)
	if state.Progress != 3 || state.Y != 3 {
		t.Fatalf("second climb state = %+v, want progress 3 at y 3", state)
	}
}

func TestBottomDetachReleasesSlot(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustEnter(t, a, "a", "ladder")
	mustClimb(t, a, "a", 1, 2)
	mustClimb(t, a, "a", 1, 2)
	mustClimb(t, a, "a", -1, 2)
	state := mustClimb(t, a, "a", -1, 2)
	if state.Phase != impl.PhaseFree || state.Y != 0 || state.VY != 0 {
		t.Fatalf("bottom state = %+v, want free at the bottom with zero vertical velocity", state)
	}
	if used, _ := a.QuotaUsed("ladder"); used != 0 {
		t.Fatalf("quota used = %d, want 0 after bottom detach", used)
	}
	if a.Stats().BottomDetaches != 1 {
		t.Fatalf("bottom detaches = %d, want 1", a.Stats().BottomDetaches)
	}
}

func TestMantleCompletesAboveTop(t *testing.T) {
	cfg := ladderCfg
	cfg.MaxClimbPerFrame = 40
	a := newLadderArbiter(cfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	if _, err := a.SetExitClearance("ladder", true); err != nil {
		t.Fatalf("SetExitClearance failed: %v", err)
	}
	mustEnter(t, a, "a", "ladder")
	state := mustClimb(t, a, "a", 1, 40)
	if state.Phase != impl.PhaseMantle || state.Progress != 40 || state.Y != 40 {
		t.Fatalf("mantle state = %+v, want the mantle phase at the top", state)
	}
	ladder, _ := a.Ladder("ladder")
	if !ladder.ExitClaimed {
		t.Fatal("exit claim is false after the mantle started")
	}
	if err := a.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1) failed: %v", err)
	}
	state = mustClimberState(t, a, "a")
	if state.Phase != impl.PhaseFree || state.Y != 41 {
		t.Fatalf("state after mantle = %+v, want free standing at y 41", state)
	}
	if used, _ := a.QuotaUsed("ladder"); used != 0 {
		t.Fatalf("quota used = %d, want 0 after mantle", used)
	}
	if a.Stats().Mantles != 1 {
		t.Fatalf("mantles = %d, want 1", a.Stats().Mantles)
	}
}

func TestTopWaitBudgetReturnsToClimbing(t *testing.T) {
	cfg := ladderCfg
	cfg.MaxClimbPerFrame = 40
	a := newLadderArbiter(cfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustEnter(t, a, "a", "ladder")
	state := mustClimb(t, a, "a", 1, 40)
	if state.Phase != impl.PhaseTopWait || state.Progress != 40 {
		t.Fatalf("blocked top state = %+v, want a top wait at progress 40", state)
	}
	if err := a.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3) failed: %v", err)
	}
	state = mustClimberState(t, a, "a")
	if state.Phase != impl.PhaseTopWait {
		t.Fatalf("phase at the wait budget = %v, want top-wait", state.Phase)
	}
	if err := a.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo(4) failed: %v", err)
	}
	state = mustClimberState(t, a, "a")
	if state.Phase != impl.PhaseClimbing || state.Progress != 40 || state.Y != 40 {
		t.Fatalf("state past the wait budget = %+v, want climbing at the top", state)
	}
}

func TestLeaveKeepsVerticalVelocity(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustEnter(t, a, "a", "ladder")
	mustClimb(t, a, "a", 1, 2)
	state, err := a.Leave("a", 9)
	if err != nil {
		t.Fatalf("Leave failed: %v", err)
	}
	if state.Phase != impl.PhaseFree || state.VY != 9 || state.VX != 0 {
		t.Fatalf("left state = %+v, want free with vertical velocity 9", state)
	}
	if state.X != 100 {
		t.Fatalf("left x = %d, want 100", state.X)
	}
	if used, _ := a.QuotaUsed("ladder"); used != 0 {
		t.Fatalf("quota used = %d, want 0 after leave", used)
	}
	if a.Stats().Leaves != 1 {
		t.Fatalf("leaves = %d, want 1", a.Stats().Leaves)
	}
}

func TestClimbRejectsInvalidDirection(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustEnter(t, a, "a", "ladder")
	if _, err := a.Climb("a", 0, 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero direction error = %v, want ErrInvalidRequest", err)
	}
	if _, err := a.Climb("a", 2, 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("direction two error = %v, want ErrInvalidRequest", err)
	}
	if _, err := a.Climb("a", 1, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero distance error = %v, want ErrInvalidRequest", err)
	}
}

func TestFrameRegressionRejected(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	if err := a.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2) failed: %v", err)
	}
	if err := a.AdvanceTo(1); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("backward advance error = %v, want ErrFrameRegression", err)
	}
	if a.Frame() != 2 {
		t.Fatalf("frame = %d, want 2 after rejected advance", a.Frame())
	}
	if err := a.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2) again failed: %v", err)
	}
}

func TestSnapshotRestoreKeepsClimbProgress(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustEnter(t, a, "a", "ladder")
	mustClimb(t, a, "a", 1, 2)
	data, err := a.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newLadderArbiter(ladderCfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state := mustClimberState(t, restored, "a")
	if state.Phase != impl.PhaseClimbing || state.Progress != 2 || state.Y != 2 || state.X != 100 {
		t.Fatalf("restored state = %+v, want climbing at progress 2 on the centre", state)
	}
	if state.Height != 40 {
		t.Fatalf("restored height = %d, want 40", state.Height)
	}
	if used, _ := restored.QuotaUsed("ladder"); used != 1 {
		t.Fatalf("restored quota used = %d, want 1", used)
	}
	state = mustClimb(t, restored, "a", 1, 2)
	if state.Progress != 4 {
		t.Fatalf("progress after restore and climb = %d, want 4", state.Progress)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustEnter(t, a, "a", "ladder")
	if err := a.Restore([]byte("not-a-ladder-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := a.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	state := mustClimberState(t, a, "a")
	if state.Phase != impl.PhaseClimbing || state.X != 100 {
		t.Fatalf("state after bad restore = %+v, want still climbing at the centre", state)
	}
	if used, _ := a.QuotaUsed("ladder"); used != 1 {
		t.Fatalf("quota used after bad restore = %d, want 1", used)
	}
}

func TestStatsReportEntriesAndPromotions(t *testing.T) {
	a := newLadderArbiter(ladderCfg)
	mustAddLadder(t, a, mainLadder)
	mustAddClimber(t, a, "a", 100, 0)
	mustAddClimber(t, a, "b", 112, 0)
	mustEnter(t, a, "a", "ladder")
	mustEnter(t, a, "b", "ladder")
	if _, err := a.Leave("a", 0); err != nil {
		t.Fatalf("Leave failed: %v", err)
	}
	stats := a.Stats()
	if stats.Entries != 2 || stats.Queued != 1 || stats.Promotions != 1 || stats.Leaves != 1 {
		t.Fatalf("stats = %+v, want two entries, one queued, one promotion and one leave", stats)
	}
}
