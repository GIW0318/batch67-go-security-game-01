package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-19"
)

func defaultCritConfig() impl.CritConfig {
	return impl.CritConfig{
		BaseRatePercent:         0,
		MaxBaseRatePercent:      100,
		EntropyStep:             5,
		MaxEntropy:              30,
		PityCount:               3,
		CritBonusPercent:        50,
		CritBonusCapPercent:     100,
		MaxCritSegmentsPerSkill: 10,
	}
}

func mustRegisterCritAttacker(t *testing.T, r *impl.CriticalHitEntropy, id string) {
	t.Helper()
	if err := r.RegisterAttacker(id); err != nil {
		t.Fatalf("RegisterAttacker(%q) failed: %v", id, err)
	}
}

func mustRegisterCritTarget(t *testing.T, r *impl.CriticalHitEntropy, id string, immune bool) {
	t.Helper()
	if err := r.RegisterTarget(id, immune); err != nil {
		t.Fatalf("RegisterTarget(%q, %v) failed: %v", id, immune, err)
	}
}

func critHit(attacker, target, skill string, sequence, base int) impl.CritHit {
	return impl.CritHit{Attacker: attacker, Target: target, Skill: skill, HitSeq: sequence, BaseDamage: base}
}

func mustStrikeCrit(t *testing.T, r *impl.CriticalHitEntropy, hit impl.CritHit) impl.CritResult {
	t.Helper()
	result, err := r.Strike(hit)
	if err != nil {
		t.Fatalf("Strike(%s, %s, %s, %d) failed: %v", hit.Attacker, hit.Target, hit.Skill, hit.HitSeq, err)
	}
	return result
}

func TestRegisterCombatantsValidation(t *testing.T) {
	r := impl.NewCriticalHitEntropy(defaultCritConfig())
	if err := r.RegisterAttacker(""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank attacker error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterCritAttacker(t, r, "hero")
	if err := r.RegisterAttacker("hero"); !errors.Is(err, impl.ErrAttackerExists) {
		t.Fatalf("duplicate attacker error = %v, want ErrAttackerExists", err)
	}
	if err := r.RegisterTarget(" ", false); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank target error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterCritTarget(t, r, "dummy", false)
	if err := r.RegisterTarget("dummy", false); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("duplicate target error = %v, want ErrTargetExists", err)
	}
	if err := r.SetTargetImmune("ghost", true); !errors.Is(err, impl.ErrTargetUnknown) {
		t.Fatalf("unknown target immunity error = %v, want ErrTargetUnknown", err)
	}
	if err := r.SetTargetImmune("", true); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank target immunity error = %v, want ErrInvalidRequest", err)
	}
	if err := r.SetTargetImmune("dummy", true); err != nil {
		t.Fatalf("SetTargetImmune failed: %v", err)
	}
}

func TestConfigCapsBaseRate(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 150
	cfg.MaxBaseRatePercent = 80
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	if got := r.Config().BaseRatePercent; got != 80 {
		t.Fatalf("capped base rate = %d, want 80", got)
	}
	cfg = defaultCritConfig()
	cfg.BaseRatePercent = -5
	r = impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	if got := r.Config().BaseRatePercent; got != 0 {
		t.Fatalf("negative base rate = %d, want 0", got)
	}
}

func TestStrikeValidation(t *testing.T) {
	r := impl.NewCriticalHitEntropy(defaultCritConfig())
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	if _, err := r.Strike(critHit("hero", "dummy", "", 1, 100)); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank skill error = %v, want ErrInvalidRequest", err)
	}
	if _, err := r.Strike(critHit("hero", "dummy", "cut", 0, 100)); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero sequence error = %v, want ErrInvalidRequest", err)
	}
	if _, err := r.Strike(critHit("hero", "dummy", "cut", 1, 0)); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero damage error = %v, want ErrInvalidRequest", err)
	}
	if _, err := r.Strike(critHit("ghost", "dummy", "cut", 1, 100)); !errors.Is(err, impl.ErrAttackerUnknown) {
		t.Fatalf("unknown attacker error = %v, want ErrAttackerUnknown", err)
	}
	if _, err := r.Strike(critHit("hero", "ghost", "cut", 1, 100)); !errors.Is(err, impl.ErrTargetUnknown) {
		t.Fatalf("unknown target error = %v, want ErrTargetUnknown", err)
	}
	if stats := r.Stats(); stats.Strikes != 0 || stats.Rejected != 5 {
		t.Fatalf("stats after rejected strikes = %+v, want no strikes and five rejections", stats)
	}
}

