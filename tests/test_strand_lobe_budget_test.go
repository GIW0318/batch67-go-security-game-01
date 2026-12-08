package task

import (
	"errors"
	"math"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-render-09"
)

func strandConfig() impl.StrandConfig {
	return impl.StrandConfig{
		StrandsPerGuide:      2,
		MaxRebuildPerFrame:   4,
		MaxFragmentsPerPixel: 4,
		MinTransmittance:     0.1,
		PrimaryShift:         0.7,
		SecondaryShift:       0.7,
		PrimaryExponent:      8,
		SecondaryExponent:    8,
		HairColor:            impl.RGB{R: 0.8, G: 0.4, B: 0.2},
	}
}

func straightGuide(id, version int) impl.Guide {
	return impl.Guide{
		ID:      id,
		Version: version,
		Points:  []impl.Vec3{{X: 0, Y: 0, Z: 0}, {X: 1, Y: 0, Z: 0}, {X: 2, Y: 0, Z: 0}},
		Width:   0.1,
	}
}

func curvedGuide(id, version int) impl.Guide {
	return impl.Guide{
		ID:      id,
		Version: version,
		Points:  []impl.Vec3{{X: 0, Y: 0, Z: 0}, {X: 1, Y: 0, Z: 0}, {X: 1, Y: 0, Z: 1}},
		Width:   0.1,
	}
}

func mustStrandBegin(t *testing.T, s *impl.StrandLobeBudget, frame, width, height int) {
	t.Helper()
	if err := s.BeginFrame(frame, width, height); err != nil {
		t.Fatalf("BeginFrame(%d,%d,%d) failed: %v", frame, width, height, err)
	}
}

func mustAddGuide(t *testing.T, s *impl.StrandLobeBudget, guide impl.Guide) {
	t.Helper()
	if err := s.AddGuide(guide); err != nil {
		t.Fatalf("AddGuide(%d) failed: %v", guide.ID, err)
	}
}

func mustBuildStrands(t *testing.T, s *impl.StrandLobeBudget) int {
	t.Helper()
	built, err := s.Build()
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	return built
}

func mustShade(t *testing.T, s *impl.StrandLobeBudget, guideID, strand int, light impl.Light) []impl.ShadeSample {
	t.Helper()
	samples, err := s.Shade(guideID, strand, light)
	if err != nil {
		t.Fatalf("Shade(%d,%d) failed: %v", guideID, strand, err)
	}
	return samples
}

func vecLen(v impl.Vec3) float64 {
	return math.Sqrt(v.X*v.X + v.Y*v.Y + v.Z*v.Z)
}

