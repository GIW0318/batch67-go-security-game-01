package task

import (
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-av-01"
)

func FuzzDpbDecodeSnapshotRoundTrip(f *testing.F) {
	f.Fuzz(func(t *testing.T, frameNum uint64, poc int, keyFrame bool, refA int, refB int, twoRefs bool) {
		refs := []int{refA}
		if twoRefs {
			refs = append(refs, refB)
		}
		m := impl.NewDpbRefChain(impl.DpbConfig{
			Slots:        8,
			FrameNumBits: 8,
			MaxGap:       4,
			MaxConceal:   2,
		})
		_, _ = m.Decode(impl.FrameSpec{
			FrameNum: frameNum,
			POC:      poc,
			KeyFrame: keyFrame,
			Refs:     refs,
		})
		_, _ = m.NextOutput()
		_, _ = m.Slot(0)
		_ = m.Slots()
		_ = m.Gaps()
		_ = m.InvalidSubtree()
		_ = m.Stats()
		_ = m.WaitingForKey()

		data, err := m.Snapshot()
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		restored := impl.NewDpbRefChain(impl.DpbConfig{
			Slots:        8,
			FrameNumBits: 8,
			MaxGap:       4,
			MaxConceal:   2,
		})
		if err := restored.Restore(data); err != nil {
			t.Fatalf("Restore round trip: %v", err)
		}
		if !reflect.DeepEqual(restored.Slots(), m.Slots()) {
			t.Fatalf("slots mismatch after restore:\n%+v\n%+v", restored.Slots(), m.Slots())
		}
		if !reflect.DeepEqual(restored.Gaps(), m.Gaps()) {
			t.Fatalf("gaps mismatch after restore: %+v vs %+v", restored.Gaps(), m.Gaps())
		}
		if restored.Stats() != m.Stats() || restored.NextFrameNum() != m.NextFrameNum() ||
			restored.WaitingForKey() != m.WaitingForKey() {
			t.Fatalf("state mismatch after restore: stats %+v/%+v cursor %d/%d waiting %v/%v",
				restored.Stats(), m.Stats(), restored.NextFrameNum(), m.NextFrameNum(),
				restored.WaitingForKey(), m.WaitingForKey())
		}
	})
}

func FuzzDpbRestoreMalformedBytes(f *testing.F) {
	f.Add([]byte("DPBREF1"))
	f.Add([]byte("DPBREF1" + "\x00\x00\x00\x00" + `{"version":1}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		m := impl.NewDpbRefChain(dpbConfig())
		_ = m.Restore(data)
	})
}
