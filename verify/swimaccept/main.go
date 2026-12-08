// Command swimaccept is the runtime acceptance harness for the swim
// buoyancy warden. It samples frame-by-frame settlement traces, evaluates the
// two acceptance goals with hard thresholds, and runs concurrent load / chaos
// stress. It is intentionally driven only through the exported API so the same
// binary can be run against a corrected module or fault-injected copies.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-dev-05"
)

type frameSample struct {
	Frame     int    `json:"frame"`
	Oxygen    int    `json:"oxygen"`
	Health    int    `json:"health"`
	Drowning  bool   `json:"drowning"`
	Layer     string `json:"layer"`
	FeetY     int    `json:"feetY"`
	VelocityY int    `json:"velocityY"`
	Ticks     int    `json:"drownTicks"`
}

type scenarioResult struct {
	Name       string           `json:"name"`
	Pass       bool             `json:"pass"`
	ElapsedMS  int64            `json:"elapsed_ms"`
	Violations []string         `json:"violations,omitempty"`
	Metrics    map[string]int64 `json:"metrics"`
	TraceFile  string           `json:"trace_file,omitempty"`
	Samples    []frameSample    `json:"samples,omitempty"`
}

type report struct {
	StartedAt  string           `json:"started_at"`
	GoVersion  string           `json:"go_version"`
	Mode       string           `json:"mode"`
	Args       map[string]any   `json:"args"`
	Scenarios  []scenarioResult `json:"scenarios"`
	Stress     *stressResult    `json:"stress,omitempty"`
	Violations []string         `json:"violations,omitempty"`
	Passed     bool             `json:"passed"`
}

type stressResult struct {
	Lanes                int   `json:"lanes"`
	DurationMS           int64 `json:"duration_ms"`
	TotalOps             int64 `json:"total_ops"`
	SharedOps            int64 `json:"shared_ops"`
	Panics               int64 `json:"panics"`
	InvariantViolations  int64 `json:"invariant_violations"`
	GoroutinesBefore     int   `json:"goroutines_before"`
	GoroutinesAfter      int   `json:"goroutines_after"`
	GoroutineLeakSuspect bool  `json:"goroutine_leak_suspect"`
	OpsPerSecond         int64 `json:"ops_per_second"`
	Pass                 bool  `json:"pass"`
}

type harness struct {
	traceDir string
	verbose  bool
	results  []scenarioResult
	allViol  []string
}

func baseCfg() impl.SwimConfig {
	return impl.SwimConfig{
		MaxOxygen:             100,
		DeepDrainPerFrame:     4,
		ShallowDrainPerFrame:  1,
		RecoveryPerFrame:      5,
		SafeLine:              40,
		MaxHealth:             100,
		DrownDamage:           7,
		DrownTickFrames:       4,
		MaxDrownDamagePerTick: 10,
		BuoyancyPerFrame:      6,
		BodyHeight:            10,
	}
}

func (h *harness) writeTrace(name string, lines []string) string {
	if h.traceDir == "" {
		return ""
	}
	path := filepath.Join(h.traceDir, name+".trace.log")
	if err := os.MkdirAll(h.traceDir, 0o755); err == nil {
		if err := os.WriteFile(path, []byte(joinLines(lines)+"\n"), 0o644); err == nil {
			return path
		}
	}
	return ""
}

func joinLines(lines []string) string {
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return out
}

func (h *harness) run(name string, fn func() (map[string]int64, []string, []frameSample)) {
	start := time.Now()
	metrics, violations, samples := fn()
	res := scenarioResult{
		Name:       name,
		Pass:       len(violations) == 0,
		ElapsedMS:  time.Since(start).Milliseconds(),
		Violations: violations,
		Metrics:    metrics,
		Samples:    samples,
	}
	traceLines := make([]string, 0, len(samples)+2)
	traceLines = append(traceLines, fmt.Sprintf("# scenario %s pass=%v", name, res.Pass))
	for _, v := range violations {
		traceLines = append(traceLines, "VIOLATION: "+v)
	}
	for _, s := range samples {
		traceLines = append(traceLines, fmt.Sprintf(
			"frame=%d o2=%d hp=%d drown=%v layer=%s feet=%d vy=%d ticks=%d",
			s.Frame, s.Oxygen, s.Health, s.Drowning, s.Layer, s.FeetY, s.VelocityY, s.Ticks))
	}
	res.TraceFile = h.writeTrace(name, traceLines)
	h.results = append(h.results, res)
	if !res.Pass {
		h.allViol = append(h.allViol, fmt.Sprintf("%s: %v", name, violations))
		fmt.Printf("[FAIL] %s\n", name)
		for _, v := range violations {
			fmt.Printf("       - %s\n", v)
		}
	} else {
		fmt.Printf("[PASS] %s (%dms, %d samples)\n", name, res.ElapsedMS, len(samples))
	}
	if h.verbose {
		for _, l := range traceLines {
			fmt.Println("  " + l)
		}
	}
}

