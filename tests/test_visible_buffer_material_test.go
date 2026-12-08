package task

import (
	"errors"
	"math"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-render-04"
)

func defaultVisibleConfig() impl.VisibleConfig {
	return impl.VisibleConfig{
		Width:        20,
		Height:       10,
		BucketBudget: 100,
		MaxPending:   200,
		MaxMaterials: 8,
	}
}

func visibleMaterial(id string) impl.Material {
	return impl.Material{
		ID:      id,
		Color:   impl.Vec3{X: 0.5, Y: 0.25, Z: 1},
		Layouts: []string{"pos"},
	}
}

func visibleRecord(pixel int, depth float64, primitive int) impl.VisibleRecord {
	return impl.VisibleRecord{
		Pixel:       pixel,
		Depth:       depth,
		InstanceID:  1,
		PrimitiveID: primitive,
		BaryU:       0.25,
		BaryV:       0.5,
		MaterialID:  "mat",
		LayoutID:    "pos",
	}
}

func mustSubmit(t *testing.T, v *impl.VisibleBufferMaterial, record impl.VisibleRecord) {
	t.Helper()
	if err := v.SubmitRecord(record); err != nil {
		t.Fatalf("SubmitRecord(pixel %d) failed: %v", record.Pixel, err)
	}
}

func mustRegisterVisible(t *testing.T, v *impl.VisibleBufferMaterial, m impl.Material) {
	t.Helper()
	if err := v.RegisterMaterial(m); err != nil {
		t.Fatalf("RegisterMaterial(%q) failed: %v", m.ID, err)
	}
}

func TestRegisterMaterialValidation(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	if err := v.RegisterMaterial(impl.Material{ID: " "}); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("blank id error = %v, want ErrInvalidMaterial", err)
	}
	if err := v.RegisterMaterial(impl.Material{ID: "no-layout", Color: impl.Vec3{X: 1}}); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("missing layout error = %v, want ErrInvalidMaterial", err)
	}
	badColor := visibleMaterial("bad-color")
	badColor.Color.X = -0.5
	if err := v.RegisterMaterial(badColor); !errors.Is(err, impl.ErrInvalidMaterial) {
		t.Fatalf("negative color error = %v, want ErrInvalidMaterial", err)
	}
	mustRegisterVisible(t, v, visibleMaterial("mat"))
	if err := v.RegisterMaterial(visibleMaterial("mat")); !errors.Is(err, impl.ErrDuplicateMaterial) {
		t.Fatalf("duplicate material error = %v, want ErrDuplicateMaterial", err)
	}
	cfg := defaultVisibleConfig()
	cfg.MaxMaterials = 1
	capped := impl.NewVisibleBufferMaterial(cfg)
	mustRegisterVisible(t, capped, visibleMaterial("only"))
	if err := capped.RegisterMaterial(visibleMaterial("second")); !errors.Is(err, impl.ErrMaterialLimit) {
		t.Fatalf("material over cap error = %v, want ErrMaterialLimit", err)
	}
	if got := v.MaterialCount(); got != 1 {
		t.Fatalf("MaterialCount = %d, want 1", got)
	}
}

func TestPackRecordRoundTrip(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	word, err := v.PackRecord(impl.VisibleRecord{
		Depth:       3.25,
		InstanceID:  7,
		PrimitiveID: 1023,
		BaryU:       0.25,
		BaryV:       0.75,
	})
	if err != nil {
		t.Fatalf("PackRecord failed: %v", err)
	}
	back, err := v.UnpackRecord(word)
	if err != nil {
		t.Fatalf("UnpackRecord failed: %v", err)
	}
	if back.Depth != 3.25 {
		t.Fatalf("depth = %v, want 3.25", back.Depth)
	}
	if back.InstanceID != 7 || back.PrimitiveID != 1023 {
		t.Fatalf("ids = %d/%d, want 7/1023", back.InstanceID, back.PrimitiveID)
	}
	if math.Abs(back.BaryU-0.25) > 0.5/63+1e-12 || math.Abs(back.BaryV-0.75) > 0.5/63+1e-12 {
		t.Fatalf("barycentrics = %v/%v, want 0.25/0.75 within one quantisation step", back.BaryU, back.BaryV)
	}
}

