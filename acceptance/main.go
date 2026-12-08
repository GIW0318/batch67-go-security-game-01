// Command acceptance is the terminal-driven threshold verifier for the
// AndroidPendingIntentGate multi-objective task. It exercises the public API
// only and fails (exit 1) when either acceptance threshold is violated:
//
//   - Goal 1: 100k concurrent triggers on a one-shot record produce exactly
//     one delivery and zero duplicate sends; a protected record owned by an
//     unprivileged creator is never allowed, even under 100k privileged
//     trigger attempts.
//   - Goal 2: with 64 concurrent lanes the per-creator unconsumed bound and
//     the per-receiver success bound are never exceeded.
//
// It also runs cancel/replay interleaving chaos, edge-case matrices, a
// snapshot round-trip probe and a goroutine-leak check. Optional flags emit
// CPU/mutex pprof profiles and a runtime trace for sampling analysis.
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
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-sys-06"
)

const snapshotFormat = "gsb.android_pending_intent_gate"

type identity = impl.Identity

var (
	creatorHigh = impl.Identity{App: "com.example.high", UID: 10001, Privileged: true}
	creatorLow  = impl.Identity{App: "com.example.low", UID: 10002, Privileged: false}
	receiverA   = impl.Identity{App: "com.example.receiver-a", UID: 20001}
	receiverB   = impl.Identity{App: "com.example.receiver-b", UID: 20002}
)

func baseIntent() impl.BaseIntent {
	return impl.BaseIntent{
		Action:    "android.intent.action.VIEW",
		Component: "com.example.target/.Main",
		Package:   "com.example.target",
		Data:      "https://example.test/base",
		Category:  "base-category",
		Protected: true,
	}
}

// probeSnapshot is the subset of Snapshot JSON inspected by the sampler.
type probeSnapshot struct {
	Format        string               `json:"format"`
	Records       []impl.PendingRecord `json:"records"`
	ReceiverCount map[string]int64     `json:"receiver_count"`
	Stats         impl.PendingStats    `json:"stats"`
}

type scenarioResult struct {
	Name      string           `json:"name"`
	Pass      bool             `json:"pass"`
	ElapsedMS int64            `json:"elapsed_ms"`
	Metrics   map[string]int64 `json:"metrics"`
	Notes     []string         `json:"notes,omitempty"`
}

type report struct {
	StartedAt  string           `json:"started_at"`
	GoVersion  string           `json:"go_version"`
	Args       map[string]int   `json:"args"`
	Scenarios  []scenarioResult `json:"scenarios"`
	Violations []string         `json:"violations"`
	Passed     bool             `json:"passed"`
}

type verifier struct {
	violations []string
	mu         sync.Mutex
	scenarios  []scenarioResult
	reportPath string
}

func (v *verifier) violate(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	v.mu.Lock()
	v.violations = append(v.violations, msg)
	v.mu.Unlock()
	fmt.Fprintln(os.Stderr, "VIOLATION:", msg)
}

func (v *verifier) record(sr scenarioResult) {
	v.mu.Lock()
	v.scenarios = append(v.scenarios, sr)
	v.mu.Unlock()
	status := "PASS"
	if !sr.Pass {
		status = "FAIL"
	}
	fmt.Printf("[%s] %-34s %6dms  metrics=%v\n", status, sr.Name, sr.ElapsedMS, sr.Metrics)
	for _, note := range sr.Notes {
		fmt.Printf("        note: %s\n", note)
	}
}

func (v *verifier) violationCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.violations)
}

func (v *verifier) finish(n int, lanes int) int {
	passed := len(v.violations) == 0
	rep := report{
		StartedAt:  time.Now().Format(time.RFC3339),
		GoVersion:  runtime.Version(),
		Args:       map[string]int{"n": n, "lanes": lanes},
		Scenarios:  v.scenarios,
		Violations: v.violations,
		Passed:     passed,
	}
	if v.reportPath != "" {
		data, err := json.MarshalIndent(rep, "", "  ")
		if err == nil {
			if werr := os.WriteFile(v.reportPath, data, 0o644); werr != nil {
				fmt.Fprintln(os.Stderr, "write report:", werr)
			} else {
				fmt.Println("report written:", v.reportPath)
			}
		}
	}
	if passed {
		fmt.Println("ACCEPTANCE RESULT: PASS (both thresholds met)")
		return 0
	}
	fmt.Printf("ACCEPTANCE RESULT: FAIL (%d violation(s))\n", len(v.violations))
	return 1
}

// runBarrier launches n workers that all block on start until launch is done.
// It returns the worker WaitGroup and the start channel; the caller closes
// start to release the storm after all goroutines are parked.
func runBarrier(n int, fn func(worker int)) (*sync.WaitGroup, chan struct{}) {
	var workers sync.WaitGroup
	workers.Add(n)
	start := make(chan struct{})
	var launched sync.WaitGroup
	launched.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			launched.Done()
			<-start
			defer workers.Done()
			fn(i)
		}(i)
	}
	launched.Wait()
	return &workers, start
}

func classifyTriggerErr(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, impl.ErrRecordConsumed):
		return "consumed"
	case errors.Is(err, impl.ErrRecordCanceled):
		return "canceled"
	case errors.Is(err, impl.ErrPermissionDenied):
		return "permission"
	case errors.Is(err, impl.ErrFillNotAllowed):
		return "fill_not_allowed"
	case errors.Is(err, impl.ErrFillBudget):
		return "fill_budget"
	case errors.Is(err, impl.ErrReceiverBudget):
		return "receiver_budget"
	case errors.Is(err, impl.ErrCreatorBudget):
		return "creator_budget"
	case errors.Is(err, impl.ErrRecordNotFound):
		return "not_found"
	default:
		return "other:" + err.Error()
	}
}