func sample(w *impl.SwimBuoyancyWarden, frame int) frameSample {
	return frameSample{
		Frame: frame, Oxygen: w.Oxygen(), Health: w.Health(), Drowning: w.Drowning(),
		Layer: w.Layer().String(), FeetY: w.FeetY(), VelocityY: w.VerticalVelocity(),
		Ticks: w.Stats().DrownTicks,
	}
}

func advanceOne(w *impl.SwimBuoyancyWarden) error {
	return w.AdvanceTo(w.Frame() + 1)
}

// goal1Onset reproduces the deep-water zero-oxygen -> drowning same-frame
// contract and measures the deviation in frames.
func goal1Onset() (map[string]int64, []string, []frameSample) {
	cfg := baseCfg()
	cfg.DeepDrainPerFrame = 50
	w := impl.NewSwimBuoyancyWarden(cfg)
	if err := w.EnterWater(40, 0); err != nil {
		return nil, []string{"EnterWater: " + err.Error()}, nil
	}
	var samples []frameSample
	zeroFrame, drownFrame, healthAtOnset := -1, -1, -1
	for frame := 1; frame <= 6; frame++ {
		if err := advanceOne(w); err != nil {
			return nil, []string{"advance: " + err.Error()}, samples
		}
		samples = append(samples, sample(w, frame))
		if w.Oxygen() == 0 && zeroFrame < 0 {
			zeroFrame = frame
		}
		if w.Drowning() && drownFrame < 0 {
			drownFrame = frame
			healthAtOnset = w.Health()
		}
	}
	viol := []string{}
	if zeroFrame != 2 {
		viol = append(viol, fmt.Sprintf("oxygen zero frame=%d want 2", zeroFrame))
	}
	if drownFrame != zeroFrame {
		viol = append(viol, fmt.Sprintf("drown onset frame=%d vs oxygen-zero frame=%d (deviation %d frames, threshold 0)",
			drownFrame, zeroFrame, drownFrame-zeroFrame))
	}
	if healthAtOnset != 100 {
		viol = append(viol, fmt.Sprintf("health at onset=%d want 100", healthAtOnset))
	}
	if starts := w.Stats().DrownStarts; starts != 1 {
		viol = append(viol, fmt.Sprintf("DrownStarts=%d want 1", starts))
	}
	return map[string]int64{
		zero_frame: int64(zeroFrame), drown_frame: int64(drownFrame),
		deviation:    int64(maxInt(0, drownFrame-zeroFrame)),
		drown_starts: int64(w.Stats().DrownStarts),
	}, viol, samples
}

const (
	zero_frame   = "oxygen_zero_frame"
	drown_frame  = "drown_frame"
	deviation    = "onset_deviation_frames"
	drown_starts = "drown_starts"
)

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// goal1Shallow verifies no oxygen recovery while the head is underwater in the
// shallow layer, and the global oxygen cap.
func goal1Shallow() (map[string]int64, []string, []frameSample) {
	cfg := baseCfg()
	cfg.RecoveryPerFrame = 9
	cfg.ShallowDrainPerFrame = 0
	w := impl.NewSwimBuoyancyWarden(cfg)
	if err := w.EnterWater(40, 0); err != nil {
		return nil, []string{err.Error()}, nil
	}
	_ = advanceOne(w)
	_ = advanceOne(w)
	if err := w.SetFeetY(15); err != nil {
		return nil, []string{err.Error()}, nil
	}
	var samples []frameSample
	recoveries := int64(0)
	shallowFrames := int64(0)
	maxO2 := w.Oxygen()
	before := w.Oxygen()
	for i := 0; i < 40; i++ {
		if w.Layer() == impl.LayerShallow {
			shallowFrames++
		}
		pre := w.Oxygen()
		if err := advanceOne(w); err != nil {
			return nil, []string{err.Error()}, samples
		}
		post := w.Oxygen()
		samples = append(samples, sample(w, w.Frame()))
		if post > pre {
			recoveries++
		}
		if post > maxO2 {
			maxO2 = post
		}
		if post > cfg.MaxOxygen {
			return map[string]int64{"shallow_recoveries": recoveries, "max_oxygen": int64(maxO2)},
				[]string{fmt.Sprintf("oxygen %d exceeded cap %d", post, cfg.MaxOxygen)}, samples
		}
		if err := w.SetFeetY(15); err != nil {
			return nil, []string{err.Error()}, samples
		}
	}
	viol := []string{}
	if recoveries != 0 {
		viol = append(viol, fmt.Sprintf("shallow head-underwater recovery events=%d (threshold 0)", recoveries))
	}
	if w.Oxygen() != before {
		viol = append(viol, fmt.Sprintf("oxygen drifted %d -> %d in shallow", before, w.Oxygen()))
	}
	return map[string]int64{
		"shallow_recoveries": recoveries,
		"shallow_frames":     shallowFrames,
		"max_oxygen":         int64(maxO2),
		"final_oxygen":       int64(w.Oxygen()),
	}, viol, samples
}

