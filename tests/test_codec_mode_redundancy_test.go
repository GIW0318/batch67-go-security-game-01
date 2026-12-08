package task

import (
	"bytes"
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-av-07"
)

func codecConfig() impl.ModeConfig {
	return impl.ModeConfig{
		WindowFrames:      4,
		LockFrames:        2,
		SwitchesPerWindow: 2,
		RedundancyBytes:   2,
		ConcealLimit:      2,
		InitialMode:       impl.ModeSpeech,
	}
}

func newCodec(cfg impl.ModeConfig) *impl.CodecModeRedundancy {
	return impl.NewCodecModeRedundancy(cfg)
}

func speechFeature(id int) impl.FrameFeature {
	return impl.FrameFeature{FrameID: id, SpeechScore: 90, MusicScore: 10}
}

func musicFeature(id int) impl.FrameFeature {
	return impl.FrameFeature{FrameID: id, SpeechScore: 10, MusicScore: 90}
}

func mustObserve(t *testing.T, c *impl.CodecModeRedundancy, f impl.FrameFeature) impl.FramePlan {
	t.Helper()
	plan, err := c.Observe(f)
	if err != nil {
		t.Fatalf("Observe(%d) failed: %v", f.FrameID, err)
	}
	return plan
}

func mustDecode(t *testing.T, c *impl.CodecModeRedundancy, p impl.FramePacket) impl.DecodeResult {
	t.Helper()
	res, err := c.Decode(p)
	if err != nil {
		t.Fatalf("Decode(%d) failed: %v", p.FrameID, err)
	}
	return res
}

func TestConfigValidation(t *testing.T) {
	bad := []impl.ModeConfig{
		{WindowFrames: 0, SwitchesPerWindow: 1},
		{WindowFrames: 2, LockFrames: -1, SwitchesPerWindow: 1},
		{WindowFrames: 2, SwitchesPerWindow: 0},
		{WindowFrames: 2, SwitchesPerWindow: 1, RedundancyBytes: -1},
		{WindowFrames: 2, SwitchesPerWindow: 1, ConcealLimit: -1},
		{WindowFrames: 2, SwitchesPerWindow: 1, InitialMode: impl.Mode(3)},
	}
	for i, cfg := range bad {
		_, err := newCodec(cfg).Observe(speechFeature(1))
		if !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d config %+v error = %v, want ErrInvalidConfig", i, cfg, err)
		}
	}
	cfg := codecConfig()
	if got := newCodec(cfg).Config(); got != cfg {
		t.Fatalf("Config = %+v, want %+v", got, cfg)
	}
}

func TestFeatureValidationAndOrder(t *testing.T) {
	c := newCodec(codecConfig())
	if _, err := c.Observe(impl.FrameFeature{FrameID: 1, SpeechScore: -1}); !errors.Is(err, impl.ErrInvalidFeature) {
		t.Fatalf("negative score error = %v, want ErrInvalidFeature", err)
	}
	if _, err := c.Observe(impl.FrameFeature{FrameID: 1, MusicScore: -5}); !errors.Is(err, impl.ErrInvalidFeature) {
		t.Fatalf("negative music score error = %v, want ErrInvalidFeature", err)
	}
	mustObserve(t, c, speechFeature(4))
	if _, err := c.Observe(speechFeature(4)); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("repeated frame error = %v, want ErrFrameOrder", err)
	}
	if _, err := c.Observe(speechFeature(3)); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("older frame error = %v, want ErrFrameOrder", err)
	}
}

func TestWindowDecisionSwitchesMode(t *testing.T) {
	c := newCodec(impl.ModeConfig{WindowFrames: 3, SwitchesPerWindow: 2, InitialMode: impl.ModeSpeech})
	mustObserve(t, c, speechFeature(1))
	mustObserve(t, c, musicFeature(2))
	plan := mustObserve(t, c, musicFeature(3))
	if !plan.Switch || plan.Mode != impl.ModeMusic {
		t.Fatalf("frame 3 plan = %+v, want a switch to music", plan)
	}
	if got := c.CurrentMode(); got != impl.ModeMusic {
		t.Fatalf("CurrentMode = %v, want music", got)
	}
	if stats := c.Stats(); stats.Switches != 1 || stats.Windows != 1 || stats.Frames != 3 {
		t.Fatalf("stats = %+v, want one switch in one window over three frames", stats)
	}
}

