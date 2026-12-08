package task

import (
	"errors"
	"fmt"
	"math/rand"
	"runtime"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-vuln-10"
)

func accConfig() impl.TunnelConfig {
	return impl.TunnelConfig{
		WindowSeconds:       60,
		EntropyLimit:        7,
		PairRatioLimit:      0.5,
		LengthSpreadLimit:   64,
		MinSamples:          4,
		StandardProbeMaxLen: 128,
		RateLimitPerWindow:  500,
		RateLimitSeconds:    1 << 40,
		MaxFlows:            5000,
		MaxSamplesPerFlow:   1000,
	}
}

// 200k mixed packets: 75 regular paired flows (low entropy large neat
// probes) and 50 tunnel flows (high entropy, concentrated, no replies).
func TestLocal200kAccuracy(t *testing.T) {
	cfg := accConfig()
	g := impl.NewIcmpTunnelPairingGate(cfg)
	r := rand.New(rand.NewSource(7))
	type truth struct{ requests, replies, paired int }
	want := map[[2]string]*truth{}
	var packets int
	now := int64(1)
	for f := 0; f < 75; f++ {
		src := fmt.Sprintf("10.%d.%d.1", f/16, f%16)
		dst := "172.16.0.9"
		k := [2]string{src, dst}
		want[k] = &truth{}
		for i := 0; i < 1000; i++ {
			seq := uint16(i)
			at := now
			now++
			pk := impl.IcmpPacket{Src: src, Dst: dst, Identifier: uint16(f), Sequence: seq, PayloadLen: 900 + r.Intn(3), Entropy: 2.0 + r.Float64(), At: at}
			g.SetNow(at)
			v, err := g.Observe(pk)
			if err != nil {
				t.Fatalf("regular req: %v", err)
			}
			_ = v
			want[k].requests++
			at = now
			now++
			pk.Reply = true
			g.SetNow(at)
			v, err = g.Observe(pk)
			if err != nil {
				t.Fatalf("regular rep: %v", err)
			}
			_ = v
			want[k].replies++
			want[k].paired++
			packets += 2
		}
	}
	for f := 0; f < 50; f++ {
		src := fmt.Sprintf("10.%d.%d.2", f/16, f%16)
		dst := "172.16.0.9"
		k := [2]string{src, dst}
		want[k] = &truth{}
		for i := 0; i < 1000; i++ {
			seq := uint16(i)
			at := now
			now++
			pk := impl.IcmpPacket{Src: src, Dst: dst, Identifier: uint16(100 + f), Sequence: seq, PayloadLen: 900 + r.Intn(3), Entropy: 7.2 + r.Float64()*0.7, At: at}
			g.SetNow(at)
			if _, err := g.Observe(pk); err != nil {
				t.Fatalf("tunnel req: %v", err)
			}
			want[k].requests++
			packets++
		}
	}
	if packets != 200000 {
		t.Fatalf("packets=%d", packets)
	}
	badFlows := 0
	for k, t0 := range want {
		st, ok := g.Flow(k[0], k[1])
		if !ok {
			t.Fatalf("missing flow %v", k)
		}
		if st.Requests != t0.requests || st.Replies != t0.replies || st.Paired != t0.paired {
			t.Fatalf("flow %v counters %+v want %+v", k, st, t0)
		}
		isTunnel := st.Stage == "tunnel"
		wantTunnel := k[0][len(k[0])-1] == '2'
		if isTunnel != wantTunnel {
			badFlows++
			t.Errorf("flow %v stage=%s wantTunnel=%v state=%+v", k, st.Stage, wantTunnel, st)
		}
		if st.Samples > 128 {
			t.Errorf("flow %v samples=%d", k, st.Samples)
		}
	}
	st := g.Stats()
	if badFlows != 0 {
		t.Fatalf("bad flows=%d", badFlows)
	}
	if st.Packets != 200000 {
		t.Fatalf("stats packets=%d", st.Packets)
	}
	if st.Paired != 75*1000 {
		t.Fatalf("stats paired=%d", st.Paired)
	}
	if st.Flows != 125 {
		t.Fatalf("stats flows=%d", st.Flows)
	}
}

