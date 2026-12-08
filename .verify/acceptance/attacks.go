package main

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	impl "gsb/batch67-go-safety-auth-04"
)

func classifyError(err error) string {
	switch {
	case err == nil:
		return "accepted"
	case errors.Is(err, impl.ErrCounterMismatch):
		return "counter"
	case errors.Is(err, impl.ErrSessionTerminated):
		return "terminated"
	case errors.Is(err, impl.ErrIntegrity):
		return "integrity"
	case errors.Is(err, impl.ErrAPDUBudget):
		return "budget"
	case errors.Is(err, impl.ErrChainTooLong):
		return "chain"
	case errors.Is(err, impl.ErrSessionExpired):
		return "expired"
	case errors.Is(err, impl.ErrDocumentBlocked):
		return "blocked"
	case errors.Is(err, impl.ErrPasswordMismatch):
		return "password"
	default:
		return "other"
	}
}

func runAttacks() {
	runReplayCorpus()
	runOrderCorpus()
	runCrossSessionCorpus()
	runAttemptAndPowerCycleCorpus()
}

func runReplayCorpus() {
	const rounds = 120
	var probes, accepted, counterRejections, terminatedRejections int64

	for round := 0; round < rounds; round++ {
		d := newChannel(4, 64, 64, 30)
		session, err := openSession(d)
		if err != nil {
			addScenario("target1/replay-zero-accept", false, "open failed: "+err.Error(), nil)
			return
		}
		frame, err := d.SealMessage(session.ID, []byte("READ EF.COM "))
		if err != nil {
			addScenario("target1/replay-zero-accept", false, "seal failed: "+err.Error(), nil)
			return
		}
		if _, err := d.OpenMessage(session.ID, frame); err != nil {
			addScenario("target1/replay-zero-accept", false, "first legitimate open failed: "+err.Error(), nil)
			return
		}
		for replay := 0; replay < 5; replay++ {
			probes++
			_, err := d.OpenMessage(session.ID, frame)
			switch classifyError(err) {
			case "accepted":
				accepted++
			case "counter":
				counterRejections++
			case "terminated":
				terminatedRejections++
			default:
				recordFirstError("replay round=%d probe=%d: %v", round, replay, err)
			}
		}
	}

	report.Targets["replayAccepts"] = accepted
	report.Targets["replayProbeCalls"] = probes
	pass := accepted == 0
	addScenario("target1/replay-zero-accept", pass,
		fmt.Sprintf("verbatim replays: probes=%d accepted=%d over %d sessions (counter=%d terminated=%d)", probes, accepted, rounds, counterRejections, terminatedRejections),
		map[string]any{"probes": probes, "accepted": accepted, "sessions": rounds, "counterRejections": counterRejections, "terminatedRejections": terminatedRejections})
}

func runOrderCorpus() {
	const rounds = 120
	var probes, accepted, counterRejections, terminatedRejections int64

	for round := 0; round < rounds; round++ {
		d := newChannel(4, 64, 64, 30)
		session, err := openSession(d)
		if err != nil {
			addScenario("target1/out-of-order-zero-accept", false, "open failed: "+err.Error(), nil)
			return
		}
		frames := make([][]byte, 4)
		for i := range frames {
			frames[i], err = d.SealMessage(session.ID, []byte(fmt.Sprintf("order-frame-%d", i)))
			if err != nil {
				addScenario("target1/out-of-order-zero-accept", false, "seal failed: "+err.Error(), nil)
				return
			}
		}
		for _, index := range []int{2, 0, 1, 3} {
			probes++
			_, err := d.OpenMessage(session.ID, frames[index])
			switch classifyError(err) {
			case "accepted":
				accepted++
			case "counter":
				counterRejections++
			case "terminated":
				terminatedRejections++
			default:
				recordFirstError("scrambled round=%d index=%d: %v", round, index, err)
			}
		}
	}

	for round := 0; round < rounds; round++ {
		d := newChannel(4, 64, 64, 30)
		session, err := openSession(d)
		if err != nil {
			addScenario("target1/out-of-order-zero-accept", false, "gap open failed: "+err.Error(), nil)
			return
		}
		frame0, err := d.SealMessage(session.ID, []byte("gap-0"))
		if err != nil {
			addScenario("target1/out-of-order-zero-accept", false, "seal0 failed: "+err.Error(), nil)
			return
		}
		frame1, err := d.SealMessage(session.ID, []byte("gap-1"))
		if err != nil {
			addScenario("target1/out-of-order-zero-accept", false, "seal1 failed: "+err.Error(), nil)
			return
		}
		frame2, err := d.SealMessage(session.ID, []byte("gap-2"))
		if err != nil {
			addScenario("target1/out-of-order-zero-accept", false, "seal2 failed: "+err.Error(), nil)
			return
		}
		if _, err := d.OpenMessage(session.ID, frame0); err != nil {
			addScenario("target1/out-of-order-zero-accept", false, "ordered open0 failed: "+err.Error(), nil)
			return
		}
		_ = frame1
		probes++
		_, err = d.OpenMessage(session.ID, frame2)
		switch classifyError(err) {
		case "accepted":
			accepted++
		case "counter":
			counterRejections++
		case "terminated":
			terminatedRejections++
		default:
			recordFirstError("gap round=%d: %v", round, err)
		}
	}

	report.Targets["orderAccepts"] = accepted
	report.Targets["orderProbeCalls"] = probes
	addScenario("target1/out-of-order-zero-accept", accepted == 0,
		fmt.Sprintf("scrambled/gap opens: probes=%d accepted=%d expectedRejections=%d (counter=%d terminated=%d)", probes, accepted, counterRejections+terminatedRejections, counterRejections, terminatedRejections),
		map[string]any{"probes": probes, "accepted": accepted, "counterRejections": counterRejections, "terminatedRejections": terminatedRejections})
}

