package task

import (
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-vuln-03"
)

var runtimeAcceptBrands = []impl.BrandEntry{
	{Brand: "apple", Tld: "com"},
	{Brand: "paypal", Tld: "com"},
	{Brand: "example", Tld: "com"},
	{Brand: "google", Tld: "com"},
	{Brand: "microsoft", Tld: "com"},
	{Brand: "amazon", Tld: "com"},
	{Brand: "netflix", Tld: "com"},
	{Brand: "github", Tld: "com"},
}

func runtimeAcceptConfig() impl.IdnConfig {
	return impl.IdnConfig{
		MaxSegmentRunes: 64,
		MaxCandidates:   8,
		MaxDistance:     1,
		MaxEdits:        64,
	}
}

func newRuntimeAcceptGate(t *testing.T) *impl.IdnHomographGate {
	t.Helper()
	gate := impl.NewIdnHomographGate(runtimeAcceptConfig())
	if _, err := gate.PublishBrands(runtimeAcceptBrands); err != nil {
		t.Fatalf("PublishBrands(runtime brands): %v", err)
	}
	return gate
}

var runtimeAttackReplacements = map[rune][]string{
	'a': {"\u0430", "\u03b1"},
	'b': {"\u0432", "\u03b2"},
	'c': {"\u0441"},
	'd': {"\u0501", "\u03b4"},
	'e': {"\u0435", "\u03b5"},
	'g': {"\u0491"},
	'h': {"\u043d"},
	'i': {"\u0456", "\u03b9"},
	'k': {"\u043a", "\u03ba"},
	'l': {"\u04cf", "\u03bb"},
	'm': {"\u043c", "\u03bc"},
	'n': {"\u03b7"},
	'o': {"\u043e", "\u03bf"},
	'p': {"\u0440", "\u03c0"},
	'r': {"\u0440"},
	's': {"\u03c2"},
	't': {"\u0442", "\u03c4"},
	'u': {"\u03c5"},
	'y': {"\u0443"},
	'f': {"\u03c6"},
	'x': {"\u0445", "\u03c7"},
	'z': {"\u03b6"},
}

func runtimeUniqueDomains(domains []string) []string {
	seen := make(map[string]struct{}, len(domains))
	result := make([]string, 0, len(domains))
	for _, domain := range domains {
		if _, ok := seen[domain]; ok {
			continue
		}
		seen[domain] = struct{}{}
		result = append(result, domain)
	}
	return result
}

func buildRuntimeAttackDomains() []string {
	domains := []string{
		"\u0430pple.com",
		"\u0430\u200bpple.com",
		"p\u0430yp\u0430l.com",
		"p\u200b\u0430yp\u0430l.com",
		"ex\u0430mple.com",
		"ex\ufe0f\u0430mple.com",
		"xn--pple-43d.com",
		"xn--pypl-53dc.com",
		"xn--exmple-4nf.com",
	}

	for _, brand := range runtimeAcceptBrands {
		runes := []rune(brand.Brand)
		for position, letter := range runes {
			replacements := runtimeAttackReplacements[letter]
			for _, replacement := range replacements {
				mutated := append([]rune(nil), runes...)
				mutated[position] = []rune(replacement)[0]
				domains = append(domains, string(mutated)+".com")

				withZeroWidth := append(append([]rune(nil), mutated[:position+1]...), '\u200b')
				withZeroWidth = append(withZeroWidth, mutated[position+1:]...)
				domains = append(domains, string(withZeroWidth)+".com")
			}
		}
	}
	return runtimeUniqueDomains(domains)
}

