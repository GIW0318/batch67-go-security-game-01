package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-render-05"
)

func defaultStereoConfig() impl.StereoConfig {
	return impl.StereoConfig{MaxInstances: 8, MaxEyeIndices: 1000}
}

func identityMat() impl.Mat4 {
	var m impl.Mat4
	m.M[0] = 1
	m.M[5] = 1
	m.M[10] = 1
	m.M[15] = 1
	return m
}

func translateXMat(tx float64) impl.Mat4 {
	m := identityMat()
	m.M[3] = tx
	return m
}

func stereoInstance(id string, x, radius float64) impl.Instance {
	return impl.Instance{
		ID:         id,
		Center:     impl.Vec3{X: x},
		Radius:     radius,
		ViewMask:   3,
		IndexCount: 6,
	}
}

func newStereo(t *testing.T) *impl.StereoViewMask {
	t.Helper()
	s := impl.NewStereoViewMask(defaultStereoConfig())
	if err := s.SetCamera(0, identityMat()); err != nil {
		t.Fatalf("SetCamera left failed: %v", err)
	}
	if err := s.SetCamera(1, identityMat()); err != nil {
		t.Fatalf("SetCamera right failed: %v", err)
	}
	if err := s.BindSlice(0, "left-slice"); err != nil {
		t.Fatalf("BindSlice left failed: %v", err)
	}
	if err := s.BindSlice(1, "right-slice"); err != nil {
		t.Fatalf("BindSlice right failed: %v", err)
	}
	return s
}

func mustAddInstance(t *testing.T, s *impl.StereoViewMask, inst impl.Instance) {
	t.Helper()
	if err := s.AddInstance(inst); err != nil {
		t.Fatalf("AddInstance(%q) failed: %v", inst.ID, err)
	}
}

func TestSetCameraValidation(t *testing.T) {
	s := impl.NewStereoViewMask(defaultStereoConfig())
	if err := s.SetCamera(2, identityMat()); !errors.Is(err, impl.ErrBadEye) {
		t.Fatalf("eye 2 error = %v, want ErrBadEye", err)
	}
	if err := s.SetCamera(-1, identityMat()); !errors.Is(err, impl.ErrBadEye) {
		t.Fatalf("negative eye error = %v, want ErrBadEye", err)
	}
	nan := identityMat()
	nan.M[0] = math.NaN()
	if err := s.SetCamera(0, nan); !errors.Is(err, impl.ErrBadMatrix) {
		t.Fatalf("non finite matrix error = %v, want ErrBadMatrix", err)
	}
	if got := s.CameraGeneration(); got != 0 {
		t.Fatalf("generation after rejected cameras = %d, want 0", got)
	}
	if err := s.SetCamera(0, identityMat()); err != nil {
		t.Fatalf("valid left camera failed: %v", err)
	}
	if err := s.SetCamera(1, identityMat()); err != nil {
		t.Fatalf("valid right camera failed: %v", err)
	}
	if got := s.CameraGeneration(); got != 2 {
		t.Fatalf("CameraGeneration = %d, want 2", got)
	}
}

