package task_test

// Test inventory (each case builds its own gate and is independent):
//
//	 1. TestDefaultEnvelopeAndInitialLease
//	 2. TestConfigDefaultsAndInvalidEnvelope
//	 3. TestAdmitReleaseAndLateStaleLease
//	 4. TestRatioBoundaryExactAndOver
//	 5. TestDecompressedBoundaryExactAndOver
//	 6. TestCumulativeStairStepBomb
//	 7. TestWindowBitsPerConnectionAndEnvelope
//	 8. TestWindowChangeMidMessageRejected
//	 9. TestBombPatternsRejectedAtOneHundredPercent
//	10. TestConnectionBudgetExhaustionAndReset
//	11. TestContextTakeoverDictionaryReuse
//	12. TestResetContextStalesRetainedDictionary
//	13. TestNoContextTakeoverDiscardsDictionary
//	14. TestDirectionIndependentContexts
//	15. TestInboundResetBlockedWhileInflight
//	16. TestFragmentLimitSixtyFourAndSixtyFive
//	17. TestZeroLengthAndNegativeMeasurements
//	18. TestDuplicateFinalFramesDoNotRegress
//	19. TestPoisonedMessageStickyState
//	20. TestReleaseInflightAndLateRelease
//	21. TestConcurrent256ConnectionsLinearized
//	22. TestConcurrent256SameConnectionSingleTxn
//	23. TestConnectionQuota4096
//	24. TestConcurrentBudgetExhaustion
//	25. TestSnapshotRestoreItemByItem
//	26. TestRestoreFailureAtomicRollback
//	27. TestRestoreInflightCounterConsistency
//	28. TestSnapshotBudgetContinuity
//	29. TestAdmissionP99Under5ms
//	30. TestDualObjectiveSafetyAndLatency

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	task "gsb/batch67-go-safety-vuln-22"
)

const testMiB = 1 << 20

func newTestGate(t *testing.T) *task.DeflateBombGate {
	t.Helper()
	g, err := task.NewDeflateBombGate(task.DefaultGateConfig())
	if err != nil {
		t.Fatalf("new gate with defaults: %v", err)
	}
	if g == nil {
		t.Fatal("new gate returned nil")
	}
	return g
}

func newTestGateWith(t *testing.T, cfg task.GateConfig) *task.DeflateBombGate {
	t.Helper()
	g, err := task.NewDeflateBombGate(cfg)
	if err != nil {
		t.Fatalf("new gate with config %+v: %v", cfg, err)
	}
	if g == nil {
		t.Fatal("new gate returned nil")
	}
	return g
}

func admit(t *testing.T, g *task.DeflateBombGate, id string) *task.ConnectionLease {
	t.Helper()
	lease, err := g.AdmitConnection(id)
	if err != nil {
		t.Fatalf("admit %q: %v", id, err)
	}
	if lease == nil {
		t.Fatalf("admit %q returned nil lease", id)
	}
	if lease.ID != id {
		t.Fatalf("admit %q returned lease %q", id, lease.ID)
	}
	return lease
}

func admitWith(t *testing.T, g *task.DeflateBombGate, id string, opts task.ConnectionOptions) *task.ConnectionLease {
	t.Helper()
	lease, err := g.AdmitConnectionWith(id, opts)
	if err != nil {
		t.Fatalf("admit %q with %+v: %v", id, opts, err)
	}
	if lease == nil {
		t.Fatalf("admit %q with %+v returned nil lease", id, opts)
	}
	return lease
}

func reattach(t *testing.T, g *task.DeflateBombGate, id string) *task.ConnectionLease {
	t.Helper()
	lease, err := g.Reattach(id)
	if err != nil {
		t.Fatalf("reattach %q: %v", id, err)
	}
	if lease == nil {
		t.Fatalf("reattach %q returned nil lease", id)
	}
	return lease
}

func resetContext(t *testing.T, g *task.DeflateBombGate, lease *task.ConnectionLease) *task.ConnectionLease {
	t.Helper()
	next, err := g.ResetContext(lease)
	if err != nil {
		t.Fatalf("reset context for %q: %v", lease.ID, err)
	}
	if next == nil {
		t.Fatalf("reset context for %q returned nil lease", lease.ID)
	}
	return next
}

func resetDirection(t *testing.T, g *task.DeflateBombGate, lease *task.ConnectionLease, dir task.StreamDirection) *task.ConnectionLease {
	t.Helper()
	next, err := g.ResetContextDirection(lease, dir)
	if err != nil {
		t.Fatalf("reset direction %d for %q: %v", dir, lease.ID, err)
	}
	if next == nil {
		t.Fatalf("reset direction %d for %q returned nil lease", dir, lease.ID)
	}
	return next
}

func begin(t *testing.T, g *task.DeflateBombGate, lease *task.ConnectionLease) *task.MessageTxn {
	t.Helper()
	txn, err := g.BeginMessage(lease, 0)
	if err != nil {
		t.Fatalf("begin message on %q: %v", lease.ID, err)
	}
	if txn == nil {
		t.Fatalf("begin message on %q returned nil transaction", lease.ID)
	}
	return txn
}

func add(t *testing.T, txn *task.MessageTxn, frame task.FragmentFrame) task.FragmentResult {
	t.Helper()
	res, err := txn.AddFragment(frame)
	if err != nil {
		t.Fatalf("add fragment %+v: %v", frame, err)
	}
	return res
}

func finish(t *testing.T, txn *task.MessageTxn) task.MessageVerdict {
	t.Helper()
	v, err := txn.Finish()
	if err != nil {
		t.Fatalf("finish message: %v", err)
	}
	return v
}

func errorCode(err error) task.GateErrorCode {
	var ge *task.GateError
	if errors.As(err, &ge) && ge != nil {
		return ge.Code
	}
	return ""
}

func cloneSnapshot(s task.GateSnapshot) task.GateSnapshot {
	out := s
	out.Connections = append([]task.ConnectionState(nil), s.Connections...)
	return out
}

func mustFindState(t *testing.T, states []task.ConnectionState, id string) task.ConnectionState {
	t.Helper()
	for _, st := range states {
		if st.ID == id {
			return st
		}
	}
	t.Fatalf("connection %q missing from snapshot", id)
	return task.ConnectionState{}
}

func TestDefaultEnvelopeAndInitialLease(t *testing.T) {
	cfg := task.DefaultGateConfig()
	if cfg.RatioLimit != 100 || cfg.DecompressedLimit != testMiB || cfg.FragmentLimit != 64 ||
		cfg.ConnectionLimit != 4096 || cfg.WindowBits != 15 || cfg.BudgetLimit != 8*testMiB ||
		cfg.LatencyBudget != 5*time.Millisecond {
		t.Fatalf("unexpected default config: %+v", cfg)
	}
	if task.MinWindowBits != 9 || task.MaxWindowBits != 15 || task.MaxConnectionSlots != 4096 {
		t.Fatalf("unexpected window/quota constants: %d..%d slots=%d",
			task.MinWindowBits, task.MaxWindowBits, task.MaxConnectionSlots)
	}
	g := newTestGate(t)
	lim := g.Limits()
	if lim.RatioLimit != cfg.RatioLimit || lim.DecompressedLimit != cfg.DecompressedLimit ||
		lim.FragmentLimit != cfg.FragmentLimit || lim.ConnectionLimit != cfg.ConnectionLimit ||
		lim.WindowBits != cfg.WindowBits || lim.BudgetLimit != cfg.BudgetLimit ||
		lim.LatencyBudget != cfg.LatencyBudget {
		t.Fatalf("limits mismatch: got %+v want %+v", lim, cfg)
	}
	if g.ActiveConnections() != 0 || g.IssuedLeases() != 0 || g.Stats().InflightMessages != 0 {
		t.Fatalf("fresh gate not empty: active=%d issued=%d stats=%+v",
			g.ActiveConnections(), g.IssuedLeases(), g.Stats())
	}
	lease := admit(t, g, "default-1")
	if lease.Generation != 1 || lease.OutboundGeneration != 1 {
		t.Fatalf("initial generations = %d/%d, want 1/1", lease.Generation, lease.OutboundGeneration)
	}
	if lease.WindowBits != 15 || !lease.ContextTakeover {
		t.Fatalf("unexpected default lease: %+v", lease)
	}
}

