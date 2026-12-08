package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-render-02"
)

func defaultSheenConfig() impl.SheenConfig {
	return impl.SheenConfig{
		MaxTaps:           4,
		MaxMaterials:      8,
		CoverageLevels:    3,
		CoverageThreshold: 0.5,
		Hysteresis:        0.1,
	}
}

func clothMaterial(id string) impl.ClothMaterial {
	return impl.ClothMaterial{
		ID:            id,
		BaseColor:     impl.Vec3{X: 0.8, Y: 0.8, Z: 0.8},
		SheenColor:    impl.Vec3{X: 1, Y: 1, Z: 1},
		SheenStrength: 1,
		Roughness:     0.5,
		Opacity:       1,
	}
}

func uniformPage(generation, width, height int, dir impl.Vec2) impl.FiberPage {
	fibers := make([]impl.Vec2, width*height)
	for i := range fibers {
		fibers[i] = dir
	}
	return impl.FiberPage{Generation: generation, Width: width, Height: height, Fibers: fibers}
}

func mustPublish(t *testing.T, c *impl.ClothSheenFiber, page impl.FiberPage) {
	t.Helper()
	if err := c.PublishPage(page); err != nil {
		t.Fatalf("PublishPage(%d) failed: %v", page.Generation, err)
	}
}

func shadeView(t *testing.T, c *impl.ClothSheenFiber, materialID string, view impl.Vec3, coverage float64) impl.ShadeResult {
	t.Helper()
	result, err := c.Shade(impl.ShadeInput{
		MaterialID:     materialID,
		FiberUV:        impl.Vec2{X: 0.5, Y: 0.5},
		DU:             impl.Vec3{X: 1},
		DV:             impl.Vec3{Y: 1},
		Normal:         impl.Vec3{Z: 1},
		View:           view,
		Light:          impl.Vec3{Z: 1},
		LightColor:     impl.Vec3{X: 1, Y: 1, Z: 1},
		Coverage:       coverage,
		PageGeneration: c.PageGeneration(),
	})
	if err != nil {
		t.Fatalf("Shade failed: %v", err)
	}
	return result
}

func TestRegisterMaterialValidation(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(impl.ClothMaterial{ID: " "}); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("blank id error = %v, want ErrInvalidMaterial", err)
	}
	bad := clothMaterial("bad-color")
	bad.BaseColor.X = 1.5
	if err := c.RegisterMaterial(bad); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("out of range color error = %v, want ErrInvalidMaterial", err)
	}
	badRough := clothMaterial("bad-rough")
	badRough.Roughness = -0.2
	if err := c.RegisterMaterial(badRough); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("negative roughness error = %v, want ErrInvalidMaterial", err)
	}
	badOpacity := clothMaterial("bad-opacity")
	badOpacity.Opacity = math.NaN()
	if err := c.RegisterMaterial(badOpacity); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("non finite opacity error = %v, want ErrInvalidMaterial", err)
	}
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("valid registration failed: %v", err)
	}
	if err := c.RegisterMaterial(clothMaterial("velvet")); !errors.Is(err, impl.ErrDuplicateMaterial) {
		t.Fatalf("duplicate material error = %v, want ErrDuplicateMaterial", err)
	}
	if got := c.MaterialCount(); got != 1 {
		t.Fatalf("MaterialCount = %d, want 1", got)
	}
}

func TestMaterialLimit(t *testing.T) {
	cfg := defaultSheenConfig()
	cfg.MaxMaterials = 2
	c := impl.NewClothSheenFiber(cfg)
	for _, id := range []string{"a", "b"} {
		if err := c.RegisterMaterial(clothMaterial(id)); err != nil {
			t.Fatalf("register %q failed: %v", id, err)
		}
	}
	if err := c.RegisterMaterial(clothMaterial("c")); !errors.Is(err, impl.ErrMaterialLimit) {
		t.Fatalf("material over cap error = %v, want ErrMaterialLimit", err)
	}
	if got := c.MaterialCount(); got != 2 {
		t.Fatalf("MaterialCount = %d, want 2", got)
	}
}

