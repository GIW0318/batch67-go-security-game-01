package task_test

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

func mustLease(t *testing.T, g *task.DeflateBombGate, id string) *task.ConnectionLease {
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

func mustTxn(t *testing.T, g *task.DeflateBombGate, lease *task.ConnectionLease) *task.MessageTxn {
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

func addFrame(t *testing.T, txn *task.MessageTxn, compressed, decompressed int64, final bool) task.FragmentResult {
	t.Helper()
	res, err := txn.AddFragment(task.FragmentFrame{Compressed: compressed, Decompressed: decompressed, Final: final})
	if err != nil {
		t.Fatalf("add fragment (%d,%d): %v", compressed, decompressed, err)
	}
	return res
}

func finishMsg(t *testing.T, txn *task.MessageTxn) task.MessageVerdict {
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

func TestDefaultConfigLimits(t *testing.T) {
	cfg := task.DefaultGateConfig()
	if cfg.RatioLimit != 100 || cfg.DecompressedLimit != testMiB || cfg.FragmentLimit != 64 || cfg.ConnectionLimit != 4096 || cfg.WindowBits != 15 {
		t.Fatalf("unexpected default config: %+v", cfg)
	}
	g := newTestGate(t)
	lim := g.Limits()
	if lim.RatioLimit != cfg.RatioLimit || lim.DecompressedLimit != cfg.DecompressedLimit || lim.FragmentLimit != cfg.FragmentLimit || lim.ConnectionLimit != cfg.ConnectionLimit || lim.WindowBits != cfg.WindowBits {
		t.Fatalf("limits mismatch: got %+v want %+v", lim, cfg)
	}
	if g.ActiveConnections() != 0 || g.IssuedLeases() != 0 {
		t.Fatalf("fresh gate not empty: active=%d issued=%d", g.ActiveConnections(), g.IssuedLeases())
	}
}

func TestAdmitAndReleaseConnection(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-1")
	if g.ActiveConnections() != 1 {
		t.Fatalf("active after admit = %d, want 1", g.ActiveConnections())
	}
	if g.IssuedLeases() != 1 {
		t.Fatalf("issued after admit = %d, want 1", g.IssuedLeases())
	}
	if err := g.ReleaseConnection(lease); err != nil {
		t.Fatalf("release connection: %v", err)
	}
	if g.ActiveConnections() != 0 {
		t.Fatalf("active after release = %d, want 0", g.ActiveConnections())
	}
	if g.Stats().Released != 1 {
		t.Fatalf("released counter = %d, want 1", g.Stats().Released)
	}
}

func TestSingleFragmentMessageAllowed(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-single")
	txn := mustTxn(t, g, lease)
	res := addFrame(t, txn, 1024, 2048, true)
	if !res.Accepted || res.Fragments != 1 || res.CompressedBytes != 1024 || res.DecompressedBytes != 2048 {
		t.Fatalf("unexpected fragment result: %+v", res)
	}
	v := finishMsg(t, txn)
	if !v.Allowed || v.Reason != task.ReasonNone || v.Ratio != 2 || v.Fragments != 1 {
		t.Fatalf("unexpected verdict: %+v", v)
	}
}

func TestMultiFragmentMessageAllowed(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-multi")
	txn := mustTxn(t, g, lease)
	var last task.FragmentResult
	for i := 0; i < 8; i++ {
		last = addFrame(t, txn, 1024, 2048, i == 7)
		if !last.Accepted {
			t.Fatalf("fragment %d rejected: %+v", i, last)
		}
	}
	if last.Fragments != 8 {
		t.Fatalf("fragment count = %d, want 8", last.Fragments)
	}
	v := finishMsg(t, txn)
	if !v.Allowed || v.Fragments != 8 || v.CompressedBytes != 8192 || v.DecompressedBytes != 16384 {
		t.Fatalf("unexpected verdict: %+v", v)
	}
}

func TestContextTakeoverAndRepeatedCompression(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-takeover")
	if !lease.ContextTakeover {
		t.Fatal("lease did not retain negotiated context takeover")
	}
	for msg := 0; msg < 3; msg++ {
		txn := mustTxn(t, g, lease)
		if res := addFrame(t, txn, 1024, 2048, true); !res.Accepted {
			t.Fatalf("message %d fragment rejected: %+v", msg, res)
		}
		if v := finishMsg(t, txn); !v.Allowed {
			t.Fatalf("message %d denied: %+v", msg, v)
		}
	}
	if g.Stats().ContextReuses != 2 {
		t.Fatalf("context reuses = %d, want 2", g.Stats().ContextReuses)
	}
	if g.Stats().MessagesAllowed != 3 || g.Stats().BytesCompressed != 3072 || g.Stats().BytesDecompressed != 6144 {
		t.Fatalf("repeated compression was deduplicated: %+v", g.Stats())
	}
}

func TestRatioAtLimitAllowed(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-ratio-edge")
	txn := mustTxn(t, g, lease)
	res := addFrame(t, txn, 1024, 102400, true)
	if !res.Accepted {
		t.Fatalf("exact ratio fragment rejected: %+v", res)
	}
	v := finishMsg(t, txn)
	if !v.Allowed || v.Reason != task.ReasonNone || v.Ratio != 100 {
		t.Fatalf("unexpected verdict at exact ratio: %+v", v)
	}
}

func TestRatioOverLimitRejected(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-ratio-over")
	txn := mustTxn(t, g, lease)
	res := addFrame(t, txn, 1024, 102401, true)
	if res.Accepted || res.Reason != task.ReasonRatio {
		t.Fatalf("over-ratio fragment not rejected as ratio: %+v", res)
	}
	v := finishMsg(t, txn)
	if v.Allowed || v.Reason != task.ReasonRatio {
		t.Fatalf("over-ratio message not rejected as ratio: %+v", v)
	}
}

func TestDecompressedAtLimitAllowed(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-size-edge")
	txn := mustTxn(t, g, lease)
	res := addFrame(t, txn, 20480, testMiB, true)
	if !res.Accepted {
		t.Fatalf("message at 1 MiB rejected: %+v", res)
	}
	v := finishMsg(t, txn)
	if !v.Allowed || v.DecompressedBytes != testMiB {
		t.Fatalf("unexpected verdict at 1 MiB: %+v", v)
	}
}

func TestDecompressedOverLimitRejected(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-size-over")
	txn := mustTxn(t, g, lease)
	res := addFrame(t, txn, 20480, testMiB+1, true)
	if res.Accepted || res.Reason != task.ReasonDecompressed {
		t.Fatalf("over-size fragment not rejected as decompressed: %+v", res)
	}
	v := finishMsg(t, txn)
	if v.Allowed || v.Reason != task.ReasonDecompressed {
		t.Fatalf("over-size message not rejected as decompressed: %+v", v)
	}
}

func TestFragmentCountAtLimitAllowed(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-frag-edge")
	txn := mustTxn(t, g, lease)
	var last task.FragmentResult
	for i := 0; i < 64; i++ {
		last = addFrame(t, txn, 16, 32, i == 63)
		if !last.Accepted {
			t.Fatalf("fragment %d rejected below limit: %+v", i+1, last)
		}
	}
	if last.Fragments != 64 {
		t.Fatalf("fragment count = %d, want 64", last.Fragments)
	}
	v := finishMsg(t, txn)
	if !v.Allowed || v.Fragments != 64 {
		t.Fatalf("unexpected verdict at 64 fragments: %+v", v)
	}
}

func TestFragmentCountOverLimitRejected(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-frag-over")
	txn := mustTxn(t, g, lease)
	for i := 0; i < 64; i++ {
		if res := addFrame(t, txn, 16, 32, false); !res.Accepted {
			t.Fatalf("fragment %d rejected before limit: %+v", i+1, res)
		}
	}
	res := addFrame(t, txn, 16, 32, true)
	if res.Accepted || res.Reason != task.ReasonFragments {
		t.Fatalf("65th fragment not rejected as fragments: %+v", res)
	}
	v := finishMsg(t, txn)
	if v.Allowed || v.Reason != task.ReasonFragments {
		t.Fatalf("65-fragment message not rejected as fragments: %+v", v)
	}
}

func TestZeroCompressedPayloadRejected(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-zero")
	txn := mustTxn(t, g, lease)
	res := addFrame(t, txn, 0, 10, true)
	if res.Accepted || res.Reason != task.ReasonMalformed {
		t.Fatalf("zero compressed payload not rejected as malformed: %+v", res)
	}
	v := finishMsg(t, txn)
	if v.Allowed || v.Reason != task.ReasonMalformed {
		t.Fatalf("zero compressed message not rejected as malformed: %+v", v)
	}
}

func TestNegativeMeasurementsRejected(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-negative")
	cases := []task.FragmentFrame{
		{Compressed: -1, Decompressed: 10, Final: true},
		{Compressed: 10, Decompressed: -1, Final: true},
		{Compressed: -5, Decompressed: -5, Final: true},
	}
	for i, frame := range cases {
		txn := mustTxn(t, g, lease)
		res, err := txn.AddFragment(frame)
		if err != nil {
			t.Fatalf("case %d returned error: %v", i, err)
		}
		if res.Accepted || res.Reason != task.ReasonMalformed {
			t.Fatalf("case %d not rejected as malformed: %+v", i, res)
		}
		if err := txn.Abort(); err != nil {
			t.Fatalf("case %d abort: %v", i, err)
		}
	}
}

func TestCumulativeRatioBombRejectedMidMessage(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-cumulative")
	txn := mustTxn(t, g, lease)
	first := addFrame(t, txn, 1024, 102400, false)
	if !first.Accepted {
		t.Fatalf("first fragment at exact ratio rejected: %+v", first)
	}
	res, err := txn.AddFragment(task.FragmentFrame{Compressed: 1, Decompressed: 101, Final: true})
	if err != nil {
		t.Fatalf("second fragment returned error: %v", err)
	}
	if res.Accepted || res.Reason != task.ReasonRatio {
		t.Fatalf("cumulative over-ratio fragment not rejected: %+v", res)
	}
	v := finishMsg(t, txn)
	if v.Allowed || v.Reason != task.ReasonRatio {
		t.Fatalf("cumulative bomb not rejected: %+v", v)
	}
	if err := txn.Abort(); err != nil {
		t.Fatalf("abort poisoned message: %v", err)
	}
	next := mustTxn(t, g, lease)
	if got := addFrame(t, next, 100, 200, true); !got.Accepted {
		t.Fatalf("connection unusable after bomb: %+v", got)
	}
	if got := finishMsg(t, next); !got.Allowed {
		t.Fatalf("clean message denied after bomb: %+v", got)
	}
}

func TestBombRejectionRateAllPatterns(t *testing.T) {
	g := newTestGate(t)
	patterns := []struct {
		name   string
		frames []task.FragmentFrame
	}{
		{"zero-compressed", []task.FragmentFrame{{Compressed: 0, Decompressed: 1, Final: true}}},
		{"high-ratio", []task.FragmentFrame{{Compressed: 1, Decompressed: testMiB, Final: true}}},
		{"stair-step", []task.FragmentFrame{{Compressed: 1024, Decompressed: 102400, Final: false}, {Compressed: 1, Decompressed: 101, Final: true}}},
		{"deep-ratio", []task.FragmentFrame{{Compressed: 512, Decompressed: testMiB, Final: true}}},
		{"fragment-fanout", func() []task.FragmentFrame {
			frames := make([]task.FragmentFrame, 70)
			for i := range frames {
				frames[i] = task.FragmentFrame{Compressed: 1, Decompressed: 1024}
			}
			frames[len(frames)-1].Final = true
			return frames
		}()},
	}
	rejected := 0
	for i, p := range patterns {
		lease := mustLease(t, g, fmt.Sprintf("bomb-%d", i))
		txn := mustTxn(t, g, lease)
		denied := false
		for _, frame := range p.frames {
			res, err := txn.AddFragment(frame)
			if err != nil {
				t.Fatalf("%s: add fragment: %v", p.name, err)
			}
			if !res.Accepted {
				denied = true
				break
			}
		}
		v, err := txn.Finish()
		if err != nil {
			t.Fatalf("%s: finish: %v", p.name, err)
		}
		if !v.Allowed {
			denied = true
		}
		if denied {
			rejected++
		} else {
			t.Errorf("%s: bomb pattern was admitted", p.name)
		}
	}
	if rejected != len(patterns) {
		t.Fatalf("rejected %d of %d bomb patterns, want all", rejected, len(patterns))
	}
	if rate := float64(rejected) / float64(len(patterns)); rate != 1.0 {
		t.Fatalf("bomb rejection rate = %v, want 1.0", rate)
	}
}

func TestFragmentAfterFinalRejected(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-after-final")
	txn := mustTxn(t, g, lease)
	if res := addFrame(t, txn, 100, 200, true); !res.Accepted {
		t.Fatalf("final fragment rejected: %+v", res)
	}
	res, err := txn.AddFragment(task.FragmentFrame{Compressed: 100, Decompressed: 200, Final: false})
	if err != nil {
		t.Fatalf("fragment after final returned error: %v", err)
	}
	if res.Accepted || res.Reason != task.ReasonClosed {
		t.Fatalf("fragment after final not rejected as closed: %+v", res)
	}
	if v := finishMsg(t, txn); !v.Allowed {
		t.Fatalf("message that ended on final was denied: %+v", v)
	}
}

func TestFinishTwiceRejected(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-double-finish")
	txn := mustTxn(t, g, lease)
	addFrame(t, txn, 100, 200, true)
	if v := finishMsg(t, txn); !v.Allowed {
		t.Fatalf("first finish denied: %+v", v)
	}
	v, err := txn.Finish()
	if err == nil {
		t.Fatalf("second finish returned no error and verdict %+v", v)
	}
	if got := errorCode(err); got != task.CodeMessageClosed {
		t.Fatalf("second finish code = %q, want %q", got, task.CodeMessageClosed)
	}
}

func TestReleaseStaleLeaseRejected(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-double-release")
	if err := g.ReleaseConnection(lease); err != nil {
		t.Fatalf("first release: %v", err)
	}
	err := g.ReleaseConnection(lease)
	if err == nil {
		t.Fatal("second release returned no error")
	}
	if got := errorCode(err); got != task.CodeLeaseStale {
		t.Fatalf("second release code = %q, want %q", got, task.CodeLeaseStale)
	}
	if g.ActiveConnections() != 0 {
		t.Fatalf("active after double release = %d, want 0", g.ActiveConnections())
	}
	if g.Stats().Released != 1 {
		t.Fatalf("released counter = %d, want 1", g.Stats().Released)
	}
}

func TestConcurrent128MessagesLinearized(t *testing.T) {
	g := newTestGate(t)
	type outcome struct {
		err error
	}
	outcomes := make(chan outcome, 128)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 128; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			lease, err := g.AdmitConnection(fmt.Sprintf("c-%03d", i))
			if err != nil {
				outcomes <- outcome{err: err}
				return
			}
			txn, err := g.BeginMessage(lease, 1024)
			if err != nil {
				outcomes <- outcome{err: err}
				return
			}
			if _, err := txn.AddFragment(task.FragmentFrame{Compressed: 1024, Decompressed: 2048, Final: true}); err != nil {
				outcomes <- outcome{err: err}
				return
			}
			v, err := txn.Finish()
			if err != nil {
				outcomes <- outcome{err: err}
				return
			}
			if !v.Allowed {
				outcomes <- outcome{err: fmt.Errorf("message denied: %s", v.Reason)}
				return
			}
			outcomes <- outcome{}
		}(i)
	}
	close(start)
	wg.Wait()
	close(outcomes)
	allowed := 0
	for o := range outcomes {
		if o.err != nil {
			t.Errorf("concurrent message failed: %v", o.err)
			continue
		}
		allowed++
	}
	if allowed != 128 {
		t.Fatalf("allowed messages = %d, want 128", allowed)
	}
	if g.ActiveConnections() != 128 {
		t.Fatalf("active connections = %d, want 128", g.ActiveConnections())
	}
	if g.Stats().MessagesAllowed != 128 {
		t.Fatalf("messages allowed counter = %d, want 128", g.Stats().MessagesAllowed)
	}
}

func TestConcurrentSameConnectionSingleActiveTxn(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-busy")
	type beginOutcome struct {
		txn *task.MessageTxn
		err error
	}
	outcomes := make(chan beginOutcome, 128)
	txns := make(chan *task.MessageTxn, 128)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 128; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			txn, err := g.BeginMessage(lease, 0)
			outcomes <- beginOutcome{txn: txn, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)
	success, busy, other := 0, 0, 0
	for o := range outcomes {
		switch {
		case o.err == nil:
			success++
			if o.txn != nil {
				txns <- o.txn
			}
		case errorCode(o.err) == task.CodeMessageBusy:
			busy++
		default:
			other++
			t.Errorf("unexpected begin error: %v", o.err)
		}
	}
	close(txns)
	for txn := range txns {
		if err := txn.Abort(); err != nil {
			t.Errorf("abort successful transaction: %v", err)
		}
	}
	if success != 1 || busy != 127 || other != 0 {
		t.Fatalf("begin outcomes success=%d busy=%d other=%d, want 1/127/0", success, busy, other)
	}
}

func TestConnectionQuota4096(t *testing.T) {
	g := newTestGate(t)
	leases := make([]*task.ConnectionLease, 0, 4096)
	for i := 0; i < 4096; i++ {
		lease, err := g.AdmitConnection(fmt.Sprintf("q-%04d", i))
		if err != nil {
			t.Fatalf("admit %d: %v", i, err)
		}
		leases = append(leases, lease)
	}
	if g.ActiveConnections() != 4096 {
		t.Fatalf("active connections = %d, want 4096", g.ActiveConnections())
	}
	if _, err := g.AdmitConnection("q-over"); err == nil || errorCode(err) != task.CodeQuotaExceeded {
		t.Fatalf("admission beyond quota error = %v, want quota code", err)
	}
	if err := g.ReleaseConnection(leases[0]); err != nil {
		t.Fatalf("release first lease: %v", err)
	}
	if _, err := g.AdmitConnection("q-reuse"); err != nil {
		t.Fatalf("admit after slot reuse: %v", err)
	}
	if g.ActiveConnections() != 4096 {
		t.Fatalf("active after slot reuse = %d, want 4096", g.ActiveConnections())
	}
}

func TestConcurrentReleaseAtomic(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-release-race")
	type outcome struct {
		err error
	}
	outcomes := make(chan outcome, 32)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			outcomes <- outcome{err: g.ReleaseConnection(lease)}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)
	success, stale := 0, 0
	for o := range outcomes {
		switch {
		case o.err == nil:
			success++
		case errorCode(o.err) == task.CodeLeaseStale:
			stale++
		default:
			t.Errorf("unexpected release error: %v", o.err)
		}
	}
	if success != 1 || stale != 31 {
		t.Fatalf("release outcomes success=%d stale=%d, want 1/31", success, stale)
	}
	if g.ActiveConnections() != 0 {
		t.Fatalf("active after concurrent release = %d, want 0", g.ActiveConnections())
	}
	if g.Stats().Released != 1 {
		t.Fatalf("released counter = %d, want 1", g.Stats().Released)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	g := newTestGate(t)
	lease1 := mustLease(t, g, "snap-1")
	lease2 := mustLease(t, g, "snap-2")
	mustLease(t, g, "snap-3")

	txn1 := mustTxn(t, g, lease1)
	addFrame(t, txn1, 1024, 2048, true)
	if v := finishMsg(t, txn1); !v.Allowed {
		t.Fatalf("first message denied: %+v", v)
	}
	txn2 := mustTxn(t, g, lease2)
	addFrame(t, txn2, 2048, 4096, false)

	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.ActiveConnections != 3 || snap.IssuedLeases != 3 || snap.InflightMessages != 1 {
		t.Fatalf("unexpected snapshot header: %+v", snap)
	}
	if len(snap.Connections) != 3 {
		t.Fatalf("snapshot connections = %d, want 3", len(snap.Connections))
	}
	if snap.Checksum == 0 {
		t.Fatal("snapshot checksum is zero")
	}

	g2 := newTestGate(t)
	if err := g2.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if g2.ActiveConnections() != 3 || g2.IssuedLeases() != 3 {
		t.Fatalf("restored header active=%d issued=%d, want 3/3", g2.ActiveConnections(), g2.IssuedLeases())
	}
	if g2.Stats().MessagesAllowed != 1 || g2.Stats().InflightMessages != 1 {
		t.Fatalf("restored stats allowed=%d inflight=%d, want 1/1", g2.Stats().MessagesAllowed, g2.Stats().InflightMessages)
	}
	if err := txn2.Abort(); err != nil {
		t.Fatalf("abort in-flight transaction: %v", err)
	}
}

func TestRestoreFailureAtomicRollback(t *testing.T) {
	g := newTestGate(t)
	lease1 := mustLease(t, g, "rollback-1")
	mustLease(t, g, "rollback-2")
	txn := mustTxn(t, g, lease1)
	addFrame(t, txn, 1024, 2048, true)
	if v := finishMsg(t, txn); !v.Allowed {
		t.Fatalf("message denied: %+v", v)
	}

	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	snap.Generation += 50
	if err := g.Restore(snap); err == nil {
		t.Fatal("restore of future generation returned no error")
	} else if got := errorCode(err); got != task.CodeCorruptSnapshot {
		t.Fatalf("restore error code = %q, want %q", got, task.CodeCorruptSnapshot)
	}
	if g.ActiveConnections() != 2 || g.IssuedLeases() != 2 {
		t.Fatalf("state changed after failed restore: active=%d issued=%d", g.ActiveConnections(), g.IssuedLeases())
	}
	if g.Stats().MessagesAllowed != 1 || g.Stats().BytesCompressed != 1024 || g.Stats().BytesDecompressed != 2048 {
		t.Fatalf("counters changed after failed restore: %+v", g.Stats())
	}
	mustLease(t, g, "rollback-3")
	if g.ActiveConnections() != 3 {
		t.Fatalf("active after recovery = %d, want 3", g.ActiveConnections())
	}
}

func TestRestoreRejectsCorruptSnapshot(t *testing.T) {
	cases := []struct {
		name string
		snap task.GateSnapshot
	}{
		{"negative-active", task.GateSnapshot{ActiveConnections: -1}},
		{"issued-below-active", task.GateSnapshot{ActiveConnections: 2, IssuedLeases: 1}},
		{"empty-connection-id", task.GateSnapshot{ActiveConnections: 1, IssuedLeases: 1, Connections: []task.ConnectionState{{ID: ""}}}},
		{"duplicate-connection-id", task.GateSnapshot{ActiveConnections: 2, IssuedLeases: 2, Connections: []task.ConnectionState{{ID: "dup"}, {ID: "dup"}}}},
		{"window-bits-out-of-range", task.GateSnapshot{WindowBits: 99}},
	}
	for _, tc := range cases {
		g := newTestGate(t)
		err := g.Restore(tc.snap)
		if err == nil {
			t.Fatalf("%s: corrupt snapshot accepted", tc.name)
		}
		if got := errorCode(err); got != task.CodeCorruptSnapshot {
			t.Fatalf("%s: error code = %q, want %q", tc.name, got, task.CodeCorruptSnapshot)
		}
		if g.ActiveConnections() != 0 {
			t.Fatalf("%s: partial state installed, active=%d", tc.name, g.ActiveConnections())
		}
	}
}

func TestSnapshotMidMessagePreservesAccounting(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "snap-inflight")
	txn := mustTxn(t, g, lease)
	for i := 0; i < 3; i++ {
		if res := addFrame(t, txn, 1024, 2048, false); !res.Accepted {
			t.Fatalf("fragment %d rejected: %+v", i, res)
		}
	}
	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.InflightMessages != 1 {
		t.Fatalf("snapshot inflight = %d, want 1", snap.InflightMessages)
	}
	if len(snap.Connections) != 1 || !snap.Connections[0].Inflight {
		t.Fatalf("snapshot did not record in-flight connection: %+v", snap.Connections)
	}
	if snap.Connections[0].CompressedBytes != 3072 || snap.Connections[0].DecompressedBytes != 6144 {
		t.Fatalf("snapshot fragment accounting = %+v", snap.Connections[0])
	}
	g2 := newTestGate(t)
	if err := g2.Restore(snap); err != nil {
		t.Fatalf("restore mid-message snapshot: %v", err)
	}
	stats := g2.Stats()
	if stats.InflightMessages != 1 || stats.BytesCompressed != 3072 || stats.BytesDecompressed != 6144 {
		t.Fatalf("restored accounting = %+v", stats)
	}
	if v := finishMsg(t, txn); !v.Allowed || v.Fragments != 3 {
		t.Fatalf("original message failed after snapshot: %+v", v)
	}
}

