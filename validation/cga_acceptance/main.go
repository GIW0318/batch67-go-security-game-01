package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-net-02"
)

const baselineAddressesPerSecond = 1000.0

type generationReport struct {
	Count                      int     `json:"count"`
	ElapsedMilliseconds        float64 `json:"elapsed_ms"`
	AddressesPerSecond         float64 `json:"addresses_per_second"`
	BaselineAddressesPerSecond float64 `json:"baseline_addresses_per_second"`
	MinIterations              int     `json:"min_hash_iterations"`
	MedianIterations           float64 `json:"median_hash_iterations"`
	P95Iterations              int     `json:"p95_hash_iterations"`
	P99Iterations              int     `json:"p99_hash_iterations"`
	MaxIterations              int     `json:"max_hash_iterations"`
	MeanIterations             float64 `json:"mean_hash_iterations"`
	TotalHashAttempts          int     `json:"total_hash_attempts"`
	WithinEightCount           int     `json:"iterations_at_most_8_count"`
	WithinEightRate            float64 `json:"iterations_at_most_8_rate"`
	ThresholdIterations        int     `json:"threshold_hash_iterations"`
	IterationThresholdMet      bool    `json:"iteration_threshold_met"`
	RateThresholdMet           bool    `json:"rate_threshold_met"`
}

type attackReport struct {
	Total               int            `json:"total"`
	PlannedByCategory   map[string]int `json:"planned_by_category"`
	Dropped             int            `json:"dropped"`
	Misaccepted         int            `json:"misaccepted"`
	CacheLeaks          int            `json:"cache_leaks"`
	DropRate            float64        `json:"drop_rate"`
	HashRejected        int            `json:"hash_mismatch_rejected"`
	ReplayRejected      int            `json:"replay_rejected"`
	RouterRejected      int            `json:"unauthorized_router_rejected"`
	ErrorKinds          map[string]int `json:"error_kinds"`
	MisacceptedExamples []string       `json:"misaccepted_examples"`
	VerifiedCounter     int            `json:"verified_counter"`
	RouterOKCounter     int            `json:"router_ok_counter"`
}

type duplicateReport struct {
	Groups       int   `json:"groups"`
	Fanout       int   `json:"fanout"`
	Success      int64 `json:"success"`
	Replay       int64 `json:"replay"`
	OtherErrors  int64 `json:"other_errors"`
	Panics       int64 `json:"panics"`
	ExactWinners bool  `json:"exact_one_winner_per_group"`
}

type mixedReport struct {
	Events             int64 `json:"events"`
	AcceptedValid      int64 `json:"accepted_valid"`
	AcceptedAuthorized int64 `json:"accepted_authorized_router"`
	MaliciousAccepted  int64 `json:"malicious_accepted"`
	MaliciousDropped   int64 `json:"malicious_dropped"`
	UnexpectedErrors   int64 `json:"unexpected_valid_errors"`
	Panics             int64 `json:"panics"`
}

type acceptanceReport struct {
	StartedAt       time.Time        `json:"started_at"`
	FinishedAt      time.Time        `json:"finished_at"`
	GoVersion       string           `json:"go_version"`
	Generations     generationReport `json:"generations"`
	SerialAttack    attackReport     `json:"serial_attack"`
	DuplicateRace   duplicateReport  `json:"concurrent_duplicate"`
	MixedConcurrent mixedReport      `json:"concurrent_mixed"`
	TracePath       string           `json:"trace_path"`
	ReportPath      string           `json:"report_path"`
	Pass            bool             `json:"pass"`
	Failures        []string         `json:"failures"`
}

type plannedEvent struct {
	category string
	index    int
	variant  int
}

