package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func wbCfg() GrappleConfig {
	return GrappleConfig{
		MaxRange:       300,
		MaxAngleDeg:    60,
		AnchorCapacity: 3,
		MinRope:        40,
		MaxRope:        320,
		PullBreakLimit: 150,
		CooldownFrames: 30,
		HookPriority:   1,
	}
}

// invariantViolationsLocked returns every hard occupancy/state invariant
// violation. The caller must hold w.mu.
func invariantViolationsLocked(w *GrappleAnchorWarden) []string {
	var violations []string
	for id, spec := range w.anchors {
		bucket := w.claims[id]
		if len(bucket) > spec.Capacity {
			violations = append(violations, fmt.Sprintf("anchor %s overbooked: %d claims > capacity %d (claims=%v)", id, len(bucket), spec.Capacity, bucket))
		}
		for owner := range bucket {
			if owner == "" {
				violations = append(violations, fmt.Sprintf("anchor %s has empty owner claim", id))
			}
		}
	}
	if w.phase == GrappleAttached {
		if w.anchorID == "" {
			violations = append(violations, "attached phase without anchor id")
		} else if _, ok := w.anchors[w.anchorID]; !ok {
			violations = append(violations, fmt.Sprintf("attached to unknown anchor %q", w.anchorID))
		}
		bucket := w.claims[w.anchorID]
		if len(bucket) == 0 {
			violations = append(violations, fmt.Sprintf("attached anchor %s has no claims", w.anchorID))
		}
		if _, ok := bucket[reservedWardenOwner]; !ok {
			violations = append(violations, fmt.Sprintf("attached anchor %s missing warden claim", w.anchorID))
		}
		if w.ropeLength <= 0 || w.ropeLength > w.cfg.MaxRope {
			violations = append(violations, fmt.Sprintf("attached rope length %d outside (0,%d]", w.ropeLength, w.cfg.MaxRope))
		}
		if w.phaseDegrees < 0 || w.phaseDegrees >= 360 {
			violations = append(violations, fmt.Sprintf("phase degrees %d out of [0,360)", w.phaseDegrees))
		}
	} else if w.anchorID != "" || w.ropeLength != 0 || w.phaseDegrees != 0 {
		violations = append(violations, fmt.Sprintf("idle warden has residual attachment anchor=%q rope=%d phase=%d", w.anchorID, w.ropeLength, w.phaseDegrees))
	}
	return violations
}

// assertInvariantsLocked fails the test on the first invariant violation.
// The caller must hold w.mu.
func assertInvariantsLocked(t *testing.T, w *GrappleAnchorWarden) {
	t.Helper()
	for _, violation := range invariantViolationsLocked(w) {
		t.Fatal(violation)
	}
}

