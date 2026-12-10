package task

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-ik-foot-placement"
)

func testFootConfig() impl.FootRigConfig {
	return impl.FootRigConfig{
		MaxFeet:     2,
		HipHeight:   1.0,
		LegReach:    3.0,
		Slope:       0.5,
		SweepBudget: 2,
	}
}

func newFootRig(t *testing.T, cfg impl.FootRigConfig) *impl.FootPlacementRig {
	t.Helper()
	return impl.NewFootPlacementRig(cfg)
}

func near(got, want float64) bool {
	return math.Abs(got-want) < 1e-9
}

func lockFoot(t *testing.T, rig *impl.FootPlacementRig, foot string, x, z float64) impl.FootLock {
	t.Helper()
	lock, err := rig.LockFoot(foot, x, z)
	if err != nil {
		t.Fatalf("LockFoot(%s, %v, %v): %v", foot, x, z, err)
	}
	return lock
}

func setFootGround(t *testing.T, rig *impl.FootPlacementRig, height float64) impl.GroundView {
	t.Helper()
	ground, err := rig.SetGround(height)
	if err != nil {
		t.Fatalf("SetGround(%v): %v", height, err)
	}
	return ground
}

func solveFeet(t *testing.T, rig *impl.FootPlacementRig) impl.FootSolveReport {
	t.Helper()
	report, err := rig.SolvePelvis()
	if err != nil {
		t.Fatalf("SolvePelvis: %v", err)
	}
	return report
}

func TestNewFootRigStartsEmpty(t *testing.T) {
	cfg := testFootConfig()
	rig := newFootRig(t, cfg)
	if got := rig.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := rig.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh rig", got)
	}
	if got := rig.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh rig", got)
	}
	if got := rig.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want 1 for a fresh terrain", got)
	}
	ground := rig.Ground()
	if !near(ground.Height, 0) || !near(ground.Slope, cfg.Slope) || ground.Epoch != 1 {
		t.Fatalf("Ground() = %+v, want flat ground at epoch 1", ground)
	}
	if got := rig.FootLocks(); len(got) != 0 {
		t.Fatalf("FootLocks() = %+v, want no lock", got)
	}
	if got := rig.Feet(); len(got) != 0 {
		t.Fatalf("Feet() = %+v, want no foot", got)
	}
	if got := rig.Chain(); len(got) != 0 {
		t.Fatalf("Chain() = %+v, want no leg segment", got)
	}
	if _, ok := rig.Foot("left"); ok {
		t.Fatal("Foot reported a foot that was never locked")
	}
	if _, ok := rig.Pelvis(); ok {
		t.Fatal("Pelvis reported a solution that was never computed")
	}
	if _, ok := rig.Extension("left"); ok {
		t.Fatal("Extension reported a leg that was never solved")
	}
	stats := rig.Stats()
	if stats.Locked != 0 || stats.Solved != 0 || stats.Solves != 0 || stats.Generation != 1 || stats.Revision != 0 || stats.Epoch != 1 {
		t.Fatalf("Stats() = %+v, want an empty rig at generation 1", stats)
	}
	if err := rig.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the empty rig to agree with itself", err)
	}
	raised := setFootGround(t, rig, 0.25)
	if !near(raised.Height, 0.25) || raised.Epoch != 2 {
		t.Fatalf("SetGround = %+v, want height 0.25 at epoch 2", raised)
	}
	if got := rig.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one terrain change", got)
	}
	if got := rig.Epoch(); got != 2 {
		t.Fatalf("Epoch() = %d, want 2 after one terrain change", got)
	}
	if got := rig.HeightAt(0, 0); !near(got, 0.25) {
		t.Fatalf("HeightAt(0, 0) = %v, want 0.25", got)
	}
	if got := rig.HeightAt(2, 0); !near(got, 1.25) {
		t.Fatalf("HeightAt(2, 0) = %v, want 1.25 on the slope", got)
	}
}

