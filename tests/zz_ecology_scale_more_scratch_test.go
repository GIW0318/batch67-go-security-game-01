package task

import (
	"fmt"
	"testing"

	impl "gsb/batch67-go-game-ecology-population-cap"
)

func TestZZScaleSnapshotRoundTrip(t *testing.T) {
	const n = 100000
	cfg := impl.EcoConfig{MaxSpecies: n, Growth: 1, SettleBudget: 32}
	board := impl.NewEcologyBoard(cfg)
	for i := 0; i < n; i++ {
		if _, err := board.AddSpecies(fmt.Sprintf("species-%06d", i), 100); err != nil {
			t.Fatal(err)
		}
	}
	data, err := board.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("snapshot size=%.2fMiB", float64(len(data))/(1<<20))

	fresh := impl.NewEcologyBoard(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore 100k snapshot: %v", err)
	}
	if err := fresh.Validate(); err != nil {
		t.Fatalf("Validate restored: %v", err)
	}
	if got := len(fresh.SpeciesList()); got != n {
		t.Fatalf("restored species list = %d, want %d", got, n)
	}
	if stats := fresh.Stats(); stats.Species != n || stats.Relations != 0 {
		t.Fatalf("restored stats = %+v", stats)
	}
}

func BenchmarkZZAdvance100K(b *testing.B) {
	const n = 100000
	board := impl.NewEcologyBoard(impl.EcoConfig{MaxSpecies: n, Growth: 1, SettleBudget: 32})
	for i := 0; i < n; i++ {
		if _, err := board.AddSpecies(fmt.Sprintf("species-%06d", i), 100); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := board.Advance(); err != nil {
			b.Fatal(err)
		}
	}
}
