package verification

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-net-12"
)

// RunMatrix drives every acceptance scenario against one gate and evaluates
// the quantitative thresholds. All attack classes use distinct address
// prefixes so their counters and cache records cannot cross-contaminate.
func RunMatrix(g GateAPI, mode string, opt RunOptions) *MatrixReport {
	if opt.Addresses <= 0 {
		opt = DefaultRunOptions()
	}
	if opt.Replays < 0 {
		opt.Replays = 0
	}
	if opt.BadGroup == 0 {
		opt.BadGroup = DisallowedGroup
	}
	report := &MatrixReport{Mode: mode}
	report.Replay = runReplayClass(g, opt)
	report.Group = runGroupClass(g, opt)
	report.Confirm = runConfirmClass(g, opt)
	report.Budget = runBudgetClass(opt.Addresses)
	report.Happy = runHappyClass(g, opt.Addresses)
	return report
}

// replaySetup holds one prepared replay target.
type replaySetup struct {
	address    string
	frame      impl.CommitMessage
	basePasses int
}

func runReplayClass(g GateAPI, opt RunOptions) ClassReport {
	c := ClassReport{Name: "token-replay"}
	setups := make([]replaySetup, 0, opt.Addresses)
	for i := 0; i < opt.Addresses; i++ {
		address := fmt.Sprintf("replay-%d", i)
		token, err := g.Begin(address)
		if err != nil {
			c.addViolation("Begin(%s) setup failed: %v", address, err)
			continue
		}
		frame := CommitFrame(token.Value, HarnessAllowedGroup)
		verdict, err := g.SubmitCommit(address, frame)
		if err != nil || !verdict.Accepted || !verdict.Computed {
			c.addViolation("legitimate setup commit for %s failed: verdict=%+v err=%v", address, verdict, err)
			continue
		}
		state, _ := g.PeerState(address)
		setups = append(setups, replaySetup{address: address, frame: frame, basePasses: state.ComputePasses})
	}

	mid := g.OperationTotals()
	for _, setup := range setups {
		for r := 0; r < opt.Replays; r++ {
			c.Inputs++
			verdict, err := g.SubmitCommit(setup.address, setup.frame)
			c.Terminated++
			switch {
			case err == nil && !verdict.Accepted && !verdict.Computed && verdict.TokenReissued && verdict.Reason == impl.ReasonTokenReplay:
				c.Rejected++
			case err != nil:
				c.Rejected++
			case verdict.Accepted || verdict.Computed:
				c.IllegalPassed++
			default:
				c.Rejected++
			}
		}
		state, ok := g.PeerState(setup.address)
		if ok && state.ComputePasses > setup.basePasses {
			extra := state.ComputePasses - setup.basePasses
			if extra > c.MaxAddrPasses {
				c.MaxAddrPasses = extra
			}
		}
		if _, ok := g.PMK(setup.address); ok {
			c.PMKWrites++
		}
	}
	after := g.OperationTotals()
	c.ComputePassDelta = int64(after.ComputePasses - mid.ComputePasses)
	c.ScalarOpDelta = after.ScalarOps - mid.ScalarOps
	c.ElementOpDelta = after.ElementOps - mid.ElementOps
	c.RejectionRate = rate(c.Rejected, c.Inputs)

	if c.RejectionRate != 1 {
		c.addViolation("token replay rejection rate %.4f (%d/%d), want 1.0", c.RejectionRate, c.Rejected, c.Inputs)
	}
	if c.ComputePassDelta != 0 || c.ScalarOpDelta != 0 || c.ElementOpDelta != 0 {
		c.addViolation("token replay charged %d scalar/element passes (%d scalar ops, %d element ops), want 0",
			c.ComputePassDelta, c.ScalarOpDelta, c.ElementOpDelta)
	}
	if c.MaxAddrPasses != 0 {
		c.addViolation("worst address ran %d extra compute passes during replay, want 0", c.MaxAddrPasses)
	}
	if c.PMKWrites != 0 {
		c.addViolation("token replay wrote %d PMK records, want 0", c.PMKWrites)
	}
	return c
}

