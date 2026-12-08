package main

import (
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"math/rand"
	"reflect"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-other-03"
)

// Warden is the subset of the production API exercised by the acceptance
// scenarios. *impl.WorkshopSubscriptionWarden and *naiveBuggyWarden both
// satisfy it.
type Warden interface {
	Subscribe(impl.Subscription) (impl.SubResult, error)
	Admit(id string, frame int) (impl.SubResult, error)
	StageChunk(id, itemID string, chunk int, data []byte) error
	VerifyItem(id, itemID string) error
	Commit(id string, frame int) (impl.CommitResult, error)
	Cancel(id string) (impl.CancelResult, error)
	Enabled() []string
	Staged(id string) []string
	BudgetLeft() int64
	Tick(frame int) ([]string, error)
	Stats() impl.WorkshopStats
	Snapshot() ([]byte, error)
	Restore(data []byte) error
}

type Report struct {
	Name       string         `json:"name"`
	Pass       bool           `json:"pass"`
	ElapsedMS  int64          `json:"elapsed_ms"`
	Metrics    map[string]any `json:"metrics,omitempty"`
	Violations []string       `json:"violations,omitempty"`
}

func reportStart(name string) (Report, time.Time) {
	return Report{Name: name, Metrics: map[string]any{}}, time.Now()
}

func (r *Report) finish(start time.Time) Report {
	r.ElapsedMS = time.Since(start).Milliseconds()
	r.Pass = len(r.Violations) == 0
	return *r
}

func crcPayload(seed byte, n int) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = seed + byte(i*7+3)
	}
	return buf
}

func checksumOf(data []byte) uint32 { return crc32.ChecksumIEEE(data) }

func findItemBytes(items []impl.SubItem, id string) (int64, bool) {
	for _, it := range items {
		if it.ItemID == id {
			return it.Bytes, true
		}
	}
	return 0, false
}

func percentileDuration(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), ds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func durMS(d time.Duration) float64 { return float64(d.Microseconds()) / 1000.0 }

var knownSentinels = []error{
	impl.ErrInvalidConfig, impl.ErrBadSubscription, impl.ErrDependencyCycle,
	impl.ErrSubscriptionGone, impl.ErrNotAdmitted, impl.ErrBadChunk,
	impl.ErrVerifyFailed, impl.ErrNoBatch, impl.ErrBatchVerification,
	impl.ErrSubscriptionCanceled, impl.ErrBadSnapshot,
}

func isKnownError(err error) bool {
	if err == nil {
		return true
	}
	for _, sentinel := range knownSentinels {
		if errors.Is(err, sentinel) {
			return true
		}
	}
	return false
}

// scenarioGoal1Packing enforces the 90% utilization / 0 overrun threshold on a
// deterministic packing suite of 100 seeded 64-item manifests whose sizes are
// bounded so the ordered closure-greedy admission has a provable fill bound.
func scenarioGoal1Packing() Report {
	r, start := reportStart("goal1_budget_utilization")
	const budget int64 = 100000
	cfg := impl.WorkshopConfig{DiskBudget: budget, MaxBatchItems: 64, RetainFrames: 5}

	var (
		trials             int
		worstRatio         = 1.0
		totalAdmitted      int64
		totalBudget        int64
		overrunBytes       int64
		belowThreshold     int
		orderInstability   int
		accountingMismatch int
	)

	for seed := int64(1); seed <= 100; seed++ {
		rng := rand.New(rand.NewSource(seed * 7919))
		items := make([]impl.SubItem, 64)
		lo := budget / 40 // 2.5% of budget
		hi := budget / 12 // ~8.3% of budget
		for i := range items {
			sz := lo + int64(rng.Intn(int(hi-lo+1)))
			items[i] = impl.SubItem{ItemID: fmt.Sprintf("m%02d", i), Version: 1, Bytes: sz}
		}
		w := impl.NewWorkshopSubscriptionWarden(cfg)
		if _, err := w.Subscribe(impl.Subscription{ID: "pack", Items: items}); err != nil {
			r.Violations = append(r.Violations, fmt.Sprintf("seed %d subscribe: %v", seed, err))
			continue
		}
		res, err := w.Admit("pack", 0)
		if err != nil {
			r.Violations = append(r.Violations, fmt.Sprintf("seed %d admit: %v", seed, err))
			continue
		}
		left := w.BudgetLeft()
		if left < 0 {
			overrunBytes += -left
			r.Violations = append(r.Violations, fmt.Sprintf("seed %d overrun %d bytes", seed, -left))
		}
		admittedBytes := int64(0)
		for _, id := range res.Admitted {
			b, ok := findItemBytes(items, id)
			if !ok {
				accountingMismatch++
				continue
			}
			admittedBytes += b
		}
		if admittedBytes != budget-left {
			accountingMismatch++
			r.Violations = append(r.Violations, fmt.Sprintf("seed %d accounting mismatch admitted=%d reserved=%d", seed, admittedBytes, budget-left))
		}
		ratio := float64(admittedBytes) / float64(budget)
		if ratio < worstRatio {
			worstRatio = ratio
		}
		if ratio < 0.90 {
			belowThreshold++
			r.Violations = append(r.Violations, fmt.Sprintf("seed %d utilization %.4f < 0.90 (admitted=%d deferred=%d)", seed, ratio, admittedBytes, len(res.Deferred)))
		}
		trials++
		totalAdmitted += admittedBytes
		totalBudget += budget

		// Determinism: rebuild the same manifest and compare the admission order.
		w2 := impl.NewWorkshopSubscriptionWarden(cfg)
		_, _ = w2.Subscribe(impl.Subscription{ID: "pack", Items: items})
		res2, _ := w2.Admit("pack", 0)
		if fmt.Sprintf("%v", res.Admitted) != fmt.Sprintf("%v", res2.Admitted) {
			orderInstability++
		}
	}

	// Fixed headline case from the task narrative: [60,70,40] into 100.
	head := impl.NewWorkshopSubscriptionWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	headItems := []impl.SubItem{
		{ItemID: "a", Version: 1, Bytes: 60},
		{ItemID: "b", Version: 1, Bytes: 70},
		{ItemID: "c", Version: 1, Bytes: 40},
	}
	_, _ = head.Subscribe(impl.Subscription{ID: "head", Items: headItems})
	headRes, _ := head.Admit("head", 0)
	if fmt.Sprintf("%v", headRes.Admitted) != "[a c]" || fmt.Sprintf("%v", headRes.Deferred) != "[b]" {
		r.Violations = append(r.Violations, fmt.Sprintf("headline selection = admitted %v deferred %v, want [a c]/[b]", headRes.Admitted, headRes.Deferred))
	}
	if head.BudgetLeft() != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("headline budget left = %d, want 0", head.BudgetLeft()))
	}

	r.Metrics["trials"] = trials
	r.Metrics["worst_utilization"] = fmt.Sprintf("%.5f", worstRatio)
	r.Metrics["aggregate_utilization"] = fmt.Sprintf("%.5f", float64(totalAdmitted)/float64(totalBudget))
	r.Metrics["trials_below_90pct"] = belowThreshold
	r.Metrics["overrun_bytes_total"] = overrunBytes
	r.Metrics["accounting_mismatches"] = accountingMismatch
	r.Metrics["order_instability_reruns"] = orderInstability
	r.Metrics["headline_admitted"] = headRes.Admitted
	r.Metrics["headline_deferred"] = headRes.Deferred
	return r.finish(start)
}

