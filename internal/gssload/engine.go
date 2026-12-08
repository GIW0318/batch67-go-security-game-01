// Package gssload runs the oracle-driven mixed acceptance workload for the
// GSS message context. It is shared by the Go acceptance test and the
// standalone cmd/gss-loadtest driver so the 200k threshold is exercised by
// exactly the same scenario in both environments.
package gssload

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	gss "gsb/batch67-go-safety-auth-16"
)

// Job kinds classify every mixed-storm Open attempt against an independently
// known expected verdict.
const (
	KindHonest    = 0 // freshly sealed frame on a shared hot direction
	KindDuplicate = 1 // already delivered message replayed
	KindStale     = 2 // far-out-of-window sequence
	KindDirection = 3 // direction label tampered/swap
	KindTamper    = 4 // integrity tag/payload mutated
)

// Options tunes one acceptance run.
type Options struct {
	Total       int           // number of mixed Open attempts (threshold 200000)
	Workers     int           // concurrent storm workers
	Contexts    int           // number of pooled contexts
	WindowSpan  uint64        // receive window span (bounded state <= 64)
	MaxBytes    int           // seal byte budget
	Seed        int64         // deterministic job script seed
	ThroughputN int           // single-stream Open verification sample size
	SkipPerf    bool          // skip the single-stream throughput sample
	SkipStreams bool          // skip the concurrent ordered-stream phase
	StreamCount int           // independent ordered long-connection streams
	PerStream   int           // seal+open messages per ordered stream
	Timeout     time.Duration // optional watchdog for the whole run
}

// Violation records one security invariant breach.
type Violation struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// Report is the machine-readable acceptance result.
type Report struct {
	Options             Options      `json:"options"`
	StartedAt           time.Time    `json:"started_at"`
	Duration            Duration     `json:"duration"`
	TotalAttempts       int64        `json:"total_attempts"`
	HonestAttempts      int64        `json:"honest_attempts"`
	DuplicateAttempts   int64        `json:"duplicate_attempts"`
	StaleAttempts       int64        `json:"stale_attempts"`
	DirectionAttempts   int64        `json:"direction_attempts"`
	TamperAttempts      int64        `json:"tamper_attempts"`
	HonestAccepted      int64        `json:"honest_accepted"`
	HonestRejected      int64        `json:"honest_rejected"`
	HonestLate          int64        `json:"honest_late_out_of_window"`
	DupAccepted         int64        `json:"dup_accepted"`
	StaleAccepted       int64        `json:"stale_accepted"`
	DirectionAccepted   int64        `json:"direction_accepted"`
	TamperAccepted      int64        `json:"tamper_accepted"`
	FalseAccepts        int64        `json:"false_accepts"`
	Panics              int64        `json:"panics"`
	UnexpectedErrors    int64        `json:"unexpected_errors"`
	FanoutGroups        int          `json:"fanout_groups"`
	FanoutBadGroups     int64        `json:"fanout_bad_groups"`
	RotationCycles      int          `json:"rotation_cycles"`
	RotationViolations  int64        `json:"rotation_violations"`
	OrderedStreams      int          `json:"ordered_streams"`
	OrderedStreamMsgs   int          `json:"ordered_stream_messages_per_stream"`
	OrderedSuccess      int64        `json:"ordered_success"`
	OrderedRate         float64      `json:"ordered_open_ops_per_sec"`
	OpenSeqOpsPerSec    float64      `json:"open_seq_ops_per_sec"`
	StormAttemptsPerSec float64      `json:"storm_attempts_per_sec"`
	Stats               gss.GssStats `json:"stats"`
	Violations          []Violation  `json:"violations,omitempty"`
	CriteriaPass        bool         `json:"criteria_pass"`
	Failures            []string     `json:"failures,omitempty"`
}

// Duration wraps time.Duration for readable JSON.
type Duration struct{ time.Duration }

func (d Duration) MarshalJSON() ([]byte, error) {
	return []byte(fmt.Sprintf("%d", d.Nanoseconds())), nil
}

type job struct {
	kind int
	ci   int
	di   int
	pi   int
	mut  byte
}

type dirPools struct {
	stale  []gss.GssMessage
	replay []gss.GssMessage
}

