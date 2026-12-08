package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sort"
	"time"

	"gsb/batch67-go-safety-auth-11/acceptance"
)

type profileFiles struct {
	cpu   *os.File
	trace *os.File
	mutex *os.File
}

func main() {
	mode := flag.String("mode", "all", "mixed|latency|soak|all")
	requests := flag.Int("requests", acceptance.TargetMixedRequests, "number of mixed requests (rounded down to scenario batches of 10)")
	workers := flag.Int("workers", acceptance.DefaultWorkers, "concurrent scenario workers")
	seed := flag.Int64("seed", 20261209, "deterministic workload seed")
	artifactDir := flag.String("artifact-dir", "artifacts/verification", "directory for reports and profiles")
	eventsPath := flag.String("events", "", "JSONL event path; mixed/all default to artifact-dir/mixed-events.jsonl")
	tracePath := flag.String("trace", "", "runtime trace output")
	cpuProfilePath := flag.String("cpu-profile", "", "CPU profile output")
	mutexProfilePath := flag.String("mutex-profile", "", "mutex profile output")
	soakDuration := flag.Duration("soak", 10*time.Second, "soak duration for all/soak modes")
	latencySamples := flag.Int("latency-samples", 200, "issuance samples per worker")
	flag.Parse()

	if err := run(*mode, *requests, *workers, *seed, *artifactDir, *eventsPath, *tracePath, *cpuProfilePath, *mutexProfilePath, *soakDuration, *latencySamples); err != nil {
		fmt.Fprintf(os.Stderr, "ACCEPTANCE ERROR: %v\n", err)
		os.Exit(1)
	}
}

func run(mode string, requests, workers int, seed int64, artifactDir, eventsPath, tracePath, cpuProfilePath, mutexProfilePath string, soakDuration time.Duration, latencySamples int) error {
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		return fmt.Errorf("create artifact directory: %w", err)
	}
	ctx := context.Background()

	switch mode {
	case "mixed":
		return runMixed(ctx, requests, workers, seed, artifactDir, eventsPath, tracePath, cpuProfilePath, mutexProfilePath)
	case "latency":
		return runLatency(ctx, artifactDir, workers, latencySamples, tracePath, cpuProfilePath, mutexProfilePath)
	case "soak":
		return runSoak(ctx, artifactDir, workers, soakDuration)
	case "all":
		profiles, err := startProfiles(tracePath, cpuProfilePath, mutexProfilePath, artifactDir)
		if err != nil {
			return err
		}
		mixedErr := runMixed(ctx, requests, workers, seed, artifactDir, eventsPath, "", "", "")
		latencyErr := runLatency(ctx, artifactDir, workers, latencySamples, "", "", "")
		stopProfiles(profiles)
		if mixedErr != nil {
			return mixedErr
		}
		if latencyErr != nil {
			return latencyErr
		}
		return runSoak(ctx, artifactDir, workers, soakDuration)
	default:
		return fmt.Errorf("unknown mode %q", mode)
	}
}

func startProfiles(tracePath, cpuProfilePath, mutexProfilePath, artifactDir string) (*profileFiles, error) {
	files := &profileFiles{}
	if tracePath == "" {
		tracePath = filepath.Join(artifactDir, "runtime.trace")
	}
	if cpuProfilePath == "" {
		cpuProfilePath = filepath.Join(artifactDir, "cpu.prof")
	}
	if mutexProfilePath == "" {
		mutexProfilePath = filepath.Join(artifactDir, "mutex.prof")
	}

	traceFile, err := os.Create(tracePath)
	if err != nil {
		return nil, fmt.Errorf("create trace: %w", err)
	}
	files.trace = traceFile
	if err := trace.Start(traceFile); err != nil {
		traceFile.Close()
		return nil, fmt.Errorf("start trace: %w", err)
	}

	cpuFile, err := os.Create(cpuProfilePath)
	if err != nil {
		trace.Stop()
		traceFile.Close()
		return nil, fmt.Errorf("create CPU profile: %w", err)
	}
	files.cpu = cpuFile
	if err := pprof.StartCPUProfile(cpuFile); err != nil {
		cpuFile.Close()
		trace.Stop()
		traceFile.Close()
		return nil, fmt.Errorf("start CPU profile: %w", err)
	}

	mutexFile, err := os.Create(mutexProfilePath)
	if err != nil {
		pprof.StopCPUProfile()
		cpuFile.Close()
		trace.Stop()
		traceFile.Close()
		return nil, fmt.Errorf("create mutex profile: %w", err)
	}
	files.mutex = mutexFile
	runtime.SetMutexProfileFraction(1)
	return files, nil
}

