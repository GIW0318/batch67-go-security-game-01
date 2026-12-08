// Command gss-loadtest runs the GSS context acceptance workload and emits a
// machine-readable JSON report plus optional pprof/trace artifacts. It is the
// terminal load/stress entry point for the 200k mixed-message threshold and
// the 20k messages/second verification floor.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"time"

	"gsb/batch67-go-safety-auth-16/internal/gssload"
)

func main() {
	var (
		n            = flag.Int("n", 200000, "total mixed Open attempts")
		workers      = flag.Int("workers", 16, "concurrent workers")
		contexts     = flag.Int("contexts", 8, "number of contexts")
		span         = flag.Uint64("span", 64, "receive window span (state entries <= 64)")
		seed         = flag.Int64("seed", 20261209, "deterministic job script seed")
		throughputN  = flag.Int("perf-n", 200000, "messages for throughput phase")
		skipPerf     = flag.Bool("skip-perf", false, "skip dedicated throughput phase")
		out          = flag.String("out", "", "write JSON report to this path (also stdout)")
		cpuProfile   = flag.String("cpuprofile", "", "write CPU pprof to path")
		memProfile   = flag.String("memprofile", "", "write heap pprof to path")
		mutexProfile = flag.String("mutexprofile", "", "write mutex contention pprof to path")
		tracePath    = flag.String("trace", "", "write execution trace to path")
		timeout      = flag.Duration("timeout", 10*time.Minute, "overall watchdog")
	)
	flag.Parse()

	if *mutexProfile != "" {
		runtime.SetMutexProfileFraction(1)
	}
	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fatalf("create cpu profile: %v", err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			fatalf("start cpu profile: %v", err)
		}
		defer func() {
			pprof.StopCPUProfile()
			_ = f.Close()
		}()
	}
	if *tracePath != "" {
		f, err := os.Create(*tracePath)
		if err != nil {
			fatalf("create trace: %v", err)
		}
		if err := trace.Start(f); err != nil {
			fatalf("start trace: %v", err)
		}
		defer func() {
			trace.Stop()
			_ = f.Close()
		}()
	}

	opts := gssload.DefaultOptions()
	opts.Total = *n
	opts.Workers = *workers
	opts.Contexts = *contexts
	opts.WindowSpan = *span
	opts.Seed = *seed
	opts.ThroughputN = *throughputN
	opts.SkipPerf = *skipPerf
	opts.Timeout = *timeout

	ctx, cancel := context.WithTimeout(context.Background(), *timeout+30*time.Second)
	defer cancel()

	fmt.Fprintf(os.Stderr, "gss-loadtest start n=%d workers=%d contexts=%d span=%d cpus=%d\n",
		*n, *workers, *contexts, *span, runtime.NumCPU())
	report, err := gssload.Run(ctx, opts, func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "%s | %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
	})
	if err != nil {
		fatalf("load run failed: %v", err)
	}

	if *memProfile != "" {
		f, err := os.Create(*memProfile)
		if err == nil {
			_ = pprof.WriteHeapProfile(f)
			_ = f.Close()
		}
	}
	if *mutexProfile != "" {
		f, err := os.Create(*mutexProfile)
		if err == nil {
			_ = pprof.Lookup("mutex").WriteTo(f, 0)
			_ = f.Close()
		}
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fatalf("marshal report: %v", err)
	}
	if *out != "" {
		if err := os.WriteFile(*out, data, 0o644); err != nil {
			fatalf("write report: %v", err)
		}
		fmt.Fprintf(os.Stderr, "report written: %s\n", *out)
	}
	fmt.Println(string(data))

	fmt.Fprintf(os.Stderr, "== SUMMARY ==\n")
	fmt.Fprintf(os.Stderr, "total=%d falseAccepts=%d (dup=%d stale=%d dir=%d tamper=%d)\n",
		report.TotalAttempts, report.FalseAccepts, report.DupAccepted, report.StaleAccepted,
		report.DirectionAccepted, report.TamperAccepted)
	fmt.Fprintf(os.Stderr, "honest accepted=%d rejected=%d | panics=%d fanoutBad=%d/%d rotationViolations=%d\n",
		report.HonestAccepted, report.HonestRejected, report.Panics,
		report.FanoutBadGroups, report.FanoutGroups, report.RotationViolations)
	fmt.Fprintf(os.Stderr, "throughput storm=%.0f/s openSeq=%.0f/s openConc=%.0f/s duration=%s\n",
		report.StormAttemptsPerSec, report.OpenSeqOpsPerSec, report.OrderedRate, report.Duration)
	if report.CriteriaPass {
		fmt.Fprintln(os.Stderr, "ACCEPTANCE_OK")
		return
	}
	fmt.Fprintf(os.Stderr, "ACCEPTANCE_FAIL: %v\n", report.Failures)
	os.Exit(1)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gss-loadtest: "+format+"\n", args...)
	os.Exit(2)
}
