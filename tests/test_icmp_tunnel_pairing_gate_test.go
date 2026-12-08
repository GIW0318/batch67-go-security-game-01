package task

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-vuln-10"
)

func baseTunnelConfig() impl.TunnelConfig {
	return impl.TunnelConfig{
		WindowSeconds:       60,
		EntropyLimit:        7,
		PairRatioLimit:      0.5,
		LengthSpreadLimit:   64,
		MinSamples:          4,
		StandardProbeMaxLen: 128,
		RateLimitPerWindow:  8,
		RateLimitSeconds:    30,
		MaxFlows:            16,
		MaxSamplesPerFlow:   64,
	}
}

func newTunnelGate(cfg impl.TunnelConfig) *impl.IcmpTunnelPairingGate {
	return impl.NewIcmpTunnelPairingGate(cfg)
}

func icmpRequest(seq uint16, payloadLen int, entropy float64, at int64) impl.IcmpPacket {
	return impl.IcmpPacket{
		Src:        "10.0.0.5",
		Dst:        "10.0.0.9",
		Identifier: 7,
		Sequence:   seq,
		PayloadLen: payloadLen,
		Entropy:    entropy,
		At:         at,
	}
}

func icmpReply(seq uint16, payloadLen int, entropy float64, at int64) impl.IcmpPacket {
	pkt := icmpRequest(seq, payloadLen, entropy, at)
	pkt.Reply = true
	return pkt
}

func mustObserveIcmp(t *testing.T, g *impl.IcmpTunnelPairingGate, pkt impl.IcmpPacket) impl.FlowVerdict {
	t.Helper()
	g.SetNow(pkt.At)
	verdict, err := g.Observe(pkt)
	if err != nil {
		t.Fatalf("Observe(%+v) failed: %v", pkt, err)
	}
	return verdict
}

func mustFlow(t *testing.T, g *impl.IcmpTunnelPairingGate) impl.FlowState {
	t.Helper()
	flow, ok := g.Flow("10.0.0.5", "10.0.0.9")
	if !ok {
		t.Fatal("Flow not found")
	}
	return flow
}

func pairedCycles(t *testing.T, g *impl.IcmpTunnelPairingGate, cycles int, payloadLen int, entropy float64, at int64) {
	t.Helper()
	for i := 0; i < cycles; i++ {
		seq := uint16(i + 1)
		mustObserveIcmp(t, g, icmpRequest(seq, payloadLen, entropy, at))
		mustObserveIcmp(t, g, icmpReply(seq, payloadLen, entropy, at+1))
	}
}

func singleRequests(t *testing.T, g *impl.IcmpTunnelPairingGate, count int, payloadLen int, entropy float64, at int64) {
	t.Helper()
	for i := 0; i < count; i++ {
		mustObserveIcmp(t, g, icmpRequest(uint16(i+1), payloadLen, entropy, at))
	}
}

func TestObservePacketValidation(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	bad := icmpRequest(1, 64, 3, 990)
	bad.Src = ""
	if _, err := g.Observe(bad); !errors.Is(err, impl.ErrInvalidPacket) {
		t.Fatalf("blank source error = %v, want ErrInvalidPacket", err)
	}
	if _, err := g.Observe(icmpRequest(1, 0, 3, 990)); !errors.Is(err, impl.ErrInvalidPacket) {
		t.Fatalf("zero payload error = %v, want ErrInvalidPacket", err)
	}
	if _, err := g.Observe(icmpRequest(1, 64, 9, 990)); !errors.Is(err, impl.ErrInvalidPacket) {
		t.Fatalf("entropy above eight error = %v, want ErrInvalidPacket", err)
	}
	if _, err := g.Observe(icmpRequest(1, 64, 3, 1200)); !errors.Is(err, impl.ErrFuturePacket) {
		t.Fatalf("future packet error = %v, want ErrFuturePacket", err)
	}
}

func TestRequestReplyPairing(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	mustObserveIcmp(t, g, icmpRequest(1, 64, 3, 1000))
	flow := mustFlow(t, g)
	if flow.Requests != 1 || flow.Paired != 0 || flow.Replies != 0 {
		t.Fatalf("flow before reply = %+v, want one pending request", flow)
	}
	mustObserveIcmp(t, g, icmpReply(1, 64, 3, 1001))
	flow = mustFlow(t, g)
	if flow.Requests != 1 || flow.Replies != 1 || flow.Paired != 1 {
		t.Fatalf("flow after reply = %+v, want one paired exchange", flow)
	}
	if flow.PairRatio != 1 {
		t.Fatalf("pair ratio = %v, want 1", flow.PairRatio)
	}
	if stats := g.Stats(); stats.Paired != 1 {
		t.Fatalf("stats paired = %d, want 1", stats.Paired)
	}
}

func TestReplyWithoutRequestCountsUnpaired(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	mustObserveIcmp(t, g, icmpReply(4, 64, 3, 1000))
	flow := mustFlow(t, g)
	if flow.Replies != 1 || flow.Paired != 0 || flow.Unpaired != 1 {
		t.Fatalf("flow = %+v, want one unpaired reply", flow)
	}
	if flow.PairRatio != 0 {
		t.Fatalf("pair ratio = %v, want 0", flow.PairRatio)
	}
}