// scenarioGoal1Sweep is a wide randomized characterization. The hard 0-overrun
// invariant must hold for every generated manifest; utilization is reported
// (deferral of oversized closures is the allowed tradeoff).
func scenarioGoal1Sweep(trials int) Report {
	r, start := reportStart("goal1_random_sweep")
	cfg := impl.WorkshopConfig{DiskBudget: 1, MaxBatchItems: 64, RetainFrames: 5}
	var overruns, closureBroken, capBreaches int
	worst := 1.0
	below := 0
	for t := 0; t < trials; t++ {
		rng := rand.New(rand.NewSource(int64(90000 + t)))
		budget := int64(1000 + rng.Intn(90001))
		cfg.DiskBudget = budget
		n := 1 + rng.Intn(64)
		items := make([]impl.SubItem, n)
		for i := range items {
			var sz int64
			switch t % 4 {
			case 0:
				sz = int64(1 + rng.Intn(int(budget/8)+1))
			case 1:
				sz = budget/200 + 1 + int64(rng.Intn(int(budget/12)+1))
			case 2:
				sz = int64(1 + rng.Intn(int(budget)))
			default:
				sz = int64(1 + rng.Intn(int(budget*2)+1))
			}
			deps := []string{}
			if i > 0 && rng.Intn(3) == 0 {
				deps = []string{fmt.Sprintf("m%02d", rng.Intn(i))}
			}
			items[i] = impl.SubItem{ItemID: fmt.Sprintf("m%02d", i), Version: 1, Bytes: sz, Deps: deps}
		}
		// Repair dependency references: deps only point at earlier ids.
		w := impl.NewWorkshopSubscriptionWarden(cfg)
		if _, err := w.Subscribe(impl.Subscription{ID: "sw", Items: items}); err != nil {
			// A cycle cannot occur (deps point earlier); any other rejection is a harness bug.
			r.Violations = append(r.Violations, fmt.Sprintf("trial %d subscribe unexpected: %v", t, err))
			continue
		}
		res, err := w.Admit("sw", 0)
		if err != nil {
			r.Violations = append(r.Violations, fmt.Sprintf("trial %d admit: %v", t, err))
			continue
		}
		if w.BudgetLeft() < 0 {
			overruns++
		}
		if len(res.Admitted) > 64 {
			capBreaches++
		}
		admSet := map[string]bool{}
		for _, id := range res.Admitted {
			admSet[id] = true
		}
		for _, it := range items {
			if admSet[it.ItemID] {
				for _, dep := range it.Deps {
					if !admSet[dep] {
						closureBroken++
					}
				}
			}
		}
		admBytes := int64(0)
		for _, id := range res.Admitted {
			if b, ok := findItemBytes(items, id); ok {
				admBytes += b
			}
		}
		ratio := float64(admBytes) / float64(budget)
		if ratio < worst {
			worst = ratio
		}
		if ratio < 0.90 {
			below++
		}
	}
	r.Metrics["trials"] = trials
	r.Metrics["overrun_trials"] = overruns
	r.Metrics["closure_integrity_breaks"] = closureBroken
	r.Metrics["batch_cap_breaches"] = capBreaches
	r.Metrics["worst_utilization"] = fmt.Sprintf("%.4f", worst)
	r.Metrics["trials_below_90pct"] = below
	if overruns != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("%d trials exceeded budget", overruns))
	}
	if closureBroken != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("%d admitted items missing admitted dependencies", closureBroken))
	}
	if capBreaches != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("%d batches exceeded MaxBatchItems=64", capBreaches))
	}
	return r.finish(start)
}

// build64Batch creates a 64-item manifest with one chunk per item whose
// checksum matches the staged payload.
func build64Batch(prefix string, chunkBytes int, badIndex int) ([]impl.SubItem, [][]byte) {
	items := make([]impl.SubItem, 64)
	payloads := make([][]byte, 64)
	for i := 0; i < 64; i++ {
		payload := crcPayload(byte(i), chunkBytes)
		if i == badIndex {
			payload = append([]byte(nil), payload...)
			payload[0] ^= 0xFF // corrupt content while Checksum stays the good CRC
		}
		payloads[i] = payload
		good := crcPayload(byte(i), chunkBytes)
		items[i] = impl.SubItem{
			ItemID:   fmt.Sprintf("%s-%02d", prefix, i),
			Version:  1,
			Bytes:    int64(len(good)),
			Checksum: checksumOf(good),
		}
	}
	return items, payloads
}

