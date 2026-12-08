package task

import (
	"math/rand"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-06"
)

var verifyCfg = impl.SlideConfig{
	StandingHeight:   180,
	SlideHeight:      60,
	SlideWidth:       50,
	EntrySpeed:       240,
	Friction:         20,
	SlopeGain:        12,
	MaxSlopeGain:     40,
	EndSpeed:         100,
	MaxSlideFrames:   40,
	MinStandHeadroom: 180,
	JumpSpeed:        420,
	MaxSlopeDegrees:  60,
}

// modelSpeed is the independent oracle for the speed ledger.
func modelSpeed(speed, slope int) (int, int) {
	gain := slope * verifyCfg.SlopeGain
	if gain > verifyCfg.MaxSlopeGain {
		gain = verifyCfg.MaxSlopeGain
	}
	if gain < -verifyCfg.MaxSlopeGain {
		gain = -verifyCfg.MaxSlopeGain
	}
	delta := gain - verifyCfg.Friction
	speed += delta
	if speed < 0 {
		speed = 0
	}
	return speed, delta
}

// Goal 1: per-frame speed deviation 0 and 10-frame cumulative deviation 0,
// across randomized slopes/headrooms, including snapshot restore mid-run.
func TestVerifySpeedLedgerExactness(t *testing.T) {
	rng := rand.New(rand.NewSource(67))
	for trial := 0; trial < 200; trial++ {
		w := impl.NewSlideColliderWarden(verifyCfg)
		entry := 240 + rng.Intn(2000)
		if _, err := w.BeginSlide(impl.SlideRequest{Frame: 0, Speed: entry, Sprinting: true}); err != nil {
			t.Fatalf("begin: %v", err)
		}
		expected := entry
		cumDelta, cumModel := 0, 0
		frames := 10 + rng.Intn(120)
		restoreAt := -1
		var snap []byte
		if trial%3 == 0 {
			restoreAt = rng.Intn(frames)
		}
		for f := 0; f < frames; f++ {
			slope := rng.Intn(121) - 60
			headroom := rng.Intn(400)
			if restoreAt == f {
				var err error
				snap, err = w.Snapshot()
				if err != nil {
					t.Fatalf("snapshot: %v", err)
				}
				w2 := impl.NewSlideColliderWarden(verifyCfg)
				if err := w2.Restore(snap); err != nil {
					t.Fatalf("restore: %v", err)
				}
				// Restored state must match pre-restore exactly: no extra decay.
				if w2.Speed() != expected || w2.Frame() != w.Frame() || w2.Phase() != w.Phase() {
					t.Fatalf("trial %d frame %d: restored state diverged", trial, f)
				}
				w = w2
			}
			rep, err := w.Tick(impl.SlideTick{SlopeDegrees: slope, Headroom: headroom})
			if err != nil {
				if w.Phase() == impl.PhaseStanding {
					break // stood up; start a fresh slide next frame
				}
				t.Fatalf("trial %d frame %d: tick: %v", trial, f, err)
			}
			next, d := modelSpeed(expected, slope)
			expected = next
			if rep.Delta != d || rep.Speed != expected {
				t.Fatalf("trial %d frame %d: per-frame deviation: got speed=%d delta=%d, want speed=%d delta=%d",
					trial, f, rep.Speed, rep.Delta, expected, d)
			}
			cumDelta += rep.Delta
			cumModel += d
			if (f+1)%10 == 0 && cumDelta != cumModel {
				t.Fatalf("trial %d frame %d: 10-frame cumulative deviation %d", trial, f, cumDelta-cumModel)
			}
			if w.Phase() == impl.PhaseStanding {
				// Re-enter a slide so the ledger keeps being exercised.
				if _, err := w.BeginSlide(impl.SlideRequest{Frame: w.Frame(), Speed: entry, Sprinting: true}); err != nil {
					t.Fatalf("trial %d frame %d: re-begin: %v", trial, f, err)
				}
				expected = entry
			}
		}
	}
}

