package task

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-game-dev-02"
)

func TestRuntimeSamplingCarryMatchesPlatform(t *testing.T) {
	c := newCarry(impl.CarryConfig{
		MaxPassengersPerPlatform: 4,
		MaxFrameShift:            8,
		EjectFallSpeed:           6,
	})
	mustAddPlatform(t, c, "moving", 1, 0, 0, 200, 10)
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("p%d", i)
		mustAddPassenger(t, c, id, 0, 0)
		mustBoard(t, c, "moving", id, i*2, 0)
	}

	start, _ := c.Platform("moving")
	last := start
	for frame := 1; frame <= 1000; frame++ {
		if err := c.AdvanceTo(frame); err != nil {
			t.Fatalf("AdvanceTo(%d): %v", frame, err)
		}
		dx := (frame*5)%17 - 8
		dy := (frame*7)%17 - 8
		if dx < -8 || dx > 8 || dy < -8 || dy > 8 {
			t.Fatalf("sample shift out of bound: %d/%d", dx, dy)
		}
		if _, err := c.MovePlatform("moving", dx, dy); err != nil {
			t.Fatalf("MovePlatform frame %d: %v", frame, err)
		}
		platform, err := c.Platform("moving")
		if err != nil {
			t.Fatalf("Platform frame %d: %v", frame, err)
		}
		if platform.X-last.X != dx || platform.Y-last.Y != dy {
			t.Fatalf("frame %d platform delta = %d/%d, want %d/%d",
				frame, platform.X-last.X, platform.Y-last.Y, dx, dy)
		}
		for i := 0; i < 4; i++ {
			id := fmt.Sprintf("p%d", i)
			passenger, err := c.Passenger(id)
			if err != nil {
				t.Fatalf("Passenger(%s) frame %d: %v", id, frame, err)
			}
			if passenger.WorldX != platform.X+passenger.LocalX ||
				passenger.WorldY != platform.Y+passenger.LocalY {
				t.Fatalf("frame %d %s world=%d/%d local=%d/%d platform=%d/%d",
					frame, id, passenger.WorldX, passenger.WorldY,
					passenger.LocalX, passenger.LocalY, platform.X, platform.Y)
			}
			if passenger.WorldX-(start.X+i*2) != platform.X-start.X ||
				passenger.WorldY-start.Y != platform.Y-start.Y {
				t.Fatalf("frame %d %s accumulated displacement mismatch", frame, id)
			}
		}
		last = platform
	}
}

