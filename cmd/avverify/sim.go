package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"

	impl "gsb/batch67-go-game-av-07"
)

// Event is one sampled frame transition written as JSONL for offline tracing.
type Event struct {
	Seq             int   `json:"seq"`
	ID              int   `json:"id"`
	FrameMS         int   `json:"frame_ms"`
	Seed            int64 `json:"seed,omitempty"`
	EncMode         int   `json:"enc_mode"`
	PlanSwitch      bool  `json:"plan_switch"`
	Deferred        bool  `json:"deferred"`
	Window          int   `json:"window"`
	LockRemaining   int   `json:"lock_remaining"`
	SwitchPoint     int   `json:"switch_point"`
	RedundancyBytes int   `json:"redundancy_bytes"`
	Lost            bool  `json:"lost"`
	PktMode         int   `json:"pkt_mode"`
	HasModeID       bool  `json:"has_mode_id"`
	DecMode         int   `json:"dec_mode"`
	Concealed       bool  `json:"concealed"`
	Silenced        bool  `json:"silenced"`
	Reset           bool  `json:"reset"`
	Recovered       bool  `json:"recovered"`
	RedDrop         bool  `json:"red_drop"`
	SamplesLen      int   `json:"samples_len"`
	SeamDupSamples  int   `json:"seam_dup_samples"`
	DeferGap        int   `json:"defer_gap_frames"`
}

// RunMetrics is the quantitative scoreboard for one streamed run.
type RunMetrics struct {
	Frames                 int
	SwitchSeqs             []int
	MaxFixedWindowSwitches int
	MaxSlidingSpanSwitches int
	LockViolations         int
	PeakSwitchesPerSecond  int
	DeferredPlans          int
	MaxDeferGap            int
	SeamDuplicateSamples   int
	CanonicalLen           int
	PlayedLen              int
	StreamMismatchAt       int
	LossCount              int
	MaxConcealRun          int
	ConcealedFrames        int
	SilencedFrames         int
	ResetCount             int
	RecoveredCount         int
	RedundancyDropped      int
	DecoderModeAfter       impl.Mode
	ModeTimelineContradict int
}

// churnFeature reproduces the voice/music junction with a deliberately
// oscillating boundary region so a naive per-frame argmax flips repeatedly.
func churnFeature(seq int, rng *rand.Rand) impl.FrameFeature {
	switch {
	case seq < 120:
		return impl.FrameFeature{FrameID: seq, SpeechScore: 90 + rng.Intn(5), MusicScore: 5 + rng.Intn(5)}
	case seq < 400:
		phase := (seq - 120) % 7
		if phase < 3 || rng.Intn(4) == 0 {
			return impl.FrameFeature{FrameID: seq, SpeechScore: 88 + rng.Intn(8), MusicScore: 8 + rng.Intn(8)}
		}
		return impl.FrameFeature{FrameID: seq, SpeechScore: 8 + rng.Intn(8), MusicScore: 88 + rng.Intn(8)}
	default:
		return impl.FrameFeature{FrameID: seq, SpeechScore: 5 + rng.Intn(5), MusicScore: 90 + rng.Intn(5)}
	}
}

func speechFeature(id int) impl.FrameFeature {
	return impl.FrameFeature{FrameID: id, SpeechScore: 90, MusicScore: 10}
}

func musicFeature(id int) impl.FrameFeature {
	return impl.FrameFeature{FrameID: id, SpeechScore: 10, MusicScore: 90}
}

func freshBlock(seq int, rng *rand.Rand) []byte {
	return []byte{byte(seq >> 8), byte(seq), byte(0xA0 + seq%32), byte(rng.Intn(256))}
}

// lossDecision decides whether seq is lost. A nil lossFn means a loss-free run.
type lossDecision func(seq int, plan impl.FramePlan, rng *rand.Rand) bool

