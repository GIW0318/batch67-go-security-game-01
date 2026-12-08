package task

import (
	"errors"
	"math"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-av-05"
)

func basePackConfig() impl.PackConfig {
	return impl.PackConfig{BlockSize: 256, MaxBlockLen: 512, MaxOrder: 8, SegmentSize: 32, MaxSegments: 32}
}

func newPack() *impl.LpcResidualPack {
	return impl.NewLpcResidualPack(basePackConfig())
}

func highOverheadPack() *impl.LpcResidualPack {
	cfg := basePackConfig()
	cfg.SegmentSize = 8
	cfg.MaxSegments = 64
	return impl.NewLpcResidualPack(cfg)
}

func sineBlock(n int, cycles float64, amp float64) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = int32(math.Round(amp * math.Sin(2*math.Pi*cycles*float64(i)/float64(n))))
	}
	return out
}

func noiseBlock(n int, seed uint32) []int32 {
	out := make([]int32, n)
	state := seed
	for i := range out {
		state = state*1664525 + 1013904223
		out[i] = int32(state)
	}
	return out
}

func mustEncodeBlock(t *testing.T, p *impl.LpcResidualPack, index int, samples []int32) impl.EncodedBlock {
	t.Helper()
	block, err := p.EncodeBlock(index, samples)
	if err != nil {
		t.Fatalf("EncodeBlock(%d, %d samples) failed: %v", index, len(samples), err)
	}
	return block
}

func mustDecodeBlock(t *testing.T, p *impl.LpcResidualPack, block impl.EncodedBlock) []int32 {
	t.Helper()
	samples, err := p.DecodeBlock(block)
	if err != nil {
		t.Fatalf("DecodeBlock(%d) failed: %v", block.Index, err)
	}
	return samples
}

func TestEncodeValidatesBlockGeometry(t *testing.T) {
	p := newPack()
	if _, err := p.EncodeBlock(-1, sineBlock(16, 1, 100)); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative index error = %v, want ErrInvalidRequest", err)
	}
	if _, err := p.EncodeBlock(0, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty block error = %v, want ErrInvalidRequest", err)
	}
	tooLong := make([]int32, 513)
	if _, err := p.EncodeBlock(0, tooLong); !errors.Is(err, impl.ErrBlockTooLong) {
		t.Fatalf("oversized block error = %v, want ErrBlockTooLong", err)
	}
}

func TestNoiseFallsBackToRawStorage(t *testing.T) {
	p := highOverheadPack()
	samples := noiseBlock(256, 7)
	block := mustEncodeBlock(t, p, 0, samples)
	if !block.Raw {
		t.Fatalf("block = %+v, want raw storage for white noise", block)
	}
	if block.Length != 256 || block.Bytes < 256*4 {
		t.Fatalf("block length = %d bytes = %d, want 256 samples stored at full width", block.Length, block.Bytes)
	}
	if got := mustDecodeBlock(t, p, block); !reflect.DeepEqual(got, samples) {
		t.Fatalf("decoded noise block differs from the source")
	}
}

func TestSineBlockCompressesWithHigherOrder(t *testing.T) {
	p := newPack()
	samples := sineBlock(256, 8, 10000)
	block := mustEncodeBlock(t, p, 0, samples)
	if block.Raw {
		t.Fatalf("block = %+v, want a packed sine block", block)
	}
	if block.Order < 2 {
		t.Fatalf("order = %d, want at least second order for a smooth sine", block.Order)
	}
	if block.Bytes >= len(samples)*4 {
		t.Fatalf("bytes = %d, want shorter than the %d raw bytes", block.Bytes, len(samples)*4)
	}
	if got := mustDecodeBlock(t, p, block); !reflect.DeepEqual(got, samples) {
		t.Fatalf("decoded sine block differs from the source")
	}
}

func TestConstantBlockChoosesFirstOrder(t *testing.T) {
	p := newPack()
	samples := make([]int32, 128)
	for i := range samples {
		samples[i] = 1234
	}
	block := mustEncodeBlock(t, p, 0, samples)
	if block.Order != 1 {
		t.Fatalf("order = %d, want the lowest order with a zero residual", block.Order)
	}
	if block.Raw {
		t.Fatalf("constant block stored raw, want a packed block")
	}
	if got := mustDecodeBlock(t, p, block); !reflect.DeepEqual(got, samples) {
		t.Fatalf("decoded constant block differs from the source")
	}
}