func main() {
	generationCount := flag.Int("generations", 2000, "number of distinct addresses to generate")
	advertisementCount := flag.Int("advertisements", 100000, "number of serial malicious advertisements")
	workers := flag.Int("workers", 32, "concurrent workers for mixed sampling")
	eventsPerWorker := flag.Int("events-per-worker", 250, "mixed events per worker")
	outDir := flag.String("outdir", "validation/runs", "directory for JSON and trace artifacts")
	tracePath := flag.String("trace", "", "JSONL trace path (default: outdir/trace-<unix>.jsonl)")
	baselineRate := flag.Float64("baseline-rate", baselineAddressesPerSecond, "minimum accepted generation rate in addresses per second")
	requireIteration := flag.Bool("require-iteration", false, "fail if worst-case sampled collision iterations exceed 8")
	flag.Parse()

	started := time.Now()
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create output directory: %v\n", err)
		os.Exit(2)
	}
	trace := *tracePath
	if trace == "" {
		trace = filepath.Join(*outDir, fmt.Sprintf("trace-%d.jsonl", started.UnixNano()))
	}

	report := acceptanceReport{
		StartedAt: started,
		TracePath: trace,
		Failures:  []string{},
	}
	report.GoVersion = goVersion()
	report.Generations = benchmarkGenerations(*generationCount, *baselineRate)
	if *advertisementCount > 0 {
		report.SerialAttack = runSerialAttack(*advertisementCount)
	}
	report.DuplicateRace = runConcurrentDuplicates(200, 16)
	report.MixedConcurrent = runMixedConcurrent(*workers, *eventsPerWorker)
	if err := writeBoundaryTrace(trace); err != nil {
		report.Failures = append(report.Failures, "trace: "+err.Error())
	}

	report.FinishedAt = time.Now()
	report.Pass = evaluateReport(&report, *requireIteration)
	reportPath := filepath.Join(*outDir, fmt.Sprintf("acceptance-%d.json", started.UnixNano()))
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal report: %v\n", err)
		os.Exit(2)
	}
	if err := os.WriteFile(reportPath, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write report: %v\n", err)
		os.Exit(2)
	}
	latest := filepath.Join(*outDir, "latest-acceptance.json")
	_ = os.WriteFile(latest, data, 0o644)
	report.ReportPath = reportPath

	fmt.Printf("%s\n", string(data))
	if !report.Pass {
		fmt.Fprintln(os.Stderr, "ACCEPTANCE_FAILED")
		for _, failure := range report.Failures {
			fmt.Fprintf(os.Stderr, "- %s\n", failure)
		}
		os.Exit(1)
	}
	fmt.Println("ACCEPTANCE_PASS")
}

func newAcceptanceNode(cacheEntries int) *impl.CgaSendValidation {
	return impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision:    8192,
		MaxCacheEntries: cacheEntries,
		TimestampWindow: 1_000_000_000,
		CacheLifetime:   1_000_000_000,
		MaxUnverified:   1_000_000_000,
	})
}

func mustConfigure(node *impl.CgaSendValidation) {
	if err := node.ConfigureInterface("eth0", "2001:db8:1:2", 8); err != nil {
		panic(fmt.Sprintf("configure: %v", err))
	}
}

func benchmarkGenerations(count int, baselineRate float64) generationReport {
	report := generationReport{ThresholdIterations: 8, BaselineAddressesPerSecond: baselineRate}
	if count <= 0 {
		return report
	}
	node := newAcceptanceNode(1_000_000)
	mustConfigure(node)
	iterations := make([]int, 0, count)
	start := time.Now()
	for i := 0; i < count; i++ {
		addr, err := node.GenerateAddress("eth0", fmt.Sprintf("perf-key-%06d", i), fmt.Sprintf("perf-ext-%06d", i))
		if err != nil {
			panic(fmt.Sprintf("generate %d: %v", i, err))
		}
		iterations = append(iterations, addr.Collision+1)
	}
	elapsed := time.Since(start)
	sort.Ints(iterations)
	total := 0
	withinEight := 0
	for _, value := range iterations {
		total += value
		if value <= 8 {
			withinEight++
		}
	}
	report.Count = count
	report.ElapsedMilliseconds = float64(elapsed.Microseconds()) / 1000
	report.AddressesPerSecond = float64(count) / elapsed.Seconds()
	report.MinIterations = iterations[0]
	report.MaxIterations = iterations[len(iterations)-1]
	report.MeanIterations = float64(total) / float64(count)
	report.MedianIterations = medianInts(iterations)
	report.P95Iterations = percentileInts(iterations, 0.95)
	report.P99Iterations = percentileInts(iterations, 0.99)
	report.TotalHashAttempts = total
	report.WithinEightCount = withinEight
	report.WithinEightRate = float64(withinEight) / float64(count)
	report.IterationThresholdMet = report.MaxIterations <= report.ThresholdIterations
	report.RateThresholdMet = report.AddressesPerSecond >= baselineRate
	return report
}