func TestPublishPageValidationAndRegression(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.PublishPage(impl.FiberPage{Generation: 1}); !errors.Is(err, impl.ErrBadPage) {
		t.Fatalf("empty page error = %v, want ErrBadPage", err)
	}
	short := uniformPage(1, 2, 2, impl.Vec2{X: 1})
	short.Fibers = short.Fibers[:2]
	if err := c.PublishPage(short); !errors.Is(err, impl.ErrBadPage) {
		t.Fatalf("short page error = %v, want ErrBadPage", err)
	}
	nanPage := uniformPage(1, 2, 2, impl.Vec2{X: 1})
	nanPage.Fibers[3].Y = math.NaN()
	if err := c.PublishPage(nanPage); !errors.Is(err, impl.ErrBadPage) {
		t.Fatalf("non finite fiber error = %v, want ErrBadPage", err)
	}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	if err := c.PublishPage(uniformPage(1, 2, 2, impl.Vec2{Y: 1})); !errors.Is(err, impl.ErrGenerationRegression) {
		t.Fatalf("same generation error = %v, want ErrGenerationRegression", err)
	}
	if err := c.PublishPage(uniformPage(0, 2, 2, impl.Vec2{Y: 1})); !errors.Is(err, impl.ErrGenerationRegression) {
		t.Fatalf("older generation error = %v, want ErrGenerationRegression", err)
	}
	if got := c.PageGeneration(); got != 1 {
		t.Fatalf("PageGeneration = %d, want the previous page 1", got)
	}
	if dir, err := c.FiberDirection(impl.Vec2{X: 0.1, Y: 0.1}); err != nil || dir != (impl.Vec2{X: 1}) {
		t.Fatalf("bound page changed after rejected publishes: %v/%v", dir, err)
	}
}

func TestFiberDirectionLookup(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	page := impl.FiberPage{
		Generation: 4,
		Width:      2,
		Height:     2,
		Fibers: []impl.Vec2{
			{X: 1, Y: 0},
			{X: 0, Y: 1},
			{X: -1, Y: 0},
			{X: 0, Y: -1},
		},
	}
	mustPublish(t, c, page)
	cases := []struct {
		uv   impl.Vec2
		want impl.Vec2
	}{
		{impl.Vec2{X: 0.1, Y: 0.1}, impl.Vec2{X: 1, Y: 0}},
		{impl.Vec2{X: 0.9, Y: 0.1}, impl.Vec2{X: 0, Y: 1}},
		{impl.Vec2{X: 0.1, Y: 0.9}, impl.Vec2{X: -1, Y: 0}},
		{impl.Vec2{X: 0.9, Y: 0.9}, impl.Vec2{X: 0, Y: -1}},
	}
	for _, tc := range cases {
		got, err := c.FiberDirection(tc.uv)
		if err != nil || got != tc.want {
			t.Fatalf("FiberDirection(%v) = %v/%v, want %v", tc.uv, got, err, tc.want)
		}
	}
	if _, err := c.FiberDirection(impl.Vec2{X: 1, Y: 0.5}); !errors.Is(err, impl.ErrOutsidePage) {
		t.Fatalf("uv at the upper edge error = %v, want ErrOutsidePage", err)
	}
	if _, err := c.FiberDirection(impl.Vec2{X: -0.1, Y: 0.5}); !errors.Is(err, impl.ErrOutsidePage) {
		t.Fatalf("negative uv error = %v, want ErrOutsidePage", err)
	}
}

func TestShadeVerticalIncidenceHasNoSheen(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	result := shadeView(t, c, "velvet", impl.Vec3{Z: 1}, 0.1)
	if result.SheenShare != 0 {
		t.Fatalf("sheen share at normal incidence = %v, want zero", result.SheenShare)
	}
	if result.DiffuseShare != 1 {
		t.Fatalf("diffuse share = %v, want one", result.DiffuseShare)
	}
	want := impl.Vec3{X: 0.8, Y: 0.8, Z: 0.8}
	if math.Abs(result.Color.X-want.X) > 1e-9 || math.Abs(result.Color.Y-want.Y) > 1e-9 || math.Abs(result.Color.Z-want.Z) > 1e-9 {
		t.Fatalf("color = %+v, want the base color %+v", result.Color, want)
	}
	if result.Stale || result.Isotropic {
		t.Fatalf("fresh page shaded as stale/isotropic")
	}
}

func TestSheenFollowsFiberDirection(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	view := impl.Vec3{Y: 0.6, Z: 0.8}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	across := shadeView(t, c, "velvet", view, 0.1)
	mustPublish(t, c, uniformPage(2, 2, 2, impl.Vec2{Y: 1}))
	along := shadeView(t, c, "velvet", view, 0.1)
	if across.SheenShare <= 0 || along.SheenShare <= 0 {
		t.Fatalf("sheen shares = %v/%v, want positive on both pages", across.SheenShare, along.SheenShare)
	}
	if across.SheenShare < 2*along.SheenShare {
		t.Fatalf("sheen share %v is not clearly stronger than %v after rotating the fiber map",
			across.SheenShare, along.SheenShare)
	}
	if math.Abs(across.Color.X-across.Color.Z) < 1e-6 {
		t.Fatalf("rotating the fiber map did not change the mixed color: %+v", across.Color)
	}
}

