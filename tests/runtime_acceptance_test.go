package task

import (
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-11"
)

func acceptanceConfig() impl.RecoilConfig {
	return impl.RecoilConfig{
		Curve:               []int{8, 12, 16},
		MaxShotDelta:        20,
		MaxOffset:           2048,
		HipRecoveryRate:     5,
		AimRecoveryRate:     2,
		AimAmplitudePercent: 150,
	}
}

func newAcceptanceWarden(t testing.TB) *impl.RecoilPatternWarden {
	t.Helper()
	warden, err := impl.NewRecoilPatternWarden(acceptanceConfig())
	if err != nil {
		t.Fatalf("new warden: %v", err)
	}
	return warden
}

func TestRuntimeSixtyFourShotVolleyIsSettledOnce(t *testing.T) {
	warden := newAcceptanceWarden(t)
	shots := make([]impl.ShotInput, 64)
	for i := range shots {
		shots[i] = impl.ShotInput{Seq: 64 - i}
	}

	results, err := warden.FireVolley(shots)
	if err != nil {
		t.Fatalf("64-shot volley: %v", err)
	}
	if len(results) != 64 {
		t.Fatalf("results = %d, want 64", len(results))
	}

	expectedOffset := 0
	for i, result := range results {
		wantSeq := i + 1
		if result.Seq != wantSeq {
			t.Fatalf("result %d seq = %d, want %d", i, result.Seq, wantSeq)
		}
		curveIndex := i
		if curveIndex > 2 {
			curveIndex = 2
		}
		wantApplied := []int{8, 12, 16}[curveIndex]
		if result.Applied != wantApplied {
			t.Fatalf("seq %d applied = %d, want %d", wantSeq, result.Applied, wantApplied)
		}
		if result.Applied > 20 {
			t.Fatalf("seq %d applied %d exceeds max shot delta 20", wantSeq, result.Applied)
		}
		expectedOffset += wantApplied
		if result.Offset != expectedOffset {
			t.Fatalf("seq %d offset = %d, want exact cumulative %d", wantSeq, result.Offset, expectedOffset)
		}
	}

	state := warden.State()
	if state.Offset != expectedOffset || state.BurstIndex != 64 || state.Shots != 64 {
		t.Fatalf("state = %+v, want offset %d, burst/shots 64", state, expectedOffset)
	}
}

func TestRuntimeIdleRecoveryAndAimAmplitudeAreComposed(t *testing.T) {
	warden := newAcceptanceWarden(t)
	for seq := 1; seq <= 3; seq++ {
		if _, err := warden.Fire(impl.ShotInput{Seq: seq}); err != nil {
			t.Fatalf("fire %d: %v", seq, err)
		}
	}

	shot := impl.ShotInput{Seq: 4, IdleTicks: 1}
	result, err := warden.Fire(shot)
	if err != nil {
		t.Fatalf("idle shot: %v", err)
	}
	if result.Recovered != 5 || result.Applied != 16 || result.Offset != 47 {
		t.Fatalf("idle shot = %+v, want recovery 5 then delta 16 to offset 47", result)
	}

	warden.SetAiming(true)
	result, err = warden.Fire(impl.ShotInput{Seq: 5})
	if err != nil {
		t.Fatalf("aimed shot: %v", err)
	}
	if result.Applied != 20 || result.Offset != 67 || !result.Capped {
		t.Fatalf("aimed shot = %+v, want 16*150%%=24 clamped to max-shot-delta 20", result)
	}

	state := warden.Recover(1)
	if state.Offset != 65 {
		t.Fatalf("aim recovery offset = %d, want 69", state.Offset)
	}
}