func TestDuplicateReplyRejected(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	mustObserveIcmp(t, g, icmpRequest(9, 64, 3, 1000))
	mustObserveIcmp(t, g, icmpReply(9, 64, 3, 1001))
	g.SetNow(1002)
	if _, err := g.Observe(icmpReply(9, 64, 3, 1002)); !errors.Is(err, impl.ErrDuplicatePair) {
		t.Fatalf("duplicate reply error = %v, want ErrDuplicatePair", err)
	}
	flow := mustFlow(t, g)
	if flow.Paired != 1 {
		t.Fatalf("paired = %d, want 1", flow.Paired)
	}
	if stats := g.Stats(); stats.DuplicatePairs != 1 {
		t.Fatalf("duplicate pairs = %d, want 1", stats.DuplicatePairs)
	}
}

func TestHighEntropyAloneStaysBelowTunnel(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	pairedCycles(t, g, 6, 900, 7.5, 1000)
	flow := mustFlow(t, g)
	if flow.Entropy <= 7 {
		t.Fatalf("entropy = %v, want above the limit", flow.Entropy)
	}
	if flow.Stage != "trusted" {
		t.Fatalf("stage = %q, want trusted when the pairing ratio is healthy", flow.Stage)
	}
	if flow.LimitedUntil != 0 {
		t.Fatalf("limited until = %d, want no limit", flow.LimitedUntil)
	}
}

func TestHighEntropyLowPairingEntersTunnel(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	singleRequests(t, g, 6, 900, 7.5, 1000)
	flow := mustFlow(t, g)
	if flow.PairRatio >= 0.5 {
		t.Fatalf("pair ratio = %v, want below the lower limit", flow.PairRatio)
	}
	if flow.Entropy <= 7 || flow.MaxPayload-flow.MinPayload > 64 {
		t.Fatalf("entropy/spread = %v/%d, want high entropy and a concentrated length", flow.Entropy, flow.MaxPayload-flow.MinPayload)
	}
	if flow.Stage != "tunnel" {
		t.Fatalf("stage = %q, want tunnel", flow.Stage)
	}
	if flow.LimitedUntil != 1030 {
		t.Fatalf("limited until = %d, want 1030", flow.LimitedUntil)
	}
}

func TestLargeLowEntropyProbeIsNotTunnel(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	pairedCycles(t, g, 8, 1400, 2, 1000)
	flow := mustFlow(t, g)
	if flow.Entropy > 7 || flow.Stage == "tunnel" {
		t.Fatalf("flow entropy/stage = %v/%q, want a large probe with low entropy not treated as a tunnel", flow.Entropy, flow.Stage)
	}
	if flow.LimitedUntil != 0 {
		t.Fatalf("limited until = %d, want no limit", flow.LimitedUntil)
	}
}

func TestWideLengthSpreadBlocksTunnel(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	for i := 0; i < 6; i++ {
		payload := 100
		if i%2 == 1 {
			payload = 1200
		}
		mustObserveIcmp(t, g, icmpRequest(uint16(i+1), payload, 7.5, 1000))
	}
	flow := mustFlow(t, g)
	if flow.MaxPayload-flow.MinPayload <= 64 {
		t.Fatalf("length spread = %d, want above the limit", flow.MaxPayload-flow.MinPayload)
	}
	if flow.Stage != "trusted" {
		t.Fatalf("stage = %q, want trusted without a concentrated length distribution", flow.Stage)
	}
	if flow.LimitedUntil != 0 {
		t.Fatalf("limited until = %d, want no limit", flow.LimitedUntil)
	}
}

func TestLimitedFlowAllowsOnlyStandardProbe(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	singleRequests(t, g, 6, 900, 7.5, 1000)
	probe := mustObserveIcmp(t, g, icmpRequest(20, 100, 1, 1004))
	if !probe.Allowed || !probe.Limited {
		t.Fatalf("standard probe verdict = %+v, want allowed while limited", probe)
	}
	heavy := mustObserveIcmp(t, g, icmpRequest(21, 900, 7.5, 1005))
	if heavy.Allowed || heavy.Reason != "limit-payload" {
		t.Fatalf("oversized request verdict = %+v, want rejected by the payload rule", heavy)
	}
	flow := mustFlow(t, g)
	if flow.Rejected != 1 {
		t.Fatalf("rejected = %d, want 1", flow.Rejected)
	}
}

func TestLimitedFlowHonoursQuota(t *testing.T) {
	cfg := baseTunnelConfig()
	cfg.RateLimitPerWindow = 1
	g := newTunnelGate(cfg)
	g.SetNow(1000)
	singleRequests(t, g, 6, 900, 7.5, 1000)
	first := mustObserveIcmp(t, g, icmpRequest(30, 100, 1, 1004))
	if !first.Allowed {
		t.Fatalf("first probe verdict = %+v, want allowed", first)
	}
	second := mustObserveIcmp(t, g, icmpRequest(31, 100, 1, 1005))
	if second.Allowed || second.Reason != "limit-quota" {
		t.Fatalf("second probe verdict = %+v, want rejected by the quota", second)
	}
	if stats := g.Stats(); stats.Rejected != 1 {
		t.Fatalf("stats rejected = %d, want 1", stats.Rejected)
	}
}