func TestSilentBlockPacksWithoutGrowing(t *testing.T) {
	p := newPack()
	samples := make([]int32, 256)
	block := mustEncodeBlock(t, p, 0, samples)
	if block.Raw {
		t.Fatalf("silent block stored raw, want the packed form")
	}
	if block.Bytes >= len(samples)*4 {
		t.Fatalf("bytes = %d, want shorter than raw", block.Bytes)
	}
	if got := mustDecodeBlock(t, p, block); !reflect.DeepEqual(got, samples) {
		t.Fatalf("decoded silent block differs from the source")
	}
}

func TestSegmentParameterTableCoversAllResiduals(t *testing.T) {
	p := newPack()
	block := mustEncodeBlock(t, p, 0, sineBlock(100, 3, 8000))
	if len(block.SegmentK) != 4 {
		t.Fatalf("segment parameters = %v, want four segments of up to 32 samples", block.SegmentK)
	}
	if block.Length != 100 {
		t.Fatalf("block length = %d, want the actual short block length", block.Length)
	}
}

func TestPackedChecksumMismatchTerminatesStream(t *testing.T) {
	p := newPack()
	block := mustEncodeBlock(t, p, 0, sineBlock(128, 4, 9000))
	tampered := block
	tampered.Residuals = append([]int32(nil), block.Residuals...)
	tampered.Residuals[5]++
	if _, err := p.DecodeBlock(tampered); !errors.Is(err, impl.ErrChecksum) {
		t.Fatalf("decode error = %v, want ErrChecksum", err)
	}
	if !p.Terminated() {
		t.Fatalf("Terminated = false, want true after a checksum failure")
	}
	if err := p.Commit(block); !errors.Is(err, impl.ErrTerminated) {
		t.Fatalf("commit error = %v, want ErrTerminated", err)
	}
	if stats := p.Stats(); stats.Rejected < 1 {
		t.Fatalf("rejected = %d, want at least one", stats.Rejected)
	}
}

func TestRawChecksumMismatchTerminatesStream(t *testing.T) {
	p := highOverheadPack()
	block := mustEncodeBlock(t, p, 0, noiseBlock(64, 11))
	if !block.Raw {
		t.Fatalf("block is not raw, cannot exercise the raw checksum path")
	}
	tampered := block
	tampered.Samples = append([]int32(nil), block.Samples...)
	tampered.Samples[3]++
	if _, err := p.DecodeBlock(tampered); !errors.Is(err, impl.ErrChecksum) {
		t.Fatalf("decode error = %v, want ErrChecksum", err)
	}
	if !p.Terminated() {
		t.Fatalf("Terminated = false, want true after a raw checksum failure")
	}
}

func TestCommitEnforcesBlockOrder(t *testing.T) {
	p := newPack()
	samples := sineBlock(64, 2, 5000)
	first := mustEncodeBlock(t, p, 0, samples)
	second := mustEncodeBlock(t, p, 1, samples)
	if err := p.Commit(second); !errors.Is(err, impl.ErrCommitOrder) {
		t.Fatalf("out of order commit error = %v, want ErrCommitOrder", err)
	}
	if p.NextIndex() != 0 || len(p.Blocks()) != 0 {
		t.Fatalf("stream advanced after a rejected commit: next %d blocks %d", p.NextIndex(), len(p.Blocks()))
	}
	if err := p.Commit(first); err != nil {
		t.Fatalf("first commit failed: %v", err)
	}
	if err := p.Commit(second); err != nil {
		t.Fatalf("second commit failed: %v", err)
	}
	headers := p.Blocks()
	if len(headers) != 2 || headers[0].Index != 0 || headers[1].Index != 1 {
		t.Fatalf("headers = %+v, want blocks 0 and 1 in order", headers)
	}
}

