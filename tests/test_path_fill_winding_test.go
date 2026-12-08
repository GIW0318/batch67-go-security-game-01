package task

import (
	"errors"
	"math"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-render-06"
)

func windingConfig() impl.FillConfig {
	return impl.FillConfig{
		Tolerance:         0.25,
		MaxSpansPerPath:   4096,
		MaxPassesPerFrame: 4096,
		TemplateBits:      8,
	}
}

func rectPath(id int, x0, y0, x1, y1 float64) impl.Path {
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

func reversedRectSubpath(x0, y0, x1, y1 float64) impl.Subpath {
	return impl.Subpath{
		Start: impl.Pt{X: x0, Y: y0},
		Curves: []impl.Curve{
			{Op: impl.OpLine, To: impl.Pt{X: x0, Y: y1}},
			{Op: impl.OpLine, To: impl.Pt{X: x1, Y: y1}},
			{Op: impl.OpLine, To: impl.Pt{X: x1, Y: y0}},
			{Op: impl.OpLine, To: impl.Pt{X: x0, Y: y0}},
		},
		Closed: true,
	}
}

func mustWindingBegin(t *testing.T, w *impl.PathFillWinding, frameID, width, height int) {
	t.Helper()
	if err := w.BeginFrame(frameID, width, height); err != nil {
		t.Fatalf("BeginFrame(%d,%d,%d) failed: %v", frameID, width, height, err)
	}
}

func mustAddWindingPath(t *testing.T, w *impl.PathFillWinding, path impl.Path) {
	t.Helper()
	if err := w.AddPath(path); err != nil {
		t.Fatalf("AddPath(%d) failed: %v", path.ID, err)
	}
}

func mustFillWinding(t *testing.T, w *impl.PathFillWinding, rule impl.FillRule) int {
	t.Helper()
	filled, err := w.Fill(rule)
	if err != nil {
		t.Fatalf("Fill(%v) failed: %v", rule, err)
	}
	return filled
}

func mustResolveWinding(t *testing.T, w *impl.PathFillWinding) impl.Coverage {
	t.Helper()
	cov, err := w.Resolve()
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	return cov
}

func countRowSpans(spans []impl.Span, row int) int {
	count := 0
	for _, span := range spans {
		if span.Row == row {
			count++
		}
	}
	return count
}

func TestBeginFrameAndConfigValidation(t *testing.T) {
	w := impl.NewPathFillWinding(windingConfig())
	if err := w.BeginFrame(-1, 4, 4); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("negative frame error = %v, want ErrInvalidFrame", err)
	}
	if err := w.BeginFrame(1, 0, 4); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("zero width error = %v, want ErrInvalidFrame", err)
	}
	if err := w.BeginFrame(1, 4, -2); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("negative height error = %v, want ErrInvalidFrame", err)
	}
	badConfigs := []impl.FillConfig{
		{Tolerance: 0, MaxSpansPerPath: 16, MaxPassesPerFrame: 16, TemplateBits: 8},
		{Tolerance: math.NaN(), MaxSpansPerPath: 16, MaxPassesPerFrame: 16, TemplateBits: 8},
		{Tolerance: 0.25, MaxSpansPerPath: 0, MaxPassesPerFrame: 16, TemplateBits: 8},
		{Tolerance: 0.25, MaxSpansPerPath: 16, MaxPassesPerFrame: 0, TemplateBits: 8},
		{Tolerance: 0.25, MaxSpansPerPath: 16, MaxPassesPerFrame: 16, TemplateBits: 1},
		{Tolerance: 0.25, MaxSpansPerPath: 16, MaxPassesPerFrame: 16, TemplateBits: 17},
	}
	for i, cfg := range badConfigs {
		bad := impl.NewPathFillWinding(cfg)
		if err := bad.BeginFrame(1, 2, 2); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("config case %d error = %v, want ErrInvalidConfig", i, err)
		}
	}
	mustWindingBegin(t, w, 3, 6, 6)
	if got := w.Config(); got != windingConfig() {
		t.Fatalf("Config = %+v, want %+v", got, windingConfig())
	}
	if stats := w.Stats(); stats.FrameID != 3 {
		t.Fatalf("Stats.FrameID = %d, want 3", stats.FrameID)
	}
}

