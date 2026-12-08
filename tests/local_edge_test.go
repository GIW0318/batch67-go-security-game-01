package task

import (
	"errors"
	impl "gsb/batch67-go-safety-vuln-10"
	"testing"
)

func TestLocalEdgeConfigAndPanic(t *testing.T) {
	for _, cfg := range []impl.TunnelConfig{{}, {WindowSeconds: -1}, {WindowSeconds: 60, EntropyLimit: 9, MinSamples: 4, StandardProbeMaxLen: 1, RateLimitPerWindow: 1, RateLimitSeconds: 1, MaxFlows: 1, MaxSamplesPerFlow: 1}} {
		g := impl.NewIcmpTunnelPairingGate(cfg)
		_, err := g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", PayloadLen: 1, Entropy: 1})
		if !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("cfg %+v err=%v", cfg, err)
		}
	}
	cfg := impl.TunnelConfig{WindowSeconds: 1, EntropyLimit: 0, PairRatioLimit: 0, LengthSpreadLimit: 0, MinSamples: 0, StandardProbeMaxLen: 1, RateLimitPerWindow: 1, RateLimitSeconds: 1, MaxFlows: 1, MaxSamplesPerFlow: 1}
	g := impl.NewIcmpTunnelPairingGate(cfg)
	g.SetNow(0)
	if _, err := g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", PayloadLen: 1, Entropy: 0, At: 0}); err != nil {
		t.Fatal(err)
	}
}
func TestLocalEdgeStaleAndLiftMissing(t *testing.T) {
	cfg := accConfig()
	g := impl.NewIcmpTunnelPairingGate(cfg)
	if err := g.LiftLimit("x", "y"); !errors.Is(err, impl.ErrFlowNotFound) {
		t.Fatalf("lift err=%v", err)
	}
	g.SetNow(1000)
	_, _ = g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", Sequence: 1, PayloadLen: 64, Entropy: 2, At: 1000})
	g.SetNow(1100)
	_, _ = g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", Sequence: 1, Reply: true, PayloadLen: 64, Entropy: 2, At: 1001})
	st, _ := g.Flow("a", "b")
	if st.Paired != 1 {
		t.Fatalf("late observed response should pair by packet timestamps: %+v", st)
	}
}
func TestLocalEdgeRestoreGarbage(t *testing.T) {
	cfg := accConfig()
	g := impl.NewIcmpTunnelPairingGate(cfg)
	g.SetNow(1)
	_, _ = g.Observe(impl.IcmpPacket{Src: "a", Dst: "b", PayloadLen: 1, Entropy: 1, At: 1})
	for _, b := range [][]byte{nil, {}, []byte("{}"), []byte(`{"version":1}`), []byte(`{"version":1,"config":{},"flows":[{"src":"","dst":"x"}]}`)} {
		if err := g.Restore(b); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("data %s err=%v", b, err)
		}
		if st, ok := g.Flow("a", "b"); !ok || st.Samples != 1 {
			t.Fatalf("state changed after bad restore: %+v", st)
		}
	}
}
