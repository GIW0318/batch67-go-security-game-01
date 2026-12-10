package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-sast-suppression-index"
)

func testSastConfig() impl.SuppressionConfig {
	return impl.SuppressionConfig{
		MaxSuppressions:   8,
		FingerprintFields: 5,
		PathDepth:         4,
		SweepBudget:       4,
	}
}

func newSastIndex(t *testing.T, cfg impl.SuppressionConfig) *impl.SuppressionIndex {
	t.Helper()
	return impl.NewSuppressionIndex(cfg)
}

func sastFingerprint(suffix string) string {
	return "sql|sink|hash|svc|" + suffix
}

func sastSpan(name string, start, end int) impl.FunctionSpan {
	return impl.FunctionSpan{Name: name, StartLine: start, EndLine: end}
}

func defineSastRule(t *testing.T, index *impl.SuppressionIndex, rule string) {
	t.Helper()
	if err := index.DefineRule(rule); err != nil {
		t.Fatalf("DefineRule(%s): %v", rule, err)
	}
}

func declareSastFile(t *testing.T, index *impl.SuppressionIndex, path string, spans ...impl.FunctionSpan) {
	t.Helper()
	if err := index.DeclareFile(path, spans); err != nil {
		t.Fatalf("DeclareFile(%s): %v", path, err)
	}
}

func addSastSuppression(t *testing.T, index *impl.SuppressionIndex, path string, line int, rule, fingerprint string) impl.Suppression {
	t.Helper()
	suppression, err := index.Suppress(path, line, rule, fingerprint)
	if err != nil {
		t.Fatalf("Suppress(%s, %d, %s, %s): %v", path, line, rule, fingerprint, err)
	}
	return suppression
}

func matchSastSuppression(t *testing.T, index *impl.SuppressionIndex, path string, line int, rule, fingerprint string) (impl.Suppression, bool) {
	t.Helper()
	suppression, hit, err := index.Match(path, line, rule, fingerprint)
	if err != nil {
		t.Fatalf("Match(%s, %d, %s, %s): %v", path, line, rule, fingerprint, err)
	}
	return suppression, hit
}

