package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-02"
)

var carryCfg = impl.CarryConfig{
	MaxPassengersPerPlatform: 2,
	MaxFrameShift:            16,
	EjectFallSpeed:           6,
}

func newCarry(cfg impl.CarryConfig) *impl.MovingPlatformCarry {
	return impl.NewMovingPlatformCarry(cfg)
}

func mustAddPlatform(t *testing.T, c *impl.MovingPlatformCarry, id string, priority, x, y, width, height int) {
	t.Helper()
	if err := c.AddPlatform(id, priority, x, y, width, height); err != nil {
		t.Fatalf("AddPlatform(%q) failed: %v", id, err)
	}
}

func mustAddPassenger(t *testing.T, c *impl.MovingPlatformCarry, id string, x, y int) {
	t.Helper()
	if err := c.AddPassenger(id, x, y); err != nil {
		t.Fatalf("AddPassenger(%q) failed: %v", id, err)
	}
}

func mustBoard(t *testing.T, c *impl.MovingPlatformCarry, platformID, passengerID string, localX, localY int) impl.PassengerState {
	t.Helper()
	state, err := c.Board(platformID, passengerID, localX, localY)
	if err != nil {
		t.Fatalf("Board(%q, %q) failed: %v", platformID, passengerID, err)
	}
	return state
}

func TestNewCarryInitialState(t *testing.T) {
	c := newCarry(carryCfg)
	if got := c.Config(); got.MaxPassengersPerPlatform != 2 || got.MaxFrameShift != 16 {
		t.Fatalf("Config() = %+v, want the configured bounds", got)
	}
	if c.Frame() != 0 {
		t.Fatalf("initial frame = %d, want 0", c.Frame())
	}
	if carrier, ok := c.Carrier("ghost"); ok || carrier != "" {
		t.Fatalf("Carrier(ghost) = %q/%v, want no carrier", carrier, ok)
	}
	if stats := c.Stats(); stats != (impl.CarryStats{}) {
		t.Fatalf("initial stats = %+v, want zero counters", stats)
	}
	if err := c.AdvanceTo(0); err != nil {
		t.Fatalf("AdvanceTo(0) on a fresh world failed: %v", err)
	}
}

func TestAddPlatformAndPassengerValidation(t *testing.T) {
	c := newCarry(carryCfg)
	if err := c.AddPlatform("plat-a", 1, 100, 50, 20, 10); err != nil {
		t.Fatalf("AddPlatform failed: %v", err)
	}
	if err := c.AddPlatform("plat-a", 2, 0, 0, 10, 10); !errors.Is(err, impl.ErrPlatformExists) {
		t.Fatalf("duplicate platform error = %v, want ErrPlatformExists", err)
	}
	if err := c.AddPassenger("p1", 100, 50); err != nil {
		t.Fatalf("AddPassenger failed: %v", err)
	}
	if err := c.AddPassenger("p1", 0, 0); !errors.Is(err, impl.ErrPassengerExists) {
		t.Fatalf("duplicate passenger error = %v, want ErrPassengerExists", err)
	}
	platform, err := c.Platform("plat-a")
	if err != nil {
		t.Fatalf("Platform(plat-a) failed: %v", err)
	}
	if platform.Priority != 1 || platform.Width != 20 || platform.Height != 10 || platform.Passengers != 0 {
		t.Fatalf("platform = %+v, want priority 1, size 20x10 and no passengers", platform)
	}
	if _, err := c.Platform("missing"); !errors.Is(err, impl.ErrPlatformNotFound) {
		t.Fatalf("missing platform error = %v, want ErrPlatformNotFound", err)
	}
}

func TestBoardPlacesPassengerAtLocalOffset(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	state := mustBoard(t, c, "plat-a", "p1", 5, 2)
	if !state.Carried || state.PlatformID != "plat-a" {
		t.Fatalf("boarded state = %+v, want carried by plat-a", state)
	}
	if state.WorldX != 105 || state.WorldY != 52 || state.LocalX != 5 || state.LocalY != 2 {
		t.Fatalf("boarded position = %+v, want world 105/52 and local 5/2", state)
	}
	if carrier, ok := c.Carrier("p1"); !ok || carrier != "plat-a" {
		t.Fatalf("Carrier(p1) = %q/%v, want plat-a", carrier, ok)
	}
	list, err := c.Passengers("plat-a")
	if err != nil || len(list) != 1 || list[0].ID != "p1" {
		t.Fatalf("Passengers(plat-a) = %+v/%v, want one passenger p1", list, err)
	}
	if c.Stats().Boards != 1 {
		t.Fatalf("boards = %d, want 1", c.Stats().Boards)
	}
}

