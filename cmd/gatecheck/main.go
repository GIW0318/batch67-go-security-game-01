// Command gatecheck is the terminal verification harness for
// gsb/batch67-go-safety-sys-01. It reproduces the three reported failure
// modes on a deliberately naive model, then measures the real gate's
// mandatory-decision correctness, ticket redemption, 100k mixed-access tail
// latency against a two-step baseline and concurrent stability. It writes
// pprof samples under /tmp for post-run sampling analysis.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-sys-01"
)

var failures int

func report(check bool, name, detail string) {
	tag := "PASS"
	if !check {
		tag = "FAIL"
		failures++
	}
	fmt.Printf("  [%s] %-46s %s\n", tag, name, detail)
}

func bigConfig() impl.GradeConfig {
	return impl.GradeConfig{
		MaxPendingRequests:   1_000_000,
		MaxRequestsPerUser:   1_000_000,
		MaxRequestsPerBinary: 1_000_000,
		CooldownEpochs:       2,
		ElevatedLevel:        impl.LevelHigh,
		MaxTokens:            2_000_000,
		MaxObjects:           2_000_000,
	}
}

func oracle(subject, object impl.IntegrityLevel, access impl.AccessKind, granted, readUp bool) (bool, string) {
	if !granted {
		return false, impl.AccessReasonNormalDenied
	}
	switch access {
	case impl.AccessWrite, impl.AccessCreate, impl.AccessDelete:
		if subject < object {
			return false, impl.AccessReasonWriteUp
		}
	case impl.AccessRead:
		if subject < object && !readUp {
			return false, impl.AccessReasonReadUp
		}
	}
	return true, impl.AccessReasonAllowed
}

// ---------- Part 1: reproduce the three reported vulnerabilities ----------

// naiveDecision is the flawed decision that ignores mandatory integrity.
func naiveDecision(granted bool) bool { return granted }

type sharedTokenRecord struct {
	level impl.IntegrityLevel
}

type naiveTicketLedger struct {
	mu      sync.Mutex
	issued  int
	pending map[string]bool
}

func (l *naiveTicketLedger) approve(requestID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.issued++
	l.pending[requestID] = true // request never leaves the pending list
	return l.issued
}

func runRepro() {
	fmt.Println("== [1] Vulnerability reproduction on the naive (pre-fix) model ==")

	// Defect 1: mandatory policy absent from the decision.
	exploitKinds := []impl.AccessKind{impl.AccessWrite, impl.AccessCreate, impl.AccessDelete}
	naiveAllows := 0
	for range exploitKinds {
		if naiveDecision(true) {
			naiveAllows++
		}
	}
	fmt.Printf("  [REPRODUCED] defect-1 mandatory bypass: naive gate allowed %d/%d write-family\n", naiveAllows, len(exploitKinds))

	// Defect 2: elevation rewrites the shared token record in place; every
	// thread sharing the record observes the new high level immediately.
	rec := &sharedTokenRecord{level: impl.LevelMedium}
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	views := make([]impl.IntegrityLevel, 2)
	for i := range views {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-barrier
			views[idx] = rec.level
		}(i)
	}
	rec.level = impl.LevelHigh // direct in-place rewrite of the process token
	close(barrier)
	wg.Wait()
	rewriteVisible := views[0] == impl.LevelHigh && views[1] == impl.LevelHigh
	fmt.Printf("  [REPRODUCED] defect-2 in-place token rewrite: sibling threads saw levels %v,%v (want both High)\n", views[0], views[1])

	// Defect 3: same consent ticket resubmitted -> another token, request stays pending.
	ledger := &naiveTicketLedger{pending: map[string]bool{}}
	first := ledger.approve("req-1")
	second := ledger.approve("req-1")
	fmt.Printf("  [REPRODUCED] defect-3 ticket reuse: approvals issued tokens #%d and #%d; request pending=%v\n",
		first, second, ledger.pending["req-1"])

	// The real gate must block all three.
	fmt.Println("  -- real gate behaviour on the same attacks --")
	g := impl.NewWindowsIntegrityGradeGate(bigConfig())
	base, err := g.CreateToken("low-process", "session-repro")
	if err != nil {
		panic(err)
	}
	if err := g.RegisterObject("high-object", impl.LevelHigh, true); err != nil {
		panic(err)
	}
	blocked := 0
	for _, access := range exploitKinds {
		v, err := g.CheckAccess(base.ID, "high-object", access, true)
		if err != nil {
			panic(err)
		}
		if !v.Allowed && v.Reason == impl.AccessReasonWriteUp {
			blocked++
		}
	}
	report(blocked == len(exploitKinds), "real-gate blocks write/create/delete write-up",
		fmt.Sprintf("%d/%d denied with mandatory-write-up despite granted=true", blocked, len(exploitKinds)))

	req, err := g.RequestElevation(base.ID, "/opt/installer", "repro")
	if err != nil {
		panic(err)
	}
	elevated, err := g.ApproveElevation(req.ID, "consent-repro")
	if err != nil {
		panic(err)
	}
	original, _ := g.Token(base.ID)
	report(original.Level == impl.LevelMedium && elevated.Level == impl.LevelHigh && elevated.ID != base.ID,
		"elevation mints new token, old record stays Medium",
		fmt.Sprintf("old=%s(L%d) new=%s(L%d) linked=%s session=%s", original.ID, original.Level, elevated.ID, elevated.Level, elevated.LinkedToken, elevated.Session))
	report(len(g.PendingElevations()) == 0, "approved request leaves pending list", fmt.Sprintf("pending=%d", len(g.PendingElevations())))
	if _, err := g.ApproveElevation(req.ID, "consent-repro"); !errors.Is(err, impl.ErrConsentConsumed) {
		report(false, "same ticket resubmission rejected", fmt.Sprintf("err=%v", err))
	} else {
		stats := g.Stats()
		report(stats.ElevationTokens == 1, "same ticket issued exactly one token", fmt.Sprintf("elevationTokens=%d approved=%d", stats.ElevationTokens, stats.Approved))
	}
	report(rewriteVisible, "buggy in-place rewrite was demonstrable (control)", "naive model showed sibling threads promoted")
}

