package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-03"
)

var fenceCfg = impl.FenceConfig{
	DropWindowFrames: 4,
	MaxDropPerFrame:  2,
	MaxPushOut:       100,
	MaxPlatforms:     8,
}

func newFence(cfg impl.FenceConfig) *impl.OneWayPlatformFence {
	return impl.NewOneWayPlatformFence(cfg)
}

func mustAddFencePlatform(t *testing.T, f *impl.OneWayPlatformFence, spec impl.PlatformSpec) {
	t.Helper()
	if err := f.AddPlatform(spec); err != nil {
		t.Fatalf("AddPlatform(%q) failed: %v", spec.ID, err)
	}
}

func mustAddFenceEntity(t *testing.T, f *impl.OneWayPlatformFence, id string, x, width, feetY int) {
	t.Helper()
	if err := f.AddEntity(id, x, width, feetY); err != nil {
		t.Fatalf("AddEntity(%q) failed: %v", id, err)
	}
}

func mustMoveEntity(t *testing.T, f *impl.OneWayPlatformFence, id string, dx, dy int, down bool) impl.Contact {
	t.Helper()
	contact, err := f.MoveEntity(id, dx, dy, down)
	if err != nil {
		t.Fatalf("MoveEntity(%q, %d, %d, %v) failed: %v", id, dx, dy, down, err)
	}
	return contact
}

func mustEntityState(t *testing.T, f *impl.OneWayPlatformFence, id string) impl.EntityState {
	t.Helper()
	state, err := f.Entity(id)
	if err != nil {
		t.Fatalf("Entity(%q) failed: %v", id, err)
	}
	return state
}

func TestNewFenceInitialState(t *testing.T) {
	f := newFence(fenceCfg)
	if got := f.Config(); got.DropWindowFrames != 4 || got.MaxPushOut != 100 || got.MaxPlatforms != 8 {
		t.Fatalf("Config() = %+v, want the configured window and push bounds", got)
	}
	if f.Frame() != 0 {
		t.Fatalf("initial frame = %d, want 0", f.Frame())
	}
	if _, err := f.Entity("ghost"); !errors.Is(err, impl.ErrEntityNotFound) {
		t.Fatalf("missing entity error = %v, want ErrEntityNotFound", err)
	}
	if _, err := f.Platform("ghost"); !errors.Is(err, impl.ErrPlatformNotFound) {
		t.Fatalf("missing platform error = %v, want ErrPlatformNotFound", err)
	}
	if stats := f.Stats(); stats != (impl.FenceStats{}) {
		t.Fatalf("initial stats = %+v, want zero counters", stats)
	}
	if err := f.AdvanceTo(0); err != nil {
		t.Fatalf("AdvanceTo(0) on a fresh fence failed: %v", err)
	}
}

func TestAddPlatformValidation(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 60, Thickness: 10})
	if err := f.AddPlatform(impl.PlatformSpec{ID: "deck", X: 0, Width: 10, TopY: 5, Thickness: 5}); !errors.Is(err, impl.ErrPlatformExists) {
		t.Fatalf("duplicate platform error = %v, want ErrPlatformExists", err)
	}
	if err := f.AddPlatform(impl.PlatformSpec{ID: "slim", X: 0, Width: 0, TopY: 5, Thickness: 5}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero width error = %v, want ErrInvalidRequest", err)
	}
	if err := f.AddPlatform(impl.PlatformSpec{ID: "flat", X: 0, Width: 10, TopY: 5, Thickness: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero thickness error = %v, want ErrInvalidRequest", err)
	}
	single := newFence(impl.FenceConfig{DropWindowFrames: 4, MaxDropPerFrame: 1, MaxPushOut: 10, MaxPlatforms: 1})
	mustAddFencePlatform(t, single, impl.PlatformSpec{ID: "one", X: 0, Width: 10, TopY: 5, Thickness: 2})
	if err := single.AddPlatform(impl.PlatformSpec{ID: "two", X: 0, Width: 10, TopY: 9, Thickness: 2}); !errors.Is(err, impl.ErrPlatformLimit) {
		t.Fatalf("platform over limit error = %v, want ErrPlatformLimit", err)
	}
}

func TestFallingLandsOnHighestTop(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "upper", X: 0, Width: 40, TopY: 40, Thickness: 6})
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "lower", X: 0, Width: 40, TopY: 60, Thickness: 6})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	contact := mustMoveEntity(t, f, "hero", 0, 60, false)
	if !contact.Landed || contact.PlatformID != "upper" || !contact.Grounded {
		t.Fatalf("contact = %+v, want a landing on upper", contact)
	}
	if contact.FeetY != 40 {
		t.Fatalf("contact feet = %d, want 40", contact.FeetY)
	}
	state := mustEntityState(t, f, "hero")
	if !state.Grounded || state.PlatformID != "upper" || state.FeetY != 40 {
		t.Fatalf("entity = %+v, want grounded on upper at feet 40", state)
	}
}

