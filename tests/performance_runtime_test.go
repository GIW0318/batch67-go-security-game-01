//go:build runtimeperf

package task

import (
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-game-dev-02"
)

func TestRuntimePerf64RiderSingleFrameCommit(t *testing.T) {
	const passengers = 64
	c := newCarry(impl.CarryConfig{
		MaxPassengersPerPlatform: passengers,
		MaxFrameShift:            8,
		EjectFallSpeed:           6,
	})
	for _, platformID := range []string{"low", "mid", "high"} {
		priority := map[string]int{"low": 1, "mid": 5, "high": 9}[platformID]
		mustAddPlatform(t, c, platformID, priority, 100, 50, 80, 10)
	}
	for i := 0; i < passengers; i++ {
		id := fmt.Sprintf("p%03d", i)
		mustAddPassenger(t, c, id, 0, 0)
		mustBoard(t, c, "low", id, i, 0)
		mustBoard(t, c, "mid", id, i, 0)
		mustBoard(t, c, "high", id, i, 0)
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
	if elapsed > 2*time.Millisecond {
		t.Fatalf("64-rider single-frame commit took %s, limit 2ms", elapsed)
	}
	t.Logf("64-rider single-frame commit: %s", elapsed)
}

func TestRuntimePerf64ConcurrentBoardCommit(t *testing.T) {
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
	if elapsed > 2*time.Millisecond {
		t.Fatalf("64 concurrent Board submissions took %s, limit 2ms", elapsed)
	}
	t.Logf("64 concurrent Board submissions: %s", elapsed)
}