func runSerialAttack(total int) attackReport {
	report := attackReport{
		PlannedByCategory:   map[string]int{},
		ErrorKinds:          map[string]int{},
		MisacceptedExamples: []string{},
	}
	node := newAcceptanceNode(200_000)
	mustConfigure(node)

	baseCount := 10_000
	if total < 30_000 {
		baseCount = total / 10
	}
	if baseCount < 100 {
		baseCount = 100
	}
	type replayBase struct {
		older impl.Advertisement
	}
	bases := make([]replayBase, 0, baseCount)
	for i := 0; i < baseCount; i++ {
		addr, err := node.GenerateAddress("eth0", fmt.Sprintf("replay-base-key-%d", i), fmt.Sprintf("replay-base-ext-%d", i))
		if err != nil {
			panic(err)
		}
		timestamp := int64(1_000_000 + i)
		lladdr := fmt.Sprintf("aa:bb:cc:10:%04x", i%65536)
		original, err := node.SignAdvertisement(impl.Advertisement{Address: addr, Timestamp: timestamp, LLAddr: lladdr})
		if err != nil {
			panic(err)
		}
		if _, err := node.VerifyAdvertisement("eth0", original); err != nil {
			panic(fmt.Sprintf("preload replay base %d: %v", i, err))
		}
		older := original
		older.Timestamp = timestamp - 1000
		older.Signature = ""
		older, err = node.SignAdvertisement(older)
		if err != nil {
			panic(err)
		}
		bases = append(bases, replayBase{older: older})
	}

	hashCount := total / 3
	routerCount := total / 3
	replayCount := total - hashCount - routerCount
	plans := make([]plannedEvent, 0, total)
	for i := 0; i < hashCount; i++ {
		plans = append(plans, plannedEvent{category: "hash_mismatch", index: i, variant: i % 3})
	}
	for i := 0; i < replayCount; i++ {
		plans = append(plans, plannedEvent{category: "replay", index: i, variant: i % 2})
	}
	for i := 0; i < routerCount; i++ {
		plans = append(plans, plannedEvent{category: "unauthorized_router", index: i, variant: i % 2})
	}
	rng := rand.New(rand.NewSource(20261209))
	rng.Shuffle(len(plans), func(i, j int) { plans[i], plans[j] = plans[j], plans[i] })

	hashKeys := make(map[string]struct{})
	routerKeys := make(map[string]struct{})
	for sequence, plan := range plans {
		report.PlannedByCategory[plan.category]++
		var adv impl.Advertisement

		switch plan.category {
		case "hash_mismatch":
			addr, err := node.GenerateAddress("eth0", fmt.Sprintf("hash-key-%d", plan.index), fmt.Sprintf("hash-ext-%d", plan.index))
			if err != nil {
				panic(err)
			}
			switch plan.variant {
			case 0:
				addr.InterfaceID = strings.Repeat("0", 16)
			case 1:
				addr.Collision++
			case 2:
				rogue := addr
				rogue.PublicKey = fmt.Sprintf("hash-rogue-key-%d", plan.index)
				addr = rogue
			}
			adv, err = node.SignAdvertisement(impl.Advertisement{
				Address:   addr,
				Timestamp: int64(2_000_000 + plan.index),
				LLAddr:    "aa:bb:cc:00:00:01",
			})
			if err != nil {
				panic(err)
			}
			hashKeys[adv.Address.AddressString()] = struct{}{}

		case "replay":
			base := bases[plan.index%len(bases)]
			if plan.variant == 0 {
				adv = base.older
			} else {
				adv = bases[plan.index%len(bases)].older
				adv.Timestamp = adv.Timestamp + 1000
				signed, err := node.SignAdvertisement(adv)
				if err != nil {
					panic(err)
				}
				adv = signed
			}

		case "unauthorized_router":
			addr, err := node.GenerateAddress("eth0", fmt.Sprintf("router-key-%d", plan.index), fmt.Sprintf("router-ext-%d", plan.index))
			if err != nil {
				panic(err)
			}
			proof := fmt.Sprintf("unauthorized-proof-%d", plan.index)
			if plan.variant == 1 {
				_ = node.AuthorizeRouter("eth0", "aa:bb:cc:dd:ee:ff", "authorized-proof")
				adv, err = node.SignAdvertisement(impl.Advertisement{
					Address: addr, Timestamp: int64(3_000_000 + plan.index),
					LLAddr: "aa:bb:cc:dd:ee:ff", Router: true, RouterProof: proof,
				})
			} else {
				adv, err = node.SignAdvertisement(impl.Advertisement{
					Address: addr, Timestamp: int64(3_000_000 + plan.index),
					LLAddr: fmt.Sprintf("aa:bb:cc:%02x:%02x:%02x", (plan.index>>16)&255, (plan.index>>8)&255, plan.index&255),
					Router: true, RouterProof: proof,
				})
			}
			if err != nil {
				panic(err)
			}
			routerKeys[adv.Address.AddressString()] = struct{}{}
		}

		_, err := node.VerifyAdvertisement("eth0", adv)
		report.Total++
		if err == nil {
			report.Misaccepted++
			if len(report.MisacceptedExamples) < 20 {
				report.MisacceptedExamples = append(report.MisacceptedExamples,
					fmt.Sprintf("seq=%d category=%s variant=%d address=%s ll=%s router=%v", sequence, plan.category, plan.variant, adv.Address.AddressString(), adv.LLAddr, adv.Router))
			}
			continue
		}
		report.Dropped++
		kind := errorKind(err)
		report.ErrorKinds[kind]++
		switch kind {
		case "hash_leading_zeros":
			report.HashRejected++
		case "timestamp_replay":
			report.ReplayRejected++
		case "router_unauthorized":
			report.RouterRejected++
		}
	}

	for key := range hashKeys {
		if _, ok := node.Lookup("eth0", key); ok {
			report.CacheLeaks++
		}
	}
	for key := range routerKeys {
		if _, ok := node.Lookup("eth0", key); ok {
			report.CacheLeaks++
		}
	}
	stats := node.Stats()
	report.VerifiedCounter = stats.Verified
	report.RouterOKCounter = stats.RouterOK
	if report.Total > 0 {
		report.DropRate = float64(report.Dropped) / float64(report.Total)
	}
	return report
}

