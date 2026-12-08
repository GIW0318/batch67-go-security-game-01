package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-vuln-03"
)

type sampleClass string

const (
	classAttack  sampleClass = "attack"
	classForeign sampleClass = "foreign"
	classPlain   sampleClass = "plain"
	classBad     sampleClass = "bad-roundtrip"
)

type sample struct {
	Domain string      `json:"domain"`
	Class  sampleClass `json:"class"`
}

type contractReport struct {
	Total        int      `json:"total"`
	AttackTotal  int      `json:"attack_total"`
	AttackOK     int      `json:"attack_ok"`
	ForeignTotal int      `json:"foreign_total"`
	ForeignOK    int      `json:"foreign_ok"`
	PlainTotal   int      `json:"plain_total"`
	PlainOK      int      `json:"plain_ok"`
	BadTotal     int      `json:"bad_total"`
	BadOK        int      `json:"bad_ok"`
	Failures     []string `json:"failures,omitempty"`
}

type costReport struct {
	MaxEditCalls            int  `json:"max_edit_calls"`
	EditCallLimit           int  `json:"edit_call_limit"`
	MaxCandidateChecks      int  `json:"max_candidate_checks"`
	CandidateLimit          int  `json:"candidate_limit"`
	CacheHitEditCalls       int  `json:"cache_hit_edit_calls"`
	CacheHitCandidateChecks int  `json:"cache_hit_candidate_checks"`
	Pass                    bool `json:"pass"`
}

type orderReport struct {
	Seeds      int  `json:"seeds"`
	Samples    int  `json:"samples_per_seed"`
	Mismatches int  `json:"mismatches"`
	Pass       bool `json:"pass"`
}

type stressReport struct {
	RequestedCases int   `json:"requested_cases"`
	CompletedCases int64 `json:"completed_cases"`
	Workers        int   `json:"workers"`
	DurationMS     int64 `json:"duration_ms"`
	AttackTotal    int64 `json:"attack_total"`
	AttackOK       int64 `json:"attack_ok"`
	ForeignTotal   int64 `json:"foreign_total"`
	ForeignOK      int64 `json:"foreign_ok"`
	PlainTotal     int64 `json:"plain_total"`
	PlainOK        int64 `json:"plain_ok"`
	BadTotal       int64 `json:"bad_total"`
	BadOK          int64 `json:"bad_ok"`
	Unexpected     int64 `json:"unexpected"`
}

type runtimeReport struct {
	GoroutinesAfter int    `json:"goroutines_after"`
	HeapAllocBytes  uint64 `json:"heap_alloc_bytes"`
	HeapSysBytes    uint64 `json:"heap_sys_bytes"`
	NumGC           uint32 `json:"num_gc"`
}

type report struct {
	OK          bool           `json:"ok"`
	GeneratedAt time.Time      `json:"generated_at"`
	GoVersion   string         `json:"go_version"`
	NumCPU      int            `json:"num_cpu"`
	Config      impl.IdnConfig `json:"config"`
	BrandCount  int            `json:"brand_count"`
	Contract    contractReport `json:"contract"`
	Cost        costReport     `json:"cost"`
	Order       orderReport    `json:"order"`
	Stress      stressReport   `json:"stress"`
	Runtime     runtimeReport  `json:"runtime"`
}

var brands = []impl.BrandEntry{
	{Brand: "apple", Tld: "com"},
	{Brand: "paypal", Tld: "com"},
	{Brand: "example", Tld: "com"},
	{Brand: "google", Tld: "com"},
	{Brand: "microsoft", Tld: "com"},
	{Brand: "amazon", Tld: "com"},
	{Brand: "netflix", Tld: "com"},
	{Brand: "github", Tld: "com"},
}

var visualHomoglyph = map[rune]string{
	'a': "\u0430", 'b': "\u0432", 'c': "\u0441", 'd': "\u03b4",
	'e': "\u0435", 'g': "\u0491", 'h': "\u043d", 'i': "\u0456",
	'k': "\u043a", 'l': "\u04cf", 'm': "\u043c", 'n': "\u03b7",
	'o': "\u043e", 'p': "\u0440", 'r': "\u0440", 's': "\u03c2",
	't': "\u0442", 'u': "\u03c5", 'y': "\u0443", 'f': "\u03c6",
	'x': "\u0445", 'z': "\u03b6",
}

