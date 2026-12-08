package main

import (
	"fmt"
	"sync"
	"sync/atomic"

	impl "gsb/batch67-go-game-dev-04"
)

// RunQuotaContention fires many goroutines at the same ladder at the same
// instant to prove quota adjudication, wait-order uniqueness and synchronous
// refill under real concurrency.
func RunQuotaContention() *Report {
	rep := newReport("quota-entry-contention")
	a := impl.NewLadderClimbArbiter(cfgAcceptance())
	const ladderID = "Q"
	if err := a.AddLadder(impl.LadderSpec{ID: ladderID, CenterX: 0, BottomY: 0, TopY: 40, Quota: 1}); err != nil {
		rep.fail("setup", err.Error())
		return rep
	}

	const n = 64
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		ids[i] = fmt.Sprintf("e%02d", i)
		if err := a.AddEntity(ids[i], 0, 0); err != nil {
			rep.fail("add-"+ids[i], err.Error())
			return rep
		}
	}

	var claims, queues, rejected int64
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(entityID string) {
			defer wg.Done()
			<-start
			st, err := a.Enter(entityID, ladderID)
			switch {
			case err == nil && st.Phase == impl.PhaseClimbing:
				atomic.AddInt64(&claims, 1)
			case err == nil && st.Phase == impl.PhaseWaiting:
				atomic.AddInt64(&queues, 1)
			default:
				atomic.AddInt64(&rejected, 1)
			}
		}(id)
	}
	close(start)
	wg.Wait()

	ls, _ := a.Ladder(ladderID)
	ws, _ := a.Waiters(ladderID)
	rep.metric("contention_claims", claims)
	rep.metric("contention_queued", queues)
	rep.metric("contention_rejected", rejected)
	if claims != 1 || queues != int64(n-1) || rejected != 0 {
		rep.fail("race-adjudication", fmt.Sprintf("claims=%d queues=%d rejected=%d want 1/%d/0", claims, queues, rejected, n-1))
	} else {
		rep.pass("simultaneous-entry-adjudicated", "64 concurrent entries produced exactly 1 claim and 63 queued, no errors")
	}
	if ls.Used != 1 || ls.Quota != 1 || len(ws) != n-1 {
		rep.fail("contention-ladder-state", fmt.Sprintf("ladder=%+v queue=%d", ls, len(ws)))
	}

	orders := map[int]bool{}
	duplicateOrder := false
	for _, id := range ws {
		st, err := a.Entity(id)
		if err != nil {
			rep.fail("contention-entity-"+id, err.Error())
			continue
		}
		if orders[st.WaitOrder] {
			duplicateOrder = true
		}
		orders[st.WaitOrder] = true
		if st.X != 0 {
			rep.fail("queued-snap-"+id, fmt.Sprintf("waiting entity X=%d want untouched centre-spawn 0", st.X))
		}
	}
	if duplicateOrder || len(orders) != n-1 {
		rep.fail("wait-order-unique", fmt.Sprintf("unique orders=%d want %d, dup=%v", len(orders), n-1, duplicateOrder))
	} else {
		rep.pass("wait-orders-unique-and-ordered", "all 63 waiters received distinct arrival orders")
	}

	// Drain the ladder: every Leave frees one slot and promotes one waiter in
	// the same call.
	drains := 0
	for {
		var claimant string
		for _, id := range ids {
			st, err := a.Entity(id)
			if err == nil && st.Phase == impl.PhaseClimbing && st.LadderID == ladderID {
				claimant = id
				break
			}
		}
		if claimant == "" {
			break
		}
		if _, err := a.Leave(claimant, 0); err != nil {
			rep.fail("drain-leave-"+claimant, err.Error())
			return rep
		}
		drains++
	}
	ls, _ = a.Ladder(ladderID)
	ws, _ = a.Waiters(ladderID)
	stats := a.Stats()
	rep.metric("contention_drains", int64(drains))
	rep.metric("contention_promotions", int64(stats.Promotions))
	if ls.Used != 0 || len(ws) != 0 {
		rep.fail("drain-state", fmt.Sprintf("after drain used=%d waiters=%d", ls.Used, len(ws)))
	}
	if stats.Promotions != n-1 || stats.Entries != n || stats.Queued != n-1 || stats.Leaves != n {
		rep.fail("contention-stats", fmt.Sprintf("stats=%+v want Entries=%d Queued=%d Promotions=%d Leaves=%d", stats, n, n-1, n-1, n))
	} else {
		rep.pass("contention-drain-and-counters", fmt.Sprintf("drained %d occupants; Promotions=%d, Entries=%d, Leaves=%d", drains, stats.Promotions, stats.Entries, stats.Leaves))
	}

	// Same entity entered concurrently by many goroutines: exactly one wins.
	a2 := impl.NewLadderClimbArbiter(cfgAcceptance())
	_ = a2.AddLadder(impl.LadderSpec{ID: "S", CenterX: 5, BottomY: 0, TopY: 10, Quota: 1})
	_ = a2.AddEntity("same", 5, 0)
	const m = 32
	var okCount, busyCount int64
	start2 := make(chan struct{})
	var wg2 sync.WaitGroup
	for i := 0; i < m; i++ {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			<-start2
			_, err := a2.Enter("same", "S")
			if err == nil {
				atomic.AddInt64(&okCount, 1)
			} else if isErr(err, impl.ErrAlreadyClimbing) {
				atomic.AddInt64(&busyCount, 1)
			}
		}()
	}
	close(start2)
	wg2.Wait()
	if okCount != 1 || busyCount != int64(m-1) {
		rep.fail("same-entity-contention", fmt.Sprintf("ok=%d alreadyClimbing=%d want 1/%d", okCount, busyCount, m-1))
	} else if used, _ := a2.QuotaUsed("S"); used != 1 {
		rep.fail("same-entity-quota", fmt.Sprintf("used=%d want 1", used))
	} else {
		rep.pass("same-entity-concurrent-enter", "32 concurrent Enter calls on one entity: exactly one claim, rest ErrAlreadyClimbing")
	}
	return rep
}