// goal1Cap hammers recovery and records the maximum oxygen observed.
func goal1Cap() (map[string]int64, []string, []frameSample) {
	cfg := baseCfg()
	cfg.RecoveryPerFrame = 50
	w := impl.NewSwimBuoyancyWarden(cfg)
	_ = w.EnterWater(40, 0)
	_ = advanceOne(w)
	_ = w.SetFeetY(10)
	maxO2 := 0
	var samples []frameSample
	for i := 0; i < 10; i++ {
		_ = advanceOne(w)
		s := sample(w, w.Frame())
		samples = append(samples, s)
		if s.Oxygen > maxO2 {
			maxO2 = s.Oxygen
		}
	}
	viol := []string{}
	if maxO2 > cfg.MaxOxygen {
		viol = append(viol, fmt.Sprintf("max oxygen %d > 100", maxO2))
	}
	if w.Oxygen() != 100 {
		viol = append(viol, fmt.Sprintf("final oxygen %d want 100", w.Oxygen()))
	}
	return map[string]int64{"max_oxygen": int64(maxO2)}, viol, samples
}

// goal2Cadence holds a deep warden drowning and measures damage tick spacing,
// per-tick damage and the health floor for tick intervals 4 and 8.
func goal2Cadence(tickFrames int) (map[string]int64, []string, []frameSample) {
	cfg := baseCfg()
	cfg.DeepDrainPerFrame = 50
	cfg.RecoveryPerFrame = 0
	cfg.DrownDamage = 25
	cfg.DrownTickFrames = tickFrames
	cfg.MaxDrownDamagePerTick = 10
	cfg.BuoyancyPerFrame = 0
	w := impl.NewSwimBuoyancyWarden(cfg)
	if err := w.EnterWater(40, 0); err != nil {
		return nil, []string{err.Error()}, nil
	}
	_ = advanceOne(w)
	_ = advanceOne(w)
	var samples []frameSample
	tickAt := []int{}
	lastTicks := 0
	lastHealth := 100
	maxLoss := 0
	minHealth := 100
	for frame := 3; frame <= 120; frame++ {
		if err := advanceOne(w); err != nil {
			return nil, []string{err.Error()}, samples
		}
		s := sample(w, frame)
		samples = append(samples, s)
		if s.Health < minHealth {
			minHealth = s.Health
		}
		if s.Health < 0 {
			return map[string]int64{}, []string{fmt.Sprintf("health negative at frame %d", frame)}, samples
		}
		if s.Ticks > lastTicks {
			tickAt = append(tickAt, frame)
			if loss := lastHealth - s.Health; loss > maxLoss {
				maxLoss = loss
			}
			lastTicks = s.Ticks
		}
		lastHealth = s.Health
	}
	viol := []string{}
	gaps := []int64{}
	for i := 1; i < len(tickAt); i++ {
		gap := tickAt[i] - tickAt[i-1]
		gaps = append(gaps, int64(gap))
		if gap > 8 {
			viol = append(viol, fmt.Sprintf("damage interval %d frames > 8 at tick frames %v", gap, tickAt))
		}
		if gap != tickFrames {
			viol = append(viol, fmt.Sprintf("damage interval gap %d != configured %d (tick frames %v)", gap, tickFrames, tickAt))
		}
	}
	if len(tickAt) > 0 && tickAt[0] != 2+tickFrames {
		viol = append(viol, fmt.Sprintf("first tick frame %d want %d", tickAt[0], 2+tickFrames))
	}
	if maxLoss > 10 {
		viol = append(viol, fmt.Sprintf("max single-tick damage %d > 10", maxLoss))
	}
	if w.Health() != 0 {
		viol = append(viol, fmt.Sprintf("health after long drowning=%d want clamped 0", w.Health()))
	}
	if w.Stats().DrownTicks < 10 {
		viol = append(viol, fmt.Sprintf("drown ticks=%d cadence stopped at health floor", w.Stats().DrownTicks))
	}
	return map[string]int64{
		"tick_frames_count": int64(len(tickAt)),
		"max_gap":           maxInt64(gaps),
		"max_single_loss":   int64(maxLoss),
		"min_health":        int64(minHealth),
		"final_health":      int64(w.Health()),
		"drown_ticks":       int64(w.Stats().DrownTicks),
	}, viol, samples
}