func TestAddPathValidatesGeometry(t *testing.T) {
	w := impl.NewPathFillWinding(windingConfig())
	if err := w.AddPath(rectPath(1, 0, 0, 4, 4)); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("add before frame error = %v, want ErrNoFrame", err)
	}
	mustWindingBegin(t, w, 1, 8, 8)
	if err := w.AddPath(impl.Path{ID: 2}); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("empty subpaths error = %v, want ErrInvalidPath", err)
	}
	if err := w.AddPath(impl.Path{ID: -1, Subpaths: rectPath(0, 0, 0, 1, 1).Subpaths}); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("negative id error = %v, want ErrInvalidPath", err)
	}
	nan := rectPath(3, 0, 0, 4, 4)
	nan.Subpaths[0].Curves[0].To.X = math.NaN()
	if err := w.AddPath(nan); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("NaN coordinate error = %v, want ErrInvalidPath", err)
	}
	mustAddWindingPath(t, w, rectPath(4, 0, 0, 4, 4))
	if err := w.AddPath(rectPath(4, 1, 1, 3, 3)); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("duplicate id error = %v, want ErrInvalidPath", err)
	}
	if stats := w.Stats(); stats.Paths != 1 {
		t.Fatalf("Stats.Paths after rejected duplicates = %d, want 1", stats.Paths)
	}
}

func TestFlattenRectangleProducesVerticalSpans(t *testing.T) {
	w := impl.NewPathFillWinding(windingConfig())
	mustWindingBegin(t, w, 1, 12, 10)
	mustAddWindingPath(t, w, rectPath(3, 0, 0, 10, 10))
	spans, err := w.Flatten(3)
	if err != nil {
		t.Fatalf("Flatten(3) failed: %v", err)
	}
	if len(spans) != 20 {
		t.Fatalf("span count = %d, want 20", len(spans))
	}
	if spans[0] != (impl.Span{PathID: 3, Subpath: 0, Row: 0, X: 10, Dir: 1, Order: 0}) {
		t.Fatalf("first span = %+v, want the right edge at x=10 with positive direction", spans[0])
	}
	if spans[1].Row != 0 || spans[1].X != 0 || spans[1].Dir != -1 {
		t.Fatalf("second span = %+v, want the left edge at x=0 with negative direction", spans[1])
	}
	for row := 0; row < 10; row++ {
		if got := countRowSpans(spans, row); got != 2 {
			t.Fatalf("row %d span count = %d, want 2", row, got)
		}
	}
	if filled := mustFillWinding(t, w, impl.RuleNonZero); filled != 1 {
		t.Fatalf("filled paths = %d, want 1", filled)
	}
	cov := mustResolveWinding(t, w)
	if cov.FrameID != 1 || cov.Width != 12 || cov.Height != 10 || len(cov.Pixels) != 120 {
		t.Fatalf("coverage header = %+v, want 12x10 frame 1", cov)
	}
	for _, p := range [][2]int{{5, 5}, {0, 0}, {9, 9}} {
		if inside, ok := w.Pixel(p[0], p[1]); !ok || !inside {
			t.Fatalf("Pixel(%d,%d) = %v/%v, want inside", p[0], p[1], inside, ok)
		}
	}
	for _, p := range [][2]int{{10, 5}, {11, 5}} {
		if inside, ok := w.Pixel(p[0], p[1]); !ok || inside {
			t.Fatalf("Pixel(%d,%d) = %v/%v, want outside", p[0], p[1], inside, ok)
		}
	}
	if value, ok := w.Template(5, 5); !ok || value != -1 {
		t.Fatalf("Template(5,5) = %d/%v, want -1", value, ok)
	}
}