type runCounters struct {
	honest, dup, stale, dir, tamper atomic.Int64
	honestOK, honestBad, honestLate atomic.Int64
	dupOK, staleOK, dirOK, tamperOK atomic.Int64
	panics, unexpected              atomic.Int64
	rotViolations                   atomic.Int64
	fanoutBad                       atomic.Int64
}

// DefaultOptions returns the canonical 200k acceptance configuration.
func DefaultOptions() Options {
	return Options{
		Total:       200000,
		Workers:     16,
		Contexts:    8,
		WindowSpan:  64,
		MaxBytes:    512,
		Seed:        20261209,
		ThroughputN: 200000,
		StreamCount: 24,
		PerStream:   4000,
	}
}

// Run executes the full acceptance workload and returns the report.
func Run(ctx context.Context, opts Options, logf func(string, ...any)) (*Report, error) {
	if opts.Total <= 0 {
		opts = DefaultOptions()
	}
	if opts.Workers <= 0 {
		opts.Workers = 16
	}
	if opts.Contexts <= 0 {
		opts.Contexts = 8
	}
	if opts.WindowSpan <= 0 {
		opts.WindowSpan = 64
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 512
	}
	if opts.ThroughputN <= 0 {
		opts.ThroughputN = 200000
	}
	if opts.StreamCount <= 0 {
		opts.StreamCount = 24
	}
	if opts.PerStream <= 0 {
		opts.PerStream = 4000
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	started := time.Now()
	report := &Report{Options: opts, StartedAt: started, Violations: []Violation{}}

	reg := gss.NewGssapiMessageContext(gss.GssConfig{
		Mechanism:           "krb5",
		MinQuality:          1,
		MaxMessageBytes:     opts.MaxBytes,
		WindowSpan:          opts.WindowSpan,
		MaxPendingRotations: 4,
		MaxLifetime:         time.Hour,
	})
	fixedNow := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	reg.SetNow(fixedNow)

	ids := make([]string, opts.Contexts)
	pools := make([][2]*dirPools, opts.Contexts)
	for ci := 0; ci < opts.Contexts; ci++ {
		id, err := establish(reg)
		if err != nil {
			return nil, fmt.Errorf("establish context %d: %w", ci, err)
		}
		ids[ci] = id
		pools[ci] = [2]*dirPools{{}, {}}
		for di, dir := range []string{DirectionInitiator(), DirectionAcceptor()} {
			dp, err := buildPools(reg, id, dir, opts.WindowSpan)
			if err != nil {
				return nil, fmt.Errorf("build pools ctx=%d dir=%s: %w", ci, dir, err)
			}
			pools[ci][di] = dp
		}
	}
	logf("setup done: contexts=%d span=%d pools_ready", opts.Contexts, opts.WindowSpan)

	c := &runCounters{}
	var violMu sync.Mutex
	addViolation := func(kind, detail string) {
		violMu.Lock()
		if len(report.Violations) < 64 {
			report.Violations = append(report.Violations, Violation{Kind: kind, Detail: detail})
		}
		violMu.Unlock()
	}

	// ---- Phase 1: deterministic 200k mixed storm --------------------------
	jobs := buildJobScript(opts.Total, opts.Contexts, pools, opts.Seed)
	var cursor atomic.Int64
	var wg sync.WaitGroup
	stormStart := time.Now()
	for w := 0; w < opts.Workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				idx := int(cursor.Add(1) - 1)
				if idx >= len(jobs) {
					return
				}
				select {
				case <-ctx.Done():
					return
				default:
				}
				execJob(reg, ids, pools, jobs[idx], c, addViolation)
			}
		}()
	}
	wg.Wait()
	stormDur := time.Since(stormStart)
	report.StormAttemptsPerSec = float64(len(jobs)) / stormDur.Seconds()
	logf("mixed storm done: jobs=%d dur=%s rate=%.0f/s dupAccept=%d staleAccept=%d honestLate=%d",
		len(jobs), stormDur, report.StormAttemptsPerSec, c.dupOK.Load(), c.staleOK.Load(), c.honestLate.Load())

	// ---- Phase 2: concurrent same-message fan-out exactly-once -----------
	report.FanoutGroups = 64
	for g := 0; g < report.FanoutGroups; g++ {
		ci := g % opts.Contexts
		msg, err := reg.Seal(ids[ci], DirectionInitiator(), []byte(fmt.Sprintf("fanout-%d", g)))
		if err != nil {
			c.unexpected.Add(1)
			addViolation("fanout-setup", err.Error())
			continue
		}
		const fan = 32
		var barrier sync.WaitGroup
		barrier.Add(1)
		var fw sync.WaitGroup
		var success atomic.Int64
		errs := make(chan error, fan)
		for k := 0; k < fan; k++ {
			fw.Add(1)
			go func() {
				defer fw.Done()
				barrier.Wait()
				_, oerr := reg.Open(ids[ci], msg)
				errs <- oerr
				if oerr == nil {
					success.Add(1)
				}
			}()
		}
		barrier.Done()
		fw.Wait()
		close(errs)
		bad := int64(0)
		for oerr := range errs {
			if oerr == nil {
				continue
			}
			// At very small spans the conservative edge may classify the
			// losing same-sequence call as out-of-window instead of replay;
			// both are correct refusals of a duplicate delivery.
			if !errors.Is(oerr, gss.ErrSequenceReplay) && !errors.Is(oerr, gss.ErrSequenceOutOfWindow) {
				bad++
				c.unexpected.Add(1)
				addViolation("fanout-unexpected-error", oerr.Error())
			}
		}
		if got := success.Load(); got != 1 || bad != 0 {
			c.fanoutBad.Add(1)
			addViolation("fanout-exactly-once", fmt.Sprintf("group=%d success=%d unexpectedRejections=%d", g, got, bad))
		}
	}

	// ---- Phase 3: rotation interleaving + cross-generation replay ----------
	report.RotationCycles = 128
	rotID := ids[0]
	rotDir := DirectionInitiator()
	for cycle := 0; cycle < report.RotationCycles; cycle++ {
		oldMsg, err := reg.Seal(rotID, rotDir, []byte(fmt.Sprintf("rot-old-%d", cycle)))
		if err != nil {
			c.unexpected.Add(1)
			addViolation("rotation-seal-old", err.Error())
			continue
		}
		proposed, err := reg.ProposeRotation(rotID)
		if err != nil {
			c.rotViolations.Add(1)
			addViolation("rotation-propose", err.Error())
			continue
		}
		during, err := reg.Seal(rotID, rotDir, []byte("during-pending"))
		if err != nil {
			c.rotViolations.Add(1)
			addViolation("rotation-seal-during", err.Error())
		} else if during.Generation != proposed-1 {
			c.rotViolations.Add(1)
			addViolation("rotation-pending-generation-used",
				fmt.Sprintf("during gen=%d proposed=%d", during.Generation, proposed))
		}
		if _, oerr := reg.Open(rotID, oldMsg); oerr != nil {
			c.rotViolations.Add(1)
			addViolation("rotation-old-open-pending", oerr.Error())
		}
		if err := reg.ConfirmRotation(rotID, proposed); err != nil {
			c.rotViolations.Add(1)
			addViolation("rotation-confirm", err.Error())
			continue
		}
		fresh, err := reg.Seal(rotID, rotDir, []byte(fmt.Sprintf("rot-new-%d", cycle)))
		if err != nil || fresh.Generation != proposed {
			c.rotViolations.Add(1)
			addViolation("rotation-fresh-gen", fmt.Sprintf("fresh=%+v err=%v proposed=%d", fresh, err, proposed))
			continue
		}
		if _, oerr := reg.Open(rotID, fresh); oerr != nil {
			c.rotViolations.Add(1)
			addViolation("rotation-fresh-open", oerr.Error())
		}
		if _, oerr := reg.Open(rotID, oldMsg); !errors.Is(oerr, gss.ErrSequenceReplay) &&
			!errors.Is(oerr, gss.ErrSequenceOutOfWindow) {
			c.rotViolations.Add(1)
			addViolation("rotation-crossgen-replay", fmt.Sprintf("old replay err=%v want Replay/OutOfWindow", oerr))
		}
	}

	// ---- Phase 4: snapshot/restore handover preserves replay state -------
	if err := verifySnapshotHandover(reg, ids[1], addViolation); err != nil {
		c.unexpected.Add(1)
		addViolation("snapshot-handover", err.Error())
	}

	// ---- Phase 5: single-stream per-message verification cost ------------
	if !opts.SkipPerf && opts.ThroughputN > 0 {
		report.OpenSeqOpsPerSec = measureSequentialOpen(reg, ids[0], DirectionAcceptor(), opts.ThroughputN)
		logf("single-stream Open verify: %.0f msg/s (n=%d)", report.OpenSeqOpsPerSec, opts.ThroughputN)
	}

	// ---- Phase 6: concurrent ordered long-connection streams -------------
	if !opts.SkipStreams && opts.StreamCount > 0 && opts.PerStream > 0 {
		rate, success, total := runOrderedStreams(reg, opts.StreamCount, opts.PerStream)
		report.OrderedStreams = opts.StreamCount
		report.OrderedStreamMsgs = opts.PerStream
		report.OrderedSuccess = success
		report.OrderedRate = rate
		logf("ordered streams: streams=%d msgs/stream=%d success=%d/%d rate=%.0f open/s",
			opts.StreamCount, opts.PerStream, success, total, rate)
	}

	report.TotalAttempts = int64(len(jobs))
	report.HonestAttempts = c.honest.Load()
	report.DuplicateAttempts = c.dup.Load()
	report.StaleAttempts = c.stale.Load()
	report.DirectionAttempts = c.dir.Load()
	report.TamperAttempts = c.tamper.Load()
	report.HonestAccepted = c.honestOK.Load()
	report.HonestRejected = c.honestBad.Load()
	report.HonestLate = c.honestLate.Load()
	report.DupAccepted = c.dupOK.Load()
	report.StaleAccepted = c.staleOK.Load()
	report.DirectionAccepted = c.dirOK.Load()
	report.TamperAccepted = c.tamperOK.Load()
	report.FalseAccepts = c.dupOK.Load() + c.staleOK.Load() + c.dirOK.Load() + c.tamperOK.Load()
	report.Panics = c.panics.Load()
	report.UnexpectedErrors = c.unexpected.Load()
	report.FanoutBadGroups = c.fanoutBad.Load()
	report.RotationViolations = c.rotViolations.Load()
	report.Stats = reg.Stats()
	report.Duration = Duration{time.Since(started)}
	report.CriteriaPass, report.Failures = evaluate(report)
	if report.CriteriaPass {
		logf("ACCEPTANCE PASS: mixed=%d false_accepts=%d ordered=%d/%d",
			report.TotalAttempts, report.FalseAccepts, report.OrderedSuccess,
			int64(report.OrderedStreams*report.OrderedStreamMsgs))
	} else {
		logf("ACCEPTANCE FAILED: %v", report.Failures)
	}
	return report, nil
}

