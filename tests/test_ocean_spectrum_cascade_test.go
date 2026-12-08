package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch67-go-game-render-07"
)

func oceanConfig() impl.OceanConfig {
	return impl.OceanConfig{
		StepSeconds:           0.1,
		Gravity:               9.8,
		MaxCascades:           8,
		MaxWavesPerCascade:    16,
		MaxTransformsPerFrame: 8,
		MaxDisplacement:       4,
		Hysteresis:            0.1,
	}
}

func oceanCascade(index int, maxDistance, amplitude float64, waves ...impl.WaveSpec) impl.CascadeSpec {
	return impl.CascadeSpec{
		Index:       index,
		PatchSize:   1,
		MaxDistance: maxDistance,
		Amplitude:   amplitude,
		Waves:       waves,
	}
}

func oceanWave(kx, kz, amplitude, offset float64) impl.WaveSpec {
	return impl.WaveSpec{KX: kx, KZ: kz, Amplitude: amplitude, PhaseOffset: offset}
}

func mustOceanCascade(t *testing.T, o *impl.OceanSpectrumCascade, spec impl.CascadeSpec) {
	t.Helper()
	if err := o.AddCascade(spec); err != nil {
		t.Fatalf("AddCascade(%d) failed: %v", spec.Index, err)
	}
}

func mustOceanBegin(t *testing.T, o *impl.OceanSpectrumCascade, step int, distance float64) {
	t.Helper()
	if err := o.BeginStep(step, distance); err != nil {
		t.Fatalf("BeginStep(%d,%v) failed: %v", step, distance, err)
	}
}

func mustOceanAdvance(t *testing.T, o *impl.OceanSpectrumCascade) int {
	t.Helper()
	updated, err := o.Advance()
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	return updated
}

func wrapTwoPi(v float64) float64 {
	v = math.Mod(v, 2*math.Pi)
	if v < 0 {
		v += 2 * math.Pi
	}
	return v
}

func TestConfigAndCascadeValidation(t *testing.T) {
	badConfigs := []impl.OceanConfig{
		{StepSeconds: 0, Gravity: 9.8, MaxCascades: 1, MaxWavesPerCascade: 1, MaxTransformsPerFrame: 1, MaxDisplacement: 1, Hysteresis: 0.1},
		{StepSeconds: math.NaN(), Gravity: 9.8, MaxCascades: 1, MaxWavesPerCascade: 1, MaxTransformsPerFrame: 1, MaxDisplacement: 1, Hysteresis: 0.1},
		{StepSeconds: 0.1, Gravity: 0, MaxCascades: 1, MaxWavesPerCascade: 1, MaxTransformsPerFrame: 1, MaxDisplacement: 1, Hysteresis: 0.1},
		{StepSeconds: 0.1, Gravity: 9.8, MaxCascades: 0, MaxWavesPerCascade: 1, MaxTransformsPerFrame: 1, MaxDisplacement: 1, Hysteresis: 0.1},
		{StepSeconds: 0.1, Gravity: 9.8, MaxCascades: 1, MaxWavesPerCascade: 0, MaxTransformsPerFrame: 1, MaxDisplacement: 1, Hysteresis: 0.1},
		{StepSeconds: 0.1, Gravity: 9.8, MaxCascades: 1, MaxWavesPerCascade: 1, MaxTransformsPerFrame: 0, MaxDisplacement: 1, Hysteresis: 0.1},
		{StepSeconds: 0.1, Gravity: 9.8, MaxCascades: 1, MaxWavesPerCascade: 1, MaxTransformsPerFrame: 1, MaxDisplacement: 0, Hysteresis: 0.1},
		{StepSeconds: 0.1, Gravity: 9.8, MaxCascades: 1, MaxWavesPerCascade: 1, MaxTransformsPerFrame: 1, MaxDisplacement: 1, Hysteresis: 0},
		{StepSeconds: 0.1, Gravity: 9.8, MaxCascades: 1, MaxWavesPerCascade: 1, MaxTransformsPerFrame: 1, MaxDisplacement: 1, Hysteresis: 1},
	}
	for i, cfg := range badConfigs {
		o := impl.NewOceanSpectrumCascade(cfg)
		_ = o.AddCascade(oceanCascade(0, 100, 1, oceanWave(1, 0, 1, 0)))
		if err := o.BeginStep(1, 0); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("config case %d error = %v, want ErrInvalidConfig", i, err)
		}
	}
	o := impl.NewOceanSpectrumCascade(oceanConfig())
	badSpecs := []impl.CascadeSpec{
		oceanCascade(-1, 100, 1, oceanWave(1, 0, 1, 0)),
		oceanCascade(0, 0, 1, oceanWave(1, 0, 1, 0)),
		oceanCascade(0, 100, 0, oceanWave(1, 0, 1, 0)),
		oceanCascade(0, 100, math.NaN(), oceanWave(1, 0, 1, 0)),
		oceanCascade(0, 100, 1),
		{Index: 0, PatchSize: 1, MaxDistance: 100, Amplitude: 1, Waves: []impl.WaveSpec{}},
		oceanCascade(0, 100, 1, oceanWave(math.Inf(1), 0, 1, 0)),
	}
	for i, spec := range badSpecs {
		if err := o.AddCascade(spec); !errors.Is(err, impl.ErrInvalidCascade) {
			t.Fatalf("spec case %d error = %v, want ErrInvalidCascade", i, err)
		}
	}
	mustOceanCascade(t, o, oceanCascade(3, 100, 1, oceanWave(1, 0, 1, 0)))
	if got := o.Cascades(); got != 1 {
		t.Fatalf("Cascades = %d, want 1", got)
	}
	if err := o.AddCascade(oceanCascade(3, 100, 1, oceanWave(1, 0, 1, 0))); !errors.Is(err, impl.ErrInvalidCascade) {
		t.Fatalf("duplicate index error = %v, want ErrInvalidCascade", err)
	}
}

