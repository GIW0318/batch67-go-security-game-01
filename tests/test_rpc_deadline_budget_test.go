package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-rpc-deadline-budget"
)

func testDeadlineConfig() impl.DeadlineConfig {
	return impl.DeadlineConfig{
		MaxCalls:      4,
		DefaultBudget: 1000,
		MaxHops:       3,
		MaxRetries:    2,
	}
}

func newTestPlanner(t *testing.T, cfg impl.DeadlineConfig) *impl.DeadlinePlanner {
	t.Helper()
	return impl.NewDeadlinePlanner(cfg)
}

func mustBegin(t *testing.T, p *impl.DeadlinePlanner, id, root string, budget int64) impl.Call {
	t.Helper()
	c, err := p.Begin(id, root, budget)
	if err != nil {
		t.Fatalf("Begin(%q, %q, %d) failed: %v", id, root, budget, err)
	}
	return c
}

func TestNewPlannerStartsEmpty(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	if got := p.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if got := p.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	c := mustBegin(t, p, "c1", "/api/search", 100)
	if c.ID != "c1" || c.Root != "/api/search" || c.Budget != 100 || c.Remaining != 100 ||
		c.Hops != 0 || c.Retries != 0 || c.State != impl.CallActive {
		t.Fatalf("call = %+v, want a fresh active call with a budget of 100", c)
	}
	if got := p.Stats().Calls; got != 1 {
		t.Fatalf("Stats().Calls = %d, want 1", got)
	}
}

