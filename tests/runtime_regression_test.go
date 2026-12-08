package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-17"
)

func TestCrossSessionLivenessCannotBeReused(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	firstChallenge := padOpen(t, b, "user-reuse", "device-reuse")
	padCollect(t, b, firstChallenge, 90, 90, 90, 90)
	first, err := b.Evaluate(firstChallenge.SessionID)
	if err != nil {
		t.Fatalf("first liveness evaluation: %v", err)
	}
	second := padOpen(t, b, "user-reuse", "device-reuse")
	if firstChallenge.Nonce == "" || second.Nonce == "" || firstChallenge.Nonce == second.Nonce {
		t.Fatalf("fresh challenge nonce required: first=%q second=%q", firstChallenge.Nonce, second.Nonce)
	}
	if _, err := b.Match(second.SessionID, 100); !errors.Is(err, impl.ErrLivenessRequired) {
		t.Fatalf("fresh session reused prior liveness: %v", err)
	}
	if _, err := b.Evaluate(second.SessionID); !errors.Is(err, impl.ErrFramesIncomplete) {
		t.Fatalf("fresh session without frames evaluated: %v", err)
	}
	if err := b.RetireSession(first.SessionID); err != nil {
		t.Fatalf("retire first session: %v", err)
	}
	if _, err := b.Match(first.SessionID, 100); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("retired session reused liveness: %v", err)
	}
}

func TestReplayAndTimingBoundaries(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	challenge := padOpen(t, b, "user-replay", "device-replay")
	frames := padFrames(challenge, 90, 90, 90, 90)
	if err := b.SubmitFrame(challenge.SessionID, frames[0]); err != nil {
		t.Fatalf("first frame: %v", err)
	}

	replayed := frames[0]
	replayed.CapturedAt = frames[0].CapturedAt.Add(400 * time.Millisecond)
	if err := b.SubmitFrame(challenge.SessionID, replayed); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("rewritten replay error = %v, want ErrFrameOrder", err)
	}

	next := frames[1]
	next.CapturedAt = frames[0].CapturedAt
	if err := b.SubmitFrame(challenge.SessionID, next); !errors.Is(err, impl.ErrFrameTiming) {
		t.Fatalf("non-monotonic timestamp error = %v, want ErrFrameTiming", err)
	}

	next.CapturedAt = frames[0].CapturedAt.Add(2 * time.Second)
	if err := b.SubmitFrame(challenge.SessionID, next); !errors.Is(err, impl.ErrFrameTiming) {
		t.Fatalf("oversized frame gap error = %v, want ErrFrameTiming", err)
	}

	next.CapturedAt = frames[1].CapturedAt
	next.Quality = -1
	if err := b.SubmitFrame(challenge.SessionID, next); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("out-of-range quality error = %v, want ErrInvalidRequest", err)
	}
}

func TestQualityAndMatchFailuresAccumulate(t *testing.T) {
	cfg := defaultPadConfig()
	b := newPad(t, cfg)
	for attempt := 0; attempt < cfg.MaxDeviceAttempts; attempt++ {
		challenge := padOpen(t, b, "quality-user", "quality-device")
		padCollect(t, b, challenge, 20, 90, 90, 90)
		if _, err := b.Evaluate(challenge.SessionID); !errors.Is(err, impl.ErrQualityInsufficient) {
			t.Fatalf("quality attempt %d error = %v", attempt, err)
		}
	}
	if !b.Frozen("quality-device") {
		t.Fatal("quality failures did not freeze the device")
	}

	b = newPad(t, cfg)
	for attempt := 0; attempt < cfg.MaxDeviceAttempts; attempt++ {
		session := padLivePassed(t, b, "match-user", "match-device")
		if _, err := b.Match(session.SessionID, 10); !errors.Is(err, impl.ErrMatchRejected) {
			t.Fatalf("match attempt %d error = %v", attempt, err)
		}
	}
	if !b.Frozen("match-device") {
		t.Fatal("match failures did not freeze the device")
	}
}

func TestSuccessfulMatchResetsDeviceFailures(t *testing.T) {
	cfg := defaultPadConfig()
	b := newPad(t, cfg)
	challenge := padOpen(t, b, "reset-user", "reset-device")
	padCollect(t, b, challenge, 90, 10, 10, 10)
	if _, err := b.Evaluate(challenge.SessionID); !errors.Is(err, impl.ErrLivenessRejected) {
		t.Fatalf("first failure: %v", err)
	}
	session := padLivePassed(t, b, "reset-user", "reset-device")
	if _, err := b.Match(session.SessionID, 90); err != nil {
		t.Fatalf("successful match: %v", err)
	}
	if b.Frozen("reset-device") {
		t.Fatal("successful authentication did not reset the failure counter")
	}
	if _, err := b.OpenSession("reset-user", "reset-device"); err != nil {
		t.Fatalf("open after reset: %v", err)
	}
}