func TestMovePlatformCarriesEveryPassenger(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustAddPassenger(t, c, "p2", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 5, 2)
	mustBoard(t, c, "plat-a", "p2", 7, 1)
	if _, err := c.MovePlatform("plat-a", 10, 0); err != nil {
		t.Fatalf("MovePlatform failed: %v", err)
	}
	platform, err := c.Platform("plat-a")
	if err != nil || platform.X != 110 {
		t.Fatalf("platform x = %d/%v, want 110", platform.X, err)
	}
	p1, err := c.Passenger("p1")
	if err != nil || p1.WorldX != 115 || p1.LocalX != 5 {
		t.Fatalf("p1 = %+v/%v, want world x 115 and local x 5", p1, err)
	}
	p2, err := c.Passenger("p2")
	if err != nil || p2.WorldX != 117 || p2.LocalX != 7 {
		t.Fatalf("p2 = %+v/%v, want world x 117 and local x 7", p2, err)
	}
	if c.Stats().FrameShifts != 1 {
		t.Fatalf("frame shifts = %d, want 1", c.Stats().FrameShifts)
	}
}

func TestShiftBeyondLimitAbortsBatch(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 5, 2)
	if _, err := c.MovePlatform("plat-a", 100, 0); !errors.Is(err, impl.ErrShiftTooLarge) {
		t.Fatalf("oversized shift error = %v, want ErrShiftTooLarge", err)
	}
	platform, _ := c.Platform("plat-a")
	if platform.X != 100 || platform.LastDX != 0 {
		t.Fatalf("platform after rejected shift = %+v, want x 100 and last shift 0", platform)
	}
	p1, _ := c.Passenger("p1")
	if p1.WorldX != 105 {
		t.Fatalf("passenger world x = %d, want 105 after rejected shift", p1.WorldX)
	}
}

func TestPinnedPassengerAbortsWholeBatch(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustAddPassenger(t, c, "p2", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 5, 2)
	mustBoard(t, c, "plat-a", "p2", 7, 1)
	if err := c.PinPassenger("p2", true); err != nil {
		t.Fatalf("PinPassenger failed: %v", err)
	}
	if _, err := c.MovePlatform("plat-a", 10, 0); !errors.Is(err, impl.ErrBatchAborted) {
		t.Fatalf("pinned batch error = %v, want ErrBatchAborted", err)
	}
	platform, _ := c.Platform("plat-a")
	p1, _ := c.Passenger("p1")
	p2, _ := c.Passenger("p2")
	if platform.X != 100 || p1.WorldX != 105 || p2.WorldX != 107 {
		t.Fatalf("after aborted batch platform/p1/p2 x = %d/%d/%d, want 100/105/107",
			platform.X, p1.WorldX, p2.WorldX)
	}
	if c.Stats().AbortedBatches != 1 {
		t.Fatalf("aborted batches = %d, want 1", c.Stats().AbortedBatches)
	}
}

func TestBoardBeyondCapacityRejected(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 40, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustAddPassenger(t, c, "p2", 0, 0)
	mustAddPassenger(t, c, "p3", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 1, 1)
	mustBoard(t, c, "plat-a", "p2", 2, 1)
	if _, err := c.Board("plat-a", "p3", 3, 1); !errors.Is(err, impl.ErrPassengerLimit) {
		t.Fatalf("over capacity board error = %v, want ErrPassengerLimit", err)
	}
	if carrier, ok := c.Carrier("p3"); ok {
		t.Fatalf("p3 carrier = %q, want none after rejected board", carrier)
	}
}

func TestHigherPriorityPlatformTakesPassenger(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPlatform(t, c, "plat-b", 5, 200, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 2, 0)
	state := mustBoard(t, c, "plat-b", "p1", 3, 0)
	if state.PlatformID != "plat-b" || state.WorldX != 203 || !state.Carried {
		t.Fatalf("migrated state = %+v, want carried by plat-b at world x 203", state)
	}
	if carrier, _ := c.Carrier("p1"); carrier != "plat-b" {
		t.Fatalf("carrier = %q, want plat-b", carrier)
	}
	if list, _ := c.Passengers("plat-a"); len(list) != 0 {
		t.Fatalf("plat-a passengers = %+v, want empty after migration", list)
	}
	if c.Stats().Migrations != 1 {
		t.Fatalf("migrations = %d, want 1", c.Stats().Migrations)
	}
}

func TestLowerPriorityBoardRejected(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPlatform(t, c, "plat-b", 5, 200, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustBoard(t, c, "plat-b", "p1", 3, 0)
	if _, err := c.Board("plat-a", "p1", 2, 0); !errors.Is(err, impl.ErrCarriedElsewhere) {
		t.Fatalf("lower priority board error = %v, want ErrCarriedElsewhere", err)
	}
	p1, err := c.Passenger("p1")
	if err != nil || p1.PlatformID != "plat-b" || p1.WorldX != 203 {
		t.Fatalf("passenger after rejected board = %+v/%v, want still on plat-b at 203", p1, err)
	}
}

func TestWalkOffEdgeInheritsFrameVelocity(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 10, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 1, 1)
	if _, err := c.MovePlatform("plat-a", 10, 0); err != nil {
		t.Fatalf("MovePlatform failed: %v", err)
	}
	state, err := c.Walk("p1", -5, 0)
	if err != nil {
		t.Fatalf("Walk failed: %v", err)
	}
	if state.Carried || state.PlatformID != "" {
		t.Fatalf("walked state = %+v, want dismounted", state)
	}
	if state.WorldX != 106 || state.VX != 10 || state.VY != 0 {
		t.Fatalf("walked state = %+v, want world x 106 and velocity 10/0", state)
	}
	if c.Stats().Disembarks != 1 {
		t.Fatalf("disembarks = %d, want 1", c.Stats().Disembarks)
	}
}

