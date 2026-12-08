package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-av-01"
)

func dpbConfig() impl.DpbConfig {
	return impl.DpbConfig{Slots: 4, FrameNumBits: 8, MaxGap: 4, MaxConceal: 2}
}

func newChain() *impl.DpbRefChain {
	return impl.NewDpbRefChain(dpbConfig())
}

func mustDecode(t *testing.T, m *impl.DpbRefChain, spec impl.FrameSpec) impl.DecodeReport {
	t.Helper()
	report, err := m.Decode(spec)
	if err != nil {
		t.Fatalf("Decode(%+v) failed: %v", spec, err)
	}
	return report
}

func mustSlot(t *testing.T, m *impl.DpbRefChain, slot int) impl.SlotState {
	t.Helper()
	state, ok := m.Slot(slot)
	if !ok {
		t.Fatalf("Slot(%d) not occupied", slot)
	}
	return state
}

func TestKeyFrameAllocatesLowestSlot(t *testing.T) {
	m := newChain()
	report := mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 3, KeyFrame: true})
	if report.FrameNum != 10 || report.Slot != 0 || report.POC != 3 || !report.Decodable {
		t.Fatalf("key frame report = %+v, want frame 10 in slot 0 with display order 3", report)
	}
	state := mustSlot(t, m, 0)
	if state.FrameNum != 10 || state.POC != 3 || !state.Reference || !state.OutputPending || !state.Decodable {
		t.Fatalf("slot 0 = %+v, want a decodable reference frame waiting for output", state)
	}
	if stats := m.Stats(); stats.Decoded != 1 || stats.Resets != 0 {
		t.Fatalf("stats after key frame = %+v, want one decoded frame and no resets", stats)
	}
	if m.NextFrameNum() != 10 {
		t.Fatalf("NextFrameNum = %d, want 10", m.NextFrameNum())
	}
}

func TestDuplicateFrameRejected(t *testing.T) {
	m := newChain()
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	if _, err := m.Decode(impl.FrameSpec{FrameNum: 10, POC: 1, Refs: []int{0}}); !errors.Is(err, impl.ErrDuplicateFrame) {
		t.Fatalf("duplicate frame error = %v, want ErrDuplicateFrame", err)
	}
	if stats := m.Stats(); stats.Decoded != 1 || stats.Dropped != 1 {
		t.Fatalf("stats after duplicate = %+v, want one decoded and one dropped frame", stats)
	}
}

func TestGapWithinLimitRecorded(t *testing.T) {
	m := newChain()
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	report := mustDecode(t, m, impl.FrameSpec{FrameNum: 13, POC: 3, Refs: []int{0}})
	if report.Missing != 2 || !report.Decodable {
		t.Fatalf("report = %+v, want two missing frames and a decodable frame", report)
	}
	gaps := m.Gaps()
	if len(gaps) != 1 || gaps[0].From != 11 || gaps[0].Count != 2 {
		t.Fatalf("gaps = %+v, want one run from 11 with two frames", gaps)
	}
	if stats := m.Stats(); stats.Gaps != 1 || stats.Decoded != 2 {
		t.Fatalf("stats = %+v, want one gap and two decoded frames", stats)
	}
}

func TestGapOverLimitWaitsForKeyFrame(t *testing.T) {
	cfg := dpbConfig()
	cfg.MaxGap = 1
	m := impl.NewDpbRefChain(cfg)
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	if _, err := m.Decode(impl.FrameSpec{FrameNum: 14, POC: 4, Refs: []int{0}}); !errors.Is(err, impl.ErrGapTooLarge) {
		t.Fatalf("large gap error = %v, want ErrGapTooLarge", err)
	}
	if !m.WaitingForKey() {
		t.Fatalf("WaitingForKey = false, want true after a gap over the limit")
	}
	if gaps := m.Gaps(); len(gaps) != 1 || gaps[0].Count != 3 {
		t.Fatalf("gaps = %+v, want the rejected gap of three frames recorded", gaps)
	}
	if _, err := m.Decode(impl.FrameSpec{FrameNum: 15, POC: 5, Refs: []int{0}}); !errors.Is(err, impl.ErrWaitingKeyFrame) {
		t.Fatalf("frame while waiting error = %v, want ErrWaitingKeyFrame", err)
	}
	mustDecode(t, m, impl.FrameSpec{FrameNum: 15, POC: 5, KeyFrame: true})
	if m.WaitingForKey() || len(m.Gaps()) != 0 {
		t.Fatalf("key frame did not clear waiting=%v gaps=%+v", m.WaitingForKey(), m.Gaps())
	}
}