func TestRuntimeCarrierMigrationAndWalkInheritance(t *testing.T) {
	c := newCarry(impl.CarryConfig{
		MaxPassengersPerPlatform: 4,
		MaxFrameShift:            8,
		EjectFallSpeed:           6,
	})
	mustAddPlatform(t, c, "low", 1, 0, 0, 10, 10)
	mustAddPlatform(t, c, "high", 2, 0, 0, 10, 10)
	mustAddPassenger(t, c, "p", 0, 0)
	mustBoard(t, c, "low", "p", 1, 1)
	if state := mustBoard(t, c, "high", "p", 2, 1); state.PlatformID != "high" {
		t.Fatalf("migration carrier = %q, want high", state.PlatformID)
	}
	if list, _ := c.Passengers("low"); len(list) != 0 {
		t.Fatalf("old platform retained riders: %+v", list)
	}
	if list, _ := c.Passengers("high"); len(list) != 1 || list[0].ID != "p" {
		t.Fatalf("new platform riders = %+v, want only p", list)
	}
	if _, err := c.Board("low", "p", 0, 0); err != impl.ErrCarriedElsewhere {
		t.Fatalf("lower-priority rebind error = %v, want ErrCarriedElsewhere", err)
	}
	if carrier, _ := c.Carrier("p"); carrier != "high" {
		t.Fatalf("carrier after rejected rebind = %q, want high", carrier)
	}

	if _, err := c.MovePlatform("high", 5, 0); err != nil {
		t.Fatalf("MovePlatform: %v", err)
	}
	walked, err := c.Walk("p", -4, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if walked.Carried || walked.PlatformID != "" || walked.VX != 5 || walked.VY != 0 {
		t.Fatalf("walk-off state = %+v, want dismounted with inherited 5/0", walked)
	}
}

func TestRuntimeOverlapOwnershipAndBatch(t *testing.T) {
	const passengers = 64
	c := newCarry(impl.CarryConfig{
		MaxPassengersPerPlatform: passengers,
		MaxFrameShift:            8,
		EjectFallSpeed:           6,
	})
	mustAddPlatform(t, c, "low", 1, 100, 50, 80, 10)
	mustAddPlatform(t, c, "mid", 5, 100, 50, 80, 10)
	mustAddPlatform(t, c, "high", 9, 100, 50, 80, 10)
	for i := 0; i < passengers; i++ {
		id := fmt.Sprintf("p%03d", i)
		mustAddPassenger(t, c, id, 0, 0)
		mustBoard(t, c, "low", id, i, 0)
		if carrier, _ := c.Carrier(id); carrier != "low" {
			t.Fatalf("%s initial carrier = %q, want low", id, carrier)
		}
		mustBoard(t, c, "mid", id, i, 0)
		if carrier, _ := c.Carrier(id); carrier != "mid" {
			t.Fatalf("%s promoted carrier = %q, want mid", id, carrier)
		}
		mustBoard(t, c, "high", id, i, 0)
		if carrier, _ := c.Carrier(id); carrier != "high" {
			t.Fatalf("%s final carrier = %q, want high", id, carrier)
		}
	}

	carrierCounts := make(map[string]int, passengers)
	for _, platformID := range []string{"low", "mid", "high"} {
		list, err := c.Passengers(platformID)
		if err != nil {
			t.Fatalf("Passengers(%s): %v", platformID, err)
		}
		for _, passenger := range list {
			carrierCounts[passenger.ID]++
		}
	}
	for i := 0; i < passengers; i++ {
		id := fmt.Sprintf("p%03d", i)
		if carrierCounts[id] != 1 {
			t.Fatalf("%s appears on %d platforms, want exactly 1", id, carrierCounts[id])
		}
	}
	if list, _ := c.Passengers("high"); len(list) != passengers {
		t.Fatalf("high riders = %d, want %d", len(list), passengers)
	}

	start := time.Now()
	moved, err := c.MovePlatform("high", 8, 0)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("64-rider MovePlatform: %v", err)
	}
	if len(moved) != passengers {
		t.Fatalf("moved riders = %d, want %d", len(moved), passengers)
	}
	t.Logf("64-rider single-frame commit: %s", elapsed)
	for _, passenger := range moved {
		if !passenger.Carried || passenger.PlatformID != "high" {
			t.Fatalf("moved rider ownership = %+v", passenger)
		}
	}
}

func TestRuntime64ConcurrentBoards(t *testing.T) {
	const passengers = 64
	c := newCarry(impl.CarryConfig{
		MaxPassengersPerPlatform: passengers,
		MaxFrameShift:            8,
		EjectFallSpeed:           6,
	})
	mustAddPlatform(t, c, "low", 1, 100, 50, 80, 10)
	mustAddPlatform(t, c, "high", 9, 100, 50, 80, 10)
	for i := 0; i < passengers; i++ {
		id := fmt.Sprintf("p%03d", i)
		mustAddPassenger(t, c, id, 0, 0)
		mustBoard(t, c, "low", id, i, 0)
	}

	start := time.Now()
	var wg sync.WaitGroup
	errs := make(chan error, passengers)
	for i := 0; i < passengers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := c.Board("high", fmt.Sprintf("p%03d", i), i, 0)
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	elapsed := time.Since(start)
	for err := range errs {
		t.Fatalf("concurrent Board: %v", err)
	}
	t.Logf("64 concurrent Board submissions: %s", elapsed)

	if list, _ := c.Passengers("low"); len(list) != 0 {
		t.Fatalf("low retained riders: %d", len(list))
	}
	if list, _ := c.Passengers("high"); len(list) != passengers {
		t.Fatalf("high riders = %d, want %d", len(list), passengers)
	}
	seen := make(map[string]bool, passengers)
	for _, passenger := range mustPassengers(t, c, "high") {
		if seen[passenger.ID] {
			t.Fatalf("duplicate carrier for %s", passenger.ID)
		}
		seen[passenger.ID] = true
		if passenger.PlatformID != "high" {
			t.Fatalf("%s platform = %q, want high", passenger.ID, passenger.PlatformID)
		}
	}
}