func maxInt64(values []int64) int64 {
	var m int64
	for _, v := range values {
		if v > m {
			m = v
		}
	}
	return m
}

// goal2Release runs the pinned arc and checks release only at the safe line,
// plus the sprint gate on every drowning frame.
func goal2Release() (map[string]int64, []string, []frameSample) {
	cfg := baseCfg()
	cfg.DeepDrainPerFrame = 50
	cfg.RecoveryPerFrame = 10
	cfg.SafeLine = 25
	w := impl.NewSwimBuoyancyWarden(cfg)
	_ = w.EnterWater(40, 0)
	var samples []frameSample
	sawDrown := false
	releasedFrame, releaseO2, releaseHP, releaseTicks := -1, -1, -1, -1
	sprintRefusals, sprintUnexpected := int64(0), int64(0)
	for frame := 1; frame <= 12; frame++ {
		_ = advanceOne(w)
		samples = append(samples, sample(w, frame))
		if w.Drowning() {
			sawDrown = true
			err := w.SetSprinting(true)
			if errors.Is(err, impl.ErrDrownSprint) {
				sprintRefusals++
			} else {
				sprintUnexpected++
			}
			if w.Sprinting() {
				sprintUnexpected++
			}
			if w.Oxygen() >= cfg.SafeLine {
				return nil, []string{fmt.Sprintf("drowning active at frame %d with oxygen %d >= safe %d",
					frame, w.Oxygen(), cfg.SafeLine)}, samples
			}
		} else if sawDrown && releasedFrame == -1 {
			releasedFrame = frame
			releaseO2, releaseHP, releaseTicks = w.Oxygen(), w.Health(), w.Stats().DrownTicks
			if err := w.SetSprinting(true); err != nil {
				sprintUnexpected++
			}
		}
	}
	viol := []string{}
	if !sawDrown {
		viol = append(viol, "scenario never entered drowning")
	}
	if releasedFrame != 8 {
		viol = append(viol, fmt.Sprintf("release frame=%d want 8", releasedFrame))
	}
	if releaseO2 != 30 || releaseHP != 93 || releaseTicks != 1 {
		viol = append(viol, fmt.Sprintf("release state o2/hp/ticks=%d/%d/%d want 30/93/1", releaseO2, releaseHP, releaseTicks))
	}
	if sprintRefusals != 6 {
		viol = append(viol, fmt.Sprintf("sprint refusals during drowning=%d want 6 (frames 2..7)", sprintRefusals))
	}
	if sprintUnexpected != 0 {
		viol = append(viol, fmt.Sprintf("unexpected sprint outcomes=%d", sprintUnexpected))
	}
	return map[string]int64{
		"release_frame":     int64(releasedFrame),
		"release_oxygen":    int64(releaseO2),
		"release_health":    int64(releaseHP),
		"release_ticks":     int64(releaseTicks),
		"sprint_refusals":   sprintRefusals,
		"sprint_unexpected": sprintUnexpected,
	}, viol, samples
}