func TestConfigDefaultsAndInvalidEnvelope(t *testing.T) {
	g, err := task.NewDeflateBombGate(task.GateConfig{})
	if err != nil || g == nil {
		t.Fatalf("all-zero config did not take defaults: gate=%v err=%v", g, err)
	}
	lim := g.Limits()
	if lim.RatioLimit != 100 || lim.DecompressedLimit != testMiB || lim.FragmentLimit != 64 ||
		lim.ConnectionLimit != 4096 || lim.WindowBits != 15 || lim.BudgetLimit != 8*testMiB {
		t.Fatalf("zero config defaults = %+v", lim)
	}

	invalid := []struct {
		name string
		cfg  task.GateConfig
	}{
		{"negative-ratio", task.GateConfig{RatioLimit: -1}},
		{"negative-decompressed", task.GateConfig{DecompressedLimit: -1}},
		{"negative-fragments", task.GateConfig{FragmentLimit: -1}},
		{"negative-connections", task.GateConfig{ConnectionLimit: -1}},
		{"window-low", task.GateConfig{WindowBits: 8}},
		{"window-high", task.GateConfig{WindowBits: 16}},
		{"window-negative", task.GateConfig{WindowBits: -1}},
		{"negative-budget", task.GateConfig{BudgetLimit: -1}},
		{"negative-latency", task.GateConfig{LatencyBudget: -time.Millisecond}},
	}
	for _, tc := range invalid {
		bad, err := task.NewDeflateBombGate(tc.cfg)
		if err == nil {
			t.Fatalf("%s: invalid config accepted", tc.name)
		}
		if bad != nil {
			t.Fatalf("%s: invalid config returned a gate", tc.name)
		}
		if got := errorCode(err); got != task.CodeInvalidConfig {
			t.Fatalf("%s: error code = %q, want %q", tc.name, got, task.CodeInvalidConfig)
		}
	}
}

func TestAdmitReleaseAndLateStaleLease(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "lease-a")
	if g.ActiveConnections() != 1 || g.IssuedLeases() != 1 || g.Stats().Admitted != 1 {
		t.Fatalf("after admit active=%d issued=%d stats=%+v",
			g.ActiveConnections(), g.IssuedLeases(), g.Stats())
	}
	if _, err := g.Reattach("missing"); err == nil || errorCode(err) != task.CodeUnknownConnection {
		t.Fatalf("reattach of unknown connection error = %v, want unknown code", err)
	}
	if err := g.ReleaseConnection(lease); err != nil {
		t.Fatalf("first release: %v", err)
	}
	if g.ActiveConnections() != 0 || g.Stats().Released != 1 {
		t.Fatalf("after release active=%d stats=%+v", g.ActiveConnections(), g.Stats())
	}
	if err := g.ReleaseConnection(lease); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("second release error = %v, want stale lease", err)
	}

	lease2 := admit(t, g, "lease-a")
	if g.ActiveConnections() != 1 || g.IssuedLeases() != 2 {
		t.Fatalf("after re-admit active=%d issued=%d", g.ActiveConnections(), g.IssuedLeases())
	}
	if err := g.ReleaseConnection(lease); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("late release of first admission error = %v, want stale lease", err)
	}
	if g.ActiveConnections() != 1 {
		t.Fatalf("late release changed active to %d, want 1", g.ActiveConnections())
	}
	if err := g.ReleaseConnection(lease2); err != nil {
		t.Fatalf("release second admission: %v", err)
	}
	if g.ActiveConnections() != 0 || g.Stats().Released != 2 {
		t.Fatalf("after final release active=%d stats=%+v", g.ActiveConnections(), g.Stats())
	}
}

func TestRatioBoundaryExactAndOver(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "ratio-edge")
	txn := begin(t, g, lease)
	res := add(t, txn, task.FragmentFrame{Compressed: 1024, Decompressed: 102400, Final: true})
	if !res.Accepted || res.Reason != task.ReasonNone || res.Ratio != 100 || res.Fragments != 1 {
		t.Fatalf("exact ratio fragment = %+v, want admitted ratio 100", res)
	}
	v := finish(t, txn)
	if !v.Allowed || v.Reason != task.ReasonNone || v.Ratio != 100 {
		t.Fatalf("exact ratio verdict = %+v, want allowed ratio 100", v)
	}

	txn = begin(t, g, lease)
	res = add(t, txn, task.FragmentFrame{Compressed: 1024, Decompressed: 102401, Final: true})
	if res.Accepted || res.Reason != task.ReasonRatio {
		t.Fatalf("over ratio fragment = %+v, want ratio rejection", res)
	}
	v = finish(t, txn)
	if v.Allowed || v.Reason != task.ReasonRatio {
		t.Fatalf("over ratio verdict = %+v, want ratio rejection", v)
	}
	stats := g.Stats()
	if stats.MessagesAllowed != 1 || stats.MessagesRejected != 1 {
		t.Fatalf("ratio counters = %+v, want 1 allowed / 1 rejected", stats)
	}
}

func TestDecompressedBoundaryExactAndOver(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "size-edge")
	txn := begin(t, g, lease)
	res := add(t, txn, task.FragmentFrame{Compressed: 20480, Decompressed: testMiB, Final: true})
	if !res.Accepted || res.DecompressedBytes != testMiB {
		t.Fatalf("message at 1 MiB fragment = %+v, want admitted", res)
	}
	v := finish(t, txn)
	if !v.Allowed || v.DecompressedBytes != testMiB {
		t.Fatalf("message at 1 MiB verdict = %+v, want allowed", v)
	}

	txn = begin(t, g, lease)
	res = add(t, txn, task.FragmentFrame{Compressed: 20480, Decompressed: testMiB + 1, Final: true})
	if res.Accepted || res.Reason != task.ReasonDecompressed {
		t.Fatalf("message over 1 MiB fragment = %+v, want decompressed rejection", res)
	}
	v = finish(t, txn)
	if v.Allowed || v.Reason != task.ReasonDecompressed {
		t.Fatalf("message over 1 MiB verdict = %+v, want decompressed rejection", v)
	}
}

func TestCumulativeStairStepBomb(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "stair-step")
	txn := begin(t, g, lease)
	first := add(t, txn, task.FragmentFrame{Compressed: 1024, Decompressed: 102400, Final: false})
	if !first.Accepted || first.Ratio != 100 {
		t.Fatalf("first stair fragment = %+v, want admitted at exact ratio", first)
	}
	res := add(t, txn, task.FragmentFrame{Compressed: 1, Decompressed: 101, Final: true})
	if res.Accepted || res.Reason != task.ReasonRatio {
		t.Fatalf("second stair fragment = %+v, want cumulative ratio rejection", res)
	}
	v := finish(t, txn)
	if v.Allowed || v.Reason != task.ReasonRatio {
		t.Fatalf("stair-step verdict = %+v, want ratio rejection", v)
	}

	next := reattach(t, g, "stair-step")
	txn = begin(t, g, next)
	if res := add(t, txn, task.FragmentFrame{Compressed: 50, Decompressed: 100, Final: true}); !res.Accepted {
		t.Fatalf("clean message after stair bomb denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("clean verdict after stair bomb = %+v", v)
	}
	stats := g.Stats()
	if stats.MessagesAllowed != 1 || stats.MessagesRejected != 1 {
		t.Fatalf("stair counters = %+v, want 1 allowed / 1 rejected", stats)
	}
}

func TestWindowBitsPerConnectionAndEnvelope(t *testing.T) {
	g := newTestGate(t)
	l9 := admitWith(t, g, "window-9", task.ConnectionOptions{WindowBits: 9, ContextTakeover: true})
	if l9.WindowBits != 9 || !l9.ContextTakeover {
		t.Fatalf("window-9 lease = %+v", l9)
	}
	txn := begin(t, g, l9)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true, WindowBits: 9}); !res.Accepted {
		t.Fatalf("frame matching 9-bit lease denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("9-bit message verdict = %+v", v)
	}

	for _, bits := range []int{8, 16} {
		bad, err := g.AdmitConnectionWith(fmt.Sprintf("window-bad-%d", bits),
			task.ConnectionOptions{WindowBits: bits, ContextTakeover: true})
		if err == nil {
			t.Fatalf("connection with window %d admitted", bits)
		}
		if bad != nil {
			t.Fatalf("connection with window %d returned a lease", bits)
		}
		if got := errorCode(err); got != task.CodeInvalidConfig {
			t.Fatalf("window %d error code = %q, want %q", bits, got, task.CodeInvalidConfig)
		}
	}

	l15 := admit(t, g, "window-15")
	txn = begin(t, g, l15)
	res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true, WindowBits: 16})
	if res.Accepted || res.Reason != task.ReasonWindow {
		t.Fatalf("16-bit frame on 15-bit lease = %+v, want window rejection", res)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonWindow {
		t.Fatalf("16-bit verdict = %+v, want window rejection", v)
	}

	next := reattach(t, g, "window-15")
	txn = begin(t, g, next)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: false, WindowBits: 9}); !res.Accepted {
		t.Fatalf("9-bit frame inside 15-bit lease denied: %+v", res)
	}
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true, WindowBits: 9}); !res.Accepted {
		t.Fatalf("consistent 9-bit final fragment denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("smaller-window message verdict = %+v", v)
	}

	txn = begin(t, g, next)
	res = add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true, WindowBits: 8})
	if res.Accepted || res.Reason != task.ReasonWindow {
		t.Fatalf("8-bit frame = %+v, want window rejection", res)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonWindow {
		t.Fatalf("8-bit verdict = %+v, want window rejection", v)
	}
}