func TestSheenFallsAtExtremeGrazing(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	front := shadeView(t, c, "velvet", impl.Vec3{Z: 1}, 0.1)
	mid := shadeView(t, c, "velvet", impl.Vec3{X: 0.866025403784, Z: 0.5}, 0.1)
	grazing := shadeView(t, c, "velvet", impl.Vec3{X: 0.999390827019, Z: 0.034899496703}, 0.1)
	if front.SheenShare != 0 {
		t.Fatalf("front sheen = %v, want zero", front.SheenShare)
	}
	if mid.SheenShare <= 0.005 {
		t.Fatalf("mid angle sheen = %v, want a visible lobe", mid.SheenShare)
	}
	if grazing.SheenShare >= mid.SheenShare {
		t.Fatalf("grazing sheen %v did not fall below the mid angle %v", grazing.SheenShare, mid.SheenShare)
	}
	if grazing.SheenShare < 0 {
		t.Fatalf("grazing sheen is negative: %v", grazing.SheenShare)
	}
}

func TestEnergySharesSumToOneAndBounded(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	mat := clothMaterial("white")
	mat.BaseColor = impl.Vec3{X: 1, Y: 1, Z: 1}
	mat.SheenColor = impl.Vec3{X: 1, Y: 1, Z: 1}
	if err := c.RegisterMaterial(mat); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	result := shadeView(t, c, "white", impl.Vec3{X: 0.866025403784, Z: 0.5}, 0.1)
	if result.SheenShare < 0 || result.SheenShare > 1 {
		t.Fatalf("sheen share = %v, want within zero and one", result.SheenShare)
	}
	if math.Abs(result.SheenShare+result.DiffuseShare-1) > 1e-9 {
		t.Fatalf("shares %v + %v do not sum to one", result.SheenShare, result.DiffuseShare)
	}
	if result.SheenShare <= 0.001 {
		t.Fatalf("sheen share = %v, want a non trivial lobe", result.SheenShare)
	}
	if result.Color.X > 1+1e-9 || result.Color.Y > 1+1e-9 || result.Color.Z > 1+1e-9 {
		t.Fatalf("mixed color %+v exceeds unit radiance", result.Color)
	}
}

func TestOpacityScalesColor(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	half := clothMaterial("half")
	half.Opacity = 0.5
	if err := c.RegisterMaterial(half); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	invisible := clothMaterial("invisible")
	invisible.Opacity = 0
	if err := c.RegisterMaterial(invisible); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	result := shadeView(t, c, "half", impl.Vec3{Z: 1}, 0.1)
	if math.Abs(result.Color.X-0.4) > 1e-9 || math.Abs(result.Color.Y-0.4) > 1e-9 {
		t.Fatalf("half opacity color = %+v, want 0.4 per channel", result.Color)
	}
	hidden := shadeView(t, c, "invisible", impl.Vec3{Z: 1}, 0.1)
	if hidden.Color.X != 0 || hidden.Color.Y != 0 || hidden.Color.Z != 0 {
		t.Fatalf("zero opacity color = %+v, want black", hidden.Color)
	}
}

func TestCoverageTapsAndSingleTapBelowThreshold(t *testing.T) {
	cfg := defaultSheenConfig()
	cfg.MaxTaps = 4
	c := impl.NewClothSheenFiber(cfg)
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	small := shadeView(t, c, "velvet", impl.Vec3{Z: 1}, 0.2)
	if small.Taps != 1 || small.Isotropic {
		t.Fatalf("coverage below threshold taps = %d/%v, want one tap", small.Taps, small.Isotropic)
	}
	large := shadeView(t, c, "velvet", impl.Vec3{Z: 1}, 0.8)
	if large.Taps != 3 {
		t.Fatalf("top coverage level taps = %d, want three", large.Taps)
	}
	capped := impl.NewClothSheenFiber(impl.SheenConfig{
		MaxTaps:           2,
		MaxMaterials:      4,
		CoverageLevels:    3,
		CoverageThreshold: 0.5,
		Hysteresis:        0.1,
	})
	if err := capped.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, capped, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	full := shadeView(t, capped, "velvet", impl.Vec3{Z: 1}, 1)
	if full.Taps != 2 {
		t.Fatalf("taps after the cap = %d, want two", full.Taps)
	}
}