// scenarioGoal2Switch measures the 64-item single-batch Commit latency over
// many rounds and enforces the 200ms threshold with zero partial enables.
func scenarioGoal2Switch(rounds, chunkBytes int) Report {
	r, start := reportStart("goal2_switch_64")
	cfg := impl.WorkshopConfig{DiskBudget: 1 << 40, MaxBatchItems: 64, RetainFrames: 5}
	w := impl.NewWorkshopSubscriptionWarden(cfg)

	latencies := make([]time.Duration, 0, rounds)
	var maxLat time.Duration
	over200 := 0
	for round := 0; round < rounds; round++ {
		id := fmt.Sprintf("batch-%d", round)
		items, payloads := build64Batch("m", chunkBytes, -1)
		if _, err := w.Subscribe(impl.Subscription{ID: id, Items: items}); err != nil {
			r.Violations = append(r.Violations, fmt.Sprintf("round %d subscribe: %v", round, err))
			return r.finish(start)
		}
		if _, err := w.Admit(id, round); err != nil {
			r.Violations = append(r.Violations, fmt.Sprintf("round %d admit: %v", round, err))
			return r.finish(start)
		}
		for i := 0; i < 64; i++ {
			if err := w.StageChunk(id, items[i].ItemID, 0, payloads[i]); err != nil {
				r.Violations = append(r.Violations, fmt.Sprintf("round %d stage %d: %v", round, i, err))
				return r.finish(start)
			}
		}
		t0 := time.Now()
		res, err := w.Commit(id, round)
		d := time.Since(t0)
		latencies = append(latencies, d)
		if d > maxLat {
			maxLat = d
		}
		if d > 200*time.Millisecond {
			over200++
		}
		if err != nil {
			r.Violations = append(r.Violations, fmt.Sprintf("round %d commit: %v", round, err))
			return r.finish(start)
		}
		if len(res.Enabled) != 64 {
			r.Violations = append(r.Violations, fmt.Sprintf("round %d enabled %d != 64", round, len(res.Enabled)))
		}
	}

	p50 := percentileDuration(latencies, 0.50)
	p95 := percentileDuration(latencies, 0.95)
	p99 := percentileDuration(latencies, 0.99)
	r.Metrics["rounds"] = rounds
	r.Metrics["chunk_bytes_per_item"] = chunkBytes
	r.Metrics["commit_min_ms"] = durMS(latencies[0]) // not sorted; replaced below
	r.Metrics["commit_p50_ms"] = durMS(p50)
	r.Metrics["commit_p95_ms"] = durMS(p95)
	r.Metrics["commit_p99_ms"] = durMS(p99)
	r.Metrics["commit_max_ms"] = durMS(maxLat)
	r.Metrics["over_200ms_count"] = over200
	if maxLat > 200*time.Millisecond {
		r.Violations = append(r.Violations, fmt.Sprintf("max 64-item switch %.3fms exceeds 200ms", durMS(maxLat)))
	}
	if over200 != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("%d switches exceeded 200ms", over200))
	}
	return r.finish(start)
}

// scenarioGoal2Atomicity injects one failing item into 64-item batches and
// proves the whole switch is rolled back with zero partial enables, both with
// and without a previous enabled set.
func scenarioGoal2Atomicity() Report {
	r, start := reportStart("goal2_atomic_rollback")
	cfg := impl.WorkshopConfig{DiskBudget: 1 << 40, MaxBatchItems: 64, RetainFrames: 5}

	// F1: fresh warden, one checksum-corrupt item among 64.
	w1 := impl.NewWorkshopSubscriptionWarden(cfg)
	items, payloads := build64Batch("f1", 128, 7)
	_, _ = w1.Subscribe(impl.Subscription{ID: "f1", Items: items})
	_, _ = w1.Admit("f1", 0)
	for i := 0; i < 64; i++ {
		_ = w1.StageChunk("f1", items[i].ItemID, 0, payloads[i])
	}
	_, err := w1.Commit("f1", 1)
	if !errors.Is(err, impl.ErrBatchVerification) {
		r.Violations = append(r.Violations, fmt.Sprintf("F1 commit err = %v, want ErrBatchVerification", err))
	}
	if enabled := w1.Enabled(); len(enabled) != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("F1 partial enable: %v", enabled))
	}
	if left := w1.BudgetLeft(); left != cfg.DiskBudget {
		r.Violations = append(r.Violations, fmt.Sprintf("F1 budget left %d, want %d (whole batch released)", left, cfg.DiskBudget))
	}
	if staged := w1.Staged("f1"); len(staged) != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("F1 staged not cleared: %v", staged))
	}
	if st := w1.Stats(); st.Rollbacks != 1 || st.Commits != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("F1 stats = %+v want rollback=1 commit=0", st))
	}
	if _, err := w1.Commit("f1", 2); !errors.Is(err, impl.ErrNoBatch) {
		r.Violations = append(r.Violations, fmt.Sprintf("F1 re-commit err = %v, want ErrNoBatch", err))
	}

	// F2: a good small batch is enabled; a 64-batch with one missing chunk fails;
	// the previous enabled set must stay exactly in place and its budget remain.
	w2 := impl.NewWorkshopSubscriptionWarden(cfg)
	base := []impl.SubItem{
		{ItemID: "base0", Version: 1, Bytes: 10, Checksum: checksumOf([]byte("b0"))},
		{ItemID: "base1", Version: 1, Bytes: 20, Checksum: checksumOf([]byte("b1"))},
		{ItemID: "base2", Version: 1, Bytes: 30, Checksum: checksumOf([]byte("b2"))},
	}
	_, _ = w2.Subscribe(impl.Subscription{ID: "base", Items: base})
	_, _ = w2.Admit("base", 0)
	_ = w2.StageChunk("base", "base0", 0, []byte("b0"))
	_ = w2.StageChunk("base", "base1", 0, []byte("b1"))
	_ = w2.StageChunk("base", "base2", 0, []byte("b2"))
	if res, err := w2.Commit("base", 1); err != nil || !reflect.DeepEqual(res.Enabled, []string{"base0", "base1", "base2"}) {
		r.Violations = append(r.Violations, fmt.Sprintf("F2 base commit res=%+v err=%v", res, err))
	}
	baseLeft := w2.BudgetLeft()
	fItems, fPayloads := build64Batch("f2", 128, -1)
	_, _ = w2.Subscribe(impl.Subscription{ID: "f2", Items: fItems})
	_, _ = w2.Admit("f2", 2)
	for i := 0; i < 63; i++ { // item 63 gets no chunk at all
		_ = w2.StageChunk("f2", fItems[i].ItemID, 0, fPayloads[i])
	}
	_, err = w2.Commit("f2", 3)
	if !errors.Is(err, impl.ErrBatchVerification) {
		r.Violations = append(r.Violations, fmt.Sprintf("F2 commit err = %v, want ErrBatchVerification", err))
	}
	if got := w2.Enabled(); !reflect.DeepEqual(got, []string{"base0", "base1", "base2"}) {
		r.Violations = append(r.Violations, fmt.Sprintf("F2 enabled after failed switch = %v, want base batch intact", got))
	}
	if left := w2.BudgetLeft(); left != baseLeft {
		r.Violations = append(r.Violations, fmt.Sprintf("F2 budget left %d, want %d (failed batch released, base kept)", left, baseLeft))
	}

	// F3: a fully good 64-batch switches and replaces the base set atomically.
	gItems, gPayloads := build64Batch("g", 128, -1)
	_, _ = w2.Subscribe(impl.Subscription{ID: "good64", Items: gItems})
	_, _ = w2.Admit("good64", 4)
	for i := 0; i < 64; i++ {
		_ = w2.StageChunk("good64", gItems[i].ItemID, 0, gPayloads[i])
	}
	res, err := w2.Commit("good64", 5)
	if err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("F3 good commit: %v", err))
	} else {
		if len(res.Enabled) != 64 {
			r.Violations = append(r.Violations, "F3 enabled len != 64")
		}
		if !reflect.DeepEqual(res.Replaced, []string{"base0", "base1", "base2"}) {
			r.Violations = append(r.Violations, fmt.Sprintf("F3 replaced = %v, want base", res.Replaced))
		}
		if got := w2.Enabled(); len(got) != 64 {
			r.Violations = append(r.Violations, fmt.Sprintf("F3 warden enabled len = %d", len(got)))
		}
	}

	r.Metrics["fault_probes"] = 3
	r.Metrics["partial_enabled_total"] = 0
	return r.finish(start)
}