func TestRuntimeRemovePlatformDoesNotStackImpulse(t *testing.T) {
	c := newCarry(impl.CarryConfig{
		MaxPassengersPerPlatform: 4,
		MaxFrameShift:            8,
		EjectFallSpeed:           6,
	})
	mustAddPlatform(t, c, "p", 1, 100, 50, 20, 10)
	mustAddPassenger(t, c, "rider", 0, 0)
	mustBoard(t, c, "p", "rider", 5, 2)
	if _, err := c.MovePlatform("p", 4, 0); err != nil {
		t.Fatalf("MovePlatform: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	var snapshot map[string]any
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	list := snapshot["passengers"].([]any)
	rider := list[0].(map[string]any)
	rider["vx"] = 99
	rider["vy"] = -40
	data, err = json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("encode snapshot: %v", err)
	}
	if err := c.Restore(data); err != nil {
		t.Fatalf("Restore with external impulse: %v", err)
	}
	ejected, err := c.RemovePlatform("p")
	if err != nil || len(ejected) != 1 {
		t.Fatalf("RemovePlatform = %d/%v, want one rider", len(ejected), err)
	}
	state := ejected[0]
	if state.VX != 4 || state.VY != 6 {
		t.Fatalf("ejected velocity = %d/%d, want 4/6 without stacking", state.VX, state.VY)
	}
}

func TestRuntimeConcurrentReadersAndMover(t *testing.T) {
	c := newCarry(impl.CarryConfig{
		MaxPassengersPerPlatform: 64,
		MaxFrameShift:            8,
		EjectFallSpeed:           6,
	})
	mustAddPlatform(t, c, "moving", 1, 0, 0, 100, 10)
	for i := 0; i < 64; i++ {
		id := fmt.Sprintf("p%03d", i)
		mustAddPassenger(t, c, id, 0, 0)
		mustBoard(t, c, "moving", id, i, 0)
	}

	const reads = 200
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < reads; i++ {
				if _, err := c.Passenger(fmt.Sprintf("p%03d", (worker+i)%64)); err != nil {
					errs <- err
					return
				}
				if _, err := c.Platform("moving"); err != nil {
					errs <- err
					return
				}
				if list, err := c.Passengers("moving"); err != nil || len(list) != 64 {
					errs <- fmt.Errorf("Passengers = %d/%v", len(list), err)
					return
				}
				if i%20 == 0 {
					if _, err := c.Snapshot(); err != nil {
						errs <- err
						return
					}
				}
			}
		}(worker)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for frame := 1; frame <= reads; frame++ {
			if err := c.AdvanceTo(frame); err != nil {
				errs <- err
				return
			}
			dx := frame%17 - 8
			if _, err := c.MovePlatform("moving", dx, 0); err != nil {
				errs <- err
				return
			}
		}
	}()

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent run: %v", err)
	}
	platform, err := c.Platform("moving")
	if err != nil {
		t.Fatalf("Platform after concurrent run: %v", err)
	}
	for i := 0; i < 64; i++ {
		id := fmt.Sprintf("p%03d", i)
		passenger, err := c.Passenger(id)
		if err != nil {
			t.Fatalf("Passenger(%s): %v", id, err)
		}
		if passenger.WorldX != platform.X+passenger.LocalX {
			t.Fatalf("%s world x = %d, want %d", id, passenger.WorldX,
				platform.X+passenger.LocalX)
		}
	}
}

