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

func newGateWithConfig(t *testing.T, cfg impl.GateConfig) *impl.GraphqlCostGate {
	t.Helper()
	g := impl.NewGraphqlCostGate(cfg)
	if g == nil {
		t.Fatal("NewGraphqlCostGate returned nil")
	}
	if err := g.SetLimits(cfg); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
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

func mustAdmitPersisted(t *testing.T, g *impl.GraphqlCostGate, req impl.PersistedRequest) impl.Decision {
	t.Helper()
	decision, err := g.AdmitPersisted(req)
	if err != nil {
		t.Fatalf("AdmitPersisted(%q) failed: %v", req.QueryID, err)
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
	if decision.Reason == "" {
		t.Fatalf("decision = %+v, want a non-empty reason", decision)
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

func aliasListQuery(aliases, children int) string {
	var b strings.Builder
	b.WriteString("{")
	for a := 1; a <= aliases; a++ {
		fmt.Fprintf(&b, " a%d: items(first: 100) {", a)
		for i := 1; i <= children; i++ {
			fmt.Fprintf(&b, " f%d", i)
		}
		b.WriteString(" }")
	}
	b.WriteString(" }")
	return b.String()
}

func variablePageQuery(defaultPage, children int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "query Q($n: Int = %d) { items(first: $n) {", defaultPage)
	for i := 1; i <= children; i++ {
		fmt.Fprintf(&b, " f%d", i)
	}
	b.WriteString(" } }")
	return b.String()
}

func fragmentListQuery(spreads int) string {
	var b strings.Builder
	b.WriteString("fragment F on T { items(first: 100) {")
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&b, " f%d", i)
	}
	b.WriteString(" } } {")
	for i := 0; i < spreads; i++ {
		b.WriteString(" ...F")
	}
	b.WriteString(" }")
	return b.String()
}

func branchingFragments(levels int) string {
	var b strings.Builder
	for i := 1; i <= levels; i++ {
		fmt.Fprintf(&b, "fragment F%d on T {", i)
		if i == levels {
			b.WriteString(" id")
		} else {
			fmt.Fprintf(&b, " ...F%d ...F%d", i+1, i+1)
		}
		b.WriteString(" } ")
	}
	b.WriteString("{ ...F1 }")
	return b.String()
}

func fragmentChain(levels int) string {
	var b strings.Builder
	for i := 1; i <= levels; i++ {
		fmt.Fprintf(&b, "fragment F%d on T {", i)
		if i == levels {
			b.WriteString(" id")
		} else {
			fmt.Fprintf(&b, " ...F%d", i+1)
		}
		b.WriteString(" } ")
	}
	b.WriteString("{ ...F1 }")
	return b.String()
}

func repeatSpreadQuery(spreads int) string {
	var b strings.Builder
	b.WriteString("fragment F on T { id } {")
	for i := 0; i < spreads; i++ {
		b.WriteString(" ...F")
	}
	b.WriteString(" }")
	return b.String()
}

// 1. Compile metrics, explain items and whitespace-stable fingerprints.
func TestCompileMetricsFingerprint(t *testing.T) {
	g := newGate(t)
	query := "{ viewer { id name } }"
	doc, err := g.Compile(query, nil)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if doc.Depth != 2 || doc.Complexity != 3 || doc.Fields != 3 || doc.Aliases != 0 {
		t.Fatalf("document = %+v, want depth 2, complexity 3, 3 fields and 0 aliases", doc)
	}
	if len(doc.Operations) != 1 {
		t.Fatalf("operations = %+v, want exactly one", doc.Operations)
	}
	if op := doc.Operations[0]; op.Depth != 2 || op.Complexity != 3 || op.Fields != 3 {
		t.Fatalf("operation = %+v, want depth 2, complexity 3 and 3 fields", op)
	}
	items, err := g.Explain(query, nil)
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("explain items = %d, want 3", len(items))
	}
	wantPaths := []string{"viewer", "viewer.id", "viewer.name"}
	for i, want := range wantPaths {
		if items[i].Path != want {
			t.Fatalf("item %d path = %q, want %q", i, items[i].Path, want)
		}
		if items[i].Cost != 1 || items[i].Weight != 1 || items[i].Multiplier != 1 {
			t.Fatalf("item %d = %+v, want unit weight and cost", i, items[i])
		}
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

// 2. Variable defaults apply, explicit variables override, missing values fail.
func TestVariableDefaultOverrideAndMissing(t *testing.T) {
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
	overridden, err := g.Compile(query, map[string]any{"n": 20})
	if err != nil {
		t.Fatalf("Compile with override failed: %v", err)
	}
	if overridden.Complexity != 40 {
		t.Fatalf("complexity = %d, want 40 from the supplied variable", overridden.Complexity)
	}
	fpDefault, err := g.Fingerprint(query, nil)
	if err != nil {
		t.Fatalf("Fingerprint default failed: %v", err)
	}
	fpOverride, err := g.Fingerprint(query, map[string]any{"n": 20})
	if err != nil {
		t.Fatalf("Fingerprint override failed: %v", err)
	}
	if fpDefault == fpOverride {
		t.Fatalf("fingerprints = %q, want different digests for different variable values", fpDefault)
	}
	missing := "query Q($n: Int) { items(first: $n) { id } }"
	if _, err := g.Compile(missing, nil); !errors.Is(err, impl.ErrMissingVariable) {
		t.Fatalf("missing variable error = %v, want ErrMissingVariable", err)
	}
}

// 3. Syntax errors, repeated directives and the byte limit are distinct.
func TestInvalidQueryFormsRejected(t *testing.T) {
	g := newGate(t)
	if _, err := g.Compile("{ viewer { id }", nil); !errors.Is(err, impl.ErrInvalidQuery) {
		t.Fatalf("syntax error = %v, want ErrInvalidQuery", err)
	}
	if _, err := g.Compile("{ viewer @cache @cache { id } }", nil); !errors.Is(err, impl.ErrDuplicateDirective) {
		t.Fatalf("duplicate directive error = %v, want ErrDuplicateDirective", err)
	}
	oversized := "{ " + strings.Repeat("a", 70000) + " }"
	if _, err := g.Compile(oversized, nil); !errors.Is(err, impl.ErrQueryTooLarge) {
		t.Fatalf("oversized query error = %v, want ErrQueryTooLarge", err)
	}
}

// 4. Depth 16 is allowed and depth 17 is rejected at the deepest field.
func TestDepthBoundaryAndDeepestPath(t *testing.T) {
	g := newGate(t)
	allowed := mustAdmit(t, g, "depth-ok", nestedQuery(16), nil, 0)
	if !allowed.Allowed {
		t.Fatalf("decision = %+v, want depth 16 allowed", allowed)
	}
	if allowed.Depth != 16 || allowed.Complexity != 16 || allowed.Remaining != 9984 {
		t.Fatalf("decision = %+v, want depth 16, complexity 16 and 9984 left", allowed)
	}
	rejected := mustAdmit(t, g, "depth-bad", nestedQuery(17), nil, 0)
	requireReject(t, rejected, "depth")
	if rejected.Depth != 17 {
		t.Fatalf("reported depth = %d, want 17", rejected.Depth)
	}
	if !strings.HasSuffix(rejected.Path, "f17") {
		t.Fatalf("reported path = %q, want the deepest field f17", rejected.Path)
	}
	if rejected.Remaining != 10000 {
		t.Fatalf("remaining after a depth rejection = %d, want 10000", rejected.Remaining)
	}
}

// 5. Complexity at the 10000 boundary is allowed, one unit over is rejected.
func TestComplexityBoundaryAndExplainMultiplier(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	boundary := listQuery(100, 99)
	items, err := g.Explain(boundary, nil)
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(items) != 100 {
		t.Fatalf("explain items = %d, want 100", len(items))
	}
	if items[0].Path != "items" || items[0].Cost != 100 || items[0].PageSize != 100 || items[0].Multiplier != 100 {
		t.Fatalf("items[0] = %+v, want path items, cost/page/multiplier 100", items[0])
	}
	if items[1].Cost != 100 || items[1].PageSize != 1 || items[1].Multiplier != 100 {
		t.Fatalf("items[1] = %+v, want an inherited multiplier of 100", items[1])
	}
	over := mustAdmit(t, g, "cost-bad", listQuery(100, 100), nil, 0)
	requireReject(t, over, "complexity")
	if over.Complexity != 10100 || over.Remaining != 10000 {
		t.Fatalf("over decision = %+v, want complexity 10100 and 10000 left", over)
	}
	allowed := mustAdmit(t, g, "cost-ok", boundary, nil, 0)
	if !allowed.Allowed || allowed.Complexity != 10000 || allowed.Cost != 10000 || allowed.Remaining != 0 {
		t.Fatalf("boundary decision = %+v, want allowed at complexity 10000 with 0 left", allowed)
	}
}

// 6. Pagination boundaries, illegal arguments and the owning field location.
func TestPaginationBoundaryAndLocation(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "viewer", 1, false)
	mustDefine(t, g, "orders", 1, true)
	query := "{\n  viewer {\n    orders(first: 101) {\n      id\n    }\n  }\n}"
	decision := mustAdmit(t, g, "locate", query, nil, 0)
	requireReject(t, decision, "pagination")
	if decision.Path != "viewer.orders" || decision.Line != 3 || decision.Column != 5 {
		t.Fatalf("location = %s %d:%d, want viewer.orders at 3:5", decision.Path, decision.Line, decision.Column)
	}
	if decision.Remaining != 10000 {
		t.Fatalf("remaining = %d, want 10000", decision.Remaining)
	}
	doc, err := g.Compile("{ orders(first: 100) { id } }", nil)
	if err != nil {
		t.Fatalf("boundary Compile failed: %v", err)
	}
	if doc.Complexity != 200 || doc.Depth != 2 {
		t.Fatalf("document = %+v, want complexity 200 at depth 2", doc)
	}
	bad := []string{
		"{ orders(first: 0) { id } }",
		"{ orders(first: -1) { id } }",
		"{ orders(first: 1, last: 1) { id } }",
	}
	for _, text := range bad {
		if _, err := g.Compile(text, nil); !errors.Is(err, impl.ErrPaginationLimit) {
			t.Fatalf("Compile(%q) error = %v, want ErrPaginationLimit", text, err)
		}
	}
}

// 7. Mutual and self fragment cycles are rejected; Admit reports a policy stage.
func TestFragmentCycleRejected(t *testing.T) {
	g := newGate(t)
	mutual := "fragment A on T { ...B } fragment B on T { ...A } { viewer { ...A } }"
	if _, err := g.Compile(mutual, nil); !errors.Is(err, impl.ErrFragmentCycle) {
		t.Fatalf("mutual cycle error = %v, want ErrFragmentCycle", err)
	}
	self := "fragment A on T { ...A } { viewer { ...A } }"
	if _, err := g.Compile(self, nil); !errors.Is(err, impl.ErrFragmentCycle) {
		t.Fatalf("self cycle error = %v, want ErrFragmentCycle", err)
	}
	decision := mustAdmit(t, g, "cycle", mutual, nil, 0)
	requireReject(t, decision, "fragment")
	if decision.Remaining != 10000 {
		t.Fatalf("remaining = %d, want 10000", decision.Remaining)
	}
	stats := g.Stats()
	if stats.CycleRejects != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one cycle rejection", stats)
	}
}