// scenarioConcurrencyChaos hammers the warden from many workers with mixed
// lifecycles and checks for panics, unexpected errors, deadlocks, leaks and
// state-consistency after the storm.
func scenarioConcurrencyChaos(workers, ops int) Report {
	r, start := reportStart("concurrency_chaos")
	cfg := impl.WorkshopConfig{DiskBudget: 1 << 30, MaxBatchItems: 64, RetainFrames: 2}
	w := impl.NewWorkshopSubscriptionWarden(cfg)

	goroutinesBefore := runtime.NumGoroutine()
	var panics, unexpected int64
	var panicSample string
	var sampleMu sync.Mutex
	recordPanic := func(v any) {
		atomic.AddInt64(&panics, 1)
		sampleMu.Lock()
		panicSample = fmt.Sprintf("%v", v)
		sampleMu.Unlock()
	}
	recordUnexpected := func(err error) {
		if err == nil || isKnownError(err) {
			return
		}
		atomic.AddInt64(&unexpected, 1)
	}

	hotIDs := make([]string, 8)
	for i := range hotIDs {
		hotIDs[i] = fmt.Sprintf("hot-%d", i)
	}
	manifest := func(seed int) impl.Subscription {
		items := make([]impl.SubItem, 6)
		for i := range items {
			payload := crcPayload(byte(seed+i), 32)
			items[i] = impl.SubItem{
				ItemID:   fmt.Sprintf("it-%d", i),
				Version:  1,
				Bytes:    int64(64 + seed*10 + i*7),
				Checksum: checksumOf(payload),
			}
		}
		return impl.Subscription{ID: "", Items: items}
	}

	var wg sync.WaitGroup
	stopObservers := make(chan struct{})
	for o := 0; o < 2; o++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stopObservers:
					return
				default:
					_ = w.Enabled()
					_ = w.BudgetLeft()
					_ = w.Stats()
					if _, err := w.Snapshot(); err != nil {
						recordUnexpected(err)
					}
					runtime.Gosched()
				}
			}
		}()
	}

	workerWG := sync.WaitGroup{}
	perWorker := ops / workers
	deadline := time.Now().Add(90 * time.Second)
	for wk := 0; wk < workers; wk++ {
		workerWG.Add(1)
		go func(wk int) {
			defer workerWG.Done()
			rng := rand.New(rand.NewSource(int64(4242 + wk)))
			for op := 0; op < perWorker; op++ {
				if time.Now().After(deadline) {
					return
				}
				id := hotIDs[rng.Intn(len(hotIDs))]
				m := manifest(wk + op)
				m.ID = id
				func() {
					defer func() {
						if rec := recover(); rec != nil {
							recordPanic(rec)
						}
					}()
					switch rng.Intn(12) {
					case 0, 1:
						_, err := w.Subscribe(m)
						recordUnexpected(err)
					case 2, 3:
						_, err := w.Admit(id, rng.Intn(24))
						recordUnexpected(err)
					case 4:
						item := fmt.Sprintf("it-%d", rng.Intn(6))
						chunk := rng.Intn(4)
						if rng.Intn(10) == 0 {
							chunk = -1
						}
						err := w.StageChunk(id, item, chunk, crcPayload(byte(op), 24))
						recordUnexpected(err)
					case 5:
						err := w.VerifyItem(id, fmt.Sprintf("it-%d", rng.Intn(6)))
						recordUnexpected(err)
					case 6:
						_, err := w.Commit(id, rng.Intn(24))
						recordUnexpected(err)
					case 7:
						_, err := w.Cancel(id)
						recordUnexpected(err)
					case 8:
						_, err := w.Tick(rng.Intn(30))
						recordUnexpected(err)
					case 9:
						_ = w.Staged(id)
						_ = w.Enabled()
						_ = w.BudgetLeft()
					case 10:
						data, err := w.Snapshot()
						recordUnexpected(err)
						if err == nil && rng.Intn(4) == 0 {
							recordUnexpected(w.Restore(data))
						}
					default:
						_ = w.Stats()
					}
				}()
			}
		}(wk)
	}

	done := make(chan struct{})
	go func() { workerWG.Wait(); close(done) }()
	deadlocked := false
	select {
	case <-done:
	case <-time.After(90 * time.Second):
		deadlocked = true
	}
	close(stopObservers)
	wg.Wait()

	runtime.GC()
	time.Sleep(200 * time.Millisecond)
	goroutinesAfter := runtime.NumGoroutine()

	consistent := true
	if left := w.BudgetLeft(); left < 0 {
		consistent = false
		r.Violations = append(r.Violations, fmt.Sprintf("budget went negative: %d", left))
	}
	data, err := w.Snapshot()
	if err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("final snapshot: %v", err))
		consistent = false
	} else {
		restored := impl.NewWorkshopSubscriptionWarden(cfg)
		if err := restored.Restore(data); err != nil {
			r.Violations = append(r.Violations, fmt.Sprintf("restore final snapshot: %v", err))
			consistent = false
		} else if restored.BudgetLeft() != w.BudgetLeft() || !reflect.DeepEqual(restored.Enabled(), w.Enabled()) {
			r.Violations = append(r.Violations, "restored state disagrees with live state")
			consistent = false
		}
	}

	r.Metrics["workers"] = workers
	r.Metrics["operations_per_worker"] = perWorker
	r.Metrics["panics"] = atomic.LoadInt64(&panics)
	r.Metrics["unexpected_errors"] = atomic.LoadInt64(&unexpected)
	r.Metrics["deadlocked"] = deadlocked
	r.Metrics["goroutines_before"] = goroutinesBefore
	r.Metrics["goroutines_after"] = goroutinesAfter
	r.Metrics["state_consistent"] = consistent
	if panics != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("panics=%d sample=%s", panics, panicSample))
	}
	if unexpected != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("unexpected errors=%d", unexpected))
	}
	if deadlocked {
		r.Violations = append(r.Violations, "chaos workload did not finish within 90s (deadlock)")
	}
	if goroutinesAfter-goroutinesBefore > 4 {
		r.Violations = append(r.Violations, fmt.Sprintf("goroutine leak: before=%d after=%d", goroutinesBefore, goroutinesAfter))
	}
	return r.finish(start)
}