func TestLimitExpiryKeepsSamples(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	singleRequests(t, g, 6, 900, 7.5, 1000)
	before := mustFlow(t, g)
	g.SetNow(1031)
	after := mustFlow(t, g)
	if after.Stage != "observe" || !after.AwaitingFresh {
		t.Fatalf("flow after expiry = %+v, want observe and waiting for fresh samples", after)
	}
	if after.Samples != before.Samples || after.Samples == 0 {
		t.Fatalf("samples after expiry = %d, want the %d retained samples", after.Samples, before.Samples)
	}
	if after.LimitedUntil != before.LimitedUntil {
		t.Fatalf("limited until after expiry = %d, want %d", after.LimitedUntil, before.LimitedUntil)
	}
	if len(g.Samples("10.0.0.5", "10.0.0.9")) != before.Samples {
		t.Fatalf("sample list = %d, want %d", len(g.Samples("10.0.0.5", "10.0.0.9")), before.Samples)
	}
}

func TestMaxFlowsEvictsLeastActive(t *testing.T) {
	cfg := baseTunnelConfig()
	cfg.MaxFlows = 2
	g := newTunnelGate(cfg)
	g.SetNow(1000)
	for i, dst := range []string{"10.0.0.11", "10.0.0.12", "10.0.0.13"} {
		pkt := icmpRequest(1, 64, 2, int64(1000+i))
		pkt.Dst = dst
		mustObserveIcmp(t, g, pkt)
	}
	if _, ok := g.Flow("10.0.0.5", "10.0.0.11"); ok {
		t.Fatal("oldest flow still present, want it evicted")
	}
	if _, ok := g.Flow("10.0.0.5", "10.0.0.13"); !ok {
		t.Fatal("newest flow missing")
	}
	if stats := g.Stats(); stats.Evicted != 1 || stats.Flows != 2 {
		t.Fatalf("stats = %+v, want one evicted and two live flows", stats)
	}
}

func TestMaxSamplesDropsOldest(t *testing.T) {
	cfg := baseTunnelConfig()
	cfg.MaxSamplesPerFlow = 2
	g := newTunnelGate(cfg)
	g.SetNow(1000)
	singleRequests(t, g, 3, 64, 2, 1000)
	flow := mustFlow(t, g)
	if flow.Samples != 2 || flow.Requests != 3 {
		t.Fatalf("samples/requests = %d/%d, want 2/3", flow.Samples, flow.Requests)
	}
	if stats := g.Stats(); stats.SamplesDropped != 1 {
		t.Fatalf("samples dropped = %d, want 1", stats.SamplesDropped)
	}
}

func TestConcurrentRepliesPairOnce(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	mustObserveIcmp(t, g, icmpRequest(42, 64, 2, 1000))
	g.SetNow(1001)
	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, errs[slot] = g.Observe(icmpReply(42, 64, 2, 1001))
		}(i)
	}
	wg.Wait()
	pairedErr := 0
	for i, err := range errs {
		switch {
		case err == nil:
			pairedErr++
		case errors.Is(err, impl.ErrDuplicatePair):
		default:
			t.Fatalf("worker %d unexpected error: %v", i, err)
		}
	}
	if pairedErr != 1 {
		t.Fatalf("successful matches = %d, want exactly one", pairedErr)
	}
	flow := mustFlow(t, g)
	if flow.Paired != 1 || flow.Replies != workers {
		t.Fatalf("flow paired/replies = %d/%d, want 1/%d", flow.Paired, flow.Replies, workers)
	}
	if stats := g.Stats(); stats.DuplicatePairs != workers-1 {
		t.Fatalf("duplicate pairs = %d, want %d", stats.DuplicatePairs, workers-1)
	}
}

func TestSnapshotRestoreRecomputesFlow(t *testing.T) {
	g := newTunnelGate(baseTunnelConfig())
	g.SetNow(1000)
	pairedCycles(t, g, 5, 900, 7.5, 1000)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newTunnelGate(baseTunnelConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !reflect.DeepEqual(g.Flows(), restored.Flows()) {
		t.Fatalf("flows after restore =\n%+v\nwant\n%+v", restored.Flows(), g.Flows())
	}
	if !reflect.DeepEqual(g.Samples("10.0.0.5", "10.0.0.9"), restored.Samples("10.0.0.5", "10.0.0.9")) {
		t.Fatal("retained samples differ after restore")
	}
	if g.Stats() != restored.Stats() {
		t.Fatalf("stats after restore = %+v, want %+v", restored.Stats(), g.Stats())
	}
	restored.SetNow(1002)
	mustObserveIcmp(t, restored, icmpRequest(6, 900, 7.5, 1002))
	mustObserveIcmp(t, restored, icmpReply(6, 900, 7.5, 1003))
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if len(restored.Flows()) != 1 {
		t.Fatalf("flows after rejected restore = %d, want 1", len(restored.Flows()))
	}
}
