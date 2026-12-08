package main

import (
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// PerfReport holds latency percentiles for ValidateProof.
type PerfReport struct {
	Samples          int
	Workers          int
	ContendedP50     time.Duration
	ContendedP95     time.Duration
	ContendedP99     time.Duration
	ContendedP999    time.Duration
	ContendedMax     time.Duration
	SequentialP50    time.Duration
	SequentialP95    time.Duration
	SequentialP99    time.Duration
	SequentialMax    time.Duration
	ValidateErrors   int64
	ContendedSamples []time.Duration
}

func percentile(sorted []time.Duration, q float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted))*q + 0.999)
	if idx < 1 {
		idx = 1
	}
	if idx > len(sorted) {
		idx = len(sorted)
	}
	return sorted[idx-1]
}

func summarize(lat []time.Duration) (p50, p95, p99, p999, max time.Duration) {
	sorted := make([]time.Duration, len(lat))
	copy(sorted, lat)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	p50 = percentile(sorted, 0.50)
	p95 = percentile(sorted, 0.95)
	p99 = percentile(sorted, 0.99)
	p999 = percentile(sorted, 0.999)
	max = sorted[len(sorted)-1]
	return
}

// runContendedPerf measures ValidateProof wall latency under W workers sharing
// one 4096-cap gate. Work is split into 4000-entry waves (the cap) with a
// barrier purge between waves; a light churner samples stats/trace and
// snapshots while measurements run. Only the ValidateProof call is timed.
func runContendedPerf(total, workers int, trace chan<- TraceSample) *PerfReport {
	g := newFixedGate(4096)
	if _, err := g.RegisterKey(keyID, publicKey); err != nil {
		panic(err)
	}
	waveSize := 4000
	waves := total / waveSize
	if waves < 1 {
		waves = 1
	}
	rep := &PerfReport{Workers: workers}
	var seq int64

	for w := 0; w < waves; w++ {
		clock := baseClock + 500_000 + int64(w)*120
		var localLat [][]time.Duration
		var latMu sync.Mutex
		var wg sync.WaitGroup

		stopChurn := make(chan struct{})
		var churnWg sync.WaitGroup
		churnWg.Add(1)
		go func() {
			defer churnWg.Done()
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			ticks := 0
			for {
				select {
				case <-stopChurn:
					return
				case <-ticker.C:
					_ = g.Stats()
					tr := g.CacheTrace()
					if trace != nil {
						select {
						case trace <- TraceSample{At: time.Now(), Clock: clock, Nonces: tr.Nonces, JTIs: tr.JTIs, Limit: tr.CacheLimit, Phase: "perf"}:
						default:
						}
					}
					ticks++
					if ticks%4 == 0 {
						_, _ = g.Snapshot()
					}
				}
			}
		}()

		perWorker := waveSize / workers
		for c := 0; c < workers; c++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lat := make([]time.Duration, 0, perWorker)
				for i := 0; i < perWorker; i++ {
					s := atomic.AddInt64(&seq, 1)
					n := mustIssue(g, clock, "perf")
					p := proof(fmt.Sprintf("perf-w%02d-%07d", w, s), "POST", apiURL, n.Value, clock)
					t0 := time.Now()
					_, err := g.ValidateProof(p, "POST", apiURL, token, clock)
					d := time.Since(t0)
					if err != nil {
						atomic.AddInt64(&rep.ValidateErrors, 1)
						continue
					}
					lat = append(lat, d)
				}
				latMu.Lock()
				localLat = append(localLat, lat)
				latMu.Unlock()
			}()
		}
		wg.Wait()
		close(stopChurn)
		churnWg.Wait()

		for _, lat := range localLat {
			rep.ContendedSamples = append(rep.ContendedSamples, lat...)
		}
		g.PurgeExpired(clock + 63)
	}

	rep.Samples = len(rep.ContendedSamples)
	rep.ContendedP50, rep.ContendedP95, rep.ContendedP99, rep.ContendedP999, rep.ContendedMax = summarize(rep.ContendedSamples)

	// Sequential uncontended profile on a fresh gate, same wave discipline.
	sg := newFixedGate(4096)
	if _, err := sg.RegisterKey(keyID, publicKey); err != nil {
		panic(err)
	}
	var seqLat []time.Duration
	seqTotal := 20000
	for w := 0; w < seqTotal/waveSize+1; w++ {
		clock := baseClock + 600_000 + int64(w)*120
		for i := 0; i < waveSize; i++ {
			s := int64(w*waveSize + i)
			if s >= int64(seqTotal) {
				break
			}
			n := mustIssue(sg, clock, "seqperf")
			p := proof(fmt.Sprintf("seqperf-%07d", s), "POST", apiURL, n.Value, clock)
			t0 := time.Now()
			if _, err := sg.ValidateProof(p, "POST", apiURL, token, clock); err != nil {
				atomic.AddInt64(&rep.ValidateErrors, 1)
				continue
			}
			seqLat = append(seqLat, time.Since(t0))
		}
		sg.PurgeExpired(clock + 63)
	}
	rep.SequentialP50, rep.SequentialP95, rep.SequentialP99, _, rep.SequentialMax = summarize(seqLat)
	return rep
}
