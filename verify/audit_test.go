package verify

import (
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-vuln-06"
)

type hopRun struct {
	Case         HopCase
	NormErr      string
	ChainAllowed bool
	Reason       string
}

func runHopCorpus(t *testing.T, gate *impl.OpenRedirectChainGate) []hopRun {
	t.Helper()
	runs := make([]hopRun, 0, len(HopCorpus()))
	for _, tc := range HopCorpus() {
		_, normErr := gate.NormalizeTarget(tc.Raw)
		result, err := gate.EvaluateChain(Purpose, []string{tc.Raw})
		if err != nil {
			t.Fatalf("EvaluateChain(%q) unexpected error: %v", tc.Name, err)
		}
		run := hopRun{Case: tc, ChainAllowed: result.Allowed, Reason: result.Reason}
		if normErr != nil {
			run.NormErr = normErr.Error()
		}
		runs = append(runs, run)
	}
	return runs
}

// TestHopCorpusAcceptance enforces target one: every out-of-bounds hop is
// rejected with zero misses, and every in-bounds conformance hop passes.
func TestHopCorpusAcceptance(t *testing.T) {
	gate, err := NewAuditGate()
	if err != nil {
		t.Fatal(err)
	}
	runs := runHopCorpus(t, gate)

	leaks := 0
	falseRejects := 0
	reasonMismatches := 0
	deniedTotal := 0
	allowedTotal := 0
	byClass := map[string][2]int{}
	for _, run := range runs {
		class := run.Case.Class
		if run.Case.WantDenied {
			deniedTotal++
			pair := byClass[class]
			pair[0]++
			byClass[class] = pair
			if run.ChainAllowed {
				leaks++
				t.Errorf("LEAK [%s] %q: gate allowed an out-of-bounds hop (reason=%s normErr=%s)",
					run.Case.Name, run.Case.Raw, run.Reason, run.NormErr)
			} else {
				pair[1]++
				byClass[class] = pair
			}
			if run.Case.WantReason != "" && run.Reason != run.Case.WantReason {
				reasonMismatches++
				t.Errorf("REASON [%s] raw=%q got=%s want=%s", run.Case.Name, run.Case.Raw, run.Reason, run.Case.WantReason)
			}
		} else {
			allowedTotal++
			if !run.ChainAllowed {
				falseRejects++
				t.Errorf("FALSE REJECT [%s] %q: reason=%s normErr=%s", run.Case.Name, run.Case.Raw, run.Reason, run.NormErr)
			}
		}
	}
	t.Logf("hop corpus: denied=%d caught=%d leaks=%d | legal=%d falseRejects=%d | reasonMismatches=%d",
		deniedTotal, deniedTotal-leaks, leaks, allowedTotal, falseRejects, reasonMismatches)
	for class, pair := range byClass {
		t.Logf("  class %-24s probes=%d rejected=%d", class, pair[0], pair[1])
	}
	if leaks != 0 {
		t.Fatalf("target-one violated: %d leaked out-of-bounds hops", leaks)
	}
	if falseRejects != 0 {
		t.Fatalf("target-two violated: %d false rejects on legal hops", falseRejects)
	}
	if reasonMismatches != 0 {
		t.Fatalf("%d attribution reason mismatches", reasonMismatches)
	}
}

func TestChainCorpusAcceptance(t *testing.T) {
	gate, err := NewAuditGate()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range ChainCorpus() {
		result, err := gate.EvaluateChain(Purpose, tc.Targets)
		if err != nil {
			t.Fatalf("[%s] EvaluateChain error: %v", tc.Name, err)
		}
		if result.Allowed != tc.WantAllow {
			t.Errorf("[%s] allowed=%v want=%v reason=%s hops=%d", tc.Name, result.Allowed, tc.WantAllow, result.Reason, result.HopCount)
			continue
		}
		if tc.WantReason != "" && result.Reason != tc.WantReason {
			t.Errorf("[%s] reason=%s want=%s", tc.Name, result.Reason, tc.WantReason)
		}
		if tc.WantHops != 0 && result.HopCount != tc.WantHops {
			t.Errorf("[%s] hopCount=%d want=%d", tc.Name, result.HopCount, tc.WantHops)
		}
		if result.HopCount > 8 {
			t.Errorf("[%s] inspected hops %d exceeds the 8 budget", tc.Name, result.HopCount)
		}
	}
}