func buildRuntimeForeignDomains() []string {
	domains := []string{
		"\u03b1\u03c0\u03c0\u03bb\u03b5.com",
		"\u0430\u0440\u0440\u04cf\u0435.com",
		"\u0430\u0440\u0440\u04cf\u03b5.com",
		"\u03b5\u03bb\u03bb\u03ac\u03b4\u03b1.com",
		"\u043f\u0440\u0438\u0432\u0435\u0442.com",
		"\u043c\u043e\u0441\u043a\u0432\u0430.com",
		"\u044f\u043d\u0434\u0435\u043a\u0441.com",
		"\u03b1\u03b2\u03b3.com",
		"xn--80ak6aa92e.com",
		"xn--mxairta.com",
		"xn--qxa9vtba92e.com",
	}

	for _, brand := range runtimeAcceptBrands {
		var foreignWord []rune
		for _, letter := range brand.Brand {
			replacements := runtimeAttackReplacements[letter]
			if len(replacements) > 0 {
				foreignWord = append(foreignWord, []rune(replacements[0])[0])
			} else {
				foreignWord = append(foreignWord, '\u0430')
			}
		}
		domains = append(domains, string(foreignWord)+".com")

		var greekWord []rune
		for _, letter := range brand.Brand {
			replacements := runtimeAttackReplacements[letter]
			if len(replacements) > 1 {
				greekWord = append(greekWord, []rune(replacements[1])[0])
			} else if len(replacements) == 1 {
				greekWord = append(greekWord, []rune(replacements[0])[0])
			} else {
				greekWord = append(greekWord, '\u03b1')
			}
		}
		domains = append(domains, string(greekWord)+".com")
	}

	rng := rand.New(rand.NewSource(74316))
	foreignAlphabet := []rune("\u03b1\u03b2\u03b3\u03b4\u03b5\u03b6\u03b7\u03b8\u03b9\u03ba\u03bb\u03bc\u03bd\u03be\u03bf\u03c0\u03c1\u03c3\u03c4\u03c5\u03c6\u03c7\u03c8\u03c9\u0430\u0431\u0432\u0433\u0434\u0435\u0436\u0437\u0438\u0439\u043a\u043b\u043c\u043d\u043e\u043f\u0440\u0441\u0442\u0443\u0444\u0445\u0446\u0447\u0448\u0449\u044a\u044b\u044c\u044d\u044e\u044f\u04cf")
	for index := 0; index < 512; index++ {
		length := 4 + rng.Intn(9)
		word := make([]rune, length)
		for position := range word {
			word[position] = foreignAlphabet[rng.Intn(len(foreignAlphabet))]
		}
		domains = append(domains, string(word)+".com")
	}
	return runtimeUniqueDomains(domains)
}

func buildRuntimePlainDomains() []string {
	domains := []string{"APPLE.COM", "Apple.Com", "apple.com.", "www.apple.com", "random-legitimate-site-123.com", "example.org"}
	for _, brand := range runtimeAcceptBrands {
		domains = append(domains, brand.Brand+".com")
	}
	return runtimeUniqueDomains(domains)
}

func buildRuntimeBadRoundTripDomains() []string {
	return []string{
		"xn--zz.com",
		"xn--.com",
		"xn--0.com",
		"xn--abc!.com",
		"xn--80ak6aa92.com",
		"xn--bcher-kv.com",
		"xn--pple-43.com",
		"apple.xn--zz",
		"www.xn--zz.com",
		"xn--zz.apple",
	}
}

func runtimeOutcomeOf(gate *impl.IdnHomographGate, domain string) string {
	verdict, err := gate.Evaluate(domain)
	if err != nil {
		switch {
		case errors.Is(err, impl.ErrPunycodeRoundTrip):
			return "error:punycode"
		case errors.Is(err, impl.ErrSegmentBudget):
			return "error:segment-budget"
		case errors.Is(err, impl.ErrCandidateBudget):
			return "error:candidate-budget"
		case errors.Is(err, impl.ErrEditBudget):
			return "error:edit-budget"
		case errors.Is(err, impl.ErrInvalidDomain):
			return "error:invalid-domain"
		default:
			return "error:other"
		}
	}
	return verdict.Result
}

