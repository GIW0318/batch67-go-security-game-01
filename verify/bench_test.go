package verify

import (
	"fmt"
	"testing"

	impl "gsb/batch67-go-game-dev-18"
)

func newBenchWarden(b *testing.B, capSec int) *impl.LifestealConversionWarden {
	b.Helper()
	cfg := testCfg(100000, capSec, 3, 0)
	w := impl.NewLifestealConversionWarden(cfg)
	if err := w.RegisterActor("hero", 1<<40); err != nil {
		b.Fatal(err)
	}
	if err := w.RegisterSource("blade", 20); err != nil {
		b.Fatal(err)
	}
	return w
}

// BenchmarkSettleSingle measures one constant-time settlement on a warm
// warden. IDs and sequences are globally unique across the benchmark run.
func BenchmarkSettleSingle(b *testing.B) {
	w := newBenchWarden(b, 1<<40)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := w.SettleDamage(impl.DamageEvent{
			EventID: fmt.Sprintf("single-%d", i), AttackerID: "hero",
			SourceID: "blade", TargetID: "dummy", Amount: 100,
			LifeBefore: 1 << 30, Sequence: i + 1,
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFrame64 measures one frame of exactly 64 events, the Goal-1
// workload. The reported ns/frame64 is the runtime cost of the whole
// conversion-and-write batch; the step budget is asserted separately.
func BenchmarkFrame64(b *testing.B) {
	w := newBenchWarden(b, 1<<40)
	const frame = 64
	b.ReportAllocs()
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		base := iter * frame
		for i := 1; i <= frame; i++ {
			_, err := w.SettleDamage(impl.DamageEvent{
				EventID: fmt.Sprintf("frame-%d-%d", iter, i), AttackerID: "hero",
				SourceID: "blade", TargetID: "dummy", Amount: 100,
				LifeBefore: 1 << 30, Sequence: base + i,
			})
			if err != nil {
				b.Fatal(err)
			}
		}
	}
	b.ReportMetric(float64(b.N*frame)/float64(b.Elapsed().Nanoseconds())*1e9, "events/s")
}

// BenchmarkSettleScaling preloads history of growing size and times a fixed
// number of fresh settlements; constant ns/op across sizes proves there is
// no per-event rescan over history.
func BenchmarkSettleScaling(b *testing.B) {
	for _, history := range []int{64, 1024, 65536} {
		b.Run(fmt.Sprintf("history-%d", history), func(b *testing.B) {
			w := newBenchWarden(b, 1<<40)
			for i := 1; i <= history; i++ {
				if _, err := w.SettleDamage(impl.DamageEvent{
					EventID: fmt.Sprintf("hist-%d", i), AttackerID: "hero",
					SourceID: "blade", TargetID: "dummy", Amount: 100,
					LifeBefore: 1 << 30, Sequence: i,
				}); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				seq := history + i + 1
				if _, err := w.SettleDamage(impl.DamageEvent{
					EventID: fmt.Sprintf("probe-%d", i), AttackerID: "hero",
					SourceID: "blade", TargetID: "dummy", Amount: 100,
					LifeBefore: 1 << 30, Sequence: seq,
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