func runCrossSessionCorpus() {
	const rounds = 60
	var probes, accepted, integrityRejections, terminatedRejections int64

	for round := 0; round < rounds; round++ {
		documentA := newChannel(4, 64, 64, 30)
		sessionA, err := openSession(documentA)
		if err != nil {
			addScenario("target1/cross-session-zero-accept", false, "open A failed: "+err.Error(), nil)
			return
		}
		documentB := newChannel(4, 64, 64, 30)
		sessionB, err := openSession(documentB)
		if err != nil {
			addScenario("target1/cross-session-zero-accept", false, "open B failed: "+err.Error(), nil)
			return
		}
		frame, err := documentA.SealMessage(sessionA.ID, []byte("cross-session-record"))
		if err != nil {
			addScenario("target1/cross-session-zero-accept", false, "seal A failed: "+err.Error(), nil)
			return
		}
		probes++
		_, err = documentB.OpenMessage(sessionB.ID, frame)
		switch classifyError(err) {
		case "accepted":
			accepted++
		case "integrity":
			integrityRejections++
		case "terminated":
			terminatedRejections++
		default:
			recordFirstError("cross session round=%d: %v", round, err)
		}
	}

	report.Targets["crossSessionAccepts"] = accepted
	report.Targets["crossSessionCalls"] = probes
	addScenario("target1/cross-session-zero-accept", accepted == 0,
		fmt.Sprintf("cross-session frame injections: probes=%d accepted=%d integrity=%d terminated=%d", probes, accepted, integrityRejections, terminatedRejections),
		map[string]any{"probes": probes, "accepted": accepted, "integrityRejections": integrityRejections, "terminatedRejections": terminatedRejections})
}

func runAttemptAndPowerCycleCorpus() {
	d := newChannel(4, 64, 64, 30)
	if err := d.SelectApplication("eMRTD"); err != nil {
		addScenario("target1/attempt-exhausted-zero-release", false, err.Error(), nil)
		return
	}
	for i := 0; i < 4; i++ {
		_, err := d.StartPace("generic", "wrong-password")
		if !errors.Is(err, impl.ErrPasswordMismatch) {
			addScenario("target1/attempt-exhausted-zero-release", false, fmt.Sprintf("wrong attempt %d: %v", i+1, err), nil)
			return
		}
	}
	if !d.Blocked() || d.Attempts() != 0 {
		addScenario("target1/attempt-exhausted-zero-release", false, fmt.Sprintf("blocked=%v attempts=%d", d.Blocked(), d.Attempts()), nil)
		return
	}

	var probes, releases int64
	for i := 0; i < 1200; i++ {
		probes++
		session, err := d.StartPace("generic", documentPassword)
		if err == nil {
			releases++
			_ = d.Terminate(session.ID)
		}
	}

	power := newChannel(4, 64, 64, 30)
	if err := power.SelectApplication("eMRTD"); err != nil {
		addScenario("target1/power-cycle-counter-persists", false, err.Error(), nil)
		return
	}
	for i := 0; i < 2; i++ {
		if _, err := power.StartPace("generic", "bad-power-password"); !errors.Is(err, impl.ErrPasswordMismatch) {
			addScenario("target1/power-cycle-counter-persists", false, fmt.Sprintf("initial wrong %d: %v", i, err), nil)
			return
		}
	}
	snapshot, err := power.Snapshot()
	if err != nil {
		addScenario("target1/power-cycle-counter-persists", false, "snapshot failed: "+err.Error(), nil)
		return
	}
	restored := newChannel(4, 64, 64, 30)
	if err := restored.Restore(snapshot); err != nil {
		addScenario("target1/power-cycle-counter-persists", false, "restore first cycle failed: "+err.Error(), nil)
		return
	}
	if restored.Attempts() != 2 || restored.Blocked() {
		addScenario("target1/power-cycle-counter-persists", false, fmt.Sprintf("after first restore attempts=%d blocked=%v", restored.Attempts(), restored.Blocked()), nil)
		return
	}
	for i := 0; i < 2; i++ {
		if _, err := restored.StartPace("generic", "bad-power-password"); !errors.Is(err, impl.ErrPasswordMismatch) {
			addScenario("target1/power-cycle-counter-persists", false, fmt.Sprintf("post-restore wrong %d: %v", i, err), nil)
			return
		}
	}
	if restored.Attempts() != 0 || !restored.Blocked() {
		addScenario("target1/power-cycle-counter-persists", false, "exhaustion after restore not persisted", nil)
		return
	}

	var cycleProbes, cycleReleases int64
	current := restored
	for cycle := 1; cycle <= 3; cycle++ {
		powerSnapshot, err := current.Snapshot()
		if err != nil {
			addScenario("target1/power-cycle-counter-persists", false, fmt.Sprintf("cycle %d snapshot: %v", cycle, err), nil)
			return
		}
		next := newChannel(4, 64, 64, 30)
		if err := next.Restore(powerSnapshot); err != nil {
			addScenario("target1/power-cycle-counter-persists", false, fmt.Sprintf("cycle %d restore: %v", cycle, err), nil)
			return
		}
		if next.Attempts() != 0 || !next.Blocked() {
			addScenario("target1/power-cycle-counter-persists", false, fmt.Sprintf("cycle %d reset counter attempts=%d blocked=%v", cycle, next.Attempts(), next.Blocked()), nil)
			return
		}
		for probe := 0; probe < 20; probe++ {
			cycleProbes++
			if _, err := next.StartPace("generic", documentPassword); err == nil {
				cycleReleases++
			} else if !errors.Is(err, impl.ErrDocumentBlocked) {
				recordFirstError("power cycle %d probe %d: %v", cycle, probe, err)
			}
		}
		current = next
	}

	totalReleases := releases + cycleReleases
	totalProbes := probes + cycleProbes
	report.Targets["blockedReleases"] = totalReleases
	report.Targets["blockedProbeCalls"] = totalProbes
	pass := totalReleases == 0
	addScenario("target1/attempt-exhausted-zero-release", pass,
		fmt.Sprintf("post-exhaustion StartPace probes=%d releases=%d", probes, releases),
		map[string]any{"probes": probes, "releases": releases})
	addScenario("target1/power-cycle-counter-persists", pass,
		fmt.Sprintf("3 blocked power cycles preserved attempts=0/blocked=true; cycle probes=%d releases=%d", cycleProbes, cycleReleases),
		map[string]any{"cycles": 3, "cycleProbes": cycleProbes, "cycleReleases": cycleReleases, "restoredAttempts": 0, "restoredBlocked": true})
}