func TestCascadeBudgetAndWaveBudget(t *testing.T) {
	cfg := oceanConfig()
	cfg.MaxCascades = 1
	o := impl.NewOceanSpectrumCascade(cfg)
	mustOceanCascade(t, o, oceanCascade(0, 100, 1, oceanWave(1, 0, 1, 0)))
	if err := o.AddCascade(oceanCascade(1, 100, 1, oceanWave(1, 0, 1, 0))); !errors.Is(err, impl.ErrCascadeBudget) {
		t.Fatalf("second cascade error = %v, want ErrCascadeBudget", err)
	}
	cfg = oceanConfig()
	cfg.MaxWavesPerCascade = 1
	o = impl.NewOceanSpectrumCascade(cfg)
	if err := o.AddCascade(oceanCascade(0, 100, 1, oceanWave(1, 0, 1, 0), oceanWave(2, 0, 1, 0))); !errors.Is(err, impl.ErrInvalidCascade) {
		t.Fatalf("two waves error = %v, want ErrInvalidCascade", err)
	}
}

func TestBeginStepAndAdvanceOrdering(t *testing.T) {
	o := impl.NewOceanSpectrumCascade(oceanConfig())
	if err := o.BeginStep(1, 0); !errors.Is(err, impl.ErrNoCascades) {
		t.Fatalf("empty BeginStep error = %v, want ErrNoCascades", err)
	}
	mustOceanCascade(t, o, oceanCascade(0, 100, 1, oceanWave(1, 0, 1, 0)))
	if _, err := o.Advance(); !errors.Is(err, impl.ErrNoStep) {
		t.Fatalf("Advance before step error = %v, want ErrNoStep", err)
	}
	if err := o.BeginStep(0, 0); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("zero step error = %v, want ErrInvalidStep", err)
	}
	if err := o.BeginStep(1, -5); !errors.Is(err, impl.ErrInvalidDistance) {
		t.Fatalf("negative distance error = %v, want ErrInvalidDistance", err)
	}
	if err := o.BeginStep(1, math.NaN()); !errors.Is(err, impl.ErrInvalidDistance) {
		t.Fatalf("NaN distance error = %v, want ErrInvalidDistance", err)
	}
	mustOceanBegin(t, o, 5, 0)
	if err := o.BeginStep(5, 0); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("repeated step error = %v, want ErrInvalidStep", err)
	}
	if err := o.BeginStep(4, 0); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("decreasing step error = %v, want ErrInvalidStep", err)
	}
}