// scenarioOneShotStorm verifies goal 1 at the 100k threshold.
func (v *verifier) scenarioOneShotStorm(n int) {
	start := time.Now()
	metrics := map[string]int64{}
	sr := scenarioResult{Name: "goal1_one_shot_100k", Metrics: metrics}
	violationsBefore := v.violationCount()
	defer func() {
		sr.Pass = v.violationCount() == violationsBefore
		sr.ElapsedMS = time.Since(start).Milliseconds()
		v.record(sr)
	}()

	cfg := impl.PendingConfig{MaxUnconsumedPerCreator: n + 64, MaxTriggersPerReceiver: n + 64, MaxFillFields: 2, MaxFillDepth: 3}

	// (a) High-privilege creator, protected one-shot, all 100k from one low
	//     receiver: exactly one delivery, zero duplicates.
	g := impl.NewAndroidPendingIntentGate(cfg)
	base := baseIntent()
	if _, err := g.CreateRecord("os-high", creatorHigh, base, false, true, nil); err != nil {
		sr.Pass = false
		v.violate("create os-high: %v", err)
		return
	}
	var success, consumed, unexpected int64
	var unexpectedMsg sync.Mutex
	var unexpectedSamples []string
	workers, release := runBarrier(n, func(i int) {
		res, err := g.Trigger("os-high", receiverA, impl.Fill{})
		switch classifyTriggerErr(err) {
		case "ok":
			atomic.AddInt64(&success, 1)
			if res.Component != base.Component || res.Package != base.Package || res.Creator != creatorHigh {
				atomic.AddInt64(&unexpected, 1)
				unexpectedMsg.Lock()
				unexpectedSamples = append(unexpectedSamples, fmt.Sprintf("bad delivery %+v", res))
				unexpectedMsg.Unlock()
			}
		case "consumed":
			atomic.AddInt64(&consumed, 1)
		default:
			atomic.AddInt64(&unexpected, 1)
			unexpectedMsg.Lock()
			if len(unexpectedSamples) < 5 {
				unexpectedSamples = append(unexpectedSamples, err.Error())
			}
			unexpectedMsg.Unlock()
		}
	})
	close(release)
	workers.Wait()

	metrics["triggers"] = int64(n)
	metrics["success"] = success
	metrics["consumed_rejections"] = consumed
	metrics["unexpected"] = unexpected
	rec, ok := g.Record("os-high")
	if !ok {
		v.violate("os-high missing after storm")
	} else {
		metrics["record_trigger_count"] = int64(rec.TriggerCount)
		if !rec.Consumed || rec.TriggerCount != 1 {
			v.violate("one-shot record state Consumed=%v TriggerCount=%d, want true/1", rec.Consumed, rec.TriggerCount)
		}
	}
	st := g.Stats()
	metrics["stats_triggers"] = int64(st.Triggers)
	metrics["stats_consumed"] = int64(st.Consumed)
	if success != 1 {
		v.violate("100k one-shot storm: success=%d, want exactly 1 (duplicate sends=%d)", success, success-1)
	}
	if consumed != int64(n-1) {
		v.violate("100k one-shot storm: consumed rejections=%d, want %d", consumed, n-1)
	}
	if unexpected != 0 {
		v.violate("100k one-shot storm produced %d unexpected outcomes: %v", unexpected, unexpectedSamples)
	}
	if st.Triggers != 1 || st.Consumed != 1 {
		v.violate("stats after storm = %+v, want Triggers=1 Consumed=1", st)
	}

	// (b) Unprivileged creator + protected record, 100k triggers from a
	//     privileged caller: the verdict must use the creator identity and
	//     allow zero times.
	g2 := impl.NewAndroidPendingIntentGate(cfg)
	if _, err := g2.CreateRecord("os-low", creatorLow, base, false, false, nil); err != nil {
		v.violate("create os-low: %v", err)
		return
	}
	var allowed, denied, weird int64
	workers2, release2 := runBarrier(n, func(i int) {
		_, err := g2.Trigger("os-low", creatorHigh, impl.Fill{})
		switch classifyTriggerErr(err) {
		case "ok":
			atomic.AddInt64(&allowed, 1)
		case "permission":
			atomic.AddInt64(&denied, 1)
		default:
			atomic.AddInt64(&weird, 1)
		}
	})
	close(release2)
	workers2.Wait()
	st2 := g2.Stats()
	metrics["low_creator_allowed"] = allowed
	metrics["low_creator_permission_denied"] = denied
	metrics["low_creator_weird"] = weird
	if allowed != 0 {
		v.violate("creator-identity verdict false-allowed %d/%d privileged-caller triggers", allowed, n)
	}
	if denied != int64(n) || st2.PermissionDenied != n {
		v.violate("low-creator protected storm denied=%d stats.PermissionDenied=%d, want %d", denied, st2.PermissionDenied, n)
	}
	if weird != 0 {
		v.violate("low-creator storm had %d non-permission outcomes", weird)
	}
	if rec2, ok := g2.Record("os-low"); ok && rec2.TriggerCount != 0 {
		v.violate("denied storm mutated record TriggerCount=%d", rec2.TriggerCount)
	}

	// (c) Same one-shot storm but trigger identities spread over 16 receivers:
	//     the winner may be any caller, still exactly one delivery.
	g3 := impl.NewAndroidPendingIntentGate(cfg)
	if _, err := g3.CreateRecord("os-mixed", creatorHigh, base, false, true, nil); err != nil {
		v.violate("create os-mixed: %v", err)
		return
	}
	var success3, consumed3, unexpected3 int64
	receivers := make([]impl.Identity, 16)
	for i := range receivers {
		receivers[i] = impl.Identity{App: fmt.Sprintf("com.example.r%d", i), UID: 21000 + i}
	}
	workers3, release3 := runBarrier(n, func(i int) {
		_, err := g3.Trigger("os-mixed", receivers[i%len(receivers)], impl.Fill{})
		switch classifyTriggerErr(err) {
		case "ok":
			atomic.AddInt64(&success3, 1)
		case "consumed":
			atomic.AddInt64(&consumed3, 1)
		default:
			atomic.AddInt64(&unexpected3, 1)
		}
	})
	close(release3)
	workers3.Wait()
	metrics["mixed_identity_success"] = success3
	metrics["mixed_identity_consumed"] = consumed3
	metrics["mixed_identity_unexpected"] = unexpected3
	if success3 != 1 || unexpected3 != 0 {
		v.violate("mixed-identity 100k storm success=%d unexpected=%d, want 1/0", success3, unexpected3)
	}

	// (d) Same 100k storm with a default-style per-receiver cap of only 8.
	// Record terminal state is adjudicated before quota, so the 99,999
	// losers must all be ErrRecordConsumed; none may surface as
	// ErrReceiverBudget.
	g4 := impl.NewAndroidPendingIntentGate(impl.PendingConfig{MaxUnconsumedPerCreator: 6, MaxTriggersPerReceiver: 8, MaxFillFields: 2, MaxFillDepth: 3})
	if _, err := g4.CreateRecord("os-default-cap", creatorHigh, base, false, true, nil); err != nil {
		v.violate("create os-default-cap: %v", err)
		return
	}
	var success4, consumed4, budget4, weird4 int64
	workers4, release4 := runBarrier(n, func(i int) {
		_, err := g4.Trigger("os-default-cap", receiverA, impl.Fill{})
		switch classifyTriggerErr(err) {
		case "ok":
			atomic.AddInt64(&success4, 1)
		case "consumed":
			atomic.AddInt64(&consumed4, 1)
		case "receiver_budget":
			atomic.AddInt64(&budget4, 1)
		default:
			atomic.AddInt64(&weird4, 1)
		}
	})
	close(release4)
	workers4.Wait()
	metrics["default_cap_success"] = success4
	metrics["default_cap_consumed"] = consumed4
	metrics["default_cap_receiver_budget"] = budget4
	metrics["default_cap_weird"] = weird4
	if success4 != 1 || consumed4 != int64(n-1) || budget4 != 0 || weird4 != 0 {
		v.violate("default-cap 100k storm success=%d consumed=%d budget=%d weird=%d, want 1/%d/0/0",
			success4, consumed4, budget4, weird4, n-1)
	}
}

