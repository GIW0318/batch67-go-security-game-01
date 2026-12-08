package task

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-game-render-02"
)

func acceptanceAcceptanceConfig() impl.SheenConfig {
	return impl.SheenConfig{
		MaxTaps:           8,
		MaxMaterials:      16,
		CoverageLevels:    8,
		CoverageThreshold: 0.5,
		Hysteresis:        0.1,
	}
}

func acceptanceWhiteLight() impl.Vec3 {
	return impl.Vec3{X: 1, Y: 1, Z: 1}
}

func acceptanceStandardInput(materialID string, uv impl.Vec2, view impl.Vec3, coverage float64, generation int) impl.ShadeInput {
	return impl.ShadeInput{
		MaterialID:     materialID,
		FiberUV:        uv,
		DU:             impl.Vec3{X: 1},
		DV:             impl.Vec3{Y: 1},
		Normal:         impl.Vec3{Z: 1},
		View:           view,
		Light:          impl.Vec3{Z: 1},
		LightColor:     acceptanceWhiteLight(),
		Coverage:       coverage,
		PageGeneration: generation,
	}
}

func acceptanceCoverage(rng *rand.Rand, index int) float64 {
	switch index % 12 {
	case 0:
		return rng.Float64() * 0.049999
	case 1:
		return 0
	case 2:
		return 0.05
	case 3:
		return 1
	case 4:
		return math.SmallestNonzeroFloat64
	default:
		return rng.Float64()
	}
}

func acceptanceRandomHemisphere(rng *rand.Rand) impl.Vec3 {
	z := 0.03 + rng.Float64()*0.97
	azimuth := rng.Float64() * 2 * math.Pi
	radial := math.Sqrt(math.Max(0, 1-z*z))
	return impl.Vec3{X: radial * math.Cos(azimuth), Y: radial * math.Sin(azimuth), Z: z}
}

