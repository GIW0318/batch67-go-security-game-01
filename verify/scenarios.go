package verify

import (
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-dev-19"
)

// StepBudgetRow is one 64-segment runtime step measurement.
type StepBudgetRow struct {
	Name         string
	Segments     int
	Steps        uint64
	Budget       uint64
	PerSegment   float64
	WithinBudget bool
	ConstantTwo  bool
}

// StepBudgetScenarios runs six configuration scenarios, each driving exactly
// 64 accepted segments through the real resolver and reading the runtime
// StepTraceCount meter. The gate requires delta <= 128 and exactly 2 per
// segment (one roll/derivation phase plus one commit phase).
func StepBudgetScenarios() []StepBudgetRow {
	scenarios := []struct {
		name string
		cfg  impl.CritConfig
	}{
		{"default", DefaultConfig()},
		{"all-crit-cap10", Cfg(100, 100, 5, 30, 3, 50, 100, 10)},
		{"pity-only-p2", Cfg(0, 100, 0, 0, 2, 50, 100, 10)},
		{"tight-cap1", Cfg(100, 100, 5, 30, 3, 50, 100, 1)},
		{"edge-negative", Cfg(-5, -9, -3, -7, -2, -11, -13, -1)},
		{"zero-config", Cfg(0, 0, 0, 0, 0, 0, 0, 0)},
	}
	rows := make([]StepBudgetRow, 0, len(scenarios))
	for _, scenario := range scenarios {
		resolver := impl.NewCriticalHitEntropy(scenario.cfg)
		if err := resolver.RegisterAttacker("hero"); err != nil {
			panic(fmt.Sprintf("register hero: %v", err))
		}
		if err := resolver.RegisterTarget("dummy", false); err != nil {
			panic(fmt.Sprintf("register dummy: %v", err))
		}
		before := resolver.StepTraceCount()
		for seq := 1; seq <= 64; seq++ {
			if _, err := resolver.Strike(impl.CritHit{
				Attacker: "hero", Target: "dummy", Skill: "cut",
				HitSeq: seq, BaseDamage: 100,
			}); err != nil {
				panic(fmt.Sprintf("%s segment %d: %v", scenario.name, seq, err))
			}
		}
		delta := resolver.StepTraceCount() - before
		row := StepBudgetRow{
			Name:         scenario.name,
			Segments:     64,
			Steps:        delta,
			Budget:       128,
			PerSegment:   float64(delta) / 64,
			WithinBudget: delta <= 128,
			ConstantTwo:  delta == 128,
		}
		rows = append(rows, row)
	}
	return rows
}

// StepScalingResult measures steps for one batch size n.
type StepScalingResult struct {
	N     int
	Steps uint64
	Exact bool
}

// StepScaling measures the meter across batch sizes to prove the per-segment
// cost is a constant independent of history size.
func StepScaling(sizes []int) []StepScalingResult {
	results := make([]StepScalingResult, 0, len(sizes))
	for _, n := range sizes {
		resolver := impl.NewCriticalHitEntropy(Cfg(100, 100, 5, 30, 3, 50, 100, 1<<20))
		_ = resolver.RegisterAttacker("hero")
		_ = resolver.RegisterTarget("dummy", false)
		before := resolver.StepTraceCount()
		for seq := 1; seq <= n; seq++ {
			if _, err := resolver.Strike(impl.CritHit{
				Attacker: "hero", Target: "dummy", Skill: "cut",
				HitSeq: seq, BaseDamage: 100,
			}); err != nil {
				panic(fmt.Sprintf("scale n=%d seq=%d: %v", n, seq, err))
			}
		}
		delta := resolver.StepTraceCount() - before
		results = append(results, StepScalingResult{N: n, Steps: delta, Exact: delta == uint64(2*n)})
	}
	return results
}

// ForcedMatrixReport is the isolated pity-threshold accuracy measurement.
type ForcedMatrixReport struct {
	Cases              int
	PityLevels         int
	ForcedObserved     int
	ForcedPredictions  int
	ForcedCorrect      int
	PredictionCorrect  int
	StateErrors        int
	ImpossibleForced   int
	ForcedAccuracy     float64
	PredictionAccuracy float64
	OK                 bool
}