func TestAddInstanceValidation(t *testing.T) {
	s := newStereo(t)
	if err := s.AddInstance(impl.Instance{ID: " "}); !errors.Is(err, impl.ErrInvalidInstance) {
		t.Fatalf("blank id error = %v, want ErrInvalidInstance", err)
	}
	nanCenter := stereoInstance("nan-center", 0, 0.5)
	nanCenter.Center.Z = math.NaN()
	if err := s.AddInstance(nanCenter); !errors.Is(err, impl.ErrInvalidInstance) {
		t.Fatalf("non finite center error = %v, want ErrInvalidInstance", err)
	}
	zeroRadius := stereoInstance("zero-radius", 0, 0)
	if err := s.AddInstance(zeroRadius); !errors.Is(err, impl.ErrInvalidInstance) {
		t.Fatalf("zero radius error = %v, want ErrInvalidInstance", err)
	}
	noMask := stereoInstance("no-mask", 0, 0.5)
	noMask.ViewMask = 0
	if err := s.AddInstance(noMask); !errors.Is(err, impl.ErrBadMask) {
		t.Fatalf("empty view mask error = %v, want ErrBadMask", err)
	}
	wideMask := stereoInstance("wide-mask", 0, 0.5)
	wideMask.ViewMask = 4
	if err := s.AddInstance(wideMask); !errors.Is(err, impl.ErrBadMask) {
		t.Fatalf("third view bit error = %v, want ErrBadMask", err)
	}
	mustAddInstance(t, s, stereoInstance("solid", 0, 0.5))
	if err := s.AddInstance(stereoInstance("solid", 1, 0.5)); !errors.Is(err, impl.ErrDuplicateInstance) {
		t.Fatalf("duplicate instance error = %v, want ErrDuplicateInstance", err)
	}
	if got := s.InstanceCount(); got != 1 {
		t.Fatalf("InstanceCount = %d, want 1", got)
	}
}

func TestInstanceLimit(t *testing.T) {
	cfg := defaultStereoConfig()
	cfg.MaxInstances = 2
	s := impl.NewStereoViewMask(cfg)
	if err := s.SetCamera(0, identityMat()); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	if err := s.SetCamera(1, identityMat()); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	mustAddInstance(t, s, stereoInstance("a", 0, 0.5))
	mustAddInstance(t, s, stereoInstance("b", 0.2, 0.5))
	if err := s.AddInstance(stereoInstance("c", 0.4, 0.5)); !errors.Is(err, impl.ErrInstanceLimit) {
		t.Fatalf("instance over cap error = %v, want ErrInstanceLimit", err)
	}
	if got := s.InstanceCount(); got != 2 {
		t.Fatalf("InstanceCount = %d, want 2", got)
	}
}

func TestCullSphereBothEyes(t *testing.T) {
	s := newStereo(t)
	mustAddInstance(t, s, stereoInstance("center", 0, 0.5))
	mask, err := s.CullSphere("center")
	if err != nil {
		t.Fatalf("CullSphere failed: %v", err)
	}
	if mask != 3 {
		t.Fatalf("mask = %d, want both view bits", mask)
	}
}

func TestCullSphereOutside(t *testing.T) {
	s := newStereo(t)
	mustAddInstance(t, s, stereoInstance("side", 3, 0.5))
	far := stereoInstance("far", 0, 0.5)
	far.Center.Z = 5
	mustAddInstance(t, s, far)
	if mask, err := s.CullSphere("side"); err != nil || mask != 0 {
		t.Fatalf("side mask = %d/%v, want 0", mask, err)
	}
	if mask, err := s.CullSphere("far"); err != nil || mask != 0 {
		t.Fatalf("far mask = %d/%v, want 0", mask, err)
	}
	if _, err := s.CullSphere("ghost"); !errors.Is(err, impl.ErrInstanceNotFound) {
		t.Fatalf("unknown instance error = %v, want ErrInstanceNotFound", err)
	}
}

func TestPerEyeVisibility(t *testing.T) {
	s := newStereo(t)
	mustAddInstance(t, s, stereoInstance("left-edge", -1.2, 0.15))
	if err := s.SetCamera(1, translateXMat(0.5)); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	mask, err := s.CullSphere("left-edge")
	if err != nil {
		t.Fatalf("CullSphere failed: %v", err)
	}
	if mask != 2 {
		t.Fatalf("mask = %d, want the right view bit only", mask)
	}
	if err := s.SetCamera(1, identityMat()); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	if err := s.SetCamera(0, translateXMat(0.5)); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	mask, err = s.CullSphere("left-edge")
	if err != nil {
		t.Fatalf("CullSphere failed: %v", err)
	}
	if mask != 1 {
		t.Fatalf("mask = %d, want the left view bit only", mask)
	}
}

