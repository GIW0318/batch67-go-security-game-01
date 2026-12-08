package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-auth-04"
)

func runSoak(duration time.Duration, workers int, artifactDir string) {
	if workers < 1 {
		workers = 1
	}
	isolatedWorkers := workers / 2
	sharedWorkers := workers - isolatedWorkers
	if isolatedWorkers == 0 {
		isolatedWorkers = 1
		sharedWorkers = workers - 1
	}
	if sharedWorkers < 1 {
		sharedWorkers = 1
	}

	goroutinesBefore := runtime.NumGoroutine()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	deadline := time.Now().Add(duration)

	var isolatedSessions, isolatedTrips, isolatedSeals, isolatedOpens int64
	var sharedSessions, sharedTrips, sharedSeals, sharedOpens int64
	var expectedRejects, unexpectedErrors, panics int64
	var wg sync.WaitGroup

	for worker := 0; worker < isolatedWorkers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
					recordFirstError("isolated soak worker %d panic: %v", worker, recovered)
				}
			}()
			localSequence := 0
			for time.Now().Before(deadline) {
				d := newChannel(8, 64, 64, 30)
				session, err := openSession(d)
				if err != nil {
					atomic.AddInt64(&unexpectedErrors, 1)
					recordFirstError("isolated open worker=%d: %v", worker, err)
					continue
				}
				atomic.AddInt64(&isolatedSessions, 1)
				var lastFrame []byte
				successfulTrips := 0
				for round := 0; round < 3; round++ {
					localSequence++
					payload := []byte(fmt.Sprintf("isolated-%d-%d-%04d", worker, round, localSequence))
					frame, err := d.SealMessage(session.ID, payload)
					atomic.AddInt64(&isolatedSeals, 1)
					if err != nil {
						atomic.AddInt64(&unexpectedErrors, 1)
						recordFirstError("isolated seal worker=%d round=%d: %v", worker, round, err)
						break
					}
					opened, err := d.OpenMessage(session.ID, frame)
					atomic.AddInt64(&isolatedOpens, 1)
					if err != nil {
						atomic.AddInt64(&unexpectedErrors, 1)
						recordFirstError("isolated open worker=%d round=%d: %v", worker, round, err)
						break
					}
					if bytes.Equal(opened, payload) {
						atomic.AddInt64(&isolatedTrips, 1)
						successfulTrips++
					} else {
						atomic.AddInt64(&unexpectedErrors, 1)
						recordFirstError("isolated payload mismatch worker=%d round=%d", worker, round)
					}
					lastFrame = frame
				}
				if successfulTrips == 3 && lastFrame != nil {
					_, err := d.OpenMessage(session.ID, lastFrame)
					switch {
					case errors.Is(err, impl.ErrCounterMismatch):
						atomic.AddInt64(&expectedRejects, 1)
					case err == nil:
						atomic.AddInt64(&unexpectedErrors, 1)
						recordFirstError("isolated replay accepted worker=%d", worker)
					default:
						atomic.AddInt64(&unexpectedErrors, 1)
						recordFirstError("isolated replay worker=%d: %v", worker, err)
					}
				}
			}
		}(worker)
	}

	sharedChannel := newChannel(8, 1_000_000, 4096, 1<<62)
	for worker := 0; worker < sharedWorkers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
					recordFirstError("shared soak worker %d panic: %v", worker, recovered)
				}
			}()
			sessions := make([]impl.PaceSession, 0, 8)
			for index := 0; index < 8; index++ {
				session, err := openSession(sharedChannel)
				if err != nil {
					atomic.AddInt64(&unexpectedErrors, 1)
					recordFirstError("shared session setup worker=%d index=%d: %v", worker, index, err)
					return
				}
				sessions = append(sessions, session)
			}
			atomic.AddInt64(&sharedSessions, int64(len(sessions)))
			counter := 0
			for time.Now().Before(deadline) {
				session := sessions[counter%len(sessions)]
				counter++
				payload := []byte(fmt.Sprintf("shared-%d-%06d", worker, counter))
				frame, err := sharedChannel.SealMessage(session.ID, payload)
				atomic.AddInt64(&sharedSeals, 1)
				if err != nil {
					atomic.AddInt64(&unexpectedErrors, 1)
					recordFirstError("shared seal worker=%d counter=%d: %v", worker, counter, err)
					continue
				}
				opened, err := sharedChannel.OpenMessage(session.ID, frame)
				atomic.AddInt64(&sharedOpens, 1)
				if err != nil {
					atomic.AddInt64(&unexpectedErrors, 1)
					recordFirstError("shared open worker=%d counter=%d: %v", worker, counter, err)
					continue
				}
				if bytes.Equal(opened, payload) {
					atomic.AddInt64(&sharedTrips, 1)
				} else {
					atomic.AddInt64(&unexpectedErrors, 1)
					recordFirstError("shared payload mismatch worker=%d counter=%d", worker, counter)
				}
			}
		}(worker)
	}

	wg.Wait()
	time.Sleep(100 * time.Millisecond)
	runtime.GC()
	runtime.GC()

	goroutinesAfter := runtime.NumGoroutine()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)

	var goroutineDump bytes.Buffer
	if profile := pprof.Lookup("goroutine"); profile != nil {
		_ = profile.WriteTo(&goroutineDump, 2)
	}
	goroutinePath := filepath.Join(artifactDir, "uid74270-goroutines.txt")
	if err := os.WriteFile(goroutinePath, goroutineDump.Bytes(), 0o644); err != nil {
		fmt.Printf("[WARN] write goroutine dump: %v\n", err)
	}

	totalTrips := atomic.LoadInt64(&isolatedTrips) + atomic.LoadInt64(&sharedTrips)
	totalSeals := atomic.LoadInt64(&isolatedSeals) + atomic.LoadInt64(&sharedSeals)
	totalOpens := atomic.LoadInt64(&isolatedOpens) + atomic.LoadInt64(&sharedOpens)
	goroutineDelta := goroutinesAfter - goroutinesBefore
	pass := unexpectedErrors == 0 && panics == 0 && goroutineDelta <= 0

	report.Soak = map[string]any{
		"durationSec":              int(duration.Seconds()),
		"readerWorkers":            workers,
		"isolatedWorkers":          isolatedWorkers,
		"sharedWorkers":            sharedWorkers,
		"readerSessions":           atomic.LoadInt64(&isolatedSessions) + atomic.LoadInt64(&sharedSessions),
		"isolatedDocumentSessions": atomic.LoadInt64(&isolatedSessions),
		"sharedChannelSessions":    atomic.LoadInt64(&sharedSessions),
		"roundTrips":               totalTrips,
		"sealCalls":                totalSeals,
		"openCalls":                totalOpens,
		"legitRoundTrips":          totalTrips,
		"expectedRejects":          atomic.LoadInt64(&expectedRejects),
		"unexpectedErrors":         atomic.LoadInt64(&unexpectedErrors),
		"panics":                   atomic.LoadInt64(&panics),
		"goroutinesBefore":         goroutinesBefore,
		"goroutinesAfter":          goroutinesAfter,
		"goroutineDelta":           goroutineDelta,
		"heapAllocBeforeMB":        float64(memBefore.Alloc) / 1024 / 1024,
		"heapAllocAfterMB":         float64(memAfter.Alloc) / 1024 / 1024,
		"goroutineDump":            goroutinePath,
		"firstErrors":              firstErrorDetails(),
		"pass":                     pass,
	}
	addScenario("concurrency/soak-stable", pass,
		fmt.Sprintf("workers=%d (isolated=%d shared=%d) sessions=%d roundTrips=%d seals=%d opens=%d expectedRejects=%d unexpected=%d panics=%d goroutineDelta=%d heap %.1f->%.1fMB",
			workers, isolatedWorkers, sharedWorkers, report.Soak["readerSessions"], totalTrips, totalSeals, totalOpens,
			atomic.LoadInt64(&expectedRejects), unexpectedErrors, panics, goroutineDelta,
			report.Soak["heapAllocBeforeMB"], report.Soak["heapAllocAfterMB"]),
		report.Soak)
}
