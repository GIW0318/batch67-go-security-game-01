package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-vuln-04"
)

func baseGateConfig() impl.GateConfig {
	return impl.GateConfig{
		MaxSlots:            4,
		HeaderDeadlineMs:    5000,
		MinProgressBytes:    100,
		MaxHeaderBytes:      8192,
		MaxPerSourcePending: 2,
		MaxWaiting:          4,
		MaxTrustedHops:      2,
	}
}

func newTestGate(t *testing.T, cfg impl.GateConfig) *impl.SlowHeaderRequestGate {
	t.Helper()
	gate, err := impl.NewSlowHeaderRequestGate(cfg)
	if err != nil {
		t.Fatalf("NewSlowHeaderRequestGate: %v", err)
	}
	if gate == nil {
		t.Fatal("NewSlowHeaderRequestGate returned nil")
	}
	return gate
}

func mustAccept(t *testing.T, gate *impl.SlowHeaderRequestGate, connID, remote string, tick int64) impl.Admission {
	t.Helper()
	admission, err := gate.Accept(impl.ConnRequest{ConnID: connID, RemoteAddr: remote}, tick)
	if err != nil {
		t.Fatalf("Accept(%s): %v", connID, err)
	}
	return admission
}

func TestConfigValidationRejectsZeroDeadline(t *testing.T) {
	if _, err := impl.NewSlowHeaderRequestGate(baseGateConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := baseGateConfig()
	bad.HeaderDeadlineMs = 0
	if _, err := impl.NewSlowHeaderRequestGate(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero deadline config error = %v, want ErrInvalidConfig", err)
	}
}

func TestAcceptEntersAssemblingState(t *testing.T) {
	gate := newTestGate(t, baseGateConfig())
	admission := mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	if admission.State != impl.StateAssembling {
		t.Fatalf("admission state = %q, want %q", admission.State, impl.StateAssembling)
	}
	if admission.Source != "10.0.0.1" {
		t.Fatalf("admission source = %q, want 10.0.0.1", admission.Source)
	}
	stats := gate.Stats()
	if stats.Accepted != 1 || stats.ActiveSlots != 1 || stats.Pending != 1 {
		t.Fatalf("stats after accept = %+v", stats)
	}
}

func TestDuplicateConnectionIdentifierRefused(t *testing.T) {
	gate := newTestGate(t, baseGateConfig())
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	_, err := gate.Accept(impl.ConnRequest{ConnID: "c1", RemoteAddr: "10.0.0.2:6666"}, 120)
	if !errors.Is(err, impl.ErrDuplicateConn) {
		t.Fatalf("duplicate accept error = %v, want ErrDuplicateConn", err)
	}
	if stats := gate.Stats(); stats.Accepted != 1 {
		t.Fatalf("duplicate accept changed accepted count: %+v", stats)
	}
}

func TestPerSourcePendingQuotaParksConnection(t *testing.T) {
	cfg := baseGateConfig()
	cfg.MaxPerSourcePending = 2
	gate := newTestGate(t, cfg)
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	mustAccept(t, gate, "c2", "10.0.0.1:5556", 110)
	admission := mustAccept(t, gate, "c3", "10.0.0.1:5557", 120)
	if admission.State != impl.StateWaiting {
		t.Fatalf("third admission state = %q, want %q", admission.State, impl.StateWaiting)
	}
	queue := gate.WaitingQueue()
	if len(queue) != 1 || queue[0].ConnID != "c3" {
		t.Fatalf("waiting queue = %+v", queue)
	}
	if status, ok := gate.Inspect("c3"); !ok || status.State != impl.StateWaiting {
		t.Fatalf("inspect c3 = %+v, ok=%v", status, ok)
	}
}

func TestWaitingSequenceBudgetRefusesExtraConnection(t *testing.T) {
	cfg := baseGateConfig()
	cfg.MaxSlots = 1
	cfg.MaxPerSourcePending = 1
	cfg.MaxWaiting = 1
	gate := newTestGate(t, cfg)
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	mustAccept(t, gate, "c2", "10.0.0.2:5555", 110)
	admission, err := gate.Accept(impl.ConnRequest{ConnID: "c3", RemoteAddr: "10.0.0.3:5555"}, 120)
	if !errors.Is(err, impl.ErrWaitingFull) {
		t.Fatalf("overflow accept error = %v, want ErrWaitingFull", err)
	}
	if admission.State != impl.StateRejected {
		t.Fatalf("overflow admission state = %q, want %q", admission.State, impl.StateRejected)
	}
	if stats := gate.Stats(); stats.CapacityRejected != 1 {
		t.Fatalf("capacity rejected = %d, want 1", stats.CapacityRejected)
	}
}

func TestSlowHeaderRejectedAtDeadline(t *testing.T) {
	gate := newTestGate(t, baseGateConfig())
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	status, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "c1", TickMs: 100, Bytes: 10})
	if err != nil {
		t.Fatalf("ReceiveHeaders: %v", err)
	}
	if status.State != impl.StateAssembling {
		t.Fatalf("status state = %q, want assembling", status.State)
	}
	findings, err := gate.Evaluate(5100)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if len(findings) != 1 || findings[0].ConnID != "c1" || findings[0].Reason != "slow_header" {
		t.Fatalf("findings = %+v", findings)
	}
	if stats := gate.Stats(); stats.SlowRejected != 1 || stats.ActiveSlots != 0 || stats.Pending != 0 {
		t.Fatalf("stats after slow reject = %+v", stats)
	}
	rejections := gate.Rejections()
	if len(rejections) != 1 || rejections[0].Notice == "" {
		t.Fatalf("rejections = %+v", rejections)
	}
}