func TestWindowChangeMidMessageRejected(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "window-change")
	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: false, WindowBits: 15}); !res.Accepted {
		t.Fatalf("first 15-bit fragment denied: %+v", res)
	}
	res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true, WindowBits: 9})
	if res.Accepted || res.Reason != task.ReasonWindow {
		t.Fatalf("shrinking window mid-message = %+v, want window rejection", res)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonWindow {
		t.Fatalf("window-change verdict = %+v, want window rejection", v)
	}

	l9 := admitWith(t, g, "window-stable-9", task.ConnectionOptions{WindowBits: 9, ContextTakeover: true})
	txn = begin(t, g, l9)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: false, WindowBits: 9}); !res.Accepted {
		t.Fatalf("stable 9-bit first fragment denied: %+v", res)
	}
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true, WindowBits: 9}); !res.Accepted {
		t.Fatalf("stable 9-bit final fragment denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("stable 9-bit verdict = %+v, want allowed", v)
	}
}

func TestBombPatternsRejectedAtOneHundredPercent(t *testing.T) {
	fanout := make([]task.FragmentFrame, 70)
	for i := range fanout {
		fanout[i] = task.FragmentFrame{Compressed: 1, Decompressed: 1}
	}
	fanout[len(fanout)-1].Final = true

	patterns := []struct {
		name   string
		frames []task.FragmentFrame
	}{
		{"zero-length", []task.FragmentFrame{{Compressed: 0, Decompressed: 0, Final: true}}},
		{"zero-compressed", []task.FragmentFrame{{Compressed: 0, Decompressed: 1, Final: true}}},
		{"high-ratio", []task.FragmentFrame{{Compressed: 1, Decompressed: 1024, Final: true}}},
		{"deep-ratio", []task.FragmentFrame{{Compressed: 512, Decompressed: testMiB, Final: true}}},
		{"stair-step", []task.FragmentFrame{
			{Compressed: 1024, Decompressed: 102400, Final: false},
			{Compressed: 1, Decompressed: 101, Final: true},
		}},
		{"fragment-fanout", fanout},
		{"window-bomb", []task.FragmentFrame{{Compressed: 100, Decompressed: 200, Final: true, WindowBits: 16}}},
	}

	g := newTestGate(t)
	rejected := 0
	for i, p := range patterns {
		lease := admit(t, g, fmt.Sprintf("bomb-%02d", i))
		txn := begin(t, g, lease)
		for _, frame := range p.frames {
			res, err := txn.AddFragment(frame)
			if err != nil {
				t.Fatalf("%s: add fragment: %v", p.name, err)
			}
			if !res.Accepted {
				break
			}
		}
		v := finish(t, txn)
		if v.Allowed {
			t.Errorf("%s: bomb pattern was admitted", p.name)
			continue
		}
		rejected++
	}
	if rejected != len(patterns) {
		t.Fatalf("rejected %d of %d bomb patterns, want all", rejected, len(patterns))
	}
	if rate := float64(rejected) / float64(len(patterns)); rate != 1.0 {
		t.Fatalf("bomb rejection rate = %v, want 1.0", rate)
	}
}

func TestConnectionBudgetExhaustionAndReset(t *testing.T) {
	cfg := task.DefaultGateConfig()
	cfg.BudgetLimit = 5000
	g := newTestGateWith(t, cfg)
	lease := admit(t, g, "budget")

	send := func(size int64) (task.FragmentResult, task.MessageVerdict) {
		txn := begin(t, g, lease)
		res := add(t, txn, task.FragmentFrame{Compressed: size, Decompressed: size, Final: true})
		return res, finish(t, txn)
	}

	if res, v := send(2000); !res.Accepted || !v.Allowed {
		t.Fatalf("first 2000 bytes denied: res=%+v verdict=%+v", res, v)
	}
	if res, v := send(2000); !res.Accepted || !v.Allowed {
		t.Fatalf("second 2000 bytes denied: res=%+v verdict=%+v", res, v)
	}
	res, v := send(1001)
	if res.Accepted || res.Reason != task.ReasonBudget {
		t.Fatalf("over-budget fragment = %+v, want budget rejection", res)
	}
	if v.Allowed || v.Reason != task.ReasonBudget {
		t.Fatalf("over-budget verdict = %+v, want budget rejection", v)
	}

	lease = reattach(t, g, "budget")
	if res, v := send(1000); !res.Accepted || !v.Allowed {
		t.Fatalf("message reaching exact budget denied: res=%+v verdict=%+v", res, v)
	}
	res, v = send(1)
	if res.Accepted || res.Reason != task.ReasonBudget {
		t.Fatalf("message past exact budget = %+v, want budget rejection", res)
	}
	if v.Allowed || v.Reason != task.ReasonBudget {
		t.Fatalf("past-budget verdict = %+v, want budget rejection", v)
	}

	lease = reattach(t, g, "budget")
	lease = resetContext(t, g, lease)
	res, v = send(1)
	if res.Accepted || res.Reason != task.ReasonBudget {
		t.Fatalf("budget refilled by context reset: %+v", res)
	}
	if v.Allowed || v.Reason != task.ReasonBudget {
		t.Fatalf("reset budget verdict = %+v, want budget rejection", v)
	}

	stats := g.Stats()
	if stats.MessagesAllowed != 3 || stats.MessagesRejected != 3 || stats.BytesDecompressed != 5000 {
		t.Fatalf("budget counters = %+v, want 3 allowed / 3 rejected / 5000 bytes", stats)
	}
	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	st := mustFindState(t, snap.Connections, "budget")
	if st.BudgetUsed != 5000 {
		t.Fatalf("snapshot budget used = %d, want 5000", st.BudgetUsed)
	}
	if snap.InflightMessages != 0 {
		t.Fatalf("snapshot inflight = %d, want 0", snap.InflightMessages)
	}
}

func TestContextTakeoverDictionaryReuse(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "takeover")
	if lease.Generation != 1 || !lease.ContextTakeover {
		t.Fatalf("takeover lease = %+v", lease)
	}

	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: false}); !res.Accepted {
		t.Fatalf("fresh fragment denied: %+v", res)
	}
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true}); !res.Accepted {
		t.Fatalf("fresh final fragment denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("fresh message verdict = %+v", v)
	}

	for i := 0; i < 2; i++ {
		txn = begin(t, g, lease)
		res := add(t, txn, task.FragmentFrame{
			Compressed:           100,
			Decompressed:         200,
			Final:                true,
			DictionaryGeneration: lease.Generation,
		})
		if !res.Accepted {
			t.Fatalf("reuse message %d denied: %+v", i, res)
		}
		if v := finish(t, txn); !v.Allowed {
			t.Fatalf("reuse message %d verdict = %+v", i, v)
		}
	}

	stats := g.Stats()
	if stats.ContextReuses != 2 || stats.ContextResets != 0 {
		t.Fatalf("context counters = %+v, want 2 reuses / 0 resets", stats)
	}
	if stats.MessagesAllowed != 3 || stats.BytesCompressed != 400 || stats.BytesDecompressed != 800 {
		t.Fatalf("takeover accounting = %+v", stats)
	}
}