// 8. A long but acyclic fragment chain is bounded by the nesting depth.
func TestFragmentChainDepthRejected(t *testing.T) {
	g := newGate(t)
	doc, err := g.Compile(fragmentChain(8), nil)
	if err != nil {
		t.Fatalf("chain of 8 failed: %v", err)
	}
	if doc.Complexity != 1 || doc.Depth != 1 {
		t.Fatalf("document = %+v, want one leaf at depth 1", doc)
	}
	if _, err := g.Compile(fragmentChain(9), nil); !errors.Is(err, impl.ErrFragmentDepth) {
		t.Fatalf("chain of 9 error = %v, want ErrFragmentDepth", err)
	}
}

// 9. Fragment expansion count and repeated spreads are both capped.
func TestFragmentExpansionAmplificationRejected(t *testing.T) {
	g := newGate(t)
	doc, err := g.Compile(branchingFragments(6), nil)
	if err != nil {
		t.Fatalf("branching expansion of 63 failed: %v", err)
	}
	if doc.Complexity != 32 {
		t.Fatalf("complexity = %d, want 32 leaf occurrences", doc.Complexity)
	}
	if _, err := g.Compile(branchingFragments(7), nil); !errors.Is(err, impl.ErrFragmentAmplified) {
		t.Fatalf("branching expansion of 127 error = %v, want ErrFragmentAmplified", err)
	}
	if _, err := g.Compile(repeatSpreadQuery(5), nil); !errors.Is(err, impl.ErrFragmentAmplified) {
		t.Fatalf("five spreads error = %v, want ErrFragmentAmplified", err)
	}
	doc, err = g.Compile(repeatSpreadQuery(4), nil)
	if err != nil {
		t.Fatalf("four spreads failed: %v", err)
	}
	if doc.Complexity != 4 {
		t.Fatalf("complexity = %d, want 4 counted expansions", doc.Complexity)
	}
}