func TestPackRecordRangeErrors(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	cases := []impl.VisibleRecord{
		{Depth: -1, InstanceID: 1, PrimitiveID: 1, BaryU: 0.5, BaryV: 0.5},
		{Depth: math.NaN(), InstanceID: 1, PrimitiveID: 1, BaryU: 0.5, BaryV: 0.5},
		{Depth: 20000, InstanceID: 1, PrimitiveID: 1, BaryU: 0.5, BaryV: 0.5},
		{Depth: 1, InstanceID: 70000, PrimitiveID: 1, BaryU: 0.5, BaryV: 0.5},
		{Depth: 1, InstanceID: -1, PrimitiveID: 1, BaryU: 0.5, BaryV: 0.5},
		{Depth: 1, InstanceID: 1, PrimitiveID: 5000, BaryU: 0.5, BaryV: 0.5},
		{Depth: 1, InstanceID: 1, PrimitiveID: 1, BaryU: 1.5, BaryV: 0.5},
		{Depth: 1, InstanceID: 1, PrimitiveID: 1, BaryU: -0.1, BaryV: 0.5},
	}
	for index, record := range cases {
		if _, err := v.PackRecord(record); !errors.Is(err, impl.ErrPackRange) {
			t.Fatalf("case %d error = %v, want ErrPackRange", index, err)
		}
	}
}

func TestPackRecordBoundary(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	word, err := v.PackRecord(impl.VisibleRecord{})
	if err != nil {
		t.Fatalf("zero record pack failed: %v", err)
	}
	if word != 0 {
		t.Fatalf("zero record word = %d, want 0", word)
	}
	back, err := v.UnpackRecord(0)
	if err != nil {
		t.Fatalf("zero word unpack failed: %v", err)
	}
	if back != (impl.VisibleRecord{}) {
		t.Fatalf("zero word unpacked to %+v, want the zero record", back)
	}
	maxWord, err := v.PackRecord(impl.VisibleRecord{
		Depth:       16383,
		InstanceID:  65535,
		PrimitiveID: 4095,
		BaryU:       1,
		BaryV:       1,
	})
	if err != nil {
		t.Fatalf("max record pack failed: %v", err)
	}
	maxBack, err := v.UnpackRecord(maxWord)
	if err != nil {
		t.Fatalf("max record unpack failed: %v", err)
	}
	if maxBack.Depth != 16383 || maxBack.InstanceID != 65535 || maxBack.PrimitiveID != 4095 {
		t.Fatalf("max record unpacked to %+v", maxBack)
	}
	if maxBack.BaryU != 1 || maxBack.BaryV != 1 {
		t.Fatalf("max barycentrics = %v/%v, want 1/1", maxBack.BaryU, maxBack.BaryV)
	}
}

func TestBeginFrameClearsState(t *testing.T) {
	badCfg := defaultVisibleConfig()
	badCfg.Width = 0
	bad := impl.NewVisibleBufferMaterial(badCfg)
	if err := bad.BeginFrame(); !errors.Is(err, impl.ErrBadConfig) {
		t.Fatalf("zero width error = %v, want ErrBadConfig", err)
	}
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	mustRegisterVisible(t, v, visibleMaterial("mat"))
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	mustSubmit(t, v, visibleRecord(5, 1, 1))
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if got := v.Stats().Records; got != 1 {
		t.Fatalf("records before the new frame = %d, want 1", got)
	}
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("second BeginFrame failed: %v", err)
	}
	if got := len(v.Pending()); got != 0 {
		t.Fatalf("pending after BeginFrame = %d, want 0", got)
	}
	if got := v.Stats().Records; got != 0 {
		t.Fatalf("records after BeginFrame = %d, want 0", got)
	}
	if _, ok, err := v.Color(5); err != nil || ok {
		t.Fatalf("color after BeginFrame = %v/%v, want not written", ok, err)
	}
}

func TestSubmitRecordUnknownMaterialAndLayout(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	mustRegisterVisible(t, v, visibleMaterial("mat"))
	unknown := visibleRecord(1, 1, 1)
	unknown.MaterialID = "ghost"
	if err := v.SubmitRecord(unknown); !errors.Is(err, impl.ErrUnknownMaterial) {
		t.Fatalf("unknown material error = %v, want ErrUnknownMaterial", err)
	}
	wrongLayout := visibleRecord(2, 1, 1)
	wrongLayout.LayoutID = "uv"
	if err := v.SubmitRecord(wrongLayout); !errors.Is(err, impl.ErrLayoutMismatch) {
		t.Fatalf("wrong layout error = %v, want ErrLayoutMismatch", err)
	}
	outside := visibleRecord(200, 1, 1)
	if err := v.SubmitRecord(outside); !errors.Is(err, impl.ErrPixelRange) {
		t.Fatalf("pixel outside the target error = %v, want ErrPixelRange", err)
	}
	if got := len(v.Pending()); got != 0 {
		t.Fatalf("pending after rejected records = %d, want 0", got)
	}
}

