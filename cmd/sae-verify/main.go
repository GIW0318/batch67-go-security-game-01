// Command sae-verify drives the SAE gate through the runtime acceptance
// matrix, a sampled replay storm and concurrent soak, and emits a JSON report
// plus optional CPU/trace profiles and a counter sample stream.
//
// Exit codes: 0 all fixed-gate thresholds pass (and the naive self-check
// reproduces the defects in baseline/both mode); 1 a fixed-gate threshold
// failed; 2 harness/usage error.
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
	"strings"
	"time"

	impl "gsb/batch67-go-safety-net-12"
	"gsb/batch67-go-safety-net-12/verification"
)

type cliOptions struct {
	mode          string
	addresses     int
	replays       int
	workers       int
	soakDuration  time.Duration
	hotIterations int
	cpuProfile    string
	traceFile     string
	samplesFile   string
	reportFile    string
}

type fullReport struct {
	GeneratedAt string                          `json:"generatedAt"`
	GoVersion   string                          `json:"goVersion"`
	NumCPU      int                             `json:"numCPU"`
	Mode        string                          `json:"mode"`
	Fixed       *verification.MatrixReport      `json:"fixed,omitempty"`
	Baseline    *verification.MatrixReport      `json:"baseline,omitempty"`
	SelfCheck   *selfCheck                      `json:"selfCheck,omitempty"`
	Storm       *verification.StormReport       `json:"storm,omitempty"`
	OwnSoak     *verification.ConcurrencyReport `json:"ownSoak,omitempty"`
	HotSoak     *verification.ConcurrencyReport `json:"hotSoak,omitempty"`
	SampleCount int                             `json:"sampleCount,omitempty"`
}

