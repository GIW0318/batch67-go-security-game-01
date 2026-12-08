package task

import (
	"testing"

	impl "gsb/batch67-go-game-dev-10"
)

func BenchmarkFireReplay(b *testing.B) {
	r := newResolver()
	if err := r.RegisterTarget(impl.PelletTarget{ID: "W", AngleDeg: 0, HalfAngleDeg: 30, Distance: 50}); err != nil {
		b.Fatal(err)
	}
	req := impl.FireRequest{Frame: 0, WeaponID: "gun", ShotSeq: 1, PelletCount: 8}
	if _, err := r.Fire(req); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.Fire(req); err != nil {
			b.Fatal(err)
		}
	}
}
