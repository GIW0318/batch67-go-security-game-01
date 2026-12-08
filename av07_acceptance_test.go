package task

import (
	"bytes"
	"errors"
	"math/rand"
	"testing"
)

// av07AcceptCfg is the strict acceptance profile from the task brief:
// 100ms observation windows (5 frames @20ms), a 3-frame mode hold and a hard
// cap of one actual switch per window.
func av07AcceptCfg() ModeConfig {
	return ModeConfig{
		WindowFrames:      5,
		LockFrames:        3,
		SwitchesPerWindow: 1,
		RedundancyBytes:   6,
		ConcealLimit:      2,
		InitialMode:       ModeSpeech,
	}
}

func av07SpeechFeature(id int) FrameFeature {
	return FrameFeature{FrameID: id, SpeechScore: 90, MusicScore: 10}
}

func av07MusicFeature(id int) FrameFeature {
	return FrameFeature{FrameID: id, SpeechScore: 10, MusicScore: 90}
}

// av07ChurnFeature builds the adversarial junction stream: a long speech lead,
// a ~280-frame voice/music boundary region whose raw per-frame verdict flips
// every 1-3 frames (the reported "one second, many re-judgements" symptom),
// and a sustained music tail.
func av07ChurnFeature(seq int, rng *rand.Rand) FrameFeature {
	switch {
	case seq < 120:
		return FrameFeature{FrameID: seq, SpeechScore: 90 + rng.Intn(5), MusicScore: 5 + rng.Intn(5)}
	case seq < 400:
		// Rapid oscillation with deterministic jitter: naive argmax flips
		// repeatedly inside one second.
		phase := (seq - 120) % 7
		if phase < 3 || rng.Intn(4) == 0 {
			return FrameFeature{FrameID: seq, SpeechScore: 88 + rng.Intn(8), MusicScore: 8 + rng.Intn(8)}
		}
		return FrameFeature{FrameID: seq, SpeechScore: 8 + rng.Intn(8), MusicScore: 88 + rng.Intn(8)}
	default:
		return FrameFeature{FrameID: seq, SpeechScore: 5 + rng.Intn(5), MusicScore: 90 + rng.Intn(5)}
	}
}

type av07FrameTrace struct {
	seq        int
	feature    FrameFeature
	plan       FramePlan
	packet     FramePacket
	result     DecodeResult
	fresh      []byte
	playedLen  int
	canonLen   int
	seamDup    int
	delayedSeq int
}

// av07DriveLossless wires Observe -> packet -> Decode with a concrete byte
// stream so sample continuity is measurable. Every frame contributes a unique
// fresh block; a switch frame's wire payload additionally carries the copied
// tail prefix that the decoder must strip.
func av07DriveLossless(t *testing.T, cfg ModeConfig, frames int, seed int64) (*CodecModeRedundancy, []av07FrameTrace, []byte) {
	t.Helper()
	c := NewCodecModeRedundancy(cfg)
	rng := rand.New(rand.NewSource(seed))
	var canonical []byte
	var traces []av07FrameTrace

	for seq := 1; seq <= frames; seq++ {
		feature := av07ChurnFeature(seq, rng)
		// The API contract (see TestSwitchFrameCarriesRedundancy) copies the
		// first RedundancyBytes of the supplied Tail. Feed the genuine seam
		// tail (the latest canonical samples) so the carried copy is a real
		// repeated segment that the decoder must strip.
		tailStart := len(canonical) - cfg.RedundancyBytes
		if tailStart < 0 {
			tailStart = 0
		}
		feature.Tail = append([]byte(nil), canonical[tailStart:]...)

		plan, err := c.Observe(feature)
		if err != nil {
			t.Fatalf("Observe seq=%d failed: %v", seq, err)
		}

		// Unique fresh samples for this frame (4 bytes, monotonic marker).
		fresh := []byte{byte(seq >> 8), byte(seq), byte(0xA0 + seq%32), byte(rng.Intn(256))}
		canonical = append(canonical, fresh...)

		packet := FramePacket{
			FrameID:     seq,
			Mode:        plan.Mode,
			HasModeID:   seq == 1 || plan.Switch,
			Switch:      plan.Switch,
			SwitchPoint: plan.SwitchPoint,
			Redundancy:  append([]byte(nil), plan.Redundancy...),
			Payload:     append(append([]byte(nil), plan.Redundancy...), fresh...),
		}
		result, err := c.Decode(packet)
		if err != nil {
			t.Fatalf("Decode seq=%d failed: %v", seq, err)
		}

		seamDup := 0
		if plan.Switch && plan.SwitchPoint > 0 && len(result.Samples) >= 0 {
			sp := plan.SwitchPoint
			// The stripped prefix must equal the sp samples immediately
			// preceding this frame in the canonical timeline.
			before := canonical[:len(canonical)-len(fresh)]
			if len(before) >= sp && bytes.Equal(plan.Redundancy, before[len(before)-sp:]) {
				seamDup = sp // the redundant copy WOULD be a repeated segment
			}
		}

		traces = append(traces, av07FrameTrace{
			seq: seq, feature: feature, plan: plan, packet: packet,
			result: result, fresh: append([]byte(nil), fresh...),
			canonLen: len(canonical), seamDup: seamDup,
		})
	}
	return c, traces, canonical
}

