// Command load runs concurrent soak, latency sampling and profiling against
// the payment script integrity gate. It drives mixed allow/attack traffic from
// many workers while a ticker restores snapshots (timing interleaving), samples
// full-page verification latency at the 32 x 64KiB worst case, captures CPU,
// heap, mutex and execution-trace artifacts, and checks goroutine stability.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	gate "gsb/batch67-go-safety-vuln-07"
)

const (
	loadHost     = "pay.example.test"
	loadKey      = "load-key"
	bigBodyBytes = gate.HardMaxDigestBytes
	sampleCap    = 8192
)

type latencyStats struct {
	MinMs   float64 `json:"min_ms"`
	P50Ms   float64 `json:"p50_ms"`
	P95Ms   float64 `json:"p95_ms"`
	P99Ms   float64 `json:"p99_ms"`
	MaxMs   float64 `json:"max_ms"`
	Samples int     `json:"samples"`
}

type pageData struct {
	ID      string
	Entries []gate.ScriptEntry
	Bodies  [][]byte
}

type loadReport struct {
	StartedAt         string            `json:"started_at"`
	DurationSec       float64           `json:"duration_sec"`
	Workers           int               `json:"workers"`
	Pages             int               `json:"pages"`
	ScriptsPerPage    int               `json:"scripts_per_page"`
	MaxDigestBytes    int               `json:"max_digest_bytes"`
	Ops               int64             `json:"ops"`
	Allows            int64             `json:"allows"`
	Blocks            int64             `json:"blocks"`
	UnexpectedErrors  int64             `json:"unexpected_errors"`
	Panics            int64             `json:"panics"`
	Restores          int64             `json:"restores"`
	Snapshots         int64             `json:"snapshots"`
	ReasonCounts      map[string]int64  `json:"reason_counts"`
	WorstPageVerify   latencyStats      `json:"worst_page_verify_32x64k"`
	NormalPageVerify  latencyStats      `json:"normal_page_verify"`
	ContendedCall     latencyStats      `json:"contended_call"`
	GoroutinesBefore  int               `json:"goroutines_before"`
	GoroutinesAfter   int               `json:"goroutines_after"`
	GoroutineDelta    int               `json:"goroutine_delta"`
	GoroutineLeakPass bool              `json:"goroutine_leak_pass"`
	StabilityPass     bool              `json:"stability_pass"`
	LatencyPass       bool              `json:"latency_pass"`
	Profiles          map[string]string `json:"profiles"`
	Pass              bool              `json:"pass"`
	Failures          []string          `json:"failures"`
}

func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func statsFromDurations(samples []time.Duration) latencyStats {
	values := make([]float64, len(samples))
	for i, sample := range samples {
		values[i] = float64(sample) / float64(time.Microsecond) / 1000.0
	}
	sort.Float64s(values)
	pick := func(q float64) float64 {
		if len(values) == 0 {
			return 0
		}
		return values[int(q*float64(len(values)-1))]
	}
	result := latencyStats{Samples: len(values), P50Ms: pick(0.50), P95Ms: pick(0.95), P99Ms: pick(0.99)}
	if len(values) > 0 {
		result.MinMs = values[0]
		result.MaxMs = values[len(values)-1]
	}
	return result
}

func buildPages(g *gate.PaymentScriptIntegrityGate, pageCount int) ([]pageData, pageData) {
	pages := make([]pageData, 0, pageCount)
	for p := 0; p < pageCount; p++ {
		entries := make([]gate.ScriptEntry, gate.HardMaxScriptsPerPage)
		bodies := make([][]byte, gate.HardMaxScriptsPerPage)
		for i := 0; i < gate.HardMaxScriptsPerPage; i++ {
			var body []byte
			if i == gate.HardMaxScriptsPerPage-1 {
				body = make([]byte, bigBodyBytes)
				for j := range body {
					body[j] = 'L'
				}
			} else {
				body = []byte(fmt.Sprintf("load-page-%d-script-%02d-body", p, i))
			}
			bodies[i] = body
			id := fmt.Sprintf("p%d-s%02d", p, i)
			entries[i] = gate.ScriptEntry{
				ID: id, URL: "https://" + loadHost + "/" + id + ".js", Host: loadHost,
				Algorithm: "sha256", Digest: sha256Hex(body), SizeBytes: len(body),
			}
		}
		page := pageData{ID: fmt.Sprintf("load-page-%d", p), Entries: entries, Bodies: bodies}
		manifest := gate.ScriptManifest{PageID: page.ID, Scripts: entries}
		signature, err := g.SignManifest(manifest)
		if err != nil {
			panic(err)
		}
		manifest.Signature = signature
		if _, err := g.LoadManifest(manifest); err != nil {
			panic(err)
		}
		pages = append(pages, page)
	}

	worstEntries := make([]gate.ScriptEntry, gate.HardMaxScriptsPerPage)
	worstBodies := make([][]byte, gate.HardMaxScriptsPerPage)
	for i := 0; i < gate.HardMaxScriptsPerPage; i++ {
		body := make([]byte, bigBodyBytes)
		for j := range body {
			body[j] = byte('a' + (i % 26))
		}
		worstBodies[i] = body
		id := fmt.Sprintf("worst-s%02d", i)
		worstEntries[i] = gate.ScriptEntry{
			ID: id, URL: "https://" + loadHost + "/" + id + ".js", Host: loadHost,
			Algorithm: "sha256", Digest: sha256Hex(body), SizeBytes: len(body),
		}
	}
	worst := pageData{ID: "worst-32x64k", Entries: worstEntries, Bodies: worstBodies}
	manifest := gate.ScriptManifest{PageID: worst.ID, Scripts: worstEntries}
	signature, err := g.SignManifest(manifest)
	if err != nil {
		panic(err)
	}
	manifest.Signature = signature
	if _, err := g.LoadManifest(manifest); err != nil {
		panic(err)
	}
	return pages, worst
}

