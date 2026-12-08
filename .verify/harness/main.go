package main

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const thresholdP99 = 3 * time.Millisecond
const cacheCeiling = 4096

type verifierResult struct {
	Timestamp        string         `json:"timestamp"`
	Mode             string         `json:"mode"`
	Pass             bool           `json:"pass"`
	Failures         []string       `json:"failures"`
	FixedAttack      *Audit         `json:"fixed_attack,omitempty"`
	BuggyAttack      *Audit         `json:"buggy_baseline_attack,omitempty"`
	AttackUnderChurn *Audit         `json:"attack_under_purge_churn,omitempty"`
	Legal            *LegalReport   `json:"legal_workload,omitempty"`
	Perf             *perfJSON      `json:"perf,omitempty"`
	Cache            *CacheReport   `json:"cache,omitempty"`
	Chaos            *ChaosReport   `json:"chaos,omitempty"`
	Thresholds       map[string]any `json:"thresholds"`
}

type perfJSON struct {
	Samples         int     `json:"samples"`
	Workers         int     `json:"workers"`
	ContendedP50MS  float64 `json:"contended_p50_ms"`
	ContendedP95MS  float64 `json:"contended_p95_ms"`
	ContendedP99MS  float64 `json:"contended_p99_ms"`
	ContendedP999MS float64 `json:"contended_p999_ms"`
	ContendedMaxMS  float64 `json:"contended_max_ms"`
	SequentialP50MS float64 `json:"sequential_p50_ms"`
	SequentialP95MS float64 `json:"sequential_p95_ms"`
	SequentialP99MS float64 `json:"sequential_p99_ms"`
	SequentialMaxMS float64 `json:"sequential_max_ms"`
	ValidateErrors  int64   `json:"validate_errors"`
	P99ThresholdMS  float64 `json:"p99_threshold_ms"`
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000.0 }

type failFn func(cond bool, msg string) bool

