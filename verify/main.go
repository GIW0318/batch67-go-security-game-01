package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	impl "gsb/batch67-go-game-dev-04"
)

// Report collects every acceptance check and sampled metric from one run.
type Report struct {
	Name    string           `json:"name"`
	OK      bool             `json:"ok"`
	Checks  []Check          `json:"checks"`
	Metrics map[string]int64 `json:"metrics"`
	Details []string         `json:"details,omitempty"`
}

// Check is one named threshold assertion.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func newReport(name string) *Report {
	return &Report{Name: name, OK: true, Metrics: map[string]int64{}}
}

func (r *Report) pass(name, detail string) {
	r.Checks = append(r.Checks, Check{Name: name, OK: true, Detail: detail})
}

func (r *Report) fail(name, detail string) {
	r.OK = false
	r.Checks = append(r.Checks, Check{Name: name, OK: false, Detail: detail})
}

func (r *Report) metric(name string, value int64) {
	r.Metrics[name] = value
}

func (r *Report) print() {
	fmt.Printf("\n=== %s ===\n", r.Name)
	for _, c := range r.Checks {
		mark := "PASS"
		if !c.OK {
			mark = "FAIL"
		}
		fmt.Printf("  [%s] %-34s %s\n", mark, c.Name, c.Detail)
	}
	if len(r.Metrics) > 0 {
		keys := make([]string, 0, len(r.Metrics))
		for k := range r.Metrics {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Println("  -- sampled metrics --")
		for _, k := range keys {
			fmt.Printf("    %-32s %d\n", k, r.Metrics[k])
		}
	}
	if r.OK {
		fmt.Printf("  RESULT: %s ALL THRESHOLDS MET\n", r.Name)
	} else {
		fmt.Printf("  RESULT: %s VIOLATIONS PRESENT\n", r.Name)
	}
}

// traceRow is one sampled state point written as JSONL for offline analysis.
type traceRow struct {
	Kind     string `json:"kind"`
	Frame    int    `json:"frame"`
	Op       string `json:"op,omitempty"`
	Entity   string `json:"entity,omitempty"`
	Ladder   string `json:"ladder,omitempty"`
	Phase    string `json:"phase,omitempty"`
	X        int    `json:"x,omitempty"`
	Y        int    `json:"y,omitempty"`
	Progress int    `json:"progress,omitempty"`
	VX       int    `json:"vx,omitempty"`
	VY       int    `json:"vy,omitempty"`
	Waiting  bool   `json:"waiting,omitempty"`
	Used     int    `json:"used,omitempty"`
	Quota    int    `json:"quota,omitempty"`
	Waiters  int    `json:"waiters,omitempty"`
	Note     string `json:"note,omitempty"`
}

type tracer struct {
	enc    *json.Encoder
	closer io.Closer
}

func newTracer(path string) *tracer {
	if path == "" {
		return &tracer{enc: json.NewEncoder(io.Discard)}
	}
	file, err := os.Create(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot create trace %s: %v\n", path, err)
		return &tracer{enc: json.NewEncoder(io.Discard)}
	}
	return &tracer{enc: json.NewEncoder(file), closer: file}
}

func (t *tracer) row(row traceRow) { _ = t.enc.Encode(row) }

func (t *tracer) close() {
	if t.closer != nil {
		_ = t.closer.Close()
	}
}

func cfgAcceptance() impl.LadderConfig {
	return impl.LadderConfig{MaxClimbPerFrame: 4, TopWaitFrames: 3, AlignTolerance: 6}
}

// RunTargets exercises both acceptance targets with per-operation sampling and
// returns the measured threshold report.
func RunTargets(tracePath string) *Report {
	rep := newReport("targets-quota-and-climb")
	tr := newTracer(tracePath)
	defer tr.close()

	// ---------- Target 1: quota adjudication and entry latency ----------
	a := impl.NewLadderClimbArbiter(cfgAcceptance())
	const L1 = "L1"
	spec1 := impl.LadderSpec{ID: L1, CenterX: 100, BottomY: 0, TopY: 40, Quota: 1}
	if err := a.AddLadder(spec1); err != nil {
		rep.fail("setup-ladder-L1", err.Error())
		return rep
	}
	spawn := map[string]int{"lead": 100, "wb": 112, "wc": 91, "wd": 107}
	for id, x := range spawn {
		if err := a.AddEntity(id, x, 0); err != nil {
			rep.fail("setup-entity-"+id, err.Error())
			return rep
		}
	}

	waiterSnapSamples := map[string]int{}
	waiterMoveSamples := map[string]int{}
	maxDelay := 0

	sampleWaiters := func(tag string, frame int, ids ...string) {
		for _, id := range ids {
			st, err := a.Entity(id)
			if err != nil {
				continue
			}
			tr.row(traceRow{Kind: "sample", Frame: frame, Op: tag, Entity: id, Phase: st.Phase.String(), X: st.X, Y: st.Y, Progress: st.Progress})
			if st.Phase == impl.PhaseWaiting {
				if st.X == spec1.CenterX {
					waiterSnapSamples[id]++
				}
				if st.X != spawn[id] {
					waiterMoveSamples[id]++
				}
			}
		}
		ls, _ := a.Ladder(L1)
		tr.row(traceRow{Kind: "sample", Frame: frame, Op: tag, Ladder: L1, Used: ls.Used, Quota: ls.Quota, Waiters: ls.Waiters})
	}

	frame := 0
	advance := func(to int) {
		if err := a.AdvanceTo(to); err != nil {
			rep.fail("advance", err.Error())
		}
		frame = to
		tr.row(traceRow{Kind: "event", Frame: frame, Op: "AdvanceTo", Note: fmt.Sprintf("frame=%d", to)})
	}

	advance(1)
	lead, err := a.Enter("lead", L1)
	if err != nil {
		rep.fail("enter-lead", err.Error())
		return rep
	}
	tr.row(traceRow{Kind: "event", Frame: frame, Op: "Enter", Entity: "lead", Phase: lead.Phase.String(), X: lead.X, Y: lead.Y, Progress: lead.Progress})
	if lead.Phase != impl.PhaseClimbing || lead.X != 100 || lead.Y != 0 {
		rep.fail("lead-snap", fmt.Sprintf("lead=%+v want climbing@(100,0)", lead))
	} else {
		rep.pass("entry-snaps-to-midline", "lead aligned to X=100,Y=0 on claim")
	}

	advance(2)
	for _, id := range []string{"wb", "wc", "wd"} {
		st, err := a.Enter(id, L1)
		if err != nil {
			rep.fail("queue-"+id, err.Error())
			return rep
		}
		tr.row(traceRow{Kind: "event", Frame: frame, Op: "Enter-full", Entity: id, Phase: st.Phase.String(), X: st.X, Y: st.Y, Waiting: st.Waiting})
		if !st.Waiting || st.Phase != impl.PhaseWaiting || st.X != spawn[id] {
			rep.fail("waiter-untouched-"+id, fmt.Sprintf("state=%+v want waiting at spawn x=%d", st, spawn[id]))
		}
	}
	if ws, _ := a.Waiters(L1); len(ws) != 3 || ws[0] != "wb" || ws[1] != "wc" || ws[2] != "wd" {
		rep.fail("wait-order", fmt.Sprintf("waiters=%v want [wb wc wd]", ws))
	} else {
		rep.pass("wait-order-arrival", "queue [wb wc wd] in arrival order")
	}
	sampleWaiters("queued", frame, "wb", "wc", "wd")

	// Same frame, still full, sample again before any slot frees.
	advance(3)
	sampleWaiters("pre-release-same-frame", frame, "wb", "wc", "wd")

	// Release the head occupant via Leave; promotion must be synchronous.
	leadLeft, err := a.Leave("lead", 7)
	if err != nil {
		rep.fail("leave-lead", err.Error())
		return rep
	}
	tr.row(traceRow{Kind: "event", Frame: frame, Op: "Leave", Entity: "lead", Phase: leadLeft.Phase.String(), X: leadLeft.X, Y: leadLeft.Y, VY: leadLeft.VY})
	if leadLeft.VY != 7 {
		rep.fail("leave-keeps-vy", fmt.Sprintf("VY=%d want 7", leadLeft.VY))
	} else {
		rep.pass("leave-preserves-velocity", "Leave(lead,7) reports VY=7")
	}
	wb, err := a.Entity("wb")
	if err != nil {
		rep.fail("entity-wb", err.Error())
		return rep
	}
	tr.row(traceRow{Kind: "event", Frame: frame, Op: "promote", Entity: "wb", Phase: wb.Phase.String(), X: wb.X, Y: wb.Y, Progress: wb.Progress})
	if wb.Phase != impl.PhaseClimbing || wb.X != 100 || wb.Y != 0 || wb.Waiting {
		rep.fail("promote-wb-snap", fmt.Sprintf("wb=%+v want climbing@(100,0)", wb))
	} else {
		rep.pass("promotion-zero-delay-snap", "wb promoted and snapped in the Leave call at frame 3 (delay 0 frames)")
	}
	maxDelay = maxInt(maxDelay, 0)
	sampleWaiters("after-promote-wb", frame, "wc", "wd")

	// Chain releases: each free slot promotes the next waiter same frame.
	advance(4)
	if _, err := a.Leave("wb", -3); err != nil {
		rep.fail("leave-wb", err.Error())
		return rep
	}
	wc, _ := a.Entity("wc")
	if wc.Phase != impl.PhaseClimbing || wc.X != 100 || wc.Y != 0 {
		rep.fail("promote-wc", fmt.Sprintf("wc=%+v", wc))
	} else {
		rep.pass("chain-promotion-wc", "wc promoted at frame 4 with zero delay")
	}
	sampleWaiters("after-promote-wc", frame, "wd")

	advance(5)
	if _, err := a.Leave("wc", 0); err != nil {
		rep.fail("leave-wc", err.Error())
		return rep
	}
	wd, _ := a.Entity("wd")
	if wd.Phase != impl.PhaseClimbing || wd.X != 100 || wd.Y != 0 {
		rep.fail("promote-wd", fmt.Sprintf("wd=%+v", wd))
	} else {
		rep.pass("chain-promotion-wd", "wd promoted at frame 5 with zero delay")
	}

	advance(6)
	if _, err := a.Leave("wd", 11); err != nil {
		rep.fail("leave-wd", err.Error())
		return rep
	}
	if ws, _ := a.Waiters(L1); len(ws) != 0 {
		rep.fail("queue-drained", fmt.Sprintf("waiters=%v", ws))
	}
	if used, _ := a.QuotaUsed(L1); used != 0 {
		rep.fail("final-used", fmt.Sprintf("used=%d want 0", used))
	}

	snapTotal := 0
	moveTotal := 0
	for _, id := range []string{"wb", "wc", "wd"} {
		snapTotal += waiterSnapSamples[id]
		moveTotal += waiterMoveSamples[id]
	}
	rep.metric("waiter_snap_while_waiting", int64(snapTotal))
	rep.metric("waiter_position_changes_while_waiting", int64(moveTotal))
	rep.metric("max_promotion_delay_frames", int64(maxDelay))
	if snapTotal != 0 {
		rep.fail("waiter-snap-count", fmt.Sprintf("waiters were snapped %d times before promotion", snapTotal))
	} else {
		rep.pass("waiters-snapped-zero-times", "every waiter stayed at its spawn X until its promotion frame")
	}
	if moveTotal != 0 {
		rep.fail("waiter-early-move", fmt.Sprintf("waiters moved %d times before slot release", moveTotal))
	} else {
		rep.pass("waiters-no-early-position-change", "sampled positions unchanged while PhaseWaiting")
	}
	if maxDelay != 0 {
		rep.fail("promotion-delay", fmt.Sprintf("max delay %d frames, want 0", maxDelay))
	} else {
		rep.pass("promotion-delay-threshold", "all promotions occur in the same frame as the slot free")
	}

	// ---------- Quota cap adjudication (config ceiling <= 2) ----------
	a2 := impl.NewLadderClimbArbiter(cfgAcceptance())
	capSpec := impl.LadderSpec{ID: "CAP3", CenterX: 0, BottomY: 0, TopY: 10, Quota: 3}
	if err := a2.AddLadder(capSpec); err != nil {
		rep.fail("add-cap3", err.Error())
	} else if ls, err := a2.Ladder("CAP3"); err != nil || ls.Quota != 2 {
		rep.fail("quota-cap", fmt.Sprintf("ladder=%+v err=%v want effective quota 2", ls, err))
	} else {
		rep.pass("quota-adjudicated-to-ceiling", "spec Quota=3 adjudicated to effective Quota=2 (hard ceiling)")
	}
	for i, id := range []string{"c1", "c2", "c3"} {
		if err := a2.AddEntity(id, 0, 0); err != nil {
			rep.fail("add-"+id, err.Error())
			return rep
		}
		st, err := a2.Enter(id, "CAP3")
		if err != nil {
			rep.fail("enter-cap-"+id, err.Error())
			return rep
		}
		if i < 2 && st.Phase != impl.PhaseClimbing {
			rep.fail("cap-slot-"+id, fmt.Sprintf("phase=%v want climbing", st.Phase))
		}
		if i == 2 && st.Phase != impl.PhaseWaiting {
			rep.fail("cap-third-queued", fmt.Sprintf("third entity phase=%v want waiting (no over-admit)", st.Phase))
		}
	}
	if used, _ := a2.QuotaUsed("CAP3"); used != 2 {
		rep.fail("cap-used", fmt.Sprintf("used=%d want exactly 2", used))
	} else {
		rep.pass("quota-never-exceeds-two", "three entrants yield exactly 2 occupants and 1 waiter")
	}

	// ---------- Frame-driven release promotes same frame (quota 2) ----------
	a3 := impl.NewLadderClimbArbiter(cfgAcceptance())
	const L2 = "L2"
	spec2 := impl.LadderSpec{ID: L2, CenterX: 200, BottomY: 10, TopY: 90, Quota: 2}
	if err := a3.AddLadder(spec2); err != nil {
		rep.fail("setup-ladder-L2", err.Error())
		return rep
	}
	if _, err := a3.SetExitClearance(L2, true); err != nil {
		rep.fail("clear-L2", err.Error())
		return rep
	}
	for id, x := range map[string]int{"p1": 200, "p2": 200, "q1": 215, "q2": 180} {
		if err := a3.AddEntity(id, x, 10); err != nil {
			rep.fail("setup-L2-"+id, err.Error())
			return rep
		}
	}
	if _, err := a3.Enter("p1", L2); err != nil {
		rep.fail("enter-p1", err.Error())
		return rep
	}
	if _, err := a3.Enter("p2", L2); err != nil {
		rep.fail("enter-p2", err.Error())
		return rep
	}
	if st, err := a3.Enter("q1", L2); err != nil || st.Phase != impl.PhaseWaiting {
		rep.fail("queue-q1", fmt.Sprintf("st=%+v err=%v", st, err))
		return rep
	}
	if st, err := a3.Enter("q2", L2); err != nil || st.Phase != impl.PhaseWaiting {
		rep.fail("queue-q2", fmt.Sprintf("st=%+v err=%v", st, err))
		return rep
	}
	// Drive p1 to the top with zero-interval repeated calls; each step clamps.
	maxStep := 0
	prev, _ := a3.Entity("p1")
	for i := 0; i < 25; i++ {
		st, err := a3.Climb("p1", 1, 80)
		if err != nil {
			rep.fail("climb-p1-"+fmt.Sprint(i), err.Error())
			return rep
		}
		delta := st.Progress - prev.Progress
		if delta > maxStep {
			maxStep = delta
		}
		if delta > 4 {
			rep.fail("step-cap-p1", fmt.Sprintf("call %d advanced %d units (>4)", i, delta))
		}
		if st.Progress < 0 || st.Progress > 80 {
			rep.fail("progress-range-p1", fmt.Sprintf("progress=%d outside [0,80]", st.Progress))
		}
		tr.row(traceRow{Kind: "sample", Frame: 10, Op: "climb-p1", Entity: "p1", Phase: st.Phase.String(), X: st.X, Y: st.Y, Progress: st.Progress})
		prev = st
		if st.Phase == impl.PhaseMantle || st.Phase == impl.PhaseTopWait {
			break
		}
	}
	rep.metric("max_step_quota2_mantle_run", int64(maxStep))
	if prev.Phase != impl.PhaseMantle || prev.Progress != 80 {
		rep.fail("p1-reaches-mantle", fmt.Sprintf("p1 final=%+v want mantle@80", prev))
	}
	if err := a3.AdvanceTo(11); err != nil {
		rep.fail("advance-11", err.Error())
		return rep
	}
	p1After, _ := a3.Entity("p1")
	q1After, _ := a3.Entity("q1")
	l2State, _ := a3.Ladder(L2)
	tr.row(traceRow{Kind: "event", Frame: 11, Op: "mantle-complete+promote", Entity: "p1", Phase: p1After.Phase.String(), Y: p1After.Y})
	tr.row(traceRow{Kind: "event", Frame: 11, Op: "promote", Entity: "q1", Phase: q1After.Phase.String(), X: q1After.X})
	if p1After.Phase != impl.PhaseFree || p1After.Y != 91 {
		rep.fail("mantle-completion", fmt.Sprintf("p1=%+v want free y=91", p1After))
	}
	if q1After.Phase != impl.PhaseClimbing || q1After.X != 200 || q1After.Y != 10 {
		rep.fail("frame-release-promotion", fmt.Sprintf("q1=%+v want climbing snapped@(200,10)", q1After))
	} else {
		rep.pass("frame-slot-release-zero-delay", "mantle completion inside AdvanceTo(11) freed a slot and q1 filled it at frame 11")
	}
	if l2State.Used != 2 {
		rep.fail("l2-used-after-promote", fmt.Sprintf("used=%d want 2", l2State.Used))
	}
	// Release p2 (still at base) -> q2 promoted same frame.
	if _, err := a3.Leave("p2", 0); err != nil {
		rep.fail("leave-p2", err.Error())
		return rep
	}
	q2After, _ := a3.Entity("q2")
	if q2After.Phase != impl.PhaseClimbing || q2After.X != 200 {
		rep.fail("promote-q2", fmt.Sprintf("q2=%+v", q2After))
	} else {
		rep.pass("second-quota-chain", "quota-2 segment refills both slots through queue in order")
	}

	// ---------- Target 2: climb efficiency + mantle frame budget ----------
	runEfficiency(rep, tr)
	runTopRetryAfterBudget(rep)

	return rep
}

// runTopRetryAfterBudget covers the interleaving where a blocked top wait
// exhausts its budget and reverts to Climbing at the top; opening the exit
// must still dispatch the mantle promptly.
func runTopRetryAfterBudget(rep *Report) {
	a := impl.NewLadderClimbArbiter(cfgAcceptance())
	const R = "R"
	if err := a.AddLadder(impl.LadderSpec{ID: R, CenterX: 0, BottomY: 0, TopY: 40, Quota: 1}); err != nil {
		rep.fail("retry-setup", err.Error())
		return
	}
	if err := a.AddEntity("r", 0, 0); err != nil {
		rep.fail("retry-add", err.Error())
		return
	}
	if _, err := a.Enter("r", R); err != nil {
		rep.fail("retry-enter", err.Error())
		return
	}
	for i := 0; i < 20; i++ {
		st, err := a.Climb("r", 1, 40)
		if err != nil {
			rep.fail("retry-climb", err.Error())
			return
		}
		if st.Phase == impl.PhaseTopWait {
			break
		}
	}
	if err := a.AdvanceTo(3); err != nil {
		rep.fail("retry-adv3", err.Error())
		return
	}
	if st, _ := a.Entity("r"); st.Phase != impl.PhaseTopWait {
		rep.fail("retry-wait-at-3", fmt.Sprintf("phase=%v want top-wait", st.Phase))
	}
	if err := a.AdvanceTo(4); err != nil {
		rep.fail("retry-adv4", err.Error())
		return
	}
	parked, _ := a.Entity("r")
	if parked.Phase != impl.PhaseClimbing || parked.Progress != 40 {
		rep.fail("retry-parked", fmt.Sprintf("state=%+v want climbing at progress 40 after budget", parked))
	} else {
		rep.pass("top-wait-budget-reverts-to-climbing", "after TopWaitFrames=3 the climber parks at the top as climbing (retry-ready)")
	}
	if ls, err := a.SetExitClearance(R, true); err != nil || !ls.ExitClaimed {
		rep.fail("retry-open", fmt.Sprintf("ladder=%+v err=%v want claim", ls, err))
		return
	}
	mantleStart := a.Frame()
	mantling, _ := a.Entity("r")
	if mantling.Phase != impl.PhaseMantle {
		rep.fail("retry-dispatch", fmt.Sprintf("after clearance phase=%v want mantle", mantling.Phase))
		return
	}
	if err := a.AdvanceTo(mantleStart + 1); err != nil {
		rep.fail("retry-complete-adv", err.Error())
		return
	}
	done, _ := a.Entity("r")
	duration := (mantleStart + 1) - mantleStart
	rep.metric("top_retry_mantle_frames", int64(duration))
	if done.Phase != impl.PhaseFree || done.Y != 41 || duration > 6 {
		rep.fail("retry-complete", fmt.Sprintf("done=%+v duration=%d", done, duration))
	} else {
		rep.pass("budget-expired-top-still-mantles-fast", fmt.Sprintf("clearance dispatch + mantle settled in %d frame(s)", duration))
	}
}

// runEfficiency samples per-frame steps, progress bounds and mantle duration
// on a height-40 segment with the acceptance cap of 4.
func runEfficiency(rep *Report, tr *tracer) {
	a := impl.NewLadderClimbArbiter(cfgAcceptance())
	const E = "E"
	spec := impl.LadderSpec{ID: E, CenterX: 50, BottomY: 0, TopY: 40, Quota: 1}
	if err := a.AddLadder(spec); err != nil {
		rep.fail("eff-setup-ladder", err.Error())
		return
	}
	if _, err := a.SetExitClearance(E, true); err != nil {
		rep.fail("eff-clear", err.Error())
		return
	}
	if err := a.AddEntity("e", 50, 0); err != nil {
		rep.fail("eff-add", err.Error())
		return
	}
	st, err := a.Enter("e", E)
	if err != nil {
		rep.fail("eff-enter", err.Error())
		return
	}

	maxStep := 0
	rangeViolations := 0
	steps := 0
	// Explicit clamp probe: requested 100 must become exactly the cap 4.
	st, err = a.Climb("e", 1, 100)
	if err != nil {
		rep.fail("eff-clamp-probe", err.Error())
		return
	}
	if d := st.Progress - 0; d != 4 {
		rep.fail("clamp-exact-cap", fmt.Sprintf("requested 100 moved %d want 4", d))
	}
	maxStep = maxInt(maxStep, st.Progress)
	if st.Progress < 0 || st.Progress > 40 {
		rangeViolations++
	}
	steps++

	// Deterministic pseudo-random input intervals/distances (includes huge and
	// tiny requests) while advancing one logical frame per climb tick.
	rng := newDeterministicRNG(20261209)
	frame := 0
	mantleStartFrame := -1
	mantleDoneFrame := -1
	for tick := 1; tick <= 80; tick++ {
		frame = tick
		if err := a.AdvanceTo(frame); err != nil {
			rep.fail("eff-advance", err.Error())
			return
		}
		before, _ := a.Entity("e")
		// A mantle started on the previous tick settles inside this tick's
		// AdvanceTo; capture the completion frame before any further action.
		if before.Phase == impl.PhaseFree && before.Y == 41 && mantleStartFrame >= 0 && mantleDoneFrame < 0 {
			mantleDoneFrame = frame
			break
		}
		if before.Phase == impl.PhaseFree {
			break
		}
		distance := 1 + int(rng.Uint32()%20)
		// Upward-only for the efficiency timing run; random-direction fuzzing
		// is covered by the concurrent stress and boundary checks.
		st, err = a.Climb("e", 1, distance)
		if err != nil {
			// Phase may have changed to mantle/top-wait; stop climbing.
			if st.Phase == impl.PhaseMantle || st.Phase == impl.PhaseTopWait {
				st, _ = a.Entity("e")
			} else {
				rep.fail("eff-climb", fmt.Sprintf("tick=%d dist=%d err=%v", tick, distance, err))
				return
			}
		}
		delta := st.Progress - before.Progress
		if delta > maxStep {
			maxStep = delta
		}
		if delta > 4 {
			rep.fail("step-threshold", fmt.Sprintf("tick=%d advanced %d units (>4), req=%d", tick, delta, distance))
		}
		if st.Progress < 0 || st.Progress > 40 {
			rangeViolations++
			rep.fail("progress-range", fmt.Sprintf("progress=%d outside [0,40]", st.Progress))
		}
		steps++
		tr.row(traceRow{Kind: "sample", Frame: frame, Op: "eff-climb", Entity: "e", Phase: st.Phase.String(), X: st.X, Y: st.Y, Progress: st.Progress, Note: fmt.Sprintf("req=%d delta=%d", distance, delta)})
		if st.Phase == impl.PhaseMantle && mantleStartFrame < 0 {
			mantleStartFrame = frame
		}
	}
	rep.metric("efficiency_climb_calls", int64(steps))
	rep.metric("efficiency_max_step_units", int64(maxStep))
	rep.metric("efficiency_progress_range_violations", int64(rangeViolations))
	if maxStep <= 4 {
		rep.pass("per-frame-step-le-4", fmt.Sprintf("max observed single-call advance = %d units", maxStep))
	}
	if rangeViolations == 0 {
		rep.pass("progress-within-segment", "every sampled Progress stayed in [0, Height=40]")
	}

	// The loop's final AdvanceTo may have completed the mantle on the tick
	// after start; compute duration from sampled frames.
	if mantleStartFrame >= 0 && mantleDoneFrame >= 0 {
		duration := mantleDoneFrame - mantleStartFrame
		rep.metric("mantle_duration_frames_clear_exit", int64(duration))
		if duration <= 6 {
			rep.pass("mantle-completes-within-6-frames", fmt.Sprintf("clear-exit mantle took %d frame(s) from start to standing Y=41", duration))
		} else {
			rep.fail("mantle-frame-budget", fmt.Sprintf("mantle took %d frames (>6)", duration))
		}
	} else {
		// Fall back: drive one explicit clear-exit traverse and time it.
		rep.fail("mantle-timing", fmt.Sprintf("start=%d done=%d (loop did not capture completion)", mantleStartFrame, mantleDoneFrame))
	}

	// ---------- Blocked top: no illegal mantle; reactive completion <=6 ----
	runBlockedTopTiming(rep, tr)
}

func runBlockedTopTiming(rep *Report, tr *tracer) {
	a := impl.NewLadderClimbArbiter(cfgAcceptance())
	const B = "B"
	if err := a.AddLadder(impl.LadderSpec{ID: B, CenterX: 7, BottomY: 0, TopY: 40, Quota: 1}); err != nil {
		rep.fail("blocked-setup", err.Error())
		return
	}
	if err := a.AddEntity("b", 7, 0); err != nil {
		rep.fail("blocked-add", err.Error())
		return
	}
	if _, err := a.Enter("b", B); err != nil {
		rep.fail("blocked-enter", err.Error())
		return
	}
	// Reach the top one capped step per logical tick with the exit blocked.
	topFrame := -1
	for tick := 1; tick <= 15; tick++ {
		if err := a.AdvanceTo(tick); err != nil {
			rep.fail("blocked-adv-climb", err.Error())
			return
		}
		st, err := a.Climb("b", 1, 40)
		if err != nil {
			rep.fail("blocked-climb", err.Error())
			return
		}
		if st.Phase == impl.PhaseTopWait {
			topFrame = tick
			tr.row(traceRow{Kind: "event", Frame: tick, Op: "top-wait-blocked", Entity: "b", Phase: st.Phase.String(), Progress: st.Progress})
			break
		}
	}
	st, _ := a.Entity("b")
	if st.Phase != impl.PhaseTopWait {
		rep.fail("blocked-no-mantle", fmt.Sprintf("at blocked top phase=%v want top-wait (must not mantle without space)", st.Phase))
	} else {
		rep.pass("blocked-top-does-not-mantle", "exitClear=false keeps the climber in top-wait instead of翻越")
	}

	// Wait one tick inside the TopWait budget, spend another tick, then open
	// the exit at tick topFrame+2; the mantle must settle on the next tick.
	if err := a.AdvanceTo(topFrame + 1); err != nil {
		rep.fail("blocked-adv11", err.Error())
		return
	}
	if err := a.AdvanceTo(topFrame + 2); err != nil {
		rep.fail("blocked-adv12", err.Error())
		return
	}
	if ls, err := a.SetExitClearance(B, true); err != nil || !ls.ExitClear || !ls.ExitClaimed {
		rep.fail("open-exit", fmt.Sprintf("ladder=%+v err=%v want clear+claimed mantle", ls, err))
		return
	}
	mantleStart := a.Frame()
	st, _ = a.Entity("b")
	if st.Phase != impl.PhaseMantle {
		rep.fail("reactive-mantle-start", fmt.Sprintf("after clearance phase=%v want mantle", st.Phase))
	}
	doneFrame := mantleStart + 1
	if err := a.AdvanceTo(doneFrame); err != nil {
		rep.fail("blocked-adv13", err.Error())
		return
	}
	st, _ = a.Entity("b")
	duration := doneFrame - mantleStart
	topToFree := doneFrame - topFrame
	rep.metric("blocked_reactive_mantle_frames", int64(duration))
	rep.metric("blocked_top_to_free_frames", int64(topToFree))
	tr.row(traceRow{Kind: "event", Frame: doneFrame, Op: "blocked-mantle-done", Entity: "b", Phase: st.Phase.String(), Y: st.Y})
	if st.Phase != impl.PhaseFree || st.Y != 41 {
		rep.fail("blocked-mantle-complete", fmt.Sprintf("b=%+v want free y=41", st))
	}
	if duration <= 6 && topToFree <= 6 {
		rep.pass("blocked-top-recovery-within-6-frames", fmt.Sprintf("mantle=%d frame(s), top→free=%d frames", duration, topToFree))
	} else {
		rep.fail("blocked-mantle-budget", fmt.Sprintf("mantle=%d topToFree=%d (budget 6)", duration, topToFree))
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// deterministicRNG is a tiny xorshift so runs are reproducible.
type deterministicRNG struct{ state uint32 }

func newDeterministicRNG(seed int64) *deterministicRNG {
	return &deterministicRNG{state: uint32(seed) | 1}
}

func (r *deterministicRNG) Uint32() uint32 {
	x := r.state
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	r.state = x
	return x
}

func main() {
	mode := flag.String("mode", "all", "run mode: all|targets|snapshot|boundary|stress|bugdemo")
	trace := flag.String("trace", "", "write JSONL sampling trace to this path")
	workers := flag.Int("workers", 32, "stress worker count")
	iters := flag.Int("iters", 2000, "iterations per stress worker (fixed mode)")
	seconds := flag.Int("seconds", 0, "stress duration in seconds (overrides -iters when >0)")
	flag.Parse()

	failed := false
	run := func(name string, fn func() *Report) {
		rep := fn()
		rep.print()
		if !rep.OK {
			failed = true
		}
	}

	switch *mode {
	case "targets":
		run("acceptance-targets", func() *Report { return RunTargets(*trace) })
	case "snapshot":
		run("snapshot-restore", RunSnapshotChecks)
	case "boundary":
		run("boundary-error-matrix", RunBoundaryChecks)
	case "contention":
		run("quota-entry-contention", RunQuotaContention)
	case "stress":
		var dur time.Duration
		if *seconds > 0 {
			dur = time.Duration(*seconds) * time.Second
		}
		run("concurrent-stress", func() *Report { return RunStress(*workers, *iters, dur) })
	case "bugdemo":
		run("bug-model-detector-selfcheck", RunBugDemo)
	case "all":
		run("acceptance-targets", func() *Report { return RunTargets(*trace) })
		run("snapshot-restore", RunSnapshotChecks)
		run("boundary-error-matrix", RunBoundaryChecks)
		run("quota-entry-contention", RunQuotaContention)
		var dur time.Duration
		if *seconds > 0 {
			dur = time.Duration(*seconds) * time.Second
		}
		run("concurrent-stress", func() *Report { return RunStress(*workers, *iters, dur) })
		run("bug-model-detector-selfcheck", RunBugDemo)
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", *mode)
		os.Exit(2)
	}
	if failed {
		os.Exit(1)
	}
	fmt.Println("\nALL VERIFICATION MODES PASSED")
}