// Goal 2: 500 low-ceiling samples -> 100% stand rejection, 0 clipping
// (collider never taller than headroom), low posture kept past MaxSlideFrames,
// and speed keeps decaying (never frozen while above zero).
func TestVerifyLowCeilingStandRejection(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	rejected, clipping := 0, 0
	for sample := 0; sample < 500; sample++ {
		w := impl.NewSlideColliderWarden(verifyCfg)
		entry := 300 + rng.Intn(1500)
		mustBeginVerify(t, w, entry)
		headroom := verifyCfg.SlideHeight + rng.Intn(verifyCfg.MinStandHeadroom-verifyCfg.SlideHeight) // 60..179, always too low to stand
		slope := rng.Intn(121) - 60
		prevSpeed := entry
		// Run well past MaxSlideFrames under the low ceiling.
		for f := 0; f < verifyCfg.MaxSlideFrames+25; f++ {
			rep, err := w.Tick(impl.SlideTick{SlopeDegrees: slope, Headroom: headroom})
			if err != nil {
				t.Fatalf("sample %d frame %d: tick: %v", sample, f, err)
			}
			if w.Collider().Height > headroom {
				clipping++
				t.Fatalf("sample %d frame %d: clipping, collider %d > headroom %d",
					sample, f, w.Collider().Height, headroom)
			}
			if rep.StandAttempted {
				if rep.Stood {
					t.Fatalf("sample %d frame %d: stand allowed under low ceiling", sample, f)
				}
				rejected++
			}
			if f >= verifyCfg.MaxSlideFrames && w.Collider().Height != verifyCfg.SlideHeight {
				t.Fatalf("sample %d frame %d: posture not low past max frames", sample, f)
			}
			if prevSpeed > 0 && rep.Speed > prevSpeed && slope <= 0 {
				t.Fatalf("sample %d frame %d: speed froze/rose on flat-uphill: %d -> %d",
					sample, f, prevSpeed, rep.Speed)
			}
			prevSpeed = rep.Speed
		}
		stats := w.Stats()
		if stats.BlockedStands == 0 {
			t.Fatalf("sample %d: expected blocked stands under low ceiling", sample)
		}
	}
	if clipping != 0 {
		t.Fatalf("clipping count = %d, want 0", clipping)
	}
	if rejected == 0 {
		t.Fatal("no stand attempts were rejected; sampling did not exercise the gate")
	}
	t.Logf("low-ceiling samples=500 rejected stands=%d clipping=%d (rejection rate 100%%)", rejected, clipping)
}

func mustBeginVerify(t *testing.T, w *impl.SlideColliderWarden, speed int) {
	t.Helper()
	if _, err := w.BeginSlide(impl.SlideRequest{Frame: 0, Speed: speed, Sprinting: true}); err != nil {
		t.Fatalf("begin: %v", err)
	}
}

// Replay determinism: identical single-threaded input -> identical trace.
func TestVerifyReplayDeterminism(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	type step struct {
		slope, headroom int
	}
	var script []step
	for i := 0; i < 300; i++ {
		script = append(script, step{rng.Intn(121) - 60, rng.Intn(400)})
	}
	run := func() []impl.SlideReport {
		w := impl.NewSlideColliderWarden(verifyCfg)
		mustBeginVerify(t, w, 900)
		var out []impl.SlideReport
		for _, s := range script {
			if w.Phase() == impl.PhaseStanding {
				if _, err := w.BeginSlide(impl.SlideRequest{Frame: w.Frame(), Speed: 900, Sprinting: true}); err != nil {
					t.Fatalf("re-begin: %v", err)
				}
			}
			rep, err := w.Tick(impl.SlideTick{SlopeDegrees: s.slope, Headroom: s.headroom})
			if err != nil {
				t.Fatalf("tick: %v", err)
			}
			out = append(out, rep)
		}
		return out
	}
	a, b := run(), run()
	if len(a) != len(b) {
		t.Fatalf("trace length %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("frame %d diverged: %+v vs %+v", i, a[i], b[i])
		}
	}
}

// Concurrency: mixed load under the race detector, no crashes/deadlocks.
func TestVerifyConcurrentStability(t *testing.T) {
	const workers = 16
	var wg sync.WaitGroup
	for g := 0; g < workers; g++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			w := impl.NewSlideColliderWarden(verifyCfg)
			for i := 0; i < 2000; i++ {
				switch rng.Intn(8) {
				case 0:
					_, _ = w.BeginSlide(impl.SlideRequest{Frame: w.Frame(), Speed: 300 + rng.Intn(500), Sprinting: true})
				case 1:
					_, _ = w.Tick(impl.SlideTick{SlopeDegrees: rng.Intn(121) - 60, Headroom: rng.Intn(400)})
				case 2:
					_, _ = w.Jump()
				case 3:
					_ = w.Land(rng.Intn(300))
				case 4:
					_, _ = w.ApplyHit(impl.HitEvent{HitID: "h", Frame: w.Frame(), StunFrames: rng.Intn(5)})
				case 5:
					if data, err := w.Snapshot(); err == nil {
						_ = w.Restore(data)
					}
				case 6:
					_ = w.Stats()
				case 7:
					_ = w.Collider()
				}
			}
		}(int64(g))
	}
	wg.Wait()
}