func TestConfigAndGuideValidation(t *testing.T) {
	badConfigs := []impl.StrandConfig{
		{StrandsPerGuide: 0, MaxRebuildPerFrame: 1, MaxFragmentsPerPixel: 1, MinTransmittance: 0.1, PrimaryShift: 0.5, SecondaryShift: 0.5, PrimaryExponent: 4, SecondaryExponent: 4, HairColor: impl.RGB{R: 0.5}},
		{StrandsPerGuide: 1, MaxRebuildPerFrame: 0, MaxFragmentsPerPixel: 1, MinTransmittance: 0.1, PrimaryShift: 0.5, SecondaryShift: 0.5, PrimaryExponent: 4, SecondaryExponent: 4, HairColor: impl.RGB{R: 0.5}},
		{StrandsPerGuide: 1, MaxRebuildPerFrame: 1, MaxFragmentsPerPixel: 0, MinTransmittance: 0.1, PrimaryShift: 0.5, SecondaryShift: 0.5, PrimaryExponent: 4, SecondaryExponent: 4, HairColor: impl.RGB{R: 0.5}},
		{StrandsPerGuide: 1, MaxRebuildPerFrame: 1, MaxFragmentsPerPixel: 1, MinTransmittance: 0, PrimaryShift: 0.5, SecondaryShift: 0.5, PrimaryExponent: 4, SecondaryExponent: 4, HairColor: impl.RGB{R: 0.5}},
		{StrandsPerGuide: 1, MaxRebuildPerFrame: 1, MaxFragmentsPerPixel: 1, MinTransmittance: 1.5, PrimaryShift: 0.5, SecondaryShift: 0.5, PrimaryExponent: 4, SecondaryExponent: 4, HairColor: impl.RGB{R: 0.5}},
		{StrandsPerGuide: 1, MaxRebuildPerFrame: 1, MaxFragmentsPerPixel: 1, MinTransmittance: 0.1, PrimaryShift: -0.5, SecondaryShift: 0.5, PrimaryExponent: 4, SecondaryExponent: 4, HairColor: impl.RGB{R: 0.5}},
		{StrandsPerGuide: 1, MaxRebuildPerFrame: 1, MaxFragmentsPerPixel: 1, MinTransmittance: 0.1, PrimaryShift: 0.5, SecondaryShift: 0.5, PrimaryExponent: 0, SecondaryExponent: 4, HairColor: impl.RGB{R: 0.5}},
		{StrandsPerGuide: 1, MaxRebuildPerFrame: 1, MaxFragmentsPerPixel: 1, MinTransmittance: 0.1, PrimaryShift: 0.5, SecondaryShift: 0.5, PrimaryExponent: 4, SecondaryExponent: 4, HairColor: impl.RGB{R: 1.5}},
	}
	for i, cfg := range badConfigs {
		s := impl.NewStrandLobeBudget(cfg)
		if err := s.BeginFrame(0, 4, 4); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("config case %d error = %v, want ErrInvalidConfig", i, err)
		}
	}
	s := impl.NewStrandLobeBudget(strandConfig())
	badGuides := []impl.Guide{
		{ID: -1, Version: 1, Points: straightGuide(0, 1).Points, Width: 0.1},
		{ID: 1, Version: 1, Points: nil, Width: 0.1},
		{ID: 1, Version: 1, Points: []impl.Vec3{{}}, Width: 0.1},
		{ID: 1, Version: 1, Points: []impl.Vec3{{X: math.NaN()}, {X: 1}}, Width: 0.1},
		{ID: 1, Version: 1, Points: straightGuide(0, 1).Points, Width: 0},
		{ID: 1, Version: -1, Points: straightGuide(0, 1).Points, Width: 0.1},
	}
	for i, guide := range badGuides {
		if err := s.AddGuide(guide); !errors.Is(err, impl.ErrInvalidGuide) {
			t.Fatalf("guide case %d error = %v, want ErrInvalidGuide", i, err)
		}
	}
	mustAddGuide(t, s, straightGuide(1, 1))
	if stats := s.Stats(); stats.Guides != 1 {
		t.Fatalf("Stats.Guides = %d, want 1", stats.Guides)
	}
	if err := s.AddGuide(straightGuide(1, 1)); !errors.Is(err, impl.ErrInvalidGuide) {
		t.Fatalf("repeated version error = %v, want ErrInvalidGuide", err)
	}
	mustAddGuide(t, s, straightGuide(1, 2))
	if stats := s.Stats(); stats.Guides != 1 {
		t.Fatalf("Stats.Guides after version bump = %d, want 1", stats.Guides)
	}
}

