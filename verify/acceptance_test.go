package verify

import (
	"errors"
	"math/rand"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-dev-19"
)

// TestDifferentialSampling drives the real resolver and the independent
// stepwise oracle through the full 19-profile matrix with several deterministic
// adversarial scripts and requires exact agreement at every operation:
// error class, full CritResult, entropy/pity getters, all 8 stats counters
// and the runtime step meter.
func TestDifferentialSampling(t *testing.T) {
	seeds := []int64{101, 202, 303}
	report := RunMatrix(Profiles(), seeds, 2500)
	t.Logf("DIFFERENTIAL_SAMPLING scripts=%d events=%d ops=%d mismatches=%d",
		report.Scripts, report.Events, report.Ops, report.Mismatches)
	for _, row := range report.Rows {
		if row.Mismatches != 0 {
			t.Errorf("row %s seed=%d ops=%d mismatches=%d", row.Profile, row.Seed, row.Ops, row.Mismatches)
		}
	}
	if report.Mismatches != 0 && report.First != nil {
		m := report.First
		t.Fatalf("first mismatch at op %d kind=%s field=%s\nOP=%+v\nREAL=%s\nORACLE=%s\nREAL_REC=%+v\nORACLE_REC=%+v",
			m.Index, m.Op.Kind, m.Field, m.Op, m.Real, m.Oracle, m.RealRecord, m.OracleRecord)
	}
	if report.Mismatches != 0 {
		t.Fatalf("differential deviations: %d", report.Mismatches)
	}
}

// TestDifferentialLargeScript is a single long rich script on the official
// default configuration, covering deep history, replay storms and churn.
func TestDifferentialLargeScript(t *testing.T) {
	ops := GenerateScript(74345001, 20000)
	report := RunDiff(DefaultConfig(), ops)
	t.Logf("DIFFERENTIAL_LARGE ops=%d mismatches=%d", report.Ops, report.Mismatches)
	if report.Mismatches != 0 {
		if report.First != nil {
			m := report.First
			t.Fatalf("mismatch op %d: %s real=%q oracle=%q op=%+v", m.Index, m.Field, m.Real, m.Oracle, m.Op)
		}
		t.Fatalf("large script mismatches=%d", report.Mismatches)
	}
}

// TestStepBudget64 is Goal 1 at the verify layer: six scenarios x 64
// segments read the production runtime meter and must total exactly 128.
func TestStepBudget64(t *testing.T) {
	rows := StepBudgetScenarios()
	for _, row := range rows {
		t.Logf("RUNTIME_STEP_COUNT scenario=%s segments=%d steps=%d budget=%d steps_per_segment=%.2f withinBudget=%v exact2x=%v",
			row.Name, row.Segments, row.Steps, row.Budget, row.PerSegment, row.WithinBudget, row.ConstantTwo)
		if !row.WithinBudget {
			t.Errorf("scenario %s: steps=%d exceeds budget %d", row.Name, row.Steps, row.Budget)
		}
		if !row.ConstantTwo {
			t.Errorf("scenario %s: steps=%d want exactly 2*%d=128", row.Name, row.Steps, row.Segments*2)
		}
	}
}

// TestStepConstantAcrossBatchSizes proves constant per-segment metering.
func TestStepConstantAcrossBatchSizes(t *testing.T) {
	for _, result := range StepScaling([]int{1, 2, 64, 256, 1024}) {
		t.Logf("STEP_SCALE n=%d steps=%d exact2x=%v", result.N, result.Steps, result.Exact)
		if !result.Exact {
			t.Fatalf("n=%d steps=%d want %d", result.N, result.Steps, 2*result.N)
		}
	}
}

// TestForcedAccuracyMatrix is Goal 2's 100% forced-crit gate with an
// independent inline stepwise recomputation of pity and entropy.
func TestForcedAccuracyMatrix(t *testing.T) {
	report := RunForcedMatrix(32000)
	t.Logf("FORCED_MATRIX cases=%d levels=%d forcedObserved=%d predictions=%d correct=%d stateErrors=%d impossibleForced=%d forcedAccuracy=%.4f predictionAccuracy=%.4f",
		report.Cases, report.PityLevels, report.ForcedObserved, report.ForcedPredictions,
		report.ForcedCorrect, report.StateErrors, report.ImpossibleForced,
		report.ForcedAccuracy, report.PredictionAccuracy)
	if !report.OK {
		t.Fatalf("forced matrix gate failed: %+v", report)
	}
	if report.ForcedAccuracy != 1 || report.PredictionAccuracy != 1 {
		t.Fatalf("accuracy not 1.0: forced=%.4f prediction=%.4f", report.ForcedAccuracy, report.PredictionAccuracy)
	}
}

