package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-17"
)

var padNow = time.Date(2026, 11, 4, 7, 30, 0, 0, time.UTC)

func defaultPadConfig() impl.PadConfig {
	return impl.PadConfig{
		LivenessThreshold: 60,
		MatchThreshold:    60,
		MinQuality:        50,
		MaxFrames:         8,
		MaxFrameGap:       time.Second,
		SessionTTL:        2 * time.Minute,
		MaxDeviceAttempts: 2,
		MaxFusionRuns:     100,
	}
}

func newPad(t *testing.T, cfg impl.PadConfig) *impl.BiometricPadFusion {
	t.Helper()
	b := impl.NewBiometricPadFusion(cfg)
	b.SetNow(padNow)
	return b
}

func padOpen(t *testing.T, b *impl.BiometricPadFusion, user, device string) impl.PadChallenge {
	t.Helper()
	challenge, err := b.OpenSession(user, device)
	if err != nil {
		t.Fatalf("OpenSession(%s, %s) failed: %v", user, device, err)
	}
	return challenge
}

func padFrames(challenge impl.PadChallenge, quality, texture, depth, motion int) []impl.PadFrame {
	frames := make([]impl.PadFrame, 0, len(challenge.Steps))
	for i, step := range challenge.Steps {
		frames = append(frames, impl.PadFrame{
			Step:       step,
			CapturedAt: challenge.IssuedAt.Add(time.Duration(i+1) * 200 * time.Millisecond),
			Texture:    texture,
			Depth:      depth,
			Motion:     motion,
			Quality:    quality,
		})
	}
	return frames
}

func padCollect(t *testing.T, b *impl.BiometricPadFusion, challenge impl.PadChallenge, quality, texture, depth, motion int) {
	t.Helper()
	for _, frame := range padFrames(challenge, quality, texture, depth, motion) {
		if err := b.SubmitFrame(challenge.SessionID, frame); err != nil {
			t.Fatalf("SubmitFrame failed: %v", err)
		}
	}
}

func padLivePassed(t *testing.T, b *impl.BiometricPadFusion, user, device string) impl.PadSession {
	t.Helper()
	challenge := padOpen(t, b, user, device)
	padCollect(t, b, challenge, 90, 90, 90, 90)
	session, err := b.Evaluate(challenge.SessionID)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if session.State != impl.PadLivenessPassed {
		t.Fatalf("session after evaluate = %+v, want liveness passed", session)
	}
	return session
}

func TestOpenSessionValidatesIdentity(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	if _, err := b.OpenSession("", "device-1"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank user error = %v, want ErrInvalidRequest", err)
	}
	if _, err := b.OpenSession("user-1", ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank device error = %v, want ErrInvalidRequest", err)
	}
	challenge := padOpen(t, b, "user-1", "device-1")
	if len(challenge.Steps) != 3 {
		t.Fatalf("challenge steps = %v, want three steps", challenge.Steps)
	}
	if challenge.Nonce == "" {
		t.Fatal("challenge nonce is empty")
	}
	if !challenge.IssuedAt.Equal(padNow) || !challenge.ExpiresAt.Equal(padNow.Add(2*time.Minute)) {
		t.Fatalf("challenge window = %v..%v, want %v..%v", challenge.IssuedAt, challenge.ExpiresAt, padNow, padNow.Add(2*time.Minute))
	}
}

func TestChallengeSequenceIsFreshPerSession(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	first := padOpen(t, b, "user-1", "device-1")
	second := padOpen(t, b, "user-1", "device-1")
	if first.Nonce == second.Nonce {
		t.Fatalf("two sessions reused nonce %q", first.Nonce)
	}
	if first.SessionID == second.SessionID {
		t.Fatalf("two sessions reused id %q", first.SessionID)
	}
	if len(second.Steps) != 3 {
		t.Fatalf("second challenge steps = %v, want three steps", second.Steps)
	}
}

func TestSubmitFrameEnforcesChallengeOrder(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	challenge := padOpen(t, b, "user-1", "device-1")
	outOfOrder := impl.PadFrame{
		Step:       challenge.Steps[2],
		CapturedAt: challenge.IssuedAt.Add(200 * time.Millisecond),
		Texture:    90, Depth: 90, Motion: 90, Quality: 90,
	}
	if err := b.SubmitFrame(challenge.SessionID, outOfOrder); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("out of order frame error = %v, want ErrFrameOrder", err)
	}
	if err := b.SubmitFrame(challenge.SessionID, padFrames(challenge, 90, 90, 90, 90)[0]); err != nil {
		t.Fatalf("first frame failed: %v", err)
	}
	duplicate := padFrames(challenge, 90, 90, 90, 90)[0]
	duplicate.CapturedAt = challenge.IssuedAt.Add(400 * time.Millisecond)
	if err := b.SubmitFrame(challenge.SessionID, duplicate); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("duplicate step error = %v, want ErrFrameOrder", err)
	}
}