func TestBeginFrameAndSubmitValidation(t *testing.T) {
	s := impl.NewStrandLobeBudget(strandConfig())
	if err := s.Submit([]impl.Fragment{{X: 0, Y: 0, Depth: 0, Alpha: 0.5}}); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("submit before frame error = %v, want ErrNoFrame", err)
	}
	if _, err := s.Build(); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("build before frame error = %v, want ErrNoFrame", err)
	}
	mustAddGuide(t, s, straightGuide(1, 1))
	if err := s.BeginFrame(-1, 4, 4); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("negative frame error = %v, want ErrInvalidFrame", err)
	}
	if err := s.BeginFrame(1, 0, 4); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("zero width error = %v, want ErrInvalidFrame", err)
	}
	mustStrandBegin(t, s, 1, 4, 4)
	badFragments := []impl.Fragment{
		{X: -1, Y: 0, Depth: 0, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 4, Y: 0, Depth: 0, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 0, Y: 4, Depth: 0, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 0, Y: 0, Depth: math.NaN(), Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 0, Y: 0, Depth: -1, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 0, Y: 0, Depth: 0, Alpha: -0.1, Color: impl.RGB{R: 1}},
		{X: 0, Y: 0, Depth: 0, Alpha: 1.1, Color: impl.RGB{R: 1}},
		{X: 0, Y: 0, Depth: 0, Alpha: 0.5, Color: impl.RGB{G: math.Inf(1)}},
	}
	for i, fragment := range badFragments {
		if err := s.Submit([]impl.Fragment{fragment}); !errors.Is(err, impl.ErrInvalidFragment) {
			t.Fatalf("fragment case %d error = %v, want ErrInvalidFragment", i, err)
		}
	}
	if stats := s.Stats(); stats.Fragments != 0 {
		t.Fatalf("Stats.Fragments after invalid batches = %d, want 0", stats.Fragments)
	}
	mustSubmit := func(fragments []impl.Fragment) {
		if err := s.Submit(fragments); err != nil {
			t.Fatalf("Submit failed: %v", err)
		}
	}
	mustSubmit([]impl.Fragment{{X: 0, Y: 0, Depth: 0, Alpha: 1, Color: impl.RGB{R: 1}}})
	if stats := s.Stats(); stats.Fragments != 1 {
		t.Fatalf("Stats.Fragments = %d, want 1", stats.Fragments)
	}
}

func TestBuildRespectsRebuildBudget(t *testing.T) {
	cfg := strandConfig()
	cfg.MaxRebuildPerFrame = 1
	s := impl.NewStrandLobeBudget(cfg)
	mustAddGuide(t, s, straightGuide(1, 1))
	mustAddGuide(t, s, curvedGuide(2, 1))
	mustStrandBegin(t, s, 1, 4, 4)
	if built := mustBuildStrands(t, s); built != 1 {
		t.Fatalf("first Build = %d, want 1", built)
	}
	if strands, ok := s.Strands(1); !ok || len(strands) != 2 {
		t.Fatalf("Strands(1) = %d/%v, want two derived strands", len(strands), ok)
	}
	if strands, ok := s.Strands(2); !ok || len(strands) != 0 {
		t.Fatalf("Strands(2) = %d/%v, want an empty cache before its rebuild", len(strands), ok)
	}
	if built := mustBuildStrands(t, s); built != 1 {
		t.Fatalf("second Build = %d, want 1", built)
	}
	if strands, ok := s.Strands(2); !ok || len(strands) != 2 {
		t.Fatalf("Strands(2) = %d/%v, want two derived strands after its rebuild", len(strands), ok)
	}
}

func TestTangentsAreUnitAndConsistent(t *testing.T) {
	s := impl.NewStrandLobeBudget(strandConfig())
	mustAddGuide(t, s, curvedGuide(1, 1))
	mustStrandBegin(t, s, 1, 4, 4)
	mustBuildStrands(t, s)
	first, ok := s.Tangent(1, 0, 0)
	if !ok {
		t.Fatalf("Tangent(1,0,0) missing")
	}
	for segment := 0; segment < 2; segment++ {
		tangent, ok := s.Tangent(1, 0, segment)
		if !ok {
			t.Fatalf("Tangent(1,0,%d) missing", segment)
		}
		if math.Abs(vecLen(tangent)-1) > 1e-9 {
			t.Fatalf("segment %d tangent length = %v, want unit", segment, vecLen(tangent))
		}
		dot := tangent.X*first.X + tangent.Y*first.Y + tangent.Z*first.Z
		if dot < -1e-9 {
			t.Fatalf("segment %d tangent points against the strand direction", segment)
		}
	}
	if _, ok := s.Tangent(1, 0, 9); ok {
		t.Fatalf("out of range Tangent reported a segment")
	}
}

