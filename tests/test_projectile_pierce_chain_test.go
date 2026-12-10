package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-projectile-pierce-chain"
)

func testPierceConfig() impl.PierceConfig {
	return impl.PierceConfig{
		MaxBullets:    8,
		MaxTargets:    8,
		MaxPierce:     5,
		Decay:         10,
		CompactBudget: 2,
	}
}

func newPierceBoard(t *testing.T, cfg impl.PierceConfig) *impl.PierceBoard {
	t.Helper()
	return impl.NewPierceBoard(cfg)
}

func fireBullet(t *testing.T, board *impl.PierceBoard, bulletID string, damage, pierce int) impl.BulletView {
	t.Helper()
	view, err := board.Fire(bulletID, damage, pierce)
	if err != nil {
		t.Fatalf("Fire(%s, %d, %d): %v", bulletID, damage, pierce, err)
	}
	return view
}

func registerTarget(t *testing.T, board *impl.PierceBoard, targetID string) impl.TargetView {
	t.Helper()
	view, err := board.RegisterTarget(targetID)
	if err != nil {
		t.Fatalf("RegisterTarget(%s): %v", targetID, err)
	}
	return view
}

func hitTarget(t *testing.T, board *impl.PierceBoard, bulletID, targetID string, generation uint64) impl.HitReport {
	t.Helper()
	report, err := board.Hit(bulletID, targetID, generation)
	if err != nil {
		t.Fatalf("Hit(%s, %s, %d): %v", bulletID, targetID, generation, err)
	}
	return report
}

func recallBullet(t *testing.T, board *impl.PierceBoard, bulletID string) impl.BulletView {
	t.Helper()
	view, err := board.Recall(bulletID)
	if err != nil {
		t.Fatalf("Recall(%s): %v", bulletID, err)
	}
	return view
}

func reuseBullet(t *testing.T, board *impl.PierceBoard, bulletID string) impl.BulletView {
	t.Helper()
	view, err := board.Reuse(bulletID)
	if err != nil {
		t.Fatalf("Reuse(%s): %v", bulletID, err)
	}
	return view
}

func TestNewPierceBoardStartsEmpty(t *testing.T) {
	cfg := testPierceConfig()
	board := newPierceBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	stats := board.Stats()
	if stats.Bullets != 0 || stats.Targets != 0 || stats.Hits != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	if _, ok := board.Bullet("bullet-a"); ok {
		t.Fatal("Bullet reported a bullet that was never fired")
	}
	if got := board.Bullets(); len(got) != 0 {
		t.Fatalf("Bullets() = %+v, want none", got)
	}
	if got := board.Active(); len(got) != 0 {
		t.Fatalf("Active() = %+v, want none", got)
	}
	if got := board.Recalled(); len(got) != 0 {
		t.Fatalf("Recalled() = %+v, want none", got)
	}
	if _, ok := board.Chain("bullet-a"); ok {
		t.Fatal("Chain reported a bullet that was never fired")
	}
	if got := board.Hits("bullet-a"); len(got) != 0 {
		t.Fatalf("Hits(bullet-a) = %+v, want none", got)
	}
	if _, ok := board.PierceLeft("bullet-a"); ok {
		t.Fatal("PierceLeft reported a bullet that was never fired")
	}
	if _, ok := board.NextDamage("bullet-a"); ok {
		t.Fatal("NextDamage reported a bullet that was never fired")
	}
	if _, ok := board.Target("target-a"); ok {
		t.Fatal("Target reported a target that was never registered")
	}
	if got := board.Targets(); len(got) != 0 {
		t.Fatalf("Targets() = %+v, want none", got)
	}
	bullet := fireBullet(t, board, "bullet-a", 100, 3)
	if bullet.BulletID != "bullet-a" || bullet.Damage != 100 || bullet.Decay != 10 || bullet.Pierce != 3 || bullet.Remaining != 3 || bullet.Hits != 0 || bullet.Generation != 1 || !bullet.Active || bullet.Recalled || bullet.Revision != 1 {
		t.Fatalf("Fire = %+v, want a fresh first generation bullet at revision 1", bullet)
	}
	target := registerTarget(t, board, "target-a")
	if target.TargetID != "target-a" || target.Hits != 0 || target.Damage != 0 || target.Revision != 2 {
		t.Fatalf("RegisterTarget = %+v, want an untouched target at revision 2", target)
	}
	if got := board.Bullets(); len(got) != 1 || got[0].BulletID != "bullet-a" {
		t.Fatalf("Bullets() = %+v, want bullet-a", got)
	}
	if got := board.Targets(); len(got) != 1 || got[0].TargetID != "target-a" {
		t.Fatalf("Targets() = %+v, want target-a", got)
	}
	if got := board.Active(); len(got) != 1 || got[0] != "bullet-a" {
		t.Fatalf("Active() = %+v, want bullet-a", got)
	}
	if got := board.Recalled(); len(got) != 0 {
		t.Fatalf("Recalled() = %+v, want none", got)
	}
	if left, ok := board.PierceLeft("bullet-a"); !ok || left != 3 {
		t.Fatalf("PierceLeft(bullet-a) = %d/%v, want 3", left, ok)
	}
	if damage, ok := board.NextDamage("bullet-a"); !ok || damage != 100 {
		t.Fatalf("NextDamage(bullet-a) = %d/%v, want 100", damage, ok)
	}
	stats = board.Stats()
	if stats.Bullets != 1 || stats.Active != 1 || stats.Recalled != 0 || stats.Targets != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want one active bullet and one target", stats)
	}
}

