package main

import (
	"testing"
	"time"

	impl "gsb/batch67-go-safety-vuln-05"
)

// TestAcceptanceThresholds runs the scaled-down acceptance suite inside
// `go test ./...` so the 4096 cap, zero out-of-bounds floods, zero healthy
// blocks and 100% protected retention are continuously guarded.
func TestAcceptanceThresholds(t *testing.T) {
	if failures := RunAcceptSuite(ScaleSmoke); failures != 0 {
		t.Fatalf("acceptance suite failures=%d", failures)
	}
}

func TestEdgeMatrix(t *testing.T) {
	if failures := RunEdgeMatrix(); failures != 0 {
		t.Fatalf("edge matrix failures=%d", failures)
	}
}

func TestReproductionNaiveVsFixed(t *testing.T) {
	if failures := RunRepro(); failures != 0 {
		t.Fatalf("reproduction contrast failures=%d", failures)
	}
}

func TestConcurrentStressShort(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode skips concurrent soak")
	}
	if failures := RunStress(700 * time.Millisecond); failures != 0 {
		t.Fatalf("concurrent stress failures=%d", failures)
	}
}

// BenchmarkProcessFrameChurn samples the real hot path under the 4096-entry
// LRU churn configuration; run with:
//
//	go test -run=^$ -bench=BenchmarkProcessFrameChurn -benchtime=200000x \
//	    -cpuprofile=artifacts/cpu-bench.prof ./floodverify
func BenchmarkProcessFrameChurn(b *testing.B) {
	cfg := impl.FloodConfig{
		PortCount: 8, UplinkPort: 8, MaxEntries: 4096, MaxLearnPerPort: 4096,
		TableHighWaterPermille: 1000, FreezeBaseMs: 1000, FreezeMaxMs: 8000,
		ObservingMs: 200, MaxPenalties: 2, AuthenticatedPorts: []int{2},
	}
	gate, err := impl.NewMacLearningFloodGate(cfg)
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 96; i++ {
		if i < 64 {
			if err := gate.AddStaticEntry(macStatic(i), 1+i%3); err != nil {
				b.Fatal(err)
			}
		} else if err := gate.AddAuthenticatedEntry(macAuth(i-64), 2); err != nil {
			b.Fatal(err)
		}
	}
	rng := newRand(4242)
	frames := make([]impl.Frame, b.N)
	for i := 0; i < b.N; i++ {
		frames[i] = impl.Frame{
			SourceMAC:   macAttackSource(rng),
			DestMAC:     macAttackDest(rng),
			IngressPort: 5,
			TickMs:      int64(i + 1),
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := gate.ProcessFrame(frames[i]); err != nil {
			b.Fatal(err)
		}
	}
}