func TestStraightGuideLobesCoincide(t *testing.T) {
	s := impl.NewStrandLobeBudget(strandConfig())
	mustAddGuide(t, s, straightGuide(1, 1))
	mustStrandBegin(t, s, 1, 4, 4)
	mustBuildStrands(t, s)
	light := impl.Light{Direction: impl.Vec3{X: 0.6, Y: 0.8, Z: 0}, Color: impl.RGB{R: 1, G: 1, B: 1}}
	samples := mustShade(t, s, 1, 0, light)
	if len(samples) != 2 {
		t.Fatalf("sample count = %d, want 2", len(samples))
	}
	for _, sample := range samples {
		primary := sample.Primary.R
		secondary := sample.Secondary.R / 0.8
		if math.Abs(primary-secondary) > 1e-9 {
			t.Fatalf("segment %d primary %v differs from secondary %v on a straight strand", sample.Segment, primary, secondary)
		}
	}
}

func TestCurvedGuideLobesDiverge(t *testing.T) {
	s := impl.NewStrandLobeBudget(strandConfig())
	mustAddGuide(t, s, curvedGuide(1, 1))
	mustStrandBegin(t, s, 1, 4, 4)
	mustBuildStrands(t, s)
	light := impl.Light{Direction: impl.Vec3{X: 0, Y: 1, Z: 0}, Color: impl.RGB{R: 1, G: 1, B: 1}}
	samples := mustShade(t, s, 1, 0, light)
	diverged := false
	for _, sample := range samples {
		if math.Abs(sample.Primary.R-sample.Secondary.R/0.8) > 1e-6 {
			diverged = true
		}
	}
	if !diverged {
		t.Fatalf("the two lobes coincide on a bent strand, want different offset tangents")
	}
}

func TestPrimaryWhiteSecondaryTinted(t *testing.T) {
	s := impl.NewStrandLobeBudget(strandConfig())
	mustAddGuide(t, s, straightGuide(1, 1))
	mustStrandBegin(t, s, 1, 4, 4)
	mustBuildStrands(t, s)
	light := impl.Light{Direction: impl.Vec3{X: 0.6, Y: 0.8, Z: 0}, Color: impl.RGB{R: 1, G: 1, B: 1}}
	samples := mustShade(t, s, 1, 0, light)
	found := false
	for _, sample := range samples {
		if sample.Secondary.R <= 1e-6 {
			continue
		}
		found = true
		if math.Abs(sample.Primary.R-sample.Primary.G) > 1e-9 || math.Abs(sample.Primary.G-sample.Primary.B) > 1e-9 {
			t.Fatalf("primary lobe = %+v, want white", sample.Primary)
		}
		if math.Abs(sample.Secondary.R/sample.Secondary.G-2) > 1e-9 {
			t.Fatalf("secondary lobe ratio = %v, want the hair color ratio 2", sample.Secondary.R/sample.Secondary.G)
		}
		if math.Abs(sample.Secondary.G/sample.Secondary.B-2) > 1e-9 {
			t.Fatalf("secondary lobe ratio = %v, want the hair color ratio 2", sample.Secondary.G/sample.Secondary.B)
		}
	}
	if !found {
		t.Fatalf("no lit secondary lobe sample")
	}
}