func TestAdvanceRunsOncePerStep(t *testing.T) {
	o := impl.NewOceanSpectrumCascade(oceanConfig())
	mustOceanCascade(t, o, oceanCascade(0, 100, 1, oceanWave(1, 0, 1, 0)))
	mustOceanBegin(t, o, 1, 0)
	if updated := mustOceanAdvance(t, o); updated != 1 {
		t.Fatalf("updated cascades = %d, want 1", updated)
	}
	if _, err := o.Advance(); !errors.Is(err, impl.ErrAlreadyAdvanced) {
		t.Fatalf("second Advance error = %v, want ErrAlreadyAdvanced", err)
	}
	mustOceanBegin(t, o, 2, 0)
	if updated := mustOceanAdvance(t, o); updated != 1 {
		t.Fatalf("updated cascades after new step = %d, want 1", updated)
	}
}

func TestPhaseAdvancesAndWraps(t *testing.T) {
	o := impl.NewOceanSpectrumCascade(oceanConfig())
	mustOceanCascade(t, o, oceanCascade(0, 1000, 1, oceanWave(2, 0, 1, 0)))
	mustOceanBegin(t, o, 1, 0)
	mustOceanAdvance(t, o)
	first, ok := o.Phase(0, 0)
	if !ok || first <= 0 || first >= 2*math.Pi {
		t.Fatalf("first phase = %v/%v, want a positive wrapped phase", first, ok)
	}
	mustOceanBegin(t, o, 2, 0)
	mustOceanAdvance(t, o)
	second, ok := o.Phase(0, 0)
	if !ok {
		t.Fatalf("Phase(0,0) missing after second step")
	}
	delta1 := wrapTwoPi(first)
	delta2 := wrapTwoPi(second - first)
	if math.Abs(delta1-delta2) > 1e-9 {
		t.Fatalf("phase increments differ: %v vs %v", delta1, delta2)
	}
	for step := 3; step <= 400; step++ {
		mustOceanBegin(t, o, step, 0)
		mustOceanAdvance(t, o)
		phase, ok := o.Phase(0, 0)
		if !ok || phase < 0 || phase >= 2*math.Pi {
			t.Fatalf("step %d phase = %v/%v, want wrapped inside one turn", step, phase, ok)
		}
	}
	final, _ := o.Phase(0, 0)
	want := wrapTwoPi(float64(400) * delta1)
	if math.Abs(wrapTwoPi(final-want)) > 1e-6 {
		t.Fatalf("final phase = %v, want %v after 400 steps", final, want)
	}
}

func TestDispersionOrdersByWaveNumber(t *testing.T) {
	cfg := oceanConfig()
	cfg.MaxTransformsPerFrame = 2
	o := impl.NewOceanSpectrumCascade(cfg)
	mustOceanCascade(t, o, oceanCascade(0, 100, 1, oceanWave(1, 0, 1, 0)))
	mustOceanCascade(t, o, oceanCascade(1, 100, 1, oceanWave(4, 0, 1, 0)))
	mustOceanBegin(t, o, 1, 0)
	if updated := mustOceanAdvance(t, o); updated != 2 {
		t.Fatalf("updated cascades = %d, want 2", updated)
	}
	slow, _ := o.Phase(0, 0)
	fast, _ := o.Phase(1, 0)
	if !(slow > 0 && fast > slow) {
		t.Fatalf("phases = %v and %v, want the larger wave number to advance faster", slow, fast)
	}
}