func TestConfigurePierceBounds(t *testing.T) {
	cfg := testPierceConfig()
	board := newPierceBoard(t, cfg)
	wider := cfg
	wider.MaxBullets = 12
	wider.CompactBudget = 4
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 because configuration is not chain activity", got)
	}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted configurations", got)
	}
	narrow := wider
	narrow.MaxTargets = 1
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure with a narrower target bound: %v", err)
	}
	if got := board.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	registerTarget(t, board, "target-a")
	if _, err := board.RegisterTarget("target-b"); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("RegisterTarget beyond the narrowed bound = %v, want ErrTargetLimit", err)
	}
}

func TestConfigureRejectsInvalidPierceBounds(t *testing.T) {
	cfg := testPierceConfig()
	board := newPierceBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.PierceConfig
	}{
		{"zero bullets", impl.PierceConfig{MaxBullets: 0, MaxTargets: 8, MaxPierce: 5, Decay: 10, CompactBudget: 2}},
		{"negative targets", impl.PierceConfig{MaxBullets: 8, MaxTargets: -1, MaxPierce: 5, Decay: 10, CompactBudget: 2}},
		{"zero pierce", impl.PierceConfig{MaxBullets: 8, MaxTargets: 8, MaxPierce: 0, Decay: 10, CompactBudget: 2}},
		{"zero decay", impl.PierceConfig{MaxBullets: 8, MaxTargets: 8, MaxPierce: 5, Decay: 0, CompactBudget: 2}},
		{"zero compact budget", impl.PierceConfig{MaxBullets: 8, MaxTargets: 8, MaxPierce: 5, Decay: 10, CompactBudget: 0}},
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
	if err := board.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestHitDecaysDamageAlongChain(t *testing.T) {
	board := newPierceBoard(t, testPierceConfig())
	fireBullet(t, board, "bullet-a", 100, 3)
	registerTarget(t, board, "target-a")
	registerTarget(t, board, "target-b")
	registerTarget(t, board, "target-c")
	first := hitTarget(t, board, "bullet-a", "target-a", 1)
	if first.Order != 0 || first.Damage != 100 || first.Remaining != 2 || first.Exhausted || first.Generation != 1 {
		t.Fatalf("first hit = %+v, want 100 damage and two pierce left", first)
	}
	second := hitTarget(t, board, "bullet-a", "target-b", 1)
	if second.Order != 1 || second.Damage != 90 || second.Remaining != 1 || second.Exhausted {
		t.Fatalf("second hit = %+v, want 90 damage and one pierce left", second)
	}
	third := hitTarget(t, board, "bullet-a", "target-c", 1)
	if third.Order != 2 || third.Damage != 80 || third.Remaining != 0 || !third.Exhausted {
		t.Fatalf("third hit = %+v, want 80 damage and an exhausted chain", third)
	}
	chain, ok := board.Chain("bullet-a")
	if !ok || len(chain.Targets) != 3 || chain.Targets[0] != "target-a" || chain.Targets[1] != "target-b" || chain.Targets[2] != "target-c" {
		t.Fatalf("Chain = %+v/%v, want the three targets in order", chain, ok)
	}
	if len(chain.Damages) != 3 || chain.Damages[0] != 100 || chain.Damages[1] != 90 || chain.Damages[2] != 80 {
		t.Fatalf("Chain damages = %+v, want 100, 90, 80", chain.Damages)
	}
	if chain.Remaining != 0 || !chain.Exhausted || chain.Generation != 1 {
		t.Fatalf("Chain = %+v, want an exhausted first generation chain", chain)
	}
	hits := board.Hits("bullet-a")
	if len(hits) != 3 {
		t.Fatalf("Hits(bullet-a) = %+v, want three hits", hits)
	}
	for index, hit := range hits {
		if hit.Order != index || hit.BulletID != "bullet-a" {
			t.Fatalf("Hits entry %d = %+v, want order %d", index, hit, index)
		}
	}
	if target, _ := board.Target("target-a"); target.Hits != 1 || target.Damage != 100 {
		t.Fatalf("Target(target-a) = %+v, want one hit for 100 damage", target)
	}
	if target, _ := board.Target("target-c"); target.Hits != 1 || target.Damage != 80 {
		t.Fatalf("Target(target-c) = %+v, want one hit for 80 damage", target)
	}
	if damage, ok := board.NextDamage("bullet-a"); !ok || damage != 70 {
		t.Fatalf("NextDamage(bullet-a) = %d/%v, want 70", damage, ok)
	}
	if _, err := board.Hit("bullet-a", "target-a", 1); !errors.Is(err, impl.ErrTargetAlreadyHit) {
		t.Fatalf("repeated hit on the same target = %v, want ErrTargetAlreadyHit", err)
	}
	stats := board.Stats()
	if stats.Hits != 3 || stats.Damage != 270 || stats.Bullets != 1 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want three hits for 270 damage", stats)
	}
}