func runConcurrentDuplicates(groups, fanout int) duplicateReport {
	report := duplicateReport{Groups: groups, Fanout: fanout, ExactWinners: true}
	node := newAcceptanceNode(100_000)
	mustConfigure(node)
	for group := 0; group < groups; group++ {
		addr, err := node.GenerateAddress("eth0", fmt.Sprintf("dup-key-%d", group), fmt.Sprintf("dup-ext-%d", group))
		if err != nil {
			panic(err)
		}
		adv, err := node.SignAdvertisement(impl.Advertisement{
			Address: addr, Timestamp: int64(group + 1), LLAddr: fmt.Sprintf("aa:bb:cc:du:%04x", group%65536),
		})
		if err != nil {
			panic(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var winners, replays, others int64
		for i := 0; i < fanout; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					if recovered := recover(); recovered != nil {
						atomic.AddInt64(&report.Panics, 1)
						fmt.Fprintf(os.Stderr, "duplicate goroutine panic: %v\n", recovered)
					}
				}()
				<-start
				_, verifyErr := node.VerifyAdvertisement("eth0", adv)
				switch {
				case verifyErr == nil:
					atomic.AddInt64(&winners, 1)
				case errors.Is(verifyErr, impl.ErrTimestampReplay):
					atomic.AddInt64(&replays, 1)
				default:
					atomic.AddInt64(&others, 1)
				}
			}()
		}
		close(start)
		wg.Wait()
		report.Success += atomic.LoadInt64(&winners)
		report.Replay += atomic.LoadInt64(&replays)
		report.OtherErrors += atomic.LoadInt64(&others)
		if winners != 1 || replays != int64(fanout-1) || others != 0 {
			report.ExactWinners = false
		}
	}
	return report
}

