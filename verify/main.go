// Command verify is the terminal acceptance harness for the gapless priming
// trimmer. It exercises the real implementation through its public API under
// buffer-size sweeps, edit-list matrices, concurrent stress and large-memory
// workloads, and reports the quantitative acceptance thresholds:
//
//	accounting total delta      must be 0
//	seam silence samples        must be 0
//	overlap truncation delta    must be 0
//	per-track cache ratio       must be <= 1.5 * declared
//	peak resident memory        must be <= 512 MiB
//
// It also runs a fault-sensitivity self-check that injects the defect classes
// described in the task (seam silence, tail loss, gap noise, whole-segment
// overlap swallow, buffer-size-dependent totals) and confirms the detectors
// flag them.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime/trace"
	"time"
)

type report struct {
	failures []string
	checks   int
}

func (r *report) okf(format string, args ...any) {
	r.checks++
	fmt.Printf("  PASS  "+format+"\n", args...)
}

func (r *report) failf(format string, args ...any) {
	r.checks++
	msg := fmt.Sprintf(format, args...)
	r.failures = append(r.failures, msg)
	fmt.Printf("  FAIL  %s\n", msg)
}

func finishReport(r *report, started time.Time) int {
	fmt.Printf("\n==== summary: %d checks, %d failures, elapsed %s ====\n",
		r.checks, len(r.failures), time.Since(started).Round(time.Millisecond))
	for _, failure := range r.failures {
		fmt.Printf("  - %s\n", failure)
	}
	if len(r.failures) != 0 {
		return 1
	}
	fmt.Println("ALL ACCEPTANCE CHECKS PASSED")
	return 0
}

func main() {
	mode := flag.String("mode", "all", "one of: all, accounting, stress, mem, sensitivity")
	seed := flag.Int64("seed", 20261209, "deterministic seed for randomized chunking")
	workers := flag.Int("workers", 24, "concurrent stress workers")
	cycles := flag.Int("cycles", 100, "lifecycle cycles per stress worker")
	tracePath := flag.String("trace", "", "write a runtime execution trace to this path")
	flag.Parse()

	if *tracePath != "" {
		file, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create trace: %v\n", err)
			os.Exit(2)
		}
		if err := trace.Start(file); err != nil {
			fmt.Fprintf(os.Stderr, "trace start: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			trace.Stop()
			file.Close()
			fmt.Printf("trace written to %s\n", *tracePath)
		}()
	}

	fmt.Printf("gapless priming trim acceptance harness  seed=%d  time=%s\n", *seed, time.Now().Format(time.RFC3339))
	fmt.Printf("go=%s  cpus=%d\n", goVersion(), numCPU())

	rep := &report{}
	started := time.Now()

	switch *mode {
	case "all":
		runAccounting(rep, *seed)
		runSensitivity(rep)
		runStress(rep, *workers, *cycles)
		if code := finishReport(rep, started); code != 0 {
			os.Exit(code)
		}
		// The memory threshold is a process-wide RSS high-water mark, so run
		// the memory workload in a fresh child process to keep its measurement
		// attributable and free of earlier phases' heap history.
		fmt.Println("\n[all] launching isolated memory measurement child process (-mode=mem)")
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "locate harness executable: %v\n", err)
			os.Exit(2)
		}
		child := exec.Command(exe, "-mode=mem")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "memory phase failed: %v\n", err)
			os.Exit(1)
		}
		return
	case "accounting":
		runAccounting(rep, *seed)
	case "sensitivity":
		runSensitivity(rep)
	case "stress":
		runStress(rep, *workers, *cycles)
	case "mem":
		runMemory(rep)
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", *mode)
		os.Exit(2)
	}

	os.Exit(finishReport(rep, started))
}