func TestRecallAndReuseResetsChain(t *testing.T) {
	board := newPierceBoard(t, testPierceConfig())
	fireBullet(t, board, "bullet-a", 50, 2)
	recalled := recallBullet(t, board, "bullet-a")
	if recalled.Active || !recalled.Recalled || recalled.Generation != 1 || recalled.Remaining != 2 || recalled.Hits != 0 {
		t.Fatalf("Recall = %+v, want a recalled first generation bullet", recalled)
	}
	reused := reuseBullet(t, board, "bullet-a")
	if !reused.Active || reused.Recalled || reused.Generation != 2 || reused.Remaining != 2 || reused.Hits != 0 {
		t.Fatalf("Reuse = %+v, want a fresh second generation bullet", reused)
	}
	registerTarget(t, board, "target-a")
	registerTarget(t, board, "target-b")
	first := hitTarget(t, board, "bullet-a", "target-a", 2)
	if first.Damage != 50 || first.Remaining != 1 || first.Order != 0 || first.Generation != 2 {
		t.Fatalf("hit after reuse = %+v, want 50 damage in the new generation", first)
	}
	second := hitTarget(t, board, "bullet-a", "target-b", 2)
	if second.Damage != 40 || second.Remaining != 0 || !second.Exhausted {
		t.Fatalf("second hit after reuse = %+v, want 40 damage and exhaustion", second)
	}
	chain, ok := board.Chain("bullet-a")
	if !ok || len(chain.Targets) != 2 || chain.Generation != 2 || chain.Targets[0] != "target-a" || chain.Targets[1] != "target-b" {
		t.Fatalf("Chain after reuse = %+v/%v, want the two new generation targets", chain, ok)
	}
	if target, _ := board.Target("target-a"); target.Hits != 1 || target.Damage != 50 {
		t.Fatalf("Target(target-a) = %+v, want one hit for 50 damage", target)
	}
	recallBullet(t, board, "bullet-a")
	if got := board.Recalled(); len(got) != 1 || got[0] != "bullet-a" {
		t.Fatalf("Recalled() = %+v, want bullet-a", got)
	}
	if _, err := board.Fire("bullet-a", 20, 1); !errors.Is(err, impl.ErrBulletExists) {
		t.Fatalf("Fire with a recalled identifier = %v, want ErrBulletExists", err)
	}
	stats := board.Stats()
	if stats.Reuses != 1 || stats.Hits != 2 || stats.Recalled != 1 || stats.Active != 0 {
		t.Fatalf("Stats() = %+v, want one reuse and two hits", stats)
	}
}