func TestSubmitFrameChecksTiming(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	challenge := padOpen(t, b, "user-1", "device-1")
	frames := padFrames(challenge, 90, 90, 90, 90)
	early := frames[0]
	early.CapturedAt = challenge.IssuedAt.Add(-time.Second)
	if err := b.SubmitFrame(challenge.SessionID, early); !errors.Is(err, impl.ErrFrameTiming) {
		t.Fatalf("early frame error = %v, want ErrFrameTiming", err)
	}
	late := frames[0]
	late.CapturedAt = challenge.IssuedAt.Add(5 * time.Second)
	if err := b.SubmitFrame(challenge.SessionID, late); !errors.Is(err, impl.ErrFrameTiming) {
		t.Fatalf("late frame error = %v, want ErrFrameTiming", err)
	}
}

func TestFrameBudgetCapsCollection(t *testing.T) {
	cfg := defaultPadConfig()
	cfg.MaxFrames = 2
	b := newPad(t, cfg)
	challenge := padOpen(t, b, "user-1", "device-1")
	frames := padFrames(challenge, 90, 90, 90, 90)
	if err := b.SubmitFrame(challenge.SessionID, frames[0]); err != nil {
		t.Fatalf("first frame failed: %v", err)
	}
	if err := b.SubmitFrame(challenge.SessionID, frames[1]); err != nil {
		t.Fatalf("second frame failed: %v", err)
	}
	if err := b.SubmitFrame(challenge.SessionID, frames[2]); !errors.Is(err, impl.ErrFrameBudget) {
		t.Fatalf("third frame error = %v, want ErrFrameBudget", err)
	}
}

func TestLowQualityRejectsSession(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	challenge := padOpen(t, b, "user-1", "device-1")
	padCollect(t, b, challenge, 20, 90, 90, 90)
	session, err := b.Evaluate(challenge.SessionID)
	if !errors.Is(err, impl.ErrQualityInsufficient) {
		t.Fatalf("low quality error = %v, want ErrQualityInsufficient", err)
	}
	if session.State != impl.PadRejected || session.Verdict != "quality" {
		t.Fatalf("session = %+v, want rejected for quality", session)
	}
}

func TestLivenessThresholdRejectsSession(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	challenge := padOpen(t, b, "user-1", "device-1")
	padCollect(t, b, challenge, 90, 10, 10, 10)
	session, err := b.Evaluate(challenge.SessionID)
	if !errors.Is(err, impl.ErrLivenessRejected) {
		t.Fatalf("weak liveness error = %v, want ErrLivenessRejected", err)
	}
	if session.State != impl.PadLivenessFailed {
		t.Fatalf("session = %+v, want liveness failed", session)
	}
	if _, err := b.Match(challenge.SessionID, 99); !errors.Is(err, impl.ErrLivenessRequired) {
		t.Fatalf("match after liveness failure error = %v, want ErrLivenessRequired", err)
	}
}

func TestMatchRequiresLivenessConclusion(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	challenge := padOpen(t, b, "user-1", "device-1")
	if _, err := b.Match(challenge.SessionID, 90); !errors.Is(err, impl.ErrLivenessRequired) {
		t.Fatalf("match before frames error = %v, want ErrLivenessRequired", err)
	}
	padCollect(t, b, challenge, 90, 90, 90, 90)
	if _, err := b.Match(challenge.SessionID, 90); !errors.Is(err, impl.ErrLivenessRequired) {
		t.Fatalf("match before evaluate error = %v, want ErrLivenessRequired", err)
	}
}

func TestMatchKeepsBothScoresSeparate(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	session := padLivePassed(t, b, "user-1", "device-1")
	if session.LivenessScore < 60 {
		t.Fatalf("liveness score = %d, want at least 60", session.LivenessScore)
	}
	matched, err := b.Match(session.SessionID, 92)
	if err != nil {
		t.Fatalf("Match failed: %v", err)
	}
	if matched.MatchScore != 92 {
		t.Fatalf("match score = %d, want 92", matched.MatchScore)
	}
	if matched.LivenessScore != session.LivenessScore {
		t.Fatalf("liveness score changed from %d to %d", session.LivenessScore, matched.LivenessScore)
	}
	if matched.State != impl.PadMatched {
		t.Fatalf("state = %v, want matched", matched.State)
	}
	second := padLivePassed(t, b, "user-2", "device-2")
	if _, err := b.Match(second.SessionID, 30); !errors.Is(err, impl.ErrMatchRejected) {
		t.Fatalf("weak template error = %v, want ErrMatchRejected", err)
	}
	if got, _ := b.Session(second.SessionID); got.State != impl.PadRejected {
		t.Fatalf("session after weak template = %+v, want rejected", got)
	}
}

func TestExpiredSessionFailsClosed(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	challenge := padOpen(t, b, "user-1", "device-1")
	padCollect(t, b, challenge, 90, 90, 90, 90)
	b.SetNow(padNow.Add(3 * time.Minute))
	if _, err := b.Evaluate(challenge.SessionID); !errors.Is(err, impl.ErrSessionExpired) {
		t.Fatalf("evaluate after expiry error = %v, want ErrSessionExpired", err)
	}
	fresh := padOpen(t, b, "user-2", "device-2")
	late := padFrames(fresh, 90, 90, 90, 90)[0]
	b.SetNow(padNow.Add(4 * time.Minute))
	if err := b.SubmitFrame(fresh.SessionID, late); !errors.Is(err, impl.ErrSessionExpired) {
		t.Fatalf("submit after expiry error = %v, want ErrSessionExpired", err)
	}
}