func TestDiffuseUsesSineOfTangentAngle(t *testing.T) {
	s := impl.NewStrandLobeBudget(strandConfig())
	mustAddGuide(t, s, straightGuide(1, 1))
	mustStrandBegin(t, s, 1, 4, 4)
	mustBuildStrands(t, s)
	parallel := impl.Light{Direction: impl.Vec3{X: 1}, Color: impl.RGB{R: 0.5, G: 0.5, B: 0.5}}
	for _, sample := range mustShade(t, s, 1, 0, parallel) {
		if math.Abs(sample.Diffuse.R) > 1e-9 {
			t.Fatalf("parallel light diffuse = %+v, want zero", sample.Diffuse)
		}
	}
	perpendicular := impl.Light{Direction: impl.Vec3{Y: 1}, Color: impl.RGB{R: 0.5, G: 0.5, B: 0.5}}
	for _, sample := range mustShade(t, s, 1, 0, perpendicular) {
		if math.Abs(sample.Diffuse.R-0.5) > 1e-9 {
			t.Fatalf("perpendicular light diffuse = %+v, want the light color", sample.Diffuse)
		}
	}
}

func TestPixelBudgetKeepsNearestFragments(t *testing.T) {
	cfg := strandConfig()
	cfg.MaxFragmentsPerPixel = 2
	s := impl.NewStrandLobeBudget(cfg)
	mustStrandBegin(t, s, 1, 4, 4)
	fragments := []impl.Fragment{
		{X: 1, Y: 1, Strand: 1, Depth: 5, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 1, Y: 1, Strand: 2, Depth: 1, Alpha: 0.5, Color: impl.RGB{G: 1}},
		{X: 1, Y: 1, Strand: 3, Depth: 3, Alpha: 0.5, Color: impl.RGB{B: 1}},
	}
	if err := s.Submit(fragments); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	kept, ok := s.PixelFragments(1, 1)
	if !ok || len(kept) != 2 {
		t.Fatalf("PixelFragments = %d/%v, want two kept fragments", len(kept), ok)
	}
	if kept[0].Depth != 1 || kept[1].Depth != 3 {
		t.Fatalf("kept depths = %v/%v, want the two nearest fragments", kept[0].Depth, kept[1].Depth)
	}
	stats := s.Stats()
	if stats.Fragments != 3 || stats.Kept != 2 || stats.Dropped != 1 {
		t.Fatalf("Stats = %+v, want 3 submitted, 2 kept, 1 dropped", stats)
	}
}

func TestTransmittanceCutoffStopsAddingFragments(t *testing.T) {
	cfg := strandConfig()
	cfg.MinTransmittance = 0.5
	s := impl.NewStrandLobeBudget(cfg)
	mustStrandBegin(t, s, 1, 4, 4)
	fragments := []impl.Fragment{
		{X: 0, Y: 0, Strand: 1, Depth: 0, Alpha: 0.8, Color: impl.RGB{R: 1}},
		{X: 0, Y: 0, Strand: 2, Depth: 1, Alpha: 0.2, Color: impl.RGB{G: 1}},
		{X: 0, Y: 0, Strand: 3, Depth: 2, Alpha: 0.2, Color: impl.RGB{B: 1}},
	}
	if err := s.Submit(fragments); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	kept, ok := s.PixelFragments(0, 0)
	if !ok || len(kept) != 1 || kept[0].Depth != 0 {
		t.Fatalf("PixelFragments = %+v/%v, want only the nearest fragment", kept, ok)
	}
	if stats := s.Stats(); stats.Kept != 1 || stats.Dropped != 2 {
		t.Fatalf("Stats = %+v, want one kept and two dropped", stats)
	}
}

