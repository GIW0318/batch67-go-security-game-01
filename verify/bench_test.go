package verify

import (
	"fmt"
	"testing"

	impl "gsb/batch67-go-game-dev-19"
)

// newBenchResolver builds a resolver with a small standing state so the hot
// path includes map and meter work rather than an empty struct.
func newBenchResolver(b *testing.B) *impl.CriticalHitEntropy {
	b.Helper()
	r := impl.NewCriticalHitEntropy(DefaultConfig())
	if err := r.RegisterAttacker("hero"); err != nil {
		b.Fatal(err)
	}
	if err := r.RegisterTarget("dummy", false); err != nil {
		b.Fatal(err)
	}
	return r
}

// BenchmarkStrikeHotPath measures one accepted segment on a monotonic
// sequence (each iteration is a distinct segment).
func BenchmarkStrikeHotPath(b *testing.B) {
	r := newBenchResolver(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := r.Strike(impl.CritHit{
			Attacker: "hero", Target: "dummy", Skill: "cut",
			HitSeq: i + 1, BaseDamage: 100,
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStrikeReplay measures the idempotent duplicate fast path.
func BenchmarkStrikeReplay(b *testing.B) {
	r := newBenchResolver(b)
	hit := impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 100}
	if _, err := r.Strike(hit); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.Strike(hit); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRollValue measures the pure deterministic roll derivation.
func BenchmarkRollValue(b *testing.B) {
	r := impl.NewCriticalHitEntropy(DefaultConfig())
	hit := impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 100}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.RollValue(hit); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSnapshot measures full-state JSON export with a populated session.
func BenchmarkSnapshot(b *testing.B) {
	r := impl.NewCriticalHitEntropy(Cfg(100, 100, 5, 30, 3, 50, 100, 1<<20))
	for attacker := 0; attacker < 4; attacker++ {
		id := fmt.Sprintf("hero-%d", attacker)
		if err := r.RegisterAttacker(id); err != nil {
			b.Fatal(err)
		}
	}
	if err := r.RegisterTarget("dummy", false); err != nil {
		b.Fatal(err)
	}
	for attacker := 0; attacker < 4; attacker++ {
		for skill := 0; skill < 2; skill++ {
			skillID := fmt.Sprintf("skill-%d", skill)
			for seq := 1; seq <= 32; seq++ {
				if _, err := r.Strike(impl.CritHit{
					Attacker: fmt.Sprintf("hero-%d", attacker), Target: "dummy",
					Skill: skillID, HitSeq: seq, BaseDamage: 100,
				}); err != nil {
					b.Fatal(err)
				}
			}
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		data, err := r.Snapshot()
		if err != nil {
			b.Fatal(err)
		}
		if len(data) == 0 {
			b.Fatal("empty snapshot")
		}
	}
}