func main() {
	mode := flag.String("mode", "all", "one of: attack, attack-churn, buggy, legal, perf, cache, chaos, all")
	artDir := flag.String("artifacts", "../../artifacts", "directory for reports/traces")
	workers := flag.Int("workers", 16, "concurrent workers for storms/workload/perf")
	legalWaves := flag.Int("legal-waves", 10, "legal workload waves")
	legalWaveSize := flag.Int("legal-wave-size", 3000, "legal refreshes per wave (<=4096)")
	perfTotal := flag.Int("perf-total", 100000, "contended Validate samples")
	chaosDur := flag.Duration("chaos-duration", 15*time.Second, "chaos run duration")
	realtimeCache := flag.Bool("realtime-cache", true, "run real wall-clock cache purge SLA check")
	flag.Parse()

	if err := os.MkdirAll(*artDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir artifacts: %v\n", err)
		os.Exit(2)
	}

	result := &verifierResult{
		Timestamp: time.Now().Format(time.RFC3339),
		Mode:      *mode,
		Failures:  []string{},
		Thresholds: map[string]any{
			"replay_accepts":       0,
			"misbind_accepts":      0,
			"expired_accepts":      0,
			"validate_p99_max":     thresholdP99.String(),
			"cache_entries_max":    cacheCeiling,
			"expired_purge_within": "60s",
		},
	}
	fail := func(cond bool, msg string) bool {
		if cond {
			fmt.Printf("PASS: %s\n", msg)
			return true
		}
		fmt.Printf("FAIL: %s\n", msg)
		result.Failures = append(result.Failures, msg)
		return false
	}
	runSection := func(name string) bool { return *mode == name || *mode == "all" }

	traceCh := make(chan TraceSample, 8192)
	var traces []TraceSample
	traceDone := make(chan struct{})
	go func() {
		for s := range traceCh {
			traces = append(traces, s)
		}
		close(traceDone)
	}()

	if *mode == "attack" || runSection("attack") {
		fmt.Println("\n================ FIXED GATE: ADVERSARIAL ACCEPTANCE SUITE ================")
		a := runAttackSuite(newFixedGate(cacheCeiling), "fixed", *workers)
		result.FixedAttack = a
		fmt.Printf("AUDIT fixed: total=%d legalOK=%d legalReject=%d REPLAY_ACCEPTS=%d MISBIND_ACCEPTS=%d EXPIRED_ACCEPTS=%d panics=%d unknown=%d\n",
			a.TotalValidates, a.LegalAccepted, a.LegalRejected, a.ReplayAccepts, a.MisbindAccepts, a.ExpiredAccepts, a.Panics, a.UnknownOutcomes)
		fail(a.ReplayAccepts == 0, "threshold 已用标识重复提交接受数 = 0")
		fail(a.MisbindAccepts == 0, "threshold 方法/地址不匹配接受数 = 0")
		fail(a.ExpiredAccepts == 0, "threshold 过期随机数接受数 = 0")
		fail(a.Panics == 0, "no panics during attack suite")
		fail(a.UnknownOutcomes == 0, "all rejections are known sentinel errors")
		fail(a.LegalRejected == 0, "every expected-legal submission completed")
	}

	if *mode == "buggy" || runSection("buggy") {
		fmt.Println("\n================ BUGGY BASELINE: REPRODUCTION CHECK ================")
		b := runAttackSuite(newBuggyGate(), "buggy", *workers)
		result.BuggyAttack = b
		fmt.Printf("AUDIT buggy: total=%d REPLAY_ACCEPTS=%d MISBIND_ACCEPTS=%d EXPIRED_ACCEPTS=%d panics=%d\n",
			b.TotalValidates, b.ReplayAccepts, b.MisbindAccepts, b.ExpiredAccepts, b.Panics)
		fail(b.ReplayAccepts+b.MisbindAccepts+b.ExpiredAccepts > 0, "harness reproduces vulnerabilities on the flawed baseline")
	}

	if *mode == "attack-churn" || runSection("attack-churn") {
		runAttackUnderChurn(*workers, traceCh, result, fail)
	}

	if *mode == "legal" || runSection("legal") {
		fmt.Println("\n================ LEGAL REFRESH STABILITY WORKLOAD ================")
		lr := runLegalWorkload(*legalWaves, *legalWaveSize, *workers, traceCh)
		result.Legal = lr
		fmt.Printf("LEGAL: total=%d ok=%d failed=%d panics=%d maxJTI=%d barrierPurge=%d duration=%s\n",
			lr.Total, lr.OK, lr.Failed, lr.Panics, lr.MaxJTI, lr.BarrierPurge, lr.Duration.Round(time.Millisecond))
		fail(lr.Failed == 0, "every legal refresh completed")
		fail(lr.Panics == 0, "legal workload had no panics")
		fail(lr.MaxJTI <= cacheCeiling, fmt.Sprintf("legal workload JTI occupancy <= %d (observed max %d)", cacheCeiling, lr.MaxJTI))
	}

	if *mode == "perf" || runSection("perf") {
		fmt.Println("\n================ VALIDATE LATENCY SAMPLING ================")
		pr := runContendedPerf(*perfTotal, *workers, traceCh)
		pj := &perfJSON{
			Samples: pr.Samples, Workers: pr.Workers,
			ContendedP50MS: ms(pr.ContendedP50), ContendedP95MS: ms(pr.ContendedP95),
			ContendedP99MS: ms(pr.ContendedP99), ContendedP999MS: ms(pr.ContendedP999),
			ContendedMaxMS:  ms(pr.ContendedMax),
			SequentialP50MS: ms(pr.SequentialP50), SequentialP95MS: ms(pr.SequentialP95),
			SequentialP99MS: ms(pr.SequentialP99), SequentialMaxMS: ms(pr.SequentialMax),
			ValidateErrors: pr.ValidateErrors, P99ThresholdMS: ms(thresholdP99),
		}
		result.Perf = pj
		fmt.Printf("PERF contended(n=%d,w=%d): p50=%.3fms p95=%.3fms p99=%.3fms p999=%.3fms max=%.3fms errors=%d\n",
			pj.Samples, pj.Workers, pj.ContendedP50MS, pj.ContendedP95MS, pj.ContendedP99MS, pj.ContendedP999MS, pj.ContendedMaxMS, pr.ValidateErrors)
		fmt.Printf("PERF sequential(n=20000): p50=%.3fms p95=%.3fms p99=%.3fms max=%.3fms\n",
			pj.SequentialP50MS, pj.SequentialP95MS, pj.SequentialP99MS, pj.SequentialMaxMS)
		fail(pr.ValidateErrors == 0, "perf workload validations all succeeded")
		fail(pr.ContendedP99 <= thresholdP99, fmt.Sprintf("contended Validate p99 <= 3ms (observed %.4fms)", ms(pr.ContendedP99)))
		fail(pr.SequentialP99 <= thresholdP99, fmt.Sprintf("sequential Validate p99 <= 3ms (observed %.4fms)", ms(pr.SequentialP99)))
		if err := writeLatencyCSV(filepath.Join(*artDir, "latency_samples.csv"), pr.ContendedSamples); err != nil {
			fmt.Printf("write latency csv: %v\n", err)
		}
	}

	if *mode == "cache" || runSection("cache") {
		fmt.Println("\n================ CACHE CAP & PURGE SLA TRACING ================")
		cr := runCacheVerification(*artDir, *realtimeCache)
		result.Cache = cr
		fmt.Printf("CACHE: accepted=%d overflowRejected=%d probeAccepts=%d maxJTI=%d simLag=%ds sla60=%v realtimeCleared=%v delay=%s\n",
			cr.CapAccepted, cr.CapRejectedFull, cr.CapProbeAccepts, cr.MaxJTIObserved, cr.SimWorstLagSec, cr.SLA60Pass, cr.RealtimeCleared, cr.RealtimeClearDelay.Round(time.Millisecond))
		fail(cr.CapAccepted == cacheCeiling, "exactly 4096 proofs accepted up to the cap")
		fail(cr.CapRejectedFull >= 1, "4097th distinct proof rejected with ErrCacheFull")
		fail(cr.CapProbeAccepts == 0, "concurrent cap probes accepted nothing past the limit")
		fail(cr.MaxJTIObserved <= cacheCeiling, "JTI cache entries never exceeded 4096")
		fail(cr.SLA60Pass, "expired entries cleared within 60s under periodic purge (simulated)")
		if *realtimeCache {
			fail(cr.RealtimeCleared, "real wall-clock cache entries cleared within the 75s observation window (SLA 60s)")
		}
	}

	if *mode == "chaos" || runSection("chaos") {
		fmt.Println("\n================ CLOCK-JUMP / PURGE INTERLEAVING CHAOS ================")
		ch := runChaos(*chaosDur, traceCh)
		result.Chaos = ch
		fmt.Printf("CHAOS %s: iterations=%d accepted=%d knownReject=%d purgeInterleave=%d panics=%d maxJTI=%d goroutines %d->%d\n",
			ch.Duration.Round(time.Second), ch.Iterations, ch.Accepted, ch.RejectedKnown, ch.PurgeInterleave, ch.Panics, ch.MaxJTI, ch.GoroutinesBefore, ch.GoroutinesAfter)
		fail(ch.Panics == 0, "chaos run had no panics")
		fail(ch.MaxJTI <= cacheCeiling, "chaos JTI occupancy stayed within 4096")
		fail(ch.GoroutinesAfter <= ch.GoroutinesBefore+8, "no goroutine leak after chaos (gate starts no background workers)")
	}

	close(traceCh)
	<-traceDone
	if err := writeTraceJSONL(filepath.Join(*artDir, "sampling_trace.jsonl"), traces); err != nil {
		fmt.Printf("write sampling trace: %v\n", err)
	}

	result.Pass = len(result.Failures) == 0
	data, _ := json.MarshalIndent(result, "", "  ")
	if err := os.WriteFile(filepath.Join(*artDir, "dpop_verification_result.json"), data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write result json: %v\n", err)
	}
	summary := fmt.Sprintf("mode=%s pass=%v failures=%d traceSamples=%d\n", *mode, result.Pass, len(result.Failures), len(traces))
	if err := os.WriteFile(filepath.Join(*artDir, "dpop_verification_report.txt"), []byte(summary+"See dpop_verification_result.json and console log.\n"), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write report: %v\n", err)
	}
	fmt.Println("\n" + summary)
	if !result.Pass {
		os.Exit(1)
	}
}

