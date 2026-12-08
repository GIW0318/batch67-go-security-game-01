package main

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-render-10"
)

// StressMetrics captures concurrency stability evidence.
type StressMetrics struct {
	Workers          int      `json:"workers"`
	Iterations       int64    `json:"iterations"`
	DurationMS       float64  `json:"duration_ms"`
	RefractCalls     int64    `json:"refract_calls"`
	OffsetCalls      int64    `json:"offset_calls"`
	ReadCalls        int64    `json:"read_calls"`
	SnapshotCalls    int64    `json:"snapshot_calls"`
	RestoreCalls     int64    `json:"restore_calls"`
	BeginFrameCalls  int64    `json:"beginframe_calls"`
	Panics           int64    `json:"panics"`
	Errors           int64    `json:"errors"`
	GoroutinesBefore int      `json:"goroutines_before"`
	GoroutinesAfter  int      `json:"goroutines_after"`
	GoroutinesPeak   int32    `json:"goroutines_peak"`
	InvariantErrors  []string `json:"invariant_errors"`
}

// RunStress mixes Refract/Offset/accessors/Snapshot/Restore/BeginFrame across
// many workers against one shared guard. Panics are recovered and counted.
func RunStress(workers int, iterationsPerWorker int, duration time.Duration) StressMetrics {
	m := StressMetrics{Workers: workers, InvariantErrors: []string{}}
	var errMu sync.Mutex
	invErrs := []string{}
	addInv := func(format string, args ...any) {
		errMu.Lock()
		defer errMu.Unlock()
		if len(invErrs) < 32 {
			invErrs = append(invErrs, fmt.Sprintf(format, args...))
		}
	}

	const w, h = 64, 64
	cfg := defaultAcceptCfg()
	g := impl.NewRefractionDepthGuard(cfg)
	cube := sentinelCube()
	_ = g.SetEnvironment(cube)

	frameColors := func(tag int) []impl.RGB {
		colors := encodedColors(w * h)
		for i := range colors {
			v := float64(tag*w*h+i+1) / encodeScale
			colors[i] = impl.RGB{R: v, G: v, B: v}
		}
		return colors
	}
	depths := make([]float64, w*h)
	for i := range depths {
		depths[i] = 20
	}
	if err := g.BeginFrame(1, w, h, impl.Camera{ID: 74356, Position: impl.Vec3{Z: 3}}, frameColors(1), depths); err != nil {
		addInv("initial BeginFrame: %v", err)
		return m
	}
	if _, err := g.Snapshot(); err != nil {
		addInv("initial Snapshot: %v", err)
		return m
	}

	m.GoroutinesBefore = runtime.NumGoroutine()
	var goroutinePeak int32
	deadline := time.Now().Add(duration)
	var wg sync.WaitGroup
	var globalIter int64
	totalBudget := int64(workers * iterationsPerWorker)

	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&m.Panics, 1)
					addInv("worker %d panic: %v", workerID, r)
				}
			}()
			rng := newRand(int64(workerID + 1009))
			for {
				if duration > 0 && time.Now().After(deadline) {
					return
				}
				if duration == 0 && atomic.LoadInt64(&globalIter) >= totalBudget {
					return
				}
				it := atomic.AddInt64(&globalIter, 1)
				atomic.AddInt64(&m.Iterations, 1)
				if ng := int32(runtime.NumGoroutine()); ng > atomic.LoadInt32(&goroutinePeak) {
					atomic.StoreInt32(&goroutinePeak, ng)
				}

				switch it % 10 {
				case 0, 1, 2, 3, 4, 5:
					p := impl.RefractPoint{
						X: rng.Intn(w), Y: rng.Intn(h), Depth: 5,
						Normal:    impl.Vec3{Z: 1},
						Incident:  impl.Vec3{X: 0.6, Z: -0.8},
						Thickness: 6 + float64(rng.Intn(20)),
					}
					if it%17 == 0 {
						p.Incident = impl.Vec3{X: 0.9, Z: -math.Sqrt(1 - 0.81)}
					}
					res, err := g.Refract(p)
					atomic.AddInt64(&m.RefractCalls, 1)
					if err != nil {
						atomic.AddInt64(&m.Errors, 1)
						addInv("Refract(%d,%d): %v", p.X, p.Y, err)
						return
					}
					if res.Retries > 4 {
						atomic.AddInt64(&m.Errors, 1)
						addInv("retries %d > 4 at (%d,%d)", res.Retries, p.X, p.Y)
					}
					if _, ok := g.Pixel(p.X, p.Y); !ok {
						atomic.AddInt64(&m.Errors, 1)
						addInv("Pixel missing after Refract (%d,%d)", p.X, p.Y)
					}
				case 6:
					p := impl.RefractPoint{X: rng.Intn(w), Y: rng.Intn(h), Depth: 5, Normal: impl.Vec3{Z: 1}, Incident: impl.Vec3{X: 0.6, Z: -0.8}}
					if _, _, err := g.Offset(p, rng.Intn(3)); err != nil && !isTIR(err) {
						atomic.AddInt64(&m.Errors, 1)
						addInv("Offset: %v", err)
					}
					atomic.AddInt64(&m.OffsetCalls, 1)
				case 7:
					_ = g.Stats()
					_ = g.Config()
					_ = g.Generation()
					_, _ = g.Camera()
					_, _ = g.Environment()
					if _, ok := g.Depth(rng.Intn(w), rng.Intn(h)); !ok {
						atomic.AddInt64(&m.Errors, 1)
					}
					atomic.AddInt64(&m.ReadCalls, 1)
				case 8:
					data, err := g.Snapshot()
					atomic.AddInt64(&m.SnapshotCalls, 1)
					if err != nil {
						atomic.AddInt64(&m.Errors, 1)
						addInv("Snapshot: %v", err)
						continue
					}
					if err := g.Restore(data); err != nil {
						atomic.AddInt64(&m.RestoreCalls, 1)
						atomic.AddInt64(&m.Errors, 1)
						addInv("Restore own snapshot: %v", err)
					} else {
						atomic.AddInt64(&m.RestoreCalls, 1)
					}
				case 9:
					tag := int(it%12) + 1
					if err := g.BeginFrame(int(it), w, h, impl.Camera{ID: int(it % 100000), Position: impl.Vec3{Z: 3}}, frameColors(tag), depths); err != nil {
						atomic.AddInt64(&m.Errors, 1)
						addInv("BeginFrame: %v", err)
					}
					atomic.AddInt64(&m.BeginFrameCalls, 1)
				}
				if duration == 0 && atomic.LoadInt64(&globalIter) >= totalBudget {
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	time.Sleep(100 * time.Millisecond)
	m.GoroutinesAfter = runtime.NumGoroutine()
	m.GoroutinesPeak = atomic.LoadInt32(&goroutinePeak)
	errMu.Lock()
	m.InvariantErrors = invErrs
	errMu.Unlock()
	return m
}