func TestChainMatchesHits(t *testing.T) {
	board := newPierceBoard(t, testPierceConfig())
	fireBullet(t, board, "bullet-a", 30, 4)
	registerTarget(t, board, "target-a")
	registerTarget(t, board, "target-b")
	hitTarget(t, board, "bullet-a", "target-a", 1)
	hitTarget(t, board, "bullet-a", "target-b", 1)
	chain, ok := board.Chain("bullet-a")
	if !ok {
		t.Fatal("Chain(bullet-a) reported no chain")
	}
	hits := board.Hits("bullet-a")
	if len(hits) != len(chain.Targets) || len(hits) != len(chain.Damages) {
		t.Fatalf("Hits = %+v and Chain = %+v, want the same chain length", hits, chain)
	}
	for index := range hits {
		if hits[index].TargetID != chain.Targets[index] || hits[index].Damage != chain.Damages[index] || hits[index].Order != index {
			t.Fatalf("Hits entry %d = %+v, want it to match chain target %s and damage %d", index, hits[index], chain.Targets[index], chain.Damages[index])
		}
	}
	if err := board.UnregisterTarget("target-a"); !errors.Is(err, impl.ErrTargetInUse) {
		t.Fatalf("UnregisterTarget of a pierced target = %v, want ErrTargetInUse", err)
	}
	recalled := recallBullet(t, board, "bullet-a")
	if recalled.Hits != 2 || recalled.Active {
		t.Fatalf("Recall = %+v, want the chain preserved while recalled", recalled)
	}
	if err := board.UnregisterTarget("target-a"); !errors.Is(err, impl.ErrTargetInUse) {
		t.Fatalf("UnregisterTarget of a target in a recalled chain = %v, want ErrTargetInUse", err)
	}
	if got := board.Hits("bullet-a"); len(got) != 2 || got[0].TargetID != "target-a" || got[1].TargetID != "target-b" {
		t.Fatalf("Hits(bullet-a) after recall = %+v, want the chain in order", got)
	}
	stats := board.Stats()
	if stats.Hits != 2 || stats.Damage != 50 || stats.Recalled != 1 {
		t.Fatalf("Stats() = %+v, want two hits for 50 damage", stats)
	}
}

func TestTargetLedgerRollsUpLiveChains(t *testing.T) {
	board := newPierceBoard(t, testPierceConfig())
	fireBullet(t, board, "bullet-a", 40, 2)
	fireBullet(t, board, "bullet-b", 60, 2)
	registerTarget(t, board, "target-a")
	registerTarget(t, board, "target-b")
	hitTarget(t, board, "bullet-a", "target-a", 1)
	hitTarget(t, board, "bullet-a", "target-b", 1)
	hitTarget(t, board, "bullet-b", "target-a", 1)
	target, ok := board.Target("target-a")
	if !ok || target.Hits != 2 || target.Damage != 100 {
		t.Fatalf("Target(target-a) = %+v/%v, want two hits for 100 damage", target, ok)
	}
	target, ok = board.Target("target-b")
	if !ok || target.Hits != 1 || target.Damage != 30 {
		t.Fatalf("Target(target-b) = %+v/%v, want one hit for 30 damage", target, ok)
	}
	if got := board.Targets(); len(got) != 2 || got[0].TargetID != "target-a" || got[1].TargetID != "target-b" {
		t.Fatalf("Targets() = %+v, want both targets in order", got)
	}
	if err := board.UnregisterTarget("target-b"); !errors.Is(err, impl.ErrTargetInUse) {
		t.Fatalf("UnregisterTarget of a pierced target = %v, want ErrTargetInUse", err)
	}
	stats := board.Stats()
	if stats.Targets != 2 || stats.Hits != 3 || stats.Damage != 130 {
		t.Fatalf("Stats() = %+v, want three hits for 130 damage", stats)
	}
}