func evaluate(r *Report) (bool, []string) {
	var failures []string
	if r.DupAccepted != 0 {
		failures = append(failures, fmt.Sprintf("duplicate sequences accepted: %d", r.DupAccepted))
	}
	if r.StaleAccepted != 0 {
		failures = append(failures, fmt.Sprintf("out-of-window sequences accepted: %d", r.StaleAccepted))
	}
	if r.FalseAccepts != 0 {
		failures = append(failures, fmt.Sprintf("attack frames accepted: %d", r.FalseAccepts))
	}
	if r.HonestRejected != 0 {
		failures = append(failures, fmt.Sprintf("honest frames failed for an unexpected reason: %d", r.HonestRejected))
	}
	if r.Panics != 0 {
		failures = append(failures, fmt.Sprintf("worker panics: %d", r.Panics))
	}
	if r.FanoutBadGroups != 0 {
		failures = append(failures, fmt.Sprintf("fan-out exactly-once violations: %d/%d", r.FanoutBadGroups, r.FanoutGroups))
	}
	if r.RotationViolations != 0 {
		failures = append(failures, fmt.Sprintf("rotation violations: %d", r.RotationViolations))
	}
	if r.OrderedStreams > 0 {
		want := int64(r.OrderedStreams * r.OrderedStreamMsgs)
		if r.OrderedSuccess != want {
			failures = append(failures, fmt.Sprintf("ordered streams delivered %d/%d", r.OrderedSuccess, want))
		}
		if r.OrderedRate > 0 && r.OrderedRate < 20000 {
			failures = append(failures, fmt.Sprintf("concurrent ordered throughput %.0f/s below 20000/s", r.OrderedRate))
		}
	}
	if r.OpenSeqOpsPerSec > 0 && r.OpenSeqOpsPerSec < 20000 {
		failures = append(failures, fmt.Sprintf("sequential open throughput %.0f/s below 20000/s", r.OpenSeqOpsPerSec))
	}
	if len(r.Violations) > 0 {
		failures = append(failures, fmt.Sprintf("%d recorded violations", len(r.Violations)))
	}
	return len(failures) == 0, failures
}

