package task

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-vuln-21"
)

func newGate(t *testing.T) *impl.GraphqlCostGate {
	t.Helper()
	g := impl.NewGraphqlCostGate(impl.DefaultGateConfig())
	if g == nil {
		t.Fatal("NewGraphqlCostGate returned nil")
	}
	return g
}

func mustDefine(t *testing.T, g *impl.GraphqlCostGate, path string, weight int, list bool) {
	t.Helper()
	if err := g.DefineField(impl.FieldSpec{Path: path, Weight: weight, List: list}); err != nil {
		t.Fatalf("DefineField(%q) failed: %v", path, err)
	}
}

func mustAdmit(t *testing.T, g *impl.GraphqlCostGate, client, query string, vars map[string]any, at int64) impl.Decision {
	t.Helper()
	decision, err := g.Admit(impl.Request{Client: client, Query: query, Variables: vars, At: at})
	if err != nil {
		t.Fatalf("Admit(%q) failed: %v", query, err)
	}
	return decision
}

func requireReject(t *testing.T, decision impl.Decision, stage string) {
	t.Helper()
	if decision.Allowed {
		t.Fatalf("decision = %+v, want a rejection", decision)
	}
	if decision.Stage != stage {
		t.Fatalf("decision stage = %q, want %q", decision.Stage, stage)
	}
}

func nestedQuery(depth int) string {
	var b strings.Builder
	b.WriteString("{ ")
	for i := 1; i < depth; i++ {
		fmt.Fprintf(&b, "f%d { ", i)
	}
	fmt.Fprintf(&b, "f%d", depth)
	for i := 1; i < depth; i++ {
		b.WriteString(" }")
	}
	b.WriteString(" }")
	return b.String()
}

func listQuery(page, children int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "{ items(first: %d) {", page)
	for i := 1; i <= children; i++ {
		fmt.Fprintf(&b, " f%d", i)
	}
	b.WriteString(" } }")
	return b.String()
}

func aliasFanoutQuery(count int) string {
	var b strings.Builder
	b.WriteString("{")
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&b, " a%d: viewer { id }", i)
	}
	b.WriteString(" }")
	return b.String()
}

func aliasTotalQuery(count int) string {
	var b strings.Builder
	b.WriteString("{")
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&b, " a%d: f%d", i, i)
	}
	b.WriteString(" }")
	return b.String()
}

func TestCompileSimpleQueryMetrics(t *testing.T) {
	g := newGate(t)
	query := "{ viewer { id name } }"
	doc, err := g.Compile(query, nil)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if doc.Depth != 2 || doc.Complexity != 2 || doc.Fields != 2 || doc.Aliases != 0 {
		t.Fatalf("document = %+v, want depth 2, complexity 2, 2 fields, 0 aliases", doc)
	}
	if len(doc.Operations) != 1 || doc.Operations[0].Depth != 2 {
		t.Fatalf("operations = %+v, want one operation at depth 2", doc.Operations)
	}
	items, err := g.Explain(query, nil)
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("explain items = %d, want 2", len(items))
	}
	if items[0].Path != "viewer" || items[1].Path != "viewer.id" {
		t.Fatalf("explain paths = %q, %q", items[0].Path, items[1].Path)
	}
	if items[0].Cost != 1 || items[1].Cost != 1 {
		t.Fatalf("explain costs = %d, %d, want 1, 1", items[0].Cost, items[1].Cost)
	}
	fp, err := g.Fingerprint(query, nil)
	if err != nil {
		t.Fatalf("Fingerprint failed: %v", err)
	}
	spaced, err := g.Fingerprint("{\n  viewer { id name }\n}", nil)
	if err != nil {
		t.Fatalf("Fingerprint with whitespace failed: %v", err)
	}
	if fp == "" || fp != spaced {
		t.Fatalf("fingerprints = %q and %q, want a stable non-empty digest", fp, spaced)
	}
	if doc.Fingerprint != fp {
		t.Fatalf("document fingerprint = %q, want %q", doc.Fingerprint, fp)
	}
}

func TestCompileAppliesVariableDefault(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	query := "query Q($n: Int = 10) { items(first: $n) { id } }"
	doc, err := g.Compile(query, nil)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if doc.Complexity != 20 || doc.Depth != 2 {
		t.Fatalf("document = %+v, want complexity 20 at depth 2", doc)
	}
}