func TestNewSastIndexStartsEmpty(t *testing.T) {
	cfg := testSastConfig()
	index := newSastIndex(t, cfg)
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh index", got)
	}
	if got := index.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh index", got)
	}
	if got := index.SuppressionCount(); got != 0 {
		t.Fatalf("SuppressionCount() = %d, want no suppressions", got)
	}
	if got := index.FileCount(); got != 0 {
		t.Fatalf("FileCount() = %d, want no files", got)
	}
	if got := index.RuleCount(); got != 0 {
		t.Fatalf("RuleCount() = %d, want no rules", got)
	}
	if got := index.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if got := index.Rules(); len(got) != 0 {
		t.Fatalf("Rules() = %+v, want no rules", got)
	}
	if got := index.Files(); len(got) != 0 {
		t.Fatalf("Files() = %+v, want no files", got)
	}
	if got := index.FileSpans("a.go"); len(got) != 0 {
		t.Fatalf("FileSpans(a.go) = %+v, want no spans", got)
	}
	if got := index.FileRevision("a.go"); got != 0 {
		t.Fatalf("FileRevision(a.go) = %d, want 0", got)
	}
	if _, ok := index.Suppression("a.go", "SQLI", sastFingerprint("v1")); ok {
		t.Fatal("Suppression reported a record that was never registered")
	}
	if got := index.Suppressions(); len(got) != 0 {
		t.Fatalf("Suppressions() = %+v, want none", got)
	}
	if got := index.SuppressionsFor("a.go"); len(got) != 0 {
		t.Fatalf("SuppressionsFor(a.go) = %+v, want none", got)
	}
	stats := index.Stats()
	if stats.Suppressions != 0 || stats.Files != 0 || stats.Rules != 0 || stats.Matches != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh index", stats)
	}
	audit, err := index.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Suppressions != 0 || audit.Files != 0 || audit.Functions != 0 || audit.Rules != 0 || audit.Unscoped != 0 || audit.DuplicateFingerprints != 0 {
		t.Fatalf("Audit() = %+v, want an empty index", audit)
	}
	defineSastRule(t, index, "SQLI")
	if got := index.Rules(); len(got) != 1 || got[0] != "SQLI" {
		t.Fatalf("Rules() = %+v, want SQLI", got)
	}
	if got := index.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() = %d, want 1", got)
	}
	if got := index.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one rule", got)
	}
	stats = index.Stats()
	if stats.Rules != 1 || stats.Revision != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want one rule at revision 1", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testSastConfig()
	index := newSastIndex(t, cfg)
	wider := cfg
	wider.MaxSuppressions = 12
	wider.SweepBudget = 8
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := index.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	defineSastRule(t, index, "SQLI")
	declareSastFile(t, index, "pkg/a.go", sastSpan("f1", 1, 20), sastSpan("f2", 21, 40))
	addSastSuppression(t, index, "pkg/a.go", 12, "SQLI", sastFingerprint("v1"))
	addSastSuppression(t, index, "pkg/a.go", 25, "SQLI", sastFingerprint("v2"))
	tight := wider
	tight.MaxSuppressions = 1
	if err := index.Configure(tight); !errors.Is(err, impl.ErrSuppressionLimit) {
		t.Fatalf("Configure below the suppression count = %v, want ErrSuppressionLimit", err)
	}
	tight = wider
	tight.PathDepth = 1
	if err := index.Configure(tight); !errors.Is(err, impl.ErrPathDepth) {
		t.Fatalf("Configure below the tracked path depth = %v, want ErrPathDepth", err)
	}
	tight = wider
	tight.FingerprintFields = 4
	if err := index.Configure(tight); !errors.Is(err, impl.ErrFingerprintShape) {
		t.Fatalf("Configure against the registered fingerprints = %v, want ErrFingerprintShape", err)
	}
	if got := index.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected configurations = %d, want 2", got)
	}
	if got := index.Revision(); got != 5 {
		t.Fatalf("Revision() after rejected configurations = %d, want 5", got)
	}
	accepted := wider
	accepted.MaxSuppressions = 16
	if err := index.Configure(accepted); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted configurations", got)
	}
	if got := index.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6 after two accepted configurations", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testSastConfig()
	index := newSastIndex(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SuppressionConfig
	}{
		{"zero suppressions", impl.SuppressionConfig{MaxSuppressions: 0, FingerprintFields: 5, PathDepth: 4, SweepBudget: 4}},
		{"negative suppressions", impl.SuppressionConfig{MaxSuppressions: -2, FingerprintFields: 5, PathDepth: 4, SweepBudget: 4}},
		{"zero fields", impl.SuppressionConfig{MaxSuppressions: 8, FingerprintFields: 0, PathDepth: 4, SweepBudget: 4}},
		{"negative fields", impl.SuppressionConfig{MaxSuppressions: 8, FingerprintFields: -1, PathDepth: 4, SweepBudget: 4}},
		{"zero depth", impl.SuppressionConfig{MaxSuppressions: 8, FingerprintFields: 5, PathDepth: 0, SweepBudget: 4}},
		{"negative depth", impl.SuppressionConfig{MaxSuppressions: 8, FingerprintFields: 5, PathDepth: -3, SweepBudget: 4}},
		{"zero budget", impl.SuppressionConfig{MaxSuppressions: 8, FingerprintFields: 5, PathDepth: 4, SweepBudget: 0}},
		{"negative budget", impl.SuppressionConfig{MaxSuppressions: 8, FingerprintFields: 5, PathDepth: 4, SweepBudget: -2}},
	}
	for _, testCase := range cases {
		if err := index.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := index.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.MaxSuppressions = 10
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestDeclareFileTracksFunctionSpans(t *testing.T) {
	index := newSastIndex(t, testSastConfig())
	defineSastRule(t, index, "SQLI")
	defineSastRule(t, index, "XSS")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20), sastSpan("f2", 21, 40))
	spans := index.FileSpans("a.go")
	if len(spans) != 2 || spans[0] != sastSpan("f1", 1, 20) || spans[1] != sastSpan("f2", 21, 40) {
		t.Fatalf("FileSpans(a.go) = %+v, want f1 and f2", spans)
	}
	if got := index.FileRevision("a.go"); got != 1 {
		t.Fatalf("FileRevision(a.go) = %d, want 1", got)
	}
	if got := index.Files(); len(got) != 1 || got[0] != "a.go" {
		t.Fatalf("Files() = %+v, want a.go", got)
	}
	if got := index.FileCount(); got != 1 {
		t.Fatalf("FileCount() = %d, want 1", got)
	}
	stats := index.Stats()
	if stats.Files != 1 || stats.Functions != 2 {
		t.Fatalf("Stats() = %+v, want one file with two functions", stats)
	}
	declareSastFile(t, index, "b.go", sastSpan("f1", 1, 10))
	if got := index.Files(); len(got) != 2 || got[0] != "a.go" || got[1] != "b.go" {
		t.Fatalf("Files() = %+v, want a.go and b.go in ascending order", got)
	}
	if got := index.FileCount(); got != 2 {
		t.Fatalf("FileCount() = %d, want 2", got)
	}
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 15), sastSpan("f3", 16, 30))
	if got := index.FileRevision("a.go"); got != 2 {
		t.Fatalf("FileRevision(a.go) = %d, want 2 after a replacement", got)
	}
	spans = index.FileSpans("a.go")
	if len(spans) != 2 || spans[0].Name != "f1" || spans[1].Name != "f3" || spans[1].EndLine != 30 {
		t.Fatalf("FileSpans(a.go) = %+v, want the replaced ranges", spans)
	}
	invalid := []struct {
		name  string
		path  string
		spans []impl.FunctionSpan
	}{
		{"empty path", "", []impl.FunctionSpan{sastSpan("f1", 1, 10)}},
		{"no spans", "c.go", nil},
		{"empty name", "c.go", []impl.FunctionSpan{sastSpan("", 1, 10)}},
		{"zero start", "c.go", []impl.FunctionSpan{sastSpan("f1", 0, 10)}},
		{"reversed range", "c.go", []impl.FunctionSpan{sastSpan("f1", 6, 5)}},
		{"overlap", "c.go", []impl.FunctionSpan{sastSpan("f1", 1, 15), sastSpan("f2", 14, 30)}},
		{"duplicate name", "c.go", []impl.FunctionSpan{sastSpan("f1", 1, 10), sastSpan("f1", 11, 20)}},
	}
	for _, testCase := range invalid {
		if err := index.DeclareFile(testCase.path, testCase.spans); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("DeclareFile(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if err := index.DeclareFile("a/b/c/d/e.go", []impl.FunctionSpan{sastSpan("f1", 1, 10)}); !errors.Is(err, impl.ErrPathDepth) {
		t.Fatalf("DeclareFile beyond the path depth = %v, want ErrPathDepth", err)
	}
	if got := index.FileRevision("a.go"); got != 2 {
		t.Fatalf("FileRevision(a.go) after rejected declarations = %d, want 2", got)
	}
	dropped, err := index.RemoveFile("b.go")
	if err != nil {
		t.Fatalf("RemoveFile(b.go): %v", err)
	}
	if dropped != 0 {
		t.Fatalf("RemoveFile(b.go) dropped %d suppressions, want 0", dropped)
	}
	if got := index.Files(); len(got) != 1 || got[0] != "a.go" {
		t.Fatalf("Files() after RemoveFile(b.go) = %+v, want a.go", got)
	}
	if _, err := index.RemoveFile("missing.go"); !errors.Is(err, impl.ErrFileUnknown) {
		t.Fatalf("RemoveFile(missing.go) = %v, want ErrFileUnknown", err)
	}
	if got := index.FileRevision("missing.go"); got != 0 {
		t.Fatalf("FileRevision(missing.go) = %d, want 0", got)
	}
}