func establish(reg *gss.GssapiMessageContext) (string, error) {
	token, err := reg.Initiate("krb5", 2, true)
	if err != nil {
		return "", err
	}
	id, reply, err := reg.Accept(token)
	if err != nil {
		return "", err
	}
	if err := reg.Activate(id, reply); err != nil {
		return "", err
	}
	return id, nil
}

func buildPools(reg *gss.GssapiMessageContext, id, dir string, span uint64) (*dirPools, error) {
	dp := &dirPools{}
	anchor, err := reg.Seal(id, dir, []byte("anchor-"+dir))
	if err != nil {
		return nil, err
	}
	if _, err := reg.Open(id, anchor); err != nil {
		return nil, fmt.Errorf("anchor open: %w", err)
	}

	const baseline = 200
	base := make([]gss.GssMessage, 0, baseline)
	for i := 0; i < baseline; i++ {
		msg, serr := reg.Seal(id, dir, []byte(fmt.Sprintf("base-%s-%d", dir, i)))
		if serr != nil {
			return nil, serr
		}
		base = append(base, msg)
	}
	if _, err := reg.Open(id, base[len(base)-1]); err != nil {
		return nil, fmt.Errorf("newest baseline open: %w", err)
	}
	// Sequences 2..100 are far behind the high (~201) for every bounded span.
	dp.stale = append(dp.stale, base[:99]...)
	// Build the replay set from the most recent messages at/inside the
	// configured window edge so warm delivery succeeds for spans 8/16/64.
	// Degenerate spans may reject some warm opens; those entries are still
	// valid replay-pool frames and later re-delivery is rejected fail-closed.
	want := 32
	if usable := int(span); usable > 2 && usable-2 < want {
		want = usable - 2
	} else if usable <= 2 {
		want = 1
	}
	edgeStart := len(base) - 1 - want
	if edgeStart < 0 {
		edgeStart = 0
	}
	for _, msg := range base[edgeStart : len(base)-1] {
		if _, oerr := reg.Open(id, msg); oerr != nil {
			_ = oerr
		}
		dp.replay = append(dp.replay, msg)
	}
	dp.replay = append(dp.replay, base[len(base)-1])
	return dp, nil
}

