package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-span-tail-sampling"
)

func testSamplerConfig() impl.SamplerConfig {
	return impl.SamplerConfig{
		MaxTraces:        4,
		MaxSpansPerTrace: 6,
		DecisionLatency:  100,
		SamplingBudget:   3,
		RetentionTicks:   50,
	}
}

func newTestSampler(t *testing.T, cfg impl.SamplerConfig) *impl.TailSampler {
	t.Helper()
	return impl.NewTailSampler(cfg)
}

func mustStartTrace(t *testing.T, s *impl.TailSampler, traceID, tenant string, tick int64) impl.Trace {
	t.Helper()
	tr, err := s.StartTrace(traceID, tenant, tick)
	if err != nil {
		t.Fatalf("StartTrace(%q) failed: %v", traceID, err)
	}
	return tr
}

func mustAddSpan(t *testing.T, s *impl.TailSampler, traceID, spanID string, latency int64, isError bool, tick int64) impl.Trace {
	t.Helper()
	tr, err := s.AddSpan(traceID, spanID, "svc", latency, isError, tick)
	if err != nil {
		t.Fatalf("AddSpan(%q) failed: %v", traceID, err)
	}
	return tr
}

func TestNewSamplerStartsEmpty(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	if got := s.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
	if got := s.BudgetRemaining(); got != 3 {
		t.Fatalf("BudgetRemaining() = %d, want 3", got)
	}
	tr := mustStartTrace(t, s, "t1", "tenant-a", 5)
	if tr.TraceID != "t1" || tr.Tenant != "tenant-a" || tr.Spans != 0 ||
		tr.Errors != 0 || tr.MaxLatency != 0 || tr.State != impl.TraceCollecting || tr.LastSeen != 5 {
		t.Fatalf("trace = %+v, want an empty collecting trace", tr)
	}
	if got := s.Stats().Traces; got != 1 {
		t.Fatalf("Stats().Traces = %d, want 1", got)
	}
}

