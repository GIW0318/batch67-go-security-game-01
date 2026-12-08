package task

import (
	"testing"
)

// TestCriticalStepBudget64 is the runtime step-count acceptance for Goal 1.
// Every distinct accepted segment is metered as exactly two constant phases
// (deterministic roll/rate derivation and the single state commit); replays
// and rejected requests meter zero. A 64-segment skill batch must therefore
// total at most 128 steps, read from the real production hook.
func TestCriticalStepBudget64(t *testing.T) {
	cases := []struct {
		name string
		cfg  CritConfig
	}{
		{"default", CritConfig{
			BaseRatePercent: 0, MaxBaseRatePercent: 100, EntropyStep: 5, MaxEntropy: 30,
			PityCount: 3, CritBonusPercent: 50, CritBonusCapPercent: 100, MaxCritSegmentsPerSkill: 10,
		}},
		{"all-crit-cap10", CritConfig{100, 100, 5, 30, 3, 50, 100, 10}},
		{"pity-only-p2", CritConfig{0, 100, 0, 0, 2, 50, 100, 10}},
		{"tight-cap1", CritConfig{100, 100, 5, 30, 3, 50, 100, 1}},
		{"edge-negative", CritConfig{-5, -9, -3, -7, -2, -11, -13, -1}},
		{"zero-config", CritConfig{0, 0, 0, 0, 0, 0, 0, 0}},
	}
	const segments = 64
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := NewCriticalHitEntropy(tc.cfg)
			if err := r.RegisterAttacker("hero"); err != nil {
				t.Fatalf("RegisterAttacker: %v", err)
			}
			if err := r.RegisterTarget("dummy", false); err != nil {
				t.Fatalf("RegisterTarget: %v", err)
			}
			before := r.StepTraceCount()
			for seq := 1; seq <= segments; seq++ {
				hit := CritHit{
					Attacker: "hero", Target: "dummy", Skill: "cut",
					HitSeq: seq, BaseDamage: 100,
				}
				if _, err := r.Strike(hit); err != nil {
					t.Fatalf("segment %d: %v", seq, err)
				}
			}
			delta := r.StepTraceCount() - before
			t.Logf("RUNTIME_STEP_COUNT scenario=%s segments=%d steps=%d budget=128 steps_per_segment=%.2f",
				tc.name, segments, delta, float64(delta)/float64(segments))
			if delta > 128 {
				t.Fatalf("scenario %s: total runtime steps=%d exceeds budget 128 for %d segments", tc.name, delta, segments)
			}
			if delta != 2*uint64(segments) {
				t.Fatalf("scenario %s: steps=%d want exactly 2 constant steps per segment (%d)", tc.name, delta, 2*segments)
			}
		})
	}
}

// TestCriticalStepConstantAcrossBatchSizes proves the per-segment meter is a
// fixed constant independent of batch size or accumulated history.
func TestCriticalStepConstantAcrossBatchSizes(t *testing.T) {
	for _, n := range []int{1, 2, 64, 256, 1024} {
		r := NewCriticalHitEntropy(CritConfig{
			BaseRatePercent: 100, MaxBaseRatePercent: 100, EntropyStep: 5, MaxEntropy: 30,
			PityCount: 3, CritBonusPercent: 50, CritBonusCapPercent: 100, MaxCritSegmentsPerSkill: 1 << 20,
		})
		if err := r.RegisterAttacker("hero"); err != nil {
			t.Fatal(err)
		}
		if err := r.RegisterTarget("dummy", false); err != nil {
			t.Fatal(err)
		}
		before := r.StepTraceCount()
		for seq := 1; seq <= n; seq++ {
			if _, err := r.Strike(CritHit{
				Attacker: "hero", Target: "dummy", Skill: "cut",
				HitSeq: seq, BaseDamage: 100,
			}); err != nil {
				t.Fatalf("batch n=%d segment %d: %v", n, seq, err)
			}
		}
		delta := r.StepTraceCount() - before
		t.Logf("CRITICAL_SCALE n=%d steps=%d perEvent=2", n, delta)
		if delta != uint64(2*n) {
			t.Fatalf("n=%d steps=%d want %d (constant 2 steps/segment)", n, delta, 2*n)
		}
	}
}

