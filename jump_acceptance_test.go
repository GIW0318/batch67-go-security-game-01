package task

import (
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"testing"
)

var acceptanceJumpConfig = JumpConfig{
	GravityPerFrame: 4,
	JumpImpulse:     20,
	AirJumpImpulse:  16,
	BufferFrames:    4,
	CoyoteFrames:    5,
	MaxAirJumps:     1,
	CutPercent:      40,
	RiseCutFrames:   4,
	MaxFallSpeed:    40,
}

func mustAcceptanceSubmit(t *testing.T, b *JumpIntentBuffer, id string, frame int) JumpResult {
	t.Helper()
	result, err := b.SubmitJump(JumpRequest{RequestID: id, Frame: frame})
	if err != nil {
		t.Fatalf("SubmitJump(%q, frame=%d) failed: %v", id, frame, err)
	}
	return result
}

func TestLandingFrameConsumesBufferReceivedTwoFramesEarly(t *testing.T) {
	b := NewJumpIntentBuffer(acceptanceJumpConfig)
	first := mustAcceptanceSubmit(t, b, "opening-jump", 0)
	if !first.Jumped || first.Impulse != 20 {
		t.Fatalf("opening result = %+v, want immediate ground jump", first)
	}
	if err := b.AdvanceTo(7); err != nil {
		t.Fatal(err)
	}
	if b.Altitude() != 28 || b.Velocity() != -8 {
		t.Fatalf("frame 7 motion = altitude %d velocity %d, want 28/-8", b.Altitude(), b.Velocity())
	}

	early := mustAcceptanceSubmit(t, b, "two-frames-before-landing", 7)
	if early.Jumped || !early.Buffered || early.BufferRemaining != 4 {
		t.Fatalf("early request = %+v, want buffered with four frames remaining", early)
	}

	if err := b.AdvanceTo(8); err != nil {
		t.Fatal(err)
	}
	if b.BufferRemaining() != 3 || b.Stats().Jumped != 1 {
		t.Fatalf("frame 8 buffer/jumps = %d/%d, want 3/1", b.BufferRemaining(), b.Stats().Jumped)
	}

	if err := b.AdvanceTo(9); err != nil {
		t.Fatal(err)
	}
	pose := b.Pose()
	if pose.Frame != 9 || pose.State != JumpRising || pose.Grounded {
		t.Fatalf("landing-frame pose = %+v, want frame 9 rising and airborne", pose)
	}
	if pose.Velocity != 20 || pose.BufferRemaining != 0 || pose.CoyoteRemaining != 0 || pose.AirJumpsLeft != 1 {
		t.Fatalf("landing-frame windows/velocity = velocity %d buffer %d coyote %d air-left %d",
			pose.Velocity, pose.BufferRemaining, pose.CoyoteRemaining, pose.AirJumpsLeft)
	}
	stats := b.Stats()
	if stats.Landings != 1 || stats.Jumped != 2 || stats.Buffered != 1 {
		t.Fatalf("stats = %+v, want one landing, two jumps and one buffer", stats)
	}
}

func TestBufferDeadlineUsesConfiguredUpperBound(t *testing.T) {
	cfg := acceptanceJumpConfig
	b := NewJumpIntentBuffer(cfg)
	if err := b.LeaveGround(DepartWalkOff, 10000); err != nil {
		t.Fatal(err)
	}
	if err := b.AdvanceTo(6); err != nil {
		t.Fatal(err)
	}
	if b.CoyoteRemaining() != 0 {
		t.Fatalf("coyote at frame 6 = %d, want expired", b.CoyoteRemaining())
	}
	result := mustAcceptanceSubmit(t, b, "ttl-check", 6)
	if !result.Buffered || result.BufferRemaining != cfg.BufferFrames {
		t.Fatalf("buffer result = %+v, want %d remaining", result, cfg.BufferFrames)
	}
	if err := b.AdvanceTo(9); err != nil {
		t.Fatal(err)
	}
	if b.BufferRemaining() != 1 {
		t.Fatalf("frame 9 buffer remaining = %d, want 1", b.BufferRemaining())
	}
	if err := b.AdvanceTo(10); err != nil {
		t.Fatal(err)
	}
	if b.BufferRemaining() != 0 {
		t.Fatalf("frame 10 buffer remaining = %d, want 0", b.BufferRemaining())
	}
}

