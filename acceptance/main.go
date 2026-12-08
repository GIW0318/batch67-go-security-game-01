package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-dev-07"
)

type args struct {
	Lanes        int
	PerLane      int
	Report       string
	CPUProfile   string
	MutexProfile string
	Trace        string
}

type scenario struct {
	Name       string         `json:"name"`
	Pass       bool           `json:"pass"`
	ElapsedMS  int64          `json:"elapsed_ms"`
	Metrics    map[string]any `json:"metrics"`
	Violations []string       `json:"violations,omitempty"`
}

type report struct {
	StartedAt  string     `json:"started_at"`
	GoVersion  string     `json:"go_version"`
	Args       args       `json:"args"`
	Passed     bool       `json:"passed"`
	Scenarios  []scenario `json:"scenarios"`
	Violations []string   `json:"violations,omitempty"`
}

func baseConfig() impl.WallConfig {
	return impl.WallConfig{
		MaxSameWall:      3,
		WallLockFrames:   10,
		GapThreshold:     40,
		KickImpulse:      200,
		UpImpulse:        300,
		ContactRange:     30,
		MaxKicksPerFrame: 1,
	}
}

func kickRequest(frame int, id string, normal, distance, input int) impl.KickRequest {
	return impl.KickRequest{Frame: frame, WallID: id, NormalX: normal, Distance: distance, InputX: input}
}

func fail(violations *[]string, format string, values ...any) {
	*violations = append(*violations, fmt.Sprintf(format, values...))
}

func finishScenario(name string, started time.Time, violations []string, metrics map[string]any) scenario {
	return scenario{
		Name:       name,
		Pass:       len(violations) == 0,
		ElapsedMS:  time.Since(started).Milliseconds(),
		Metrics:    metrics,
		Violations: violations,
	}
}

func runGoal1() scenario {
	started := time.Now()
	var violations []string
	metrics := map[string]any{}

	for _, maxSameWall := range []int{3, 20} {
		cfg := baseConfig()
		cfg.MaxSameWall = maxSameWall
		a := impl.NewWallKickArbiter(cfg)
		if err := a.RegisterWall(impl.WallSpec{ID: "A", PosX: 0, NormalX: 1}); err != nil {
			fail(&violations, "cap=%d register: %v", maxSameWall, err)
			continue
		}
		if err := a.SetAirborne(true, 0); err != nil {
			fail(&violations, "cap=%d airborne: %v", maxSameWall, err)
			continue
		}

		accepted := 0
		postBudgetRequests := 0
		postBudgetRejections := 0
		nonZeroOverBudgetImpulses := 0

		observeOverBudget := func(result impl.KickResult, err error) {
			postBudgetRequests++
			if err == nil {
				nonZeroOverBudgetImpulses++
				if result.ImpulseX != 0 || result.ImpulseY != 0 || result.Used != 0 || result.Remaining != 0 || result.LockUntil != 0 {
					fail(&violations, "cap=%d over-budget accepted result %+v", maxSameWall, result)
				}
				return
			}
			if !errors.Is(err, impl.ErrWallExhausted) {
				fail(&violations, "cap=%d over-budget error %v, want ErrWallExhausted", maxSameWall, err)
			} else {
				postBudgetRejections++
			}
			if result != (impl.KickResult{}) {
				nonZeroOverBudgetImpulses++
				fail(&violations, "cap=%d rejected result carried values %+v", maxSameWall, result)
			}
		}

		for i := 0; i < 20; i++ {
			frame := i * cfg.WallLockFrames
			result, err := a.Kick(kickRequest(frame, "A", 1, 20, 1))
			if i < maxSameWall {
				if err != nil {
					fail(&violations, "cap=%d accepted sequence %d: %v", maxSameWall, i, err)
					continue
				}
				accepted++
				if result.ImpulseX != -200 || result.ImpulseY != 300 {
					fail(&violations, "cap=%d accepted impulse %+v", maxSameWall, result)
				}
				if result.Used != i+1 || result.Remaining != maxSameWall-i-1 {
					fail(&violations, "cap=%d accounting at %d: %+v", maxSameWall, i, result)
				}
				continue
			}
			observeOverBudget(result, err)
		}

		for i := 0; i < 20; i++ {
			frame := 200 + i*cfg.WallLockFrames
			result, err := a.Kick(kickRequest(frame, "A", 1, 20, 1))
			observeOverBudget(result, err)
		}
		for frame := 400; frame < 420; frame++ {
			result, err := a.Kick(kickRequest(frame, "A", 1, 20, 1))
			observeOverBudget(result, err)
		}

		rate := 0.0
		if postBudgetRequests > 0 {
			rate = float64(postBudgetRejections) / float64(postBudgetRequests)
		}
		metrics[fmt.Sprintf("cap_%d", maxSameWall)] = map[string]any{
			"accepted_in_twenty":           accepted,
			"post_budget_requests":         postBudgetRequests,
			"post_budget_rejections":       postBudgetRejections,
			"rejection_rate":               rate,
			"nonzero_over_budget_impulses": nonZeroOverBudgetImpulses,
			"stats_kicks":                  a.Stats().Kicks,
			"stats_exhaustions":            a.Stats().Exhaustions,
		}
		if accepted != maxSameWall {
			fail(&violations, "cap=%d accepted=%d want %d", maxSameWall, accepted, maxSameWall)
		}
		if postBudgetRequests == 0 || postBudgetRejections != postBudgetRequests || rate != 1 {
			fail(&violations, "cap=%d rejection rate %d/%d is not 100%%", maxSameWall, postBudgetRejections, postBudgetRequests)
		}
		if nonZeroOverBudgetImpulses != 0 {
			fail(&violations, "cap=%d nonzero over-budget impulses=%d", maxSameWall, nonZeroOverBudgetImpulses)
		}
	}

	return finishScenario("goal1_same_wall_twenty_budget", started, violations, metrics)
}

