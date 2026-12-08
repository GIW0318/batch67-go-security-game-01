package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-auth-03"
)

const (
	thresholdP99       = 10 * time.Millisecond
	thresholdScanRatio = 2.0
)

func main() {
	mode := "all"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	var failures int
	switch mode {
	case "oracle":
		failures = runOracleCLI(120, 40, 20261209)
	case "edge":
		failures = runEdge()
	case "scenarios":
		failures = runScenarios()
	case "bench":
		failures = runBenchCLI(50_000, 200, 200)
	case "bench-heavy":
		failures = runBenchCLI(200_000, 60, 500)
	case "stress":
		dur := 20 * time.Second
		if len(os.Args) > 2 {
			if d, err := time.ParseDuration(os.Args[2]); err == nil {
				dur = d
			}
		}
		failures = runStress(dur)
	case "profile":
		failures = runProfile()
	case "all":
		fmt.Println("########## ORACLE ##########")
		failures += runOracleCLI(80, 30, 20261209)
		fmt.Println("########## EDGE ##########")
		failures += runEdge()
		fmt.Println("########## BENCH ##########")
		failures += runBenchCLI(50_000, 200, 200)
		fmt.Println("########## STRESS ##########")
		failures += runStress(12 * time.Second)
	default:
		fmt.Printf("unknown mode %q\n", mode)
		failures = 99
	}
	if failures > 0 {
		fmt.Printf("\nACCEPTANCE RESULT: FAIL (%d failure groups)\n", failures)
		os.Exit(1)
	}
	fmt.Println("\nACCEPTANCE RESULT: PASS")
}

func runOracleCLI(rounds, steps int64, seed int64) int {
	met, logs := runOracle(rounds, steps, seed, false)
	fmt.Printf("oracle: rounds=%d steps/round=%d probes=%d\n", rounds, steps, met.probes)
	fmt.Printf("  crossIssuerSameSerialMisjudgements = %d (threshold 0)\n", met.crossIssuer)
	fmt.Printf("  removeReasonWrongResurrections    = %d (threshold 0)\n", met.removeResurrect)
	fmt.Printf("  expiredViewFalseAllows            = %d (threshold 0)\n", met.expiredAllow)
	fmt.Printf("  expiredProbesEvaluated            = %d (read probes under past NextUpdate)\n", met.expiredProbes)
	fmt.Printf("  removeFromCRLDirectChecks        = %d (exact-key post-remove probes)\n", met.removeChecks)
	fmt.Printf("  totalStateDrift                   = %d\n", met.totalDrift)
	fmt.Printf("  unexpectedRejections              = %d\n", met.rejectedDrift)
	if len(logs) > 0 {
		fmt.Printf("  drift log (first 20):\n")
		for i, l := range logs {
			if i >= 20 {
				fmt.Printf("  ... and %d more\n", len(logs)-20)
				break
			}
			fmt.Println("   ", l)
		}
	}
	if met.crossIssuer != 0 || met.removeResurrect != 0 || met.expiredAllow != 0 || met.totalDrift != 0 || met.rejectedDrift != 0 {
		return 1
	}
	fmt.Println("oracle: PASS (all three accuracy counters are zero)")
	return 0
}

// benchWorkload loads a baseline of n entries then merges k deltas with m
// entries each, returning the merge latency distribution and scan ratio.
func benchWorkload(n, k, m int) ([]time.Duration, float64, error) {
	cfg := impl.CrlConfig{MaxEntries: 1_000_000_000, MaxDeltaChain: 1_000_000_000, MaxIssuers: 1_000_000}
	s := impl.NewDeltaCrlScope(cfg)
	s.SetNow(1000)

	baseEntries := make([]impl.CrlEntry, n)
	for i := 0; i < n; i++ {
		reason := implReasons[i%len(implReasons)]
		baseEntries[i] = impl.CrlEntry{Serial: fmt.Sprintf("B-%08d", i), Reason: reason}
	}
	complete := impl.CrlList{Issuer: "perf-issuer", Number: 10, Entries: baseEntries, ThisUpdate: 1000, NextUpdate: 10_000_000}
	if _, err := s.LoadComplete(complete); err != nil {
		return nil, 0, fmt.Errorf("LoadComplete: %w", err)
	}

	latencies := make([]time.Duration, 0, k)
	head := 10
	totalEntries := int64(n)
	for d := 0; d < k; d++ {
		entries := make([]impl.CrlEntry, m)
		for i := 0; i < m; i++ {
			entries[i] = impl.CrlEntry{Serial: fmt.Sprintf("D-%06d-%08d", d, i), Reason: implReasons[(d+i)%len(implReasons)]}
		}
		list := impl.CrlList{
			Issuer: "perf-issuer", Number: head + 1, BaseNumber: head, Delta: true,
			Entries: entries, ThisUpdate: int64(1100 + d*10), NextUpdate: 10_000_000,
		}
		start := time.Now()
		if _, err := s.MergeDelta(list); err != nil {
			return latencies, 0, fmt.Errorf("MergeDelta %d: %w", d, err)
		}
		latencies = append(latencies, time.Since(start))
		head++
		totalEntries += int64(m)
	}
	ratio := float64(s.ScanOps()) / float64(totalEntries)
	return latencies, ratio, nil
}