func TestRuntimeSnapshotKeepsSequenceAndBurstAfterReload(t *testing.T) {
	warden := newAcceptanceWarden(t)
	if _, err := warden.Fire(impl.ShotInput{Seq: 1}); err != nil {
		t.Fatalf("fire 1: %v", err)
	}
	if _, err := warden.Fire(impl.ShotInput{Seq: 2}); err != nil {
		t.Fatalf("fire 2: %v", err)
	}
	warden.SetAiming(true)

	snapshot, err := warden.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := newAcceptanceWarden(t)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("restore: %v", err)
	}

	state := restored.State()
	if state.Offset != 20 || state.BurstIndex != 2 || !state.Aiming {
		t.Fatalf("restored state = %+v, want offset 20, burst 2, aiming", state)
	}
	if _, err := restored.Fire(impl.ShotInput{Seq: 2}); err != impl.ErrDuplicateShot {
		t.Fatalf("duplicate after restore error = %v, want ErrDuplicateShot", err)
	}
	result, err := restored.Fire(impl.ShotInput{Seq: 3})
	if err != nil {
		t.Fatalf("fire after restore: %v", err)
	}
	if result.Applied != 20 || result.Offset != 40 || result.BurstIndex != 3 || !result.Capped {
		t.Fatalf("post-restore shot = %+v, want curve continuation 16*150%% clamped to 20 at offset 40", result)
	}
}

func TestRuntimeConcurrentOperationsStayConsistent(t *testing.T) {
	warden := newAcceptanceWarden(t)
	if _, err := warden.Fire(impl.ShotInput{Seq: 1}); err != nil {
		t.Fatalf("seed fire: %v", err)
	}
	snapshot, err := warden.Snapshot()
	if err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}

	const goroutines = 24
	const iterations = 250
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				_ = warden.Config()
				_ = warden.State()
				_ = warden.Stats()
				warden.SetAiming((id+i)%2 == 0)
				warden.Recover((i % 3) - 1)
				if i%50 == 0 {
					_ = warden.Restore(snapshot)
				}
				if i%10 == 0 {
					_, _ = warden.FireVolley([]impl.ShotInput{
						{Seq: 1000000 + id*iterations + i},
						{Seq: 1000001 + id*iterations + i},
					})
				}
			}
		}(g)
	}
	wg.Wait()

	state := warden.State()
	if state.Offset < 0 || state.Offset > acceptanceConfig().MaxOffset {
		t.Fatalf("final offset out of bounds: %+v", state)
	}
	stats := warden.Stats()
	if stats.Shots < 1 || stats.Rejected < 0 || stats.RecoveredTotal < 0 {
		t.Fatalf("invalid final stats: %+v", stats)
	}
}

func TestRuntimeVolleyRejectionIsAtomic(t *testing.T) {
	warden := newAcceptanceWarden(t)
	if _, err := warden.Fire(impl.ShotInput{Seq: 1}); err != nil {
		t.Fatalf("seed fire: %v", err)
	}
	before := warden.State()
	beforeStats := warden.Stats()

	_, err := warden.FireVolley([]impl.ShotInput{{Seq: 3}, {Seq: 2}, {Seq: 3}})
	if err != impl.ErrDuplicateShot {
		t.Fatalf("duplicate volley error = %v, want ErrDuplicateShot", err)
	}
	if after := warden.State(); !reflect.DeepEqual(after, before) {
		t.Fatalf("state changed on rejected volley: before %+v after %+v", before, after)
	}
	if stats := warden.Stats(); stats.Shots != beforeStats.Shots || stats.Rejected != beforeStats.Rejected+3 {
		t.Fatalf("stats after rejected volley = %+v, before %+v", stats, beforeStats)
	}
}

func BenchmarkRuntimeFireVolley64(b *testing.B) {
	shots := make([]impl.ShotInput, 64)
	for i := range shots {
		shots[i] = impl.ShotInput{Seq: i + 1}
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		warden, err := impl.NewRecoilPatternWarden(acceptanceConfig())
		if err != nil {
			b.Fatal(err)
		}
		results, err := warden.FireVolley(shots)
		if err != nil || len(results) != 64 {
			b.Fatalf("volley results = %d, err=%v", len(results), err)
		}
	}
}