func TestUnclosedSubpathFillsAsClosed(t *testing.T) {
	w := impl.NewPathFillWinding(windingConfig())
	mustWindingBegin(t, w, 1, 12, 10)
	path := impl.Path{ID: 9, Subpaths: []impl.Subpath{{
		Start: impl.Pt{X: 0, Y: 0},
		Curves: []impl.Curve{
			{Op: impl.OpLine, To: impl.Pt{X: 10, Y: 0}},
			{Op: impl.OpLine, To: impl.Pt{X: 5, Y: 10}},
		},
		Closed: false,
	}}}
	mustAddWindingPath(t, w, path)
	spans, err := w.Flatten(9)
	if err != nil {
		t.Fatalf("Flatten(9) failed: %v", err)
	}
	if len(spans) != 20 {
		t.Fatalf("span count = %d, want 20 including the implicit closing edge", len(spans))
	}
	mustFillWinding(t, w, impl.RuleNonZero)
	for _, p := range [][2]int{{0, 0}, {5, 1}, {9, 0}} {
		if inside, ok := w.Pixel(p[0], p[1]); !ok || !inside {
			t.Fatalf("Pixel(%d,%d) = %v/%v, want inside the closed triangle", p[0], p[1], inside, ok)
		}
	}
	for _, p := range [][2]int{{0, 1}, {4, 9}, {5, 9}} {
		if inside, ok := w.Pixel(p[0], p[1]); !ok || inside {
			t.Fatalf("Pixel(%d,%d) = %v/%v, want outside the closed triangle", p[0], p[1], inside, ok)
		}
	}
}

func TestZeroLengthSegmentsProduceNoSpans(t *testing.T) {
	w := impl.NewPathFillWinding(windingConfig())
	mustWindingBegin(t, w, 1, 8, 8)
	path := impl.Path{ID: 5, Subpaths: []impl.Subpath{{
		Start: impl.Pt{X: 2, Y: 2},
		Curves: []impl.Curve{
			{Op: impl.OpLine, To: impl.Pt{X: 2, Y: 2}},
			{Op: impl.OpLine, To: impl.Pt{X: 6, Y: 2}},
			{Op: impl.OpLine, To: impl.Pt{X: 6, Y: 2}},
		},
		Closed: true,
	}}}
	mustAddWindingPath(t, w, path)
	spans, err := w.Flatten(5)
	if err != nil {
		t.Fatalf("Flatten(5) failed: %v", err)
	}
	if len(spans) != 0 {
		t.Fatalf("span count = %d, want 0 for zero height segments", len(spans))
	}
	if filled := mustFillWinding(t, w, impl.RuleNonZero); filled != 1 {
		t.Fatalf("filled paths = %d, want the empty path recorded as filled", filled)
	}
	cov := mustResolveWinding(t, w)
	for i, inside := range cov.Pixels {
		if inside {
			t.Fatalf("pixel %d is inside, want empty coverage", i)
		}
	}
	if stats := w.Stats(); stats.Spans != 0 || stats.Covered != 0 {
		t.Fatalf("Stats = %+v, want zero spans and zero covered pixels", stats)
	}
}