// 10. Each fragment spread repays the full field cost, so expansion can cross
// the complexity budget even when the spread count is legal.
func TestFragmentExpansionCostAccounted(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	over := mustAdmit(t, g, "fragment-cost", fragmentListQuery(4), nil, 0)
	requireReject(t, over, "complexity")
	if over.Complexity != 12400 {
		t.Fatalf("complexity = %d, want 12400 from four expanded copies", over.Complexity)
	}
	if over.Remaining != 10000 {
		t.Fatalf("remaining = %d, want 10000", over.Remaining)
	}
	allowed := mustAdmit(t, g, "fragment-cost", fragmentListQuery(3), nil, 0)
	if !allowed.Allowed || allowed.Complexity != 9300 || allowed.Remaining != 700 {
		t.Fatalf("decision = %+v, want complexity 9300 and 700 left", allowed)
	}
}

// 11. Repeated aliases of one field cross the fanout limit.
func TestAliasFanoutRejected(t *testing.T) {
	g := newGate(t)
	over := mustAdmit(t, g, "alias-bad", aliasFanoutQuery(5), nil, 0)
	requireReject(t, over, "alias")
	if over.Aliases != 5 || over.Path != "viewer" {
		t.Fatalf("decision = %+v, want 5 aliases at path viewer", over)
	}
	if over.Remaining != 10000 {
		t.Fatalf("remaining = %d, want 10000", over.Remaining)
	}
	allowed := mustAdmit(t, g, "alias-ok", aliasFanoutQuery(4), nil, 0)
	if !allowed.Allowed || allowed.Complexity != 8 || allowed.Remaining != 9992 {
		t.Fatalf("decision = %+v, want fanout 4 allowed at cost 8", allowed)
	}
}

// 12. The total alias count is capped independently of the fanout.
func TestAliasTotalLimitRejected(t *testing.T) {
	g := newGate(t)
	over := mustAdmit(t, g, "alias-total", aliasTotalQuery(65), nil, 0)
	requireReject(t, over, "alias")
	if over.Aliases != 65 {
		t.Fatalf("aliases = %d, want 65", over.Aliases)
	}
	allowed := mustAdmit(t, g, "alias-total", aliasTotalQuery(64), nil, 0)
	if !allowed.Allowed || allowed.Complexity != 64 || allowed.Remaining != 9936 {
		t.Fatalf("decision = %+v, want 64 aliases allowed at cost 64", allowed)
	}
}

// 13. Aliased list selections are charged separately; deduplicating them
// would let the same field cross the complexity budget.
func TestAliasAmplifiedCostRejected(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	over := mustAdmit(t, g, "alias-cost", aliasListQuery(3, 49), nil, 0)
	requireReject(t, over, "complexity")
	if over.Complexity != 15000 || over.Aliases != 3 {
		t.Fatalf("decision = %+v, want complexity 15000 from 3 aliases", over)
	}
	if over.Remaining != 10000 {
		t.Fatalf("remaining = %d, want 10000", over.Remaining)
	}
	allowed := mustAdmit(t, g, "alias-cost", aliasListQuery(2, 49), nil, 0)
	if !allowed.Allowed || allowed.Complexity != 10000 || allowed.Remaining != 0 {
		t.Fatalf("decision = %+v, want complexity 10000 allowed with 0 left", allowed)
	}
}

// 14. A variable default can amplify pagination into a complexity rejection;
// an explicit smaller value must be honoured.
func TestVariableDefaultAmplificationRejected(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	over := mustAdmit(t, g, "var-default", variablePageQuery(100, 100), nil, 0)
	requireReject(t, over, "complexity")
	if over.Complexity != 10100 || over.Remaining != 10000 {
		t.Fatalf("decision = %+v, want complexity 10100 and 10000 left", over)
	}
	allowed := mustAdmit(t, g, "var-default", variablePageQuery(100, 100), map[string]any{"n": 50}, 0)
	if !allowed.Allowed || allowed.Complexity != 5050 || allowed.Remaining != 4950 {
		t.Fatalf("decision = %+v, want complexity 5050 and 4950 left", allowed)
	}
	boundaryGate := newGate(t)
	mustDefine(t, boundaryGate, "items", 1, true)
	boundary := mustAdmit(t, boundaryGate, "var-default", variablePageQuery(100, 99), nil, 0)
	if !boundary.Allowed || boundary.Complexity != 10000 || boundary.Remaining != 0 {
		t.Fatalf("boundary decision = %+v, want the default to reach exactly 10000", boundary)
	}
}

// 15. Batch aggregate cost reserves atomically and names the crossing index.
func TestBatchAggregateBudgetAtomic(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	query := listQuery(60, 99)
	batch, err := g.AdmitBatch(impl.BatchRequest{Client: "batch-budget", Queries: []string{query, query}, At: 0})
	if err != nil {
		t.Fatalf("AdmitBatch failed: %v", err)
	}
	if batch.Allowed || batch.RejectIndex != 1 || batch.Remaining != 10000 || batch.TotalCost != 0 {
		t.Fatalf("batch = %+v, want rejection at index 1 with no reservation", batch)
	}
	if len(batch.Decisions) != 2 {
		t.Fatalf("decisions = %d, want 2", len(batch.Decisions))
	}
	if batch.Decisions[1].Stage != "budget" || batch.Decisions[1].Reason == "" {
		t.Fatalf("failing decision = %+v, want a budget rejection", batch.Decisions[1])
	}
	decision := mustAdmit(t, g, "batch-budget", query, nil, 0)
	if !decision.Allowed || decision.Remaining != 4000 {
		t.Fatalf("single admission = %+v, want allowed with 4000 left", decision)
	}
}