func TestFireRejectsInvalidInput(t *testing.T) {
	board := newPierceBoard(t, testPierceConfig())
	if _, err := board.Fire("", 10, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Fire("bullet-a", 0, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire with zero damage = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Fire("bullet-a", -5, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire with negative damage = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Fire("bullet-a", 10, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire with zero pierce = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Fire("bullet-a", 10, 6); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire beyond the pierce cap = %v, want ErrInvalidArgument", err)
	}
	fireBullet(t, board, "bullet-a", 10, 1)
	if _, err := board.Fire("bullet-a", 20, 2); !errors.Is(err, impl.ErrBulletExists) {
		t.Fatalf("duplicate Fire = %v, want ErrBulletExists", err)
	}
	stats := board.Stats()
	if stats.Rejected != 6 || stats.Bullets != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and one bullet", stats)
	}
}

func TestHitRejectsDuplicateAndExhausted(t *testing.T) {
	board := newPierceBoard(t, testPierceConfig())
	fireBullet(t, board, "bullet-a", 40, 2)
	registerTarget(t, board, "target-a")
	registerTarget(t, board, "target-b")
	registerTarget(t, board, "target-c")
	if _, err := board.Hit("", "target-a", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Hit with an empty bullet = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Hit("bullet-a", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Hit with an empty target = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Hit("bullet-x", "target-a", 1); !errors.Is(err, impl.ErrBulletUnknown) {
		t.Fatalf("Hit with an unknown bullet = %v, want ErrBulletUnknown", err)
	}
	if _, err := board.Hit("bullet-a", "target-x", 1); !errors.Is(err, impl.ErrTargetUnknown) {
		t.Fatalf("Hit with an unknown target = %v, want ErrTargetUnknown", err)
	}
	hitTarget(t, board, "bullet-a", "target-a", 1)
	if _, err := board.Hit("bullet-a", "target-a", 1); !errors.Is(err, impl.ErrTargetAlreadyHit) {
		t.Fatalf("repeated hit = %v, want ErrTargetAlreadyHit", err)
	}
	hitTarget(t, board, "bullet-a", "target-b", 1)
	if _, err := board.Hit("bullet-a", "target-c", 1); !errors.Is(err, impl.ErrPierceExhausted) {
		t.Fatalf("hit beyond the pierce budget = %v, want ErrPierceExhausted", err)
	}
	stats := board.Stats()
	if stats.Rejected != 6 || stats.Hits != 2 || stats.Damage != 70 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and two hits", stats)
	}
}

func TestHitRejectsStaleAndInactiveBullet(t *testing.T) {
	board := newPierceBoard(t, testPierceConfig())
	fireBullet(t, board, "bullet-a", 10, 2)
	fireBullet(t, board, "bullet-b", 10, 2)
	registerTarget(t, board, "target-a")
	if _, err := board.Hit("bullet-a", "target-a", 9); !errors.Is(err, impl.ErrStaleBullet) {
		t.Fatalf("Hit with a stale generation = %v, want ErrStaleBullet", err)
	}
	recallBullet(t, board, "bullet-a")
	if _, err := board.Hit("bullet-a", "target-a", 1); !errors.Is(err, impl.ErrBulletInactive) {
		t.Fatalf("Hit with a recalled bullet = %v, want ErrBulletInactive", err)
	}
	if _, err := board.Reuse("bullet-b"); !errors.Is(err, impl.ErrBulletNotReady) {
		t.Fatalf("Reuse of an in-flight bullet = %v, want ErrBulletNotReady", err)
	}
	if _, err := board.Recall("bullet-a"); !errors.Is(err, impl.ErrBulletInactive) {
		t.Fatalf("repeated Recall = %v, want ErrBulletInactive", err)
	}
	if _, err := board.Recall("bullet-x"); !errors.Is(err, impl.ErrBulletUnknown) {
		t.Fatalf("Recall of an unknown bullet = %v, want ErrBulletUnknown", err)
	}
	stats := board.Stats()
	if stats.Rejected != 5 || stats.Bullets != 2 || stats.Active != 1 || stats.Recalled != 1 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestBulletCapacityLimit(t *testing.T) {
	cfg := testPierceConfig()
	cfg.MaxBullets = 3
	board := newPierceBoard(t, cfg)
	for index := 1; index <= 3; index++ {
		fireBullet(t, board, fmt.Sprintf("bullet-%d", index), 10, 1)
	}
	if _, err := board.Fire("bullet-4", 10, 1); !errors.Is(err, impl.ErrBulletLimit) {
		t.Fatalf("Fire beyond the bullet bound = %v, want ErrBulletLimit", err)
	}
	recallBullet(t, board, "bullet-1")
	if _, err := board.Fire("bullet-5", 10, 1); !errors.Is(err, impl.ErrBulletLimit) {
		t.Fatalf("Fire with a recalled record at the bound = %v, want ErrBulletLimit", err)
	}
	if _, err := board.RegisterTarget(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterTarget with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	registerTarget(t, board, "target-a")
	if _, err := board.RegisterTarget("target-a"); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("duplicate RegisterTarget = %v, want ErrTargetExists", err)
	}
	stats := board.Stats()
	if stats.Bullets != 3 || stats.Active != 2 || stats.Recalled != 1 || stats.Targets != 1 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want three bullets and one target", stats)
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testPierceConfig()
	cfg.MaxBullets = 6
	cfg.CompactBudget = 2
	board := newPierceBoard(t, cfg)
	for index := 1; index <= 4; index++ {
		bulletID := fmt.Sprintf("bullet-%d", index)
		targetID := fmt.Sprintf("target-%d", index)
		fireBullet(t, board, bulletID, 10*index, 2)
		registerTarget(t, board, targetID)
		hitTarget(t, board, bulletID, targetID, 1)
		recallBullet(t, board, bulletID)
	}
	first, err := board.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.Remaining != 2 || first.BudgetLeft != 0 {
		t.Fatalf("first Compact = %+v, want two dropped and two remaining", first)
	}
	second, err := board.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if second.Examined != 2 || second.Dropped != 2 || second.Remaining != 0 || second.BudgetLeft != 0 {
		t.Fatalf("second Compact = %+v, want the queue drained", second)
	}
	third, err := board.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if third.Examined != 0 || third.Dropped != 0 || third.Remaining != 0 || third.BudgetLeft != 2 {
		t.Fatalf("empty Compact = %+v, want no change", third)
	}
	if got := board.Bullets(); len(got) != 0 {
		t.Fatalf("Bullets() = %+v, want every recalled bullet reclaimed", got)
	}
	if _, err := board.Reuse("bullet-1"); !errors.Is(err, impl.ErrBulletUnknown) {
		t.Fatalf("Reuse of a reclaimed bullet = %v, want ErrBulletUnknown", err)
	}
	if got := board.Targets(); len(got) != 4 {
		t.Fatalf("Targets() = %+v, want the four registered targets preserved", got)
	}
	stats := board.Stats()
	if stats.Dropped != 4 || stats.Bullets != 0 || stats.Hits != 4 {
		t.Fatalf("Stats() = %+v, want four reclaimed bullets", stats)
	}
}

func TestSnapshotRoundTripKeepsChain(t *testing.T) {
	cfg := testPierceConfig()
	board := newPierceBoard(t, cfg)
	fireBullet(t, board, "bullet-a", 100, 3)
	registerTarget(t, board, "target-a")
	registerTarget(t, board, "target-b")
	hitTarget(t, board, "bullet-a", "target-a", 1)
	hitTarget(t, board, "bullet-a", "target-b", 1)
	fireBullet(t, board, "bullet-b", 50, 2)
	hitTarget(t, board, "bullet-b", "target-a", 1)
	recallBullet(t, board, "bullet-b")
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPierceBoard(impl.PierceConfig{
		MaxBullets:    2,
		MaxTargets:    2,
		MaxPierce:     1,
		Decay:         1,
		CompactBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Revision(); got != 8 {
		t.Fatalf("Revision() after restore = %d, want 8", got)
	}
	bullet, ok := fresh.Bullet("bullet-a")
	if !ok || !bullet.Active || bullet.Recalled || bullet.Generation != 1 || bullet.Remaining != 1 || bullet.Hits != 2 || bullet.Revision != 5 {
		t.Fatalf("Bullet(bullet-a) after restore = %+v/%v, want the active chain with two hits", bullet, ok)
	}
	recalled, ok := fresh.Bullet("bullet-b")
	if !ok || recalled.Active || !recalled.Recalled || recalled.Hits != 1 {
		t.Fatalf("Bullet(bullet-b) after restore = %+v/%v, want the recalled bullet", recalled, ok)
	}
	target, ok := fresh.Target("target-a")
	if !ok || target.Hits != 2 || target.Damage != 150 {
		t.Fatalf("Target(target-a) after restore = %+v/%v, want two hits for 150 damage", target, ok)
	}
	target, ok = fresh.Target("target-b")
	if !ok || target.Hits != 1 || target.Damage != 90 {
		t.Fatalf("Target(target-b) after restore = %+v/%v, want one hit for 90 damage", target, ok)
	}
	if got := fresh.Recalled(); len(got) != 1 || got[0] != "bullet-b" {
		t.Fatalf("Recalled() after restore = %+v, want bullet-b", got)
	}
	registerTarget(t, fresh, "target-c")
	third := hitTarget(t, fresh, "bullet-a", "target-c", 1)
	if third.Order != 2 || third.Damage != 80 || third.Remaining != 0 || !third.Exhausted || third.Revision != 10 {
		t.Fatalf("hit after restore = %+v, want 80 damage and an exhausted chain at revision 10", third)
	}
	stats := fresh.Stats()
	if stats.Bullets != 2 || stats.Active != 1 || stats.Recalled != 1 || stats.Targets != 3 || stats.Hits != 4 || stats.Damage != 320 {
		t.Fatalf("Stats() after restore = %+v, want the restored activity plus one hit", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newPierceBoard(t, testPierceConfig())
	fireBullet(t, board, "bullet-a", 30, 2)
	registerTarget(t, board, "target-a")
	registerTarget(t, board, "target-b")
	hitTarget(t, board, "bullet-a", "target-a", 1)
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-pierce-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if bullet, ok := board.Bullet("bullet-a"); !ok || bullet.Hits != 1 || bullet.Remaining != 1 {
			t.Fatalf("Bullet(bullet-a) after rejected payload %d = %+v/%v, want the live chain", index, bullet, ok)
		}
		if target, ok := board.Target("target-a"); !ok || target.Hits != 1 || target.Damage != 30 {
			t.Fatalf("Target(target-a) after rejected payload %d = %+v/%v, want the live ledger", index, target, ok)
		}
		if got := board.Revision(); got != 4 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 4", index, got)
		}
		if got := board.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", index, got)
		}
	}
	second := hitTarget(t, board, "bullet-a", "target-b", 1)
	if second.Order != 1 || second.Damage != 20 || second.Remaining != 0 || !second.Exhausted {
		t.Fatalf("hit after rejected payloads = %+v, want the chain to continue", second)
	}
	stats := board.Stats()
	if stats.Bullets != 1 || stats.Hits != 2 || stats.Damage != 50 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live records untouched", stats)
	}
}

func TestParallelBulletsPierceSeparateTargets(t *testing.T) {
	cfg := testPierceConfig()
	cfg.MaxBullets = 6
	cfg.MaxTargets = 6
	board := newPierceBoard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			bulletID := fmt.Sprintf("bullet-%d", position)
			targetID := fmt.Sprintf("target-%d", position)
			if _, err := board.Fire(bulletID, 20, 2); err != nil {
				failures <- fmt.Errorf("Fire(%s): %w", bulletID, err)
				return
			}
			if _, err := board.RegisterTarget(targetID); err != nil {
				failures <- fmt.Errorf("RegisterTarget(%s): %w", targetID, err)
				return
			}
			if _, err := board.Hit(bulletID, targetID, 1); err != nil {
				failures <- fmt.Errorf("Hit(%s, %s): %w", bulletID, targetID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel bullet: %v", err)
	}
	for index := 0; index < 6; index++ {
		bulletID := fmt.Sprintf("bullet-%d", index)
		bullet, ok := board.Bullet(bulletID)
		if !ok || bullet.Hits != 1 || bullet.Remaining != 1 || !bullet.Active {
			t.Fatalf("Bullet(%s) = %+v/%v, want one hit and one pierce left", bulletID, bullet, ok)
		}
		target, ok := board.Target(fmt.Sprintf("target-%d", index))
		if !ok || target.Hits != 1 || target.Damage != 20 {
			t.Fatalf("Target(target-%d) = %+v/%v, want one hit for 20 damage", index, target, ok)
		}
	}
	stats := board.Stats()
	if stats.Bullets != 6 || stats.Active != 6 || stats.Targets != 6 || stats.Hits != 6 || stats.Damage != 120 || stats.Rejected != 0 || stats.Revision != 18 {
		t.Fatalf("Stats() = %+v, want six independent hits at revision 18", stats)
	}
}
