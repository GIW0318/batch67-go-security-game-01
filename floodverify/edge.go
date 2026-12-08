package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	impl "gsb/batch67-go-safety-vuln-05"
)

type edgeRunner struct {
	failures int
	checks   int
}

func (e *edgeRunner) check(cond bool, format string, args ...any) {
	e.checks++
	if cond {
		fmt.Printf("edge ok: "+format+"\n", args...)
		return
	}
	e.failures++
	fmt.Printf("edge FAIL: "+format+"\n", args...)
}

func baseEdgeConfig() impl.FloodConfig {
	return impl.FloodConfig{
		PortCount: 4, UplinkPort: 4, MaxEntries: 16, MaxLearnPerPort: 3,
		TableHighWaterPermille: 800, FreezeBaseMs: 1000, FreezeMaxMs: 8000,
		ObservingMs: 500, MaxPenalties: 2, AuthenticatedPorts: []int{2},
	}
}

// RunEdgeMatrix exercises empty/duplicate/out-of-range/time-interleaving
// boundaries against the real implementation. Returns the failure count.
func RunEdgeMatrix() int {
	e := &edgeRunner{}

	// ---- E1: configuration validation matrix ---------------------------
	valid := baseEdgeConfig()
	if _, err := impl.NewMacLearningFloodGate(valid); err != nil {
		e.check(false, "base edge config rejected: %v", err)
	} else {
		e.check(true, "base edge config accepted")
	}
	badMutations := map[string]func(*impl.FloodConfig){
		"PortCount zero":       func(c *impl.FloodConfig) { c.PortCount = 0 },
		"UplinkPort zero":      func(c *impl.FloodConfig) { c.UplinkPort = 0 },
		"UplinkPort out range": func(c *impl.FloodConfig) { c.UplinkPort = 99 },
		"AuthPort out range":   func(c *impl.FloodConfig) { c.AuthenticatedPorts = []int{9} },
		"MaxEntries zero":      func(c *impl.FloodConfig) { c.MaxEntries = 0 },
		"MaxLearnPerPort zero": func(c *impl.FloodConfig) { c.MaxLearnPerPort = 0 },
		"permille negative":    func(c *impl.FloodConfig) { c.TableHighWaterPermille = -1 },
		"permille over 1000":   func(c *impl.FloodConfig) { c.TableHighWaterPermille = 1001 },
		"FreezeBase zero":      func(c *impl.FloodConfig) { c.FreezeBaseMs = 0 },
		"FreezeMax below base": func(c *impl.FloodConfig) { c.FreezeMaxMs = 1 },
		"Observing negative":   func(c *impl.FloodConfig) { c.ObservingMs = -1 },
		"MaxPenalties zero":    func(c *impl.FloodConfig) { c.MaxPenalties = 0 },
	}
	for name, mutate := range badMutations {
		cfg := baseEdgeConfig()
		mutate(&cfg)
		_, err := impl.NewMacLearningFloodGate(cfg)
		e.check(errors.Is(err, impl.ErrInvalidConfig), "config mutation %q -> ErrInvalidConfig (got %v)", name, err)
	}
	for _, permille := range []int{0, 1000} {
		cfg := baseEdgeConfig()
		cfg.TableHighWaterPermille = permille
		_, err := impl.NewMacLearningFloodGate(cfg)
		e.check(err == nil, "permille=%d accepted (got %v)", permille, err)
	}
	minimal, err := impl.NewMacLearningFloodGate(impl.FloodConfig{
		PortCount: 1, UplinkPort: 1, MaxEntries: 1, MaxLearnPerPort: 1,
		TableHighWaterPermille: 1000, FreezeBaseMs: 1, FreezeMaxMs: 1,
		ObservingMs: 0, MaxPenalties: 1,
	})
	e.check(err == nil && minimal != nil, "single-port minimal config accepted: %v", err)
	if minimal != nil {
		res, perr := minimal.ProcessFrame(impl.Frame{SourceMAC: "aa:bb:cc:dd:ee:01", DestMAC: "aa:bb:cc:dd:ee:02", IngressPort: 1, TickMs: 1})
		e.check(perr == nil && len(res.OutputPorts) == 0, "single-port unknown frame has no hairpin output (err=%v ports=%v)", perr, res.OutputPorts)
	}

	// ---- E2: MAC parsing, canonicalization and aliases -----------------
	gate, err := impl.NewMacLearningFloodGate(baseEdgeConfig())
	if err != nil {
		e.failures++
		return e.failures
	}
	e.check(gate.AddStaticEntry("AA:BB:CC:00:00:01", 1) == nil, "uppercase colon MAC accepted")
	for _, alias := range []string{"aa:bb:cc:00:00:01", "AA-BB-CC-00-00-01", "aabb.cc00.0001", "aabbcc000001"} {
		entry, ok := gate.Lookup(alias)
		e.check(ok && entry.Port == 1 && entry.Kind == impl.KindStatic, "MAC alias %q canonicalizes to static p1 (ok=%v entry=%+v)", alias, ok, entry)
	}
	invalidMACs := []string{"", "   ", "not-a-mac", "zz:bb:cc:00:00:01", "aa:bb:cc:00:00:100", "aa:bb:cc:00:00", "aa:bb:cc:00:00:01:02", "gggg.aaaa.bbbb"}
	for _, bad := range invalidMACs {
		err := gate.AddStaticEntry(bad, 1)
		e.check(errors.Is(err, impl.ErrInvalidMAC), "AddStatic invalid MAC %q -> ErrInvalidMAC (got %v)", bad, err)
	}
	_, lookupOK := gate.Lookup("not-a-mac")
	e.check(!lookupOK, "Lookup invalid MAC returns false without panic")
	badFrame := impl.Frame{SourceMAC: "nope", DestMAC: "aa:bb:cc:00:00:02", IngressPort: 1, TickMs: 1}
	_, ferr := gate.ProcessFrame(badFrame)
	e.check(errors.Is(ferr, impl.ErrInvalidMAC) && errors.Is(ferr, impl.ErrInvalidFrame), "ProcessFrame bad source wraps ErrInvalidMAC+ErrInvalidFrame (got %v)", ferr)
	badDest := impl.Frame{SourceMAC: "aa:bb:cc:00:00:03", DestMAC: "", IngressPort: 1, TickMs: 1}
	_, ferr = gate.ProcessFrame(badDest)
	e.check(errors.Is(ferr, impl.ErrInvalidMAC), "ProcessFrame empty dest -> ErrInvalidMAC (got %v)", ferr)

	// ---- E3: duplicates, idempotency and conflicts ---------------------
	before := gate.TableSize()
	e.check(gate.AddStaticEntry("aa:bb:cc:00:00:01", 1) == nil, "duplicate identical static binding idempotent")
	e.check(gate.TableSize() == before, "idempotent duplicate does not grow table (size=%d)", gate.TableSize())
	conflict := gate.AddStaticEntry("aa:bb:cc:00:00:01", 2)
	e.check(errors.Is(conflict, impl.ErrMacConflict), "same MAC different static port -> ErrMacConflict (got %v)", conflict)
	e.check(gate.AddAuthenticatedEntry("aa:bb:cc:00:00:10", 2) == nil, "authenticated binding added")
	e.check(gate.AddAuthenticatedEntry("aa:bb:cc:00:00:10", 2) == nil, "duplicate authenticated binding idempotent")
	e.check(errors.Is(gate.AddAuthenticatedEntry("aa:bb:cc:00:00:10", 3), impl.ErrMacConflict), "auth MAC moved port -> conflict")
	e.check(errors.Is(gate.AddStaticEntry("aa:bb:cc:00:00:10", 2), impl.ErrMacConflict), "static over existing authenticated MAC -> conflict")
	for i := 0; i < 5; i++ {
		res, perr := gate.ProcessFrame(impl.Frame{SourceMAC: "aa:bb:cc:00:00:20", DestMAC: "aa:bb:cc:00:00:21", IngressPort: 1, TickMs: int64(10 + i)})
		e.check(perr == nil && (res.Action == "learned" || res.Action == "refreshed"), "repeated source frame %d action sane (%s)", i, res.Action)
	}
	stats := gate.Stats()
	e.check(stats.Learned == 1 && stats.Refreshed >= 4, "learned once + refreshed repeats: Learned=%d Refreshed=%d", stats.Learned, stats.Refreshed)

	// ---- E4: out-of-range ports ----------------------------------------
	e.check(errors.Is(gate.AddStaticEntry("aa:bb:cc:00:00:30", 0), impl.ErrInvalidPort), "AddStatic port 0 -> ErrInvalidPort")
	e.check(errors.Is(gate.AddStaticEntry("aa:bb:cc:00:00:31", 5), impl.ErrInvalidPort), "AddStatic port 5 (N=4) -> ErrInvalidPort")
	for _, badPort := range []int{0, -1, 5, 99} {
		_, perr := gate.ProcessFrame(impl.Frame{SourceMAC: "aa:bb:cc:00:00:40", DestMAC: "aa:bb:cc:00:00:41", IngressPort: badPort, TickMs: 1})
		e.check(errors.Is(perr, impl.ErrInvalidPort) && errors.Is(perr, impl.ErrInvalidFrame), "ProcessFrame bad ingress %d wraps port+frame errors (got %v)", badPort, perr)
	}
	if status, ok := gate.PortState(0); ok || status != (impl.PortStatus{}) {
		e.check(false, "PortState(0) must be absent (status=%+v ok=%v)", status, ok)
	} else {
		e.check(true, "PortState(0) absent")
	}
	if status, ok := gate.PortState(4); !ok || status.Port != 4 {
		e.check(false, "PortState(4) present (status=%+v ok=%v)", status, ok)
	} else {
		e.check(true, "PortState(4) present")
	}

	// ---- E5: snapshot boundaries and corruption -----------------------
	freezeCfg := baseEdgeConfig()
	freezeCfg.MaxLearnPerPort = 1
	freezeGate, _ := impl.NewMacLearningFloodGate(freezeCfg)
	send := func(src, dest, port int, tick int64) impl.FrameResult {
		res, err := freezeGate.ProcessFrame(impl.Frame{SourceMAC: macHealthy(port, src), DestMAC: macAttackDest(randEdge()), IngressPort: port, TickMs: tick})
		if err != nil {
			e.check(false, "edge send unexpected error: %v", err)
		}
		return res
	}
	send(1, 900, 1, 50)
	send(2, 901, 1, 60)
	snapshot, serr := freezeGate.Snapshot()
	e.check(serr == nil && len(snapshot) > 0, "snapshot produced (%d bytes)", len(snapshot))
	e.check(errors.Is(freezeGate.Restore(nil), impl.ErrBadSnapshot), "Restore(nil) -> ErrBadSnapshot")
	e.check(errors.Is(freezeGate.Restore([]byte("   ")), impl.ErrBadSnapshot), "Restore(whitespace) -> ErrBadSnapshot")
	e.check(errors.Is(freezeGate.Restore([]byte("{not json")), impl.ErrBadSnapshot), "Restore(garbage) -> ErrBadSnapshot")
	e.check(errors.Is(freezeGate.Restore([]byte(`{"magic":"nope","version":1}`)), impl.ErrBadSnapshot), "Restore(bad magic) -> ErrBadSnapshot")
	wrongVersion := append([]byte(nil), snapshot...)
	var raw map[string]any
	if json.Unmarshal(wrongVersion, &raw) == nil {
		raw["version"] = 999
		corrupt, _ := json.Marshal(raw)
		e.check(errors.Is(freezeGate.Restore(corrupt), impl.ErrBadSnapshot), "Restore(wrong version) -> ErrBadSnapshot")
	}
	var tampered map[string]any
	if json.Unmarshal(snapshot, &tampered) == nil {
		entries := tampered["entries"].([]any)
		entries[0].(map[string]any)["Port"] = 999
		bad, _ := json.Marshal(tampered)
		beforeSize := freezeGate.TableSize()
		restoreErr := freezeGate.Restore(bad)
		e.check(errors.Is(restoreErr, impl.ErrBadSnapshot), "Restore(tampered port) -> ErrBadSnapshot (got %v)", restoreErr)
		e.check(freezeGate.TableSize() == beforeSize, "failed Restore leaves state untouched (size=%d want %d)", freezeGate.TableSize(), beforeSize)
	}
	if rerr := freezeGate.Restore(snapshot); rerr != nil {
		e.check(false, "valid snapshot restore after corruption failed: %v", rerr)
	} else {
		status, _ := freezeGate.PortState(1)
		e.check(status.State == impl.PortFrozen && status.FrozenUntil == 1060, "restored freeze state preserved: %+v", status)
	}

	// ---- E6: tick interleaving / monotonic state machine ---------------
	timeCfg := baseEdgeConfig()
	timeCfg.MaxLearnPerPort = 1
	timeCfg.MaxPenalties = 2
	tg, _ := impl.NewMacLearningFloodGate(timeCfg)
	tsend := func(src int, tick int64) {
		_, _ = tg.ProcessFrame(impl.Frame{SourceMAC: macHealthy(1, src), DestMAC: macAttackDest(randEdge()), IngressPort: 1, TickMs: tick})
	}
	tsend(1, 100)
	tsend(2, 200) // quota violation -> frozen until 1200
	if st, _ := tg.PortState(1); st.FrozenUntil != 1200 {
		e.check(false, "freeze deadline = %d want 1200", st.FrozenUntil)
	}
	tg.EvaluatePorts(1199)
	if st, _ := tg.PortState(1); st.State != impl.PortFrozen {
		e.check(false, "at 1199 state=%s want frozen", st.State)
	}
	// Backwards tick must not release or corrupt the freeze.
	back, berr := tg.ProcessFrame(impl.Frame{SourceMAC: macHealthy(1, 77), DestMAC: macAttackDest(randEdge()), IngressPort: 1, TickMs: 50})
	e.check(berr == nil && back.Action == "blocked" && back.Reason == "port_frozen", "backwards tick during freeze stays blocked (%+v err=%v)", back, berr)
	tg.EvaluatePorts(1200)
	if st, _ := tg.PortState(1); st.State != impl.PortObserving || st.ObservingUntil != 1700 {
		e.check(false, "at 1200 observing=%+v", st)
	}
	obs, oerr := tg.ProcessFrame(impl.Frame{SourceMAC: macHealthy(1, 78), DestMAC: macAttackDest(randEdge()), IngressPort: 1, TickMs: 1250})
	e.check(oerr == nil && obs.Action == "blocked" && obs.Reason == "port_observing", "learning during observing blocked (%+v)", obs)
	tg.EvaluatePorts(1700)
	if st, _ := tg.PortState(1); st.State != impl.PortNormal || st.LearnedCount != 0 {
		e.check(false, "at 1700 normal window reset: %+v", st)
	}
	// Huge tick must not overflow or panic.
	huge := tg.EvaluatePorts(1 << 62)
	e.check(len(huge) == 4, "EvaluatePorts at 1<<62 returns all ports (%d)", len(huge))
	neg, nerr := tg.ProcessFrame(impl.Frame{SourceMAC: "aa:bb:cc:dd:ee:f0", DestMAC: "aa:bb:cc:dd:ee:f1", IngressPort: 2, TickMs: -100})
	e.check(nerr == nil && neg.Action == "learned", "negative tick frame handled (action=%s err=%v)", neg.Action, nerr)

	permCfg := baseEdgeConfig()
	permCfg.MaxLearnPerPort = 1
	permCfg.MaxPenalties = 1
	pg, _ := impl.NewMacLearningFloodGate(permCfg)
	_, _ = pg.ProcessFrame(impl.Frame{SourceMAC: macHealthy(1, 1), DestMAC: macAttackDest(randEdge()), IngressPort: 1, TickMs: 100})
	_, _ = pg.ProcessFrame(impl.Frame{SourceMAC: macHealthy(1, 2), DestMAC: macAttackDest(randEdge()), IngressPort: 1, TickMs: 200})
	pg.EvaluatePorts(1 << 50)
	if st, _ := pg.PortState(1); !st.Permanent || !st.Alert || st.State != impl.PortFrozen {
		e.check(false, "cap permanent freeze at huge tick: %+v", st)
	} else {
		e.check(true, "penalty cap permanent freeze survives huge tick")
	}

	// ---- E7: forwarding correctness ------------------------------------
	fg, _ := impl.NewMacLearningFloodGate(baseEdgeConfig())
	learnRes, lerr := fg.ProcessFrame(impl.Frame{SourceMAC: "aa:bb:cc:00:00:a1", DestMAC: "aa:bb:cc:00:00:b1", IngressPort: 1, TickMs: 10})
	e.check(lerr == nil && learnRes.Action == "learned", "forwarding fixture learned")
	fwd, ferr := fg.ProcessFrame(impl.Frame{SourceMAC: "aa:bb:cc:00:00:a2", DestMAC: "aa:bb:cc:00:00:a1", IngressPort: 2, TickMs: 20})
	e.check(ferr == nil && len(fwd.OutputPorts) == 1 && fwd.OutputPorts[0] == 1, "known unicast follows learned port: %v", fwd.OutputPorts)
	hairpin, herr := fg.ProcessFrame(impl.Frame{SourceMAC: "aa:bb:cc:00:00:a3", DestMAC: "aa:bb:cc:00:00:a1", IngressPort: 1, TickMs: 30})
	e.check(herr == nil && len(hairpin.OutputPorts) == 0, "dest learned on ingress port is filtered: %v", hairpin.OutputPorts)
	moveRes, merr := fg.ProcessFrame(impl.Frame{SourceMAC: "aa:bb:cc:00:00:a1", DestMAC: "aa:bb:cc:00:00:b2", IngressPort: 3, TickMs: 40})
	e.check(merr == nil && moveRes.Action == "refreshed", "MAC move refreshes (%s)", moveRes.Action)
	if entry, ok := fg.Lookup("aa:bb:cc:00:00:a1"); !ok || entry.Port != 3 {
		e.check(false, "moved MAC now bound to port3: %+v ok=%v", entry, ok)
	}
	moved, _ := fg.ProcessFrame(impl.Frame{SourceMAC: "aa:bb:cc:00:00:a4", DestMAC: "aa:bb:cc:00:00:a1", IngressPort: 2, TickMs: 50})
	e.check(len(moved.OutputPorts) == 1 && moved.OutputPorts[0] == 3, "forwarding after MAC move -> port3: %v", moved.OutputPorts)

	// ---- E8: parallel burst on one gate (race safety) ------------------
	cg, _ := impl.NewMacLearningFloodGate(baseEdgeConfig())
	var goroutineFailures int64
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				src := fmt.Sprintf("7e:%02x:%02x:%02x:%02x:%02x", id, i>>8, i&0xff, byte(i), byte(id+i))
				dst := fmt.Sprintf("7f:%02x:%02x:%02x:%02x:%02x", id, i>>8, i&0xff, byte(i+1), byte(id+i+1))
				res, err := cg.ProcessFrame(impl.Frame{SourceMAC: src, DestMAC: dst, IngressPort: 1 + (i+id)%4, TickMs: int64(i*7 + id)})
				if err != nil {
					atomic.AddInt64(&goroutineFailures, 1)
					return
				}
				for _, out := range res.OutputPorts {
					if out < 1 || out > 4 {
						atomic.AddInt64(&goroutineFailures, 1)
					}
				}
				if cg.TableSize() > 16 {
					atomic.AddInt64(&goroutineFailures, 1)
				}
			}
		}(worker)
	}
	wg.Wait()
	e.check(atomic.LoadInt64(&goroutineFailures) == 0, "parallel burst 8x500 no error/invariant violation (bad=%d)", atomic.LoadInt64(&goroutineFailures))
	e.check(cg.TableSize() <= 16, "parallel burst table capped at 16 (size=%d)", cg.TableSize())

	fmt.Printf("edge matrix: %d checks, %d failures\n", e.checks, e.failures)
	return e.failures
}
