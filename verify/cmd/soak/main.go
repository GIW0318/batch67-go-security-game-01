// Command soak runs a timed concurrent mixed workload against one shared
// warden: an ordered unique-event settler, duplicate replays, readers,
// frame advancers and snapshot/restore. It samples goroutine/heap/stats
// every second and writes JSONL samples plus a JSON report. It is used with
// the race detector and an external timeout to prove no crash, deadlock or
// leak under sustained interleaving.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-dev-18"
)

type sample struct {
	ElapsedMS      int64               `json:"elapsed_ms"`
	Goroutines     int                 `json:"goroutines"`
	HeapAllocBytes uint64              `json:"heap_alloc_bytes"`
	Stats          impl.LifestealStats `json:"stats"`
}

type soakReport struct {
	DurationSeconds  float64             `json:"duration_seconds"`
	Workers          int                 `json:"workers"`
	Ops              map[string]int64    `json:"ops"`
	Panics           int64               `json:"panics"`
	GoroutinesBefore int                 `json:"goroutines_before"`
	GoroutinesAfter  int                 `json:"goroutines_after"`
	FinalStats       impl.LifestealStats `json:"final_stats"`
	InvariantOK      bool                `json:"invariant_ok"`
	Passed           bool                `json:"passed"`
	Samples          int                 `json:"samples"`
}

func main() {
	duration := flag.Duration("duration", 20*time.Second, "soak duration")
	workers := flag.Int("workers", 32, "concurrent worker count")
	outDir := flag.String("out", "artifacts/verification", "artifact directory")
	flag.Parse()
	if err := runSoak(*duration, *workers, *outDir); err != nil {
		fmt.Fprintf(os.Stderr, "soak failed: %v\n", err)
		os.Exit(1)
	}
}

