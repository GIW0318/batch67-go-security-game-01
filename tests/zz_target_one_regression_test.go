package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-vulnerability-sla-clock"
)

func zzTargetConfig() impl.Config {
	return impl.Config{
		MaxFindings:        32,
		MaxSeverities:      4,
		MaxOpenPerSeverity: 32,
		FindingRetention:   1,
	}
}

func TestZZTargetOneSameFindingConcurrentClose(t *testing.T) {
	c := impl.NewVulnerabilitySLAClock(zzTargetConfig())
	if _, err := c.SetSeverityPolicy(impl.SeverityPolicy{Severity: "high", SLATicks: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RegisterFinding(impl.FindingSpec{FindingID: "same-id", Severity: "high"}); err != nil {
		t.Fatal(err)
	}

	before := c.Stats()
	const workers = 128
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	successes := 0
	closedErrors := 0
	otherErrors := 0
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			record, err := c.CloseFinding("same-id")
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				successes++
				if record.Status != impl.FindingClosed || record.FindingID != "same-id" {
					t.Errorf("winning record = %+v", record)
				}
				return
			}
			if errors.Is(err, impl.ErrFindingClosed) {
				closedErrors++
				return
			}
			otherErrors++
			t.Errorf("unexpected close error: %v", err)
		}()
	}
	close(start)
	wg.Wait()

	if successes != 1 || closedErrors != workers-1 || otherErrors != 0 {
		t.Fatalf("close outcomes success=%d closed=%d other=%d", successes, closedErrors, otherErrors)
	}
	stats := c.Stats()
	if stats.Closes != before.Closes+1 || stats.Active != before.Active-1 || stats.Findings != before.Findings {
		t.Fatalf("stats after race = %+v before=%+v", stats, before)
	}
	if got := c.SeverityCount("high"); got != 0 {
		t.Fatalf("SeverityCount = %d, want 0", got)
	}
	if got := c.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount = %d, want 0", got)
	}
	if record, ok := c.Finding("same-id"); !ok || record.Status != impl.FindingClosed {
		t.Fatalf("finding = %+v/%v", record, ok)
	}

	for range 8 {
		if _, err := c.CloseFinding("same-id"); !errors.Is(err, impl.ErrFindingClosed) {
			t.Fatalf("repeated close error = %v, want ErrFindingClosed", err)
		}
	}
	rejectedBefore := c.Stats()
	rejectedCalls := []func() error{
		func() error { _, err := c.CloseFinding(""); return err },
		func() error { _, err := c.CloseFinding("missing"); return err },
		func() error { _, err := c.AcknowledgeFinding(""); return err },
		func() error { _, err := c.ReopenFinding(""); return err },
		func() error { _, err := c.RegisterFinding(impl.FindingSpec{}); return err },
		func() error {
			_, err := c.RegisterFinding(impl.FindingSpec{FindingID: "blank-severity", Severity: ""})
			return err
		},
		func() error {
			_, err := c.RegisterFinding(impl.FindingSpec{FindingID: "unknown-severity", Severity: "missing"})
			return err
		},
		func() error {
			_, err := c.SetSeverityPolicy(impl.SeverityPolicy{Severity: "", SLATicks: 1})
			return err
		},
		func() error {
			_, err := c.SetSeverityPolicy(impl.SeverityPolicy{Severity: "zero", SLATicks: 0})
			return err
		},
	}
	for index, call := range rejectedCalls {
		if err := call(); err == nil {
			t.Fatalf("rejected call %d succeeded", index)
		}
	}
	if got := c.Stats(); got != rejectedBefore {
		t.Fatalf("rejected calls changed stats: before=%+v after=%+v", rejectedBefore, got)
	}
	if got := c.SeverityCount("high"); got != 0 || c.ActiveCount() != 0 {
		t.Fatalf("counts changed after rejection: severity=%d active=%d", got, c.ActiveCount())
	}
}

func TestZZTargetOneCompactKeepsActiveFinding(t *testing.T) {
	c := impl.NewVulnerabilitySLAClock(zzTargetConfig())
	if _, err := c.SetSeverityPolicy(impl.SeverityPolicy{Severity: "high", SLATicks: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RegisterFinding(impl.FindingSpec{FindingID: "closed-one", Severity: "high"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RegisterFinding(impl.FindingSpec{FindingID: "active-one", Severity: "high"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CloseFinding("closed-one"); err != nil {
		t.Fatal(err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("generation = %d, want 2", got)
	}
	if report, err := c.Compact(); err != nil || report.ReclaimedFindings != 0 {
		t.Fatalf("boundary compact = %+v, %v", report, err)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("generation = %d, want 3", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatal(err)
	}
	if report.ReclaimedFindings != 1 || report.RemainingFindings != 1 || report.Generation != 3 {
		t.Fatalf("past-window compact = %+v", report)
	}
	if _, ok := c.Finding("closed-one"); ok {
		t.Fatal("closed finding was not reclaimed")
	}
	if record, ok := c.Finding("active-one"); !ok || record.Status != impl.FindingOpen {
		t.Fatalf("active finding = %+v/%v", record, ok)
	}
	if got := c.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount = %d, want 1", got)
	}
	if got := c.SeverityCount("high"); got != 1 {
		t.Fatalf("SeverityCount = %d, want 1", got)
	}
	records := c.FindingsBySeverity("high")
	if len(records) != 1 || records[0].FindingID != "active-one" {
		t.Fatalf("severity list = %+v", records)
	}
	stats := c.Stats()
	if stats.Findings != 1 || stats.Active != 1 || stats.Closes != 1 || stats.ReclaimedFindings != 1 || stats.Compactions != 2 {
		t.Fatalf("stats after compact = %+v", stats)
	}
}