func TestResetContextStalesRetainedDictionary(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "reset-dict")
	next := resetContext(t, g, lease)
	if next.Generation != 2 || next.OutboundGeneration != 1 {
		t.Fatalf("reset lease = %+v, want inbound 2 outbound 1", next)
	}
	if _, err := g.BeginMessage(lease, 0); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("old-generation lease begin error = %v, want stale lease", err)
	}

	txn := begin(t, g, next)
	res := add(t, txn, task.FragmentFrame{
		Compressed:           100,
		Decompressed:         200,
		Final:                true,
		DictionaryGeneration: lease.Generation,
	})
	if res.Accepted || res.Reason != task.ReasonStaleContext {
		t.Fatalf("old dictionary fragment = %+v, want stale context", res)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonStaleContext {
		t.Fatalf("old dictionary verdict = %+v, want stale context", v)
	}

	lease3 := reattach(t, g, "reset-dict")
	if lease3.Generation != 3 {
		t.Fatalf("generation after rejected message = %d, want 3", lease3.Generation)
	}
	txn = begin(t, g, lease3)
	if res := add(t, txn, task.FragmentFrame{
		Compressed:           100,
		Decompressed:         200,
		Final:                true,
		DictionaryGeneration: lease3.Generation,
	}); !res.Accepted {
		t.Fatalf("current dictionary fragment denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("current dictionary verdict = %+v", v)
	}

	txn = begin(t, g, lease3)
	res = add(t, txn, task.FragmentFrame{
		Compressed:           100,
		Decompressed:         200,
		Final:                true,
		DictionaryGeneration: lease3.Generation - 1,
	})
	if res.Accepted || res.Reason != task.ReasonStaleContext {
		t.Fatalf("previous generation fragment = %+v, want stale context", res)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonStaleContext {
		t.Fatalf("previous generation verdict = %+v, want stale context", v)
	}
	if got := g.Stats().ContextResets; got != 3 {
		t.Fatalf("context resets = %d, want 3", got)
	}
}

func TestNoContextTakeoverDiscardsDictionary(t *testing.T) {
	g := newTestGate(t)
	lease := admitWith(t, g, "no-takeover", task.ConnectionOptions{WindowBits: 15, ContextTakeover: false})
	if lease.ContextTakeover || lease.Generation != 1 {
		t.Fatalf("no-takeover lease = %+v", lease)
	}

	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 500, Decompressed: 1000, Final: true}); !res.Accepted {
		t.Fatalf("fresh no-takeover fragment denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("fresh no-takeover verdict = %+v", v)
	}

	lease2 := reattach(t, g, "no-takeover")
	if lease2.Generation != 2 {
		t.Fatalf("no-takeover generation after success = %d, want 2", lease2.Generation)
	}
	if _, err := g.BeginMessage(lease, 0); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("spent no-takeover lease error = %v, want stale lease", err)
	}

	txn = begin(t, g, lease2)
	res := add(t, txn, task.FragmentFrame{
		Compressed:           500,
		Decompressed:         1000,
		Final:                true,
		DictionaryGeneration: lease.Generation,
	})
	if res.Accepted || res.Reason != task.ReasonStaleContext {
		t.Fatalf("no-takeover dictionary reuse = %+v, want stale context", res)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonStaleContext {
		t.Fatalf("no-takeover reuse verdict = %+v, want stale context", v)
	}

	lease3 := reattach(t, g, "no-takeover")
	if lease3.Generation != 3 {
		t.Fatalf("no-takeover generation after rejection = %d, want 3", lease3.Generation)
	}
	txn = begin(t, g, lease3)
	if res := add(t, txn, task.FragmentFrame{Compressed: 500, Decompressed: 1000, Final: true}); !res.Accepted {
		t.Fatalf("self-contained no-takeover fragment denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("self-contained no-takeover verdict = %+v", v)
	}

	lease4 := reattach(t, g, "no-takeover")
	if lease4.Generation != 4 {
		t.Fatalf("no-takeover generation after second success = %d, want 4", lease4.Generation)
	}
	txn = begin(t, g, lease4)
	res = add(t, txn, task.FragmentFrame{
		Compressed:           500,
		Decompressed:         1000,
		Final:                true,
		DictionaryGeneration: lease4.Generation,
	})
	if res.Accepted || res.Reason != task.ReasonStaleContext {
		t.Fatalf("no-takeover current-generation reference = %+v, want stale context", res)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonStaleContext {
		t.Fatalf("no-takeover current-generation verdict = %+v, want stale context", v)
	}
	stats := g.Stats()
	if stats.ContextResets != 4 {
		t.Fatalf("no-takeover context resets = %d, want 4", stats.ContextResets)
	}
	if stats.MessagesAllowed != 2 || stats.MessagesRejected != 2 {
		t.Fatalf("no-takeover counters = %+v, want 2 allowed / 2 rejected", stats)
	}
}

func TestDirectionIndependentContexts(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "directions")
	outLease := resetDirection(t, g, lease, task.DirectionOutbound)
	if outLease.Generation != lease.Generation || outLease.OutboundGeneration != lease.OutboundGeneration+1 {
		t.Fatalf("outbound reset lease = %+v, want inbound %d outbound %d",
			outLease, lease.Generation, lease.OutboundGeneration+1)
	}
	if _, err := g.ResetContextDirection(lease, task.DirectionOutbound); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("repeated outbound reset error = %v, want stale lease", err)
	}

	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true}); !res.Accepted {
		t.Fatalf("inbound message after outbound reset denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("inbound verdict after outbound reset = %+v", v)
	}

	txn = begin(t, g, lease)
	res := add(t, txn, task.FragmentFrame{
		Compressed:   100,
		Decompressed: 200,
		Final:        true,
		Direction:    task.DirectionOutbound,
	})
	if res.Accepted || res.Reason != task.ReasonDirection {
		t.Fatalf("outbound fragment on inbound gate = %+v, want direction rejection", res)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonDirection {
		t.Fatalf("outbound fragment verdict = %+v, want direction rejection", v)
	}

	lease2 := reattach(t, g, "directions")
	if lease2.Generation != 2 || lease2.OutboundGeneration != 2 {
		t.Fatalf("generations after direction rejection = %d/%d, want 2/2",
			lease2.Generation, lease2.OutboundGeneration)
	}
	lease3 := resetDirection(t, g, lease2, task.DirectionInbound)
	if lease3.Generation != 3 || lease3.OutboundGeneration != 2 {
		t.Fatalf("inbound reset lease = %+v, want inbound 3 outbound 2", lease3)
	}
	if _, err := g.BeginMessage(lease2, 0); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("pre-reset inbound lease error = %v, want stale lease", err)
	}
	if _, err := g.ResetContextDirection(lease3, task.StreamDirection(9)); err == nil || errorCode(err) != task.CodeInvalidDirection {
		t.Fatalf("invalid direction error = %v, want invalid direction", err)
	}
}

func TestInboundResetBlockedWhileInflight(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "reset-busy")
	txn := begin(t, g, lease)
	if _, err := g.ResetContext(lease); err == nil || errorCode(err) != task.CodeMessageBusy {
		t.Fatalf("inbound reset while inflight error = %v, want message busy", err)
	}
	if _, err := g.ResetContextDirection(lease, task.DirectionInbound); err == nil || errorCode(err) != task.CodeMessageBusy {
		t.Fatalf("inbound direction reset while inflight error = %v, want message busy", err)
	}
	outLease := resetDirection(t, g, lease, task.DirectionOutbound)
	if outLease.Generation != lease.Generation || outLease.OutboundGeneration != lease.OutboundGeneration+1 {
		t.Fatalf("outbound reset during inflight lease = %+v", outLease)
	}
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true}); !res.Accepted {
		t.Fatalf("inflight fragment after outbound reset denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("inflight verdict after outbound reset = %+v", v)
	}
	inLease := resetContext(t, g, outLease)
	if inLease.Generation != lease.Generation+1 || inLease.OutboundGeneration != outLease.OutboundGeneration {
		t.Fatalf("post-finish inbound reset lease = %+v", inLease)
	}
	txn = begin(t, g, inLease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true}); !res.Accepted {
		t.Fatalf("post-reset message denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("post-reset verdict = %+v", v)
	}
}

func TestFragmentLimitSixtyFourAndSixtyFive(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "fragments")
	txn := begin(t, g, lease)
	var last task.FragmentResult
	for i := 0; i < 64; i++ {
		last = add(t, txn, task.FragmentFrame{Compressed: 16, Decompressed: 32, Final: i == 63})
		if !last.Accepted {
			t.Fatalf("fragment %d rejected below limit: %+v", i+1, last)
		}
	}
	if last.Fragments != 64 {
		t.Fatalf("fragment count = %d, want 64", last.Fragments)
	}
	if v := finish(t, txn); !v.Allowed || v.Fragments != 64 {
		t.Fatalf("64-fragment verdict = %+v", v)
	}

	txn = begin(t, g, lease)
	for i := 0; i < 64; i++ {
		if res := add(t, txn, task.FragmentFrame{Compressed: 16, Decompressed: 32, Final: false}); !res.Accepted {
			t.Fatalf("fragment %d rejected before limit: %+v", i+1, res)
		}
	}
	res := add(t, txn, task.FragmentFrame{Compressed: 16, Decompressed: 32, Final: true})
	if res.Accepted || res.Reason != task.ReasonFragments {
		t.Fatalf("65th fragment = %+v, want fragment rejection", res)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonFragments {
		t.Fatalf("65-fragment verdict = %+v, want fragment rejection", v)
	}
	stats := g.Stats()
	if stats.MessagesAllowed != 1 || stats.MessagesRejected != 1 {
		t.Fatalf("fragment counters = %+v, want 1 allowed / 1 rejected", stats)
	}
}

