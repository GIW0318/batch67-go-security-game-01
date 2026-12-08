package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-game-render-06"
)

func regressionCirclePath(id int, cx, cy, r float64, clockwise bool) impl.Path {
	k := r * 0.5522847498307936
	var s []impl.Curve
	if clockwise {
		s = []impl.Curve{
			{Op: impl.OpCubic, Ctrl: [2]impl.Pt{{X: cx + r, Y: cy - k}, {X: cx + k, Y: cy - r}}, To: impl.Pt{X: cx, Y: cy - r}},
			{Op: impl.OpCubic, Ctrl: [2]impl.Pt{{X: cx - k, Y: cy - r}, {X: cx - r, Y: cy - k}}, To: impl.Pt{X: cx - r, Y: cy}},
			{Op: impl.OpCubic, Ctrl: [2]impl.Pt{{X: cx - r, Y: cy + k}, {X: cx - k, Y: cy + r}}, To: impl.Pt{X: cx, Y: cy + r}},
			{Op: impl.OpCubic, Ctrl: [2]impl.Pt{{X: cx + k, Y: cy + r}, {X: cx + r, Y: cy + k}}, To: impl.Pt{X: cx + r, Y: cy}},
		}
	} else {
		s = []impl.Curve{
			{Op: impl.OpCubic, Ctrl: [2]impl.Pt{{X: cx + r, Y: cy + k}, {X: cx + k, Y: cy + r}}, To: impl.Pt{X: cx, Y: cy + r}},
			{Op: impl.OpCubic, Ctrl: [2]impl.Pt{{X: cx - k, Y: cy + r}, {X: cx - r, Y: cy + k}}, To: impl.Pt{X: cx - r, Y: cy}},
			{Op: impl.OpCubic, Ctrl: [2]impl.Pt{{X: cx - r, Y: cy - k}, {X: cx - k, Y: cy - r}}, To: impl.Pt{X: cx, Y: cy - r}},
			{Op: impl.OpCubic, Ctrl: [2]impl.Pt{{X: cx + k, Y: cy - r}, {X: cx + r, Y: cy - k}}, To: impl.Pt{X: cx + r, Y: cy}},
		}
	}
	return impl.Path{ID: id, Subpaths: []impl.Subpath{{Start: impl.Pt{X: cx + r, Y: cy}, Curves: s, Closed: true}}}
}

func regressionBowtiePath(id int, start int) impl.Path {
	pts := []impl.Pt{{X: 2, Y: 2}, {X: 30, Y: 2}, {X: 2, Y: 30}, {X: 30, Y: 30}, {X: 2, Y: 2}}
	curves := make([]impl.Curve, 0, 5)
	for i := 0; i < 4; i++ {
		to := pts[(start+i+1)%4]
		if i == 3 {
			to = pts[start]
		}
		curves = append(curves, impl.Curve{Op: impl.OpLine, To: to})
	}
	return impl.Path{ID: id, Subpaths: []impl.Subpath{{Start: pts[start], Curves: curves, Closed: true}}}
}

func regressionRenderPath(p impl.Path, w, h int, rule impl.FillRule, tol float64) ([]bool, int, error) {
	cfg := impl.FillConfig{Tolerance: tol, MaxSpansPerPath: 4096, MaxPassesPerFrame: 1 << 20, TemplateBits: 16}
	e := impl.NewPathFillWinding(cfg)
	if err := e.BeginFrame(1, w, h); err != nil {
		return nil, 0, err
	}
	if err := e.AddPath(p); err != nil {
		return nil, 0, err
	}
	if _, err := e.Fill(rule); err != nil {
		return nil, 0, err
	}
	cov, err := e.Resolve()
	return cov.Pixels, e.Stats().Passes, err
}

func regressionDenseWindingBefore(px, py float64, edges [][4]float64) int {
	winding := 0
	for _, e := range edges {
		x0, y0, x1, y1 := e[0], e[1], e[2], e[3]
		if (y0 > py && y1 > py) || (y0 <= py && y1 <= py) {
			continue
		}
		x := x0 + (py-y0)*(x1-x0)/(y1-y0)
		if x <= px {
			if y1 > y0 {
				winding++
			} else {
				winding--
			}
		}
	}
	return winding
}