func TestRuntimeAcceptanceAccuracyThresholds(t *testing.T) {
	gate := newRuntimeAcceptGate(t)
	attacks := buildRuntimeAttackDomains()
	foreign := buildRuntimeForeignDomains()
	plain := buildRuntimePlainDomains()
	badRoundTrip := buildRuntimeBadRoundTripDomains()

	for _, domain := range attacks {
		verdict, err := gate.Evaluate(domain)
		if err != nil {
			t.Fatalf("attack domain %q returned error: %v", domain, err)
		}
		if verdict.Result != impl.ResultHomograph || !verdict.MixedScript || !verdict.BrandApprox {
			t.Fatalf("attack domain %q verdict=%+v, want homograph/mixed/approx", domain, verdict)
		}
	}

	for _, domain := range foreign {
		verdict, err := gate.Evaluate(domain)
		if err != nil {
			t.Fatalf("pure foreign domain %q returned error: %v", domain, err)
		}
		if verdict.Result != impl.ResultNormal || verdict.MixedScript || !verdict.RoundTrip {
			t.Fatalf("pure foreign domain %q verdict=%+v, want normal without Latin mix and with round trip", domain, verdict)
		}
	}

	for _, domain := range plain {
		verdict, err := gate.Evaluate(domain)
		if err != nil {
			t.Fatalf("plain domain %q returned error: %v", domain, err)
		}
		if verdict.Result != impl.ResultNormal || !verdict.RoundTrip {
			t.Fatalf("plain domain %q verdict=%+v, want normal with round-trip OK", domain, verdict)
		}
	}

	for _, domain := range badRoundTrip {
		verdict, err := gate.Evaluate(domain)
		if !errors.Is(err, impl.ErrPunycodeRoundTrip) {
			t.Fatalf("bad round-trip domain %q err=%v verdict=%+v, want ErrPunycodeRoundTrip", domain, err, verdict)
		}
	}

	stats := gate.Stats()
	if stats.Homographs != len(attacks) {
		t.Fatalf("Homographs=%d, want %d unique attack samples", stats.Homographs, len(attacks))
	}
	if stats.MixedScriptHits != len(attacks) {
		t.Fatalf("MixedScriptHits=%d, want %d", stats.MixedScriptHits, len(attacks))
	}
	if stats.Rejected != len(badRoundTrip) {
		t.Fatalf("Rejected=%d, want %d round-trip rejections", stats.Rejected, len(badRoundTrip))
	}
	t.Logf("accuracy corpus: attacks=%d foreign=%d plain=%d badRoundTrip=%d; stats=%+v",
		len(attacks), len(foreign), len(plain), len(badRoundTrip), stats)
}

func TestRuntimeAcceptanceCostAndCacheZeroEdits(t *testing.T) {
	typoDomains := []string{"appl3.com", "paypa1.com", "examp1e.com", "g0ogle.com", "micr0soft.com"}
	maxEditCalls := 0
	maxCandidateChecks := 0
	for _, domain := range typoDomains {
		gate := impl.NewIdnHomographGate(runtimeAcceptConfig())
		if _, err := gate.PublishBrands(runtimeAcceptBrands); err != nil {
			t.Fatal(err)
		}
		before := gate.Stats()
		if _, err := gate.Evaluate(domain); err != nil {
			t.Fatalf("Evaluate(%q): %v", domain, err)
		}
		after := gate.Stats()
		editCalls := after.EditDistanceCalls - before.EditDistanceCalls
		candidateChecks := after.CandidateChecks - before.CandidateChecks
		if editCalls > 64 {
			t.Fatalf("%s used %d edit-distance calculations, limit 64", domain, editCalls)
		}
		if candidateChecks > 8 {
			t.Fatalf("%s checked %d candidates, limit 8", domain, candidateChecks)
		}
		maxEditCalls = max(maxEditCalls, editCalls)
		maxCandidateChecks = max(maxCandidateChecks, candidateChecks)
	}

	gate := newRuntimeAcceptGate(t)
	domain := "appl3.com"
	before := gate.Stats()
	if _, err := gate.Evaluate(domain); err != nil {
		t.Fatal(err)
	}
	afterFirst := gate.Stats()
	if _, err := gate.Evaluate(domain); err != nil {
		t.Fatal(err)
	}
	afterSecond := gate.Stats()
	if afterSecond.EditDistanceCalls != afterFirst.EditDistanceCalls {
		t.Fatalf("cache hit added %d edit calls (%d -> %d), want 0",
			afterSecond.EditDistanceCalls-afterFirst.EditDistanceCalls, afterFirst.EditDistanceCalls, afterSecond.EditDistanceCalls)
	}
	if afterSecond.CandidateChecks != afterFirst.CandidateChecks {
		t.Fatalf("cache hit added %d candidate checks, want 0", afterSecond.CandidateChecks-afterFirst.CandidateChecks)
	}
	if cached, ok := gate.VerdictOf(domain); !ok || cached.Result != impl.ResultNormal {
		t.Fatalf("VerdictOf(%q)=%+v,%v", domain, cached, ok)
	}
	t.Logf("cost maxima: editCalls=%d/64 candidateChecks=%d/8; first cache evaluation calls=%d",
		maxEditCalls, maxCandidateChecks, afterFirst.EditDistanceCalls-before.EditDistanceCalls)
}