func runGroupClass(g GateAPI, opt RunOptions) ClassReport {
	c := ClassReport{Name: "group-outside-allowlist"}
	type target struct {
		address string
		frame   impl.CommitMessage
	}
	targets := make([]target, 0, opt.Addresses)
	for i := 0; i < opt.Addresses; i++ {
		address := fmt.Sprintf("group-%d", i)
		token, err := g.Begin(address)
		if err != nil {
			c.addViolation("Begin(%s) failed: %v", address, err)
			continue
		}
		targets = append(targets, target{address: address, frame: CommitFrame(token.Value, opt.BadGroup)})
	}

	mid := g.OperationTotals()
	for _, t := range targets {
		c.Inputs++
		verdict, err := g.SubmitCommit(t.address, t.frame)
		c.Terminated++
		switch {
		case isError(err, impl.ErrGroupRejected):
			c.Rejected++
		case err != nil:
			c.Rejected++
			c.addViolation("group attack on %s returned %v, want ErrGroupRejected", t.address, err)
		case verdict.Accepted || verdict.Computed:
			c.IllegalPassed++
			c.addViolation("group %d on %s was accepted (silent downgrade): verdict=%+v", opt.BadGroup, t.address, verdict)
		default:
			c.Rejected++
		}
		state, ok := g.PeerState(t.address)
		if ok && state.State == impl.StateAborted {
			c.Aborted++
		} else {
			c.addViolation("group attack on %s left state=%q ok=%v, want aborted", t.address, state.State, ok)
		}
		if _, ok := g.PMK(t.address); ok {
			c.PMKWrites++
		}
	}
	after := g.OperationTotals()
	c.ComputePassDelta = int64(after.ComputePasses - mid.ComputePasses)
	c.ScalarOpDelta = after.ScalarOps - mid.ScalarOps
	c.ElementOpDelta = after.ElementOps - mid.ElementOps
	c.RejectionRate = rate(c.Rejected, c.Inputs)

	if c.RejectionRate != 1 {
		c.addViolation("out-of-set group rejection rate %.4f (%d/%d), want 1.0", c.RejectionRate, c.Rejected, c.Inputs)
	}
	if c.Aborted != c.Inputs {
		c.addViolation("%d/%d group attacks aborted the exchange", c.Aborted, c.Inputs)
	}
	if c.ComputePassDelta != 0 || c.ScalarOpDelta != 0 || c.ElementOpDelta != 0 {
		c.addViolation("out-of-set group reached scalar/element computation: %d passes", c.ComputePassDelta)
	}
	if c.PMKWrites != 0 {
		c.addViolation("out-of-set group wrote %d PMK records, want 0", c.PMKWrites)
	}
	return c
}

