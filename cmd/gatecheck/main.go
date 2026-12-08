// Command gatecheck is the terminal acceptance workhorse for the ASPA route
// leak gate: it runs the 100k adversarial correctness audit, the incident
// narrative reproduction, cross-generation churn/rollback audit, the edge
// matrix, a concurrent mixed workload and the million-path tail-latency
// comparison. It prints a machine-greppable report and exits non-zero when any
// acceptance threshold is missed. Optional -cpuprofile/-memprofile/-trace
// flags feed the sampling/tracing evidence.
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"strings"
	"time"

	"gsb/batch67-go-safety-net-11/verify"
)

func main() {
	os.Exit(run())
}

func run() int {
	adversarialN := flag.Int("adversarial", verify.HeadlineAdversarial, "number of adversarial paths (target one)")
	tailN := flag.Int("tail", 1_000_000, "paths per tail-latency stream (target two)")
	churnEpochs := flag.Int("epochs", 12, "generation churn epochs")
	churnPerEpoch := flag.Int("per-epoch", 400, "battery cases per churn epoch")
	mixedWorkers := flag.Int("mixed-workers", 32, "concurrent mixed workload workers")
	mixedOps := flag.Int("mixed-ops", 500, "operations per mixed worker")
	seed := flag.Int64("seed", 20261209, "deterministic corpus seed")
	reportPath := flag.String("report", "artifacts/acceptance/gatecheck-report.txt", "report output path")
	cpuProfile := flag.String("cpuprofile", "", "write CPU profile to path")
	memProfile := flag.String("memprofile", "", "write memory profile to path")
	tracePath := flag.String("trace", "", "write execution trace to path")
	flag.Parse()

	var report strings.Builder
	log := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		fmt.Println(line)
		report.WriteString(line + "\n")
	}

	if *tracePath != "" {
		file, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create trace: %v\n", err)
			return 2
		}
		if err := trace.Start(file); err != nil {
			fmt.Fprintf(os.Stderr, "trace start: %v\n", err)
			file.Close()
			return 2
		}
		defer func() {
			trace.Stop()
			_ = file.Close()
		}()
	}
	if *cpuProfile != "" {
		file, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create cpu profile: %v\n", err)
			return 2
		}
		if err := pprof.StartCPUProfile(file); err != nil {
			fmt.Fprintf(os.Stderr, "cpu profile: %v\n", err)
			file.Close()
			return 2
		}
		defer func() {
			pprof.StopCPUProfile()
			_ = file.Close()
		}()
	}

	started := time.Now()
	log("gatecheck started at=%s go=%s cpus=%d seed=%d", started.Format(time.RFC3339), runtime.Version(), runtime.NumCPU(), *seed)

	ok := true
	check := func(name string, passed bool, detail string) {
		marker := "PASS"
		if !passed {
			marker = "FAIL"
			ok = false
		}
		log("[%s] %s %s", marker, name, detail)
	}

	headline := verify.RunHeadlineAudit(*adversarialN, *seed)
	log("%s", headline.EvidenceLine)
	if len(headline.Examples) > 0 {
		log("headline examples:\n  %s", strings.Join(headline.Examples, "\n  "))
	}
	check("target1-100k-zero-false-accept", headline.FalseAccepts == 0 &&
		headline.AdversarialTotal == *adversarialN,
		fmt.Sprintf("adversarial=%d false_accept=%d", headline.AdversarialTotal, headline.FalseAccepts))
	check("target1-leak-100pct-rejected", headline.LeakCases > 0 && headline.LeakRejected == headline.LeakCases,
		fmt.Sprintf("leak_rejected=%d/%d", headline.LeakRejected, headline.LeakCases))
	check("target1-oracle-and-budget", headline.OracleMismatches == 0 &&
		headline.ControlMismatches == 0 && headline.CheckBudgetViolations == 0 &&
		headline.SkippedHopChecks == 0,
		fmt.Sprintf("oracle_mismatch=%d control_mismatch=%d budget_violation=%d skipped_hops=%d",
			headline.OracleMismatches, headline.ControlMismatches, headline.CheckBudgetViolations, headline.SkippedHopChecks))
	check("corpus-discriminates-defect", headline.DefectiveFalseAccepts >= *adversarialN*9/10,
		fmt.Sprintf("defective_model_false_accept=%d", headline.DefectiveFalseAccepts))

	for _, narrative := range verify.RunNarrative() {
		log("narrative %q realPass=%v bugReproduced=%v", narrative.Name, narrative.RealPass, narrative.BugReproduced)
		log("  real: %s", narrative.RealDetail)
		log("  bug:  %s", narrative.BugDetail)
		check("narrative-cross-generation-flip", narrative.RealPass && narrative.BugReproduced, narrative.RealDetail)
	}

	churn := verify.RunGenerationChurn(*churnEpochs, *churnPerEpoch, *seed+1)
	log("%s", churn.EvidenceLine)
	for _, example := range churn.Examples {
		log("churn example: %s", example)
	}
	check("generation-swap-and-rollback-correct", churn.Pass(), churn.EvidenceLine)

	edgeFailures := verify.RunEdgeChecks()
	if len(edgeFailures) == 0 {
		log("edge_boundaries failures=0")
	} else {
		for _, failure := range edgeFailures {
			log("EDGE FAIL: %s", failure)
		}
	}
	check("edge-boundaries", len(edgeFailures) == 0, fmt.Sprintf("violations=%d", len(edgeFailures)))

	mixed := verify.RunMixedWorkload(*mixedWorkers, *mixedOps)
	log("%s", mixed.EvidenceLine)
	check("concurrent-stability", mixed.Panics == 0 && mixed.Ops == int64(*mixedWorkers**mixedOps) && mixed.CheckBreach == 0,
		fmt.Sprintf("panics=%d ops=%d/%d check_breach=%d goroutines=%d",
			mixed.Panics, mixed.Ops, *mixedWorkers**mixedOps, mixed.CheckBreach, mixed.Goroutines))

	stableTail, churnTail := verify.RunTailLatency(*tailN, *seed+2)
	log("tail stable: %s", stableTail.EvidenceLine)
	log("%s", churnTail.EvidenceLine)
	tailRatioOK := churnTail.RatioP999ChurnOverStable <= 3.0
	tailAbsOK := churnTail.P999NS <= 2_000_000
	check("target2-comparison-budget", churnTail.CheckViolations == 0,
		fmt.Sprintf("check_violations=%d (each path checks<=MaxHops and every hop once)", churnTail.CheckViolations))
	check("target2-tail-no-generation-amplification", tailRatioOK && tailAbsOK,
		fmt.Sprintf("ratio_p999=%.2f (limit 3.0) churn_p999=%dns (limit 2,000,000ns) stable_p999=%dns",
			churnTail.RatioP999ChurnOverStable, churnTail.P999NS, stableTail.P999NS))

	log("gatecheck finished duration=%s", time.Since(started))

	if *memProfile != "" {
		file, err := os.Create(*memProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create mem profile: %v\n", err)
			return 2
		}
		runtime.GC()
		if err := pprof.WriteHeapProfile(file); err != nil {
			fmt.Fprintf(os.Stderr, "mem profile: %v\n", err)
			file.Close()
			return 2
		}
		_ = file.Close()
	}

	verdict := "GATECHECK_ACCEPT_OK"
	exitCode := 0
	if !ok {
		verdict = "GATECHECK_ACCEPT_FAIL"
		exitCode = 1
	}
	log("%s", verdict)

	if *reportPath != "" {
		if err := os.MkdirAll(dirOf(*reportPath), 0o755); err == nil {
			_ = os.WriteFile(*reportPath, []byte(report.String()), 0o644)
		}
	}
	return exitCode
}

func dirOf(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			if i == 0 {
				return "/"
			}
			return path[:i]
		}
	}
	return "."
}