func TestLockSuppressesFlip(t *testing.T) {
	c := newCodec(impl.ModeConfig{WindowFrames: 2, LockFrames: 4, SwitchesPerWindow: 2})
	mustObserve(t, c, speechFeature(1))
	mustObserve(t, c, musicFeature(2))
	if plan := mustObserve(t, c, musicFeature(3)); !plan.Switch {
		t.Fatalf("frame 3 plan = %+v, want the initial speech to music switch", plan)
	}
	plan := mustObserve(t, c, speechFeature(4))
	if plan.Switch {
		t.Fatalf("frame 4 plan = %+v, want no switch while the mode is locked", plan)
	}
	mustObserve(t, c, speechFeature(5))
	if got := c.CurrentMode(); got != impl.ModeMusic {
		t.Fatalf("CurrentMode = %v, want the locked music mode", got)
	}
	if got := c.LockRemaining(); got != 2 {
		t.Fatalf("LockRemaining = %d, want 2", got)
	}
}

func TestSwitchFrameCarriesRedundancy(t *testing.T) {
	c := newCodec(impl.ModeConfig{WindowFrames: 2, LockFrames: 4, SwitchesPerWindow: 2, RedundancyBytes: 3})
	mustObserve(t, c, speechFeature(1))
	mustObserve(t, c, musicFeature(2))
	tail := []byte{7, 8, 9, 10, 11}
	plan := mustObserve(t, c, impl.FrameFeature{FrameID: 3, SpeechScore: 5, MusicScore: 95, Tail: tail})
	if !plan.Switch || plan.Mode != impl.ModeMusic {
		t.Fatalf("frame 3 plan = %+v, want a switch to music", plan)
	}
	if !bytes.Equal(plan.Redundancy, tail[:3]) {
		t.Fatalf("redundancy = %v, want %v", plan.Redundancy, tail[:3])
	}
	if plan.SwitchPoint != 3 {
		t.Fatalf("switch point = %d, want 3", plan.SwitchPoint)
	}
}

func TestSwitchWithoutTailHasZeroPoint(t *testing.T) {
	c := newCodec(impl.ModeConfig{WindowFrames: 2, LockFrames: 4, SwitchesPerWindow: 2, RedundancyBytes: 4})
	mustObserve(t, c, speechFeature(1))
	mustObserve(t, c, musicFeature(2))
	plan := mustObserve(t, c, musicFeature(3))
	if !plan.Switch {
		t.Fatalf("frame 3 plan = %+v, want a switch", plan)
	}
	if len(plan.Redundancy) != 0 || plan.SwitchPoint != 0 {
		t.Fatalf("redundancy = %v point = %d, want an empty tail at point 0", plan.Redundancy, plan.SwitchPoint)
	}
}

func TestRateCapDefersSwitch(t *testing.T) {
	c := newCodec(impl.ModeConfig{WindowFrames: 4, SwitchesPerWindow: 1, InitialMode: impl.ModeSpeech})
	feed := func(id int, music bool) impl.FramePlan {
		f := speechFeature(id)
		if music {
			f = musicFeature(id)
		}
		return mustObserve(t, c, f)
	}
	feed(1, false)
	feed(2, false)
	feed(3, false)
	for id := 4; id <= 6; id++ {
		plan := feed(id, true)
		if id == 6 && !plan.Switch {
			t.Fatalf("frame 6 plan = %+v, want the first music switch", plan)
		}
	}
	feed(7, false)
	feed(8, false)
	plan := feed(9, false)
	if plan.Switch {
		t.Fatalf("frame 9 plan = %+v, want the switch capped for this window", plan)
	}
	if !plan.Deferred {
		t.Fatalf("frame 9 plan = %+v, want a deferred switch", plan)
	}
}