func TestAcceptanceFiftyThousandPixelBudgetAndEnergy(t *testing.T) {
	const sampleCount = 50000

	c := impl.NewClothSheenFiber(acceptanceAcceptanceConfig())
	for i := 0; i < 8; i++ {
		material := impl.ClothMaterial{
			ID:            fmt.Sprintf("cloth-%02d", i),
			BaseColor:     impl.Vec3{X: 0.55 + 0.05*float64(i), Y: 0.62 + 0.03*float64(i), Z: 0.70 + 0.02*float64(i)},
			SheenColor:    acceptanceWhiteLight(),
			SheenStrength: 0.4 + 0.15*float64(i),
			Roughness:     0.10 + 0.10*float64(i),
			Opacity:       0.25 + 0.09*float64(i),
		}
		if err := c.RegisterMaterial(material); err != nil {
			t.Fatalf("register acceptance material %d: %v", i, err)
		}
	}

	const pageSize = 32
	page := impl.FiberPage{Generation: 1, Width: pageSize, Height: pageSize, Fibers: make([]impl.Vec2, pageSize*pageSize)}
	for y := 0; y < pageSize; y++ {
		for x := 0; x < pageSize; x++ {
			angle := float64(x)/pageSize*2*math.Pi + float64(y)/pageSize*math.Pi
			page.Fibers[y*pageSize+x] = impl.Vec2{X: math.Cos(angle), Y: math.Sin(angle)}
		}
	}
	mustPublish(t, c, page)

	rng := rand.New(rand.NewSource(7434802))
	var tapViolations, lowCoverageViolations, shareViolations, colorViolations, nonFiniteResults int
	maxTaps := 0
	lowCoverageSamples := 0
	var worstShareError float64
	var firstColorViolation string

	for sample := 0; sample < sampleCount; sample++ {
		coverage := acceptanceCoverage(rng, sample)
		if coverage < 0.05 {
			lowCoverageSamples++
		}

		uv := impl.Vec2{X: rng.Float64(), Y: rng.Float64()}
		if sample%1000 == 0 {
			uv = impl.Vec2{}
		}
		if sample%1000 == 1 {
			uv = impl.Vec2{X: 0.999999, Y: 0.999999}
		}

		lightColor := impl.Vec3{
			X: 0.35 + 0.65*rng.Float64(),
			Y: 0.35 + 0.65*rng.Float64(),
			Z: 0.35 + 0.65*rng.Float64(),
		}
		input := acceptanceStandardInput(
			fmt.Sprintf("cloth-%02d", sample%8),
			uv,
			acceptanceRandomHemisphere(rng),
			coverage,
			1,
		)
		input.Light = acceptanceRandomHemisphere(rng)
		input.LightColor = lightColor

		result, err := c.Shade(input)
		if err != nil {
			t.Fatalf("sample %d Shade failed: %v input=%+v", sample, err, input)
		}

		if result.Taps > maxTaps {
			maxTaps = result.Taps
		}
		if result.Taps < 1 || result.Taps > 8 {
			tapViolations++
		}
		if coverage < 0.05 && result.Taps != 1 {
			lowCoverageViolations++
		}

		shareSum := result.SheenShare + result.DiffuseShare
		shareError := math.Abs(shareSum - 1)
		if shareError > worstShareError {
			worstShareError = shareError
		}
		if !acceptanceFiniteFloat(result.SheenShare) || !acceptanceFiniteFloat(result.DiffuseShare) ||
			result.SheenShare < 0 || result.SheenShare > 1 ||
			result.DiffuseShare < 0 || result.DiffuseShare > 1 ||
			shareError > 1e-6 {
			shareViolations++
		}

		colorChannels := [3]float64{result.Color.X, result.Color.Y, result.Color.Z}
		incidentChannels := [3]float64{lightColor.X, lightColor.Y, lightColor.Z}
		for channel := 0; channel < 3; channel++ {
			if !acceptanceFiniteFloat(colorChannels[channel]) {
				nonFiniteResults++
				continue
			}
			if colorChannels[channel] > incidentChannels[channel]+1e-12 {
				colorViolations++
				if firstColorViolation == "" {
					firstColorViolation = fmt.Sprintf("sample=%d channel=%d color=%v incident=%v result=%+v",
						sample, channel, colorChannels[channel], incidentChannels[channel], result.Color)
				}
			}
		}
	}

	t.Logf("samples=%d low_coverage=%d max_taps=%d worst_share_error=%.3e",
		sampleCount, lowCoverageSamples, maxTaps, worstShareError)
	t.Logf("violations taps=%d low_coverage=%d shares=%d color=%d non_finite=%d",
		tapViolations, lowCoverageViolations, shareViolations, colorViolations, nonFiniteResults)
	if firstColorViolation != "" {
		t.Logf("first color violation: %s", firstColorViolation)
	}

	if tapViolations != 0 || lowCoverageViolations != 0 || shareViolations != 0 ||
		colorViolations != 0 || nonFiniteResults != 0 {
		t.Fatalf("acceptance thresholds failed: taps=%d low=%d shares=%d color=%d nonfinite=%d",
			tapViolations, lowCoverageViolations, shareViolations, colorViolations, nonFiniteResults)
	}
}

func TestAcceptanceFiberRotationBandAngle(t *testing.T) {
	for _, coverage := range []float64{0.1, 0.95} {
		c := impl.NewClothSheenFiber(acceptanceAcceptanceConfig())
		if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
			t.Fatalf("register velvet: %v", err)
		}
		mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
		axisBefore := acceptanceBandAxis(t, c, coverage)

		mustPublish(t, c, uniformPage(2, 2, 2, impl.Vec2{Y: 1}))
		axisAfter := acceptanceBandAxis(t, c, coverage)

		rotation := math.Mod(axisAfter-axisBefore+180, 180)
		if rotation < 0 {
			rotation += 180
		}
		errorDegrees := math.Abs(rotation - 90)
		t.Logf("coverage=%.2f band_axis_before=%.6f after=%.6f rotation=%.6f error=%.6f degrees",
			coverage, axisBefore, axisAfter, rotation, errorDegrees)
		if errorDegrees > 2 {
			t.Fatalf("fiber rotation error %.6f degrees exceeds 2", errorDegrees)
		}
	}
}