func TestConfigureTightensLegReach(t *testing.T) {
	cfg := testFootConfig()
	rig := newFootRig(t, cfg)
	setFootGround(t, rig, 0.5)
	lockFoot(t, rig, "left", 0, 0)
	lockFoot(t, rig, "right", 2, 0)
	tight := cfg
	tight.LegReach = 1.5
	if err := rig.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := rig.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := rig.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := rig.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want the configuration to leave revision 3", got)
	}
	if _, err := rig.SolvePelvis(); !errors.Is(err, impl.ErrLegShort) {
		t.Fatalf("SolvePelvis with a short leg = %v, want ErrLegShort", err)
	}
	if _, ok := rig.Pelvis(); ok {
		t.Fatal("Pelvis reported a solution after a rejected solve")
	}
	if got := rig.FootLocks(); len(got) != 2 {
		t.Fatalf("FootLocks() after the rejected solve = %+v, want both locks kept", got)
	}
	if got := rig.Revision(); got != 3 {
		t.Fatalf("Revision() after the rejected solve = %d, want 3", got)
	}
	if got := rig.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
	wider := cfg
	if err := rig.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := rig.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	report := solveFeet(t, rig)
	if !near(report.Pelvis, 2.5) || report.Revision != 4 {
		t.Fatalf("SolvePelvis = %+v, want pelvis 2.5 at revision 4", report)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testFootConfig()
	rig := newFootRig(t, cfg)
	cases := []struct {
		name string
		cfg  impl.FootRigConfig
	}{
		{"zero foot bound", impl.FootRigConfig{MaxFeet: 0, HipHeight: 1, LegReach: 3, Slope: 0.5, SweepBudget: 2}},
		{"zero hip height", impl.FootRigConfig{MaxFeet: 2, HipHeight: 0, LegReach: 3, Slope: 0.5, SweepBudget: 2}},
		{"negative leg reach", impl.FootRigConfig{MaxFeet: 2, HipHeight: 1, LegReach: -1, Slope: 0.5, SweepBudget: 2}},
		{"negative slope", impl.FootRigConfig{MaxFeet: 2, HipHeight: 1, LegReach: 3, Slope: -0.5, SweepBudget: 2}},
		{"zero sweep budget", impl.FootRigConfig{MaxFeet: 2, HipHeight: 1, LegReach: 3, Slope: 0.5, SweepBudget: 0}},
	}
	for _, testCase := range cases {
		if err := rig.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := rig.Config(); got != cfg {
		t.Fatalf("Config() after the rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := rig.Generation(); got != 1 {
		t.Fatalf("Generation() after the rejected configurations = %d, want 1", got)
	}
	if got := rig.Revision(); got != 0 {
		t.Fatalf("Revision() after the rejected configurations = %d, want 0", got)
	}
	if got := rig.Epoch(); got != 1 {
		t.Fatalf("Epoch() after the rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxFeet = 4
	if err := rig.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := rig.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := rig.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestLockFeetAndSolvePelvis(t *testing.T) {
	rig := newFootRig(t, testFootConfig())
	setFootGround(t, rig, 0.5)
	left := lockFoot(t, rig, "left", 0, 0)
	if left.Foot != "left" || left.LockID == "" || !near(left.Height, 0.5) || left.Epoch != 2 || left.Revision != 2 {
		t.Fatalf("LockFoot(left) = %+v, want height 0.5 at epoch 2 on revision 2", left)
	}
	right := lockFoot(t, rig, "right", 2, 0)
	if !near(right.Height, 1.5) || right.Epoch != 2 || right.Revision != 3 {
		t.Fatalf("LockFoot(right) = %+v, want height 1.5 at epoch 2 on revision 3", right)
	}
	locks := rig.FootLocks()
	if len(locks) != 2 || locks[0].Foot != "left" || locks[1].Foot != "right" {
		t.Fatalf("FootLocks() = %+v, want left then right", locks)
	}
	if got := rig.Feet(); len(got) != 2 || got[0] != "left" || got[1] != "right" {
		t.Fatalf("Feet() = %+v, want left and right", got)
	}
	report := solveFeet(t, rig)
	if !near(report.Pelvis, 2.5) || report.Epoch != 2 || report.Refreshed != 0 || report.Revision != 4 {
		t.Fatalf("SolvePelvis = %+v, want pelvis 2.5 at epoch 2 on revision 4", report)
	}
	if len(report.Segments) != 2 {
		t.Fatalf("SolvePelvis segments = %+v, want one per locked foot", report.Segments)
	}
	first := report.Segments[0]
	if first.Foot != "left" || !near(first.From, 2.5) || !near(first.To, 0.5) || !near(first.Length, 2.0) {
		t.Fatalf("left segment = %+v, want an extension of 2.0 from 2.5 to 0.5", first)
	}
	second := report.Segments[1]
	if second.Foot != "right" || !near(second.Length, 1.0) {
		t.Fatalf("right segment = %+v, want an extension of 1.0", second)
	}
	pelvis, ok := rig.Pelvis()
	if !ok || !near(pelvis.Height, 2.5) || pelvis.Epoch != 2 || pelvis.Revision != 4 {
		t.Fatalf("Pelvis() = %+v/%v, want height 2.5 at epoch 2", pelvis, ok)
	}
	if got, ok := rig.Extension("left"); !ok || !near(got, 2.0) {
		t.Fatalf("Extension(left) = %v/%v, want 2.0", got, ok)
	}
	if got, ok := rig.Extension("right"); !ok || !near(got, 1.0) {
		t.Fatalf("Extension(right) = %v/%v, want 1.0", got, ok)
	}
	if got := rig.Chain(); len(got) != 2 || got[0].Foot != "left" || got[1].Foot != "right" {
		t.Fatalf("Chain() = %+v, want two segments in foot order", got)
	}
	stats := rig.Stats()
	if stats.Locked != 2 || stats.Solved != 1 || stats.Locks != 2 || stats.Solves != 1 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want two locks and one solve", stats)
	}
	if err := rig.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the locks to agree with the solution", err)
	}
}

func TestUnlockAndRelock(t *testing.T) {
	rig := newFootRig(t, testFootConfig())
	setFootGround(t, rig, 0.5)
	first := lockFoot(t, rig, "left", 0, 0)
	if err := rig.Unlock("left", first.LockID); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if _, ok := rig.Foot("left"); ok {
		t.Fatal("Foot still reports the released lock")
	}
	if got := rig.Feet(); len(got) != 0 {
		t.Fatalf("Feet() after the release = %+v, want none", got)
	}
	second := lockFoot(t, rig, "left", 1, 0)
	if second.LockID == first.LockID {
		t.Fatalf("LockFoot reused the identifier %q, want a fresh one", second.LockID)
	}
	if !near(second.Height, 1.0) || second.Revision != 4 {
		t.Fatalf("LockFoot after the release = %+v, want height 1.0 at revision 4", second)
	}
	if err := rig.Unlock("left", first.LockID); !errors.Is(err, impl.ErrLockStale) {
		t.Fatalf("Unlock with the earlier identifier = %v, want ErrLockStale", err)
	}
	if err := rig.Unlock("right", "lock-x"); !errors.Is(err, impl.ErrLockMissing) {
		t.Fatalf("Unlock for a foot without a lock = %v, want ErrLockMissing", err)
	}
	if got := rig.FootLocks(); len(got) != 1 || got[0].LockID != second.LockID {
		t.Fatalf("FootLocks() = %+v, want the second lock only", got)
	}
	report := solveFeet(t, rig)
	if !near(report.Pelvis, 2.0) || len(report.Segments) != 1 || !near(report.Segments[0].Length, 1.0) {
		t.Fatalf("SolvePelvis = %+v, want pelvis 2.0 above the single locked foot", report)
	}
	stats := rig.Stats()
	if stats.Released != 1 || stats.Locked != 1 || stats.Rejected != 2 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want one release and two rejections", stats)
	}
}

func TestFootQueriesAndChains(t *testing.T) {
	rig := newFootRig(t, testFootConfig())
	setFootGround(t, rig, 0.5)
	tall := lockFoot(t, rig, "right", 3, 0)
	short := lockFoot(t, rig, "left", 0, 0)
	if !near(tall.Height, 2.0) || !near(short.Height, 0.5) {
		t.Fatalf("locked heights = %v/%v, want 2.0 and 0.5", tall.Height, short.Height)
	}
	locks := rig.FootLocks()
	if len(locks) != 2 || locks[0].Foot != "left" || locks[1].Foot != "right" {
		t.Fatalf("FootLocks() = %+v, want ascending foot order, not the lock order", locks)
	}
	if stored, ok := rig.Foot("right"); !ok || stored.LockID != tall.LockID {
		t.Fatalf("Foot(right) = %+v/%v, want the tall lock", stored, ok)
	}
	if _, ok := rig.Foot("nose"); ok {
		t.Fatal("Foot reported a foot that was never locked")
	}
	report := solveFeet(t, rig)
	if !near(report.Pelvis, 3.0) || len(report.Segments) != 2 {
		t.Fatalf("SolvePelvis = %+v, want pelvis 3.0 above the highest foot", report)
	}
	if !near(report.Segments[0].Length, 2.5) || !near(report.Segments[1].Length, 1.0) {
		t.Fatalf("segments = %+v, want extensions 2.5 and 1.0", report.Segments)
	}
	chain := rig.Chain()
	if len(chain) != 2 || chain[0].Foot != "left" || chain[1].Foot != "right" {
		t.Fatalf("Chain() = %+v, want left then right", chain)
	}
	if !near(chain[0].To, 0.5) || !near(chain[1].To, 2.0) {
		t.Fatalf("Chain() = %+v, want the sampled foot heights", chain)
	}
	if got, ok := rig.Extension("right"); !ok || !near(got, 1.0) {
		t.Fatalf("Extension(right) = %v/%v, want 1.0", got, ok)
	}
	if got := rig.Ground(); !near(got.Height, 0.5) || got.Epoch != 2 {
		t.Fatalf("Ground() = %+v, want height 0.5 at epoch 2", got)
	}
	stats := rig.Stats()
	if stats.Locked != 2 || stats.Solves != 1 || stats.Refreshed != 0 || stats.Epoch != 2 {
		t.Fatalf("Stats() = %+v, want two locks and one solve on the second terrain epoch", stats)
	}
	if err := rig.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the chain to agree with the locks", err)
	}
}

func TestSolveAfterUnlockUpdatesPelvis(t *testing.T) {
	rig := newFootRig(t, testFootConfig())
	setFootGround(t, rig, 0.5)
	lockFoot(t, rig, "left", 0, 0)
	right := lockFoot(t, rig, "right", 2, 0)
	first := solveFeet(t, rig)
	if !near(first.Pelvis, 2.5) || len(first.Segments) != 2 {
		t.Fatalf("first SolvePelvis = %+v, want pelvis 2.5 over two feet", first)
	}
	if err := rig.Unlock("right", right.LockID); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	second := solveFeet(t, rig)
	if !near(second.Pelvis, 1.5) || len(second.Segments) != 1 || second.Revision != 6 {
		t.Fatalf("second SolvePelvis = %+v, want pelvis 1.5 over one foot at revision 6", second)
	}
	if _, ok := rig.Extension("right"); ok {
		t.Fatal("Extension still reports the released foot")
	}
	if got, ok := rig.Extension("left"); !ok || !near(got, 1.0) {
		t.Fatalf("Extension(left) = %v/%v, want 1.0", got, ok)
	}
	pelvis, ok := rig.Pelvis()
	if !ok || !near(pelvis.Height, 1.5) || pelvis.Revision != 6 {
		t.Fatalf("Pelvis() = %+v/%v, want height 1.5 at revision 6", pelvis, ok)
	}
	stats := rig.Stats()
	if stats.Solves != 2 || stats.Unlocked != 1 || stats.Locked != 1 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want two solves and one release", stats)
	}
}

