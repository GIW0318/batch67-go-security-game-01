package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-vuln-03"
)

func idnConfig() impl.IdnConfig {
	return impl.IdnConfig{
		MaxSegmentRunes: 64,
		MaxCandidates:   8,
		MaxDistance:     1,
		MaxEdits:        64,
	}
}

func newGate() *impl.IdnHomographGate {
	return impl.NewIdnHomographGate(idnConfig())
}

func newGateWith(cfg impl.IdnConfig) *impl.IdnHomographGate {
	return impl.NewIdnHomographGate(cfg)
}

func defaultBrands() []impl.BrandEntry {
	return []impl.BrandEntry{
		{Brand: "apple", Tld: "com"},
		{Brand: "paypal", Tld: "com"},
		{Brand: "example", Tld: "com"},
	}
}

func mustPublishBrands(t *testing.T, g *impl.IdnHomographGate, entries []impl.BrandEntry) string {
	t.Helper()
	generation, err := g.PublishBrands(entries)
	if err != nil {
		t.Fatalf("PublishBrands failed: %v", err)
	}
	if generation == "" {
		t.Fatal("PublishBrands returned an empty generation")
	}
	return generation
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestConfigAndPublishValidation(t *testing.T) {
	g := newGate()
	if got := g.Config(); got != idnConfig() {
		t.Fatalf("Config = %+v, want %+v", got, idnConfig())
	}
	if _, err := g.PublishBrands(nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty brand list error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.PublishBrands([]impl.BrandEntry{{Brand: "", Tld: "com"}}); !errors.Is(err, impl.ErrInvalidBrand) {
		t.Fatalf("blank brand error = %v, want ErrInvalidBrand", err)
	}
	if _, err := g.PublishBrands([]impl.BrandEntry{{Brand: "apple", Tld: ""}}); !errors.Is(err, impl.ErrInvalidBrand) {
		t.Fatalf("blank tld error = %v, want ErrInvalidBrand", err)
	}
	dup := []impl.BrandEntry{{Brand: "apple", Tld: "com"}, {Brand: "Apple", Tld: "COM"}}
	if _, err := g.PublishBrands(dup); !errors.Is(err, impl.ErrDuplicateBrand) {
		t.Fatalf("duplicate brand error = %v, want ErrDuplicateBrand", err)
	}
	first := mustPublishBrands(t, g, defaultBrands())
	second := mustPublishBrands(t, g, defaultBrands())
	if first == second {
		t.Fatalf("generation %q was reused for a new snapshot", first)
	}
	if got := g.Generation(); got != second {
		t.Fatalf("Generation = %q, want %q", got, second)
	}
}

func TestNormalizeStripsInvisibleCharacters(t *testing.T) {
	g := newGate()
	for input, want := range map[string]string{
		"PAYPAL":        "paypal",
		"pay\u200bpal":  "paypal",
		"apple\u200d":   "apple",
		"\uff41pple":    "apple",
		"ex\ufe0fample": "example",
	} {
		got, err := g.Normalize(input)
		if err != nil {
			t.Fatalf("Normalize(%q) failed: %v", input, err)
		}
		if got != want {
			t.Fatalf("Normalize(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNormalizeSegmentBudget(t *testing.T) {
	cfg := idnConfig()
	cfg.MaxSegmentRunes = 4
	g := newGateWith(cfg)
	mustPublishBrands(t, g, defaultBrands())
	if _, err := g.Normalize("abcde"); !errors.Is(err, impl.ErrSegmentBudget) {
		t.Fatalf("over long segment error = %v, want ErrSegmentBudget", err)
	}
	if _, err := g.Evaluate("abcdef.com"); !errors.Is(err, impl.ErrSegmentBudget) {
		t.Fatalf("over long domain segment error = %v, want ErrSegmentBudget", err)
	}
	if stats := g.Stats(); stats.BudgetRejections != 1 {
		t.Fatalf("budget rejections = %d, want the evaluate rejection counted", stats.BudgetRejections)
	}
}

func TestSkeletonMapsConfusables(t *testing.T) {
	g := newGate()
	mustPublishBrands(t, g, defaultBrands())
	cases := map[string]string{
		"\u0430pple":       "apple",
		"p\u0430yp\u0430l": "paypal",
		"ap\u200bple":      "apple",
		"ex\u0430mple":     "example",
	}
	for input, want := range cases {
		got, err := g.Skeleton(input)
		if err != nil {
			t.Fatalf("Skeleton(%q) failed: %v", input, err)
		}
		if got != want {
			t.Fatalf("Skeleton(%q) = %q, want %q", input, got, want)
		}
	}
	brand, distance, approx, err := g.BrandDistance("\u0430pple", "com")
	if err != nil {
		t.Fatalf("BrandDistance failed: %v", err)
	}
	if brand != "apple" || distance != 0 || !approx {
		t.Fatalf("BrandDistance = %q/%d/%v, want apple at distance 0", brand, distance, approx)
	}
}

func TestScriptsClassification(t *testing.T) {
	g := newGate()
	cases := map[string][]string{
		"abc":                {"Latin"},
		"\u0430\u0431\u0432": {"Cyrillic"},
		"\u03b1\u03b2\u03b3": {"Greek"},
		"\u4e2d\u6587":       {"Han"},
	}
	for input, want := range cases {
		got, err := g.Scripts(input)
		if err != nil {
			t.Fatalf("Scripts(%q) failed: %v", input, err)
		}
		if len(got) != len(want) {
			t.Fatalf("Scripts(%q) = %v, want %v", input, got, want)
		}
		for _, script := range want {
			if !contains(got, script) {
				t.Fatalf("Scripts(%q) = %v, want %v", input, got, want)
			}
		}
	}
	mixed, err := g.Scripts("ab\u0432")
	if err != nil {
		t.Fatalf("Scripts on a mixed segment failed: %v", err)
	}
	if !contains(mixed, "Latin") || !contains(mixed, "Cyrillic") {
		t.Fatalf("Scripts(abв) = %v, want both Latin and Cyrillic", mixed)
	}
}

func TestRoundTripStableAndPunycode(t *testing.T) {
	g := newGate()
	ascii, err := g.RoundTrip("example")
	if err != nil || ascii != "example" {
		t.Fatalf("RoundTrip(example) = %q/%v, want example", ascii, err)
	}
	encoded, err := g.RoundTrip("xn--80ak6aa92e")
	if err != nil {
		t.Fatalf("RoundTrip on a punycode label failed: %v", err)
	}
	if encoded != "xn--80ak6aa92e" {
		t.Fatalf("RoundTrip(xn--80ak6aa92e) = %q, want the same label", encoded)
	}
	if _, err := g.RoundTrip("xn--zz"); !errors.Is(err, impl.ErrPunycodeRoundTrip) {
		t.Fatalf("malformed punycode error = %v, want ErrPunycodeRoundTrip", err)
	}
}

func TestEvaluatePlainBrandIsNormal(t *testing.T) {
	g := newGate()
	mustPublishBrands(t, g, defaultBrands())
	verdict, err := g.Evaluate("apple.com")
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if verdict.Result != impl.ResultNormal || verdict.MixedScript || !verdict.RoundTrip {
		t.Fatalf("verdict = %+v, want a normal plain brand domain", verdict)
	}
	if verdict.Brand != "apple" || verdict.Distance != 0 {
		t.Fatalf("brand match = %q/%d, want apple at distance 0", verdict.Brand, verdict.Distance)
	}
	if len(verdict.SkeletonSegments) != 2 || verdict.SkeletonSegments[0] != "apple" {
		t.Fatalf("skeleton segments = %v, want apple and com", verdict.SkeletonSegments)
	}
}

func TestEvaluateMixedScriptBrandIsHomograph(t *testing.T) {
	g := newGate()
	mustPublishBrands(t, g, defaultBrands())
	verdict, err := g.Evaluate("\u0430pple.com")
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if verdict.Result != impl.ResultHomograph {
		t.Fatalf("verdict = %+v, want a homograph verdict", verdict)
	}
	if !verdict.MixedScript || !verdict.BrandApprox {
		t.Fatalf("verdict flags = %+v, want mixed script and brand approximation", verdict)
	}
	if verdict.Brand != "apple" || verdict.Distance != 0 {
		t.Fatalf("brand match = %q/%d, want apple at distance 0", verdict.Brand, verdict.Distance)
	}
	second, err := g.Evaluate("p\u0430yp\u0430l.com")
	if err != nil {
		t.Fatalf("second Evaluate failed: %v", err)
	}
	if second.Result != impl.ResultHomograph || second.Brand != "paypal" {
		t.Fatalf("second verdict = %+v, want a paypal homograph", second)
	}
	if stats := g.Stats(); stats.Homographs != 2 || stats.MixedScriptHits != 2 {
		t.Fatalf("stats = %+v, want two homographs", stats)
	}
}

func TestEvaluatePureForeignBrandIsNormal(t *testing.T) {
	g := newGate()
	mustPublishBrands(t, g, defaultBrands())
	verdict, err := g.Evaluate("\u0430\u0440\u0440\u04cf\u0435.com")
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if verdict.Result != impl.ResultNormal {
		t.Fatalf("verdict = %+v, want a pure foreign domain to stay normal", verdict)
	}
	if verdict.MixedScript {
		t.Fatalf("verdict = %+v, want no mixed script flag", verdict)
	}
	if !verdict.BrandApprox || verdict.Brand != "apple" {
		t.Fatalf("verdict = %+v, want the skeleton to approximate apple", verdict)
	}
}

func TestEvaluatePunycodeFailureRejected(t *testing.T) {
	g := newGate()
	mustPublishBrands(t, g, defaultBrands())
	if _, err := g.Evaluate("xn--zz.com"); !errors.Is(err, impl.ErrPunycodeRoundTrip) {
		t.Fatalf("malformed punycode domain error = %v, want ErrPunycodeRoundTrip", err)
	}
	if stats := g.Stats(); stats.Rejected != 1 {
		t.Fatalf("rejected count = %d, want 1", stats.Rejected)
	}
}

func TestBrandSnapshotGenerationInvalidatesVerdicts(t *testing.T) {
	g := newGate()
	first := mustPublishBrands(t, g, defaultBrands())
	verdict, err := g.Evaluate("\u0430pple.com")
	if err != nil || verdict.Result != impl.ResultHomograph {
		t.Fatalf("baseline verdict = %+v/%v, want a homograph", verdict, err)
	}
	if cached, ok := g.VerdictOf("\u0430pple.com"); !ok || cached.Result != impl.ResultHomograph {
		t.Fatalf("cached verdict = %+v/%v, want the homograph", cached, ok)
	}
	second := mustPublishBrands(t, g, []impl.BrandEntry{{Brand: "example", Tld: "com"}})
	if second == first {
		t.Fatalf("brand snapshot generation %q did not change", first)
	}
	replayed, err := g.Evaluate("\u0430pple.com")
	if err != nil {
		t.Fatalf("re-evaluation failed: %v", err)
	}
	if replayed.Result != impl.ResultNormal {
		t.Fatalf("verdict after the snapshot change = %+v, want a normal verdict", replayed)
	}
	replayedAgain, err := g.Evaluate("\u0430pple.com")
	if err != nil || replayedAgain.Result != impl.ResultNormal {
		t.Fatalf("second re-evaluation = %+v/%v, want the recomputed normal verdict", replayedAgain, err)
	}
}

func TestCandidateBudget(t *testing.T) {
	cfg := idnConfig()
	cfg.MaxCandidates = 2
	g := newGateWith(cfg)
	brands := []impl.BrandEntry{
		{Brand: "apple", Tld: "com"},
		{Brand: "paypal", Tld: "com"},
		{Brand: "example", Tld: "com"},
		{Brand: "sample", Tld: "com"},
	}
	mustPublishBrands(t, g, brands)
	if _, err := g.Evaluate("apple.com"); !errors.Is(err, impl.ErrCandidateBudget) {
		t.Fatalf("candidate budget error = %v, want ErrCandidateBudget", err)
	}
	if stats := g.Stats(); stats.BudgetRejections != 1 {
		t.Fatalf("budget rejections = %d, want 1", stats.BudgetRejections)
	}
}

func TestEditBudget(t *testing.T) {
	cfg := idnConfig()
	cfg.MaxEdits = 0
	g := newGateWith(cfg)
	mustPublishBrands(t, g, defaultBrands())
	if _, err := g.Evaluate("appl3.com"); !errors.Is(err, impl.ErrEditBudget) {
		t.Fatalf("edit budget error = %v, want ErrEditBudget", err)
	}
}

func TestSnapshotRestoreKeepsBrands(t *testing.T) {
	g := newGate()
	generation := mustPublishBrands(t, g, defaultBrands())
	if verdict, err := g.Evaluate("\u0430pple.com"); err != nil || verdict.Result != impl.ResultHomograph {
		t.Fatalf("baseline verdict = %+v/%v, want a homograph", verdict, err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	target := newGate()
	if err := target.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := target.Generation(); got != generation {
		t.Fatalf("restored generation = %q, want %q", got, generation)
	}
	if stats := target.Stats(); stats.SnapshotGeneration != generation {
		t.Fatalf("stats snapshot generation = %q, want %q", stats.SnapshotGeneration, generation)
	}
	if _, ok := target.VerdictOf("\u0430pple.com"); ok {
		t.Fatal("restore kept a verdict computed under the old snapshot")
	}
	verdict, err := target.Evaluate("\u0430pple.com")
	if err != nil || verdict.Result != impl.ResultHomograph {
		t.Fatalf("verdict after restore = %+v/%v, want the same homograph", verdict, err)
	}
	if plain, err := target.Evaluate("example.com"); err != nil || plain.Result != impl.ResultNormal {
		t.Fatalf("plain brand verdict after restore = %+v/%v, want normal", plain, err)
	}
}

func TestRestoreRejectsMalformed(t *testing.T) {
	g := newGate()
	mustPublishBrands(t, g, defaultBrands())
	before := g.Stats()
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not a brand snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if after := g.Stats(); after != before {
		t.Fatalf("stats after failed restores = %+v, want %+v", after, before)
	}
	verdict, err := g.Evaluate("apple.com")
	if err != nil || verdict.Result != impl.ResultNormal {
		t.Fatalf("verdict after failed restores = %+v/%v, want the previous brand snapshot intact", verdict, err)
	}
}
