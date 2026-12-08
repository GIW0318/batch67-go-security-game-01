package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

func main() {
	mode := "all"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	var failures int
	switch mode {
	case "oracle":
		trials := 1200
		if len(os.Args) > 2 {
			if n, err := strconv.Atoi(os.Args[2]); err == nil {
				trials = n
			}
		}
		m := RunProtocolOracle(trials, 20261209)
		fmt.Print(FormatOracleReport(m))
		failures += reportCheck("TARGET1 protocol differential zero mismatch", m.mismatchTotal() == 0,
			fmt.Sprintf("mismatches=%d protocol_hits=%d boundary=%d", m.mismatchTotal(), m.ProtocolHits, m.BoundaryChecks))
		g := RunGeometrySampling(20000, 20261209)
		fmt.Print(FormatOracleReport(g))
		failures += reportCheck("TARGET1 geometry sampling 640k probes zero mismatch", g.GeometryMismatches == 0,
			fmt.Sprintf("probes=%d mismatches=%d maxRearDev=%.6f", g.GeometryProbes, g.GeometryMismatches, g.MaxBackstabDevDeg))
	case "defective":
		r := RunDefectiveReproduction(200, 20261209)
		fmt.Print(FormatDefectiveReport(r))
		failures += reportCheck("defective model reproduces the incident class", r.VerdictMismatches > 0 && r.RecordDriftMismatch > 0,
			fmt.Sprintf("verdict=%d drift=%d missing=%d oneSided=%d", r.VerdictMismatches, r.RecordDriftMismatch, r.MissingRecords, r.ThreatAsymmetry))
		m := RunProtocolOracle(300, 20261209)
		failures += reportCheck("real judge same protocol zero mismatch", m.mismatchTotal() == 0,
			fmt.Sprintf("mismatches=%d", m.mismatchTotal()))
	case "scenarios":
		checks := RunScenarios()
		failures += printChecks(checks)
	case "edge":
		checks := RunEdgeMatrix()
		failures += printChecks(checks)
	case "bench":
		frames := 2000
		if len(os.Args) > 2 {
			if n, err := strconv.Atoi(os.Args[2]); err == nil {
				frames = n
			}
		}
		r := RunFrame32Bench(frames)
		fmt.Print(FormatBenchReport(r))
		failures += reportCheck("TARGET2 32 hits in one batch call", r.BatchCalls == r.Frames && r.AllOutcomes32 && r.AllSorted && r.AllRear,
			fmt.Sprintf("frames=%d calls=%d all32=%v sorted=%v rear=%v", r.Frames, r.BatchCalls, r.AllOutcomes32, r.AllSorted, r.AllRear))
		failures += reportCheck("TARGET2 large 10000-hit single batch", r.LargeBatchCalls == 1 && r.LargeBatchOK,
			fmt.Sprintf("hits=%d latency=%s", r.LargeBatchHits, r.LargeBatchLatency))
		failures += reportCheck("TARGET2 frame p99 under 5ms", r.P99 < 5*time.Millisecond, fmt.Sprintf("p99=%s", r.P99))
	case "stress":
		duration := 15 * time.Second
		if len(os.Args) > 2 {
			if d, err := time.ParseDuration(os.Args[2]); err == nil {
				duration = d
			}
		}
		workers := 16
		if len(os.Args) > 3 {
			if n, err := strconv.Atoi(os.Args[3]); err == nil {
				workers = n
			}
		}
		m := RunStress(duration, workers, true)
		fmt.Print(FormatStressReport(m))
		failures += reportCheck("CONCURRENCY stability no panic/race-leak/invariant", len(m.InvariantErrors) == 0 && m.Panics == 0,
			fmt.Sprintf("invariant_errors=%d panics=%d goroutines %d->%d", len(m.InvariantErrors), m.Panics, m.GoroutineBefore, m.GoroutineAfter))
		for _, detail := range m.InvariantErrors {
			fmt.Println("  STRESS_INVARIANT: " + detail)
		}
	case "profile":
		outDir := "artifacts/acceptance"
		if len(os.Args) > 2 {
			outDir = os.Args[2]
		}
		if err := RunProfile(outDir); err != nil {
			fmt.Println("PROFILE_FAIL:", err)
			failures++
		} else {
			fmt.Println("PROFILE_OK")
		}
	case "all":
		fmt.Println("########## SCENARIOS ##########")
		failures += printChecks(RunScenarios())
		fmt.Println("########## EDGE ##########")
		failures += printChecks(RunEdgeMatrix())
		fmt.Println("########## ORACLE (protocol) ##########")
		m := RunProtocolOracle(500, 20261209)
		fmt.Print(FormatOracleReport(m))
		failures += reportCheck("TARGET1 protocol zero mismatch", m.mismatchTotal() == 0, fmt.Sprintf("mismatches=%d", m.mismatchTotal()))
		fmt.Println("########## GEOMETRY SAMPLING ##########")
		g := RunGeometrySampling(5000, 20261209)
		fmt.Print(FormatOracleReport(g))
		failures += reportCheck("TARGET1 geometry zero mismatch", g.GeometryMismatches == 0, fmt.Sprintf("probes=%d", g.GeometryProbes))
		fmt.Println("########## DEFECTIVE REPRO ##########")
		r := RunDefectiveReproduction(120, 20261209)
		fmt.Print(FormatDefectiveReport(r))
		failures += reportCheck("defective model reproduces", r.VerdictMismatches > 0, fmt.Sprintf("verdict=%d", r.VerdictMismatches))
		fmt.Println("########## BENCH ##########")
		b := RunFrame32Bench(1000)
		fmt.Print(FormatBenchReport(b))
		failures += reportCheck("TARGET2 frame32 one call", b.BatchCalls == b.Frames && b.AllOutcomes32, "ok")
		fmt.Println("########## STRESS 3s ##########")
		s := RunStress(3*time.Second, 16, true)
		fmt.Print(FormatStressReport(s))
		failures += reportCheck("CONCURRENCY stable", len(s.InvariantErrors) == 0, fmt.Sprintf("errors=%d", len(s.InvariantErrors)))
	default:
		fmt.Printf("unknown mode %q\n", mode)
		failures = 99
	}

	if failures > 0 {
		fmt.Printf("\nACCEPTANCE RESULT: FAIL (%d failing check groups)\n", failures)
		os.Exit(1)
	}
	fmt.Println("\nACCEPTANCE RESULT: PASS")
}

func reportCheck(name string, ok bool, detail string) int {
	if ok {
		fmt.Printf("ASSERT_OK: %s | %s\n", name, detail)
		return 0
	}
	fmt.Printf("ASSERT_FAIL: %s | %s\n", name, detail)
	return 1
}

func printChecks(checks []Check) int {
	failures := 0
	for _, c := range checks {
		if c.OK {
			fmt.Printf("CHECK_OK: %s | %s\n", c.Name, c.Detail)
		} else {
			failures++
			fmt.Printf("CHECK_FAIL: %s | %s\n", c.Name, c.Detail)
		}
	}
	fmt.Printf("checks total=%d failures=%d\n", len(checks), failures)
	return failures
}