func TestSubmitOrderDoesNotChangePixelFragments(t *testing.T) {
	cfg := strandConfig()
	cfg.MaxFragmentsPerPixel = 4
	first := impl.NewStrandLobeBudget(cfg)
	second := impl.NewStrandLobeBudget(cfg)
	mustStrandBegin(t, first, 1, 4, 4)
	mustStrandBegin(t, second, 1, 4, 4)
	a := impl.Fragment{X: 2, Y: 2, Strand: 1, Depth: 4, Alpha: 0.4, Color: impl.RGB{R: 1}}
	b := impl.Fragment{X: 2, Y: 2, Strand: 2, Depth: 2, Alpha: 0.4, Color: impl.RGB{G: 1}}
	c := impl.Fragment{X: 2, Y: 2, Strand: 3, Depth: 3, Alpha: 0.4, Color: impl.RGB{B: 1}}
	if err := first.Submit([]impl.Fragment{a, b, c}); err != nil {
		t.Fatalf("first Submit failed: %v", err)
	}
	if err := second.Submit([]impl.Fragment{c, a, b}); err != nil {
		t.Fatalf("second Submit failed: %v", err)
	}
	left, ok := first.PixelFragments(2, 2)
	if !ok {
		t.Fatalf("first PixelFragments missing")
	}
	right, ok := second.PixelFragments(2, 2)
	if !ok {
		t.Fatalf("second PixelFragments missing")
	}
	if !reflect.DeepEqual(left, right) {
		t.Fatalf("submission order changed the kept fragments: %+v vs %+v", left, right)
	}
}

func TestVersionBumpMarksStaleAndRebuilds(t *testing.T) {
	cfg := strandConfig()
	cfg.MaxRebuildPerFrame = 1
	s := impl.NewStrandLobeBudget(cfg)
	mustAddGuide(t, s, straightGuide(1, 1))
	mustAddGuide(t, s, curvedGuide(2, 1))
	mustStrandBegin(t, s, 1, 4, 4)
	mustBuildStrands(t, s)
	mustBuildStrands(t, s)
	mustAddGuide(t, s, straightGuide(1, 2))
	mustAddGuide(t, s, curvedGuide(2, 2))
	stale, ok := s.Strands(1)
	if !ok || len(stale) == 0 || !stale[0].Stale || stale[0].Version != 1 {
		t.Fatalf("Strands(1) after version bump = %+v, want version 1 marked stale", stale)
	}
	if stats := s.Stats(); stats.Stale != 2 {
		t.Fatalf("Stats.Stale = %d, want 2", stats.Stale)
	}
	if built := mustBuildStrands(t, s); built != 1 {
		t.Fatalf("rebuild after bump = %d, want 1", built)
	}
	fresh, _ := s.Strands(1)
	if fresh[0].Stale || fresh[0].Version != 2 {
		t.Fatalf("Strands(1) after rebuild = %+v, want version 2 not stale", fresh)
	}
	remaining, _ := s.Strands(2)
	if !remaining[0].Stale || remaining[0].Version != 1 {
		t.Fatalf("Strands(2) = %+v, want it still stale at version 1", remaining)
	}
	if built := mustBuildStrands(t, s); built != 1 {
		t.Fatalf("second rebuild after bump = %d, want 1", built)
	}
	if stats := s.Stats(); stats.Stale != 0 {
		t.Fatalf("Stats.Stale after all rebuilds = %d, want 0", stats.Stale)
	}
}