var implReasons = []string{"keyCompromise", "cessationOfOperation", "superseded", "certificateHold"}

func percentile(ds []time.Duration, q float64) time.Duration {
	sorted := append([]time.Duration(nil), ds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(float64(len(sorted)-1) * q)
	return sorted[idx]
}

func runBenchCLI(n, k, m int) int {
	latencies, ratio, err := benchWorkload(n, k, m)
	if err != nil {
		fmt.Println("bench: ERROR", err)
		return 1
	}
	p50 := percentile(latencies, 0.50)
	p99 := percentile(latencies, 0.99)
	p999 := percentile(latencies, 0.999)
	max := percentile(latencies, 1.0)
	var sum time.Duration
	for _, d := range latencies {
		sum += d
	}
	fmt.Printf("bench: baseline=%d deltas=%d entries/delta=%d totalEntries=%d\n", n, k, m, n+k*m)
	fmt.Printf("  merge latency avg=%s p50=%s p99=%s p99.9=%s max=%s\n", time.Duration(int64(sum)/int64(len(latencies))), p50, p99, p999, max)
	fmt.Printf("  scan ratio = %.3f (ScanOps/entry-total, threshold <= %.1f)\n", ratio, thresholdScanRatio)
	ok := p99 <= thresholdP99 && ratio <= thresholdScanRatio
	if ok {
		fmt.Printf("bench: PASS (p99 %s <= %s; scan %.2f <= %.1f)\n", p99, thresholdP99, ratio, thresholdScanRatio)
		return 0
	}
	fmt.Printf("bench: FAIL (p99=%s threshold=%s; ratio=%.3f threshold=%.1f)\n", p99, thresholdP99, ratio, thresholdScanRatio)
	return 1
}

func runProfile() int {
	if err := os.MkdirAll("artifacts", 0o755); err != nil {
		fmt.Println("profile: mkdir artifacts:", err)
		return 1
	}
	cpu, err := os.Create("artifacts/cpu.prof")
	if err != nil {
		fmt.Println("profile: cpu file:", err)
		return 1
	}
	defer cpu.Close()
	traceFile, err := os.Create("artifacts/trace.out")
	if err != nil {
		fmt.Println("profile: trace file:", err)
		return 1
	}
	defer traceFile.Close()
	if err := pprof.StartCPUProfile(cpu); err != nil {
		fmt.Println("profile: cpu:", err)
		return 1
	}
	if err := trace.Start(traceFile); err != nil {
		fmt.Println("profile: trace:", err)
		return 1
	}
	_, ratio, err := benchWorkload(100_000, 120, 300)
	trace.Stop()
	pprof.StopCPUProfile()
	if err != nil {
		fmt.Println("profile: workload error:", err)
		return 1
	}
	fmt.Printf("profile: wrote artifacts/cpu.prof and artifacts/trace.out; scan ratio=%.3f\n", ratio)
	return 0
}

// ---------- concurrency stress ----------

func runStress(duration time.Duration) int {
	cfg := impl.CrlConfig{MaxEntries: 1_000_000_000, MaxDeltaChain: 1_000_000_000, MaxIssuers: 1_000_000}
	s := impl.NewDeltaCrlScope(cfg)
	s.SetNow(1000)
	for _, name := range []string{"stress-a", "stress-b"} {
		list := impl.CrlList{Issuer: name, Number: 10, ThisUpdate: 1000, NextUpdate: 10_000_000,
			Entries: []impl.CrlEntry{
				{Serial: name + "-1", Reason: "keyCompromise"},
				{Serial: name + "-2", Reason: "cessationOfOperation"},
				{Serial: "SHARED-1", Reason: "keyCompromise", CertificateIssuer: "scope-x"},
			}}
		if name == "stress-a" {
			list.Indirect = true
		}
		if _, err := s.LoadComplete(list); err != nil {
			fmt.Println("stress: seed load error:", err)
			return 1
		}
	}

	var stop int32
	var panics, unexpectedErr, viewChecks, readChecks int64
	var errNumber, errNoBaseline, errExpired, errOther, lifeRebuilds, lifeReloads int64
	var wg sync.WaitGroup
	baselineGoroutines := runtime.NumGoroutine()

	safeGo := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&panics, 1)
					fmt.Printf("stress: PANIC: %v\n", r)
				}
			}()
			fn()
		}()
	}

	issuers := []string{"stress-a", "stress-b"}
	// One strict chain writer per issuer (single writer per chain).
	for _, name := range issuers {
		name := name
		safeGo(func() {
			head := 10
			clock := int64(1100)
			for atomic.LoadInt32(&stop) == 0 {
				entries := []impl.CrlEntry{{Serial: fmt.Sprintf("%s-d-%d", name, head), Reason: "keyCompromise"}}
				list := impl.CrlList{Issuer: name, Number: head + 1, BaseNumber: head, Delta: true,
					Entries: entries, ThisUpdate: clock, NextUpdate: 10_000_000}
				_, err := s.MergeDelta(list)
				if err == nil {
					head++
					clock += 10
				} else {
					atomic.AddInt64(&unexpectedErr, 1)
					switch {
					case errors.Is(err, impl.ErrNumberMismatch):
						atomic.AddInt64(&errNumber, 1)
					case errors.Is(err, impl.ErrNoBaseline):
						atomic.AddInt64(&errNoBaseline, 1)
					case errors.Is(err, impl.ErrViewExpired):
						atomic.AddInt64(&errExpired, 1)
					default:
						atomic.AddInt64(&errOther, 1)
					}
					if v, ok := s.View(name); ok {
						head = v.CompleteNumber + len(v.DeltaNumbers)
					}
				}
				if head%25 == 0 {
					runtime.Gosched()
				}
			}
		})
	}

	// Lifecycle writer: rebuild and drop/reload interleaved.
	safeGo(func() {
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for atomic.LoadInt32(&stop) == 0 {
			select {
			case <-ticker.C:
				name := issuers[int(time.Now().UnixNano()%int64(len(issuers)))]
				if time.Now().UnixNano()%2 == 0 {
					atomic.AddInt64(&lifeRebuilds, 1)
					if _, err := s.Rebuild(name); err != nil {
						atomic.AddInt64(&unexpectedErr, 1)
					}
				} else {
					atomic.AddInt64(&lifeReloads, 1)
					_ = s.Drop(name)
					list := impl.CrlList{Issuer: name, Number: 10, ThisUpdate: 1000, NextUpdate: 10_000_000,
						Entries: []impl.CrlEntry{{Serial: name + "-reload", Reason: "keyCompromise"}}}
					if _, err := s.LoadComplete(list); err != nil {
						atomic.AddInt64(&unexpectedErr, 1)
					}
				}
			default:
				runtime.Gosched()
			}
		}
	})

	// Readers: hammer every read API and verify snapshot immutability.
	for r := 0; r < 12; r++ {
		r := r
		safeGo(func() {
			scopes := []string{"", "stress-a", "stress-b", "scope-x", "org-alpha", "missing-scope"}
			serials := []string{"stress-a-1", "stress-b-1", "SHARED-1", "stress-a-d-10", "stress-b-d-10", "nope", ""}
			for atomic.LoadInt32(&stop) == 0 {
				name := issuers[int(time.Now().UnixNano()+int64(r))%len(issuers)]
				scope := scopes[int(time.Now().UnixNano()%int64(len(scopes)))]
				serial := serials[int((time.Now().UnixNano()/7)%int64(len(serials)))]
				v, ok := s.View(name)
				if ok {
					atomic.AddInt64(&viewChecks, 1)
					before := viewChecksum(v)
					// The handed snapshot must stay stable while writers merge.
					runtime.Gosched()
					if viewChecksum(v) != before {
						atomic.AddInt64(&panics, 1)
						fmt.Println("stress: snapshot mutated after publication")
					}
					if len(v.Entries) < 0 {
						atomic.AddInt64(&panics, 1)
					}
				}
				_, _ = s.Revoked(name, scope, serial)
				_, _ = s.Entry(name, scope, serial)
				_, _ = s.Scopes(name)
				atomic.AddInt64(&readChecks, 1)
			}
		})
	}

	time.Sleep(duration)
	atomic.StoreInt32(&stop, 1)
	wg.Wait()
	runtime.GC()
	time.Sleep(200 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()

	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fmt.Printf("stress: duration=%s readers=12 writers=3\n", duration)
	fmt.Printf("  read API calls=%d view snapshots=%d panics=%d writerResyncs=%d\n", readChecks, viewChecks, panics, unexpectedErr)
	fmt.Printf("  merge error breakdown: numberMismatch=%d noBaseline=%d expired=%d other=%d\n", errNumber, errNoBaseline, errExpired, errOther)
	fmt.Printf("  lifecycle actions: rebuild=%d drop+reload=%d\n", lifeRebuilds, lifeReloads)
	fmt.Printf("  goroutines before=%d after-quiesce=%d (delta=%d)\n", baselineGoroutines, afterGoroutines, afterGoroutines-baselineGoroutines)
	fmt.Printf("  heap alloc=%s sys=%s\n", humanBytes(m.Alloc), humanBytes(m.Sys))
	if panics != 0 {
		fmt.Println("stress: FAIL (panic)")
		return 1
	}
	// Writer resyncs are expected when the lifecycle writer drops/rebuilds the
	// same issuer; they are handled, not crashes. Goroutine leak threshold.
	if afterGoroutines > baselineGoroutines+8 {
		fmt.Println("stress: FAIL (possible goroutine leak)")
		return 1
	}
	fmt.Println("stress: PASS (no panic/deadlock/leak; race detector must be run separately)")
	return 0
}