func TestCoverageHysteresisHoldsLevel(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	if level, err := c.AdvanceCoverage("velvet", 0.9); err != nil || level != 2 {
		t.Fatalf("first level = %d/%v, want 2", level, err)
	}
	if level, err := c.AdvanceCoverage("velvet", 0.7); err != nil || level != 2 {
		t.Fatalf("level after a small drop = %d/%v, want the held level 2", level, err)
	}
	if level, err := c.AdvanceCoverage("velvet", 0.6); err != nil || level != 1 {
		t.Fatalf("level after a large drop = %d/%v, want 1", level, err)
	}
	if level, err := c.CoverageLevel("velvet"); err != nil || level != 1 {
		t.Fatalf("stored level = %d/%v, want 1", level, err)
	}
	if level, err := c.AdvanceCoverage("velvet", 1); err != nil || level != 3-1 {
		t.Fatalf("level at full coverage = %d/%v, want the top level 2", level, err)
	}
}

func TestStalePageFallsBackToIsotropic(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, c, uniformPage(5, 2, 2, impl.Vec2{X: 1}))
	stale := impl.ShadeInput{
		MaterialID:     "velvet",
		FiberUV:        impl.Vec2{X: 0.5, Y: 0.5},
		DU:             impl.Vec3{X: 1},
		DV:             impl.Vec3{Y: 1},
		Normal:         impl.Vec3{Z: 1},
		View:           impl.Vec3{Y: 0.6, Z: 0.8},
		Light:          impl.Vec3{Z: 1},
		LightColor:     impl.Vec3{X: 1, Y: 1, Z: 1},
		Coverage:       0.1,
		PageGeneration: 4,
	}
	first, err := c.Shade(stale)
	if err != nil {
		t.Fatalf("stale shade failed: %v", err)
	}
	if !first.Stale || !first.Isotropic {
		t.Fatalf("stale sample flags = stale %v isotropic %v, want both true", first.Stale, first.Isotropic)
	}
	if first.Taps != 1 {
		t.Fatalf("stale sample taps = %d, want one", first.Taps)
	}
	mustPublish(t, c, uniformPage(6, 2, 2, impl.Vec2{Y: 1}))
	second, err := c.Shade(stale)
	if err != nil {
		t.Fatalf("second stale shade failed: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("stale results depend on the bound page: %+v vs %+v", first, second)
	}
	fresh := stale
	fresh.PageGeneration = 6
	result, err := c.Shade(fresh)
	if err != nil {
		t.Fatalf("fresh shade failed: %v", err)
	}
	if result.Stale || result.Isotropic {
		t.Fatalf("fresh page sample was marked stale/isotropic")
	}
	if reflect.DeepEqual(first, result) {
		t.Fatalf("stale fallback matches the fresh sample")
	}
}

func TestShadeRejectsUnknownMaterialAndCoverage(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	missing := impl.ShadeInput{MaterialID: "ghost", Coverage: 0.1, PageGeneration: 1}
	if _, err := c.Shade(missing); !errors.Is(err, impl.ErrMaterialNotFound) {
		t.Fatalf("unknown material error = %v, want ErrMaterialNotFound", err)
	}
	badCoverage := impl.ShadeInput{MaterialID: "velvet", Coverage: -0.5, PageGeneration: 1}
	if _, err := c.Shade(badCoverage); !errors.Is(err, impl.ErrBadCoverage) {
		t.Fatalf("negative coverage error = %v, want ErrBadCoverage", err)
	}
	nanCoverage := impl.ShadeInput{MaterialID: "velvet", Coverage: math.NaN(), PageGeneration: 1}
	if _, err := c.Shade(nanCoverage); !errors.Is(err, impl.ErrBadCoverage) {
		t.Fatalf("non finite coverage error = %v, want ErrBadCoverage", err)
	}
	if _, err := c.AdvanceCoverage("ghost", 0.5); !errors.Is(err, impl.ErrMaterialNotFound) {
		t.Fatalf("unknown material advance error = %v, want ErrMaterialNotFound", err)
	}
}

