package task

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-03"
)

func TestAcceptanceTenThousandRisingCrossingsNeverGround(t *testing.T) {
	const samples = 10000
	cfg := impl.FenceConfig{DropWindowFrames: 3, MaxDropPerFrame: 2, MaxPushOut: 16, MaxPlatforms: 12}
	f := newFence(cfg)
	for i := 0; i < 6; i++ {
		top := 40 + i*17
		mustAddFencePlatform(t, f, impl.PlatformSpec{
			ID: fmt.Sprintf("slab-%02d", i), X: -200, Width: 500, TopY: top, Thickness: 7,
		})
	}

	rng := rand.New(rand.NewSource(74329))
	falseStandings := 0
	lowBlocked := 0
	for i := 0; i < samples; i++ {
		startFeet := 150 + rng.Intn(40)
		rise := 125 + rng.Intn(45)
		err := f.AddEntity(fmt.Sprintf("rising-%05d", i), -50+rng.Intn(400), 4, startFeet)
		if err != nil {
			t.Fatalf("sample %d AddEntity failed: %v", i, err)
		}
		contact := mustMoveEntity(t, f, fmt.Sprintf("rising-%05d", i), 0, -rise, false)
		state := mustEntityState(t, f, fmt.Sprintf("rising-%05d", i))
		if contact.Landed || contact.Grounded || state.Grounded || state.PlatformID != "" {
			falseStandings++
		}
		if contact.FeetY != startFeet-rise || state.FeetY != startFeet-rise {
			lowBlocked++
		}
	}
	if falseStandings != 0 {
		t.Fatalf("rising samples registered %d false standings, want 0", falseStandings)
	}
	if lowBlocked != 0 {
		t.Fatalf("%d rising samples were blocked by a lower slab, want 0", lowBlocked)
	}
}

func TestAcceptanceDropWindowAndExpiryBudget(t *testing.T) {
	cfg := impl.FenceConfig{DropWindowFrames: 3, MaxDropPerFrame: 2, MaxPushOut: 16, MaxPlatforms: 12}
	f := newFence(cfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 20, TopY: 60, Thickness: 10})
	mustAddFenceEntity(t, f, "hero", 14, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 40, false)
	mustMoveEntity(t, f, "hero", 0, 0, true)
	if remaining, _ := f.DropRemaining("hero"); remaining != 3 {
		t.Fatalf("opened window remaining = %d, want 3", remaining)
	}
	for frame := 1; frame <= 2; frame++ {
		if err := f.AdvanceTo(frame); err != nil {
			t.Fatalf("AdvanceTo(%d) failed: %v", frame, err)
		}
		want := 3 - frame
		if remaining, _ := f.DropRemaining("hero"); remaining != want {
			t.Fatalf("frame %d remaining = %d, want %d", frame, remaining, want)
		}
	}
	mustMoveEntity(t, f, "hero", 0, 7, false)
	if err := f.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo(3) failed: %v", err)
	}
	state := mustEntityState(t, f, "hero")
	pushDistance := 14 - state.X
	if pushDistance < 0 {
		pushDistance = -pushDistance
	}
	if pushDistance > 16 {
		t.Fatalf("expiry push distance = %d, want <= 16", pushDistance)
	}
	if state.DropRemaining != 0 || state.Grounded {
		t.Fatalf("expired state = %+v, want closed window and airborne", state)
	}
	platform := impl.PlatformState{ID: "deck", X: 0, Width: 20, TopY: 60, Thickness: 10}
	if state.X < platform.X+platform.Width && platform.X < state.X+state.Width {
		t.Fatalf("expired entity still overlaps the slab: %+v", state)
	}
}

