package main

import (
	"fmt"
	"math/rand"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-auth-05"
)

// ChaosReport records stability under random clock jumps, concurrent refresh,
// cleanup and cache tracing.
type ChaosReport struct {
	Duration         time.Duration
	Iterations       int64
	Accepted         int64
	RejectedKnown    int64
	PurgeInterleave  int64
	Panics           int64
	MaxJTI           int
	GoroutinesBefore int
	GoroutinesAfter  int
}

// runChaos hammers one gate with many clients while a purger and a tracer run
// concurrently and the shared logical clock jumps forwards/backwards. The gate
// must never panic, deadlock, exceed the cap or emit an unknown error class.
func runChaos(duration time.Duration, trace chan<- TraceSample) *ChaosReport {
	g := newFixedGate(4096)
	if _, err := g.RegisterKey(keyID, publicKey); err != nil {
		panic(err)
	}
	rep := &ChaosReport{GoroutinesBefore: runtime.NumGoroutine()}

	var clk int64 = baseClock + 1_000_000
	var jtiSeq int64
	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Purge interleaver: uses the possibly-jumped clock. Fail-closed deletion
	// of a freshly issued record under a large forward jump is counted as a
	// purge-interleaving rejection, not a gate defect.
	wg.Add(1)
	go func() {
		defer wg.Done()
		tk := time.NewTicker(10 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				g.PurgeExpired(atomic.LoadInt64(&clk))
			}
		}
	}()

	// Tracer.
	wg.Add(1)
	go func() {
		defer wg.Done()
		tk := time.NewTicker(20 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				tr := g.CacheTrace()
				if tr.JTIs > rep.MaxJTI {
					rep.MaxJTI = tr.JTIs
				}
				if trace != nil {
					select {
					case trace <- TraceSample{At: time.Now(), Clock: atomic.LoadInt64(&clk), Nonces: tr.Nonces, JTIs: tr.JTIs, Limit: tr.CacheLimit, Phase: "chaos"}:
					default:
					}
				}
			}
		}
	}()

	workers := 24
	for c := 0; c < workers; c++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&rep.Panics, 1)
					fmt.Printf("[chaos] worker %d PANIC: %v\n", worker, r)
				}
			}()
			rng := rand.New(rand.NewSource(int64(worker*1009 + 7)))
			for {
				select {
				case <-stop:
					return
				default:
				}
				// Occasional clock jump, both directions.
				if rng.Intn(10) == 0 {
					jump := int64(rng.Intn(10_000) - 5_000)
					atomic.AddInt64(&clk, jump)
				}
				now := atomic.LoadInt64(&clk)
				seq := atomic.AddInt64(&jtiSeq, 1)
				n, err := g.IssueNonce(keyID, now)
				if err != nil {
					atomic.AddInt64(&rep.RejectedKnown, 1)
					continue
				}
				jti := fmt.Sprintf("chaos-w%02d-%08d", worker, seq)
				p := proof(jti, "POST", apiURL, n.Value, now)
				atomic.AddInt64(&rep.Iterations, 1)
				_, verr := g.ValidateProof(p, "POST", apiURL, token, now)
				if verr == nil {
					atomic.AddInt64(&rep.Accepted, 1)
					continue
				}
				switch {
				case isAny(verr, impl.ErrNonceUnknown, impl.ErrNonceExpired, impl.ErrCacheFull, impl.ErrProofExpired):
					atomic.AddInt64(&rep.PurgeInterleave, 1)
				case isAny(verr, impl.ErrProofReplay, impl.ErrNonceUsed, impl.ErrMethodMismatch, impl.ErrURLMismatch, impl.ErrTokenBinding, impl.ErrProofFormat, impl.ErrKeyRevoked):
					atomic.AddInt64(&rep.RejectedKnown, 1)
				default:
					atomic.AddInt64(&rep.RejectedKnown, 1)
					fmt.Printf("[chaos] unexpected error: %v\n", verr)
				}
			}
		}(c)
	}

	time.Sleep(duration)
	close(stop)
	wg.Wait()
	runtime.GC()
	time.Sleep(200 * time.Millisecond)
	rep.GoroutinesAfter = runtime.NumGoroutine()
	rep.Duration = duration
	return rep
}
