package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-animation-blend-mask"
)

func testMaskConfig() impl.MaskConfig {
	return impl.MaskConfig{
		MaxBones:        8,
		MaxMasks:        4,
		MaxBonesPerMask: 8,
		SealBudget:      4,
	}
}

func newBlender(t *testing.T, cfg impl.MaskConfig) *impl.BlendMaskBoard {
	t.Helper()
	return impl.NewBlendMaskBoard(cfg)
}

func addBlendBone(t *testing.T, board *impl.BlendMaskBoard, boneID string) impl.BoneView {
	t.Helper()
	bone, err := board.AddBone(boneID)
	if err != nil {
		t.Fatalf("AddBone(%s): %v", boneID, err)
	}
	return bone
}

func addBlendMask(t *testing.T, board *impl.BlendMaskBoard, maskID string, boneIDs []string) impl.MaskView {
	t.Helper()
	mask, err := board.AddMask(maskID, boneIDs)
	if err != nil {
		t.Fatalf("AddMask(%s, %v): %v", maskID, boneIDs, err)
	}
	return mask
}

func setBlendWeight(t *testing.T, board *impl.BlendMaskBoard, maskID, boneID string, permille int) impl.WeightView {
	t.Helper()
	weight, err := board.SetWeight(maskID, boneID, permille, board.Generation())
	if err != nil {
		t.Fatalf("SetWeight(%s, %s, %d): %v", maskID, boneID, permille, err)
	}
	return weight
}

func beginBlend(t *testing.T, board *impl.BlendMaskBoard, maskID string) impl.BlendPlan {
	t.Helper()
	plan, err := board.BeginBlend(maskID, board.Generation())
	if err != nil {
		t.Fatalf("BeginBlend(%s): %v", maskID, err)
	}
	return plan
}

func commitBlend(t *testing.T, board *impl.BlendMaskBoard, plan impl.BlendPlan) impl.BlendReport {
	t.Helper()
	report, err := board.CommitBlend(plan)
	if err != nil {
		t.Fatalf("CommitBlend: %v", err)
	}
	return report
}

func blendStats(t *testing.T, board *impl.BlendMaskBoard) impl.MaskStats {
	t.Helper()
	return board.Stats()
}

func TestNewBlenderStartsEmpty(t *testing.T) {
	cfg := testMaskConfig()
	board := newBlender(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if got := board.Bones(); len(got) != 0 {
		t.Fatalf("Bones() = %+v, want no bones", got)
	}
	if got := board.Masks(); len(got) != 0 {
		t.Fatalf("Masks() = %+v, want no masks", got)
	}
	if got := board.ActiveWeights(); len(got) != 0 {
		t.Fatalf("ActiveWeights() = %+v, want none", got)
	}
	if _, ok := board.ActiveMask(); ok {
		t.Fatal("ActiveMask reported a blend on a fresh board")
	}
	if _, ok := board.Bone("bone-a"); ok {
		t.Fatal("Bone reported a bone that was never registered")
	}
	if _, ok := board.Mask("mask-a"); ok {
		t.Fatal("Mask reported a mask that was never registered")
	}
	if _, ok := board.Weight("mask-a", "bone-a"); ok {
		t.Fatal("Weight reported a weight that was never set")
	}
	if got := board.SealPending(); got != 0 {
		t.Fatalf("SealPending() = %d, want 0", got)
	}
	stats := blendStats(t, board)
	if stats.Bones != 0 || stats.Masks != 0 || stats.Weights != 0 || stats.Blends != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	bone := addBlendBone(t, board, "bone-a")
	if bone.BoneID != "bone-a" || bone.Generation != 1 {
		t.Fatalf("AddBone = %+v, want a bone registered at generation 1", bone)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() after AddBone = %d, want 2", got)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() after AddBone = %d, want 1", got)
	}
	stored, ok := board.Bone("bone-a")
	if !ok || stored.Generation != 1 {
		t.Fatalf("Bone(bone-a) = %+v/%v, want the registered bone", stored, ok)
	}
}