func runMixedConcurrent(workers, eventsPerWorker int) mixedReport {
	report := mixedReport{}
	node := newAcceptanceNode(200_000)
	mustConfigure(node)
	if err := node.AuthorizeRouter("eth0", "aa:bb:cc:aa:00", "authorized-router-proof"); err != nil {
		panic(err)
	}

	var sequence atomic.Int64
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&report.Panics, 1)
					fmt.Fprintf(os.Stderr, "mixed worker panic: %v\n", recovered)
				}
			}()
			for i := 0; i < eventsPerWorker; i++ {
				seq := sequence.Add(1)
				kind := seq % 8
				var adv impl.Advertisement
				var malicious bool
				switch kind {
				case 0, 1:
					addr := mustGenerate(node, fmt.Sprintf("mixed-valid-key-%d-%d", workerID, i), fmt.Sprintf("mixed-valid-ext-%d-%d", workerID, i))
					adv = mustSign(node, impl.Advertisement{Address: addr, Timestamp: seq + 1_000_000, LLAddr: fmt.Sprintf("aa:bb:cc:va:%04x", seq%65536)})
				case 2, 3:
					addr := mustGenerate(node, fmt.Sprintf("mixed-hash-key-%d-%d", workerID, i), fmt.Sprintf("mixed-hash-ext-%d-%d", workerID, i))
					addr.InterfaceID = strings.Repeat("f", 16)
					adv = mustSign(node, impl.Advertisement{Address: addr, Timestamp: seq + 2_000_000, LLAddr: "aa:bb:cc:ha:00:01"})
					malicious = true
				case 4:
					addr := mustGenerate(node, fmt.Sprintf("mixed-replay-key-%d", seq), fmt.Sprintf("mixed-replay-ext-%d", seq))
					original := mustSign(node, impl.Advertisement{Address: addr, Timestamp: seq + 3_000_000, LLAddr: fmt.Sprintf("aa:bb:cc:rp:%04x", seq%65536)})
					if _, err := node.VerifyAdvertisement("eth0", original); err != nil {
						atomic.AddInt64(&report.UnexpectedErrors, 1)
						continue
					}
					adv = original
				case 5:
					addr := mustGenerate(node, fmt.Sprintf("mixed-router-bad-key-%d", seq), fmt.Sprintf("mixed-router-bad-ext-%d", seq))
					adv = mustSign(node, impl.Advertisement{Address: addr, Timestamp: seq + 4_000_000, LLAddr: "aa:bb:cc:rr:00:01", Router: true, RouterProof: "bad"})
					malicious = true
				case 6:
					addr := mustGenerate(node, fmt.Sprintf("mixed-router-ok-key-%d", seq), fmt.Sprintf("mixed-router-ok-ext-%d", seq))
					adv = mustSign(node, impl.Advertisement{Address: addr, Timestamp: seq + 5_000_000, LLAddr: "aa:bb:cc:aa:00", Router: true, RouterProof: "authorized-router-proof"})
				default:
					addr := mustGenerate(node, fmt.Sprintf("mixed-valid2-key-%d", seq), fmt.Sprintf("mixed-valid2-ext-%d", seq))
					adv = mustSign(node, impl.Advertisement{Address: addr, Timestamp: seq + 6_000_000, LLAddr: fmt.Sprintf("aa:bb:cc:vb:%04x", seq%65536)})
				}

				_, err := node.VerifyAdvertisement("eth0", adv)
				atomic.AddInt64(&report.Events, 1)
				if err == nil {
					if malicious {
						atomic.AddInt64(&report.MaliciousAccepted, 1)
					} else if kind == 6 {
						atomic.AddInt64(&report.AcceptedAuthorized, 1)
					} else {
						atomic.AddInt64(&report.AcceptedValid, 1)
					}
					continue
				}
				if malicious {
					atomic.AddInt64(&report.MaliciousDropped, 1)
				} else if kind == 4 && errors.Is(err, impl.ErrTimestampReplay) {
					atomic.AddInt64(&report.MaliciousDropped, 1)
				} else {
					atomic.AddInt64(&report.UnexpectedErrors, 1)
				}
			}
		}(worker)
	}
	wg.Wait()
	return report
}