func TestFullRateAlwaysCrits(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 100
	cfg.MaxBaseRatePercent = 100
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	hit := critHit("hero", "dummy", "cut", 1, 100)
	first, err := r.RollValue(hit)
	if err != nil {
		t.Fatalf("RollValue failed: %v", err)
	}
	second, err := r.RollValue(hit)
	if err != nil {
		t.Fatalf("RollValue failed: %v", err)
	}
	if first != second || first < 0 || first > 99 {
		t.Fatalf("rolls = %d/%d, want one stable value in zero to ninety-nine", first, second)
	}
	result := mustStrikeCrit(t, r, hit)
	if !result.Crit || result.Bonus != 50 || result.Damage != 150 {
		t.Fatalf("result = %+v, want a critical hit with 50 bonus and 150 damage", result)
	}
	if result.Entropy != 0 || result.Pity != 0 {
		t.Fatalf("result = %+v, want entropy and pity cleared by the critical", result)
	}
	if stats := r.Stats(); stats.Strikes != 1 || stats.Crits != 1 {
		t.Fatalf("stats = %+v, want one strike and one critical", stats)
	}
}

func TestCriticalBonusIsCapped(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 100
	cfg.MaxBaseRatePercent = 100
	cfg.CritBonusPercent = 200
	cfg.CritBonusCapPercent = 50
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	result := mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 1, 100))
	if !result.Crit || result.Bonus != 50 || result.Damage != 150 {
		t.Fatalf("result = %+v, want the bonus capped at 50", result)
	}
	if result.Capped {
		t.Fatalf("result = %+v, want the bonus ceiling, not the segment ceiling", result)
	}
}

func TestZeroRateRaisesEntropyAndPity(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 0
	cfg.MaxBaseRatePercent = 100
	cfg.EntropyStep = 7
	cfg.MaxEntropy = 100
	cfg.PityCount = 100
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	result := mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 1, 10))
	if result.Crit || result.Bonus != 0 || result.Damage != 10 {
		t.Fatalf("result = %+v, want a normal hit with no bonus", result)
	}
	if result.Entropy != 7 || result.Pity != 1 {
		t.Fatalf("result = %+v, want entropy 7 and pity 1", result)
	}
	if entropy, err := r.EntropyOf("hero"); err != nil || entropy != 7 {
		t.Fatalf("entropy = %d, %v, want 7", entropy, err)
	}
	if pity, err := r.PityOf("hero"); err != nil || pity != 1 {
		t.Fatalf("pity = %d, %v, want 1", pity, err)
	}
}

func TestEntropyIsCapped(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 0
	cfg.MaxBaseRatePercent = 100
	cfg.EntropyStep = 10
	cfg.MaxEntropy = 15
	cfg.PityCount = 100
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	accepted := 0
	for sequence := 1; sequence <= 1000 && accepted < 4; sequence++ {
		hit := critHit("hero", "dummy", "cut", sequence, 10)
		roll, err := r.RollValue(hit)
		if err != nil {
			t.Fatalf("RollValue failed: %v", err)
		}
		if roll < 15 {
			continue
		}
		result := mustStrikeCrit(t, r, hit)
		if result.Crit {
			t.Fatalf("hit %d rolled %d and still became critical with a rate below 15", sequence, roll)
		}
		accepted++
	}
	if accepted != 4 {
		t.Fatalf("accepted strikes = %d, want 4", accepted)
	}
	if entropy, err := r.EntropyOf("hero"); err != nil || entropy != 15 {
		t.Fatalf("entropy = %d, %v, want the cap 15", entropy, err)
	}
}

func TestPityForcesCritical(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 0
	cfg.MaxBaseRatePercent = 100
	cfg.EntropyStep = 0
	cfg.MaxEntropy = 0
	cfg.PityCount = 2
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	first := mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 1, 100))
	second := mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 2, 100))
	if first.Crit || second.Crit {
		t.Fatalf("first two strikes = %+v / %+v, want normal hits", first, second)
	}
	if second.Pity != 2 {
		t.Fatalf("pity after two strikes = %d, want 2", second.Pity)
	}
	third := mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 3, 100))
	if !third.Crit || !third.Forced {
		t.Fatalf("third strike = %+v, want a forced critical", third)
	}
	if third.Entropy != 0 || third.Pity != 0 {
		t.Fatalf("third strike = %+v, want entropy and pity cleared", third)
	}
	if third.Bonus != 50 || third.Damage != 150 {
		t.Fatalf("third strike = %+v, want 50 bonus and 150 damage", third)
	}
	if stats := r.Stats(); stats.Forced != 1 {
		t.Fatalf("forced = %d, want 1", stats.Forced)
	}
}

func TestImmuneTargetLosesOnlyBonus(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 100
	cfg.MaxBaseRatePercent = 100
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "warden", true)
	result := mustStrikeCrit(t, r, critHit("hero", "warden", "cut", 1, 100))
	if !result.Crit {
		t.Fatalf("result = %+v, want the roll to remain critical", result)
	}
	if !result.Immune || result.Bonus != 0 || result.Damage != 100 {
		t.Fatalf("result = %+v, want no bonus and 100 damage on the immune target", result)
	}
	if stats := r.Stats(); stats.Immune != 1 {
		t.Fatalf("immune strikes = %d, want 1", stats.Immune)
	}
}

