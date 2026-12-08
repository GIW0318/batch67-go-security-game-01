// Command critaudit is the dynamic acceptance gate for the critical-hit
// entropy resolver. It runs a seeded differential matrix against the
// independent stepwise oracle, the runtime step budget, the isolated forced
// accuracy matrix, the 64-segment cap reconciliation, the roll stream
// sampling and a timed concurrent soak, then writes a JSON report. It exits
// non-zero if any gate threshold is missed.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"time"

	"gsb/batch67-go-game-dev-19/verify"
)

type differentialJSON struct {
	Profiles   int `json:"profiles"`
	Scripts    int `json:"scripts"`
	Events     int `json:"events"`
	Operations int `json:"operations"`
	Mismatches int `json:"mismatches"`
}

type soakJSON struct {
	DurationSeconds  float64 `json:"durationSeconds"`
	Workers          int     `json:"workers"`
	Operations       int64   `json:"operations"`
	Panics           int64   `json:"panics"`
	UnexpectedErrs   int64   `json:"unexpectedErrs"`
	OrderErrs        int64   `json:"orderErrs"`
	DuplicateHits    int64   `json:"duplicateHits"`
	GoroutinesBefore int     `json:"goroutinesBefore"`
	GoroutinesAfter  int     `json:"goroutinesAfter"`
	HeapAllocAfterMB float64 `json:"heapAllocAfterMB"`
	NoDeadlock       bool    `json:"noDeadlock"`
}

type reportFile struct {
	StartedAt      string                     `json:"startedAt"`
	FinishedAt     string                     `json:"finishedAt"`
	GoVersion      string                     `json:"goVersion"`
	Args           map[string]any             `json:"args"`
	Differential   differentialJSON           `json:"differential"`
	Adversarial    differentialJSON           `json:"adversarialDifferential"`
	StepBudget     []verify.StepBudgetRow     `json:"stepBudget"`
	StepScaling    []verify.StepScalingResult `json:"stepScaling"`
	ForcedAccuracy verify.ForcedMatrixReport  `json:"forcedAccuracy"`
	CapReconcile   verify.CapReconcileReport  `json:"capReconcile"`
	RollSampling   verify.RollSamplingReport  `json:"rollSampling"`
	Soak           *soakJSON                  `json:"soak"`
	Failures       []string                   `json:"failures"`
	Pass           bool                       `json:"pass"`
}

