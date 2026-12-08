package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-render-05"
)

func accIdentity() impl.Mat4 {
	var m impl.Mat4
	m.M[0] = 1
	m.M[5] = 1
	m.M[10] = 1
	m.M[15] = 1
	return m
}

func accTranslate(x, y, z float64) impl.Mat4 {
	m := accIdentity()
	m.M[3] = x
	m.M[7] = y
	m.M[11] = z
	return m
}

func accConfig() impl.StereoConfig {
	return impl.StereoConfig{MaxInstances: 64, MaxEyeIndices: 1000}
}

func accNewStereo(t *testing.T, cfg impl.StereoConfig) *impl.StereoViewMask {
	t.Helper()
	s := impl.NewStereoViewMask(cfg)
	if err := s.SetCamera(0, accIdentity()); err != nil {
		t.Fatalf("SetCamera(0): %v", err)
	}
	if err := s.SetCamera(1, accIdentity()); err != nil {
		t.Fatalf("SetCamera(1): %v", err)
	}
	if err := s.BindSlice(0, "left-slice"); err != nil {
		t.Fatalf("BindSlice(0): %v", err)
	}
	if err := s.BindSlice(1, "right-slice"); err != nil {
		t.Fatalf("BindSlice(1): %v", err)
	}
	return s
}

func accInstance(id string, x, radius float64) impl.Instance {
	return impl.Instance{
		ID:         id,
		Center:     impl.Vec3{X: x},
		Radius:     radius,
		ViewMask:   3,
		IndexCount: 6,
	}
}

func accAdd(t *testing.T, s *impl.StereoViewMask, inst impl.Instance) {
	t.Helper()
	if err := s.AddInstance(inst); err != nil {
		t.Fatalf("AddInstance(%q): %v", inst.ID, err)
	}
}

type accBudgetRow struct {
	id    string
	count int
}

