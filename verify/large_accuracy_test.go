package verify

import (
	"fmt"
	"testing"

	impl "gsb/batch67-go-game-dev-18"
)

// TestGoal2LargeScaleZeroDeviation drives 500,000 deterministic events through
// the real warden and the independent oracle with tight caps and adversarial
// base fields, comparing every result and the final health/stats. Any single
// mismatch fails the run; the reported deviation must be exactly 0 points.
func TestGoal2LargeScaleZeroDeviation(t *testing.T) {
	const n = 500_000
	cfg := impl.LifestealConfig{PerHitCap: 37, PerSecondCap: 211, WindowFrames: 5, MaxReductionPercent: 80}
	w := impl.NewLifestealConversionWarden(cfg)
	o := NewOracle(cfg)

	if err := w.RegisterActor("hero", 10_000_000); err != nil {
		t.Fatal(err)
	}
	if err := o.RegisterActor("hero", 10_000_000); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("blade", 25); err != nil {
		t.Fatal(err)
	}
	if err := o.RegisterSource("blade", 25); err != nil {
		t.Fatal(err)
	}
	if err := w.SetHealReduction("hero", 70); err != nil {
		t.Fatal(err)
	}
	if err := o.SetHealReduction("hero", 70); err != nil {
		t.Fatal(err)
	}
	if err := w.SetTargetImmune("warden", true); err != nil {
		t.Fatal(err)
	}
	if err := o.SetTargetImmune("warden", true); err != nil {
		t.Fatal(err)
	}

	// Deterministic LCG so the run is reproducible without rand overhead.
	state := uint64(0x1234_5678_9abc_def0)
	next := func() int {
		state = state*6364136223846793005 + 1442695040888963407
		return int((state >> 33) % 100000)
	}

	mismatches := 0
	var totalRealHeal, totalOracleHeal, droppedReal, droppedOracle int
	immuneCount := 0
	for i := 1; i <= n; i++ {
		amount := 1 + next()%500
		shielded := next() % 200
		life := next() % 400
		target := "dummy"
		if i%97 == 0 {
			target = "warden"
			immuneCount++
		}
		ev := impl.DamageEvent{
			EventID:    fmt.Sprintf("large-%d", i),
			AttackerID: "hero",
			SourceID:   "blade",
			TargetID:   target,
			Amount:     amount,
			Shielded:   shielded,
			LifeBefore: life,
			Sequence:   i,
		}
		gr, ge := w.SettleDamage(ev)
		or, oe := o.Settle(ev)
		if ge != nil || oe != nil {
			t.Fatalf("event %d unexpected errors real=%v oracle=%v", i, ge, oe)
		}
		if gr != or {
			mismatches++
			if mismatches <= 5 {
				t.Errorf("event %d result mismatch real=%+v oracle=%+v ev=%+v", i, gr, or, ev)
			}
		}
		totalRealHeal += gr.Healing
		totalOracleHeal += or.Healing
		droppedReal += gr.Dropped
		droppedOracle += or.Dropped
		if i%50_000 == 0 {
			wh, _ := w.Health("hero")
			oh, _ := o.Health("hero")
			if wh != oh {
				t.Fatalf("health divergence at %d: real=%d oracle=%d", i, wh, oh)
			}
			if ws, os := w.Stats(), o.Stats; ws != os {
				t.Fatalf("stats divergence at %d: real=%+v oracle=%+v", i, ws, os)
			}
		}
		if i%5 == 0 {
			if _, err := w.AdvanceFrame(1); err != nil {
				t.Fatal(err)
			}
			if _, err := o.AdvanceFrame(1); err != nil {
				t.Fatal(err)
			}
		}
	}

	wh, _ := w.Health("hero")
	oh, _ := o.Health("hero")
	ws, os := w.Stats(), o.Stats
	t.Logf("LARGE_ACCURACY events=%d immune=%d result_mismatches=%d health_real=%d health_oracle=%d heal_totals=%d/%d dropped=%d/%d stats_equal=%v",
		n, immuneCount, mismatches, wh, oh, totalRealHeal, totalOracleHeal, droppedReal, droppedOracle, ws == os)
	if mismatches != 0 {
		t.Fatalf("Goal2 deviation: %d mismatching events (want 0)", mismatches)
	}
	if wh != oh || totalRealHeal != totalOracleHeal || droppedReal != droppedOracle || ws != os {
		t.Fatalf("aggregate deviation: health %d/%d heal %d/%d dropped %d/%d statsEqual=%v",
			wh, oh, totalRealHeal, totalOracleHeal, droppedReal, droppedOracle, ws == os)
	}
}