// TestCapReconciliation64 verifies the per-skill segment ceiling and the
// damage/bonus accounting the task says must reconcile.
func TestCapReconciliation64(t *testing.T) {
	report := RunCapReconcile64()
	t.Logf("CAP_RECONCILE segments=%d cap=%d endSkill=%d damage=%d bonus=%d wantDamage=%d firstTenOK=%v tailCappedOK=%v allCrit=%v ok=%v",
		report.Segments, report.Cap, report.EndSkillCount, report.TotalDamage, report.TotalBonus,
		report.WantDamage, report.FirstTenOK, report.TailCappedOK, report.AllCrit, report.OK)
	if !report.OK {
		t.Fatalf("cap reconciliation failed: %+v", report)
	}
}

// TestRollSampling checks the deterministic stream range, stability,
// oracle agreement and bucket uniformity over 100k identities.
func TestRollSampling(t *testing.T) {
	report := RunRollSampling(100000)
	t.Logf("ROLL_SAMPLING samples=%d minBucket=%d maxBucket=%d outOfRange=%d unstable=%d oracleMismatch=%d uniformOK=%v oracleMatch=%v",
		report.Samples, report.MinBucket, report.MaxBucket, report.OutOfRange, report.Unstable,
		report.OracleMismatch, report.UniformOK, report.MatchesOracle)
	if !report.UniformOK || !report.MatchesOracle {
		t.Fatalf("roll sampling gate failed: %+v", report)
	}
	if report.Samples == 100000 && (report.MinBucket < 800 || report.MaxBucket > 1200) {
		t.Fatalf("100k bucket spread too wide: min=%d max=%d want within [800,1200]", report.MinBucket, report.MaxBucket)
	}
}

// TestImmuneTargetStillAdvancesState reproduces the immune defect: immunity
// must zero the bonus damage only; entropy/pity transitions still run.
func TestImmuneTargetStillAdvancesState(t *testing.T) {
	r := impl.NewCriticalHitEntropy(DefaultConfig())
	if err := r.RegisterAttacker("hero"); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterTarget("ghost", true); err != nil {
		t.Fatal(err)
	}

	first, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "ghost", Skill: "cut", HitSeq: 1, BaseDamage: 100})
	if err != nil {
		t.Fatal(err)
	}
	if first.Crit || !first.Immune || first.Bonus != 0 || first.Damage != 100 {
		t.Fatalf("immune normal segment = %+v, want non-crit no-bonus damage 100", first)
	}
	if first.Entropy != 5 || first.Pity != 1 {
		t.Fatalf("immune segment state = entropy %d pity %d, want 5/1 (state must advance)", first.Entropy, first.Pity)
	}
	if stats := r.Stats(); stats.Immune != 1 || stats.NonCrits != 1 || stats.Strikes != 1 {
		t.Fatalf("stats after immune normal = %+v", stats)
	}

	if err := r.SetTargetImmune("ghost", false); err != nil {
		t.Fatal(err)
	}
	second, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "ghost", Skill: "cut", HitSeq: 2, BaseDamage: 100})
	if err != nil || second.Entropy != 10 || second.Pity != 2 {
		t.Fatalf("segment2 = %+v err=%v, want entropy10 pity2", second, err)
	}
	third, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "ghost", Skill: "cut", HitSeq: 3, BaseDamage: 100})
	if err != nil || third.Entropy != 15 || third.Pity != 3 {
		t.Fatalf("segment3 = %+v err=%v, want entropy15 pity3", third, err)
	}
	fourth, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "ghost", Skill: "cut", HitSeq: 4, BaseDamage: 100})
	if err != nil {
		t.Fatal(err)
	}
	if !fourth.Forced || !fourth.Crit || fourth.Bonus != 50 || fourth.Damage != 150 || fourth.Entropy != 0 || fourth.Pity != 0 {
		t.Fatalf("threshold segment = %+v, want forced crit 50 bonus and reset counters", fourth)
	}

	// A forced crit landing on an immune target still resolves as a crit and
	// resets entropy/pity, but pays no bonus.
	immuneCfg := Cfg(0, 100, 0, 0, 1, 50, 100, 10)
	r2 := impl.NewCriticalHitEntropy(immuneCfg)
	_ = r2.RegisterAttacker("hero")
	_ = r2.RegisterTarget("ghost", true)
	if _, err := r2.Strike(impl.CritHit{Attacker: "hero", Target: "ghost", Skill: "cut", HitSeq: 1, BaseDamage: 100}); err != nil {
		t.Fatal(err)
	}
	forcedImmune, err := r2.Strike(impl.CritHit{Attacker: "hero", Target: "ghost", Skill: "cut", HitSeq: 2, BaseDamage: 100})
	if err != nil {
		t.Fatal(err)
	}
	if !forcedImmune.Forced || !forcedImmune.Crit || !forcedImmune.Immune || forcedImmune.Bonus != 0 || forcedImmune.Damage != 100 {
		t.Fatalf("forced immune crit = %+v, want crit/forced/immune with zero bonus", forcedImmune)
	}
	if forcedImmune.Entropy != 0 || forcedImmune.Pity != 0 {
		t.Fatalf("forced immune state = entropy %d pity %d, want reset", forcedImmune.Entropy, forcedImmune.Pity)
	}
	if stats := r2.Stats(); stats.Crits != 1 || stats.Forced != 1 || stats.Immune != 2 {
		t.Fatalf("immune forced stats = %+v", stats)
	}
}