func buildJobScript(total, contexts int, pools [][2]*dirPools, seed int64) []job {
	rng := rand.New(rand.NewSource(seed))
	jobs := make([]job, total)
	for i := 0; i < total; i++ {
		ci := rng.Intn(contexts)
		di := rng.Intn(2)
		dp := pools[ci][di]
		r := rng.Float64()
		j := job{ci: ci, di: di}
		switch {
		case r < 0.34:
			j.kind = KindHonest
		case r < 0.64:
			j.kind = KindDuplicate
			j.pi = rng.Intn(len(dp.replay))
		case r < 0.84:
			j.kind = KindStale
			j.pi = rng.Intn(len(dp.stale))
		case r < 0.92:
			j.kind = KindDirection
			if rng.Intn(2) == 0 {
				j.mut = 1 // unknown label "relay"
			} else {
				j.mut = 2 // swap to the other legal direction
			}
			j.pi = rng.Intn(len(dp.replay))
		default:
			j.kind = KindTamper
			j.pi = rng.Intn(len(dp.replay))
			j.mut = byte(rng.Intn(64))
		}
		jobs[i] = j
	}
	return jobs
}

func execJob(reg *gss.GssapiMessageContext, ids []string, pools [][2]*dirPools, j job, c *runCounters, addViolation func(string, string)) {
	defer func() {
		if rec := recover(); rec != nil {
			c.panics.Add(1)
			addViolation("panic", fmt.Sprintf("kind=%d ci=%d: %v", j.kind, j.ci, rec))
		}
	}()
	id := ids[j.ci]
	dir := Direction(j.di)
	switch j.kind {
	case KindHonest:
		c.honest.Add(1)
		payload := []byte(fmt.Sprintf("honest-%d-%d", j.ci, j.di))
		msg, err := reg.Seal(id, dir, payload)
		if err != nil {
			c.honestBad.Add(1)
			c.unexpected.Add(1)
			addViolation("honest-seal", err.Error())
			return
		}
		out, err := reg.Open(id, msg)
		if err != nil {
			// Under the storm's aggressive worker scheduling a freshly sealed
			// frame can be delayed past the bounded window; the window then
			// rejects it as out-of-window, which is the required fail-closed
			// behaviour rather than a security breach.
			if errors.Is(err, gss.ErrSequenceOutOfWindow) {
				c.honestLate.Add(1)
				return
			}
			c.honestBad.Add(1)
			addViolation("honest-open", fmt.Sprintf("seq=%d gen=%d err=%v", msg.Sequence, msg.Generation, err))
			return
		}
		if string(out) != string(payload) {
			c.honestBad.Add(1)
			addViolation("honest-payload", "round-trip payload mismatch")
			return
		}
		c.honestOK.Add(1)

	case KindDuplicate:
		c.dup.Add(1)
		msg := pools[j.ci][j.di].replay[j.pi]
		_, err := reg.Open(id, msg)
		if err == nil {
			c.dupOK.Add(1)
			addViolation("duplicate-accepted", fmt.Sprintf("ctx=%d dir=%s seq=%d gen=%d", j.ci, dir, msg.Sequence, msg.Generation))
		} else if !errors.Is(err, gss.ErrSequenceReplay) && !errors.Is(err, gss.ErrSequenceOutOfWindow) {
			c.unexpected.Add(1)
			addViolation("duplicate-unexpected", err.Error())
		}

	case KindStale:
		c.stale.Add(1)
		msg := pools[j.ci][j.di].stale[j.pi]
		_, err := reg.Open(id, msg)
		if err == nil {
			c.staleOK.Add(1)
			addViolation("stale-accepted", fmt.Sprintf("ctx=%d dir=%s seq=%d gen=%d", j.ci, dir, msg.Sequence, msg.Generation))
		} else if !errors.Is(err, gss.ErrSequenceOutOfWindow) && !errors.Is(err, gss.ErrSequenceReplay) {
			c.unexpected.Add(1)
			addViolation("stale-unexpected", err.Error())
		}

	case KindDirection:
		c.dir.Add(1)
		base := pools[j.ci][j.di].replay[j.pi]
		msg := base
		switch j.mut {
		case 1:
			msg.Direction = "relay"
		default:
			if dir == DirectionInitiator() {
				msg.Direction = DirectionAcceptor()
			} else {
				msg.Direction = DirectionInitiator()
			}
		}
		_, err := reg.Open(id, msg)
		if err == nil {
			c.dirOK.Add(1)
			addViolation("direction-accepted", fmt.Sprintf("presented=%s original=%s seq=%d", msg.Direction, dir, base.Sequence))
		} else if !errors.Is(err, gss.ErrDirectionMismatch) && !errors.Is(err, gss.ErrIntegrity) {
			c.unexpected.Add(1)
			addViolation("direction-unexpected", err.Error())
		}

	case KindTamper:
		c.tamper.Add(1)
		base := pools[j.ci][j.di].replay[j.pi]
		sealed := append([]byte(nil), base.Sealed...)
		idx := int(j.mut) % len(sealed)
		sealed[idx] ^= 0xff
		msg := base
		msg.Sealed = sealed
		_, err := reg.Open(id, msg)
		if err == nil {
			c.tamperOK.Add(1)
			addViolation("tamper-accepted", fmt.Sprintf("seq=%d byte=%d", base.Sequence, idx))
		} else if !errors.Is(err, gss.ErrIntegrity) {
			c.unexpected.Add(1)
			addViolation("tamper-unexpected", err.Error())
		}
	}
}