func TestDeclaredMaskRestrictsCommands(t *testing.T) {
	s := newStereo(t)
	inst := stereoInstance("left-only", 0, 0.5)
	inst.ViewMask = 1
	mustAddInstance(t, s, inst)
	report, err := s.BuildCommands()
	if err != nil {
		t.Fatalf("BuildCommands failed: %v", err)
	}
	commands, err := s.Commands()
	if err != nil {
		t.Fatalf("Commands failed: %v", err)
	}
	if len(commands) != 1 || commands[0].ViewMask != 1 {
		t.Fatalf("commands = %+v, want one command masked to the left view", commands)
	}
	if !s.EyeValid(0) {
		t.Fatalf("left eye reported invalid despite a visible instance")
	}
	if s.EyeValid(1) {
		t.Fatalf("right eye reported valid without any visible instance")
	}
	if len(report.InvalidEyes) != 1 || report.InvalidEyes[0] != 1 {
		t.Fatalf("invalid eyes = %v, want only the right eye", report.InvalidEyes)
	}
	if got, err := s.EyeIndices(1); err != nil || got != 0 {
		t.Fatalf("right eye indices = %d/%v, want 0", got, err)
	}
	if got, err := s.EyeIndices(0); err != nil || got != 6 {
		t.Fatalf("left eye indices = %d/%v, want 6", got, err)
	}
}

func TestBuildRequiresCamerasAndSlices(t *testing.T) {
	bare := impl.NewStereoViewMask(defaultStereoConfig())
	mustAddInstance(t, bare, stereoInstance("a", 0, 0.5))
	if _, err := bare.BuildCommands(); !errors.Is(err, impl.ErrCameraMissing) {
		t.Fatalf("missing camera error = %v, want ErrCameraMissing", err)
	}
	if err := bare.SetCamera(0, identityMat()); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	if err := bare.SetCamera(1, identityMat()); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	if err := bare.BindSlice(2, "extra"); !errors.Is(err, impl.ErrBadEye) {
		t.Fatalf("bad slice eye error = %v, want ErrBadEye", err)
	}
	if err := bare.BindSlice(0, " "); !errors.Is(err, impl.ErrBadSlice) {
		t.Fatalf("blank slice target error = %v, want ErrBadSlice", err)
	}
	report, err := bare.BuildCommands()
	if err != nil {
		t.Fatalf("BuildCommands without slices failed: %v", err)
	}
	if bare.EyeValid(0) || bare.EyeValid(1) {
		t.Fatalf("an unbound eye reported valid")
	}
	if len(report.InvalidEyes) != 2 || report.InvalidEyes[0] != 0 || report.InvalidEyes[1] != 1 {
		t.Fatalf("invalid eyes = %v, want both eyes", report.InvalidEyes)
	}
}

func TestCommandsSortedAndCulled(t *testing.T) {
	s := newStereo(t)
	mustAddInstance(t, s, stereoInstance("b", 0, 0.5))
	mustAddInstance(t, s, stereoInstance("a", 0.1, 0.5))
	mustAddInstance(t, s, stereoInstance("z", 6, 0.2))
	report, err := s.BuildCommands()
	if err != nil {
		t.Fatalf("BuildCommands failed: %v", err)
	}
	if report.Instances != 3 || report.Culled != 1 {
		t.Fatalf("report = %+v, want three instances with one culled", report)
	}
	commands, err := s.Commands()
	if err != nil {
		t.Fatalf("Commands failed: %v", err)
	}
	if len(commands) != 2 {
		t.Fatalf("commands = %+v, want two entries", commands)
	}
	if commands[0].InstanceID != "a" || commands[1].InstanceID != "b" {
		t.Fatalf("command order = %s/%s, want a then b", commands[0].InstanceID, commands[1].InstanceID)
	}
	if report.LeftCount != 2 || report.RightCount != 2 {
		t.Fatalf("per eye counts = %d/%d, want 2/2", report.LeftCount, report.RightCount)
	}
	if mask, err := s.EyeMask("z"); err != nil || mask != 0 {
		t.Fatalf("culled instance mask = %d/%v, want 0", mask, err)
	}
}