func TestConfigureReplacesPlannerLimits(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	cfg := impl.DeadlineConfig{
		MaxCalls:      8,
		DefaultBudget: 2000,
		MaxHops:       10,
		MaxRetries:    5,
	}
	if err := p.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := p.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		mustBegin(t, p, fmt.Sprintf("c-%d", i), "/api", 100)
	}
	if got := p.ActiveCount(); got != 6 {
		t.Fatalf("ActiveCount() = %d, want 6", got)
	}
	if got := p.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	cases := []impl.DeadlineConfig{
		{MaxCalls: 0, DefaultBudget: 1000, MaxHops: 3, MaxRetries: 2},
		{MaxCalls: 4, DefaultBudget: 0, MaxHops: 3, MaxRetries: 2},
		{MaxCalls: 4, DefaultBudget: 1000, MaxHops: 0, MaxRetries: 2},
		{MaxCalls: 4, DefaultBudget: 1000, MaxHops: 3, MaxRetries: 0},
	}
	for i, cfg := range cases {
		if err := p.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := p.Config(); got != testDeadlineConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestBeginRecordsBudget(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	mustBegin(t, p, "c1", "/api/search", 250)
	c, ok := p.CallOf("c1")
	if !ok || c.Budget != 250 || c.Remaining != 250 || c.Root != "/api/search" {
		t.Fatalf("CallOf() = %+v/%v, want the recorded call", c, ok)
	}
	if got := p.BudgetOf("c1"); got != 250 {
		t.Fatalf("BudgetOf() = %d, want 250", got)
	}
	if got := p.RemainingOf("c1"); got != 250 {
		t.Fatalf("RemainingOf() = %d, want 250", got)
	}
	if got := p.Stats().Active; got != 1 {
		t.Fatalf("Stats().Active = %d, want 1", got)
	}
}

func TestHopDeductsBudget(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	mustBegin(t, p, "c1", "/api", 100)
	c, err := p.Hop("c1", 30)
	if err != nil {
		t.Fatalf("Hop failed: %v", err)
	}
	if c.Remaining != 70 || c.Hops != 1 || c.State != impl.CallActive {
		t.Fatalf("call = %+v, want 70 remaining after one hop", c)
	}
	if got := p.HopsOf("c1"); got != 1 {
		t.Fatalf("HopsOf() = %d, want 1", got)
	}
	stats := p.Stats()
	if stats.Hops != 1 || stats.Spent != 30 {
		t.Fatalf("stats = %+v, want one hop costing 30", stats)
	}
}

func TestRetryDeductsBudget(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	mustBegin(t, p, "c1", "/api", 100)
	c, err := p.Retry("c1", 40)
	if err != nil {
		t.Fatalf("Retry failed: %v", err)
	}
	if c.Remaining != 60 || c.Retries != 1 || c.Hops != 0 {
		t.Fatalf("call = %+v, want 60 remaining after one retry", c)
	}
	if got := p.RetriesOf("c1"); got != 1 {
		t.Fatalf("RetriesOf() = %d, want 1", got)
	}
	if got := p.Stats().Spent; got != 40 {
		t.Fatalf("Stats().Spent = %d, want 40", got)
	}
}

func TestFinishClosesCall(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	mustBegin(t, p, "c1", "/api", 100)
	c, err := p.Finish("c1", true)
	if err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if c.State != impl.CallSucceeded {
		t.Fatalf("call = %+v, want the succeeded state", c)
	}
	if got := p.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if state, err := p.StateOf("c1"); err != nil || state != impl.CallSucceeded {
		t.Fatalf("StateOf() = %q/%v, want succeeded", state, err)
	}
	if _, err := p.Hop("c1", 10); !errors.Is(err, impl.ErrCallClosed) {
		t.Fatalf("hop after finish error = %v, want ErrCallClosed", err)
	}
	if got := p.Stats().Succeeded; got != 1 {
		t.Fatalf("Stats().Succeeded = %d, want 1", got)
	}
}

func TestBeginRejectsDuplicateCall(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	mustBegin(t, p, "c1", "/api", 100)
	if _, err := p.Begin("c1", "/other", 50); !errors.Is(err, impl.ErrDuplicateCall) {
		t.Fatalf("duplicate call error = %v, want ErrDuplicateCall", err)
	}
	if got := p.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	if got := p.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestBeginRejectsBadIdentity(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	cases := []struct {
		id     string
		root   string
		budget int64
	}{
		{"", "/api", 100},
		{"c1", "", 100},
		{"c1", "/api", 0},
		{"c1", "/api", -1},
	}
	for i, tc := range cases {
		if _, err := p.Begin(tc.id, tc.root, tc.budget); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Begin error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := p.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestHopRejectsOverBudget(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	mustBegin(t, p, "c1", "/api", 50)
	if _, err := p.Hop("c1", 60); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("over budget error = %v, want ErrBudgetExceeded", err)
	}
	if got := p.RemainingOf("c1"); got != 50 {
		t.Fatalf("RemainingOf() = %d, want 50", got)
	}
	if got := p.HopsOf("c1"); got != 0 {
		t.Fatalf("HopsOf() = %d, want 0", got)
	}
	if got := p.Stats().Spent; got != 0 {
		t.Fatalf("Stats().Spent = %d, want 0", got)
	}
}

func TestRetryRejectsBeyondLimit(t *testing.T) {
	cfg := testDeadlineConfig()
	cfg.MaxRetries = 1
	p := newTestPlanner(t, cfg)
	mustBegin(t, p, "c1", "/api", 100)
	if _, err := p.Retry("c1", 10); err != nil {
		t.Fatalf("Retry failed: %v", err)
	}
	if _, err := p.Retry("c1", 10); !errors.Is(err, impl.ErrRetryLimit) {
		t.Fatalf("retry limit error = %v, want ErrRetryLimit", err)
	}
	if got := p.RetriesOf("c1"); got != 1 {
		t.Fatalf("RetriesOf() = %d, want 1", got)
	}
	if got := p.RemainingOf("c1"); got != 90 {
		t.Fatalf("RemainingOf() = %d, want 90", got)
	}
}

func TestCallCapEnforced(t *testing.T) {
	cfg := testDeadlineConfig()
	cfg.MaxCalls = 2
	p := newTestPlanner(t, cfg)
	mustBegin(t, p, "c1", "/api", 100)
	mustBegin(t, p, "c2", "/api", 100)
	if _, err := p.Begin("c3", "/api", 100); !errors.Is(err, impl.ErrCallCap) {
		t.Fatalf("begin over cap error = %v, want ErrCallCap", err)
	}
	if got := p.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() = %d, want 2", got)
	}
	if _, err := p.Finish("c1", true); err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	mustBegin(t, p, "c3", "/api", 100)
	if got := p.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() = %d, want the capacity to be reused", got)
	}
}

func TestHopLimitEnforced(t *testing.T) {
	cfg := testDeadlineConfig()
	cfg.MaxHops = 2
	p := newTestPlanner(t, cfg)
	mustBegin(t, p, "c1", "/api", 100)
	for i := 0; i < 2; i++ {
		if _, err := p.Hop("c1", 10); err != nil {
			t.Fatalf("Hop %d failed: %v", i, err)
		}
	}
	if _, err := p.Hop("c1", 10); !errors.Is(err, impl.ErrHopLimit) {
		t.Fatalf("hop limit error = %v, want ErrHopLimit", err)
	}
	if got := p.HopsOf("c1"); got != 2 {
		t.Fatalf("HopsOf() = %d, want 2", got)
	}
	if got := p.RemainingOf("c1"); got != 80 {
		t.Fatalf("RemainingOf() = %d, want 80", got)
	}
}

func TestSnapshotRestoresCalls(t *testing.T) {
	p := newTestPlanner(t, testDeadlineConfig())
	mustBegin(t, p, "a", "/api/search", 200)
	if _, err := p.Hop("a", 30); err != nil {
		t.Fatalf("Hop failed: %v", err)
	}
	if _, err := p.Retry("a", 20); err != nil {
		t.Fatalf("Retry failed: %v", err)
	}
	mustBegin(t, p, "b", "/api/fetch", 100)
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDeadlinePlanner(testDeadlineConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	a, ok := restored.CallOf("a")
	if !ok || a.Remaining != 150 || a.Hops != 1 || a.Retries != 1 || a.State != impl.CallActive {
		t.Fatalf("restored call = %+v/%v, want the active call with 150 remaining", a, ok)
	}
	b, ok := restored.CallOf("b")
	if !ok || b.Budget != 100 || b.Remaining != 100 {
		t.Fatalf("restored call = %+v/%v, want the untouched call", b, ok)
	}
	if got := restored.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() = %d, want 2", got)
	}
	if got := restored.Stats().Spent; got != 50 {
		t.Fatalf("Stats().Spent = %d, want 50", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != "a" || order[1] != "b" {
		t.Fatalf("Order() = %v, want [a b]", order)
	}
}

func TestConcurrentBeginDifferentCalls(t *testing.T) {
	cfg := testDeadlineConfig()
	cfg.MaxCalls = 16
	p := newTestPlanner(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = p.Begin(fmt.Sprintf("con-%02d", i), "/api", 50)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Begin %d failed: %v", i, err)
		}
	}
	if got := p.ActiveCount(); got != workers {
		t.Fatalf("ActiveCount() = %d, want %d", got, workers)
	}
	if got := p.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := p.CallOf(fmt.Sprintf("con-%02d", i)); !ok {
			t.Fatalf("call %d missing after concurrent begins", i)
		}
	}
}