func TestJumpOffKeepsPlatformVelocity(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 5, 2)
	if _, err := c.MovePlatform("plat-a", 10, 0); err != nil {
		t.Fatalf("MovePlatform failed: %v", err)
	}
	state, err := c.JumpOff("p1", 12)
	if err != nil {
		t.Fatalf("JumpOff failed: %v", err)
	}
	if state.Carried || state.VX != 10 || state.VY != 12 {
		t.Fatalf("jump off state = %+v, want airborne with velocity 10/12", state)
	}
	if state.WorldX != 115 {
		t.Fatalf("jump off world x = %d, want 115", state.WorldX)
	}
}

func TestRemovePlatformEjectsOnlyOnce(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 5, 2)
	if _, err := c.MovePlatform("plat-a", 10, 0); err != nil {
		t.Fatalf("MovePlatform failed: %v", err)
	}
	ejected, err := c.RemovePlatform("plat-a")
	if err != nil || len(ejected) != 1 {
		t.Fatalf("RemovePlatform = %+v/%v, want one ejected passenger", ejected, err)
	}
	p1, err := c.Passenger("p1")
	if err != nil {
		t.Fatalf("Passenger failed: %v", err)
	}
	if p1.Carried || p1.VX != 10 || p1.VY != 6 {
		t.Fatalf("ejected passenger = %+v, want airborne velocity 10/6", p1)
	}
	if c.Stats().Ejected != 1 {
		t.Fatalf("ejected = %d, want 1", c.Stats().Ejected)
	}
	if _, err := c.RemovePlatform("plat-a"); !errors.Is(err, impl.ErrPlatformNotFound) {
		t.Fatalf("second removal error = %v, want ErrPlatformNotFound", err)
	}
	again, _ := c.Passenger("p1")
	if again.VY != 6 || again.VX != 10 {
		t.Fatalf("passenger velocity after second removal = %d/%d, want 10/6", again.VX, again.VY)
	}
}

func TestFrameMonotonicAndDuplicateShift(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	if err := c.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3) failed: %v", err)
	}
	if err := c.AdvanceTo(2); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("backward advance error = %v, want ErrFrameRegression", err)
	}
	if c.Frame() != 3 {
		t.Fatalf("frame = %d, want 3 after rejected advance", c.Frame())
	}
	if err := c.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3) again failed: %v", err)
	}
	if _, err := c.MovePlatform("plat-a", 1, 0); err != nil {
		t.Fatalf("first shift failed: %v", err)
	}
	if _, err := c.MovePlatform("plat-a", 1, 0); !errors.Is(err, impl.ErrDuplicateShift) {
		t.Fatalf("second shift error = %v, want ErrDuplicateShift", err)
	}
	platform, _ := c.Platform("plat-a")
	if platform.X != 101 {
		t.Fatalf("platform x = %d, want 101 after rejected duplicate shift", platform.X)
	}
}

func TestSnapshotRestoreKeepsCarryTable(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 5, 2)
	if err := c.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3) failed: %v", err)
	}
	if _, err := c.MovePlatform("plat-a", 10, 0); err != nil {
		t.Fatalf("MovePlatform failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newCarry(carryCfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	p1, err := restored.Passenger("p1")
	if err != nil || p1.WorldX != 115 || p1.PlatformID != "plat-a" {
		t.Fatalf("restored passenger = %+v/%v, want on plat-a at world x 115", p1, err)
	}
	if err := restored.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo(4) after restore failed: %v", err)
	}
	if _, err := restored.MovePlatform("plat-a", 5, 0); err != nil {
		t.Fatalf("shift after restore failed: %v", err)
	}
	p1, _ = restored.Passenger("p1")
	platform, _ := restored.Platform("plat-a")
	if p1.WorldX != 120 || platform.X != 115 {
		t.Fatalf("after restore and shift passenger/platform x = %d/%d, want 120/115",
			p1.WorldX, platform.X)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	c := newCarry(carryCfg)
	mustAddPlatform(t, c, "plat-a", 1, 100, 50, 20, 10)
	mustAddPassenger(t, c, "p1", 0, 0)
	mustBoard(t, c, "plat-a", "p1", 5, 2)
	if err := c.Restore([]byte("not-a-carry-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if carrier, ok := c.Carrier("p1"); !ok || carrier != "plat-a" {
		t.Fatalf("carrier after bad restore = %q/%v, want plat-a", carrier, ok)
	}
	p1, _ := c.Passenger("p1")
	if p1.WorldX != 105 {
		t.Fatalf("passenger world x after bad restore = %d, want 105", p1.WorldX)
	}
}