func TestConfigureAppliesBoundsAndAdvancesGeneration(t *testing.T) {
	board := newBlender(t, testMaskConfig())
	addBlendBone(t, board, "bone-a")
	wider := impl.MaskConfig{MaxBones: 12, MaxMasks: 6, MaxBonesPerMask: 10, SealBudget: 8}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after a registration and one accepted configuration", got)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 because configuration leaves the revision alone", got)
	}
	if got := board.Bones(); len(got) != 1 {
		t.Fatalf("Bones() = %+v, want the bone preserved", got)
	}
	narrow := wider
	narrow.MaxBones = 1
	narrow.MaxMasks = 1
	narrow.MaxBonesPerMask = 1
	narrow.SealBudget = 2
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := board.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after two accepted configurations", got)
	}
	if _, err := board.AddBone("bone-b"); !errors.Is(err, impl.ErrBoneLimit) {
		t.Fatalf("AddBone beyond the narrowed bone bound = %v, want ErrBoneLimit", err)
	}
	if got := board.Bones(); len(got) != 1 {
		t.Fatalf("Bones() = %+v, want the accepted bone only", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testMaskConfig()
	board := newBlender(t, cfg)
	cases := []struct {
		name string
		cfg  impl.MaskConfig
	}{
		{"zero bones", impl.MaskConfig{MaxBones: 0, MaxMasks: 2, MaxBonesPerMask: 2, SealBudget: 2}},
		{"negative masks", impl.MaskConfig{MaxBones: 4, MaxMasks: -1, MaxBonesPerMask: 2, SealBudget: 2}},
		{"zero mask bones", impl.MaskConfig{MaxBones: 4, MaxMasks: 2, MaxBonesPerMask: 0, SealBudget: 2}},
		{"negative budget", impl.MaskConfig{MaxBones: 4, MaxMasks: 2, MaxBonesPerMask: 2, SealBudget: -3}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.SealBudget = 8
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAddBonesAndMasks(t *testing.T) {
	board := newBlender(t, testMaskConfig())
	first := addBlendBone(t, board, "bone-a")
	if first.Generation != 1 {
		t.Fatalf("first bone generation = %d, want 1", first.Generation)
	}
	addBlendBone(t, board, "bone-b")
	addBlendBone(t, board, "bone-c")
	bones := board.Bones()
	if len(bones) != 3 || bones[0].BoneID != "bone-a" || bones[1].BoneID != "bone-b" || bones[2].BoneID != "bone-c" {
		t.Fatalf("Bones() = %+v, want ascending identifiers", bones)
	}
	firstMask := addBlendMask(t, board, "mask-a", []string{"bone-a", "bone-b"})
	if firstMask.MaskID != "mask-a" || firstMask.Bones != 2 || firstMask.Active || firstMask.Generation != 4 || firstMask.Revision != 4 {
		t.Fatalf("AddMask = %+v, want a two bone mask at generation 4", firstMask)
	}
	addBlendMask(t, board, "mask-b", []string{"bone-b", "bone-c"})
	masks := board.Masks()
	if len(masks) != 2 || masks[0].MaskID != "mask-a" || masks[1].MaskID != "mask-b" {
		t.Fatalf("Masks() = %+v, want ascending identifiers", masks)
	}
	weights := board.Weights("mask-a")
	if len(weights) != 2 || weights[0].BoneID != "bone-a" || weights[1].BoneID != "bone-b" {
		t.Fatalf("Weights(mask-a) = %+v, want both covered bones", weights)
	}
	if weights[0].Permille != 0 || weights[1].Permille != 0 {
		t.Fatalf("Weights(mask-a) = %+v, want zero weights", weights)
	}
	stats := blendStats(t, board)
	if stats.Bones != 3 || stats.Masks != 2 || stats.Weights != 4 || stats.Active != 0 || stats.Generation != 4 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want three bones and two masks", stats)
	}
}

func TestSetWeightsAndClear(t *testing.T) {
	board := newBlender(t, testMaskConfig())
	addBlendBone(t, board, "bone-a")
	addBlendBone(t, board, "bone-b")
	addBlendBone(t, board, "bone-c")
	addBlendMask(t, board, "mask-a", []string{"bone-a", "bone-b", "bone-c"})
	first := setBlendWeight(t, board, "mask-a", "bone-a", 600)
	if first.MaskID != "mask-a" || first.BoneID != "bone-a" || first.Permille != 600 {
		t.Fatalf("SetWeight = %+v, want 600 permille", first)
	}
	setBlendWeight(t, board, "mask-a", "bone-b", 400)
	setBlendWeight(t, board, "mask-a", "bone-c", 0)
	weights := board.Weights("mask-a")
	if len(weights) != 3 || weights[0].Permille != 600 || weights[1].Permille != 400 || weights[2].Permille != 0 {
		t.Fatalf("Weights(mask-a) = %+v, want 600, 400 and 0", weights)
	}
	if err := board.ClearWeight("mask-a", "bone-b", board.Generation()); err != nil {
		t.Fatalf("ClearWeight: %v", err)
	}
	cleared, ok := board.Weight("mask-a", "bone-b")
	if !ok || cleared.Permille != 0 {
		t.Fatalf("Weight(mask-a, bone-b) = %+v/%v, want zero", cleared, ok)
	}
	if got := board.Generation(); got != 4 {
		t.Fatalf("Generation() after weight edits = %d, want 4 so weights do not move the skeleton", got)
	}
	if got := board.Revision(); got != 8 {
		t.Fatalf("Revision() = %d, want 8 after three bones, one mask, three weights and one clear", got)
	}
	stats := blendStats(t, board)
	if stats.SetWeights != 3 || stats.Clears != 1 || stats.Weights != 3 {
		t.Fatalf("Stats() = %+v, want three weight sets and one clear", stats)
	}
}

func TestBlendNormalizesWeights(t *testing.T) {
	board := newBlender(t, testMaskConfig())
	addBlendBone(t, board, "bone-a")
	addBlendBone(t, board, "bone-b")
	addBlendMask(t, board, "mask-a", []string{"bone-a", "bone-b"})
	setBlendWeight(t, board, "mask-a", "bone-a", 200)
	setBlendWeight(t, board, "mask-a", "bone-b", 600)
	plan := beginBlend(t, board, "mask-a")
	if plan.MaskID != "mask-a" || plan.Bones != 2 || plan.Generation != 3 || plan.Revision != 5 {
		t.Fatalf("BeginBlend = %+v, want mask-a at revision 5", plan)
	}
	report := commitBlend(t, board, plan)
	if report.MaskID != "mask-a" || report.Bones != 2 || report.Total != 1000 || report.Generation != 3 || report.Revision != 6 {
		t.Fatalf("CommitBlend = %+v, want a normalized blend at revision 6", report)
	}
	active, ok := board.ActiveMask()
	if !ok || active != "mask-a" {
		t.Fatalf("ActiveMask() = %q/%v, want mask-a", active, ok)
	}
	weights := board.ActiveWeights()
	if len(weights) != 2 || weights[0].BoneID != "bone-a" || weights[0].Permille != 250 || weights[1].BoneID != "bone-b" || weights[1].Permille != 750 {
		t.Fatalf("ActiveWeights() = %+v, want 250 and 750", weights)
	}
	mask, ok := board.Mask("mask-a")
	if !ok || !mask.Active || mask.Revision != 7 {
		t.Fatalf("Mask(mask-a) = %+v/%v, want the active mask at revision 7", mask, ok)
	}
	stats := blendStats(t, board)
	if stats.Blends != 1 || stats.Active != 1 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want one active blend", stats)
	}
}

func TestBlendRevalidation(t *testing.T) {
	board := newBlender(t, testMaskConfig())
	addBlendBone(t, board, "bone-a")
	addBlendBone(t, board, "bone-b")
	addBlendMask(t, board, "mask-a", []string{"bone-a", "bone-b"})
	setBlendWeight(t, board, "mask-a", "bone-a", 500)
	setBlendWeight(t, board, "mask-a", "bone-b", 500)
	plan := beginBlend(t, board, "mask-a")
	setBlendWeight(t, board, "mask-a", "bone-a", 400)
	if _, err := board.CommitBlend(plan); !errors.Is(err, impl.ErrPlanStale) {
		t.Fatalf("CommitBlend after a weight change = %v, want ErrPlanStale", err)
	}
	if _, ok := board.ActiveMask(); ok {
		t.Fatal("ActiveMask reported a blend after the stale commit")
	}
	second := beginBlend(t, board, "mask-a")
	if err := board.AbortBlend(second); err != nil {
		t.Fatalf("AbortBlend: %v", err)
	}
	if _, err := board.CommitBlend(second); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("CommitBlend after abort = %v, want ErrPlanUnknown", err)
	}
	if _, err := board.CommitBlend(impl.BlendPlan{PlanID: "missing"}); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("CommitBlend on an unknown plan = %v, want ErrPlanUnknown", err)
	}
	third := beginBlend(t, board, "mask-a")
	report := commitBlend(t, board, third)
	if report.MaskID != "mask-a" || report.Revision != 7 {
		t.Fatalf("CommitBlend = %+v, want mask-a at revision 7", report)
	}
	stats := blendStats(t, board)
	if stats.Blends != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one blend and three rejections", stats)
	}
}