// 16. One bad member rejects the whole batch and leaves the budget intact.
func TestBatchAliasFailureAtomic(t *testing.T) {
	g := newGate(t)
	queries := []string{"{ viewer { id } }", aliasFanoutQuery(5), "{ viewer { id } }"}
	batch, err := g.AdmitBatch(impl.BatchRequest{Client: "batch-alias", Queries: queries, At: 0})
	if err != nil {
		t.Fatalf("AdmitBatch failed: %v", err)
	}
	if batch.Allowed || batch.RejectIndex != 1 || batch.Remaining != 10000 || batch.TotalCost != 0 {
		t.Fatalf("batch = %+v, want rejection at index 1 with no reservation", batch)
	}
	if len(batch.Decisions) != 3 {
		t.Fatalf("decisions = %d, want 3", len(batch.Decisions))
	}
	if batch.Decisions[1].Stage != "alias" {
		t.Fatalf("failing decision = %+v, want an alias rejection", batch.Decisions[1])
	}
	decision := mustAdmit(t, g, "batch-alias", "{ viewer { id } }", nil, 0)
	if !decision.Allowed || decision.Remaining != 9998 {
		t.Fatalf("single admission = %+v, want allowed with 9998 left", decision)
	}
}

// 17. Batch size, empty batches and variable slice shape are validated, while
// a nil variable slice applies to every query.
func TestBatchSizeAndVariablesValidation(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	queries := make([]string, 9)
	for i := range queries {
		queries[i] = "{ viewer { id } }"
	}
	if _, err := g.AdmitBatch(impl.BatchRequest{Client: "batch-shape", Queries: queries, At: 0}); !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("batch size error = %v, want ErrBatchTooLarge", err)
	}
	if _, err := g.AdmitBatch(impl.BatchRequest{Client: "batch-shape", At: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty batch error = %v, want ErrInvalidRequest", err)
	}
	variableQuery := "query Q($n: Int = 10) { items(first: $n) { id } }"
	if _, err := g.AdmitBatch(impl.BatchRequest{
		Client:    "batch-shape",
		Queries:   []string{variableQuery},
		Variables: []map[string]any{nil, nil},
		At:        0,
	}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("variable shape error = %v, want ErrInvalidRequest", err)
	}
	batch, err := g.AdmitBatch(impl.BatchRequest{
		Client:  "batch-shape",
		Queries: []string{variableQuery, variableQuery},
		At:      0,
	})
	if err != nil {
		t.Fatalf("AdmitBatch with nil variables failed: %v", err)
	}
	if !batch.Allowed || batch.TotalCost != 40 || batch.Remaining != 9960 {
		t.Fatalf("batch = %+v, want allowed with cost 40 and 9960 left", batch)
	}
}

// 18. Config validation, rejection counters and Reset keep configuration,
// field table and persisted cache.
func TestSetLimitsStatsAndReset(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	requireReject(t, mustAdmit(t, g, "stats", nestedQuery(17), nil, 0), "depth")
	requireReject(t, mustAdmit(t, g, "stats", listQuery(100, 100), nil, 0), "complexity")
	requireReject(t, mustAdmit(t, g, "stats", aliasFanoutQuery(5), nil, 0), "alias")
	if decision := mustAdmit(t, g, "stats", "{ id }", nil, 0); !decision.Allowed {
		t.Fatalf("single admission = %+v, want allowed", decision)
	}
	requireReject(t, mustAdmit(t, g, "stats", listQuery(100, 99), nil, 0), "budget")
	stats := g.Stats()
	if stats.Requests != 5 || stats.Allowed != 1 || stats.Rejected != 4 {
		t.Fatalf("stats = %+v, want 5 requests, 1 allowed and 4 rejected", stats)
	}
	if stats.DepthRejects != 1 || stats.ComplexityRejects != 1 || stats.AliasRejects != 1 || stats.BudgetRejects != 1 {
		t.Fatalf("stats = %+v, want one rejection in each exercised category", stats)
	}
	if _, err := g.RegisterPersisted("keep", "{ viewer { id } }"); err != nil {
		t.Fatalf("RegisterPersisted failed: %v", err)
	}
	if err := g.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if after := g.Stats(); after != (impl.GateStats{}) {
		t.Fatalf("stats after reset = %+v, want zero", after)
	}
	if budget := g.Budget("stats"); budget.Remaining != 0 {
		t.Fatalf("remaining after reset = %d, want 0", budget.Remaining)
	}
	if global := g.GlobalBudget(); global.Remaining != 0 {
		t.Fatalf("global remaining after reset = %d, want 0", global.Remaining)
	}
	if got := g.Now(); got != 0 {
		t.Fatalf("now after reset = %d, want 0", got)
	}
	if got := g.Config().MaxDepth; got != 16 {
		t.Fatalf("max depth after reset = %d, want 16", got)
	}
	if kept, ok := g.Persisted("keep"); !ok || kept.Generation != 1 {
		t.Fatalf("persisted entry after reset = %+v, %v, want generation 1", kept, ok)
	}
	if err := g.SetLimits(impl.GateConfig{}); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("empty config error = %v, want ErrInvalidConfig", err)
	}
	zeroGlobal := impl.DefaultGateConfig()
	zeroGlobal.GlobalWindowBudget = 0
	if err := g.SetLimits(zeroGlobal); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero global budget error = %v, want ErrInvalidConfig", err)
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

// 19. Exactly 256 concurrent admissions from one client stop at the client
// budget limit, with no overshoot and explicit budget rejections.
func TestConcurrent256StopsAtClientBudget(t *testing.T) {
	cfg := impl.DefaultGateConfig()
	cfg.GlobalWindowBudget = 20000
	g := newGateWithConfig(t, cfg)
	mustDefine(t, g, "items", 1, true)
	query := listQuery(20, 1)
	const workers = 256
	decisions := make([]impl.Decision, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			decisions[slot], errs[slot] = g.Admit(impl.Request{Client: "burst", Query: query, At: 0})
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
			if decisions[i].Complexity != 40 {
				t.Fatalf("worker %d complexity = %d, want 40", i, decisions[i].Complexity)
			}
		case decisions[i].Stage == "budget":
			budgetRejects++
			if decisions[i].Reason == "" || decisions[i].Remaining != 0 {
				t.Fatalf("worker %d decision = %+v, want an explicit budget rejection", i, decisions[i])
			}
		default:
			t.Fatalf("worker %d decision = %+v, want allowed or budget rejection", i, decisions[i])
		}
	}
	if allowed != 250 || budgetRejects != 6 {
		t.Fatalf("allowed/rejected = %d/%d, want 250/6", allowed, budgetRejects)
	}
	if budget := g.Budget("burst"); budget.Remaining != 0 || budget.Consumed != 10000 {
		t.Fatalf("budget = %+v, want a fully consumed client window", budget)
	}
	if global := g.GlobalBudget(); global.Remaining != 10000 || global.Consumed != 10000 {
		t.Fatalf("global = %+v, want 10000 left after 10000 consumed", global)
	}
	stats := g.Stats()
	if stats.Requests != 256 || stats.Allowed != 250 || stats.Rejected != 6 || stats.BudgetRejects != 6 {
		t.Fatalf("stats = %+v, want 256 requests, 250 allowed and 6 budget rejections", stats)
	}
}