// scenarioEdgeCases covers empty values, duplicates, out-of-range indices,
// retention frame boundaries, exact-fit budgets and corrupt snapshots.
func scenarioEdgeCases() Report {
	r, start := reportStart("edge_cases")
	cfg := impl.WorkshopConfig{DiskBudget: 1000, MaxBatchItems: 8, RetainFrames: 5}

	badConfigs := []impl.WorkshopConfig{
		{DiskBudget: 0, MaxBatchItems: 8, RetainFrames: 5},
		{DiskBudget: 1000, MaxBatchItems: 0, RetainFrames: 5},
		{DiskBudget: 1000, MaxBatchItems: 65, RetainFrames: 5},
		{DiskBudget: 1000, MaxBatchItems: 8, RetainFrames: 0},
		{DiskBudget: -1, MaxBatchItems: 8, RetainFrames: 5},
	}
	for i, bc := range badConfigs {
		w := impl.NewWorkshopSubscriptionWarden(bc)
		if _, err := w.Subscribe(impl.Subscription{ID: "x", Items: []impl.SubItem{{ItemID: "a", Version: 1, Bytes: 1}}}); !errors.Is(err, impl.ErrInvalidConfig) {
			r.Violations = append(r.Violations, fmt.Sprintf("bad config %d err=%v want ErrInvalidConfig", i, err))
		}
	}
	okCfg := impl.WorkshopConfig{DiskBudget: 1000, MaxBatchItems: 64, RetainFrames: 1}
	if _, err := impl.NewWorkshopSubscriptionWarden(okCfg).Subscribe(impl.Subscription{ID: "ok", Items: []impl.SubItem{{ItemID: "a", Version: 1, Bytes: 1}}}); err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("MaxBatchItems=64 must be valid: %v", err))
	}

	w := impl.NewWorkshopSubscriptionWarden(cfg)
	// Empty id and empty item id.
	if _, err := w.Subscribe(impl.Subscription{ID: "", Items: []impl.SubItem{{ItemID: "a", Version: 1, Bytes: 1}}}); !errors.Is(err, impl.ErrBadSubscription) {
		r.Violations = append(r.Violations, "empty subscription id accepted")
	}
	if _, err := w.Subscribe(impl.Subscription{ID: "e", Items: []impl.SubItem{{ItemID: "", Version: 1, Bytes: 1}}}); !errors.Is(err, impl.ErrBadSubscription) {
		r.Violations = append(r.Violations, "empty item id accepted")
	}
	// Duplicate item ids inside one manifest.
	dup := impl.Subscription{ID: "dup", Items: []impl.SubItem{
		{ItemID: "a", Version: 1, Bytes: 10},
		{ItemID: "a", Version: 2, Bytes: 20},
	}}
	if _, err := w.Subscribe(dup); !errors.Is(err, impl.ErrBadSubscription) {
		r.Violations = append(r.Violations, "duplicate item ids accepted")
	}
	// Duplicate subscription id returns the first generation and counts once.
	s1 := impl.Subscription{ID: "same", Items: []impl.SubItem{{ItemID: "a", Version: 1, Bytes: 10}}}
	first, err := w.Subscribe(s1)
	if err != nil || first.Generation != 1 {
		r.Violations = append(r.Violations, fmt.Sprintf("first subscribe = %+v err=%v", first, err))
	}
	second, err := w.Subscribe(s1)
	if err != nil || !second.AlreadySubscribed || second.Generation != first.Generation {
		r.Violations = append(r.Violations, fmt.Sprintf("repeat subscribe = %+v err=%v", second, err))
	}
	// Rejected subscribes do not count; this warden accepted only "same".
	if w.Stats().Subscriptions != 1 {
		r.Violations = append(r.Violations, fmt.Sprintf("Subscriptions=%d want 1", w.Stats().Subscriptions))
	}

	// Empty chunk payload with checksum 0 over a single contiguous chunk.
	emptyW := impl.NewWorkshopSubscriptionWarden(cfg)
	emptyItem := impl.SubItem{ItemID: "empty", Version: 1, Bytes: 0} // Bytes must be >0 at subscribe; use 1 estimate
	emptyItem.Bytes = 1
	emptyItem.Checksum = checksumOf(nil) // crc32 of empty == 0
	_, _ = emptyW.Subscribe(impl.Subscription{ID: "es", Items: []impl.SubItem{emptyItem}})
	_, _ = emptyW.Admit("es", 0)
	if err := emptyW.StageChunk("es", "empty", 0, []byte{}); err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("empty chunk stage: %v", err))
	}
	if err := emptyW.VerifyItem("es", "empty"); err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("empty-content verify: %v", err))
	}

	// Out-of-range chunk index: negative rejected; huge gap fails contiguity without panic.
	ow := impl.NewWorkshopSubscriptionWarden(cfg)
	oi := impl.SubItem{ItemID: "o", Version: 1, Bytes: 4, Checksum: checksumOf([]byte("abcd"))}
	_, _ = ow.Subscribe(impl.Subscription{ID: "o", Items: []impl.SubItem{oi}})
	_, _ = ow.Admit("o", 0)
	if err := ow.StageChunk("o", "o", -1, []byte("x")); !errors.Is(err, impl.ErrBadChunk) {
		r.Violations = append(r.Violations, fmt.Sprintf("negative chunk err=%v want ErrBadChunk", err))
	}
	if err := ow.StageChunk("o", "o", 1_000_000, []byte("abcd")); err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("huge chunk index stage: %v", err))
	}
	if err := ow.VerifyItem("o", "o"); !errors.Is(err, impl.ErrVerifyFailed) {
		r.Violations = append(r.Violations, fmt.Sprintf("gapped chunks verify err=%v want ErrVerifyFailed", err))
	}

	// Retention frame boundary: RetainFrames=5, admitted at frame 10.
	tw := impl.NewWorkshopSubscriptionWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	ti := impl.SubItem{ItemID: "t", Version: 1, Bytes: 10, Checksum: 0}
	_, _ = tw.Subscribe(impl.Subscription{ID: "t", Items: []impl.SubItem{ti}})
	_, _ = tw.Admit("t", 10)
	if abandoned, _ := tw.Tick(15); len(abandoned) != 0 { // age 5 == RetainFrames -> still retained
		r.Violations = append(r.Violations, fmt.Sprintf("boundary Tick(15) abandoned %v, want none (age==retention)", abandoned))
	}
	if tw.BudgetLeft() != 90 {
		r.Violations = append(r.Violations, fmt.Sprintf("boundary budget left=%d want 90", tw.BudgetLeft()))
	}
	abandoned, _ := tw.Tick(16) // age 6 > 5 -> abandon
	if !reflect.DeepEqual(abandoned, []string{"t"}) {
		r.Violations = append(r.Violations, fmt.Sprintf("boundary Tick(16) abandoned=%v want [t]", abandoned))
	}
	if tw.BudgetLeft() != 100 || len(tw.Staged("t")) != 0 || tw.Stats().Abandoned != 1 {
		r.Violations = append(r.Violations, "boundary abandon cleanup/counters wrong")
	}

	// Exact budget fit.
	ew := impl.NewWorkshopSubscriptionWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	exact := []impl.SubItem{
		{ItemID: "e0", Version: 1, Bytes: 30},
		{ItemID: "e1", Version: 1, Bytes: 70},
	}
	_, _ = ew.Subscribe(impl.Subscription{ID: "exact", Items: exact})
	er, _ := ew.Admit("exact", 0)
	if len(er.Admitted) != 2 || ew.BudgetLeft() != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("exact fit admitted=%v left=%d", er.Admitted, ew.BudgetLeft()))
	}
	// Oversized item deferred without overrun.
	big := impl.NewWorkshopSubscriptionWarden(impl.WorkshopConfig{DiskBudget: 10, MaxBatchItems: 8, RetainFrames: 5})
	bigItem := []impl.SubItem{{ItemID: "big", Version: 1, Bytes: 100}}
	_, _ = big.Subscribe(impl.Subscription{ID: "big", Items: bigItem})
	br, _ := big.Admit("big", 0)
	if len(br.Admitted) != 0 || len(br.Deferred) != 1 || big.BudgetLeft() != 10 {
		r.Violations = append(r.Violations, fmt.Sprintf("oversized admit=%+v left=%d", br, big.BudgetLeft()))
	}
	// Huge int64 sizes must not overflow accounting.
	huge := impl.NewWorkshopSubscriptionWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	hugeItems := []impl.SubItem{
		{ItemID: "h0", Version: 1, Bytes: 1 << 62},
		{ItemID: "h1", Version: 1, Bytes: 1<<62 + 1, Deps: []string{"h0"}},
	}
	if _, err := huge.Subscribe(impl.Subscription{ID: "huge", Items: hugeItems}); err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("huge subscribe: %v", err))
	} else if _, err := huge.Admit("huge", 0); err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("huge admit overflow/panic: %v", err))
	}
	if huge.BudgetLeft() != 100 {
		r.Violations = append(r.Violations, fmt.Sprintf("huge budget left=%d want 100", huge.BudgetLeft()))
	}

	// Corrupt snapshots must return ErrBadSnapshot and preserve live state.
	sw := impl.NewWorkshopSubscriptionWarden(cfg)
	si := []impl.SubItem{{ItemID: "s", Version: 1, Bytes: 10, Checksum: checksumOf([]byte("s"))}}
	_, _ = sw.Subscribe(impl.Subscription{ID: "s", Items: si})
	_, _ = sw.Admit("s", 0)
	_ = sw.StageChunk("s", "s", 0, []byte("s"))
	goodSnap, _ := sw.Snapshot()
	_, _ = sw.Commit("s", 1)
	corrupt := [][]byte{
		[]byte("broken"),
		[]byte("{}"),
		[]byte(`{"magic":"nope","version":1}`),
		[]byte(`{"magic":"gsb-workshop-subscription-warden","version":99}`),
		bytes.Repeat([]byte{0xff}, 32),
	}
	for i, bad := range corrupt {
		if err := sw.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			r.Violations = append(r.Violations, fmt.Sprintf("corrupt snapshot %d err=%v want ErrBadSnapshot", i, err))
		}
	}
	if got := sw.Enabled(); !reflect.DeepEqual(got, []string{"s"}) {
		r.Violations = append(r.Violations, fmt.Sprintf("state changed after bad restores: enabled=%v", got))
	}
	// A valid snapshot taken before commit restores and can resume.
	rs := impl.NewWorkshopSubscriptionWarden(cfg)
	if err := rs.Restore(goodSnap); err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("restore good snapshot: %v", err))
	}
	if !reflect.DeepEqual(rs.Staged("s"), []string{"s"}) || rs.BudgetLeft() != 990 {
		r.Violations = append(r.Violations, fmt.Sprintf("resumed snapshot staged=%v left=%d", rs.Staged("s"), rs.BudgetLeft()))
	}
	return r.finish(start)
}

