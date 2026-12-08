package task

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	gssload "gsb/batch67-go-safety-auth-16/internal/gssload"
)

// TestZZGssAcceptance200kMixed is the quantitative acceptance gate from the
// task brief: a deterministic mixed stream of 200k attempts containing honest
// frames, exact replays, far-out-of-window sequences, direction-label attacks
// and tampered tags, driven by 16 concurrent workers together with rotation
// interleaving and fan-out exactly-once checks. The security threshold is
// zero accepted duplicate/out-of-window/attack frames.
func TestZZGssAcceptance200kMixed(t *testing.T) {
	total := 200000
	if raw := os.Getenv("GSS_ACCEPT_N"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			total = n
		}
	}
	opts := gssload.DefaultOptions()
	opts.Total = total
	if os.Getenv("GSS_ACCEPT_SKIP_PERF") == "1" {
		opts.SkipPerf = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	report, err := gssload.Run(ctx, opts, t.Logf)
	if err != nil {
		t.Fatalf("gss load engine failed: %v", err)
	}

	t.Logf("GSS_ACCEPTANCE_REPORT n=%d workers=%d span=%d", report.TotalAttempts, opts.Workers, opts.WindowSpan)
	t.Logf("  attempts honest=%d dup=%d stale=%d dir=%d tamper=%d",
		report.HonestAttempts, report.DuplicateAttempts, report.StaleAttempts,
		report.DirectionAttempts, report.TamperAttempts)
	t.Logf("  accepted honest=%d honestRejected=%d", report.HonestAccepted, report.HonestRejected)
	t.Logf("  FALSE_ACCEPTS dup=%d stale=%d dir=%d tamper=%d total=%d",
		report.DupAccepted, report.StaleAccepted, report.DirectionAccepted,
		report.TamperAccepted, report.FalseAccepts)
	t.Logf("  stability panics=%d unexpected=%d fanoutBad=%d/%d rotationViolations=%d cycles=%d",
		report.Panics, report.UnexpectedErrors, report.FanoutBadGroups, report.FanoutGroups,
		report.RotationViolations, report.RotationCycles)
	t.Logf("  throughput storm=%.0f/s sequentialOpen=%.0f/s concurrentOpen=%.0f/s duration=%s",
		report.StormAttemptsPerSec, report.OpenSeqOpsPerSec, report.OrderedRate,
		report.Duration)
	t.Logf("  ordered streams=%d x %d success=%d rate=%.0f/s honestLate=%d",
		report.OrderedStreams, report.OrderedStreamMsgs, report.OrderedSuccess,
		report.OrderedRate, report.HonestLate)
	t.Logf("  stats=%+v violations=%d", report.Stats, len(report.Violations))

	if report.DupAccepted != 0 {
		t.Errorf("duplicate sequences accepted %d time(s), want 0", report.DupAccepted)
	}
	if report.StaleAccepted != 0 {
		t.Errorf("out-of-window sequences accepted %d time(s), want 0", report.StaleAccepted)
	}
	if report.FalseAccepts != 0 {
		t.Errorf("mixed attack frames accepted %d time(s), want 0", report.FalseAccepts)
	}
	if report.HonestRejected != 0 {
		t.Errorf("honest frames wrongly rejected %d time(s), want 0", report.HonestRejected)
	}
	if report.Panics != 0 {
		t.Errorf("worker panics: %d", report.Panics)
	}
	if report.UnexpectedErrors != 0 {
		t.Errorf("unexpected error classifications: %d", report.UnexpectedErrors)
	}
	if report.FanoutBadGroups != 0 {
		t.Errorf("concurrent fan-out exactly-once violations: %d/%d", report.FanoutBadGroups, report.FanoutGroups)
	}
	if report.RotationViolations != 0 {
		t.Errorf("rotation interleaving violations: %d", report.RotationViolations)
	}
	if want := int64(report.OrderedStreams * report.OrderedStreamMsgs); report.OrderedStreams > 0 && report.OrderedSuccess != want {
		t.Errorf("ordered long-connection streams delivered %d/%d", report.OrderedSuccess, want)
	}
	for _, v := range report.Violations {
		t.Errorf("violation[%s]: %s", v.Kind, v.Detail)
	}

	// The 20k/s verification floor is enforced by scripts/run_acceptance.sh via
	// cmd/gss-loadtest built without the race detector. Under -race the rate is
	// only logged here so `go test -race ./...` stays a correctness/stability
	// gate rather than a timing-sensitive one.
	_ = total
	_ = opts
}