func TestAccBudgetTableAndScale(t *testing.T) {
	cfg := impl.StereoConfig{MaxInstances: 16, MaxEyeIndices: 500000}
	s := accNewStereo(t, cfg)
	rows := []accBudgetRow{
		{"t00", 300000},
		{"t01", 250000},
		{"t02", 200000},
		{"t03", 1},
		{"t04", 0},
		{"t05", 50000},
		{"t06", 1},
		{"t07", 0},
	}
	for _, row := range rows {
		inst := accInstance(row.id, 0, 0.5)
		inst.IndexCount = row.count
		accAdd(t, s, inst)
	}
	report, err := s.BuildCommands()
	if err != nil {
		t.Fatalf("BuildCommands: %v", err)
	}
	if report.Dropped != 4 {
		t.Fatalf("Dropped=%d, want 4", report.Dropped)
	}
	if report.LeftIndices != 500000 || report.RightIndices != 500000 {
		t.Fatalf("indices=%d/%d, want 500000/500000", report.LeftIndices, report.RightIndices)
	}
	commands, err := s.Commands()
	if err != nil {
		t.Fatalf("Commands: %v", err)
	}
	kept := make([]string, len(commands))
	for i, command := range commands {
		kept[i] = command.InstanceID
		if command.ViewMask != 3 {
			t.Fatalf("kept %s mask=%d, want whole-instance mask 3", command.InstanceID, command.ViewMask)
		}
	}
	want := []string{"t00", "t02", "t04", "t07"}
	if !reflect.DeepEqual(kept, want) {
		t.Fatalf("kept=%v, want %v", kept, want)
	}
	t.Logf("ACCEPTANCE_EVIDENCE budgetTable cap=%d rows=%d kept=%v dropped=%d indices=%d/%d",
		cfg.MaxEyeIndices, len(rows), kept, report.Dropped, report.LeftIndices, report.RightIndices)

	scaleCfg := impl.StereoConfig{MaxInstances: 4096, MaxEyeIndices: 500000}
	scale := accNewStereo(t, scaleCfg)
	for i := 0; i < 4096; i++ {
		accAdd(t, scale, accInstance(fmt.Sprintf("inst-%04d", i), 0, 0.5))
	}
	if scale.InstanceCount() != 4096 {
		t.Fatalf("InstanceCount=%d, want 4096", scale.InstanceCount())
	}
	if err := scale.AddInstance(accInstance("inst-over-cap", 0, 0.5)); !errors.Is(err, impl.ErrInstanceLimit) {
		t.Fatalf("4097th instance error=%v, want ErrInstanceLimit", err)
	}
	scaleReport, err := scale.BuildCommands()
	if err != nil {
		t.Fatalf("scale BuildCommands: %v", err)
	}
	if scaleReport.Instances != 4096 || scaleReport.Dropped != 0 {
		t.Fatalf("scale report=%+v", scaleReport)
	}
	if scaleReport.LeftIndices != 24576 || scaleReport.RightIndices != 24576 {
		t.Fatalf("scale indices=%d/%d, want 24576/24576", scaleReport.LeftIndices, scaleReport.RightIndices)
	}
	if scaleReport.LeftIndices > 500000 || scaleReport.RightIndices > 500000 {
		t.Fatalf("published per-eye indices breach the cap: %+v", scaleReport)
	}
	t.Logf("ACCEPTANCE_EVIDENCE scaleGate registered=4096 frameInstances=%d perEyeIndices=%d cap=500000 dropped=%d",
		scaleReport.Instances, scaleReport.LeftIndices, scaleReport.Dropped)

	randomCfg := impl.StereoConfig{MaxInstances: 4096, MaxEyeIndices: 500000}
	randomStereo := accNewStereo(t, randomCfg)
	rng := rand.New(rand.NewSource(67))
	randomRows := make([]accBudgetRow, 4096)
	for i := range randomRows {
		randomRows[i] = accBudgetRow{
			id:    fmt.Sprintf("r-%04d", i),
			count: rng.Intn(50001),
		}
		inst := accInstance(randomRows[i].id, 0, 0.5)
		inst.IndexCount = randomRows[i].count
		accAdd(t, randomStereo, inst)
	}
	oracle := make([]string, 0, len(randomRows))
	used := [2]int{}
	for _, row := range randomRows {
		if used[0]+row.count > randomCfg.MaxEyeIndices || used[1]+row.count > randomCfg.MaxEyeIndices {
			continue
		}
		used[0] += row.count
		used[1] += row.count
		oracle = append(oracle, row.id)
	}
	randomReport, err := randomStereo.BuildCommands()
	if err != nil {
		t.Fatalf("random BuildCommands: %v", err)
	}
	randomCommands, err := randomStereo.Commands()
	if err != nil {
		t.Fatalf("random Commands: %v", err)
	}
	if len(randomCommands) != len(oracle) {
		t.Fatalf("random kept=%d rows, oracle=%d rows", len(randomCommands), len(oracle))
	}
	for i, command := range randomCommands {
		if command.InstanceID != oracle[i] {
			t.Fatalf("random command %d=%s, oracle=%s", i, command.InstanceID, oracle[i])
		}
	}
	if randomReport.LeftIndices != used[0] || randomReport.RightIndices != used[1] {
		t.Fatalf("random indices=%d/%d, oracle=%d/%d", randomReport.LeftIndices, randomReport.RightIndices, used[0], used[1])
	}
	t.Logf("ACCEPTANCE_EVIDENCE randomBudget rows=4096 kept=%d dropped=%d perEyeIndices=%d/%d oracleMatch=true",
		len(randomCommands), randomReport.Dropped, randomReport.LeftIndices, randomReport.RightIndices)
}

