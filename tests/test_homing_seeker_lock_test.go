package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-homing-seeker-lock"
)

func testSeekerConfig() impl.SeekerConfig {
	return impl.SeekerConfig{
		MaxTargets:    8,
		MaxMissiles:   8,
		MaxWeapons:    4,
		MaxDecoys:     8,
		RecheckBudget: 2,
	}
}

func newSeekerBoard(t *testing.T, cfg impl.SeekerConfig) *impl.HomingSeekerBoard {
	t.Helper()
	return impl.NewHomingSeekerBoard(cfg)
}

func registerSeekerTarget(t *testing.T, board *impl.HomingSeekerBoard, targetID, kind string, signature int) impl.TargetView {
	t.Helper()
	target, err := board.RegisterTarget(targetID, kind, signature)
	if err != nil {
		t.Fatalf("RegisterTarget(%s, %s, %d): %v", targetID, kind, signature, err)
	}
	return target
}

func equipSeekerWeapon(t *testing.T, board *impl.HomingSeekerBoard, weaponID string, lockClass int) impl.WeaponView {
	t.Helper()
	weapon, err := board.EquipWeapon(weaponID, lockClass)
	if err != nil {
		t.Fatalf("EquipWeapon(%s, %d): %v", weaponID, lockClass, err)
	}
	return weapon
}

func fireSeekerMissile(t *testing.T, board *impl.HomingSeekerBoard, missileID, targetID string) impl.MissileView {
	t.Helper()
	missile, err := board.Fire(missileID, targetID)
	if err != nil {
		t.Fatalf("Fire(%s, %s): %v", missileID, targetID, err)
	}
	return missile
}

func TestNewSeekerBoardStartsEmpty(t *testing.T) {
	cfg := testSeekerConfig()
	board := newSeekerBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if got := board.Targets(); len(got) != 0 {
		t.Fatalf("Targets() = %+v, want none", got)
	}
	if got := board.Weapons(); len(got) != 0 {
		t.Fatalf("Weapons() = %+v, want none", got)
	}
	if got := board.Missiles(); len(got) != 0 {
		t.Fatalf("Missiles() = %+v, want none", got)
	}
	if got := board.Decoys("target-a"); len(got) != 0 {
		t.Fatalf("Decoys(target-a) = %+v, want none", got)
	}
	if _, ok := board.Target("target-a"); ok {
		t.Fatal("Target reported a target that was never registered")
	}
	if _, ok := board.Weapon("weapon-a"); ok {
		t.Fatal("Weapon reported a weapon that was never equipped")
	}
	if _, ok := board.Missile("missile-a"); ok {
		t.Fatal("Missile reported a missile that was never launched")
	}
	if _, ok := board.LockOf("missile-a"); ok {
		t.Fatal("LockOf reported a lock that was never created")
	}
	stats := board.Stats()
	if stats.Targets != 0 || stats.Missiles != 0 || stats.Weapons != 0 || stats.Fires != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	target := registerSeekerTarget(t, board, "target-a", "ship", 100)
	if target.ID != "target-a" || target.Kind != "ship" || target.Signature != 100 || target.Generation != 1 || target.Retired || target.Decoys != 0 {
		t.Fatalf("RegisterTarget = %+v, want a fresh ship target", target)
	}
	if got := board.Targets(); len(got) != 1 || got[0].ID != "target-a" {
		t.Fatalf("Targets() = %+v, want target-a", got)
	}
	weapon := equipSeekerWeapon(t, board, "weapon-a", 2)
	if weapon.ID != "weapon-a" || weapon.LockClass != 2 || weapon.Generation != 1 {
		t.Fatalf("EquipWeapon = %+v, want a class 2 weapon", weapon)
	}
	if got := board.Stats(); got.Targets != 1 || got.Weapons != 1 {
		t.Fatalf("Stats() = %+v, want one target and one weapon", got)
	}
}