func TestCompileVariableOverride(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	query := "query Q($n: Int = 10) { items(first: $n) { id } }"
	doc, err := g.Compile(query, map[string]any{"n": 20})
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if doc.Complexity != 40 {
		t.Fatalf("complexity = %d, want 40 from the supplied variable", doc.Complexity)
	}
}

func TestCompileMissingVariableRejected(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	query := "query Q($n: Int) { items(first: $n) { id } }"
	if _, err := g.Compile(query, nil); !errors.Is(err, impl.ErrMissingVariable) {
		t.Fatalf("missing variable error = %v, want ErrMissingVariable", err)
	}
}

func TestCompileSyntaxErrorRejected(t *testing.T) {
	g := newGate(t)
	if _, err := g.Compile("{ viewer { id }", nil); !errors.Is(err, impl.ErrInvalidQuery) {
		t.Fatalf("syntax error = %v, want ErrInvalidQuery", err)
	}
}

func TestCompileQueryTooLargeRejected(t *testing.T) {
	g := newGate(t)
	query := "{ " + strings.Repeat("a", 70000) + " }"
	if _, err := g.Compile(query, nil); !errors.Is(err, impl.ErrQueryTooLarge) {
		t.Fatalf("oversized query error = %v, want ErrQueryTooLarge", err)
	}
}

func TestDepthSixteenAllowed(t *testing.T) {
	g := newGate(t)
	decision := mustAdmit(t, g, "depth-ok", nestedQuery(16), nil, 0)
	if !decision.Allowed {
		t.Fatalf("decision = %+v, want depth 16 allowed", decision)
	}
	if decision.Depth != 16 || decision.Complexity != 16 {
		t.Fatalf("depth/complexity = %d/%d, want 16/16", decision.Depth, decision.Complexity)
	}
	if decision.Remaining != 9984 {
		t.Fatalf("remaining = %d, want 9984", decision.Remaining)
	}
}

func TestDepthSeventeenRejected(t *testing.T) {
	g := newGate(t)
	decision := mustAdmit(t, g, "depth-bad", nestedQuery(17), nil, 0)
	requireReject(t, decision, "depth")
	if decision.Depth != 17 {
		t.Fatalf("reported depth = %d, want 17", decision.Depth)
	}
	if !strings.HasSuffix(decision.Path, "f17") {
		t.Fatalf("reported path = %q, want the deepest field f17", decision.Path)
	}
	if decision.Remaining != 10000 {
		t.Fatalf("remaining after a depth rejection = %d, want 10000", decision.Remaining)
	}
}

func TestComplexityBoundaryAllowed(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	decision := mustAdmit(t, g, "cost-ok", listQuery(100, 99), nil, 0)
	if !decision.Allowed {
		t.Fatalf("decision = %+v, want complexity 10000 allowed", decision)
	}
	if decision.Complexity != 10000 || decision.Cost != 10000 {
		t.Fatalf("complexity/cost = %d/%d, want 10000/10000", decision.Complexity, decision.Cost)
	}
	if decision.Remaining != 0 {
		t.Fatalf("remaining = %d, want 0", decision.Remaining)
	}
}

func TestComplexityOverBudgetRejected(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	decision := mustAdmit(t, g, "cost-bad", listQuery(100, 100), nil, 0)
	requireReject(t, decision, "complexity")
	if decision.Complexity != 10100 {
		t.Fatalf("reported complexity = %d, want 10100", decision.Complexity)
	}
	if decision.Remaining != 10000 {
		t.Fatalf("remaining after a complexity rejection = %d, want 10000", decision.Remaining)
	}
}

func TestAliasFanoutRejected(t *testing.T) {
	g := newGate(t)
	decision := mustAdmit(t, g, "alias-bad", aliasFanoutQuery(5), nil, 0)
	requireReject(t, decision, "alias")
	if decision.Aliases != 5 {
		t.Fatalf("aliases = %d, want 5", decision.Aliases)
	}
	if decision.Path != "viewer" {
		t.Fatalf("path = %q, want viewer", decision.Path)
	}
}