func TestSampleSumsWavesAtRest(t *testing.T) {
	o := impl.NewOceanSpectrumCascade(oceanConfig())
	mustOceanCascade(t, o, oceanCascade(0, 100, 1, oceanWave(0, 0, 0.5, 0), oceanWave(0, 0, 0.5, 0)))
	mustOceanBegin(t, o, 1, 0)
	for _, p := range [][2]float64{{0, 0}, {3.5, -2}, {-7, 4}} {
		sample, err := o.Sample(p[0], p[1])
		if err != nil {
			t.Fatalf("Sample(%v,%v) failed: %v", p[0], p[1], err)
		}
		if math.Abs(sample.Height-1) > 1e-9 {
			t.Fatalf("Sample(%v,%v).Height = %v, want 1", p[0], p[1], sample.Height)
		}
		if math.Abs(sample.DispX) > 1e-12 || math.Abs(sample.DispZ) > 1e-12 {
			t.Fatalf("Sample(%v,%v) displacement = %v/%v, want zero", p[0], p[1], sample.DispX, sample.DispZ)
		}
		if sample.Folded || sample.Foam != 0 {
			t.Fatalf("Sample(%v,%v) = %+v, want a flat unfurled sample", p[0], p[1], sample)
		}
	}
}

func TestZeroAmplitudeCascadeIsFlat(t *testing.T) {
	o := impl.NewOceanSpectrumCascade(oceanConfig())
	mustOceanCascade(t, o, oceanCascade(0, 100, 1, oceanWave(3, 4, 0, 0)))
	mustOceanBegin(t, o, 1, 0)
	mustOceanAdvance(t, o)
	sample, err := o.Sample(1.25, -0.75)
	if err != nil {
		t.Fatalf("Sample failed: %v", err)
	}
	if sample.Height != 0 || sample.DispX != 0 || sample.DispZ != 0 || sample.Foam != 0 || sample.Folded {
		t.Fatalf("sample = %+v, want all zero", sample)
	}
}

func TestSamplesAreDeterministic(t *testing.T) {
	build := func() *impl.OceanSpectrumCascade {
		cfg := oceanConfig()
		cfg.MaxTransformsPerFrame = 2
		o := impl.NewOceanSpectrumCascade(cfg)
		mustOceanCascade(t, o, oceanCascade(0, 50, 0.6, oceanWave(0.5, 0.2, 0.4, 0.3), oceanWave(0.1, -0.7, 0.2, 1.1)))
		mustOceanCascade(t, o, oceanCascade(1, 150, 0.4, oceanWave(1.5, 0.9, 0.3, 0.7)))
		for step := 1; step <= 4; step++ {
			mustOceanBegin(t, o, step, 40)
			mustOceanAdvance(t, o)
		}
		return o
	}
	first := build()
	second := build()
	for x := -1.0; x <= 1.0; x += 0.25 {
		for z := -1.0; z <= 1.0; z += 0.25 {
			a, err := first.Sample(x, z)
			if err != nil {
				t.Fatalf("first Sample(%v,%v) failed: %v", x, z, err)
			}
			b, err := second.Sample(x, z)
			if err != nil {
				t.Fatalf("second Sample(%v,%v) failed: %v", x, z, err)
			}
			if a != b {
				t.Fatalf("Sample(%v,%v) differs between identical runs: %+v vs %+v", x, z, a, b)
			}
		}
	}
}

func TestWeightHysteresisSequence(t *testing.T) {
	o := impl.NewOceanSpectrumCascade(oceanConfig())
	mustOceanCascade(t, o, oceanCascade(0, 100, 1, oceanWave(1, 0, 1, 0)))
	mustOceanCascade(t, o, oceanCascade(1, 200, 1, oceanWave(2, 0, 1, 0)))
	distances := []float64{90, 105, 120, 105, 90}
	want := []float64{1, 0.5, 0, 0, 1}
	for i, distance := range distances {
		mustOceanBegin(t, o, i+1, distance)
		got, ok := o.Weight(0)
		if !ok {
			t.Fatalf("Weight(0) missing at distance %v", distance)
		}
		if math.Abs(got-want[i]) > 1e-9 {
			t.Fatalf("distance %v weight = %v, want %v (sequence %v)", distance, got, want[i], distances)
		}
	}
}