func TestSubmitRecordDepthConflict(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	mustRegisterVisible(t, v, visibleMaterial("mat"))
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	mustSubmit(t, v, visibleRecord(5, 5, 1))
	mustSubmit(t, v, visibleRecord(5, 3, 2))
	mustSubmit(t, v, visibleRecord(5, 7, 3))
	record, ok, err := v.Record(5)
	if err != nil || !ok {
		t.Fatalf("Record failed: %v/%v", ok, err)
	}
	if record.Depth != 3 || record.PrimitiveID != 2 {
		t.Fatalf("winning record = %+v, want depth 3 from primitive 2", record)
	}
	if got := len(v.Pending()); got != 1 {
		t.Fatalf("pending pixels = %d, want a single pixel", got)
	}
}

func TestResolveWritesMaterialColor(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	mat := visibleMaterial("mat")
	mustRegisterVisible(t, v, mat)
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	mustSubmit(t, v, visibleRecord(7, 2, 1))
	report, err := v.Resolve()
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if report.Resolved != 1 || report.BudgetSkipped != 0 || report.Stale != 0 {
		t.Fatalf("report = %+v, want one resolved pixel", report)
	}
	color, ok, err := v.Color(7)
	if err != nil || !ok {
		t.Fatalf("Color failed: %v/%v", ok, err)
	}
	if color != mat.Color {
		t.Fatalf("color = %+v, want the material color %+v", color, mat.Color)
	}
	if got := len(v.Pending()); got != 0 {
		t.Fatalf("pending after resolve = %d, want 0", got)
	}
}

func TestBucketBudgetLeavesPending(t *testing.T) {
	cfg := defaultVisibleConfig()
	cfg.Width = 20
	cfg.Height = 10
	cfg.BucketBudget = 100
	v := impl.NewVisibleBufferMaterial(cfg)
	mustRegisterVisible(t, v, visibleMaterial("mat"))
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	for pixel := 0; pixel < 150; pixel++ {
		mustSubmit(t, v, visibleRecord(pixel, 1, pixel))
	}
	report, err := v.Resolve()
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if report.Resolved != 100 || report.BudgetSkipped != 50 {
		t.Fatalf("report = %+v, want 100 resolved and 50 skipped", report)
	}
	if got := len(v.Pending()); got != 50 {
		t.Fatalf("pending = %d, want 50", got)
	}
	if _, ok, err := v.Color(99); err != nil || !ok {
		t.Fatalf("color of a resolved pixel = %v/%v", ok, err)
	}
	if _, ok, err := v.Color(149); err != nil || ok {
		t.Fatalf("color of a skipped pixel = %v/%v, want not written", ok, err)
	}
}

func TestLayoutsUseSeparateBuckets(t *testing.T) {
	cfg := defaultVisibleConfig()
	cfg.BucketBudget = 100
	v := impl.NewVisibleBufferMaterial(cfg)
	mat := visibleMaterial("mat")
	mat.Layouts = []string{"pos", "uv"}
	mustRegisterVisible(t, v, mat)
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	for pixel := 0; pixel < 60; pixel++ {
		record := visibleRecord(pixel, 1, pixel)
		record.LayoutID = "pos"
		mustSubmit(t, v, record)
	}
	for pixel := 60; pixel < 120; pixel++ {
		record := visibleRecord(pixel, 1, pixel)
		record.LayoutID = "uv"
		mustSubmit(t, v, record)
	}
	report, err := v.Resolve()
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if report.Resolved != 120 || report.BudgetSkipped != 0 {
		t.Fatalf("report = %+v, want all 120 resolved across two buckets", report)
	}
	pos, err := v.Bucket("mat", "pos")
	if err != nil {
		t.Fatalf("Bucket failed: %v", err)
	}
	if pos.Resolved != 60 || pos.Limit != 100 {
		t.Fatalf("pos bucket = %+v, want 60 resolved under a limit of 100", pos)
	}
}

func TestGenerationInvalidation(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	mustRegisterVisible(t, v, visibleMaterial("mat"))
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	for pixel := 0; pixel < 3; pixel++ {
		mustSubmit(t, v, visibleRecord(pixel, 1, pixel))
	}
	if got := v.BumpVisibility(); got != 1 {
		t.Fatalf("BumpVisibility = %d, want 1", got)
	}
	if got := v.Generation(); got != 1 {
		t.Fatalf("Generation = %d, want 1", got)
	}
	report, err := v.Resolve()
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if report.Stale != 3 || report.Placeholder != 3 || report.Resolved != 0 {
		t.Fatalf("report = %+v, want three stale records", report)
	}
	if got := len(v.Pending()); got != 0 {
		t.Fatalf("pending after stale resolve = %d, want 0", got)
	}
	color, ok, err := v.Color(0)
	if err != nil || !ok {
		t.Fatalf("placeholder color = %v/%v, want written", ok, err)
	}
	if color.X != 0.25 || color.Y != 0.25 || color.Z != 0.25 {
		t.Fatalf("placeholder color = %+v, want the neutral fallback", color)
	}
}