func runGoal2LockExact() scenario {
	started := time.Now()
	var violations []string
	a := impl.NewWallKickArbiter(baseConfig())
	if err := a.RegisterWall(impl.WallSpec{ID: "A", PosX: 0, NormalX: 1}); err != nil {
		fail(&violations, "register: %v", err)
	}
	if err := a.SetAirborne(true, 0); err != nil {
		fail(&violations, "airborne: %v", err)
	}

	deviationFrames := 0
	maxDeviation := 0
	samples := 0
	checkRemaining := func(frame, want int) {
		samples++
		got := a.LockRemaining("A", frame)
		if got != want {
			deviationFrames++
			diff := got - want
			if diff < 0 {
				diff = -diff
			}
			if diff > maxDeviation {
				maxDeviation = diff
			}
			fail(&violations, "LockRemaining(A,%d)=%d want %d", frame, got, want)
		}
	}

	first, err := a.Kick(kickRequest(0, "A", 1, 10, 1))
	if err != nil {
		fail(&violations, "first kick: %v", err)
	}
	if first.LockUntil != 10 {
		fail(&violations, "first LockUntil=%d want10", first.LockUntil)
	}
	for frame := 0; frame <= 10; frame++ {
		want := 0
		if frame < 10 {
			want = 10 - frame
		}
		checkRemaining(frame, want)
	}

	second, err := a.Kick(kickRequest(10, "A", 1, 10, 1))
	if err != nil {
		fail(&violations, "second endpoint kick: %v", err)
	}
	if second.LockUntil != 20 || second.Used != 2 || second.Remaining != 1 {
		fail(&violations, "second result=%+v want used2 remaining1 lock20", second)
	}
	for frame := 10; frame <= 20; frame++ {
		want := 0
		if frame < 20 {
			want = 20 - frame
		}
		checkRemaining(frame, want)
	}

	if _, err := a.Kick(kickRequest(15, "A", 1, 10, 1)); !errors.Is(err, impl.ErrWallLocked) {
		fail(&violations, "frame15 sampling error=%v want ErrWallLocked", err)
	}
	checkRemaining(15, 5)

	metrics := map[string]any{
		"lock_samples":             samples,
		"lock_deviation_frames":    deviationFrames,
		"max_abs_deviation_frames": maxDeviation,
		"final_frame":              a.Frame(),
	}
	if deviationFrames != 0 || maxDeviation != 0 {
		fail(&violations, "lock remaining threshold requires zero deviation")
	}
	return finishScenario("goal2_lock_remaining_exact", started, violations, metrics)
}

