package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-01"
)

var jumpCfg = impl.JumpConfig{
	GravityPerFrame: 4,
	JumpImpulse:     20,
	AirJumpImpulse:  16,
	BufferFrames:    6,
	CoyoteFrames:    5,
	MaxAirJumps:     1,
	CutPercent:      40,
	RiseCutFrames:   4,
	MaxFallSpeed:    40,
}

func newJumpBuffer(cfg impl.JumpConfig) *impl.JumpIntentBuffer {
	return impl.NewJumpIntentBuffer(cfg)
}

func mustAdvanceJump(t *testing.T, b *impl.JumpIntentBuffer, frame int) {
	t.Helper()
	if err := b.AdvanceTo(frame); err != nil {
		t.Fatalf("AdvanceTo(%d) failed: %v", frame, err)
	}
}

func mustSubmitJump(t *testing.T, b *impl.JumpIntentBuffer, requestID string, frame int) impl.JumpResult {
	t.Helper()
	result, err := b.SubmitJump(impl.JumpRequest{RequestID: requestID, Frame: frame})
	if err != nil {
		t.Fatalf("SubmitJump(%q, %d) failed: %v", requestID, frame, err)
	}
	return result
}

func TestNewBufferInitialPose(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	if got := b.Config(); got.BufferFrames != 6 || got.CoyoteFrames != 5 || got.MaxAirJumps != 1 {
		t.Fatalf("Config() = %+v, want the configured window bounds", got)
	}
	if b.Frame() != 0 || b.State() != impl.JumpGrounded || b.Altitude() != 0 || b.Velocity() != 0 {
		t.Fatalf("initial frame/state/altitude/velocity = %d/%v/%d/%d, want 0/grounded/0/0",
			b.Frame(), b.State(), b.Altitude(), b.Velocity())
	}
	if !b.Grounded() || b.BufferRemaining() != 0 || b.CoyoteRemaining() != 0 || b.AirJumpsLeft() != 1 {
		t.Fatalf("initial grounded/buffer/coyote/air jumps = %v/%d/%d/%d, want true/0/0/1",
			b.Grounded(), b.BufferRemaining(), b.CoyoteRemaining(), b.AirJumpsLeft())
	}
	if err := b.AdvanceTo(0); err != nil {
		t.Fatalf("AdvanceTo(0) on a fresh buffer failed: %v", err)
	}
}

func TestGroundJumpUsesImpulseImmediately(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	result := mustSubmitJump(t, b, "jump-1", 0)
	if !result.Jumped || result.Buffered || result.Impulse != 20 {
		t.Fatalf("result = %+v, want an immediate jump with impulse 20", result)
	}
	if result.BufferRemaining != 0 || result.CoyoteRemaining != 0 || result.AirJumpsLeft != 1 {
		t.Fatalf("result windows = %+v, want empty buffer, empty grace and one air jump", result)
	}
	if b.Grounded() || b.State() != impl.JumpRising || b.Velocity() != 20 || b.Altitude() != 0 {
		t.Fatalf("state after jump = %v grounded=%v velocity=%d altitude=%d, want rising/off ground/20/0",
			b.State(), b.Grounded(), b.Velocity(), b.Altitude())
	}
	if b.Stats().Jumped != 1 || b.Stats().Buffered != 0 {
		t.Fatalf("stats = %+v, want one jump and no buffered request", b.Stats())
	}
}

func TestAdvanceAppliesGravityAndFalling(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustSubmitJump(t, b, "jump-1", 0)
	mustAdvanceJump(t, b, 5)
	if b.Altitude() != 40 || b.Velocity() != 0 || b.State() != impl.JumpFalling || b.Grounded() {
		t.Fatalf("frame 5 altitude/velocity/state = %d/%d/%v, want 40/0/falling",
			b.Altitude(), b.Velocity(), b.State())
	}
	mustAdvanceJump(t, b, 8)
	if b.Altitude() != 16 || b.Velocity() != -12 || b.Grounded() {
		t.Fatalf("frame 8 altitude/velocity/grounded = %d/%d/%v, want 16/-12/false",
			b.Altitude(), b.Velocity(), b.Grounded())
	}
}

func TestAirborneJumpRequestIsBuffered(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustSubmitJump(t, b, "jump-1", 0)
	mustAdvanceJump(t, b, 2)
	result := mustSubmitJump(t, b, "jump-2", 2)
	if result.Jumped || !result.Buffered || result.BufferRemaining != 6 {
		t.Fatalf("airborne result = %+v, want a buffered request with six frames left", result)
	}
	if b.Grounded() || b.Velocity() != 12 {
		t.Fatalf("airborne state = grounded %v velocity %d, want false/12", b.Grounded(), b.Velocity())
	}
	if b.Stats().Buffered != 1 || b.Stats().Jumped != 1 {
		t.Fatalf("stats = %+v, want one buffered and one executed jump", b.Stats())
	}
}