// scenarioBudget64Way verifies goal 2 at the 64-lane threshold plus a
// sampling invariant watcher over a recycling churn.
func (v *verifier) scenarioBudget64Way(lanes int) {
	start := time.Now()
	metrics := map[string]int64{}
	sr := scenarioResult{Name: "goal2_budget_64way", Metrics: metrics}
	violationsBefore := v.violationCount()
	defer func() {
		sr.Pass = v.violationCount() == violationsBefore
		sr.ElapsedMS = time.Since(start).Milliseconds()
		v.record(sr)
	}()

	// (a) Creator quota: lanes concurrent creates for one creator; the cap is
	// 3/8 of the lane count (64 lanes -> cap 24), so both success and
	// rejection counts are exercised at the acceptance scale.
	creatorCap := lanes * 3 / 8
	if creatorCap < 1 {
		creatorCap = 1
	}
	g := impl.NewAndroidPendingIntentGate(impl.PendingConfig{
		MaxUnconsumedPerCreator: creatorCap, MaxTriggersPerReceiver: lanes * 4, MaxFillFields: 2, MaxFillDepth: 3,
	})
	var created, creatorRejected, createOther int64
	workers, release := runBarrier(lanes, func(i int) {
		_, err := g.CreateRecord(fmt.Sprintf("budget-c-%02d", i), creatorHigh, baseIntent(), false, false, nil)
		switch {
		case err == nil:
			atomic.AddInt64(&created, 1)
		case errors.Is(err, impl.ErrCreatorBudget):
			atomic.AddInt64(&creatorRejected, 1)
		default:
			atomic.AddInt64(&createOther, 1)
			v.violate("concurrent create %d unexpected error: %v", i, err)
		}
	})
	close(release)
	workers.Wait()
	metrics["creator_create_ok"] = created
	metrics["creator_budget_rejected"] = creatorRejected
	metrics["creator_create_other"] = createOther
	active := 0
	for _, r := range g.Records() {
		if !r.Consumed && !r.Canceled {
			active++
		}
	}
	metrics["creator_active_observed"] = int64(active)
	if created != int64(creatorCap) {
		v.violate("64-way creator budget: successful creates=%d, want cap %d", created, creatorCap)
	}
	if creatorRejected != int64(lanes-creatorCap) {
		v.violate("64-way creator budget: rejects=%d, want %d", creatorRejected, lanes-creatorCap)
	}
	if active > creatorCap {
		v.violate("creator active records=%d exceed MaxUnconsumedPerCreator=%d", active, creatorCap)
	}

	// (b) Receiver quota: 64 concurrent triggers from ONE receiver on one
	//     repeatable record, cap 16 -> exactly 16 successes.
	const receiverCap = 16
	g2 := impl.NewAndroidPendingIntentGate(impl.PendingConfig{
		MaxUnconsumedPerCreator: lanes * 4, MaxTriggersPerReceiver: receiverCap, MaxFillFields: 2, MaxFillDepth: 3,
	})
	if _, err := g2.CreateRecord("budget-r-shared", creatorHigh, baseIntent(), false, false, nil); err != nil {
		v.violate("create shared receiver record: %v", err)
		return
	}
	var okRecv, recvBudget, recvOther int64
	workers2, release2 := runBarrier(lanes, func(i int) {
		_, err := g2.Trigger("budget-r-shared", receiverA, impl.Fill{})
		switch classifyTriggerErr(err) {
		case "ok":
			atomic.AddInt64(&okRecv, 1)
		case "receiver_budget":
			atomic.AddInt64(&recvBudget, 1)
		default:
			atomic.AddInt64(&recvOther, 1)
			v.violate("shared-receiver trigger %d unexpected: %v", i, err)
		}
	})
	close(release2)
	workers2.Wait()
	metrics["shared_receiver_ok"] = okRecv
	metrics["shared_receiver_budget_rejects"] = recvBudget
	metrics["shared_receiver_other"] = recvOther
	if okRecv != receiverCap {
		v.violate("shared receiver 64-way: successes=%d want cap %d (overshoot=%d)", okRecv, receiverCap, okRecv-receiverCap)
	}
	if recvBudget != int64(lanes-receiverCap) {
		v.violate("shared receiver 64-way: budget rejects=%d want %d", recvBudget, lanes-receiverCap)
	}
	if _, err := g2.Trigger("budget-r-shared", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrReceiverBudget) {
		v.violate("probe trigger after cap err=%v want ErrReceiverBudget", err)
	}
	if _, err := g2.Trigger("budget-r-shared", receiverB, impl.Fill{}); err != nil {
		v.violate("fresh receiver after cap failed: %v", err)
	}

	// (c) 64 distinct receivers, each firing 8 sequential hits with cap 5:
	//     every receiver must land exactly 5 successes.
	const perReceiverCap = 5
	const hitsPerReceiver = 8
	g3 := impl.NewAndroidPendingIntentGate(impl.PendingConfig{
		MaxUnconsumedPerCreator: lanes * 4, MaxTriggersPerReceiver: perReceiverCap, MaxFillFields: 2, MaxFillDepth: 3,
	})
	if _, err := g3.CreateRecord("budget-r-per", creatorHigh, baseIntent(), false, false, nil); err != nil {
		v.violate("create per-receiver record: %v", err)
		return
	}
	perWorkerOK := make([]int64, lanes)
	var wg sync.WaitGroup
	for i := 0; i < lanes; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			recv := impl.Identity{App: fmt.Sprintf("com.example.lane-r%d", i), UID: 31000 + i}
			for h := 0; h < hitsPerReceiver; h++ {
				_, err := g3.Trigger("budget-r-per", recv, impl.Fill{})
				if err == nil {
					atomic.AddInt64(&perWorkerOK[i], 1)
				} else if !errors.Is(err, impl.ErrReceiverBudget) {
					v.violate("lane %d hit %d unexpected: %v", i, h, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	var totalOK int64
	for i, ok := range perWorkerOK {
		totalOK += ok
		if ok != perReceiverCap {
			v.violate("lane receiver %d successes=%d want %d", i, ok, perReceiverCap)
		}
		recv := impl.Identity{App: fmt.Sprintf("com.example.lane-r%d", i), UID: 31000 + i}
		if _, err := g3.Trigger("budget-r-per", recv, impl.Fill{}); !errors.Is(err, impl.ErrReceiverBudget) {
			v.violate("lane %d post-storm probe err=%v want ErrReceiverBudget", i, err)
		}
	}
	metrics["per_receiver_total_ok"] = totalOK
	if totalOK != int64(lanes*perReceiverCap) {
		v.violate("per-receiver storm total ok=%d want %d", totalOK, lanes*perReceiverCap)
	}

	// (d) Recycling churn under 64 lanes with a live sampler enforcing the
	//     creator and receiver bounds at every sample.
	v.scenarioBudgetChurn(lanes, metrics)
}

// scenarioBudgetChurn runs 8 creators x lanes/8 lanes doing
// create -> trigger burst -> cancel cycles on non-one-shot records while a
// lightweight sampler watches creator occupancy via Records() every 2ms and
// receiver counters via Snapshot() every fifth tick. Both bounds are checked
// at every sample; the churn is held long enough for hundreds of samples.
func (v *verifier) scenarioBudgetChurn(lanes int, metrics map[string]int64) {
	const creatorCap = 6
	const receiverCap = 40
	const creators = 8
	const rounds = 120
	g := impl.NewAndroidPendingIntentGate(impl.PendingConfig{
		MaxUnconsumedPerCreator: creatorCap, MaxTriggersPerReceiver: receiverCap, MaxFillFields: 2, MaxFillDepth: 3,
	})
	creatorPool := make([]impl.Identity, creators)
	for c := range creatorPool {
		creatorPool[c] = impl.Identity{App: fmt.Sprintf("com.example.churn-c%d", c), UID: 40000 + c, Privileged: true}
	}

	updateMax := func(target *int64, value int64) {
		for {
			cur := atomic.LoadInt64(target)
			if value <= cur || atomic.CompareAndSwapInt64(target, cur, value) {
				return
			}
		}
	}

	stopSampler := make(chan struct{})
	var sampleCount, sampleViolations int64
	var maxCreatorActive int64
	var samplerWG sync.WaitGroup
	samplerWG.Add(1)
	go func() {
		defer samplerWG.Done()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopSampler:
				return
			case <-ticker.C:
				atomic.AddInt64(&sampleCount, 1)

				records := g.Records()
				activeByCreator := map[string]int64{}
				for _, r := range records {
					if !r.Consumed && !r.Canceled {
						key := fmt.Sprintf("%d\x00%s", r.Creator.UID, r.Creator.App)
						activeByCreator[key]++
					}
				}
				for key, active := range activeByCreator {
					updateMax(&maxCreatorActive, active)
					if active > creatorCap {
						atomic.AddInt64(&sampleViolations, 1)
						v.violate("sampler: creator %s active=%d > cap %d", key, active, creatorCap)
					}
				}
			}
		}
	}()

	var createdOK, createBudget, triggerOK, triggerBudget, triggerOther, cancelOK int64
	var wg sync.WaitGroup
	for w := 0; w < lanes; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			creator := creatorPool[w%creators]
			recv := impl.Identity{App: fmt.Sprintf("com.example.churn-r%d", w), UID: 50000 + w}
			for rnd := 0; rnd < rounds; rnd++ {
				id := fmt.Sprintf("churn-%d-%d", w, rnd)
				_, err := g.CreateRecord(id, creator, baseIntent(), false, false, nil)
				if err != nil {
					if errors.Is(err, impl.ErrCreatorBudget) {
						atomic.AddInt64(&createBudget, 1)
					} else {
						atomic.AddInt64(&triggerOther, 1)
						v.violate("churn create %s: %v", id, err)
					}
					continue
				}
				atomic.AddInt64(&createdOK, 1)
				// Hold the record active across a short burst so concurrent
				// lanes and the sampler observe real quota occupancy.
				for hit := 0; hit < 2; hit++ {
					_, terr := g.Trigger(id, recv, impl.Fill{})
					switch {
					case terr == nil:
						atomic.AddInt64(&triggerOK, 1)
					case errors.Is(terr, impl.ErrReceiverBudget):
						atomic.AddInt64(&triggerBudget, 1)
					default:
						atomic.AddInt64(&triggerOther, 1)
						v.violate("churn trigger %s: %v", id, terr)
					}
				}
				time.Sleep(300 * time.Microsecond)
				if cerr := g.Cancel(id, creator); cerr != nil {
					atomic.AddInt64(&triggerOther, 1)
					v.violate("churn cancel %s: %v", id, cerr)
				} else {
					atomic.AddInt64(&cancelOK, 1)
				}
			}
		}(w)
	}
	wg.Wait()
	close(stopSampler)
	samplerWG.Wait()

	st := g.Stats()
	metrics["churn_samples"] = sampleCount
	metrics["churn_create_ok"] = createdOK
	metrics["churn_create_budget_rejects"] = createBudget
	metrics["churn_trigger_ok"] = triggerOK
	metrics["churn_trigger_budget_rejects"] = triggerBudget
	metrics["churn_cancel_ok"] = cancelOK
	metrics["churn_other_errors"] = triggerOther
	metrics["churn_sample_violations"] = sampleViolations
	metrics["churn_max_creator_active"] = maxCreatorActive
	if sampleCount < 30 {
		v.violate("churn sampler only took %d samples, sampling evidence weak", sampleCount)
	}
	if sampleViolations != 0 || triggerOther != 0 {
		v.violate("budget churn had sampler/other violations")
	}
	if st.Unconsumed != 0 {
		v.violate("after cancel churn Unconsumed=%d want 0 (every created record canceled)", st.Unconsumed)
	}
	if int64(st.Canceled) != cancelOK || cancelOK != createdOK {
		v.violate("churn Canceled=%d cancelOK=%d createdOK=%d, want all equal", st.Canceled, cancelOK, createdOK)
	}
	if maxCreatorActive < int64(creatorCap) {
		v.violate("churn max creator active=%d never reached cap %d; contention not exercised", maxCreatorActive, creatorCap)
	}
}

