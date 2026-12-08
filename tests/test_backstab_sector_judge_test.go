package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-14"
)

func sectorConfig() impl.SectorConfig {
	return impl.SectorConfig{
		RearSectorDegrees:     120,
		BackstabPercent:       200,
		ThreatTransferPercent: 30,
		ThreatBoostPercent:    50,
		ThreatBoostFrames:     3,
		ImmunityCategories:    []string{"boss", "elite"},
	}
}

func newJudge(t *testing.T) *impl.BackstabSectorJudge {
	t.Helper()
	judge, err := impl.NewBackstabSectorJudge(sectorConfig())
	if err != nil {
		t.Fatalf("new judge: %v", err)
	}
	return judge
}

func registerPair(t *testing.T, judge *impl.BackstabSectorJudge) {
	t.Helper()
	if err := judge.Register(impl.Combatant{
		ID:       "a",
		Pos:      impl.Point{X: -10, Y: 0},
		Facing:   impl.Facing{X: 1, Y: 0},
		Category: "player",
		Threat:   10,
	}); err != nil {
		t.Fatalf("register attacker: %v", err)
	}
	if err := judge.Register(impl.Combatant{
		ID:       "t",
		Pos:      impl.Point{X: 0, Y: 0},
		Facing:   impl.Facing{X: 1, Y: 0},
		Category: "normal",
		Threat:   100,
	}); err != nil {
		t.Fatalf("register target: %v", err)
	}
}

func rearHit(seq int) impl.HitRequest {
	return impl.HitRequest{
		Seq:        seq,
		AttackerID: "a",
		TargetID:   "t",
		HitPoint:   impl.Point{X: -5, Y: 0},
		BaseDamage: 50,
	}
}

func TestNewRejectsWideSector(t *testing.T) {
	cfg := sectorConfig()
	cfg.RearSectorDegrees = 200
	if _, err := impl.NewBackstabSectorJudge(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig, got %v", err)
	}
}

func TestNewRejectsLowBackstabPercent(t *testing.T) {
	cfg := sectorConfig()
	cfg.BackstabPercent = 100
	if _, err := impl.NewBackstabSectorJudge(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig, got %v", err)
	}
}

func TestRegisterRejectsDuplicateID(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	if err := judge.Register(impl.Combatant{ID: "a", Facing: impl.Facing{X: 1, Y: 0}}); !errors.Is(err, impl.ErrAlreadyRegistered) {
		t.Fatalf("want ErrAlreadyRegistered, got %v", err)
	}
}

func TestRegisterRejectsZeroFacing(t *testing.T) {
	judge := newJudge(t)
	err := judge.Register(impl.Combatant{ID: "x", Facing: impl.Facing{X: 0, Y: 0}})
	if !errors.Is(err, impl.ErrInvalidFacing) {
		t.Fatalf("want ErrInvalidFacing, got %v", err)
	}
}

func TestSetFacingUnknownID(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	if err := judge.SetFacing("ghost", impl.Facing{X: 1, Y: 0}); !errors.Is(err, impl.ErrUnknownCombatant) {
		t.Fatalf("want ErrUnknownCombatant, got %v", err)
	}
}

func TestFrontHitIsNotBackstab(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	judge.SetPosition("a", impl.Point{X: 10, Y: 0})
	outcome, err := judge.SubmitHit(impl.HitRequest{
		Seq:        1,
		AttackerID: "a",
		TargetID:   "t",
		HitPoint:   impl.Point{X: 5, Y: 0},
		BaseDamage: 50,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if outcome.Backstab || outcome.Damage != 50 || outcome.Multiplier != 100 {
		t.Fatalf("front hit treated as backstab: %+v", outcome)
	}
}

func TestRearHitIsBackstab(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	outcome, err := judge.SubmitHit(rearHit(1))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if !outcome.Backstab || outcome.Damage != 100 || outcome.Multiplier != 200 || !outcome.Recorded {
		t.Fatalf("unexpected backstab outcome %+v", outcome)
	}
}

func TestHitPointOutsideSectorIsNormal(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	outcome, err := judge.SubmitHit(impl.HitRequest{
		Seq:        1,
		AttackerID: "a",
		TargetID:   "t",
		HitPoint:   impl.Point{X: 0, Y: 10},
		BaseDamage: 50,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if outcome.Backstab || outcome.Damage != 50 {
		t.Fatalf("side hit point treated as backstab: %+v", outcome)
	}
}

func TestSequenceMustIncrease(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	if _, err := judge.SubmitHit(rearHit(1)); err != nil {
		t.Fatalf("first hit: %v", err)
	}
	if _, err := judge.SubmitHit(rearHit(1)); !errors.Is(err, impl.ErrOutOfOrder) {
		t.Fatalf("want ErrOutOfOrder, got %v", err)
	}
	if got := judge.Stats().Hits; got != 1 {
		t.Fatalf("hits %d, want 1", got)
	}
}

func TestSubmitFrameOrdersBySequence(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	outcomes, err := judge.SubmitFrame([]impl.HitRequest{rearHit(2), rearHit(1)})
	if err != nil {
		t.Fatalf("submit frame: %v", err)
	}
	if len(outcomes) != 2 || outcomes[0].Seq != 1 || outcomes[1].Seq != 2 {
		t.Fatalf("unexpected order %+v", outcomes)
	}
	if !outcomes[0].Backstab || !outcomes[1].Backstab {
		t.Fatalf("expected two backstabs: %+v", outcomes)
	}
}

func TestThreatTransferOnBackstab(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	if _, err := judge.SubmitHit(rearHit(1)); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if got := judge.ThreatOf("t"); got != 70 {
		t.Fatalf("target threat %d, want 70", got)
	}
	if got := judge.ThreatOf("a"); got != 55 {
		t.Fatalf("attacker threat %d, want 55", got)
	}
}

func TestThreatBoostExpires(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	if _, err := judge.SubmitHit(rearHit(1)); err != nil {
		t.Fatalf("submit: %v", err)
	}
	judge.Advance(3)
	if got := judge.ThreatOf("a"); got != 40 {
		t.Fatalf("attacker threat after boost %d, want 40", got)
	}
}

func TestRecordsKeepOrder(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	if _, err := judge.SubmitHit(rearHit(1)); err != nil {
		t.Fatalf("hit 1: %v", err)
	}
	if _, err := judge.SubmitHit(rearHit(2)); err != nil {
		t.Fatalf("hit 2: %v", err)
	}
	records := judge.Records()
	if len(records) != 2 || records[0].Seq != 1 || records[1].Seq != 2 {
		t.Fatalf("unexpected records %+v", records)
	}
	record, ok := judge.Record(2)
	if !ok || record.Damage != 100 {
		t.Fatalf("record 2 %+v ok=%v", record, ok)
	}
}

func TestSnapshotRestoreKeepsThreat(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	if _, err := judge.SubmitHit(rearHit(1)); err != nil {
		t.Fatalf("submit: %v", err)
	}
	snap, err := judge.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := newJudge(t)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := restored.ThreatOf("a"); got != 55 {
		t.Fatalf("restored attacker threat %d, want 55", got)
	}
	if len(restored.Records()) != 1 {
		t.Fatalf("records not restored: %+v", restored.Records())
	}
}

func TestRestoreRejectsCorruptData(t *testing.T) {
	judge := newJudge(t)
	registerPair(t, judge)
	if _, err := judge.SubmitHit(rearHit(1)); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if err := judge.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("want ErrBadSnapshot, got %v", err)
	}
	if len(judge.Records()) != 1 {
		t.Fatal("records lost after bad restore")
	}
}