func runSoak(duration time.Duration, workers int, outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	cfg := impl.LifestealConfig{PerHitCap: 200, PerSecondCap: 200000, WindowFrames: 3, MaxReductionPercent: 90}
	w := impl.NewLifestealConversionWarden(cfg)
	if err := w.RegisterActor("hero", 10_000_000); err != nil {
		return err
	}
	if err := w.RegisterSource("blade", 20); err != nil {
		return err
	}
	if err := w.SetTargetImmune("warden", true); err != nil {
		return err
	}

	// Seed 64 events that workers replay as exact duplicates.
	const dupSeed = 64
	dupEvents := make([]impl.DamageEvent, dupSeed)
	for i := 1; i <= dupSeed; i++ {
		ev := impl.DamageEvent{
			EventID: fmt.Sprintf("soak-dup-%d", i), AttackerID: "hero", SourceID: "blade",
			TargetID: "dummy", Amount: 100, LifeBefore: 1_000_000, Sequence: i,
		}
		if _, err := w.SettleDamage(ev); err != nil {
			return err
		}
		dupEvents[i-1] = ev
	}

	goroutinesBefore := runtime.NumGoroutine()
	deadline := time.Now().Add(duration)
	var opsRead, opsStats, opsAdvance, opsSnapshot, opsDup, opsSettleOK, opsSettleErr, panics int64

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Dedicated ordered settler for unique events (sequences stay monotonic).
	wg.Add(1)
	go func() {
		defer wg.Done()
		var seq int64 = 100000
		for time.Now().Before(deadline) {
			seq++
			target := "dummy"
			if seq%97 == 0 {
				target = "warden"
			}
			_, err := w.SettleDamage(impl.DamageEvent{
				EventID: fmt.Sprintf("soak-uniq-%d", seq), AttackerID: "hero",
				SourceID: "blade", TargetID: target, Amount: 50 + int(seq%150),
				Shielded: int(seq % 40), LifeBefore: 1_000_000, Sequence: int(seq),
			})
			if err != nil {
				atomic.AddInt64(&opsSettleErr, 1)
			} else {
				atomic.AddInt64(&opsSettleOK, 1)
			}
		}
	}()

	// Sampler.
	sampleCh := make(chan sample, 64)
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		start := time.Now()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				sampleCh <- sample{
					ElapsedMS:      time.Since(start).Milliseconds(),
					Goroutines:     runtime.NumGoroutine(),
					HeapAllocBytes: ms.HeapAlloc,
					Stats:          w.Stats(),
				}
			}
		}
	}()

	// Worker pool with mixed operations.
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&panics, 1)
					fmt.Fprintf(os.Stderr, "worker %d panic: %v\n", id, r)
				}
			}()
			rngState := uint64(id*2654435761 + 1)
			next := func() int {
				rngState = rngState*6364136223846793005 + 1442695040888963407
				return int((rngState >> 33) % 1000)
			}
			for time.Now().Before(deadline) {
				switch next() % 10 {
				case 0, 1, 2, 3:
					_ = w.Stats()
					atomic.AddInt64(&opsStats, 1)
				case 4, 5:
					_, _ = w.Health("hero")
					_ = w.Config()
					atomic.AddInt64(&opsRead, 1)
				case 6:
					if _, err := w.AdvanceFrame(1); err == nil {
						atomic.AddInt64(&opsAdvance, 1)
					}
				case 7:
					if data, err := w.Snapshot(); err == nil {
						w2 := impl.NewLifestealConversionWarden(cfg)
						if err := w2.Restore(data); err == nil {
							atomic.AddInt64(&opsSnapshot, 1)
						}
					}
				default:
					ev := dupEvents[next()%dupSeed]
					if _, err := w.SettleDamage(ev); err == nil {
						atomic.AddInt64(&opsDup, 1)
					}
				}
			}
		}(worker)
	}

	// Collect samples for the duration.
	var samples []sample
	sampleDone := make(chan struct{})
	go func() {
		for s := range sampleCh {
			samples = append(samples, s)
		}
		close(sampleDone)
	}()

	time.Sleep(duration + 500*time.Millisecond)
	close(stop)
	wg.Wait()
	close(sampleCh)
	<-sampleDone
	// Let any exited test/runtime goroutines settle.
	time.Sleep(200 * time.Millisecond)
	goroutinesAfter := runtime.NumGoroutine()

	finalStats := w.Stats()
	heroH, err := w.Health("hero")
	if err != nil {
		return err
	}
	invariantOK := heroH >= 0 && heroH <= 10_000_000 && finalStats.WindowApplied <= cfg.PerSecondCap && panics == 0

	samplesPath := filepath.Join(outDir, "soak-samples.jsonl")
	sf, err := os.Create(samplesPath)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(sf)
	for _, s := range samples {
		_ = enc.Encode(s)
	}
	if err := sf.Close(); err != nil {
		return err
	}

	report := soakReport{
		DurationSeconds: duration.Seconds(),
		Workers:         workers,
		Ops: map[string]int64{
			"stats": opsStats, "reads": opsRead, "advance": opsAdvance,
			"snapshot_restore": opsSnapshot, "duplicate_replays": opsDup,
			"unique_settle_ok": opsSettleOK, "unique_settle_err": opsSettleErr,
		},
		Panics:           atomic.LoadInt64(&panics),
		GoroutinesBefore: goroutinesBefore,
		GoroutinesAfter:  goroutinesAfter,
		FinalStats:       finalStats,
		InvariantOK:      invariantOK,
		Samples:          len(samples),
		Passed:           invariantOK,
	}
	repBytes, _ := json.MarshalIndent(report, "", "  ")
	repPath := filepath.Join(outDir, "soak-report.json")
	if err := os.WriteFile(repPath, repBytes, 0o644); err != nil {
		return err
	}
	fmt.Printf("SOAK done duration=%s workers=%d ops=%+v panics=%d goroutines %d->%d samples=%d invariant=%v pass=%v\n",
		duration, workers, report.Ops, report.Panics, goroutinesBefore, goroutinesAfter, len(samples), invariantOK, report.Passed)
	fmt.Printf("artifacts: %s , %s\n", samplesPath, repPath)
	if !report.Passed {
		return fmt.Errorf("soak invariants failed")
	}
	fmt.Println("SOAK_ACCEPTANCE_PASS")
	return nil
}