func TestAcceptanceDropPerFrameBudgetAllowsTwoAndRejectsThree(t *testing.T) {
	cfg := impl.FenceConfig{DropWindowFrames: 3, MaxDropPerFrame: 2, MaxPushOut: 16, MaxPlatforms: 12}
	f := newFence(cfg)
	for i := 0; i < 4; i++ {
		mustAddFencePlatform(t, f, impl.PlatformSpec{
			ID: fmt.Sprintf("p%d", i), X: 0, Width: 40, TopY: 40 + i*10, Thickness: 4,
		})
	}
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 20, false)
	mustMoveEntity(t, f, "hero", 0, 0, true)

	contact := mustMoveEntity(t, f, "hero", 0, 10, false)
	if contact.Grounded {
		t.Fatalf("two-slab pass contact = %+v, want an airborne pass", contact)
	}
	if f.Stats().PassThroughs != 2 {
		t.Fatalf("two-slab pass-throughs = %d, want 2", f.Stats().PassThroughs)
	}
	if _, err := f.MoveEntity("hero", 0, 30, false); err == nil {
		t.Fatal("three-slab drop succeeded, want budget rejection")
	} else if !isDropBudget(err) {
		t.Fatalf("three-slab drop error = %v, want ErrDropBudget", err)
	}
	state := mustEntityState(t, f, "hero")
	if state.FeetY != 50 || state.DropRemaining != 3 {
		t.Fatalf("rejected state = %+v, want movement rolled back and window preserved", state)
	}
	if f.Stats().BudgetRejects != 1 {
		t.Fatalf("budget rejects = %d, want 1", f.Stats().BudgetRejects)
	}
}

func TestAcceptanceReplayIsIndependentOfRegistrationOrder(t *testing.T) {
	build := func(order []int) ([]byte, impl.Contact, impl.FenceStats) {
		cfg := impl.FenceConfig{DropWindowFrames: 3, MaxDropPerFrame: 2, MaxPushOut: 16, MaxPlatforms: 8}
		f := newFence(cfg)
		specs := []impl.PlatformSpec{
			{ID: "z-upper", X: 0, Width: 40, TopY: 30, Thickness: 4},
			{ID: "a-upper", X: 0, Width: 40, TopY: 30, Thickness: 4},
			{ID: "lower", X: 0, Width: 40, TopY: 45, Thickness: 4},
		}
		for _, i := range order {
			mustAddFencePlatform(t, f, specs[i])
		}
		mustAddFenceEntity(t, f, "hero", 10, 4, 10)
		contact := mustMoveEntity(t, f, "hero", 0, 30, false)
		if err := f.AdvanceTo(1); err != nil {
			t.Fatalf("AdvanceTo(1) failed: %v", err)
		}
		bytes, err := f.Snapshot()
		if err != nil {
			t.Fatalf("Snapshot failed: %v", err)
		}
		return bytes, contact, f.Stats()
	}
	first, firstContact, firstStats := build([]int{0, 1, 2})
	second, secondContact, secondStats := build([]int{2, 1, 0})
	if firstContact != secondContact || firstStats != secondStats {
		t.Fatalf("replay differs: contact %+v/%+v stats %+v/%+v", firstContact, secondContact, firstStats, secondStats)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("replay snapshots differ by registration order")
	}
}

func TestAcceptanceStandingFollowsMovedTop(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "lift", X: 0, Width: 40, TopY: 40, Thickness: 6})
	mustAddFenceEntity(t, f, "hero", 10, 4, 20)
	mustMoveEntity(t, f, "hero", 0, 20, false)
	for _, top := range []int{35, 52, 40} {
		if err := f.MovePlatform("lift", 0, top); err != nil {
			t.Fatalf("MovePlatform(top=%d) failed: %v", top, err)
		}
		state := mustEntityState(t, f, "hero")
		if !state.Grounded || state.PlatformID != "lift" || state.FeetY != top {
			t.Fatalf("after top %d state = %+v, want grounded feet at current top", top, state)
		}
	}
	contact := mustMoveEntity(t, f, "hero", 0, 12, false)
	if !contact.Grounded || contact.FeetY != 40 {
		t.Fatalf("standing contact = %+v, want current top 40", contact)
	}
}