func writeBoundaryTrace(path string) error {
	node := impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision: 8192, MaxCacheEntries: 1000, TimestampWindow: 5, CacheLifetime: 1000, MaxUnverified: 1000,
	})
	if err := node.ConfigureInterface("eth0", "2001:db8:1:2", 8); err != nil {
		return err
	}
	addr, err := node.GenerateAddress("eth0", "boundary-trace-key", "boundary-trace-ext")
	if err != nil {
		return err
	}

	type traceRecord map[string]any
	records := []traceRecord{}
	sequence := 0
	record := func(phase string, timestamp int64, expected string, router bool) {
		sequence++
		adv := mustSign(node, impl.Advertisement{Address: addr, Timestamp: timestamp, LLAddr: "aa:bb:cc:bd:00:01", Router: router})
		_, verifyErr := node.VerifyAdvertisement("eth0", adv)
		kind := "accepted"
		if verifyErr != nil {
			kind = errorKind(verifyErr)
		}
		records = append(records, traceRecord{
			"seq": sequence, "phase": phase, "timestamp": timestamp, "expected": expected,
			"result": kind, "accepted": verifyErr == nil,
		})
	}
	node.SetNow(0)
	record("window_lower_out", -6, "timestamp_window", false)
	record("window_lower_boundary", -5, "accepted", false)
	record("window_upper_boundary_newer", 5, "accepted", false)
	record("window_upper_out", 6, "timestamp_window", false)
	record("exact_replay", 5, "timestamp_replay", false)
	record("older_inside_window", 4, "timestamp_replay", false)
	node.SetNow(10)
	record("shifted_window_boundary_equal_watermark", 5, "timestamp_replay", false)
	record("new_upper_boundary", 15, "accepted", false)
	record("after_upper_boundary", 16, "timestamp_window", false)

	traceNode := impl.NewCgaSendValidation(impl.CgaConfig{MaxCollision: 8192, MaxCacheEntries: 1000, TimestampWindow: 5, CacheLifetime: 1000, MaxUnverified: 1000})
	if err := traceNode.ConfigureInterface("eth0", "2001:db8:1:2", 8); err != nil {
		return err
	}
	traceAddr, err := traceNode.GenerateAddress("eth0", "concurrent-boundary-key", "concurrent-boundary-ext")
	if err != nil {
		return err
	}
	traceNode.SetNow(0)
	timestamps := []int64{-5, 5, 5, 4, 6, -6, 0, 3}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	completion := 0
	for _, timestamp := range timestamps {
		wg.Add(1)
		go func(ts int64) {
			defer wg.Done()
			adv := mustSign(traceNode, impl.Advertisement{Address: traceAddr, Timestamp: ts, LLAddr: "aa:bb:cc:cb:00:01"})
			_, verifyErr := traceNode.VerifyAdvertisement("eth0", adv)
			mu.Lock()
			defer mu.Unlock()
			completion++
			kind := "accepted"
			if verifyErr != nil {
				kind = errorKind(verifyErr)
			}
			records = append(records, traceRecord{"seq": 100 + completion, "phase": "concurrent_boundary", "timestamp": ts, "result": kind, "accepted": verifyErr == nil, "completion_order": completion})
		}(timestamp)
	}
	close(start)
	wg.Wait()

	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	for _, record := range records {
		if err := encoder.Encode(record); err != nil {
			return err
		}
	}
	return nil
}

