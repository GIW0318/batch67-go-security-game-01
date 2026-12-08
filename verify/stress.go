package main

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-dev-04"
)

// ladderFixture describes one stress ladder and the entities bound to it.
type ladderFixture struct {
	spec      impl.LadderSpec
	entityIDs []string
}

// RunStress hammers the arbiter from many goroutines with mixed Enter /
// Climb / Leave / clearance / snapshot / read operations while a dedicated
// ticker advances frames. It counts panics, monitors scalar invariants while
// running and performs a full cross-reference audit after quiescence.
func RunStress(workerCount, itersPerWorker int, duration time.Duration) *Report {
	rep := newReport("concurrent-online-stress")
	cfg := cfgAcceptance()
	a := impl.NewLadderClimbArbiter(cfg)

	fixtures := []ladderFixture{
		{spec: impl.LadderSpec{ID: "st-L0", CenterX: 0, BottomY: 0, TopY: 60, Quota: 1}},
		{spec: impl.LadderSpec{ID: "st-L1", CenterX: 100, BottomY: 0, TopY: 80, Quota: 2}},
		{spec: impl.LadderSpec{ID: "st-L2", CenterX: 200, BottomY: 5, TopY: 75, Quota: 2}},
		{spec: impl.LadderSpec{ID: "st-L3", CenterX: 300, BottomY: -10, TopY: 50, Quota: 1}},
	}
	allIDs := make([]string, 0, workerCount)
	idByWorker := make([]string, workerCount)
	for li, fx := range fixtures {
		if err := a.AddLadder(fx.spec); err != nil {
			rep.fail("stress-add-ladder", err.Error())
			return rep
		}
		_ = li
	}
	for w := 0; w < workerCount; w++ {
		fx := fixtures[w%len(fixtures)]
		id := fmt.Sprintf("w%03d", w)
		idByWorker[w] = id
		allIDs = append(allIDs, id)
		// Spawn exactly on the centre so direct entries are alignment-valid;
		// queueing/promotion paths still exercise snaps under contention.
		if err := a.AddEntity(id, fx.spec.CenterX, fx.spec.BottomY); err != nil {
			rep.fail("stress-add-entity-"+id, err.Error())
			return rep
		}
	}
	for _, fx := range fixtures {
		_ = fx
	}

	var ops int64
	var panics int64
	var monitorViolations int64
	var stopOnce sync.Once
	stop := make(chan struct{})
	var detailMu sync.Mutex

	safeOp := func(fn func()) {
		defer func() {
			if r := recover(); r != nil {
				atomic.AddInt64(&panics, 1)
				detailMu.Lock()
				rep.Details = append(rep.Details, fmt.Sprintf("panic: %v", r))
				detailMu.Unlock()
			}
		}()
		fn()
		atomic.AddInt64(&ops, 1)
	}

	rngs := make([]*deterministicRNG, workerCount)
	for w := 0; w < workerCount; w++ {
		rngs[w] = newDeterministicRNG(int64(99173) + int64(w)*7919)
	}

	doOp := func(worker int) {
		id := idByWorker[worker]
		fx := fixtures[worker%len(fixtures)]
		rng := rngs[worker]
		choice := int(rng.Uint32() % 100)
		switch {
		case choice < 22:
			_, _ = a.Enter(id, fx.spec.ID)
		case choice < 48:
			st, err := a.Entity(id)
			if err == nil && st.Phase == impl.PhaseClimbing {
				direction := 1
				if rng.Uint32()%4 == 0 {
					direction = -1
				}
				distance := 1 + int(rng.Uint32()%14)
				_, _ = a.Climb(id, direction, distance)
			}
		case choice < 60:
			velocities := []int{-10, -1, 0, 3, 9, 42}
			_, _ = a.Leave(id, velocities[rng.Uint32()%uint32(len(velocities))])
		case choice < 70:
			_, _ = a.SetExitClearance(fx.spec.ID, rng.Uint32()%2 == 0)
		case choice < 78:
			if _, err := a.Snapshot(); err != nil {
				atomic.AddInt64(&panics, 1)
			}
		case choice < 88:
			_, _ = a.Entity(id)
			_, _ = a.Ladder(fx.spec.ID)
			_, _ = a.Waiters(fx.spec.ID)
			_ = a.Stats()
		case choice < 95:
			// Snapshot/restore churn on a private arbiter would replace shared
			// state; instead exercise Restore against the shared blob by
			// restoring the latest snapshot taken under the lock-ish sequence.
			blob, err := a.Snapshot()
			if err == nil {
				_ = a.Restore(blob)
			}
		default:
			// Random frame-independent read of frame/config.
			_ = a.Frame()
			_ = a.Config()
		}
	}

	var backgroundWG sync.WaitGroup
	// Single monotonic frame ticker: only this goroutine calls AdvanceTo, so
	// frame regression can never occur from worker interleaving.
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		frame := 0
		for {
			select {
			case <-stop:
				return
			default:
			}
			frame++
			_ = a.AdvanceTo(frame)
		}
	}()

	// Live scalar invariant monitor (single-call consistent snapshots only).
	backgroundWG.Add(1)
	monitorDone := make(chan struct{})
	go func() {
		defer backgroundWG.Done()
		defer close(monitorDone)
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				for _, fx := range fixtures {
					ls, err := a.Ladder(fx.spec.ID)
					if err != nil {
						atomic.AddInt64(&monitorViolations, 1)
						continue
					}
					if ls.Quota > 2 || ls.Used > ls.Quota || ls.Used < 0 || ls.Waiters < 0 {
						atomic.AddInt64(&monitorViolations, 1)
					}
				}
				for _, id := range allIDs {
					st, err := a.Entity(id)
					if err != nil {
						atomic.AddInt64(&monitorViolations, 1)
						continue
					}
					if st.LadderID != "" && st.Height > 0 {
						if st.Progress < 0 || st.Progress > st.Height {
							atomic.AddInt64(&monitorViolations, 1)
						}
					}
				}
			}
		}
	}()

	goroutinesBefore := runtime.NumGoroutine()
	var workerWG sync.WaitGroup
	started := time.Now()
	if duration > 0 {
		deadline := time.Now().Add(duration)
		for w := 0; w < workerCount; w++ {
			workerWG.Add(1)
			go func(worker int) {
				defer workerWG.Done()
				for time.Now().Before(deadline) {
					safeOp(func() { doOp(worker) })
				}
			}(w)
		}
		workerWG.Wait()
	} else {
		for w := 0; w < workerCount; w++ {
			workerWG.Add(1)
			go func(worker int) {
				defer workerWG.Done()
				for i := 0; i < itersPerWorker; i++ {
					safeOp(func() { doOp(worker) })
				}
			}(w)
		}
		workerWG.Wait()
	}
	elapsed := time.Since(started)

	stopOnce.Do(func() { close(stop) })
	<-monitorDone
	backgroundWG.Wait()
	time.Sleep(200 * time.Millisecond)
	goroutinesAfter := runtime.NumGoroutine()

	// Full quiescent cross-reference audit through the public API.
	invariantErrs := checkInvariants(a, fixtures, allIDs)

	rep.metric("stress_workers", int64(workerCount))
	rep.metric("stress_ops", ops)
	rep.metric("stress_panics", panics)
	rep.metric("stress_live_invariant_violations", monitorViolations)
	rep.metric("stress_quiescent_invariant_errors", int64(len(invariantErrs)))
	rep.metric("stress_elapsed_ms", elapsed.Milliseconds())
	rep.metric("goroutines_before", int64(goroutinesBefore))
	rep.metric("goroutines_after", int64(goroutinesAfter))

	if panics != 0 {
		rep.fail("no-panic", fmt.Sprintf("%d panic(s) recovered", panics))
	} else {
		rep.pass("no-crash-under-concurrency", fmt.Sprintf("%d mixed ops across %d goroutines without panic", ops, workerCount))
	}
	if monitorViolations != 0 {
		rep.fail("live-invariants", fmt.Sprintf("%d scalar invariant violations during run", monitorViolations))
	} else {
		rep.pass("live-invariants-hold", "quota<=2, used<=quota and progress ranges held while concurrent ops ran")
	}
	if len(invariantErrs) > 0 {
		for _, e := range invariantErrs {
			rep.fail("quiescent-audit", e)
		}
	} else {
		rep.pass("quiescent-cross-reference-audit", "used counts, queue membership, phases and geometry all consistent")
	}
	if goroutinesAfter > goroutinesBefore+2 {
		rep.fail("goroutine-leak", fmt.Sprintf("goroutines %d -> %d (possible leak)", goroutinesBefore, goroutinesAfter))
	} else {
		rep.pass("no-goroutine-leak", fmt.Sprintf("goroutines %d -> %d after workers exited", goroutinesBefore, goroutinesAfter))
	}

	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	rep.metric("heap_alloc_bytes_at_end", int64(memBefore.HeapAlloc))
	return rep
}