func TestSlotReusableAfterReferenceAndOutputCleared(t *testing.T) {
	m := newChain()
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	if err := m.MarkReference(0, false); err != nil {
		t.Fatalf("MarkReference failed: %v", err)
	}
	if err := m.ReleaseOutput(0); err != nil {
		t.Fatalf("ReleaseOutput failed: %v", err)
	}
	report := mustDecode(t, m, impl.FrameSpec{FrameNum: 11, POC: 2})
	if report.Slot != 0 {
		t.Fatalf("frame after release used slot %d, want the released slot 0", report.Slot)
	}
	state := mustSlot(t, m, 0)
	if state.FrameNum != 11 || !state.Decodable {
		t.Fatalf("reused slot = %+v, want frame 11", state)
	}
}

func TestUnknownReferenceMarksFrameUndecodable(t *testing.T) {
	m := newChain()
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	report := mustDecode(t, m, impl.FrameSpec{FrameNum: 11, POC: 2, Refs: []int{2}})
	if report.Decodable {
		t.Fatalf("frame with unknown reference reported decodable")
	}
	invalid := m.InvalidSubtree()
	if len(invalid) != 1 || invalid[0] != 1 {
		t.Fatalf("InvalidSubtree = %v, want [1]", invalid)
	}
	if slot, ok := m.NextOutput(); !ok || slot != 0 {
		t.Fatalf("NextOutput = %d/%v, want the key frame in slot 0", slot, ok)
	}
}

func TestDependencySubtreeBecomesInvalid(t *testing.T) {
	cfg := dpbConfig()
	cfg.MaxConceal = 4
	m := impl.NewDpbRefChain(cfg)
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	mustDecode(t, m, impl.FrameSpec{FrameNum: 11, POC: 1, Refs: []int{9}})
	mustDecode(t, m, impl.FrameSpec{FrameNum: 12, POC: 2, Refs: []int{1}})
	invalid := m.InvalidSubtree()
	if !reflect.DeepEqual(invalid, []int{1, 2}) {
		t.Fatalf("InvalidSubtree = %v, want [1 2]", invalid)
	}
	if state := mustSlot(t, m, 2); state.Decodable {
		t.Fatalf("dependent slot 2 reported decodable")
	}
	if slot, ok := m.NextOutput(); !ok || slot != 0 {
		t.Fatalf("NextOutput = %d/%v, want only slot 0", slot, ok)
	}
}

func TestConcealLimitStopsChain(t *testing.T) {
	cfg := dpbConfig()
	cfg.MaxConceal = 1
	m := impl.NewDpbRefChain(cfg)
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	mustDecode(t, m, impl.FrameSpec{FrameNum: 11, POC: 1, Refs: []int{9}})
	if _, err := m.Decode(impl.FrameSpec{FrameNum: 12, POC: 2, Refs: []int{9}}); !errors.Is(err, impl.ErrConcealLimit) {
		t.Fatalf("second concealed frame error = %v, want ErrConcealLimit", err)
	}
	if !m.WaitingForKey() {
		t.Fatalf("WaitingForKey = false, want true after the concealment limit")
	}
	if slots := m.Slots(); len(slots) != 0 {
		t.Fatalf("slots after concealment limit = %+v, want a cleared table", slots)
	}
	if stats := m.Stats(); stats.Resets != 1 {
		t.Fatalf("resets = %d, want 1", stats.Resets)
	}
}