func TestNestedContoursDifferByFillRule(t *testing.T) {
	build := func() *impl.PathFillWinding {
		w := impl.NewPathFillWinding(windingConfig())
		mustWindingBegin(t, w, 1, 12, 12)
		path := impl.Path{ID: 1, Subpaths: []impl.Subpath{
			rectPath(0, 0, 0, 10, 10).Subpaths[0],
			rectPath(0, 3, 3, 7, 7).Subpaths[0],
		}}
		mustAddWindingPath(t, w, path)
		return w
	}
	nonZero := build()
	mustFillWinding(t, nonZero, impl.RuleNonZero)
	if inside, ok := nonZero.Pixel(5, 5); !ok || !inside {
		t.Fatalf("non-zero rule Pixel(5,5) = %v/%v, want the inner area filled", inside, ok)
	}
	if inside, ok := nonZero.Pixel(1, 1); !ok || !inside {
		t.Fatalf("non-zero rule Pixel(1,1) = %v/%v, want the ring filled", inside, ok)
	}
	if value, ok := nonZero.Template(5, 5); !ok || value != -2 {
		t.Fatalf("non-zero Template(5,5) = %d/%v, want -2", value, ok)
	}
	evenOdd := build()
	mustFillWinding(t, evenOdd, impl.RuleEvenOdd)
	if inside, ok := evenOdd.Pixel(5, 5); !ok || inside {
		t.Fatalf("even-odd Pixel(5,5) = %v/%v, want the inner area left empty", inside, ok)
	}
	if inside, ok := evenOdd.Pixel(1, 1); !ok || !inside {
		t.Fatalf("even-odd Pixel(1,1) = %v/%v, want the ring filled", inside, ok)
	}
}

func TestOppositeContoursCancelUnderNonZero(t *testing.T) {
	w := impl.NewPathFillWinding(windingConfig())
	mustWindingBegin(t, w, 1, 12, 12)
	path := impl.Path{ID: 2, Subpaths: []impl.Subpath{
		rectPath(0, 0, 0, 10, 10).Subpaths[0],
		reversedRectSubpath(0, 0, 10, 10),
	}}
	mustAddWindingPath(t, w, path)
	mustFillWinding(t, w, impl.RuleNonZero)
	if value, ok := w.Template(5, 5); !ok || value != 0 {
		t.Fatalf("Template(5,5) = %d/%v, want 0 after cancellation", value, ok)
	}
	if inside, ok := w.Pixel(5, 5); !ok || inside {
		t.Fatalf("Pixel(5,5) = %v/%v, want the cancelled area unfilled", inside, ok)
	}
}

func TestSpanBudgetRejectsWholePath(t *testing.T) {
	cfg := windingConfig()
	cfg.MaxSpansPerPath = 10
	w := impl.NewPathFillWinding(cfg)
	mustWindingBegin(t, w, 1, 12, 10)
	mustAddWindingPath(t, w, rectPath(7, 0, 0, 10, 10))
	spans, err := w.Flatten(7)
	if err != nil {
		t.Fatalf("Flatten(7) failed: %v", err)
	}
	if len(spans) != 0 {
		t.Fatalf("span count = %d, want 0 for an over budget path", len(spans))
	}
	if filled := mustFillWinding(t, w, impl.RuleNonZero); filled != 0 {
		t.Fatalf("filled paths = %d, want 0", filled)
	}
	if inside, ok := w.Pixel(5, 5); !ok || inside {
		t.Fatalf("Pixel(5,5) = %v/%v, want the rejected path unfilled", inside, ok)
	}
	if got := w.Rejected(); !reflect.DeepEqual(got, []int{7}) {
		t.Fatalf("Rejected = %v, want [7]", got)
	}
	if stats := w.Stats(); stats.Rejected != 1 {
		t.Fatalf("Stats.Rejected = %d, want 1", stats.Rejected)
	}
}

func TestPassBudgetDefersPathAndContinuesAfterFill(t *testing.T) {
	cfg := windingConfig()
	cfg.MaxPassesPerFrame = 20
	w := impl.NewPathFillWinding(cfg)
	mustWindingBegin(t, w, 1, 30, 10)
	mustAddWindingPath(t, w, rectPath(1, 0, 0, 10, 10))
	mustAddWindingPath(t, w, rectPath(2, 15, 0, 25, 10))
	if filled := mustFillWinding(t, w, impl.RuleNonZero); filled != 1 {
		t.Fatalf("first Fill filled = %d, want 1", filled)
	}
	if inside, ok := w.Pixel(5, 5); !ok || !inside {
		t.Fatalf("Pixel(5,5) = %v/%v, want the first path filled", inside, ok)
	}
	if inside, ok := w.Pixel(20, 5); !ok || inside {
		t.Fatalf("Pixel(20,5) = %v/%v, want the deferred path unfilled", inside, ok)
	}
	if stats := w.Stats(); stats.Deferred != 1 || stats.Passes != 20 {
		t.Fatalf("Stats after first Fill = %+v, want one deferred path and 20 passes", stats)
	}
	if filled := mustFillWinding(t, w, impl.RuleNonZero); filled != 1 {
		t.Fatalf("second Fill filled = %d, want 1", filled)
	}
	if inside, ok := w.Pixel(20, 5); !ok || !inside {
		t.Fatalf("Pixel(20,5) = %v/%v, want the second path filled", inside, ok)
	}
	if stats := w.Stats(); stats.Deferred != 0 || stats.Filled != 2 {
		t.Fatalf("Stats after second Fill = %+v, want no deferred path and two filled", stats)
	}
}