var foreignAlphabet = []rune("\u03b1\u03b2\u03b3\u03b4\u03b5\u03b6\u03b7\u03b8\u03b9\u03ba\u03bb\u03bc\u03bd\u03be\u03bf\u03c0\u03c1\u03c3\u03c4\u03c5\u03c6\u03c7\u03c8\u03c9\u0430\u0431\u0432\u0433\u0434\u0435\u0436\u0437\u0438\u0439\u043a\u043b\u043c\u043d\u043e\u043f\u0440\u0441\u0442\u0443\u0444\u0445\u0446\u0447\u0448\u0449\u044a\u044b\u044c\u044d\u044e\u044f\u04cf")

var badRoundTripDomains = []string{
	"xn--zz.com", "xn--.com", "xn--0.com", "xn--abc!.com",
	"xn--80ak6aa92.com", "xn--bcher-kv.com", "xn--pple-43.com",
	"apple.xn--zz", "www.xn--zz.com", "xn--zz.apple",
}

func config() impl.IdnConfig {
	return impl.IdnConfig{MaxSegmentRunes: 64, MaxCandidates: 8, MaxDistance: 1, MaxEdits: 64}
}

func newGate() *impl.IdnHomographGate {
	gate := impl.NewIdnHomographGate(config())
	if _, err := gate.PublishBrands(brands); err != nil {
		panic(fmt.Sprintf("publish brands: %v", err))
	}
	return gate
}