func TestSlotsExhaustedResetsInsteadOfOverwriting(t *testing.T) {
	cfg := dpbConfig()
	cfg.Slots = 1
	m := impl.NewDpbRefChain(cfg)
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	if _, err := m.Decode(impl.FrameSpec{FrameNum: 11, POC: 1, Refs: []int{0}}); !errors.Is(err, impl.ErrSlotsExhausted) {
		t.Fatalf("exhaustion error = %v, want ErrSlotsExhausted", err)
	}
	if !m.WaitingForKey() {
		t.Fatalf("WaitingForKey = false, want true after slot exhaustion")
	}
	if slots := m.Slots(); len(slots) != 0 {
		t.Fatalf("slots after exhaustion = %+v, want the decoder state reset", slots)
	}
	if stats := m.Stats(); stats.Resets != 1 {
		t.Fatalf("resets = %d, want 1", stats.Resets)
	}
	mustDecode(t, m, impl.FrameSpec{FrameNum: 20, POC: 0, KeyFrame: true})
	if slot, ok := m.Slot(0); !ok || slot.FrameNum != 20 {
		t.Fatalf("slot after recovery = %+v/%v, want frame 20", slot, ok)
	}
}

func TestRecycleChoosesLowestRecyclableSlot(t *testing.T) {
	cfg := dpbConfig()
	cfg.Slots = 2
	m := impl.NewDpbRefChain(cfg)
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	mustDecode(t, m, impl.FrameSpec{FrameNum: 11, POC: 1, Refs: []int{0}})
	if err := m.MarkReference(1, false); err != nil {
		t.Fatalf("MarkReference failed: %v", err)
	}
	if err := m.ReleaseOutput(1); err != nil {
		t.Fatalf("ReleaseOutput failed: %v", err)
	}
	report := mustDecode(t, m, impl.FrameSpec{FrameNum: 12, POC: 2, Refs: []int{0}})
	if report.Slot != 1 {
		t.Fatalf("allocation used slot %d, want the lowest recyclable slot 1", report.Slot)
	}
	if state := mustSlot(t, m, 1); state.FrameNum != 12 {
		t.Fatalf("recycled slot holds frame %d, want 12", state.FrameNum)
	}
	if state := mustSlot(t, m, 0); state.FrameNum != 10 || !state.Reference {
		t.Fatalf("referenced slot was disturbed: %+v", state)
	}
}

func TestNextOutputFollowsDisplayOrder(t *testing.T) {
	m := newChain()
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 10, KeyFrame: true})
	mustDecode(t, m, impl.FrameSpec{FrameNum: 11, POC: 4, Refs: []int{0}})
	if slot, ok := m.NextOutput(); !ok || slot != 1 {
		t.Fatalf("NextOutput = %d/%v, want slot 1 with the smaller display order", slot, ok)
	}
	if err := m.ReleaseOutput(1); err != nil {
		t.Fatalf("ReleaseOutput failed: %v", err)
	}
	if slot, ok := m.NextOutput(); !ok || slot != 0 {
		t.Fatalf("second NextOutput = %d/%v, want slot 0", slot, ok)
	}
}

func TestMarkReferenceRejectsUnknownSlot(t *testing.T) {
	m := newChain()
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	before := m.Stats()
	if err := m.MarkReference(3, true); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("mark unknown slot error = %v, want ErrSlotNotFound", err)
	}
	if after := m.Stats(); after != before {
		t.Fatalf("stats changed from %+v to %+v after a rejected marking", before, after)
	}
	if _, ok := m.Slot(3); ok {
		t.Fatalf("Slot(3) reported occupied after a rejected marking")
	}
}

func TestReleaseOutputErrors(t *testing.T) {
	m := newChain()
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	if err := m.ReleaseOutput(0); err != nil {
		t.Fatalf("first release failed: %v", err)
	}
	if err := m.ReleaseOutput(0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("second release error = %v, want ErrInvalidRequest", err)
	}
	if err := m.ReleaseOutput(5); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("unknown slot error = %v, want ErrSlotNotFound", err)
	}
	if _, ok := m.NextOutput(); ok {
		t.Fatalf("NextOutput reported a pending frame after the only output was released")
	}
	if stats := m.Stats(); stats.Outputs != 1 {
		t.Fatalf("outputs = %d, want 1", stats.Outputs)
	}
}