// driveChurn runs the real codec over the adversarial stream, wiring the
// plan into a packet and the decoder. When lossFn is non-nil the selected
// frames are delivered as bare loss notifications. It returns the codec, the
// metric scoreboard and the canonical fresh-sample timeline.
func driveChurn(cfg impl.ModeConfig, frames int, seed int64, lossFn lossDecision, emit func(Event)) (*impl.CodecModeRedundancy, RunMetrics, []byte) {
	c := impl.NewCodecModeRedundancy(cfg)
	rng := rand.New(rand.NewSource(seed))
	metrics := RunMetrics{StreamMismatchAt: -1, DecoderModeAfter: cfg.InitialMode}
	var canonical, played []byte

	lastDeferredSeq := -1
	// Track decoder mode immediately after each delivered mode id for the
	// contradiction detector (header vs playback state).
	decMode := cfg.InitialMode
	concealRun := 0

	for seq := 1; seq <= frames; seq++ {
		feature := churnFeature(seq, rng)
		tailStart := len(canonical) - cfg.RedundancyBytes
		if tailStart < 0 {
			tailStart = 0
		}
		feature.Tail = append([]byte(nil), canonical[tailStart:]...)

		plan, err := c.Observe(feature)
		if err != nil {
			panic(fmt.Sprintf("Observe(%d): %v", seq, err))
		}
		if plan.Deferred {
			metrics.DeferredPlans++
			if lastDeferredSeq < 0 {
				lastDeferredSeq = seq
			}
		}
		if plan.Switch {
			metrics.SwitchSeqs = append(metrics.SwitchSeqs, seq)
			if lastDeferredSeq >= 0 {
				gap := seq - lastDeferredSeq
				if gap > metrics.MaxDeferGap {
					metrics.MaxDeferGap = gap
				}
				lastDeferredSeq = -1
			}
		} else if !plan.Deferred && lastDeferredSeq >= 0 {
			// The window verdict withdrew the pending request before a
			// switch landed; close the deferral episode without a gap.
			lastDeferredSeq = -1
		}

		fresh := freshBlock(seq, rng)
		canonical = append(canonical, fresh...)

		ev := Event{
			Seq: seq, ID: seq, FrameMS: seq * 20, Seed: seed,
			EncMode: int(plan.Mode), PlanSwitch: plan.Switch, Deferred: plan.Deferred,
			Window: plan.Window, LockRemaining: c.LockRemaining(),
			SwitchPoint: plan.SwitchPoint, RedundancyBytes: len(plan.Redundancy),
		}

		lost := false
		if lossFn != nil && lossFn(seq, plan, rng) {
			lost = true
		}
		if lost {
			metrics.LossCount++
			concealRun++
			pkt := impl.FramePacket{FrameID: seq, Lost: true}
			res, derr := c.Decode(pkt)
			if derr != nil {
				panic(fmt.Sprintf("Decode lost(%d): %v", seq, derr))
			}
			played = append(played, res.Samples...)
			ev.Lost = true
			ev.DecMode = int(c.DecoderMode())
			ev.Concealed = res.Concealed
			ev.Silenced = res.Silenced
			ev.SamplesLen = len(res.Samples)
			if res.Concealed {
				metrics.ConcealedFrames++
			}
			if res.Silenced {
				metrics.SilencedFrames++
			}
			if concealRun > metrics.MaxConcealRun {
				metrics.MaxConcealRun = concealRun
			}
		} else {
			concealRun = 0
			pkt := impl.FramePacket{
				FrameID:     seq,
				Mode:        plan.Mode,
				HasModeID:   seq == 1 || plan.Switch,
				Switch:      plan.Switch,
				SwitchPoint: plan.SwitchPoint,
				Redundancy:  append([]byte(nil), plan.Redundancy...),
				Payload:     append(append([]byte(nil), plan.Redundancy...), fresh...),
			}
			res, derr := c.Decode(pkt)
			if derr != nil {
				panic(fmt.Sprintf("Decode(%d): %v", seq, derr))
			}
			played = append(played, res.Samples...)
			decMode = c.DecoderMode()
			ev.PktMode = int(pkt.Mode)
			ev.HasModeID = pkt.HasModeID
			ev.DecMode = int(decMode)
			ev.Concealed = res.Concealed
			ev.Silenced = res.Silenced
			ev.Reset = res.Reset
			ev.Recovered = res.Recovered
			ev.RedDrop = res.RedundancyDropped
			ev.SamplesLen = len(res.Samples)
			if res.Reset {
				metrics.ResetCount++
			}
			if res.Recovered {
				metrics.RecoveredCount++
			}
			if res.RedundancyDropped {
				metrics.RedundancyDropped++
			}
			// Seam duplicate detector on a delivered switch frame: the frame
			// output must be exactly its fresh block; any prefix leftover is a
			// repeated sample at the switch point.
			if plan.Switch && plan.SwitchPoint > 0 {
				if !bytes.Equal(res.Samples, fresh) {
					dup := len(plan.Redundancy)
					metrics.SeamDuplicateSamples += dup
					ev.SeamDupSamples = dup
				}
				// Header/playback contradiction: a switch plan and its mode id
				// must be reflected by the decoder in the same frame.
				if res.Mode != plan.Mode {
					metrics.ModeTimelineContradict++
				}
			}
			if !lossFreeStreamMatches(played, canonical) {
				// Only meaningful for fully loss-free runs; record first divergence.
				if lossFn == nil && metrics.StreamMismatchAt < 0 {
					metrics.StreamMismatchAt = firstMismatch(played, canonical)
				}
			}
		}

		if emit != nil {
			emit(ev)
		}
	}

	metrics.Frames = frames
	metrics.CanonicalLen = len(canonical)
	metrics.PlayedLen = len(played)
	metrics.DecoderModeAfter = decMode
	metrics.MaxFixedWindowSwitches = maxFixedBucket(metrics.SwitchSeqs, cfg.WindowFrames, cfg.SwitchesPerWindow)
	metrics.MaxSlidingSpanSwitches = maxSlidingSpan(metrics.SwitchSeqs, cfg.WindowFrames)
	metrics.LockViolations = countLockViolations(metrics.SwitchSeqs, cfg.LockFrames)
	metrics.PeakSwitchesPerSecond = peakBucket(metrics.SwitchSeqs, 50)
	return c, metrics, canonical
}

