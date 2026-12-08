package task

import (
	"fmt"
	"testing"
)

// TestLifeStepBudget64 is the runtime step-count acceptance for Goal 1. The
// warden records one phase step for each of the two constant phases of a
// settled event (conversion planning and write commit), so a single-frame
// batch of 64 events must total at most 128 runtime steps. The counter is
// read from the real production warden (white-box), not from a model.
func TestLifeStepBudget64(t *testing.T) {
	cases := []struct {
		name string
		cfg  LifestealConfig
	}{
		{"default-tight-window", LifestealConfig{PerHitCap: 50, PerSecondCap: 60, WindowFrames: 3, MaxReductionPercent: 90}},
		{"loose-caps", LifestealConfig{PerHitCap: 100, PerSecondCap: 100000, WindowFrames: 3, MaxReductionPercent: 90}},
		{"zero-window", LifestealConfig{PerHitCap: 10, PerSecondCap: 0, WindowFrames: 1, MaxReductionPercent: 0}},
	}
	const n = 64
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := NewLifestealConversionWarden(tc.cfg)
			if err := w.RegisterActor("hero", 1_000_000); err != nil {
				t.Fatal(err)
			}
			if err := w.RegisterSource("blade", 20); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= n; i++ {
				ev := DamageEvent{
					EventID:    fmt.Sprintf("frame64-%s-%d", tc.name, i),
					AttackerID: "hero",
					SourceID:   "blade",
					TargetID:   "dummy",
					Amount:     100,
					Shielded:   0,
					LifeBefore: 1_000_000,
					Sequence:   i,
				}
				if _, err := w.SettleDamage(ev); err != nil {
					t.Fatalf("event %d: %v", i, err)
				}
			}
			w.mu.Lock()
			steps := w.settleSteps
			w.mu.Unlock()
			t.Logf("RUNTIME_STEP_COUNT scenario=%s events=%d steps=%d budget=128 steps_per_event=%.2f",
				tc.name, n, steps, float64(steps)/float64(n))
			if steps > 128 {
				t.Fatalf("total runtime steps=%d exceeds budget 128 for %d events", steps, n)
			}
			if steps != 2*n {
				t.Fatalf("steps=%d want exactly 2 constant phase steps per event (%d)", steps, 2*n)
			}
		})
	}
}

// TestLifeStepConstantAcrossBatchSizes proves the per-event step count is a
// fixed constant independent of batch/history size (no rescan growth).
func TestLifeStepConstantAcrossBatchSizes(t *testing.T) {
	for _, n := range []int{1, 2, 64, 256, 1024} {
		w := NewLifestealConversionWarden(LifestealConfig{PerHitCap: 100, PerSecondCap: 1 << 30, WindowFrames: 3, MaxReductionPercent: 90})
		if err := w.RegisterActor("hero", 1<<40); err != nil {
			t.Fatal(err)
		}
		if err := w.RegisterSource("blade", 20); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= n; i++ {
			if _, err := w.SettleDamage(DamageEvent{
				EventID: fmt.Sprintf("scale-%d-%d", n, i), AttackerID: "hero",
				SourceID: "blade", TargetID: "dummy", Amount: 100,
				LifeBefore: 1 << 30, Sequence: i,
			}); err != nil {
				t.Fatal(err)
			}
		}
		w.mu.Lock()
		steps := w.settleSteps
		w.mu.Unlock()
		if steps != uint64(2*n) {
			t.Fatalf("n=%d steps=%d want %d (constant 2 steps/event)", n, steps, 2*n)
		}
		t.Logf("SCALE n=%d steps=%d perEvent=2", n, steps)
	}
}