func TestHeaderProgressAboveThresholdNotSlow(t *testing.T) {
	gate := newTestGate(t, baseGateConfig())
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "c1", TickMs: 100, Bytes: 150}); err != nil {
		t.Fatalf("ReceiveHeaders: %v", err)
	}
	findings, err := gate.Evaluate(5100)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("progressing connection judged slow: %+v", findings)
	}
	if status, _ := gate.Inspect("c1"); status.State != impl.StateAssembling {
		t.Fatalf("state = %q, want assembling", status.State)
	}
}

func TestCompletedHeaderMovesToApplication(t *testing.T) {
	gate := newTestGate(t, baseGateConfig())
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	status, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "c1", TickMs: 100, Bytes: 200, RequestLineDone: true, HeaderDone: true})
	if err != nil {
		t.Fatalf("ReceiveHeaders: %v", err)
	}
	if status.State != impl.StateApplication || !status.HeaderDone {
		t.Fatalf("status = %+v, want application with completed header", status)
	}
	stats := gate.Stats()
	if stats.Pending != 0 || stats.ActiveSlots != 1 || stats.HeaderCompleted != 1 {
		t.Fatalf("stats after header completion = %+v", stats)
	}
}

func TestOversizeHeaderRejected(t *testing.T) {
	gate := newTestGate(t, baseGateConfig())
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	status, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "c1", TickMs: 100, Bytes: 9000})
	if err != nil {
		t.Fatalf("ReceiveHeaders: %v", err)
	}
	if status.State != impl.StateRejected || status.Reason != "header_bytes" {
		t.Fatalf("status = %+v, want rejected by header_bytes", status)
	}
	stats := gate.Stats()
	if stats.OversizeRejected != 1 || stats.ActiveSlots != 0 || stats.Pending != 0 {
		t.Fatalf("stats after oversize = %+v", stats)
	}
	if len(gate.Rejections()) != 1 {
		t.Fatalf("rejections = %d, want 1", len(gate.Rejections()))
	}
}

func TestCloseReleasesSlotOnlyOnce(t *testing.T) {
	gate := newTestGate(t, baseGateConfig())
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "c1", TickMs: 100, Bytes: 30}); err != nil {
		t.Fatalf("ReceiveHeaders: %v", err)
	}
	if err := gate.Close("c1", 200); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	stats := gate.Stats()
	if stats.ActiveSlots != 0 || stats.Pending != 0 || stats.Closed != 1 {
		t.Fatalf("stats after close = %+v", stats)
	}
	if err := gate.Close("c1", 210); !errors.Is(err, impl.ErrAlreadyClosed) {
		t.Fatalf("second Close error = %v, want ErrAlreadyClosed", err)
	}
	if stats := gate.Stats(); stats.Closed != 1 || stats.ActiveSlots != 0 {
		t.Fatalf("duplicate close changed stats: %+v", stats)
	}
}

func TestEvaluateReturnsDeterministicOrder(t *testing.T) {
	gate := newTestGate(t, baseGateConfig())
	mustAccept(t, gate, "c2", "10.0.0.2:5555", 100)
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	for _, id := range []string{"c1", "c2"} {
		if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: id, TickMs: 100, Bytes: 1}); err != nil {
			t.Fatalf("ReceiveHeaders(%s): %v", id, err)
		}
	}
	findings, err := gate.Evaluate(5200)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if len(findings) != 2 || findings[0].ConnID != "c1" || findings[1].ConnID != "c2" {
		t.Fatalf("findings order = %+v, want c1 then c2", findings)
	}
}