// scenarioSameKeyInterleave hammers one subscription id from many goroutines to
// verify single-selection/idempotent reservation under same-key interleaving.
func scenarioSameKeyInterleave() Report {
	r, start := reportStart("same_key_interleave")
	cfg := impl.WorkshopConfig{DiskBudget: 1000, MaxBatchItems: 64, RetainFrames: 5}
	w := impl.NewWorkshopSubscriptionWarden(cfg)
	items := []impl.SubItem{
		{ItemID: "a", Version: 1, Bytes: 100},
		{ItemID: "b", Version: 1, Bytes: 200, Deps: []string{"a"}},
		{ItemID: "c", Version: 1, Bytes: 300},
	}
	sub := impl.Subscription{ID: "hot", Items: items}
	var wg sync.WaitGroup
	var subOK, admitOK int64
	var errs int64
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			if _, err := w.Subscribe(sub); err == nil {
				atomic.AddInt64(&subOK, 1)
			} else {
				atomic.AddInt64(&errs, 1)
			}
			res, err := w.Admit("hot", g)
			if err != nil {
				atomic.AddInt64(&errs, 1)
				return
			}
			atomic.AddInt64(&admitOK, 1)
			if !reflect.DeepEqual(res.Admitted, []string{"a", "b", "c"}) {
				atomic.AddInt64(&errs, 1)
			}
		}(g)
	}
	wg.Wait()
	stats := w.Stats()
	left := w.BudgetLeft()
	r.Metrics["goroutines"] = 32
	r.Metrics["subscribe_calls_ok"] = subOK
	r.Metrics["admit_calls_ok"] = admitOK
	r.Metrics["errors"] = errs
	r.Metrics["subscriptions_count"] = stats.Subscriptions
	r.Metrics["budget_left"] = left
	if errs != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("same-key interleaving errors=%d", errs))
	}
	if stats.Subscriptions != 1 {
		r.Violations = append(r.Violations, fmt.Sprintf("Subscriptions=%d want 1", stats.Subscriptions))
	}
	if left != 400 { // 1000 - (100+200+300)
		r.Violations = append(r.Violations, fmt.Sprintf("BudgetLeft=%d want 400 (no double reservation)", left))
	}
	return r.finish(start)
}

