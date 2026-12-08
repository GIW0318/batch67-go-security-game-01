package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	impl "gsb/batch67-go-game-dev-01"
)

type traceEvent struct {
	Seq      int                 `json:"seq"`
	Scenario string              `json:"scenario"`
	Stage    string              `json:"stage"`
	Frame    int                 `json:"frame"`
	Message  string              `json:"message,omitempty"`
	Jump     *impl.JumpResult    `json:"jump,omitempty"`
	Air      *impl.AirJumpResult `json:"air,omitempty"`
	Pose     *impl.Pose          `json:"pose,omitempty"`
	Error    string              `json:"error,omitempty"`
}

type recorder struct {
	encoder *json.Encoder
	closer  io.Closer
	seq     int
}

func newRecorder(path string) (*recorder, error) {
	var writer io.Writer = os.Stdout
	var closer io.Closer
	if path != "" {
		file, err := os.Create(path)
		if err != nil {
			return nil, err
		}
		writer = file
		closer = file
	}
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	return &recorder{encoder: encoder, closer: closer}, nil
}

func (r *recorder) close() error {
	if r.closer != nil {
		return r.closer.Close()
	}
	return nil
}

func (r *recorder) event(scenario, stage, message string, b *impl.JumpIntentBuffer, jump *impl.JumpResult, air *impl.AirJumpResult, err error) {
	r.seq++
	event := traceEvent{
		Seq:      r.seq,
		Scenario: scenario,
		Stage:    stage,
		Message:  message,
		Jump:     jump,
		Air:      air,
	}
	if b != nil {
		event.Frame = b.Frame()
		pose := b.Pose()
		event.Pose = &pose
	}
	if err != nil {
		event.Error = err.Error()
	}
	if encodeErr := r.encoder.Encode(event); encodeErr != nil {
		fmt.Fprintf(os.Stderr, "trace encode failed: %v\n", encodeErr)
		os.Exit(2)
	}
}

