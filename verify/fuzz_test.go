package verify

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-19"
)

// FuzzRestoreRobustness feeds arbitrary bytes to Restore. The only allowed
// outcome is nil (a well-formed snapshot) or ErrBadSnapshot; the resolver
// must remain usable afterwards and never panic.
func FuzzRestoreRobustness(f *testing.F) {
	seedResolver := impl.NewCriticalHitEntropy(DefaultConfig())
	_ = seedResolver.RegisterAttacker("hero")
	_ = seedResolver.RegisterTarget("dummy", false)
	for seq := 1; seq <= 5; seq++ {
		_, _ = seedResolver.Strike(impl.CritHit{
			Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: seq, BaseDamage: 100,
		})
	}
	validSnapshot, err := seedResolver.Snapshot()
	if err != nil {
		f.Fatal(err)
	}
	f.Add([]byte(nil))
	f.Add([]byte{})
	f.Add([]byte("not-a-snapshot"))
	f.Add([]byte(`{"format":"gsb-critical-hit-entropy","version":1}`))
	f.Add(validSnapshot)
	f.Fuzz(func(t *testing.T, data []byte) {
		r := impl.NewCriticalHitEntropy(DefaultConfig())
		if err := r.RegisterAttacker("hero"); err != nil {
			t.Fatal(err)
		}
		if err := r.RegisterTarget("dummy", false); err != nil {
			t.Fatal(err)
		}
		_, _ = r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 10})

		restoreErr := r.Restore(data)
		if restoreErr != nil && !errors.Is(restoreErr, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%d bytes) returned unexpected error %v", len(data), restoreErr)
		}

		// The resolver must always accept a well-formed valid strike or
		// report a known sentinel; it must never panic.
		result, strikeErr := r.Strike(impl.CritHit{
			Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 999999, BaseDamage: 10,
		})
		if strikeErr != nil {
			switch {
			case errors.Is(strikeErr, impl.ErrAttackerUnknown),
				errors.Is(strikeErr, impl.ErrTargetUnknown),
				errors.Is(strikeErr, impl.ErrHitOrder),
				errors.Is(strikeErr, impl.ErrInvalidRequest):
			default:
				t.Fatalf("post-fuzz strike returned unexpected error %v (result=%+v)", strikeErr, result)
			}
		}
		_ = r.Stats()
		_ = r.StepTraceCount()
		if _, err := r.Snapshot(); err != nil {
			t.Fatalf("Snapshot after fuzz Restore failed: %v", err)
		}
	})
}

// FuzzStrikeNoPanic feeds fuzzed identity fields and damage through Strike
// against a fully registered resolver; only contract sentinels are allowed.
func FuzzStrikeNoPanic(f *testing.F) {
	f.Add("hero", "dummy", "cut", 1, 100)
	f.Add("", "", "", 0, 0)
	f.Add("hero", "dummy", "cut", -7, -3)
	f.Add("  ", "dummy", "cut", 1<<30, 1<<40)
	f.Fuzz(func(t *testing.T, attacker, target, skill string, seq, damage int) {
		r := impl.NewCriticalHitEntropy(DefaultConfig())
		_ = r.RegisterAttacker("hero")
		_ = r.RegisterTarget("dummy", false)
		_, err := r.Strike(impl.CritHit{
			Attacker: attacker, Target: target, Skill: skill, HitSeq: seq, BaseDamage: damage,
		})
		if err == nil {
			return
		}
		switch {
		case errors.Is(err, impl.ErrInvalidRequest),
			errors.Is(err, impl.ErrAttackerUnknown),
			errors.Is(err, impl.ErrTargetUnknown),
			errors.Is(err, impl.ErrHitOrder):
		default:
			t.Fatalf("fuzz strike unexpected error: %v", err)
		}
	})
}