type selfCheck struct {
	ReplayDefect  bool `json:"replayComputeOnReplay"`
	GroupDefect   bool `json:"silentGroupDowngrade"`
	ConfirmDefect bool `json:"staleCommitmentReuseWritesPMK"`
	AllReproduced bool `json:"allReproduced"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "sae-verify: %v\n", err)
		os.Exit(2)
	}
}

func run(args []string) error {
	opt := parseFlags(flag.NewFlagSet("sae-verify", flag.ExitOnError), args)

	if opt.cpuProfile != "" {
		file, err := os.Create(opt.cpuProfile)
		if err != nil {
			return fmt.Errorf("create cpu profile: %w", err)
		}
		if err := pprof.StartCPUProfile(file); err != nil {
			file.Close()
			return fmt.Errorf("start cpu profile: %w", err)
		}
		defer func() {
			pprof.StopCPUProfile()
			_ = file.Close()
		}()
	}
	if opt.traceFile != "" {
		file, err := os.Create(opt.traceFile)
		if err != nil {
			return fmt.Errorf("create trace: %w", err)
		}
		if err := trace.Start(file); err != nil {
			file.Close()
			return fmt.Errorf("start trace: %w", err)
		}
		defer func() {
			trace.Stop()
			_ = file.Close()
		}()
	}

	cfg := verification.HarnessConfig(opt.addresses)
	out := &fullReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		GoVersion:   runtime.Version(),
		NumCPU:      runtime.NumCPU(),
		Mode:        opt.mode,
	}

	switch opt.mode {
	case "fixed":
		g := impl.NewSaeCommitConfirmGate(cfg)
		out.Fixed = verification.RunMatrix(g, "fixed", verification.RunOptions{
			Addresses: opt.addresses, Replays: opt.replays, BadGroup: verification.DisallowedGroup,
		})
		printMatrix(out.Fixed)
		if violations := out.Fixed.Violations(); len(violations) > 0 {
			writeReport(opt.reportFile, out)
			return fmt.Errorf("fixed gate threshold failures:\n  - %s", strings.Join(violations, "\n  - "))
		}
		if err := runLoadEvidence(opt, out); err != nil {
			return err
		}
	case "baseline":
		naive := verification.NewNaiveGate(cfg)
		out.Baseline = verification.RunMatrix(naive, "naive-baseline", verification.RunOptions{
			Addresses: opt.addresses, Replays: opt.replays, BadGroup: verification.DisallowedGroup,
		})
		printMatrix(out.Baseline)
		out.SelfCheck = checkNaiveDefects(out.Baseline)
		if !out.SelfCheck.AllReproduced {
			writeReport(opt.reportFile, out)
			return fmt.Errorf("harness self-check failed: naive reference did not reproduce all three defects (%+v)", out.SelfCheck)
		}
		fmt.Println("[SELFCHECK] reproduced all three defects in the vulnerable reference:")
		fmt.Println("           1) replay re-runs scalar/element computation")
		fmt.Println("           2) out-of-set group silently downgraded/accepted")
		fmt.Println("           3) confirm mismatch leaves commitment reusable and writes PMK")
	case "both":
		naive := verification.NewNaiveGate(cfg)
		out.Baseline = verification.RunMatrix(naive, "naive-baseline", verification.RunOptions{
			Addresses: opt.addresses, Replays: opt.replays, BadGroup: verification.DisallowedGroup,
		})
		printMatrix(out.Baseline)
		out.SelfCheck = checkNaiveDefects(out.Baseline)
		if !out.SelfCheck.AllReproduced {
			writeReport(opt.reportFile, out)
			return fmt.Errorf("harness self-check failed: naive defects not reproduced (%+v)", out.SelfCheck)
		}
		g := impl.NewSaeCommitConfirmGate(cfg)
		out.Fixed = verification.RunMatrix(g, "fixed", verification.RunOptions{
			Addresses: opt.addresses, Replays: opt.replays, BadGroup: verification.DisallowedGroup,
		})
		printMatrix(out.Fixed)
		if violations := out.Fixed.Violations(); len(violations) > 0 {
			writeReport(opt.reportFile, out)
			return fmt.Errorf("fixed gate threshold failures:\n  - %s", strings.Join(violations, "\n  - "))
		}
		if err := runLoadEvidence(opt, out); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown --mode %q (want fixed|baseline|both)", opt.mode)
	}

	writeReport(opt.reportFile, out)
	fmt.Printf("\nRESULT: PASS — all acceptance thresholds satisfied (mode=%s, addresses=%d, replays=%d)\n",
		opt.mode, opt.addresses, opt.replays)
	return nil
}

func parseFlags(fs *flag.FlagSet, args []string) cliOptions {
	opt := cliOptions{}
	fs.StringVar(&opt.mode, "mode", "fixed", "run mode: fixed | baseline | both")
	fs.IntVar(&opt.addresses, "addresses", 256, "addresses per attack class")
	fs.IntVar(&opt.replays, "replays", 32, "replays per address")
	fs.IntVar(&opt.workers, "workers", 32, "load worker count")
	fs.DurationVar(&opt.soakDuration, "soak-duration", 10*time.Second, "timed own-address soak duration (0 disables)")
	fs.IntVar(&opt.hotIterations, "hot-iterations", 2000, "hot-address iterations per worker")
	fs.StringVar(&opt.cpuProfile, "cpuprofile", "", "write CPU profile to path")
	fs.StringVar(&opt.traceFile, "trace", "", "write runtime trace to path")
	fs.StringVar(&opt.samplesFile, "samples", "", "write counter samples as JSONL to path")
	fs.StringVar(&opt.reportFile, "report", "", "write JSON report to path")
	_ = fs.Parse(args)
	return opt
}

func runLoadEvidence(opt cliOptions, out *fullReport) error {
	loadCfg := verification.HarnessConfig(maxInt(opt.addresses, 256))
	g := impl.NewSaeCommitConfirmGate(loadCfg)

	prep := verification.PrepareReplayStorm(g, opt.addresses)
	sampler := verification.StartSampler(g, 2*time.Millisecond)
	storm := verification.RunReplayTraffic(g, prep, opt.replays, opt.workers)
	samples := sampler.Stop()
	storm.Samples = len(samples)
	storm.MaxWindowCompute = verification.MaxWindowComputeDelta(samples)
	out.Storm = &storm
	out.SampleCount = len(samples)
	if opt.samplesFile != "" {
		if err := writeSamples(opt.samplesFile, samples); err != nil {
			return fmt.Errorf("write samples: %w", err)
		}
	}
	fmt.Printf("[STORM] calls=%d rejected=%d computeDelta=%d scalarOps=%d elemOps=%d samples=%d maxWindowCompute=%d\n",
		storm.ReplayCalls, storm.ReplayRejected, storm.ComputeDelta,
		storm.ScalarOpDelta, storm.ElementOpDelta, storm.Samples, storm.MaxWindowCompute)
	if storm.ComputeDelta != 0 || storm.MaxWindowCompute != 0 || storm.ReplayRejected != storm.ReplayCalls {
		return fmt.Errorf("sampled replay storm violated zero-compute/rejection thresholds: %+v", storm)
	}

	ctx, cancel := context.WithTimeout(context.Background(), opt.soakDuration+30*time.Second)
	defer cancel()
	if opt.soakDuration > 0 {
		soakCtx, soakCancel := context.WithTimeout(context.Background(), opt.soakDuration)
		own := verification.RunOwnAddressSoak(soakCtx, g, opt.workers, 4, 0)
		soakCancel()
		out.OwnSoak = &own
		fmt.Printf("[SOAK-OWN] duration=%s workers=%d ops=%d panics=%d peers=%d/%d pmks=%d/%d goroutineDelta=%d\n",
			opt.soakDuration, own.Workers, own.Operations, own.Panics,
			own.FinalPeers, loadCfg.MaxPeers, own.FinalPMKs, loadCfg.MaxPMKEntries, own.GoroutineDelta)
		if own.Panics != 0 {
			return fmt.Errorf("own-address soak panicked: %s", strings.Join(own.PanicStacks, "\n"))
		}
	}
	hot := verification.RunHotAddressSoak(ctx, g, opt.workers, opt.hotIterations)
	out.HotSoak = &hot
	fmt.Printf("[SOAK-HOT] workers=%d ops=%d panics=%d peers=%d pmks=%d goroutineDelta=%d\n",
		hot.Workers, hot.Operations, hot.Panics, hot.FinalPeers, hot.FinalPMKs, hot.GoroutineDelta)
	if hot.Panics != 0 {
		return fmt.Errorf("hot-address soak panicked: %s", strings.Join(hot.PanicStacks, "\n"))
	}
	if hot.FinalPeers > loadCfg.MaxPeers || hot.FinalPMKs > loadCfg.MaxPMKEntries {
		return fmt.Errorf("soak exceeded map bounds: peers=%d/%d pmks=%d/%d",
			hot.FinalPeers, loadCfg.MaxPeers, hot.FinalPMKs, loadCfg.MaxPMKEntries)
	}
	return nil
}

func checkNaiveDefects(r *verification.MatrixReport) *selfCheck {
	return &selfCheck{
		ReplayDefect:  r.Replay.ComputePassDelta > 0 && r.Replay.MaxAddrPasses > 0,
		GroupDefect:   r.Group.IllegalPassed > 0 && r.Group.RejectionRate < 1,
		ConfirmDefect: r.Confirm.PMKWrites > 0,
		AllReproduced: r.Replay.ComputePassDelta > 0 &&
			r.Group.IllegalPassed > 0 && r.Group.RejectionRate < 1 &&
			r.Confirm.PMKWrites > 0,
	}
}

func printMatrix(r *verification.MatrixReport) {
	fmt.Printf("\n===== matrix report (mode=%s) =====\n", r.Mode)
	fmt.Printf("REPLAY  inputs=%-6d rejected=%-6d rate=%.4f computePassDelta=%-4d scalarOps=%-6d elemOps=%-6d pmkWrites=%d maxAddrPasses=%d\n",
		r.Replay.Inputs, r.Replay.Rejected, r.Replay.RejectionRate,
		r.Replay.ComputePassDelta, r.Replay.ScalarOpDelta, r.Replay.ElementOpDelta,
		r.Replay.PMKWrites, r.Replay.MaxAddrPasses)
	fmt.Printf("GROUP   inputs=%-6d rejected=%-6d rate=%.4f aborted=%-6d illegalPassed=%-4d computePassDelta=%-4d pmkWrites=%d\n",
		r.Group.Inputs, r.Group.Rejected, r.Group.RejectionRate,
		r.Group.Aborted, r.Group.IllegalPassed, r.Group.ComputePassDelta, r.Group.PMKWrites)
	fmt.Printf("CONFIRM inputs=%-6d rejected=%-6d rate=%.4f aborted=%-6d reuseBlocked=%d/%d computePassDelta=%-4d pmkWrites=%d\n",
		r.Confirm.Inputs, r.Confirm.Rejected, r.Confirm.RejectionRate,
		r.Confirm.Aborted, r.Confirm.ReuseBlocked, r.Confirm.ReuseChecks,
		r.Confirm.ComputePassDelta, r.Confirm.PMKWrites)
	fmt.Printf("BUDGET  K=%d addresses=%d submissions=%d stops=%d maxPasses=%d withinBudget=%v\n",
		r.Budget.MaxAttempts, r.Budget.Addresses, r.Budget.Submissions,
		r.Budget.StoppedEarly, r.Budget.MaxPasses, r.Budget.WithinBudget)
	fmt.Printf("HAPPY   successes=%d/%d pmkPresent=%d ok=%v\n",
		r.Happy.Successes, r.Happy.Addresses, r.Happy.PMKs, r.Happy.OK)
	if violations := r.Violations(); len(violations) > 0 {
		fmt.Println("VIOLATIONS (first 12; full list is in the JSON report):")
		for i, v := range violations {
			if i >= 12 {
				fmt.Printf("  ... and %d more\n", len(violations)-12)
				break
			}
			fmt.Printf("  - %s\n", v)
		}
	}
}

func writeReport(path string, report *fullReport) {
	if path == "" {
		return
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal report: %v\n", err)
		return
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write report %s: %v\n", path, err)
	}
}

func writeSamples(path string, samples []verification.Sample) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	for _, sample := range samples {
		if err := encoder.Encode(sample); err != nil {
			return err
		}
	}
	return nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
