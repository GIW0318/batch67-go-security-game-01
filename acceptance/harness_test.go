package acceptance

import (
	"context"
	"testing"
)

func TestMixed100KRequestsZeroMisses(t *testing.T) {
	report, err := RunMixed(context.Background(), Options{
		Scenarios: DefaultScenarioCount,
		Workers:   DefaultWorkers,
		Seed:      20261209,
	})
	if err != nil {
		t.Fatalf("RunMixed failed: %v", err)
	}
	if report.Requests != TargetMixedRequests {
		t.Fatalf("requests = %d, want %d", report.Requests, TargetMixedRequests)
	}
	if report.MixedMissCount != 0 {
		t.Fatalf("mixed misses = %d: %+v", report.MixedMissCount, report.Misses)
	}
	if report.UnexpectedCount != 0 {
		t.Fatalf("unexpected failures = %d: %+v", report.UnexpectedCount, report.Unexpected)
	}
	if report.AuditError != "" {
		t.Fatalf("invariant audit failed: %s", report.AuditError)
	}
	if report.GoroutineDelta > 2 {
		t.Fatalf("goroutine delta = %d (before=%d after=%d)", report.GoroutineDelta, report.GoroutinesBefore, report.GoroutinesAfter)
	}
	for stage, summary := range report.Stages {
		if summary.P99 > P99Limit && (stage == "request-authentication" || stage == "complete-challenge" || stage == "complete-same-challenge-200plus" || stage == "present-same-auth-concurrent") {
			t.Fatalf("stage %s P99 = %s, limit %s", stage, summary.P99, P99Limit)
		}
	}
	t.Logf("mixed pass: requests=%d elapsed=%s misses=0 unexpected=0 goroutineDelta=%d finalStats=%+v",
		report.Requests, report.Elapsed, report.GoroutineDelta, report.FinalStats)
}

func TestIssuanceLatencyP99At200Workers(t *testing.T) {
	report, err := RunLatency(context.Background(), 200, 200)
	if err != nil {
		t.Fatalf("RunLatency failed: %v", err)
	}
	if report.AuditError != "" {
		t.Fatalf("latency invariant audit failed: %s", report.AuditError)
	}
	if raceDetectorEnabled {
		t.Logf("race detector enabled: performance threshold is measured without instrumentation; issueP99=%s", report.IssueP99)
	} else if report.IssueP99 > P99Limit {
		t.Fatalf("issue P99 = %s, limit %s; summaries=%+v", report.IssueP99, P99Limit, report.Paths)
	}
	t.Logf("latency pass: samples=%d workers=%d issueP99=%s submitP99=%s requestP99=%s completeP99=%s",
		report.TotalSamples, report.Workers, report.IssueP99,
		report.Paths["submit"].P99, report.Paths["request-authentication"].P99,
		report.Paths["complete-challenge"].P99)
}