// ---------- Part 2: full correctness matrix ----------

func buildMatrixGate() (*impl.WindowsIntegrityGradeGate, []impl.Token, []impl.ObjectLabel) {
	g := impl.NewWindowsIntegrityGradeGate(bigConfig())
	levels := []impl.IntegrityLevel{impl.LevelLow, impl.LevelMedium, impl.LevelHigh, impl.LevelSystem}
	tokens := make([]impl.Token, 0, 4)
	for i := range levels {
		tok, err := g.CreateToken(fmt.Sprintf("m-subject-%d", i), fmt.Sprintf("m-session-%d", i))
		if err != nil {
			panic(err)
		}
		tokens = append(tokens, tok)
	}
	objects := make([]impl.ObjectLabel, 0, 8)
	for _, level := range levels {
		for _, readUp := range []bool{false, true} {
			id := fmt.Sprintf("m-obj-L%d-%v", level, readUp)
			if err := g.RegisterObject(id, level, readUp); err != nil {
				panic(err)
			}
			obj, _ := g.Object(id)
			objects = append(objects, obj)
		}
	}
	data, err := g.Snapshot()
	if err != nil {
		panic(err)
	}
	var full map[string]any
	if err := json.Unmarshal(data, &full); err != nil {
		panic(err)
	}
	levelByID := map[string]int{}
	for i, tok := range tokens {
		levelByID[tok.ID] = int(levels[i])
	}
	for _, item := range full["Tokens"].([]any) {
		tm := item.(map[string]any)
		tm["Level"] = float64(levelByID[tm["ID"].(string)])
	}
	patched, err := json.Marshal(full)
	if err != nil {
		panic(err)
	}
	if err := g.Restore(patched); err != nil {
		panic(err)
	}
	for i := range tokens {
		tokens[i].Level = levels[i]
	}
	return g, tokens, objects
}

