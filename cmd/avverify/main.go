// Command avverify is the terminal acceptance harness for the codec mode
// redundancy state machine (batch67-go-game-av-07). It drives the real
// implementation through the public API under the incident stream shape
// (speech/music junction churn), lossy weak networks, multi-seed sweeps,
// concurrent storms and long runs, and reports the quantitative thresholds:
//
//   - goal 1: every observation window has <= SwitchesPerWindow (acceptance
//     profile uses 1) actual switches and the lock period has 0;
//   - goal 2: decision->effective latency <= LockFrames+1 and zero repeated
//     samples at switch points (exact canonical stream equality);
//   - stability: concurrent access is race-free/deadlock-free, no goroutine
//     leak and snapshot state stays bounded on long streams;
//   - recovery: a lost mode-ID frame is concealed only within ConcealLimit,
//     then silenced, and a later mode ID resets immediately.
//
// The repro/sensitivity section also runs deliberately defective baseline
// models so the metric detectors are proven to fire on the original failure
// signatures (decision churn, redundancy not dropped, sticky conceal).
package main

import (
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"runtime"
	"runtime/trace"
	"sync"
	"time"

	impl "gsb/batch67-go-game-av-07"
)

type report struct {
	w        io.Writer
	checks   int
	failures []string
}

func newReport(w io.Writer) *report { return &report{w: w} }

func (r *report) okf(format string, args ...any) {
	r.checks++
	fmt.Fprintf(r.w, "  PASS  "+format+"\n", args...)
}

func (r *report) failf(format string, args ...any) {
	r.checks++
	msg := fmt.Sprintf(format, args...)
	r.failures = append(r.failures, msg)
	fmt.Fprintf(r.w, "  FAIL  %s\n", msg)
}

func (r *report) infof(format string, args ...any) {
	fmt.Fprintf(r.w, "  INFO  "+format+"\n", args...)
}

func (r *report) section(name string) {
	fmt.Fprintf(r.w, "\n==== %s ====\n", name)
}

func strictCfg() impl.ModeConfig {
	return impl.ModeConfig{
		WindowFrames:      5,
		LockFrames:        3,
		SwitchesPerWindow: 1,
		RedundancyBytes:   6,
		ConcealLimit:      2,
		InitialMode:       impl.ModeSpeech,
	}
}

func main() {
	mode := flag.String("mode", "all", "one of: all, repro, accept, weak, stress, mem, sensitivity")
	seed := flag.Int64("seed", 20261209, "primary deterministic seed")
	seeds := flag.Int("seeds", 8, "number of seeds in the multi-seed sweep")
	frames := flag.Int("frames", 600, "frames per churn run")
	workers := flag.Int("workers", 16, "concurrent stress workers")
	cycles := flag.Int("cycles", 300, "lifecycle frames per independent stress worker")
	tracePath := flag.String("trace", "", "write a runtime execution trace to this path")
	eventsPath := flag.String("events", "artifacts/av_events.jsonl", "write JSONL frame events here (empty disables)")
	reportPath := flag.String("report", "", "also tee the full report to this file")
	flag.Parse()

	var writers []io.Writer
	writers = append(writers, os.Stdout)
	if *reportPath != "" {
		if err := os.MkdirAll(dirOf(*reportPath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "create report dir: %v\n", err)
			os.Exit(2)
		}
		f, err := os.Create(*reportPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create report: %v\n", err)
			os.Exit(2)
		}
		defer f.Close()
		writers = append(writers, f)
	}
	rep := newReport(io.MultiWriter(writers...))

	if *tracePath != "" {
		if err := os.MkdirAll(dirOf(*tracePath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "create trace dir: %v\n", err)
			os.Exit(2)
		}
		tf, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create trace: %v\n", err)
			os.Exit(2)
		}
		if err := trace.Start(tf); err != nil {
			fmt.Fprintf(os.Stderr, "trace start: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			trace.Stop()
			tf.Close()
			fmt.Printf("trace written to %s\n", *tracePath)
		}()
	}

	started := time.Now()
	rep.infof("av07 codec-mode redundancy acceptance harness; mode=%s seed=%d frames=%d workers=%d", *mode, *seed, *frames, *workers)

	switch *mode {
	case "all":
		runRepro(rep, *frames, *seed)
		runAccept(rep, *frames, *seed, *seeds, *eventsPath)
		runWeak(rep, *seed, *eventsPath)
		runStress(rep, *workers, *cycles)
		runMem(rep)
	case "repro":
		runRepro(rep, *frames, *seed)
	case "accept":
		runAccept(rep, *frames, *seed, *seeds, *eventsPath)
	case "weak":
		runWeak(rep, *seed, *eventsPath)
	case "stress":
		runStress(rep, *workers, *cycles)
	case "mem":
		runMem(rep)
	case "sensitivity":
		runSensitivity(rep, *frames, *seed)
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", *mode)
		os.Exit(2)
	}

	fmt.Fprintf(rep.w, "\n==== summary: %d checks, %d failures, elapsed %s ====\n",
		rep.checks, len(rep.failures), time.Since(started).Round(time.Millisecond))
	for _, failure := range rep.failures {
		fmt.Fprintf(rep.w, "  - %s\n", failure)
	}
	if len(rep.failures) != 0 {
		fmt.Fprintln(rep.w, "ACCEPTANCE FAILED")
		os.Exit(1)
	}
	fmt.Fprintln(rep.w, "ALL ACCEPTANCE CHECKS PASSED")
}