func TestAliasTotalLimitRejected(t *testing.T) {
	g := newGate(t)
	decision := mustAdmit(t, g, "alias-total", aliasTotalQuery(65), nil, 0)
	requireReject(t, decision, "alias")
	if decision.Aliases != 65 {
		t.Fatalf("aliases = %d, want 65", decision.Aliases)
	}
}

func TestFragmentAmplificationRejected(t *testing.T) {
	g := newGate(t)
	query := "fragment F on T { id } { viewer { ...F ...F ...F ...F ...F } }"
	decision := mustAdmit(t, g, "fragment-bad", query, nil, 0)
	requireReject(t, decision, "fragment")
}

func TestFragmentCycleRejected(t *testing.T) {
	g := newGate(t)
	query := "fragment A on T { ...B } fragment B on T { ...A } { viewer { ...A } }"
	if _, err := g.Compile(query, nil); !errors.Is(err, impl.ErrFragmentCycle) {
		t.Fatalf("cycle error = %v, want ErrFragmentCycle", err)
	}
}

func TestRepeatedDirectiveRejected(t *testing.T) {
	g := newGate(t)
	if _, err := g.Compile("{ viewer @cache @cache { id } }", nil); !errors.Is(err, impl.ErrDuplicateDirective) {
		t.Fatalf("duplicate directive error = %v, want ErrDuplicateDirective", err)
	}
}

func TestPaginationCapRejected(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	if _, err := g.Compile("{ items(first: 101) { id } }", nil); !errors.Is(err, impl.ErrPaginationLimit) {
		t.Fatalf("pagination error = %v, want ErrPaginationLimit", err)
	}
}

func TestPaginationBoundaryAllowed(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	doc, err := g.Compile("{ items(first: 100) { id } }", nil)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if doc.Complexity != 200 || doc.Depth != 2 {
		t.Fatalf("document = %+v, want complexity 200 at depth 2", doc)
	}
}

func TestErrorLocationForPagination(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "viewer", 1, false)
	mustDefine(t, g, "orders", 1, true)
	query := "{\n  viewer {\n    orders(first: 101) {\n      id\n    }\n  }\n}"
	decision := mustAdmit(t, g, "locate", query, nil, 0)
	requireReject(t, decision, "pagination")
	if decision.Path != "viewer.orders" {
		t.Fatalf("path = %q, want viewer.orders", decision.Path)
	}
	if decision.Line != 3 || decision.Column != 5 {
		t.Fatalf("location = %d:%d, want 3:5", decision.Line, decision.Column)
	}
}

func TestBatchTooLargeRejected(t *testing.T) {
	g := newGate(t)
	queries := make([]string, 9)
	for i := range queries {
		queries[i] = "{ viewer { id } }"
	}
	_, err := g.AdmitBatch(impl.BatchRequest{Client: "batch-bad", Queries: queries, At: 0})
	if !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("batch size error = %v, want ErrBatchTooLarge", err)
	}
}

func TestBatchAggregateBudgetAtomic(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	query := listQuery(60, 99)
	batch, err := g.AdmitBatch(impl.BatchRequest{Client: "batch-budget", Queries: []string{query, query}, At: 0})
	if err != nil {
		t.Fatalf("AdmitBatch failed: %v", err)
	}
	if batch.Allowed {
		t.Fatalf("batch = %+v, want the aggregate budget rejection", batch)
	}
	if batch.RejectIndex != 1 {
		t.Fatalf("reject index = %d, want 1", batch.RejectIndex)
	}
	if batch.Remaining != 10000 {
		t.Fatalf("remaining after a rejected batch = %d, want 10000", batch.Remaining)
	}
	decision := mustAdmit(t, g, "batch-budget", query, nil, 0)
	if !decision.Allowed || decision.Remaining != 4000 {
		t.Fatalf("single admission = %+v, want allowed with 4000 left", decision)
	}
}

func TestBatchAllowedAggregates(t *testing.T) {
	g := newGate(t)
	query := "{ viewer { id } }"
	batch, err := g.AdmitBatch(impl.BatchRequest{Client: "batch-ok", Queries: []string{query, query}, At: 0})
	if err != nil {
		t.Fatalf("AdmitBatch failed: %v", err)
	}
	if !batch.Allowed || batch.TotalCost != 4 || batch.Remaining != 9996 {
		t.Fatalf("batch = %+v, want allowed with cost 4 and 9996 left", batch)
	}
	if len(batch.Decisions) != 2 {
		t.Fatalf("decisions = %d, want 2", len(batch.Decisions))
	}
}