// RunForcedMatrix isolates the pity mechanism: BaseRate/EntropyStep/
// MaxEntropy are zero so crits can only come from the pity threshold. For
// every PityCount level 1..8 it drives perLevel monotonic segments through
// the real resolver while an independent inline tracker recomputes the
// entering pity, the forced predicate and the post-event counters step by
// step. Every forced judgment must be exactly the threshold moment and the
// counters must match with zero deviation.
func RunForcedMatrix(totalCases int) ForcedMatrixReport {
	const levels = 8
	perLevel := totalCases / levels
	if perLevel < 1 {
		perLevel = 1
	}
	report := ForcedMatrixReport{PityLevels: levels}
	for pityCount := 1; pityCount <= levels; pityCount++ {
		cfg := Cfg(0, 100, 0, 0, pityCount, 50, 100, 1<<20)
		resolver := impl.NewCriticalHitEntropy(cfg)
		attackerID := fmt.Sprintf("pity-%d", pityCount)
		if err := resolver.RegisterAttacker(attackerID); err != nil {
			panic(err)
		}
		if err := resolver.RegisterTarget("dummy", false); err != nil {
			panic(err)
		}
		wantPity := 0
		wantEntropy := 0
		for seq := 1; seq <= perLevel; seq++ {
			wantForced := wantPity >= pityCount
			result, err := resolver.Strike(impl.CritHit{
				Attacker: attackerID, Target: "dummy", Skill: "cycle",
				HitSeq: seq, BaseDamage: 100,
			})
			if err != nil {
				panic(fmt.Sprintf("pity matrix p=%d seq=%d: %v", pityCount, seq, err))
			}
			report.Cases++
			if wantForced {
				report.ForcedPredictions++
			}
			if result.Forced {
				report.ForcedObserved++
			}
			if result.Forced == wantForced {
				report.PredictionCorrect++
				if result.Forced {
					report.ForcedCorrect++
				}
			}
			if result.Forced && !result.Crit {
				report.ImpossibleForced++
			}
			wantCrit := wantForced
			if result.Crit != wantCrit || result.Entropy != wantEntropy || result.Pity != wantPityAfter(wantPity, result.Crit) {
				report.StateErrors++
			}
			if result.Crit {
				wantPity = 0
				wantEntropy = 0
			} else {
				wantPity++
				wantEntropy = 0
			}
			if got, _ := resolver.PityOf(attackerID); got != wantPity {
				report.StateErrors++
			}
			if got, _ := resolver.EntropyOf(attackerID); got != wantEntropy {
				report.StateErrors++
			}
		}
	}
	if report.ForcedObserved > 0 {
		report.ForcedAccuracy = float64(report.ForcedCorrect) / float64(report.ForcedObserved)
	}
	report.PredictionAccuracy = float64(report.PredictionCorrect) / float64(report.Cases)
	report.OK = report.StateErrors == 0 && report.ImpossibleForced == 0 &&
		report.ForcedCorrect == report.ForcedObserved &&
		report.PredictionCorrect == report.Cases
	return report
}

func wantPityAfter(before int, crit bool) int {
	if crit {
		return 0
	}
	return before + 1
}

// CapReconcileReport reconciles 64 segments against the per-skill bonus
// budget and the damage totals.
type CapReconcileReport struct {
	Segments      int
	Cap           int
	EndSkillCount int
	TotalDamage   int
	TotalBonus    int
	WantDamage    int
	FirstTenOK    bool
	TailCappedOK  bool
	AllCrit       bool
	OK            bool
}

// RunCapReconcile64 drives the canonical cap scenario: BaseRate 100 makes
// every segment a crit; the first MaxCritSegmentsPerSkill=10 segments earn
// a 50% bonus on BaseDamage=100 (50 each, damage 150); the remaining 54 are
// judged crits but Capped with zero bonus (damage 100). EndSkill must report
// exactly 10 admitted segments and totals must reconcile to damage 6900 /
// bonus 500.
func RunCapReconcile64() CapReconcileReport {
	const segments = 64
	const capSegments = 10
	resolver := impl.NewCriticalHitEntropy(Cfg(100, 100, 5, 30, 3, 50, 100, capSegments))
	_ = resolver.RegisterAttacker("hero")
	_ = resolver.RegisterTarget("dummy", false)
	report := CapReconcileReport{Segments: segments, Cap: capSegments, WantDamage: 6900}
	firstTenOK, tailCappedOK, allCrit := true, true, true
	for seq := 1; seq <= segments; seq++ {
		result, err := resolver.Strike(impl.CritHit{
			Attacker: "hero", Target: "dummy", Skill: "cut",
			HitSeq: seq, BaseDamage: 100,
		})
		if err != nil {
			panic(err)
		}
		report.TotalDamage += result.Damage
		report.TotalBonus += result.Bonus
		if !result.Crit {
			allCrit = false
		}
		if seq <= capSegments {
			if result.Capped || result.Bonus != 50 || result.Damage != 150 {
				firstTenOK = false
			}
		} else if !result.Capped || result.Bonus != 0 || result.Damage != 100 {
			tailCappedOK = false
		}
	}
	count, err := resolver.EndSkill("hero", "cut")
	if err != nil {
		panic(err)
	}
	report.EndSkillCount = count
	report.FirstTenOK = firstTenOK
	report.TailCappedOK = tailCappedOK
	report.AllCrit = allCrit
	report.OK = count == capSegments && report.TotalDamage == 6900 && report.TotalBonus == 500 &&
		firstTenOK && tailCappedOK && allCrit
	return report
}