func runAttackUnderChurn(workers int, trace chan<- TraceSample, result *verifierResult, fail failFn) {
	fmt.Println("\n================ FIXED GATE: ATTACK SUITE UNDER PURGE CHURN ================")
	g := newFixedGate(cacheCeiling)
	stop := make(chan struct{})
	var churnWG sync.WaitGroup
	churnWG.Add(1)
	go func() {
		defer churnWG.Done()
		tk := time.NewTicker(2 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				g.PurgeExpired(baseClock + 2_000_000)
				if trace != nil {
					tr := g.CacheTrace()
					select {
					case trace <- TraceSample{At: time.Now(), Clock: baseClock + 2_000_000, Nonces: tr.Nonces, JTIs: tr.JTIs, Limit: tr.CacheLimit, Phase: "attack-churn"}:
					default:
					}
				}
			}
		}
	}()
	a := runAttackSuite(g, "fixed-churn", workers)
	close(stop)
	churnWG.Wait()
	result.AttackUnderChurn = a
	fmt.Printf("AUDIT fixed-churn: total=%d REPLAY_ACCEPTS=%d MISBIND_ACCEPTS=%d EXPIRED_ACCEPTS=%d panics=%d unknown=%d\n",
		a.TotalValidates, a.ReplayAccepts, a.MisbindAccepts, a.ExpiredAccepts, a.Panics, a.UnknownOutcomes)
	fail(a.ReplayAccepts == 0, "under purge churn: duplicate JTI accepts = 0")
	fail(a.MisbindAccepts == 0, "under purge churn: misbinding accepts = 0")
	fail(a.ExpiredAccepts == 0, "under purge churn: expired accepts = 0")
	fail(a.Panics == 0, "under purge churn: no panics")
}

func writeLatencyCSV(path string, lat []time.Duration) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err := w.Write([]string{"index", "latency_ns"}); err != nil {
		return err
	}
	for i, d := range lat {
		if err := w.Write([]string{fmt.Sprintf("%d", i), fmt.Sprintf("%d", int64(d))}); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}