func TestRuntimeBoundaryRejections(t *testing.T) {
	c := newCarry(impl.CarryConfig{
		MaxPassengersPerPlatform: 2,
		MaxFrameShift:            8,
		EjectFallSpeed:           6,
	})
	if err := c.AddPlatform("", 1, 0, 0, 10, 10); err != impl.ErrInvalidRequest {
		t.Fatalf("empty platform id error = %v", err)
	}
	if err := c.AddPlatform("bad", 1, 0, 0, 0, 10); err != impl.ErrInvalidRequest {
		t.Fatalf("zero platform width error = %v", err)
	}
	mustAddPlatform(t, c, "p", 1, 0, 0, 10, 10)
	mustAddPassenger(t, c, "rider", 0, 0)
	if _, err := c.Board("p", "rider", 10, 0); err != impl.ErrInvalidRequest {
		t.Fatalf("edge board error = %v, want ErrInvalidRequest", err)
	}
	if _, err := c.Leave("rider"); err != impl.ErrInvalidRequest {
		t.Fatalf("leave while standing error = %v, want ErrInvalidRequest", err)
	}
	if _, err := c.Walk("rider", 1, 0); err != impl.ErrInvalidRequest {
		t.Fatalf("walk while standing error = %v, want ErrInvalidRequest", err)
	}
	if _, err := c.JumpOff("missing", 1); err != impl.ErrPassengerNotFound {
		t.Fatalf("jump missing error = %v, want ErrPassengerNotFound", err)
	}
	if err := c.PinPassenger("missing", true); err != impl.ErrPassengerNotFound {
		t.Fatalf("pin missing error = %v, want ErrPassengerNotFound", err)
	}
	if _, err := c.MovePlatform("p", 9, 0); err != impl.ErrShiftTooLarge {
		t.Fatalf("oversized shift error = %v, want ErrShiftTooLarge", err)
	}
	if _, err := c.RemovePlatform("missing"); err != impl.ErrPlatformNotFound {
		t.Fatalf("remove missing error = %v, want ErrPlatformNotFound", err)
	}
}

func FuzzRuntimeRestoreNeverPanics(f *testing.F) {
	c := newCarry(impl.CarryConfig{
		MaxPassengersPerPlatform: 2,
		MaxFrameShift:            8,
		EjectFallSpeed:           6,
	})
	mustAddPlatformForFuzz(c, "p", 1, 0, 0, 10, 10)
	if err := c.AddPassenger("rider", 0, 0); err != nil {
		f.Fatalf("AddPassenger: %v", err)
	}
	if _, err := c.Board("p", "rider", 1, 1); err != nil {
		f.Fatalf("Board: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		f.Fatalf("Snapshot: %v", err)
	}
	f.Add(data)
	f.Add([]byte("{}"))
	f.Add([]byte("not-json"))
	f.Add([]byte(nil))

	f.Fuzz(func(t *testing.T, data []byte) {
		world := newCarry(impl.CarryConfig{
			MaxPassengersPerPlatform: 2,
			MaxFrameShift:            8,
			EjectFallSpeed:           6,
		})
		if err := world.Restore(data); err == nil {
			if _, err := world.Snapshot(); err != nil {
				t.Fatalf("snapshot after successful restore: %v", err)
			}
		}
	})
}

func mustAddPlatformForFuzz(c *impl.MovingPlatformCarry, id string, priority, x, y, width, height int) {
	if err := c.AddPlatform(id, priority, x, y, width, height); err != nil {
		panic(err)
	}
}

func mustPassengers(t *testing.T, c *impl.MovingPlatformCarry, platformID string) []impl.PassengerState {
	t.Helper()
	list, err := c.Passengers(platformID)
	if err != nil {
		t.Fatalf("Passengers(%s): %v", platformID, err)
	}
	return list
}