func TestSuppressAndMatchExactFingerprint(t *testing.T) {
	index := newSastIndex(t, testSastConfig())
	defineSastRule(t, index, "SQLI")
	defineSastRule(t, index, "XSS")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20), sastSpan("f2", 21, 40))
	suppressed := addSastSuppression(t, index, "a.go", 12, "SQLI", sastFingerprint("v1"))
	if suppressed.Path != "a.go" || suppressed.Line != 12 || suppressed.Rule != "SQLI" || suppressed.Fingerprint != sastFingerprint("v1") {
		t.Fatalf("Suppress = %+v, want the registered location", suppressed)
	}
	if suppressed.Function != "f1" || suppressed.Revision != 4 || suppressed.Generation != 1 {
		t.Fatalf("Suppress = %+v, want function f1 at revision 4", suppressed)
	}
	if got := index.SuppressionCount(); got != 1 {
		t.Fatalf("SuppressionCount() = %d, want 1", got)
	}
	if got := index.RuleCount(); got != 2 {
		t.Fatalf("RuleCount() = %d, want 2", got)
	}
	stored, ok := index.Suppression("a.go", "SQLI", sastFingerprint("v1"))
	if !ok || stored.Line != 12 || stored.Function != "f1" {
		t.Fatalf("Suppression(a.go, SQLI) = %+v/%v, want the registered record", stored, ok)
	}
	if got := index.SuppressionsFor("a.go"); len(got) != 1 || got[0].Fingerprint != sastFingerprint("v1") {
		t.Fatalf("SuppressionsFor(a.go) = %+v, want one record", got)
	}
	if got := index.Suppressions(); len(got) != 1 || got[0].Line != 12 {
		t.Fatalf("Suppressions() = %+v, want one record at line 12", got)
	}
	hit, ok := matchSastSuppression(t, index, "a.go", 12, "SQLI", sastFingerprint("v1"))
	if !ok || hit.Line != 12 || hit.Function != "f1" {
		t.Fatalf("Match(a.go, 12) = %+v/%v, want the registered suppression", hit, ok)
	}
	if _, ok := matchSastSuppression(t, index, "a.go", 12, "XSS", sastFingerprint("v1")); ok {
		t.Fatal("Match under a rule without a suppression hit")
	}
	stats := index.Stats()
	if stats.Suppressions != 1 || stats.Matches != 2 || stats.Hits != 1 || stats.Misses != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one hit and one miss", stats)
	}
	audit, err := index.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Suppressions != 1 || audit.Files != 1 || audit.Functions != 2 || audit.Rules != 2 || audit.Unscoped != 0 || audit.DuplicateFingerprints != 0 {
		t.Fatalf("Audit() = %+v, want one suppression inside f1", audit)
	}
	if audit.Bytes <= 0 {
		t.Fatalf("Audit() resident bytes = %d, want a positive size", audit.Bytes)
	}
}