func TestLockRejectsInvalidInput(t *testing.T) {
	rig := newFootRig(t, testFootConfig())
	setFootGround(t, rig, 0.5)
	if _, err := rig.LockFoot("", 0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("LockFoot with an empty foot = %v, want ErrInvalidArgument", err)
	}
	lockFoot(t, rig, "left", 0, 0)
	if _, err := rig.LockFoot("left", 1, 0); !errors.Is(err, impl.ErrFootLocked) {
		t.Fatalf("duplicate LockFoot = %v, want ErrFootLocked", err)
	}
	lockFoot(t, rig, "right", 2, 0)
	if _, err := rig.LockFoot("nose", 3, 0); !errors.Is(err, impl.ErrFootLimit) {
		t.Fatalf("LockFoot beyond the foot capacity = %v, want ErrFootLimit", err)
	}
	stats := rig.Stats()
	if stats.Rejected != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", stats.Rejected)
	}
	if stats.Locked != 2 || stats.Locks != 2 {
		t.Fatalf("Stats() = %+v, want two locks", stats)
	}
}

func TestSolveRejectsWithoutLocksAndShortLegs(t *testing.T) {
	rig := newFootRig(t, testFootConfig())
	setFootGround(t, rig, 0.5)
	if _, err := rig.SolvePelvis(); !errors.Is(err, impl.ErrNothingLocked) {
		t.Fatalf("SolvePelvis without a lock = %v, want ErrNothingLocked", err)
	}
	if _, ok := rig.Pelvis(); ok {
		t.Fatal("Pelvis reported a solution without a lock")
	}
	lockFoot(t, rig, "left", 0, 0)
	lockFoot(t, rig, "right", 6, 0)
	if _, err := rig.SolvePelvis(); !errors.Is(err, impl.ErrLegShort) {
		t.Fatalf("SolvePelvis across a steep slope = %v, want ErrLegShort", err)
	}
	if _, ok := rig.Pelvis(); ok {
		t.Fatal("Pelvis reported a solution after a rejected solve")
	}
	locks := rig.FootLocks()
	if len(locks) != 2 || !near(locks[0].Height, 0.5) || !near(locks[1].Height, 3.5) {
		t.Fatalf("FootLocks() after the rejected solve = %+v, want the sampled heights kept", locks)
	}
	wider := testFootConfig()
	wider.LegReach = 4.5
	if err := rig.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	report := solveFeet(t, rig)
	if !near(report.Pelvis, 4.5) || len(report.Segments) != 2 {
		t.Fatalf("SolvePelvis = %+v, want pelvis 4.5 over the two feet", report)
	}
	if !near(report.Segments[0].Length, 4.0) || !near(report.Segments[1].Length, 1.0) {
		t.Fatalf("segments = %+v, want extensions 4.0 and 1.0", report.Segments)
	}
	stats := rig.Stats()
	if stats.Rejected != 2 || stats.Solves != 1 {
		t.Fatalf("Stats() = %+v, want two rejections and one solve", stats)
	}
}