func av07SwitchSeqs(traces []av07FrameTrace) []int {
	var seqs []int
	for _, tr := range traces {
		if tr.plan.Switch {
			seqs = append(seqs, tr.seq)
		}
	}
	return seqs
}

// TestAcceptanceSwitchRateAndLock enforces goal one on the adversarial churn
// stream: at most one actual switch in every observation window (fixed or
// sliding) and zero switches inside any lock period.
func TestAcceptanceSwitchRateAndLock(t *testing.T) {
	cfg := av07AcceptCfg()
	c, traces, _ := av07DriveLossless(t, cfg, 600, 20261209)
	seqs := av07SwitchSeqs(traces)

	if len(seqs) == 0 {
		t.Fatal("churn stream produced no switches; fixture is not exercising the boundary")
	}

	// Every fixed bucket of WindowFrames consecutive ordinals holds <= 1 switch.
	for start := 1; start+cfg.WindowFrames-1 <= 600; start++ {
		count := 0
		for _, s := range seqs {
			if s >= start && s < start+cfg.WindowFrames {
				count++
			}
		}
		if count > cfg.SwitchesPerWindow {
			t.Fatalf("fixed window [%d,%d] contains %d switches %v", start, start+cfg.WindowFrames-1, count, seqs)
		}
	}
	// Every sliding trailing span of WindowFrames frames holds <= cap switches.
	for _, end := range seqs {
		count := 0
		for _, s := range seqs {
			if s <= end && end-s < cfg.WindowFrames {
				count++
			}
		}
		if count > cfg.SwitchesPerWindow {
			t.Fatalf("sliding window ending at %d contains %d switches", end, count)
		}
	}
	// Lock periods contain zero further switches.
	for i, s := range seqs {
		for _, later := range seqs[i+1:] {
			if later-s <= cfg.LockFrames {
				t.Fatalf("switch at %d followed by switch at %d inside LockFrames=%d", s, later, cfg.LockFrames)
			}
		}
	}

	// Headline rate: frame is 20ms -> 50 frames per second. The strict profile
	// must never exceed one switch per 100ms window; report the per-second peak
	// for the record and require the churn stream to settle far below the
	// naive per-frame flip rate.
	peakPerSecond := 0
	for start := 1; start+49 <= 600; start++ {
		count := 0
		for _, s := range seqs {
			if s >= start && s < start+50 {
				count++
			}
		}
		if count > peakPerSecond {
			peakPerSecond = count
		}
	}
	t.Logf("switches=%d at seqs=%v peak_switches_per_second=%d (naive churn would flip ~hundreds)", len(seqs), seqs, peakPerSecond)
	if peakPerSecond > 10 {
		t.Fatalf("peak switches/second = %d exceeds the spacing bound", peakPerSecond)
	}

	stats := c.Stats()
	if stats.Switches != len(seqs) {
		t.Fatalf("stats.Switches=%d but trace has %d", stats.Switches, len(seqs))
	}
}