func TestAirJumpDoesNotReopenCoyoteAndResetsOnLanding(t *testing.T) {
	b := NewJumpIntentBuffer(jumpConfigForAcceptance())
	if err := b.LeaveGround(DepartWalkOff, 80); err != nil {
		t.Fatal(err)
	}
	if err := b.AdvanceTo(1); err != nil {
		t.Fatal(err)
	}
	coyoteJump := mustAcceptanceSubmit(t, b, "coyote-jump", 1)
	if !coyoteJump.Jumped || coyoteJump.Impulse != 20 || coyoteJump.CoyoteRemaining != 0 {
		t.Fatalf("coyote jump = %+v, want executed ground impulse and closed grace", coyoteJump)
	}
	if err := b.AdvanceTo(2); err != nil {
		t.Fatal(err)
	}
	air, err := b.AirJump(2)
	if err != nil {
		t.Fatalf("AirJump(2) failed: %v", err)
	}
	if air.AirJumpsLeft != 0 || air.Velocity != 16 || b.CoyoteRemaining() != 0 {
		t.Fatalf("air jump=%+v coyote=%d, want left 0 velocity16 coyote closed", air, b.CoyoteRemaining())
	}
	if err := b.AdvanceTo(3); err != nil {
		t.Fatal(err)
	}
	if b.CoyoteRemaining() != 0 {
		t.Fatalf("coyote after air jump frame 3 = %d, want 0 (grace must not reopen)", b.CoyoteRemaining())
	}
	if _, err := b.AirJump(3); !errors.Is(err, ErrAirJumpLimit) {
		t.Fatalf("second air jump error = %v, want ErrAirJumpLimit", err)
	}
	if err := b.AdvanceTo(40); err != nil {
		t.Fatal(err)
	}
	if !b.Grounded() || b.AirJumpsLeft() != 1 || b.CoyoteRemaining() != 0 {
		t.Fatalf("after landing grounded=%v air-left=%d coyote=%d, want true/1/0",
			b.Grounded(), b.AirJumpsLeft(), b.CoyoteRemaining())
	}
	if b.Stats().AirJumps != 1 || b.Stats().Landings != 1 {
		t.Fatalf("stats = %+v, want one air jump and one landing", b.Stats())
	}
}

func jumpConfigForAcceptance() JumpConfig {
	cfg := acceptanceJumpConfig
	cfg.BufferFrames = 6
	return cfg
}

func TestForbiddenStatesDoNotDeferRequests(t *testing.T) {
	for _, mode := range []string{"stunned", "climbing"} {
		t.Run(mode, func(t *testing.T) {
			b := NewJumpIntentBuffer(acceptanceJumpConfig)
			if err := b.SetStunned(mode == "stunned"); err != nil {
				t.Fatal(err)
			}
			if err := b.SetClimbing(mode == "climbing"); err != nil {
				t.Fatal(err)
			}
			before := b.Stats().Jumped
			for i := 0; i < 100; i++ {
				_, err := b.SubmitJump(JumpRequest{RequestID: fmt.Sprintf("%s-request-%d", mode, i), Frame: 0})
				if !errors.Is(err, ErrJumpForbidden) {
					t.Fatalf("request %d error = %v, want ErrJumpForbidden", i, err)
				}
			}
			if b.BufferRemaining() != 0 || b.Stats().Buffered != 0 || b.Stats().Jumped != before {
				t.Fatalf("forbidden burst left buffer=%d buffered=%d jumped=%d, want no queued jump",
					b.BufferRemaining(), b.Stats().Buffered, b.Stats().Jumped)
			}
			if err := b.SetStunned(false); err != nil {
				t.Fatal(err)
			}
			if err := b.SetClimbing(false); err != nil {
				t.Fatal(err)
			}
			if err := b.AdvanceTo(30); err != nil {
				t.Fatal(err)
			}
			if b.Stats().Jumped != before || b.BufferRemaining() != 0 {
				t.Fatalf("after recovery jumped=%d buffer=%d, want no补发", b.Stats().Jumped, b.BufferRemaining())
			}
			recovered := mustAcceptanceSubmit(t, b, "after-recovery", 30)
			if !recovered.Jumped || recovered.Impulse != acceptanceJumpConfig.JumpImpulse {
				t.Fatalf("post-recovery submit = %+v, want normal jump", recovered)
			}
		})
	}
}