func runNearAlternationMatrix() scenario {
	started := time.Now()
	var violations []string
	matrix := []map[string]any{}
	falseResets := 0
	resetDelays := 0
	maxResetDelay := 0

	for _, gap := range []int{0, 1, 29, 30, 39, 40, 41, 42, 70, 100} {
		cfg := baseConfig()
		a := impl.NewWallKickArbiter(cfg)
		if err := a.RegisterWall(impl.WallSpec{ID: "A", PosX: 0, NormalX: 1}); err != nil {
			fail(&violations, "gap=%d register A: %v", gap, err)
			continue
		}
		if err := a.RegisterWall(impl.WallSpec{ID: "B", PosX: gap, NormalX: -1}); err != nil {
			fail(&violations, "gap=%d register B: %v", gap, err)
			continue
		}
		if err := a.SetAirborne(true, 0); err != nil {
			fail(&violations, "gap=%d airborne: %v", gap, err)
			continue
		}
		if _, err := a.Kick(kickRequest(0, "A", 1, 10, 1)); err != nil {
			fail(&violations, "gap=%d A kick: %v", gap, err)
			continue
		}
		result, err := a.Kick(kickRequest(1, "B", -1, 10, -1))
		if err != nil {
			fail(&violations, "gap=%d B immediate switch rejected: %v", gap, err)
			continue
		}
		delay := result.Frame - 1
		resetDelays++
		if delay > maxResetDelay {
			maxResetDelay = delay
		}
		if delay != 0 {
			fail(&violations, "gap=%d switch reset delay=%d frames", gap, delay)
		}
		grouped := gap <= cfg.GapThreshold
		wantUsed := 1
		if grouped {
			wantUsed = 2
			if result.Used == 1 && result.Remaining == 2 {
				falseResets++
				fail(&violations, "gap=%d near wall restarted budget: %+v", gap, result)
			}
		}
		if result.Used != wantUsed || result.Remaining != cfg.MaxSameWall-result.Used {
			fail(&violations, "gap=%d result=%+v want used=%d grouped=%v", gap, result, wantUsed, grouped)
		}
		if result.ImpulseX != 200 || result.ImpulseY != 300 {
			fail(&violations, "gap=%d near switch impulse=%+v", gap, result)
		}
		matrix = append(matrix, map[string]any{
			"gap": gap, "grouped": grouped, "used": result.Used,
			"remaining": result.Remaining, "lock_until": result.LockUntil, "reset_delay": delay,
		})
	}

	a := impl.NewWallKickArbiter(baseConfig())
	_ = a.RegisterWall(impl.WallSpec{ID: "A", PosX: 0, NormalX: 1})
	_ = a.RegisterWall(impl.WallSpec{ID: "NEAR", PosX: 30, NormalX: -1})
	_ = a.SetAirborne(true, 0)
	if _, err := a.Kick(kickRequest(0, "A", 1, 10, 1)); err != nil {
		fail(&violations, "pair A: %v", err)
	}
	if _, err := a.Kick(kickRequest(2, "NEAR", -1, 10, -1)); err != nil {
		fail(&violations, "pair NEAR: %v", err)
	}
	if _, err := a.Kick(kickRequest(10, "A", 1, 10, 1)); err != nil {
		fail(&violations, "pair A exhaustion kick: %v", err)
	}
	if _, err := a.Kick(kickRequest(12, "NEAR", -1, 10, -1)); !errors.Is(err, impl.ErrWallExhausted) {
		fail(&violations, "near pair after shared budget error=%v want ErrWallExhausted", err)
	}

	metrics := map[string]any{
		"gap_matrix":             matrix,
		"near_wall_false_reset":  falseResets,
		"switch_reset_samples":   resetDelays,
		"max_switch_reset_delay": maxResetDelay,
		"pair_stats":             a.Stats(),
	}
	if falseResets != 0 || maxResetDelay != 0 {
		fail(&violations, "alternation precision thresholds not met")
	}
	return finishScenario("goal2_near_wall_alternation", started, violations, metrics)
}

