package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"runtime/trace"
	"time"
)

type acceptanceReport struct {
	StartedAt string         `json:"started_at"`
	GoVersion string         `json:"go_version"`
	Args      map[string]any `json:"args"`
	Scenarios []Report       `json:"scenarios"`
	Passed    bool           `json:"passed"`
}

func main() {
	rounds := flag.Int("rounds", 200, "64-item commit timing rounds")
	chunkBytes := flag.Int("chunk-bytes", 256, "payload bytes per chunk in the timing batch")
	sweepTrials := flag.Int("sweep-trials", 2000, "randomized budget sweep trials")
	workers := flag.Int("workers", 16, "chaos worker count")
	chaosOps := flag.Int("chaos-ops", 24000, "total chaos operations")
	reportPath := flag.String("report", ".runtime/runs/latest-acceptance.json", "JSON report output path")
	cpuProfile := flag.String("cpuprofile", "", "write CPU pprof to this path")
	tracePath := flag.String("trace", "", "write Go execution trace to this path")
	skipNaive := flag.Bool("skip-naive", false, "skip the naive-buggy reproduction comparison")
	flag.Parse()

	if *cpuProfile != "" {
		if err := os.MkdirAll(filepath.Dir(*cpuProfile), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "cpuprofile dir: %v\n", err)
			os.Exit(2)
		}
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "cpuprofile create: %v\n", err)
			os.Exit(2)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintf(os.Stderr, "cpu profile: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			pprof.StopCPUProfile()
			_ = f.Close()
		}()
	}
	if *tracePath != "" {
		if err := os.MkdirAll(filepath.Dir(*tracePath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "trace dir: %v\n", err)
			os.Exit(2)
		}
		f, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "trace create: %v\n", err)
			os.Exit(2)
		}
		if err := trace.Start(f); err != nil {
			fmt.Fprintf(os.Stderr, "trace start: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			trace.Stop()
			_ = f.Close()
		}()
	}

	reports := make([]Report, 0, 8)
	run := func(name string, fn func() Report) {
		fmt.Printf("\n=== %s ===\n", name)
		rep := fn()
		reports = append(reports, rep)
		printReport(rep)
	}

	run("goal1 budget utilization (90% / 0 overrun)", scenarioGoal1Packing)
	run("goal1 randomized closure/budget sweep", func() Report { return scenarioGoal1Sweep(*sweepTrials) })
	run("closure estimation atomicity", scenarioClosureEstimation)
	run("goal2 64-item switch latency (<200ms)", func() Report { return scenarioGoal2Switch(*rounds, *chunkBytes) })
	run("goal2 atomic rollback on failure (0 partial)", scenarioGoal2Atomicity)
	run("concurrency chaos (race-safe by mutex)", func() Report { return scenarioConcurrencyChaos(*workers, *chaosOps) })
	run("same-key interleaving (32 goroutines)", scenarioSameKeyInterleave)
	run("edge cases (empty/dup/out-of-range/frames/snapshot)", scenarioEdgeCases)
	if !*skipNaive {
		run("naive buggy reference reproduction", naiveReproduction)
	}

	passed := true
	for _, rep := range reports {
		if !rep.Pass {
			passed = false
		}
	}

	out := acceptanceReport{
		StartedAt: time.Now().Format(time.RFC3339),
		GoVersion: "go1.23.4",
		Args: map[string]any{
			"rounds": *rounds, "chunk_bytes": *chunkBytes,
			"sweep_trials": *sweepTrials, "workers": *workers, "chaos_ops": *chaosOps,
		},
		Scenarios: reports,
		Passed:    passed,
	}
	if dir := filepath.Dir(*reportPath); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err == nil {
		if err := os.WriteFile(*reportPath, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write report: %v\n", err)
		}
		latest := filepath.Join(filepath.Dir(*reportPath), "latest-acceptance.json")
		if abs, err := filepath.Abs(*reportPath); err == nil {
			_ = os.WriteFile(latest, data, 0o644)
			_ = abs
		}
	}

	fmt.Printf("\n========================================\n")
	if passed {
		fmt.Println("ACCEPTANCE_PASS: all production gates satisfied")
	} else {
		fmt.Println("ACCEPTANCE_FAIL: see violations above")
		for _, rep := range reports {
			if !rep.Pass {
				fmt.Printf("  FAIL %s:\n", rep.Name)
				for _, v := range rep.Violations {
					fmt.Printf("    - %s\n", v)
				}
			}
		}
	}
	fmt.Printf("report: %s\n", *reportPath)
	if *cpuProfile != "" {
		fmt.Printf("cpu profile: %s\n", *cpuProfile)
	}
	if *tracePath != "" {
		fmt.Printf("trace: %s\n", *tracePath)
	}
	if !passed {
		os.Exit(1)
	}
}

func printReport(rep Report) {
	status := "PASS"
	if !rep.Pass {
		status = "FAIL"
	}
	fmt.Printf("[%s] %s (%dms)\n", status, rep.Name, rep.ElapsedMS)
	keys := make([]string, 0, len(rep.Metrics))
	for k := range rep.Metrics {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		fmt.Printf("    %-32s %v\n", k, rep.Metrics[k])
	}
	for _, v := range rep.Violations {
		fmt.Printf("    VIOLATION: %s\n", v)
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j-1] > s[j]; j-- {
			s[j-1], s[j] = s[j], s[j-1]
		}
	}
}