func strictConfig() impl.JumpConfig {
	return impl.JumpConfig{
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
}

func publicConfig() impl.JumpConfig {
	cfg := strictConfig()
	cfg.BufferFrames = 6
	return cfg
}

func fail(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

func runLandingTrace(r *recorder) error {
	const scenario = "landing-two-frame-buffer"
	cfg := strictConfig()
	b := impl.NewJumpIntentBuffer(cfg)
	r.event(scenario, "init", "fresh grounded buffer", b, nil, nil, nil)
	opening, err := b.SubmitJump(impl.JumpRequest{RequestID: "opening", Frame: 0})
	if err != nil {
		return err
	}
	r.event(scenario, "submit-frame-0", "opening ground jump", b, &opening, nil, err)
	if err := b.AdvanceTo(7); err != nil {
		return err
	}
	r.event(scenario, "advance-frame-7", "two frames before landing", b, nil, nil, nil)
	early, err := b.SubmitJump(impl.JumpRequest{RequestID: "early", Frame: 7})
	if err != nil {
		return err
	}
	r.event(scenario, "submit-frame-7", "buffer received two frames early", b, &early, nil, err)
	if err := b.AdvanceTo(8); err != nil {
		return err
	}
	r.event(scenario, "advance-frame-8", "buffer still active", b, nil, nil, nil)
	if err := b.AdvanceTo(9); err != nil {
		return err
	}
	r.event(scenario, "advance-frame-9", "landing frame must consume buffer", b, nil, nil, nil)
	pose := b.Pose()
	if pose.Frame != 9 || pose.State != impl.JumpRising || pose.Grounded || pose.Velocity != 20 ||
		pose.BufferRemaining != 0 || pose.CoyoteRemaining != 0 || pose.AirJumpsLeft != 1 {
		return fail("landing trace bad pose: %+v", pose)
	}
	stats := b.Stats()
	if stats.Landings != 1 || stats.Jumped != 2 || stats.Buffered != 1 {
		return fail("landing trace bad stats: %+v", stats)
	}
	return nil
}

func runCutTrace(r *recorder) error {
	const scenario = "early-release-cut"
	b := impl.NewJumpIntentBuffer(publicConfig())
	jump, err := b.SubmitJump(impl.JumpRequest{RequestID: "jump", Frame: 0})
	if err != nil {
		return err
	}
	r.event(scenario, "submit-frame-0", "full upward impulse", b, &jump, nil, nil)
	if err := b.AdvanceTo(1); err != nil {
		return err
	}
	cut, err := b.ReleaseJump(1)
	r.event(scenario, "release-frame-1", "release inside rise window", b, nil, nil, err)
	if err != nil || !cut || b.Velocity() != 6 {
		return fail("first cut cut=%v velocity=%d err=%v", cut, b.Velocity(), err)
	}
	if err := b.AdvanceTo(2); err != nil {
		return err
	}
	secondCut, err := b.ReleaseJump(2)
	r.event(scenario, "release-frame-2", "repeat release must not cut again", b, nil, nil, err)
	if err != nil || secondCut || b.Velocity() != 2 || b.Stats().Cuts != 1 {
		return fail("second cut cut=%v velocity=%d cuts=%d err=%v", secondCut, b.Velocity(), b.Stats().Cuts, err)
	}
	return nil
}

func runAirCoyoteTrace(r *recorder) error {
	const scenario = "air-jump-coyote-reset"
	b := impl.NewJumpIntentBuffer(publicConfig())
	if err := b.LeaveGround(impl.DepartWalkOff, 80); err != nil {
		return err
	}
	r.event(scenario, "leave-frame-0", "walk off ledge opens grace", b, nil, nil, nil)
	if err := b.AdvanceTo(1); err != nil {
		return err
	}
	coyoteJump, err := b.SubmitJump(impl.JumpRequest{RequestID: "coyote", Frame: 1})
	if err != nil {
		return err
	}
	r.event(scenario, "submit-frame-1", "coyote jump closes grace", b, &coyoteJump, nil, nil)
	if err := b.AdvanceTo(2); err != nil {
		return err
	}
	air, err := b.AirJump(2)
	r.event(scenario, "air-frame-2", "counted double jump must not reopen coyote", b, nil, &air, err)
	if err != nil || air.AirJumpsLeft != 0 || b.CoyoteRemaining() != 0 {
		return fail("air jump air=%+v coyote=%d err=%v", air, b.CoyoteRemaining(), err)
	}
	if err := b.AdvanceTo(3); err != nil {
		return err
	}
	if _, err := b.AirJump(3); err != impl.ErrAirJumpLimit {
		return fail("second air error=%v, want ErrAirJumpLimit", err)
	}
	r.event(scenario, "air-frame-3", "over-limit air jump rejected", b, nil, nil, err)
	if err := b.AdvanceTo(40); err != nil {
		return err
	}
	r.event(scenario, "advance-frame-40", "landing resets air budget and closes grace", b, nil, nil, nil)
	if !b.Grounded() || b.AirJumpsLeft() != 1 || b.CoyoteRemaining() != 0 {
		return fail("final reset grounded=%v air=%d coyote=%d", b.Grounded(), b.AirJumpsLeft(), b.CoyoteRemaining())
	}
	return nil
}

func runForbiddenTrace(r *recorder) error {
	for _, mode := range []string{"stunned", "climbing"} {
		scenario := "forbidden-" + mode
		b := impl.NewJumpIntentBuffer(strictConfig())
		var err error
		if mode == "stunned" {
			err = b.SetStunned(true)
		} else {
			err = b.SetClimbing(true)
		}
		if err != nil {
			return err
		}
		before := b.Stats().Jumped
		rejected := 0
		for i := 0; i < 20; i++ {
			_, submitErr := b.SubmitJump(impl.JumpRequest{RequestID: fmt.Sprintf("%s-%d", mode, i), Frame: 0})
			if submitErr == impl.ErrJumpForbidden {
				rejected++
			}
		}
		r.event(scenario, "burst", fmt.Sprintf("rejected %d/20 requests without queueing", rejected), b, nil, nil, nil)
		if rejected != 20 || b.BufferRemaining() != 0 || b.Stats().Buffered != 0 || b.Stats().Jumped != before {
			return fail("%s burst rejected=%d buffer=%d buffered=%d jumped=%d", mode, rejected, b.BufferRemaining(), b.Stats().Buffered, b.Stats().Jumped)
		}
		if mode == "stunned" {
			if err := b.SetStunned(false); err != nil {
				return err
			}
		} else {
			if err := b.SetClimbing(false); err != nil {
				return err
			}
		}
		if err := b.AdvanceTo(30); err != nil {
			return err
		}
		r.event(scenario, "recovery-frame-30", "no request is replayed after status clears", b, nil, nil, nil)
		if b.Stats().Jumped != before || b.BufferRemaining() != 0 {
			return fail("%s replay jumped=%d buffer=%d", mode, b.Stats().Jumped, b.BufferRemaining())
		}
	}
	return nil
}

func runCoyoteExpiryTrace(r *recorder) error {
	const scenario = "coyote-expiry-buffers"
	b := impl.NewJumpIntentBuffer(publicConfig())
	if err := b.LeaveGround(impl.DepartWalkOff, 80); err != nil {
		return err
	}
	if err := b.AdvanceTo(5); err != nil {
		return err
	}
	result, err := b.SubmitJump(impl.JumpRequest{RequestID: "after-grace", Frame: 5})
	r.event(scenario, "submit-frame-5", "expired grace request becomes buffer only", b, &result, nil, err)
	if err != nil || result.Jumped || !result.Buffered || result.BufferRemaining != 6 {
		return fail("expired coyote result=%+v err=%v", result, err)
	}
	return nil
}

func runSnapshotTrace(r *recorder) error {
	const scenario = "snapshot-restore"
	b := impl.NewJumpIntentBuffer(publicConfig())
	if _, err := b.SubmitJump(impl.JumpRequest{RequestID: "jump-1", Frame: 0}); err != nil {
		return err
	}
	if err := b.AdvanceTo(2); err != nil {
		return err
	}
	if _, err := b.SubmitJump(impl.JumpRequest{RequestID: "jump-2", Frame: 2}); err != nil {
		return err
	}
	data, err := b.Snapshot()
	if err != nil {
		return err
	}
	r.event(scenario, "snapshot", fmt.Sprintf("exported %d bytes", len(data)), b, nil, nil, nil)
	restored := impl.NewJumpIntentBuffer(publicConfig())
	if err := restored.Restore(data); err != nil {
		return err
	}
	r.event(scenario, "restore", "state restored", restored, nil, nil, nil)
	if restored.Frame() != 2 || restored.BufferRemaining() != 6 || restored.Altitude() != 28 || restored.Velocity() != 12 || restored.Grounded() {
		return fail("restored pose=%+v", restored.Pose())
	}
	return nil
}

func runTrace(path string) error {
	traceRecorder, err := newRecorder(path)
	if err != nil {
		return err
	}
	defer traceRecorder.close()

	scenarios := []func(*recorder) error{
		runLandingTrace,
		runCutTrace,
		runAirCoyoteTrace,
		runForbiddenTrace,
		runCoyoteExpiryTrace,
		runSnapshotTrace,
	}
	for _, scenario := range scenarios {
		if err := scenario(traceRecorder); err != nil {
			return err
		}
	}
	return nil
}

func runPressure(iterations int) error {
	start := time.Now()
	for iteration := 0; iteration < iterations; iteration++ {
		b := impl.NewJumpIntentBuffer(strictConfig())
		if _, err := b.SubmitJump(impl.JumpRequest{RequestID: "opening", Frame: 0}); err != nil {
			return err
		}
		if err := b.AdvanceTo(7); err != nil {
			return err
		}
		early, err := b.SubmitJump(impl.JumpRequest{RequestID: "early", Frame: 7})
		if err != nil || !early.Buffered || early.BufferRemaining != 4 {
			return fmt.Errorf("iteration %d early buffer=%+v err=%v", iteration, early, err)
		}
		if err := b.AdvanceTo(8); err != nil {
			return err
		}
		if err := b.AdvanceTo(9); err != nil {
			return err
		}
		pose := b.Pose()
		if pose.Frame != 9 || pose.State != impl.JumpRising || pose.Grounded || pose.Velocity != 20 || pose.BufferRemaining != 0 {
			return fmt.Errorf("iteration %d pose=%+v", iteration, pose)
		}
		stats := b.Stats()
		if stats.Landings != 1 || stats.Jumped != 2 || stats.Buffered != 1 {
			return fmt.Errorf("iteration %d stats=%+v", iteration, stats)
		}
	}
	report := map[string]any{
		"scenario":    "landing-two-frame-buffer",
		"iterations":  iterations,
		"failures":    0,
		"duration_ms": time.Since(start).Milliseconds(),
		"avg_us":      float64(time.Since(start).Microseconds()) / float64(iterations),
	}
	encoded, _ := json.Marshal(report)
	fmt.Println(string(encoded))
	return nil
}

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "pressure" {
		flags := flag.NewFlagSet("pressure", flag.ExitOnError)
		iterations := flags.Int("n", 10000, "landing scenario iterations")
		_ = flags.Parse(os.Args[2:])
		if err := runPressure(*iterations); err != nil {
			fmt.Fprintln(os.Stderr, "pressure failed:", err)
			os.Exit(1)
		}
		return
	}

	flags := flag.NewFlagSet("trace", flag.ExitOnError)
	out := flags.String("out", "/tmp/jump-trace.jsonl", "JSONL trace output path")
	_ = flags.Parse(os.Args[2:])
	if err := runTrace(*out); err != nil {
		fmt.Fprintln(os.Stderr, "trace failed:", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "trace scenarios passed; JSONL written to %s\n", *out)
}