func TestPendingBudget(t *testing.T) {
	cfg := defaultVisibleConfig()
	cfg.MaxPending = 2
	v := impl.NewVisibleBufferMaterial(cfg)
	mustRegisterVisible(t, v, visibleMaterial("mat"))
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	mustSubmit(t, v, visibleRecord(0, 1, 1))
	mustSubmit(t, v, visibleRecord(1, 1, 2))
	if err := v.SubmitRecord(visibleRecord(2, 1, 3)); !errors.Is(err, impl.ErrPendingFull) {
		t.Fatalf("third pending record error = %v, want ErrPendingFull", err)
	}
	if got := len(v.Pending()); got != 2 {
		t.Fatalf("pending = %d, want 2", got)
	}
}

func TestSnapshotRestorePending(t *testing.T) {
	cfg := defaultVisibleConfig()
	cfg.BucketBudget = 100
	v := impl.NewVisibleBufferMaterial(cfg)
	mustRegisterVisible(t, v, visibleMaterial("mat"))
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	for pixel := 0; pixel < 120; pixel++ {
		mustSubmit(t, v, visibleRecord(pixel, 1, pixel))
	}
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	before := v.Pending()
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewVisibleBufferMaterial(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after := restored.Pending()
	if len(after) != len(before) {
		t.Fatalf("restored pending = %d, want %d", len(after), len(before))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("restored pending differs at %d: %d vs %d", i, after[i], before[i])
		}
	}
	report, err := restored.Resolve()
	if err != nil {
		t.Fatalf("Resolve after restore failed: %v", err)
	}
	if report.Resolved != 0 || report.BudgetSkipped != len(before) {
		t.Fatalf("report after restore = %+v, want every pending pixel skipped", report)
	}
	stable := restored.Stats()
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Stats(); got != stable {
		t.Fatalf("stats after bad restore = %+v, want %+v", got, stable)
	}
}

func TestConcurrentSubmitNearestWins(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	mustRegisterVisible(t, v, visibleMaterial("mat"))
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	const workers = 20
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			errs <- v.SubmitRecord(visibleRecord(3, float64(index+1), index+1))
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent SubmitRecord failed: %v", err)
		}
	}
	record, ok, err := v.Record(3)
	if err != nil || !ok {
		t.Fatalf("Record failed: %v/%v", ok, err)
	}
	if record.Depth != 1 {
		t.Fatalf("winning depth = %v, want the nearest depth 1", record.Depth)
	}
	if got := len(v.Pending()); got != 1 {
		t.Fatalf("pending pixels = %d, want 1", got)
	}
}

func TestStatsCounts(t *testing.T) {
	v := impl.NewVisibleBufferMaterial(defaultVisibleConfig())
	first := visibleMaterial("first")
	first.Layouts = []string{"pos", "uv"}
	second := visibleMaterial("second")
	mustRegisterVisible(t, v, first)
	mustRegisterVisible(t, v, second)
	if err := v.BeginFrame(); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
	record := visibleRecord(0, 1, 1)
	record.MaterialID = "first"
	record.LayoutID = "pos"
	mustSubmit(t, v, record)
	record = visibleRecord(1, 1, 2)
	record.MaterialID = "first"
	record.LayoutID = "uv"
	mustSubmit(t, v, record)
	record = visibleRecord(2, 1, 3)
	record.MaterialID = "second"
	record.LayoutID = "pos"
	mustSubmit(t, v, record)
	stats := v.Stats()
	if stats.Materials != 2 || stats.Layouts != 3 || stats.Records != 3 || stats.Pending != 3 {
		t.Fatalf("stats before resolve = %+v, want 2 materials, 3 layouts and 3 pending records", stats)
	}
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	stats = v.Stats()
	if stats.Resolved != 3 || stats.Pending != 0 || stats.Records != 3 {
		t.Fatalf("stats after resolve = %+v, want 3 resolved records", stats)
	}
	if stats.Generation != 0 {
		t.Fatalf("generation = %d, want 0", stats.Generation)
	}
}