func TestReindexShiftsFileAndSuppressions(t *testing.T) {
	index := newSastIndex(t, testSastConfig())
	defineSastRule(t, index, "SQLI")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20), sastSpan("f2", 21, 40))
	addSastSuppression(t, index, "a.go", 12, "SQLI", sastFingerprint("v1"))
	addSastSuppression(t, index, "a.go", 25, "SQLI", sastFingerprint("v2"))
	report, err := index.Reindex("a.go", 6)
	if err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	if report.Path != "a.go" || report.Shift != 6 || report.Examined != 2 || report.Shifted != 2 {
		t.Fatalf("Reindex = %+v, want two records shifted by six lines", report)
	}
	if report.Revision != 5 || report.Generation != 2 {
		t.Fatalf("Reindex = %+v, want revision 5 at generation 2", report)
	}
	spans := index.FileSpans("a.go")
	if len(spans) != 2 || spans[0] != sastSpan("f1", 7, 26) || spans[1] != sastSpan("f2", 27, 46) {
		t.Fatalf("FileSpans(a.go) = %+v, want the shifted ranges", spans)
	}
	if got := index.FileRevision("a.go"); got != 2 {
		t.Fatalf("FileRevision(a.go) = %d, want 2 after a shift", got)
	}
	first, ok := index.Suppression("a.go", "SQLI", sastFingerprint("v1"))
	if !ok || first.Line != 18 || first.Function != "f1" {
		t.Fatalf("Suppression(a.go, v1) = %+v/%v, want line 18 in f1", first, ok)
	}
	second, ok := index.Suppression("a.go", "SQLI", sastFingerprint("v2"))
	if !ok || second.Line != 31 || second.Function != "f2" {
		t.Fatalf("Suppression(a.go, v2) = %+v/%v, want line 31 in f2", second, ok)
	}
	if got := index.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := index.Stats().Reindexes; got != 1 {
		t.Fatalf("Stats().Reindexes = %d, want 1", got)
	}
	if _, err := index.Reindex("a.go", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Reindex by zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Reindex("a.go", -100); !errors.Is(err, impl.ErrShiftRange) {
		t.Fatalf("Reindex below line 1 = %v, want ErrShiftRange", err)
	}
	if _, err := index.Reindex("missing.go", 2); !errors.Is(err, impl.ErrFileUnknown) {
		t.Fatalf("Reindex of an untracked file = %v, want ErrFileUnknown", err)
	}
	if got := index.Revision(); got != 5 {
		t.Fatalf("Revision() after rejected shifts = %d, want 5", got)
	}
}