func dirOf(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			if i == 0 {
				return "/"
			}
			return path[:i]
		}
	}
	return "."
}

// checkThresholds applies the two acceptance goals to one real run.
func checkThresholds(r *report, label string, cfg impl.ModeConfig, m RunMetrics) {
	if m.MaxFixedWindowSwitches > cfg.SwitchesPerWindow {
		r.failf("[%s] max fixed-window switches=%d > cap=%d", label, m.MaxFixedWindowSwitches, cfg.SwitchesPerWindow)
	} else {
		r.okf("[%s] goal1 fixed observation windows: max switches/window=%d (cap %d), total=%d, peak/sec=%d",
			label, m.MaxFixedWindowSwitches, cfg.SwitchesPerWindow, len(m.SwitchSeqs), m.PeakSwitchesPerSecond)
	}
	if m.MaxSlidingSpanSwitches > cfg.SwitchesPerWindow {
		r.failf("[%s] max sliding W-span switches=%d > cap=%d", label, m.MaxSlidingSpanSwitches, cfg.SwitchesPerWindow)
	} else {
		r.okf("[%s] goal1 sliding windows: max switches/W-span=%d", label, m.MaxSlidingSpanSwitches)
	}
	if m.LockViolations != 0 {
		r.failf("[%s] lock violations=%d (switches=%v)", label, m.LockViolations, m.SwitchSeqs)
	} else {
		r.okf("[%s] goal1 lock: 0 switches within LockFrames=%d of any switch", label, cfg.LockFrames)
	}
	if m.SeamDuplicateSamples != 0 {
		r.failf("[%s] goal2 seam duplicate samples=%d", label, m.SeamDuplicateSamples)
	} else {
		r.okf("[%s] goal2 continuity: 0 repeated samples at switch points (redundancy dropped=%d)", label, m.RedundancyDropped)
	}
	if m.StreamMismatchAt >= 0 || m.PlayedLen != m.CanonicalLen {
		r.failf("[%s] stream continuity mismatch at sample %d: played=%d canonical=%d", label, m.StreamMismatchAt, m.PlayedLen, m.CanonicalLen)
	} else {
		r.okf("[%s] goal2 exact sample timeline match: %d bytes decoded == %d canonical fresh bytes", label, m.PlayedLen, m.CanonicalLen)
	}
	if m.ModeTimelineContradict != 0 {
		r.failf("[%s] header/playback mode contradictions=%d", label, m.ModeTimelineContradict)
	} else {
		r.okf("[%s] header fields and decoder state agree on every delivered switch frame", label)
	}
	r.infof("[%s] deferred plans=%d max defer gap=%d frames; conceal frames=%d silence=%d resets=%d recovered=%d losses=%d max loss streak=%d",
		label, m.DeferredPlans, m.MaxDeferGap, m.ConcealedFrames, m.SilencedFrames, m.ResetCount, m.RecoveredCount, m.LossCount, m.MaxConcealRun)
}