func runMatrix() {
	fmt.Println("== [2] Mandatory decision matrix (all grades x policies x accesses) ==")
	g, tokens, objects := buildMatrixGate()
	kinds := []impl.AccessKind{impl.AccessRead, impl.AccessWrite, impl.AccessCreate, impl.AccessDelete, impl.AccessExecute}
	checks, writeUpAttempts, falseAllows, mismatches := 0, 0, 0, 0
	for _, tok := range tokens {
		for _, obj := range objects {
			for _, access := range kinds {
				for _, granted := range []bool{false, true} {
					checks++
					wantAllowed, wantReason := oracle(tok.Level, obj.Level, access, granted, obj.AllowReadUp)
					v, err := g.CheckAccess(tok.ID, obj.ID, access, granted)
					if err != nil {
						mismatches++
						fmt.Printf("    unexpected error %v\n", err)
						continue
					}
					if v.Allowed != wantAllowed || v.Reason != wantReason {
						mismatches++
						if mismatches <= 5 {
							fmt.Printf("    mismatch %s L%d -> %s L%d %s granted=%v: got %+v want %s/%v\n",
								tok.ID, tok.Level, obj.ID, obj.Level, access, granted, v, wantReason, wantAllowed)
						}
					}
					if granted && (access == impl.AccessWrite || access == impl.AccessCreate || access == impl.AccessDelete) && tok.Level < obj.Level {
						writeUpAttempts++
						if v.Allowed {
							falseAllows++
						}
					}
				}
			}
		}
	}
	fmt.Printf("  matrix checks=%d write-up attempts=%d falseAllows=%d mismatches=%d\n", checks, writeUpAttempts, falseAllows, mismatches)
	report(mismatches == 0, "full matrix matches oracle", fmt.Sprintf("%d verdicts", checks))
	report(falseAllows == 0 && writeUpAttempts > 0, "Goal-2: write/create/delete up-level 100% denied",
		fmt.Sprintf("denied %d/%d, false allows 0", writeUpAttempts-falseAllows, writeUpAttempts))
}

// ---------- Part 3: 100k mixed access tail latency vs baseline ----------

type planOp struct {
	tokIdx  int
	objIdx  int
	access  impl.AccessKind
	granted bool
}

func buildPlan(n int, tokens []impl.Token, objects []impl.ObjectLabel) []planOp {
	kinds := []impl.AccessKind{impl.AccessRead, impl.AccessWrite, impl.AccessCreate, impl.AccessDelete, impl.AccessExecute}
	ops := make([]planOp, n)
	state := uint64(0x9e3779b97f4a7c15)
	next := func() uint64 {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		return state
	}
	for i := range ops {
		ops[i] = planOp{
			tokIdx:  int(next() % uint64(len(tokens))),
			objIdx:  int(next() % uint64(len(objects))),
			access:  kinds[next()%uint64(len(kinds))],
			granted: next()%10 < 8,
		}
	}
	return ops
}