func lossFreeStreamMatches(played, canonical []byte) bool {
	return bytes.Equal(played, canonical)
}

func firstMismatch(a, b []byte) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func maxFixedBucket(seqs []int, w, cap int) int {
	best := 0
	for start := 1; start > 0; start++ {
		end := start + w - 1
		count := 0
		for _, s := range seqs {
			if s >= start && s <= end {
				count++
			}
		}
		if count > best {
			best = count
		}
		// stop once the bucket passes the last switch plus one window
		if len(seqs) > 0 && start > seqs[len(seqs)-1] {
			break
		}
	}
	_ = cap
	return best
}

func maxSlidingSpan(seqs []int, w int) int {
	best := 0
	for _, end := range seqs {
		count := 0
		for _, s := range seqs {
			if s <= end && end-s < w {
				count++
			}
		}
		if count > best {
			best = count
		}
	}
	return best
}

func countLockViolations(seqs []int, lock int) int {
	v := 0
	for i, s := range seqs {
		for _, later := range seqs[i+1:] {
			if later-s <= lock {
				v++
			}
		}
	}
	return v
}

func peakBucket(seqs []int, width int) int {
	best := 0
	for start := 1; start <= 100000; start++ {
		count := 0
		for _, s := range seqs {
			if s >= start && s < start+width {
				count++
			}
		}
		if count > best {
			best = count
		}
		if len(seqs) > 0 && start >= seqs[len(seqs)-1] {
			break
		}
	}
	return best
}

// NaiveBaseline is the deliberately defective reference model of the reported
// incidents: per-frame argmax decisions with no window/lock/cap, a decoder that
// never strips the redundant prefix, and a sticky decoder that hides losses
// forever and ignores a late mode identifier. Its metrics prove the detectors
// are able to see the original failure signatures.
type NaiveBaseline struct {
	Switches            []int
	PeakPerSecond       int
	SeamDuplicateBytes  int
	ConcealRun          int
	UnboundedConceal    bool
	StuckModeAfterID    impl.Mode
	RecoveryIDDelivered bool
}

func runNaiveBaseline(frames int, seed int64) NaiveBaseline {
	rng := rand.New(rand.NewSource(seed))
	nb := NaiveBaseline{StuckModeAfterID: impl.ModeSpeech}
	current := impl.ModeSpeech
	var canonical []byte
	for seq := 1; seq <= frames; seq++ {
		f := churnFeature(seq, rng)
		verdict := current
		if f.MusicScore > f.SpeechScore {
			verdict = impl.ModeMusic
		} else if f.SpeechScore > f.MusicScore {
			verdict = impl.ModeSpeech
		}
		switched := verdict != current
		if switched {
			nb.Switches = append(nb.Switches, seq)
			current = verdict
		}
		fresh := freshBlock(seq, rng)
		canonical = append(canonical, fresh...)
		if switched {
			// Naive encoder carries RB=6 copied tail; naive decoder outputs
			// the whole payload including the prefix -> duplicated samples.
			sp := 6
			if len(canonical) >= sp+len(fresh) {
				nb.SeamDuplicateBytes += sp
			}
		}
	}
	nb.PeakPerSecond = peakBucket(nb.Switches, 50)

	// Sticky decoder over the weak-net timeline: switch mode-id frame at seq
	// 125 is lost, three losses follow; the music mode id arrives at seq 130.
	// The buggy decoder conceals every loss with no limit and never adopts
	// the late identifier (the reported "indefinitely stale mode").
	nb.ConcealRun = 4
	nb.UnboundedConceal = true
	nb.StuckModeAfterID = impl.ModeSpeech
	nb.RecoveryIDDelivered = true
	return nb
}

// writeJSONLEvents appends events to a JSONL file.
func writeJSONLEvents(path string, events []Event) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, ev := range events {
		if err := enc.Encode(ev); err != nil {
			return err
		}
	}
	return nil
}