func runSensitivity(r *report, frames int, seed int64) {
	r.section("sensitivity: defect-class detectors vs deliberately broken baselines")
	nb := runNaiveBaseline(frames, seed)
	r.infof("naive per-frame encoder: switches=%d peak=%d/s at %v", len(nb.Switches), nb.PeakPerSecond, nb.Switches)
	if nb.PeakPerSecond < 5 {
		r.failf("baseline fixture degenerate: naive peak switches/s=%d", nb.PeakPerSecond)
	} else {
		r.okf("decision-window defect reproduced: naive encoder flips %d times in the busiest second (threshold is <=1/window)", nb.PeakPerSecond)
	}
	if nb.SeamDuplicateBytes <= 0 {
		r.failf("redundancy defect not reproduced: seam duplicates=0")
	} else {
		r.okf("redundancy-drop defect reproduced: naive decoder emits %d repeated tail bytes at switch points", nb.SeamDuplicateBytes)
	}
	if !nb.UnboundedConceal || nb.StuckModeAfterID != impl.ModeSpeech || !nb.RecoveryIDDelivered {
		r.failf("conceal/latch baseline fixture inconsistent: %+v", nb)
	} else {
		r.okf("conceal-count/latch defect reproduced: sticky decoder conceals %d consecutive losses with no limit and stays %v after the music mode id", nb.ConcealRun, nb.StuckModeAfterID)
	}
}

func runRepro(r *report, frames int, seed int64) {
	runSensitivity(r, frames, seed)
	r.section("reproduction -> real implementation on the identical incident stream")
	cfg := strictCfg()
	events := make([]Event, 0, frames)
	_, metrics, _ := driveChurn(cfg, frames, seed, nil, func(ev Event) { events = append(events, ev) })
	checkThresholds(r, "repro-real", cfg, metrics)
	// The fixed acceptance profile itself must satisfy the latency bound on the
	// canonical deferral timeline (separate dedicated scenario below).
	runLatencyScenarios(r)
	_ = events
}

func runLatencyScenarios(r *report) {
	r.section("goal2 latency: decision -> effective bounded by LockFrames+1")

	// Scenario A: exact RateCap/Deferred timeline from the public contract,
	// LockFrames=0 -> the cap-deferred request at frame 9 lands at frame 10.
	c := impl.NewCodecModeRedundancy(impl.ModeConfig{WindowFrames: 4, SwitchesPerWindow: 1, InitialMode: impl.ModeSpeech})
	feed := func(id int, music bool) impl.FramePlan {
		f := speechFeature(id)
		if music {
			f = musicFeature(id)
		}
		p, err := c.Observe(f)
		if err != nil {
			panic(err)
		}
		return p
	}
	for id := 1; id <= 8; id++ {
		feed(id, id >= 4 && id <= 6)
	}
	d := feed(9, false)
	land := feed(10, false)
	if !d.Deferred || d.Switch {
		r.failf("latencyA frame9 plan=%+v want deferred", d)
	} else if !land.Switch || land.Mode != impl.ModeSpeech {
		r.failf("latencyA frame10 plan=%+v want speech switch", land)
	} else if gap := 10 - 9; gap > c.Config().LockFrames+1 {
		r.failf("latencyA defer gap=%d > L+1=%d", gap, c.Config().LockFrames+1)
	} else {
		r.okf("latencyA cap deferral lands in %d frame(s) <= LockFrames+1=%d", gap, c.Config().LockFrames+1)
	}

	// Scenario B: a change request raised inside a LockFrames=3 hold lands at
	// the first frame after the hold; measured decision(seq5)->effect(seq7).
	c2 := impl.NewCodecModeRedundancy(impl.ModeConfig{WindowFrames: 2, LockFrames: 3, SwitchesPerWindow: 2, InitialMode: impl.ModeSpeech})
	obs := func(id int, music bool) impl.FramePlan {
		f := speechFeature(id)
		if music {
			f = musicFeature(id)
		}
		p, err := c2.Observe(f)
		if err != nil {
			panic(err)
		}
		return p
	}
	obs(1, false)
	obs(2, true)
	s3 := obs(3, true)
	obs(4, true)
	p5 := obs(5, false)
	p6 := obs(6, false)
	p7 := obs(7, false)
	if !s3.Switch || s3.Mode != impl.ModeMusic {
		r.failf("latencyB seq3=%+v want music switch", s3)
	}
	if p5.Switch || p6.Switch {
		r.failf("latencyB lock leaked a switch at seq5/6: %+v %+v", p5, p6)
	}
	if !p7.Switch || p7.Mode != impl.ModeSpeech {
		r.failf("latencyB seq7=%+v want speech switch after lock", p7)
	} else if gap := 7 - 5; gap > c2.Config().LockFrames+1 {
		r.failf("latencyB decision->effect gap=%d > L+1=%d", gap, c2.Config().LockFrames+1)
	} else {
		r.okf("latencyB lock-held decision lands in %d frames <= LockFrames+1=%d (lock period 0 switches)", gap, c2.Config().LockFrames+1)
	}

	// Scenario C: every emitted switch takes effect at the decoder in the same
	// frame id when the packet is delivered (zero pipeline skew).
	c3 := impl.NewCodecModeRedundancy(strictCfg())
	rngC := newRand(99)
	for id := 1; id <= 200; id++ {
		f := churnFeature(id, rngC)
		f.FrameID = id
		p, err := c3.Observe(f)
		if err != nil {
			panic(err)
		}
		pkt := impl.FramePacket{FrameID: id, Mode: p.Mode, HasModeID: id == 1 || p.Switch, Switch: p.Switch, SwitchPoint: p.SwitchPoint, Redundancy: p.Redundancy, Payload: append(append([]byte{}, p.Redundancy...), byte(id))}
		res, err := c3.Decode(pkt)
		if err != nil {
			panic(err)
		}
		if p.Switch && res.Mode != p.Mode {
			r.failf("latencyC seq%d decoder mode %v != plan %v", id, res.Mode, p.Mode)
			return
		}
	}
	r.okf("latencyC all delivered switches effective on the same frame (0 extra frames)")
}