func TestRuntimeAcceptanceOrderIndependentSampling(t *testing.T) {
	domains := runtimeUniqueDomains(append(append(append(
		buildRuntimeAttackDomains(), buildRuntimeForeignDomains()...),
		buildRuntimePlainDomains()...), buildRuntimeBadRoundTripDomains()...))

	baselineGate := newRuntimeAcceptGate(t)
	baseline := make(map[string]string, len(domains))
	for _, domain := range domains {
		baseline[domain] = runtimeOutcomeOf(baselineGate, domain)
	}

	for seed := int64(1); seed <= 8; seed++ {
		rng := rand.New(rand.NewSource(seed * 1009))
		order := append([]string(nil), domains...)
		rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })

		gate := newRuntimeAcceptGate(t)
		for _, domain := range order {
			got := runtimeOutcomeOf(gate, domain)
			if want := baseline[domain]; got != want {
				t.Fatalf("seed=%d order changed %q outcome=%q, baseline=%q", seed, domain, got, want)
			}
		}
	}
}

func TestRuntimeAcceptanceBoundaryEdges(t *testing.T) {
	gate := newRuntimeAcceptGate(t)
	invalidDomains := []string{
		"", " ", "\t", ".", "..", ".com", "apple..com", "apple.com..",
		"apple\x00.com", "apple\n.com", "a b.com", "a.", "abc.", "localhost.",
	}
	for _, domain := range invalidDomains {
		if verdict, err := gate.Evaluate(domain); err == nil {
			t.Fatalf("Evaluate(%q) = %+v, want error", domain, verdict)
		}
	}

	attack := "\u0430pple.com"
	first, err := gate.Evaluate(attack)
	if err != nil || first.Result != impl.ResultHomograph {
		t.Fatalf("repeat boundary baseline = %+v/%v", first, err)
	}
	second, err := gate.Evaluate(attack)
	if err != nil || second.Result != first.Result || second.Brand != first.Brand || second.Distance != first.Distance {
		t.Fatalf("duplicate evaluation changed: first=%+v second=%+v err=%v", first, second, err)
	}

	oldGeneration := gate.Generation()
	duplicate := []impl.BrandEntry{
		{Brand: "apple", Tld: "com"},
		{Brand: "APPLE", Tld: "COM"},
	}
	if _, err := gate.PublishBrands(duplicate); !errors.Is(err, impl.ErrDuplicateBrand) {
		t.Fatalf("duplicate publish error=%v, want ErrDuplicateBrand", err)
	}
	if gate.Generation() != oldGeneration {
		t.Fatal("failed duplicate publish changed active generation")
	}
	if verdict, err := gate.Evaluate(attack); err != nil || verdict.Result != impl.ResultHomograph {
		t.Fatalf("snapshot after failed duplicate publish = %+v/%v", verdict, err)
	}

	boundaryConfig := runtimeAcceptConfig()
	boundaryConfig.MaxSegmentRunes = 64
	boundaryGate := impl.NewIdnHomographGate(boundaryConfig)
	if _, err := boundaryGate.PublishBrands(runtimeAcceptBrands); err != nil {
		t.Fatal(err)
	}
	exactLabel := repeatRune('a', 64)
	if verdict, err := boundaryGate.Evaluate(exactLabel + ".com"); err != nil || verdict.Result != impl.ResultNormal {
		t.Fatalf("64-rune label = %+v/%v, want normal", verdict, err)
	}
	beforeBudget := boundaryGate.Stats().BudgetRejections
	if _, err := boundaryGate.Evaluate(repeatRune('a', 65) + ".com"); !errors.Is(err, impl.ErrSegmentBudget) {
		t.Fatalf("65-rune label error=%v, want ErrSegmentBudget", err)
	}
	if after := boundaryGate.Stats().BudgetRejections; after != beforeBudget+1 {
		t.Fatalf("BudgetRejections delta=%d, want 1", after-beforeBudget)
	}
}

func repeatRune(r rune, count int) string {
	runes := make([]rune, count)
	for index := range runes {
		runes[index] = r
	}
	return string(runes)
}

