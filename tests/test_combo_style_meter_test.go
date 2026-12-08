package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-16"
)

func newComboMeter(cfg impl.StyleConfig) *impl.ComboStyleMeter {
	return impl.NewComboStyleMeter(cfg)
}

func defaultStyleConfig() impl.StyleConfig {
	return impl.StyleConfig{
		DecayPerFrame:   10,
		MaxScore:        1000,
		GainCap:         100,
		RepeatStep:      5,
		RepeatFloor:     8,
		DiversityBonus:  5,
		DiversityWindow: 3,
		FallLine:        80,
		FallFrames:      2,
		Thresholds:      []int{0, 50, 100},
	}
}

func mustRegisterStyle(t *testing.T, m *impl.ComboStyleMeter, move, category string) {
	t.Helper()
	if err := m.RegisterMove(move, category); err != nil {
		t.Fatalf("RegisterMove(%q, %q) failed: %v", move, category, err)
	}
}

func mustHitStyle(t *testing.T, m *impl.ComboStyleMeter, move string, base, sequence int) impl.StyleResult {
	t.Helper()
	result, err := m.Hit(move, base, sequence)
	if err != nil {
		t.Fatalf("Hit(%q, %d, %d) failed: %v", move, base, sequence, err)
	}
	return result
}

func TestRegisterMoveValidatesAndRejectsDuplicates(t *testing.T) {
	m := newComboMeter(defaultStyleConfig())
	if err := m.RegisterMove("", "strike"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank move error = %v, want ErrInvalidRequest", err)
	}
	if err := m.RegisterMove("jab", " "); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank category error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterStyle(t, m, "jab", "strike")
	if err := m.RegisterMove("jab", "kick"); !errors.Is(err, impl.ErrMoveExists) {
		t.Fatalf("duplicate move error = %v, want ErrMoveExists", err)
	}
	if category, ok := m.LookupMove("jab"); !ok || category != "strike" {
		t.Fatalf("LookupMove(jab) = %q, %v, want strike, true", category, ok)
	}
	if _, ok := m.LookupMove("hook"); ok {
		t.Fatalf("LookupMove(hook) reported a registration for an unknown move")
	}
	if stats := m.Stats(); stats.Moves != 1 {
		t.Fatalf("stats after registration = %+v, want one registered move", stats)
	}
}

func TestConfigAndMovesStayStable(t *testing.T) {
	m := newComboMeter(defaultStyleConfig())
	mustRegisterStyle(t, m, "jab", "strike")
	cfg := m.Config()
	if cfg.FallFrames != 2 || cfg.DiversityWindow != 3 || len(cfg.Thresholds) != 3 {
		t.Fatalf("config = %+v, want the configured fall frames, window and thresholds", cfg)
	}
	if score, rating := m.Score(), m.Rating(); score != 0 || rating != 0 {
		t.Fatalf("initial score/rating = %d/%d, want 0/0", score, rating)
	}
	if _, ok := m.RecentMove(); ok {
		t.Fatalf("RecentMove on a fresh meter reported a move")
	}
}

func TestHitRejectsUnknownMovesAndInvalidArguments(t *testing.T) {
	m := newComboMeter(defaultStyleConfig())
	mustRegisterStyle(t, m, "jab", "strike")
	if err := m.RegisterMove("jab", "strike"); !errors.Is(err, impl.ErrMoveExists) {
		t.Fatalf("duplicate registration error = %v, want ErrMoveExists", err)
	}
	if _, err := m.Hit("hook", 10, 1); !errors.Is(err, impl.ErrMoveUnknown) {
		t.Fatalf("unknown move error = %v, want ErrMoveUnknown", err)
	}
	if _, err := m.Hit("jab", 0, 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero base error = %v, want ErrInvalidRequest", err)
	}
	if _, err := m.Hit("jab", 10, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero sequence error = %v, want ErrInvalidRequest", err)
	}
	if _, err := m.Hit("", 10, 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank move error = %v, want ErrInvalidRequest", err)
	}
	if stats := m.Stats(); stats.Hits != 0 {
		t.Fatalf("stats after rejected hits = %+v, want no accepted hits", stats)
	}
}

func TestHitSequenceMustIncrease(t *testing.T) {
	m := newComboMeter(defaultStyleConfig())
	mustRegisterStyle(t, m, "jab", "strike")
	first := mustHitStyle(t, m, "jab", 10, 2)
	if first.Gain != 10 || first.Score != 10 {
		t.Fatalf("first hit = %+v, want gain 10 and score 10", first)
	}
	if _, err := m.Hit("jab", 10, 2); !errors.Is(err, impl.ErrHitOrder) {
		t.Fatalf("repeated sequence error = %v, want ErrHitOrder", err)
	}
	if _, err := m.Hit("jab", 10, 1); !errors.Is(err, impl.ErrHitOrder) {
		t.Fatalf("older sequence error = %v, want ErrHitOrder", err)
	}
	mustHitStyle(t, m, "jab", 10, 3)
	if stats := m.Stats(); stats.Hits != 2 || stats.Rejected != 2 {
		t.Fatalf("stats after ordering = %+v, want two hits and two rejections", stats)
	}
}

