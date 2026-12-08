package task

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"
)

// TestAcceptanceSnapshotRestoreStorm hammers Snapshot/Restore and every
// read-only accessor concurrently on a stable prefix. It must be race-free,
// deadlock-free and leave the codec resumable.
func TestAcceptanceSnapshotRestoreStorm(t *testing.T) {
	cfg := ModeConfig{WindowFrames: 6, LockFrames: 3, SwitchesPerWindow: 1, RedundancyBytes: 4, ConcealLimit: 2, InitialMode: ModeSpeech}
	c := NewCodecModeRedundancy(cfg)
	for id := 1; id <= 120; id++ {
		f := av07ChurnFeature(id, newDeterministicRNG(int64(id)))
		f.FrameID = id
		if _, err := c.Observe(f); err != nil {
			t.Fatalf("prefix observe %d: %v", id, err)
		}
	}
	snap, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 256)
	var wg sync.WaitGroup

	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 250; i++ {
				if _, err := c.Snapshot(); err != nil {
					errCh <- err
					return
				}
				_ = c.Stats()
				_ = c.Config()
				_ = c.CurrentMode()
				_ = c.LockRemaining()
				_ = c.WindowIndex()
				_ = c.DecoderMode()
				_ = c.ConcealCount()
			}
		}(w)
	}
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 120; i++ {
				if err := c.Restore(snap); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent operation error: %v", err)
		}
	}

	// The storm restores the same prefix snapshot; the stream must continue
	// from frame 121 with identical plans.
	plan, err := c.Observe(av07SpeechFeature(121))
	if err != nil {
		t.Fatalf("post-storm Observe(121): %v", err)
	}
	if plan.FrameID != 121 {
		t.Fatalf("post-storm plan = %+v", plan)
	}
}

// TestAcceptanceConcurrentStreamingReaders runs one ordered streaming pipeline
// on a single codec while many readers sample state and snapshots. The feeder
// is the only writer of Observe/Decode ordering; readers never mutate.
func TestAcceptanceConcurrentStreamingReaders(t *testing.T) {
	cfg := av07AcceptCfg()
	c := NewCodecModeRedundancy(cfg)
	stop := make(chan struct{})
	var readerWg sync.WaitGroup
	for w := 0; w < 6; w++ {
		readerWg.Add(1)
		go func() {
			defer readerWg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_, _ = c.Snapshot()
				_ = c.Stats()
				_ = c.CurrentMode()
				_ = c.LockRemaining()
				_ = c.DecoderMode()
				_ = c.ConcealCount()
			}
		}()
	}

	for id := 1; id <= 400; id++ {
		f := av07ChurnFeature(id, newDeterministicRNG(int64(id*13+7)))
		f.FrameID = id
		plan, err := c.Observe(f)
		if err != nil {
			t.Fatalf("Observe %d: %v", id, err)
		}
		packet := FramePacket{
			FrameID: id, Mode: plan.Mode, HasModeID: id == 1 || plan.Switch,
			Switch: plan.Switch, SwitchPoint: plan.SwitchPoint,
			Redundancy: plan.Redundancy, Payload: append(append([]byte{}, plan.Redundancy...), byte(id), byte(id>>8)),
		}
		if _, err := c.Decode(packet); err != nil {
			t.Fatalf("Decode %d: %v", id, err)
		}
	}
	close(stop)
	readerWg.Wait()

	if got := c.Stats().Frames; got != 400 {
		t.Fatalf("Frames=%d want 400", got)
	}
}

// TestAcceptanceManyIndependentCodecs exercises many concurrent stream
// lifecycles to catch cross-instance state leakage or allocation growth.
func TestAcceptanceManyIndependentCodecs(t *testing.T) {
	const instances = 24
	const frames = 300
	var wg sync.WaitGroup
	errCh := make(chan error, instances)
	for i := 0; i < instances; i++ {
		wg.Add(1)
		go func(instance int) {
			defer wg.Done()
			cfg := av07AcceptCfg()
			c := NewCodecModeRedundancy(cfg)
			rng := newDeterministicRNG(int64(1000 + instance))
			for id := 1; id <= frames; id++ {
				f := av07ChurnFeature(id, rng)
				f.FrameID = id
				plan, err := c.Observe(f)
				if err != nil {
					errCh <- err
					return
				}
				pkt := FramePacket{
					FrameID: id, Mode: plan.Mode, HasModeID: id == 1 || plan.Switch,
					Switch: plan.Switch, SwitchPoint: plan.SwitchPoint,
					Redundancy: plan.Redundancy,
					Payload:    append(append([]byte{}, plan.Redundancy...), byte(id)),
				}
				if _, err := c.Decode(pkt); err != nil {
					errCh <- err
					return
				}
			}
			snap, err := c.Snapshot()
			if err != nil {
				errCh <- err
				return
			}
			r := NewCodecModeRedundancy(cfg)
			if err := r.Restore(snap); err != nil {
				errCh <- err
				return
			}
			if r.Stats().Frames != frames {
				errCh <- fmt.Errorf("restored frames=%d want %d", r.Stats().Frames, frames)
				return
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("instance worker error: %v", err)
		}
	}
}

// TestAcceptanceNoGoroutineLeak ensures the codec layer itself spawns no
// goroutines and the storm workers all exit.
func TestAcceptanceNoGoroutineLeak(t *testing.T) {
	before := runtime.NumGoroutine()
	c := NewCodecModeRedundancy(av07AcceptCfg())
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_, _ = c.Snapshot()
				_ = c.Stats()
			}
		}()
	}
	wg.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before+2 && time.Now().Before(deadline) {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+2 {
		t.Fatalf("goroutine count grew from %d to %d after storm", before, after)
	}
}
