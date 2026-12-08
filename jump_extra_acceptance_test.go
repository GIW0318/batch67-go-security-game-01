package task

import (
	"errors"
	"testing"
)

func TestMixedRequestAcceptancePublicSixFrameWindow(t *testing.T) {
	cfg := jumpConfigForAcceptance()
	if cfg.BufferFrames != 6 {
		t.Fatalf("public compatibility buffer = %d, want 6", cfg.BufferFrames)
	}

	report := runMixedStress(cfg, 10_000, 7432702)
	t.Logf("public six-frame 10k report: %+v", report)
	if report.OutsideWindowJumps != 0 || report.ForbiddenDeferred != 0 ||
		report.AirOverLimit != 0 || report.AirBudgetInvariant != 0 ||
		report.UnexpectedErrors != 0 || report.AdvanceErrors != 0 ||
		report.ResultStatMismatch != 0 || report.IllegalBufferedState != 0 ||
		report.BufferWindowInvalid != 0 {
		t.Fatalf("public six-frame stress violations: %+v", report)
	}
	if report.ForbiddenCalls == 0 || report.InvalidCalls == 0 ||
		report.RegressionCalls == 0 || report.AirAccepted == 0 {
		t.Fatalf("public six-frame workload missed required paths: %+v", report)
	}
}

func TestMultipleAirJumpsUseBudgetAndResetOnLanding(t *testing.T) {
	cfg := acceptanceJumpConfig
	cfg.MaxAirJumps = 2
	buffer := NewJumpIntentBuffer(cfg)

	ground, err := buffer.SubmitJump(JumpRequest{RequestID: "ground", Frame: 0})
	if err != nil || !ground.Jumped || ground.Impulse != cfg.JumpImpulse {
		t.Fatalf("ground jump = %+v, err=%v", ground, err)
	}
	if err := buffer.AdvanceTo(1); err != nil {
		t.Fatal(err)
	}

	firstAir, err := buffer.AirJump(1)
	if err != nil || firstAir.AirJumpsLeft != 1 || firstAir.Velocity != cfg.AirJumpImpulse {
		t.Fatalf("first air jump = %+v, err=%v", firstAir, err)
	}
	if err := buffer.AdvanceTo(2); err != nil {
		t.Fatal(err)
	}
	secondAir, err := buffer.AirJump(2)
	if err != nil || secondAir.AirJumpsLeft != 0 || secondAir.Velocity != cfg.AirJumpImpulse {
		t.Fatalf("second air jump = %+v, err=%v", secondAir, err)
	}
	if _, err := buffer.AirJump(2); !errors.Is(err, ErrAirJumpLimit) {
		t.Fatalf("third air jump error = %v, want ErrAirJumpLimit", err)
	}
	if buffer.CoyoteRemaining() != 0 {
		t.Fatalf("air jumps reopened coyote: remaining=%d", buffer.CoyoteRemaining())
	}

	if err := buffer.AdvanceTo(60); err != nil {
		t.Fatal(err)
	}
	pose := buffer.Pose()
	if !pose.Grounded || pose.AirJumpsLeft != 2 || pose.CoyoteRemaining != 0 {
		t.Fatalf("after landing pose = %+v, want grounded with two air jumps and closed coyote", pose)
	}
	stats := buffer.Stats()
	if stats.AirJumps != 2 || stats.Landings != 1 {
		t.Fatalf("stats = %+v, want two air jumps and one landing", stats)
	}
}

func TestStrictFourFrameBufferConsumedAtZeroDelay(t *testing.T) {
	cfg := acceptanceJumpConfig
	if cfg.BufferFrames > 4 {
		t.Fatalf("strict acceptance buffer = %d, want at most 4", cfg.BufferFrames)
	}
	buffer := NewJumpIntentBuffer(cfg)
	if _, err := buffer.SubmitJump(JumpRequest{RequestID: "opening", Frame: 0}); err != nil {
		t.Fatal(err)
	}
	if err := buffer.AdvanceTo(7); err != nil {
		t.Fatal(err)
	}
	request, err := buffer.SubmitJump(JumpRequest{RequestID: "two-frames-early", Frame: 7})
	if err != nil || !request.Buffered || request.BufferRemaining > 4 {
		t.Fatalf("early request = %+v, err=%v; want buffered with <=4 remaining", request, err)
	}

	landingFrame := 9
	if err := buffer.AdvanceTo(landingFrame); err != nil {
		t.Fatal(err)
	}
	pose := buffer.Pose()
	if pose.Frame != landingFrame || pose.State != JumpRising || pose.Grounded ||
		pose.Velocity != cfg.JumpImpulse || pose.BufferRemaining != 0 {
		t.Fatalf("landing consumption pose = %+v, want immediate rising jump with empty buffer", pose)
	}
	if buffer.Stats().Jumped != 2 || buffer.Stats().Landings != 1 {
		t.Fatalf("stats = %+v, want two jumps and one landing", buffer.Stats())
	}
}