// RollSamplingReport characterizes the deterministic roll stream.
type RollSamplingReport struct {
	Samples        int
	Buckets        [100]int
	MinBucket      int
	MaxBucket      int
	OutOfRange     int
	Unstable       int
	OracleMismatch int
	UniformOK      bool
	MatchesOracle  bool
}

// RunRollSampling draws samples distinct identities through the public
// RollValue hook, checks range/stability and cross-checks every value
// against the independent OracleRoll derivation, then applies a wide
// six-sigma-per-bucket uniform bound scaled to the sample count (for 100k
// samples the expected bucket count is 1000 and archived runs observed
// 921..1062).
func RunRollSampling(samples int) RollSamplingReport {
	resolver := impl.NewCriticalHitEntropy(DefaultConfig())
	report := RollSamplingReport{Samples: samples, MinBucket: samples + 1, MaxBucket: 0}
	for index := 0; index < samples; index++ {
		hit := impl.CritHit{
			Attacker: "roll-hero", Target: "roll-dummy", Skill: "roll-cut",
			HitSeq: index + 1, BaseDamage: 1,
		}
		value, err := resolver.RollValue(hit)
		if err != nil {
			panic(err)
		}
		if value < 0 || value >= 100 {
			report.OutOfRange++
			continue
		}
		again, err := resolver.RollValue(hit)
		if err != nil || again != value {
			report.Unstable++
		}
		if OracleRoll(hit) != value {
			report.OracleMismatch++
		}
		report.Buckets[value]++
	}
	for _, count := range report.Buckets {
		if count < report.MinBucket {
			report.MinBucket = count
		}
		if count > report.MaxBucket {
			report.MaxBucket = count
		}
	}
	report.MatchesOracle = report.OracleMismatch == 0
	expectedPerBucket := float64(samples) / 100.0
	sigma := math.Sqrt(expectedPerBucket)
	lowerBound := int(expectedPerBucket - 6*sigma)
	upperBound := int(expectedPerBucket + 6*sigma + 1)
	if lowerBound < 0 {
		lowerBound = 0
	}
	report.UniformOK = report.OutOfRange == 0 && report.Unstable == 0 &&
		report.MinBucket >= lowerBound && report.MaxBucket <= upperBound
	return report
}

// SoakReport summarizes a timed concurrent stability run.
type SoakReport struct {
	Duration         time.Duration
	Workers          int
	Operations       int64
	Panics           int64
	UnexpectedErrs   int64
	OrderErrs        int64
	DuplicateHits    int64
	Toggles          int64
	EndSkills        int64
	GoroutinesBefore int
	GoroutinesAfter  int
	HeapAllocAfterMB float64
	NoDeadlock       bool
}