func runSnapshotRestore() scenario {
	started := time.Now()
	var violations []string
	a := impl.NewWallKickArbiter(baseConfig())
	_ = a.RegisterWall(impl.WallSpec{ID: "A", PosX: 0, NormalX: 1})
	_ = a.RegisterWall(impl.WallSpec{ID: "NEAR", PosX: 30, NormalX: -1})
	_ = a.SetAirborne(true, 0)
	_, _ = a.Kick(kickRequest(0, "A", 1, 10, 1))
	_, _ = a.Kick(kickRequest(2, "NEAR", -1, 10, -1))
	if _, err := a.Kick(kickRequest(3, "A", 1, 10, 1)); !errors.Is(err, impl.ErrWallLocked) {
		fail(&violations, "frame3 locked sample error=%v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		fail(&violations, "snapshot: %v", err)
		return finishScenario("snapshot_restore_ownership", started, violations, map[string]any{})
	}
	restored := impl.NewWallKickArbiter(baseConfig())
	if err := restored.Restore(data); err != nil {
		fail(&violations, "restore: %v", err)
	}
	divergence := 0
	for frame := 3; frame <= 25; frame++ {
		if a.LockRemaining("A", frame) != restored.LockRemaining("A", frame) ||
			a.LockRemaining("NEAR", frame) != restored.LockRemaining("NEAR", frame) {
			divergence++
			fail(&violations, "lock divergence frame %d", frame)
		}
	}
	liveStates := a.WallStates()
	restoredStates := restored.WallStates()
	if !reflect.DeepEqual(liveStates, restoredStates) {
		fail(&violations, "WallStates mismatch live=%+v restored=%+v", liveStates, restoredStates)
	}
	if !reflect.DeepEqual(a.Stats(), restored.Stats()) {
		fail(&violations, "Stats mismatch live=%+v restored=%+v", a.Stats(), restored.Stats())
	}

	malformed := [][]byte{nil, {}, []byte("bad"), []byte(`{"magic":"x"}`), []byte(`{"magic":"gsb-batch67-go-game-dev-07-wall-kick","version":1,"frame":-1}`)}
	mutated := 0
	for index, bad := range malformed {
		beforeStats := restored.Stats()
		beforeStates := restored.WallStates()
		if err := restored.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			fail(&violations, "malformed %d error=%v want ErrBadSnapshot", index, err)
		}
		if !reflect.DeepEqual(beforeStats, restored.Stats()) || !reflect.DeepEqual(beforeStates, restored.WallStates()) {
			mutated++
		}
	}
	metrics := map[string]any{
		"lock_divergence_frames": divergence,
		"malformed_cases":        len(malformed),
		"bad_restore_mutations":  mutated,
		"snapshot_bytes":         len(data),
	}
	if divergence != 0 || mutated != 0 {
		fail(&violations, "snapshot exactness/atomicity thresholds not met")
	}
	return finishScenario("snapshot_restore_ownership", started, violations, metrics)
}

func runLandingRelease() scenario {
	started := time.Now()
	var violations []string
	a := impl.NewWallKickArbiter(baseConfig())
	_ = a.RegisterWall(impl.WallSpec{ID: "A", PosX: 0, NormalX: 1})
	_ = a.SetAirborne(true, 0)
	if _, err := a.Kick(kickRequest(0, "A", 1, 20, 1)); err != nil {
		fail(&violations, "kick1: %v", err)
	}
	if _, err := a.Kick(kickRequest(10, "A", 1, 20, 1)); err != nil {
		fail(&violations, "kick2: %v", err)
	}
	if err := a.SetAirborne(false, 20); err != nil {
		fail(&violations, "landing: %v", err)
	}
	state, ok := a.WallState("A")
	if !ok || state.Used != 0 || state.Remaining != 3 || state.LockUntil != 0 || state.LockRemaining != 0 {
		fail(&violations, "post-landing state=%+v ok=%v", state, ok)
	}
	if err := a.SetAirborne(true, 21); err != nil {
		fail(&violations, "re-airborne: %v", err)
	}
	result, err := a.Kick(kickRequest(21, "A", 1, 20, 1))
	if err != nil {
		fail(&violations, "post-landing kick: %v", err)
	}
	if result.Used != 1 || result.Remaining != 2 || result.LockUntil != 31 || result.ImpulseX != -200 || result.ImpulseY != 300 {
		fail(&violations, "post-landing result=%+v", result)
	}
	return finishScenario("landing_releases_lock_and_budget", started, violations, map[string]any{"result": result, "stats": a.Stats()})
}