func TestZeroLengthAndNegativeMeasurements(t *testing.T) {
	cases := []struct {
		name  string
		frame task.FragmentFrame
	}{
		{"zero-length", task.FragmentFrame{Compressed: 0, Decompressed: 0, Final: true}},
		{"zero-compressed", task.FragmentFrame{Compressed: 0, Decompressed: 5, Final: true}},
		{"negative-compressed", task.FragmentFrame{Compressed: -1, Decompressed: 5, Final: true}},
		{"negative-decompressed", task.FragmentFrame{Compressed: 5, Decompressed: -1, Final: true}},
		{"both-negative", task.FragmentFrame{Compressed: -5, Decompressed: -5, Final: true}},
	}
	for i, tc := range cases {
		g := newTestGate(t)
		lease := admit(t, g, fmt.Sprintf("malformed-%d", i))
		txn := begin(t, g, lease)
		res := add(t, txn, tc.frame)
		if res.Accepted || res.Reason != task.ReasonMalformed {
			t.Fatalf("%s fragment = %+v, want malformed", tc.name, res)
		}
		after, err := txn.AddFragment(task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true})
		if err != nil {
			t.Fatalf("%s: fragment after malformed: %v", tc.name, err)
		}
		if after.Accepted || after.Reason != task.ReasonClosed {
			t.Fatalf("%s: poisoned message accepted follow-up: %+v", tc.name, after)
		}
		if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonMalformed {
			t.Fatalf("%s verdict = %+v, want malformed", tc.name, v)
		}
	}

	g := newTestGate(t)
	lease := admit(t, g, "flush-only")
	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 10, Decompressed: 0, Final: true}); !res.Accepted {
		t.Fatalf("no-output flush fragment denied: %+v", res)
	}
	v := finish(t, txn)
	if !v.Allowed || v.DecompressedBytes != 0 || v.Ratio != 0 {
		t.Fatalf("no-output flush verdict = %+v, want allowed with zero decompressed", v)
	}
}

func TestDuplicateFinalFramesDoNotRegress(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "duplicate-final")
	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true}); !res.Accepted {
		t.Fatalf("final fragment denied: %+v", res)
	}
	dup := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true})
	if dup.Accepted || dup.Reason != task.ReasonClosed {
		t.Fatalf("duplicate final = %+v, want closed", dup)
	}
	extra := add(t, txn, task.FragmentFrame{Compressed: 50, Decompressed: 100, Final: false})
	if extra.Accepted || extra.Reason != task.ReasonClosed {
		t.Fatalf("fragment after final = %+v, want closed", extra)
	}
	v := finish(t, txn)
	if !v.Allowed || v.CompressedBytes != 100 || v.DecompressedBytes != 200 || v.Fragments != 1 {
		t.Fatalf("duplicate-final verdict = %+v, want only the first fragment counted", v)
	}
	if _, err := txn.Finish(); err == nil || errorCode(err) != task.CodeMessageClosed {
		t.Fatalf("second finish error = %v, want message closed", err)
	}
	if err := txn.Abort(); err == nil || errorCode(err) != task.CodeMessageClosed {
		t.Fatalf("abort after finish error = %v, want message closed", err)
	}

	lease = reattach(t, g, "duplicate-final")
	txn = begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true}); !res.Accepted {
		t.Fatalf("follow-up message denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("follow-up verdict = %+v", v)
	}
}

func TestPoisonedMessageStickyState(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "poison")
	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 1024, Decompressed: 102400, Final: false}); !res.Accepted {
		t.Fatalf("ratio-edge first fragment denied: %+v", res)
	}
	res := add(t, txn, task.FragmentFrame{Compressed: 1, Decompressed: 101, Final: true})
	if res.Accepted || res.Reason != task.ReasonRatio {
		t.Fatalf("poisoning fragment = %+v, want ratio rejection", res)
	}
	after := add(t, txn, task.FragmentFrame{Compressed: 1, Decompressed: 1, Final: false})
	if after.Accepted || after.Reason != task.ReasonClosed {
		t.Fatalf("fragment after poisoning = %+v, want closed", after)
	}
	if v := finish(t, txn); v.Allowed || v.Reason != task.ReasonRatio {
		t.Fatalf("poisoned verdict = %+v, want original ratio reason", v)
	}
	if err := txn.Abort(); err == nil || errorCode(err) != task.CodeMessageClosed {
		t.Fatalf("abort after poisoned finish error = %v, want message closed", err)
	}

	lease = reattach(t, g, "poison")
	txn = begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 50, Decompressed: 100, Final: true}); !res.Accepted {
		t.Fatalf("clean message after poisoning denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("clean verdict after poisoning = %+v", v)
	}
	stats := g.Stats()
	if stats.MessagesAllowed != 1 || stats.MessagesRejected != 1 {
		t.Fatalf("poison counters = %+v, want 1 allowed / 1 rejected", stats)
	}
}

func TestReleaseInflightAndLateRelease(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "late-lease")
	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true}); !res.Accepted {
		t.Fatalf("fragment denied: %+v", res)
	}
	if err := g.ReleaseConnection(lease); err == nil || errorCode(err) != task.CodeMessageBusy {
		t.Fatalf("release while inflight error = %v, want message busy", err)
	}
	if g.ActiveConnections() != 1 {
		t.Fatalf("release while inflight changed active to %d, want 1", g.ActiveConnections())
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("inflight verdict = %+v", v)
	}
	if err := g.ReleaseConnection(lease); err != nil {
		t.Fatalf("release after finish: %v", err)
	}
	if g.ActiveConnections() != 0 || g.Stats().Released != 1 {
		t.Fatalf("after release active=%d stats=%+v", g.ActiveConnections(), g.Stats())
	}
	if err := g.ReleaseConnection(lease); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("repeated release error = %v, want stale lease", err)
	}

	lease2 := admit(t, g, "late-lease")
	if g.ActiveConnections() != 1 || g.IssuedLeases() != 2 {
		t.Fatalf("after re-admit active=%d issued=%d", g.ActiveConnections(), g.IssuedLeases())
	}
	if err := g.ReleaseConnection(lease); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("late release of first lease error = %v, want stale lease", err)
	}
	if g.ActiveConnections() != 1 {
		t.Fatalf("late release changed active to %d, want 1", g.ActiveConnections())
	}
	if err := g.ReleaseConnection(lease2); err != nil {
		t.Fatalf("release second lease: %v", err)
	}
}

func TestConcurrent256ConnectionsLinearized(t *testing.T) {
	g := newTestGate(t)
	const workers = 256
	errs := make(chan error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			id := fmt.Sprintf("many-%03d", i)
			lease, err := g.AdmitConnection(id)
			if err != nil {
				errs <- fmt.Errorf("admit %s: %w", id, err)
				return
			}
			txn, err := g.BeginMessage(lease, 1024)
			if err != nil {
				errs <- fmt.Errorf("begin %s: %w", id, err)
				return
			}
			if _, err := txn.AddFragment(task.FragmentFrame{Compressed: 1024, Decompressed: 2048, Final: true}); err != nil {
				errs <- fmt.Errorf("fragment %s: %w", id, err)
				return
			}
			v, err := txn.Finish()
			if err != nil {
				errs <- fmt.Errorf("finish %s: %w", id, err)
				return
			}
			if !v.Allowed {
				errs <- fmt.Errorf("message %s denied: %s", id, v.Reason)
				return
			}
			errs <- nil
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	allowed := 0
	for err := range errs {
		if err != nil {
			t.Error(err)
			continue
		}
		allowed++
	}
	if allowed != workers {
		t.Fatalf("allowed messages = %d, want %d", allowed, workers)
	}
	stats := g.Stats()
	if g.ActiveConnections() != workers || stats.MessagesAllowed != workers {
		t.Fatalf("linearized state active=%d stats=%+v", g.ActiveConnections(), stats)
	}
	if stats.BytesDecompressed != workers*2048 {
		t.Fatalf("linearized decompressed bytes = %d, want %d", stats.BytesDecompressed, workers*2048)
	}
}

func TestConcurrent256SameConnectionSingleTxn(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "one-busy")
	type outcome struct {
		txn *task.MessageTxn
		err error
	}
	const workers = 256
	outcomes := make(chan outcome, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			txn, err := g.BeginMessage(lease, 1024)
			outcomes <- outcome{txn: txn, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)
	success, busy, other := 0, 0, 0
	var open *task.MessageTxn
	for o := range outcomes {
		switch {
		case o.err == nil:
			success++
			if o.txn == nil {
				t.Fatal("successful begin returned nil transaction")
			}
			open = o.txn
		case errorCode(o.err) == task.CodeMessageBusy:
			busy++
		default:
			other++
			t.Errorf("unexpected begin error: %v", o.err)
		}
	}
	if success != 1 || busy != workers-1 || other != 0 {
		t.Fatalf("begin outcomes success=%d busy=%d other=%d, want 1/%d/0", success, busy, other, workers-1)
	}
	if open == nil {
		t.Fatal("no open transaction to abort")
	}
	if err := open.Abort(); err != nil {
		t.Fatalf("abort open transaction: %v", err)
	}
	if g.Stats().InflightMessages != 0 {
		t.Fatalf("inflight after abort = %d, want 0", g.Stats().InflightMessages)
	}

	lease = reattach(t, g, "one-busy")
	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true}); !res.Accepted {
		t.Fatalf("message after abort denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("verdict after abort = %+v", v)
	}
}