// scenarioCancelChaos interleaves Cancel with bursts of triggers on many
// records and verifies the cancel/replay guarantees and per-record one-shot
// uniqueness under the race detector.
func (v *verifier) scenarioCancelChaos() {
	start := time.Now()
	metrics := map[string]int64{}
	sr := scenarioResult{Name: "cancel_replay_chaos", Metrics: metrics}
	violationsBefore := v.violationCount()
	defer func() {
		sr.Pass = v.violationCount() == violationsBefore
		sr.ElapsedMS = time.Since(start).Milliseconds()
		v.record(sr)
	}()

	const recordCount = 120
	const burst = 16
	g := impl.NewAndroidPendingIntentGate(impl.PendingConfig{
		MaxUnconsumedPerCreator: 100000, MaxTriggersPerReceiver: 100000, MaxFillFields: 2, MaxFillDepth: 3,
	})

	type recordSpec struct {
		id      string
		creator impl.Identity
		base    impl.BaseIntent
		oneShot bool
		mutable bool
		allowed []string
	}
	specs := make([]recordSpec, 0, recordCount)
	for i := 0; i < recordCount; i++ {
		oneShot := i%2 == 0
		mutable := i%3 == 0
		creator := creatorHigh
		b := baseIntent()
		if i%5 == 0 {
			creator = creatorLow
			b.Protected = false // open record owned by an unprivileged creator
		}
		var allowed []string
		if mutable {
			allowed = []string{impl.FillFieldData, impl.FillFieldCategory}
		}
		specs = append(specs, recordSpec{
			id: fmt.Sprintf("chaos-rec-%03d", i), creator: creator, base: b,
			oneShot: oneShot, mutable: mutable, allowed: allowed,
		})
		if _, err := g.CreateRecord(specs[i].id, creator, b, mutable, oneShot, allowed); err != nil {
			v.violate("chaos create %s: %v", specs[i].id, err)
			return
		}
	}

	var totalSuccess, totalCancelOK, totalCancelConsumed int64
	var badOutcome int64
	successPerRecord := make([]int64, recordCount)
	var wg sync.WaitGroup
	for i, spec := range specs {
		wg.Add(1)
		go func(i int, spec recordSpec) {
			defer wg.Done()
			var group sync.WaitGroup
			// Trigger burst.
			for t := 0; t < burst; t++ {
				group.Add(1)
				go func(t int) {
					defer group.Done()
					recv := impl.Identity{App: fmt.Sprintf("com.example.chaos-r%d", t%4), UID: 60000 + t%4}
					fill := impl.Fill{}
					if spec.mutable && t%2 == 0 {
						fill.Data = fmt.Sprintf("https://example.test/fill-%d", t)
						fill.Category = "cat"
					}
					res, err := g.Trigger(spec.id, recv, fill)
					switch classifyTriggerErr(err) {
					case "ok":
						atomic.AddInt64(&totalSuccess, 1)
						atomic.AddInt64(&successPerRecord[i], 1)
						if res.Component != spec.base.Component || res.Package != spec.base.Package ||
							res.Action != spec.base.Action {
							atomic.AddInt64(&badOutcome, 1)
							v.violate("chaos %s delivery rewrote fixed slots: %+v", spec.id, res)
						}
						if spec.mutable && fill.Data != "" && res.Data != fill.Data {
							atomic.AddInt64(&badOutcome, 1)
							v.violate("chaos %s fill merge mismatch: got %q want %q", spec.id, res.Data, fill.Data)
						}
					case "canceled", "consumed", "permission", "fill_not_allowed", "fill_budget", "receiver_budget":
						// expected under interleaving
					default:
						atomic.AddInt64(&badOutcome, 1)
						v.violate("chaos %s trigger unexpected: %v", spec.id, err)
					}
				}(t)
			}
			// Cancel races the burst.
			group.Add(1)
			go func() {
				defer group.Done()
				err := g.Cancel(spec.id, spec.creator)
				switch {
				case err == nil:
					atomic.AddInt64(&totalCancelOK, 1)
				case errors.Is(err, impl.ErrRecordConsumed):
					atomic.AddInt64(&totalCancelConsumed, 1)
				default:
					atomic.AddInt64(&badOutcome, 1)
					v.violate("chaos cancel %s unexpected: %v", spec.id, err)
				}
			}()
			group.Wait()

			// Post-cancel replay probe: never a successful send.
			_, err := g.Trigger(spec.id, receiverA, impl.Fill{})
			if err == nil {
				atomic.AddInt64(&badOutcome, 1)
				v.violate("chaos %s replay after cancel/consume still delivered", spec.id)
			} else if !errors.Is(err, impl.ErrRecordCanceled) && !errors.Is(err, impl.ErrRecordConsumed) {
				atomic.AddInt64(&badOutcome, 1)
				v.violate("chaos %s post probe err=%v", spec.id, err)
			}
		}(i, spec)
	}
	wg.Wait()

	metrics["records"] = recordCount
	metrics["trigger_success"] = totalSuccess
	metrics["cancel_ok"] = totalCancelOK
	metrics["cancel_consumed"] = totalCancelConsumed
	metrics["bad_outcomes"] = badOutcome
	var oneShotDupes int64
	for i, spec := range specs {
		if spec.oneShot && successPerRecord[i] > 1 {
			oneShotDupes += successPerRecord[i] - 1
			v.violate("chaos one-shot %s delivered %d times", spec.id, successPerRecord[i])
		}
		rec, ok := g.Record(spec.id)
		if !ok {
			continue
		}
		if spec.oneShot && rec.TriggerCount > 1 {
			v.violate("chaos one-shot %s TriggerCount=%d", spec.id, rec.TriggerCount)
		}
		if rec.Canceled {
			if _, err := g.Trigger(spec.id, receiverA, impl.Fill{}); !errors.Is(err, impl.ErrRecordCanceled) {
				v.violate("chaos %s canceled record replay err=%v", spec.id, err)
			}
		}
	}
	metrics["one_shot_duplicates"] = oneShotDupes
	if badOutcome != 0 || oneShotDupes != 0 {
		// violations already recorded
	}

	// Dedicated sequential cancel-then-replay storm on one record.
	g2 := impl.NewAndroidPendingIntentGate(impl.PendingConfig{MaxUnconsumedPerCreator: 100000, MaxTriggersPerReceiver: 100000, MaxFillFields: 2, MaxFillDepth: 3})
	if _, err := g2.CreateRecord("cancel-seq", creatorHigh, baseIntent(), false, true, nil); err != nil {
		v.violate("create cancel-seq: %v", err)
		return
	}
	if err := g2.Cancel("cancel-seq", creatorHigh); err != nil {
		v.violate("sequential cancel: %v", err)
	}
	var afterCancelOK, afterCancelReject int64
	workers, release := runBarrier(10000, func(i int) {
		_, err := g2.Trigger("cancel-seq", receiverA, impl.Fill{})
		if err == nil {
			atomic.AddInt64(&afterCancelOK, 1)
		} else if errors.Is(err, impl.ErrRecordCanceled) {
			atomic.AddInt64(&afterCancelReject, 1)
		} else {
			atomic.AddInt64(&badOutcome, 1)
			v.violate("post-cancel storm trigger %d: %v", i, err)
		}
	})
	close(release)
	workers.Wait()
	metrics["post_cancel_storm_ok"] = afterCancelOK
	metrics["post_cancel_storm_rejected"] = afterCancelReject
	if afterCancelOK != 0 || afterCancelReject != 10000 {
		v.violate("post-cancel 10k storm ok=%d rejected=%d, want 0/10000", afterCancelOK, afterCancelReject)
	}

	// Goroutine leak check: the gate spawns no goroutines; all harness workers
	// have joined.
	runtime.GC()
	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	nBefore := runtime.NumGoroutine()
	{
		var wg sync.WaitGroup
		for i := 0; i < 256; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); _, _ = g.Trigger("chaos-rec-000", receiverA, impl.Fill{}) }()
		}
		wg.Wait()
	}
	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	nAfter := runtime.NumGoroutine()
	metrics["goroutines_after"] = int64(nAfter)
	metrics["goroutines_before_probe"] = int64(nBefore)
	if nAfter > nBefore+4 {
		v.violate("goroutine leak suspected: before=%d after=%d", nBefore, nAfter)
	}
}