func TestEndSkillResetsSegmentCounter(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 100
	cfg.MaxBaseRatePercent = 100
	cfg.MaxCritSegmentsPerSkill = 1
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	first := mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 1, 100))
	if !first.Crit {
		t.Fatalf("first strike = %+v, want a critical", first)
	}
	count, err := r.EndSkill("hero", "cut")
	if err != nil {
		t.Fatalf("EndSkill failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("segment count = %d, want 1", count)
	}
	second := mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 2, 100))
	if !second.Crit {
		t.Fatalf("second strike after EndSkill = %+v, want a fresh skill session to allow the critical", second)
	}
	if _, err := r.EndSkill("ghost", "cut"); !errors.Is(err, impl.ErrAttackerUnknown) {
		t.Fatalf("unknown attacker EndSkill error = %v, want ErrAttackerUnknown", err)
	}
}

func TestHitSequenceMustIncreasePerSkill(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 0
	cfg.MaxBaseRatePercent = 100
	cfg.EntropyStep = 0
	cfg.MaxEntropy = 0
	cfg.PityCount = 100
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 2, 10))
	if _, err := r.Strike(critHit("hero", "dummy", "cut", 1, 10)); !errors.Is(err, impl.ErrHitOrder) {
		t.Fatalf("older sequence error = %v, want ErrHitOrder", err)
	}
	mustStrikeCrit(t, r, critHit("hero", "dummy", "kick", 1, 10))
	if stats := r.Stats(); stats.Strikes != 2 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want two strikes and one rejection", stats)
	}
}

func TestStatsTrackCriticalBreakdown(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 100
	cfg.MaxBaseRatePercent = 100
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	for sequence := 1; sequence <= 3; sequence++ {
		mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", sequence, 100))
	}
	stats := r.Stats()
	if stats.Strikes != 3 || stats.Crits != 3 || stats.NonCrits != 0 {
		t.Fatalf("stats = %+v, want three critical strikes", stats)
	}
}

func TestSnapshotRestorePreservesPity(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 0
	cfg.MaxBaseRatePercent = 100
	cfg.EntropyStep = 0
	cfg.MaxEntropy = 0
	cfg.PityCount = 2
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 1, 100))
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCriticalHitEntropy(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if pity, err := restored.PityOf("hero"); err != nil || pity != 1 {
		t.Fatalf("restored pity = %d, %v, want 1", pity, err)
	}
	if entropy, err := restored.EntropyOf("hero"); err != nil || entropy != 0 {
		t.Fatalf("restored entropy = %d, %v, want 0", entropy, err)
	}
	if restored.Stats() != r.Stats() {
		t.Fatalf("restored stats = %+v, want %+v", restored.Stats(), r.Stats())
	}
	second := mustStrikeCrit(t, restored, critHit("hero", "dummy", "cut", 2, 100))
	if second.Crit || second.Pity != 2 {
		t.Fatalf("second strike = %+v, want a normal hit raising pity to 2", second)
	}
	third := mustStrikeCrit(t, restored, critHit("hero", "dummy", "cut", 3, 100))
	if !third.Forced || !third.Crit {
		t.Fatalf("third strike = %+v, want the restored pity to force a critical", third)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	cfg := defaultCritConfig()
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritAttacker(t, r, "hero")
	mustRegisterCritTarget(t, r, "dummy", false)
	mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 1, 10))
	if err := r.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := r.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	pity, err := r.PityOf("hero")
	if err != nil || pity != 1 {
		t.Fatalf("pity after bad restore = %d, %v, want 1", pity, err)
	}
	mustStrikeCrit(t, r, critHit("hero", "dummy", "cut", 2, 10))
}

func TestConcurrentStrikesAreAtomic(t *testing.T) {
	cfg := defaultCritConfig()
	cfg.BaseRatePercent = 100
	cfg.MaxBaseRatePercent = 100
	r := impl.NewCriticalHitEntropy(cfg)
	mustRegisterCritTarget(t, r, "dummy", false)
	const workers = 16
	for i := 0; i < workers; i++ {
		mustRegisterCritAttacker(t, r, fmt.Sprintf("hero-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, err := r.Strike(critHit(fmt.Sprintf("hero-%02d", index), "dummy", "cut", 1, 100))
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent strike error = %v, want nil", err)
		}
	}
	if stats := r.Stats(); stats.Strikes != workers || stats.Crits != workers {
		t.Fatalf("stats = %+v, want %d critical strikes", stats, workers)
	}
}