func TestEyeIndexBudgetDropsWholeInstance(t *testing.T) {
	cfg := defaultStereoConfig()
	cfg.MaxEyeIndices = 10
	s := impl.NewStereoViewMask(cfg)
	if err := s.SetCamera(0, identityMat()); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	if err := s.SetCamera(1, identityMat()); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	if err := s.BindSlice(0, "left-slice"); err != nil {
		t.Fatalf("BindSlice failed: %v", err)
	}
	if err := s.BindSlice(1, "right-slice"); err != nil {
		t.Fatalf("BindSlice failed: %v", err)
	}
	for _, id := range []string{"a", "b", "c"} {
		mustAddInstance(t, s, stereoInstance(id, 0, 0.5))
	}
	report, err := s.BuildCommands()
	if err != nil {
		t.Fatalf("BuildCommands failed: %v", err)
	}
	if report.Dropped != 2 {
		t.Fatalf("dropped = %d, want 2", report.Dropped)
	}
	if report.LeftIndices != 6 || report.RightIndices != 6 {
		t.Fatalf("per eye indices = %d/%d, want 6/6", report.LeftIndices, report.RightIndices)
	}
	commands, err := s.Commands()
	if err != nil {
		t.Fatalf("Commands failed: %v", err)
	}
	if len(commands) != 1 || commands[0].InstanceID != "a" {
		t.Fatalf("commands = %+v, want only the first instance by id", commands)
	}
	if commands[0].ViewMask != 3 {
		t.Fatalf("kept instance mask = %d, want it drawn for both eyes", commands[0].ViewMask)
	}
}

func TestEmptyEyeInvalid(t *testing.T) {
	s := newStereo(t)
	mustAddInstance(t, s, stereoInstance("left-edge", -1.2, 0.15))
	if err := s.SetCamera(1, translateXMat(0.5)); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	report, err := s.BuildCommands()
	if err != nil {
		t.Fatalf("BuildCommands failed: %v", err)
	}
	if report.LeftCount != 0 || report.RightCount != 1 {
		t.Fatalf("per eye counts = %d/%d, want 0/1", report.LeftCount, report.RightCount)
	}
	if len(report.InvalidEyes) != 1 || report.InvalidEyes[0] != 0 {
		t.Fatalf("invalid eyes = %v, want only the left eye", report.InvalidEyes)
	}
	if s.EyeValid(0) {
		t.Fatalf("left eye reported valid without any visible instance")
	}
	if got, err := s.EyeIndices(0); err != nil || got != 0 {
		t.Fatalf("left eye indices = %d/%v, want 0", got, err)
	}
	if got, err := s.EyeIndices(1); err != nil || got != 6 {
		t.Fatalf("right eye indices = %d/%v, want 6", got, err)
	}
}

func TestCameraChangeInvalidates(t *testing.T) {
	s := newStereo(t)
	mustAddInstance(t, s, stereoInstance("center", 0, 0.5))
	if _, err := s.BuildCommands(); err != nil {
		t.Fatalf("BuildCommands failed: %v", err)
	}
	if _, err := s.Commands(); err != nil {
		t.Fatalf("Commands failed: %v", err)
	}
	if err := s.SetCamera(1, translateXMat(-0.5)); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	if _, err := s.Commands(); !errors.Is(err, impl.ErrStaleMasks) {
		t.Fatalf("commands after a camera change error = %v, want ErrStaleMasks", err)
	}
	report, err := s.BuildCommands()
	if err != nil {
		t.Fatalf("rebuild failed: %v", err)
	}
	if report.Generation != 3 {
		t.Fatalf("report generation = %d, want 3", report.Generation)
	}
	if got := s.CameraGeneration(); got != 3 {
		t.Fatalf("CameraGeneration = %d, want 3", got)
	}
	if _, err := s.Commands(); err != nil {
		t.Fatalf("Commands after rebuild failed: %v", err)
	}
}