// goal2Survival uses production-like rates and the natural buoyancy rise to
// prove both goals are simultaneously satisfiable.
func goal2Survival() (map[string]int64, []string, []frameSample) {
	cfg := baseCfg()
	cfg.DeepDrainPerFrame = 50
	w := impl.NewSwimBuoyancyWarden(cfg)
	_ = w.EnterWater(40, 0)
	var samples []frameSample
	tickAt := []int{}
	lastTicks := 0
	sawDrown, released := false, false
	releaseFrame, releaseHP := -1, -1
	for frame := 1; frame <= 40; frame++ {
		_ = advanceOne(w)
		samples = append(samples, sample(w, frame))
		if n := w.Stats().DrownTicks; n > lastTicks {
			tickAt = append(tickAt, frame)
			lastTicks = n
		}
		if w.Drowning() {
			sawDrown = true
		}
		if sawDrown && !w.Drowning() && !released {
			released = true
			releaseFrame = frame
			releaseHP = w.Health()
		}
	}
	viol := []string{}
	if !sawDrown {
		viol = append(viol, "never drowned")
	}
	if !released {
		viol = append(viol, fmt.Sprintf("never released: o2=%d hp=%d", w.Oxygen(), w.Health()))
	}
	if releaseHP <= 0 {
		viol = append(viol, fmt.Sprintf("health at release=%d, character did not survive", releaseHP))
	}
	for i := 1; i < len(tickAt); i++ {
		if gap := tickAt[i] - tickAt[i-1]; gap > 8 {
			viol = append(viol, fmt.Sprintf("cadence gap %d > 8 at %v", gap, tickAt))
		}
	}
	if w.Health() < 0 {
		viol = append(viol, "health negative")
	}
	return map[string]int64{
		"release_frame":  int64(releaseFrame),
		"release_health": int64(releaseHP),
		"final_health":   int64(w.Health()),
		"drown_ticks":    int64(lastTicks),
		"tick_frames_n":  int64(len(tickAt)),
	}, viol, samples
}

// velocityBoundary samples VerticalVelocity across entry, a long boundary
// crossing and exit to detect autonomous jitter / sign oscillation.
func velocityBoundary() (map[string]int64, []string, []frameSample) {
	viol := []string{}
	// Entry must clear a pre-existing impulse.
	pre := impl.NewSwimBuoyancyWarden(baseCfg())
	if err := pre.ApplyVerticalImpulse(-7); err != nil {
		return nil, []string{err.Error()}, nil
	}
	if err := pre.EnterWater(30, 0); err != nil {
		return nil, []string{err.Error()}, nil
	}
	if v := pre.VerticalVelocity(); v != 0 {
		viol = append(viol, fmt.Sprintf("velocity after Enter=%d want 0", v))
	}

	w := impl.NewSwimBuoyancyWarden(baseCfg())
	if err := w.EnterWater(40, 0); err != nil {
		return nil, []string{err.Error()}, nil
	}
	var samples []frameSample
	autonomousChanges, signFlips := int64(0), int64(0)
	prevV := 0
	for frame := 1; frame <= 90; frame++ {
		if err := advanceOne(w); err != nil {
			return nil, []string{err.Error()}, samples
		}
		s := sample(w, frame)
		samples = append(samples, s)
		if s.VelocityY != prevV {
			autonomousChanges++
			if prevV*s.VelocityY < 0 {
				signFlips++
			}
		}
		prevV = s.VelocityY
	}
	if autonomousChanges != 0 {
		viol = append(viol, fmt.Sprintf("velocity changed autonomously %d times during buoyancy crossing (jitter)", autonomousChanges))
	}
	if signFlips != 0 {
		viol = append(viol, fmt.Sprintf("velocity sign flipped %d times at boundary", signFlips))
	}
	// Explicit impulse is stored, and Exit clears it.
	if err := w.ApplyVerticalImpulse(9); err != nil {
		return nil, []string{err.Error()}, samples
	}
	if v := w.VerticalVelocity(); v != 9 {
		viol = append(viol, fmt.Sprintf("impulse velocity=%d want 9", v))
	}
	if err := w.ExitWater(0); err != nil {
		return nil, []string{err.Error()}, samples
	}
	if v := w.VerticalVelocity(); v != 0 {
		viol = append(viol, fmt.Sprintf("velocity after Exit=%d want 0", v))
	}
	if w.Layer() != impl.LayerLand || w.InWater() {
		viol = append(viol, "exit did not return to land/dry state")
	}
	return map[string]int64{
		"autonomous_velocity_changes": autonomousChanges,
		"velocity_sign_flips":         signFlips,
	}, viol, samples
}