func TestRegressionCurveCoverageAndTolerance(t *testing.T) {
	const w, h = 64, 64
	p := regressionCirclePath(1, 32.1, 32.1, 24.05, true)
	for _, rule := range []impl.FillRule{impl.RuleNonZero, impl.RuleEvenOdd} {
		for _, tol := range []float64{0.02, 0.1, 0.25} {
			pix, passes, err := regressionRenderPath(p, w, h, rule, tol)
			if err != nil {
				t.Fatalf("render rule=%v tol=%v: %v", rule, tol, err)
			}
			if passes > 4096 {
				t.Fatalf("rule=%v tol=%v passes=%d", rule, tol, passes)
			}
			// Every pixel at least 0.3 pixels away from the analytic circle
			// must agree with the analytic coverage.
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					cx, cy := float64(x)+0.5, float64(y)+0.5
					d := math.Hypot(cx-32.1, cy-32.1)
					if math.Abs(d-24.05) <= tol+0.2 {
						continue
					}
					want := d < 24.05
					if pix[y*w+x] != want {
						t.Fatalf("rule=%v tol=%v pixel(%d,%d) got %v want %v d=%.6f", rule, tol, x, y, pix[y*w+x], want, d)
					}
				}
			}
		}
	}
}

func TestRegressionNestedRuleAndReverse(t *testing.T) {
	build := func(reverseInner bool) impl.Path {
		outer := regressionCirclePath(0, 32, 32, 24, true).Subpaths[0]
		innerClock := true
		if reverseInner {
			innerClock = false
		}
		inner := regressionCirclePath(0, 32, 32, 10, innerClock).Subpaths[0]
		inner.Start.X = 32 + 10
		return impl.Path{ID: 1, Subpaths: []impl.Subpath{outer, inner}}
	}
	for _, reverse := range []bool{false, true} {
		for _, rule := range []impl.FillRule{impl.RuleNonZero, impl.RuleEvenOdd} {
			pix, _, err := regressionRenderPath(build(reverse), 64, 64, rule, 0.1)
			if err != nil {
				t.Fatal(err)
			}
			center := pix[32*64+32]
			ring := pix[12*64+32]
			if !ring {
				t.Fatalf("reverse=%v rule=%v ring not filled", reverse, rule)
			}
			wantCenter := rule == impl.RuleNonZero && !reverse
			if center != wantCenter {
				t.Fatalf("reverse=%v rule=%v center=%v want %v", reverse, rule, center, wantCenter)
			}
		}
	}
}

func TestRegressionSelfIntersectingPathAndStartInvariant(t *testing.T) {
	var edges [][4]float64
	base := regressionBowtiePath(1, 0)
	prev := base.Subpaths[0].Start
	for _, c := range base.Subpaths[0].Curves {
		edges = append(edges, [4]float64{prev.X, prev.Y, c.To.X, c.To.Y})
		prev = c.To
	}
	edges = append(edges, [4]float64{prev.X, prev.Y, base.Subpaths[0].Start.X, base.Subpaths[0].Start.Y})
	basePixels := make([][]bool, 2)
	for _, rule := range []impl.FillRule{impl.RuleNonZero, impl.RuleEvenOdd} {
		pix, _, err := regressionRenderPath(base, 32, 32, rule, 0.25)
		if err != nil {
			t.Fatal(err)
		}
		basePixels[rule] = pix
		for y := 0; y < 32; y++ {
			for x := 0; x < 32; x++ {
				count := regressionDenseWindingBefore(float64(x)+0.5, float64(y)+0.5, edges)
				want := count != 0
				if rule == impl.RuleEvenOdd {
					want = count%2 != 0
				}
				if pix[y*32+x] != want {
					t.Fatalf("rule=%v pixel(%d,%d) got %v want %v count=%d", rule, x, y, pix[y*32+x], want, count)
				}
			}
		}
		for start := 1; start < 4; start++ {
			alt := regressionBowtiePath(1, start)
			pix2, _, err := regressionRenderPath(alt, 32, 32, rule, 0.25)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(pix, pix2) {
				t.Fatalf("rule=%v start=%d changed coverage", rule, start)
			}
		}
	}
}