func TestConnectionQuota4096(t *testing.T) {
	g := newTestGate(t)
	leases := make([]*task.ConnectionLease, 0, 4096)
	for i := 0; i < 4096; i++ {
		lease, err := g.AdmitConnection(fmt.Sprintf("quota-%04d", i))
		if err != nil {
			t.Fatalf("admit %d: %v", i, err)
		}
		leases = append(leases, lease)
	}
	if g.ActiveConnections() != 4096 || g.IssuedLeases() != 4096 {
		t.Fatalf("full quota active=%d issued=%d, want 4096/4096", g.ActiveConnections(), g.IssuedLeases())
	}
	if _, err := g.AdmitConnection("quota-over"); err == nil || errorCode(err) != task.CodeQuotaExceeded {
		t.Fatalf("over-quota admission error = %v, want quota code", err)
	}
	if err := g.ReleaseConnection(leases[0]); err != nil {
		t.Fatalf("release first lease: %v", err)
	}
	if g.ActiveConnections() != 4095 {
		t.Fatalf("active after release = %d, want 4095", g.ActiveConnections())
	}
	reused, err := g.AdmitConnection("quota-reuse")
	if err != nil {
		t.Fatalf("admit after slot reuse: %v", err)
	}
	if reused == nil || g.ActiveConnections() != 4096 {
		t.Fatalf("slot reuse failed: lease=%v active=%d", reused, g.ActiveConnections())
	}
	if g.IssuedLeases() != 4097 {
		t.Fatalf("issued after reuse = %d, want 4097", g.IssuedLeases())
	}
	stats := g.Stats()
	if stats.Admitted != 4097 || stats.Released != 1 {
		t.Fatalf("quota counters = %+v, want admitted 4097 released 1", stats)
	}
}

func TestConcurrentBudgetExhaustion(t *testing.T) {
	cfg := task.DefaultGateConfig()
	cfg.BudgetLimit = 4096
	g := newTestGateWith(t, cfg)
	const workers = 64
	errs := make(chan error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			id := fmt.Sprintf("budget-%02d", w)
			lease, err := g.AdmitConnection(id)
			if err != nil {
				errs <- fmt.Errorf("admit %s: %w", id, err)
				return
			}
			for round := 0; round < 3; round++ {
				txn, err := g.BeginMessage(lease, 2048)
				if err != nil {
					errs <- fmt.Errorf("begin %s round %d: %w", id, round, err)
					return
				}
				res, err := txn.AddFragment(task.FragmentFrame{Compressed: 2048, Decompressed: 2048, Final: true})
				if err != nil {
					errs <- fmt.Errorf("fragment %s round %d: %w", id, round, err)
					return
				}
				v, err := txn.Finish()
				if err != nil {
					errs <- fmt.Errorf("finish %s round %d: %w", id, round, err)
					return
				}
				if round < 2 {
					if !res.Accepted || !v.Allowed {
						errs <- fmt.Errorf("%s round %d denied before budget: res=%+v verdict=%+v", id, round, res, v)
						return
					}
				} else {
					if res.Accepted || res.Reason != task.ReasonBudget {
						errs <- fmt.Errorf("%s round %d fragment = %+v, want budget", id, round, res)
						return
					}
					if v.Allowed || v.Reason != task.ReasonBudget {
						errs <- fmt.Errorf("%s round %d verdict = %+v, want budget", id, round, v)
						return
					}
				}
			}
			errs <- nil
		}(w)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	stats := g.Stats()
	if stats.MessagesAllowed != 2*workers || stats.MessagesRejected != workers {
		t.Fatalf("budget concurrency counters = %+v, want %d allowed / %d rejected",
			stats, 2*workers, workers)
	}
	if g.ActiveConnections() != workers {
		t.Fatalf("active connections = %d, want %d", g.ActiveConnections(), workers)
	}
}

func TestSnapshotRestoreItemByItem(t *testing.T) {
	cfg := task.DefaultGateConfig()
	cfg.ConnectionLimit = 8
	g := newTestGateWith(t, cfg)

	leaseA := admit(t, g, "snap-a")
	for i := 0; i < 2; i++ {
		txn := begin(t, g, leaseA)
		if res := add(t, txn, task.FragmentFrame{Compressed: 1000, Decompressed: 2000, Final: true}); !res.Accepted {
			t.Fatalf("snapshot A message %d denied: %+v", i, res)
		}
		if v := finish(t, txn); !v.Allowed {
			t.Fatalf("snapshot A message %d verdict = %+v", i, v)
		}
	}

	originalB := admit(t, g, "snap-b")
	leaseB := resetContext(t, g, originalB)
	leaseB = resetContext(t, g, leaseB)
	leaseB = resetDirection(t, g, leaseB, task.DirectionOutbound)
	if leaseB.Generation != 3 || leaseB.OutboundGeneration != 2 {
		t.Fatalf("snapshot B lease = %+v, want 3/2", leaseB)
	}

	leaseC := admit(t, g, "snap-c")
	txnC := begin(t, g, leaseC)
	for i := 0; i < 3; i++ {
		if res := add(t, txnC, task.FragmentFrame{Compressed: 1024, Decompressed: 2048, Final: false}); !res.Accepted {
			t.Fatalf("snapshot C fragment %d denied: %+v", i, res)
		}
	}

	originalD := admitWith(t, g, "snap-d", task.ConnectionOptions{WindowBits: 9, ContextTakeover: false})
	txnD := begin(t, g, originalD)
	if res := add(t, txnD, task.FragmentFrame{Compressed: 500, Decompressed: 1000, Final: true, WindowBits: 9}); !res.Accepted {
		t.Fatalf("snapshot D fragment denied: %+v", res)
	}
	if v := finish(t, txnD); !v.Allowed {
		t.Fatalf("snapshot D verdict = %+v", v)
	}

	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.ActiveConnections != 4 || snap.IssuedLeases != 4 || snap.InflightMessages != 1 || snap.WindowBits != 15 {
		t.Fatalf("snapshot header = %+v", snap)
	}

	type wantState struct {
		generation uint64
		outbound   uint64
		window     int
		takeover   bool
		compressed int64
		decomp     int64
		budget     int64
		inflight   bool
	}
	want := map[string]wantState{
		"snap-a": {1, 1, 15, true, 2000, 4000, 4000, false},
		"snap-b": {3, 2, 15, true, 0, 0, 0, false},
		"snap-c": {1, 1, 15, true, 3072, 6144, 6144, true},
		"snap-d": {2, 1, 9, false, 500, 1000, 1000, false},
	}
	for id, wantSt := range want {
		st := mustFindState(t, snap.Connections, id)
		if st.Generation != wantSt.generation || st.OutboundGeneration != wantSt.outbound ||
			st.WindowBits != wantSt.window || st.ContextTakeover != wantSt.takeover ||
			st.CompressedBytes != wantSt.compressed || st.DecompressedBytes != wantSt.decomp ||
			st.BudgetUsed != wantSt.budget || st.Inflight != wantSt.inflight {
			t.Fatalf("snapshot state %s = %+v, want %+v", id, st, wantSt)
		}
	}

	g2 := newTestGateWith(t, cfg)
	if err := g2.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if g2.ActiveConnections() != 4 || g2.IssuedLeases() != 4 {
		t.Fatalf("restored header active=%d issued=%d, want 4/4", g2.ActiveConnections(), g2.IssuedLeases())
	}
	gotStats := g2.Stats()
	wantStats := snap.Counters
	wantStats.Restores = gotStats.Restores
	if gotStats != wantStats {
		t.Fatalf("restored counters = %+v, want %+v", gotStats, wantStats)
	}
	for id, wantSt := range want {
		lease := reattach(t, g2, id)
		if lease.Generation != wantSt.generation || lease.OutboundGeneration != wantSt.outbound ||
			lease.WindowBits != wantSt.window || lease.ContextTakeover != wantSt.takeover {
			t.Fatalf("restored lease %s = %+v, want %+v", id, lease, wantSt)
		}
	}

	if _, err := g2.BeginMessage(originalB, 0); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("restored stale generation error = %v, want stale lease", err)
	}
	if _, err := g2.BeginMessage(originalD, 0); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("restored no-takeover stale lease error = %v, want stale lease", err)
	}
	cRestored := reattach(t, g2, "snap-c")
	if _, err := g2.BeginMessage(cRestored, 0); err == nil || errorCode(err) != task.CodeMessageBusy {
		t.Fatalf("restored inflight begin error = %v, want message busy", err)
	}
	if err := g2.ReleaseConnection(cRestored); err == nil || errorCode(err) != task.CodeMessageBusy {
		t.Fatalf("restored inflight release error = %v, want message busy", err)
	}
	aRestored := reattach(t, g2, "snap-a")
	txn := begin(t, g2, aRestored)
	if res := add(t, txn, task.FragmentFrame{Compressed: 1000, Decompressed: 2000, Final: true}); !res.Accepted {
		t.Fatalf("restored A message denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("restored A verdict = %+v", v)
	}

	for i := 0; i < 4; i++ {
		admit(t, g2, fmt.Sprintf("extra-%d", i))
	}
	if g2.ActiveConnections() != 8 {
		t.Fatalf("active after refill = %d, want 8", g2.ActiveConnections())
	}
	if _, err := g2.AdmitConnection("extra-over"); err == nil || errorCode(err) != task.CodeQuotaExceeded {
		t.Fatalf("restored quota overrun error = %v, want quota code", err)
	}
	extra := reattach(t, g2, "extra-0")
	if err := g2.ReleaseConnection(extra); err != nil {
		t.Fatalf("release restored extra connection: %v", err)
	}
	if _, err := g2.AdmitConnection("extra-reuse"); err != nil {
		t.Fatalf("admit after restored quota release: %v", err)
	}
}