func TestRisingIgnoresPlatform(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "ledge", X: 0, Width: 40, TopY: 60, Thickness: 8})
	mustAddFenceEntity(t, f, "hero", 10, 4, 80)
	contact := mustMoveEntity(t, f, "hero", 0, -30, false)
	if contact.Landed || contact.Grounded {
		t.Fatalf("contact = %+v, want the rising body to ignore the slab", contact)
	}
	if contact.FeetY != 50 {
		t.Fatalf("contact feet = %d, want 50", contact.FeetY)
	}
	state := mustEntityState(t, f, "hero")
	if state.Grounded || state.PlatformID != "" || state.FeetY != 50 {
		t.Fatalf("entity = %+v, want airborne at feet 50", state)
	}
}

func TestStandingAbsorbsVerticalInput(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 40, Thickness: 6})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	contact := mustMoveEntity(t, f, "hero", 0, 10, false)
	if !contact.Grounded || contact.FeetY != 40 {
		t.Fatalf("contact = %+v, want the standing body to stay on top 40", contact)
	}
}

func TestWalkingOffPlatformUngrounds(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 20, TopY: 40, Thickness: 6})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	contact := mustMoveEntity(t, f, "hero", 30, 0, false)
	if contact.Grounded || contact.X != 40 {
		t.Fatalf("contact = %+v, want the body off the deck at x 40", contact)
	}
	state := mustEntityState(t, f, "hero")
	if state.Grounded || state.PlatformID != "" {
		t.Fatalf("entity = %+v, want no standing platform after walking off", state)
	}
}

func TestDropWindowStartsAtomically(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 40, Thickness: 10})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	contact := mustMoveEntity(t, f, "hero", 0, 0, true)
	if !contact.DropStarted || contact.Grounded || contact.PlatformID != "" {
		t.Fatalf("contact = %+v, want a started drop window with the collision layer removed", contact)
	}
	remaining, err := f.DropRemaining("hero")
	if err != nil || remaining != 4 {
		t.Fatalf("DropRemaining = %d/%v, want 4", remaining, err)
	}
	state := mustEntityState(t, f, "hero")
	if state.Grounded || state.PlatformID != "" {
		t.Fatalf("entity = %+v, want the deck removed from its contacts", state)
	}
	if f.Stats().Drops != 1 {
		t.Fatalf("drops = %d, want 1", f.Stats().Drops)
	}
}

func TestDropWindowPassesThroughPlatform(t *testing.T) {
	cfg := fenceCfg
	cfg.MaxDropPerFrame = 3
	f := newFence(cfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 40, Thickness: 6})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	mustMoveEntity(t, f, "hero", 0, 0, true)
	contact := mustMoveEntity(t, f, "hero", 0, 50, false)
	if contact.Landed || contact.Grounded {
		t.Fatalf("contact = %+v, want the drop window to pass through the slab", contact)
	}
	if contact.FeetY != 90 {
		t.Fatalf("contact feet = %d, want 90", contact.FeetY)
	}
	if f.Stats().PassThroughs != 1 {
		t.Fatalf("pass throughs = %d, want 1", f.Stats().PassThroughs)
	}
}

func TestDropWindowExpiryPushesNearestSide(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 60, Thickness: 10})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	mustMoveEntity(t, f, "hero", 0, 0, true)
	mustMoveEntity(t, f, "hero", 0, 5, false)
	if err := f.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2) failed: %v", err)
	}
	if remaining, _ := f.DropRemaining("hero"); remaining != 2 {
		t.Fatalf("drop remaining at frame 2 = %d, want 2", remaining)
	}
	if err := f.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo(4) failed: %v", err)
	}
	state := mustEntityState(t, f, "hero")
	if state.X != -4 || state.PushDir != -1 {
		t.Fatalf("entity after expiry = %+v, want pushed left to x -4", state)
	}
	if state.DropRemaining != 0 || state.Grounded {
		t.Fatalf("entity after expiry = %+v, want a closed window and no standing", state)
	}
	if f.Stats().Pushes != 1 {
		t.Fatalf("pushes = %d, want 1", f.Stats().Pushes)
	}
}