// edgeInterleave exercises null/duplicate/out-of-range/ordering edges and the
// snapshot counter preservation through the public API.
func edgeInterleave() (map[string]int64, []string, []frameSample) {
	viol := []string{}
	w := impl.NewSwimBuoyancyWarden(baseCfg())
	if err := w.AdvanceTo(3); err != nil {
		return nil, []string{err.Error()}, nil
	}
	if err := w.AdvanceTo(2); !errors.Is(err, impl.ErrFrameRegression) {
		viol = append(viol, fmt.Sprintf("backward advance error=%v want ErrFrameRegression", err))
	}
	if w.Frame() != 3 {
		viol = append(viol, "frame changed after rejected regression")
	}
	if err := w.SetFeetY(5); !errors.Is(err, impl.ErrNotInWater) {
		viol = append(viol, fmt.Sprintf("SetFeetY land error=%v", err))
	}
	if err := w.ExitWater(0); !errors.Is(err, impl.ErrNotInWater) {
		viol = append(viol, fmt.Sprintf("Exit land error=%v", err))
	}
	if err := w.EnterWater(5, 0); err != nil {
		viol = append(viol, "Enter after land advances: "+err.Error())
	}
	if err := w.EnterWater(5, 0); !errors.Is(err, impl.ErrAlreadyInWater) {
		viol = append(viol, fmt.Sprintf("duplicate Enter error=%v want ErrAlreadyInWater", err))
	}

	cfg := baseCfg()
	cfg.DeepDrainPerFrame = 50
	d := impl.NewSwimBuoyancyWarden(cfg)
	_ = d.EnterWater(40, 0)
	for i := 0; i < 4; i++ {
		_ = advanceOne(d)
	}
	data, err := d.Snapshot()
	if err != nil || len(data) == 0 {
		viol = append(viol, fmt.Sprintf("snapshot: %v", err))
	}
	r := impl.NewSwimBuoyancyWarden(cfg)
	if err := r.Restore(data); err != nil {
		viol = append(viol, "restore: "+err.Error())
	}
	_ = advanceOne(r)
	if r.Health() != 100 {
		viol = append(viol, fmt.Sprintf("restored frame5 health=%d want 100", r.Health()))
	}
	_ = advanceOne(r)
	if r.Health() != 93 || r.Stats().DrownTicks != 1 {
		viol = append(viol, fmt.Sprintf("restored frame6 hp/ticks=%d/%d want 93/1", r.Health(), r.Stats().DrownTicks))
	}
	for _, bad := range [][]byte{nil, {}, []byte("garbage"), []byte(`{"magic":"x"}`), []byte("{bad-json")} {
		if err := d.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			viol = append(viol, fmt.Sprintf("Restore(%q)=%v want ErrBadSnapshot", string(bad), err))
		}
	}
	return map[string]int64{"snapshot_bytes": int64(len(data))}, viol, nil
}

// gearHalving verifies the breathing gear halves drain and is not immunity.
func gearHalving() (map[string]int64, []string, []frameSample) {
	cfg := baseCfg()
	w := impl.NewSwimBuoyancyWarden(cfg)
	_ = w.EnterWater(40, 0)
	_ = w.SetBreathingGear(true)
	var samples []frameSample
	for frame := 1; frame <= 2; frame++ {
		_ = advanceOne(w)
		samples = append(samples, sample(w, frame))
	}
	viol := []string{}
	if w.Oxygen() != 96 {
		viol = append(viol, fmt.Sprintf("geared oxygen after 2 deep frames=%d want 96 (half of 4/frame)", w.Oxygen()))
	}
	if !w.BreathingGear() {
		viol = append(viol, "gear reported off")
	}
	// Gear must never zero a positive drain over a long run.
	long := impl.NewSwimBuoyancyWarden(cfg)
	_ = long.EnterWater(40, 0)
	_ = long.SetBreathingGear(true)
	for i := 0; i < 30; i++ {
		_ = advanceOne(long)
		if err := long.SetFeetY(40); err != nil {
			viol = append(viol, err.Error())
		}
	}
	if long.Oxygen() >= 100 {
		viol = append(viol, fmt.Sprintf("gear behaved as immunity: oxygen remained %d after 30 deep frames", long.Oxygen()))
	}
	return map[string]int64{"oxygen_after_2": int64(w.Oxygen()), "oxygen_long_geared": int64(long.Oxygen())}, viol, samples
}

func runCheck(h *harness) bool {
	h.run("goal1_onset_same_frame", goal1Onset)
	h.run("goal1_shallow_no_recovery", goal1Shallow)
	h.run("goal1_oxygen_cap_100", goal1Cap)
	h.run("goal2_cadence_tick4", func() (map[string]int64, []string, []frameSample) { return goal2Cadence(4) })
	h.run("goal2_cadence_tick8_boundary", func() (map[string]int64, []string, []frameSample) { return goal2Cadence(8) })
	h.run("goal2_release_at_safe_line", goal2Release)
	h.run("goal2_default_cfg_survival", goal2Survival)
	h.run("velocity_boundary_stability", velocityBoundary)
	h.run("edge_interleave_snapshot", edgeInterleave)
	h.run("breathing_gear_halves", gearHalving)
	return len(h.allViol) == 0
}