// 20. The shared 10000 window budget caps two clients together even when each
// client budget could still admit more; refill restores both budgets.
func TestGlobalWindowBudgetCapAndRefill(t *testing.T) {
	g := newGate(t)
	mustDefine(t, g, "items", 1, true)
	query := listQuery(20, 1)
	const workers = 260
	clients := []string{"ga", "gb"}
	decisions := make([]impl.Decision, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			decisions[slot], errs[slot] = g.Admit(impl.Request{Client: clients[slot%2], Query: query, At: 0})
		}(i)
	}
	wg.Wait()
	allowed, budgetRejects := 0, 0
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if decisions[i].Allowed {
			allowed++
		} else if decisions[i].Stage == "budget" {
			budgetRejects++
		} else {
			t.Fatalf("worker %d decision = %+v, want allowed or budget rejection", i, decisions[i])
		}
	}
	if allowed != 250 || budgetRejects != 10 {
		t.Fatalf("allowed/rejected = %d/%d, want 250/10 from the shared cap", allowed, budgetRejects)
	}
	global := g.GlobalBudget()
	if global.Remaining != 0 || global.Consumed != 10000 {
		t.Fatalf("global = %+v, want a fully consumed shared window", global)
	}
	sumRemaining := g.Budget("ga").Remaining + g.Budget("gb").Remaining
	if sumRemaining != 10000 {
		t.Fatalf("sum of client remaining = %d, want 10000", sumRemaining)
	}
	if stats := g.Stats(); stats.Allowed != 250 || stats.BudgetRejects != 10 {
		t.Fatalf("stats = %+v, want 250 allowed and 10 budget rejections", stats)
	}
	if err := g.Advance(1000); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if global := g.GlobalBudget(); global.Remaining != 10000 || global.WindowStart != 1000 {
		t.Fatalf("global after refill = %+v, want a full window at 1000", global)
	}
	for _, client := range clients {
		if budget := g.Budget(client); budget.Remaining != 10000 || budget.WindowStart != 1000 {
			t.Fatalf("client %s after refill = %+v, want a full window at 1000", client, budget)
		}
	}
}

// 21. 256 concurrent compiles of one query are stable and fingerprint-equal.
func TestConcurrentCompileStable256(t *testing.T) {
	g := newGate(t)
	query := "{ viewer { id } }"
	const workers = 256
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
		if docs[i].Depth != 2 || docs[i].Complexity != 2 || docs[i].Fields != 2 {
			t.Fatalf("worker %d document = %+v, want depth 2, complexity 2 and 2 fields", i, docs[i])
		}
		if docs[i].Fingerprint == "" || docs[i].Fingerprint != docs[0].Fingerprint {
			t.Fatalf("worker %d fingerprint = %q, want %q", i, docs[i].Fingerprint, docs[0].Fingerprint)
		}
	}
}

// 22. Exhaustion is explicitly rejected, a refill restores both budgets, and
// backwards logical time is rejected.
func TestBudgetExhaustionRefillAndStaleTick(t *testing.T) {
	cfg := impl.DefaultGateConfig()
	cfg.WindowBudget = 3
	cfg.GlobalWindowBudget = 5
	g := newGateWithConfig(t, cfg)
	first := mustAdmit(t, g, "limit", "{ viewer { id } }", nil, 0)
	if !first.Allowed || first.Remaining != 1 {
		t.Fatalf("first admission = %+v, want allowed with 1 left", first)
	}
	second := mustAdmit(t, g, "limit", "{ viewer { id } }", nil, 0)
	requireReject(t, second, "budget")
	if second.Remaining != 1 {
		t.Fatalf("remaining on rejection = %d, want 1", second.Remaining)
	}
	third := mustAdmit(t, g, "limit", "{ id }", nil, 0)
	if !third.Allowed || third.Remaining != 0 {
		t.Fatalf("third admission = %+v, want allowed with 0 left", third)
	}
	fourth := mustAdmit(t, g, "limit", "{ id }", nil, 0)
	requireReject(t, fourth, "budget")
	if fourth.Remaining != 0 {
		t.Fatalf("remaining = %d, want 0", fourth.Remaining)
	}
	if global := g.GlobalBudget(); global.Remaining != 2 {
		t.Fatalf("global = %+v, want 2 left", global)
	}
	if err := g.Advance(1000); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	refilled := mustAdmit(t, g, "limit", "{ viewer { id } }", nil, 1000)
	if !refilled.Allowed || refilled.Remaining != 1 {
		t.Fatalf("refilled admission = %+v, want allowed with 1 left", refilled)
	}
	if budget := g.Budget("limit"); budget.Remaining != 1 || budget.WindowStart != 1000 {
		t.Fatalf("budget = %+v, want the 1000 window with 1 left", budget)
	}
	if global := g.GlobalBudget(); global.Remaining != 3 || global.WindowStart != 1000 {
		t.Fatalf("global = %+v, want the 1000 window with 3 left", global)
	}
	if err := g.Advance(900); !errors.Is(err, impl.ErrStaleTick) {
		t.Fatalf("backwards Advance error = %v, want ErrStaleTick", err)
	}
	if _, err := g.Admit(impl.Request{Client: "limit", Query: "{ id }", At: 500}); !errors.Is(err, impl.ErrStaleTick) {
		t.Fatalf("stale request error = %v, want ErrStaleTick", err)
	}
	stats := g.Stats()
	if stats.Requests != 5 || stats.Allowed != 3 || stats.Rejected != 2 || stats.BudgetRejects != 2 {
		t.Fatalf("stats = %+v, want 5 requests, 3 allowed and 2 budget rejections", stats)
	}
}