func TestBatchOperationFailureAtomic(t *testing.T) {
	g := newGate(t)
	batch, err := g.AdmitBatch(impl.BatchRequest{
		Client:  "batch-depth",
		Queries: []string{nestedQuery(17), "{ viewer { id } }"},
		At:      0,
	})
	if err != nil {
		t.Fatalf("AdmitBatch failed: %v", err)
	}
	if batch.Allowed || batch.RejectIndex != 0 {
		t.Fatalf("batch = %+v, want rejection at index 0", batch)
	}
	if batch.Remaining != 10000 {
		t.Fatalf("remaining after a rejected batch = %d, want 10000", batch.Remaining)
	}
	decision := mustAdmit(t, g, "batch-depth", "{ viewer { id } }", nil, 0)
	if !decision.Allowed || decision.Remaining != 9998 {
		t.Fatalf("single admission = %+v, want allowed with 9998 left", decision)
	}
}

func TestConcurrentAdmitLinearized(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	query := listQuery(50, 1)
	const workers = 128
	decisions := make([]impl.Decision, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			decisions[slot], errs[slot] = g.Admit(impl.Request{Client: "concurrent", Query: query, At: 0})
		}(i)
	}
	wg.Wait()
	allowed, budgetRejects := 0, 0
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		switch {
		case decisions[i].Allowed:
			allowed++
		case decisions[i].Stage == "budget":
			budgetRejects++
		default:
			t.Fatalf("worker %d decision = %+v, want allowed or budget rejection", i, decisions[i])
		}
	}
	if allowed != 100 || budgetRejects != 28 {
		t.Fatalf("allowed/rejected = %d/%d, want 100/28", allowed, budgetRejects)
	}
	if budget := g.Budget("concurrent"); budget.Remaining != 0 {
		t.Fatalf("remaining = %d, want 0", budget.Remaining)
	}
	stats := g.Stats()
	if stats.Allowed != 100 || stats.BudgetRejects != 28 {
		t.Fatalf("stats = %+v, want 100 allowed and 28 budget rejections", stats)
	}
}

func TestConcurrentCompileStable(t *testing.T) {
	g := newGate(t)
	query := "{ viewer { id name } }"
	const workers = 128
	docs := make([]impl.Document, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			docs[slot], errs[slot] = g.Compile(query, nil)
		}(i)
	}
	wg.Wait()
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if docs[i].Depth != 2 || docs[i].Complexity != 2 {
			t.Fatalf("worker %d document = %+v, want depth 2 and complexity 2", i, docs[i])
		}
		if docs[i].Fingerprint == "" || docs[i].Fingerprint != docs[0].Fingerprint {
			t.Fatalf("worker %d fingerprint = %q, want %q", i, docs[i].Fingerprint, docs[0].Fingerprint)
		}
	}
}

func TestSnapshotRestoreBudget(t *testing.T) {
	g := newGate(t)
	query := "{ viewer { id } }"
	first := mustAdmit(t, g, "snapshot", query, nil, 0)
	if first.Remaining != 9998 {
		t.Fatalf("remaining = %d, want 9998", first.Remaining)
	}
	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	second := mustAdmit(t, g, "snapshot", query, nil, 0)
	if second.Remaining != 9996 {
		t.Fatalf("remaining = %d, want 9996", second.Remaining)
	}
	if err := g.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if budget := g.Budget("snapshot"); budget.Remaining != 9998 {
		t.Fatalf("remaining after restore = %d, want 9998", budget.Remaining)
	}
}