func TestConfigureWidensMissileBudget(t *testing.T) {
	cfg := testSeekerConfig()
	cfg.MaxTargets = 4
	board := newSeekerBoard(t, cfg)
	registerSeekerTarget(t, board, "target-0", "ship", 10)
	wider := cfg
	wider.MaxTargets = 8
	wider.MaxMissiles = 8
	wider.RecheckBudget = 4
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Generation(); got < 2 {
		t.Fatalf("Generation() = %d, want an advanced generation after Configure", got)
	}
	for i := 1; i < 8; i++ {
		registerSeekerTarget(t, board, fmt.Sprintf("target-%d", i), "ship", i+10)
	}
	if got := board.Stats().Targets; got != 8 {
		t.Fatalf("Stats().Targets = %d, want 8", got)
	}
	generation := board.Generation()
	if _, err := board.RegisterTarget("target-99", "ship", 1); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("RegisterTarget beyond the budget = %v, want ErrTargetLimit", err)
	}
	if got := board.Generation(); got != generation {
		t.Fatalf("Generation() after a rejected target = %d, want %d", got, generation)
	}
	if got := board.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
	if got := board.Targets(); len(got) != 8 {
		t.Fatalf("Targets() = %d targets, want 8", len(got))
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testSeekerConfig()
	board := newSeekerBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SeekerConfig
	}{
		{"zero targets", impl.SeekerConfig{MaxTargets: 0, MaxMissiles: 2, MaxWeapons: 2, MaxDecoys: 2, RecheckBudget: 2}},
		{"negative missiles", impl.SeekerConfig{MaxTargets: 2, MaxMissiles: -1, MaxWeapons: 2, MaxDecoys: 2, RecheckBudget: 2}},
		{"zero weapons", impl.SeekerConfig{MaxTargets: 2, MaxMissiles: 2, MaxWeapons: 0, MaxDecoys: 2, RecheckBudget: 2}},
		{"zero decoys", impl.SeekerConfig{MaxTargets: 2, MaxMissiles: 2, MaxWeapons: 2, MaxDecoys: 0, RecheckBudget: 2}},
		{"zero recheck budget", impl.SeekerConfig{MaxTargets: 2, MaxMissiles: 2, MaxWeapons: 2, MaxDecoys: 2, RecheckBudget: 0}},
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
	wider.MaxWeapons = 6
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestRegisterAndFireLock(t *testing.T) {
	board := newSeekerBoard(t, testSeekerConfig())
	registerSeekerTarget(t, board, "target-a", "ship", 100)
	registerSeekerTarget(t, board, "target-b", "drone", 40)
	equipSeekerWeapon(t, board, "weapon-a", 3)
	missile := fireSeekerMissile(t, board, "missile-a", "target-a")
	if missile.ID != "missile-a" || missile.TargetID != "target-a" || missile.WeaponID != "weapon-a" {
		t.Fatalf("Fire = %+v, want a missile locked on target-a with weapon-a", missile)
	}
	if missile.TargetGeneration != 1 || missile.WeaponGeneration != 1 || missile.Distance != 100 || !missile.Locked {
		t.Fatalf("Fire = %+v, want generations 1 and a full distance lock", missile)
	}
	lock, ok := board.LockOf("missile-a")
	if !ok || !lock.Locked || lock.Stale || lock.TargetID != "target-a" || lock.WeaponID != "weapon-a" {
		t.Fatalf("LockOf = %+v/%v, want a fresh lock", lock, ok)
	}
	if got := board.Missiles(); len(got) != 1 || got[0].ID != "missile-a" {
		t.Fatalf("Missiles() = %+v, want missile-a", got)
	}
	stats := board.Stats()
	if stats.Targets != 2 || stats.Missiles != 1 || stats.Locked != 1 || stats.Weapons != 1 || stats.Fires != 1 {
		t.Fatalf("Stats() = %+v, want one missile locked", stats)
	}
	if got, ok := board.Missile("missile-a"); !ok || got.TargetID != "target-a" {
		t.Fatalf("Missile(missile-a) = %+v/%v, want the launched missile", got, ok)
	}
}

func TestTickGuidesAndIntercept(t *testing.T) {
	board := newSeekerBoard(t, testSeekerConfig())
	registerSeekerTarget(t, board, "target-a", "ship", 100)
	equipSeekerWeapon(t, board, "weapon-a", 2)
	fireSeekerMissile(t, board, "missile-a", "target-a")
	report, err := board.Tick(1)
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if report.Missiles != 1 || report.Ticks != 1 || report.Redirected != 0 {
		t.Fatalf("Tick = %+v, want one guided missile", report)
	}
	stored, _ := board.Missile("missile-a")
	if stored.Distance != 80 {
		t.Fatalf("Missile distance after one tick = %d, want 80", stored.Distance)
	}
	if _, err := board.Tick(3); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	stored, _ = board.Missile("missile-a")
	if stored.Distance != 20 {
		t.Fatalf("Missile distance after four ticks = %d, want 20", stored.Distance)
	}
	if _, err := board.Tick(1); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	intercept, err := board.Intercept("missile-a")
	if err != nil {
		t.Fatalf("Intercept: %v", err)
	}
	if !intercept.Hit || intercept.TargetID != "target-a" || intercept.Distance != 0 {
		t.Fatalf("Intercept = %+v, want a hit on target-a", intercept)
	}
	if got := board.Missiles(); len(got) != 0 {
		t.Fatalf("Missiles() after the intercept = %+v, want none", got)
	}
	fireSeekerMissile(t, board, "missile-b", "target-a")
	early, err := board.Intercept("missile-b")
	if err != nil {
		t.Fatalf("early Intercept: %v", err)
	}
	if early.Hit || early.Distance != 100 {
		t.Fatalf("early Intercept = %+v, want a miss at full distance", early)
	}
	if _, err := board.Tick(5); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	hit, err := board.Intercept("missile-b")
	if err != nil {
		t.Fatalf("Intercept: %v", err)
	}
	if !hit.Hit {
		t.Fatalf("Intercept = %+v, want a hit after closing the distance", hit)
	}
	stats := board.Stats()
	if stats.Intercepts != 2 || stats.Ticks != 10 || stats.Missiles != 0 {
		t.Fatalf("Stats() = %+v, want two intercepts over ten steps", stats)
	}
}

func TestDecoyBlocksSight(t *testing.T) {
	board := newSeekerBoard(t, testSeekerConfig())
	registerSeekerTarget(t, board, "target-a", "ship", 100)
	registerSeekerTarget(t, board, "target-b", "drone", 40)
	equipSeekerWeapon(t, board, "weapon-a", 2)
	fireSeekerMissile(t, board, "missile-a", "target-a")
	fireSeekerMissile(t, board, "missile-b", "target-b")
	clear, err := board.VerifyLineOfSight("missile-a")
	if err != nil {
		t.Fatalf("VerifyLineOfSight: %v", err)
	}
	if !clear.Clear || clear.Weight != 0 {
		t.Fatalf("VerifyLineOfSight before the decoy = %+v, want a clear line", clear)
	}
	decoy, err := board.DeployDecoy("target-a", "decoy-a")
	if err != nil {
		t.Fatalf("DeployDecoy: %v", err)
	}
	if decoy.ID != "decoy-a" || decoy.TargetID != "target-a" || decoy.Weight != 10 {
		t.Fatalf("DeployDecoy = %+v, want a weight 10 decoy on target-a", decoy)
	}
	if got := board.Decoys("target-a"); len(got) != 1 || got[0].ID != "decoy-a" {
		t.Fatalf("Decoys(target-a) = %+v, want decoy-a", got)
	}
	if got, ok := board.Target("target-a"); !ok || got.Decoys != 1 {
		t.Fatalf("Target(target-a) = %+v/%v, want one decoy", got, ok)
	}
	blocked, err := board.VerifyLineOfSight("missile-a")
	if err != nil {
		t.Fatalf("VerifyLineOfSight: %v", err)
	}
	if blocked.Clear || blocked.Weight != 10 {
		t.Fatalf("VerifyLineOfSight after the decoy = %+v, want a blocked line", blocked)
	}
	other, err := board.VerifyLineOfSight("missile-b")
	if err != nil {
		t.Fatalf("VerifyLineOfSight: %v", err)
	}
	if !other.Clear || other.TargetID != "target-b" {
		t.Fatalf("VerifyLineOfSight for the second target = %+v, want a clear line", other)
	}
	stats := board.Stats()
	if stats.Decoys != 1 || stats.Missiles != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one decoy and two missiles", stats)
	}
}