func TestBufferedJumpFiresOnLandingFrame(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustSubmitJump(t, b, "jump-1", 0)
	mustAdvanceJump(t, b, 8)
	if b.Altitude() != 16 || b.Velocity() != -12 {
		t.Fatalf("frame 8 altitude/velocity = %d/%d, want 16/-12", b.Altitude(), b.Velocity())
	}
	result := mustSubmitJump(t, b, "jump-2", 8)
	if result.Jumped {
		t.Fatalf("request at frame 8 jumped immediately, want it buffered until landing")
	}
	mustAdvanceJump(t, b, 9)
	if b.Grounded() || b.Velocity() != 20 || b.BufferRemaining() != 0 {
		t.Fatalf("landing frame grounded/velocity/buffer = %v/%d/%d, want false/20/0",
			b.Grounded(), b.Velocity(), b.BufferRemaining())
	}
	if b.Stats().Landings != 1 || b.Stats().Jumped != 2 {
		t.Fatalf("stats = %+v, want one landing and two executed jumps", b.Stats())
	}
}

func TestCoyoteWindowAllowsLedgeJump(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	if err := b.LeaveGround(impl.DepartWalkOff, 80); err != nil {
		t.Fatalf("LeaveGround failed: %v", err)
	}
	if b.Grounded() || b.CoyoteRemaining() != 5 {
		t.Fatalf("after walking off grounded/coyote = %v/%d, want false/5", b.Grounded(), b.CoyoteRemaining())
	}
	mustAdvanceJump(t, b, 3)
	if b.CoyoteRemaining() != 2 || b.Altitude() != 56 || b.Velocity() != -12 {
		t.Fatalf("frame 3 coyote/altitude/velocity = %d/%d/%d, want 2/56/-12",
			b.CoyoteRemaining(), b.Altitude(), b.Velocity())
	}
	result := mustSubmitJump(t, b, "jump-1", 3)
	if !result.Jumped || result.CoyoteRemaining != 0 || result.BufferRemaining != 0 {
		t.Fatalf("ledge jump result = %+v, want an executed jump with closed windows", result)
	}
	if b.Grounded() || b.Velocity() != 20 || b.Altitude() != 56 {
		t.Fatalf("after ledge jump grounded/velocity/altitude = %v/%d/%d, want false/20/56",
			b.Grounded(), b.Velocity(), b.Altitude())
	}
}

func TestCoyoteExpiryOnlyBuffersRequest(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	if err := b.LeaveGround(impl.DepartWalkOff, 80); err != nil {
		t.Fatalf("LeaveGround failed: %v", err)
	}
	mustAdvanceJump(t, b, 5)
	if b.CoyoteRemaining() != 0 || b.Altitude() != 20 || b.Velocity() != -20 {
		t.Fatalf("frame 5 coyote/altitude/velocity = %d/%d/%d, want 0/20/-20",
			b.CoyoteRemaining(), b.Altitude(), b.Velocity())
	}
	result := mustSubmitJump(t, b, "jump-1", 5)
	if result.Jumped || !result.Buffered || result.BufferRemaining != 6 {
		t.Fatalf("expired grace result = %+v, want only a buffered request", result)
	}
	if b.Grounded() {
		t.Fatal("request after the grace window landed the character")
	}
}

func TestReleaseJumpCutsRiseOnlyOnce(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustSubmitJump(t, b, "jump-1", 0)
	mustAdvanceJump(t, b, 1)
	cut, err := b.ReleaseJump(1)
	if err != nil || !cut {
		t.Fatalf("ReleaseJump(1) = %v/%v, want a cut", cut, err)
	}
	if b.Velocity() != 6 {
		t.Fatalf("velocity after cut = %d, want 6", b.Velocity())
	}
	mustAdvanceJump(t, b, 2)
	cut, err = b.ReleaseJump(2)
	if err != nil {
		t.Fatalf("second ReleaseJump failed: %v", err)
	}
	if cut {
		t.Fatal("second ReleaseJump cut the rise again")
	}
	if b.Velocity() != 2 {
		t.Fatalf("velocity after ignored second cut = %d, want 2", b.Velocity())
	}
	if b.Stats().Cuts != 1 {
		t.Fatalf("cuts = %d, want 1", b.Stats().Cuts)
	}
}

