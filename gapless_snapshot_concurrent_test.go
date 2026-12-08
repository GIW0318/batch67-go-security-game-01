package task

import (
	"sync"
	"testing"
)

// TestAcceptanceSnapshotRestoreConcurrent hammers Snapshot/Restore/Stats
// concurrently while a stable track sits at a resumable prefix. It must be
// race-free and never deadlock; after the storm the prefix state is intact and
// the track can still be completed to the exact canonical timeline.
func TestAcceptanceSnapshotRestoreConcurrent(t *testing.T) {
	g := NewGaplessPrimingTrim(TrimConfig{MaxTracks: 8, MaxEditEntries: 8, MaxDelaySamples: 256, MaxPadSamples: 256})
	spec := TrackSpec{ID: "stable", DeclaredSamples: 2000, PrimingSamples: 40, PaddingSamples: 10, HasDelayInfo: true}
	accRegister(t, g, spec)

	// Prefix push: samples 0..999 (1000 samples) in 7 chunks.
	prefix := accRamp(0, 1000)
	for pos := 0; pos < len(prefix); pos += 137 {
		end := pos + 137
		if end > len(prefix) {
			end = len(prefix)
		}
		if _, err := g.Push("stable", prefix[pos:end]); err != nil {
			t.Fatal(err)
		}
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				if err := g.Restore(data); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	for s := 0; s < 4; s++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				if _, err := g.Snapshot(); err != nil {
					errCh <- err
					return
				}
				_ = g.Stats()
				_ = g.Tracks()
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent snapshot/restore: %v", err)
		}
	}

	state, ok := g.TrackState("stable")
	if !ok || state.MediaReceived != 1000 || state.PrimingRemaining != 0 {
		t.Fatalf("post-storm state = %+v ok=%v", state, ok)
	}

	// Resume with the suffix samples 1000..2049 (total stream P+D+A=2050).
	suffix := accRamp(1000, 1050)
	if _, err := g.Push("stable", suffix); err != nil {
		t.Fatal(err)
	}
	summary, err := g.FinishTrack("stable")
	if err != nil {
		t.Fatalf("finish after restore storm: %v", err)
	}
	if !summary.Matched || summary.Presented != 2000 {
		t.Fatalf("summary %+v", summary)
	}
	got, err := g.Presented("stable")
	if err != nil {
		t.Fatal(err)
	}
	want := accRamp(40, 2000)
	if len(got) != len(want) {
		t.Fatalf("length %d want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sample %d = %v want %v", i, got[i], want[i])
		}
	}
}