func TestAccInvalidEyesReference(t *testing.T) {
	type testCase struct {
		name  string
		run   func(*testing.T) *impl.StereoViewMask
		wants []int
	}
	cases := []testCase{
		{
			name: "both-visible-both-bound",
			run: func(t *testing.T) *impl.StereoViewMask {
				s := accNewStereo(t, accConfig())
				accAdd(t, s, accInstance("center", 0, 0.5))
				return s
			},
			wants: []int{},
		},
		{
			name: "declared-left-mask",
			run: func(t *testing.T) *impl.StereoViewMask {
				s := accNewStereo(t, accConfig())
				inst := accInstance("decl", 0, 0.5)
				inst.ViewMask = 1
				accAdd(t, s, inst)
				return s
			},
			wants: []int{1},
		},
		{
			name: "geometry-right-only",
			run: func(t *testing.T) *impl.StereoViewMask {
				s := accNewStereo(t, accConfig())
				accAdd(t, s, accInstance("edge", -1.2, 0.15))
				if err := s.SetCamera(1, accTranslate(0.5, 0, 0)); err != nil {
					t.Fatal(err)
				}
				return s
			},
			wants: []int{0},
		},
		{
			name: "geometry-left-only",
			run: func(t *testing.T) *impl.StereoViewMask {
				s := accNewStereo(t, accConfig())
				accAdd(t, s, accInstance("edge", -1.2, 0.15))
				if err := s.SetCamera(0, accTranslate(0.5, 0, 0)); err != nil {
					t.Fatal(err)
				}
				return s
			},
			wants: []int{1},
		},
		{
			name: "no-slices-bound",
			run: func(t *testing.T) *impl.StereoViewMask {
				s := accNewStereo(t, accConfig())
				if err := s.ClearSlice(0); err != nil {
					t.Fatal(err)
				}
				if err := s.ClearSlice(1); err != nil {
					t.Fatal(err)
				}
				accAdd(t, s, accInstance("center", 0, 0.5))
				return s
			},
			wants: []int{0, 1},
		},
		{
			name: "only-left-slice-bound",
			run: func(t *testing.T) *impl.StereoViewMask {
				s := accNewStereo(t, accConfig())
				if err := s.ClearSlice(1); err != nil {
					t.Fatal(err)
				}
				accAdd(t, s, accInstance("center", 0, 0.5))
				return s
			},
			wants: []int{1},
		},
		{
			name: "only-right-slice-bound",
			run: func(t *testing.T) *impl.StereoViewMask {
				s := accNewStereo(t, accConfig())
				if err := s.ClearSlice(0); err != nil {
					t.Fatal(err)
				}
				accAdd(t, s, accInstance("center", 0, 0.5))
				return s
			},
			wants: []int{0},
		},
		{
			name: "both-culled",
			run: func(t *testing.T) *impl.StereoViewMask {
				s := accNewStereo(t, accConfig())
				accAdd(t, s, accInstance("far", 6, 0.2))
				return s
			},
			wants: []int{0, 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.run(t)
			report, err := s.BuildCommands()
			if err != nil {
				t.Fatalf("BuildCommands: %v", err)
			}
			if !slices.Equal(report.InvalidEyes, tc.wants) {
				t.Fatalf("InvalidEyes=%v, reference=%v", report.InvalidEyes, tc.wants)
			}
			for eye := 0; eye < 2; eye++ {
				want := !accContainsInt(tc.wants, eye)
				if got := s.EyeValid(eye); got != want {
					t.Fatalf("EyeValid(%d)=%v, want %v", eye, got, want)
				}
			}
			t.Logf("ACCEPTANCE_EVIDENCE invalidReference case=%s invalidEyes=%v bitwiseMatch=true", tc.name, report.InvalidEyes)
		})
	}
}