func TestRestorePreservesConnectionQuotaUsage(t *testing.T) {
	cfg := task.DefaultGateConfig()
	cfg.ConnectionLimit = 8
	g := newTestGateWith(t, cfg)
	for i := 0; i < 7; i++ {
		mustLease(t, g, fmt.Sprintf("quota-%d", i))
	}
	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	g2 := newTestGateWith(t, cfg)
	if err := g2.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if g2.ActiveConnections() != 7 {
		t.Fatalf("restored active = %d, want 7", g2.ActiveConnections())
	}
	mustLease(t, g2, "quota-7")
	if _, err := g2.AdmitConnection("quota-8"); err == nil || errorCode(err) != task.CodeQuotaExceeded {
		t.Fatalf("restored quota not enforced: %v", err)
	}
}

func TestWindowBitsBounds(t *testing.T) {
	for _, bits := range []int{8, 16, 0, -1} {
		cfg := task.DefaultGateConfig()
		cfg.WindowBits = bits
		_, err := task.NewDeflateBombGate(cfg)
		if err == nil {
			t.Fatalf("window bits %d accepted", bits)
		}
		if got := errorCode(err); got != task.CodeInvalidConfig {
			t.Fatalf("window bits %d error code = %q, want %q", bits, got, task.CodeInvalidConfig)
		}
	}
	for bits := 9; bits <= 15; bits++ {
		cfg := task.DefaultGateConfig()
		cfg.WindowBits = bits
		g := newTestGateWith(t, cfg)
		if got := g.Limits().WindowBits; got != bits {
			t.Fatalf("limits window bits = %d, want %d", got, bits)
		}
	}
}

func TestResetContextInvalidatesOldGeneration(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-reset")
	gen := lease.Generation
	next, err := g.ResetContext(lease)
	if err != nil {
		t.Fatalf("reset context: %v", err)
	}
	if next == nil || next.Generation != gen+1 {
		t.Fatalf("reset lease = %+v, want generation %d", next, gen+1)
	}
	if _, err := g.BeginMessage(lease, 0); err == nil || errorCode(err) != task.CodeLeaseStale {
		t.Fatalf("old generation accepted: %v", err)
	}
	txn := mustTxn(t, g, next)
	if res := addFrame(t, txn, 100, 200, true); !res.Accepted {
		t.Fatalf("message on new generation rejected: %+v", res)
	}
	if v := finishMsg(t, txn); !v.Allowed {
		t.Fatalf("message on new generation denied: %+v", v)
	}
	if g.Stats().ContextResets != 1 {
		t.Fatalf("context resets = %d, want 1", g.Stats().ContextResets)
	}
}

func TestAdmissionP99Under5ms(t *testing.T) {
	g := newTestGate(t)
	lease := mustLease(t, g, "conn-latency")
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
}