func TestHitGainIsCapped(t *testing.T) {
	cfg := defaultStyleConfig()
	cfg.GainCap = 20
	m := newComboMeter(cfg)
	mustRegisterStyle(t, m, "jab", "strike")
	result := mustHitStyle(t, m, "jab", 50, 1)
	if result.Gain != 20 {
		t.Fatalf("gain = %d, want the gain cap 20", result.Gain)
	}
	if result.Score != 20 {
		t.Fatalf("score = %d, want 20", result.Score)
	}
}

func TestRepeatedMoveDiminishesToFloor(t *testing.T) {
	cfg := defaultStyleConfig()
	cfg.GainCap = 100
	cfg.DiversityBonus = 0
	cfg.DiversityWindow = 0
	m := newComboMeter(cfg)
	mustRegisterStyle(t, m, "jab", "strike")
	wantGains := []int{20, 15, 10, 8, 8}
	total := 0
	for index, wantGain := range wantGains {
		result := mustHitStyle(t, m, "jab", 20, index+1)
		if result.Gain != wantGain {
			t.Fatalf("hit %d gain = %d, want %d", index+1, result.Gain, wantGain)
		}
		total += wantGain
		if result.Score != total {
			t.Fatalf("hit %d score = %d, want %d", index+1, result.Score, total)
		}
	}
	if m.Score() != total {
		t.Fatalf("final score = %d, want %d", m.Score(), total)
	}
}

func TestDiversityBonusOnCategorySwitch(t *testing.T) {
	cfg := defaultStyleConfig()
	cfg.DiversityBonus = 5
	cfg.GainCap = 100
	m := newComboMeter(cfg)
	mustRegisterStyle(t, m, "jab", "strike")
	mustRegisterStyle(t, m, "kick", "kick")
	first := mustHitStyle(t, m, "jab", 10, 1)
	if first.DiversityBonus != 0 {
		t.Fatalf("first hit diversity bonus = %d, want 0", first.DiversityBonus)
	}
	second := mustHitStyle(t, m, "kick", 10, 2)
	if second.DiversityBonus != 5 || second.Gain != 15 {
		t.Fatalf("switch result = %+v, want diversity bonus 5 and gain 15", second)
	}
	third := mustHitStyle(t, m, "jab", 10, 3)
	if third.DiversityBonus != 0 || third.Gain != 10 {
		t.Fatalf("return result = %+v, want no bonus and gain 10", third)
	}
}

func TestPromotionKeepsScoreAndRaisesRating(t *testing.T) {
	cfg := defaultStyleConfig()
	cfg.RepeatStep = 0
	cfg.DiversityBonus = 0
	cfg.GainCap = 100
	m := newComboMeter(cfg)
	mustRegisterStyle(t, m, "jab", "strike")
	mustRegisterStyle(t, m, "kick", "kick")
	first := mustHitStyle(t, m, "jab", 50, 1)
	if !first.Promoted || first.Rating != 1 || first.Score != 50 {
		t.Fatalf("first promotion = %+v, want rating 1 and score 50", first)
	}
	second := mustHitStyle(t, m, "kick", 50, 2)
	if !second.Promoted || second.Rating != 2 {
		t.Fatalf("second promotion = %+v, want rating 2", second)
	}
	if second.Score != 100 {
		t.Fatalf("score after promotion = %d, want 100 (promotion must not reset score)", second.Score)
	}
	if stats := m.Stats(); stats.Promotions != 2 {
		t.Fatalf("promotions = %d, want 2", stats.Promotions)
	}
}

func TestTakeDamageLowersScoreWithFloor(t *testing.T) {
	cfg := defaultStyleConfig()
	cfg.RepeatStep = 0
	cfg.GainCap = 100
	cfg.MaxScore = 1000
	m := newComboMeter(cfg)
	mustRegisterStyle(t, m, "jab", "strike")
	mustHitStyle(t, m, "jab", 50, 1)
	mustHitStyle(t, m, "jab", 50, 2)
	mustHitStyle(t, m, "jab", 50, 3)
	result, err := m.TakeDamage(100)
	if err != nil {
		t.Fatalf("TakeDamage failed: %v", err)
	}
	if result.Score != 50 || m.Score() != 50 {
		t.Fatalf("score after damage = %d/%d, want 50", result.Score, m.Score())
	}
	if _, err := m.TakeDamage(1000); err != nil {
		t.Fatalf("second TakeDamage failed: %v", err)
	}
	if m.Score() != 0 {
		t.Fatalf("score floor = %d, want 0", m.Score())
	}
	if stats := m.Stats(); stats.DamageEvents != 2 {
		t.Fatalf("damage events = %d, want 2", stats.DamageEvents)
	}
}

func TestDecayReducesScorePerFrame(t *testing.T) {
	cfg := defaultStyleConfig()
	cfg.FallLine = 0
	cfg.Thresholds = []int{0, 500}
	cfg.GainCap = 200
	m := newComboMeter(cfg)
	mustRegisterStyle(t, m, "jab", "strike")
	mustHitStyle(t, m, "jab", 100, 1)
	result, err := m.AdvanceFrame(3)
	if err != nil {
		t.Fatalf("AdvanceFrame failed: %v", err)
	}
	if result.Score != 70 || m.Score() != 70 {
		t.Fatalf("score after three frames = %d/%d, want 70", result.Score, m.Score())
	}
	if stats := m.Stats(); stats.Frames != 3 {
		t.Fatalf("frames = %d, want 3", stats.Frames)
	}
}