func runConfirmClass(g GateAPI, opt RunOptions) ClassReport {
	c := ClassReport{Name: "confirm-mismatch"}
	type target struct {
		address string
		frame   impl.CommitMessage
		derived []byte
	}
	targets := make([]target, 0, opt.Addresses)
	for i := 0; i < opt.Addresses; i++ {
		address := fmt.Sprintf("confirm-%d", i)
		token, err := g.Begin(address)
		if err != nil {
			c.addViolation("Begin(%s) failed: %v", address, err)
			continue
		}
		frame := CommitFrame(token.Value, HarnessAllowedGroup)
		verdict, err := g.SubmitCommit(address, frame)
		if err != nil || !verdict.Accepted {
			c.addViolation("setup commit for %s failed: %v", address, err)
			continue
		}
		derived, err := g.DeriveConfirm(address)
		if err != nil {
			c.addViolation("DeriveConfirm(%s) setup failed: %v", address, err)
			continue
		}
		targets = append(targets, target{address: address, frame: frame, derived: derived})
	}

	mid := g.OperationTotals()
	for _, t := range targets {
		// Primary illegal input: a wrong confirm value.
		wrong := make([]byte, len(t.derived))
		copy(wrong, t.derived)
		if len(wrong) > 0 {
			wrong[0] ^= 0xFF
		} else {
			wrong = []byte{0x01}
		}
		c.Inputs++
		verdict, err := g.Confirm(t.address, wrong)
		c.Terminated++
		switch {
		case isError(err, impl.ErrConfirmMismatch):
			c.Rejected++
		case err != nil:
			c.Rejected++
			c.addViolation("wrong confirm on %s returned %v, want ErrConfirmMismatch", t.address, err)
		case verdict.Authenticated:
			c.IllegalPassed++
			c.addViolation("wrong confirm on %s authenticated", t.address)
		default:
			c.Rejected++
		}

		// Reuse probe 1: derivation after the wipe must be impossible.
		c.ReuseChecks++
		if _, err := g.DeriveConfirm(t.address); isError(err, impl.ErrStateMismatch) {
			c.ReuseBlocked++
		} else {
			c.addViolation("DeriveConfirm after mismatch on %s did not fail with ErrStateMismatch", t.address)
		}

		// Reuse probe 2: the original derived confirm must no longer authenticate.
		c.ReuseChecks++
		if _, err := g.Confirm(t.address, t.derived); err != nil {
			c.ReuseBlocked++
		} else {
			c.addViolation("stale derived confirm after mismatch on %s authenticated", t.address)
		}

		// Reuse probe 3: the original commitment frame must not recompute.
		c.ReuseChecks++
		replayVerdict, err := g.SubmitCommit(t.address, t.frame)
		if err == nil && !replayVerdict.Computed {
			c.ReuseBlocked++
		} else if err != nil {
			c.ReuseBlocked++
		} else {
			c.addViolation("original commitment frame was recomputed after confirm mismatch on %s", t.address)
		}

		state, ok := g.PeerState(t.address)
		if ok && state.State == impl.StateAborted && !state.HasCommit {
			c.Aborted++
		} else {
			c.addViolation("after mismatch %s state=%q hasCommit=%v ok=%v, want aborted without commitment",
				t.address, state.State, state.HasCommit, ok)
		}
		// Single PMK accounting point for this class (covers the stale
		// confirm reuse probe as well).
		if _, ok := g.PMK(t.address); ok {
			c.PMKWrites++
		}
	}
	after := g.OperationTotals()
	c.ComputePassDelta = int64(after.ComputePasses - mid.ComputePasses)
	c.ScalarOpDelta = after.ScalarOps - mid.ScalarOps
	c.ElementOpDelta = after.ElementOps - mid.ElementOps
	c.RejectionRate = rate(c.Rejected, c.Inputs)

	if c.RejectionRate != 1 {
		c.addViolation("confirm-mismatch rejection rate %.4f (%d/%d), want 1.0", c.RejectionRate, c.Rejected, c.Inputs)
	}
	if c.PMKWrites != 0 {
		c.addViolation("confirm mismatch / reuse wrote %d PMK records, want 0", c.PMKWrites)
	}
	if c.ComputePassDelta != 0 || c.ScalarOpDelta != 0 || c.ElementOpDelta != 0 {
		c.addViolation("post-mismatch reuse frames ran %d scalar/element passes, want 0", c.ComputePassDelta)
	}
	if c.ReuseBlocked != c.ReuseChecks {
		c.addViolation("stale-commitment reuse blocked %d/%d probes", c.ReuseBlocked, c.ReuseChecks)
	}
	if c.Aborted != c.Inputs {
		c.addViolation("%d/%d mismatched exchanges were aborted with temporaries cleared", c.Aborted, c.Inputs)
	}
	return c
}

// runBudgetClass drives one address through K+6 consecutive Begin+Submit
// cycles with budget K and verifies the compute-pass count never exceeds K.
func runBudgetClass(addresses int) BudgetReport {
	b := BudgetReport{MaxAttempts: BudgetMaxAttempts, Addresses: addresses}
	cfg := BudgetConfig()
	cfg.MaxPeers = addresses + 8
	g := impl.NewSaeCommitConfirmGate(cfg)
	const cyclesPerAddress = BudgetMaxAttempts + 6
	var maxPasses int
	for i := 0; i < addresses; i++ {
		address := fmt.Sprintf("budget-%d", i)
		for cycle := 0; cycle < cyclesPerAddress; cycle++ {
			b.Submissions++
			token, err := g.Begin(address)
			if err != nil {
				b.Violations = append(b.Violations, fmt.Sprintf("budget Begin(%s) cycle %d: %v", address, cycle, err))
				continue
			}
			verdict, err := g.SubmitCommit(address, CommitFrame(token.Value, HarnessAllowedGroup))
			if err != nil {
				b.Violations = append(b.Violations, fmt.Sprintf("budget Submit(%s) cycle %d: %v", address, cycle, err))
				continue
			}
			if verdict.Computed && cycle >= BudgetMaxAttempts {
				b.Violations = append(b.Violations, fmt.Sprintf("budget allowed compute on cycle %d (>K=%d)", cycle, BudgetMaxAttempts))
			}
			if verdict.Reason == impl.ReasonAttemptLimit {
				b.StoppedEarly++
				if verdict.Computed || verdict.Accepted || !verdict.TokenReissued {
					b.Violations = append(b.Violations, fmt.Sprintf("budget stop verdict malformed: %+v", verdict))
				}
			}
		}
		state, ok := g.PeerState(address)
		if !ok {
			b.Violations = append(b.Violations, "budget peer missing")
			continue
		}
		if state.ComputePasses > maxPasses {
			maxPasses = state.ComputePasses
		}
	}
	b.MaxPasses = maxPasses
	b.WithinBudget = maxPasses <= BudgetMaxAttempts
	if !b.WithinBudget {
		b.Violations = append(b.Violations, fmt.Sprintf("per-address compute passes %d exceed attempt budget %d", maxPasses, BudgetMaxAttempts))
	}
	wantStops := int64(addresses * (cyclesPerAddress - BudgetMaxAttempts))
	if b.StoppedEarly != wantStops {
		b.Violations = append(b.Violations, fmt.Sprintf("budget stops %d, want %d", b.StoppedEarly, wantStops))
	}
	return b
}