func TestLocalQuotaHardCap(t *testing.T) {
	cfg := accConfig()
	cfg.RateLimitPerWindow = 1000
	g := impl.NewIcmpTunnelPairingGate(cfg)
	// enter tunnel at t=0
	for i := 0; i < 6; i++ {
		g.SetNow(0)
		if _, err := g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", Sequence: uint16(i), PayloadLen: 900, Entropy: 7.5, At: 0}); err != nil {
			t.Fatal(err)
		}
	}
	allowed, rejected := 0, 0
	for i := 0; i < 600; i++ {
		g.SetNow(int64(i + 1))
		v, err := g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", Sequence: uint16(i), PayloadLen: 100, Entropy: 1, At: int64(i + 1)})
		if err != nil {
			t.Fatal(err)
		}
		if v.Allowed {
			allowed++
		} else {
			rejected++
		}
	}
	if allowed != 500 || rejected != 100 {
		t.Fatalf("allowed=%d rejected=%d", allowed, rejected)
	}
	if g.Stats().Rejected != 100 {
		t.Fatalf("stats rejected=%d", g.Stats().Rejected)
	}
}

func TestLocalSampleHardCapAndLiftRetention(t *testing.T) {
	cfg := accConfig()
	cfg.MaxSamplesPerFlow = 1000
	cfg.RateLimitSeconds = 30
	g := impl.NewIcmpTunnelPairingGate(cfg)
	for i := 0; i < 6; i++ {
		g.SetNow(1000)
		if _, err := g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", Sequence: uint16(i), PayloadLen: 900, Entropy: 7.5}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 200; i++ {
		g.SetNow(1004)
		if _, err := g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", Sequence: uint16(i), PayloadLen: 100, Entropy: 1}); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := g.Flow("a", "b")
	if before.Samples != 128 {
		t.Fatalf("samples=%d", before.Samples)
	}
	if len(g.Samples("a", "b")) != 128 {
		t.Fatalf("sample list=%d", len(g.Samples("a", "b")))
	}
	if err := g.LiftLimit("a", "b"); err != nil {
		t.Fatal(err)
	}
	after, _ := g.Flow("a", "b")
	if after.Samples != 128 || after.LimitedUntil != 0 {
		t.Fatalf("after lift=%+v", after)
	}
	if len(g.Samples("a", "b")) != 128 {
		t.Fatal("samples cleared on lift")
	}
}

func TestLocalConcurrencyAndSnapshot(t *testing.T) {
	cfg := accConfig()
	g := impl.NewIcmpTunnelPairingGate(cfg)
	g.SetNow(1000)
	_, _ = g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", Sequence: 42, PayloadLen: 64, Entropy: 2})
	_, _ = g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", Sequence: 42, Reply: true, PayloadLen: 64, Entropy: 2, At: 1001})
	var wg sync.WaitGroup
	errs := make([]error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				switch i % 4 {
				case 0:
					g.SetNow(int64(1002 + j))
					_, errs[i] = g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", Reply: true, Sequence: 42, PayloadLen: 64, Entropy: 2, At: int64(1002 + j)})
				case 1:
					_, _ = g.Flow("a", "b")
				case 2:
					_, _ = g.Snapshot()
				case 3:
					_ = g.Samples("a", "b")
				}
			}
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil && !errors.Is(err, impl.ErrDuplicatePair) && !errors.Is(err, impl.ErrFuturePacket) {
			t.Fatalf("worker %d: %v", i, err)
		}
	}
}

func TestLocalMemoryBudget(t *testing.T) {
	cfg := accConfig()
	cfg.MaxFlows = 100000
	g := impl.NewIcmpTunnelPairingGate(cfg)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	now := int64(1)
	// Fill 3000 flows with the full 128-sample budget and a pairing marker.
	for f := 0; f < 3000; f++ {
		src := fmt.Sprintf("10.0.%d.%d", f/256, f%256)
		for i := 0; i < 200; i++ {
			g.SetNow(now)
			_, _ = g.Observe(impl.IcmpPacket{Src: src, Dst: "172.16.0.1", Identifier: uint16(f), Sequence: uint16(i), PayloadLen: 900, Entropy: 7.5, At: now})
			now++
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	alloc := after.HeapAlloc - before.HeapAlloc
	t.Logf("heap delta=%d bytes (%.2f MiB), flows=%d", alloc, float64(alloc)/(1<<20), g.Stats().Flows)
	if alloc > 32<<20 {
		t.Fatalf("heap delta %d exceeds 32MiB", alloc)
	}
	for _, st := range g.Flows() {
		if st.Samples > 128 {
			t.Fatalf("samples=%d", st.Samples)
		}
	}
}
