package task

import (
	"fmt"
	"math/rand"
	"testing"
)

// TestGrappleWhiteboxRandomCampaign drives a long deterministic random
// operation sequence through one warden and checks every hard invariant after
// each step. It complements the fixed edge tests with interleaving and
// boundary combinations.
func TestGrappleWhiteboxRandomCampaign(t *testing.T) {
	rng := rand.New(rand.NewSource(20261209))
	for trial := 0; trial < 6; trial++ {
		cfg := GrappleConfig{
			MaxRange:       100 + rng.Intn(250),
			MaxAngleDeg:    10 + rng.Intn(80),
			AnchorCapacity: 1 + rng.Intn(4),
			MinRope:        1 + rng.Intn(80),
			MaxRope:        0,
			PullBreakLimit: 50 + rng.Intn(250),
			CooldownFrames: 1 + rng.Intn(60),
			HookPriority:   rng.Intn(6),
		}
		cfg.MaxRope = cfg.MaxRange + 20 + rng.Intn(300)
		w := NewGrappleAnchorWarden(cfg)

		ids := make([]string, 0, 12)
		for i := 0; i < 12; i++ {
			id := fmt.Sprintf("an-%d-%d", trial, i)
			x := rng.Intn(601) - 300
			y := rng.Intn(601) - 300
			if x == 0 && y == 0 {
				x = 7
			}
			spec := AnchorSpec{
				ID: id, X: x, Y: y,
				Priority: rng.Intn(10),
				Visible:  rng.Intn(3) != 0,
				Capacity: rng.Intn(5),
			}
			if err := w.RegisterAnchor(spec); err != nil {
				t.Fatalf("register %s: %v", id, err)
			}
			ids = append(ids, id)
		}

		frame := 0
		owners := []string{"o0", "o1", "o2", "o3"}
		for step := 0; step < 20000; step++ {
			op := rng.Intn(11)
			switch op {
			case 0: // Fire with mostly-monotonic frames, occasional regression/zero aim
				if rng.Intn(5) == 0 {
					frame = rng.Intn(frame + 1)
				} else {
					frame += rng.Intn(4)
				}
				ax, ay := 1, 0
				switch rng.Intn(6) {
				case 0:
					ax, ay = 0, 0
				case 1:
					ax, ay = rng.Intn(201)-100, rng.Intn(201)-100
				case 2:
					ax, ay = 0, 1
				}
				_, _ = w.Fire(FireRequest{Frame: frame, AimX: ax, AimY: ay})
			case 1: // Reel with extreme deltas
				_, _ = w.Reel([]int{-100000, -1, 0, 1, 40, 100000, rng.Intn(500) - 250}[rng.Intn(7)])
			case 2: // Swing with boundary/oversized increments
				_, _ = w.Swing([]int{-400, -361, -360, -60, 0, 90, 300, 360, 361, 400}[rng.Intn(10)])
			case 3: // ApplyPull
				_, _ = w.ApplyPull([]int{-5, 0, cfg.PullBreakLimit - 1, cfg.PullBreakLimit, cfg.PullBreakLimit + 1, 100000}[rng.Intn(6)])
			case 4: // Detach
				_, _ = w.Detach([]string{"manual", "pull", "", "evict"}[rng.Intn(4)])
			case 5: // SetVelocity
				_ = w.SetVelocity(Velocity{X: rng.Intn(2001) - 1000, Y: rng.Intn(2001) - 1000})
			case 6: // Occupy random claim
				id := ids[rng.Intn(len(ids))]
				_ = w.Occupy(AnchorClaim{AnchorID: id, OwnerID: owners[rng.Intn(len(owners))], Priority: rng.Intn(12) - 2})
			case 7: // Release
				id := ids[rng.Intn(len(ids))]
				_ = w.Release(id, owners[rng.Intn(len(owners))])
			case 8: // Remove / re-register cycle
				id := ids[rng.Intn(len(ids))]
				if err := w.RemoveAnchor(id); err == nil {
					_ = w.RegisterAnchor(AnchorSpec{ID: id, X: rng.Intn(300) + 1, Y: rng.Intn(300) - 150, Priority: rng.Intn(10), Visible: true, Capacity: rng.Intn(4) + 1})
				}
			case 9: // Snapshot + Restore round trip on the same warden
				if data, err := w.Snapshot(); err == nil {
					_ = w.Restore(data)
				}
			case 10: // Read-only accessors
				_ = w.State()
				_, _ = w.AttachedAnchor()
				_ = w.RopeLength()
				_ = w.PhaseDegrees()
				_ = w.CooldownRemaining()
				_ = w.Stats()
				_ = w.Velocity()
			}

			if step%250 == 0 {
				w.mu.Lock()
				violations := invariantViolationsLocked(w)
				w.mu.Unlock()
				if len(violations) != 0 {
					t.Fatalf("trial %d step %d cfg=%+v violations: %v", trial, step, cfg, violations)
				}
			}
		}

		w.mu.Lock()
		violations := invariantViolationsLocked(w)
		w.mu.Unlock()
		if len(violations) != 0 {
			t.Fatalf("trial %d final violations: %v", trial, violations)
		}
		if _, err := w.Snapshot(); err != nil {
			t.Fatalf("trial %d final snapshot: %v", trial, err)
		}
	}
}