func runStress(lanes, perLane int) scenario {
	started := time.Now()
	var violations []string
	cfg := baseConfig()
	cfg.MaxSameWall = 1_000_000
	cfg.WallLockFrames = 4
	cfg.MaxKicksPerFrame = 1000
	a := impl.NewWallKickArbiter(cfg)
	const wallCount = 32
	specs := make([]impl.WallSpec, wallCount)
	for i := range specs {
		normal := 1
		if i%2 == 1 {
			normal = -1
		}
		specs[i] = impl.WallSpec{ID: fmt.Sprintf("W%02d", i), PosX: i * 1000, NormalX: normal}
		if err := a.RegisterWall(specs[i]); err != nil {
			fail(&violations, "register %s: %v", specs[i].ID, err)
		}
	}
	if err := a.SetAirborne(true, 0); err != nil {
		fail(&violations, "stress airborne: %v", err)
	}

	var frameCounter int64
	var successes, rejections, snapshots, restores, badResults, panics int64
	var wg sync.WaitGroup
	for lane := 0; lane < lanes; lane++ {
		wg.Add(1)
		go func(lane int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
					fmt.Fprintf(os.Stderr, "panic lane %d: %v\n", lane, recovered)
				}
			}()
			for iteration := 0; iteration < perLane; iteration++ {
				frame := int(atomic.AddInt64(&frameCounter, 1))
				spec := specs[(lane+iteration)%wallCount]
				result, err := a.Kick(kickRequest(frame, spec.ID, spec.NormalX, 1+(iteration%29), spec.NormalX))
				if err == nil {
					atomic.AddInt64(&successes, 1)
					if result.ImpulseX != -cfg.KickImpulse*spec.NormalX || result.ImpulseY != cfg.UpImpulse {
						atomic.AddInt64(&badResults, 1)
					}
				} else {
					atomic.AddInt64(&rejections, 1)
				}
				if iteration%100 == 0 {
					_, _ = a.WallState(spec.ID)
					_ = a.WallStates()
					_ = a.Stats()
					_ = a.LockRemaining(spec.ID, frame)
				}
				if iteration%250 == 0 {
					data, err := a.Snapshot()
					if err != nil {
						atomic.AddInt64(&badResults, 1)
						continue
					}
					atomic.AddInt64(&snapshots, 1)
					restored := impl.NewWallKickArbiter(cfg)
					if err := restored.Restore(data); err != nil || len(restored.WallStates()) != wallCount {
						atomic.AddInt64(&badResults, 1)
					} else {
						atomic.AddInt64(&restores, 1)
					}
				}
			}
		}(lane)
	}
	wg.Wait()

	if data, err := a.Snapshot(); err != nil {
		fail(&violations, "final snapshot: %v", err)
	} else {
		restored := impl.NewWallKickArbiter(cfg)
		if err := restored.Restore(data); err != nil {
			fail(&violations, "final restore: %v", err)
		}
	}

	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	elapsed := time.Since(started)
	ops := int64(lanes * perLane)
	stats := a.Stats()
	if stats.Kicks != int(successes) || stats.Rejected != int(rejections) {
		fail(&violations, "stats ledger Kicks=%d Rejected=%d but counters success=%d reject=%d", stats.Kicks, stats.Rejected, successes, rejections)
	}
	if atomic.LoadInt64(&panics) != 0 || atomic.LoadInt64(&badResults) != 0 {
		fail(&violations, "stress panics=%d badResults=%d", panics, badResults)
	}

	metrics := map[string]any{
		"lanes":            lanes,
		"per_lane":         perLane,
		"operations":       ops,
		"successes":        atomic.LoadInt64(&successes),
		"rejections":       atomic.LoadInt64(&rejections),
		"snapshots":        atomic.LoadInt64(&snapshots),
		"restores":         atomic.LoadInt64(&restores),
		"panics":           atomic.LoadInt64(&panics),
		"bad_results":      atomic.LoadInt64(&badResults),
		"elapsed_ms":       elapsed.Milliseconds(),
		"ops_per_second":   float64(ops) / elapsed.Seconds(),
		"goroutines":       runtime.NumGoroutine(),
		"heap_alloc_bytes": mem.HeapAlloc,
		"heap_objects":     mem.HeapObjects,
		"wall_states":      len(a.WallStates()),
		"stats":            stats,
	}
	return finishScenario("concurrent_online_stress", started, violations, metrics)
}