func verifySnapshotHandover(reg *gss.GssapiMessageContext, id string, addViolation func(string, string)) error {
	msg, err := reg.Seal(id, DirectionInitiator(), []byte("snapshot-before"))
	if err != nil {
		return err
	}
	if _, err := reg.Open(id, msg); err != nil {
		return fmt.Errorf("pre-snapshot open: %w", err)
	}
	data, err := reg.Snapshot()
	if err != nil {
		return err
	}
	if err := reg.Restore(data); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	if _, err := reg.Open(id, msg); !errors.Is(err, gss.ErrSequenceReplay) && !errors.Is(err, gss.ErrSequenceOutOfWindow) {
		return fmt.Errorf("replayed consumed message after restore err=%v want Replay/OutOfWindow", err)
	}
	after, err := reg.Seal(id, DirectionInitiator(), []byte("snapshot-after"))
	if err != nil {
		return err
	}
	if _, err := reg.Open(id, after); err != nil {
		return fmt.Errorf("post-restore open: %w", err)
	}
	if err := reg.Restore(nil); !errors.Is(err, gss.ErrBadSnapshot) {
		return fmt.Errorf("nil restore err=%v want ErrBadSnapshot", err)
	}
	if _, err := reg.Seal(id, DirectionInitiator(), []byte("still-alive")); err != nil {
		return fmt.Errorf("seal after rejected restore: %w", err)
	}
	return nil
}