type mixedReport struct {
	Requests             int
	ImmediateJumps       int
	Buffered             int
	Rejected             int
	ForbiddenCalls       int
	ForbiddenDeferred    int
	InvalidCalls         int
	RegressionCalls      int
	UnexpectedErrors     int
	OutsideWindowJumps   int
	AirCalls             int
	AirAccepted          int
	AirRejected          int
	AirOverLimit         int
	AirBudgetInvariant   int
	ReleaseCalls         int
	Cuts                 int
	AdvanceErrors        int
	ResultStatMismatch   int
	IllegalBufferedState int
	BufferWindowInvalid  int
}

type mixedOracle struct {
	frame          int
	grounded       bool
	stunned        bool
	climbing       bool
	stunLeft       int
	climbLeft      int
	bufferDeadline int
	coyoteDeadline int
	airUsed        int
	recentIDs      []string
}

func runMixedStress(cfg JumpConfig, total int, seed int64) mixedReport {
	rng := rand.New(rand.NewSource(seed))
	report := mixedReport{}
	var b *JumpIntentBuffer
	oracle := mixedOracle{grounded: true}

	advanceOne := func() {
		beforeJumped := b.Stats().Jumped
		beforeLandings := b.Stats().Landings
		if err := b.AdvanceTo(b.Frame() + 1); err != nil {
			report.AdvanceErrors++
			return
		}
		frame := b.Frame()
		oracle.frame = frame
		jumpDelta := b.Stats().Jumped - beforeJumped
		landingDelta := b.Stats().Landings - beforeLandings
		if landingDelta > 0 {
			oracle.grounded = true
			oracle.airUsed = 0
			oracle.coyoteDeadline = 0
			if jumpDelta > 0 {
				if oracle.bufferDeadline == 0 || oracle.bufferDeadline <= frame {
					report.OutsideWindowJumps++
				}
				oracle.bufferDeadline = 0
				oracle.grounded = false
			} else if oracle.bufferDeadline <= frame {
				oracle.bufferDeadline = 0
			}
		} else if jumpDelta > 0 {
			report.OutsideWindowJumps++
		}
		oracle.grounded = b.Grounded()
		if left := b.AirJumpsLeft(); left < 0 || left > cfg.MaxAirJumps {
			report.AirBudgetInvariant++
		}
	}

	recordAir := func() {
		frame := b.Frame()
		result, err := b.AirJump(frame)
		report.AirCalls++
		if err != nil {
			switch {
			case errors.Is(err, ErrAirJumpLimit):
				report.AirRejected++
			case errors.Is(err, ErrAlreadyGrounded):
			case errors.Is(err, ErrJumpForbidden):
			default:
				report.UnexpectedErrors++
			}
			return
		}
		report.AirAccepted++
		if oracle.airUsed >= cfg.MaxAirJumps {
			report.AirOverLimit++
		}
		oracle.airUsed++
		oracle.grounded = false
		if result.AirJumpsLeft != cfg.MaxAirJumps-oracle.airUsed {
			report.AirBudgetInvariant++
		}
	}

	for i := 0; i < total; i++ {
		if i%250 == 0 {
			b = NewJumpIntentBuffer(cfg)
			oracle = mixedOracle{grounded: true}
		}

		if oracle.stunned {
			oracle.stunLeft--
			if oracle.stunLeft <= 0 {
				_ = b.SetStunned(false)
				oracle.stunned = false
				advanceOne()
				advanceOne()
			}
		} else if oracle.climbing {
			oracle.climbLeft--
			if oracle.climbLeft <= 0 {
				_ = b.SetClimbing(false)
				oracle.climbing = false
				advanceOne()
				advanceOne()
			}
		} else if rng.Intn(100) < 5 {
			if rng.Intn(2) == 0 {
				_ = b.SetStunned(true)
				oracle.stunned = true
				oracle.stunLeft = 3 + rng.Intn(7)
			} else {
				_ = b.SetClimbing(true)
				oracle.climbing = true
				oracle.climbLeft = 3 + rng.Intn(7)
			}
			oracle.bufferDeadline = 0
		}

		switch rng.Intn(12) {
		case 0, 1, 2, 3:
			for step := 0; step < 1+rng.Intn(3); step++ {
				advanceOne()
			}
		case 4:
			if b.Grounded() && !oracle.stunned && !oracle.climbing {
				if err := b.LeaveGround(DepartWalkOff, 80+rng.Intn(1000)); err == nil {
					oracle.grounded = false
					oracle.coyoteDeadline = b.Frame() + cfg.CoyoteFrames
				}
			}
			advanceOne()
		case 5:
			if !b.Grounded() && !oracle.stunned && !oracle.climbing {
				recordAir()
			}
		case 6:
			report.ReleaseCalls++
			if cut, err := b.ReleaseJump(b.Frame()); err == nil && cut {
				report.Cuts++
			} else if err != nil {
				report.UnexpectedErrors++
			}
		case 7:
			for step := 0; step < 4; step++ {
				advanceOne()
			}
		}

		frame := b.Frame()
		req := JumpRequest{RequestID: fmt.Sprintf("request-%d", i), Frame: frame}
		kind := rng.Intn(100)
		if oracle.stunned || oracle.climbing {
			kind = 0
		}
		switch {
		case kind < 58:
			req.RequestID = fmt.Sprintf("valid-%d-%d", i, rng.Intn(1_000_000))
			oracle.recentIDs = append(oracle.recentIDs, req.RequestID)
			if len(oracle.recentIDs) > 64 {
				oracle.recentIDs = oracle.recentIDs[len(oracle.recentIDs)-64:]
			}
		case kind < 68 && len(oracle.recentIDs) > 0:
			req.RequestID = oracle.recentIDs[rng.Intn(len(oracle.recentIDs))]
		case kind < 76:
			req.RequestID = "   "
		case kind < 84:
			req.RequestID = fmt.Sprintf("negative-%d", i)
			req.Frame = -1
		case kind < 92:
			req.RequestID = fmt.Sprintf("stale-%d", i)
			if frame > 0 {
				req.Frame = frame - 1
			} else {
				req.Frame = -1
			}
		default:
			req.RequestID = fmt.Sprintf("blank-%d", i)
			req.RequestID = ""
		}

		beforeStats := b.Stats()
		result, err := b.SubmitJump(req)
		afterStats := b.Stats()
		report.Requests++
		jumpDelta := afterStats.Jumped - beforeStats.Jumped
		if err != nil {
			report.Rejected++
			switch {
			case errors.Is(err, ErrJumpForbidden):
				report.ForbiddenCalls++
				if result.Jumped || jumpDelta != 0 {
					report.ForbiddenDeferred++
				}
			case errors.Is(err, ErrInvalidRequest):
				report.InvalidCalls++
			case errors.Is(err, ErrFrameRegression):
				report.RegressionCalls++
			default:
				report.UnexpectedErrors++
			}
			if jumpDelta != 0 {
				report.OutsideWindowJumps++
			}
			continue
		}
		if jumpDelta != boolToInt(result.Jumped) {
			report.ResultStatMismatch++
		}
		if result.Jumped {
			report.ImmediateJumps++
			legal := !oracle.stunned && !oracle.climbing &&
				(oracle.grounded || oracle.coyoteDeadline > req.Frame)
			if !legal {
				report.OutsideWindowJumps++
			}
			oracle.grounded = false
			oracle.bufferDeadline = 0
			oracle.coyoteDeadline = 0
			oracle.airUsed = 0
		} else if result.Buffered {
			report.Buffered++
			if oracle.stunned || oracle.climbing || oracle.grounded {
				report.IllegalBufferedState++
			}
			deadline := req.Frame + cfg.BufferFrames
			if cfg.BufferFrames <= 0 || deadline < req.Frame || result.BufferRemaining != cfg.BufferFrames {
				report.BufferWindowInvalid++
			}
			oracle.bufferDeadline = deadline
		} else {
			report.UnexpectedErrors++
		}

		if rng.Intn(100) < 8 && !oracle.stunned && !oracle.climbing && !b.Grounded() {
			recordAir()
		}
		if rng.Intn(100) < 12 {
			report.ReleaseCalls++
			if cut, releaseErr := b.ReleaseJump(b.Frame()); releaseErr == nil && cut {
				report.Cuts++
			} else if releaseErr != nil {
				report.UnexpectedErrors++
			}
		}
	}
	return report
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func TestMixedRequestAcceptanceTenThousand(t *testing.T) {
	report := runMixedStress(acceptanceJumpConfig, 10_000, 7432701)
	t.Logf("10k mixed report: %+v", report)
	if report.Requests != 10_000 {
		t.Fatalf("request count = %d, want 10000", report.Requests)
	}
	if report.OutsideWindowJumps != 0 {
		t.Fatalf("outside-window/illegal jumps = %d", report.OutsideWindowJumps)
	}
	if report.ForbiddenDeferred != 0 {
		t.Fatalf("stun/climb requests deferred or executed = %d", report.ForbiddenDeferred)
	}
	if report.AirOverLimit != 0 || report.AirBudgetInvariant != 0 {
		t.Fatalf("air limit violations over=%d invariant=%d", report.AirOverLimit, report.AirBudgetInvariant)
	}
	if report.UnexpectedErrors != 0 || report.AdvanceErrors != 0 || report.ResultStatMismatch != 0 ||
		report.IllegalBufferedState != 0 || report.BufferWindowInvalid != 0 {
		t.Fatalf("stress integrity failures: %+v", report)
	}
	if report.ForbiddenCalls == 0 || report.InvalidCalls == 0 || report.RegressionCalls == 0 || report.AirAccepted == 0 {
		t.Fatalf("workload did not exercise required paths: %+v", report)
	}
}

func TestMixedRequestAcceptanceRepeatedSeeds(t *testing.T) {
	for seed := int64(1); seed <= 20; seed++ {
		report := runMixedStress(acceptanceJumpConfig, 1_000, seed*997)
		if report.OutsideWindowJumps != 0 || report.ForbiddenDeferred != 0 || report.AirOverLimit != 0 ||
			report.AirBudgetInvariant != 0 || report.UnexpectedErrors != 0 || report.AdvanceErrors != 0 {
			t.Fatalf("seed %d report violations: %+v", seed, report)
		}
	}
}

func TestConcurrentBufferStability(t *testing.T) {
	const workers = 24
	const iterations = 200
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			b := NewJumpIntentBuffer(acceptanceJumpConfig)
			for i := 0; i < iterations; i++ {
				frame := i
				if err := b.AdvanceTo(frame); err != nil {
					t.Errorf("worker %d advance %d: %v", worker, frame, err)
					return
				}
				_, _ = b.SubmitJump(JumpRequest{RequestID: fmt.Sprintf("w%d-r%d", worker, i), Frame: frame})
				_, _ = b.AirJump(frame)
				_, _ = b.ReleaseJump(frame)
				_ = b.Pose()
				_ = b.Stats()
				if _, err := b.Snapshot(); err != nil {
					t.Errorf("worker %d snapshot: %v", worker, err)
					return
				}
			}
		}(worker)
	}

	shared := NewJumpIntentBuffer(acceptanceJumpConfig)
	var sharedWG sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		sharedWG.Add(1)
		go func(worker int) {
			defer sharedWG.Done()
			for i := 0; i < 500; i++ {
				_ = shared.Pose()
				_ = shared.BufferRemaining()
				_ = shared.CoyoteRemaining()
				_ = shared.AirJumpsLeft()
				_ = shared.Stats()
				if i%25 == 0 {
					if _, err := shared.Snapshot(); err != nil {
						t.Errorf("shared snapshot: %v", err)
					}
				}
			}
		}(worker)
	}
	sharedWG.Add(1)
	go func() {
		defer sharedWG.Done()
		for i := 0; i < 2000; i++ {
			_, _ = shared.SubmitJump(JumpRequest{RequestID: fmt.Sprintf("shared-%d", i), Frame: 0})
		}
	}()
	sharedWG.Wait()
	wg.Wait()
}