// TestSkillSwitchCarriesPityAndEntropy reproduces the cross-skill
// carry-over defect: counters live on the attacker and survive EndSkill and
// skill switches; only the per-skill cursor/budget/cache reset.
func TestSkillSwitchCarriesPityAndEntropy(t *testing.T) {
	cfg := Cfg(0, 100, 0, 0, 2, 50, 100, 10)
	r := impl.NewCriticalHitEntropy(cfg)
	_ = r.RegisterAttacker("hero")
	_ = r.RegisterTarget("dummy", false)

	cut1, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 100})
	if err != nil || cut1.Crit || cut1.Pity != 1 {
		t.Fatalf("cut seq1 = %+v err=%v want normal pity1", cut1, err)
	}
	cut2, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 2, BaseDamage: 100})
	if err != nil || cut2.Crit || cut2.Pity != 2 {
		t.Fatalf("cut seq2 = %+v err=%v want normal pity2", cut2, err)
	}
	count, err := r.EndSkill("hero", "cut")
	if err != nil || count != 0 {
		t.Fatalf("EndSkill cut count=%d err=%v want 0 (no crit admitted)", count, err)
	}

	kick1, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "kick", HitSeq: 1, BaseDamage: 100})
	if err != nil {
		t.Fatal(err)
	}
	if !kick1.Forced || !kick1.Crit || kick1.Pity != 0 || kick1.Entropy != 0 {
		t.Fatalf("kick seq1 after switch = %+v, want forced crit from carried pity 2", kick1)
	}
	count, err = r.EndSkill("hero", "kick")
	if err != nil || count != 1 {
		t.Fatalf("EndSkill kick count=%d err=%v want 1", count, err)
	}

	// Build one more pity on kick's successor skill after closing it; the
	// threshold must still be honored across the next switch.
	blast1, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "blast", HitSeq: 1, BaseDamage: 100})
	if err != nil || blast1.Crit || blast1.Pity != 1 {
		t.Fatalf("blast seq1 = %+v err=%v want normal pity1 after reset", blast1, err)
	}
	blast2, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "blast", HitSeq: 2, BaseDamage: 100})
	if err != nil || blast2.Crit || blast2.Forced || blast2.Pity != 2 {
		t.Fatalf("blast seq2 = %+v err=%v want normal raising pity to 2", blast2, err)
	}
	blast3, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "blast", HitSeq: 3, BaseDamage: 100})
	if err != nil || !blast3.Forced || !blast3.Crit {
		t.Fatalf("blast seq3 = %+v err=%v want forced at carried threshold", blast3, err)
	}
	if pity, _ := r.PityOf("hero"); pity != 0 {
		t.Fatalf("pity after forced = %d want 0", pity)
	}
}

// TestDuplicateSubmissionIsIdempotent reproduces the re-roll defect: the
// same identity replay returns the cached result, counts a duplicate and
// adds zero runtime steps or state progression.
func TestDuplicateSubmissionIsIdempotent(t *testing.T) {
	r := impl.NewCriticalHitEntropy(Cfg(100, 100, 5, 30, 3, 50, 100, 10))
	_ = r.RegisterAttacker("hero")
	_ = r.RegisterTarget("dummy", false)
	hit := impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 7, BaseDamage: 100}

	before := r.StepTraceCount()
	first, err := r.Strike(hit)
	if err != nil {
		t.Fatal(err)
	}
	afterFirst := r.StepTraceCount()
	if afterFirst-before != 2 {
		t.Fatalf("first strike steps delta=%d want 2", afterFirst-before)
	}
	second, err := r.Strike(hit)
	if err != nil {
		t.Fatal(err)
	}
	third, err := r.Strike(hit)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(second, first) || !reflect.DeepEqual(third, first) {
		t.Fatalf("replays diverged from cached result:\nfirst=%+v\nsecond=%+v\nthird=%+v", first, second, third)
	}
	if r.StepTraceCount() != afterFirst {
		t.Fatalf("replays added steps: now=%d afterFirst=%d", r.StepTraceCount(), afterFirst)
	}
	stats := r.Stats()
	if stats.Strikes != 1 || stats.Duplicates != 2 || stats.Rejected != 0 {
		t.Fatalf("stats after replay storm = %+v want Strikes=1 Duplicates=2", stats)
	}
	if pity, _ := r.PityOf("hero"); pity != first.Pity {
		t.Fatalf("pity changed by replay: %d vs cached %d", pity, first.Pity)
	}

	// A replay after newer segments still returns the original cached
	// outcome rather than a freshly derived one.
	later, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 8, BaseDamage: 100})
	if err != nil {
		t.Fatal(err)
	}
	replayOld, err := r.Strike(hit)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(replayOld, first) {
		t.Fatalf("old replay = %+v want cached %+v (later segment was %+v)", replayOld, first, later)
	}
}