func TestReleaseJumpOutsideRiseWindowIgnored(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustSubmitJump(t, b, "jump-1", 0)
	mustAdvanceJump(t, b, 5)
	cut, err := b.ReleaseJump(5)
	if err != nil {
		t.Fatalf("ReleaseJump(5) failed: %v", err)
	}
	if cut || b.Velocity() != 0 {
		t.Fatalf("ReleaseJump(5) = %v with velocity %d, want false/0", cut, b.Velocity())
	}
}

func TestAirJumpCountsAndResetsOnLanding(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustSubmitJump(t, b, "jump-1", 0)
	mustAdvanceJump(t, b, 2)
	air, err := b.AirJump(2)
	if err != nil {
		t.Fatalf("AirJump(2) failed: %v", err)
	}
	if air.AirJumpsLeft != 0 || air.Velocity != 16 {
		t.Fatalf("air jump = %+v, want no air jumps left and velocity 16", air)
	}
	mustAdvanceJump(t, b, 3)
	if _, err := b.AirJump(3); !errors.Is(err, impl.ErrAirJumpLimit) {
		t.Fatalf("second air jump error = %v, want ErrAirJumpLimit", err)
	}
	mustAdvanceJump(t, b, 40)
	if !b.Grounded() || b.AirJumpsLeft() != 1 || b.Stats().AirJumps != 1 {
		t.Fatalf("landed grounded/air jumps/counter = %v/%d/%d, want true/1/1",
			b.Grounded(), b.AirJumpsLeft(), b.Stats().AirJumps)
	}
}

func TestLeaveGroundRejectsAirborneEntity(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustSubmitJump(t, b, "jump-1", 0)
	if err := b.LeaveGround(impl.DepartWalkOff, 10); !errors.Is(err, impl.ErrAlreadyAirborne) {
		t.Fatalf("LeaveGround while airborne error = %v, want ErrAlreadyAirborne", err)
	}
	if err := b.LeaveGround(impl.DepartKnockback, 10); !errors.Is(err, impl.ErrAlreadyAirborne) {
		t.Fatalf("knockback leave error = %v, want ErrAlreadyAirborne", err)
	}
}

func TestFrameRegressionRejected(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustAdvanceJump(t, b, 10)
	if err := b.AdvanceTo(9); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("backward advance error = %v, want ErrFrameRegression", err)
	}
	if b.Frame() != 10 {
		t.Fatalf("frame = %d, want 10 after rejected advance", b.Frame())
	}
	if _, err := b.SubmitJump(impl.JumpRequest{RequestID: "stale", Frame: 4}); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("stale request frame error = %v, want ErrFrameRegression", err)
	}
}

func TestInvalidJumpRequestsRejected(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	if _, err := b.SubmitJump(impl.JumpRequest{RequestID: " ", Frame: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank request error = %v, want ErrInvalidRequest", err)
	}
	if _, err := b.SubmitJump(impl.JumpRequest{RequestID: "jump-1", Frame: -1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative frame error = %v, want ErrInvalidRequest", err)
	}
	if _, err := b.AirJump(-1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative air jump frame error = %v, want ErrInvalidRequest", err)
	}
	if _, err := b.ReleaseJump(-2); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative release frame error = %v, want ErrInvalidRequest", err)
	}
}

func TestSnapshotRestoreKeepsBufferRemaining(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustSubmitJump(t, b, "jump-1", 0)
	mustAdvanceJump(t, b, 2)
	mustSubmitJump(t, b, "jump-2", 2)
	data, err := b.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newJumpBuffer(jumpCfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Frame() != 2 || restored.BufferRemaining() != 6 {
		t.Fatalf("restored frame/buffer = %d/%d, want 2/6", restored.Frame(), restored.BufferRemaining())
	}
	if restored.Altitude() != 28 || restored.Velocity() != 12 || restored.Grounded() {
		t.Fatalf("restored altitude/velocity/grounded = %d/%d/%v, want 28/12/false",
			restored.Altitude(), restored.Velocity(), restored.Grounded())
	}
	mustAdvanceJump(t, restored, 3)
	if restored.BufferRemaining() != 5 {
		t.Fatalf("buffer after restore and one frame = %d, want 5", restored.BufferRemaining())
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	b := newJumpBuffer(jumpCfg)
	mustSubmitJump(t, b, "jump-1", 0)
	if err := b.Restore([]byte("not-a-jump-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := b.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if b.Velocity() != 20 || b.Frame() != 0 || !b.Grounded() {
		t.Fatalf("state after bad restore velocity/frame/grounded = %d/%d/%v, want 20/0/false",
			b.Velocity(), b.Frame(), b.Grounded())
	}
}