// TestGrappleWhiteboxFailedRequestsHaveZeroBudget directly inspects internal
// state: every rejected launch leaves claims and the cooldown endpoint alone.
func TestGrappleWhiteboxFailedRequestsHaveZeroBudget(t *testing.T) {
	w := NewGrappleAnchorWarden(wbCfg())

	if _, err := w.Fire(FireRequest{Frame: 0, AimX: 1, AimY: 0}); !errors.Is(err, ErrNoAnchor) {
		t.Fatalf("empty fire = %v want ErrNoAnchor", err)
	}
	w.mu.Lock()
	if w.cooldownUntil != 0 || len(w.claims) != 0 || w.frame != 0 {
		t.Fatalf("empty failure mutated budget: cd=%d claims=%v frame=%d", w.cooldownUntil, w.claims, w.frame)
	}
	w.mu.Unlock()

	if err := w.RegisterAnchor(AnchorSpec{ID: "A", X: 100, Y: 0, Priority: 1, Visible: true, Capacity: 1}); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterAnchor(AnchorSpec{ID: "B", X: 200, Y: 0, Priority: 1, Visible: true, Capacity: 2}); err != nil {
		t.Fatal(err)
	}
	if err := w.Occupy(AnchorClaim{AnchorID: "A", OwnerID: "holder", Priority: 5}); err != nil {
		t.Fatal(err)
	}

	// A is full; B exists but at frame 1 the cooldown is clean so selection
	// would pick B. Force an all-full failure by also filling B.
	if err := w.Occupy(AnchorClaim{AnchorID: "B", OwnerID: "b1", Priority: 1}); err != nil {
		t.Fatal(err)
	}
	if err := w.Occupy(AnchorClaim{AnchorID: "B", OwnerID: "b2", Priority: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Fire(FireRequest{Frame: 1, AimX: 1, AimY: 0}); !errors.Is(err, ErrNoAnchor) {
		t.Fatalf("all-full fire = %v want ErrNoAnchor", err)
	}
	w.mu.Lock()
	if w.cooldownUntil != 0 {
		t.Fatalf("all-full failure advanced cooldown endpoint to %d", w.cooldownUntil)
	}
	if len(w.claims["A"]) != 1 || len(w.claims["B"]) != 2 {
		t.Fatalf("claims changed by failed fire: A=%v B=%v", w.claims["A"], w.claims["B"])
	}
	if _, hook := w.claims["A"][reservedWardenOwner]; hook {
		t.Fatal("failed fire leaked warden claim on A")
	}
	if w.phase != GrappleIdle || w.anchorID != "" {
		t.Fatal("failed fire left attachment")
	}
	assertInvariantsLocked(t, w)
	w.mu.Unlock()

	// Free B and run a successful cycle, then probe cooldown and attached gates.
	if err := w.Release("B", "b1"); err != nil {
		t.Fatal(err)
	}
	if err := w.Release("B", "b2"); err != nil {
		t.Fatal(err)
	}
	ok, err := w.Fire(FireRequest{Frame: 30, AimX: 1, AimY: 0})
	if err != nil || ok.AnchorID != "B" || ok.CooldownUntil != 60 {
		t.Fatalf("successful fire = %+v err=%v", ok, err)
	}
	w.mu.Lock()
	assertInvariantsLocked(t, w)
	w.mu.Unlock()
	if _, err := w.Detach("manual"); err != nil {
		t.Fatal(err)
	}

	if _, err := w.Fire(FireRequest{Frame: 31, AimX: 1, AimY: 0}); !errors.Is(err, ErrCooldown) {
		t.Fatalf("cooldown fire = %v want ErrCooldown", err)
	}
	w.mu.Lock()
	if w.cooldownUntil != 60 {
		t.Fatalf("cooldown rejection moved endpoint to %d", w.cooldownUntil)
	}
	if _, exists := w.claims["B"]; exists {
		t.Fatalf("cooldown rejection leaked claims on B: %v", w.claims["B"])
	}
	assertInvariantsLocked(t, w)
	w.mu.Unlock()

	// Boundary re-fire attaches; a second immediate fire hits AlreadyAttached
	// and must not touch the new cooldown endpoint.
	ok2, err := w.Fire(FireRequest{Frame: 60, AimX: 1, AimY: 0})
	if err != nil || ok2.CooldownUntil != 90 {
		t.Fatalf("boundary refire = %+v err=%v", ok2, err)
	}
	if _, err := w.Fire(FireRequest{Frame: 61, AimX: 1, AimY: 0}); !errors.Is(err, ErrAlreadyAttached) {
		t.Fatalf("attached refire = %v want ErrAlreadyAttached", err)
	}
	w.mu.Lock()
	if w.cooldownUntil != 90 {
		t.Fatalf("already-attached rejection moved endpoint to %d", w.cooldownUntil)
	}
	assertInvariantsLocked(t, w)
	w.mu.Unlock()
	if _, err := w.Detach("cleanup"); err != nil {
		t.Fatal(err)
	}
}

// TestGrappleWhiteboxSharedStressInvariants drives one shared warden from many
// goroutines while a sampler checks every hard invariant under the race detector.
func TestGrappleWhiteboxSharedStressInvariants(t *testing.T) {
	w := NewGrappleAnchorWarden(wbCfg())
	ids := []string{"a", "b", "c", "d"}
	for i, id := range ids {
		if err := w.RegisterAnchor(AnchorSpec{ID: id, X: 90 + i*25, Y: 0, Priority: i + 1, Visible: true, Capacity: 3}); err != nil {
			t.Fatal(err)
		}
	}

	var frameCounter int64
	var stop int64
	var writers sync.WaitGroup
	for g := 0; g < 12; g++ {
		writers.Add(1)
		go func(worker int) {
			defer writers.Done()
			rng := newStressRNG(int64(worker + 1))
			for atomic.LoadInt64(&stop) == 0 {
				frame := int(atomic.AddInt64(&frameCounter, 31))
				res, err := w.Fire(FireRequest{Frame: frame, AimX: 1, AimY: 0})
				if err == nil {
					_, _ = w.Reel(5)
					_, _ = w.Swing(rng.intn(60) - 30)
					_ = w.SetVelocity(Velocity{X: worker, Y: rng.intn(10) - 5})
					_, _ = w.Detach("worker-cycle")
					_ = res
				}
				if rng.intn(3) == 0 {
					id := ids[rng.intn(len(ids))]
					owner := fmt.Sprintf("ext-%d", worker)
					_ = w.Occupy(AnchorClaim{AnchorID: id, OwnerID: owner, Priority: rng.intn(6)})
					_ = w.Release(id, owner)
				}
				if rng.intn(20) == 0 {
					if data, err := w.Snapshot(); err == nil {
						restored := NewGrappleAnchorWarden(wbCfg())
						_ = restored.Restore(data)
					}
				}
			}
		}(g)
	}

	samplerDone := make(chan struct{})
	go func() {
		defer close(samplerDone)
		for atomic.LoadInt64(&stop) == 0 {
			w.mu.Lock()
			for _, violation := range invariantViolationsLocked(w) {
				t.Error("sampled invariant violation: ", violation)
			}
			w.mu.Unlock()
			time.Sleep(2 * time.Millisecond)
		}
	}()

	time.Sleep(1500 * time.Millisecond)
	atomic.StoreInt64(&stop, 1)
	writers.Wait()
	<-samplerDone

	w.mu.Lock()
	violations := invariantViolationsLocked(w)
	w.mu.Unlock()
	for _, violation := range violations {
		t.Fatal(violation)
	}
	if _, err := w.Snapshot(); err != nil {
		t.Fatalf("final snapshot: %v", err)
	}
}

// stressRNG is a tiny deterministic xorshift so the white-box stress file does
// not import math/rand across the race-instrumented hot loop.
type stressRNG struct{ state uint64 }

func newStressRNG(seed int64) *stressRNG {
	return &stressRNG{state: uint64(seed*1103515245 + 12345)}
}

func (r *stressRNG) next() uint64 {
	x := r.state
	x ^= x << 13
	x ^= x >> 7
	x ^= x << 17
	r.state = x
	return x
}

func (r *stressRNG) intn(n int) int {
	if n <= 0 {
		return 0
	}
	return int(r.next() % uint64(n))
}

// BenchmarkGrappleFireDetachCycle samples the steady-state effective launch
// throughput (Fire + atomic occupy/attach + Detach release).
func BenchmarkGrappleFireDetachCycle(b *testing.B) {
	w := NewGrappleAnchorWarden(wbCfg())
	for i := 0; i < 8; i++ {
		if err := w.RegisterAnchor(AnchorSpec{ID: fmt.Sprintf("a%d", i), X: 80 + i*25, Y: 0, Priority: i + 1, Visible: true, Capacity: 16}); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := w.Fire(FireRequest{Frame: i * 30, AimX: 1, AimY: 0}); err != nil {
			b.Fatal(err)
		}
		if _, err := w.Detach("bench"); err != nil {
			b.Fatal(err)
		}
	}
}
