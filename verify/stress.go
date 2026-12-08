package main

import (
	"fmt"
	"math/rand"
	"runtime"
	"sync"
	"time"

	impl "gsb/batch67-go-game-av-03"
)

// runStress drives many concurrent full track lifecycles against one shared
// trimmer while observers read stats/states and snapshot. The library mutex
// serialises all state access; run the harness under `go run -race` for the
// race detector. It also checks goroutine settlement (leak signal).
func runStress(rep *report, workers, cycles int) {
	fmt.Printf("\n[stress] concurrent online workload: workers=%d cycles=%d\n", workers, cycles)
	if workers <= 0 {
		workers = 24
	}
	if cycles <= 0 {
		cycles = 100
	}

	g := impl.NewGaplessPrimingTrim(impl.TrimConfig{
		MaxTracks: workers + 64, MaxEditEntries: 8, MaxDelaySamples: 256, MaxPadSamples: 256,
	})
	const observers = 8
	errCh := make(chan error, workers*cycles+observers*cycles*2+16)
	var wg sync.WaitGroup

	baselineGoroutines := runtime.NumGoroutine()

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(worker*7919 + 13)))
			for cycle := 0; cycle < cycles; cycle++ {
				id := fmt.Sprintf("w%03d-c%05d", worker, cycle)
				priming := rng.Intn(121)
				padding := rng.Intn(41)
				declared := int64(1 + rng.Intn(3000))
				spec := impl.TrackSpec{
					ID: id, DeclaredSamples: declared, PrimingSamples: priming,
					PaddingSamples: padding, HasDelayInfo: true,
				}
				if err := g.RegisterTrack(spec); err != nil {
					errCh <- err
					return
				}
				stream := buildStream(priming, int(declared), padding, 2_000_000)
				chunkSize := 1 + rng.Intn(200)
				if err := pushSizes(g, id, stream, fixedChunks(len(stream), chunkSize)); err != nil {
					errCh <- err
					return
				}
				summary, err := g.FinishTrack(id)
				if err != nil {
					errCh <- err
					return
				}
				if !summary.Matched || summary.Presented != declared {
					errCh <- fmt.Errorf("worker %d cycle %d bad summary %+v", worker, cycle, summary)
					return
				}
				got, err := g.Presented(id)
				if err != nil {
					errCh <- err
					return
				}
				want := ramp(2_000_000, declared)
				if len(got) != len(want) {
					errCh <- fmt.Errorf("worker %d cycle %d length %d want %d", worker, cycle, len(got), len(want))
					return
				}
				for i := range want {
					if got[i] != want[i] {
						errCh <- fmt.Errorf("worker %d cycle %d sample %d=%v want %v", worker, cycle, i, got[i], want[i])
						return
					}
				}
				if err := g.RemoveTrack(id); err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}

	for o := 0; o < observers; o++ {
		wg.Add(1)
		go func(observer int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(9000 + observer)))
			for i := 0; i < cycles*2; i++ {
				_ = g.Stats()
				_ = g.Tracks()
				if _, ok := g.TrackState(fmt.Sprintf("ghost-%d", rng.Intn(1000))); ok {
					errCh <- fmt.Errorf("observer saw ghost track")
				}
				if _, err := g.Snapshot(); err != nil {
					errCh <- err
				}
				if i%25 == 0 {
					runtime.Gosched()
				}
			}
		}(o)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Minute):
		rep.failf("stress deadlock/timeout after 10m")
		return
	}
	close(errCh)

	errorCount := 0
	for err := range errCh {
		if err != nil {
			errorCount++
			if errorCount <= 10 {
				rep.failf("stress error: %v", err)
			}
		}
	}

	stats := g.Stats()
	if stats.Tracks != 0 || stats.Registered != workers*cycles {
		rep.failf("stress final stats=%+v want Tracks=0 Registered=%d", stats, workers*cycles)
	}
	if errorCount == 0 && stats.Tracks == 0 && stats.Registered == workers*cycles {
		rep.okf("concurrent workload clean: %d lifecycles + %d observer loops, no errors", workers*cycles, observers*cycles*2)
	}

	// Goroutine settlement / leak check.
	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	runtime.GC()
	afterGoroutines := runtime.NumGoroutine()
	leak := afterGoroutines - baselineGoroutines
	fmt.Printf("[stress] goroutines baseline=%d after=%d delta=%d\n", baselineGoroutines, afterGoroutines, leak)
	if leak > 8 {
		rep.failf("possible goroutine leak: delta=%d", leak)
	} else {
		rep.okf("goroutine settlement bounded (delta=%d)", leak)
	}
}
