package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	impl "gsb/batch67-go-safety-auth-05"
)

// CacheReport captures the hard cap proof and the purge SLA measurements.
type CacheReport struct {
	Limit              int
	CapAccepted        int
	CapRejectedFull    int
	CapProbeAccepts    int
	MaxJTIObserved     int
	SimSweepStepSec    int64
	SimClearTickSec    int64
	SimWorstLagSec     int64
	SLA60Pass          bool
	RealtimeCleared    bool
	RealtimeClearDelay time.Duration
	RealtimeExpiryRef  time.Time
	TracePath          string
}

func writeTraceJSONL(path string, samples []TraceSample) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, s := range samples {
		if err := enc.Encode(s); err != nil {
			return err
		}
	}
	return w.Flush()
}

// runCacheVerification proves the 4096 hard cap and measures purge latency
// under a periodic sweeper on a simulated clock, plus an optional real-time run.
func runCacheVerification(artDir string, realtime bool) *CacheReport {
	rep := &CacheReport{Limit: 4096}
	var trace []TraceSample

	// ---- Hard cap: exactly 4096 accepted identifiers, then fail closed. ----
	g := newFixedGate(4096)
	if _, err := g.RegisterKey(keyID, publicKey); err != nil {
		panic(err)
	}
	const capN = 4096
	capClock := baseClock + 700_000
	for i := 0; i < capN; i++ {
		n := mustIssue(g, capClock, "cap")
		p := proof(fmt.Sprintf("cap-jti-%05d", i), "POST", apiURL, n.Value, capClock)
		if _, err := g.ValidateProof(p, "POST", apiURL, token, capClock); err != nil {
			panic(fmt.Sprintf("cap proof %d failed: %v", i, err))
		}
		rep.CapAccepted++
		if i%256 == 0 {
			tr := g.CacheTrace()
			trace = append(trace, TraceSample{At: time.Now(), Clock: capClock, Nonces: tr.Nonces, JTIs: tr.JTIs, Limit: tr.CacheLimit, Phase: "cap-fill"})
			if tr.JTIs > rep.MaxJTIObserved {
				rep.MaxJTIObserved = tr.JTIs
			}
		}
	}
	tr := g.CacheTrace()
	rep.MaxJTIObserved = tr.JTIs
	trace = append(trace, TraceSample{At: time.Now(), Clock: capClock, Nonces: tr.Nonces, JTIs: tr.JTIs, Limit: tr.CacheLimit, Phase: "cap-full"})
	if tr.JTIs != 4096 {
		fmt.Printf("[cache] WARNING jti count at cap = %d, want 4096\n", tr.JTIs)
	}

	// 4097th distinct identifier must get ErrCacheFull.
	n := mustIssue(g, capClock, "cap-over")
	over := proof("cap-jti-overflow", "POST", apiURL, n.Value, capClock)
	if _, err := g.ValidateProof(over, "POST", apiURL, token, capClock); err != nil {
		if isAny(err, impl.ErrCacheFull) {
			rep.CapRejectedFull++
		} else {
			fmt.Printf("[cache] overflow error = %v, want ErrCacheFull\n", err)
		}
	} else {
		rep.CapProbeAccepts++
		fmt.Println("[cache] FAIL: 4097th proof accepted past the cap")
	}

	// Concurrent cap probes from 64 clients must all fail closed.
	var probeWG sync.WaitGroup
	var probeAccepts int64
	for c := 0; c < 64; c++ {
		probeWG.Add(1)
		go func(c int) {
			defer probeWG.Done()
			pn := mustIssue(g, capClock, "probe")
			pp := proof(fmt.Sprintf("cap-probe-%d", c), "POST", apiURL, pn.Value, capClock)
			if _, err := g.ValidateProof(pp, "POST", apiURL, token, capClock); err == nil {
				atomicAdd(&probeAccepts, 1)
			}
		}(c)
	}
	probeWG.Wait()
	rep.CapProbeAccepts += int(probeAccepts)
	tr = g.CacheTrace()
	trace = append(trace, TraceSample{At: time.Now(), Clock: capClock, Nonces: tr.Nonces, JTIs: tr.JTIs, Limit: tr.CacheLimit, Phase: "cap-probes"})
	if tr.JTIs > 4096 {
		fmt.Printf("[cache] FAIL jti count grew to %d under cap probes\n", tr.JTIs)
	}

	// ---- Simulated purge SLA with a 10s sweeper cadence. ----
	rep.SimSweepStepSec = 10
	sg := newFixedGate(4096)
	if _, err := sg.RegisterKey(keyID, publicKey); err != nil {
		panic(err)
	}
	t0 := baseClock + 800_000
	const entries = 2000
	for i := 0; i < entries; i++ {
		nn := mustIssue(sg, t0, "sla")
		pp := proof(fmt.Sprintf("sla-jti-%05d", i), "POST", apiURL, nn.Value, t0)
		if _, err := sg.ValidateProof(pp, "POST", apiURL, token, t0); err != nil {
			panic(err)
		}
	}
	maxExpiry := t0 + 62 // JTI retention endpoint (60 age + 2 skew)
	clearTick := int64(-1)
	for tick := t0 + 10; tick <= t0+180; tick += 10 {
		sg.PurgeExpired(tick)
		ctr := sg.CacheTrace()
		trace = append(trace, TraceSample{At: time.Now(), Clock: tick, Nonces: ctr.Nonces, JTIs: ctr.JTIs, Limit: ctr.CacheLimit, Phase: "sla-sweep-10s"})
		if ctr.Nonces == 0 && ctr.JTIs == 0 && clearTick < 0 {
			clearTick = tick
		}
	}
	if clearTick > 0 {
		rep.SimClearTickSec = clearTick - t0
		lag := clearTick - maxExpiry
		if lag < 0 {
			lag = 0
		}
		rep.SimWorstLagSec = lag
		rep.SLA60Pass = lag <= 60
		fmt.Printf("[cache] simulated 10s sweep: all cleared at t+%ds; lag after last expiry=%ds (SLA<=60: %v)\n",
			rep.SimClearTickSec, rep.SimWorstLagSec, rep.SLA60Pass)
	}

	// ---- Worst-case cadence check: a 60s sweeper interval. ----
	sg2 := newFixedGate(4096)
	if _, err := sg2.RegisterKey(keyID, publicKey); err != nil {
		panic(err)
	}
	t0b := baseClock + 900_000
	for i := 0; i < 500; i++ {
		nn := mustIssue(sg2, t0b, "sla60")
		pp := proof(fmt.Sprintf("sla60-jti-%05d", i), "POST", apiURL, nn.Value, t0b)
		if _, err := sg2.ValidateProof(pp, "POST", apiURL, token, t0b); err != nil {
			panic(err)
		}
	}
	// Sweeps exactly every 60s; last JTI expires at t0b+62, i.e. just after
	// the t0b+60 sweep, so removal happens at t0b+120 -> lag 58s.
	var clear60 int64 = -1
	for tick := t0b + 60; tick <= t0b+180; tick += 60 {
		sg2.PurgeExpired(tick)
		ctr := sg2.CacheTrace()
		if ctr.Nonces == 0 && ctr.JTIs == 0 && clear60 < 0 {
			clear60 = tick
		}
	}
	if clear60 > 0 {
		lag60 := clear60 - (t0b + 62)
		fmt.Printf("[cache] simulated 60s sweep: cleared at t+%ds; worst lag=%ds\n", clear60-t0b, lag60)
		if lag60 > 60 {
			rep.SLA60Pass = false
		}
	}

	// ---- Real wall-clock purge SLA with short TTLs and a 5s ticker. ----
	if realtime {
		rg := impl.NewDPoPProofGate(impl.DPoPConfig{
			MaxProofAgeSec: 2, ClockSkewSec: 1, NonceTTLSec: 2, CacheLimit: 4096,
		})
		if _, err := rg.RegisterKey(keyID, publicKey); err != nil {
			panic(err)
		}
		nowSec := time.Now().Unix()
		ref := time.Unix(nowSec+3, 0) // last retention endpoint ~ now+3s
		for i := 0; i < 500; i++ {
			n, err := rg.IssueNonce(keyID, nowSec)
			if err != nil {
				panic(err)
			}
			p := proof(fmt.Sprintf("rt-jti-%05d", i), "POST", apiURL, n.Value, nowSec)
			if _, err := rg.ValidateProof(p, "POST", apiURL, token, nowSec); err != nil {
				panic(err)
			}
		}
		stop := make(chan struct{})
		go func() {
			tk := time.NewTicker(5 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tk.C:
					rg.PurgeExpired(time.Now().Unix())
				}
			}
		}()
		deadline := time.Now().Add(75 * time.Second)
		for time.Now().Before(deadline) {
			tr := rg.CacheTrace()
			trace = append(trace, TraceSample{At: time.Now(), Clock: time.Now().Unix(), Nonces: tr.Nonces, JTIs: tr.JTIs, Limit: tr.CacheLimit, Phase: "realtime"})
			if tr.Nonces == 0 && tr.JTIs == 0 {
				close(stop)
				rep.RealtimeCleared = true
				rep.RealtimeClearDelay = time.Since(ref)
				rep.RealtimeExpiryRef = ref
				fmt.Printf("[cache] realtime entries cleared ~%s after retention endpoint (SLA<=60s)\n", rep.RealtimeClearDelay.Round(time.Millisecond))
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if !rep.RealtimeCleared {
			close(stop)
			fmt.Println("[cache] FAIL realtime cache did not clear within 75s")
		}
	}

	rep.TracePath = fmt.Sprintf("%s/cache_trace.jsonl", artDir)
	if err := writeTraceJSONL(rep.TracePath, trace); err != nil {
		fmt.Printf("[cache] write trace: %v\n", err)
	}
	return rep
}