// TestEndSkillReopensSequenceAndBudgetWindow verifies that closing a skill
// deletes its session: the same sequence number and segment budget start
// fresh, while attacker counters remain.
func TestEndSkillReopensSequenceAndBudgetWindow(t *testing.T) {
	r := impl.NewCriticalHitEntropy(Cfg(100, 100, 5, 30, 3, 50, 100, 1))
	_ = r.RegisterAttacker("hero")
	_ = r.RegisterTarget("dummy", false)
	first, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 100})
	if err != nil || first.Bonus != 50 || first.Capped {
		t.Fatalf("first segment = %+v err=%v want admitted bonus 50", first, err)
	}
	// Second segment in the same window is past cap=1: crit but capped.
	capped, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 2, BaseDamage: 100})
	if err != nil || !capped.Capped || capped.Bonus != 0 {
		t.Fatalf("second segment = %+v err=%v want capped zero bonus", capped, err)
	}
	count, err := r.EndSkill("hero", "cut")
	if err != nil || count != 1 {
		t.Fatalf("EndSkill count=%d err=%v want 1 admitted", count, err)
	}
	// Fresh session: seq 1 again and budget reset to one admitted segment.
	reopened, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 100})
	if err != nil {
		t.Fatalf("seq1 after EndSkill rejected: %v", err)
	}
	if reopened.Capped || reopened.Bonus != 50 || reopened.Damage != 150 {
		t.Fatalf("reopened first segment = %+v want fresh budget bonus 50", reopened)
	}
	if stats := r.Stats(); stats.Skills != 1 || stats.Strikes != 3 {
		t.Fatalf("stats = %+v want Skills=1 Strikes=3", stats)
	}
}

// TestRollValueIsPureAndStable pins the public deterministic roll hook.
func TestRollValueIsPureAndStable(t *testing.T) {
	r := impl.NewCriticalHitEntropy(DefaultConfig())
	hit := impl.CritHit{Attacker: "a", Target: "b", Skill: "c", HitSeq: 42, BaseDamage: 1}
	first, err := r.RollValue(hit)
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		again, err := r.RollValue(hit)
		if err != nil || again != first {
			t.Fatalf("roll unstable: first=%d again=%d err=%v", first, again, err)
		}
	}
	if first < 0 || first > 99 {
		t.Fatalf("roll out of range: %d", first)
	}
	if _, err := r.RollValue(impl.CritHit{Attacker: "", Target: "b", Skill: "c", HitSeq: 1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank identity roll error = %v want ErrInvalidRequest", err)
	}
	// RollValue must not advance any meter or state.
	if r.StepTraceCount() != 0 {
		t.Fatalf("RollValue advanced steps to %d", r.StepTraceCount())
	}
}

// TestRandomizedForcedInterleaving cross-checks a random mixed sequence
// against the oracle with explicit forced accounting at every step.
func TestRandomizedForcedInterleaving(t *testing.T) {
	rng := rand.New(rand.NewSource(7434519))
	for scenario := 0; scenario < 24; scenario++ {
		pityCount := 1 + rng.Intn(8)
		cfg := Cfg(rng.Intn(101), 100, rng.Intn(6), rng.Intn(40), pityCount, 50, 100, 1+rng.Intn(12))
		ops := GenerateScript(int64(9000+scenario), 800)
		report := RunDiff(cfg, ops)
		if report.Mismatches != 0 {
			if report.First != nil {
				m := report.First
				t.Fatalf("scenario %d cfg=%+v op %d mismatch %s: real=%s oracle=%s", scenario, cfg, m.Index, m.Field, m.Real, m.Oracle)
			}
			t.Fatalf("scenario %d mismatches=%d", scenario, report.Mismatches)
		}
	}
}
