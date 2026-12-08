package task

import (
	"math/rand"
	"testing"
)

func BenchmarkObserveChurn(b *testing.B) {
	c := NewCodecModeRedundancy(av07AcceptCfg())
	rng := rand.New(rand.NewSource(1))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := i + 1
		f := av07ChurnFeature(id%600+120, rng)
		f.FrameID = id
		if _, err := c.Observe(f); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeSwitchStream(b *testing.B) {
	c := NewCodecModeRedundancy(av07AcceptCfg())
	rng := rand.New(rand.NewSource(2))
	// Prime decoder ordering with frame 1.
	if _, err := c.Decode(FramePacket{FrameID: 1, Mode: ModeSpeech, HasModeID: true, Payload: []byte{1}}); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := i + 2
		packet := FramePacket{
			FrameID: id, Mode: ModeSpeech, HasModeID: false,
			Payload: []byte{byte(i), byte(i >> 8), byte(rng.Intn(256))},
		}
		if _, err := c.Decode(packet); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSnapshotRestore(b *testing.B) {
	c := NewCodecModeRedundancy(ModeConfig{WindowFrames: 8, LockFrames: 4, SwitchesPerWindow: 1, RedundancyBytes: 4, ConcealLimit: 2})
	for id := 1; id <= 1000; id++ {
		f := av07ChurnFeature(id, rand.New(rand.NewSource(int64(id))))
		f.FrameID = id
		if _, err := c.Observe(f); err != nil {
			b.Fatal(err)
		}
	}
	snap, err := c.Snapshot()
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.Snapshot(); err != nil {
			b.Fatal(err)
		}
		clone := NewCodecModeRedundancy(c.Config())
		if err := clone.Restore(snap); err != nil {
			b.Fatal(err)
		}
	}
}