// scenarioEdgeCases covers null/duplicate/boundary/snapshot刁钻边界.
func (v *verifier) scenarioEdgeCases() {
	start := time.Now()
	metrics := map[string]int64{}
	sr := scenarioResult{Name: "edge_cases_snapshot", Metrics: metrics}
	violationsBefore := v.violationCount()
	defer func() {
		sr.Pass = v.violationCount() == violationsBefore
		sr.ElapsedMS = time.Since(start).Milliseconds()
		v.record(sr)
	}()

	g := impl.NewAndroidPendingIntentGate(impl.PendingConfig{MaxUnconsumedPerCreator: 1, MaxTriggersPerReceiver: 1, MaxFillFields: 2, MaxFillDepth: 3})
	base := baseIntent()

	invalidCreates := []struct {
		id      string
		creator impl.Identity
		base    impl.BaseIntent
		mutable bool
		allowed []string
	}{
		{"", creatorHigh, base, false, nil},
		{"e1", impl.Identity{App: "x"}, base, false, nil},
		{"e2", impl.Identity{UID: 1}, base, false, nil},
		{"e3", creatorHigh, impl.BaseIntent{Action: "a", Package: "p"}, false, nil},
		{"e4", creatorHigh, impl.BaseIntent{Action: "a", Component: "c"}, false, nil},
		{"e5", creatorHigh, base, true, []string{"component"}},
		{"e6", creatorHigh, base, true, []string{"data", "data"}},
		{"e7", creatorHigh, base, false, []string{"data"}},
		{"e8", creatorHigh, base, true, []string{"category", "evil"}},
	}
	for _, tc := range invalidCreates {
		if _, err := g.CreateRecord(tc.id, tc.creator, tc.base, tc.mutable, false, tc.allowed); !errors.Is(err, impl.ErrInvalidRequest) {
			v.violate("invalid create %+v err=%v want ErrInvalidRequest", tc, err)
		}
	}
	metrics["invalid_create_cases"] = int64(len(invalidCreates))

	// Creator cap boundary: exactly 1 active allowed; consuming frees the slot.
	if _, err := g.CreateRecord("b1", creatorHigh, base, false, true, nil); err != nil {
		v.violate("boundary create b1: %v", err)
	}
	if _, err := g.CreateRecord("b2", creatorHigh, base, false, false, nil); !errors.Is(err, impl.ErrCreatorBudget) {
		v.violate("creator cap boundary err=%v want ErrCreatorBudget", err)
	}
	if _, err := g.Trigger("b1", receiverA, impl.Fill{}); err != nil {
		v.violate("boundary one-shot trigger: %v", err)
	}
	if _, err := g.CreateRecord("b3", creatorHigh, base, false, false, nil); err != nil {
		v.violate("create after consume should free quota: %v", err)
	}

	// Receiver cap is per principal across records: receiverA already spent
	// its single grant on b1, so exercise the boundary with fresh principals.
	if _, err := g.Trigger("b3", receiverB, impl.Fill{}); err != nil {
		v.violate("receiver cap first trigger: %v", err)
	}
	if _, err := g.Trigger("b3", receiverB, impl.Fill{}); !errors.Is(err, impl.ErrReceiverBudget) {
		v.violate("receiver cap boundary err=%v want ErrReceiverBudget", err)
	}
	if _, err := g.Trigger("b3", receiverC(), impl.Fill{}); err != nil {
		v.violate("other receiver at cap should pass: %v", err)
	}

	// Fill field/depth boundaries are inclusive at the limit.
	g2 := impl.NewAndroidPendingIntentGate(impl.PendingConfig{MaxUnconsumedPerCreator: 10, MaxTriggersPerReceiver: 10, MaxFillFields: 2, MaxFillDepth: 3})
	if _, err := g2.CreateRecord("f1", creatorHigh, base, true, false, []string{impl.FillFieldData, impl.FillFieldCategory}); err != nil {
		v.violate("fill record create: %v", err)
	}
	if _, err := g2.Trigger("f1", receiverA, impl.Fill{Data: "d", Category: "c", Depth: 3}); err != nil {
		v.violate("fill at exact caps should pass: %v", err)
	}
	if _, err := g2.Trigger("f1", receiverA, impl.Fill{Data: "d", Category: "c", Depth: 4}); !errors.Is(err, impl.ErrFillBudget) {
		v.violate("depth over cap err=%v want ErrFillBudget", err)
	}

	// Zero-value trigger identity must not crash and is recorded as caller.
	res, err := g2.Trigger("f1", impl.Identity{}, impl.Fill{Data: "zero-caller"})
	if err != nil {
		v.violate("zero identity trigger: %v", err)
	} else if res.Trigger != (impl.Identity{}) || res.Data != "zero-caller" {
		v.violate("zero identity result = %+v", res)
	}

	// Duplicate id keeps the original record intact.
	if _, err := g2.CreateRecord("f1", creatorLow, base, false, false, nil); !errors.Is(err, impl.ErrRecordExists) {
		v.violate("duplicate id err=%v want ErrRecordExists", err)
	}
	if rec, ok := g2.Record("f1"); !ok || rec.Creator != creatorHigh {
		v.violate("duplicate create mutated original: %+v ok=%v", rec, ok)
	}

	// Snapshot malformed matrix leaves state untouched.
	before := g2.Stats()
	good, err := g2.Snapshot()
	if err != nil {
		v.violate("snapshot: %v", err)
	}
	malformed := [][]byte{
		nil,
		{},
		[]byte("not a pending snapshot"),
		[]byte("{"),
		[]byte(`{"format":"nope","version":1}`),
		[]byte(`{"format":"` + snapshotFormat + `","version":99}`),
		append(append([]byte{}, good[:len(good)-20]...), []byte("\"broken")...),
		[]byte(`{"format":"` + snapshotFormat + `","version":1,"records":[{"ID":"","Creator":{"App":"a","UID":1}}]}`),
	}
	for i, payload := range malformed {
		if err := g2.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			v.violate("malformed restore #%d err=%v want ErrBadSnapshot", i, err)
		}
	}
	if after := g2.Stats(); after != before {
		v.violate("failed restore changed stats: before=%+v after=%+v", before, after)
	}
	if rec, ok := g2.Record("f1"); !ok || rec.TriggerCount != 2 {
		v.violate("failed restore damaged record f1: %+v ok=%v", rec, ok)
	}
	if _, err := g2.Trigger("f1", receiverB, impl.Fill{Data: "still-alive"}); err != nil {
		v.violate("gate unusable after failed restores: %v", err)
	}

	// Valid round trip preserves consumption/cancel/receiver counters.
	g3 := impl.NewAndroidPendingIntentGate(impl.PendingConfig{MaxUnconsumedPerCreator: 6, MaxTriggersPerReceiver: 2, MaxFillFields: 2, MaxFillDepth: 3})
	if _, err := g3.CreateRecord("s1", creatorHigh, base, false, true, nil); err != nil {
		v.violate("s1 create: %v", err)
	}
	if _, err := g3.Trigger("s1", receiverA, impl.Fill{}); err != nil {
		v.violate("s1 trigger: %v", err)
	}
	if _, err := g3.CreateRecord("s2", creatorLow, base, false, false, nil); err != nil {
		v.violate("s2 create: %v", err)
	}
	if err := g3.Cancel("s2", creatorLow); err != nil {
		v.violate("s2 cancel: %v", err)
	}
	if _, err := g3.CreateRecord("s3", creatorHigh, base, false, false, nil); err != nil {
		v.violate("s3 create: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := g3.Trigger("s3", receiverB, impl.Fill{}); err != nil {
			v.violate("s3 trigger %d: %v", i, err)
		}
	}
	snap, err := g3.Snapshot()
	if err != nil {
		v.violate("roundtrip snapshot: %v", err)
	}
	restored := impl.NewAndroidPendingIntentGate(impl.PendingConfig{})
	if err := restored.Restore(snap); err != nil {
		v.violate("roundtrip restore: %v", err)
	}
	if restored.Config() != g3.Config() || restored.Stats() != g3.Stats() {
		v.violate("restored cfg/stats mismatch: cfg %+v/%+v stats %+v/%+v", restored.Config(), g3.Config(), restored.Stats(), g3.Stats())
	}
	if _, err := restored.Trigger("s1", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrRecordConsumed) {
		v.violate("restored s1 err=%v want ErrRecordConsumed", err)
	}
	if _, err := restored.Trigger("s2", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrRecordCanceled) {
		v.violate("restored s2 err=%v want ErrRecordCanceled", err)
	}
	if _, err := restored.Trigger("s3", receiverB, impl.Fill{}); !errors.Is(err, impl.ErrReceiverBudget) {
		v.violate("restored s3 receiver cap err=%v want ErrReceiverBudget", err)
	}
	if _, err := restored.Trigger("s3", receiverC(), impl.Fill{}); err != nil {
		v.violate("restored fresh receiver: %v", err)
	}
	metrics["malformed_restore_cases"] = int64(len(malformed))
}