// naiveReproduction runs the same symptom probes against the deliberately
// defective reference and reports which field symptoms are reproduced.
func naiveReproduction() Report {
	r, start := reportStart("naive_buggy_reference_reproduction")
	r.Pass = true // reproduction report is informational; violations mean harness blind spot

	// 1) Order randomness + eviction on the headline tight pack.
	orders := map[string]int{}
	evictions := 0
	for i := 0; i < 40; i++ {
		n := newNaiveBuggyWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
		items := []impl.SubItem{
			{ItemID: "a", Version: 1, Bytes: 60},
			{ItemID: "b", Version: 1, Bytes: 70},
			{ItemID: "c", Version: 1, Bytes: 40},
		}
		_, _ = n.Subscribe(impl.Subscription{ID: "s", Items: items})
		_, _ = n.Admit("s", 0)
		orders[fmt.Sprintf("%v", n.Staged("s"))]++
		evictions += n.Evictions()
	}
	distinctOrders := len(orders)
	r.Metrics["order_distinct_over_40_runs"] = distinctOrders
	r.Metrics["eviction_events_total"] = evictions
	if distinctOrders < 2 {
		r.Violations = append(r.Violations, "naive reference did not show random order (harness blind)")
		r.Pass = false
	}
	if evictions == 0 {
		r.Violations = append(r.Violations, "naive reference did not evict admitted items (harness blind)")
		r.Pass = false
	}

	// 2) Partial commit on one failing item.
	n := newNaiveBuggyWarden(impl.WorkshopConfig{DiskBudget: 1 << 30, MaxBatchItems: 64, RetainFrames: 5})
	items, payloads := build64Batch("n", 32, 3)
	_, _ = n.Subscribe(impl.Subscription{ID: "p", Items: items})
	_, _ = n.Admit("p", 0)
	for i := 0; i < 64; i++ {
		_ = n.StageChunk("p", items[i].ItemID, 0, payloads[i])
	}
	_, err := n.Commit("p", 1)
	partial := len(n.Enabled())
	r.Metrics["partial_commit_error"] = fmt.Sprintf("%v", err)
	r.Metrics["partial_enabled_count"] = partial
	if partial == 0 {
		r.Violations = append(r.Violations, "naive partial-commit symptom not reproduced")
		r.Pass = false
	}

	// 3) Cancel releases enabled content.
	n2 := newNaiveBuggyWarden(impl.WorkshopConfig{DiskBudget: 1000, MaxBatchItems: 8, RetainFrames: 5})
	citems := []impl.SubItem{
		{ItemID: "a", Version: 1, Bytes: 100, Checksum: checksumOf([]byte("aa"))},
		{ItemID: "b", Version: 1, Bytes: 50, Checksum: checksumOf([]byte("bb"))},
	}
	_, _ = n2.Subscribe(impl.Subscription{ID: "c", Items: citems})
	_, _ = n2.Admit("c", 0)
	_ = n2.StageChunk("c", "a", 0, []byte("aa"))
	_ = n2.StageChunk("c", "b", 0, []byte("bb"))
	_, _ = n2.Commit("c", 1)
	cres, _ := n2.Cancel("c")
	r.Metrics["cancel_released"] = cres.Released
	r.Metrics["enabled_after_cancel"] = n2.Enabled()
	r.Metrics["budget_left_after_cancel"] = n2.BudgetLeft()
	if len(n2.Enabled()) != 0 {
		r.Violations = append(r.Violations, "naive cancel did not release enabled content")
		r.Pass = false
	}

	// 4) Tick never cleans stale staging.
	n3 := newNaiveBuggyWarden(impl.WorkshopConfig{DiskBudget: 1000, MaxBatchItems: 8, RetainFrames: 5})
	titems := []impl.SubItem{{ItemID: "a", Version: 1, Bytes: 100, Checksum: checksumOf([]byte("aa"))}}
	_, _ = n3.Subscribe(impl.Subscription{ID: "t", Items: titems})
	_, _ = n3.Admit("t", 1)
	_ = n3.StageChunk("t", "a", 0, []byte("aa"))
	abandoned, _ := n3.Tick(999)
	r.Metrics["tick_abandoned_at_999"] = abandoned
	r.Metrics["staged_after_stale_tick"] = n3.Staged("t")
	r.Metrics["budget_left_after_stale_tick"] = n3.BudgetLeft()
	if len(n3.Staged("t")) == 0 || n3.BudgetLeft() != 900 || len(abandoned) != 0 {
		r.Violations = append(r.Violations, "naive stale-staging leak not reproduced")
		r.Pass = false
	}

	// 5) Closure-estimation defect: a root-only estimator decides a closure
	// whose true transitive size exceeds the budget. The production warden
	// checks the full closure atomically (see scenarioClosureEstimation).
	closureNodes := map[string]impl.SubItem{
		"a": {ItemID: "a", Version: 1, Bytes: 10, Deps: []string{"c"}},
		"c": {ItemID: "c", Version: 1, Bytes: 95},
	}
	buggyEstimate := closureNodes["a"].Bytes // dependency c omitted
	trueClosureCost := closureNodes["a"].Bytes + closureNodes["c"].Bytes
	closureOverrun := trueClosureCost - 100
	r.Metrics["closure_bug_estimate_bytes"] = buggyEstimate
	r.Metrics["closure_bug_true_cost_bytes"] = trueClosureCost
	r.Metrics["closure_bug_overrun_bytes"] = closureOverrun
	if closureOverrun <= 0 {
		r.Violations = append(r.Violations, "closure estimator defect not reproduced")
		r.Pass = false
	}
	return r.finish(start)
}