func TestUnlockRejections(t *testing.T) {
	rig := newFootRig(t, testFootConfig())
	setFootGround(t, rig, 0.5)
	lock := lockFoot(t, rig, "left", 0, 0)
	if err := rig.Unlock("", lock.LockID); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Unlock with an empty foot = %v, want ErrInvalidArgument", err)
	}
	if err := rig.Unlock("left", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Unlock with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if err := rig.Unlock("right", "lock-x"); !errors.Is(err, impl.ErrLockMissing) {
		t.Fatalf("Unlock for a foot without a lock = %v, want ErrLockMissing", err)
	}
	if err := rig.Unlock("left", "lock-x"); !errors.Is(err, impl.ErrLockStale) {
		t.Fatalf("Unlock with a foreign identifier = %v, want ErrLockStale", err)
	}
	if err := rig.Unlock("left", lock.LockID); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if err := rig.Unlock("left", lock.LockID); !errors.Is(err, impl.ErrLockMissing) {
		t.Fatalf("repeated Unlock = %v, want ErrLockMissing", err)
	}
	stats := rig.Stats()
	if stats.Rejected != 5 || stats.Unlocked != 1 || stats.Locked != 0 {
		t.Fatalf("Stats() = %+v, want five rejections and one release", stats)
	}
}