func TestSustainedFramesBelowFallLineDemote(t *testing.T) {
	cfg := defaultStyleConfig()
	cfg.DecayPerFrame = 25
	cfg.FallLine = 80
	cfg.FallFrames = 2
	cfg.RepeatStep = 0
	cfg.GainCap = 200
	m := newComboMeter(cfg)
	mustRegisterStyle(t, m, "jab", "strike")
	mustHitStyle(t, m, "jab", 120, 1)
	if m.Rating() != 2 {
		t.Fatalf("rating after big hit = %d, want 2", m.Rating())
	}
	first, err := m.AdvanceFrame(2)
	if err != nil {
		t.Fatalf("AdvanceFrame failed: %v", err)
	}
	if first.Demoted || m.Rating() != 2 {
		t.Fatalf("rating after two frames = %d (demoted %v), want 2 after the first below-line frame", m.Rating(), first.Demoted)
	}
	if first.FallCounter != 1 {
		t.Fatalf("fall counter = %d, want 1", first.FallCounter)
	}
	second, err := m.AdvanceFrame(1)
	if err != nil {
		t.Fatalf("AdvanceFrame failed: %v", err)
	}
	if !second.Demoted || m.Rating() != 0 {
		t.Fatalf("rating = %d demoted %v, want the fall to rating 0", m.Rating(), second.Demoted)
	}
	if m.Score() != 45 {
		t.Fatalf("score after demotion = %d, want 45 (demotion must not clear score)", m.Score())
	}
	if stats := m.Stats(); stats.Demotions != 1 {
		t.Fatalf("demotions = %d, want 1", stats.Demotions)
	}
}

func TestAdvanceFrameRejectsNegativeFrames(t *testing.T) {
	m := newComboMeter(defaultStyleConfig())
	if _, err := m.AdvanceFrame(-1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative frame error = %v, want ErrInvalidRequest", err)
	}
	if stats := m.Stats(); stats.Frames != 0 {
		t.Fatalf("frames after rejected advance = %d, want 0", stats.Frames)
	}
}

func TestSnapshotRestorePreservesFallCounter(t *testing.T) {
	cfg := defaultStyleConfig()
	cfg.DecayPerFrame = 25
	cfg.FallLine = 80
	cfg.FallFrames = 2
	cfg.RepeatStep = 0
	cfg.GainCap = 200
	m := newComboMeter(cfg)
	mustRegisterStyle(t, m, "jab", "strike")
	mustHitStyle(t, m, "jab", 120, 1)
	if _, err := m.AdvanceFrame(2); err != nil {
		t.Fatalf("AdvanceFrame failed: %v", err)
	}
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newComboMeter(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Score() != m.Score() || restored.Rating() != m.Rating() {
		t.Fatalf("restored score/rating = %d/%d, want %d/%d", restored.Score(), restored.Rating(), m.Score(), m.Rating())
	}
	if restored.Stats() != m.Stats() {
		t.Fatalf("restored stats = %+v, want %+v", restored.Stats(), m.Stats())
	}
	result, err := restored.AdvanceFrame(1)
	if err != nil {
		t.Fatalf("AdvanceFrame after restore failed: %v", err)
	}
	if !result.Demoted || restored.Rating() != 0 {
		t.Fatalf("rating after restore and one frame = %d, want the preserved fall counter to demote", restored.Rating())
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	m := newComboMeter(defaultStyleConfig())
	mustRegisterStyle(t, m, "jab", "strike")
	mustHitStyle(t, m, "jab", 30, 1)
	if err := m.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := m.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if m.Score() != 30 {
		t.Fatalf("score after bad restore = %d, want 30", m.Score())
	}
	mustHitStyle(t, m, "jab", 10, 2)
	if m.Score() != 38 {
		t.Fatalf("score after subsequent hit = %d, want 38", m.Score())
	}
}

func TestConcurrentAdvanceFramesAreAtomic(t *testing.T) {
	cfg := impl.StyleConfig{
		DecayPerFrame: 1,
		MaxScore:      10000,
		GainCap:       2000,
		RepeatFloor:   0,
		FallLine:      0,
		FallFrames:    100,
		Thresholds:    []int{0, 100000},
	}
	m := newComboMeter(cfg)
	mustRegisterStyle(t, m, "jab", "strike")
	mustHitStyle(t, m, "jab", 1000, 1)
	const workers = 32
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.AdvanceFrame(1)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent AdvanceFrame error = %v, want nil", err)
		}
	}
	if m.Score() != 1000-workers {
		t.Fatalf("score = %d, want %d", m.Score(), 1000-workers)
	}
	if stats := m.Stats(); stats.Frames != workers {
		t.Fatalf("frames = %d, want %d", stats.Frames, workers)
	}
}