// RunSoak hammers the real resolver with worker-private monotonic strike
// streams, a shared replay storm over pre-resolved hits, concurrent immunity
// toggles and EndSkill churn. Every panic is recovered and counted; worker
// shutdown is bounded by a watchdog so a mutex deadlock is reported rather
// than hanging the harness.
func RunSoak(duration time.Duration, workers int) SoakReport {
	cfg := Cfg(37, 62, 1, 3, 3, 121, 57, 2)
	resolver := impl.NewCriticalHitEntropy(cfg)
	for worker := 0; worker < workers; worker++ {
		if err := resolver.RegisterAttacker(fmt.Sprintf("worker-%02d", worker)); err != nil {
			panic(err)
		}
	}
	if err := resolver.RegisterAttacker("shared"); err != nil {
		panic(err)
	}
	if err := resolver.RegisterTarget("dummy", false); err != nil {
		panic(err)
	}
	if err := resolver.RegisterTarget("warden", true); err != nil {
		panic(err)
	}
	// Pre-resolve eight shared segments so the replay storm always hits the
	// idempotent cache path instead of racing sequence cursors.
	for seq := 1; seq <= 8; seq++ {
		if _, err := resolver.Strike(impl.CritHit{
			Attacker: "shared", Target: "dummy", Skill: "cut",
			HitSeq: seq, BaseDamage: 100,
		}); err != nil {
			panic(err)
		}
	}

	report := SoakReport{Duration: duration, Workers: workers, GoroutinesBefore: runtime.NumGoroutine()}
	deadline := time.Now().Add(duration)
	var stop atomic.Bool
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&report.Panics, 1)
					fmt.Printf("SOAK PANIC worker=%d: %v\n", workerID, recovered)
				}
			}()
			rng := rand.New(rand.NewSource(int64(workerID*1009 + 7)))
			attackerID := fmt.Sprintf("worker-%02d", workerID)
			seq := 0
			for !stop.Load() && time.Now().Before(deadline) {
				atomic.AddInt64(&report.Operations, 1)
				switch rng.Intn(100) {
				case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9:
					seq++
					target := "dummy"
					if rng.Intn(2) == 0 {
						target = "warden"
					}
					_, err := resolver.Strike(impl.CritHit{
						Attacker: attackerID, Target: target, Skill: "cut",
						HitSeq: seq, BaseDamage: 1 + rng.Intn(500),
					})
					if err != nil {
						switch {
						case isSentinel(err, impl.ErrHitOrder):
							atomic.AddInt64(&report.OrderErrs, 1)
						default:
							atomic.AddInt64(&report.UnexpectedErrs, 1)
						}
					}
				case 10, 11, 12, 13, 14, 15, 16, 17, 18, 19:
					seq := rng.Intn(8) + 1
					_, err := resolver.Strike(impl.CritHit{
						Attacker: "shared", Target: "dummy", Skill: "cut",
						HitSeq: seq, BaseDamage: 100,
					})
					if err == nil {
						atomic.AddInt64(&report.DuplicateHits, 1)
					} else if isSentinel(err, impl.ErrHitOrder) {
						atomic.AddInt64(&report.OrderErrs, 1)
					} else {
						atomic.AddInt64(&report.UnexpectedErrs, 1)
					}
				case 20, 21, 22, 23:
					immune := rng.Intn(2) == 0
					if err := resolver.SetTargetImmune("warden", immune); err != nil {
						atomic.AddInt64(&report.UnexpectedErrs, 1)
					}
					atomic.AddInt64(&report.Toggles, 1)
				case 24, 25:
					if _, err := resolver.EndSkill(attackerID, "cut"); err != nil {
						atomic.AddInt64(&report.UnexpectedErrs, 1)
					}
					atomic.AddInt64(&report.EndSkills, 1)
					seq = 0
				default:
					seq++
					_, err := resolver.Strike(impl.CritHit{
						Attacker: attackerID, Target: "dummy", Skill: "cut",
						HitSeq: seq, BaseDamage: 1 + rng.Intn(500),
					})
					if err != nil {
						if !isSentinel(err, impl.ErrHitOrder) {
							atomic.AddInt64(&report.UnexpectedErrs, 1)
						} else {
							atomic.AddInt64(&report.OrderErrs, 1)
						}
					}
				}
			}
		}(worker)
	}

	watchdog := make(chan struct{})
	go func() {
		wg.Wait()
		close(watchdog)
	}()
	select {
	case <-watchdog:
		report.NoDeadlock = true
	case <-time.After(duration + 15*time.Second):
		stop.Store(true)
		select {
		case <-watchdog:
			report.NoDeadlock = true
		case <-time.After(5 * time.Second):
			report.NoDeadlock = false
		}
	}
	stop.Store(true)
	// Give workers a moment to observe the stop flag and exit; the watchdog
	// already proved shutdown completed when NoDeadlock is true.
	if report.NoDeadlock {
		wg.Wait()
	}
	runtime.GC()
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)
	report.HeapAllocAfterMB = float64(memStats.HeapAlloc) / (1024 * 1024)
	report.GoroutinesAfter = runtime.NumGoroutine()
	return report
}

func isSentinel(err, target error) bool {
	return err != nil && (err == target || fmt.Sprint(err) == fmt.Sprint(target))
}