func TestConcurrentEvaluateCommitsOnce(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	challenge := padOpen(t, b, "user-1", "device-1")
	padCollect(t, b, challenge, 90, 90, 90, 90)

	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := b.Evaluate(challenge.SessionID)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	success := 0
	committed := 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrAlreadyEvaluated):
			committed++
		default:
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	if success != 1 || committed != workers-1 {
		t.Fatalf("success/committed = %d/%d, want 1/%d", success, committed, workers-1)
	}
}

func TestDeviceFreezesAfterRepeatedFailures(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	for attempt := 0; attempt < 2; attempt++ {
		challenge := padOpen(t, b, "user-1", "device-1")
		padCollect(t, b, challenge, 90, 10, 10, 10)
		if _, err := b.Evaluate(challenge.SessionID); !errors.Is(err, impl.ErrLivenessRejected) {
			t.Fatalf("attempt %d error = %v, want ErrLivenessRejected", attempt, err)
		}
	}
	if !b.Frozen("device-1") {
		t.Fatal("device-1 is not frozen after two failures")
	}
	if _, err := b.OpenSession("user-1", "device-1"); !errors.Is(err, impl.ErrDeviceFrozen) {
		t.Fatalf("open on frozen device error = %v, want ErrDeviceFrozen", err)
	}
	if b.Frozen("device-2") {
		t.Fatal("unrelated device reported frozen")
	}
	if stats := b.Stats(); stats.Frozen != 1 {
		t.Fatalf("frozen count = %d, want 1", stats.Frozen)
	}
}

func TestRetiredSessionCannotReuseLiveness(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	session := padLivePassed(t, b, "user-1", "device-1")
	if err := b.RetireSession(session.SessionID); err != nil {
		t.Fatalf("RetireSession failed: %v", err)
	}
	if _, err := b.Match(session.SessionID, 90); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("match after retire error = %v, want ErrSessionClosed", err)
	}
	next := padOpen(t, b, "user-1", "device-1")
	if _, err := b.Match(next.SessionID, 90); !errors.Is(err, impl.ErrLivenessRequired) {
		t.Fatalf("match on fresh session error = %v, want ErrLivenessRequired", err)
	}
}

func TestSnapshotRestoreKeepsFreezeAndSessionState(t *testing.T) {
	b := newPad(t, defaultPadConfig())
	for attempt := 0; attempt < 2; attempt++ {
		challenge := padOpen(t, b, "user-1", "device-1")
		padCollect(t, b, challenge, 90, 10, 10, 10)
		if _, err := b.Evaluate(challenge.SessionID); err == nil {
			t.Fatalf("attempt %d unexpectedly passed", attempt)
		}
	}
	passed := padLivePassed(t, b, "user-2", "device-2")
	if err := b.RetireSession(passed.SessionID); err != nil {
		t.Fatalf("RetireSession failed: %v", err)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newPad(t, impl.PadConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != b.Config() {
		t.Fatalf("restored config = %+v, want %+v", restored.Config(), b.Config())
	}
	if !restored.Frozen("device-1") {
		t.Fatal("restored module lost the frozen device")
	}
	closed, ok := restored.Session(passed.SessionID)
	if !ok || closed.State != impl.PadClosed {
		t.Fatalf("restored retired session = %+v/%v, want closed", closed, ok)
	}
	if _, err := restored.OpenSession("user-1", "device-1"); !errors.Is(err, impl.ErrDeviceFrozen) {
		t.Fatalf("open after restore error = %v, want ErrDeviceFrozen", err)
	}
	if _, err := restored.OpenSession("user-3", "device-3"); err != nil {
		t.Fatalf("fresh device after restore failed: %v", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if !restored.Frozen("device-1") {
		t.Fatal("rejected restore cleared the frozen device")
	}
}

func TestCalibrationVersionAndFusionBudget(t *testing.T) {
	cfg := defaultPadConfig()
	cfg.MaxFusionRuns = 1
	b := newPad(t, cfg)
	if err := b.SetCalibration("", 1, 1, 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank calibration version error = %v, want ErrInvalidRequest", err)
	}
	if err := b.SetCalibration("v2", 1, -1, 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative weight error = %v, want ErrInvalidRequest", err)
	}
	if err := b.SetCalibration("v2", 2, 1, 1); err != nil {
		t.Fatalf("SetCalibration failed: %v", err)
	}
	first := padLivePassed(t, b, "user-1", "device-1")
	if first.CalibrationVersion != "v2" {
		t.Fatalf("calibration version = %q, want v2", first.CalibrationVersion)
	}
	challenge := padOpen(t, b, "user-2", "device-2")
	padCollect(t, b, challenge, 90, 90, 90, 90)
	if _, err := b.Evaluate(challenge.SessionID); !errors.Is(err, impl.ErrFusionBudget) {
		t.Fatalf("fusion beyond budget error = %v, want ErrFusionBudget", err)
	}
}
