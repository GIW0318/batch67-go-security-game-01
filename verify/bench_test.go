package verify

import (
	"math/rand"
	"testing"

	impl "gsb/batch67-go-game-render-08"
)

// BenchmarkRequestExact measures the uncontended exact-hit Request path.
func BenchmarkRequestExact(b *testing.B) {
	c := impl.NewGlyphCachePhase(impl.GlyphConfig{Pages: 4, SlotsPerPage: 256, MaxRastersPerFrame: 8, MaxFallbackDepth: 2})
	if err := c.BeginFrame(1); err != nil {
		b.Fatal(err)
	}
	key := ak(0, 12, 7, 0, 0)
	if _, err := c.Request(key); err != nil {
		b.Fatal(err)
	}
	if n, err := c.Rasterize(); err != nil || n != 1 {
		b.Fatalf("seed raster n=%d err=%v", n, err)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := c.Request(key); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkLayoutFrame1024 measures one 1024-request layout frame on a warm
// 512-glyph working set, matching the 2ms per-frame acceptance threshold.
func BenchmarkLayoutFrame1024(b *testing.B) {
	c := impl.NewGlyphCachePhase(impl.GlyphConfig{Pages: 4, SlotsPerPage: 256, MaxRastersPerFrame: 8, MaxFallbackDepth: 2})
	if err := c.BeginFrame(1); err != nil {
		b.Fatal(err)
	}
	warm := make([]impl.GlyphKey, 512)
	for i := range warm {
		warm[i] = ak(i%3, 12+(i%2)*4, i%128, (i/128)%4, (i/32)%2)
	}
	for _, key := range warm {
		if _, err := c.Request(key); err != nil {
			b.Fatal(err)
		}
	}
	for c.Pending() > 0 {
		if _, err := c.Rasterize(); err != nil {
			b.Fatal(err)
		}
	}

	rng := rand.New(rand.NewSource(42))
	pattern := make([]impl.GlyphKey, 1024)
	for i := range pattern {
		switch i % 10 {
		case 0, 1, 2:
			base := warm[rng.Intn(len(warm))]
			base.PhaseX = (base.PhaseX + 1 + rng.Intn(3)) % 4
			pattern[i] = base
		default:
			pattern[i] = warm[rng.Intn(len(warm))]
		}
	}
	for f := 0; f < 20; f++ {
		for _, key := range pattern {
			if _, err := c.Request(key); err != nil {
				b.Fatal(err)
			}
		}
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for _, key := range pattern {
			if _, err := c.Request(key); err != nil {
				b.Fatal(err)
			}
		}
	}
}