// TestAcceptanceZeroSeamDuplicatesAndImmediateEffect enforces goal two on the
// loss-free churn run: the concatenated decoder output equals the canonical
// fresh-sample stream exactly (zero repeated samples at switch points), and
// every switch takes effect at the decoder on the same frame it is decided.
func TestAcceptanceZeroSeamDuplicatesAndImmediateEffect(t *testing.T) {
	cfg := av07AcceptCfg()
	c, traces, canonical := av07DriveLossless(t, cfg, 600, 777)

	var played []byte
	for _, tr := range traces {
		played = append(played, tr.result.Samples...)
		if tr.plan.Switch {
			if !tr.result.RedundancyDropped && tr.plan.SwitchPoint > 0 {
				t.Fatalf("seq=%d switch did not mark redundancy dropped", tr.seq)
			}
			if !bytes.Equal(tr.result.Samples, tr.fresh) {
				t.Fatalf("seq=%d switch output = %v, want fresh block %v (redundancy not stripped)", tr.seq, tr.result.Samples, tr.fresh)
			}
			if tr.result.Mode != tr.plan.Mode {
				t.Fatalf("seq=%d decoder mode %v != plan mode %v (decision not effective this frame)", tr.seq, tr.result.Mode, tr.plan.Mode)
			}
			if tr.seamDup == 0 && tr.plan.SwitchPoint > 0 {
				t.Fatalf("seq=%d fixture redundancy copy did not match the previous tail", tr.seq)
			}
		}
	}
	if !bytes.Equal(played, canonical) {
		for i := 0; i < len(played) && i < len(canonical); i++ {
			if played[i] != canonical[i] {
				t.Fatalf("decoded stream diverges at sample %d: played=%v canonical=%v (lens %d/%d)", i, played[maxInt(0, i-4):i+8], canonical[maxInt(0, i-4):i+8], len(played), len(canonical))
			}
		}
		t.Fatalf("played stream len %d != canonical %d", len(played), len(canonical))
	}
	if got := c.Stats().RedundancyDropped; got != countSwitchPoints(traces) {
		t.Fatalf("RedundancyDropped stats=%d want %d", got, countSwitchPoints(traces))
	}
}