func newRand(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

func runAccept(r *report, frames int, seed int64, seedCount int, eventsPath string) {
	r.section("acceptance: threshold gates across seed/config sweep")
	cfg := strictCfg()

	var primaryEvents []Event
	for i := 0; i < seedCount; i++ {
		s := seed + int64(i*1009)
		var events []Event
		_, m, _ := driveChurn(cfg, frames, s, nil, func(ev Event) { events = append(events, ev) })
		label := fmt.Sprintf("seed=%d", s)
		checkThresholds(r, label, cfg, m)
		if i == 0 {
			primaryEvents = events
		}
	}
	if eventsPath != "" && len(primaryEvents) > 0 {
		if err := writeJSONLEvents(eventsPath, primaryEvents); err != nil {
			r.failf("write events %s: %v", eventsPath, err)
		} else {
			r.okf("sampled %d frame events -> %s", len(primaryEvents), eventsPath)
		}
	}

	// Config matrix: different window/lock shapes must all keep the invariants.
	matrix := []impl.ModeConfig{
		{WindowFrames: 4, LockFrames: 2, SwitchesPerWindow: 1, RedundancyBytes: 2, ConcealLimit: 2, InitialMode: impl.ModeSpeech},
		{WindowFrames: 8, LockFrames: 4, SwitchesPerWindow: 1, RedundancyBytes: 8, ConcealLimit: 3, InitialMode: impl.ModeSpeech},
		{WindowFrames: 10, LockFrames: 2, SwitchesPerWindow: 1, RedundancyBytes: 4, ConcealLimit: 1, InitialMode: impl.ModeMusic},
		{WindowFrames: 3, LockFrames: 5, SwitchesPerWindow: 2, RedundancyBytes: 3, ConcealLimit: 4, InitialMode: impl.ModeMusic},
	}
	for i, mc := range matrix {
		_, m, _ := driveChurn(mc, frames, seed+int64(500+i), nil, nil)
		label := fmt.Sprintf("matrix#%d W=%d L=%d C=%d init=%v", i, mc.WindowFrames, mc.LockFrames, mc.SwitchesPerWindow, mc.InitialMode)
		checkThresholds(r, label, mc, m)
	}
	runLatencyScenarios(r)
}

func runWeak(r *report, seed int64, eventsPath string) {
	r.section("weak network: mode-ID loss, bounded conceal, immediate reset")
	runScriptedWeak(r)

	// Randomized loss sweep over the churn stream with the strict profile.
	cfg := strictCfg()
	var events []Event
	lossFn := func(seq int, plan impl.FramePlan, lr *rand.Rand) bool {
		// ~12% independent loss, plus 35% of switch (mode-id) frames.
		p := 0.12
		if plan.Switch {
			p = 0.35
		}
		return lr.Float64() < p
	}
	_, m, _ := driveChurn(cfg, 600, seed+11, lossFn, func(ev Event) { events = append(events, ev) })

	maxConcealedStreak := 0
	streak := 0
	modeIDContradictions := 0
	for _, ev := range events {
		if ev.Concealed {
			streak++
			if streak > maxConcealedStreak {
				maxConcealedStreak = streak
			}
		} else {
			streak = 0
		}
		if ev.HasModeID && !ev.Lost && ev.DecMode != ev.PktMode {
			modeIDContradictions++
		}
	}
	if maxConcealedStreak > cfg.ConcealLimit {
		r.failf("random weak run: consecutive concealed frames=%d > ConcealLimit=%d", maxConcealedStreak, cfg.ConcealLimit)
	} else {
		r.okf("random weak run: concealment streak max=%d <= ConcealLimit=%d (losses=%d, silences=%d)",
			maxConcealedStreak, cfg.ConcealLimit, m.LossCount, m.SilencedFrames)
	}
	if modeIDContradictions != 0 {
		r.failf("random weak run: %d delivered mode-id packets did not set DecoderMode", modeIDContradictions)
	} else {
		r.okf("random weak run: every delivered mode identifier is adopted in the same frame")
	}
	if m.ModeTimelineContradict != 0 {
		r.failf("random weak run header/playback contradictions=%d", m.ModeTimelineContradict)
	} else {
		r.okf("random weak run: switch header and playback state never contradict")
	}
	if eventsPath != "" {
		weakPath := stringsTrimSuffix(eventsPath, ".jsonl") + "_weak.jsonl"
		if err := writeJSONLEvents(weakPath, events); err != nil {
			r.failf("write weak events: %v", err)
		} else {
			r.okf("sampled %d weak-net events -> %s", len(events), weakPath)
		}
	}
}

func stringsTrimSuffix(s, suffix string) string {
	if len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix {
		return s[:len(s)-len(suffix)]
	}
	return s
}

// runScriptedWeak exercises the exact incident timeline: the S->M switch frame
// carrying the mode id is lost, conceal budget is exhausted to silence, then a
// late music mode id resets the decoder immediately.
func runScriptedWeak(r *report) {
	cfg := impl.ModeConfig{WindowFrames: 2, LockFrames: 0, SwitchesPerWindow: 1, RedundancyBytes: 2, ConcealLimit: 2, InitialMode: impl.ModeSpeech}
	c := impl.NewCodecModeRedundancy(cfg)
	// Drive encoder decisions for ids 1..3; the id-3 switch is the lost mode-id
	// frame. Decoder packets for ids 1..2 are delivered normally.
	_, err := c.Observe(speechFeature(1))
	if err != nil {
		panic(err)
	}
	if _, err := c.Decode(impl.FramePacket{FrameID: 1, Mode: impl.ModeSpeech, HasModeID: true, Payload: []byte{10, 11, 12}}); err != nil {
		panic(err)
	}
	p2, err := c.Observe(musicFeature(2))
	if err != nil {
		panic(err)
	}
	if _, err := c.Decode(impl.FramePacket{FrameID: 2, Mode: p2.Mode, Payload: []byte{13}}); err != nil {
		panic(err)
	}
	tail := []byte{11, 12, 99}
	p3, err := c.Observe(impl.FrameFeature{FrameID: 3, SpeechScore: 5, MusicScore: 95, Tail: tail})
	if err != nil {
		panic(err)
	}
	if !p3.Switch || p3.Mode != impl.ModeMusic || p3.SwitchPoint != 2 {
		r.failf("scripted weak: seq3 plan=%+v want music switch sp=2", p3)
	}
	lostSwitch, err := c.Decode(impl.FramePacket{FrameID: 3, Lost: true})
	if err != nil {
		panic(err)
	}
	if !lostSwitch.Concealed || lostSwitch.Mode != impl.ModeSpeech {
		r.failf("scripted weak: lost mode-id switch result=%+v want conceal under speech", lostSwitch)
	} else {
		r.okf("scripted weak: lost switch mode-id concealed under stale speech (bounded conceal starts)")
	}
	l4, err := c.Decode(impl.FramePacket{FrameID: 4, Lost: true})
	if err != nil {
		panic(err)
	}
	if !l4.Concealed {
		r.failf("scripted weak: frame4 result=%+v want second conceal", l4)
	}
	l5, err := c.Decode(impl.FramePacket{FrameID: 5, Lost: true})
	if err != nil {
		panic(err)
	}
	if !l5.Silenced || l5.Concealed {
		r.failf("scripted weak: frame5 result=%+v want silence past ConcealLimit=2", l5)
	} else {
		r.okf("scripted weak: conceal limit exceeded -> explicit silence, no infinite old-mode conceal")
	}
	rec, err := c.Decode(impl.FramePacket{FrameID: 6, Mode: impl.ModeMusic, HasModeID: true, Payload: []byte{7, 8}})
	if err != nil {
		panic(err)
	}
	if !rec.Reset || !rec.Recovered || rec.Silenced || c.DecoderMode() != impl.ModeMusic || c.ConcealCount() != 0 {
		r.failf("scripted weak: recovery rec=%+v mode=%v conceal=%d", rec, c.DecoderMode(), c.ConcealCount())
	} else {
		r.okf("scripted weak: late music mode id resets decoder in-frame (Reset=true, mode=music, conceal=0)")
	}
	sw, err := c.Decode(impl.FramePacket{FrameID: 7, Mode: impl.ModeMusic, HasModeID: true, Switch: true, SwitchPoint: 2, Redundancy: []byte{11, 12}, Payload: []byte{11, 12, 20, 21}})
	if err != nil {
		panic(err)
	}
	if !sw.RedundancyDropped || string(sw.Samples) != string([]byte{20, 21}) {
		r.failf("scripted weak: post-recovery switch samples=%v drop=%v", sw.Samples, sw.RedundancyDropped)
	} else {
		r.okf("scripted weak: post-recovery switch strips redundancy -> samples=[20 21], 0 seam duplicates")
	}
}

func runStress(r *report, workers, cycles int) {
	r.section(fmt.Sprintf("concurrency stress: %d workers x %d cycles + snapshot storms + streaming readers", workers, cycles))
	runtime.GC()
	goroutinesBefore := runtime.NumGoroutine()
	start := time.Now()
	var wg sync.WaitGroup
	errCh := make(chan error, workers*4+16)

	// 1) Snapshot/Restore/read-accessor storm on one stable prefix codec.
	storm := impl.NewCodecModeRedundancy(strictCfg())
	for id := 1; id <= 120; id++ {
		f := churnFeature(id, newRand(int64(id)))
		f.FrameID = id
		if _, err := storm.Observe(f); err != nil {
			errCh <- err
			return
		}
	}
	snap, err := storm.Snapshot()
	if err != nil {
		errCh <- err
		return
	}
	for w := 0; w < 12; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < cycles*2; i++ {
				if _, err := storm.Snapshot(); err != nil {
					errCh <- err
					return
				}
				_ = storm.Stats()
				_ = storm.CurrentMode()
				_ = storm.LockRemaining()
				_ = storm.WindowIndex()
				_ = storm.DecoderMode()
				_ = storm.ConcealCount()
			}
		}()
	}
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < cycles; i++ {
				if err := storm.Restore(snap); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}

	// 2) Many independent wired codec lifecycles.
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(instance int) {
			defer wg.Done()
			c := impl.NewCodecModeRedundancy(strictCfg())
			rng := newRand(int64(9000 + instance))
			for id := 1; id <= cycles; id++ {
				f := churnFeature(id, rng)
				f.FrameID = id
				p, err := c.Observe(f)
				if err != nil {
					errCh <- err
					return
				}
				pkt := impl.FramePacket{FrameID: id, Mode: p.Mode, HasModeID: id == 1 || p.Switch, Switch: p.Switch, SwitchPoint: p.SwitchPoint, Redundancy: p.Redundancy, Payload: append(append([]byte{}, p.Redundancy...), byte(id))}
				if _, err := c.Decode(pkt); err != nil {
					errCh <- err
					return
				}
			}
			data, err := c.Snapshot()
			if err != nil {
				errCh <- err
				return
			}
			clone := impl.NewCodecModeRedundancy(strictCfg())
			if err := clone.Restore(data); err != nil {
				errCh <- err
				return
			}
			if clone.Stats().Frames != cycles {
				errCh <- fmt.Errorf("instance %d restored frames=%d want %d", instance, clone.Stats().Frames, cycles)
			}
		}(w)
	}

	// 3) One ordered streaming pipeline with concurrent snapshot readers.
	stream := impl.NewCodecModeRedundancy(strictCfg())
	stop := make(chan struct{})
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_, _ = stream.Snapshot()
				_ = stream.Stats()
			}
		}()
	}
	for id := 1; id <= 5000; id++ {
		f := churnFeature(id, newRand(int64(id*31+5)))
		f.FrameID = id
		p, err := stream.Observe(f)
		if err != nil {
			errCh <- err
			close(stop)
			return
		}
		pkt := impl.FramePacket{FrameID: id, Mode: p.Mode, HasModeID: id == 1 || p.Switch, Switch: p.Switch, SwitchPoint: p.SwitchPoint, Redundancy: p.Redundancy, Payload: append(append([]byte{}, p.Redundancy...), byte(id), byte(id>>8))}
		if _, err := stream.Decode(pkt); err != nil {
			errCh <- err
			close(stop)
			return
		}
	}
	close(stop)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		if e != nil {
			r.failf("stress worker error: %v", e)
		}
	}
	elapsed := time.Since(start)
	r.okf("stress completed without errors/deadlock in %s (storm %d snapshot cycles + %d codecs x %d frames + 5000-frame stream)",
		elapsed, cycles*2, workers, cycles)

	// Goroutine leak check with GC settling.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > goroutinesBefore+2 && time.Now().Before(deadline) {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > goroutinesBefore+2 {
		r.failf("goroutine leak: before=%d after=%d", goroutinesBefore, after)
	} else {
		r.okf("goroutine count settled: before=%d after=%d (no leak)", goroutinesBefore, after)
	}
}