func samplePageVerify(g *gate.PaymentScriptIntegrityGate, page pageData, rounds int) []time.Duration {
	samples := make([]time.Duration, 0, rounds)
	for r := 0; r < rounds; r++ {
		start := time.Now()
		for i, entry := range page.Entries {
			check, err := g.EvaluateScript(page.ID, entry.ID, loadHost, page.Bodies[i])
			if err != nil || check.Decision != "allow" {
				panic(fmt.Sprintf("sampled page %s script %s rejected: %+v %v", page.ID, entry.ID, check, err))
			}
		}
		samples = append(samples, time.Since(start))
	}
	return samples
}

func main() {
	duration := flag.Duration("duration", 20*time.Second, "soak duration")
	workers := flag.Int("workers", 64, "concurrent worker count")
	pageCount := flag.Int("pages", 16, "number of normal pages")
	outDir := flag.String("out", "artifacts/verification", "report and profile directory")
	traceBurst := flag.Duration("trace-burst", 4*time.Second, "execution trace capture window")
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir out:", err)
		os.Exit(2)
	}

	g, err := gate.NewPaymentScriptIntegrityGate(gate.ScriptConfig{
		PaymentHosts:      []string{loadHost},
		AllowedAlgorithms: []string{"sha256"},
		MaxScripts:        gate.HardMaxScriptsPerPage,
		MaxDigestBytes:    gate.HardMaxDigestBytes,
		MaxReports:        8192,
		ManifestKey:       []byte(loadKey),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(2)
	}

	pages, worst := buildPages(g, *pageCount)
	initialSnapshot, err := g.Snapshot()
	if err != nil {
		panic(err)
	}

	fmt.Println("== latency sampling (single goroutine, worst allowed shape) ==")
	worstSamples := samplePageVerify(g, worst, 100)
	worstStats := statsFromDurations(worstSamples)
	fmt.Printf("  worst page 32x64KiB: p50=%.3fms p99=%.3fms max=%.3fms\n", worstStats.P50Ms, worstStats.P99Ms, worstStats.MaxMs)
	normalSamples := samplePageVerify(g, pages[0], 200)
	normalStats := statsFromDurations(normalSamples)
	fmt.Printf("  normal page 32 scripts: p50=%.4fms p99=%.4fms max=%.4fms\n", normalStats.P50Ms, normalStats.P99Ms, normalStats.MaxMs)

	cpuFile, err := os.Create(filepath.Join(*outDir, "cpu.prof"))
	if err != nil {
		panic(err)
	}
	if err := pprof.StartCPUProfile(cpuFile); err != nil {
		panic(err)
	}
	runtime.SetMutexProfileFraction(1)

	traceFile, err := os.Create(filepath.Join(*outDir, "trace.out"))
	if err != nil {
		panic(err)
	}
	var traceOnce sync.Once
	stopTrace := func() {
		traceOnce.Do(func() {
			trace.Stop()
			_ = traceFile.Close()
		})
	}
	if err := trace.Start(traceFile); err != nil {
		panic(err)
	}
	traceTimer := time.AfterFunc(*traceBurst, stopTrace)

	report := loadReport{
		StartedAt:      time.Now().UTC().Format(time.RFC3339),
		DurationSec:    duration.Seconds(),
		Workers:        *workers,
		Pages:          *pageCount + 1,
		ScriptsPerPage: gate.HardMaxScriptsPerPage,
		MaxDigestBytes: gate.HardMaxDigestBytes,
		ReasonCounts:   map[string]int64{},
		Profiles:       map[string]string{},
	}
	var ops, allows, blocks, unexpected, panics, restores, snapshots atomic.Int64
	var reasonMu sync.Mutex
	countReason := func(reason string) {
		reasonMu.Lock()
		report.ReasonCounts[reason]++
		reasonMu.Unlock()
	}
	var panicOnce sync.Once
	panicFile := filepath.Join(*outDir, "panic-stack.txt")

	ctx, cancel := context.WithTimeout(context.Background(), *duration)
	defer cancel()

	goroutinesBefore := runtime.NumGoroutine()

	var wg sync.WaitGroup
	workerSamples := make([][]time.Duration, *workers)
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					panics.Add(1)
					panicOnce.Do(func() {
						_ = os.WriteFile(panicFile, append([]byte(fmt.Sprintf("panic: %v\n\n", recovered)), debugStack()...), 0o644)
					})
				}
			}()
			rng := rand.New(rand.NewSource(int64(worker*1000003 + 7)))
			callSamples := make([]time.Duration, 0, sampleCap)
			recordCall := func(start time.Time) {
				if len(callSamples) < sampleCap {
					callSamples = append(callSamples, time.Since(start))
				}
			}
			for ctx.Err() == nil {
				op := rng.Intn(100)
				page := pages[rng.Intn(len(pages))]
				index := rng.Intn(gate.HardMaxScriptsPerPage)
				entry := page.Entries[index]
				ops.Add(1)
				switch {
				case op < 55:
					start := time.Now()
					check, err := g.EvaluateScript(page.ID, entry.ID, loadHost, page.Bodies[index])
					recordCall(start)
					if err != nil || check.Decision != "allow" {
						unexpected.Add(1)
						fmt.Printf("UNEXPECTED valid eval worker=%d check=%+v err=%v\n", worker, check, err)
						return
					}
					allows.Add(1)
					countReason("allowed")
				case op < 70:
					start := time.Now()
					check, err := g.EvaluateScript(page.ID, entry.ID, evilLoadHost(rng), page.Bodies[index])
					recordCall(start)
					if err != nil || check.Decision != "block" || check.Reason != "host_not_allowed" {
						unexpected.Add(1)
						fmt.Printf("UNEXPECTED host attack worker=%d check=%+v err=%v\n", worker, check, err)
						return
					}
					blocks.Add(1)
					countReason(check.Reason)
				case op < 80:
					start := time.Now()
					check, err := g.EvaluateScript(page.ID, entry.ID, loadHost, []byte("corrupt-"+fmt.Sprint(rng.Int63())))
					recordCall(start)
					if err != nil || check.Reason != "digest_mismatch" {
						unexpected.Add(1)
						fmt.Printf("UNEXPECTED digest attack worker=%d check=%+v err=%v\n", worker, check, err)
						return
					}
					blocks.Add(1)
					countReason(check.Reason)
				case op < 88:
					start := time.Now()
					check, err := g.CheckInsert(page.ID, "soak-inserter", entry, page.Bodies[index])
					recordCall(start)
					if err != nil || check.Decision != "allow" || !check.Dynamic {
						unexpected.Add(1)
						fmt.Printf("UNEXPECTED valid insert worker=%d check=%+v err=%v\n", worker, check, err)
						return
					}
					allows.Add(1)
					countReason("allowed_dynamic")
				case op < 95:
					_, _ = g.PageState(page.ID)
					_ = g.PinnedScripts(page.ID)
					_ = g.Reports()
					_ = g.Stats()
				default:
					check, err := g.EvaluateScript(page.ID, fmt.Sprintf("missing-%d", rng.Intn(1<<30)), loadHost, page.Bodies[index])
					if err != nil || check.Reason != "not_in_manifest" {
						unexpected.Add(1)
						fmt.Printf("UNEXPECTED missing worker=%d check=%+v err=%v\n", worker, check, err)
						return
					}
					blocks.Add(1)
					countReason(check.Reason)
				}
			}
			reasonMu.Lock()
			workerSamples[worker] = callSamples
			reasonMu.Unlock()
		}(w)
	}

	var restoreWg sync.WaitGroup
	restoreWg.Add(1)
	go func() {
		defer restoreWg.Done()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := g.Restore(initialSnapshot); err != nil {
					unexpected.Add(1)
					fmt.Printf("restore ticker error: %v\n", err)
					return
				}
				restores.Add(1)
			}
		}
	}()
	restoreWg.Add(1)
	go func() {
		defer restoreWg.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := g.Snapshot(); err != nil {
					unexpected.Add(1)
					fmt.Printf("snapshot ticker error: %v\n", err)
					return
				}
				snapshots.Add(1)
			}
		}
	}()

	<-ctx.Done()
	wg.Wait()
	restoreWg.Wait()
	traceTimer.Stop()
	stopTrace()

	pprof.StopCPUProfile()
	_ = cpuFile.Close()

	runtime.GC()
	memFile, err := os.Create(filepath.Join(*outDir, "mem.prof"))
	if err == nil {
		_ = pprof.WriteHeapProfile(memFile)
		_ = memFile.Close()
	}
	mutexFile, err := os.Create(filepath.Join(*outDir, "mutex.prof"))
	if err == nil {
		_ = pprof.Lookup("mutex").WriteTo(mutexFile, 0)
		_ = mutexFile.Close()
	}

	time.Sleep(300 * time.Millisecond)
	runtime.GC()
	goroutinesAfter := runtime.NumGoroutine()

	merged := make([]time.Duration, 0, *workers*sampleCap)
	reasonMu.Lock()
	for _, samples := range workerSamples {
		merged = append(merged, samples...)
	}
	reasonMu.Unlock()

	report.Ops = ops.Load()
	report.Allows = allows.Load()
	report.Blocks = blocks.Load()
	report.UnexpectedErrors = unexpected.Load()
	report.Panics = panics.Load()
	report.Restores = restores.Load()
	report.Snapshots = snapshots.Load()
	report.WorstPageVerify = worstStats
	report.NormalPageVerify = normalStats
	report.ContendedCall = statsFromDurations(merged)
	report.GoroutinesBefore = goroutinesBefore
	report.GoroutinesAfter = goroutinesAfter
	report.GoroutineDelta = goroutinesAfter - goroutinesBefore
	report.GoroutineLeakPass = report.GoroutineDelta <= 16
	report.StabilityPass = report.Panics == 0 && report.UnexpectedErrors == 0
	report.LatencyPass = worstStats.MaxMs <= 50.0
	report.Profiles = map[string]string{
		"cpu":   filepath.Join(*outDir, "cpu.prof"),
		"mem":   filepath.Join(*outDir, "mem.prof"),
		"mutex": filepath.Join(*outDir, "mutex.prof"),
		"trace": filepath.Join(*outDir, "trace.out"),
	}

	failures := []string{}
	if !report.StabilityPass {
		failures = append(failures, fmt.Sprintf("stability faults: panics=%d unexpected=%d", report.Panics, report.UnexpectedErrors))
	}
	if !report.LatencyPass {
		failures = append(failures, fmt.Sprintf("worst page max %.3fms > 50ms", worstStats.MaxMs))
	}
	if !report.GoroutineLeakPass {
		failures = append(failures, fmt.Sprintf("goroutine delta %d exceeds bound", report.GoroutineDelta))
	}
	report.Failures = failures
	report.Pass = len(failures) == 0

	fmt.Printf("== soak complete: ops=%d allow=%d block=%d unexpected=%d panics=%d restore=%d snapshot=%d ==\n",
		report.Ops, report.Allows, report.Blocks, report.UnexpectedErrors, report.Panics, report.Restores, report.Snapshots)
	fmt.Printf("  contended call: p50=%.4fms p99=%.4fms max=%.4fms (n=%d)\n",
		report.ContendedCall.P50Ms, report.ContendedCall.P99Ms, report.ContendedCall.MaxMs, report.ContendedCall.Samples)
	fmt.Printf("  goroutines before=%d after=%d delta=%d leakPass=%v\n",
		report.GoroutinesBefore, report.GoroutinesAfter, report.GoroutineDelta, report.GoroutineLeakPass)
	fmt.Printf("  reason counts: %v\n", report.ReasonCounts)
	if report.Pass {
		fmt.Println("  PASS: concurrent stability, latency budget and goroutine hygiene")
	} else {
		for _, failure := range failures {
			fmt.Println("  FAIL:", failure)
		}
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "marshal report:", err)
		os.Exit(2)
	}
	reportPath := filepath.Join(*outDir, "load-report.json")
	if err := os.WriteFile(reportPath, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(2)
	}
	fmt.Println("  report written:", reportPath)
	if !report.Pass {
		os.Exit(1)
	}
}
func evilLoadHost(rng *rand.Rand) string {
	hosts := []string{"cdn.evil.test", "evil.example.com", "pay.example.test.evil.com", "attacker.io"}
	base := hosts[rng.Intn(len(hosts))]
	switch rng.Intn(4) {
	case 0:
		return base
	case 1:
		return fmt.Sprintf("%s:%d", base, 1024+rng.Intn(60000))
	case 2:
		return "https://" + base + "/x.js"
	default:
		return fmt.Sprintf("pay.example.test@%s", base)
	}
}

func debugStack() []byte {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	return buf[:n]
}