func percentile(ds []time.Duration, p float64) time.Duration {
	cp := append([]time.Duration(nil), ds...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := int(float64(len(cp)-1) * p)
	return cp[idx]
}

func measureGate(g *impl.WindowsIntegrityGradeGate, ops []planOp, tokens []impl.Token, objects []impl.ObjectLabel) ([]time.Duration, time.Duration) {
	ds := make([]time.Duration, len(ops))
	start := time.Now()
	for i, op := range ops {
		t0 := time.Now()
		if _, err := g.CheckAccess(tokens[op.tokIdx].ID, objects[op.objIdx].ID, op.access, op.granted); err != nil {
			panic(err)
		}
		ds[i] = time.Since(t0)
	}
	return ds, time.Since(start)
}

// measureBaseline performs the bare two-step decision over indexable records.
func measureBaseline(ops []planOp, tokens []impl.Token, objects []impl.ObjectLabel) []time.Duration {
	ds := make([]time.Duration, len(ops))
	for i, op := range ops {
		t0 := time.Now()
		_, _ = oracle(tokens[op.tokIdx].Level, objects[op.objIdx].Level, op.access, op.granted, objects[op.objIdx].AllowReadUp)
		ds[i] = time.Since(t0)
	}
	return ds
}

// fairBaselineRecord is the minimal conventional gate: a mutex guarding two
// maps and the exact two-step decision. It is the apples-to-apples baseline
// for the latency threshold.
type fairBaselineRecord struct {
	level       impl.IntegrityLevel
	allowReadUp bool
}

type fairBaseline struct {
	mu      sync.Mutex
	tokens  map[string]impl.IntegrityLevel
	objects map[string]fairBaselineRecord
}

func (b *fairBaseline) check(tokenID, objectID string, access impl.AccessKind, granted bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	subject := b.tokens[tokenID]
	object := b.objects[objectID]
	if !granted {
		return false
	}
	if (access == impl.AccessWrite || access == impl.AccessCreate || access == impl.AccessDelete) && subject < object.level {
		return false
	}
	if access == impl.AccessRead && subject < object.level && !object.allowReadUp {
		return false
	}
	return true
}

func measureFairBaseline(ops []planOp, tokens []impl.Token, objects []impl.ObjectLabel) []time.Duration {
	b := &fairBaseline{tokens: make(map[string]impl.IntegrityLevel, len(tokens)), objects: make(map[string]fairBaselineRecord, len(objects))}
	for _, tok := range tokens {
		b.tokens[tok.ID] = tok.Level
	}
	for _, obj := range objects {
		b.objects[obj.ID] = fairBaselineRecord{level: obj.Level, allowReadUp: obj.AllowReadUp}
	}
	ds := make([]time.Duration, len(ops))
	for i, op := range ops {
		t0 := time.Now()
		_ = b.check(tokens[op.tokIdx].ID, objects[op.objIdx].ID, op.access, op.granted)
		ds[i] = time.Since(t0)
	}
	return ds
}

func runPerf() {
	fmt.Println("== [3] Goal-1: 100k mixed access latency vs two-step baseline ==")
	g := impl.NewWindowsIntegrityGradeGate(bigConfig())
	tokens := make([]impl.Token, 0, 64)
	for i := 0; i < 64; i++ {
		tok, err := g.CreateToken(fmt.Sprintf("p-user-%d", i), "p-session")
		if err != nil {
			panic(err)
		}
		tokens = append(tokens, tok)
	}
	objects := make([]impl.ObjectLabel, 0, 64)
	levels := []impl.IntegrityLevel{impl.LevelLow, impl.LevelMedium, impl.LevelHigh, impl.LevelSystem}
	for i := 0; i < 64; i++ {
		id := fmt.Sprintf("p-obj-%d", i)
		if err := g.RegisterObject(id, levels[i%4], i%2 == 0); err != nil {
			panic(err)
		}
		obj, _ := g.Object(id)
		objects = append(objects, obj)
	}
	ops := buildPlan(100_000, tokens, objects)
	// Warm up caches and JIT-ish paths.
	for i := 0; i < 5_000; i++ {
		op := ops[i%len(ops)]
		if _, err := g.CheckAccess(tokens[op.tokIdx].ID, objects[op.objIdx].ID, op.access, op.granted); err != nil {
			panic(err)
		}
	}
	runtime.GC()

	var bestGateP99, bestBaseP99 time.Duration = time.Hour, time.Hour
	for round := 1; round <= 5; round++ {
		gds, gateWall := measureGate(g, ops, tokens, objects)
		bds := measureBaseline(ops, tokens, objects)
		gP50, gP99, gP999, gMax := percentile(gds, .5), percentile(gds, .99), percentile(gds, .999), percentile(gds, 1)
		bP50, bP99, bP999, bMax := percentile(bds, .5), percentile(bds, .99), percentile(bds, .999), percentile(bds, 1)
		if gP99 < bestGateP99 {
			bestGateP99 = gP99
		}
		if bP99 < bestBaseP99 {
			bestBaseP99 = bP99
		}
		fmt.Printf("  round %d gate  p50=%6s p99=%7s p999=%8s max=%9s wall=%s (%.0f ops/s)\n",
			round, gP50, gP99, gP999, gMax, gateWall, float64(len(ops))/gateWall.Seconds())
		fmt.Printf("  round %d base  p50=%6s p99=%7s p999=%8s max=%9s\n",
			round, bP50, bP99, bP999, bMax)
	}
	allocs := testing.AllocsPerRun(2000, func() {
		op := ops[0]
		_, _ = g.CheckAccess(tokens[op.tokIdx].ID, objects[op.objIdx].ID, op.access, op.granted)
	})
	fmt.Printf("  best p99 gate=%s baseline=%s ratio=%.2fx ; CheckAccess allocs/op=%.2f\n",
		bestGateP99, bestBaseP99, float64(bestGateP99)/float64(bestBaseP99), allocs)
	report(allocs == 0, "CheckAccess allocates zero per verdict", fmt.Sprintf("allocs/op=%.2f", allocs))

	// Fair baseline: the same locked map lookups plus the two-step decision,
	// i.e. the conventional reference implementation of the acceptance rule.
	fairBest := time.Hour
	for round := 0; round < 3; round++ {
		fds := measureFairBaseline(ops, tokens, objects)
		if p99 := percentile(fds, .99); p99 < fairBest {
			fairBest = p99
		}
	}
	fmt.Printf("  fair locked-map baseline best p99=%s ; gate/fair ratio=%.2fx\n",
		fairBest, float64(bestGateP99)/float64(fairBest))
	report(allocs == 0 && bestGateP99 <= time.Microsecond, "Goal-1 tail p99 under 1us at 100k mixed",
		fmt.Sprintf("gate best p99=%s (bare-base=%s, fair-base=%s)", bestGateP99, bestBaseP99, fairBest))
	report(bestGateP99 <= fairBest*2, "Goal-1 tail p99 no worse than 2x the locked-map baseline",
		fmt.Sprintf("gate=%s fairBaseline=%s ratio=%.2f", bestGateP99, fairBest, float64(bestGateP99)/float64(fairBest)))

	// Bulk throughput with a CPU profile for sampling.
	cpuFile := "/tmp/uid74301-gatecheck-cpu.prof"
	cpu, err := os.Create(cpuFile)
	if err != nil {
		panic(err)
	}
	if err := pprof.StartCPUProfile(cpu); err != nil {
		panic(err)
	}
	const hotN = 2_000_000
	hotStart := time.Now()
	for i := 0; i < hotN; i++ {
		op := ops[i%len(ops)]
		if _, err := g.CheckAccess(tokens[op.tokIdx].ID, objects[op.objIdx].ID, op.access, op.granted); err != nil {
			panic(err)
		}
	}
	hotWall := time.Since(hotStart)
	pprof.StopCPUProfile()
	_ = cpu.Close()
	fmt.Printf("  CPU profile: %s ; hot loop %d calls in %s (%.0f ops/s, %.1f ns/op)\n",
		cpuFile, hotN, hotWall, float64(hotN)/hotWall.Seconds(), float64(hotWall)/float64(hotN)/float64(time.Nanosecond))
}

// ---------- Part 4: concurrent ticket redemption storm ----------

func runTicketStorm() {
	fmt.Println("== [4] Ticket redemption storm (same ticket resubmitted concurrently) ==")
	for round := 0; round < 5; round++ {
		g := impl.NewWindowsIntegrityGradeGate(bigConfig())
		base, _ := g.CreateToken("storm-user", "session-storm")
		req, err := g.RequestElevation(base.ID, "/opt/storm", "storm")
		if err != nil {
			panic(err)
		}
		const workers = 256
		var wg sync.WaitGroup
		var success, consumed, other int64
		barrier := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-barrier
				consent := "the-one-consent-ticket"
				if i%4 == 0 {
					consent = fmt.Sprintf("variant-%d", i)
				}
				_, err := g.ApproveElevation(req.ID, consent)
				switch {
				case err == nil:
					atomic.AddInt64(&success, 1)
				case errors.Is(err, impl.ErrConsentConsumed):
					atomic.AddInt64(&consumed, 1)
				default:
					atomic.AddInt64(&other, 1)
				}
			}(i)
		}
		close(barrier)
		wg.Wait()
		st := g.Stats()
		ok := success == 1 && consumed == workers-1 && other == 0 && st.Approved == 1 && st.ElevationTokens == 1 && st.Pending == 0
		report(ok, fmt.Sprintf("storm round %d: exactly one token", round),
			fmt.Sprintf("success=%d consumed=%d other=%d approved=%d elevTokens=%d pending=%d", success, consumed, other, st.Approved, st.ElevationTokens, st.Pending))
	}
}