func TestBoundaryInputsDuplicatesAndExtremeConfig(t *testing.T) {
	b := NewJumpIntentBuffer(acceptanceJumpConfig)
	for i := 0; i < 50; i++ {
		result, err := b.SubmitJump(JumpRequest{RequestID: "duplicate-id", Frame: 0})
		if err != nil {
			t.Fatalf("duplicate submission %d failed: %v", i, err)
		}
		if i == 0 {
			if !result.Jumped || result.Buffered {
				t.Fatalf("first duplicate result = %+v, want immediate jump", result)
			}
		} else if !result.Buffered || result.BufferRemaining != acceptanceJumpConfig.BufferFrames {
			t.Fatalf("duplicate %d result = %+v, want refreshed buffer", i, result)
		}
	}
	if b.BufferRemaining() != acceptanceJumpConfig.BufferFrames || b.Stats().Buffered != 49 {
		t.Fatalf("duplicate state buffer=%d buffered=%d, want 4/49", b.BufferRemaining(), b.Stats().Buffered)
	}
	if _, err := b.SubmitJump(JumpRequest{RequestID: "negative", Frame: -1}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("negative frame after duplicates error = %v, want ErrInvalidRequest", err)
	}
	if err := b.AdvanceTo(2); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitJump(JumpRequest{RequestID: "stale", Frame: 1}); !errors.Is(err, ErrFrameRegression) {
		t.Fatalf("stale frame error = %v, want ErrFrameRegression", err)
	}

	extreme := JumpConfig{
		GravityPerFrame: 1,
		JumpImpulse:     1 << 30,
		AirJumpImpulse:  1 << 30,
		BufferFrames:    1 << 62,
		CoyoteFrames:    1 << 62,
		MaxAirJumps:     1 << 30,
		CutPercent:      100,
		RiseCutFrames:   4,
		MaxFallSpeed:    1 << 30,
	}
	extremeBuffer := NewJumpIntentBuffer(extreme)
	if err := extremeBuffer.AdvanceTo(1); err != nil {
		t.Fatal(err)
	}
	jump, err := extremeBuffer.SubmitJump(JumpRequest{RequestID: "extreme-ground", Frame: 1})
	if err != nil || !jump.Jumped || extremeBuffer.Velocity() != extreme.JumpImpulse {
		t.Fatalf("extreme ground jump jump=%+v err=%v velocity=%d", jump, err, extremeBuffer.Velocity())
	}
	air, err := extremeBuffer.AirJump(1)
	if err != nil || air.Velocity != extreme.AirJumpImpulse || air.AirJumpsLeft != extreme.MaxAirJumps-1 {
		t.Fatalf("extreme air jump=%+v err=%v", air, err)
	}
	cut, err := extremeBuffer.ReleaseJump(1)
	if err != nil || !cut || extremeBuffer.Velocity() != extreme.AirJumpImpulse {
		t.Fatalf("extreme cut cut=%v err=%v velocity=%d", cut, err, extremeBuffer.Velocity())
	}
	data, err := extremeBuffer.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("extreme snapshot data=%d err=%v", len(data), err)
	}
	restored := NewJumpIntentBuffer(extreme)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("extreme restore failed: %v", err)
	}
	if restored.Frame() != 1 || restored.Velocity() != extreme.AirJumpImpulse || restored.AirJumpsLeft() != extreme.MaxAirJumps-1 {
		t.Fatalf("restored extreme pose frame=%d velocity=%d air-left=%d",
			restored.Frame(), restored.Velocity(), restored.AirJumpsLeft())
	}
	if err := restored.Restore([]byte(`{"magic":"wrong","version":1}`)); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("wrong magic restore error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if restored.Velocity() != extreme.AirJumpImpulse || restored.Frame() != 1 {
		t.Fatalf("bad restore mutated extreme state to frame=%d velocity=%d", restored.Frame(), restored.Velocity())
	}
}