func acceptanceBandAxis(t *testing.T, c *impl.ClothSheenFiber, coverage float64) float64 {
	t.Helper()
	const steps = 1440
	responses := make([]float64, steps)
	generation := c.PageGeneration()

	for step := 0; step < steps; step++ {
		theta := 2 * math.Pi * float64(step) / float64(steps)
		view := impl.Vec3{X: 0.6 * math.Cos(theta), Y: 0.6 * math.Sin(theta), Z: 0.8}
		result, err := c.Shade(acceptanceStandardInput("velvet", impl.Vec2{X: 0.5, Y: 0.5}, view, coverage, generation))
		if err != nil {
			t.Fatalf("band sweep step %d: %v", step, err)
		}
		responses[step] = result.SheenShare
	}

	var real, imaginary float64
	for step, response := range responses {
		theta := 2 * math.Pi * float64(step) / float64(steps)
		real += response * math.Cos(2*theta)
		imaginary += response * math.Sin(2*theta)
	}
	phase := math.Atan2(imaginary, real)
	axis := math.Mod((phase/2)*(180/math.Pi), 180)
	if axis < 0 {
		axis += 180
	}
	return axis
}

func TestAcceptanceConcurrentOnlineStress(t *testing.T) {
	cfg := defaultSheenConfig()
	cfg.MaxMaterials = 8
	c := impl.NewClothSheenFiber(cfg)
	for i := 0; i < 4; i++ {
		if err := c.RegisterMaterial(clothMaterial(fmt.Sprintf("stress-%d", i))); err != nil {
			t.Fatalf("register stress material %d: %v", i, err)
		}
	}
	mustPublish(t, c, uniformPage(1, 4, 4, impl.Vec2{X: 1}))

	var failures atomic.Int64
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 400; i++ {
			direction := impl.Vec2{X: 1}
			if i%2 == 1 {
				direction = impl.Vec2{Y: 1}
			}
			page := uniformPage(2+i, 4, 4, direction)
			if err := c.PublishPage(page); err != nil {
				failures.Add(1)
				return
			}
		}
	}()

	for reader := 0; reader < 12; reader++ {
		wg.Add(1)
		go func(reader int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(7434800 + reader)))
			for i := 0; i < 150; i++ {
				generation := c.PageGeneration()
				coverage := rng.Float64()
				if i%37 == 0 {
					coverage = 0.01
				}
				input := acceptanceStandardInput(
					fmt.Sprintf("stress-%d", reader%4),
					impl.Vec2{X: rng.Float64(), Y: rng.Float64()},
					acceptanceRandomHemisphere(rng),
					coverage,
					generation,
				)
				result, err := c.Shade(input)
				if err != nil {
					failures.Add(1)
					continue
				}
				if result.Taps < 1 || result.Taps > 8 ||
					!acceptanceFiniteFloat(result.SheenShare) || !acceptanceFiniteFloat(result.DiffuseShare) ||
					math.Abs(result.SheenShare+result.DiffuseShare-1) > 1e-6 ||
					result.Color.X < 0 || result.Color.Y < 0 || result.Color.Z < 0 ||
					!acceptanceFiniteFloat(result.Color.X) || !acceptanceFiniteFloat(result.Color.Y) || !acceptanceFiniteFloat(result.Color.Z) {
					failures.Add(1)
				}
			}
		}(reader)
	}

	for snapshotter := 0; snapshotter < 2; snapshotter++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				data, err := c.Snapshot()
				if err != nil {
					failures.Add(1)
					return
				}
				if len(data) == 0 {
					failures.Add(1)
				}
				_ = c.Stats()
				_, _ = c.CoverageLevel("stress-0")
			}
		}()
	}

	for updater := 0; updater < 4; updater++ {
		wg.Add(1)
		go func(updater int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(7434810 + updater)))
			for i := 0; i < 200; i++ {
				materialID := fmt.Sprintf("stress-%d", updater%4)
				if _, err := c.AdvanceCoverage(materialID, rng.Float64()); err != nil {
					failures.Add(1)
					return
				}
			}
		}(updater)
	}

	wg.Wait()
	if failures.Load() != 0 {
		t.Fatalf("concurrent stress observed %d failures", failures.Load())
	}
	stats := c.Stats()
	if stats.Shaded < 1800 {
		t.Fatalf("stress shaded=%d, want at least 1800", stats.Shaded)
	}
	t.Logf("stress stats=%+v", stats)
}