// checkInvariants performs a black-box consistency audit using only the public
// API. It is intended to run while the arbiter is quiescent.
func checkInvariants(a *impl.LadderClimbArbiter, fixtures []ladderFixture, allIDs []string) []string {
	var errs []string
	attachedCount := map[string]int{}
	for _, id := range allIDs {
		st, err := a.Entity(id)
		if err != nil {
			errs = append(errs, fmt.Sprintf("entity %s unreadable: %v", id, err))
			continue
		}
		if st.LadderID != "" {
			ls, err := a.Ladder(st.LadderID)
			if err != nil {
				errs = append(errs, fmt.Sprintf("entity %s references missing ladder %s", id, st.LadderID))
				continue
			}
			if st.Phase == impl.PhaseClimbing || st.Phase == impl.PhaseTopWait || st.Phase == impl.PhaseMantle {
				attachedCount[st.LadderID]++
			}
			height := ls.TopY - ls.BottomY
			if st.Progress < 0 || st.Progress > height {
				errs = append(errs, fmt.Sprintf("entity %s progress %d outside [0,%d]", id, st.Progress, height))
			}
			if st.Phase != impl.PhaseWaiting && st.X != ls.CenterX {
				errs = append(errs, fmt.Sprintf("entity %s attached at X=%d, centre=%d", id, st.X, ls.CenterX))
			}
			if st.Phase == impl.PhaseClimbing || st.Phase == impl.PhaseTopWait || st.Phase == impl.PhaseMantle {
				wantY := ls.BottomY + st.Progress
				if st.Y != wantY {
					errs = append(errs, fmt.Sprintf("entity %s Y=%d want bottom+progress=%d", id, st.Y, wantY))
				}
			}
		}
		if st.Phase == impl.PhaseWaiting && st.LadderID == "" {
			errs = append(errs, fmt.Sprintf("entity %s waiting without ladder", id))
		}
	}
	for _, fx := range fixtures {
		ls, err := a.Ladder(fx.spec.ID)
		if err != nil {
			errs = append(errs, fmt.Sprintf("ladder %s unreadable: %v", fx.spec.ID, err))
			continue
		}
		if ls.Quota > 2 {
			errs = append(errs, fmt.Sprintf("ladder %s quota %d exceeds hard cap 2", fx.spec.ID, ls.Quota))
		}
		if ls.Used != attachedCount[fx.spec.ID] {
			errs = append(errs, fmt.Sprintf("ladder %s Used=%d but %d attached climbers", fx.spec.ID, ls.Used, attachedCount[fx.spec.ID]))
		}
		ws, err := a.Waiters(fx.spec.ID)
		if err != nil {
			errs = append(errs, fmt.Sprintf("waiters %s unreadable: %v", fx.spec.ID, err))
			continue
		}
		if len(ws) != ls.Waiters {
			errs = append(errs, fmt.Sprintf("ladder %s Waiters=%d but queue len=%d", fx.spec.ID, ls.Waiters, len(ws)))
		}
		seen := map[string]bool{}
		for _, id := range ws {
			if seen[id] {
				errs = append(errs, fmt.Sprintf("ladder %s queue has duplicate %s", fx.spec.ID, id))
			}
			seen[id] = true
			st, err := a.Entity(id)
			if err != nil {
				errs = append(errs, fmt.Sprintf("queued entity %s unreadable: %v", id, err))
				continue
			}
			if st.Phase != impl.PhaseWaiting || st.LadderID != fx.spec.ID {
				errs = append(errs, fmt.Sprintf("queue entry %s is %s on %q", id, st.Phase, st.LadderID))
			}
		}
	}
	return errs
}