func TestRegressionSnapshotCorruptionAndConcurrency(t *testing.T) {
	cfg := impl.FillConfig{Tolerance: 0.25, MaxSpansPerPath: 4096, MaxPassesPerFrame: 20, TemplateBits: 8}
	e := impl.NewPathFillWinding(cfg)
	if err := e.BeginFrame(1, 32, 32); err != nil {
		t.Fatal(err)
	}
	for id := 1; id <= 8; id++ {
		x := float64((id - 1) * 4)
		if err := e.AddPath(regressionRectPath(id, x, 0, x+3, 20)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Fill(impl.RuleNonZero); err != nil {
		t.Fatal(err)
	}
	good, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(good); i += 7 {
		bad := append([]byte(nil), good...)
		bad[i] ^= 0x80
		if err := e.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("byte %d mutation restore err=%v", i, err)
		}
		if _, ok := e.Pixel(0, 0); !ok {
			t.Fatalf("state changed after malformed restore")
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for it := 0; it < 200; it++ {
				_, _ = e.Snapshot()
				_ = e.Restore(good)
				_, _ = e.Fill(impl.FillRule(it & 1))
				_, _ = e.Resolve()
				_, _ = e.Pixel(it%32, (it*7)%32)
				_, _ = e.Template(it%32, (it*11)%32)
				_, _ = e.Spans(1)
				_ = e.Stats()
				_ = e.Rejected()
			}
		}(g)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrency stress deadlocked")
	}
}

func regressionRectPath(id int, x0, y0, x1, y1 float64) impl.Path {
	return impl.Path{ID: id, Subpaths: []impl.Subpath{{
		Start: impl.Pt{X: x0, Y: y0},
		Curves: []impl.Curve{
			{Op: impl.OpLine, To: impl.Pt{X: x1, Y: y0}},
			{Op: impl.OpLine, To: impl.Pt{X: x1, Y: y1}},
			{Op: impl.OpLine, To: impl.Pt{X: x0, Y: y1}},
			{Op: impl.OpLine, To: impl.Pt{X: x0, Y: y0}},
		},
		Closed: true,
	}}}
}

func TestRegressionOutOfBoundsAndEmpty(t *testing.T) {
	cfg := impl.FillConfig{Tolerance: 0.25, MaxSpansPerPath: 4096, MaxPassesPerFrame: 1 << 20, TemplateBits: 8}
	e := impl.NewPathFillWinding(cfg)
	if err := e.BeginFrame(1, 16, 16); err != nil {
		t.Fatal(err)
	}
	p := impl.Path{ID: 1, Subpaths: []impl.Subpath{
		regressionRectPath(0, -100, -100, -90, -90).Subpaths[0],
		regressionRectPath(0, 1000, 1000, 1010, 1010).Subpaths[0],
		regressionRectPath(0, -10, -10, 26, 26).Subpaths[0],
		regressionRectPath(0, 0, 0, 16, 16).Subpaths[0],
	}}
	if err := e.AddPath(p); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Fill(impl.RuleEvenOdd); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Resolve(); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.Pixel(-1, 0); ok {
		t.Fatal("out of bounds Pixel ok")
	}
	if _, ok := e.Template(16, 0); ok {
		t.Fatal("out of bounds Template ok")
	}
	pix, _, err := regressionRenderPath(impl.Path{ID: 2, Subpaths: []impl.Subpath{{Start: impl.Pt{X: 1, Y: 1}, Closed: true}}}, 8, 8, impl.RuleNonZero, 0.25)
	if err != nil {
		t.Fatal(err)
	}
	for i, in := range pix {
		if in {
			t.Fatalf("empty path pixel %d filled", i)
		}
	}
}
