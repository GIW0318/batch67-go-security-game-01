package main

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-auth-05"
)

// LegalReport summarizes the stable-clock refresh workload where every
// submission is a genuine legal refresh and cleanup runs at wave barriers with
// lock-contending churn inside each wave.
type LegalReport struct {
	Total        int64
	OK           int64
	Failed       int64
	Panics       int64
	MaxJTI       int
	Waves        int
	WaveSize     int
	BarrierPurge int
	Duration     time.Duration
}

// runLegalWorkload drives waves of legal refreshes against a fresh fixed gate.
// Each wave uses one consistent clock coordinate (so every proof is inside its
// window and every nonce is fresh), stays under the 4096 cap, and is followed
// by a barrier PurgeExpired that clears the whole wave. Concurrent churn
// (stats/trace/purge-at-wave-clock/snapshot) runs during the wave.
func runLegalWorkload(waves, waveSize, workers int, trace chan<- TraceSample) *LegalReport {
	g := newFixedGate(4096)
	if _, err := g.RegisterKey(keyID, publicKey); err != nil {
		panic(err)
	}
	rep := &LegalReport{Waves: waves, WaveSize: waveSize}
	start := time.Now()

	var jtiSeq int64
	for w := 0; w < waves; w++ {
		clock := baseClock + 300_000 + int64(w)*120

		stopChurn := make(chan struct{})
		var churnWg sync.WaitGroup
		churnWg.Add(1)
		go func() {
			defer churnWg.Done()
			ticker := time.NewTicker(2 * time.Millisecond)
			defer ticker.Stop()
			tick := 0
			for {
				select {
				case <-stopChurn:
					return
				case <-ticker.C:
					_ = g.Stats()
					tr := g.CacheTrace()
					if trace != nil {
						select {
						case trace <- TraceSample{At: time.Now(), Clock: clock, Nonces: tr.Nonces, JTIs: tr.JTIs, Limit: tr.CacheLimit, Phase: "legal-wave"}:
						default:
						}
					}
					if tick%5 == 0 {
						_, _ = g.Snapshot()
					}
					// Purge at the wave clock: nothing in this wave is expired
					// yet, but it exercises the cleanup/validate interleaving.
					g.PurgeExpired(clock)
					tick++
				}
			}
		}()

		var wg sync.WaitGroup
		perWorker := waveSize / workers
		for c := 0; c < workers; c++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					if r := recover(); r != nil {
						atomic.AddInt64(&rep.Panics, 1)
						fmt.Printf("[legal] PANIC: %v\n", r)
					}
				}()
				for i := 0; i < perWorker; i++ {
					seq := atomic.AddInt64(&jtiSeq, 1)
					n := mustIssue(g, clock, "legal")
					jti := fmt.Sprintf("legal-w%02d-%06d", w, seq)
					p := proof(jti, "POST", apiURL, n.Value, clock)
					atomic.AddInt64(&rep.Total, 1)
					if _, err := g.ValidateProof(p, "POST", apiURL, token, clock); err != nil {
						atomic.AddInt64(&rep.Failed, 1)
						if rep.Failed <= 10 {
							fmt.Printf("[legal] unexpected failure: %v\n", err)
						}
					} else {
						atomic.AddInt64(&rep.OK, 1)
					}
				}
			}()
		}
		wg.Wait()
		close(stopChurn)
		churnWg.Wait()

		tr := g.CacheTrace()
		if tr.JTIs > rep.MaxJTI {
			rep.MaxJTI = tr.JTIs
		}
		// Barrier cleanup: wave records' retention endpoints are clock+30
		// (nonce) and clock+62 (JTI); purging at clock+63 removes all.
		rep.BarrierPurge += g.PurgeExpired(clock + 63)
	}

	rep.Duration = time.Since(start)
	return rep
}

// TraceSample is one cache occupancy sample for the JSONL trace.
type TraceSample struct {
	At     time.Time `json:"at"`
	Clock  int64     `json:"clock"`
	Nonces int       `json:"nonces"`
	JTIs   int       `json:"jtis"`
	Limit  int       `json:"limit"`
	Phase  string    `json:"phase"`
}

var _ = impl.DPoPConfig{}