func TestCoverageIgnoresSubpathOrder(t *testing.T) {
	first := impl.NewPathFillWinding(windingConfig())
	mustWindingBegin(t, first, 1, 12, 12)
	mustAddWindingPath(t, first, impl.Path{ID: 1, Subpaths: []impl.Subpath{
		rectPath(0, 0, 0, 6, 6).Subpaths[0],
		rectPath(0, 4, 4, 10, 10).Subpaths[0],
	}})
	mustFillWinding(t, first, impl.RuleNonZero)
	want := mustResolveWinding(t, first)

	second := impl.NewPathFillWinding(windingConfig())
	mustWindingBegin(t, second, 1, 12, 12)
	mustAddWindingPath(t, second, impl.Path{ID: 1, Subpaths: []impl.Subpath{
		rectPath(0, 4, 4, 10, 10).Subpaths[0],
		rectPath(0, 0, 0, 6, 6).Subpaths[0],
	}})
	mustFillWinding(t, second, impl.RuleNonZero)
	got := mustResolveWinding(t, second)

	if !reflect.DeepEqual(got.Pixels, want.Pixels) {
		t.Fatalf("reversed subpath order changed the coverage plane")
	}
	if !reflect.DeepEqual(got.Template, want.Template) {
		t.Fatalf("reversed subpath order changed the winding template")
	}
}

func TestTemplateSaturationRejectsPath(t *testing.T) {
	cfg := windingConfig()
	cfg.TemplateBits = 3
	w := impl.NewPathFillWinding(cfg)
	mustWindingBegin(t, w, 1, 12, 10)
	for id := 1; id <= 5; id++ {
		mustAddWindingPath(t, w, rectPath(id, 0, 0, 10, 10))
	}
	if filled := mustFillWinding(t, w, impl.RuleNonZero); filled != 4 {
		t.Fatalf("filled paths = %d, want 4 before saturation", filled)
	}
	if value, ok := w.Template(5, 5); !ok || value != -4 {
		t.Fatalf("Template(5,5) = %d/%v, want -4 at the lower limit", value, ok)
	}
	if got := w.Rejected(); !reflect.DeepEqual(got, []int{5}) {
		t.Fatalf("Rejected = %v, want [5]", got)
	}
	if inside, ok := w.Pixel(5, 5); !ok || !inside {
		t.Fatalf("Pixel(5,5) = %v/%v, want the accepted paths to keep the area filled", inside, ok)
	}
}

func TestPreFrameAndUnselectedRuleErrors(t *testing.T) {
	w := impl.NewPathFillWinding(windingConfig())
	if _, err := w.Fill(impl.RuleNonZero); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("Fill before frame error = %v, want ErrNoFrame", err)
	}
	if err := w.AddPath(rectPath(1, 0, 0, 2, 2)); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("AddPath before frame error = %v, want ErrNoFrame", err)
	}
	if _, err := w.Resolve(); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("Resolve before frame error = %v, want ErrNoFrame", err)
	}
	mustWindingBegin(t, w, 1, 4, 4)
	if _, err := w.Resolve(); !errors.Is(err, impl.ErrNoRule) {
		t.Fatalf("Resolve before Fill error = %v, want ErrNoRule", err)
	}
	if _, ok := w.Pixel(0, 0); ok {
		t.Fatalf("Pixel before Resolve reported a resolved pixel")
	}
}