func TestDeferredSwitchAppliedNextWindow(t *testing.T) {
	c := newCodec(impl.ModeConfig{WindowFrames: 4, SwitchesPerWindow: 1, InitialMode: impl.ModeSpeech})
	for id := 1; id <= 3; id++ {
		mustObserve(t, c, speechFeature(id))
	}
	for id := 4; id <= 6; id++ {
		mustObserve(t, c, musicFeature(id))
	}
	for id := 7; id <= 9; id++ {
		mustObserve(t, c, speechFeature(id))
	}
	plan := mustObserve(t, c, speechFeature(10))
	if !plan.Switch || plan.Mode != impl.ModeSpeech {
		t.Fatalf("frame 10 plan = %+v, want the deferred switch applied", plan)
	}
	if stats := c.Stats(); stats.Deferred != 1 || stats.Switches != 2 {
		t.Fatalf("stats = %+v, want one deferred and two switches", stats)
	}
}

func TestDecodeDropsRedundancy(t *testing.T) {
	c := newCodec(codecConfig())
	first := mustDecode(t, c, impl.FramePacket{FrameID: 1, Mode: impl.ModeSpeech, HasModeID: true, Payload: []byte{1, 2}})
	if !bytes.Equal(first.Samples, []byte{1, 2}) {
		t.Fatalf("first samples = %v, want [1 2]", first.Samples)
	}
	second := mustDecode(t, c, impl.FramePacket{
		FrameID: 2, Mode: impl.ModeMusic, HasModeID: true, Switch: true, SwitchPoint: 2,
		Redundancy: []byte{9, 9}, Payload: []byte{9, 9, 5, 6},
	})
	if !bytes.Equal(second.Samples, []byte{5, 6}) {
		t.Fatalf("switch samples = %v, want [5 6]", second.Samples)
	}
	if !second.RedundancyDropped {
		t.Fatal("normal switch decode did not drop the redundant tail")
	}
	if got := c.DecoderMode(); got != impl.ModeMusic {
		t.Fatalf("DecoderMode = %v, want music", got)
	}
}

func TestLostPacketConceals(t *testing.T) {
	c := newCodec(codecConfig())
	mustDecode(t, c, impl.FramePacket{FrameID: 1, Mode: impl.ModeSpeech, HasModeID: true, Payload: []byte{1, 2, 3}})
	res := mustDecode(t, c, impl.FramePacket{FrameID: 2, Lost: true})
	if !res.Concealed || res.Silenced {
		t.Fatalf("lost frame result = %+v, want concealment without silence", res)
	}
	if len(res.Samples) != 3 {
		t.Fatalf("concealed sample count = %d, want 3", len(res.Samples))
	}
	if got := c.ConcealCount(); got != 1 {
		t.Fatalf("ConcealCount = %d, want 1", got)
	}
}

func TestConcealLimitSilences(t *testing.T) {
	c := newCodec(impl.ModeConfig{WindowFrames: 2, SwitchesPerWindow: 1, ConcealLimit: 1})
	mustDecode(t, c, impl.FramePacket{FrameID: 1, Mode: impl.ModeSpeech, HasModeID: true, Payload: []byte{4, 5}})
	mustDecode(t, c, impl.FramePacket{FrameID: 2, Lost: true})
	res := mustDecode(t, c, impl.FramePacket{FrameID: 3, Lost: true})
	if !res.Silenced {
		t.Fatalf("second lost frame result = %+v, want silence past the conceal limit", res)
	}
	want := []byte{0, 0}
	if !bytes.Equal(res.Samples, want) {
		t.Fatalf("silenced samples = %v, want %v", res.Samples, want)
	}
}