func TestRedirectReacquiresNewTarget(t *testing.T) {
	board := newSeekerBoard(t, testSeekerConfig())
	registerSeekerTarget(t, board, "target-a", "ship", 100)
	registerSeekerTarget(t, board, "target-b", "drone", 40)
	equipSeekerWeapon(t, board, "weapon-a", 2)
	fireSeekerMissile(t, board, "missile-a", "target-a")
	lock, err := board.Redirect("missile-a", "target-b")
	if err != nil {
		t.Fatalf("Redirect: %v", err)
	}
	if lock.TargetID != "target-b" || !lock.Locked || lock.LockGeneration == 0 {
		t.Fatalf("Redirect = %+v, want a lock on target-b", lock)
	}
	stored, _ := board.Missile("missile-a")
	if stored.TargetID != "target-b" || stored.TargetGeneration != 1 {
		t.Fatalf("Missile after redirect = %+v, want target-b at generation 1", stored)
	}
	if _, err := board.Tick(1); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	after, _ := board.LockOf("missile-a")
	if after.TargetID != "target-b" || after.Stale || !after.Locked {
		t.Fatalf("LockOf after the tick = %+v, want the redirected lock", after)
	}
	stats := board.Stats()
	if stats.Redirects != 1 || stats.Missiles != 1 {
		t.Fatalf("Stats() = %+v, want one redirect", stats)
	}
}

