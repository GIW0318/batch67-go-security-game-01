package task

import (
	"testing"

	impl "gsb/batch67-go-game-render-06"
)

func BenchmarkRegressionFrame12Paths(b *testing.B) {
	cfg := impl.FillConfig{Tolerance: 0.25, MaxSpansPerPath: 4096, MaxPassesPerFrame: 256, TemplateBits: 16}
	paths := make([]impl.Path, 0, 12)
	for i := 0; i < 12; i++ {
		x := float64((i % 4) * 60)
		y := float64((i / 4) * 60)
		paths = append(paths, regressionRectPath(i+1, x+2, y+2, x+58, y+58))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e := impl.NewPathFillWinding(cfg)
		if err := e.BeginFrame(i, 260, 200); err != nil {
			b.Fatal(err)
		}
		for _, p := range paths {
			if err := e.AddPath(p); err != nil {
				b.Fatal(err)
			}
		}
		if _, err := e.Fill(impl.RuleNonZero); err != nil {
			b.Fatal(err)
		}
		if _, err := e.Resolve(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRegressionCurves(b *testing.B) {
	cfg := impl.FillConfig{Tolerance: 0.1, MaxSpansPerPath: 4096, MaxPassesPerFrame: 256, TemplateBits: 16}
	p := regressionCirclePath(1, 64, 64, 40, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e := impl.NewPathFillWinding(cfg)
		if err := e.BeginFrame(i, 128, 128); err != nil {
			b.Fatal(err)
		}
		if err := e.AddPath(p); err != nil {
			b.Fatal(err)
		}
		if _, err := e.Fill(impl.RuleNonZero); err != nil {
			b.Fatal(err)
		}
		if _, err := e.Resolve(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRegressionFull720P(b *testing.B) {
	cfg := impl.FillConfig{Tolerance: 0.25, MaxSpansPerPath: 4096, MaxPassesPerFrame: 4096, TemplateBits: 16}
	p := regressionRectPath(1, 0, 0, 1280, 720)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e := impl.NewPathFillWinding(cfg)
		if err := e.BeginFrame(i, 1280, 720); err != nil {
			b.Fatal(err)
		}
		if err := e.AddPath(p); err != nil {
			b.Fatal(err)
		}
		if _, err := e.Fill(impl.RuleNonZero); err != nil {
			b.Fatal(err)
		}
		if _, err := e.Resolve(); err != nil {
			b.Fatal(err)
		}
	}
}