func runStress(lanes int, duration time.Duration, opsTarget int64) *stressResult {
	before := runtime.NumGoroutine()
	res := &stressResult{Lanes: lanes, GoroutinesBefore: before}
	var totalOps, sharedOps, panics, invViol int64

	deadline := time.Now().Add(duration)
	var wg sync.WaitGroup

	// Independent online sessions: each lane owns a warden and drives a broad
	// interleaved operation sequence with its own deterministic RNG.
	for lane := 0; lane < lanes; lane++ {
		wg.Add(1)
		go func(lane int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&panics, 1)
					fmt.Printf("[stress] lane %d panic: %v\n", lane, r)
				}
			}()
			rng := rand.New(rand.NewSource(int64(lane*1000003 + 17)))
			cfg := baseCfg()
			cfg.DeepDrainPerFrame = 50
			w := impl.NewSwimBuoyancyWarden(cfg)
			if err := w.EnterWater(40, 0); err != nil {
				atomic.AddInt64(&panics, 1)
				return
			}
			frame := 0
			ops := int64(0)
			for time.Now().Before(deadline) || (opsTarget > 0 && ops < opsTarget/int64(lanes)) {
				frame++
				if err := w.AdvanceTo(frame); err != nil {
					atomic.AddInt64(&panics, 1)
					return
				}
				ops++
				switch rng.Intn(6) {
				case 0:
					_ = w.SetFeetY(rng.Intn(80) - 10)
				case 1:
					_ = w.SetBreathingGear(rng.Intn(2) == 0)
				case 2:
					_ = w.ApplyVerticalImpulse(rng.Intn(21) - 10)
				case 3:
					_ = w.SetSprinting(false)
				case 4:
					_ = w.SetSprinting(true) // expected to fail while drowning sometimes
				case 5:
					data, err := w.Snapshot()
					if err == nil && rng.Intn(3) == 0 {
						_ = w.Restore(data)
					}
				}
				o := w.Oxygen()
				hp := w.Health()
				if o < 0 || o > cfg.MaxOxygen || hp < 0 || hp > cfg.MaxHealth {
					atomic.AddInt64(&invViol, 1)
				}
				atomic.AddInt64(&totalOps, 1)
				if opsTarget > 0 && ops >= opsTarget/int64(lanes) {
					break
				}
			}
		}(lane)
	}

	// Shared-warden contention: one clock, many readers/writers.
	shared := impl.NewSwimBuoyancyWarden(baseCfg())
	if err := shared.EnterWater(40, 0); err != nil {
		fmt.Println("[stress] shared enter failed:", err)
	}
	stop := make(chan struct{})
	var swg sync.WaitGroup
	for r := 0; r < lanes/2+4; r++ {
		swg.Add(1)
		go func(id int) {
			defer swg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					atomic.AddInt64(&panics, 1)
					fmt.Printf("[stress] shared reader %d panic: %v\n", id, rec)
				}
			}()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = shared.Oxygen()
				_ = shared.Health()
				_ = shared.Layer()
				_ = shared.Drowning()
				_ = shared.Stats()
				_, _ = shared.Snapshot()
				atomic.AddInt64(&sharedOps, 1)
			}
		}(r)
	}
	for wr := 0; wr < 4; wr++ {
		swg.Add(1)
		go func(id int) {
			defer swg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					atomic.AddInt64(&panics, 1)
					fmt.Printf("[stress] shared writer %d panic: %v\n", id, rec)
				}
			}()
			i := 0
			for {
				select {
				case <-stop:
					return
				default:
				}
				switch i % 3 {
				case 0:
					_ = shared.SetFeetY(10 + i%40)
				case 1:
					_ = shared.SetBreathingGear(i%2 == 0)
				case 2:
					_ = shared.ApplyVerticalImpulse(i%11 - 5)
				}
				i++
				atomic.AddInt64(&sharedOps, 1)
			}
		}(wr)
	}
	clockFrame := 0
	clockStart := time.Now()
	for time.Now().Before(deadline) {
		clockFrame++
		if err := shared.AdvanceTo(clockFrame); err != nil {
			atomic.AddInt64(&panics, 1)
			break
		}
		if clockFrame%1000 == 0 {
			o := shared.Oxygen()
			hp := shared.Health()
			c := shared.Config()
			if o < 0 || o > c.MaxOxygen || hp < 0 || hp > c.MaxHealth {
				atomic.AddInt64(&invViol, 1)
			}
		}
	}
	close(stop)
	swg.Wait()
	wg.Wait()
	elapsed := time.Since(clockStart)

	time.Sleep(200 * time.Millisecond)
	runtime.GC()
	after := runtime.NumGoroutine()
	res.DurationMS = elapsed.Milliseconds()
	res.TotalOps = atomic.LoadInt64(&totalOps)
	res.SharedOps = atomic.LoadInt64(&sharedOps)
	res.Panics = atomic.LoadInt64(&panics)
	res.InvariantViolations = atomic.LoadInt64(&invViol)
	res.GoroutinesAfter = after
	res.GoroutineLeakSuspect = after > before+4
	res.OpsPerSecond = (res.TotalOps + res.SharedOps) / maxInt64([]int64{1, res.DurationMS / 1000})
	res.Pass = res.Panics == 0 && res.InvariantViolations == 0 && !res.GoroutineLeakSuspect
	return res
}