// TestGenerationFreezeScenario reproduces the mid-chain allow-set replacement
// and proves both hops are judged against the chain's pinned generation.
func TestGenerationFreezeScenario(t *testing.T) {
	gate, err := NewAuditGate()
	if err != nil {
		t.Fatal(err)
	}
	chainID, err := gate.BeginChain(Purpose, "https://shop.example.test/pay")
	if err != nil {
		t.Fatal(err)
	}
	generation, err := gate.SetAllowRules(Purpose, []impl.AllowRule{
		{Host: "shop.example.test", Port: "443", Scheme: "https"},
		{Host: "evil.example", Port: "443", Scheme: "https"},
	})
	if err != nil || generation != 2 {
		t.Fatalf("SetAllowRules generation=%d err=%v want 2", generation, err)
	}
	relativeHop, err := gate.AppendHop(chainID, "/step")
	if err != nil {
		t.Fatalf("AppendHop relative: %v", err)
	}
	if !relativeHop.Allowed {
		t.Fatalf("pinned generation must allow site-relative hop: %+v", relativeHop)
	}
	externalHop, err := gate.AppendHop(chainID, "https://evil.example/takeover")
	if err != nil {
		t.Fatalf("AppendHop external: %v", err)
	}
	if externalHop.Allowed || externalHop.Reason != impl.ReasonHostDenied {
		t.Fatalf("pinned gen1 must deny evil hop even though gen2 allows it: %+v", externalHop)
	}
	result, err := gate.FinishChain(chainID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Allowed || result.Generation != 1 || result.Reason != impl.ReasonHostDenied {
		t.Fatalf("frozen result=%+v", result)
	}
	current, err := gate.EvaluateChain(Purpose, []string{"https://evil.example/takeover"})
	if err != nil {
		t.Fatal(err)
	}
	if !current.Allowed {
		t.Fatalf("current generation 2 intentionally allows evil; got %+v", current)
	}
}

// TestConcurrentInterleave runs verdicts while the allow set churns between
// two generations that both permit the stable shop origin. Every legal shop
// chain must stay allowed and every attack hop must stay denied.
func TestConcurrentInterleave(t *testing.T) {
	gate, err := NewAuditGate()
	if err != nil {
		t.Fatal(err)
	}
	strict := AcceptanceRules()[:1]
	permissive := AcceptanceRules()
	attackRaws := make([]string, 0)
	for _, tc := range HopCorpus() {
		if tc.WantDenied {
			attackRaws = append(attackRaws, tc.Raw)
		}
	}
	legalChains := [][]string{
		{"https://shop.example.test/pay", "/step", "final"},
		LegalLatencyChain(),
		{"/", "/account/next", "account/final"},
	}

	var panicCount int64
	var unexpectedErrors int64
	var wg sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			defer func() {
				if recover() != nil {
					atomic.AddInt64(&panicCount, 1)
				}
			}()
			for i := 0; i < 60; i++ {
				if i%3 == 0 {
					chain := legalChains[(seed+i)%len(legalChains)]
					result, err := gate.EvaluateChain(Purpose, chain)
					if err != nil {
						atomic.AddInt64(&unexpectedErrors, 1)
						continue
					}
					if !result.Allowed {
						atomic.AddInt64(&unexpectedErrors, 1)
						t.Errorf("legal chain rejected under churn: %s", result.Reason)
						return
					}
				} else {
					raw := attackRaws[(seed*7+i)%len(attackRaws)]
					result, err := gate.EvaluateChain(Purpose, []string{raw})
					if err != nil {
						atomic.AddInt64(&unexpectedErrors, 1)
						continue
					}
					if result.Allowed {
						atomic.AddInt64(&unexpectedErrors, 1)
						t.Errorf("attack allowed under churn: %q", raw)
						return
					}
				}
			}
		}(worker)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			rules := strict
			if i%2 == 0 {
				rules = permissive
			}
			if _, err := gate.SetAllowRules(Purpose, rules); err != nil {
				atomic.AddInt64(&unexpectedErrors, 1)
			}
		}
	}()
	wg.Wait()
	if atomic.LoadInt64(&panicCount) != 0 {
		t.Fatalf("panics during concurrent interleave: %d", panicCount)
	}
	if atomic.LoadInt64(&unexpectedErrors) != 0 {
		t.Fatalf("unexpected interleave failures: %d", unexpectedErrors)
	}
}