func stopProfiles(files *profileFiles) {
	if files == nil {
		return
	}
	runtime.SetMutexProfileFraction(0)
	pprof.StopCPUProfile()
	_ = pprof.Lookup("mutex").WriteTo(files.mutex, 0)
	_ = files.mutex.Close()
	_ = files.cpu.Close()
	trace.Stop()
	_ = files.trace.Close()
}

func runMixed(ctx context.Context, requests, workers int, seed int64, artifactDir, eventsPath, tracePath, cpuProfilePath, mutexProfilePath string) error {
	var profiles *profileFiles
	var err error
	if tracePath != "" || cpuProfilePath != "" || mutexProfilePath != "" {
		profiles, err = startProfiles(tracePath, cpuProfilePath, mutexProfilePath, artifactDir)
		if err != nil {
			return err
		}
		defer stopProfiles(profiles)
	}

	if eventsPath == "" {
		eventsPath = filepath.Join(artifactDir, "mixed-events.jsonl")
	}
	eventFile, err := os.Create(eventsPath)
	if err != nil {
		return fmt.Errorf("create event log: %w", err)
	}
	defer eventFile.Close()
	eventWriter := bufio.NewWriterSize(eventFile, 1<<20)

	scenarios := requests / acceptance.CallsPerScenario
	if scenarios <= 0 {
		scenarios = acceptance.DefaultScenarioCount
	}
	fmt.Printf("MIXED START requests=%d scenarios=%d workers=%d seed=%d events=%s\n",
		scenarios*acceptance.CallsPerScenario, scenarios, workers, seed, eventsPath)
	report, err := acceptance.RunMixed(ctx, acceptance.Options{
		Scenarios:   scenarios,
		Workers:     workers,
		Seed:        seed,
		EventWriter: eventWriter,
	})
	if err != nil {
		return err
	}
	if err := eventWriter.Flush(); err != nil {
		return fmt.Errorf("flush event log: %w", err)
	}
	if err := eventFile.Close(); err != nil {
		return fmt.Errorf("close event log: %w", err)
	}
	if err := writeJSON(filepath.Join(artifactDir, "mixed-report.json"), report); err != nil {
		return err
	}
	printMixedReport(report)
	if !report.Pass {
		return fmt.Errorf("mixed acceptance failed: requests=%d misses=%d unexpected=%d audit=%q p99Within=%v",
			report.Requests, report.MixedMissCount, report.UnexpectedCount, report.AuditError, report.P99WithinLimit)
	}
	fmt.Println("MIXED RESULT: PASS (100k-class mixed workload, zero misses and zero unexpected failures)")
	return nil
}

func runLatency(ctx context.Context, artifactDir string, workers, samplesPerWorker int, tracePath, cpuProfilePath, mutexProfilePath string) error {
	var profiles *profileFiles
	var err error
	if tracePath != "" || cpuProfilePath != "" || mutexProfilePath != "" {
		profiles, err = startProfiles(tracePath, cpuProfilePath, mutexProfilePath, artifactDir)
		if err != nil {
			return err
		}
		defer stopProfiles(profiles)
	}
	fmt.Printf("LATENCY START workers=%d samplesPerWorker=%d\n", workers, samplesPerWorker)
	report, err := acceptance.RunLatency(ctx, samplesPerWorker, workers)
	if err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(artifactDir, "latency-report.json"), report); err != nil {
		return err
	}
	fmt.Printf("LATENCY samples=%d elapsed=%s issueP99=%s limit=%s pass=%v audit=%q\n",
		report.TotalSamples, report.Elapsed, report.IssueP99, acceptance.P99Limit, report.Pass, report.AuditError)
	stages := make([]string, 0, len(report.Paths))
	for stage := range report.Paths {
		stages = append(stages, stage)
	}
	sort.Strings(stages)
	for _, stage := range stages {
		summary := report.Paths[stage]
		fmt.Printf("  %-28s n=%6d p50=%8s p95=%8s p99=%8s p999=%8s max=%8s\n",
			stage, summary.Count, summary.P50, summary.P95, summary.P99, summary.P999, summary.Max)
	}
	if !report.Pass {
		return fmt.Errorf("latency acceptance failed: issue P99=%s limit=%s audit=%q",
			report.IssueP99, acceptance.P99Limit, report.AuditError)
	}
	fmt.Println("LATENCY RESULT: PASS (issue P99 <= 20ms and invariant audit clean)")
	return nil
}

