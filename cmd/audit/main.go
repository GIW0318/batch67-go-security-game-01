package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-vuln-06"
	"gsb/batch67-go-safety-vuln-06/verify"
)

type caseRecord struct {
	Name         string `json:"name"`
	Class        string `json:"class"`
	Raw          string `json:"raw"`
	WantDenied   bool   `json:"wantDenied"`
	WantReason   string `json:"wantReason,omitempty"`
	GotAllowed   bool   `json:"gotAllowed"`
	GotReason    string `json:"gotReason"`
	NormError    string `json:"normError,omitempty"`
	Caught       bool   `json:"caught"`
	NaiveAllowed bool   `json:"naiveAllowed"`
	NaiveNote    string `json:"naiveNote"`
}

type classSummary struct {
	Probes   int `json:"probes"`
	Rejected int `json:"rejected"`
	Leaks    int `json:"leaks"`
}

type latencyReport struct {
	Samples  int     `json:"samples"`
	MinUS    float64 `json:"minUs"`
	P50US    float64 `json:"p50Us"`
	P95US    float64 `json:"p95Us"`
	P99US    float64 `json:"p99Us"`
	P999US   float64 `json:"p999Us"`
	MaxUS    float64 `json:"maxUs"`
	MeanUS   float64 `json:"meanUs"`
	P99MS    float64 `json:"p99Ms"`
	BudgetMS float64 `json:"budgetMs"`
	Pass     bool    `json:"pass"`
}

type loadReport struct {
	Workers        int           `json:"workers"`
	TotalChains    int64         `json:"totalChains"`
	WallMS         float64       `json:"wallMs"`
	ChainsPerSec   float64       `json:"chainsPerSec"`
	Violations     int64         `json:"violations"`
	UnexpectedErrs int64         `json:"unexpectedErrors"`
	Panics         int64         `json:"panics"`
	MaxHopCount    int           `json:"maxHopCount"`
	Latency        latencyReport `json:"latency"`
}

type report struct {
	GeneratedAt    time.Time               `json:"generatedAt"`
	GoVersion      string                  `json:"goVersion"`
	Config         impl.ChainConfig        `json:"config"`
	Rules          []impl.AllowRule        `json:"rules"`
	HopCorpus      map[string]classSummary `json:"hopCorpusByClass"`
	HopTotals      map[string]int          `json:"hopTotals"`
	ChainResults   []chainRecord           `json:"chainResults"`
	NaiveRepro     naiveRepro              `json:"naiveRepro"`
	FreezeScenario freezeScenario          `json:"freezeScenario"`
	Latency        latencyReport           `json:"latency"`
	Load           loadReport              `json:"load"`
	Stability      stabilityReport         `json:"stability"`
	Stats          impl.ChainStats         `json:"gateStats"`
	Thresholds     thresholds              `json:"thresholds"`
	Pass           bool                    `json:"pass"`
}

type chainRecord struct {
	Name       string `json:"name"`
	Class      string `json:"class"`
	WantAllow  bool   `json:"wantAllow"`
	WantReason string `json:"wantReason,omitempty"`
	GotAllow   bool   `json:"gotAllow"`
	GotReason  string `json:"gotReason"`
	HopCount   int    `json:"hopCount"`
	Pass       bool   `json:"pass"`
}

type naiveRepro struct {
	HopCorpusLeaks      int    `json:"hopCorpusLeaks"`
	LegalFalseRejects   int    `json:"legalFalseRejects"`
	ChainFirstHopLeaks  int    `json:"chainFirstHopOnlyLeaks"`
	GenerationMixLeak   bool   `json:"generationMixLeak"`
	GenerationMixDetail string `json:"generationMixDetail"`
	FixedGateLeaks      int    `json:"fixedGateLeaks"`
}

type freezeScenario struct {
	PinnedGeneration  int64  `json:"pinnedGeneration"`
	CurrentGeneration int64  `json:"currentGeneration"`
	RelativeAllowed   bool   `json:"relativeAllowed"`
	ExternalDenied    bool   `json:"externalDenied"`
	FinishAllowed     bool   `json:"finishAllowed"`
	FinishReason      string `json:"finishReason"`
	Pass              bool   `json:"pass"`
}