// 23. Dual objective: p99 stays under 5ms while every depth and alias
// violation is still rejected. Dropping either check to buy latency fails.
func TestLatencyP99AndAmplificationGuard(t *testing.T) {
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
		decision, err := g.Admit(impl.Request{Client: "latency", Query: query, At: 0})
		durations = append(durations, time.Since(start))
		if err != nil {
			t.Fatalf("sample %d failed: %v", i, err)
		}
		if !decision.Allowed {
			t.Fatalf("sample %d decision = %+v, want allowed", i, decision)
		}
		deep, err := g.Admit(impl.Request{Client: "latency", Query: nestedQuery(17), At: 0})
		if err != nil {
			t.Fatalf("deep probe %d failed: %v", i, err)
		}
		requireReject(t, deep, "depth")
		aliased, err := g.Admit(impl.Request{Client: "latency", Query: aliasFanoutQuery(5), At: 0})
		if err != nil {
			t.Fatalf("alias probe %d failed: %v", i, err)
		}
		requireReject(t, aliased, "alias")
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99 := durations[(samples*99)/100]
	if p99 > 5*time.Millisecond {
		t.Fatalf("p99 = %v, want at most 5ms", p99)
	}
	stats := g.Stats()
	if stats.Allowed != 2050 || stats.DepthRejects != samples || stats.AliasRejects != samples {
		t.Fatalf("stats = %+v, want 2050 allowed and 2000 rejections in each guard category", stats)
	}
}

// 24. A registered persisted query admits with its current generation.
func TestPersistedRegisterAndAdmit(t *testing.T) {
	g := newGate(t)
	entry, err := g.RegisterPersisted("q1", "{ viewer { id } }")
	if err != nil {
		t.Fatalf("RegisterPersisted failed: %v", err)
	}
	if entry.ID != "q1" || entry.Generation != 1 || entry.Query != "{ viewer { id } }" {
		t.Fatalf("entry = %+v, want id q1 at generation 1", entry)
	}
	decision := mustAdmitPersisted(t, g, impl.PersistedRequest{
		Client:     "persist",
		QueryID:    "q1",
		Generation: 1,
		At:         0,
	})
	if !decision.Allowed || decision.Complexity != 2 || decision.Remaining != 9998 {
		t.Fatalf("decision = %+v, want allowed at complexity 2 with 9998 left", decision)
	}
	fp, err := g.Fingerprint(entry.Query, nil)
	if err != nil {
		t.Fatalf("Fingerprint failed: %v", err)
	}
	if decision.Fingerprint != fp {
		t.Fatalf("decision fingerprint = %q, want %q", decision.Fingerprint, fp)
	}
	if budget := g.Budget("persist"); budget.Remaining != 9998 {
		t.Fatalf("budget = %+v, want 9998 left", budget)
	}
	if stats := g.Stats(); stats.Requests != 1 || stats.Allowed != 1 {
		t.Fatalf("stats = %+v, want one allowed request", stats)
	}
	if _, ok := g.Persisted("missing"); ok {
		t.Fatal("Persisted(missing) reported a binding")
	}
}

// 25. Re-registering the same body is idempotent; a different body is a
// conflict and never replaces the binding.
func TestPersistedSameIDDifferentBodyConflict(t *testing.T) {
	g := newGate(t)
	first, err := g.RegisterPersisted("q", "{ viewer { id } }")
	if err != nil {
		t.Fatalf("RegisterPersisted failed: %v", err)
	}
	same, err := g.RegisterPersisted("q", "{\n  viewer { id }\n}")
	if err != nil {
		t.Fatalf("idempotent registration failed: %v", err)
	}
	if same.Generation != first.Generation || same.Query != first.Query {
		t.Fatalf("same entry = %+v, want the original binding at generation 1", same)
	}
	if _, err := g.RegisterPersisted("q", "{ viewer { name } }"); !errors.Is(err, impl.ErrPersistedConflict) {
		t.Fatalf("conflict error = %v, want ErrPersistedConflict", err)
	}
	kept, ok := g.Persisted("q")
	if !ok || kept.Query != first.Query || kept.Generation != first.Generation {
		t.Fatalf("binding after conflict = %+v, %v, want the original body", kept, ok)
	}
	decision := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "conflict", QueryID: "q", Generation: 1, At: 0})
	if !decision.Allowed {
		t.Fatalf("decision = %+v, want the original binding to remain admissible", decision)
	}
}

// 26. Invalidation bumps the generation; stale and unknown identifiers are
// rejected without consuming budget.
func TestPersistedStaleGenerationRejected(t *testing.T) {
	g := newGate(t)
	if _, err := g.RegisterPersisted("q", "{ viewer { id } }"); err != nil {
		t.Fatalf("RegisterPersisted failed: %v", err)
	}
	entry, err := g.InvalidatePersisted("q")
	if err != nil {
		t.Fatalf("InvalidatePersisted failed: %v", err)
	}
	if entry.Generation != 2 {
		t.Fatalf("generation = %d, want 2", entry.Generation)
	}
	stale := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "stale", QueryID: "q", Generation: 1, At: 0})
	requireReject(t, stale, "cache")
	if stale.Remaining != 10000 {
		t.Fatalf("remaining = %d, want 10000", stale.Remaining)
	}
	fresh := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "stale", QueryID: "q", Generation: 2, At: 0})
	if !fresh.Allowed || fresh.Remaining != 9998 {
		t.Fatalf("fresh decision = %+v, want allowed with 9998 left", fresh)
	}
	if stats := g.Stats(); stats.CacheRejects != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one cache rejection", stats)
	}
	if _, err := g.InvalidatePersisted("missing"); !errors.Is(err, impl.ErrUnknownPersisted) {
		t.Fatalf("invalidate unknown error = %v, want ErrUnknownPersisted", err)
	}
	if _, err := g.AdmitPersisted(impl.PersistedRequest{Client: "stale", QueryID: "missing", Generation: 1, At: 0}); !errors.Is(err, impl.ErrUnknownPersisted) {
		t.Fatalf("admit unknown error = %v, want ErrUnknownPersisted", err)
	}
}