func countSwitchPoints(traces []av07FrameTrace) int {
	n := 0
	for _, tr := range traces {
		if tr.plan.Switch && tr.plan.SwitchPoint > 0 {
			n++
		}
	}
	return n
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// TestAcceptanceDeferLatencyBound reproduces the rate-cap deferral timeline
// from the brief and asserts the decision-to-effect gap never exceeds
// LockFrames+1 frames.
func TestAcceptanceDeferLatencyBound(t *testing.T) {
	// Same shape as TestRateCapDefersSwitch: W=4, cap=1, L=0 -> the capped
	// request at frame 9 lands at frame 10, gap 1 == L+1.
	c := NewCodecModeRedundancy(ModeConfig{WindowFrames: 4, SwitchesPerWindow: 1, InitialMode: ModeSpeech})
	feed := func(id int, music bool) FramePlan {
		f := av07SpeechFeature(id)
		if music {
			f = av07MusicFeature(id)
		}
		plan, err := c.Observe(f)
		if err != nil {
			t.Fatalf("Observe(%d): %v", id, err)
		}
		return plan
	}
	for id := 1; id <= 8; id++ {
		feed(id, id >= 4 && id <= 6)
	}
	deferred := feed(9, false)
	if !deferred.Deferred || deferred.Switch {
		t.Fatalf("frame 9 = %+v, want deferred non-switch", deferred)
	}
	landed := feed(10, false)
	if !landed.Switch || landed.Mode != ModeSpeech {
		t.Fatalf("frame 10 = %+v, want deferred speech switch", landed)
	}
	if gap := 10 - 9; gap > c.Config().LockFrames+1 {
		t.Fatalf("defer latency %d > LockFrames+1=%d", gap, c.Config().LockFrames+1)
	}

	// Lock-driven request episode: W=2, L=3, cap=2. The speech request first
	// becomes the window verdict at seq 5 while the music switch at seq 3 is
	// locked; it must land by seq 7, i.e. within L+1=4 frames of the decision.
	c2 := NewCodecModeRedundancy(ModeConfig{WindowFrames: 2, LockFrames: 3, SwitchesPerWindow: 2, InitialMode: ModeSpeech})
	obs := func(id int, music bool) FramePlan {
		f := av07SpeechFeature(id)
		if music {
			f = av07MusicFeature(id)
		}
		plan, err := c2.Observe(f)
		if err != nil {
			t.Fatalf("Observe(%d): %v", id, err)
		}
		return plan
	}
	obs(1, false)
	obs(2, true)
	firstSwitch := obs(3, true)
	if !firstSwitch.Switch || firstSwitch.Mode != ModeMusic {
		t.Fatalf("seq3 = %+v want music switch", firstSwitch)
	}
	obs(4, true) // tie keeps music
	decisionSeq := 5
	p5 := obs(5, false)
	if p5.Switch {
		t.Fatalf("seq5 must stay locked, got %+v", p5)
	}
	p6 := obs(6, false)
	if p6.Switch {
		t.Fatalf("seq6 must stay locked, got %+v", p6)
	}
	p7 := obs(7, false)
	if !p7.Switch || p7.Mode != ModeSpeech {
		t.Fatalf("seq7 = %+v want speech switch after lock", p7)
	}
	if gap := 7 - decisionSeq; gap > c2.Config().LockFrames+1 {
		t.Fatalf("lock decision latency %d > L+1=%d", gap, c2.Config().LockFrames+1)
	}
	// The seq-7 switch re-arms the LockFrames hold for the new mode.
	if got := c2.LockRemaining(); got != c2.Config().LockFrames {
		t.Fatalf("LockRemaining after seq7 switch = %d want %d", got, c2.Config().LockFrames)
	}
}

// TestAcceptanceWeakNetModeIDRecovery reproduces the reported weak-network
// failure: the mode-ID switch frame is lost, the decoder conceals with the old
// mode only up to ConcealLimit, then silences; the next explicit mode ID resets
// immediately instead of latched forever.
func TestAcceptanceWeakNetModeIDRecovery(t *testing.T) {
	cfg := ModeConfig{WindowFrames: 2, SwitchesPerWindow: 1, ConcealLimit: 2, InitialMode: ModeSpeech}
	c := NewCodecModeRedundancy(cfg)

	mustDec := func(p FramePacket) DecodeResult {
		res, err := c.Decode(p)
		if err != nil {
			t.Fatalf("Decode(%+v): %v", p, err)
		}
		return res
	}

	mustDec(FramePacket{FrameID: 1, Mode: ModeSpeech, HasModeID: true, Payload: []byte{10, 11, 12}})

	// The speech->music switch frame carrying the mode id is lost on the wire.
	lost1 := mustDec(FramePacket{FrameID: 2, Lost: true})
	if !lost1.Concealed || lost1.Mode != ModeSpeech {
		t.Fatalf("lost1 = %+v want concealed under old speech mode", lost1)
	}
	lost2 := mustDec(FramePacket{FrameID: 3, Lost: true})
	if !lost2.Concealed {
		t.Fatalf("lost2 = %+v want second conceal within limit", lost2)
	}
	lost3 := mustDec(FramePacket{FrameID: 4, Lost: true})
	if !lost3.Silenced || lost3.Concealed {
		t.Fatalf("lost3 = %+v want silence past ConcealLimit=2", lost3)
	}
	if c.DecoderMode() != ModeSpeech || c.ConcealCount() != 3 {
		t.Fatalf("before recovery mode=%v conceal=%d", c.DecoderMode(), c.ConcealCount())
	}

	// A late music mode identifier arrives: it must reset in this frame.
	rec := mustDec(FramePacket{FrameID: 5, Mode: ModeMusic, HasModeID: true, Payload: []byte{7, 8}})
	if !rec.Reset || !rec.Recovered || rec.Silenced {
		t.Fatalf("recovery result = %+v want reset+recovered audio", rec)
	}
	if c.DecoderMode() != ModeMusic || c.ConcealCount() != 0 {
		t.Fatalf("after recovery mode=%v conceal=%d want music/0", c.DecoderMode(), c.ConcealCount())
	}

	// Subsequent music switch with redundancy still strips cleanly.
	sw := mustDec(FramePacket{
		FrameID: 6, Mode: ModeMusic, HasModeID: true, Switch: true, SwitchPoint: 2,
		Redundancy: []byte{11, 12}, Payload: []byte{11, 12, 20, 21},
	})
	if !sw.RedundancyDropped || !bytes.Equal(sw.Samples, []byte{20, 21}) {
		t.Fatalf("post-recovery switch = %+v samples=%v", sw, sw.Samples)
	}
}

// TestAcceptanceEdgeCases exercises null/empty/duplicate/out-of-range and
// snapshot atomicity on the real implementation.
func TestAcceptanceEdgeCases(t *testing.T) {
	cfg := av07AcceptCfg()
	c := NewCodecModeRedundancy(cfg)

	// Nil tail and zero-length scores are valid; switch point stays zero.
	plan, err := c.Observe(FrameFeature{FrameID: 1, SpeechScore: 0, MusicScore: 0, Tail: nil})
	if err != nil || plan.Switch || plan.SwitchPoint != 0 || plan.Redundancy != nil {
		t.Fatalf("empty feature plan=%+v err=%v", plan, err)
	}
	if _, err := c.Observe(FrameFeature{FrameID: 1, SpeechScore: 1}); !errors.Is(err, ErrFrameOrder) {
		t.Fatalf("duplicate id error=%v want ErrFrameOrder", err)
	}
	if _, err := c.Observe(FrameFeature{FrameID: 0, SpeechScore: 1}); !errors.Is(err, ErrFrameOrder) {
		t.Fatalf("non-positive id error=%v want ErrFrameOrder", err)
	}
	if _, err := c.Observe(FrameFeature{FrameID: 2, SpeechScore: -1}); !errors.Is(err, ErrInvalidFeature) {
		t.Fatalf("negative score error=%v want ErrInvalidFeature", err)
	}
	// Rejected calls must not advance order: id 2 with valid feature works.
	if _, err := c.Observe(FrameFeature{FrameID: 2, SpeechScore: 90, MusicScore: 10}); err != nil {
		t.Fatalf("valid id2 after rejections failed: %v", err)
	}

	// Packet boundary cases.
	badPackets := []FramePacket{
		{FrameID: 10, Mode: Mode(9), HasModeID: true, Payload: []byte{1}},
		{FrameID: 10, Mode: ModeMusic, Switch: true, HasModeID: false, Payload: []byte{1}},
		{FrameID: 10, Mode: ModeMusic, HasModeID: true, Switch: true, SwitchPoint: 9, Payload: []byte{1, 2}},
		{FrameID: 10, Lost: true, Payload: []byte{1}},
		{FrameID: 10, Mode: ModeSpeech, HasModeID: true, SwitchPoint: 1, Payload: []byte{1}},
	}
	for i, p := range badPackets {
		if _, err := c.Decode(p); !errors.Is(err, ErrInvalidPacket) {
			t.Fatalf("bad packet %d (%+v) error=%v want ErrInvalidPacket", i, p, err)
		}
	}
	// Ordering on the decoder side.
	if _, err := c.Decode(FramePacket{FrameID: 2, Mode: ModeSpeech, HasModeID: true, Payload: []byte{1}}); err != nil {
		t.Fatalf("first decoder packet id2 failed: %v", err)
	}
	if _, err := c.Decode(FramePacket{FrameID: 2, Mode: ModeSpeech, HasModeID: true, Payload: []byte{2}}); !errors.Is(err, ErrFrameOrder) {
		t.Fatalf("duplicate packet error=%v want ErrFrameOrder", err)
	}
	if _, err := c.Decode(FramePacket{FrameID: 1, Mode: ModeSpeech, HasModeID: true, Payload: []byte{2}}); !errors.Is(err, ErrFrameOrder) {
		t.Fatalf("older packet error=%v want ErrFrameOrder", err)
	}

	// Snapshot round trip keeps a decoder-only conceal streak and is atomic
	// against malformed blobs.
	d := NewCodecModeRedundancy(ModeConfig{WindowFrames: 2, SwitchesPerWindow: 1, ConcealLimit: 2})
	if _, err := d.Decode(FramePacket{FrameID: 1, Mode: ModeMusic, HasModeID: true, Payload: []byte{9, 9}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Decode(FramePacket{FrameID: 2, Lost: true}); err != nil {
		t.Fatal(err)
	}
	snap, err := d.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := NewCodecModeRedundancy(ModeConfig{WindowFrames: 2, SwitchesPerWindow: 1, ConcealLimit: 2})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("restore valid snapshot: %v", err)
	}
	if err := restored.Restore([]byte("not-a-snapshot-at-all")); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("malformed restore error=%v want ErrBadSnapshot", err)
	}
	if got := restored.ConcealCount(); got != 1 {
		t.Fatalf("state mutated by bad restore: conceal=%d want 1", got)
	}
	res, err := restored.Decode(FramePacket{FrameID: 3, Lost: true})
	if err != nil || !res.Concealed || !bytes.Equal(res.Samples, []byte{9, 9}) {
		t.Fatalf("post-restore conceal res=%+v err=%v", res, err)
	}

	// Foreign-config snapshot is rejected and state preserved.
	other := NewCodecModeRedundancy(ModeConfig{WindowFrames: 9, SwitchesPerWindow: 1})
	if err := other.Restore(snap); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("foreign config restore error=%v want ErrBadSnapshot", err)
	}
}