func TestAcceptanceConcurrentOperationsAndSnapshotStress(t *testing.T) {
	cfg := impl.FenceConfig{DropWindowFrames: 3, MaxDropPerFrame: 2, MaxPushOut: 16, MaxPlatforms: 12}
	f := newFence(cfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: -100, Width: 300, TopY: 60, Thickness: 10})
	for i := 0; i < 16; i++ {
		mustAddFenceEntity(t, f, fmt.Sprintf("e%02d", i), -50+i*20, 4, 20)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for step := 0; step < 300; step++ {
			if err := f.AdvanceTo(f.Frame() + 1); err != nil {
				errCh <- err
				return
			}
		}
	}()
	for i := 0; i < 16; i++ {
		id := fmt.Sprintf("e%02d", i)
		wg.Add(1)
		go func(id string, seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			for step := 0; step < 300; step++ {
				switch rng.Intn(6) {
				case 0:
					_, _ = f.Frame(), f.Stats()
				case 1:
					if _, err := f.MoveEntity(id, 0, 0, true); err != nil && !isDropBusy(err) && !isNotFound(err) {
						errCh <- err
						return
					}
				default:
					dx := rng.Intn(9) - 4
					dy := rng.Intn(41) - 10
					if _, err := f.MoveEntity(id, dx, dy, false); err != nil && !isDropBudget(err) && !isNotFound(err) {
						errCh <- err
						return
					}
				}
				if _, err := f.Snapshot(); err != nil {
					errCh <- err
					return
				}
			}
		}(id, int64(i+1))
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent operation failed: %v", err)
	}
	for i := 0; i < 16; i++ {
		if err := f.AddEntity(fmt.Sprintf("e%02d", i), 0, 4, 0); !errors.Is(err, impl.ErrEntityExists) {
			t.Fatalf("stress duplicated entity %d error = %v, want ErrEntityExists", i, err)
		}
	}
}

func TestAcceptanceBadSnapshotIsAtomic(t *testing.T) {
	f := newFence(fenceCfg)
	mustAddFencePlatform(t, f, impl.PlatformSpec{ID: "deck", X: 0, Width: 40, TopY: 60, Thickness: 10})
	mustAddFenceEntity(t, f, "hero", 10, 4, 30)
	good, err := f.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	before := mustEntityState(t, f, "hero")
	for i := 0; i < len(good); i += 17 {
		bad := append([]byte(nil), good...)
		bad[i] ^= 0x80
		if err := f.Restore(bad); err == nil {
			t.Fatalf("corrupted snapshot at byte %d restored successfully", i)
		}
		if after := mustEntityState(t, f, "hero"); after != before {
			t.Fatalf("failed restore mutated entity: before %+v after %+v", before, after)
		}
	}
}

func TestAcceptanceExtremeCoordinatesDoNotWrap(t *testing.T) {
	maxValue := int(^uint(0) >> 1)
	minValue := -maxValue - 1
	f := newFence(impl.FenceConfig{DropWindowFrames: 3, MaxDropPerFrame: 2, MaxPushOut: 16, MaxPlatforms: 4})
	if err := f.AddEntity("edge", maxValue-1, 1, 0); err != nil {
		t.Fatalf("AddEntity at max edge failed: %v", err)
	}
	if _, err := f.MoveEntity("edge", 1, 0, false); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("right-edge move error = %v, want ErrInvalidRequest", err)
	}
	state := mustEntityState(t, f, "edge")
	if state.X != maxValue-1 || state.FeetY != 0 {
		t.Fatalf("right-edge rejection mutated state: %+v", state)
	}
	if err := f.AddEntity("low-edge", minValue, 1, 0); err != nil {
		t.Fatalf("AddEntity at min edge failed: %v", err)
	}
	if _, err := f.MoveEntity("low-edge", -1, 0, false); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("left-edge move error = %v, want ErrInvalidRequest", err)
	}
}

func isDropBudget(err error) bool { return errors.Is(err, impl.ErrDropBudget) }
func isDropBusy(err error) bool   { return errors.Is(err, impl.ErrDropBusy) }
func isNotFound(err error) bool   { return errors.Is(err, impl.ErrEntityNotFound) }