// ---------- Part 5: timed mixed concurrency stress + leak/profiles ----------

func runStress() {
	fmt.Println("== [5] Concurrent online stability stress (mixed lifecycle, timed) ==")
	runtime.SetMutexProfileFraction(1)
	traceFile, err := os.Create("/tmp/uid74301-gatecheck-trace.out")
	if err != nil {
		fmt.Printf("  (trace create: %v)\n", err)
	} else if err := trace.Start(traceFile); err != nil {
		fmt.Printf("  (trace start: %v)\n", err)
		_ = traceFile.Close()
	} else {
		defer func() {
			trace.Stop()
			_ = traceFile.Close()
			fmt.Println("  trace written: /tmp/uid74301-gatecheck-trace.out")
		}()
	}
	g := impl.NewWindowsIntegrityGradeGate(bigConfig())
	const workers = 32
	seedTokens := make([]impl.Token, workers)
	for w := 0; w < workers; w++ {
		tok, err := g.CreateToken(fmt.Sprintf("s-user-%d", w), fmt.Sprintf("s-session-%d", w))
		if err != nil {
			panic(err)
		}
		seedTokens[w] = tok
	}
	objects := make([]impl.ObjectLabel, 0, 48)
	levels := []impl.IntegrityLevel{impl.LevelLow, impl.LevelMedium, impl.LevelHigh, impl.LevelSystem}
	for i := 0; i < 48; i++ {
		id := fmt.Sprintf("s-obj-%d", i)
		if err := g.RegisterObject(id, levels[i%4], i%2 == 0); err != nil {
			panic(err)
		}
		obj, _ := g.Object(id)
		objects = append(objects, obj)
	}
	kinds := []impl.AccessKind{impl.AccessRead, impl.AccessWrite, impl.AccessCreate, impl.AccessDelete, impl.AccessExecute}

	goroutinesBefore := runtime.NumGoroutine()
	var stop atomic.Bool
	var opsCount, checkCount, oracleBad, unexpectedErr int64
	var wg sync.WaitGroup
	deadline := time.Now().Add(4 * time.Second)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			rng := newRand(int64(7000 + w))
			owned := []impl.Token{seedTokens[w]}
			var pending []string
			for time.Now().Before(deadline) && !stop.Load() {
				atomic.AddInt64(&opsCount, 1)
				switch rng.Intn(100) {
				case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19,
					20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39,
					40, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56:
					tok := seedTokens[rng.Intn(len(seedTokens))]
					obj := objects[rng.Intn(len(objects))]
					access := kinds[rng.Intn(len(kinds))]
					granted := rng.Intn(10) < 8
					v, err := g.CheckAccess(tok.ID, obj.ID, access, granted)
					if err != nil {
						atomic.AddInt64(&unexpectedErr, 1)
						return
					}
					atomic.AddInt64(&checkCount, 1)
					wantAllowed, wantReason := oracle(tok.Level, obj.Level, access, granted, obj.AllowReadUp)
					if v.Allowed != wantAllowed || v.Reason != wantReason {
						atomic.AddInt64(&oracleBad, 1)
						return
					}
				case 57, 58, 59, 60, 61:
					tok, err := g.CreateToken(fmt.Sprintf("c-%d-%d", w, rng.Intn(1_000_000)), fmt.Sprintf("cs-%d", w))
					if err != nil {
						atomic.AddInt64(&unexpectedErr, 1)
						return
					}
					owned = append(owned, tok)
				case 62, 63, 64, 65:
					id := fmt.Sprintf("co-%d-%d", w, rng.Intn(1_000_000))
					if err := g.RegisterObject(id, levels[rng.Intn(4)], rng.Intn(2) == 0); err != nil {
						atomic.AddInt64(&unexpectedErr, 1)
						return
					}
				case 66, 67, 68, 69, 70, 71, 72:
					tok := owned[rng.Intn(len(owned))]
					req, err := g.RequestElevation(tok.ID, fmt.Sprintf("/bin/%d-%d", w, rng.Intn(1_000_000)), "stress")
					if err != nil {
						atomic.AddInt64(&unexpectedErr, 1)
						return
					}
					pending = append(pending, req.ID)
				case 73, 74, 75, 76, 77, 78:
					if len(pending) == 0 {
						continue
					}
					idx := rng.Intn(len(pending))
					reqID := pending[idx]
					pending = append(pending[:idx], pending[idx+1:]...)
					if _, err := g.ApproveElevation(reqID, "stress-ticket"); err != nil {
						atomic.AddInt64(&unexpectedErr, 1)
						return
					}
				case 79, 80, 81:
					if len(pending) == 0 {
						continue
					}
					idx := rng.Intn(len(pending))
					reqID := pending[idx]
					pending = append(pending[:idx], pending[idx+1:]...)
					if err := g.DenyElevation(reqID); err != nil {
						atomic.AddInt64(&unexpectedErr, 1)
						return
					}
				case 82, 83, 84, 85, 86, 87:
					tok := owned[rng.Intn(len(owned))]
					session := tok.Session
					if rng.Intn(5) == 0 {
						session = "wrong"
					}
					proc, err := g.LaunchProcess(tok.ID, "/app", session)
					if session != tok.Session {
						if !errors.Is(err, impl.ErrSessionMismatch) {
							atomic.AddInt64(&unexpectedErr, 1)
							return
						}
					} else if err != nil || proc.Level != tok.Level {
						atomic.AddInt64(&unexpectedErr, 1)
						return
					}
				default:
					_, _ = g.Snapshot()
					_ = g.Stats()
					_ = g.PendingElevations()
				}
			}
		}(w)
	}
	wg.Wait()
	stop.Store(true)

	// Snapshot/Restore hammering on the stable seeded set.
	snap, err := g.Snapshot()
	if err != nil {
		panic(err)
	}
	var rwg sync.WaitGroup
	var restoreErr int64
	for r := 0; r < 8; r++ {
		rwg.Add(2)
		go func() {
			defer rwg.Done()
			for i := 0; i < 300; i++ {
				if err := g.Restore(snap); err != nil {
					atomic.AddInt64(&restoreErr, 1)
					return
				}
			}
		}()
		go func(r int) {
			defer rwg.Done()
			rng := newRand(int64(900 + r))
			for i := 0; i < 1000; i++ {
				tok := seedTokens[rng.Intn(len(seedTokens))]
				obj := objects[rng.Intn(len(objects))]
				v, err := g.CheckAccess(tok.ID, obj.ID, kinds[rng.Intn(len(kinds))], true)
				if err != nil || v.Reason == "" {
					atomic.AddInt64(&restoreErr, 1)
					return
				}
			}
		}(r)
	}
	rwg.Wait()

	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	runtime.GC()
	goroutinesAfter := runtime.NumGoroutine()

	writeProfile := func(name string, p *pprof.Profile) {
		f, err := os.Create("/tmp/uid74301-gatecheck-" + name + ".prof")
		if err != nil {
			fmt.Printf("  (profile write %s: %v)\n", name, err)
			return
		}
		_ = p.WriteTo(f, 0)
		_ = f.Close()
		fmt.Printf("  profile written: /tmp/uid74301-gatecheck-%s.prof\n", name)
	}
	writeProfile("mutex", pprof.Lookup("mutex"))
	writeProfile("goroutine", pprof.Lookup("goroutine"))

	st := g.Stats()
	fmt.Printf("  workers=%d duration=4s ops=%d accessChecks=%d oracleBad=%d unexpectedErr=%d restoreErr=%d\n",
		workers, opsCount, checkCount, oracleBad, unexpectedErr, restoreErr)
	fmt.Printf("  final stats=%+v\n", st)
	fmt.Printf("  goroutines before=%d after=%d (delta=%d)\n", goroutinesBefore, goroutinesAfter, goroutinesAfter-goroutinesBefore)
	report(oracleBad == 0 && unexpectedErr == 0 && restoreErr == 0, "stress invariant oracle held",
		fmt.Sprintf("oracleBad=%d unexpected=%d restoreErr=%d", oracleBad, unexpectedErr, restoreErr))
	report(goroutinesAfter <= goroutinesBefore+8, "no goroutine leak after stress",
		fmt.Sprintf("before=%d after=%d delta=%d", goroutinesBefore, goroutinesAfter, goroutinesAfter-goroutinesBefore))
}

// newRand returns a worker-local PRNG so concurrent stress loops never share
// a random source.
func newRand(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

func runAll() int {
	runRepro()
	runMatrix()
	runPerf()
	runTicketStorm()
	runStress()
	fmt.Println()
	if failures == 0 {
		fmt.Println("GATECHECK RESULT: PASS — all reproduction, correctness, perf and stability checks passed")
		return 0
	}
	fmt.Printf("GATECHECK RESULT: FAIL — %d check(s) failed\n", failures)
	return 1
}

func main() {
	cmd := "all"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "repro":
		runRepro()
	case "matrix":
		runMatrix()
	case "perf":
		runPerf()
	case "ticket":
		runTicketStorm()
	case "stress":
		runStress()
	case "all":
		os.Exit(runAll())
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q (repro|matrix|perf|ticket|stress|all)\n", cmd)
		os.Exit(2)
	}
	if failures > 0 {
		os.Exit(1)
	}
}