func TestPushOutIsClampedByBudget(t *testing.T) {
	cfg := fenceCfg
	cfg.MaxPushOut = 3
	f := newFence(cfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 60, Thickness: 10})
	mustAddFenceEntity(t, f, "hero", 30, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	mustMoveEntity(t, f, "hero", 0, 0, true)
	mustMoveEntity(t, f, "hero", 0, 5, false)
	if err := f.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo(4) failed: %v", err)
	}
	state := mustEntityState(t, f, "hero")
	if state.X != 33 || state.PushDir != 1 {
		t.Fatalf("entity after clamped push = %+v, want x 33 pushed right", state)
	}
	if f.Stats().PushClamps != 1 {
		t.Fatalf("push clamps = %d, want 1", f.Stats().PushClamps)
	}
}

func TestDropBudgetRejectsCrowdedFrame(t *testing.T) {
	cfg := fenceCfg
	cfg.MaxDropPerFrame = 1
	f := newFence(cfg)
	for _, spec := range []impl.PlatformSpec{
		{ID: "base", X: 0, Width: 40, TopY: 60, Thickness: 5},
		{ID: "mid", X: 0, Width: 40, TopY: 70, Thickness: 5},
		{ID: "low", X: 0, Width: 40, TopY: 80, Thickness: 5},
		{ID: "floor", X: 0, Width: 40, TopY: 90, Thickness: 5},
	} {
		mustAddFencePlatform(t, f, spec)
	}
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	mustMoveEntity(t, f, "hero", 0, 0, true)
	if _, err := f.MoveEntity("hero", 0, 40, false); !errors.Is(err, impl.ErrDropBudget) {
		t.Fatalf("crowded drop error = %v, want ErrDropBudget", err)
	}
	state := mustEntityState(t, f, "hero")
	if state.FeetY != 60 {
		t.Fatalf("entity feet = %d, want 60 after rejected drop", state.FeetY)
	}
	if remaining, _ := f.DropRemaining("hero"); remaining != 4 {
		t.Fatalf("drop remaining = %d, want the window preserved at 4", remaining)
	}
	if f.Stats().BudgetRejects != 1 {
		t.Fatalf("budget rejects = %d, want 1", f.Stats().BudgetRejects)
	}
}

func TestFrameMonotonicAndWindowCountdown(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 60, Thickness: 10})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	mustMoveEntity(t, f, "hero", 0, 0, true)
	if err := f.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1) failed: %v", err)
	}
	if remaining, _ := f.DropRemaining("hero"); remaining != 3 {
		t.Fatalf("drop remaining at frame 1 = %d, want 3", remaining)
	}
	if err := f.AdvanceTo(0); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("backward advance error = %v, want ErrFrameRegression", err)
	}
	if f.Frame() != 1 {
		t.Fatalf("frame = %d, want 1 after rejected advance", f.Frame())
	}
}

func TestSnapshotRestoreKeepsDropWindow(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 60, Thickness: 10})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	mustMoveEntity(t, f, "hero", 0, 0, true)
	mustMoveEntity(t, f, "hero", 0, 5, false)
	data, err := f.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newFence(fenceCfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if remaining, err := restored.DropRemaining("hero"); err != nil || remaining != 4 {
		t.Fatalf("restored drop remaining = %d/%v, want 4", remaining, err)
	}
	platform, err := restored.Platform("deck")
	if err != nil || platform.TopY != 60 || platform.Thickness != 10 {
		t.Fatalf("restored platform = %+v/%v, want top 60 and thickness 10", platform, err)
	}
	state := mustEntityState(t, restored, "hero")
	if state.FeetY != 65 || state.X != 10 {
		t.Fatalf("restored entity = %+v, want feet 65 at x 10", state)
	}
	if err := restored.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo(4) after restore failed: %v", err)
	}
	state = mustEntityState(t, restored, "hero")
	if state.X != -4 || state.PushDir != -1 {
		t.Fatalf("entity after restored expiry = %+v, want pushed left to x -4", state)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 60, Thickness: 10})
	mustAddFenceEntity(t, f, "hero", 10, 4, 60)
	if err := f.Restore([]byte("not-a-fence-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := f.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	state := mustEntityState(t, f, "hero")
	if state.FeetY != 60 || state.X != 10 {
		t.Fatalf("entity after bad restore = %+v, want feet 60 at x 10", state)
	}
}

func TestStatsReportContactsAndPushes(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 60, Thickness: 10})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 60, false)
	mustMoveEntity(t, f, "hero", 0, 0, true)
	mustMoveEntity(t, f, "hero", 0, 5, false)
	if err := f.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo(4) failed: %v", err)
	}
	stats := f.Stats()
	if stats.Landings != 1 || stats.Drops != 1 || stats.PassThroughs != 1 || stats.Pushes != 1 {
		t.Fatalf("stats = %+v, want one landing, drop, pass-through and push", stats)
	}
}