func runSoak(ctx context.Context, artifactDir string, workers int, duration time.Duration) error {
	fmt.Printf("SOAK START duration=%s workers=%d\n", duration, workers)
	report, err := acceptance.RunSoak(ctx, duration, workers)
	if err != nil {
		_ = writeJSON(filepath.Join(artifactDir, "soak-report.json"), report)
		return err
	}
	if err := writeJSON(filepath.Join(artifactDir, "soak-report.json"), report); err != nil {
		return err
	}
	fmt.Printf("SOAK RESULT pass=%v batches=%d requests=%d duration=%s\n", report.Pass, report.Batches, report.Requests, report.Duration)
	if !report.Pass {
		return fmt.Errorf("soak failed")
	}
	return nil
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func printMixedReport(report *acceptance.Report) {
	fmt.Printf("MIXED DONE requests=%d scenarios=%d workers=%d elapsed=%s goroutines=%d->%d delta=%d\n",
		report.Requests, report.Scenarios, report.Workers, report.Elapsed,
		report.GoroutinesBefore, report.GoroutinesAfter, report.GoroutineDelta)

	categories := make([]string, 0, len(report.Categories))
	for name := range report.Categories {
		categories = append(categories, name)
	}
	sort.Strings(categories)
	fmt.Println("CATEGORIES")
	for _, name := range categories {
		category := report.Categories[name]
		fmt.Printf("  %-30s req=%6d expOK=%5d expReject=%5d ok=%6d reject=%6d misses=%d\n",
			name, category.Requests, category.ExpectedOK, category.ExpectedReject,
			category.ObservedOK, category.Rejected, category.Misses)
	}

	errorKinds := make([]string, 0, len(report.ErrorKinds))
	for kind := range report.ErrorKinds {
		errorKinds = append(errorKinds, kind)
	}
	sort.Strings(errorKinds)
	fmt.Println("ERROR KINDS")
	for _, kind := range errorKinds {
		fmt.Printf("  %-24s %d\n", kind, report.ErrorKinds[kind])
	}

	stages := make([]string, 0, len(report.Stages))
	for stage := range report.Stages {
		stages = append(stages, stage)
	}
	sort.Strings(stages)
	fmt.Println("STAGE LATENCIES")
	for _, stage := range stages {
		summary := report.Stages[stage]
		fmt.Printf("  %-34s n=%6d p50=%8s p95=%8s p99=%8s p999=%8s max=%8s\n",
			stage, summary.Count, summary.P50, summary.P95, summary.P99, summary.P999, summary.Max)
	}
	fmt.Printf("FINAL STATS %+v\n", report.FinalStats)
	if report.AuditError != "" {
		fmt.Printf("AUDIT ERROR: %s\n", report.AuditError)
	}
	if len(report.Misses) > 0 {
		fmt.Printf("MISSES (first %d):\n", minInt(20, len(report.Misses)))
		for index, miss := range report.Misses {
			if index >= 20 {
				break
			}
			fmt.Printf("  #%d scenario=%d family=%s stage=%s detail=%s error=%s\n",
				index, miss.Scenario, miss.Family, miss.Stage, miss.Detail, miss.Error)
		}
	}
	if len(report.Unexpected) > 0 {
		fmt.Printf("UNEXPECTED (first %d):\n", minInt(20, len(report.Unexpected)))
		for index, item := range report.Unexpected {
			if index >= 20 {
				break
			}
			fmt.Printf("  #%d scenario=%d family=%s stage=%s detail=%s error=%s\n",
				index, item.Scenario, item.Family, item.Stage, item.Detail, item.Error)
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