func TestSnapshotRestoreResumesStream(t *testing.T) {
	reference := newPack()
	g := newPack()
	blocks := []impl.EncodedBlock{
		mustEncodeBlock(t, g, 0, sineBlock(64, 2, 6000)),
		mustEncodeBlock(t, g, 1, sineBlock(64, 3, 6000)),
		mustEncodeBlock(t, g, 2, sineBlock(64, 4, 6000)),
	}
	for i := 0; i < 2; i++ {
		if err := reference.Commit(blocks[i]); err != nil {
			t.Fatalf("reference commit %d failed: %v", i, err)
		}
		if err := g.Commit(blocks[i]); err != nil {
			t.Fatalf("commit %d failed: %v", i, err)
		}
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newPack()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.NextIndex() != 2 {
		t.Fatalf("restored next index = %d, want 2", restored.NextIndex())
	}
	if err := reference.Commit(blocks[2]); err != nil {
		t.Fatalf("reference commit 2 failed: %v", err)
	}
	if err := restored.Commit(blocks[2]); err != nil {
		t.Fatalf("restored commit 2 failed: %v", err)
	}
	if got, want := restored.Blocks(), reference.Blocks(); !reflect.DeepEqual(got, want) {
		t.Fatalf("headers after restore = %+v, want %+v", got, want)
	}
	if got, want := restored.Stats(), reference.Stats(); got != want {
		t.Fatalf("stats after restore = %+v, want %+v", got, want)
	}
	decoded := mustDecodeBlock(t, restored, blocks[2])
	if !reflect.DeepEqual(decoded, sineBlock(64, 4, 6000)) {
		t.Fatalf("decoded block after restore differs from the source")
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	p := newPack()
	block := mustEncodeBlock(t, p, 0, sineBlock(64, 2, 5000))
	if err := p.Commit(block); err != nil {
		t.Fatalf("commit failed: %v", err)
	}
	before := p.Stats()
	if err := p.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := p.Restore([]byte("junk")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("junk restore error = %v, want ErrBadSnapshot", err)
	}
	if p.Stats() != before || p.NextIndex() != 1 || len(p.Blocks()) != 1 {
		t.Fatalf("state changed after a rejected snapshot")
	}
	second := mustEncodeBlock(t, p, 1, sineBlock(64, 3, 5000))
	if err := p.Commit(second); err != nil {
		t.Fatalf("commit after rejected restore failed: %v", err)
	}
}

func TestEncodingIsDeterministic(t *testing.T) {
	first := newPack()
	second := newPack()
	inputs := [][]int32{
		sineBlock(128, 3, 7000),
		noiseBlock(96, 21),
		sineBlock(200, 5, 12000),
	}
	for i, samples := range inputs {
		left, err := first.EncodeBlock(i, samples)
		if err != nil {
			t.Fatalf("first encode %d failed: %v", i, err)
		}
		right, err := second.EncodeBlock(i, samples)
		if err != nil {
			t.Fatalf("second encode %d failed: %v", i, err)
		}
		if !reflect.DeepEqual(left, right) {
			t.Fatalf("block %d differs between two identical encoders", i)
		}
	}
}

func TestStatsSeparateRawAndPackedBlocks(t *testing.T) {
	p := highOverheadPack()
	sine := mustEncodeBlock(t, p, 0, sineBlock(256, 8, 10000))
	noise := mustEncodeBlock(t, p, 1, noiseBlock(256, 5))
	if err := p.Commit(sine); err != nil {
		t.Fatalf("commit sine failed: %v", err)
	}
	if err := p.Commit(noise); err != nil {
		t.Fatalf("commit noise failed: %v", err)
	}
	stats := p.Stats()
	if stats.Encoded != 2 || stats.Committed != 2 || stats.RawBlocks != 1 || stats.PackedBlocks != 1 {
		t.Fatalf("stats = %+v, want two encoded, two committed, one raw and one packed", stats)
	}
	if stats.Samples != 512 {
		t.Fatalf("samples = %d, want 512", stats.Samples)
	}
	if want := int64(sine.Bytes + noise.Bytes); stats.Bytes != want {
		t.Fatalf("bytes = %d, want %d", stats.Bytes, want)
	}
}

func TestResetStreamClearsCursorAndCounters(t *testing.T) {
	p := newPack()
	block := mustEncodeBlock(t, p, 0, sineBlock(64, 2, 5000))
	if err := p.Commit(block); err != nil {
		t.Fatalf("commit failed: %v", err)
	}
	if err := p.ResetStream(); err != nil {
		t.Fatalf("ResetStream failed: %v", err)
	}
	if p.NextIndex() != 0 || len(p.Blocks()) != 0 || p.Terminated() || p.Stats() != (impl.PackStats{}) {
		t.Fatalf("state after reset: next %d blocks %d terminated %v stats %+v", p.NextIndex(), len(p.Blocks()), p.Terminated(), p.Stats())
	}
	again := mustEncodeBlock(t, p, 0, sineBlock(64, 2, 5000))
	if err := p.Commit(again); err != nil {
		t.Fatalf("commit after reset failed: %v", err)
	}
}

func TestDecodeRejectsInvalidHeader(t *testing.T) {
	p := newPack()
	block := mustEncodeBlock(t, p, 0, sineBlock(128, 4, 9000))
	badOrder := block
	badOrder.Order = basePackConfig().MaxOrder + 1
	if _, err := p.DecodeBlock(badOrder); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("bad order error = %v, want ErrInvalidRequest", err)
	}
	if p.Terminated() {
		t.Fatalf("Terminated = true after a malformed header, want false")
	}
	badLength := block
	badLength.Length = 0
	if _, err := p.DecodeBlock(badLength); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("bad length error = %v, want ErrInvalidRequest", err)
	}
}