func runConcurrentAttacks(workers, cyclesPerWorker int) {
	d := newChannel(8, 64, 64, 30)
	if err := d.SelectApplication("eMRTD"); err != nil {
		addScenario("concurrency/attack-interleaving", false, err.Error(), nil)
		return
	}
	var wg sync.WaitGroup
	var accepts, unexpected, panics int64
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
					recordFirstError("attack worker %d panic: %v", worker, recovered)
				}
			}()
			for cycle := 0; cycle < cyclesPerWorker; cycle++ {
				session, err := openSession(d)
				if err != nil {
					atomic.AddInt64(&unexpected, 1)
					recordFirstError("concurrent attack open worker=%d cycle=%d: %v", worker, cycle, err)
					return
				}
				if cycle%2 == 0 {
					frame, err := d.SealMessage(session.ID, []byte("concurrent-replay"))
					if err != nil {
						atomic.AddInt64(&unexpected, 1)
						return
					}
					if _, err := d.OpenMessage(session.ID, frame); err != nil {
						atomic.AddInt64(&unexpected, 1)
						return
					}
					_, err = d.OpenMessage(session.ID, frame)
					if err == nil {
						atomic.AddInt64(&accepts, 1)
					} else if !errors.Is(err, impl.ErrCounterMismatch) {
						atomic.AddInt64(&unexpected, 1)
						recordFirstError("concurrent replay worker=%d: %v", worker, err)
					}
				} else {
					frames := make([][]byte, 3)
					for i := range frames {
						frames[i], err = d.SealMessage(session.ID, []byte(fmt.Sprintf("concurrent-order-%d-%d", worker, i)))
						if err != nil {
							atomic.AddInt64(&unexpected, 1)
							return
						}
					}
					_, err = d.OpenMessage(session.ID, frames[2])
					if err == nil {
						atomic.AddInt64(&accepts, 1)
					} else if !errors.Is(err, impl.ErrCounterMismatch) {
						atomic.AddInt64(&unexpected, 1)
						recordFirstError("concurrent order worker=%d: %v", worker, err)
					}
				}
			}
		}(worker)
	}
	wg.Wait()
	probes := int64(workers*cyclesPerWorker) * 2
	pass := accepts == 0 && unexpected == 0 && panics == 0
	addScenario("concurrency/attack-interleaving", pass,
		fmt.Sprintf("workers=%d cycles=%d attack sessions=%d probes~=%d accepts=%d unexpected=%d panics=%d", workers, cyclesPerWorker, workers*cyclesPerWorker, probes, accepts, unexpected, panics),
		map[string]any{"workers": workers, "cyclesPerWorker": cyclesPerWorker, "accepts": accepts, "unexpectedErrors": unexpected, "panics": panics, "firstErrors": firstErrorDetails()})
}