func TestRestoreFailureAtomicRollback(t *testing.T) {
	g := newTestGate(t)
	lease1 := admit(t, g, "rb-1")
	admit(t, g, "rb-2")
	txn := begin(t, g, lease1)
	if res := add(t, txn, task.FragmentFrame{Compressed: 1024, Decompressed: 2048, Final: true}); !res.Accepted {
		t.Fatalf("baseline message denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("baseline verdict = %+v", v)
	}
	baseSnap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("base snapshot: %v", err)
	}
	if baseSnap.ActiveConnections != 2 || baseSnap.InflightMessages != 0 {
		t.Fatalf("base snapshot header = %+v", baseSnap)
	}
	baseStats := g.Stats()

	cases := []struct {
		name   string
		mutate func(*task.GateSnapshot)
		rehash bool
	}{
		{"bad-checksum", func(s *task.GateSnapshot) { s.Checksum++ }, false},
		{"duplicate-id", func(s *task.GateSnapshot) { s.Connections[1].ID = s.Connections[0].ID }, true},
		{"empty-id", func(s *task.GateSnapshot) { s.Connections[0].ID = "" }, true},
		{"negative-active", func(s *task.GateSnapshot) { s.ActiveConnections = -1 }, true},
		{"issued-below-active", func(s *task.GateSnapshot) { s.IssuedLeases = 1 }, true},
		{"connection-window-out-of-range", func(s *task.GateSnapshot) { s.Connections[0].WindowBits = 99 }, true},
		{"snapshot-window-out-of-range", func(s *task.GateSnapshot) { s.WindowBits = 99 }, true},
		{"zero-generation", func(s *task.GateSnapshot) { s.Connections[0].Generation = 0 }, true},
		{"negative-bytes", func(s *task.GateSnapshot) { s.Connections[0].DecompressedBytes = -1 }, true},
		{"budget-over-limit", func(s *task.GateSnapshot) { s.Connections[0].BudgetUsed = 8*testMiB + 1 }, true},
		{"inflight-header-mismatch", func(s *task.GateSnapshot) { s.InflightMessages = 1 }, true},
		{"stats-inflight-mismatch", func(s *task.GateSnapshot) { s.Counters.InflightMessages = 1 }, true},
	}
	for _, tc := range cases {
		bad := cloneSnapshot(baseSnap)
		tc.mutate(&bad)
		if tc.rehash {
			bad.Checksum = bad.ChecksumOf()
		}
		if err := g.Restore(bad); err == nil {
			t.Fatalf("%s: corrupt snapshot accepted", tc.name)
		} else if got := errorCode(err); got != task.CodeCorruptSnapshot {
			t.Fatalf("%s: error code = %q, want %q", tc.name, got, task.CodeCorruptSnapshot)
		}
		if g.ActiveConnections() != 2 || g.IssuedLeases() != 2 {
			t.Fatalf("%s: state changed after failed restore: active=%d issued=%d",
				tc.name, g.ActiveConnections(), g.IssuedLeases())
		}
		got := g.Stats()
		got.Rollbacks = 0
		want := baseStats
		want.Rollbacks = 0
		if got != want {
			t.Fatalf("%s: counters changed after failed restore: got %+v want %+v", tc.name, got, want)
		}
	}

	admit(t, g, "rb-3")
	if g.ActiveConnections() != 3 {
		t.Fatalf("active after rollback recovery = %d, want 3", g.ActiveConnections())
	}
	txn = begin(t, g, lease1)
	if res := add(t, txn, task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true}); !res.Accepted {
		t.Fatalf("post-rollback message denied: %+v", res)
	}
	if v := finish(t, txn); !v.Allowed {
		t.Fatalf("post-rollback verdict = %+v", v)
	}
}

func TestRestoreInflightCounterConsistency(t *testing.T) {
	g := newTestGate(t)
	admit(t, g, "if-a")
	admit(t, g, "if-b")
	lease := reattach(t, g, "if-a")
	txn := begin(t, g, lease)
	if res := add(t, txn, task.FragmentFrame{Compressed: 1000, Decompressed: 2000, Final: false}); !res.Accepted {
		t.Fatalf("first inflight fragment denied: %+v", res)
	}
	if res := add(t, txn, task.FragmentFrame{Compressed: 1000, Decompressed: 2000, Final: false}); !res.Accepted {
		t.Fatalf("second inflight fragment denied: %+v", res)
	}

	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.InflightMessages != 1 || snap.Counters.InflightMessages != 1 {
		t.Fatalf("inflight snapshot header = %+v", snap)
	}
	flagged := 0
	for _, st := range snap.Connections {
		if st.Inflight {
			flagged++
		}
	}
	if flagged != 1 {
		t.Fatalf("inflight connection flags = %d, want 1", flagged)
	}

	g2 := newTestGate(t)
	if err := g2.Restore(snap); err != nil {
		t.Fatalf("restore inflight snapshot: %v", err)
	}
	if g2.Stats().InflightMessages != 1 {
		t.Fatalf("restored inflight gauge = %d, want 1", g2.Stats().InflightMessages)
	}
	restored := reattach(t, g2, "if-a")
	if _, err := g2.BeginMessage(restored, 0); err == nil || errorCode(err) != task.CodeMessageBusy {
		t.Fatalf("restored busy begin error = %v, want message busy", err)
	}
	if err := g2.ReleaseConnection(restored); err == nil || errorCode(err) != task.CodeMessageBusy {
		t.Fatalf("restored busy release error = %v, want message busy", err)
	}

	corrupt := []struct {
		name   string
		mutate func(*task.GateSnapshot)
	}{
		{"header-zero-flags-one", func(s *task.GateSnapshot) { s.InflightMessages = 0 }},
		{"header-two-flags-one", func(s *task.GateSnapshot) { s.InflightMessages = 2 }},
		{"header-over-active", func(s *task.GateSnapshot) { s.InflightMessages = s.ActiveConnections + 1 }},
		{"stats-disagree", func(s *task.GateSnapshot) { s.Counters.InflightMessages = 0 }},
		{"two-flags-one-header", func(s *task.GateSnapshot) { s.Connections[1].Inflight = true }},
	}
	for _, tc := range corrupt {
		bad := cloneSnapshot(snap)
		tc.mutate(&bad)
		bad.Checksum = bad.ChecksumOf()
		g3 := newTestGate(t)
		if err := g3.Restore(bad); err == nil {
			t.Fatalf("%s: inconsistent inflight snapshot accepted", tc.name)
		} else if got := errorCode(err); got != task.CodeCorruptSnapshot {
			t.Fatalf("%s: error code = %q, want %q", tc.name, got, task.CodeCorruptSnapshot)
		}
		if g3.ActiveConnections() != 0 || g3.Stats().InflightMessages != 0 {
			t.Fatalf("%s: partial state installed: active=%d inflight=%d",
				tc.name, g3.ActiveConnections(), g3.Stats().InflightMessages)
		}
	}
}

func sendMeasured(t *testing.T, g *task.DeflateBombGate, lease *task.ConnectionLease, size int64) (task.FragmentResult, task.MessageVerdict) {
	t.Helper()
	txn := begin(t, g, lease)
	res := add(t, txn, task.FragmentFrame{Compressed: size, Decompressed: size, Final: true})
	return res, finish(t, txn)
}