type replayFingerprint struct {
	GroundJump JumpResult
	Buffer     JumpResult
	Air        AirJumpResult
	Cut        bool
	Pose       Pose
	Snapshot   string
}

func runReplayScript(t *testing.T) replayFingerprint {
	t.Helper()
	b := NewJumpIntentBuffer(jumpConfigForAcceptance())
	ground, err := b.SubmitJump(JumpRequest{RequestID: "recording-ground", Frame: 0})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.AdvanceTo(2); err != nil {
		t.Fatal(err)
	}
	buffered, err := b.SubmitJump(JumpRequest{RequestID: "recording-buffer", Frame: 2})
	if err != nil {
		t.Fatal(err)
	}
	air, err := b.AirJump(2)
	if err != nil {
		t.Fatal(err)
	}
	cut, err := b.ReleaseJump(2)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.AdvanceTo(9); err != nil {
		t.Fatal(err)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return replayFingerprint{
		GroundJump: ground,
		Buffer:     buffered,
		Air:        air,
		Cut:        cut,
		Pose:       b.Pose(),
		Snapshot:   string(data),
	}
}

func TestSameRecordingReplayIsDeterministic(t *testing.T) {
	first := fmt.Sprintf("%+v", runReplayScript(t))
	for replay := 0; replay < 100; replay++ {
		if got := fmt.Sprintf("%+v", runReplayScript(t)); got != first {
			t.Fatalf("replay %d changed fingerprint\nfirst=%s\nnext=%s", replay, first, got)
		}
	}
}

func BenchmarkMixedRequestAcceptanceTenThousand(b *testing.B) {
	for iteration := 0; iteration < b.N; iteration++ {
		report := runMixedStress(acceptanceJumpConfig, 10_000, int64(iteration+10_000))
		if report.OutsideWindowJumps != 0 || report.ForbiddenDeferred != 0 || report.AirOverLimit != 0 ||
			report.AirBudgetInvariant != 0 || report.UnexpectedErrors != 0 || report.AdvanceErrors != 0 {
			b.Fatalf("benchmark stress violations: %+v", report)
		}
	}
}