func TestConfigureReplacesSamplerLimits(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	cfg := impl.SamplerConfig{
		MaxTraces:        8,
		MaxSpansPerTrace: 10,
		DecisionLatency:  200,
		SamplingBudget:   5,
		RetentionTicks:   100,
	}
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := s.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		mustStartTrace(t, s, fmt.Sprintf("t-%d", i), "tenant-a", int64(i))
	}
	if got := s.Pending(); got != 6 {
		t.Fatalf("Pending() = %d, want 6", got)
	}
	if got := s.BudgetRemaining(); got != 5 {
		t.Fatalf("BudgetRemaining() = %d, want 5", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	cases := []impl.SamplerConfig{
		{MaxTraces: 0, MaxSpansPerTrace: 6, DecisionLatency: 100, SamplingBudget: 3, RetentionTicks: 50},
		{MaxTraces: 4, MaxSpansPerTrace: 0, DecisionLatency: 100, SamplingBudget: 3, RetentionTicks: 50},
		{MaxTraces: 4, MaxSpansPerTrace: 6, DecisionLatency: 0, SamplingBudget: 3, RetentionTicks: 50},
		{MaxTraces: 4, MaxSpansPerTrace: 6, DecisionLatency: 100, SamplingBudget: -1, RetentionTicks: 50},
		{MaxTraces: 4, MaxSpansPerTrace: 6, DecisionLatency: 100, SamplingBudget: 3, RetentionTicks: 0},
	}
	for i, cfg := range cases {
		if err := s.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := s.Config(); got != testSamplerConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestStartTraceRecordsCollecting(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	mustStartTrace(t, s, "t1", "tenant-a", 5)
	tr, ok := s.TraceOf("t1")
	if !ok || tr.Tenant != "tenant-a" || tr.State != impl.TraceCollecting || tr.LastSeen != 5 {
		t.Fatalf("TraceOf() = %+v/%v, want the collecting trace", tr, ok)
	}
	if got := s.TenantOf("t1"); got != "tenant-a" {
		t.Fatalf("TenantOf() = %q, want tenant-a", got)
	}
	if state, err := s.StateOf("t1"); err != nil || state != impl.TraceCollecting {
		t.Fatalf("StateOf() = %q/%v, want collecting", state, err)
	}
	order := s.Order()
	if len(order) != 1 || order[0] != "t1" {
		t.Fatalf("Order() = %v, want [t1]", order)
	}
	if got := s.Stats().Collecting; got != 1 {
		t.Fatalf("Stats().Collecting = %d, want 1", got)
	}
}

func TestAddSpanAccruesCounters(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	mustStartTrace(t, s, "t1", "tenant-a", 0)
	mustAddSpan(t, s, "t1", "s1", 50, false, 1)
	tr := mustAddSpan(t, s, "t1", "s2", 200, true, 2)
	if tr.Spans != 2 || tr.Errors != 1 || tr.MaxLatency != 200 || tr.LastSeen != 2 {
		t.Fatalf("trace = %+v, want two spans with one error and max latency 200", tr)
	}
	if got := s.SpanCountOf("t1"); got != 2 {
		t.Fatalf("SpanCountOf() = %d, want 2", got)
	}
	if got := s.ErrorCountOf("t1"); got != 1 {
		t.Fatalf("ErrorCountOf() = %d, want 1", got)
	}
	if got := s.MaxLatencyOf("t1"); got != 200 {
		t.Fatalf("MaxLatencyOf() = %d, want 200", got)
	}
	if got := s.Stats().Spans; got != 2 {
		t.Fatalf("Stats().Spans = %d, want 2", got)
	}
}

func TestEndTraceSamplesErrorTrace(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	mustStartTrace(t, s, "t1", "tenant-a", 0)
	mustAddSpan(t, s, "t1", "s1", 50, true, 1)
	decision, err := s.EndTrace("t1")
	if err != nil {
		t.Fatalf("EndTrace failed: %v", err)
	}
	if !decision.Sampled || decision.Reason != "error" || decision.TraceID != "t1" {
		t.Fatalf("decision = %+v, want a sample for the error trace", decision)
	}
	if state, err := s.StateOf("t1"); err != nil || state != impl.TraceSampled {
		t.Fatalf("StateOf() = %q/%v, want sampled", state, err)
	}
	if got := s.BudgetRemaining(); got != 2 {
		t.Fatalf("BudgetRemaining() = %d, want 2", got)
	}
	if got := s.SampledCount(); got != 1 {
		t.Fatalf("SampledCount() = %d, want 1", got)
	}
	if d, ok := s.DecisionOf("t1"); !ok || !d.Sampled || d.Reason != "error" {
		t.Fatalf("DecisionOf() = %+v/%v, want the recorded decision", d, ok)
	}
}

func TestEndTraceSamplesSlowTrace(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	mustStartTrace(t, s, "t1", "tenant-a", 0)
	mustAddSpan(t, s, "t1", "s1", 200, false, 1)
	decision, err := s.EndTrace("t1")
	if err != nil {
		t.Fatalf("EndTrace failed: %v", err)
	}
	if !decision.Sampled || decision.Reason != "latency" {
		t.Fatalf("decision = %+v, want a sample for latency", decision)
	}
	if got := s.BudgetRemaining(); got != 2 {
		t.Fatalf("BudgetRemaining() = %d, want 2", got)
	}
}

func TestEndTraceDropsCleanTrace(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	mustStartTrace(t, s, "t1", "tenant-a", 0)
	mustAddSpan(t, s, "t1", "s1", 10, false, 1)
	decision, err := s.EndTrace("t1")
	if err != nil {
		t.Fatalf("EndTrace failed: %v", err)
	}
	if decision.Sampled || decision.Reason != "clean" {
		t.Fatalf("decision = %+v, want a clean drop", decision)
	}
	if state, err := s.StateOf("t1"); err != nil || state != impl.TraceDropped {
		t.Fatalf("StateOf() = %q/%v, want dropped", state, err)
	}
	if got := s.BudgetRemaining(); got != 3 {
		t.Fatalf("BudgetRemaining() = %d, want the budget untouched", got)
	}
	if got := s.DroppedCount(); got != 1 {
		t.Fatalf("DroppedCount() = %d, want 1", got)
	}
}

func TestStartRejectsDuplicateTrace(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	mustStartTrace(t, s, "t1", "tenant-a", 0)
	if _, err := s.StartTrace("t1", "tenant-b", 1); !errors.Is(err, impl.ErrDuplicateTrace) {
		t.Fatalf("duplicate trace error = %v, want ErrDuplicateTrace", err)
	}
	if got := s.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	if got := s.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestSpanAndEndRejectUnknownTrace(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	if _, err := s.AddSpan("missing", "s1", "svc", 10, false, 1); !errors.Is(err, impl.ErrTraceNotFound) {
		t.Fatalf("add span unknown error = %v, want ErrTraceNotFound", err)
	}
	if _, err := s.EndTrace("missing"); !errors.Is(err, impl.ErrTraceNotFound) {
		t.Fatalf("end unknown error = %v, want ErrTraceNotFound", err)
	}
	if _, ok := s.TraceOf("missing"); ok {
		t.Fatalf("TraceOf(missing) = true, want false")
	}
	if _, ok := s.DecisionOf("missing"); ok {
		t.Fatalf("DecisionOf(missing) = true, want false")
	}
}

func TestAddSpanRejectsDecidedTrace(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	mustStartTrace(t, s, "t1", "tenant-a", 0)
	if _, err := s.EndTrace("t1"); err != nil {
		t.Fatalf("EndTrace failed: %v", err)
	}
	if _, err := s.AddSpan("t1", "s1", "svc", 10, false, 1); !errors.Is(err, impl.ErrTraceClosed) {
		t.Fatalf("add span after decision error = %v, want ErrTraceClosed", err)
	}
	if _, err := s.EndTrace("t1"); !errors.Is(err, impl.ErrTraceClosed) {
		t.Fatalf("second end error = %v, want ErrTraceClosed", err)
	}
	if got := s.SpanCountOf("t1"); got != 0 {
		t.Fatalf("SpanCountOf() = %d, want 0", got)
	}
}

func TestTraceAndSpanCapsEnforced(t *testing.T) {
	cfg := testSamplerConfig()
	cfg.MaxTraces = 2
	cfg.MaxSpansPerTrace = 2
	s := newTestSampler(t, cfg)
	mustStartTrace(t, s, "t1", "tenant-a", 0)
	mustAddSpan(t, s, "t1", "s1", 10, false, 1)
	mustAddSpan(t, s, "t1", "s2", 10, false, 2)
	if _, err := s.AddSpan("t1", "s3", "svc", 10, false, 3); !errors.Is(err, impl.ErrSpanCap) {
		t.Fatalf("span cap error = %v, want ErrSpanCap", err)
	}
	mustStartTrace(t, s, "t2", "tenant-a", 0)
	if _, err := s.StartTrace("t3", "tenant-a", 0); !errors.Is(err, impl.ErrTraceCap) {
		t.Fatalf("trace cap error = %v, want ErrTraceCap", err)
	}
	if _, err := s.EndTrace("t1"); err != nil {
		t.Fatalf("EndTrace failed: %v", err)
	}
	mustStartTrace(t, s, "t3", "tenant-a", 4)
	if got := s.Pending(); got != 2 {
		t.Fatalf("Pending() = %d, want two collecting traces", got)
	}
	if got := s.SpanCountOf("t1"); got != 2 {
		t.Fatalf("SpanCountOf(t1) = %d, want 2", got)
	}
}

func TestSamplingBudgetEnforced(t *testing.T) {
	cfg := testSamplerConfig()
	cfg.SamplingBudget = 1
	s := newTestSampler(t, cfg)
	mustStartTrace(t, s, "t1", "tenant-a", 0)
	mustAddSpan(t, s, "t1", "s1", 10, true, 1)
	first, err := s.EndTrace("t1")
	if err != nil {
		t.Fatalf("EndTrace failed: %v", err)
	}
	if !first.Sampled || first.Reason != "error" {
		t.Fatalf("decision = %+v, want the first error trace sampled", first)
	}
	if got := s.BudgetRemaining(); got != 0 {
		t.Fatalf("BudgetRemaining() = %d, want 0", got)
	}
	mustStartTrace(t, s, "t2", "tenant-a", 2)
	mustAddSpan(t, s, "t2", "s1", 10, true, 3)
	second, err := s.EndTrace("t2")
	if err != nil {
		t.Fatalf("EndTrace failed: %v", err)
	}
	if second.Sampled || second.Reason != "budget" {
		t.Fatalf("decision = %+v, want a budget drop", second)
	}
	if got := s.SampledCount(); got != 1 {
		t.Fatalf("SampledCount() = %d, want 1", got)
	}
	if got := s.DroppedCount(); got != 1 {
		t.Fatalf("DroppedCount() = %d, want 1", got)
	}
}

func TestSnapshotRestoresTracesAndBudget(t *testing.T) {
	s := newTestSampler(t, testSamplerConfig())
	mustStartTrace(t, s, "a", "tenant-a", 0)
	mustAddSpan(t, s, "a", "s1", 10, true, 1)
	if _, err := s.EndTrace("a"); err != nil {
		t.Fatalf("EndTrace failed: %v", err)
	}
	mustStartTrace(t, s, "b", "tenant-b", 2)
	mustAddSpan(t, s, "b", "s1", 20, false, 3)
	mustAddSpan(t, s, "b", "s2", 30, false, 4)
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewTailSampler(testSamplerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	a, ok := restored.TraceOf("a")
	if !ok || a.State != impl.TraceSampled || a.Errors != 1 {
		t.Fatalf("restored trace = %+v/%v, want the sampled error trace", a, ok)
	}
	if d, ok := restored.DecisionOf("a"); !ok || !d.Sampled || d.Reason != "error" {
		t.Fatalf("restored decision = %+v/%v, want the error sample", d, ok)
	}
	b, ok := restored.TraceOf("b")
	if !ok || b.State != impl.TraceCollecting || b.Spans != 2 || b.MaxLatency != 30 {
		t.Fatalf("restored trace = %+v/%v, want the collecting trace", b, ok)
	}
	if got := restored.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}
	if got := restored.BudgetRemaining(); got != 2 {
		t.Fatalf("BudgetRemaining() = %d, want 2", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != "a" || order[1] != "b" {
		t.Fatalf("Order() = %v, want [a b]", order)
	}
}

func TestConcurrentStartDifferentTraces(t *testing.T) {
	cfg := testSamplerConfig()
	cfg.MaxTraces = 16
	s := newTestSampler(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.StartTrace(fmt.Sprintf("con-%02d", i), "tenant-a", 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("StartTrace %d failed: %v", i, err)
		}
	}
	if got := s.Pending(); got != workers {
		t.Fatalf("Pending() = %d, want %d", got, workers)
	}
	if got := s.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := s.TraceOf(fmt.Sprintf("con-%02d", i)); !ok {
			t.Fatalf("trace %d missing after concurrent starts", i)
		}
	}
}
