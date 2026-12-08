package verify

import (
	"os"
	"testing"
)

// TestHeadlineAdversarial100k is the target-one acceptance gate: exactly
// 100,000 paths carrying interior over-authorization leaks and missing
// relationships, with zero false releases and every leak rejected as leak.
func TestHeadlineAdversarial100k(t *testing.T) {
	report := RunHeadlineAudit(HeadlineAdversarial, 20261209)
	t.Logf("%s", report.EvidenceLine)
	for _, example := range report.Examples {
		t.Logf("audit example: %s", example)
	}
	if report.AdversarialTotal != HeadlineAdversarial {
		t.Fatalf("audited adversarial=%d want %d", report.AdversarialTotal, HeadlineAdversarial)
	}
	if report.FalseAccepts != 0 {
		t.Fatalf("FALSE ACCEPTS=%d (threshold 0)", report.FalseAccepts)
	}
	if report.LeakCases == 0 || report.LeakCases != report.LeakRejected {
		t.Fatalf("leak rejection %d/%d (want 100%%)", report.LeakRejected, report.LeakCases)
	}
	if report.OracleMismatches != 0 {
		t.Fatalf("oracle mismatches=%d", report.OracleMismatches)
	}
	if report.CheckBudgetViolations != 0 {
		t.Fatalf("hop comparison budget violations=%d", report.CheckBudgetViolations)
	}
	if report.SkippedHopChecks != 0 {
		t.Fatalf("hops skipped by comparison count=%d", report.SkippedHopChecks)
	}
	if report.ControlMismatches != 0 {
		t.Fatalf("control corpus mismatches=%d", report.ControlMismatches)
	}
	if report.DefectiveFalseAccepts < HeadlineAdversarial*9/10 {
		t.Fatalf("corpus failed to discriminate the terminal-only defect: defective false accepts=%d",
			report.DefectiveFalseAccepts)
	}
	if !report.Pass() {
		t.Fatalf("headline audit did not pass: %+v", report)
	}
}

// TestDefectiveModelReproducesIncident proves the harness sees the reported
// deviation class: the buggy terminal-only/stale-cache model must reproduce
// the flip and the stale generation tag, while the real gate handles it.
func TestDefectiveModelReproducesIncident(t *testing.T) {
	narratives := RunNarrative()
	for _, narrative := range narratives {
		t.Logf("narrative %q: realPass=%v bugReproduced=%v", narrative.Name, narrative.RealPass, narrative.BugReproduced)
		t.Logf("  real: %s", narrative.RealDetail)
		t.Logf("  bug:  %s", narrative.BugDetail)
		if !narrative.RealPass {
			t.Fatalf("real gate failed narrative %q: %s", narrative.Name, narrative.RealDetail)
		}
		if !narrative.BugReproduced {
			t.Fatalf("defective model did not reproduce %q (harness issue): %s", narrative.Name, narrative.BugDetail)
		}
	}
}

// TestGenerationChurnAndRollback keeps correctness and generation tags aligned
// across many swaps and rollback cycles.
func TestGenerationChurnAndRollback(t *testing.T) {
	report := RunGenerationChurn(12, 400, 74297)
	t.Logf("%s", report.EvidenceLine)
	for _, example := range report.Examples {
		t.Logf("churn example: %s", example)
	}
	if !report.Pass() {
		t.Fatalf("generation churn audit failed: %+v", report)
	}
}

// TestEdgeBoundaries runs the empty/null/duplicate/out-of-range/timing matrix.
func TestEdgeBoundaries(t *testing.T) {
	failures := RunEdgeChecks()
	for _, failure := range failures {
		t.Logf("EDGE FAIL: %s", failure)
	}
	if len(failures) != 0 {
		t.Fatalf("edge boundary checks failed with %d violation(s)", len(failures))
	}
}

// TestMixedConcurrencyBounded runs every operation family concurrently with a
// churner. Run under `go test -race` for the data-race verdict.
func TestMixedConcurrencyBounded(t *testing.T) {
	report := RunMixedWorkload(16, 200)
	t.Logf("%s", report.EvidenceLine)
	if report.Panics != 0 {
		t.Fatalf("mixed workload panics=%d", report.Panics)
	}
	if report.Ops != 16*200 {
		t.Fatalf("ops=%d want %d", report.Ops, 16*200)
	}
	if report.CheckBreach != 0 {
		t.Fatalf("hop check budget breaches=%d", report.CheckBreach)
	}
}

// TestTailLatencyNoAmplification is the fast tail-latency guard. The full
// million-path threshold runs via TestTailLatencyMillionLong or cmd/gatecheck.
func TestTailLatencyNoAmplification(t *testing.T) {
	stable, churned := RunTailLatency(60_000, 74297)
	t.Logf("%s", churned.EvidenceLine)
	if churned.CheckViolations != 0 {
		t.Fatalf("tail stream check violations=%d", churned.CheckViolations)
	}
	if churned.RatioP999ChurnOverStable > 5.0 {
		t.Fatalf("p999 churn/stable ratio=%.2f exceeds 5x (stable p999=%dns churn p999=%dns)",
			churned.RatioP999ChurnOverStable, stable.P999NS, churned.P999NS)
	}
	if churned.MaxNS > 250_000_000 {
		t.Fatalf("max single-path latency=%dns exceeds 250ms (possible stall/deadlock)", churned.MaxNS)
	}
}

// TestTailLatencyMillionLong runs the exact million-path threshold when
// GSB_STRESS_SCALE=long is set (used by scripts/run_acceptance.sh).
func TestTailLatencyMillionLong(t *testing.T) {
	if os.Getenv("GSB_STRESS_SCALE") != "long" {
		t.Skip("set GSB_STRESS_SCALE=long to run the 1,000,000-path tail threshold")
	}
	_, churned := RunTailLatency(1_000_000, 74297)
	t.Logf("%s", churned.EvidenceLine)
	if churned.CheckViolations != 0 {
		t.Fatalf("million-path check violations=%d", churned.CheckViolations)
	}
	if churned.RatioP999ChurnOverStable > 3.0 {
		t.Fatalf("million-path p999 amplification ratio=%.2f > 3x", churned.RatioP999ChurnOverStable)
	}
	if churned.P999NS > 5_000_000 {
		t.Fatalf("million-path churn p999=%dns > 5ms", churned.P999NS)
	}
}

// TestMixedConcurrencyLong is the extended race-friendly stability soak.
func TestMixedConcurrencyLong(t *testing.T) {
	if os.Getenv("GSB_STRESS_SCALE") != "long" {
		t.Skip("set GSB_STRESS_SCALE=long to run the long mixed concurrency soak")
	}
	report := RunMixedWorkload(64, 1_000)
	t.Logf("%s", report.EvidenceLine)
	if report.Panics != 0 {
		t.Fatalf("long mixed workload panics=%d", report.Panics)
	}
	if report.Ops != 64*1_000 {
		t.Fatalf("ops=%d want %d", report.Ops, 64*1_000)
	}
	if report.CheckBreach != 0 {
		t.Fatalf("check budget breaches=%d", report.CheckBreach)
	}
}