func TestSnapshotBudgetContinuity(t *testing.T) {
	cfg := task.DefaultGateConfig()
	cfg.BudgetLimit = 5000
	g := newTestGateWith(t, cfg)
	lease := admit(t, g, "budget-snap")
	if _, v := sendMeasured(t, g, lease, 2000); !v.Allowed {
		t.Fatalf("first message denied: %+v", v)
	}
	if _, v := sendMeasured(t, g, lease, 2000); !v.Allowed {
		t.Fatalf("second message denied: %+v", v)
	}
	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	st := mustFindState(t, snap.Connections, "budget-snap")
	if st.BudgetUsed != 4000 {
		t.Fatalf("snapshot budget used = %d, want 4000", st.BudgetUsed)
	}

	g2 := newTestGateWith(t, cfg)
	if err := g2.Restore(snap); err != nil {
		t.Fatalf("restore budget snapshot: %v", err)
	}
	lease = reattach(t, g2, "budget-snap")
	res, v := sendMeasured(t, g2, lease, 1001)
	if res.Accepted || res.Reason != task.ReasonBudget || v.Allowed || v.Reason != task.ReasonBudget {
		t.Fatalf("restored budget overrun = res %+v verdict %+v, want budget", res, v)
	}
	lease = reattach(t, g2, "budget-snap")
	res, v = sendMeasured(t, g2, lease, 1000)
	if !res.Accepted || !v.Allowed {
		t.Fatalf("restored budget exact fill denied: res %+v verdict %+v", res, v)
	}
	res, v = sendMeasured(t, g2, lease, 1)
	if res.Accepted || res.Reason != task.ReasonBudget || v.Allowed || v.Reason != task.ReasonBudget {
		t.Fatalf("restored budget past limit = res %+v verdict %+v, want budget", res, v)
	}
	stats := g2.Stats()
	if stats.MessagesAllowed != 3 || stats.MessagesRejected != 2 || stats.BytesDecompressed != 5000 {
		t.Fatalf("restored budget counters = %+v, want 3 allowed / 2 rejected / 5000 bytes", stats)
	}

	bad := cloneSnapshot(snap)
	bad.Connections[0].BudgetUsed = 5001
	bad.Checksum = bad.ChecksumOf()
	g3 := newTestGateWith(t, cfg)
	if err := g3.Restore(bad); err == nil || errorCode(err) != task.CodeCorruptSnapshot {
		t.Fatalf("over-limit budget snapshot error = %v, want corrupt snapshot", err)
	}
	if g3.ActiveConnections() != 0 {
		t.Fatalf("over-limit budget snapshot partially installed: active=%d", g3.ActiveConnections())
	}
	bad = cloneSnapshot(snap)
	bad.Connections[0].BudgetUsed = -1
	bad.Checksum = bad.ChecksumOf()
	g4 := newTestGateWith(t, cfg)
	if err := g4.Restore(bad); err == nil || errorCode(err) != task.CodeCorruptSnapshot {
		t.Fatalf("negative budget snapshot error = %v, want corrupt snapshot", err)
	}
}

func TestAdmissionP99Under5ms(t *testing.T) {
	g := newTestGate(t)
	lease := admit(t, g, "latency")
	runOnce := func() time.Duration {
		start := time.Now()
		txn, err := g.BeginMessage(lease, 1024)
		if err != nil {
			t.Fatalf("begin message: %v", err)
		}
		if _, err := txn.AddFragment(task.FragmentFrame{Compressed: 1024, Decompressed: 2048, Final: true}); err != nil {
			t.Fatalf("add fragment: %v", err)
		}
		v, err := txn.Finish()
		if err != nil {
			t.Fatalf("finish: %v", err)
		}
		if !v.Allowed {
			t.Fatalf("latency sample denied: %+v", v)
		}
		return time.Since(start)
	}
	for i := 0; i < 100; i++ {
		runOnce()
	}
	samples := make([]time.Duration, 0, 2000)
	for i := 0; i < 2000; i++ {
		samples = append(samples, runOnce())
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p99 := samples[int(float64(len(samples))*0.99)]
	if p99 > 5*time.Millisecond {
		t.Fatalf("admission p99 = %v, want <= 5ms", p99)
	}
	if got := g.IssuedLeases(); got != 1 {
		t.Fatalf("latency test issued %d leases, want 1", got)
	}
}

func TestDualObjectiveSafetyAndLatency(t *testing.T) {
	g := newTestGate(t)
	const workers = 64
	const rounds = 6
	const opsPerRound = 3
	totalOps := workers * rounds * opsPerRound
	durations := make(chan time.Duration, totalOps)
	errs := make(chan error, totalOps)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			id := fmt.Sprintf("dual-%02d", w)
			if _, err := g.AdmitConnection(id); err != nil {
				errs <- fmt.Errorf("admit %s: %w", id, err)
				return
			}
			for r := 0; r < rounds; r++ {
				lease, err := g.Reattach(id)
				if err != nil {
					errs <- fmt.Errorf("reattach %s round %d: %w", id, r, err)
					return
				}
				started := time.Now()
				txn, err := g.BeginMessage(lease, 1024)
				if err != nil {
					errs <- fmt.Errorf("valid begin %s round %d: %w", id, r, err)
					return
				}
				res, err := txn.AddFragment(task.FragmentFrame{Compressed: 1024, Decompressed: 2048, Final: true})
				if err != nil {
					errs <- fmt.Errorf("valid fragment %s round %d: %w", id, r, err)
					return
				}
				v, err := txn.Finish()
				if err != nil {
					errs <- fmt.Errorf("valid finish %s round %d: %w", id, r, err)
					return
				}
				durations <- time.Since(started)
				if !res.Accepted || !v.Allowed {
					errs <- fmt.Errorf("valid message %s round %d denied: res=%+v verdict=%+v", id, r, res, v)
					return
				}

				lease, err = g.Reattach(id)
				if err != nil {
					errs <- fmt.Errorf("reattach ratio %s round %d: %w", id, r, err)
					return
				}
				started = time.Now()
				txn, err = g.BeginMessage(lease, 4)
				if err != nil {
					errs <- fmt.Errorf("ratio begin %s round %d: %w", id, r, err)
					return
				}
				res, err = txn.AddFragment(task.FragmentFrame{Compressed: 1, Decompressed: 1024, Final: true})
				if err != nil {
					errs <- fmt.Errorf("ratio fragment %s round %d: %w", id, r, err)
					return
				}
				v, err = txn.Finish()
				if err != nil {
					errs <- fmt.Errorf("ratio finish %s round %d: %w", id, r, err)
					return
				}
				durations <- time.Since(started)
				if res.Accepted || res.Reason != task.ReasonRatio || v.Allowed || v.Reason != task.ReasonRatio {
					errs <- fmt.Errorf("ratio bomb %s round %d not rejected as ratio: res=%+v verdict=%+v", id, r, res, v)
					return
				}

				lease, err = g.Reattach(id)
				if err != nil {
					errs <- fmt.Errorf("reattach window %s round %d: %w", id, r, err)
					return
				}
				started = time.Now()
				txn, err = g.BeginMessage(lease, 1024)
				if err != nil {
					errs <- fmt.Errorf("window begin %s round %d: %w", id, r, err)
					return
				}
				res, err = txn.AddFragment(task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: true, WindowBits: 16})
				if err != nil {
					errs <- fmt.Errorf("window fragment %s round %d: %w", id, r, err)
					return
				}
				v, err = txn.Finish()
				if err != nil {
					errs <- fmt.Errorf("window finish %s round %d: %w", id, r, err)
					return
				}
				durations <- time.Since(started)
				if res.Accepted || res.Reason != task.ReasonWindow || v.Allowed || v.Reason != task.ReasonWindow {
					errs <- fmt.Errorf("window bomb %s round %d not rejected as window: res=%+v verdict=%+v", id, r, res, v)
					return
				}
			}
		}(w)
	}
	close(start)
	wg.Wait()
	close(errs)
	close(durations)

	failures := 0
	for err := range errs {
		if err != nil {
			failures++
			t.Error(err)
		}
	}
	if failures != 0 {
		t.Fatalf("dual-objective run had %d failures", failures)
	}

	samples := make([]time.Duration, 0, totalOps)
	for d := range durations {
		samples = append(samples, d)
	}
	if len(samples) != totalOps {
		t.Fatalf("collected %d latency samples, want %d", len(samples), totalOps)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p99 := samples[int(float64(len(samples))*0.99)]
	if p99 > 5*time.Millisecond {
		t.Fatalf("mixed admission p99 = %v, want <= 5ms", p99)
	}
	stats := g.Stats()
	if stats.MessagesAllowed != workers*rounds {
		t.Fatalf("dual-objective allowed messages = %d, want %d", stats.MessagesAllowed, workers*rounds)
	}
	if stats.MessagesRejected != workers*rounds*2 {
		t.Fatalf("dual-objective rejected messages = %d, want %d", stats.MessagesRejected, workers*rounds*2)
	}
}
