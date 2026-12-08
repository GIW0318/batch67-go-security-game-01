package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"
)

func usage() {
	fmt.Fprintln(os.Stderr, "usage: verify <acceptance|repro|stress|bench> [flags]")
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "acceptance":
		fs := flag.NewFlagSet("acceptance", flag.ExitOnError)
		out := fs.String("out", "artifacts/verify", "report output directory")
		_ = fs.Parse(os.Args[2:])
		report, err := RunAcceptance(*out, true)
		if err != nil {
			fmt.Fprintf(os.Stderr, "acceptance failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("== Acceptance checks ==")
		for _, c := range report.Checks {
			mark := "PASS"
			if !c.Pass {
				mark = "FAIL"
			}
			fmt.Printf("[%s] %-42s %s\n", mark, c.Name, c.Detail)
		}
		fmt.Println("\n== Scene metrics (real guard) ==")
		for _, s := range report.Scenes {
			if s.Sampler != "RefractionDepthGuard" {
				continue
			}
			fmt.Printf("%-24s points=%-5d wrongPx=%d wrongCh=%d occluder=%d/%d rejected env=%d samples=%d maxRet=%d %.3fms\n",
				s.Scene, s.Points, s.WrongPixels, s.WrongChannelSamples,
				s.BaseOccluderRejected, s.BaseOccluderCases, s.EnvPoints, s.ChannelSamplesStat, s.MaxRetriesSeen, s.DurationMS)
		}
		fmt.Printf("\nACCEPTANCE_PASSED=%v (report: %s/acceptance-report.json)\n", report.Passed, *out)
		if !report.Passed {
			os.Exit(1)
		}
	case "repro":
		fs := flag.NewFlagSet("repro", flag.ExitOnError)
		out := fs.String("out", "artifacts/verify", "report output directory")
		_ = fs.Parse(os.Args[2:])
		reports, err := runRepro(*out)
		if err != nil {
			fmt.Fprintf(os.Stderr, "repro failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("== Before/after reproduction on identical encoded scenes ==")
		var edgeScene *Scene
		for _, sc := range []*Scene{edgeSeamScene()} {
			edgeScene = sc
		}
		for _, r := range reports {
			fmt.Printf("%-24s %-22s points=%-5d wrongPx=%-5d wrongCh=%-5d occluderRej=%d/%d env=%d black=%d %.3fms\n",
				r.Scene, r.Sampler, r.Points, r.WrongPixels, r.WrongChannelSamples,
				r.BaseOccluderRejected, r.BaseOccluderCases, r.EnvPoints, r.BlackPixels, r.DurationMS)
			if r.Scene == "screen-edge-seams" {
				checked, failures := edgeSameSideFailures(edgeScene, r.Traces)
				fmt.Printf("    edge-seam directed probes: checked=%d wrap/same-edge violations=%d %s\n", checked, len(failures), firstN(failures, 3))
			}
		}
		fmt.Println("    TIR scene: naive keeps sampling the screen at grazing high-IOR; guard routes to the cube (env column above).")
	case "stress":
		fs := flag.NewFlagSet("stress", flag.ExitOnError)
		workers := fs.Int("workers", 16, "worker goroutines")
		iters := fs.Int("iters", 2000, "iterations per worker (when duration=0)")
		duration := fs.Duration("duration", 0, "run duration (overrides iters when >0)")
		out := fs.String("out", "artifacts/verify", "report output directory")
		_ = fs.Parse(os.Args[2:])
		stressStart := time.Now()
		m := RunStress(*workers, *iters, *duration)
		m.DurationMS = float64(time.Since(stressStart).Microseconds()) / 1000.0
		if err := writeReportJSON(*out+"/stress-report.json", m); err != nil {
			fmt.Fprintf(os.Stderr, "write stress report: %v\n", err)
		}
		fmt.Printf("== Stress: workers=%d iterations=%d refract=%d offset=%d reads=%d snap=%d restore=%d begin=%d\n",
			m.Workers, m.Iterations, m.RefractCalls, m.OffsetCalls, m.ReadCalls, m.SnapshotCalls, m.RestoreCalls, m.BeginFrameCalls)
		fmt.Printf("panics=%d errors=%d goroutines before=%d after=%d peak=%d\n",
			m.Panics, m.Errors, m.GoroutinesBefore, m.GoroutinesAfter, m.GoroutinesPeak)
		for _, e := range m.InvariantErrors {
			fmt.Println("INVARIANT:", e)
		}
		ok := m.Panics == 0 && m.Errors == 0 && len(m.InvariantErrors) == 0 && m.GoroutinesAfter <= m.GoroutinesBefore+4
		fmt.Printf("STRESS_STABLE=%v\n", ok)
		if !ok {
			os.Exit(1)
		}
	case "bench":
		r := measureFrameBudget()
		data, _ := json.MarshalIndent(r, "", "  ")
		fmt.Println(string(data))
		if r.P99MS >= 2.0 {
			fmt.Fprintln(os.Stderr, "BUDGET VIOLATION: p99 >= 2ms")
			os.Exit(1)
		}
	default:
		usage()
		os.Exit(2)
	}
}