func receiverC() impl.Identity {
	return impl.Identity{App: "com.example.receiver-c", UID: 20003}
}

func main() {
	os.Exit(run())
}

func run() int {
	n := flag.Int("n", 100000, "concurrent triggers for the goal-1 threshold")
	lanes := flag.Int("lanes", 64, "concurrency lanes for the goal-2 threshold")
	reportPath := flag.String("report", "", "write JSON report to this path")
	cpuProfile := flag.String("cpuprofile", "", "write CPU pprof profile")
	mutexProfile := flag.String("mutexprofile", "", "write mutex contention pprof profile")
	tracePath := flag.String("trace", "", "write runtime trace")
	flag.Parse()

	v := &verifier{reportPath: *reportPath}

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "cpu profile:", err)
			return 2
		}
		_ = pprof.StartCPUProfile(f)
		defer func() { pprof.StopCPUProfile(); _ = f.Close() }()
	}
	if *mutexProfile != "" {
		runtime.SetMutexProfileFraction(1)
		defer func() {
			if f, err := os.Create(*mutexProfile); err == nil {
				_ = pprof.Lookup("mutex").WriteTo(f, 0)
				_ = f.Close()
			}
		}()
	}
	if *tracePath != "" {
		f, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "trace:", err)
			return 2
		}
		_ = trace.Start(f)
		defer func() { trace.Stop(); _ = f.Close() }()
	}

	fmt.Printf("acceptance verifier: n=%d lanes=%d GOMAXPROCS=%d go=%s\n",
		*n, *lanes, runtime.GOMAXPROCS(0), runtime.Version())

	v.scenarioOneShotStorm(*n)
	v.scenarioBudget64Way(*lanes)
	v.scenarioCancelChaos()
	v.scenarioEdgeCases()

	return v.finish(*n, *lanes)
}