func TestSnapshotRestoreKeepsCoverageAndPage(t *testing.T) {
	c := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	if err := c.RegisterMaterial(clothMaterial("linen")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, c, uniformPage(3, 2, 2, impl.Vec2{X: 1}))
	if _, err := c.AdvanceCoverage("velvet", 0.9); err != nil {
		t.Fatalf("AdvanceCoverage failed: %v", err)
	}
	before := shadeView(t, c, "velvet", impl.Vec3{Y: 0.6, Z: 0.8}, 0.9)
	snapshot := c.Stats()
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewClothSheenFiber(defaultSheenConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if after := restored.Stats(); after != snapshot {
		t.Fatalf("restored stats = %+v, want %+v", after, snapshot)
	}
	if level, err := restored.CoverageLevel("velvet"); err != nil || level != 2 {
		t.Fatalf("restored coverage level = %d/%v, want 2", level, err)
	}
	if got := restored.PageGeneration(); got != 3 {
		t.Fatalf("restored page generation = %d, want 3", got)
	}
	again := shadeView(t, restored, "velvet", impl.Vec3{Y: 0.6, Z: 0.8}, 0.9)
	if !reflect.DeepEqual(before, again) {
		t.Fatalf("shade after restore = %+v, want %+v", again, before)
	}
	stable := restored.Stats()
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if after := restored.Stats(); after != stable {
		t.Fatalf("stats after bad restore = %+v, want %+v", after, stable)
	}
	if level, err := restored.CoverageLevel("velvet"); err != nil || level != 2 {
		t.Fatalf("coverage level after bad restore = %d/%v, want 2", level, err)
	}
}

func TestConcurrentPublishKeepsPagesWhole(t *testing.T) {
	cfg := defaultSheenConfig()
	cfg.MaxMaterials = 4
	c := impl.NewClothSheenFiber(cfg)
	if err := c.RegisterMaterial(clothMaterial("velvet")); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mustPublish(t, c, uniformPage(1, 2, 2, impl.Vec2{X: 1}))
	across := shadeView(t, c, "velvet", impl.Vec3{Y: 0.6, Z: 0.8}, 0.1)
	mustPublish(t, c, uniformPage(2, 2, 2, impl.Vec2{Y: 1}))
	along := shadeView(t, c, "velvet", impl.Vec3{Y: 0.6, Z: 0.8}, 0.1)
	if across.SheenShare == along.SheenShare {
		t.Fatalf("both pages produced the same sheen share %v", across.SheenShare)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	var writerErr error
	var errOnce sync.Once
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 120; i++ {
			generation := 3 + i
			dir := impl.Vec2{X: 1}
			if i%2 == 1 {
				dir = impl.Vec2{Y: 1}
			}
			if err := c.PublishPage(uniformPage(generation, 2, 2, dir)); err != nil {
				errOnce.Do(func() { writerErr = err })
				return
			}
		}
		close(stop)
	}()
	var mu sync.Mutex
	freshSamples := 0
	badSamples := 0
	var readers sync.WaitGroup
	for r := 0; r < 4; r++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for i := 0; i < 60; i++ {
				select {
				case <-stop:
					return
				default:
				}
				generation := c.PageGeneration()
				result, err := c.Shade(impl.ShadeInput{
					MaterialID:     "velvet",
					FiberUV:        impl.Vec2{X: 0.5, Y: 0.5},
					DU:             impl.Vec3{X: 1},
					DV:             impl.Vec3{Y: 1},
					Normal:         impl.Vec3{Z: 1},
					View:           impl.Vec3{Y: 0.6, Z: 0.8},
					Light:          impl.Vec3{Z: 1},
					LightColor:     impl.Vec3{X: 1, Y: 1, Z: 1},
					Coverage:       0.1,
					PageGeneration: generation,
				})
				if err != nil {
					mu.Lock()
					badSamples++
					mu.Unlock()
					continue
				}
				mu.Lock()
				if result.Stale {
					if !result.Isotropic || result.Taps != 1 {
						badSamples++
					}
				} else if math.Abs(result.SheenShare-across.SheenShare) < 1e-12 || math.Abs(result.SheenShare-along.SheenShare) < 1e-12 {
					freshSamples++
				} else {
					badSamples++
				}
				mu.Unlock()
			}
		}()
	}
	readers.Wait()
	wg.Wait()
	if writerErr != nil {
		t.Fatalf("concurrent publish failed: %v", writerErr)
	}
	if badSamples != 0 {
		t.Fatalf("mixed or malformed samples observed: %d", badSamples)
	}
	if freshSamples == 0 {
		t.Fatalf("no fresh sample was observed during concurrent publishes")
	}
}