type stabilityReport struct {
	GoroutinesBefore int    `json:"goroutinesBefore"`
	GoroutinesAfter  int    `json:"goroutinesAfter"`
	HeapAllocBefore  uint64 `json:"heapAllocBeforeBytes"`
	HeapAllocAfter   uint64 `json:"heapAllocAfterBytes"`
	NumGC            uint32 `json:"numGc"`
}

type thresholds struct {
	RejectAccuracy100    bool `json:"rejectAccuracy100pct"`
	ZeroLeaks            bool `json:"zeroLeaks"`
	ZeroLegalFalseReject bool `json:"zeroLegalFalseRejects"`
	HopsAtMost8          bool `json:"hopsAtMost8"`
	HopLengthAtMost2048  bool `json:"hopLengthAtMost2048"`
	ChainP99Under2MS     bool `json:"chainP99Under2ms"`
	NoPanics             bool `json:"noPanics"`
	RaceClean            bool `json:"raceClean"`
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

func latencyStats(samples []time.Duration, budget time.Duration) latencyReport {
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var sum time.Duration
	for _, d := range sorted {
		sum += d
	}
	p99 := percentile(sorted, 0.99)
	rep := latencyReport{
		Samples:  len(sorted),
		MinUS:    float64(sorted[0].Microseconds()),
		P50US:    float64(percentile(sorted, 0.50).Microseconds()),
		P95US:    float64(percentile(sorted, 0.95).Microseconds()),
		P99US:    float64(p99.Microseconds()),
		P999US:   float64(percentile(sorted, 0.999).Microseconds()),
		MaxUS:    float64(sorted[len(sorted)-1].Microseconds()),
		MeanUS:   float64(sum.Microseconds()) / float64(len(sorted)),
		P99MS:    float64(p99.Microseconds()) / 1000.0,
		BudgetMS: float64(budget.Microseconds()) / 1000.0,
		Pass:     p99 <= budget,
	}
	return rep
}

func main() {
	outPath := flag.String("out", "artifacts/verify/audit-report.json", "JSON report path")
	casesPath := flag.String("cases", "artifacts/verify/audit-cases.jsonl", "per-case JSONL path")
	totalChains := flag.Int64("chains", 60000, "total mixed load chains")
	workers := flag.Int("workers", 16, "load workers")
	latencySamples := flag.Int("latency-samples", 5000, "latency sampling count")
	duration := flag.Duration("duration", 0, "if >0, run load for this duration instead of -chains")
	cpuProfile := flag.String("cpuprofile", "", "write CPU profile")
	memProfile := flag.String("memprofile", "", "write heap profile")
	tracePath := flag.String("trace", "", "write execution trace")
	raceClean := flag.Bool("race-clean", false, "set when the audit itself runs under -race")
	flag.Parse()

	gate, err := verify.NewAuditGate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gate init:", err)
		os.Exit(2)
	}

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "cpu profile:", err)
			os.Exit(2)
		}
		_ = pprof.StartCPUProfile(f)
		defer func() { pprof.StopCPUProfile(); _ = f.Close() }()
	}
	if *tracePath != "" {
		f, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "trace:", err)
			os.Exit(2)
		}
		_ = trace.Start(f)
		defer func() { trace.Stop(); _ = f.Close() }()
	}

	rep := report{
		GeneratedAt: time.Now(),
		GoVersion:   runtime.Version(),
		Config:      verify.AcceptanceConfig(),
		Rules:       verify.AcceptanceRules(),
		HopCorpus:   map[string]classSummary{},
		HopTotals:   map[string]int{},
	}

	// ---- Phase 1: hop corpus + naive reproduction ----
	caseFile, err := os.Create(*casesPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cases file:", err)
		os.Exit(2)
	}
	enc := json.NewEncoder(caseFile)
	hopLeaks, legalFalseRejects, reasonMismatches, denied, caught := 0, 0, 0, 0, 0
	naiveHopLeaks, naiveLegalRejects := 0, 0
	var latencySamplesAll []time.Duration
	for _, tc := range verify.HopCorpus() {
		_, normErr := gate.NormalizeTarget(tc.Raw)
		start := time.Now()
		result, evalErr := gate.EvaluateChain(verify.Purpose, []string{tc.Raw})
		latencySamplesAll = append(latencySamplesAll, time.Since(start))
		if evalErr != nil {
			fmt.Fprintln(os.Stderr, "evaluate:", tc.Name, evalErr)
			os.Exit(2)
		}
		naive := verify.NaiveHopAllowed(tc.Raw, verify.AcceptanceRules(), "shop.example.test")
		rec := caseRecord{
			Name: tc.Name, Class: tc.Class, Raw: tc.Raw, WantDenied: tc.WantDenied,
			WantReason: tc.WantReason, GotAllowed: result.Allowed, GotReason: result.Reason,
			NaiveAllowed: naive.Allowed, NaiveNote: naive.Reason,
		}
		if normErr != nil {
			rec.NormError = normErr.Error()
		}
		rec.Caught = tc.WantDenied && !result.Allowed
		_ = enc.Encode(rec)

		class := rep.HopCorpus[tc.Class]
		class.Probes++
		if tc.WantDenied {
			denied++
			if result.Allowed {
				hopLeaks++
				class.Leaks++
			} else {
				caught++
				class.Rejected++
			}
			if tc.WantReason != "" && result.Reason != tc.WantReason {
				reasonMismatches++
			}
			if naive.Allowed {
				naiveHopLeaks++
			}
		} else {
			if !result.Allowed {
				legalFalseRejects++
			}
			if !naive.Allowed {
				naiveLegalRejects++
			}
		}
		rep.HopCorpus[tc.Class] = class
	}
	_ = caseFile.Close()
	rep.HopTotals = map[string]int{
		"deniedProbes":       denied,
		"caught":             caught,
		"leaks":              hopLeaks,
		"legalProbes":        len(verify.HopCorpus()) - denied,
		"legalFalseRejects":  legalFalseRejects,
		"reasonMismatches":   reasonMismatches,
		"naiveModelLeaks":    naiveHopLeaks,
		"naiveModelFalseRej": naiveLegalRejects,
	}

	// ---- Phase 2: chain corpus ----
	chainPass := 0
	maxHop := 0
	for _, tc := range verify.ChainCorpus() {
		result, err := gate.EvaluateChain(verify.Purpose, tc.Targets)
		if err != nil {
			fmt.Fprintln(os.Stderr, "chain eval:", tc.Name, err)
			os.Exit(2)
		}
		maxHop = maxInt(maxHop, result.HopCount)
		pass := result.Allowed == tc.WantAllow &&
			(tc.WantReason == "" || result.Reason == tc.WantReason) &&
			(tc.WantHops == 0 || result.HopCount == tc.WantHops)
		if pass {
			chainPass++
		}
		rep.ChainResults = append(rep.ChainResults, chainRecord{
			Name: tc.Name, Class: tc.Class, WantAllow: tc.WantAllow, WantReason: tc.WantReason,
			GotAllow: result.Allowed, GotReason: result.Reason, HopCount: result.HopCount, Pass: pass,
		})
	}

	// ---- Phase 3: naive structural repros ----
	chainFirstHopLeaks := 0
	for _, tc := range verify.ChainCorpus() {
		if !tc.WantAllow && verify.NaiveChainFirstHopOnly(tc.Targets, verify.AcceptanceRules(), "shop.example.test") {
			chainFirstHopLeaks++
		}
	}
	mutable := &verify.NaiveMutableChain{Rules: verify.AcceptanceRules()[:1], SiteHost: "shop.example.test"}
	first := mutable.CheckHop("https://shop.example.test/pay")
	mutable.Rules = append(verify.AcceptanceRules(), impl.AllowRule{Host: "evil.example", Port: "443", Scheme: "https"})
	second := mutable.CheckHop("https://evil.example/takeover")
	genMixLeak := first.Allowed && second.Allowed

	freeze := runFreezeScenario(gate)
	rep.NaiveRepro = naiveRepro{
		HopCorpusLeaks:      naiveHopLeaks,
		LegalFalseRejects:   naiveLegalRejects,
		ChainFirstHopLeaks:  chainFirstHopLeaks,
		GenerationMixLeak:   genMixLeak,
		GenerationMixDetail: fmt.Sprintf("hop0_strict_allowed=%v hop1_after_swap_allowed=%v", first.Allowed, second.Allowed),
		FixedGateLeaks:      hopLeaks,
	}
	rep.FreezeScenario = freeze

	// ---- Phase 4: latency sampling ----
	chains := [][]string{verify.LegalLatencyChain(), verify.LegalLatencyChain(), verify.LongLatencyChain()}
	latSamples := make([]time.Duration, 0, *latencySamples)
	for i := 0; i < *latencySamples; i++ {
		chain := chains[i%len(chains)]
		start := time.Now()
		result, err := gate.EvaluateChain(verify.Purpose, chain)
		latSamples = append(latSamples, time.Since(start))
		if err != nil || !result.Allowed || result.HopCount > 8 {
			fmt.Fprintf(os.Stderr, "latency chain bad: %+v err=%v\n", result, err)
			os.Exit(2)
		}
	}
	rep.Latency = latencyStats(latSamples, 2*time.Millisecond)

	// ---- Phase 5: concurrent load + interleaving ----
	// Reset to the stable baseline generation so the load invariant only
	// sees the strict/permissive pair the churner toggles between (the
	// freeze scenario above temporarily published an evil-bearing set).
	if _, err := gate.SetAllowRules(verify.Purpose, verify.AcceptanceRules()); err != nil {
		fmt.Fprintln(os.Stderr, "baseline reset:", err)
		os.Exit(2)
	}
	var m1 runtime.MemStats
	runtime.ReadMemStats(&m1)
	gorBefore := runtime.NumGoroutine()

	attackRaws := make([]string, 0)
	for _, tc := range verify.HopCorpus() {
		if tc.WantDenied {
			attackRaws = append(attackRaws, tc.Raw)
		}
	}
	legalChains := [][]string{
		{"https://shop.example.test/pay", "/step", "final"},
		verify.LegalLatencyChain(),
		{"/", "/account/next", "account/final"},
	}
	strictRules := verify.AcceptanceRules()[:1]
	permissiveRules := verify.AcceptanceRules()

	var totalOps, violations, errors, panics, maxHopLoad int64
	var wg sync.WaitGroup
	loadStart := time.Now()
	deadline := time.Time{}
	if *duration > 0 {
		deadline = loadStart.Add(*duration)
	}
	perWorker := *totalChains / int64(*workers)
	var latMu sync.Mutex
	loadLats := make([]time.Duration, 0, *workers*2048)

	worker := func(id int) {
		defer wg.Done()
		defer func() {
			if recover() != nil {
				atomic.AddInt64(&panics, 1)
			}
		}()
		localLats := make([]time.Duration, 0, 1024)
		i := 0
		for {
			if !deadline.IsZero() {
				if time.Now().After(deadline) {
					break
				}
			} else if int64(i) >= perWorker {
				break
			}
			i++
			var start time.Time
			if i%10 == 0 {
				start = time.Now()
			}
			if i%3 == 0 {
				chain := legalChains[(id+i)%len(legalChains)]
				result, err := gate.EvaluateChain(verify.Purpose, chain)
				if err != nil {
					atomic.AddInt64(&errors, 1)
					continue
				}
				if !result.Allowed {
					atomic.AddInt64(&violations, 1)
				}
				updateMaxInt64(&maxHopLoad, int64(result.HopCount))
			} else {
				raw := attackRaws[(id*7+i)%len(attackRaws)]
				result, err := gate.EvaluateChain(verify.Purpose, []string{raw})
				if err != nil {
					atomic.AddInt64(&errors, 1)
					continue
				}
				if result.Allowed {
					atomic.AddInt64(&violations, 1)
				}
				updateMaxInt64(&maxHopLoad, int64(result.HopCount))
			}
			if !start.IsZero() {
				localLats = append(localLats, time.Since(start))
			}
			atomic.AddInt64(&totalOps, 1)
		}
		latMu.Lock()
		loadLats = append(loadLats, localLats...)
		latMu.Unlock()
	}
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go worker(w)
	}
	stopChurn := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		i := 0
		for {
			select {
			case <-stopChurn:
				return
			default:
			}
			rules := strictRules
			if i%2 == 0 {
				rules = permissiveRules
			}
			if _, err := gate.SetAllowRules(verify.Purpose, rules); err != nil {
				atomic.AddInt64(&errors, 1)
			}
			i++
			if *duration > 0 {
				if time.Now().After(deadline) {
					return
				}
			} else if int64(i) > *totalChains/4 {
				return
			}
		}
	}()
	wg.Wait()
	close(stopChurn)
	wall := time.Since(loadStart)

	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	runtime.GC()
	var m2 runtime.MemStats
	runtime.ReadMemStats(&m2)
	gorAfter := runtime.NumGoroutine()
	if *memProfile != "" {
		f, err := os.Create(*memProfile)
		if err == nil {
			_ = pprof.WriteHeapProfile(f)
			_ = f.Close()
		}
	}

	loadLatency := latencyStats(loadLats, 2*time.Millisecond)
	rep.Load = loadReport{
		Workers:        *workers,
		TotalChains:    atomic.LoadInt64(&totalOps),
		WallMS:         float64(wall.Microseconds()) / 1000.0,
		ChainsPerSec:   float64(atomic.LoadInt64(&totalOps)) / wall.Seconds(),
		Violations:     atomic.LoadInt64(&violations),
		UnexpectedErrs: atomic.LoadInt64(&errors),
		Panics:         atomic.LoadInt64(&panics),
		MaxHopCount:    int(atomic.LoadInt64(&maxHopLoad)),
		Latency:        loadLatency,
	}
	rep.Stability = stabilityReport{
		GoroutinesBefore: gorBefore,
		GoroutinesAfter:  gorAfter,
		HeapAllocBefore:  m1.HeapAlloc,
		HeapAllocAfter:   m2.HeapAlloc,
		NumGC:            m2.NumGC,
	}
	rep.Stats = gate.Stats()

	maxHopObserved := maxInt(maxHop, rep.Load.MaxHopCount)
	rep.Thresholds = thresholds{
		RejectAccuracy100:    hopLeaks == 0 && denied == caught && reasonMismatches == 0 && chainPass == len(rep.ChainResults),
		ZeroLeaks:            hopLeaks == 0 && rep.Load.Violations == 0 && rep.NaiveRepro.FixedGateLeaks == 0,
		ZeroLegalFalseReject: legalFalseRejects == 0,
		HopsAtMost8:          maxHopObserved <= 8,
		HopLengthAtMost2048:  rep.Config.MaxURLLength <= 2048 && paddedBoundaryOK(),
		ChainP99Under2MS:     rep.Latency.Pass,
		NoPanics:             rep.Load.Panics == 0 && rep.Load.UnexpectedErrs == 0,
		RaceClean:            *raceClean,
	}
	// The 2ms latency threshold is judged on the uninstrumented run; a
	// -race run only validates concurrency correctness.
	latencyGate := rep.Latency.Pass || *raceClean
	rep.Pass = rep.Thresholds.RejectAccuracy100 && rep.Thresholds.ZeroLeaks &&
		rep.Thresholds.ZeroLegalFalseReject && rep.Thresholds.HopsAtMost8 &&
		rep.Thresholds.HopLengthAtMost2048 && rep.Thresholds.ChainP99Under2MS &&
		latencyGate && rep.Thresholds.NoPanics

	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "marshal report:", err)
		os.Exit(2)
	}
	if err := os.MkdirAll(dirOf(*outPath), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir:", err)
		os.Exit(2)
	}
	if err := os.WriteFile(*outPath, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(2)
	}

	fmt.Printf("AUDIT %s\n", map[bool]string{true: "PASS", false: "FAIL"}[rep.Pass])
	fmt.Printf("hop corpus: denied=%d caught=%d leaks=%d legal=%d falseReject=%d reasonMismatch=%d\n",
		denied, caught, hopLeaks, len(verify.HopCorpus())-denied, legalFalseRejects, reasonMismatches)
	fmt.Printf("chain corpus: %d/%d passed\n", chainPass, len(rep.ChainResults))
	fmt.Printf("naive model: hopLeaks=%d firstHopOnlyChainLeaks=%d generationMixLeak=%v (fixed gate leaks=%d)\n",
		naiveHopLeaks, chainFirstHopLeaks, genMixLeak, hopLeaks)
	fmt.Printf("latency: n=%d p50=%.2fus p99=%.2fus (%.4fms) max=%.2fus budget=2000us pass=%v\n",
		rep.Latency.Samples, rep.Latency.P50US, rep.Latency.P99US, rep.Latency.P99MS, rep.Latency.MaxUS, rep.Latency.Pass)
	fmt.Printf("load: chains=%d workers=%d wall=%.1fms throughput=%.0f chains/s violations=%d errors=%d panics=%d maxHop=%d\n",
		rep.Load.TotalChains, rep.Load.Workers, rep.Load.WallMS, rep.Load.ChainsPerSec,
		rep.Load.Violations, rep.Load.UnexpectedErrs, rep.Load.Panics, rep.Load.MaxHopCount)
	fmt.Printf("stability: goroutines %d->%d heapAlloc %d->%d GC=%d\n",
		rep.Stability.GoroutinesBefore, rep.Stability.GoroutinesAfter,
		rep.Stability.HeapAllocBefore, rep.Stability.HeapAllocAfter, rep.Stability.NumGC)
	fmt.Printf("report written: %s\n", *outPath)
	if !rep.Pass {
		os.Exit(1)
	}
}