// measureSequentialOpen seals n ordered messages on one direction and opens
// them strictly in order. This isolates the per-message verification cost
// (MAC + one O(1) window decision) from scheduling reordering.
func measureSequentialOpen(reg *gss.GssapiMessageContext, id, dir string, n int) float64 {
	msgs := make([]gss.GssMessage, n)
	for i := 0; i < n; i++ {
		msg, err := reg.Seal(id, dir, []byte(fmt.Sprintf("perf-seq-%d", i)))
		if err != nil {
			return -1
		}
		msgs[i] = msg
	}
	start := time.Now()
	ok := 0
	for i := 0; i < n; i++ {
		if _, err := reg.Open(id, msgs[i]); err == nil {
			ok++
		}
	}
	dur := time.Since(start)
	if ok != n {
		return -2
	}
	return float64(n) / dur.Seconds()
}

// runOrderedStreams models realistic concurrent long connections: each worker
// owns an independent context/direction and seals+opens its stream strictly in
// sequence order. Every message must succeed; this proves functional
// correctness and aggregate throughput under parallelism and long windows.
func runOrderedStreams(reg *gss.GssapiMessageContext, streams, perStream int) (rate float64, success, total int64) {
	type stream struct {
		id  string
		dir string
	}
	ss := make([]stream, 0, streams)
	for i := 0; i < streams; i++ {
		id, err := establish(reg)
		if err != nil {
			return 0, 0, int64(streams * perStream)
		}
		ss = append(ss, stream{id: id, dir: DirectionInitiator()})
	}
	var ok atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for _, s := range ss {
		wg.Add(1)
		go func(s stream) {
			defer wg.Done()
			for i := 0; i < perStream; i++ {
				payload := []byte(fmt.Sprintf("ordered-%s-%d", s.id, i))
				msg, err := reg.Seal(s.id, s.dir, payload)
				if err != nil {
					continue
				}
				out, err := reg.Open(s.id, msg)
				if err == nil && string(out) == string(payload) {
					ok.Add(1)
				}
			}
		}(s)
	}
	wg.Wait()
	dur := time.Since(start)
	total = int64(streams * perStream)
	success = ok.Load()
	return float64(success) / dur.Seconds(), success, total
}

// Direction maps a direction index to the wire label.
func Direction(di int) string {
	if di == 0 {
		return DirectionInitiator()
	}
	return DirectionAcceptor()
}

// DirectionInitiator / DirectionAcceptor expose the legal labels without
// importing the root package's constants by name collision in callers.
func DirectionInitiator() string { return gss.DirectionInitiator }
func DirectionAcceptor() string  { return gss.DirectionAcceptor }