func TestAcceptanceConcurrentSnapshotRestoreInterleaving(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(clothMaterial("restore-race")); err != nil {
		t.Fatalf("register: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 4, 4, impl.Vec2{X: 1}))

	var failures atomic.Int64
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 250; i++ {
			direction := impl.Vec2{X: 1}
			if i%2 == 1 {
				direction = impl.Vec2{Y: 1}
			}
			if err := c.PublishPage(uniformPage(2+i, 4, 4, direction)); err != nil {
				failures.Add(1)
				return
			}
		}
	}()

	for reader := 0; reader < 8; reader++ {
		wg.Add(1)
		go func(reader int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(7434820 + reader)))
			for i := 0; i < 100; i++ {
				generation := c.PageGeneration()
				input := acceptanceStandardInput("restore-race", impl.Vec2{X: 0.5, Y: 0.5},
					acceptanceRandomHemisphere(rng), rng.Float64(), generation)
				if _, err := c.Shade(input); err != nil {
					failures.Add(1)
				}
			}
		}(reader)
	}

	for restorer := 0; restorer < 2; restorer++ {
		wg.Add(1)
		go func(restorer int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				data, err := c.Snapshot()
				if err != nil {
					failures.Add(1)
					return
				}
				if i%2 == 0 {
					if err := c.Restore(data); err != nil {
						failures.Add(1)
						return
					}
				} else if err := c.Restore([]byte("malformed-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
					failures.Add(1)
					return
				}
				if _, err := c.CoverageLevel("restore-race"); err != nil {
					failures.Add(1)
				}
			}
		}(restorer)
	}

	wg.Wait()
	if failures.Load() != 0 {
		t.Fatalf("snapshot/restore interleaving observed %d failures", failures.Load())
	}
}

func TestAcceptanceBoundaryEdgesAndSnapshotAtomicity(t *testing.T) {
	c := impl.NewClothSheenFiber(acceptanceAcceptanceConfig())
	material := clothMaterial("edge")
	if err := c.RegisterMaterial(material); err != nil {
		t.Fatalf("register edge material: %v", err)
	}

	page := uniformPage(7, 2, 2, impl.Vec2{X: 1})
	firstDirection := page.Fibers[0]
	mustPublish(t, c, page)
	page.Fibers[0] = impl.Vec2{Y: 1}

	got, err := c.FiberDirection(impl.Vec2{X: 0.1, Y: 0.1})
	if err != nil || got != firstDirection {
		t.Fatalf("mutated page or lookup = %v/%v, want %v", got, err, firstDirection)
	}

	outsideUVs := []impl.Vec2{
		{X: math.NaN(), Y: 0.5},
		{X: 0.5, Y: math.Inf(1)},
		{X: 1, Y: 0.5},
		{X: -0.1, Y: 0.5},
	}
	for _, uv := range outsideUVs {
		if _, err := c.FiberDirection(uv); !errors.Is(err, impl.ErrOutsidePage) {
			t.Fatalf("FiberDirection(%+v) error = %v, want ErrOutsidePage", uv, err)
		}
	}

	for _, coverage := range []float64{-0.01, math.NaN(), math.Inf(1), math.Inf(-1)} {
		input := acceptanceStandardInput("edge", impl.Vec2{X: 0.5, Y: 0.5}, impl.Vec3{Z: 1}, coverage, 7)
		if _, err := c.Shade(input); !errors.Is(err, impl.ErrBadCoverage) {
			t.Fatalf("coverage %v Shade error = %v, want ErrBadCoverage", coverage, err)
		}
	}

	if err := c.RegisterMaterial(clothMaterial("edge")); !errors.Is(err, impl.ErrDuplicateMaterial) {
		t.Fatalf("duplicate registration error = %v, want ErrDuplicateMaterial", err)
	}

	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	beforeBadRestore := c.Stats()
	if err := c.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore([]byte("broken snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken restore error = %v, want ErrBadSnapshot", err)
	}
	if after := c.Stats(); after != beforeBadRestore {
		t.Fatalf("state changed after rejected restore: before=%+v after=%+v", beforeBadRestore, after)
	}
	if err := c.Restore(append([]byte(nil), data...)); err != nil {
		t.Fatalf("valid restore: %v", err)
	}
	if restoredStats := c.Stats(); restoredStats != beforeBadRestore {
		t.Fatalf("restored stats %+v != snapshot stats %+v", restoredStats, beforeBadRestore)
	}
}