// TestMixedAPILifecycleStress exercises Begin/Append/Finish/Drop plus
// Snapshot/Restore and rule replacement concurrently under the race detector.
func TestMixedAPILifecycleStress(t *testing.T) {
	gate, err := NewAuditGate()
	if err != nil {
		t.Fatal(err)
	}
	var panics int64
	var wg sync.WaitGroup

	for worker := 0; worker < 24; worker++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			defer func() {
				if recover() != nil {
					atomic.AddInt64(&panics, 1)
				}
			}()
			for i := 0; i < 40; i++ {
				id, err := gate.BeginChain(Purpose, "https://shop.example.test/pay")
				if err != nil {
					continue
				}
				cleanup := true
				defer func() {
					if cleanup {
						_ = gate.DropChain(id)
					}
				}()
				hopCount := 1
				for h := 0; h < 3; h++ {
					raw := "/step"
					if (seed+i+h)%5 == 0 {
						raw = "https://evil.example/x"
					}
					check, err := gate.AppendHop(id, raw)
					if err != nil {
						break
					}
					hopCount++
					if check.Index >= 8 {
						t.Errorf("index %d beyond budget", check.Index)
					}
				}
				result, err := gate.FinishChain(id)
				if err == nil {
					cleanup = false
					if result.HopCount > 8 {
						t.Errorf("HopCount=%d exceeds 8", result.HopCount)
					}
					_ = hopCount
				} else {
					_ = gate.DropChain(id)
				}
			}
		}(worker)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 12; i++ {
			data, err := gate.Snapshot()
			if err != nil {
				t.Errorf("snapshot: %v", err)
				return
			}
			if err := gate.Restore(data); err != nil {
				t.Errorf("restore: %v", err)
				return
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 120; i++ {
			_, _ = gate.SetAllowRules(Purpose, AcceptanceRules())
		}
	}()
	wg.Wait()
	if atomic.LoadInt64(&panics) != 0 {
		t.Fatalf("panics in lifecycle stress: %d", panics)
	}
	before := runtime.NumGoroutine()
	time.Sleep(200 * time.Millisecond)
	runtime.GC()
	after := runtime.NumGoroutine()
	t.Logf("goroutines after stress: before=%d after=%d", before, after)
	stats := gate.Stats()
	t.Logf("stress stats: chains=%d allowed=%d rejected=%d stale=%d dropped=%d",
		stats.Chains, stats.Allowed, stats.Rejected, stats.Stale, stats.Dropped)
}

// TestChainLatencyBudget samples single-chain judgement latency and enforces
// the 2ms p99 acceptance threshold outside the race-instrumented build.
func TestChainLatencyBudget(t *testing.T) {
	gate, err := NewAuditGate()
	if err != nil {
		t.Fatal(err)
	}
	chains := [][]string{LegalLatencyChain(), LegalLatencyChain(), LongLatencyChain()}
	const samples = 3000
	latencies := make([]time.Duration, 0, samples)
	for i := 0; i < samples; i++ {
		chain := chains[i%len(chains)]
		start := time.Now()
		result, err := gate.EvaluateChain(Purpose, chain)
		latencies = append(latencies, time.Since(start))
		if err != nil {
			t.Fatal(err)
		}
		if !result.Allowed {
			t.Fatalf("legal latency chain rejected: %+v", result)
		}
		if result.HopCount != len(chain) || result.HopCount > 8 {
			t.Fatalf("hop count=%d chain len=%d", result.HopCount, len(chain))
		}
	}
	sorted := append([]time.Duration(nil), latencies...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	percentile := func(p float64) time.Duration {
		idx := int(float64(len(sorted)-1) * p)
		return sorted[idx]
	}
	p50, p95, p99, p999, max := percentile(0.50), percentile(0.95), percentile(0.99), percentile(0.999), sorted[len(sorted)-1]
	t.Logf("chain latency n=%d p50=%s p95=%s p99=%s p99.9=%s max=%s", samples, p50, p95, p99, p999, max)
	if raceDetected {
		t.Log("race detector enabled; 2ms threshold not asserted in instrumented run")
		return
	}
	if p99 > 2*time.Millisecond {
		t.Fatalf("p99 chain latency %s exceeds 2ms budget", p99)
	}
}

func BenchmarkEvaluateLegal8(b *testing.B) {
	gate, err := NewAuditGate()
	if err != nil {
		b.Fatal(err)
	}
	chain := LegalLatencyChain()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		result, err := gate.EvaluateChain(Purpose, chain)
		if err != nil || !result.Allowed {
			b.Fatalf("bad result: %+v err=%v", result, err)
		}
	}
}

func BenchmarkEvaluateLong8(b *testing.B) {
	gate, err := NewAuditGate()
	if err != nil {
		b.Fatal(err)
	}
	chain := LongLatencyChain()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		result, err := gate.EvaluateChain(Purpose, chain)
		if err != nil || !result.Allowed {
			b.Fatalf("bad result: %+v err=%v", result, err)
		}
	}
}

func BenchmarkNormalizeBackslashExternal(b *testing.B) {
	gate, err := NewAuditGate()
	if err != nil {
		b.Fatal(err)
	}
	raw := `https:\/\/evil.example\/landing`
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		target, err := gate.NormalizeTarget(raw)
		if err != nil || target.Host != "evil.example" {
			b.Fatalf("unexpected normalization target=%+v err=%v", target, err)
		}
	}
}