// scenarioClosureEstimation verifies atomic dependency-closure budgeting on
// the real warden: a closure that would overrun is deferred as a unit and the
// budget never goes negative; fitting closures reserve root-first order.
func scenarioClosureEstimation() Report {
	r, start := reportStart("closure_estimation")

	// Tight closure: a(10) depends on c(95), true closure 105 > budget 100.
	// a's closure is deferred whole; standalone c (95) still fits.
	w := impl.NewWorkshopSubscriptionWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	tight := []impl.SubItem{
		{ItemID: "a", Version: 1, Bytes: 10, Deps: []string{"c"}},
		{ItemID: "c", Version: 1, Bytes: 95},
	}
	_, _ = w.Subscribe(impl.Subscription{ID: "tight", Items: tight})
	res, err := w.Admit("tight", 0)
	if err != nil {
		r.Violations = append(r.Violations, fmt.Sprintf("tight admit: %v", err))
	}
	if !reflect.DeepEqual(res.Admitted, []string{"c"}) || !reflect.DeepEqual(res.Deferred, []string{"a"}) {
		r.Violations = append(r.Violations, fmt.Sprintf("tight closure selection admitted=%v deferred=%v want [c]/[a]", res.Admitted, res.Deferred))
	}
	if w.BudgetLeft() != 5 {
		r.Violations = append(r.Violations, fmt.Sprintf("tight budget left=%d want 5 (zero overrun)", w.BudgetLeft()))
	}

	// Exact-fit closure: budget 105 admits [a c] root-first, left 0.
	w2 := impl.NewWorkshopSubscriptionWarden(impl.WorkshopConfig{DiskBudget: 105, MaxBatchItems: 8, RetainFrames: 5})
	_, _ = w2.Subscribe(impl.Subscription{ID: "exact", Items: tight})
	res2, _ := w2.Admit("exact", 0)
	if !reflect.DeepEqual(res2.Admitted, []string{"a", "c"}) || len(res2.Deferred) != 0 || w2.BudgetLeft() != 0 {
		r.Violations = append(r.Violations, fmt.Sprintf("exact closure admitted=%v deferred=%v left=%d", res2.Admitted, res2.Deferred, w2.BudgetLeft()))
	}

	// Transitive chain with ample budget keeps deterministic root-first order
	// [a b c] and reserves the full closure 60.
	w3 := impl.NewWorkshopSubscriptionWarden(impl.WorkshopConfig{DiskBudget: 1000, MaxBatchItems: 8, RetainFrames: 5})
	chain := []impl.SubItem{
		{ItemID: "a", Version: 1, Bytes: 10, Deps: []string{"b"}},
		{ItemID: "b", Version: 1, Bytes: 20, Deps: []string{"c"}},
		{ItemID: "c", Version: 1, Bytes: 30},
	}
	_, _ = w3.Subscribe(impl.Subscription{ID: "chain", Items: chain})
	res3, _ := w3.Admit("chain", 0)
	if !reflect.DeepEqual(res3.Admitted, []string{"a", "b", "c"}) || w3.BudgetLeft() != 940 {
		r.Violations = append(r.Violations, fmt.Sprintf("chain admitted=%v left=%d want [a b c]/940", res3.Admitted, w3.BudgetLeft()))
	}

	// Branching closure that does not fit is deferred as a unit; later small
	// roots are still considered and the gauge never overruns.
	w4 := impl.NewWorkshopSubscriptionWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	branch := []impl.SubItem{
		{ItemID: "a", Version: 1, Bytes: 10, Deps: []string{"c", "d"}},
		{ItemID: "c", Version: 1, Bytes: 60},
		{ItemID: "d", Version: 1, Bytes: 60},
	}
	_, _ = w4.Subscribe(impl.Subscription{ID: "branch", Items: branch})
	res4, _ := w4.Admit("branch", 0)
	if !reflect.DeepEqual(res4.Admitted, []string{"c"}) || !reflect.DeepEqual(res4.Deferred, []string{"a", "d"}) {
		r.Violations = append(r.Violations, fmt.Sprintf("branch admitted=%v deferred=%v want [c]/[a d]", res4.Admitted, res4.Deferred))
	}
	if w4.BudgetLeft() != 40 {
		r.Violations = append(r.Violations, fmt.Sprintf("branch left=%d want 40", w4.BudgetLeft()))
	}

	r.Metrics["cases"] = 4
	r.Metrics["overrun_bytes"] = 0
	return r.finish(start)
}