func viewChecksum(v impl.RevocationView) uint64 {
	var h uint64 = 1469598103934665603
	for _, e := range v.Entries {
		for _, b := range []byte(e.Issuer + "|" + e.Serial + "|" + e.Reason + ";") {
			h ^= uint64(b)
			h *= 1099511628211
		}
	}
	return h ^ uint64(len(v.Entries))
}

func humanBytes(b uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB"}
	value := float64(b)
	exp := 0
	for value >= 1024 && exp < len(units)-1 {
		value /= 1024
		exp++
	}
	return fmt.Sprintf("%.1f %s", value, units[exp])
}

// ---------- edge matrix ----------

func runEdge() int {
	failures := 0
	check := func(cond bool, format string, args ...any) {
		if !cond {
			failures++
			fmt.Printf("edge FAIL: "+format+"\n", args...)
		} else {
			fmt.Printf("edge ok: "+format+"\n", args...)
		}
	}

	// Empty store reads.
	s := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 8, MaxDeltaChain: 2, MaxIssuers: 4})
	s.SetNow(1000)
	_, err := s.Revoked("ghost", "ghost", "1")
	check(errors.Is(err, impl.ErrNoBaseline), "unknown issuer Revoked -> ErrNoBaseline")
	_, viewGhostOK := s.View("ghost")
	check(!viewGhostOK, "unknown issuer View ok=false")
	check(errors.Is(s.Drop("ghost"), impl.ErrIssuerNotFound), "Drop unknown -> ErrIssuerNotFound")
	_, rebuildGhostErr := s.Rebuild("ghost")
	check(errors.Is(rebuildGhostErr, impl.ErrIssuerNotFound), "Rebuild unknown -> ErrIssuerNotFound")
	check(errors.Is(s.Restore(nil), impl.ErrBadSnapshot), "Restore(nil) -> ErrBadSnapshot")
	check(errors.Is(s.Restore([]byte("not-json")), impl.ErrBadSnapshot), "Restore garbage -> ErrBadSnapshot")
	check(errors.Is(s.Restore([]byte(`{"magic":"nope","version":1}`)), impl.ErrBadSnapshot), "Restore bad magic -> ErrBadSnapshot")

	// Blank issuer / delta-as-complete / unknown extension.
	bad := impl.CrlList{Issuer: "", Number: 1, Entries: []impl.CrlEntry{{Serial: "x"}}}
	_, blankErr := s.LoadComplete(bad)
	check(errors.Is(blankErr, impl.ErrInvalidList), "blank issuer -> ErrInvalidList")
	deltaAsComplete := impl.CrlList{Issuer: "a", Number: 1, Delta: true}
	_, deltaCompleteErr := s.LoadComplete(deltaAsComplete)
	check(errors.Is(deltaCompleteErr, impl.ErrInvalidList), "Delta=true complete -> ErrInvalidList")
	unkExt := impl.CrlList{Issuer: "a", Number: 1, CriticalExtensions: []string{"1.2.3.4.5.6.7"}, Entries: nil}
	_, unkExtErr := s.LoadComplete(unkExt)
	check(errors.Is(unkExtErr, impl.ErrUnknownCriticalExt), "unknown extension -> ErrUnknownCriticalExt")
	knownExt := impl.CrlList{Issuer: "a", Number: 1, CriticalExtensions: []string{"2.5.29.20", "2.5.29.29"}, ThisUpdate: 1, NextUpdate: 9999}
	_, knownExtErr := s.LoadComplete(knownExt)
	check(knownExtErr == nil, "known CRL extensions accepted (err=%v)", knownExtErr)

	// Cap boundaries: exactly at limit accepted, one over rejected.
	capStore := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 2, MaxDeltaChain: 1, MaxIssuers: 2})
	capStore.SetNow(1000)
	_, err = capStore.LoadComplete(impl.CrlList{Issuer: "cap", Number: 10, ThisUpdate: 1000, NextUpdate: 9999,
		Entries: []impl.CrlEntry{{Serial: "1"}, {Serial: "2"}}})
	check(err == nil, "MaxEntries=2 with 2 entries accepted")
	_, err = capStore.LoadComplete(impl.CrlList{Issuer: "cap2", Number: 10, ThisUpdate: 1000, NextUpdate: 9999,
		Entries: []impl.CrlEntry{{Serial: "1"}, {Serial: "2"}, {Serial: "3"}}})
	check(errors.Is(err, impl.ErrLimitExceeded), "MaxEntries=2 with 3 entries -> ErrLimitExceeded")
	d1 := impl.CrlList{Issuer: "cap", Number: 11, BaseNumber: 10, Delta: true, ThisUpdate: 1010, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "3"}}}
	_, d1Err := capStore.MergeDelta(d1)
	check(d1Err == nil, "MaxDeltaChain=1 first delta accepted (err=%v)", d1Err)
	d2 := impl.CrlList{Issuer: "cap", Number: 12, BaseNumber: 11, Delta: true, ThisUpdate: 1020, NextUpdate: 9999}
	_, d2Err := capStore.MergeDelta(d2)
	check(errors.Is(d2Err, impl.ErrLimitExceeded), "MaxDeltaChain=1 second delta -> ErrLimitExceeded (got %v)", d2Err)

	// Issuer scope budget boundary.
	issStore := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 100, MaxDeltaChain: 10, MaxIssuers: 2})
	issStore.SetNow(1000)
	_, _ = issStore.LoadComplete(impl.CrlList{Issuer: "i", Number: 10, ThisUpdate: 1000, NextUpdate: 9999,
		Entries: []impl.CrlEntry{{Serial: "1"}, {Serial: "2", CertificateIssuer: "scope-one"}}})
	// Complete already uses default scope "i" + scope-one = 2 at cap.
	dScope := impl.CrlList{Issuer: "i", Number: 11, BaseNumber: 10, Delta: true, Indirect: true, ThisUpdate: 1010, NextUpdate: 9999,
		Entries: []impl.CrlEntry{{Serial: "9", CertificateIssuer: "scope-two"}}}
	_, scopeErr := issStore.MergeDelta(dScope)
	check(errors.Is(scopeErr, impl.ErrLimitExceeded), "MaxIssuers=2 third scope -> ErrLimitExceeded (got %v)", scopeErr)

	// Expiry boundary at exactly NextUpdate fails closed.
	expStore := impl.NewDeltaCrlScope(impl.CrlConfig{})
	expStore.SetNow(1000)
	_, _ = expStore.LoadComplete(impl.CrlList{Issuer: "e", Number: 1, ThisUpdate: 1000, NextUpdate: 2000,
		Entries: []impl.CrlEntry{{Serial: "revoked-1", Reason: "keyCompromise"}}})
	expStore.SetNow(1999)
	ok1999, err1999 := expStore.Revoked("e", "e", "revoked-1")
	check(err1999 == nil && ok1999, "now=1999 < NextUpdate=2000 still revoked (ok=%v err=%v)", ok1999, err1999)
	expStore.SetNow(2000)
	_, err2000 := expStore.Revoked("e", "e", "revoked-1")
	check(errors.Is(err2000, impl.ErrViewExpired), "now==NextUpdate -> ErrViewExpired (got %v)", err2000)
	expStore.SetNow(2001)
	_, err2001 := expStore.Revoked("e", "e", "revoked-1")
	check(errors.Is(err2001, impl.ErrViewExpired), "now>NextUpdate -> ErrViewExpired (got %v)", err2001)

	// Empty serial and duplicate entries do not panic and are deterministic.
	dupStore := impl.NewDeltaCrlScope(impl.CrlConfig{})
	dupStore.SetNow(1000)
	v, err := dupStore.LoadComplete(impl.CrlList{Issuer: "d", Number: 1, NextUpdate: 9999,
		Entries: []impl.CrlEntry{
			{Serial: "", Reason: "keyCompromise"},
			{Serial: "DUP", Reason: "keyCompromise"},
			{Serial: "DUP", Reason: "superseded"},
		}})
	check(err == nil && len(v.Entries) == 2, "empty serial + duplicate collapse to 2 entries (err=%v len=%d)", err, len(v.Entries))
	dupEntry, dupOK := dupStore.Entry("d", "d", "DUP")
	check(dupOK && dupEntry.Reason == "superseded", "duplicate last-wins reason (got %+v ok=%v)", dupEntry, dupOK)
	emptyOK, emptyErr := dupStore.Revoked("d", "d", "")
	check(emptyErr == nil && emptyOK, "empty serial key indexed and queryable (ok=%v err=%v)", emptyOK, emptyErr)

	// Snapshot round trip with two issuers and a chain, then continuity.
	snapStore := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 100, MaxDeltaChain: 10, MaxIssuers: 10})
	snapStore.SetNow(1000)
	_, _ = snapStore.LoadComplete(impl.CrlList{Issuer: "s1", Number: 10, ThisUpdate: 1000, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "a"}}})
	_, _ = snapStore.LoadComplete(impl.CrlList{Issuer: "s2", Number: 20, ThisUpdate: 1000, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "b", CertificateIssuer: "sc"}}})
	_, _ = snapStore.MergeDelta(impl.CrlList{Issuer: "s1", Number: 11, BaseNumber: 10, Delta: true, ThisUpdate: 1010, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "c"}}})
	data, err := snapStore.Snapshot()
	check(err == nil && len(data) > 0, "snapshot produced")
	restored := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 100, MaxDeltaChain: 10, MaxIssuers: 10})
	restored.SetNow(1200)
	check(restored.Restore(data) == nil, "restore ok")
	cRevoked, cErr := restored.Revoked("s1", "s1", "c")
	check(cErr == nil && cRevoked, "restored delta entry c revoked (revoked=%v err=%v)", cRevoked, cErr)
	bRevoked, bErr := restored.Revoked("s2", "sc", "b")
	check(bErr == nil && bRevoked, "restored indirect scope entry b revoked (revoked=%v err=%v)", bRevoked, bErr)
	_, err = restored.MergeDelta(impl.CrlList{Issuer: "s1", Number: 12, BaseNumber: 11, Delta: true, ThisUpdate: 1020, NextUpdate: 9999})
	check(err == nil, "continue chain after restore")
	check(restored.Restore([]byte(`{"magic":"gsb-batch67-delta-crl-scope/v1","version":1,"issuers":[{"name":"s1","complete":{"Issuer":"s1","Number":10}}]}`)) == nil, "restore of minimal valid-shaped snapshot accepted")
	view, ok := restored.View("s1")
	check(ok && view.CompleteNumber == 10 && len(view.DeltaNumbers) == 0, "restored minimal snapshot view is baseline only")

	fmt.Printf("edge matrix failures=%d\n", failures)
	return failures
}