func evaluateReport(report *acceptanceReport, requireIteration bool) bool {
	if !report.Generations.RateThresholdMet {
		report.Failures = append(report.Failures, fmt.Sprintf("generation rate %.1f/s below baseline %.0f/s", report.Generations.AddressesPerSecond, report.Generations.BaselineAddressesPerSecond))
	}
	if requireIteration && !report.Generations.IterationThresholdMet {
		report.Failures = append(report.Failures, fmt.Sprintf("worst-case hash iterations %d exceeds threshold %d", report.Generations.MaxIterations, report.Generations.ThresholdIterations))
	}
	attack := report.SerialAttack
	if attack.Total > 0 {
		if attack.Misaccepted != 0 {
			report.Failures = append(report.Failures, fmt.Sprintf("serial attack misaccepted %d", attack.Misaccepted))
		}
		if attack.CacheLeaks != 0 {
			report.Failures = append(report.Failures, fmt.Sprintf("unverified cache leaks %d", attack.CacheLeaks))
		}
		if attack.Dropped != attack.Total {
			report.Failures = append(report.Failures, fmt.Sprintf("dropped %d/%d", attack.Dropped, attack.Total))
		}
		if attack.HashRejected != attack.PlannedByCategory["hash_mismatch"] {
			report.Failures = append(report.Failures, fmt.Sprintf("hash rejected %d/%d", attack.HashRejected, attack.PlannedByCategory["hash_mismatch"]))
		}
		if attack.ReplayRejected != attack.PlannedByCategory["replay"] {
			report.Failures = append(report.Failures, fmt.Sprintf("replay rejected %d/%d", attack.ReplayRejected, attack.PlannedByCategory["replay"]))
		}
		if attack.RouterRejected != attack.PlannedByCategory["unauthorized_router"] {
			report.Failures = append(report.Failures, fmt.Sprintf("router rejected %d/%d", attack.RouterRejected, attack.PlannedByCategory["unauthorized_router"]))
		}
	}
	if report.DuplicateRace.Panics != 0 || !report.DuplicateRace.ExactWinners || report.DuplicateRace.Success != int64(report.DuplicateRace.Groups) {
		report.Failures = append(report.Failures, "concurrent duplicate winner invariant failed")
	}
	mixed := report.MixedConcurrent
	if mixed.Panics != 0 || mixed.MaliciousAccepted != 0 || mixed.UnexpectedErrors != 0 {
		report.Failures = append(report.Failures, fmt.Sprintf("mixed concurrency invariant failed: %+v", mixed))
	}
	return len(report.Failures) == 0
}

func mustGenerate(node *impl.CgaSendValidation, key, ext string) impl.CgaAddress {
	addr, err := node.GenerateAddress("eth0", key, ext)
	if err != nil {
		panic(err)
	}
	return addr
}

func mustSign(node *impl.CgaSendValidation, adv impl.Advertisement) impl.Advertisement {
	signed, err := node.SignAdvertisement(adv)
	if err != nil {
		panic(err)
	}
	return signed
}

func errorKind(err error) string {
	switch {
	case errors.Is(err, impl.ErrLeadingZeros):
		return "hash_leading_zeros"
	case errors.Is(err, impl.ErrBadSignature):
		return "bad_signature"
	case errors.Is(err, impl.ErrTimestampWindow):
		return "timestamp_window"
	case errors.Is(err, impl.ErrTimestampReplay):
		return "timestamp_replay"
	case errors.Is(err, impl.ErrRouterUnauthorized):
		return "router_unauthorized"
	case errors.Is(err, impl.ErrCacheBudget):
		return "cache_budget"
	case errors.Is(err, impl.ErrUnverifiedBudget):
		return "unverified_budget"
	case errors.Is(err, impl.ErrUnknownInterface):
		return "unknown_interface"
	default:
		return err.Error()
	}
}

func medianInts(values []int) float64 {
	n := len(values)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return float64(values[n/2])
	}
	return float64(values[n/2-1]+values[n/2]) / 2
}

func percentileInts(values []int, percentile float64) int {
	if len(values) == 0 {
		return 0
	}
	index := int(float64(len(values)-1) * percentile)
	return values[index]
}

func goVersion() string {
	if data, err := os.ReadFile("/proc/version"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) > 2 {
			return fields[2]
		}
	}
	return "unknown"
}