func TestRevokeRemovesSuppression(t *testing.T) {
	index := newSastIndex(t, testSastConfig())
	defineSastRule(t, index, "SQLI")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20))
	addSastSuppression(t, index, "a.go", 12, "SQLI", sastFingerprint("v1"))
	addSastSuppression(t, index, "a.go", 15, "SQLI", sastFingerprint("v2"))
	removed, err := index.Revoke("a.go", "SQLI", sastFingerprint("v1"))
	if err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if !removed {
		t.Fatal("Revoke reported no removal for a registered suppression")
	}
	if got := index.SuppressionCount(); got != 1 {
		t.Fatalf("SuppressionCount() = %d, want 1", got)
	}
	if _, ok := index.Suppression("a.go", "SQLI", sastFingerprint("v1")); ok {
		t.Fatal("Suppression still reports the revoked record")
	}
	if _, ok := matchSastSuppression(t, index, "a.go", 12, "SQLI", sastFingerprint("v1")); ok {
		t.Fatal("Match hit a revoked suppression")
	}
	if got := index.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5 after one removal", got)
	}
	removed, err = index.Revoke("a.go", "SQLI", sastFingerprint("v1"))
	if err != nil {
		t.Fatalf("repeated Revoke: %v", err)
	}
	if removed {
		t.Fatal("repeated Revoke reported a removal")
	}
	if got := index.Revision(); got != 5 {
		t.Fatalf("Revision() after a repeated removal = %d, want 5", got)
	}
	again := addSastSuppression(t, index, "a.go", 18, "SQLI", sastFingerprint("v1"))
	if again.Line != 18 || again.Function != "f1" {
		t.Fatalf("Suppress after Revoke = %+v, want a fresh record at line 18", again)
	}
	if got := index.SuppressionCount(); got != 2 {
		t.Fatalf("SuppressionCount() = %d, want 2", got)
	}
	if _, err := index.Revoke("", "SQLI", sastFingerprint("v1")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Revoke with an empty path = %v, want ErrInvalidArgument", err)
	}
}