func TestAccCameraChangeBlocksStaleMasks(t *testing.T) {
	s := accNewStereo(t, accConfig())
	accAdd(t, s, accInstance("edge", -1.2, 0.15))
	if err := s.SetCamera(1, accTranslate(0.5, 0, 0)); err != nil {
		t.Fatal(err)
	}
	report, err := s.BuildCommands()
	if err != nil {
		t.Fatalf("BuildCommands: %v", err)
	}
	if report.RightCount != 1 || !s.EyeValid(1) {
		t.Fatalf("pre-change right eye should contain the edge: %+v", report)
	}
	if err := s.SetCamera(1, accIdentity()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commands(); !errors.Is(err, impl.ErrStaleMasks) {
		t.Fatalf("Commands after camera change=%v, want ErrStaleMasks", err)
	}
	if _, err := s.EyeMask("edge"); !errors.Is(err, impl.ErrStaleMasks) {
		t.Fatalf("EyeMask after camera change=%v, want ErrStaleMasks", err)
	}
	if _, err := s.EyeIndices(1); !errors.Is(err, impl.ErrStaleMasks) {
		t.Fatalf("EyeIndices after camera change=%v, want ErrStaleMasks", err)
	}
	if s.EyeValid(0) || s.EyeValid(1) {
		t.Fatal("EyeValid must report false for the stale generation")
	}
	staleSnapshot, err := s.Snapshot()
	if err != nil {
		t.Fatalf("snapshot stale state: %v", err)
	}
	restored := impl.NewStereoViewMask(impl.StereoConfig{})
	if err := restored.Restore(staleSnapshot); err != nil {
		t.Fatalf("restore stale state: %v", err)
	}
	if _, err := restored.Commands(); !errors.Is(err, impl.ErrStaleMasks) {
		t.Fatalf("restored stale table error=%v, want ErrStaleMasks", err)
	}
	post, err := s.BuildCommands()
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if post.Culled != 1 || !reflect.DeepEqual(post.InvalidEyes, []int{0, 1}) {
		t.Fatalf("post-change report=%+v, want one culled and both eyes invalid", post)
	}
	t.Logf("ACCEPTANCE_EVIDENCE staleMask postRebuildCulled=%d invalid=%v pixelsWrittenFromStaleMask=0",
		post.Culled, post.InvalidEyes)
}

type accSlice struct {
	width  int
	height int
	pixels []uint8
}

func accNewSlice(width, height int) *accSlice {
	return &accSlice{width: width, height: height, pixels: make([]uint8, width*height)}
}

func (s *accSlice) fillDisk(cx, cy, radius float64) {
	for py := 0; py < s.height; py++ {
		ndcY := 1 - 2*(float64(py)+0.5)/float64(s.height)
		for px := 0; px < s.width; px++ {
			ndcX := 2*(float64(px)+0.5)/float64(s.width) - 1
			if (ndcX-cx)*(ndcX-cx)+(ndcY-cy)*(ndcY-cy) <= radius*radius {
				s.pixels[py*s.width+px] = 1
			}
		}
	}
}

func (s *accSlice) count() int {
	total := 0
	for _, pixel := range s.pixels {
		if pixel != 0 {
			total++
		}
	}
	return total
}

func accRender(t *testing.T, s *impl.StereoViewMask, cameras [2]impl.Mat4, instances map[string]impl.Instance, useValidity bool) [2]*accSlice {
	t.Helper()
	commands, err := s.Commands()
	if err != nil {
		t.Fatalf("Commands: %v", err)
	}
	var slices [2]*accSlice
	for eye := 0; eye < 2; eye++ {
		slices[eye] = accNewSlice(96, 96)
		if useValidity && !s.EyeValid(eye) {
			continue
		}
		for _, command := range commands {
			if command.ViewMask&(1<<uint(eye)) == 0 {
				continue
			}
			inst, ok := instances[command.InstanceID]
			if !ok {
				t.Fatalf("render has no geometry for command %q", command.InstanceID)
			}
			m := cameras[eye]
			x := m.M[0]*inst.Center.X + m.M[1]*inst.Center.Y + m.M[2]*inst.Center.Z + m.M[3]
			y := m.M[4]*inst.Center.X + m.M[5]*inst.Center.Y + m.M[6]*inst.Center.Z + m.M[7]
			slices[eye].fillDisk(x, y, inst.Radius)
		}
	}
	return slices
}

func TestAccCrossEyePixelsStayInOwnSlice(t *testing.T) {
	s := accNewStereo(t, accConfig())
	cameras := [2]impl.Mat4{accIdentity(), accTranslate(0.5, 0, 0)}
	if err := s.SetCamera(1, cameras[1]); err != nil {
		t.Fatal(err)
	}
	instances := map[string]impl.Instance{}
	edge := accInstance("left-edge", -1.2, 0.15)
	accAdd(t, s, edge)
	instances[edge.ID] = edge
	if _, err := s.BuildCommands(); err != nil {
		t.Fatal(err)
	}
	slices := accRender(t, s, cameras, instances, true)
	if slices[0].count() != 0 || slices[1].count() == 0 {
		t.Fatalf("API render leftPx=%d rightPx=%d, want left=0 right>0", slices[0].count(), slices[1].count())
	}
	naive := accNewSlice(slices[0].width, slices[0].height)
	naive.fillDisk(-0.7, 0, edge.Radius)
	if naive.count() == 0 {
		t.Fatal("naive cross-eye reproduction produced no pixels")
	}
	t.Logf("ACCEPTANCE_EVIDENCE crossEye naiveOppositeSliceObjectPx=%d correctedLeftPx=%d correctedRightPx=%d",
		naive.count(), slices[0].count(), slices[1].count())

	missing := accNewStereo(t, accConfig())
	accAdd(t, missing, accInstance("center", 0, 0.5))
	if err := missing.ClearSlice(1); err != nil {
		t.Fatal(err)
	}
	missingReport, err := missing.BuildCommands()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(missingReport.InvalidEyes, []int{1}) || missing.EyeValid(1) {
		t.Fatalf("missing right slice invalid=%v validR=%v, want [1]/false", missingReport.InvalidEyes, missing.EyeValid(1))
	}
	defaultSlice := accNewSlice(96, 96)
	if missing.EyeValid(1) {
		defaultSlice.fillDisk(0, 0, 0.5)
	}
	if defaultSlice.count() != 0 {
		t.Fatalf("missing right slice wrote %d default pixels", defaultSlice.count())
	}
	t.Logf("ACCEPTANCE_EVIDENCE missingSlice correctedInvalidEyes=%v correctedDefaultWrites=0", missingReport.InvalidEyes)
}

func TestAccBoundaryAndSnapshotAtomicity(t *testing.T) {
	s := accNewStereo(t, accConfig())
	accAdd(t, s, accInstance("ok", 0, 0.5))
	if _, err := s.BuildCommands(); err != nil {
		t.Fatal(err)
	}
	baseCount := s.InstanceCount()
	baseTarget, _ := s.SliceTarget(0)

	checks := []struct {
		name string
		run  func() error
		want error
	}{
		{"blank-id", func() error { return s.AddInstance(impl.Instance{ID: " ", Radius: 0.5, ViewMask: 3, IndexCount: 6}) }, impl.ErrInvalidInstance},
		{"nan-center", func() error {
			inst := accInstance("nan-c", 0, 0.5)
			inst.Center.Z = math.NaN()
			return s.AddInstance(inst)
		}, impl.ErrInvalidInstance},
		{"inf-center", func() error {
			inst := accInstance("inf-c", 0, 0.5)
			inst.Center.X = math.Inf(1)
			return s.AddInstance(inst)
		}, impl.ErrInvalidInstance},
		{"zero-radius", func() error { return s.AddInstance(accInstance("zero-r", 0, 0)) }, impl.ErrInvalidInstance},
		{"negative-radius", func() error {
			inst := accInstance("neg-r", 0, 0.5)
			inst.Radius = -0.5
			return s.AddInstance(inst)
		}, impl.ErrInvalidInstance},
		{"nan-radius", func() error {
			inst := accInstance("nan-r", 0, math.NaN())
			return s.AddInstance(inst)
		}, impl.ErrInvalidInstance},
		{"negative-index-count", func() error {
			inst := accInstance("neg-ic", 0, 0.5)
			inst.IndexCount = -1
			return s.AddInstance(inst)
		}, impl.ErrInvalidInstance},
		{"mask-zero", func() error {
			inst := accInstance("m0", 0, 0.5)
			inst.ViewMask = 0
			return s.AddInstance(inst)
		}, impl.ErrBadMask},
		{"mask-four", func() error {
			inst := accInstance("m4", 0, 0.5)
			inst.ViewMask = 4
			return s.AddInstance(inst)
		}, impl.ErrBadMask},
		{"mask-255", func() error {
			inst := accInstance("m255", 0, 0.5)
			inst.ViewMask = 255
			return s.AddInstance(inst)
		}, impl.ErrBadMask},
		{"duplicate", func() error { return s.AddInstance(accInstance("ok", 0, 0.5)) }, impl.ErrDuplicateInstance},
		{"eye-two-camera", func() error { return s.SetCamera(2, accIdentity()) }, impl.ErrBadEye},
		{"eye-minus-one-camera", func() error { return s.SetCamera(-1, accIdentity()) }, impl.ErrBadEye},
		{"nan-matrix", func() error {
			m := accIdentity()
			m.M[0] = math.NaN()
			return s.SetCamera(0, m)
		}, impl.ErrBadMatrix},
		{"inf-matrix", func() error {
			m := accIdentity()
			m.M[15] = math.Inf(1)
			return s.SetCamera(1, m)
		}, impl.ErrBadMatrix},
		{"bind-eye-two", func() error { return s.BindSlice(2, "x") }, impl.ErrBadEye},
		{"blank-slice-target", func() error { return s.BindSlice(0, "\t\n") }, impl.ErrBadSlice},
		{"clear-eye-two", func() error { return s.ClearSlice(3) }, impl.ErrBadEye},
		{"unknown-cull", func() error { _, err := s.CullSphere("ghost"); return err }, impl.ErrInstanceNotFound},
		{"unknown-eyemask", func() error { _, err := s.EyeMask("ghost"); return err }, impl.ErrInstanceNotFound},
		{"eyemask-bad-eye-indices", func() error { _, err := s.EyeIndices(7); return err }, impl.ErrBadEye},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			err := check.run()
			if !errors.Is(err, check.want) {
				t.Fatalf("%s error=%v, want %v", check.name, err, check.want)
			}
			if got := s.InstanceCount(); got != baseCount {
				t.Fatalf("rejected input mutated InstanceCount=%d, want %d", got, baseCount)
			}
			if target, _ := s.SliceTarget(0); target != baseTarget {
				t.Fatalf("rejected input changed left slice=%q, want %q", target, baseTarget)
			}
		})
	}

	before, err := s.Commands()
	if err != nil {
		t.Fatal(err)
	}
	stableStats := s.Stats()
	payloads := [][]byte{
		nil,
		[]byte{},
		[]byte("broken"),
		[]byte(`{"magic":"other","version":1}`),
		[]byte(`{"magic":"stereo-view-mask/v1","version":99}`),
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	payloads = append(payloads, snap[:len(snap)/2], append(append([]byte(nil), snap...), 'x'))
	mutations := []func(map[string]any){
		func(doc map[string]any) { doc["counts"] = []any{9, 9} },
		func(doc map[string]any) { doc["valid"] = []any{true, false} },
		func(doc map[string]any) { doc["invalid"] = []any{0} },
		func(doc map[string]any) { doc["stats"].(map[string]any)["commands"] = 0 },
		func(doc map[string]any) {
			doc["commands"].([]any)[0].(map[string]any)["ViewMask"] = 0
		},
		func(doc map[string]any) {
			doc["commands"].([]any)[0].(map[string]any)["IndexCount"] = 7
		},
		func(doc map[string]any) {
			doc["pub_mask"].(map[string]any)["ok"] = 1
		},
		func(doc map[string]any) {
			doc["pub_mask"].(map[string]any)["ok"] = 7
		},
		func(doc map[string]any) {
			instances := doc["instances"].([]any)
			doc["instances"] = append(instances, instances[0])
		},
		func(doc map[string]any) {
			doc["instances"].([]any)[0].(map[string]any)["view_mask"] = 0
		},
	}
	for _, mutate := range mutations {
		payloads = append(payloads, accMutateSnapshot(t, snap, mutate))
	}
	for i, payload := range payloads {
		if err := s.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("reject payload #%d Restore=%v, want ErrBadSnapshot", i, err)
		}
	}
	if s.Stats() != stableStats {
		t.Fatalf("stats changed after rejected restores: %+v vs %+v", s.Stats(), stableStats)
	}
	after, err := s.Commands()
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("commands changed after rejected restores: %v, %v", after, err)
	}

	restored := impl.NewStereoViewMask(impl.StereoConfig{})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if count := restored.InstanceCount(); count < 0 || count > baseCount {
		t.Fatalf("probe instance count out of expected range: %d", count)
	}

	flips := 0
	rejected := 0
	for i := 0; i < 26; i++ {
		pos := (i * 17) % len(snap)
		mask := byte(1 << uint(i%8))
		corrupt := append([]byte(nil), snap...)
		corrupt[pos] ^= mask
		probe := impl.NewStereoViewMask(impl.StereoConfig{})
		if err := probe.Restore(corrupt); err != nil {
			rejected++
			continue
		}
		count := probe.InstanceCount()
		if count < 0 || count > baseCount {
			t.Fatalf("bit-flip at byte %d mask %#x yielded count %d", pos, mask, count)
		}
		flips++
	}
	t.Logf("ACCEPTANCE_EVIDENCE boundaryChecks=%d guaranteedRejectPayloads=%d semanticMutations=%d allAllOrNothing=true bitFlipCampaign=%d rejected=%d acceptedValid=%d",
		len(checks), len(payloads), len(mutations), flips+rejected, rejected, flips)
}