func TestSnapshotRestoreContinuesFromNextAccessUnit(t *testing.T) {
	m := newChain()
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 1, KeyFrame: true})
	mustDecode(t, m, impl.FrameSpec{FrameNum: 11, POC: 2, Refs: []int{0}})
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDpbRefChain(dpbConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.NextFrameNum() != m.NextFrameNum() {
		t.Fatalf("restored cursor = %d, want %d", restored.NextFrameNum(), m.NextFrameNum())
	}
	if got, want := restored.Stats(), m.Stats(); got != want {
		t.Fatalf("restored stats = %+v, want %+v", got, want)
	}
	if got, want := restored.Slots(), m.Slots(); !reflect.DeepEqual(got, want) {
		t.Fatalf("restored slots = %+v, want %+v", got, want)
	}
	mustDecode(t, m, impl.FrameSpec{FrameNum: 14, POC: 4, Refs: []int{1}})
	mustDecode(t, restored, impl.FrameSpec{FrameNum: 14, POC: 4, Refs: []int{1}})
	if got, want := restored.Slots(), m.Slots(); !reflect.DeepEqual(got, want) {
		t.Fatalf("slots after restore diverged:\n%+v\n%+v", got, want)
	}
	if got, want := restored.Gaps(), m.Gaps(); !reflect.DeepEqual(got, want) {
		t.Fatalf("gaps after restore diverged: %+v vs %+v", got, want)
	}
}

func TestReplayIsDeterministic(t *testing.T) {
	first := newChain()
	second := newChain()
	specs := []impl.FrameSpec{
		{FrameNum: 10, POC: 0, KeyFrame: true},
		{FrameNum: 11, POC: 2, Refs: []int{0}},
		{FrameNum: 13, POC: 4, Refs: []int{1}},
		{FrameNum: 14, POC: 3, Refs: []int{2}},
	}
	for _, spec := range specs {
		mustDecode(t, first, spec)
		mustDecode(t, second, spec)
	}
	if err := first.MarkReference(3, false); err != nil {
		t.Fatalf("MarkReference failed: %v", err)
	}
	if err := second.MarkReference(3, false); err != nil {
		t.Fatalf("MarkReference failed: %v", err)
	}
	if err := first.ReleaseOutput(3); err != nil {
		t.Fatalf("ReleaseOutput failed: %v", err)
	}
	if err := second.ReleaseOutput(3); err != nil {
		t.Fatalf("ReleaseOutput failed: %v", err)
	}
	mustDecode(t, first, impl.FrameSpec{FrameNum: 16, POC: 6, Refs: []int{2}})
	mustDecode(t, second, impl.FrameSpec{FrameNum: 16, POC: 6, Refs: []int{2}})
	for i := 0; i < 2; i++ {
		leftSlot, leftOK := first.NextOutput()
		rightSlot, rightOK := second.NextOutput()
		if leftSlot != rightSlot || leftOK != rightOK {
			t.Fatalf("output cursor diverged: %d/%v vs %d/%v", leftSlot, leftOK, rightSlot, rightOK)
		}
		if err := first.ReleaseOutput(leftSlot); err != nil {
			t.Fatalf("ReleaseOutput failed: %v", err)
		}
		if err := second.ReleaseOutput(rightSlot); err != nil {
			t.Fatalf("ReleaseOutput failed: %v", err)
		}
	}
	if got, want := second.Slots(), first.Slots(); !reflect.DeepEqual(got, want) {
		t.Fatalf("slots diverged:\n%+v\n%+v", got, want)
	}
	if got, want := second.Gaps(), first.Gaps(); !reflect.DeepEqual(got, want) {
		t.Fatalf("gaps diverged: %+v vs %+v", got, want)
	}
	if got, want := second.InvalidSubtree(), first.InvalidSubtree(); !reflect.DeepEqual(got, want) {
		t.Fatalf("invalid sets diverged: %v vs %v", got, want)
	}
	if got, want := second.Stats(), first.Stats(); got != want {
		t.Fatalf("stats diverged: %+v vs %+v", got, want)
	}
}