func TestSuppressRejectsInvalidInput(t *testing.T) {
	index := newSastIndex(t, testSastConfig())
	defineSastRule(t, index, "SQLI")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20))
	cases := []struct {
		name        string
		path        string
		line        int
		rule        string
		fingerprint string
		want        error
	}{
		{"empty path", "", 12, "SQLI", sastFingerprint("v1"), impl.ErrInvalidArgument},
		{"empty rule", "a.go", 12, "", sastFingerprint("v1"), impl.ErrInvalidArgument},
		{"empty fingerprint", "a.go", 12, "SQLI", "", impl.ErrInvalidArgument},
		{"unknown rule", "a.go", 12, "XSS", sastFingerprint("v1"), impl.ErrRuleUndefined},
		{"short fingerprint", "a.go", 12, "SQLI", "sql|sink|hash|svc", impl.ErrFingerprintShape},
		{"long fingerprint", "a.go", 12, "SQLI", "sql|sink|hash|svc|v1|x", impl.ErrFingerprintShape},
		{"zero line", "a.go", 0, "SQLI", sastFingerprint("v1"), impl.ErrInvalidArgument},
		{"outside spans", "a.go", 21, "SQLI", sastFingerprint("v1"), impl.ErrScopeUnknown},
		{"untracked file", "missing.go", 12, "SQLI", sastFingerprint("v1"), impl.ErrFileUnknown},
	}
	for _, testCase := range cases {
		if _, err := index.Suppress(testCase.path, testCase.line, testCase.rule, testCase.fingerprint); !errors.Is(err, testCase.want) {
			t.Fatalf("Suppress(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	if got := index.SuppressionCount(); got != 0 {
		t.Fatalf("SuppressionCount() after rejected writes = %d, want 0", got)
	}
	if got := index.Revision(); got != 2 {
		t.Fatalf("Revision() after rejected writes = %d, want 2", got)
	}
	if got := index.Stats().Rejected; got != int64(len(cases)) {
		t.Fatalf("Stats().Rejected = %d, want %d", got, len(cases))
	}
}

func TestMatchRejectsInvalidQuery(t *testing.T) {
	index := newSastIndex(t, testSastConfig())
	defineSastRule(t, index, "SQLI")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20))
	cases := []struct {
		name        string
		path        string
		line        int
		rule        string
		fingerprint string
		want        error
	}{
		{"empty path", "", 12, "SQLI", sastFingerprint("v1"), impl.ErrInvalidArgument},
		{"empty rule", "a.go", 12, "", sastFingerprint("v1"), impl.ErrInvalidArgument},
		{"empty fingerprint", "a.go", 12, "SQLI", "", impl.ErrInvalidArgument},
		{"short fingerprint", "a.go", 12, "SQLI", "sql|sink|hash|svc", impl.ErrFingerprintShape},
		{"zero line", "a.go", 0, "SQLI", sastFingerprint("v1"), impl.ErrInvalidArgument},
		{"outside spans", "a.go", 21, "SQLI", sastFingerprint("v1"), impl.ErrScopeUnknown},
		{"unknown rule", "a.go", 12, "XSS", sastFingerprint("v1"), impl.ErrRuleUndefined},
		{"untracked file", "missing.go", 12, "SQLI", sastFingerprint("v1"), impl.ErrFileUnknown},
	}
	for _, testCase := range cases {
		if _, _, err := index.Match(testCase.path, testCase.line, testCase.rule, testCase.fingerprint); !errors.Is(err, testCase.want) {
			t.Fatalf("Match(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	if got := index.Revision(); got != 2 {
		t.Fatalf("Revision() after rejected queries = %d, want 2", got)
	}
	if got := index.Stats().Rejected; got != int64(len(cases)) {
		t.Fatalf("Stats().Rejected = %d, want %d", got, len(cases))
	}
	if _, ok := matchSastSuppression(t, index, "a.go", 12, "SQLI", sastFingerprint("v1")); ok {
		t.Fatal("Match hit a fingerprint that was never registered")
	}
	stats := index.Stats()
	if stats.Matches != 1 || stats.Hits != 0 || stats.Misses != 1 {
		t.Fatalf("Stats() = %+v, want one miss and no hit", stats)
	}
}

func TestDuplicateRulesAndFingerprints(t *testing.T) {
	index := newSastIndex(t, testSastConfig())
	defineSastRule(t, index, "SQLI")
	if err := index.DefineRule("SQLI"); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate DefineRule = %v, want ErrRuleExists", err)
	}
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20))
	addSastSuppression(t, index, "a.go", 5, "SQLI", sastFingerprint("v1"))
	if _, err := index.Suppress("a.go", 6, "SQLI", sastFingerprint("v1")); !errors.Is(err, impl.ErrSuppressionExists) {
		t.Fatalf("duplicate Suppress = %v, want ErrSuppressionExists", err)
	}
	defineSastRule(t, index, "XSS")
	addSastSuppression(t, index, "a.go", 6, "XSS", sastFingerprint("v1"))
	declareSastFile(t, index, "b.go", sastSpan("f1", 1, 20))
	addSastSuppression(t, index, "b.go", 5, "SQLI", sastFingerprint("v1"))
	if got := index.SuppressionCount(); got != 3 {
		t.Fatalf("SuppressionCount() = %d, want 3", got)
	}
	dropped, err := index.RemoveFile("a.go")
	if err != nil {
		t.Fatalf("RemoveFile(a.go): %v", err)
	}
	if dropped != 2 {
		t.Fatalf("RemoveFile(a.go) dropped %d suppressions, want 2", dropped)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after dropping records", got)
	}
	if got := index.SuppressionCount(); got != 1 {
		t.Fatalf("SuppressionCount() after RemoveFile = %d, want 1", got)
	}
	if got := index.SuppressionsFor("a.go"); len(got) != 0 {
		t.Fatalf("SuppressionsFor(a.go) = %+v, want none", got)
	}
	if _, err := index.RemoveFile("a.go"); !errors.Is(err, impl.ErrFileUnknown) {
		t.Fatalf("repeated RemoveFile = %v, want ErrFileUnknown", err)
	}
	if _, err := index.Suppress("a.go", 5, "SQLI", sastFingerprint("v2")); !errors.Is(err, impl.ErrFileUnknown) {
		t.Fatalf("Suppress after RemoveFile = %v, want ErrFileUnknown", err)
	}
}

func TestSuppressionCapacity(t *testing.T) {
	cfg := testSastConfig()
	cfg.MaxSuppressions = 3
	index := newSastIndex(t, cfg)
	defineSastRule(t, index, "SQLI")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20))
	for i := 1; i <= 3; i++ {
		addSastSuppression(t, index, "a.go", i+3, "SQLI", sastFingerprint(fmt.Sprintf("v%d", i)))
	}
	if _, err := index.Suppress("a.go", 8, "SQLI", sastFingerprint("v4")); !errors.Is(err, impl.ErrSuppressionLimit) {
		t.Fatalf("Suppress at the capacity = %v, want ErrSuppressionLimit", err)
	}
	if got := index.SuppressionCount(); got != 3 {
		t.Fatalf("SuppressionCount() = %d, want 3", got)
	}
	if got := index.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	removed, err := index.Revoke("a.go", "SQLI", sastFingerprint("v1"))
	if err != nil || !removed {
		t.Fatalf("Revoke = %v/%v, want one removal", removed, err)
	}
	addSastSuppression(t, index, "a.go", 9, "SQLI", sastFingerprint("v4"))
	if got := index.SuppressionCount(); got != 3 {
		t.Fatalf("SuppressionCount() after reuse = %d, want 3", got)
	}
	tighter := cfg
	tighter.MaxSuppressions = 2
	if err := index.Configure(tighter); !errors.Is(err, impl.ErrSuppressionLimit) {
		t.Fatalf("Configure below the suppression count = %v, want ErrSuppressionLimit", err)
	}
	audit, err := index.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Suppressions != 3 || audit.Files != 1 || audit.Unscoped != 0 {
		t.Fatalf("Audit() = %+v, want three scoped suppressions in one file", audit)
	}
}