func runEdges() scenario {
	started := time.Now()
	var violations []string
	a := impl.NewWallKickArbiter(impl.WallConfig{})
	operations := 0
	safe := func(name string, operation func()) {
		operations++
		defer func() {
			if recovered := recover(); recovered != nil {
				fail(&violations, "edge %s panicked: %v", name, recovered)
			}
		}()
		operation()
	}
	safe("empty_register", func() { _ = a.RegisterWall(impl.WallSpec{}) })
	safe("blank_id", func() { _ = a.RegisterWall(impl.WallSpec{ID: " ", NormalX: 1}) })
	safe("bad_normal", func() { _ = a.RegisterWall(impl.WallSpec{ID: "X", NormalX: 2}) })
	safe("duplicate", func() {
		_ = a.RegisterWall(impl.WallSpec{ID: "X", NormalX: 1})
		_ = a.RegisterWall(impl.WallSpec{ID: "X", NormalX: 1})
	})
	safe("unknown_state", func() { _, _ = a.WallState("") })
	safe("all_states", func() { _ = a.WallStates() })
	safe("negative_air_frame", func() { _ = a.SetAirborne(true, -1) })
	safe("grounded_landing", func() { _ = a.SetAirborne(false, 0) })
	safe("zero_request", func() { _, _ = a.Kick(impl.KickRequest{}) })
	safe("negative_frame", func() { _, _ = a.Kick(kickRequest(-1, "X", 1, 0, 1)) })
	safe("negative_distance", func() { _, _ = a.Kick(kickRequest(0, "X", 1, -1, 1)) })
	safe("negative_lock_frame", func() { _ = a.LockRemaining("X", -1) })
	safe("nil_restore", func() { _ = a.Restore(nil) })
	safe("json_restore", func() { _ = a.Restore([]byte("{not-json")) })
	return finishScenario("null_duplicate_out_of_range_timing_edges", started, violations, map[string]any{"operations": operations})
}

func main() {
	cfgArgs := args{}
	flag.IntVar(&cfgArgs.Lanes, "lanes", 16, "concurrent worker lanes")
	flag.IntVar(&cfgArgs.PerLane, "n", 5000, "operations per lane")
	flag.StringVar(&cfgArgs.Report, "report", "artifacts/acceptance-report.json", "JSON report path")
	flag.StringVar(&cfgArgs.CPUProfile, "cpuprofile", "", "write CPU profile")
	flag.StringVar(&cfgArgs.MutexProfile, "mutexprofile", "", "write mutex contention profile")
	flag.StringVar(&cfgArgs.Trace, "trace", "", "write Go execution trace")
	flag.Parse()

	if cfgArgs.CPUProfile != "" {
		file, err := os.Create(cfgArgs.CPUProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create CPU profile: %v\n", err)
			os.Exit(2)
		}
		_ = pprof.StartCPUProfile(file)
		defer func() {
			pprof.StopCPUProfile()
			_ = file.Close()
		}()
	}
	if cfgArgs.MutexProfile != "" {
		runtime.SetMutexProfileFraction(1)
		file, err := os.Create(cfgArgs.MutexProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create mutex profile: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			_ = pprof.Lookup("mutex").WriteTo(file, 0)
			_ = file.Close()
		}()
	}
	if cfgArgs.Trace != "" {
		file, err := os.Create(cfgArgs.Trace)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create trace: %v\n", err)
			os.Exit(2)
		}
		if err := trace.Start(file); err != nil {
			fmt.Fprintf(os.Stderr, "start trace: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			trace.Stop()
			_ = file.Close()
		}()
	}

	report := report{
		StartedAt: time.Now().Format(time.RFC3339),
		GoVersion: runtime.Version(),
		Args:      cfgArgs,
	}
	report.Scenarios = []scenario{
		runGoal1(),
		runGoal2LockExact(),
		runNearAlternationMatrix(),
		runSnapshotRestore(),
		runLandingRelease(),
		runStress(cfgArgs.Lanes, cfgArgs.PerLane),
		runEdges(),
	}
	report.Passed = true
	for _, scenarioResult := range report.Scenarios {
		if !scenarioResult.Pass {
			report.Passed = false
			report.Violations = append(report.Violations, scenarioResult.Name+": "+fmt.Sprint(scenarioResult.Violations))
		}
	}

	if cfgArgs.Report != "" {
		if err := os.MkdirAll(filepath.Dir(cfgArgs.Report), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "create report directory: %v\n", err)
			os.Exit(2)
		}
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "marshal report: %v\n", err)
			os.Exit(2)
		}
		if err := os.WriteFile(cfgArgs.Report, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write report: %v\n", err)
			os.Exit(2)
		}
	}

	summary, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(summary))
	if !report.Passed {
		os.Exit(1)
	}
}
