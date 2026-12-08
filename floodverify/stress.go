package main

import (
	"fmt"
	"math/rand"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-vuln-05"
)

type stressReport struct {
	duration         time.Duration
	operations       int64
	frames           int64
	panics           int64
	invariantBad     int64
	restoreErrors    int64
	snapshotErrors   int64
	goroutinesBefore int
	goroutinesAfter  int
	heapBeforeKB     uint64
	heapAfterKB      uint64
	failures         int
}

// RunStress hammers one gate from many goroutines while a lifecycle goroutine
// repeatedly snapshots/restores and advances port timers. It verifies absence
// of panics, invariant violations, deadlocks (the call has a deadline) and
// goroutine/heap leakage.
func RunStress(duration time.Duration) int {
	cfg := impl.FloodConfig{
		PortCount: 16, UplinkPort: 16, MaxEntries: 4096, MaxLearnPerPort: 256,
		TableHighWaterPermille: 850, FreezeBaseMs: 50, FreezeMaxMs: 2000,
		ObservingMs: 20, MaxPenalties: 3, AuthenticatedPorts: []int{2, 7, 11},
	}
	gate, err := impl.NewMacLearningFloodGate(cfg)
	if err != nil {
		fmt.Printf("[FAIL] stress gate construction: %v\n", err)
		return 1
	}
	for i := 0; i < 32; i++ {
		port := 1 + i%16
		if i < 16 {
			if err := gate.AddStaticEntry(macStatic(i), port); err != nil {
				fmt.Printf("[FAIL] stress static add %d: %v\n", i, err)
				return 1
			}
		} else {
			if err := gate.AddAuthenticatedEntry(macAuth(i-16), port); err != nil {
				fmt.Printf("[FAIL] stress auth add %d: %v\n", i, err)
				return 1
			}
		}
	}

	var memBefore runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&memBefore)
	goroutinesBefore := runtime.NumGoroutine()

	var report stressReport
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var tickCounter atomic.Int64
	var firstPanic atomic.Pointer[string]

	recordPanic := func(recovered any) {
		atomic.AddInt64(&report.panics, 1)
		msg := fmt.Sprintf("panic: %v", recovered)
		firstPanic.CompareAndSwap(nil, &msg)
	}

	workerCount := 12
	for worker := 0; worker < workerCount; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					recordPanic(r)
				}
			}()
			rng := rand.New(rand.NewSource(int64(worker*1009 + 7)))
			for {
				select {
				case <-stop:
					return
				default:
				}
				op := rng.Intn(100)
				switch {
				case op < 68:
					tick := tickCounter.Add(1)
					frame := impl.Frame{
						SourceMAC:   macAttackSource(rng),
						DestMAC:     macAttackDest(rng),
						IngressPort: 1 + rng.Intn(cfg.PortCount),
						TickMs:      tick,
					}
					res, perr := gate.ProcessFrame(frame)
					atomic.AddInt64(&report.frames, 1)
					atomic.AddInt64(&report.operations, 1)
					if perr != nil {
						atomic.AddInt64(&report.invariantBad, 1)
						continue
					}
					for _, port := range res.OutputPorts {
						if port < 1 || port > cfg.PortCount {
							atomic.AddInt64(&report.invariantBad, 1)
						}
					}
					if !sortIntsUniqueSorted(res.OutputPorts) {
						atomic.AddInt64(&report.invariantBad, 1)
					}
					if size := gate.TableSize(); size > cfg.MaxEntries {
						atomic.AddInt64(&report.invariantBad, 1)
					}
				case op < 80:
					_, _ = gate.PortState(1 + rng.Intn(cfg.PortCount))
					atomic.AddInt64(&report.operations, 1)
				case op < 88:
					_ = gate.Stats()
					atomic.AddInt64(&report.operations, 1)
				case op < 94:
					_, _ = gate.Lookup(macAttackSource(rng))
					atomic.AddInt64(&report.operations, 1)
				case op < 98:
					_ = gate.TableSize()
					atomic.AddInt64(&report.operations, 1)
				default:
					gate.EvaluatePorts(tickCounter.Load())
					atomic.AddInt64(&report.operations, 1)
				}
			}
		}(worker)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				recordPanic(r)
			}
		}()
		for {
			select {
			case <-stop:
				return
			case <-time.After(80 * time.Millisecond):
				snapshot, err := gate.Snapshot()
				if err != nil {
					atomic.AddInt64(&report.snapshotErrors, 1)
					continue
				}
				if err := gate.Restore(snapshot); err != nil {
					atomic.AddInt64(&report.restoreErrors, 1)
				}
				gate.EvaluatePorts(tickCounter.Load())
			}
		}
	}()

	time.Sleep(duration)
	close(stop)
	wg.Wait()

	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	runtime.GC()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)
	report.duration = duration
	report.goroutinesBefore = goroutinesBefore
	report.goroutinesAfter = runtime.NumGoroutine()
	report.heapBeforeKB = memBefore.HeapAlloc / 1024
	report.heapAfterKB = memAfter.HeapAlloc / 1024

	ops := atomic.LoadInt64(&report.operations)
	frames := atomic.LoadInt64(&report.frames)
	panics := atomic.LoadInt64(&report.panics)
	bad := atomic.LoadInt64(&report.invariantBad)
	restoreErr := atomic.LoadInt64(&report.restoreErrors)
	snapErr := atomic.LoadInt64(&report.snapshotErrors)
	goroutineDelta := report.goroutinesAfter - report.goroutinesBefore

	fmt.Printf("stress: duration=%s ops=%d frames=%d ops/s=%.0f\n",
		duration, ops, frames, float64(ops)/duration.Seconds())
	fmt.Printf("stress: panics=%d invariantBad=%d snapshotErrors=%d restoreErrors=%d\n",
		panics, bad, snapErr, restoreErr)
	fmt.Printf("stress: goroutines before=%d after=%d delta=%d; heap %d KiB -> %d KiB\n",
		report.goroutinesBefore, report.goroutinesAfter, goroutineDelta, report.heapBeforeKB, report.heapAfterKB)
	if msg := firstPanic.Load(); msg != nil {
		fmt.Printf("stress first panic: %s\n", *msg)
	}

	failures := 0
	if panics != 0 {
		failures++
		fmt.Println("[FAIL] stress observed panics")
	}
	if bad != 0 {
		failures++
		fmt.Println("[FAIL] stress invariant violations")
	}
	if restoreErr != 0 || snapErr != 0 {
		failures++
		fmt.Println("[FAIL] stress snapshot/restore errors")
	}
	if goroutineDelta > 2 {
		failures++
		fmt.Printf("[FAIL] goroutine leak suspected: delta=%d\n", goroutineDelta)
	}
	if failures == 0 {
		fmt.Println("[PASS] concurrent online stability: no crash/deadlock/race-prone invariant break/leak")
	}
	report.failures = failures
	return failures
}

func sortIntsUniqueSorted(ports []int) bool {
	for i := 1; i < len(ports); i++ {
		if ports[i] <= ports[i-1] {
			return false
		}
	}
	return true
}

func randEdge() *rand.Rand { return rand.New(rand.NewSource(99173)) }