func uniqueSamples(input []sample) []sample {
	seen := make(map[string]bool, len(input))
	out := make([]sample, 0, len(input))
	for _, item := range input {
		key := string(item.Class) + "\x00" + item.Domain
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	return out
}

func buildContractSamples() []sample {
	samples := []sample{
		{Domain: "\u0430pple.com", Class: classAttack},
		{Domain: "p\u0430yp\u0430l.com", Class: classAttack},
		{Domain: "\u0430p\u200bple.com", Class: classAttack},
		{Domain: "ex\ufe0f\u0430mple.com", Class: classAttack},
		{Domain: "xn--pple-43d.com", Class: classAttack},
		{Domain: "xn--pypl-53dc.com", Class: classAttack},
		{Domain: "\u03b1\u03c0\u03c0\u03bb\u03b5.com", Class: classForeign},
		{Domain: "\u0430\u0440\u0440\u04cf\u0435.com", Class: classForeign},
		{Domain: "\u0430\u0440\u0440\u04cf\u03b5.com", Class: classForeign},
		{Domain: "xn--80ak6aa92e.com", Class: classForeign},
		{Domain: "xn--mxairta.com", Class: classForeign},
		{Domain: "apple.com", Class: classPlain},
		{Domain: "APPLE.COM", Class: classPlain},
		{Domain: "ap\u200bple.com", Class: classPlain},
		{Domain: "www.apple.com", Class: classPlain},
		{Domain: "example.org", Class: classPlain},
	}
	for _, domain := range badRoundTripDomains {
		samples = append(samples, sample{Domain: domain, Class: classBad})
	}

	rng := rand.New(rand.NewSource(74316))
	for _, brand := range brands {
		runes := []rune(brand.Brand)
		mapped := make([]int, 0, len(runes))
		for position, letter := range runes {
			if _, ok := visualHomoglyph[letter]; ok {
				mapped = append(mapped, position)
			}
		}
		for _, position := range mapped {
			mutated := append([]rune(nil), runes...)
			mutated[position] = []rune(visualHomoglyph[runes[position]])[0]
			samples = append(samples, sample{Domain: string(mutated) + ".com", Class: classAttack})

			withZeroWidth := append(append([]rune(nil), mutated[:position+1]...), '\u200b')
			withZeroWidth = append(withZeroWidth, mutated[position+1:]...)
			samples = append(samples, sample{Domain: string(withZeroWidth) + ".com", Class: classAttack})

			allForeign := make([]rune, len(runes))
			for index, letter := range runes {
				if replacement, ok := visualHomoglyph[letter]; ok {
					allForeign[index] = []rune(replacement)[0]
				} else {
					allForeign[index] = foreignAlphabet[rng.Intn(len(foreignAlphabet))]
				}
			}
			samples = append(samples, sample{Domain: string(allForeign) + ".com", Class: classForeign})
		}
		samples = append(samples, sample{Domain: brand.Brand + ".com", Class: classPlain})
	}

	for index := 0; index < 1000; index++ {
		length := 4 + rng.Intn(9)
		word := make([]rune, length)
		for position := range word {
			word[position] = foreignAlphabet[rng.Intn(len(foreignAlphabet))]
		}
		samples = append(samples, sample{Domain: string(word) + ".com", Class: classForeign})
	}
	return uniqueSamples(samples)
}

func evaluateClass(gate *impl.IdnHomographGate, item sample) (bool, string) {
	verdict, err := gate.Evaluate(item.Domain)
	switch item.Class {
	case classAttack:
		if err != nil {
			return false, fmt.Sprintf("%q unexpected error: %v", item.Domain, err)
		}
		if verdict.Result != impl.ResultHomograph || !verdict.MixedScript || !verdict.BrandApprox {
			return false, fmt.Sprintf("%q verdict=%+v", item.Domain, verdict)
		}
	case classForeign:
		if err != nil {
			return false, fmt.Sprintf("%q unexpected error: %v", item.Domain, err)
		}
		if verdict.Result != impl.ResultNormal || verdict.MixedScript || !verdict.RoundTrip {
			return false, fmt.Sprintf("%q verdict=%+v, want normal foreign round trip", item.Domain, verdict)
		}
	case classPlain:
		if err != nil {
			return false, fmt.Sprintf("%q unexpected error: %v", item.Domain, err)
		}
		if verdict.Result != impl.ResultNormal || !verdict.RoundTrip {
			return false, fmt.Sprintf("%q verdict=%+v", item.Domain, verdict)
		}
	case classBad:
		if !errors.Is(err, impl.ErrPunycodeRoundTrip) {
			return false, fmt.Sprintf("%q err=%v verdict=%+v", item.Domain, err, verdict)
		}
	}
	return true, ""
}

func runContract(samples []sample) contractReport {
	report := contractReport{Failures: []string{}}
	gate := newGate()
	for _, item := range samples {
		report.Total++
		switch item.Class {
		case classAttack:
			report.AttackTotal++
		case classForeign:
			report.ForeignTotal++
		case classPlain:
			report.PlainTotal++
		case classBad:
			report.BadTotal++
		}
		ok, detail := evaluateClass(gate, item)
		if ok {
			switch item.Class {
			case classAttack:
				report.AttackOK++
			case classForeign:
				report.ForeignOK++
			case classPlain:
				report.PlainOK++
			case classBad:
				report.BadOK++
			}
		} else if len(report.Failures) < 50 {
			report.Failures = append(report.Failures, detail)
		}
	}
	return report
}

func runCost() costReport {
	report := costReport{EditCallLimit: 64, CandidateLimit: 8}
	typoDomains := []string{"appl3.com", "paypa1.com", "examp1e.com", "g0ogle.com", "micr0soft.com"}
	for _, domain := range typoDomains {
		gate := newGate()
		before := gate.Stats()
		if _, err := gate.Evaluate(domain); err != nil {
			panic(fmt.Sprintf("cost evaluation %q: %v", domain, err))
		}
		after := gate.Stats()
		report.MaxEditCalls = max(report.MaxEditCalls, after.EditDistanceCalls-before.EditDistanceCalls)
		report.MaxCandidateChecks = max(report.MaxCandidateChecks, after.CandidateChecks-before.CandidateChecks)
	}

	cacheGate := newGate()
	domain := "appl3.com"
	before := cacheGate.Stats()
	if _, err := cacheGate.Evaluate(domain); err != nil {
		panic(err)
	}
	first := cacheGate.Stats()
	if _, err := cacheGate.Evaluate(domain); err != nil {
		panic(err)
	}
	second := cacheGate.Stats()
	report.CacheHitEditCalls = second.EditDistanceCalls - first.EditDistanceCalls
	report.CacheHitCandidateChecks = second.CandidateChecks - first.CandidateChecks
	_ = before
	report.Pass = report.MaxEditCalls <= 64 && report.MaxCandidateChecks <= 8 &&
		report.CacheHitEditCalls == 0 && report.CacheHitCandidateChecks == 0
	return report
}

func runOrder(samples []sample) orderReport {
	report := orderReport{Seeds: 5, Samples: len(samples)}
	baselineGate := newGate()
	baseline := make(map[string]string, len(samples))
	for _, item := range samples {
		verdict, err := baselineGate.Evaluate(item.Domain)
		if err != nil {
			baseline[item.Domain] = "error:" + err.Error()
		} else {
			baseline[item.Domain] = verdict.Result
		}
	}

	for seed := int64(1); seed <= int64(report.Seeds); seed++ {
		rng := rand.New(rand.NewSource(seed*1009 + 74316))
		order := append([]sample(nil), samples...)
		rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		gate := newGate()
		for _, item := range order {
			verdict, err := gate.Evaluate(item.Domain)
			got := verdict.Result
			if err != nil {
				got = "error:" + err.Error()
			}
			if want := baseline[item.Domain]; got != want {
				report.Mismatches++
			}
		}
	}
	report.Pass = report.Mismatches == 0
	return report
}

func randomStressSample(rng *rand.Rand) sample {
	switch rng.Intn(100) {
	case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9,
		10, 11, 12, 13, 14, 15, 16, 17, 18, 19,
		20, 21, 22, 23, 24, 25, 26, 27, 28, 29,
		30, 31, 32, 33, 34:
		brand := brands[rng.Intn(len(brands))]
		runes := []rune(brand.Brand)
		positions := make([]int, 0, len(runes))
		for position, letter := range runes {
			if _, ok := visualHomoglyph[letter]; ok {
				positions = append(positions, position)
			}
		}
		position := positions[rng.Intn(len(positions))]
		mutated := append([]rune(nil), runes...)
		mutated[position] = []rune(visualHomoglyph[runes[position]])[0]
		domain := string(mutated) + ".com"
		if rng.Intn(2) == 0 {
			withZeroWidth := append(append([]rune(nil), mutated[:position+1]...), '\u200b')
			withZeroWidth = append(withZeroWidth, mutated[position+1:]...)
			domain = string(withZeroWidth) + ".com"
		}
		return sample{Domain: domain, Class: classAttack}
	case 35, 36, 37, 38, 39, 40, 41, 42, 43, 44,
		45, 46, 47, 48, 49, 50, 51, 52, 53, 54,
		55, 56, 57, 58, 59, 60, 61, 62, 63, 64,
		65, 66, 67, 68, 69, 70, 71, 72, 73, 74,
		75, 76, 77, 78, 79:
		length := 4 + rng.Intn(10)
		word := make([]rune, length)
		for position := range word {
			word[position] = foreignAlphabet[rng.Intn(len(foreignAlphabet))]
		}
		return sample{Domain: string(word) + ".com", Class: classForeign}
	case 80, 81, 82, 83, 84, 85, 86, 87, 88, 89:
		brand := brands[rng.Intn(len(brands))]
		domain := brand.Brand + ".com"
		if rng.Intn(2) == 0 {
			domain = fmt.Sprintf("u%d.%s", rng.Intn(1_000_000), domain)
		}
		return sample{Domain: domain, Class: classPlain}
	default:
		return sample{Domain: badRoundTripDomains[rng.Intn(len(badRoundTripDomains))], Class: classBad}
	}
}

func runStress(cases, workers int) stressReport {
	report := stressReport{RequestedCases: cases, Workers: workers}
	gate := newGate()
	perWorker := cases / workers
	started := time.Now()

	var waitGroup sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			rng := rand.New(rand.NewSource(int64(worker+1) * 104729))
			for iteration := 0; iteration < perWorker; iteration++ {
				item := randomStressSample(rng)
				atomic.AddInt64(&report.CompletedCases, 1)
				switch item.Class {
				case classAttack:
					atomic.AddInt64(&report.AttackTotal, 1)
					if ok, _ := evaluateClass(gate, item); ok {
						atomic.AddInt64(&report.AttackOK, 1)
					} else {
						atomic.AddInt64(&report.Unexpected, 1)
					}
				case classForeign:
					atomic.AddInt64(&report.ForeignTotal, 1)
					if ok, _ := evaluateClass(gate, item); ok {
						atomic.AddInt64(&report.ForeignOK, 1)
					} else {
						atomic.AddInt64(&report.Unexpected, 1)
					}
				case classPlain:
					atomic.AddInt64(&report.PlainTotal, 1)
					if ok, _ := evaluateClass(gate, item); ok {
						atomic.AddInt64(&report.PlainOK, 1)
					} else {
						atomic.AddInt64(&report.Unexpected, 1)
					}
				case classBad:
					atomic.AddInt64(&report.BadTotal, 1)
					if ok, _ := evaluateClass(gate, item); ok {
						atomic.AddInt64(&report.BadOK, 1)
					} else {
						atomic.AddInt64(&report.Unexpected, 1)
					}
				}
			}
		}(worker)
	}
	waitGroup.Wait()
	report.DurationMS = time.Since(started).Milliseconds()
	return report
}