func TestRebuildStaysWithinBudget(t *testing.T) {
	cfg := testSastConfig()
	cfg.MaxSuppressions = 10
	cfg.SweepBudget = 2
	index := newSastIndex(t, cfg)
	defineSastRule(t, index, "SQLI")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 10), sastSpan("f2", 21, 30))
	for i := 1; i <= 4; i++ {
		addSastSuppression(t, index, "a.go", 21+i, "SQLI", sastFingerprint(fmt.Sprintf("v%d", i)))
	}
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 10))
	first, err := index.Rebuild("a.go")
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.Kept != 0 || first.BudgetLeft != 0 {
		t.Fatalf("Rebuild = %+v, want two of four records inspected and dropped", first)
	}
	if first.Revision != 8 || first.Generation != 2 {
		t.Fatalf("Rebuild = %+v, want revision 8 at generation 2", first)
	}
	if got := index.SuppressionCount(); got != 2 {
		t.Fatalf("SuppressionCount() = %d, want 2", got)
	}
	second, err := index.Rebuild("a.go")
	if err != nil {
		t.Fatalf("second Rebuild: %v", err)
	}
	if second.Examined != 2 || second.Dropped != 2 || second.BudgetLeft != 0 || second.Generation != 3 {
		t.Fatalf("second Rebuild = %+v, want the remaining two dropped at generation 3", second)
	}
	if got := index.SuppressionCount(); got != 0 {
		t.Fatalf("SuppressionCount() after rebuilding = %d, want 0", got)
	}
	empty, err := index.Rebuild("a.go")
	if err != nil {
		t.Fatalf("empty Rebuild: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.BudgetLeft != cfg.SweepBudget || empty.Generation != 3 {
		t.Fatalf("empty Rebuild = %+v, want no change at generation 3", empty)
	}
	if got := index.Revision(); got != 9 {
		t.Fatalf("Revision() = %d, want 9 after two changing rebuilds", got)
	}
	if got := index.Stats().Rebuilds; got != 2 {
		t.Fatalf("Stats().Rebuilds = %d, want 2 changing passes", got)
	}
	if _, err := index.Rebuild("missing.go"); !errors.Is(err, impl.ErrFileUnknown) {
		t.Fatalf("Rebuild of an untracked file = %v, want ErrFileUnknown", err)
	}
}