func TestMalformedSnapshotIsAtomic(t *testing.T) {
	cfg := defaultPadConfig()
	b := newPad(t, cfg)
	for attempt := 0; attempt < cfg.MaxDeviceAttempts; attempt++ {
		challenge := padOpen(t, b, "snapshot-user", "snapshot-device")
		padCollect(t, b, challenge, 90, 10, 10, 10)
		_, _ = b.Evaluate(challenge.SessionID)
	}
	if !b.Frozen("snapshot-device") {
		t.Fatal("setup did not freeze device")
	}

	restored := newPad(t, impl.PadConfig{})
	if err := restored.Restore([]byte(`{"version":1}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte(`{"version":1}` + "\n" + `{"extra":true}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("trailing JSON error = %v, want ErrBadSnapshot", err)
	}
	if restored.Frozen("snapshot-device") {
		t.Fatal("rejected restore changed module state")
	}

	encoded, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	delete(raw, "device_failures")
	delete(raw, "frozen_devices")
	delete(raw, "sessions")
	minimal, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("encode sparse snapshot: %v", err)
	}
	sparse := newPad(t, impl.PadConfig{})
	if err := sparse.Restore(minimal); err != nil {
		t.Fatalf("sparse snapshot restore: %v", err)
	}
	if _, err := sparse.OpenSession("sparse-user", "sparse-device"); err != nil {
		t.Fatalf("open after sparse restore: %v", err)
	}
}

func TestConcurrentMixedSessions(t *testing.T) {
	cfg := defaultPadConfig()
	cfg.MaxFrames = 32
	cfg.MaxDeviceAttempts = 50
	cfg.MaxFusionRuns = 1000
	b := newPad(t, cfg)

	const workers = 96
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			user := fmt.Sprintf("user-%d", i)
			device := fmt.Sprintf("device-%d", i)
			challenge, err := b.OpenSession(user, device)
			if err != nil {
				errs <- err
				return
			}
			for _, frame := range padFrames(challenge, 90, 90, 90, 90) {
				if err := b.SubmitFrame(challenge.SessionID, frame); err != nil {
					errs <- err
					return
				}
			}
			if _, err := b.Evaluate(challenge.SessionID); err != nil {
				errs <- err
				return
			}
			if _, err := b.Match(challenge.SessionID, 90); err != nil {
				errs <- err
				return
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent session failed: %v", err)
	}
	stats := b.Stats()
	if stats.Matched != workers {
		t.Fatalf("matched sessions = %d, want %d", stats.Matched, workers)
	}
}

func TestSamplingNoFalseAccepts(t *testing.T) {
	sequences := 5000
	if os.Getenv("PAD_ACCEPTANCE_50K") == "1" {
		sequences = 50000
	}
	cfg := defaultPadConfig()
	cfg.MaxFrames = 32
	cfg.MaxDeviceAttempts = 2
	cfg.MaxFusionRuns = sequences + 1
	b := newPad(t, cfg)
	rng := rand.New(rand.NewSource(1701))

	falseAccepts := 0
	reuseAccepts := 0
	var maxEvaluate time.Duration
	for i := 0; i < sequences; i++ {
		user := fmt.Sprintf("sample-user-%d", i)
		device := fmt.Sprintf("sample-device-%d", i)
		challenge := padOpen(t, b, user, device)
		if len(challenge.Steps) > 32 {
			t.Fatalf("sequence %d has %d frames", i, len(challenge.Steps))
		}

		quality := 90
		texture, depth, motion := 90, 90, 90
		match := 90
		category := i % 4
		switch category {
		case 0:
			quality = rng.Intn(50)
		case 1:
			texture = rng.Intn(60)
			depth = rng.Intn(60)
			motion = rng.Intn(60)
		case 2:
			match = rng.Intn(60)
		case 3:
			match = 60 + rng.Intn(41)
		}
		padCollect(t, b, challenge, quality, texture, depth, motion)

		started := time.Now()
		session, evaluateErr := b.Evaluate(challenge.SessionID)
		if elapsed := time.Since(started); elapsed > maxEvaluate {
			maxEvaluate = elapsed
		}

		switch category {
		case 0:
			if evaluateErr != nil || session.Quality != quality ||
				!errors.Is(evaluateErr, impl.ErrQualityInsufficient) {
				if evaluateErr == nil {
					falseAccepts++
				}
			}
			if evaluateErr != nil && !errors.Is(evaluateErr, impl.ErrQualityInsufficient) {
				t.Fatalf("sequence %d quality error = %v", i, evaluateErr)
			}
		case 1:
			if evaluateErr == nil {
				falseAccepts++
			} else if !errors.Is(evaluateErr, impl.ErrLivenessRejected) {
				t.Fatalf("sequence %d liveness error = %v", i, evaluateErr)
			}
		case 2, 3:
			if evaluateErr != nil {
				t.Fatalf("sequence %d liveness unexpectedly failed: %v", i, evaluateErr)
			}
			_, matchErr := b.Match(challenge.SessionID, match)
			if category == 2 && matchErr == nil {
				falseAccepts++
			}
			if category == 2 && !errors.Is(matchErr, impl.ErrMatchRejected) {
				t.Fatalf("sequence %d match error = %v", i, matchErr)
			}
			if category == 3 && matchErr != nil {
				t.Fatalf("sequence %d valid match failed: %v", i, matchErr)
			}
			fresh := padOpen(t, b, user, device)
			if _, err := b.Match(fresh.SessionID, 100); err == nil {
				reuseAccepts++
			} else if !errors.Is(err, impl.ErrLivenessRequired) {
				t.Fatalf("sequence %d cross-session reuse error = %v", i, err)
			}
		}
	}

	if falseAccepts != 0 {
		t.Fatalf("false accepts = %d, want 0", falseAccepts)
	}
	if reuseAccepts != 0 {
		t.Fatalf("cross-session liveness reuse = %d, want 0", reuseAccepts)
	}
	if maxEvaluate > 20*time.Millisecond {
		t.Fatalf("max Evaluate duration = %v, want <= 20ms", maxEvaluate)
	}
	t.Logf("sequences=%d false_accepts=0 cross_session_reuse=0 max_evaluate=%v", sequences, maxEvaluate)
}