func main() {
	events := flag.Int("events", 200000, "total generated events for the canonical profile matrix (split over -seeds rows)")
	seeds := flag.Int("seeds", 12, "number of canonical configuration rows/scripts (12 available)")
	advEvents := flag.Int("adv-events", 2000, "events per adversarial profile/seed script")
	advSeeds := flag.Int("adv-seeds", 3, "number of seeds per adversarial profile")
	forcedCases := flag.Int("forced-cases", 32000, "total forced-matrix judgments")
	rollSamples := flag.Int("roll-samples", 100000, "roll stream samples")
	soakDuration := flag.Duration("soak", 20*time.Second, "concurrent soak duration (0 skips)")
	soakWorkers := flag.Int("soak-workers", 16, "soak worker count")
	reportPath := flag.String("report", "", "write JSON report to this path")
	cpuProfile := flag.String("cpuprofile", "", "write CPU profile to this path")
	memProfile := flag.String("memprofile", "", "write heap profile to this path")
	mutexProfile := flag.String("mutexprofile", "", "write mutex profile to this path")
	tracePath := flag.String("trace", "", "write runtime trace to this path")
	flag.Parse()

	started := time.Now()
	failures := make([]string, 0)
	fmt.Println("== critaudit: critical-hit entropy dynamic acceptance ==")
	fmt.Printf("start=%s go=%s events=%d seeds=%d soak=%s workers=%d\n\n",
		started.Format(time.RFC3339), runtime.Version(), *events, *seeds, soakDuration, *soakWorkers)

	if *cpuProfile != "" {
		file, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create cpu profile: %v\n", err)
			os.Exit(2)
		}
		if err := pprof.StartCPUProfile(file); err != nil {
			fmt.Fprintf(os.Stderr, "start cpu profile: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			pprof.StopCPUProfile()
			_ = file.Close()
		}()
	}
	if *tracePath != "" {
		file, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create trace: %v\n", err)
			os.Exit(2)
		}
		if err := trace.Start(file); err != nil {
			fmt.Fprintf(os.Stderr, "start trace: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			trace.Stop()
			_ = file.Close()
		}()
	}

	// [1] Canonical 12-profile differential matrix. The event budget is split
	// evenly across rows exactly like the archived gate (200000/12=16666,
	// total 199992 generated events).
	fmt.Printf("[1] differential sampling: %d events budget over %d canonical profiles vs stepwise oracle\n", *events, *seeds)
	canonical := verify.CanonicalProfiles()
	rowCount := *seeds
	if rowCount > len(canonical) {
		rowCount = len(canonical)
	}
	if rowCount < 1 {
		rowCount = 1
	}
	perScript := *events / rowCount
	canonicalDiff := differentialJSON{Profiles: rowCount, Scripts: rowCount}
	for i := 0; i < rowCount; i++ {
		profile := canonical[i]
		seed := int64(74345000) + int64(i)*1009
		ops := verify.GenerateScript(seed, perScript)
		diff := verify.RunDiff(profile.Cfg, ops)
		canonicalDiff.Events += perScript
		canonicalDiff.Operations += len(ops)
		canonicalDiff.Mismatches += diff.Mismatches
		fmt.Printf("  %s cfg=%+v events=%d ops=%d cumulativeMismatch=%d\n",
			profile.Name, profile.Cfg, perScript, len(ops), canonicalDiff.Mismatches)
		if diff.Mismatches > 0 && diff.First != nil {
			m := diff.First
			failures = append(failures, fmt.Sprintf("canonical differential %s op %d %s: real=%q oracle=%q",
				profile.Name, m.Index, m.Field, m.Real, m.Oracle))
		}
	}
	fmt.Printf("  CANONICAL_DIFFERENTIAL totalEvents=%d totalOps=%d mismatches=%d\n\n",
		canonicalDiff.Events, canonicalDiff.Operations, canonicalDiff.Mismatches)

	// [1b] Adversarial/boundary profile matrix (zeros, negatives, clamping,
	// MaxInt overflow) with several independent seeds.
	advSeedsList := make([]int64, 0, *advSeeds)
	for i := 0; i < *advSeeds; i++ {
		advSeedsList = append(advSeedsList, int64(74345100+i*131))
	}
	advMatrix := verify.RunMatrix(verify.AdversarialProfiles(), advSeedsList, *advEvents)
	adversarialDiff := differentialJSON{
		Profiles:   len(verify.AdversarialProfiles()),
		Scripts:    advMatrix.Scripts,
		Events:     advMatrix.Events,
		Operations: advMatrix.Ops,
		Mismatches: advMatrix.Mismatches,
	}
	fmt.Printf("[1b] adversarial matrix: profiles=%d scripts=%d events=%d ops=%d mismatches=%d\n",
		adversarialDiff.Profiles, adversarialDiff.Scripts, adversarialDiff.Events,
		adversarialDiff.Operations, adversarialDiff.Mismatches)
	if advMatrix.Mismatches != 0 {
		if advMatrix.First != nil {
			m := advMatrix.First
			failures = append(failures, fmt.Sprintf("adversarial differential op %d %s: real=%q oracle=%q",
				m.Index, m.Field, m.Real, m.Oracle))
		} else {
			failures = append(failures, fmt.Sprintf("adversarial differential mismatches=%d", advMatrix.Mismatches))
		}
	}
	fmt.Println()

	// [2] Runtime step budget.
	fmt.Println("[2] runtime step budget: 64 segments per skill, limit 128")
	stepRows := verify.StepBudgetScenarios()
	for _, row := range stepRows {
		fmt.Printf("  %-16s steps=%d perSegment=%.2f budgetOK=%v exact2x=%v\n",
			row.Name, row.Steps, row.PerSegment, row.WithinBudget, row.ConstantTwo)
		fmt.Printf("  RUNTIME_STEP_COUNT scenario=%s segments=%d steps=%d budget=128 steps_per_segment=%.2f\n",
			row.Name, row.Segments, row.Steps, row.PerSegment)
		if !row.WithinBudget || !row.ConstantTwo {
			failures = append(failures, fmt.Sprintf("step budget scenario %s: steps=%d", row.Name, row.Steps))
		}
	}
	stepScaling := verify.StepScaling([]int{1, 2, 64, 256, 1024})
	for _, result := range stepScaling {
		fmt.Printf("  STEP_SCALE n=%d steps=%d exact2x=%v\n", result.N, result.Steps, result.Exact)
		if !result.Exact {
			failures = append(failures, fmt.Sprintf("step scaling n=%d steps=%d", result.N, result.Steps))
		}
	}
	fmt.Println()

	// [3] Forced-crit accuracy with inline stepwise recomputation.
	fmt.Println("[3] forced-crit accuracy matrix (pity isolated, independent recompute)")
	forced := verify.RunForcedMatrix(*forcedCases)
	fmt.Printf("  cases=%d levels=%d forcedObserved=%d predictions=%d correct=%d stateErrors=%d impossibleForced=%d accuracy=%.4f predictionAccuracy=%.4f\n",
		forced.Cases, forced.PityLevels, forced.ForcedObserved, forced.ForcedPredictions,
		forced.ForcedCorrect, forced.StateErrors, forced.ImpossibleForced,
		forced.ForcedAccuracy, forced.PredictionAccuracy)
	if !forced.OK {
		failures = append(failures, fmt.Sprintf("forced matrix gate failed: %+v", forced))
	}
	fmt.Println()

	// [4] Cap and damage reconciliation.
	fmt.Println("[4] 64-segment cap accounting and damage reconciliation")
	capReport := verify.RunCapReconcile64()
	fmt.Printf("  endSkill=%d damage=%d bonus=%d wantDamage=%d firstTenOK=%v tailCappedOK=%v allCrit=%v ok=%v\n",
		capReport.EndSkillCount, capReport.TotalDamage, capReport.TotalBonus, capReport.WantDamage,
		capReport.FirstTenOK, capReport.TailCappedOK, capReport.AllCrit, capReport.OK)
	if !capReport.OK {
		failures = append(failures, "cap reconciliation failed")
	}
	fmt.Println()

	// [5] Roll stream sampling.
	fmt.Println("[5] roll stream range/stability/oracle/uniformity sampling")
	roll := verify.RunRollSampling(*rollSamples)
	fmt.Printf("  samples=%d buckets min=%d max=%d outOfRange=%d unstable=%d oracleMismatch=%d uniformOK=%v oracleMatch=%v\n",
		roll.Samples, roll.MinBucket, roll.MaxBucket, roll.OutOfRange, roll.Unstable,
		roll.OracleMismatch, roll.UniformOK, roll.MatchesOracle)
	if !roll.UniformOK || !roll.MatchesOracle {
		failures = append(failures, "roll sampling gate failed")
	}
	fmt.Println()

	// [6] Concurrent soak.
	var soak *soakJSON
	if *soakDuration > 0 {
		fmt.Printf("[6] concurrent soak: %s, %d workers (mixed strikes/duplicates/toggle/end)\n", soakDuration, *soakWorkers)
		soakReport := verify.RunSoak(*soakDuration, *soakWorkers)
		soak = &soakJSON{
			DurationSeconds:  soakReport.Duration.Seconds(),
			Workers:          soakReport.Workers,
			Operations:       soakReport.Operations,
			Panics:           soakReport.Panics,
			UnexpectedErrs:   soakReport.UnexpectedErrs,
			OrderErrs:        soakReport.OrderErrs,
			DuplicateHits:    soakReport.DuplicateHits,
			GoroutinesBefore: soakReport.GoroutinesBefore,
			GoroutinesAfter:  soakReport.GoroutinesAfter,
			HeapAllocAfterMB: soakReport.HeapAllocAfterMB,
			NoDeadlock:       soakReport.NoDeadlock,
		}
		fmt.Printf("  SOAK ops=%d panics=%d unexpectedErrs=%d orderErrs=%d duplicates=%d goroutines %d->%d heap=%.2fMB noDeadlock=%v\n",
			soakReport.Operations, soakReport.Panics, soakReport.UnexpectedErrs, soakReport.OrderErrs,
			soakReport.DuplicateHits, soakReport.GoroutinesBefore, soakReport.GoroutinesAfter,
			soakReport.HeapAllocAfterMB, soakReport.NoDeadlock)
		if soakReport.Panics != 0 || soakReport.UnexpectedErrs != 0 || !soakReport.NoDeadlock {
			failures = append(failures, fmt.Sprintf("soak gate failed: %+v", soakReport))
		}
		fmt.Println()
	} else {
		fmt.Println("[6] concurrent soak skipped (-soak=0)")
		fmt.Println()
	}

	if *memProfile != "" {
		file, err := os.Create(*memProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create mem profile: %v\n", err)
		} else {
			runtime.GC()
			if err := pprof.WriteHeapProfile(file); err != nil {
				fmt.Fprintf(os.Stderr, "write heap profile: %v\n", err)
			}
			_ = file.Close()
		}
	}
	if *mutexProfile != "" {
		file, err := os.Create(*mutexProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create mutex profile: %v\n", err)
		} else {
			if err := pprof.Lookup("mutex").WriteTo(file, 0); err != nil {
				fmt.Fprintf(os.Stderr, "write mutex profile: %v\n", err)
			}
			_ = file.Close()
		}
	}

	passed := len(failures) == 0
	report := reportFile{
		StartedAt:  started.Format(time.RFC3339),
		FinishedAt: time.Now().Format(time.RFC3339),
		GoVersion:  runtime.Version(),
		Args: map[string]any{
			"events": *events, "seeds": *seeds, "advEvents": *advEvents,
			"advSeeds": *advSeeds, "forcedCases": *forcedCases,
			"rollSamples": *rollSamples, "soak": soakDuration.String(),
			"soakWorkers": *soakWorkers,
		},
		Differential:   canonicalDiff,
		Adversarial:    adversarialDiff,
		StepBudget:     stepRows,
		StepScaling:    stepScaling,
		ForcedAccuracy: forced,
		CapReconcile:   capReport,
		RollSampling:   roll,
		Soak:           soak,
		Failures:       failures,
		Pass:           passed,
	}
	if *reportPath != "" {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "marshal report: %v\n", err)
			os.Exit(2)
		}
		if err := os.WriteFile(*reportPath, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write report: %v\n", err)
			os.Exit(2)
		}
		fmt.Printf("REPORT written=%s\n", *reportPath)
	}

	if passed {
		fmt.Println("AUDIT_RESULT=PASS")
		fmt.Println("GATE_OK")
		return
	}
	fmt.Println("AUDIT_RESULT=FAIL")
	for _, failure := range failures {
		fmt.Printf("FAILURE: %s\n", failure)
	}
	os.Exit(1)
}