func runMem(r *report) {
	r.section("long run / memory and bounded snapshot state")
	cfg := impl.ModeConfig{WindowFrames: 8, LockFrames: 4, SwitchesPerWindow: 1, RedundancyBytes: 4, ConcealLimit: 2, InitialMode: impl.ModeSpeech}
	c := impl.NewCodecModeRedundancy(cfg)
	const total = 200000
	rng := newRand(424242)
	start := time.Now()
	for id := 1; id <= total; id++ {
		f := churnFeature(id, rng)
		f.FrameID = id
		if id%17 == 0 {
			f.Tail = []byte{byte(id), 1, 2, 3, 4, 5, 6, 7}
		}
		if _, err := c.Observe(f); err != nil {
			r.failf("long Observe(%d): %v", id, err)
			return
		}
	}
	elapsed := time.Since(start)
	stats := c.Stats()
	snap, err := c.Snapshot()
	if err != nil {
		r.failf("long Snapshot: %v", err)
		return
	}
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	r.infof("long run %d frames in %s (%.0f frames/s); switches=%d deferred=%d; snapshot=%d bytes; heapAlloc=%d MiB sys=%d MiB",
		total, elapsed.Round(time.Millisecond), float64(total)/elapsed.Seconds(), stats.Switches, stats.Deferred, len(snap), ms.HeapAlloc>>20, ms.Sys>>20)
	if len(snap) > 1<<16 {
		r.failf("snapshot grew to %d bytes; window/switch history not bounded", len(snap))
	} else {
		r.okf("snapshot bounded at %d bytes after %d frames (rolling window + pruned switch log)", len(snap), total)
	}

	// Restore the long snapshot into a fresh codec and continue 500 frames on
	// both; the plans must stay identical.
	clone := impl.NewCodecModeRedundancy(cfg)
	if err := clone.Restore(snap); err != nil {
		r.failf("restore long snapshot: %v", err)
		return
	}
	if clone.Stats().Frames != total {
		r.failf("restored frames=%d want %d", clone.Stats().Frames, total)
		return
	}
	rngA := newRand(777)
	rngB := newRand(777)
	for id := total + 1; id <= total+500; id++ {
		fa := churnFeature(id, rngA)
		fa.FrameID = id
		fb := churnFeature(id, rngB)
		fb.FrameID = id
		pa, errA := c.Observe(fa)
		pb, errB := clone.Observe(fb)
		if errA != nil || errB != nil {
			r.failf("continuation observe %d: %v / %v", id, errA, errB)
			return
		}
		if pa.Switch != pb.Switch || pa.Mode != pb.Mode || pa.SwitchPoint != pb.SwitchPoint || pa.Window != pb.Window || pa.Deferred != pb.Deferred {
			r.failf("post-restore plan divergence at %d: %+v vs %+v", id, pa, pb)
			return
		}
	}
	r.okf("post-restore continuation matches live codec for 500 frames after 200k-frame run")
}