// 27. A client-supplied body that differs from the stored body is cache
// pollution and is rejected; a whitespace-equivalent body is accepted.
func TestPersistedBodyMismatchRejected(t *testing.T) {
	g := newGate(t)
	if _, err := g.RegisterPersisted("q", "{ viewer { id } }"); err != nil {
		t.Fatalf("RegisterPersisted failed: %v", err)
	}
	polluted := mustAdmitPersisted(t, g, impl.PersistedRequest{
		Client:     "pollute",
		QueryID:    "q",
		Query:      "{ viewer { name } }",
		Generation: 1,
		At:         0,
	})
	requireReject(t, polluted, "cache")
	if polluted.Remaining != 10000 {
		t.Fatalf("remaining = %d, want 10000", polluted.Remaining)
	}
	matched := mustAdmitPersisted(t, g, impl.PersistedRequest{
		Client:     "pollute",
		QueryID:    "q",
		Query:      "{\n  viewer { id }\n}",
		Generation: 1,
		At:         0,
	})
	if !matched.Allowed || matched.Remaining != 9998 {
		t.Fatalf("matched decision = %+v, want allowed with 9998 left", matched)
	}
	implicit := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "pollute", QueryID: "q", Generation: 1, At: 0})
	if !implicit.Allowed || implicit.Remaining != 9996 {
		t.Fatalf("implicit decision = %+v, want the stored body admitted with 9996 left", implicit)
	}
	if stats := g.Stats(); stats.CacheRejects != 1 {
		t.Fatalf("cache rejects = %d, want 1", stats.CacheRejects)
	}
}

// 28. Snapshot restore preserves persisted bodies and generations while
// dropping entries registered after the snapshot.
func TestPersistedCacheSnapshotRoundTrip(t *testing.T) {
	g := newGate(t)
	if _, err := g.RegisterPersisted("q1", "{ viewer { id } }"); err != nil {
		t.Fatalf("RegisterPersisted q1 failed: %v", err)
	}
	if _, err := g.RegisterPersisted("q2", "{ viewer { name } }"); err != nil {
		t.Fatalf("RegisterPersisted q2 failed: %v", err)
	}
	if _, err := g.InvalidatePersisted("q2"); err != nil {
		t.Fatalf("InvalidatePersisted q2 failed: %v", err)
	}
	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if _, err := g.InvalidatePersisted("q1"); err != nil {
		t.Fatalf("InvalidatePersisted q1 failed: %v", err)
	}
	if _, err := g.RegisterPersisted("q3", "{ id }"); err != nil {
		t.Fatalf("RegisterPersisted q3 failed: %v", err)
	}
	if decision := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "cache", QueryID: "q1", Generation: 2, At: 0}); !decision.Allowed {
		t.Fatalf("mutating admission = %+v, want allowed", decision)
	}
	if err := g.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if budget := g.Budget("cache"); budget.Remaining != 0 {
		t.Fatalf("budget after restore = %+v, want the pre-admission state", budget)
	}
	q1, ok := g.Persisted("q1")
	if !ok || q1.Generation != 1 {
		t.Fatalf("q1 after restore = %+v, %v, want generation 1", q1, ok)
	}
	q2, ok := g.Persisted("q2")
	if !ok || q2.Generation != 2 {
		t.Fatalf("q2 after restore = %+v, %v, want generation 2", q2, ok)
	}
	if _, ok := g.Persisted("q3"); ok {
		t.Fatal("q3 survived a restore from before its registration")
	}
	if decision := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "cache", QueryID: "q1", Generation: 1, At: 0}); !decision.Allowed || decision.Remaining != 9998 {
		t.Fatalf("q1 admission = %+v, want allowed with 9998 left", decision)
	}
	if decision := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "cache", QueryID: "q2", Generation: 2, At: 0}); !decision.Allowed || decision.Remaining != 9996 {
		t.Fatalf("q2 admission = %+v, want allowed with 9996 left", decision)
	}
	stale := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "cache", QueryID: "q2", Generation: 1, At: 0})
	requireReject(t, stale, "cache")
	if stale.Remaining != 9996 {
		t.Fatalf("stale remaining = %d, want 9996", stale.Remaining)
	}
	if _, err := g.AdmitPersisted(impl.PersistedRequest{Client: "cache", QueryID: "q3", Generation: 1, At: 0}); !errors.Is(err, impl.ErrUnknownPersisted) {
		t.Fatalf("q3 admission error = %v, want ErrUnknownPersisted", err)
	}
}

