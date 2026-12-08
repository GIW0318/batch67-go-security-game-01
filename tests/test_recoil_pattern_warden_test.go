package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-11"
)

func recoilConfig() impl.RecoilConfig {
	return impl.RecoilConfig{
		Curve:               []int{8, 12, 16},
		MaxShotDelta:        20,
		MaxOffset:           100,
		HipRecoveryRate:     5,
		AimRecoveryRate:     2,
		AimAmplitudePercent: 150,
	}
}

func newWarden(t *testing.T) *impl.RecoilPatternWarden {
	t.Helper()
	warden, err := impl.NewRecoilPatternWarden(recoilConfig())
	if err != nil {
		t.Fatalf("new warden: %v", err)
	}
	return warden
}

func TestNewRejectsEmptyCurve(t *testing.T) {
	cfg := recoilConfig()
	cfg.Curve = nil
	if _, err := impl.NewRecoilPatternWarden(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig, got %v", err)
	}
}

func TestNewRejectsBadAimAmplitude(t *testing.T) {
	cfg := recoilConfig()
	cfg.AimAmplitudePercent = 5
	if _, err := impl.NewRecoilPatternWarden(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig, got %v", err)
	}
}

func TestConfigKeepsCurve(t *testing.T) {
	warden := newWarden(t)
	got := warden.Config()
	if len(got.Curve) != 3 || got.Curve[1] != 12 || got.MaxShotDelta != 20 {
		t.Fatalf("unexpected config %+v", got)
	}
}

func TestFirstShotUsesFirstSegment(t *testing.T) {
	warden := newWarden(t)
	res, err := warden.Fire(impl.ShotInput{Seq: 1})
	if err != nil {
		t.Fatalf("fire: %v", err)
	}
	if res.Applied != 8 || res.Offset != 8 || res.BurstIndex != 1 {
		t.Fatalf("unexpected first shot %+v", res)
	}
}

func TestShotDeltaRespectsMaxShotDelta(t *testing.T) {
	cfg := recoilConfig()
	cfg.Curve = []int{30, 40}
	cfg.MaxShotDelta = 20
	warden, err := impl.NewRecoilPatternWarden(cfg)
	if err != nil {
		t.Fatalf("new warden: %v", err)
	}
	res, err := warden.Fire(impl.ShotInput{Seq: 1})
	if err != nil {
		t.Fatalf("fire: %v", err)
	}
	if res.Applied != 20 || res.Offset != 20 {
		t.Fatalf("delta not capped: %+v", res)
	}
}

func TestCurveRepeatsLastSegment(t *testing.T) {
	warden := newWarden(t)
	want := []int{8, 12, 16, 16}
	for i, seq := range []int{1, 2, 3, 4} {
		res, err := warden.Fire(impl.ShotInput{Seq: seq})
		if err != nil {
			t.Fatalf("fire seq %d: %v", seq, err)
		}
		if res.Applied != want[i] {
			t.Fatalf("shot %d applied %d, want %d", seq, res.Applied, want[i])
		}
	}
	if got := warden.State().Offset; got != 52 {
		t.Fatalf("offset %d, want 52", got)
	}
}

func TestAimScalesSubsequentDelta(t *testing.T) {
	warden := newWarden(t)
	if _, err := warden.Fire(impl.ShotInput{Seq: 1}); err != nil {
		t.Fatalf("first fire: %v", err)
	}
	warden.SetAiming(true)
	res, err := warden.Fire(impl.ShotInput{Seq: 2})
	if err != nil {
		t.Fatalf("second fire: %v", err)
	}
	if res.Applied != 18 {
		t.Fatalf("aimed delta %d, want 18", res.Applied)
	}
}

func TestRecoverReducesOffset(t *testing.T) {
	warden := newWarden(t)
	if _, err := warden.Fire(impl.ShotInput{Seq: 1}); err != nil {
		t.Fatalf("fire: %v", err)
	}
	state := warden.Recover(1)
	if state.Offset != 3 {
		t.Fatalf("offset after recovery %d, want 3", state.Offset)
	}
}