func TestSetWeightRejectsInvalid(t *testing.T) {
	board := newBlender(t, testMaskConfig())
	addBlendBone(t, board, "bone-a")
	addBlendBone(t, board, "bone-b")
	addBlendBone(t, board, "bone-c")
	addBlendMask(t, board, "mask-a", []string{"bone-a", "bone-b"})
	if _, err := board.SetWeight("mask-x", "bone-a", 100, board.Generation()); !errors.Is(err, impl.ErrMaskUnknown) {
		t.Fatalf("SetWeight on an unknown mask = %v, want ErrMaskUnknown", err)
	}
	if _, err := board.SetWeight("mask-a", "bone-x", 100, board.Generation()); !errors.Is(err, impl.ErrBoneUnknown) {
		t.Fatalf("SetWeight on an unknown bone = %v, want ErrBoneUnknown", err)
	}
	if _, err := board.SetWeight("mask-a", "bone-c", 100, board.Generation()); !errors.Is(err, impl.ErrBoneNotInMask) {
		t.Fatalf("SetWeight on a bone outside the mask = %v, want ErrBoneNotInMask", err)
	}
	if _, err := board.SetWeight("mask-a", "bone-a", -1, board.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetWeight with a negative weight = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.SetWeight("mask-a", "bone-a", 1001, board.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetWeight above one thousand = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.SetWeight("", "bone-a", 100, board.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetWeight with an empty mask = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.SetWeight("mask-a", "", 100, board.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetWeight with an empty bone = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.SetWeight("mask-a", "bone-a", 100, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("SetWeight with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if got := board.Weights("mask-a"); len(got) != 2 || got[0].Permille != 0 || got[1].Permille != 0 {
		t.Fatalf("Weights(mask-a) after rejected edits = %+v, want zeros", got)
	}
	setBlendWeight(t, board, "mask-a", "bone-a", 500)
	stats := blendStats(t, board)
	if stats.SetWeights != 1 || stats.Rejected != 8 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want one accepted weight and eight rejections", stats)
	}
}

func TestAddMaskRejectsInvalid(t *testing.T) {
	cfg := testMaskConfig()
	cfg.MaxMasks = 2
	cfg.MaxBonesPerMask = 2
	board := newBlender(t, cfg)
	addBlendBone(t, board, "bone-a")
	addBlendBone(t, board, "bone-b")
	addBlendBone(t, board, "bone-c")
	if _, err := board.AddMask("", []string{"bone-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddMask with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	addBlendMask(t, board, "mask-a", []string{"bone-a"})
	if _, err := board.AddMask("mask-a", []string{"bone-b"}); !errors.Is(err, impl.ErrMaskExists) {
		t.Fatalf("AddMask with a used identifier = %v, want ErrMaskExists", err)
	}
	if _, err := board.AddMask("mask-b", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddMask with an empty bone list = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddMask("mask-b", []string{"bone-a", "bone-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddMask with a repeated bone = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddMask("mask-b", []string{"bone-a", "bone-x"}); !errors.Is(err, impl.ErrBoneUnknown) {
		t.Fatalf("AddMask with an unknown bone = %v, want ErrBoneUnknown", err)
	}
	if _, err := board.AddMask("mask-b", []string{"bone-a", "bone-b", "bone-c"}); !errors.Is(err, impl.ErrMaskBones) {
		t.Fatalf("AddMask beyond the mask bone bound = %v, want ErrMaskBones", err)
	}
	addBlendMask(t, board, "mask-b", []string{"bone-b", "bone-c"})
	if _, err := board.AddMask("mask-c", []string{"bone-a"}); !errors.Is(err, impl.ErrMaskLimit) {
		t.Fatalf("AddMask beyond the mask bound = %v, want ErrMaskLimit", err)
	}
	if got := board.Masks(); len(got) != 2 {
		t.Fatalf("Masks() = %+v, want the two accepted masks", got)
	}
	stats := blendStats(t, board)
	if stats.Masks != 2 || stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want two masks and seven rejections", stats)
	}
}

func TestRemoveBoneAndMask(t *testing.T) {
	board := newBlender(t, testMaskConfig())
	addBlendBone(t, board, "bone-a")
	addBlendBone(t, board, "bone-b")
	addBlendBone(t, board, "bone-c")
	addBlendMask(t, board, "mask-a", []string{"bone-a", "bone-b"})
	addBlendMask(t, board, "mask-b", []string{"bone-a", "bone-b"})
	setBlendWeight(t, board, "mask-a", "bone-a", 500)
	setBlendWeight(t, board, "mask-a", "bone-b", 500)
	setBlendWeight(t, board, "mask-b", "bone-a", 300)
	commitBlend(t, board, beginBlend(t, board, "mask-a"))
	if err := board.RemoveBone("bone-x", board.Generation()); !errors.Is(err, impl.ErrBoneUnknown) {
		t.Fatalf("RemoveBone on an unknown bone = %v, want ErrBoneUnknown", err)
	}
	if err := board.RemoveBone("bone-c", board.Generation()); err != nil {
		t.Fatalf("RemoveBone: %v", err)
	}
	if got := board.Bones(); len(got) != 2 {
		t.Fatalf("Bones() after removal = %+v, want two bones", got)
	}
	if err := board.RemoveBone("bone-c", board.Generation()); !errors.Is(err, impl.ErrBoneUnknown) {
		t.Fatalf("repeated RemoveBone = %v, want ErrBoneUnknown", err)
	}
	if err := board.RemoveMask("mask-x", board.Generation()); !errors.Is(err, impl.ErrMaskUnknown) {
		t.Fatalf("RemoveMask on an unknown mask = %v, want ErrMaskUnknown", err)
	}
	if err := board.RemoveMask("mask-a", board.Generation()); err != nil {
		t.Fatalf("RemoveMask: %v", err)
	}
	if _, ok := board.ActiveMask(); ok {
		t.Fatal("ActiveMask survived the removal of the active mask")
	}
	if got := board.ActiveWeights(); len(got) != 0 {
		t.Fatalf("ActiveWeights() = %+v, want none after the active mask was removed", got)
	}
	if err := board.RemoveMask("mask-a", board.Generation()); !errors.Is(err, impl.ErrMaskUnknown) {
		t.Fatalf("repeated RemoveMask = %v, want ErrMaskUnknown", err)
	}
	stats := blendStats(t, board)
	if stats.Bones != 2 || stats.Masks != 1 || stats.Active != 0 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two bones, one mask and four rejections", stats)
	}
}

func TestBoneAndMaskCapacity(t *testing.T) {
	cfg := testMaskConfig()
	cfg.MaxBones = 3
	cfg.MaxMasks = 2
	cfg.MaxBonesPerMask = 2
	board := newBlender(t, cfg)
	addBlendBone(t, board, "bone-a")
	addBlendBone(t, board, "bone-b")
	addBlendBone(t, board, "bone-c")
	if _, err := board.AddBone("bone-d"); !errors.Is(err, impl.ErrBoneLimit) {
		t.Fatalf("AddBone beyond the bone bound = %v, want ErrBoneLimit", err)
	}
	addBlendMask(t, board, "mask-a", []string{"bone-a", "bone-b"})
	if _, err := board.AddMask("mask-x", []string{"bone-a", "bone-b", "bone-c"}); !errors.Is(err, impl.ErrMaskBones) {
		t.Fatalf("AddMask beyond the mask bone bound = %v, want ErrMaskBones", err)
	}
	addBlendMask(t, board, "mask-b", []string{"bone-b", "bone-c"})
	if _, err := board.AddMask("mask-c", []string{"bone-a"}); !errors.Is(err, impl.ErrMaskLimit) {
		t.Fatalf("AddMask beyond the mask bound = %v, want ErrMaskLimit", err)
	}
	if err := board.RemoveMask("mask-a", board.Generation()); err != nil {
		t.Fatalf("RemoveMask: %v", err)
	}
	addBlendMask(t, board, "mask-c", []string{"bone-a"})
	if err := board.RemoveBone("bone-a", board.Generation()); err != nil {
		t.Fatalf("RemoveBone: %v", err)
	}
	addBlendBone(t, board, "bone-d")
	stats := blendStats(t, board)
	if stats.Bones != 3 || stats.Masks != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three bones and two masks", stats)
	}
}

func TestSealRespectsBudget(t *testing.T) {
	cfg := testMaskConfig()
	cfg.MaxMasks = 16
	cfg.SealBudget = 4
	board := newBlender(t, cfg)
	addBlendBone(t, board, "bone-a")
	for i := 0; i < 12; i++ {
		addBlendMask(t, board, fmt.Sprintf("mask-%02d", i), []string{"bone-a"})
	}
	if got := board.SealPending(); got != 12 {
		t.Fatalf("SealPending() = %d, want 12", got)
	}
	generation := board.Generation()
	revision := board.Revision()
	examined := 0
	passes := 0
	for board.SealPending() > 0 && passes < 6 {
		report, err := board.Seal()
		if err != nil {
			t.Fatalf("Seal pass %d: %v", passes, err)
		}
		if report.Examined < 1 || report.Examined > cfg.SealBudget {
			t.Fatalf("Seal pass %d examined %d masks, want between 1 and %d", passes, report.Examined, cfg.SealBudget)
		}
		if report.BudgetLeft != cfg.SealBudget-report.Examined {
			t.Fatalf("Seal pass %d budget left = %d, want %d", passes, report.BudgetLeft, cfg.SealBudget-report.Examined)
		}
		if report.Remaining != board.SealPending() {
			t.Fatalf("Seal pass %d remaining = %d, want %d", passes, report.Remaining, board.SealPending())
		}
		if report.Generation != generation {
			t.Fatalf("Seal pass %d generation = %d, want %d", passes, report.Generation, generation)
		}
		examined += report.Examined
		passes++
	}
	if examined != 12 || passes != 3 || board.SealPending() != 0 {
		t.Fatalf("sealed %d masks over %d passes with %d pending, want 12 over 3 with none pending", examined, passes, board.SealPending())
	}
	if got := board.Generation(); got != generation {
		t.Fatalf("Generation() after sealing = %d, want %d", got, generation)
	}
	if got := board.Revision(); got != revision {
		t.Fatalf("Revision() after sealing = %d, want %d", got, revision)
	}
	stats := blendStats(t, board)
	if stats.Seals != 3 || stats.Masks != 12 {
		t.Fatalf("Stats() = %+v, want three seal passes over twelve masks", stats)
	}
	empty, err := board.Seal()
	if err != nil {
		t.Fatalf("empty Seal: %v", err)
	}
	if empty.Examined != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.SealBudget {
		t.Fatalf("empty Seal = %+v, want no work", empty)
	}
}

func TestSnapshotRoundTripKeepsMask(t *testing.T) {
	cfg := testMaskConfig()
	board := newBlender(t, cfg)
	addBlendBone(t, board, "bone-a")
	addBlendBone(t, board, "bone-b")
	addBlendBone(t, board, "bone-c")
	addBlendMask(t, board, "mask-a", []string{"bone-a", "bone-b"})
	addBlendMask(t, board, "mask-b", []string{"bone-b", "bone-c"})
	setBlendWeight(t, board, "mask-a", "bone-a", 500)
	setBlendWeight(t, board, "mask-a", "bone-b", 500)
	setBlendWeight(t, board, "mask-b", "bone-b", 300)
	commitBlend(t, board, beginBlend(t, board, "mask-a"))
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewBlendMaskBoard(impl.MaskConfig{MaxBones: 4, MaxMasks: 2, MaxBonesPerMask: 3, SealBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.Revision(); got != 9 {
		t.Fatalf("Revision() after restore = %d, want 9", got)
	}
	if got := fresh.Bones(); len(got) != 3 {
		t.Fatalf("Bones() after restore = %+v, want three bones", got)
	}
	if got := fresh.Masks(); len(got) != 2 {
		t.Fatalf("Masks() after restore = %+v, want two masks", got)
	}
	mask, ok := fresh.Mask("mask-a")
	if !ok || !mask.Active || mask.Bones != 2 {
		t.Fatalf("Mask(mask-a) after restore = %+v/%v, want the active two bone mask", mask, ok)
	}
	weight, ok := fresh.Weight("mask-a", "bone-b")
	if !ok || weight.Permille != 500 {
		t.Fatalf("Weight(mask-a, bone-b) after restore = %+v/%v, want 500", weight, ok)
	}
	if active, ok := fresh.ActiveMask(); !ok || active != "mask-a" {
		t.Fatalf("ActiveMask() after restore = %q/%v, want mask-a", active, ok)
	}
	active := fresh.ActiveWeights()
	if len(active) != 2 || active[0].Permille != 500 || active[1].Permille != 500 {
		t.Fatalf("ActiveWeights() after restore = %+v, want 500 and 500", active)
	}
	setBlendWeight(t, fresh, "mask-a", "bone-a", 250)
	setBlendWeight(t, fresh, "mask-a", "bone-b", 250)
	report := commitBlend(t, fresh, beginBlend(t, fresh, "mask-a"))
	if report.Revision != 12 || report.Total != 1000 {
		t.Fatalf("blend after restore = %+v, want revision 12 and total 1000", report)
	}
	stats := fresh.Stats()
	if stats.Bones != 3 || stats.Masks != 2 || stats.Blends != 2 {
		t.Fatalf("Stats() after restore = %+v, want the restored board with two blends", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newBlender(t, testMaskConfig())
	addBlendBone(t, board, "bone-a")
	addBlendMask(t, board, "mask-a", []string{"bone-a"})
	setBlendWeight(t, board, "mask-a", "bone-a", 500)
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-blend-mask-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := board.Bones(); len(got) != 1 {
			t.Fatalf("Bones() after rejected payload %d = %+v, want the live bone", i, got)
		}
		if got := board.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		if got := board.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", i, got)
		}
	}
	addBlendBone(t, board, "bone-b")
	stats := blendStats(t, board)
	if stats.Bones != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live board untouched", stats)
	}
}

func TestParallelSetWeights(t *testing.T) {
	cfg := testMaskConfig()
	cfg.MaxBones = 8
	cfg.MaxMasks = 8
	board := newBlender(t, cfg)
	for i := 0; i < 6; i++ {
		addBlendBone(t, board, fmt.Sprintf("bone-%d", i))
		addBlendMask(t, board, fmt.Sprintf("mask-%d", i), []string{fmt.Sprintf("bone-%d", i)})
	}
	generation := board.Generation()
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			maskID := fmt.Sprintf("mask-%d", index)
			boneID := fmt.Sprintf("bone-%d", index)
			if _, err := board.SetWeight(maskID, boneID, 100, generation); err != nil {
				failures <- fmt.Errorf("SetWeight(%s, %s): %w", maskID, boneID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel SetWeight: %v", err)
	}
	for i := 0; i < 6; i++ {
		weight, ok := board.Weight(fmt.Sprintf("mask-%d", i), fmt.Sprintf("bone-%d", i))
		if !ok || weight.Permille != 100 {
			t.Fatalf("Weight(mask-%d) = %+v/%v, want 100", i, weight, ok)
		}
	}
	stats := blendStats(t, board)
	if stats.SetWeights != 6 || stats.Rejected != 0 || stats.Revision != 18 {
		t.Fatalf("Stats() = %+v, want six weights at revision 18", stats)
	}
}