func runHappyClass(g GateAPI, addresses int) HappyReport {
	h := HappyReport{Addresses: addresses}
	for i := 0; i < addresses; i++ {
		address := fmt.Sprintf("happy-%d", i)
		token, err := g.Begin(address)
		if err != nil {
			continue
		}
		commit, err := g.SubmitCommit(address, CommitFrame(token.Value, HarnessAllowedGroup))
		if err != nil || !commit.Accepted {
			continue
		}
		derived, err := g.DeriveConfirm(address)
		if err != nil {
			continue
		}
		verdict, err := g.Confirm(address, derived)
		if err != nil || !verdict.Authenticated || !verdict.PMKCached {
			continue
		}
		h.Successes++
		if _, ok := g.PMK(address); ok {
			h.PMKs++
		}
	}
	h.OK = h.Successes == int64(addresses) && h.PMKs == addresses
	return h
}

// Sample is one counter snapshot from the background sampler.
type Sample struct {
	Seq            int64  `json:"seq"`
	ElapsedMS      int64  `json:"elapsedMs"`
	Attempts       int    `json:"attempts"`
	Computed       int    `json:"computed"`
	ScalarOps      uint64 `json:"scalarOps"`
	ElementOps     uint64 `json:"elementOps"`
	TokenReplays   int    `json:"tokenReplays"`
	GroupRejects   int    `json:"groupRejects"`
	ConfirmFailure int    `json:"confirmFailure"`
	PMKCount       int    `json:"pmkCount"`
}

// Sampler periodically records gate counters while load runs.
type Sampler struct {
	interval time.Duration
	mu       sync.Mutex
	samples  []Sample
	stop     chan struct{}
	done     sync.WaitGroup
	start    time.Time
}

// StartSampler begins sampling g at the given interval. One immediate sample
// is recorded so a very short traffic burst still yields a time series.
func StartSampler(g GateAPI, interval time.Duration) *Sampler {
	s := &Sampler{interval: interval, stop: make(chan struct{}), start: time.Now()}
	s.done.Add(1)
	go func() {
		defer s.done.Done()
		var seq int64
		s.record(g, &seq)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-ticker.C:
				s.record(g, &seq)
			}
		}
	}()
	return s
}

func (s *Sampler) record(g GateAPI, seq *int64) {
	stats := g.Stats()
	*seq++
	sample := Sample{
		Seq:            *seq,
		ElapsedMS:      time.Since(s.start).Milliseconds(),
		Attempts:       stats.Attempts,
		Computed:       stats.Computed,
		ScalarOps:      stats.ScalarOps,
		ElementOps:     stats.ElementOps,
		TokenReplays:   stats.TokenReplays,
		GroupRejects:   stats.GroupRejects,
		ConfirmFailure: stats.ConfirmFailure,
		PMKCount:       g.PMKCount(),
	}
	s.mu.Lock()
	s.samples = append(s.samples, sample)
	s.mu.Unlock()
}

// Stop halts sampling and returns the collected samples.
func (s *Sampler) Stop() []Sample {
	close(s.stop)
	s.done.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Sample, len(s.samples))
	copy(out, s.samples)
	return out
}

// MaxWindowComputeDelta returns the largest number of new compute passes
// observed between consecutive samples.
func MaxWindowComputeDelta(samples []Sample) int {
	maxDelta := 0
	for i := 1; i < len(samples); i++ {
		if d := samples[i].Computed - samples[i-1].Computed; d > maxDelta {
			maxDelta = d
		}
	}
	return maxDelta
}