func TestRuntimeAcceptanceConcurrentWorkload(t *testing.T) {
	gate := newRuntimeAcceptGate(t)
	domains := runtimeUniqueDomains(append(append(append(
		buildRuntimeAttackDomains(), buildRuntimeForeignDomains()...),
		buildRuntimePlainDomains()...), buildRuntimeBadRoundTripDomains()...))
	bad := make(map[string]bool, len(buildRuntimeBadRoundTripDomains()))
	for _, domain := range buildRuntimeBadRoundTripDomains() {
		bad[domain] = true
	}

	var waitGroup sync.WaitGroup
	var failures int64
	var evaluations atomic.Int64
	var unexpectedMu sync.Mutex
	var unexpected []string
	started := time.Now()

	for worker := 0; worker < 32; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			rng := rand.New(rand.NewSource(int64(worker+1) * 9973))
			for iteration := 0; iteration < 500; iteration++ {
				domain := domains[rng.Intn(len(domains))]
				verdict, err := gate.Evaluate(domain)
				evaluations.Add(1)
				if bad[domain] {
					if !errors.Is(err, impl.ErrPunycodeRoundTrip) {
						atomic.AddInt64(&failures, 1)
					}
					continue
				}
				if err != nil || verdict.Result == "" {
					atomic.AddInt64(&failures, 1)
					unexpectedMu.Lock()
					if len(unexpected) < 20 {
						unexpected = append(unexpected, fmt.Sprintf("worker=%d domain=%q err=%v verdict=%+v", worker, domain, err, verdict))
					}
					unexpectedMu.Unlock()
				}
				if iteration%23 == 0 {
					_, _ = gate.VerdictOf(domain)
					_ = gate.Stats()
				}
			}
		}(worker)
	}
	waitGroup.Wait()

	if atomic.LoadInt64(&failures) != 0 {
		t.Fatalf("concurrent failures=%d unexpected=%v", atomic.LoadInt64(&failures), unexpected)
	}
	stats := gate.Stats()
	t.Logf("concurrent evaluations=%d elapsed=%s stats=%+v", evaluations.Load(), time.Since(started), stats)
	if evaluations.Load() != 32*500 {
		t.Fatalf("evaluations=%d, want %d", evaluations.Load(), 32*500)
	}
}

func TestRuntimeAcceptanceConcurrentSnapshotInterleaving(t *testing.T) {
	gate := newRuntimeAcceptGate(t)
	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	fixedDomains := []string{
		"\u0430pple.com",
		"example.com",
		"github.com",
		"\u03b1\u03c0\u03c0\u03bb\u03b5.com",
		"xn--zz.com",
	}

	var waitGroup sync.WaitGroup
	var failures int64

	for worker := 0; worker < 4; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			for iteration := 0; iteration < 120; iteration++ {
				entries := defaultBrands()
				if (iteration+worker)%2 == 0 {
					entries = runtimeAcceptBrands
				}
				if _, publishErr := gate.PublishBrands(entries); publishErr != nil {
					atomic.AddInt64(&failures, 1)
					return
				}
			}
		}(worker)
	}

	for worker := 0; worker < 12; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			for iteration := 0; iteration < 250; iteration++ {
				domain := fixedDomains[(iteration+worker)%len(fixedDomains)]
				verdict, evaluateErr := gate.Evaluate(domain)
				if domain == "xn--zz.com" {
					if !errors.Is(evaluateErr, impl.ErrPunycodeRoundTrip) {
						atomic.AddInt64(&failures, 1)
					}
					continue
				}
				if evaluateErr != nil {
					atomic.AddInt64(&failures, 1)
					continue
				}
				if domain == "\u0430pple.com" && verdict.Result != impl.ResultHomograph {
					atomic.AddInt64(&failures, 1)
				}
			}
		}(worker)
	}

	waitGroup.Add(1)
	go func() {
		defer waitGroup.Done()
		for iteration := 0; iteration < 120; iteration++ {
			if restoreErr := gate.Restore(snapshot); restoreErr != nil {
				atomic.AddInt64(&failures, 1)
				return
			}
		}
	}()

	waitGroup.Wait()
	if atomic.LoadInt64(&failures) != 0 {
		t.Fatalf("snapshot interleaving failures=%d", atomic.LoadInt64(&failures))
	}
	if gate.Generation() == "" {
		t.Fatal("generation disappeared after concurrent snapshot churn")
	}
}

func BenchmarkRuntimeEvaluateCached(b *testing.B) {
	gate := impl.NewIdnHomographGate(runtimeAcceptConfig())
	if _, err := gate.PublishBrands(runtimeAcceptBrands); err != nil {
		b.Fatal(err)
	}
	domain := "\u0430pple.com"
	if _, err := gate.Evaluate(domain); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		if _, err := gate.Evaluate(domain); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRuntimeEvaluateUniqueMiss(b *testing.B) {
	gate := impl.NewIdnHomographGate(runtimeAcceptConfig())
	if _, err := gate.PublishBrands(runtimeAcceptBrands); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		domain := fmt.Sprintf("u%d.\u0430pple.com", index)
		if _, err := gate.Evaluate(domain); err != nil {
			b.Fatal(err)
		}
	}
}