func TestBudgetWindowRefill(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	query := listQuery(90, 99)
	first := mustAdmit(t, g, "refill", query, nil, 0)
	if first.Remaining != 1000 {
		t.Fatalf("remaining = %d, want 1000", first.Remaining)
	}
	if err := g.Advance(1000); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if got := g.Now(); got != 1000 {
		t.Fatalf("now = %d, want 1000", got)
	}
	budget := g.Budget("refill")
	if budget.Remaining != 10000 || budget.WindowStart != 1000 {
		t.Fatalf("budget = %+v, want a full window starting at 1000", budget)
	}
	if err := g.Advance(900); !errors.Is(err, impl.ErrStaleTick) {
		t.Fatalf("backwards Advance error = %v, want ErrStaleTick", err)
	}
	if _, err := g.Admit(impl.Request{Client: "refill", Query: "{ id }", At: 500}); !errors.Is(err, impl.ErrStaleTick) {
		t.Fatalf("stale request error = %v, want ErrStaleTick", err)
	}
	second := mustAdmit(t, g, "refill", query, nil, 1000)
	if !second.Allowed || second.Remaining != 1000 {
		t.Fatalf("second admission = %+v, want allowed with 1000 left", second)
	}
}

func TestSnapshotBadPayload(t *testing.T) {
	g := newGate(t)
	query := "{ viewer { id } }"
	if decision := mustAdmit(t, g, "bad-snapshot", query, nil, 0); decision.Remaining != 9998 {
		t.Fatalf("remaining = %d, want 9998", decision.Remaining)
	}
	if err := g.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if budget := g.Budget("bad-snapshot"); budget.Remaining != 9998 {
		t.Fatalf("remaining after a failed restore = %d, want 9998", budget.Remaining)
	}
	if got := g.Now(); got != 0 {
		t.Fatalf("now after a failed restore = %d, want 0", got)
	}
}

func TestStatsAndReset(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	requireReject(t, mustAdmit(t, g, "stats", nestedQuery(17), nil, 0), "depth")
	requireReject(t, mustAdmit(t, g, "stats", listQuery(100, 100), nil, 0), "complexity")
	requireReject(t, mustAdmit(t, g, "stats", aliasFanoutQuery(5), nil, 0), "alias")
	if decision := mustAdmit(t, g, "stats", listQuery(100, 99), nil, 0); !decision.Allowed {
		t.Fatalf("boundary admission = %+v, want allowed", decision)
	}
	requireReject(t, mustAdmit(t, g, "stats", "{ id }", nil, 0), "budget")
	stats := g.Stats()
	if stats.Requests != 5 || stats.Allowed != 1 || stats.Rejected != 4 {
		t.Fatalf("stats = %+v, want 5 requests, 1 allowed and 4 rejected", stats)
	}
	if stats.DepthRejects != 1 || stats.ComplexityRejects != 1 || stats.AliasRejects != 1 || stats.BudgetRejects != 1 {
		t.Fatalf("stats = %+v, want one rejection in each exercised category", stats)
	}
	if err := g.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if stats := g.Stats(); stats != (impl.GateStats{}) {
		t.Fatalf("stats after reset = %+v, want zero", stats)
	}
	if budget := g.Budget("stats"); budget.Remaining != 0 {
		t.Fatalf("remaining after reset = %d, want 0", budget.Remaining)
	}
	if got := g.Config().MaxDepth; got != 16 {
		t.Fatalf("max depth after reset = %d, want 16", got)
	}
}

func TestSetLimitsValidation(t *testing.T) {
	g := newGate(t)
	if err := g.SetLimits(impl.GateConfig{}); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("empty config error = %v, want ErrInvalidConfig", err)
	}
	cfg := impl.DefaultGateConfig()
	cfg.MaxDepth = 8
	if err := g.SetLimits(cfg); err != nil {
		t.Fatalf("valid config failed: %v", err)
	}
	if got := g.Config().MaxDepth; got != 8 {
		t.Fatalf("max depth = %d, want 8", got)
	}
}

func TestAdmitLatencyP99(t *testing.T) {
	g := newGate(t)
	query := "{ id }"
	for i := 0; i < 50; i++ {
		if decision := mustAdmit(t, g, "latency", query, nil, 0); !decision.Allowed {
			t.Fatalf("warmup admission = %+v, want allowed", decision)
		}
	}
	const samples = 2000
	durations := make([]time.Duration, 0, samples)
	for i := 0; i < samples; i++ {
		start := time.Now()
		decision := mustAdmit(t, g, "latency", query, nil, 0)
		durations = append(durations, time.Since(start))
		if !decision.Allowed {
			t.Fatalf("admission = %+v, want allowed", decision)
		}
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99 := durations[(samples*99)/100]
	if p99 > 5*time.Millisecond {
		t.Fatalf("p99 = %v, want at most 5ms", p99)
	}
}