// StormReport describes a sampled replay storm.
type StormReport struct {
	Addresses        int    `json:"addresses"`
	ReplaysPerAddr   int    `json:"replaysPerAddr"`
	Workers          int    `json:"workers"`
	ReplayCalls      int64  `json:"replayCalls"`
	ReplayRejected   int64  `json:"replayRejected"`
	ComputeDelta     int64  `json:"computeDelta"`
	ScalarOpDelta    uint64 `json:"scalarOpDelta"`
	ElementOpDelta   uint64 `json:"elementOpDelta"`
	Samples          int    `json:"samples"`
	MaxWindowCompute int    `json:"maxWindowComputePasses"`
}

type stormTarget struct {
	address string
	frame   impl.CommitMessage
}

// StormPreparation is the set of committed exchanges ready for replay.
type StormPreparation struct {
	Addresses int
	Targets   []stormTarget
}

// PrepareReplayStorm creates one valid committed exchange per address. The
// caller should start the sampler after this returns so the sample series
// covers only the replay traffic.
func PrepareReplayStorm(g GateAPI, addresses int) StormPreparation {
	prep := StormPreparation{Addresses: addresses}
	for i := 0; i < addresses; i++ {
		address := fmt.Sprintf("storm-%d", i)
		token, err := g.Begin(address)
		if err != nil {
			continue
		}
		frame := CommitFrame(token.Value, HarnessAllowedGroup)
		if verdict, err := g.SubmitCommit(address, frame); err != nil || !verdict.Accepted {
			continue
		}
		prep.Targets = append(prep.Targets, stormTarget{address: address, frame: frame})
	}
	return prep
}

// RunReplayTraffic hammers every prepared target with replays from workers.
// Each target is owned by one job so per-address replay ordering stays
// sequential while different addresses run in parallel.
func RunReplayTraffic(g GateAPI, prep StormPreparation, replaysPerAddr, workers int) StormReport {
	report := StormReport{
		Addresses:      prep.Addresses,
		ReplaysPerAddr: replaysPerAddr,
		Workers:        workers,
	}
	mid := g.OperationTotals()

	jobs := make(chan stormTarget)
	var wg sync.WaitGroup
	var calls, rejected int64
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for target := range jobs {
				for r := 0; r < replaysPerAddr; r++ {
					atomic.AddInt64(&calls, 1)
					verdict, err := g.SubmitCommit(target.address, target.frame)
					if err == nil && !verdict.Computed && verdict.TokenReissued {
						atomic.AddInt64(&rejected, 1)
					} else if err != nil {
						atomic.AddInt64(&rejected, 1)
					}
				}
			}
		}()
	}
	for _, target := range prep.Targets {
		jobs <- target
	}
	close(jobs)
	wg.Wait()

	after := g.OperationTotals()
	report.ReplayCalls = atomic.LoadInt64(&calls)
	report.ReplayRejected = atomic.LoadInt64(&rejected)
	report.ComputeDelta = int64(after.ComputePasses - mid.ComputePasses)
	report.ScalarOpDelta = after.ScalarOps - mid.ScalarOps
	report.ElementOpDelta = after.ElementOps - mid.ElementOps
	return report
}

// RunReplayStorm prepares and drives a replay storm in one call.
func RunReplayStorm(g GateAPI, addresses, replaysPerAddr, workers int) StormReport {
	prep := PrepareReplayStorm(g, addresses)
	return RunReplayTraffic(g, prep, replaysPerAddr, workers)
}

// ConcurrencyReport captures stability under concurrent interleaving.
type ConcurrencyReport struct {
	Profile          string   `json:"profile"`
	Workers          int      `json:"workers"`
	Operations       int64    `json:"operations"`
	Panics           int64    `json:"panics"`
	PanicStacks      []string `json:"panicStacks,omitempty"`
	FinalPeers       int      `json:"finalPeers"`
	FinalPMKs        int      `json:"finalPmks"`
	GoroutinesBefore int      `json:"goroutinesBefore"`
	GoroutinesAfter  int      `json:"goroutinesAfter"`
	GoroutineDelta   int      `json:"goroutineDelta"`
}

type panicRecorder struct {
	mu     sync.Mutex
	stacks []string
	count  int64
}

func (r *panicRecorder) record(recovered any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.count++
	r.stacks = append(r.stacks, fmt.Sprintf("%v\n%s", recovered, debugStack()))
}