func TestFootCapacityEnforced(t *testing.T) {
	cfg := testFootConfig()
	cfg.MaxFeet = 2
	rig := newFootRig(t, cfg)
	setFootGround(t, rig, 0.5)
	lockFoot(t, rig, "left", 0, 0)
	right := lockFoot(t, rig, "right", 2, 0)
	if _, err := rig.LockFoot("nose", 3, 0); !errors.Is(err, impl.ErrFootLimit) {
		t.Fatalf("LockFoot beyond the foot capacity = %v, want ErrFootLimit", err)
	}
	if got := rig.Stats().Locked; got != 2 {
		t.Fatalf("Stats().Locked = %d, want 2", got)
	}
	if err := rig.Unlock("right", right.LockID); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	lockFoot(t, rig, "nose", 3, 0)
	if got := rig.Feet(); len(got) != 2 || got[0] != "left" || got[1] != "nose" {
		t.Fatalf("Feet() = %+v, want left and nose after the freed slot", got)
	}
	stats := rig.Stats()
	if stats.Locked != 2 || stats.Locks != 3 || stats.Unlocked != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three issued locks over two feet", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testFootConfig()
	cfg.MaxFeet = 4
	cfg.SweepBudget = 2
	rig := newFootRig(t, cfg)
	setFootGround(t, rig, 0.5)
	for _, foot := range []string{"left", "right", "nose", "heel"} {
		lockFoot(t, rig, foot, 0, 0)
	}
	for _, foot := range []string{"left", "right", "nose"} {
		stored, ok := rig.Foot(foot)
		if !ok {
			t.Fatalf("Foot(%s) is missing before the release", foot)
		}
		if err := rig.Unlock(foot, stored.LockID); err != nil {
			t.Fatalf("Unlock(%s): %v", foot, err)
		}
	}
	first, err := rig.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.BudgetLeft != 0 || first.Generation != 2 || first.Revision != 9 {
		t.Fatalf("first Sweep = %+v, want two released locks dropped at generation 2", first)
	}
	second, err := rig.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if second.Examined != 1 || second.Dropped != 1 || second.BudgetLeft != 1 || second.Generation != 3 || second.Revision != 10 {
		t.Fatalf("second Sweep = %+v, want the last released lock dropped at generation 3", second)
	}
	third, err := rig.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if third.Examined != 0 || third.Dropped != 0 || third.BudgetLeft != cfg.SweepBudget || third.Generation != 3 || third.Revision != 10 {
		t.Fatalf("empty Sweep = %+v, want no change at generation 3", third)
	}
	stats := rig.Stats()
	if stats.Swept != 3 || stats.Released != 3 || stats.Locked != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want three swept records and one live lock", stats)
	}
}