func TestRecoverFloorsAtZero(t *testing.T) {
	warden := newWarden(t)
	if _, err := warden.Fire(impl.ShotInput{Seq: 1}); err != nil {
		t.Fatalf("fire: %v", err)
	}
	state := warden.Recover(10)
	if state.Offset != 0 {
		t.Fatalf("offset %d, want 0", state.Offset)
	}
}

func TestFireRejectsRepeatedSequence(t *testing.T) {
	warden := newWarden(t)
	if _, err := warden.Fire(impl.ShotInput{Seq: 1}); err != nil {
		t.Fatalf("first fire: %v", err)
	}
	_, err := warden.Fire(impl.ShotInput{Seq: 1})
	if !errors.Is(err, impl.ErrDuplicateShot) {
		t.Fatalf("want ErrDuplicateShot, got %v", err)
	}
	state := warden.State()
	if state.Offset != 8 || state.Shots != 1 {
		t.Fatalf("state changed on rejection: %+v", state)
	}
}

func TestVolleyAppliesAscendingSequence(t *testing.T) {
	warden := newWarden(t)
	results, err := warden.FireVolley([]impl.ShotInput{{Seq: 3}, {Seq: 2}})
	if err != nil {
		t.Fatalf("volley: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results %d, want 2", len(results))
	}
	if results[0].Seq != 2 || results[0].Offset != 8 || results[0].Applied != 8 {
		t.Fatalf("first result %+v", results[0])
	}
	if results[1].Seq != 3 || results[1].Offset != 20 || results[1].Applied != 12 {
		t.Fatalf("second result %+v", results[1])
	}
}

func TestVolleyRejectsDuplicateAtomically(t *testing.T) {
	warden := newWarden(t)
	_, err := warden.FireVolley([]impl.ShotInput{{Seq: 4}, {Seq: 4}})
	if !errors.Is(err, impl.ErrDuplicateShot) {
		t.Fatalf("want ErrDuplicateShot, got %v", err)
	}
	state := warden.State()
	if state.Offset != 0 || state.Shots != 0 || state.BurstIndex != 0 {
		t.Fatalf("state changed on rejected volley: %+v", state)
	}
}

func TestStateTracksBurstIndex(t *testing.T) {
	warden := newWarden(t)
	for seq := 1; seq <= 3; seq++ {
		if _, err := warden.Fire(impl.ShotInput{Seq: seq}); err != nil {
			t.Fatalf("fire %d: %v", seq, err)
		}
	}
	state := warden.State()
	if state.BurstIndex != 3 || state.Shots != 3 || state.Offset != 36 {
		t.Fatalf("unexpected state %+v", state)
	}
}

func TestSnapshotRestoreKeepsProgress(t *testing.T) {
	warden := newWarden(t)
	for seq := 1; seq <= 2; seq++ {
		if _, err := warden.Fire(impl.ShotInput{Seq: seq}); err != nil {
			t.Fatalf("fire %d: %v", seq, err)
		}
	}
	snap, err := warden.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored, err := impl.NewRecoilPatternWarden(recoilConfig())
	if err != nil {
		t.Fatalf("new warden: %v", err)
	}
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	state := restored.State()
	if state.Offset != 20 || state.BurstIndex != 2 {
		t.Fatalf("restored state %+v", state)
	}
	res, err := restored.Fire(impl.ShotInput{Seq: 3})
	if err != nil {
		t.Fatalf("fire after restore: %v", err)
	}
	if res.Applied != 16 || res.Offset != 36 {
		t.Fatalf("unexpected shot after restore %+v", res)
	}
}

func TestRestoreRejectsCorruptData(t *testing.T) {
	warden := newWarden(t)
	if _, err := warden.Fire(impl.ShotInput{Seq: 1}); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if err := warden.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("want ErrBadSnapshot, got %v", err)
	}
	if got := warden.State().Offset; got != 8 {
		t.Fatalf("state changed after bad restore: %d", got)
	}
}