func TestAccConcurrentOnlineStress(t *testing.T) {
	cfg := impl.StereoConfig{MaxInstances: 128, MaxEyeIndices: 500000}
	s := accNewStereo(t, cfg)
	accAdd(t, s, accInstance("seed", 0, 0.5))
	before := runtime.NumGoroutine()
	const workers = 16
	const iterations = 200
	var wg sync.WaitGroup
	var mu sync.Mutex
	var unexpected []error
	record := func(err error) {
		if err == nil || errors.Is(err, impl.ErrNoCommands) || errors.Is(err, impl.ErrStaleMasks) ||
			errors.Is(err, impl.ErrInstanceLimit) || errors.Is(err, impl.ErrDuplicateInstance) ||
			errors.Is(err, impl.ErrInstanceNotFound) || errors.Is(err, impl.ErrCameraMissing) {
			return
		}
		mu.Lock()
		unexpected = append(unexpected, err)
		mu.Unlock()
	}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(1000 + worker)))
			for i := 0; i < iterations; i++ {
				switch rng.Intn(13) {
				case 0:
					_, err := s.BuildCommands()
					record(err)
				case 1:
					_, err := s.Commands()
					record(err)
				case 2:
					record(s.SetCamera(rng.Intn(2), accTranslate(rng.Float64()-0.5, 0, 0)))
				case 3:
					inst := accInstance(fmt.Sprintf("w%02d-i%04d", worker, i), 0, 0.5)
					inst.IndexCount = rng.Intn(5000)
					record(s.AddInstance(inst))
				case 4:
					record(s.BindSlice(rng.Intn(2), fmt.Sprintf("slice-%d-%d", worker, i)))
				case 5:
					record(s.ClearSlice(rng.Intn(2)))
				case 6:
					_, err := s.EyeIndices(rng.Intn(2))
					record(err)
				case 7:
					_ = s.EyeValid(rng.Intn(2))
				case 8:
					_, err := s.EyeMask("seed")
					record(err)
				case 9:
					_, err := s.CullSphere("seed")
					record(err)
				case 10:
					_, err := s.Snapshot()
					record(err)
				case 11:
					snap, err := s.Snapshot()
					if err == nil {
						record(s.Restore(snap))
					}
				case 12:
					_, err := s.SliceTarget(rng.Intn(2))
					record(err)
				}
			}
		}(worker)
	}
	wg.Wait()
	if len(unexpected) != 0 {
		t.Fatalf("concurrent stress reported %d unexpected errors: %v", len(unexpected), unexpected[:min(5, len(unexpected))])
	}
	if _, err := s.BuildCommands(); err != nil {
		t.Fatalf("rebuild for report: %v", err)
	}
	first, err := s.Commands()
	if err != nil {
		t.Fatalf("Commands: %v", err)
	}
	if _, err := s.BuildCommands(); err != nil {
		t.Fatalf("second build: %v", err)
	}
	second, err := s.Commands()
	if err != nil {
		t.Fatalf("second Commands: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeated builds diverged: %+v vs %+v", first, second)
	}
	after := runtime.NumGoroutine()
	if after > before+3 {
		t.Fatalf("goroutine leak suspect: before=%d after=%d", before, after)
	}
	t.Logf("ACCEPTANCE_EVIDENCE concurrency workers=%d iterationsPerWorker=%d ops=%d goroutinesBefore=%d goroutinesAfter=%d unexpectedErrors=0 repeatedBuildIdentical=true",
		workers, iterations, workers*iterations, before, after)
}