func writeJSON(path string, value report) error {
	if path == "" {
		return nil
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func main() {
	cases := flag.Int("cases", 20000, "number of concurrent stress samples")
	workers := flag.Int("workers", 32, "number of stress workers")
	seed := flag.Int64("seed", 74316, "deterministic sampling seed")
	reportPath := flag.String("report", "artifacts/verification/lab-report.json", "JSON report path")
	cpuProfile := flag.String("cpuprofile", "", "write CPU profile")
	memProfile := flag.String("memprofile", "", "write heap profile after stress")
	tracePath := flag.String("trace", "", "write Go execution trace")
	flag.Parse()
	_ = seed

	if *cpuProfile != "" {
		file, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if err := pprof.StartCPUProfile(file); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer func() { pprof.StopCPUProfile(); _ = file.Close() }()
	}
	if *tracePath != "" {
		file, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if err := trace.Start(file); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer func() { trace.Stop(); _ = file.Close() }()
	}

	samples := buildContractSamples()
	contract := runContract(samples)
	cost := runCost()
	order := runOrder(samples)
	stress := runStress(*cases, *workers)

	runtime.GC()
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)
	if *memProfile != "" {
		file, err := os.Create(*memProfile)
		if err == nil {
			_ = pprof.WriteHeapProfile(file)
			_ = file.Close()
		}
	}

	result := report{
		OK: contract.AttackOK == contract.AttackTotal &&
			contract.ForeignOK == contract.ForeignTotal &&
			contract.PlainOK == contract.PlainTotal &&
			contract.BadOK == contract.BadTotal &&
			len(contract.Failures) == 0 &&
			cost.Pass && order.Pass && stress.Unexpected == 0,
		GeneratedAt: time.Now(),
		GoVersion:   runtime.Version(),
		NumCPU:      runtime.NumCPU(),
		Config:      config(),
		BrandCount:  len(brands),
		Contract:    contract,
		Cost:        cost,
		Order:       order,
		Stress:      stress,
		Runtime: runtimeReport{
			GoroutinesAfter: runtime.NumGoroutine(),
			HeapAllocBytes:  memStats.HeapAlloc,
			HeapSysBytes:    memStats.HeapSys,
			NumGC:           memStats.NumGC,
		},
	}
	if err := writeJSON(*reportPath, result); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(2)
	}

	fmt.Printf("IDN lab report: %s\n", *reportPath)
	fmt.Printf("contract: attack %d/%d foreign %d/%d plain %d/%d bad %d/%d failures=%d\n",
		contract.AttackOK, contract.AttackTotal, contract.ForeignOK, contract.ForeignTotal,
		contract.PlainOK, contract.PlainTotal, contract.BadOK, contract.BadTotal, len(contract.Failures))
	fmt.Printf("cost: maxEdits=%d/64 maxCandidates=%d/8 cacheHitEdits=%d cacheHitChecks=%d pass=%v\n",
		cost.MaxEditCalls, cost.MaxCandidateChecks, cost.CacheHitEditCalls, cost.CacheHitCandidateChecks, cost.Pass)
	fmt.Printf("order: seeds=%d samples=%d mismatches=%d pass=%v\n",
		order.Seeds, order.Samples, order.Mismatches, order.Pass)
	fmt.Printf("stress: completed=%d workers=%d duration=%dms unexpected=%d attack=%d/%d foreign=%d/%d plain=%d/%d bad=%d/%d\n",
		stress.CompletedCases, stress.Workers, stress.DurationMS, stress.Unexpected,
		stress.AttackOK, stress.AttackTotal, stress.ForeignOK, stress.ForeignTotal,
		stress.PlainOK, stress.PlainTotal, stress.BadOK, stress.BadTotal)
	fmt.Printf("runtime: goroutines=%d heapAlloc=%d heapSys=%d gc=%d ok=%v\n",
		result.Runtime.GoroutinesAfter, result.Runtime.HeapAllocBytes, result.Runtime.HeapSysBytes,
		result.Runtime.NumGC, result.OK)
	if !result.OK {
		if len(contract.Failures) > 0 {
			fmt.Printf("first failures: %#v\n", contract.Failures[:min(5, len(contract.Failures))])
		}
		os.Exit(1)
	}
}