// 29. Failed restores leave clock, budgets, cache generations and counters
// exactly as they were; a later good restore rolls back the whole mutation.
func TestSnapshotRestoreAtomicRollback(t *testing.T) {
	g := newGate(t)
	first := mustAdmit(t, g, "atomic", "{ viewer { id } }", nil, 0)
	if !first.Allowed || first.Remaining != 9998 {
		t.Fatalf("first admission = %+v, want 9998 left", first)
	}
	if err := g.Advance(1000); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	second := mustAdmit(t, g, "atomic", "{ viewer { id } }", nil, 1000)
	if !second.Allowed || second.Remaining != 9998 {
		t.Fatalf("second admission = %+v, want 9998 left", second)
	}
	if _, err := g.RegisterPersisted("p", "{ viewer { name } }"); err != nil {
		t.Fatalf("RegisterPersisted failed: %v", err)
	}
	if _, err := g.InvalidatePersisted("p"); err != nil {
		t.Fatalf("InvalidatePersisted failed: %v", err)
	}
	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := g.Advance(2000); err != nil {
		t.Fatalf("mutating Advance failed: %v", err)
	}
	mutated := mustAdmit(t, g, "atomic", "{ viewer { id name } }", nil, 2000)
	if !mutated.Allowed || mutated.Remaining != 9997 {
		t.Fatalf("mutation = %+v, want 9997 left", mutated)
	}
	if _, err := g.InvalidatePersisted("p"); err != nil {
		t.Fatalf("second InvalidatePersisted failed: %v", err)
	}
	if _, err := g.RegisterPersisted("extra", "{ id }"); err != nil {
		t.Fatalf("RegisterPersisted extra failed: %v", err)
	}
	if err := g.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore(snapshot[:len(snapshot)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated restore error = %v, want ErrBadSnapshot", err)
	}
	if got := g.Now(); got != 2000 {
		t.Fatalf("now after failed restores = %d, want 2000", got)
	}
	if budget := g.Budget("atomic"); budget.Remaining != 9997 || budget.WindowStart != 2000 {
		t.Fatalf("budget after failed restores = %+v, want the mutated state", budget)
	}
	if global := g.GlobalBudget(); global.Remaining != 9997 || global.WindowStart != 2000 {
		t.Fatalf("global after failed restores = %+v, want the mutated state", global)
	}
	entry, ok := g.Persisted("p")
	if !ok || entry.Generation != 3 {
		t.Fatalf("persisted p after failed restores = %+v, %v, want generation 3", entry, ok)
	}
	if _, ok := g.Persisted("extra"); !ok {
		t.Fatal("extra entry disappeared during a failed restore")
	}
	if stats := g.Stats(); stats.Restores != 0 || stats.Allowed != 3 {
		t.Fatalf("stats after failed restores = %+v, want 3 allowed and 0 restores", stats)
	}
	if err := g.Restore(snapshot); err != nil {
		t.Fatalf("good Restore failed: %v", err)
	}
	if got := g.Now(); got != 1000 {
		t.Fatalf("now after restore = %d, want 1000", got)
	}
	if budget := g.Budget("atomic"); budget.Remaining != 9998 || budget.WindowStart != 1000 {
		t.Fatalf("budget after restore = %+v, want 9998 in the 1000 window", budget)
	}
	if global := g.GlobalBudget(); global.Remaining != 9998 || global.WindowStart != 1000 {
		t.Fatalf("global after restore = %+v, want 9998 in the 1000 window", global)
	}
	entry, ok = g.Persisted("p")
	if !ok || entry.Generation != 2 {
		t.Fatalf("persisted p after restore = %+v, %v, want generation 2", entry, ok)
	}
	if _, ok := g.Persisted("extra"); ok {
		t.Fatal("extra survived a restore from before its registration")
	}
	if stats := g.Stats(); stats.Allowed != 2 || stats.Restores != 1 {
		t.Fatalf("stats after restore = %+v, want the snapshot counters plus one restore", stats)
	}
	third := mustAdmit(t, g, "atomic", "{ viewer { id } }", nil, 1000)
	if !third.Allowed || third.Remaining != 9996 {
		t.Fatalf("post-restore admission = %+v, want 9996 left", third)
	}
}

// 30. A full round trip restores per-client budgets, both window starts, the
// shared budget and every cache generation item by item.
func TestSnapshotRestoreFullConsistency(t *testing.T) {
	g := newGate(t)
	a := mustAdmit(t, g, "a", "{ viewer { id } }", nil, 0)
	if !a.Allowed || a.Remaining != 9998 {
		t.Fatalf("client a admission = %+v, want 9998 left", a)
	}
	b := mustAdmit(t, g, "b", "{ viewer { id name } }", nil, 0)
	if !b.Allowed || b.Remaining != 9997 {
		t.Fatalf("client b admission = %+v, want 9997 left", b)
	}
	if _, err := g.RegisterPersisted("p1", "{ viewer { id } }"); err != nil {
		t.Fatalf("RegisterPersisted p1 failed: %v", err)
	}
	if _, err := g.RegisterPersisted("p2", "{ viewer { name } }"); err != nil {
		t.Fatalf("RegisterPersisted p2 failed: %v", err)
	}
	if _, err := g.InvalidatePersisted("p2"); err != nil {
		t.Fatalf("InvalidatePersisted p2 failed: %v", err)
	}
	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := g.Advance(1000); err != nil {
		t.Fatalf("mutating Advance failed: %v", err)
	}
	if decision := mustAdmit(t, g, "a", "{ viewer { id } }", nil, 1000); !decision.Allowed {
		t.Fatalf("mutating admission = %+v, want allowed", decision)
	}
	if _, err := g.InvalidatePersisted("p1"); err != nil {
		t.Fatalf("mutating InvalidatePersisted failed: %v", err)
	}
	if _, err := g.RegisterPersisted("p3", "{ id }"); err != nil {
		t.Fatalf("RegisterPersisted p3 failed: %v", err)
	}
	if err := g.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := g.Now(); got != 0 {
		t.Fatalf("now = %d, want 0", got)
	}
	for _, want := range []struct {
		client    string
		remaining int
	}{{"a", 9998}, {"b", 9997}} {
		budget := g.Budget(want.client)
		if budget.Remaining != want.remaining || budget.WindowStart != 0 {
			t.Fatalf("client %s budget = %+v, want %d in window 0", want.client, budget, want.remaining)
		}
	}
	if global := g.GlobalBudget(); global.Remaining != 9995 || global.WindowStart != 0 {
		t.Fatalf("global = %+v, want 9995 in window 0", global)
	}
	if p1, ok := g.Persisted("p1"); !ok || p1.Generation != 1 {
		t.Fatalf("p1 = %+v, %v, want generation 1", p1, ok)
	}
	if p2, ok := g.Persisted("p2"); !ok || p2.Generation != 2 {
		t.Fatalf("p2 = %+v, %v, want generation 2", p2, ok)
	}
	if _, ok := g.Persisted("p3"); ok {
		t.Fatal("p3 survived a restore from before its registration")
	}
	if got := g.Config().MaxDepth; got != 16 {
		t.Fatalf("max depth = %d, want the restored default", got)
	}
	if decision := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "b", QueryID: "p2", Generation: 2, At: 0}); !decision.Allowed || decision.Remaining != 9995 {
		t.Fatalf("p2 admission = %+v, want allowed with 9995 left", decision)
	}
	stale := mustAdmitPersisted(t, g, impl.PersistedRequest{Client: "b", QueryID: "p2", Generation: 1, At: 0})
	requireReject(t, stale, "cache")
	if stale.Remaining != 9995 {
		t.Fatalf("stale remaining = %d, want 9995", stale.Remaining)
	}
	if decision := mustAdmit(t, g, "a", "{ id }", nil, 0); !decision.Allowed || decision.Remaining != 9997 {
		t.Fatalf("client a admission = %+v, want 9997 left", decision)
	}
	if global := g.GlobalBudget(); global.Remaining != 9992 {
		t.Fatalf("global after post-restore admissions = %+v, want 9992 left", global)
	}
	if stats := g.Stats(); stats.CacheRejects != 1 || stats.Restores != 1 {
		t.Fatalf("stats = %+v, want one cache rejection and one restore", stats)
	}
}