func TestAcceptanceFiftyThousandDefaultConfigBudget(t *testing.T) {
	const sampleCount = 50000
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(clothMaterial("default-white")); err != nil {
		t.Fatalf("register default material: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 16, 16, impl.Vec2{X: 1}))

	rng := rand.New(rand.NewSource(7434811))
	var tapViolations, lowCoverageViolations, shareViolations, colorViolations int
	maxTaps := 0
	var worstShareError float64

	for sample := 0; sample < sampleCount; sample++ {
		coverage := acceptanceCoverage(rng, sample)
		uv := impl.Vec2{X: rng.Float64(), Y: rng.Float64()}
		input := acceptanceStandardInput("default-white", uv, acceptanceRandomHemisphere(rng), coverage, 1)
		result, err := c.Shade(input)
		if err != nil {
			t.Fatalf("default sample %d: %v", sample, err)
		}

		if result.Taps > maxTaps {
			maxTaps = result.Taps
		}
		if result.Taps < 1 || result.Taps > 8 {
			tapViolations++
		}
		if coverage < 0.05 && result.Taps != 1 {
			lowCoverageViolations++
		}
		error := math.Abs(result.SheenShare + result.DiffuseShare - 1)
		worstShareError = math.Max(worstShareError, error)
		if error > 1e-6 || result.SheenShare < 0 || result.SheenShare > 1 {
			shareViolations++
		}
		if result.Color.X > 1+1e-12 || result.Color.Y > 1+1e-12 || result.Color.Z > 1+1e-12 ||
			result.Color.X < 0 || result.Color.Y < 0 || result.Color.Z < 0 {
			colorViolations++
		}
	}

	t.Logf("default-config samples=%d max_taps=%d worst_share_error=%.3e violations taps=%d low=%d shares=%d color=%d",
		sampleCount, maxTaps, worstShareError, tapViolations, lowCoverageViolations, shareViolations, colorViolations)
	if tapViolations != 0 || lowCoverageViolations != 0 || shareViolations != 0 || colorViolations != 0 {
		t.Fatalf("default 50k acceptance failed: taps=%d low=%d shares=%d color=%d",
			tapViolations, lowCoverageViolations, shareViolations, colorViolations)
	}
}

func TestAcceptanceTransparentGauzeOverDarkBase(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	gauze := clothMaterial("gauze")
	gauze.BaseColor = acceptanceWhiteLight()
	gauze.SheenColor = acceptanceWhiteLight()
	gauze.Opacity = 0.5
	if err := c.RegisterMaterial(gauze); err != nil {
		t.Fatalf("register gauze: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))

	view := impl.Vec3{Y: 0.6, Z: 0.8}
	result, err := c.Shade(acceptanceStandardInput("gauze", impl.Vec2{X: 0.5, Y: 0.5}, view, 0.9, 1))
	if err != nil {
		t.Fatalf("shade gauze: %v", err)
	}
	if math.Abs(result.SheenShare+result.DiffuseShare-1) > 1e-6 {
		t.Fatalf("gauze shares = %.12f + %.12f", result.SheenShare, result.DiffuseShare)
	}
	if result.SheenShare <= 0 {
		t.Fatalf("gauze sheen share = %v, want visible lobe", result.SheenShare)
	}
	for channel, value := range [3]float64{result.Color.X, result.Color.Y, result.Color.Z} {
		if value > 0.5+1e-12 {
			t.Fatalf("gauze channel %d = %.12f exceeds opacity*incident dark-back bound 0.5; result=%+v",
				channel, value, result.Color)
		}
	}
	t.Logf("gauze result=%+v shares=(%.9f,%.9f) taps=%d", result.Color, result.SheenShare, result.DiffuseShare, result.Taps)
}

func BenchmarkAcceptanceClothShade50k(b *testing.B) {
	c := impl.NewClothSheenFiber(acceptanceAcceptanceConfig())
	if err := c.RegisterMaterial(clothMaterial("bench")); err != nil {
		b.Fatal(err)
	}
	if err := c.PublishPage(uniformPage(1, 16, 16, impl.Vec2{X: 1})); err != nil {
		b.Fatal(err)
	}

	inputs := make([]impl.ShadeInput, 50000)
	rng := rand.New(rand.NewSource(7434899))
	for i := range inputs {
		coverage := rng.Float64()
		if i%20 == 0 {
			coverage = 0.01
		}
		inputs[i] = acceptanceStandardInput("bench", impl.Vec2{X: rng.Float64(), Y: rng.Float64()},
			acceptanceRandomHemisphere(rng), coverage, 1)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		for i := range inputs {
			if _, err := c.Shade(inputs[i]); err != nil {
				b.Fatalf("Shade %d: %v", i, err)
			}
		}
	}
}

func acceptanceFiniteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