func TestSnapshotRoundTripKeepsIndex(t *testing.T) {
	cfg := testSastConfig()
	index := newSastIndex(t, cfg)
	defineSastRule(t, index, "SQLI")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20))
	addSastSuppression(t, index, "a.go", 12, "SQLI", sastFingerprint("v1"))
	if _, err := index.Reindex("a.go", 6); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	data, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSuppressionIndex(impl.SuppressionConfig{
		MaxSuppressions:   1,
		FingerprintFields: 2,
		PathDepth:         1,
		SweepBudget:       1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	if got := fresh.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() after restore = %d, want 1", got)
	}
	if got := fresh.FileCount(); got != 1 {
		t.Fatalf("FileCount() after restore = %d, want 1", got)
	}
	if got := fresh.FileRevision("a.go"); got != 1 {
		t.Fatalf("FileRevision(a.go) after restore = %d, want 1", got)
	}
	spans := fresh.FileSpans("a.go")
	if len(spans) != 1 || spans[0] != sastSpan("f1", 7, 26) {
		t.Fatalf("FileSpans(a.go) after restore = %+v, want the shifted range", spans)
	}
	stored, ok := fresh.Suppression("a.go", "SQLI", sastFingerprint("v1"))
	if !ok || stored.Line != 18 || stored.Function != "f1" {
		t.Fatalf("Suppression after restore = %+v/%v, want line 18 in f1", stored, ok)
	}
	hit, ok := matchSastSuppression(t, fresh, "a.go", 18, "SQLI", sastFingerprint("v1"))
	if !ok || hit.Line != 18 {
		t.Fatalf("Match after restore = %+v/%v, want the restored suppression", hit, ok)
	}
	added := addSastSuppression(t, fresh, "a.go", 19, "SQLI", sastFingerprint("v2"))
	if added.Function != "f1" || added.Revision != 5 {
		t.Fatalf("Suppress after restore = %+v, want a new f1 record at revision 5", added)
	}
	stats := fresh.Stats()
	if stats.Suppressions != 2 || stats.Files != 1 || stats.Rules != 1 || stats.Revision != 5 || stats.Generation != 2 {
		t.Fatalf("Stats() after restore = %+v, want two suppressions at revision 5", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	index := newSastIndex(t, testSastConfig())
	defineSastRule(t, index, "SQLI")
	declareSastFile(t, index, "a.go", sastSpan("f1", 1, 20))
	addSastSuppression(t, index, "a.go", 12, "SQLI", sastFingerprint("v1"))
	if _, err := index.Reindex("a.go", 6); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	good, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-suppression-index"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := index.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := index.SuppressionCount(); got != 1 {
			t.Fatalf("SuppressionCount() after payload %d = %d, want 1", i, got)
		}
		if got := index.Generation(); got != 2 {
			t.Fatalf("Generation() after payload %d = %d, want 2", i, got)
		}
		if got := index.Revision(); got != 4 {
			t.Fatalf("Revision() after payload %d = %d, want 4", i, got)
		}
		if got := index.Config(); got != testSastConfig() {
			t.Fatalf("Config() after payload %d = %+v, want the live bounds", i, got)
		}
		if _, ok := matchSastSuppression(t, index, "a.go", 18, "SQLI", sastFingerprint("v1")); !ok {
			t.Fatalf("Match after payload %d missed the live suppression", i)
		}
	}
	if err := index.Restore(good); err != nil {
		t.Fatalf("Restore of a complete payload: %v", err)
	}
	if got := index.SuppressionCount(); got != 1 {
		t.Fatalf("SuppressionCount() after a complete restore = %d, want 1", got)
	}
	addSastSuppression(t, index, "a.go", 20, "SQLI", sastFingerprint("v2"))
	if got := index.SuppressionCount(); got != 2 {
		t.Fatalf("SuppressionCount() after a new record = %d, want 2", got)
	}
}

func TestParallelSuppressDistinctFiles(t *testing.T) {
	cfg := testSastConfig()
	cfg.MaxSuppressions = 64
	index := newSastIndex(t, cfg)
	defineSastRule(t, index, "SQLI")
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			path := fmt.Sprintf("file-%02d.go", n)
			if err := index.DeclareFile(path, []impl.FunctionSpan{sastSpan("f1", 1, 10)}); err != nil {
				failures <- fmt.Errorf("DeclareFile(%s): %w", path, err)
				return
			}
			if _, err := index.Suppress(path, 5, "SQLI", sastFingerprint(fmt.Sprintf("v%d", n))); err != nil {
				failures <- fmt.Errorf("Suppress(%s): %w", path, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel registration: %v", err)
	}
	if got := index.FileCount(); got != 6 {
		t.Fatalf("FileCount() = %d, want 6", got)
	}
	if got := index.SuppressionCount(); got != 6 {
		t.Fatalf("SuppressionCount() = %d, want 6", got)
	}
	files := index.Files()
	if len(files) != 6 || files[0] != "file-00.go" || files[5] != "file-05.go" {
		t.Fatalf("Files() = %+v, want six ascending paths", files)
	}
	for i := 0; i < 6; i++ {
		path := fmt.Sprintf("file-%02d.go", i)
		records := index.SuppressionsFor(path)
		if len(records) != 1 || records[0].Line != 5 || records[0].Function != "f1" {
			t.Fatalf("SuppressionsFor(%s) = %+v, want one record in f1", path, records)
		}
		if _, ok := matchSastSuppression(t, index, path, 5, "SQLI", sastFingerprint(fmt.Sprintf("v%d", i))); !ok {
			t.Fatalf("Match(%s) missed the registered suppression", path)
		}
	}
	if got := index.Revision(); got != 13 {
		t.Fatalf("Revision() = %d, want 13 after one rule and twelve writes", got)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	stats := index.Stats()
	if stats.Files != 6 || stats.Suppressions != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six files and six suppressions", stats)
	}
}