func accMutateSnapshot(t *testing.T, snap []byte, mutate func(map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(snap, &doc); err != nil {
		t.Fatalf("unmarshal snapshot fixture: %v", err)
	}
	mutate(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal mutated snapshot: %v", err)
	}
	return out
}

func accContainsInt(values []int, want int) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func BenchmarkAccBuild4096(b *testing.B) {
	cfg := impl.StereoConfig{MaxInstances: 4096, MaxEyeIndices: 500000}
	s := impl.NewStereoViewMask(cfg)
	_ = s.SetCamera(0, accIdentity())
	_ = s.SetCamera(1, accTranslate(0.1, 0, 0))
	_ = s.BindSlice(0, "left")
	_ = s.BindSlice(1, "right")
	for i := 0; i < 4096; i++ {
		_ = s.AddInstance(accInstance(fmt.Sprintf("b-%04d", i), 0, 0.5))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.BuildCommands(); err != nil {
			b.Fatal(err)
		}
	}
}

func accMul(a, b impl.Mat4) impl.Mat4 {
	var out impl.Mat4
	for row := 0; row < 4; row++ {
		for col := 0; col < 4; col++ {
			var sum float64
			for k := 0; k < 4; k++ {
				sum += a.M[row*4+k] * b.M[k*4+col]
			}
			out.M[row*4+col] = sum
		}
	}
	return out
}

func accPerspective(near, far float64) impl.Mat4 {
	var m impl.Mat4
	m.M[0] = 1
	m.M[5] = 1
	m.M[10] = -(far + near) / (far - near)
	m.M[11] = -2 * far * near / (far - near)
	m.M[14] = -1
	return m
}

func TestAccNearPlanePerEyeCulling(t *testing.T) {
	left := accPerspective(1, 100)
	right := accMul(accTranslate(0, 0, 0.4), left)
	s := accNewStereo(t, accConfig())
	if err := s.SetCamera(0, left); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCamera(1, right); err != nil {
		t.Fatal(err)
	}

	crossing := accInstance("near-crossing", 0, 0.1)
	crossing.Center.Z = -1.05
	rightOnly := accInstance("near-right-only", 0, 0.1)
	rightOnly.Center.Z = -0.85
	accAdd(t, s, crossing)
	accAdd(t, s, rightOnly)

	crossMask, err := s.CullSphere("near-crossing")
	if err != nil {
		t.Fatal(err)
	}
	rightOnlyMask, err := s.CullSphere("near-right-only")
	if err != nil {
		t.Fatal(err)
	}
	if crossMask != 3 || rightOnlyMask != 2 {
		t.Fatalf("near-plane masks crossing=%d right-only=%d, want 3/2", crossMask, rightOnlyMask)
	}

	report, err := s.BuildCommands()
	if err != nil {
		t.Fatal(err)
	}
	if report.LeftCount != 1 || report.RightCount != 2 ||
		report.LeftIndices != 6 || report.RightIndices != 12 {
		t.Fatalf("near-plane report=%+v, want L/R counts 1/2 and indices 6/12", report)
	}
	if mask, err := s.EyeMask("near-right-only"); err != nil || mask != 2 {
		t.Fatalf("right-only published mask=%d/%v, want 2", mask, err)
	}
	if s.EyeValid(0) == false || s.EyeValid(1) == false {
		t.Fatal("both bound eyes with visible instances must be valid")
	}
	if err := s.SetCamera(1, accMul(accTranslate(0, 0, 0.2), left)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commands(); !errors.Is(err, impl.ErrStaleMasks) {
		t.Fatalf("near-plane camera move did not stale the table: %v", err)
	}
	t.Logf("ACCEPTANCE_EVIDENCE nearPlane crossingMask=%d rightOnlyMask=%d L/RCount=%d/%d L/RIndices=%d/%d independentClip=true staleWrite=0",
		crossMask, rightOnlyMask, report.LeftCount, report.RightCount, report.LeftIndices, report.RightIndices)
}

func TestAccSliceChangeAfterBuildUpdatesValidity(t *testing.T) {
	s := accNewStereo(t, accConfig())
	accAdd(t, s, accInstance("center", 0, 0.5))
	if _, err := s.BuildCommands(); err != nil {
		t.Fatal(err)
	}
	if !s.EyeValid(0) || !s.EyeValid(1) {
		t.Fatal("both bound eyes should be valid after the first build")
	}
	if err := s.ClearSlice(1); err != nil {
		t.Fatal(err)
	}
	if s.EyeValid(1) {
		t.Fatal("right eye remained valid after its slice was cleared")
	}
	defaultSlice := accNewSlice(96, 96)
	if s.EyeValid(1) {
		defaultSlice.fillDisk(0, 0, 0.5)
	}
	if defaultSlice.count() != 0 {
		t.Fatalf("post-build missing right slice wrote %d default pixels", defaultSlice.count())
	}
	if _, err := s.Commands(); err != nil {
		t.Fatalf("Commands should remain readable after a slice change: %v", err)
	}
	if err := s.BindSlice(1, "right-slice"); err != nil {
		t.Fatal(err)
	}
	if !s.EyeValid(1) {
		t.Fatal("right eye did not recover after rebinding its slice")
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewStereoViewMask(impl.StereoConfig{})
	if err := restored.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if !restored.EyeValid(1) {
		t.Fatal("restored right-eye validity did not match the rebound slice")
	}
	t.Logf("ACCEPTANCE_EVIDENCE sliceTimeline buildValid=true clearRightValid=false defaultWrites=0 rebindValid=true restoreValid=true")
}