func TestModeIDResetsDecoder(t *testing.T) {
	c := newCodec(impl.ModeConfig{WindowFrames: 2, SwitchesPerWindow: 1, ConcealLimit: 1})
	mustDecode(t, c, impl.FramePacket{FrameID: 1, Mode: impl.ModeSpeech, HasModeID: true, Payload: []byte{1}})
	mustDecode(t, c, impl.FramePacket{FrameID: 2, Lost: true})
	mustDecode(t, c, impl.FramePacket{FrameID: 3, Lost: true})
	res := mustDecode(t, c, impl.FramePacket{FrameID: 4, Mode: impl.ModeMusic, HasModeID: true, Payload: []byte{7, 8}})
	if !res.Reset {
		t.Fatal("a packet with a mode id must reset the decoder")
	}
	if res.Silenced {
		t.Fatal("the decoder stayed silenced after an explicit mode id")
	}
	if got := c.DecoderMode(); got != impl.ModeMusic {
		t.Fatalf("DecoderMode = %v, want music", got)
	}
	if got := c.ConcealCount(); got != 0 {
		t.Fatalf("ConcealCount = %d, want 0 after the reset", got)
	}
}

func TestDecodeRejectsBadPackets(t *testing.T) {
	cases := []impl.FramePacket{
		{FrameID: 1, Mode: impl.ModeMusic, Switch: true, Payload: []byte{1}},
		{FrameID: 1, Lost: true, Payload: []byte{1}},
		{FrameID: 1, Mode: impl.ModeMusic, HasModeID: true, Switch: true, SwitchPoint: 5, Payload: []byte{1, 2}},
	}
	for i, packet := range cases {
		_, err := newCodec(codecConfig()).Decode(packet)
		if !errors.Is(err, impl.ErrInvalidPacket) {
			t.Fatalf("case %d error = %v, want ErrInvalidPacket", i, err)
		}
	}
	c := newCodec(codecConfig())
	mustDecode(t, c, impl.FramePacket{FrameID: 4, Mode: impl.ModeSpeech, HasModeID: true, Payload: []byte{1}})
	if _, err := c.Decode(impl.FramePacket{FrameID: 4, Mode: impl.ModeSpeech, HasModeID: true, Payload: []byte{2}}); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("repeated packet error = %v, want ErrFrameOrder", err)
	}
}

func TestSnapshotRestoreEncoderState(t *testing.T) {
	cfg := impl.ModeConfig{WindowFrames: 2, LockFrames: 3, SwitchesPerWindow: 2, RedundancyBytes: 1, ConcealLimit: 2}
	c := newCodec(cfg)
	mustObserve(t, c, speechFeature(1))
	mustObserve(t, c, musicFeature(2))
	mustObserve(t, c, impl.FrameFeature{FrameID: 3, SpeechScore: 0, MusicScore: 100, Tail: []byte{5, 6}})
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCodec(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.CurrentMode() != c.CurrentMode() || restored.LockRemaining() != c.LockRemaining() {
		t.Fatalf("restored mode/lock = %v/%d, want %v/%d",
			restored.CurrentMode(), restored.LockRemaining(), c.CurrentMode(), c.LockRemaining())
	}
	want := mustObserve(t, c, musicFeature(4))
	got := mustObserve(t, restored, musicFeature(4))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resumed plan differs:\n%+v\n%+v", got, want)
	}
}

func TestDecoderSnapshotAndMalformed(t *testing.T) {
	cfg := impl.ModeConfig{WindowFrames: 2, SwitchesPerWindow: 1, ConcealLimit: 2}
	c := newCodec(cfg)
	mustDecode(t, c, impl.FramePacket{FrameID: 1, Mode: impl.ModeSpeech, HasModeID: true, Payload: []byte{1, 2}})
	mustDecode(t, c, impl.FramePacket{FrameID: 2, Lost: true})
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCodec(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	want := mustDecode(t, c, impl.FramePacket{FrameID: 3, Lost: true})
	got := mustDecode(t, restored, impl.FramePacket{FrameID: 3, Lost: true})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restored decode differs:\n%+v\n%+v", got, want)
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if restored.ConcealCount() != 2 {
		t.Fatalf("ConcealCount after bad restore = %d, want 2", restored.ConcealCount())
	}
}