// TestCriticalStepReplaysAndRejectionsAreFree pins the metering contract for
// non-new segments: duplicates and rejected requests add zero steps.
func TestCriticalStepReplaysAndRejectionsAreFree(t *testing.T) {
	r := NewCriticalHitEntropy(CritConfig{
		BaseRatePercent: 0, MaxBaseRatePercent: 100, EntropyStep: 0, MaxEntropy: 0,
		PityCount: 100, CritBonusPercent: 50, CritBonusCapPercent: 100, MaxCritSegmentsPerSkill: 10,
	})
	if err := r.RegisterAttacker("hero"); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterTarget("dummy", false); err != nil {
		t.Fatal(err)
	}
	hit := CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 10}
	if _, err := r.Strike(hit); err != nil {
		t.Fatal(err)
	}
	stepsAfterFirst := r.StepTraceCount()
	if stepsAfterFirst != 2 {
		t.Fatalf("first segment steps=%d want 2", stepsAfterFirst)
	}
	for range 5 {
		if _, err := r.Strike(hit); err != nil {
			t.Fatalf("replay: %v", err)
		}
	}
	if _, err := r.Strike(CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 0, BaseDamage: 10}); err == nil {
		t.Fatal("zero sequence must be rejected")
	}
	if _, err := r.Strike(CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 10}); err != nil {
		t.Fatalf("seq1 replay must be idempotent cache hit, got %v", err)
	}
	if got := r.StepTraceCount(); got != 2 {
		t.Fatalf("replays/rejections moved meter to %d want 2", got)
	}
	if stats := r.Stats(); stats.Strikes != 1 || stats.Duplicates != 6 || stats.Rejected != 1 {
		t.Fatalf("stats=%+v want Strikes=1 Duplicates=6 Rejected=1", stats)
	}
}

// TestCriticalStepTraceIsCumulativeAcrossSkills checks the meter spans
// skill switches and EndSkill calls without resetting.
func TestCriticalStepTraceIsCumulativeAcrossSkills(t *testing.T) {
	r := NewCriticalHitEntropy(CritConfig{100, 100, 5, 30, 3, 50, 100, 10})
	_ = r.RegisterAttacker("hero")
	_ = r.RegisterTarget("dummy", false)
	for _, skill := range []string{"cut", "kick", "spin"} {
		for seq := 1; seq <= 4; seq++ {
			if _, err := r.Strike(CritHit{
				Attacker: "hero", Target: "dummy", Skill: skill, HitSeq: seq, BaseDamage: 100,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.EndSkill("hero", skill); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.StepTraceCount(); got != 2*12 {
		t.Fatalf("cumulative steps=%d want %d across 12 segments", got, 2*12)
	}
	t.Logf("CRITICAL_CUMULATIVE skills=3 segments=12 steps=%d", r.StepTraceCount())
}

// TestCriticalStepImmuneSegmentsStillMetered pins the mutual constraint:
// immunity only zeroes bonus damage; an immune segment still runs the full
// deterministic derivation and commit, advances entropy/pity and costs the
// same two constant steps. Skipping immune state advancement to save steps
// is explicitly forbidden.
func TestCriticalStepImmuneSegmentsStillMetered(t *testing.T) {
	r := NewCriticalHitEntropy(CritConfig{
		BaseRatePercent: 0, MaxBaseRatePercent: 100, EntropyStep: 0, MaxEntropy: 0,
		PityCount: 100, CritBonusPercent: 50, CritBonusCapPercent: 100, MaxCritSegmentsPerSkill: 10,
	})
	if err := r.RegisterAttacker("hero"); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterTarget("warden", true); err != nil {
		t.Fatal(err)
	}
	const segments = 64
	before := r.StepTraceCount()
	for seq := 1; seq <= segments; seq++ {
		result, err := r.Strike(CritHit{
			Attacker: "hero", Target: "warden", Skill: "cut", HitSeq: seq, BaseDamage: 100,
		})
		if err != nil {
			t.Fatalf("immune segment %d: %v", seq, err)
		}
		if !result.Immune || result.Bonus != 0 {
			t.Fatalf("immune segment %d = %+v, want Immune with zero bonus", seq, result)
		}
	}
	delta := r.StepTraceCount() - before
	stats := r.Stats()
	t.Logf("RUNTIME_STEP_COUNT scenario=all-immune segments=%d steps=%d immune=%d nonCrits=%d entropy=%d pity=%d",
		segments, delta, stats.Immune, stats.NonCrits, mustEntropy(t, r, "hero"), mustPity(t, r, "hero"))
	if delta != 2*uint64(segments) {
		t.Fatalf("immune segments metered %d steps want %d (immune must not skip phases)", delta, 2*segments)
	}
	if stats.Immune != segments || stats.Strikes != segments || stats.NonCrits != segments {
		t.Fatalf("immune stats=%+v want Immune=Strikes=NonCrits=%d", stats, segments)
	}
	if pity, _ := r.PityOf("hero"); pity != segments {
		t.Fatalf("immune pity=%d want %d (state must advance)", pity, segments)
	}
	if entropy, _ := r.EntropyOf("hero"); entropy != 0 {
		t.Fatalf("immune entropy=%d want 0 with zero entropy step", entropy)
	}
}

func mustEntropy(t *testing.T, r *CriticalHitEntropy, id string) int {
	t.Helper()
	value, err := r.EntropyOf(id)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func mustPity(t *testing.T, r *CriticalHitEntropy, id string) int {
	t.Helper()
	value, err := r.PityOf(id)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