func TestSnapshotRoundTripKeepsLocks(t *testing.T) {
	cfg := testFootConfig()
	rig := newFootRig(t, cfg)
	setFootGround(t, rig, 0.5)
	left := lockFoot(t, rig, "left", 0, 0)
	right := lockFoot(t, rig, "right", 3, 0)
	solveFeet(t, rig)
	data, err := rig.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewFootPlacementRig(impl.FootRigConfig{MaxFeet: 1, HipHeight: 1, LegReach: 1, Slope: 0, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after the restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after the restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after the restore = %d, want 4", got)
	}
	if got := fresh.Epoch(); got != 2 {
		t.Fatalf("Epoch() after the restore = %d, want 2", got)
	}
	locks := fresh.FootLocks()
	if len(locks) != 2 || locks[0].Foot != "left" || locks[1].Foot != "right" {
		t.Fatalf("FootLocks() after the restore = %+v, want both locks", locks)
	}
	if !near(locks[0].Height, 0.5) || !near(locks[1].Height, 2.0) || locks[0].Epoch != 2 {
		t.Fatalf("FootLocks() after the restore = %+v, want the sampled heights at epoch 2", locks)
	}
	pelvis, ok := fresh.Pelvis()
	if !ok || !near(pelvis.Height, 3.0) || pelvis.Revision != 4 {
		t.Fatalf("Pelvis() after the restore = %+v/%v, want height 3.0", pelvis, ok)
	}
	if got, ok := fresh.Extension("left"); !ok || !near(got, 2.5) {
		t.Fatalf("Extension(left) after the restore = %v/%v, want 2.5", got, ok)
	}
	if got := fresh.Chain(); len(got) != 2 {
		t.Fatalf("Chain() after the restore = %+v, want two segments", got)
	}
	if err := fresh.Unlock("right", right.LockID); err != nil {
		t.Fatalf("Unlock after the restore: %v", err)
	}
	lockFoot(t, fresh, "nose", 1, 0)
	report := solveFeet(t, fresh)
	if !near(report.Pelvis, 2.0) || len(report.Segments) != 2 || report.Revision != 7 {
		t.Fatalf("SolvePelvis after the restore = %+v, want pelvis 2.0 at revision 7", report)
	}
	if _, ok := fresh.Foot("right"); ok {
		t.Fatal("Foot still reports the released lock after the restore")
	}
	if stored, ok := fresh.Foot("left"); !ok || stored.LockID != left.LockID {
		t.Fatalf("Foot(left) after the restore = %+v/%v, want the restored lock", stored, ok)
	}
	stats := fresh.Stats()
	if stats.Locked != 2 || stats.Solves != 2 || stats.Unlocked != 1 {
		t.Fatalf("Stats() after the restore = %+v, want two live locks and two solves", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	rig := newFootRig(t, testFootConfig())
	setFootGround(t, rig, 0.5)
	lock := lockFoot(t, rig, "left", 0, 0)
	solveFeet(t, rig)
	good, err := rig.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		{},
		[]byte("not-a-foot-placement-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := rig.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if stored, ok := rig.Foot("left"); !ok || stored.LockID != lock.LockID {
			t.Fatalf("Foot(left) after the rejected payload %d = %+v/%v, want the live lock", index, stored, ok)
		}
		if pelvis, ok := rig.Pelvis(); !ok || !near(pelvis.Height, 1.5) {
			t.Fatalf("Pelvis() after the rejected payload %d = %+v/%v, want height 1.5", index, pelvis, ok)
		}
		if got := rig.Epoch(); got != 2 {
			t.Fatalf("Epoch() after the rejected payload %d = %d, want 2", index, got)
		}
		if got := rig.Revision(); got != 3 {
			t.Fatalf("Revision() after the rejected payload %d = %d, want 3", index, got)
		}
	}
	lockFoot(t, rig, "right", 2, 0)
	if got := rig.Stats().Locked; got != 2 {
		t.Fatalf("Stats().Locked = %d, want 2 after the rejected payloads", got)
	}
	if got := rig.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want the rejected payloads not to count as operations", got)
	}
}

func TestParallelLockDistinctFeet(t *testing.T) {
	cfg := testFootConfig()
	cfg.MaxFeet = 8
	rig := newFootRig(t, cfg)
	setFootGround(t, rig, 0.5)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			foot := fmt.Sprintf("foot-%d", position)
			if _, err := rig.LockFoot(foot, 0, 0); err != nil {
				failures <- fmt.Errorf("LockFoot(%s): %w", foot, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel lock: %v", err)
	}
	report := solveFeet(t, rig)
	if !near(report.Pelvis, 1.5) || len(report.Segments) != 6 || report.Refreshed != 0 {
		t.Fatalf("SolvePelvis = %+v, want pelvis 1.5 above six feet", report)
	}
	for index := 0; index < 6; index++ {
		foot := fmt.Sprintf("foot-%d", index)
		got, ok := rig.Extension(foot)
		if !ok || !near(got, 1.0) {
			t.Fatalf("Extension(%s) = %v/%v, want 1.0", foot, got, ok)
		}
	}
	stats := rig.Stats()
	if stats.Locked != 6 || stats.Solves != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent locks", stats)
	}
	if err := rig.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the locks to agree with the solution", err)
	}
}