func runFreezeScenario(gate *impl.OpenRedirectChainGate) freezeScenario {
	res := freezeScenario{}
	id, err := gate.BeginChain(verify.Purpose, "https://shop.example.test/pay")
	if err != nil {
		return res
	}
	pinned := gate.AllowGeneration()
	_, _ = gate.SetAllowRules(verify.Purpose, []impl.AllowRule{
		{Host: "shop.example.test", Port: "443", Scheme: "https"},
		{Host: "evil.example", Port: "443", Scheme: "https"},
	})
	res.PinnedGeneration = pinned
	res.CurrentGeneration = gate.AllowGeneration()
	rel, err := gate.AppendHop(id, "/step")
	if err == nil {
		res.RelativeAllowed = rel.Allowed
	}
	ext, err := gate.AppendHop(id, "https://evil.example/takeover")
	if err == nil {
		res.ExternalDenied = !ext.Allowed && ext.Reason == impl.ReasonHostDenied
	}
	finished, err := gate.FinishChain(id)
	if err == nil {
		res.FinishAllowed = finished.Allowed
		res.FinishReason = finished.Reason
	}
	res.Pass = res.RelativeAllowed && res.ExternalDenied && !res.FinishAllowed &&
		finished.Generation == pinned && res.FinishReason == impl.ReasonHostDenied
	return res
}

func paddedBoundaryOK() bool {
	gate, err := verify.NewAuditGate()
	if err != nil {
		return false
	}
	base := "https://shop.example.test/"
	atLimit := base + strings.Repeat("a", 2048-len(base))
	overLimit := base + strings.Repeat("a", 2049-len(base))
	if len(atLimit) != 2048 {
		return false
	}
	if _, err := gate.NormalizeTarget(atLimit); err != nil {
		return false
	}
	_, err = gate.NormalizeTarget(overLimit)
	return errors.Is(err, impl.ErrTargetTooLong)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func updateMaxInt64(addr *int64, value int64) {
	for {
		old := atomic.LoadInt64(addr)
		if value <= old || atomic.CompareAndSwapInt64(addr, old, value) {
			return
		}
	}
}

func dirOf(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[:i]
		}
	}
	return "."
}