func TestFarthestCascadeWeightStaysFull(t *testing.T) {
	o := impl.NewOceanSpectrumCascade(oceanConfig())
	mustOceanCascade(t, o, oceanCascade(0, 100, 1, oceanWave(1, 0, 1, 0)))
	mustOceanCascade(t, o, oceanCascade(1, 200, 1, oceanWave(2, 0, 1, 0)))
	mustOceanBegin(t, o, 1, 10000)
	if got, ok := o.Weight(0); !ok || got != 0 {
		t.Fatalf("near cascade weight at far distance = %v/%v, want 0", got, ok)
	}
	if got, ok := o.Weight(1); !ok || got != 1 {
		t.Fatalf("farthest cascade weight at far distance = %v/%v, want 1", got, ok)
	}
}

func TestTransformBudgetRotatesCascades(t *testing.T) {
	cfg := oceanConfig()
	cfg.MaxTransformsPerFrame = 1
	o := impl.NewOceanSpectrumCascade(cfg)
	for index := 0; index < 3; index++ {
		mustOceanCascade(t, o, oceanCascade(index, 100, 1, oceanWave(float64(index+1), 0, 1, 0)))
	}
	seen := []int{}
	for step := 1; step <= 3; step++ {
		mustOceanBegin(t, o, step, 0)
		if updated := mustOceanAdvance(t, o); updated != 1 {
			t.Fatalf("step %d updated cascades = %d, want 1", step, updated)
		}
		count := 0
		for index := 0; index < 3; index++ {
			updated, ok := o.Updated(index)
			if !ok {
				t.Fatalf("Updated(%d) missing", index)
			}
			if updated {
				count++
				seen = append(seen, index)
			}
		}
		if count != 1 {
			t.Fatalf("step %d marked %d cascades updated, want 1", step, count)
		}
	}
	if seen[0] != 0 || seen[1] != 1 || seen[2] != 2 {
		t.Fatalf("updated order = %v, want the budget to rotate across cascades", seen)
	}
	if stats := o.Stats(); stats.Transforms != 3 || stats.Skipped != 6 {
		t.Fatalf("Stats = %+v, want 3 transforms and 6 skipped", stats)
	}
}

func TestFoldingClampsDisplacementAndAddsFoam(t *testing.T) {
	cfg := oceanConfig()
	cfg.MaxDisplacement = 0.5
	o := impl.NewOceanSpectrumCascade(cfg)
	mustOceanCascade(t, o, oceanCascade(0, 100, 10, oceanWave(2*math.Pi, 0, 10, 0)))
	mustOceanBegin(t, o, 1, 0)
	folded := 0
	for x := 0.0; x <= 1.0; x += 0.02 {
		sample, err := o.Sample(x, 0)
		if err != nil {
			t.Fatalf("Sample(%v,0) failed: %v", x, err)
		}
		if sample.Folded {
			folded++
			if sample.Foam <= 0 {
				t.Fatalf("x=%v folded sample has foam %v, want positive", x, sample.Foam)
			}
			if math.Abs(sample.DispX) > cfg.MaxDisplacement+1e-9 || math.Abs(sample.DispZ) > cfg.MaxDisplacement+1e-9 {
				t.Fatalf("x=%v folded displacement = %v/%v, want clamped", x, sample.DispX, sample.DispZ)
			}
		} else if sample.Foam != 0 {
			t.Fatalf("x=%v unfolded sample has foam %v, want zero", x, sample.Foam)
		}
		if flag, ok := o.Folded(x, 0); !ok || flag != sample.Folded {
			t.Fatalf("Folded(%v,0) = %v/%v, want %v", x, flag, ok, sample.Folded)
		}
	}
	if folded == 0 {
		t.Fatalf("no folded samples in a strongly folded wave field")
	}
}