func TestRegisterTargetRejections(t *testing.T) {
	board := newSeekerBoard(t, testSeekerConfig())
	if _, err := board.RegisterTarget("", "ship", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterTarget with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.RegisterTarget("target-a", "", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterTarget with an empty kind = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.RegisterTarget("target-a", "ship", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterTarget with a zero signature = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.RegisterTarget("target-a", "ship", -3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterTarget with a negative signature = %v, want ErrInvalidArgument", err)
	}
	registerSeekerTarget(t, board, "target-a", "ship", 10)
	if _, err := board.RegisterTarget("target-a", "drone", 20); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("duplicate RegisterTarget = %v, want ErrTargetExists", err)
	}
	if _, err := board.ReplaceTarget("target-z"); !errors.Is(err, impl.ErrTargetMissing) {
		t.Fatalf("ReplaceTarget for an unknown target = %v, want ErrTargetMissing", err)
	}
	if _, err := board.RemoveTarget("target-z"); !errors.Is(err, impl.ErrTargetMissing) {
		t.Fatalf("RemoveTarget for an unknown target = %v, want ErrTargetMissing", err)
	}
	if got := board.Stats().Rejected; got != 7 {
		t.Fatalf("Stats().Rejected = %d, want 7", got)
	}
	if got := board.Stats().Targets; got != 1 {
		t.Fatalf("Stats().Targets = %d, want 1", got)
	}
}

func TestWeaponRejections(t *testing.T) {
	board := newSeekerBoard(t, testSeekerConfig())
	if _, err := board.EquipWeapon("", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("EquipWeapon with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.EquipWeapon("weapon-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("EquipWeapon with a zero class = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.EquipWeapon("weapon-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("EquipWeapon with a negative class = %v, want ErrInvalidArgument", err)
	}
	equipSeekerWeapon(t, board, "weapon-a", 2)
	if _, err := board.EquipWeapon("weapon-a", 3); !errors.Is(err, impl.ErrWeaponExists) {
		t.Fatalf("duplicate EquipWeapon = %v, want ErrWeaponExists", err)
	}
	if _, ok := board.Weapon("weapon-z"); ok {
		t.Fatal("Weapon reported a weapon that was never equipped")
	}
	if got := board.Weapons(); len(got) != 1 || got[0].ID != "weapon-a" {
		t.Fatalf("Weapons() = %+v, want weapon-a", got)
	}
	if got := board.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestFireAndGuidanceRejections(t *testing.T) {
	board := newSeekerBoard(t, testSeekerConfig())
	registerSeekerTarget(t, board, "target-a", "ship", 100)
	registerSeekerTarget(t, board, "target-b", "drone", 40)
	equipSeekerWeapon(t, board, "weapon-a", 2)
	if _, err := board.Fire("", "target-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire with an empty missile = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Fire("missile-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire with an empty target = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Fire("missile-a", "target-z"); !errors.Is(err, impl.ErrTargetMissing) {
		t.Fatalf("Fire at an unknown target = %v, want ErrTargetMissing", err)
	}
	fireSeekerMissile(t, board, "missile-a", "target-a")
	if _, err := board.Fire("missile-a", "target-b"); !errors.Is(err, impl.ErrMissileExists) {
		t.Fatalf("duplicate Fire = %v, want ErrMissileExists", err)
	}
	if _, err := board.DeployDecoy("", "decoy-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DeployDecoy with an empty target = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.DeployDecoy("target-b", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DeployDecoy with an empty decoy = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.DeployDecoy("target-z", "decoy-a"); !errors.Is(err, impl.ErrTargetMissing) {
		t.Fatalf("DeployDecoy on an unknown target = %v, want ErrTargetMissing", err)
	}
	if _, err := board.DeployDecoy("target-b", "decoy-a"); err != nil {
		t.Fatalf("DeployDecoy: %v", err)
	}
	if _, err := board.DeployDecoy("target-b", "decoy-a"); !errors.Is(err, impl.ErrDecoyExists) {
		t.Fatalf("duplicate DeployDecoy = %v, want ErrDecoyExists", err)
	}
	if _, err := board.Fire("missile-b", "target-b"); !errors.Is(err, impl.ErrSightBlocked) {
		t.Fatalf("Fire at a hidden target = %v, want ErrSightBlocked", err)
	}
	if _, err := board.Tick(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Tick with zero steps = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.SwitchWeapon("missile-z", "weapon-a"); !errors.Is(err, impl.ErrMissileMissing) {
		t.Fatalf("SwitchWeapon for an unknown missile = %v, want ErrMissileMissing", err)
	}
	if _, err := board.SwitchWeapon("missile-a", "weapon-z"); !errors.Is(err, impl.ErrWeaponMissing) {
		t.Fatalf("SwitchWeapon to an unknown weapon = %v, want ErrWeaponMissing", err)
	}
	if _, err := board.Redirect("missile-a", "decoy-a"); !errors.Is(err, impl.ErrDecoyImmune) {
		t.Fatalf("Redirect to a decoy = %v, want ErrDecoyImmune", err)
	}
	if _, err := board.Redirect("missile-a", "target-z"); !errors.Is(err, impl.ErrTargetMissing) {
		t.Fatalf("Redirect to an unknown target = %v, want ErrTargetMissing", err)
	}
	if _, err := board.Redirect("missile-z", "target-a"); !errors.Is(err, impl.ErrMissileMissing) {
		t.Fatalf("Redirect for an unknown missile = %v, want ErrMissileMissing", err)
	}
	if _, err := board.VerifyLineOfSight("missile-z"); !errors.Is(err, impl.ErrMissileMissing) {
		t.Fatalf("VerifyLineOfSight for an unknown missile = %v, want ErrMissileMissing", err)
	}
	if _, err := board.Intercept("missile-z"); !errors.Is(err, impl.ErrMissileMissing) {
		t.Fatalf("Intercept for an unknown missile = %v, want ErrMissileMissing", err)
	}
	if got := board.Stats().Rejected; got != 17 {
		t.Fatalf("Stats().Rejected = %d, want 17", got)
	}
	if got := board.Stats().Missiles; got != 1 {
		t.Fatalf("Stats().Missiles = %d, want 1", got)
	}
}

func TestSeekerQuotasEnforced(t *testing.T) {
	cfg := testSeekerConfig()
	cfg.MaxTargets = 2
	cfg.MaxMissiles = 2
	cfg.MaxWeapons = 1
	cfg.MaxDecoys = 2
	board := newSeekerBoard(t, cfg)
	registerSeekerTarget(t, board, "target-0", "ship", 10)
	registerSeekerTarget(t, board, "target-1", "ship", 20)
	if _, err := board.RegisterTarget("target-2", "ship", 30); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("RegisterTarget beyond the quota = %v, want ErrTargetLimit", err)
	}
	equipSeekerWeapon(t, board, "weapon-0", 1)
	if _, err := board.EquipWeapon("weapon-1", 1); !errors.Is(err, impl.ErrWeaponLimit) {
		t.Fatalf("EquipWeapon beyond the quota = %v, want ErrWeaponLimit", err)
	}
	fireSeekerMissile(t, board, "missile-0", "target-0")
	fireSeekerMissile(t, board, "missile-1", "target-1")
	if _, err := board.Fire("missile-2", "target-0"); !errors.Is(err, impl.ErrMissileLimit) {
		t.Fatalf("Fire beyond the quota = %v, want ErrMissileLimit", err)
	}
	if _, err := board.DeployDecoy("target-0", "decoy-0"); err != nil {
		t.Fatalf("DeployDecoy: %v", err)
	}
	if _, err := board.DeployDecoy("target-0", "decoy-1"); err != nil {
		t.Fatalf("DeployDecoy: %v", err)
	}
	if _, err := board.DeployDecoy("target-0", "decoy-2"); !errors.Is(err, impl.ErrDecoyLimit) {
		t.Fatalf("DeployDecoy beyond the quota = %v, want ErrDecoyLimit", err)
	}
	stats := board.Stats()
	if stats.Targets != 2 || stats.Missiles != 2 || stats.Weapons != 1 || stats.Decoys != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two targets, two missiles, one weapon and two decoys", stats)
	}
}

func TestRecheckStaysWithinBudget(t *testing.T) {
	cfg := testSeekerConfig()
	cfg.MaxTargets = 8
	cfg.MaxMissiles = 8
	cfg.MaxDecoys = 8
	cfg.RecheckBudget = 2
	board := newSeekerBoard(t, cfg)
	for i := 0; i < 5; i++ {
		registerSeekerTarget(t, board, fmt.Sprintf("target-%d", i), "ship", i+10)
	}
	equipSeekerWeapon(t, board, "weapon-a", 2)
	for i := 0; i < 5; i++ {
		fireSeekerMissile(t, board, fmt.Sprintf("missile-%d", i), fmt.Sprintf("target-%d", i))
	}
	if _, err := board.DeployDecoy("target-0", "decoy-0"); err != nil {
		t.Fatalf("DeployDecoy: %v", err)
	}
	if _, err := board.DeployDecoy("target-1", "decoy-1"); err != nil {
		t.Fatalf("DeployDecoy: %v", err)
	}
	generation := board.Generation()
	first, err := board.Recheck()
	if err != nil {
		t.Fatalf("Recheck: %v", err)
	}
	if first.Examined != 2 || first.Refreshed != 2 || first.BudgetLeft != 0 || first.Generation != generation+1 {
		t.Fatalf("first Recheck = %+v, want the two hidden locks dropped", first)
	}
	second, err := board.Recheck()
	if err != nil {
		t.Fatalf("second Recheck: %v", err)
	}
	if second.Examined != 2 || second.Refreshed != 0 || second.Generation != first.Generation {
		t.Fatalf("second Recheck = %+v, want two clear locks without change", second)
	}
	third, err := board.Recheck()
	if err != nil {
		t.Fatalf("third Recheck: %v", err)
	}
	if third.Examined != 1 || third.Refreshed != 0 || third.BudgetLeft != 1 {
		t.Fatalf("third Recheck = %+v, want the last missile inspected", third)
	}
	stats := board.Stats()
	if stats.Locked != 3 || stats.Rechecks != 1 || stats.Missiles != 5 {
		t.Fatalf("Stats() = %+v, want three surviving locks and one changing pass", stats)
	}
}

func TestSnapshotRoundTripKeepsLock(t *testing.T) {
	cfg := testSeekerConfig()
	board := newSeekerBoard(t, cfg)
	registerSeekerTarget(t, board, "target-a", "ship", 100)
	registerSeekerTarget(t, board, "target-b", "drone", 40)
	equipSeekerWeapon(t, board, "weapon-a", 2)
	fireSeekerMissile(t, board, "missile-a", "target-a")
	if _, err := board.DeployDecoy("target-b", "decoy-b"); err != nil {
		t.Fatalf("DeployDecoy: %v", err)
	}
	if _, err := board.Tick(1); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewHomingSeekerBoard(impl.SeekerConfig{MaxTargets: 2, MaxMissiles: 2, MaxWeapons: 1, MaxDecoys: 1, RecheckBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != board.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, board.Generation())
	}
	if got := fresh.Revision(); got != board.Revision() {
		t.Fatalf("Revision() after restore = %d, want %d", got, board.Revision())
	}
	if got := fresh.Targets(); len(got) != 2 {
		t.Fatalf("Targets() after restore = %+v, want two targets", got)
	}
	if got := fresh.Decoys("target-b"); len(got) != 1 || got[0].ID != "decoy-b" {
		t.Fatalf("Decoys(target-b) after restore = %+v, want decoy-b", got)
	}
	lock, ok := fresh.LockOf("missile-a")
	if !ok || !lock.Locked || lock.TargetID != "target-a" {
		t.Fatalf("LockOf after restore = %+v/%v, want the live lock", lock, ok)
	}
	if _, err := fresh.Fire("missile-b", "target-b"); !errors.Is(err, impl.ErrSightBlocked) {
		t.Fatalf("Fire at the hidden target after restore = %v, want ErrSightBlocked", err)
	}
	if _, err := fresh.Tick(4); err != nil {
		t.Fatalf("Tick after restore: %v", err)
	}
	intercept, err := fresh.Intercept("missile-a")
	if err != nil {
		t.Fatalf("Intercept after restore: %v", err)
	}
	if !intercept.Hit {
		t.Fatalf("Intercept after restore = %+v, want a hit", intercept)
	}
	stats := fresh.Stats()
	if stats.Targets != 2 || stats.Missiles != 0 || stats.Decoys != 1 || stats.Intercepts != 1 {
		t.Fatalf("Stats() after restore = %+v, want the restored board plus the intercept", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newSeekerBoard(t, testSeekerConfig())
	registerSeekerTarget(t, board, "target-a", "ship", 100)
	equipSeekerWeapon(t, board, "weapon-a", 2)
	fireSeekerMissile(t, board, "missile-a", "target-a")
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	generation := board.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-seeker-board"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := board.Missiles(); len(got) != 1 || got[0].ID != "missile-a" {
			t.Fatalf("Missiles() after rejected payload %d = %+v, want the live missile", i, got)
		}
		if got := board.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	lock, ok := board.LockOf("missile-a")
	if !ok || !lock.Locked {
		t.Fatalf("LockOf after the rejected payloads = %+v/%v, want the live lock", lock, ok)
	}
	if _, err := board.Tick(1); err != nil {
		t.Fatalf("Tick after the rejected payloads: %v", err)
	}
	if got := board.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestParallelFireSeparateTargets(t *testing.T) {
	cfg := testSeekerConfig()
	cfg.MaxTargets = 8
	cfg.MaxMissiles = 8
	board := newSeekerBoard(t, cfg)
	for i := 0; i < 6; i++ {
		registerSeekerTarget(t, board, fmt.Sprintf("target-%d", i), "ship", i+10)
	}
	equipSeekerWeapon(t, board, "weapon-a", 2)
	var group sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		group.Add(1)
		go func(position int) {
			defer group.Done()
			missileID := fmt.Sprintf("missile-%d", position)
			targetID := fmt.Sprintf("target-%d", position)
			if _, err := board.Fire(missileID, targetID); err != nil {
				failures <- fmt.Errorf("Fire(%s, %s): %w", missileID, targetID, err)
			}
		}(i)
	}
	group.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel fire: %v", err)
	}
	stats := board.Stats()
	if stats.Missiles != 6 || stats.Fires != 6 || stats.Locked != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent locks", stats)
	}
	for i := 0; i < 6; i++ {
		missileID := fmt.Sprintf("missile-%d", i)
		lock, ok := board.LockOf(missileID)
		if !ok || !lock.Locked || lock.TargetID != fmt.Sprintf("target-%d", i) {
			t.Fatalf("LockOf(%s) = %+v/%v, want its own target", missileID, lock, ok)
		}
	}
}