func TestSnapshotRestoreContinuesFill(t *testing.T) {
	cfg := windingConfig()
	cfg.MaxPassesPerFrame = 20
	uninterrupted := impl.NewPathFillWinding(cfg)
	mustWindingBegin(t, uninterrupted, 4, 30, 10)
	mustAddWindingPath(t, uninterrupted, rectPath(1, 0, 0, 10, 10))
	mustAddWindingPath(t, uninterrupted, rectPath(2, 15, 0, 25, 10))
	mustFillWinding(t, uninterrupted, impl.RuleNonZero)
	mustFillWinding(t, uninterrupted, impl.RuleNonZero)
	want := mustResolveWinding(t, uninterrupted)

	interrupted := impl.NewPathFillWinding(cfg)
	mustWindingBegin(t, interrupted, 4, 30, 10)
	mustAddWindingPath(t, interrupted, rectPath(1, 0, 0, 10, 10))
	mustAddWindingPath(t, interrupted, rectPath(2, 15, 0, 25, 10))
	mustFillWinding(t, interrupted, impl.RuleNonZero)
	data, err := interrupted.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPathFillWinding(impl.FillConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != cfg {
		t.Fatalf("restored config = %+v, want %+v", restored.Config(), cfg)
	}
	mustFillWinding(t, restored, impl.RuleNonZero)
	got := mustResolveWinding(t, restored)
	if !reflect.DeepEqual(got.Pixels, want.Pixels) || !reflect.DeepEqual(got.Template, want.Template) {
		t.Fatalf("restored fill differs from the uninterrupted fill")
	}
	if got, wantStats := restored.Stats(), uninterrupted.Stats(); got != wantStats {
		t.Fatalf("restored stats = %+v, want %+v", got, wantStats)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	w := impl.NewPathFillWinding(windingConfig())
	mustWindingBegin(t, w, 1, 8, 8)
	mustAddWindingPath(t, w, rectPath(1, 0, 0, 4, 4))
	mustFillWinding(t, w, impl.RuleNonZero)
	mustResolveWinding(t, w)
	before, ok := w.Pixel(1, 1)
	if !ok || !before {
		t.Fatalf("Pixel(1,1) before malformed restore = %v/%v, want inside", before, ok)
	}
	if err := w.Restore([]byte("not-a-winding-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	after, ok := w.Pixel(1, 1)
	if !ok || after != before {
		t.Fatalf("Pixel(1,1) after malformed restore = %v/%v, want %v", after, ok, before)
	}
}

func TestStatsAndReset(t *testing.T) {
	w := impl.NewPathFillWinding(windingConfig())
	mustWindingBegin(t, w, 1, 12, 10)
	mustAddWindingPath(t, w, rectPath(1, 0, 0, 10, 10))
	mustFillWinding(t, w, impl.RuleNonZero)
	mustResolveWinding(t, w)
	stats := w.Stats()
	want := impl.FillStats{FrameID: 1, Paths: 1, Filled: 1, Rejected: 0, Deferred: 0, Spans: 20, Passes: 20, Covered: 100}
	if stats != want {
		t.Fatalf("Stats = %+v, want %+v", stats, want)
	}
	w.Reset()
	if stats := w.Stats(); stats != (impl.FillStats{}) {
		t.Fatalf("Stats after Reset = %+v, want zero", stats)
	}
	if _, ok := w.Pixel(5, 5); ok {
		t.Fatalf("Pixel after Reset still reports a resolved frame")
	}
	if got := w.Config(); got != windingConfig() {
		t.Fatalf("Config after Reset = %+v, want %+v", got, windingConfig())
	}
	if got := w.Rejected(); len(got) != 0 {
		t.Fatalf("Rejected after Reset = %v, want empty", got)
	}
}