func main() {
	mode := flag.String("mode", "check", "check | stress | all")
	lanes := flag.Int("lanes", 64, "stress: concurrent independent lanes")
	seconds := flag.Int("seconds", 5, "stress: duration in seconds")
	ops := flag.Int64("ops", 0, "stress: total per-lane-bound ops target (0 = time based)")
	reportPath := flag.String("report", "artifacts/swim-acceptance-report.json", "JSON report path")
	traceDir := flag.String("trace-dir", "artifacts/traces", "per-scenario frame trace directory")
	verbose := flag.Bool("verbose", false, "print every sampled frame")
	cpuProfile := flag.String("cpuprofile", "", "write CPU profile to file")
	memProfile := flag.String("memprofile", "", "write memory profile to file")
	traceFile := flag.String("trace", "", "write runtime trace to file")
	flag.Parse()

	started := time.Now().Format(time.RFC3339)
	h := &harness{traceDir: *traceDir, verbose: *verbose}

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "cpu profile:", err)
			os.Exit(2)
		}
		_ = pprof.StartCPUProfile(f)
		defer func() { pprof.StopCPUProfile(); _ = f.Close() }()
	}
	if *traceFile != "" {
		f, err := os.Create(*traceFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "trace:", err)
			os.Exit(2)
		}
		_ = trace.Start(f)
		defer func() { trace.Stop(); _ = f.Close() }()
	}

	passed := true
	var stress *stressResult
	switch *mode {
	case "check":
		passed = runCheck(h)
	case "stress":
		stress = runStress(*lanes, time.Duration(*seconds)*time.Second, *ops)
		passed = stress.Pass
		fmt.Printf("[stress] lanes=%d ops=%d shared=%d ops/s=%d panics=%d invViol=%d goroutines %d->%d leakSuspect=%v pass=%v\n",
			stress.Lanes, stress.TotalOps, stress.SharedOps, stress.OpsPerSecond, stress.Panics,
			stress.InvariantViolations, stress.GoroutinesBefore, stress.GoroutinesAfter,
			stress.GoroutineLeakSuspect, stress.Pass)
	case "all":
		passed = runCheck(h)
		stress = runStress(*lanes, time.Duration(*seconds)*time.Second, *ops)
		passed = passed && stress.Pass
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", *mode)
		os.Exit(2)
	}

	if *memProfile != "" {
		f, err := os.Create(*memProfile)
		if err == nil {
			_ = pprof.WriteHeapProfile(f)
			_ = f.Close()
		}
	}

	rep := report{
		StartedAt: started, GoVersion: runtime.Version(), Mode: *mode,
		Args:      map[string]any{"lanes": *lanes, "seconds": *seconds, "ops": *ops},
		Scenarios: h.results, Stress: stress, Violations: h.allViol, Passed: passed,
	}
	if *reportPath != "" {
		if err := os.MkdirAll(filepath.Dir(*reportPath), 0o755); err == nil {
			if data, err := json.MarshalIndent(rep, "", "  "); err == nil {
				_ = os.WriteFile(*reportPath, data, 0o644)
				fmt.Println("report written:", *reportPath)
			}
		}
	}
	if !passed {
		os.Exit(1)
	}
	fmt.Println("ACCEPTANCE RESULT: PASS")
}