func TestUntrustedChainUsesStrictQuota(t *testing.T) {
	cfg := baseGateConfig()
	cfg.MaxTrustedHops = 1
	gate := newTestGate(t, cfg)
	req := impl.ConnRequest{ConnID: "c1", RemoteAddr: "10.0.0.9:443", ForwardedFor: []string{"203.0.113.7", "10.0.0.8"}}
	resolution, err := gate.ResolveSource(req)
	if err != nil {
		t.Fatalf("ResolveSource: %v", err)
	}
	if resolution.Trusted || !resolution.StrictQuota || resolution.Source != "10.0.0.9" {
		t.Fatalf("resolution = %+v, want untrusted strict remote source", resolution)
	}
	untrusted := []string{"203.0.113.7", "10.0.0.8"}
	first, err := gate.Accept(impl.ConnRequest{ConnID: "c1", RemoteAddr: "10.0.0.9:443", ForwardedFor: untrusted}, 100)
	if err != nil {
		t.Fatalf("Accept c1: %v", err)
	}
	if first.State != impl.StateAssembling || !first.StrictQuota {
		t.Fatalf("first strict admission = %+v", first)
	}
	second, err := gate.Accept(impl.ConnRequest{ConnID: "c2", RemoteAddr: "10.0.0.9:444", ForwardedFor: untrusted}, 110)
	if err != nil {
		t.Fatalf("Accept c2: %v", err)
	}
	if second.State != impl.StateWaiting {
		t.Fatalf("second strict source state = %q, want waiting", second.State)
	}
}

func TestTrustedChainResolvesClientSource(t *testing.T) {
	cfg := baseGateConfig()
	cfg.MaxTrustedHops = 2
	gate := newTestGate(t, cfg)
	req := impl.ConnRequest{ConnID: "c1", RemoteAddr: "10.0.0.9:443", ForwardedFor: []string{"203.0.113.7", "10.0.0.9"}}
	resolution, err := gate.ResolveSource(req)
	if err != nil {
		t.Fatalf("ResolveSource: %v", err)
	}
	if !resolution.Trusted || resolution.Source != "203.0.113.7" {
		t.Fatalf("resolution = %+v, want trusted client source", resolution)
	}
	chain := []string{"203.0.113.7", "10.0.0.9"}
	admission, err := gate.Accept(impl.ConnRequest{ConnID: "c1", RemoteAddr: "10.0.0.9:443", ForwardedFor: chain}, 100)
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	if admission.Source != "203.0.113.7" {
		t.Fatalf("admission source = %q", admission.Source)
	}
	if admission, err := gate.Accept(impl.ConnRequest{ConnID: "c2", RemoteAddr: "10.0.0.9:443", ForwardedFor: chain}, 110); err != nil || admission.State != impl.StateAssembling {
		t.Fatalf("same trusted source second admission = %+v, err=%v", admission, err)
	}
}

func TestWaitingConnectionPromotedAfterSlotFrees(t *testing.T) {
	cfg := baseGateConfig()
	cfg.MaxSlots = 1
	cfg.MaxPerSourcePending = 2
	gate := newTestGate(t, cfg)
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	mustAccept(t, gate, "c2", "10.0.0.2:5555", 110)
	if err := gate.Close("c1", 200); err != nil {
		t.Fatalf("Close: %v", err)
	}
	promoted, err := gate.ProcessWaiting(210)
	if err != nil {
		t.Fatalf("ProcessWaiting: %v", err)
	}
	if len(promoted) != 1 || promoted[0].ConnID != "c2" {
		t.Fatalf("promoted = %+v", promoted)
	}
	if status, _ := gate.Inspect("c2"); status.State != impl.StateAssembling {
		t.Fatalf("c2 state = %q, want assembling", status.State)
	}
	if stats := gate.Stats(); stats.ActiveSlots != 1 || stats.Pending != 1 || stats.Waiting != 0 {
		t.Fatalf("stats after promotion = %+v", stats)
	}
}

func TestSnapshotRestoreDropsUnfinishedConnections(t *testing.T) {
	gate := newTestGate(t, baseGateConfig())
	mustAccept(t, gate, "c1", "10.0.0.1:5555", 100)
	if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "c1", TickMs: 100, Bytes: 40}); err != nil {
		t.Fatalf("ReceiveHeaders: %v", err)
	}
	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	mustAccept(t, gate, "c2", "10.0.0.2:5555", 120)
	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	stats := gate.Stats()
	if stats.ActiveSlots != 0 || stats.Pending != 0 || stats.Accepted != 1 {
		t.Fatalf("stats after restore = %+v", stats)
	}
	if _, ok := gate.Inspect("c1"); ok {
		t.Fatal("unfinished connection survived restore")
	}
	mustAccept(t, gate, "c3", "10.0.0.3:5555", 200)
	if stats := gate.Stats(); stats.ActiveSlots != 1 {
		t.Fatalf("gate unusable after restore: %+v", stats)
	}
	if err := gate.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty restore error = %v, want ErrBadSnapshot", err)
	}
}