func TestSnapshotRestore(t *testing.T) {
	s := newStereo(t)
	mustAddInstance(t, s, stereoInstance("a", 0, 0.5))
	mustAddInstance(t, s, stereoInstance("b", 0.2, 0.5))
	if _, err := s.BuildCommands(); err != nil {
		t.Fatalf("BuildCommands failed: %v", err)
	}
	before, err := s.Commands()
	if err != nil {
		t.Fatalf("Commands failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewStereoViewMask(defaultStereoConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := restored.Commands()
	if err != nil {
		t.Fatalf("restored Commands failed: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("restored commands = %+v, want %+v", after, before)
	}
	if got := restored.CameraGeneration(); got != s.CameraGeneration() {
		t.Fatalf("restored generation = %d, want %d", got, s.CameraGeneration())
	}
	if target, err := restored.SliceTarget(1); err != nil || target != "right-slice" {
		t.Fatalf("restored slice target = %q/%v, want right-slice", target, err)
	}
	first, err := restored.EyeMask("a")
	if err != nil {
		t.Fatalf("EyeMask failed: %v", err)
	}
	if first != 3 {
		t.Fatalf("restored mask = %d, want 3", first)
	}
	stable := restored.Stats()
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Stats(); got != stable {
		t.Fatalf("stats after bad restore = %+v, want %+v", got, stable)
	}
}

func TestConcurrentBuildSameTable(t *testing.T) {
	s := newStereo(t)
	for _, id := range []string{"a", "b", "c"} {
		mustAddInstance(t, s, stereoInstance(id, 0, 0.5))
	}
	const workers = 8
	var wg sync.WaitGroup
	tables := make([][]impl.DrawItem, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			if _, err := s.BuildCommands(); err != nil {
				errs[index] = err
				return
			}
			tables[index], errs[index] = s.Commands()
		}(i)
	}
	wg.Wait()
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent build %d failed: %v", i, errs[i])
		}
		if !reflect.DeepEqual(tables[i], tables[0]) {
			t.Fatalf("concurrent build %d produced a different command table", i)
		}
	}
	if len(tables[0]) != 3 {
		t.Fatalf("published commands = %d, want 3", len(tables[0]))
	}
	if got := s.CameraGeneration(); got != 2 {
		t.Fatalf("generation = %d, want the unchanged 2", got)
	}
}

func TestStatsCounts(t *testing.T) {
	s := newStereo(t)
	mustAddInstance(t, s, stereoInstance("a", 0, 0.5))
	mustAddInstance(t, s, stereoInstance("b", 0.2, 0.5))
	if _, err := s.BuildCommands(); err != nil {
		t.Fatalf("first BuildCommands failed: %v", err)
	}
	stats := s.Stats()
	if stats.Instances != 2 || stats.Commands != 2 || stats.Builds != 1 || stats.Culled != 0 {
		t.Fatalf("stats after the first build = %+v", stats)
	}
	if err := s.SetCamera(0, translateXMat(-3)); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	if err := s.SetCamera(1, translateXMat(-3)); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	report, err := s.BuildCommands()
	if err != nil {
		t.Fatalf("second BuildCommands failed: %v", err)
	}
	if report.Culled != 2 {
		t.Fatalf("second report = %+v, want both instances culled", report)
	}
	stats = s.Stats()
	if stats.Builds != 2 || stats.Commands != 0 || stats.Culled != 2 || stats.Instances != 2 {
		t.Fatalf("stats after the second build = %+v", stats)
	}
	if stats.Generation != 4 {
		t.Fatalf("generation = %d, want 4", stats.Generation)
	}
}