func TestSnapshotRestoreKeepsStrandsAndPixels(t *testing.T) {
	cfg := strandConfig()
	cfg.MaxRebuildPerFrame = 2
	s := impl.NewStrandLobeBudget(cfg)
	mustAddGuide(t, s, straightGuide(1, 1))
	mustAddGuide(t, s, curvedGuide(2, 1))
	mustStrandBegin(t, s, 3, 4, 4)
	mustBuildStrands(t, s)
	if err := s.Submit([]impl.Fragment{
		{X: 1, Y: 2, Strand: 1, Depth: 1, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 1, Y: 2, Strand: 2, Depth: 2, Alpha: 0.5, Color: impl.RGB{B: 1}},
	}); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewStrandLobeBudget(impl.StrandConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != cfg {
		t.Fatalf("restored config = %+v, want %+v", restored.Config(), cfg)
	}
	wantFragments, _ := s.PixelFragments(1, 2)
	gotFragments, ok := restored.PixelFragments(1, 2)
	if !ok || !reflect.DeepEqual(gotFragments, wantFragments) {
		t.Fatalf("restored fragments = %+v/%v, want %+v", gotFragments, ok, wantFragments)
	}
	wantStrands, _ := s.Strands(1)
	gotStrands, ok := restored.Strands(1)
	if !ok || !reflect.DeepEqual(gotStrands, wantStrands) {
		t.Fatalf("restored strands = %+v/%v, want %+v", gotStrands, ok, wantStrands)
	}
	mustAddGuide(t, restored, straightGuide(1, 2))
	mustAddGuide(t, s, straightGuide(1, 2))
	if built, err := restored.Build(); err != nil || built != 1 {
		t.Fatalf("Build after restore = %d/%v, want 1", built, err)
	}
	if built, err := s.Build(); err != nil || built != 1 {
		t.Fatalf("Build on the original = %d/%v, want 1", built, err)
	}
	afterRestore, _ := restored.Strands(1)
	afterOriginal, _ := s.Strands(1)
	if !reflect.DeepEqual(afterRestore, afterOriginal) {
		t.Fatalf("rebuild after restore = %+v, want %+v", afterRestore, afterOriginal)
	}
}

func TestMalformedSnapshotAndReset(t *testing.T) {
	s := impl.NewStrandLobeBudget(strandConfig())
	mustAddGuide(t, s, straightGuide(1, 1))
	mustStrandBegin(t, s, 1, 4, 4)
	mustBuildStrands(t, s)
	if err := s.Submit([]impl.Fragment{{X: 0, Y: 0, Strand: 1, Depth: 0, Alpha: 1, Color: impl.RGB{R: 1}}}); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	before, ok := s.PixelFragments(0, 0)
	if !ok || len(before) != 1 {
		t.Fatalf("PixelFragments before malformed restore = %+v/%v, want one fragment", before, ok)
	}
	if err := s.Restore([]byte("not-a-strand-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := s.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	after, ok := s.PixelFragments(0, 0)
	if !ok || !reflect.DeepEqual(before, after) {
		t.Fatalf("PixelFragments after malformed restore = %+v/%v, want %+v", after, ok, before)
	}
	s.Reset()
	if _, ok := s.PixelFragments(0, 0); ok {
		t.Fatalf("PixelFragments after Reset still reports a pixel")
	}
	if _, ok := s.Strands(1); ok {
		t.Fatalf("Strands after Reset still reports a guide")
	}
	if got := s.Stats(); got != (impl.StrandStats{}) {
		t.Fatalf("Stats after Reset = %+v, want zero", got)
	}
	if got := s.Config(); got != strandConfig() {
		t.Fatalf("Config after Reset = %+v, want %+v", got, strandConfig())
	}
}

func TestStatsAndPixelColor(t *testing.T) {
	s := impl.NewStrandLobeBudget(strandConfig())
	mustAddGuide(t, s, straightGuide(1, 1))
	mustStrandBegin(t, s, 2, 4, 4)
	if built := mustBuildStrands(t, s); built != 1 {
		t.Fatalf("Build = %d, want 1", built)
	}
	if err := s.Submit([]impl.Fragment{{X: 3, Y: 1, Strand: 1, Depth: 0.5, Alpha: 1, Color: impl.RGB{R: 1, G: 0, B: 0}}}); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	color, ok := s.PixelColor(3, 1)
	if !ok || math.Abs(color.R-1) > 1e-9 || math.Abs(color.G) > 1e-9 || math.Abs(color.B) > 1e-9 {
		t.Fatalf("PixelColor = %+v/%v, want opaque red", color, ok)
	}
	stats := s.Stats()
	want := impl.StrandStats{Frame: 2, Guides: 1, Built: 1, Rebuilt: 1, Stale: 0, Fragments: 1, Kept: 1, Dropped: 0}
	if stats != want {
		t.Fatalf("Stats = %+v, want %+v", stats, want)
	}
	if _, ok := s.PixelColor(9, 9); ok {
		t.Fatalf("out of range PixelColor reported a pixel")
	}
}