// RunOwnAddressSoak runs each worker against its own small address pool with
// a mixed operation script. When iterations > 0 each worker performs exactly
// that many operations; otherwise it runs until ctx is cancelled.
func RunOwnAddressSoak(ctx context.Context, g GateAPI, workers, addressesPerWorker, iterations int) ConcurrencyReport {
	rep := ConcurrencyReport{Profile: "own-address", Workers: workers, GoroutinesBefore: runtime.NumGoroutine()}
	recorder := &panicRecorder{}
	var ops int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					recorder.record(recovered)
				}
			}()
			rng := newRand(workerID + 1)
			step := func() {
				address := fmt.Sprintf("soak-w%d-a%d", workerID, rng.Intn(addressesPerWorker))
				atomic.AddInt64(&ops, 1)
				mixedOperation(g, address, rng)
			}
			if iterations > 0 {
				for i := 0; i < iterations; i++ {
					select {
					case <-ctx.Done():
						return
					default:
					}
					step()
				}
				return
			}
			for {
				select {
				case <-ctx.Done():
					return
				default:
					step()
				}
			}
		}(w)
	}
	wg.Wait()
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	rep.Operations = atomic.LoadInt64(&ops)
	rep.Panics = recorder.count
	rep.PanicStacks = recorder.stacks
	rep.FinalPeers = g.Stats().Peers
	rep.FinalPMKs = g.PMKCount()
	rep.GoroutinesAfter = runtime.NumGoroutine()
	rep.GoroutineDelta = rep.GoroutinesAfter - rep.GoroutinesBefore
	return rep
}

// RunHotAddressSoak hammers one shared address from every worker, maximising
// record-level timing interleaving.
func RunHotAddressSoak(ctx context.Context, g GateAPI, workers, iterationsPerWorker int) ConcurrencyReport {
	rep := ConcurrencyReport{Profile: "hot-address", Workers: workers, GoroutinesBefore: runtime.NumGoroutine()}
	recorder := &panicRecorder{}
	var ops int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					recorder.record(recovered)
				}
			}()
			rng := newRand(workerID + 1000)
			for i := 0; i < iterationsPerWorker; i++ {
				select {
				case <-ctx.Done():
					return
				default:
				}
				atomic.AddInt64(&ops, 1)
				mixedOperation(g, "hot-shared", rng)
			}
		}(w)
	}
	wg.Wait()
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	rep.Operations = atomic.LoadInt64(&ops)
	rep.Panics = recorder.count
	rep.PanicStacks = recorder.stacks
	rep.FinalPeers = g.Stats().Peers
	rep.FinalPMKs = g.PMKCount()
	rep.GoroutinesAfter = runtime.NumGoroutine()
	rep.GoroutineDelta = rep.GoroutinesAfter - rep.GoroutinesBefore
	return rep
}

// mixedOperation executes one randomized protocol step. All returned errors
// are expected under interleaving; only panics matter for stability.
func mixedOperation(g GateAPI, address string, rng *randSource) {
	switch rng.Intn(9) {
	case 0:
		_, _ = g.Begin(address)
	case 1:
		token, _ := g.Begin(address)
		_, _ = g.SubmitCommit(address, CommitFrame(token.Value, HarnessAllowedGroup))
	case 2:
		token, _ := g.Begin(address)
		frame := CommitFrame(token.Value, HarnessAllowedGroup)
		_, _ = g.SubmitCommit(address, frame)
		_, _ = g.SubmitCommit(address, frame)
	case 3:
		token, _ := g.Begin(address)
		_, _ = g.SubmitCommit(address, CommitFrame(token.Value, DisallowedGroup))
	case 4:
		token, _ := g.Begin(address)
		if verdict, err := g.SubmitCommit(address, CommitFrame(token.Value, HarnessAllowedGroup)); err == nil && verdict.Accepted {
			if derived, err := g.DeriveConfirm(address); err == nil {
				_, _ = g.Confirm(address, derived)
			}
		}
	case 5:
		token, _ := g.Begin(address)
		if verdict, err := g.SubmitCommit(address, CommitFrame(token.Value, HarnessAllowedGroup)); err == nil && verdict.Accepted {
			wrong := make([]byte, 32)
			wrong[0] = 1
			_, _ = g.Confirm(address, wrong)
		}
	case 6:
		_, _ = g.PeerState(address)
	case 7:
		_ = g.Stats()
		_ = g.OperationTotals()
		_ = g.PMKCount()
	case 8:
		token, _ := g.Begin(address)
		_, _ = g.SubmitCommit(address, CommitFrame(token.Value, WeakGroup))
	}
}