func TestSnapshotRestoreContinuesPhase(t *testing.T) {
	cfg := oceanConfig()
	cfg.MaxTransformsPerFrame = 2
	build := func() *impl.OceanSpectrumCascade {
		o := impl.NewOceanSpectrumCascade(cfg)
		mustOceanCascade(t, o, oceanCascade(0, 60, 0.7, oceanWave(0.8, 0.3, 0.5, 0.2), oceanWave(0.2, -0.5, 0.3, 0.9)))
		mustOceanCascade(t, o, oceanCascade(1, 160, 0.3, oceanWave(1.7, 1.1, 0.2, 0.4)))
		for step := 1; step <= 5; step++ {
			mustOceanBegin(t, o, step, 55)
			mustOceanAdvance(t, o)
		}
		return o
	}
	uninterrupted := build()
	data, err := uninterrupted.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if _, err := uninterrupted.Snapshot(); err != nil {
		t.Fatalf("second Snapshot failed: %v", err)
	}
	restored := impl.NewOceanSpectrumCascade(impl.OceanConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != cfg {
		t.Fatalf("restored config = %+v, want %+v", restored.Config(), cfg)
	}
	for step := 6; step <= 9; step++ {
		for _, o := range []*impl.OceanSpectrumCascade{uninterrupted, restored} {
			mustOceanBegin(t, o, step, 55)
			mustOceanAdvance(t, o)
		}
	}
	for _, p := range [][2]float64{{0, 0}, {1.3, -0.4}, {-2.1, 0.8}} {
		want, err := uninterrupted.Sample(p[0], p[1])
		if err != nil {
			t.Fatalf("uninterrupted Sample failed: %v", err)
		}
		got, err := restored.Sample(p[0], p[1])
		if err != nil {
			t.Fatalf("restored Sample failed: %v", err)
		}
		if math.Abs(got.Height-want.Height) > 1e-9 || math.Abs(got.DispX-want.DispX) > 1e-9 || math.Abs(got.DispZ-want.DispZ) > 1e-9 {
			t.Fatalf("restored sample at %v = %+v, want %+v", p, got, want)
		}
	}
	if restored.Stats() != uninterrupted.Stats() {
		t.Fatalf("restored stats = %+v, want %+v", restored.Stats(), uninterrupted.Stats())
	}
}

func TestMalformedSnapshotAndReset(t *testing.T) {
	o := impl.NewOceanSpectrumCascade(oceanConfig())
	mustOceanCascade(t, o, oceanCascade(0, 100, 1, oceanWave(0.5, 0.5, 1, 0)))
	mustOceanBegin(t, o, 3, 10)
	mustOceanAdvance(t, o)
	before, err := o.Sample(0.5, 0.5)
	if err != nil {
		t.Fatalf("Sample before malformed restore failed: %v", err)
	}
	if err := o.Restore([]byte("not-an-ocean-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := o.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	after, err := o.Sample(0.5, 0.5)
	if err != nil || after != before {
		t.Fatalf("sample after malformed restore = %+v/%v, want %+v", after, err, before)
	}
	o.Reset()
	if got := o.Cascades(); got != 0 {
		t.Fatalf("Cascades after Reset = %d, want 0", got)
	}
	if got := o.Step(); got != 0 {
		t.Fatalf("Step after Reset = %d, want 0", got)
	}
	if got := o.Stats(); got != (impl.OceanStats{}) {
		t.Fatalf("Stats after Reset = %+v, want zero", got)
	}
	if _, err := o.Sample(0, 0); !errors.Is(err, impl.ErrNoCascades) {
		t.Fatalf("Sample after Reset error = %v, want ErrNoCascades", err)
	}
	if _, err := o.Advance(); !errors.Is(err, impl.ErrNoStep) {
		t.Fatalf("Advance after Reset error = %v, want ErrNoStep", err)
	}
}