// TestAcceptanceSnapshotPlanEquivalence verifies that a snapshot taken mid
// stream reproduces the exact future plans on a restored codec.
func TestAcceptanceSnapshotPlanEquivalence(t *testing.T) {
	cfg := ModeConfig{WindowFrames: 3, LockFrames: 2, SwitchesPerWindow: 1, RedundancyBytes: 4, ConcealLimit: 2}
	live := NewCodecModeRedundancy(cfg)
	rng := rand.New(rand.NewSource(42))
	for id := 1; id <= 25; id++ {
		f := av07ChurnFeature(id, rng)
		f.FrameID = id
		if id%3 == 0 {
			f.Tail = []byte{byte(id), 1, 2, 3, 4, 5}
		}
		if _, err := live.Observe(f); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := live.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	clone := NewCodecModeRedundancy(cfg)
	if err := clone.Restore(snap); err != nil {
		t.Fatal(err)
	}
	rng2 := rand.New(rand.NewSource(42))
	for id := 26; id <= 60; id++ {
		f1 := av07ChurnFeature(id, rng2)
		f1.FrameID = id
		f2 := f1
		if id%3 == 0 {
			tail := []byte{byte(id), 1, 2, 3, 4, 5}
			f1.Tail = append([]byte(nil), tail...)
			f2.Tail = append([]byte(nil), tail...)
		}
		p1, err := live.Observe(f1)
		if err != nil {
			t.Fatal(err)
		}
		p2, err := clone.Observe(f2)
		if err != nil {
			t.Fatal(err)
		}
		if !plansEqual(p1, p2) {
			t.Fatalf("plan divergence at %d:\nlive=%+v\nclone=%+v", id, p1, p2)
		}
	}
}

func plansEqual(a, b FramePlan) bool {
	return a.FrameID == b.FrameID && a.Mode == b.Mode && a.Switch == b.Switch &&
		a.SwitchPoint == b.SwitchPoint && a.Deferred == b.Deferred && a.Window == b.Window &&
		bytes.Equal(a.Redundancy, b.Redundancy)
}

// TestAcceptanceSnapshotByteStable checks that Snapshot(Restore(Snapshot()))
// is byte-for-byte stable, which matters for checkpoint migration and replay.
func TestAcceptanceSnapshotByteStable(t *testing.T) {
	cfg := ModeConfig{WindowFrames: 4, LockFrames: 2, SwitchesPerWindow: 1, RedundancyBytes: 3, ConcealLimit: 2}
	c := NewCodecModeRedundancy(cfg)
	rng := newDeterministicRNG(2026)
	for id := 1; id <= 80; id++ {
		f := av07ChurnFeature(id, rng)
		f.FrameID = id
		if id%5 == 0 {
			f.Tail = []byte{1, 2, 3, 4, 5}
		}
		if _, err := c.Observe(f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Decode(FramePacket{FrameID: 1, Mode: ModeSpeech, HasModeID: true, Payload: []byte{1, 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Decode(FramePacket{FrameID: 2, Lost: true}); err != nil {
		t.Fatal(err)
	}
	first, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	r := NewCodecModeRedundancy(cfg)
	if err := r.Restore(first); err != nil {
		t.Fatal(err)
	}
	second, err := r.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("snapshot not byte-stable after restore: first=%d bytes second=%d bytes", len(first), len(second))
	}
	// A second restore of the same blob into a fresh codec keeps working.
	r2 := NewCodecModeRedundancy(cfg)
	if err := r2.Restore(second); err != nil {
		t.Fatal(err)
	}
	if r2.Stats() != r.Stats() {
		t.Fatalf("stats differ after double restore: %+v vs %+v", r2.Stats(), r.Stats())
	}
}
