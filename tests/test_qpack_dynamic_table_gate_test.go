package task

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-net-22"
)

func testQpackConfig() impl.QpackConfig {
	return impl.QpackConfig{Capacity: 4096, MaxBlockedStreams: 64}
}

func newQpackGate(cfg impl.QpackConfig) *impl.QpackDynamicTableGate {
	return impl.NewQpackDynamicTableGate(cfg)
}

func mustInsertQpack(t *testing.T, g *impl.QpackDynamicTableGate, name, value string) impl.QpackEntry {
	t.Helper()
	entry, err := g.Insert(name, value)
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}
	return entry
}

func mustBeginQpack(t *testing.T, g *impl.QpackDynamicTableGate, stream uint64) {
	t.Helper()
	if err := g.BeginBlock(stream); err != nil {
		t.Fatalf("BeginBlock(%d) failed: %v", stream, err)
	}
}

func mustEndQpack(t *testing.T, g *impl.QpackDynamicTableGate, stream uint64) {
	t.Helper()
	if err := g.EndBlock(stream); err != nil {
		t.Fatalf("EndBlock(%d) failed: %v", stream, err)
	}
}

func mustValidateQpack(t *testing.T, g *impl.QpackDynamicTableGate, stream, index uint64) {
	t.Helper()
	if err := g.ValidateRef(stream, index); err != nil {
		t.Fatalf("ValidateRef(%d, %d) failed: %v", stream, index, err)
	}
}

func mustSetDecodeQpack(t *testing.T, g *impl.QpackDynamicTableGate, count uint64) {
	t.Helper()
	if err := g.SetDecodeInsertCount(count); err != nil {
		t.Fatalf("SetDecodeInsertCount(%d) failed: %v", count, err)
	}
}

func mustSnapshotQpack(t *testing.T, g *impl.QpackDynamicTableGate) []byte {
	t.Helper()
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	return data
}

func TestDefaultsInsertAndResolve(t *testing.T) {
	g := newQpackGate(impl.QpackConfig{})
	if cfg := g.Config(); cfg.Capacity != 4096 || cfg.MaxBlockedStreams != 64 {
		t.Fatalf("Config() = %+v, want capacity 4096 and blocked ceiling 64", cfg)
	}
	if got := g.Capacity(); got != 4096 {
		t.Fatalf("Capacity() = %d, want 4096", got)
	}
	entry := mustInsertQpack(t, g, "content-type", "text/html")
	wantSize := len("content-type") + len("text/html") + 32
	if entry.Index != 0 || entry.Name != "content-type" || entry.Value != "text/html" || entry.Size != wantSize {
		t.Fatalf("entry = %+v, want index 0 with size %d", entry, wantSize)
	}
	if g.InsertCount() != 1 || g.Len() != 1 || g.UsedBytes() != wantSize {
		t.Fatalf("counts = %d/%d/%d, want 1/1/%d", g.InsertCount(), g.Len(), g.UsedBytes(), wantSize)
	}
	got, err := g.Resolve(0)
	if err != nil {
		t.Fatalf("Resolve(0) failed: %v", err)
	}
	if got != entry {
		t.Fatalf("Resolve(0) = %+v, want %+v", got, entry)
	}
	stats := g.Stats()
	if stats.Inserted != 1 || stats.Entries != 1 || stats.Capacity != 4096 || stats.InsertCount != 1 || stats.DecodeCount != 0 {
		t.Fatalf("Stats() = %+v, want one live entry and decode watermark zero", stats)
	}
}

func TestInsertAccountsSizeAndIndices(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	first := mustInsertQpack(t, g, "a", "bb")
	second := mustInsertQpack(t, g, "ccc", "")
	if first.Index != 0 || first.Size != 35 {
		t.Fatalf("first entry = %+v, want index 0 size 35", first)
	}
	if second.Index != 1 || second.Size != 35 {
		t.Fatalf("second entry = %+v, want index 1 size 35", second)
	}
	if g.InsertCount() != 2 || g.Len() != 2 || g.UsedBytes() != 70 {
		t.Fatalf("counts = %d/%d/%d, want 2/2/70", g.InsertCount(), g.Len(), g.UsedBytes())
	}
	stats := g.Stats()
	if stats.Inserted != 2 || stats.Evicted != 0 || stats.Entries != 2 || stats.UsedBytes != 70 {
		t.Fatalf("Stats() = %+v, want two live entries and no evictions", stats)
	}
}

func TestResolveOutOfRangeRejected(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	if _, err := g.Resolve(0); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("Resolve(0) on empty table error = %v, want ErrIndexOutOfRange", err)
	}
	mustInsertQpack(t, g, "a", "b")
	if _, err := g.Resolve(1); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("Resolve(1) error = %v, want ErrIndexOutOfRange", err)
	}
	if _, err := g.Resolve(0); err != nil {
		t.Fatalf("Resolve(0) after valid insert failed: %v", err)
	}
	if g.InsertCount() != 1 || g.Len() != 1 {
		t.Fatalf("counts after rejected resolutions = %d/%d, want 1/1", g.InsertCount(), g.Len())
	}
}

func TestCapacityEvictsOldestFirst(t *testing.T) {
	const entrySize = 1024
	value := strings.Repeat("x", entrySize-32-1)
	g := newQpackGate(testQpackConfig())
	for _, name := range []string{"a", "b", "c", "d"} {
		entry := mustInsertQpack(t, g, name, value)
		if entry.Size != entrySize {
			t.Fatalf("entry %q size = %d, want %d", name, entry.Size, entrySize)
		}
	}
	if g.UsedBytes() != 4096 || g.Len() != 4 {
		t.Fatalf("table before eviction = %d bytes/%d entries, want 4096/4", g.UsedBytes(), g.Len())
	}
	fifth := mustInsertQpack(t, g, "e", value)
	if fifth.Index != 4 {
		t.Fatalf("fifth index = %d, want 4", fifth.Index)
	}
	if g.Len() != 4 || g.UsedBytes() != 4096 {
		t.Fatalf("table after eviction = %d bytes/%d entries, want 4096/4", g.UsedBytes(), g.Len())
	}
	if _, err := g.Resolve(0); !errors.Is(err, impl.ErrEntryEvicted) {
		t.Fatalf("Resolve(0) error = %v, want ErrEntryEvicted", err)
	}
	for i := uint64(1); i <= 4; i++ {
		if _, err := g.Resolve(i); err != nil {
			t.Fatalf("Resolve(%d) failed: %v", i, err)
		}
	}
	if got := g.Stats().Evicted; got != 1 {
		t.Fatalf("Stats().Evicted = %d, want 1", got)
	}
}

func TestEvictionMultipleOrder(t *testing.T) {
	const entrySize = 2048
	value := strings.Repeat("y", entrySize-32-1)
	g := newQpackGate(testQpackConfig())
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		mustInsertQpack(t, g, name, value)
	}
	if g.InsertCount() != 5 || g.Len() != 2 || g.UsedBytes() != 4096 {
		t.Fatalf("counts = %d/%d/%d, want 5/2/4096", g.InsertCount(), g.Len(), g.UsedBytes())
	}
	for i := uint64(0); i < 3; i++ {
		if _, err := g.Resolve(i); !errors.Is(err, impl.ErrEntryEvicted) {
			t.Fatalf("Resolve(%d) error = %v, want ErrEntryEvicted", i, err)
		}
	}
	for i := uint64(3); i < 5; i++ {
		if _, err := g.Resolve(i); err != nil {
			t.Fatalf("Resolve(%d) failed: %v", i, err)
		}
	}
	if got := g.Stats().Evicted; got != 3 {
		t.Fatalf("Stats().Evicted = %d, want 3", got)
	}
}

func TestSetCapacityShrinkAndInvalid(t *testing.T) {
	const entrySize = 1024
	value := strings.Repeat("z", entrySize-32-1)
	g := newQpackGate(testQpackConfig())
	for _, name := range []string{"a", "b", "c", "d"} {
		mustInsertQpack(t, g, name, value)
	}
	if err := g.SetCapacity(2048); err != nil {
		t.Fatalf("SetCapacity(2048) failed: %v", err)
	}
	if g.Capacity() != 2048 || g.Len() != 2 || g.UsedBytes() != 2048 {
		t.Fatalf("shrunk table = %d/%d/%d, want 2048/2/2048", g.Capacity(), g.Len(), g.UsedBytes())
	}
	for i := uint64(0); i < 2; i++ {
		if _, err := g.Resolve(i); !errors.Is(err, impl.ErrEntryEvicted) {
			t.Fatalf("Resolve(%d) after shrink error = %v, want ErrEntryEvicted", i, err)
		}
	}
	for i := uint64(2); i < 4; i++ {
		if _, err := g.Resolve(i); err != nil {
			t.Fatalf("Resolve(%d) after shrink failed: %v", i, err)
		}
	}
	if err := g.SetCapacity(4097); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("SetCapacity(4097) error = %v, want ErrInvalidCapacity", err)
	}
	if err := g.SetCapacity(-1); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("SetCapacity(-1) error = %v, want ErrInvalidCapacity", err)
	}
	if g.Capacity() != 2048 || g.Len() != 2 {
		t.Fatalf("state after invalid capacity = %d/%d, want 2048/2", g.Capacity(), g.Len())
	}
	if err := g.SetCapacity(0); err != nil {
		t.Fatalf("SetCapacity(0) failed: %v", err)
	}
	if g.Capacity() != 0 || g.Len() != 0 || g.UsedBytes() != 0 {
		t.Fatalf("zero-capacity table = %d/%d/%d, want 0/0/0", g.Capacity(), g.Len(), g.UsedBytes())
	}
	if _, err := g.Insert("x", "y"); !errors.Is(err, impl.ErrEntryTooLarge) {
		t.Fatalf("Insert into zero-capacity table error = %v, want ErrEntryTooLarge", err)
	}
	if g.InsertCount() != 4 {
		t.Fatalf("InsertCount() = %d, want 4 after rejected insert", g.InsertCount())
	}
	if err := g.SetCapacity(4096); err != nil {
		t.Fatalf("SetCapacity(4096) failed: %v", err)
	}
	entry := mustInsertQpack(t, g, "n", "v")
	if entry.Index != 4 {
		t.Fatalf("entry after capacity restore index = %d, want 4", entry.Index)
	}
}

func TestEntryTooLargeRejected(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	oversized := strings.Repeat("x", 4064)
	if _, err := g.Insert("a", oversized); !errors.Is(err, impl.ErrEntryTooLarge) {
		t.Fatalf("oversized Insert error = %v, want ErrEntryTooLarge", err)
	}
	if g.InsertCount() != 0 || g.Len() != 0 || g.UsedBytes() != 0 {
		t.Fatalf("state after oversized insert = %d/%d/%d, want 0/0/0", g.InsertCount(), g.Len(), g.UsedBytes())
	}
	stats := g.Stats()
	if stats.Inserted != 0 || stats.Evicted != 0 || stats.Rejected != 1 {
		t.Fatalf("Stats() after oversized insert = %+v, want one rejection and no insert", stats)
	}
	exact := strings.Repeat("x", 4063)
	entry := mustInsertQpack(t, g, "a", exact)
	if entry.Size != 4096 || entry.Index != 0 {
		t.Fatalf("exact-capacity entry = %+v, want index 0 size 4096", entry)
	}
}

func TestExactCapacityBoundary(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	exact := strings.Repeat("x", 4063)
	first := mustInsertQpack(t, g, "a", exact)
	if first.Size != 4096 || g.UsedBytes() != 4096 || g.Len() != 1 {
		t.Fatalf("exact entry = %+v used=%d len=%d, want size 4096 used 4096 len 1", first, g.UsedBytes(), g.Len())
	}
	second := mustInsertQpack(t, g, "b", "vv")
	if second.Index != 1 || second.Size != 35 {
		t.Fatalf("second entry = %+v, want index 1 size 35", second)
	}
	if _, err := g.Resolve(0); !errors.Is(err, impl.ErrEntryEvicted) {
		t.Fatalf("Resolve(0) error = %v, want ErrEntryEvicted", err)
	}
	if _, err := g.Resolve(1); err != nil {
		t.Fatalf("Resolve(1) failed: %v", err)
	}
	if g.Len() != 1 || g.UsedBytes() != 35 {
		t.Fatalf("table after boundary eviction = %d/%d, want 1/35", g.Len(), g.UsedBytes())
	}
}

func TestEmptyHeaderNameRejected(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	if _, err := g.Insert("", "value"); !errors.Is(err, impl.ErrInvalidHeader) {
		t.Fatalf("empty-name Insert error = %v, want ErrInvalidHeader", err)
	}
	if g.InsertCount() != 0 || g.Len() != 0 || g.UsedBytes() != 0 {
		t.Fatalf("state after empty name = %d/%d/%d, want 0/0/0", g.InsertCount(), g.Len(), g.UsedBytes())
	}
	entry := mustInsertQpack(t, g, "x", "")
	if entry.Index != 0 || entry.Size != 33 {
		t.Fatalf("empty-value entry = %+v, want index 0 size 33", entry)
	}
	stats := g.Stats()
	if stats.Inserted != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one insert and one rejection", stats)
	}
}

func TestZeroCapacityRejectsInsert(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	if err := g.SetCapacity(0); err != nil {
		t.Fatalf("SetCapacity(0) failed: %v", err)
	}
	if g.Capacity() != 0 {
		t.Fatalf("Capacity() = %d, want 0", g.Capacity())
	}
	if _, err := g.Insert("a", "b"); !errors.Is(err, impl.ErrEntryTooLarge) {
		t.Fatalf("Insert with zero capacity error = %v, want ErrEntryTooLarge", err)
	}
	if g.InsertCount() != 0 || g.Len() != 0 || g.UsedBytes() != 0 {
		t.Fatalf("state at zero capacity = %d/%d/%d, want 0/0/0", g.InsertCount(), g.Len(), g.UsedBytes())
	}
	if err := g.SetCapacity(64); err != nil {
		t.Fatalf("SetCapacity(64) failed: %v", err)
	}
	entry := mustInsertQpack(t, g, "a", "b")
	if entry.Size != 34 || g.UsedBytes() != 34 || g.Len() != 1 {
		t.Fatalf("entry after capacity raise = %+v used=%d len=%d, want size 34 used 34 len 1", entry, g.UsedBytes(), g.Len())
	}
}

func TestBlockedStreamCap64(t *testing.T) {
	cfg := impl.QpackConfig{Capacity: 4096, MaxBlockedStreams: 100}
	g := newQpackGate(cfg)
	if got := g.Config().MaxBlockedStreams; got != 64 {
		t.Fatalf("effective blocked ceiling = %d, want 64", got)
	}
	for stream := uint64(1); stream <= 64; stream++ {
		mustBeginQpack(t, g, stream)
	}
	if got := g.BlockedCount(); got != 64 {
		t.Fatalf("BlockedCount() = %d, want 64", got)
	}
	stats := g.Stats()
	if stats.BlockedStreams != 64 || stats.PeakBlocked != 64 {
		t.Fatalf("Stats() = %+v, want 64 blocked streams at the peak", stats)
	}
	if err := g.BeginBlock(65); !errors.Is(err, impl.ErrBlockedStreamLimit) {
		t.Fatalf("BeginBlock(65) error = %v, want ErrBlockedStreamLimit", err)
	}
	if got := g.BlockedCount(); got != 64 {
		t.Fatalf("BlockedCount() after limit = %d, want 64", got)
	}
}

func TestBeginBlockDuplicateAndInvalid(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	if err := g.BeginBlock(0); !errors.Is(err, impl.ErrInvalidStream) {
		t.Fatalf("BeginBlock(0) error = %v, want ErrInvalidStream", err)
	}
	mustBeginQpack(t, g, 7)
	if err := g.BeginBlock(7); !errors.Is(err, impl.ErrBlockOpen) {
		t.Fatalf("duplicate BeginBlock(7) error = %v, want ErrBlockOpen", err)
	}
	if got := g.BlockedCount(); got != 1 {
		t.Fatalf("BlockedCount() = %d, want 1", got)
	}
	mustBeginQpack(t, g, 8)
	mustEndQpack(t, g, 7)
	mustBeginQpack(t, g, 7)
	if got := g.BlockedCount(); got != 2 {
		t.Fatalf("BlockedCount() after reopen = %d, want 2", got)
	}
}

func TestEndBlockReleasesSlot(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	for stream := uint64(1); stream <= 64; stream++ {
		mustBeginQpack(t, g, stream)
	}
	mustEndQpack(t, g, 33)
	if got := g.BlockedCount(); got != 63 {
		t.Fatalf("BlockedCount() after release = %d, want 63", got)
	}
	mustBeginQpack(t, g, 100)
	if got := g.BlockedCount(); got != 64 {
		t.Fatalf("BlockedCount() after refill = %d, want 64", got)
	}
	if err := g.EndBlock(999); !errors.Is(err, impl.ErrBlockNotOpen) {
		t.Fatalf("EndBlock(999) error = %v, want ErrBlockNotOpen", err)
	}
	if err := g.EndBlock(33); !errors.Is(err, impl.ErrBlockNotOpen) {
		t.Fatalf("second EndBlock(33) error = %v, want ErrBlockNotOpen", err)
	}
	if err := g.EndBlock(0); !errors.Is(err, impl.ErrInvalidStream) {
		t.Fatalf("EndBlock(0) error = %v, want ErrInvalidStream", err)
	}
	if got := g.BlockedCount(); got != 64 {
		t.Fatalf("BlockedCount() after rejected releases = %d, want 64", got)
	}
}

func TestValidateRefDuplicateIndexRejected(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	for i := 0; i < 3; i++ {
		mustInsertQpack(t, g, fmt.Sprintf("h%d", i), fmt.Sprintf("v%d", i))
	}
	mustSetDecodeQpack(t, g, 3)
	mustBeginQpack(t, g, 1)
	mustValidateQpack(t, g, 1, 0)
	if err := g.ValidateRef(1, 0); !errors.Is(err, impl.ErrDuplicateIndex) {
		t.Fatalf("duplicate ValidateRef error = %v, want ErrDuplicateIndex", err)
	}
	stats := g.Stats()
	if stats.DuplicateRefs != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one duplicate rejection", stats)
	}
	mustValidateQpack(t, g, 1, 1)
	if got := g.BlockedCount(); got != 1 {
		t.Fatalf("BlockedCount() = %d, want 1", got)
	}
}

func TestValidateRefOutOfRangeRejected(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	mustInsertQpack(t, g, "a", "1")
	mustInsertQpack(t, g, "b", "2")
	mustSetDecodeQpack(t, g, 2)
	mustBeginQpack(t, g, 1)
	if err := g.ValidateRef(1, 2); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("ValidateRef at InsertCount error = %v, want ErrIndexOutOfRange", err)
	}
	if err := g.ValidateRef(1, 1000); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("ValidateRef far out of range error = %v, want ErrIndexOutOfRange", err)
	}
	stats := g.Stats()
	if stats.OutOfRangeRefs != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two out-of-range rejections", stats)
	}
	mustValidateQpack(t, g, 1, 1)
}

func TestValidateRefEvictedRejected(t *testing.T) {
	const entrySize = 1024
	value := strings.Repeat("q", entrySize-32-1)
	g := newQpackGate(testQpackConfig())
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		mustInsertQpack(t, g, name, value)
	}
	mustSetDecodeQpack(t, g, 5)
	mustBeginQpack(t, g, 1)
	if err := g.ValidateRef(1, 0); !errors.Is(err, impl.ErrEntryEvicted) {
		t.Fatalf("ValidateRef evicted index error = %v, want ErrEntryEvicted", err)
	}
	stats := g.Stats()
	if stats.EvictedRefs != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one evicted-reference rejection", stats)
	}
	mustValidateQpack(t, g, 1, 4)
	if _, err := g.Resolve(0); !errors.Is(err, impl.ErrEntryEvicted) {
		t.Fatalf("Resolve(0) error = %v, want ErrEntryEvicted", err)
	}
	if _, err := g.Resolve(5); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("Resolve(5) error = %v, want ErrIndexOutOfRange", err)
	}
}

func TestValidateRefNotYetDecoded(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	for i := 0; i < 3; i++ {
		mustInsertQpack(t, g, fmt.Sprintf("n%d", i), fmt.Sprintf("v%d", i))
	}
	mustBeginQpack(t, g, 1)
	if err := g.ValidateRef(1, 0); !errors.Is(err, impl.ErrRefNotReady) {
		t.Fatalf("ValidateRef before decode error = %v, want ErrRefNotReady", err)
	}
	if g.Ready(0) {
		t.Fatal("Ready(0) = true before decode watermark advanced")
	}
	mustSetDecodeQpack(t, g, 2)
	if !g.Ready(0) || !g.Ready(1) || g.Ready(2) || g.Ready(3) {
		t.Fatalf("Ready() = %v/%v/%v/%v, want true/true/false/false", g.Ready(0), g.Ready(1), g.Ready(2), g.Ready(3))
	}
	mustValidateQpack(t, g, 1, 0)
	if err := g.ValidateRef(1, 2); !errors.Is(err, impl.ErrRefNotReady) {
		t.Fatalf("ValidateRef index 2 before decode error = %v, want ErrRefNotReady", err)
	}
	if got := g.Stats().NotReadyRefs; got != 2 {
		t.Fatalf("Stats().NotReadyRefs = %d, want 2", got)
	}
	mustSetDecodeQpack(t, g, 3)
	mustValidateQpack(t, g, 1, 2)
}

func TestValidateRefRequiresOpenBlock(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	if err := g.ValidateRef(1, 0); !errors.Is(err, impl.ErrBlockNotOpen) {
		t.Fatalf("ValidateRef without block error = %v, want ErrBlockNotOpen", err)
	}
	mustInsertQpack(t, g, "a", "b")
	mustSetDecodeQpack(t, g, 1)
	mustBeginQpack(t, g, 1)
	mustEndQpack(t, g, 1)
	if err := g.ValidateRef(1, 0); !errors.Is(err, impl.ErrBlockNotOpen) {
		t.Fatalf("ValidateRef after EndBlock error = %v, want ErrBlockNotOpen", err)
	}
}

func TestDuplicateAndOutOfRangeRejection100Percent(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	for i := 0; i < 5; i++ {
		mustInsertQpack(t, g, fmt.Sprintf("d%d", i), fmt.Sprintf("v%d", i))
	}
	mustSetDecodeQpack(t, g, 5)
	mustBeginQpack(t, g, 1)
	mustValidateQpack(t, g, 1, 0)
	duplicates := 0
	outOfRange := 0
	accepted := 0
	for i := 0; i < 100; i++ {
		if i%2 == 0 {
			err := g.ValidateRef(1, 0)
			if errors.Is(err, impl.ErrDuplicateIndex) {
				duplicates++
			} else if err == nil {
				accepted++
			} else {
				t.Fatalf("duplicate case %d error = %v, want ErrDuplicateIndex", i, err)
			}
			continue
		}
		err := g.ValidateRef(1, uint64(5+i))
		if errors.Is(err, impl.ErrIndexOutOfRange) {
			outOfRange++
		} else if err == nil {
			accepted++
		} else {
			t.Fatalf("out-of-range case %d error = %v, want ErrIndexOutOfRange", i, err)
		}
	}
	if duplicates != 50 || outOfRange != 50 || accepted != 0 {
		t.Fatalf("rejections duplicate=%d out-of-range=%d accepted=%d, want 50/50/0", duplicates, outOfRange, accepted)
	}
	stats := g.Stats()
	if stats.DuplicateRefs != 50 || stats.OutOfRangeRefs != 50 || stats.Rejected != 100 {
		t.Fatalf("Stats() = %+v, want 50 duplicate, 50 out-of-range and 100 rejected", stats)
	}
	mustValidateQpack(t, g, 1, 1)
}

func TestDuplicateIndexPerBlockIndependent(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	mustInsertQpack(t, g, "a", "1")
	mustInsertQpack(t, g, "b", "2")
	mustSetDecodeQpack(t, g, 2)
	mustBeginQpack(t, g, 1)
	mustValidateQpack(t, g, 1, 0)
	mustValidateQpack(t, g, 1, 1)
	mustEndQpack(t, g, 1)
	mustBeginQpack(t, g, 2)
	mustValidateQpack(t, g, 2, 1)
	mustValidateQpack(t, g, 2, 0)
	if err := g.ValidateRef(2, 0); !errors.Is(err, impl.ErrDuplicateIndex) {
		t.Fatalf("second block duplicate error = %v, want ErrDuplicateIndex", err)
	}
}

func TestDecodeInsertCountMonotonic(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	for i := 0; i < 3; i++ {
		mustInsertQpack(t, g, fmt.Sprintf("m%d", i), fmt.Sprintf("v%d", i))
	}
	mustSetDecodeQpack(t, g, 2)
	if err := g.SetDecodeInsertCount(1); !errors.Is(err, impl.ErrDecodeOrder) {
		t.Fatalf("regressing decode count error = %v, want ErrDecodeOrder", err)
	}
	if got := g.DecodeInsertCount(); got != 2 {
		t.Fatalf("DecodeInsertCount() = %d, want 2", got)
	}
	mustSetDecodeQpack(t, g, 2)
	if err := g.SetDecodeInsertCount(4); !errors.Is(err, impl.ErrDecodeOrder) {
		t.Fatalf("decode count above InsertCount error = %v, want ErrDecodeOrder", err)
	}
	if got := g.DecodeInsertCount(); got != 2 {
		t.Fatalf("DecodeInsertCount() after overrun = %d, want 2", got)
	}
	mustSetDecodeQpack(t, g, 3)
	if got := g.DecodeInsertCount(); got != 3 {
		t.Fatalf("DecodeInsertCount() = %d, want 3", got)
	}
}

func TestReadyTracksDecodeAndEviction(t *testing.T) {
	const entrySize = 2048
	value := strings.Repeat("r", entrySize-32-1)
	g := newQpackGate(testQpackConfig())
	for _, name := range []string{"a", "b", "c"} {
		mustInsertQpack(t, g, name, value)
	}
	if g.Len() != 2 || g.InsertCount() != 3 {
		t.Fatalf("table = %d entries with %d inserts, want 2/3", g.Len(), g.InsertCount())
	}
	mustSetDecodeQpack(t, g, 3)
	if g.Ready(0) || !g.Ready(1) || !g.Ready(2) || g.Ready(3) {
		t.Fatalf("Ready() = %v/%v/%v/%v, want false/true/true/false", g.Ready(0), g.Ready(1), g.Ready(2), g.Ready(3))
	}
	if _, err := g.Resolve(0); !errors.Is(err, impl.ErrEntryEvicted) {
		t.Fatalf("Resolve(0) error = %v, want ErrEntryEvicted", err)
	}
	for i := uint64(1); i <= 2; i++ {
		if _, err := g.Resolve(i); err != nil {
			t.Fatalf("Resolve(%d) failed: %v", i, err)
		}
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	for i := 0; i < 3; i++ {
		mustInsertQpack(t, g, fmt.Sprintf("h%d", i), fmt.Sprintf("v%d", i))
	}
	mustSetDecodeQpack(t, g, 2)
	mustBeginQpack(t, g, 9)
	mustValidateQpack(t, g, 9, 0)
	before := g.Stats()
	used := g.UsedBytes()
	data := mustSnapshotQpack(t, g)
	if len(data) == 0 {
		t.Fatal("Snapshot() returned no bytes")
	}
	restored := newQpackGate(impl.QpackConfig{Capacity: 128, MaxBlockedStreams: 8})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if restored.Capacity() != 4096 || restored.InsertCount() != 3 || restored.Len() != 3 || restored.UsedBytes() != used {
		t.Fatalf("restored table = %d/%d/%d/%d, want 4096/3/3/%d",
			restored.Capacity(), restored.InsertCount(), restored.Len(), restored.UsedBytes(), used)
	}
	if restored.DecodeInsertCount() != 2 || restored.BlockedCount() != 1 {
		t.Fatalf("restored watermarks = decode %d blocked %d, want 2/1", restored.DecodeInsertCount(), restored.BlockedCount())
	}
	if got := restored.Stats(); !reflect.DeepEqual(got, before) {
		t.Fatalf("restored Stats() = %+v, want %+v", got, before)
	}
	if err := restored.ValidateRef(9, 0); !errors.Is(err, impl.ErrDuplicateIndex) {
		t.Fatalf("restored duplicate ref error = %v, want ErrDuplicateIndex", err)
	}
	mustValidateQpack(t, restored, 9, 1)
	mustEndQpack(t, restored, 9)
	entry := mustInsertQpack(t, restored, "next", "value")
	if entry.Index != 3 {
		t.Fatalf("entry after restore index = %d, want 3", entry.Index)
	}
}

func TestRestoreCorruptSnapshotAtomicRollback(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	mustInsertQpack(t, g, "a", "1")
	mustInsertQpack(t, g, "b", "2")
	mustSetDecodeQpack(t, g, 2)
	mustBeginQpack(t, g, 1)
	mustValidateQpack(t, g, 1, 0)
	good := mustSnapshotQpack(t, g)
	mustInsertQpack(t, g, "c", "3")
	mustBeginQpack(t, g, 2)
	mustValidateQpack(t, g, 2, 1)
	beforeStats := g.Stats()
	beforeCount := g.InsertCount()
	beforeLen := g.Len()
	beforeBlocked := g.BlockedCount()
	corrupt := append([]byte(nil), good...)
	corrupt[len(corrupt)/2] ^= 0xff
	if err := g.Restore(corrupt); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	if got := g.Stats(); !reflect.DeepEqual(got, beforeStats) {
		t.Fatalf("Stats() after failed restore = %+v, want %+v", got, beforeStats)
	}
	if g.InsertCount() != beforeCount || g.Len() != beforeLen || g.BlockedCount() != beforeBlocked {
		t.Fatalf("state after failed restore = %d/%d/%d, want %d/%d/%d",
			g.InsertCount(), g.Len(), g.BlockedCount(), beforeCount, beforeLen, beforeBlocked)
	}
	if err := g.ValidateRef(1, 0); !errors.Is(err, impl.ErrDuplicateIndex) {
		t.Fatalf("block 1 ledger after failed restore error = %v, want ErrDuplicateIndex", err)
	}
	if err := g.ValidateRef(2, 1); !errors.Is(err, impl.ErrDuplicateIndex) {
		t.Fatalf("block 2 ledger after failed restore error = %v, want ErrDuplicateIndex", err)
	}
	if _, err := g.Resolve(2); err != nil {
		t.Fatalf("Resolve(2) after failed restore: %v", err)
	}
}

func TestRestoreTruncatedOrEmptyRejected(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	mustInsertQpack(t, g, "a", "b")
	mustSetDecodeQpack(t, g, 1)
	mustBeginQpack(t, g, 1)
	good := mustSnapshotQpack(t, g)
	beforeStats := g.Stats()
	bad := [][]byte{
		nil,
		{},
		[]byte("not-a-snapshot"),
		good[:len(good)/2],
	}
	for i, payload := range bad {
		if err := g.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore case %d error = %v, want ErrBadSnapshot", i, err)
		}
		if got := g.Stats(); !reflect.DeepEqual(got, beforeStats) {
			t.Fatalf("case %d Stats() = %+v, want %+v", i, got, beforeStats)
		}
		if g.InsertCount() != 1 || g.Len() != 1 || g.BlockedCount() != 1 {
			t.Fatalf("case %d state = %d/%d/%d, want 1/1/1", i, g.InsertCount(), g.Len(), g.BlockedCount())
		}
	}
}

func TestRestoreReplacesState(t *testing.T) {
	source := newQpackGate(testQpackConfig())
	srcEntry := mustInsertQpack(t, source, "src", "one")
	mustSetDecodeQpack(t, source, 1)
	mustBeginQpack(t, source, 5)
	beforeStats := source.Stats()
	data := mustSnapshotQpack(t, source)

	target := newQpackGate(impl.QpackConfig{Capacity: 1024, MaxBlockedStreams: 8})
	mustInsertQpack(t, target, "old", "value")
	mustBeginQpack(t, target, 7)
	if err := target.Restore(data); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if target.Capacity() != 4096 || target.InsertCount() != 1 || target.Len() != 1 {
		t.Fatalf("target table = %d/%d/%d, want 4096/1/1", target.Capacity(), target.InsertCount(), target.Len())
	}
	if got := target.UsedBytes(); got != srcEntry.Size {
		t.Fatalf("target UsedBytes() = %d, want %d", got, srcEntry.Size)
	}
	entry, err := target.Resolve(0)
	if err != nil || entry != srcEntry {
		t.Fatalf("Resolve(0) = %+v/%v, want %+v", entry, err, srcEntry)
	}
	if _, err := target.Resolve(1); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("Resolve(1) after replace error = %v, want ErrIndexOutOfRange", err)
	}
	if got := target.BlockedCount(); got != 1 {
		t.Fatalf("BlockedCount() after replace = %d, want 1", got)
	}
	if got := target.Stats(); !reflect.DeepEqual(got, beforeStats) {
		t.Fatalf("target Stats() = %+v, want %+v", got, beforeStats)
	}
	if err := target.EndBlock(7); !errors.Is(err, impl.ErrBlockNotOpen) {
		t.Fatalf("EndBlock(7) after replace error = %v, want ErrBlockNotOpen", err)
	}
	mustValidateQpack(t, target, 5, 0)
	mustEndQpack(t, target, 5)
	next := mustInsertQpack(t, target, "new", "v")
	if next.Index != 1 {
		t.Fatalf("entry after replace index = %d, want 1", next.Index)
	}
}

func TestConcurrentInsertResolve128(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	const workers = 128
	type outcome struct {
		entry      impl.QpackEntry
		insertErr  error
		resolved   impl.QpackEntry
		resolveErr error
	}
	results := make(chan outcome, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			entry, err := g.Insert(fmt.Sprintf("k%03d", i), fmt.Sprintf("v%03d", i))
			if err != nil {
				results <- outcome{insertErr: err}
				return
			}
			resolved, resolveErr := g.Resolve(entry.Index)
			results <- outcome{entry: entry, resolved: resolved, resolveErr: resolveErr}
		}(i)
	}
	wg.Wait()
	close(results)

	seen := make(map[uint64]bool, workers)
	for result := range results {
		if result.insertErr != nil {
			t.Fatalf("concurrent Insert failed: %v", result.insertErr)
		}
		if seen[result.entry.Index] {
			t.Fatalf("duplicate absolute index %d", result.entry.Index)
		}
		seen[result.entry.Index] = true
		if result.resolveErr != nil {
			if !errors.Is(result.resolveErr, impl.ErrEntryEvicted) {
				t.Fatalf("concurrent Resolve(%d) error = %v, want success or ErrEntryEvicted", result.entry.Index, result.resolveErr)
			}
			continue
		}
		if result.resolved != result.entry {
			t.Fatalf("concurrent Resolve(%d) = %+v, want %+v", result.entry.Index, result.resolved, result.entry)
		}
	}
	if len(seen) != workers || g.InsertCount() != workers {
		t.Fatalf("unique indices/insert count = %d/%d, want %d/%d", len(seen), g.InsertCount(), workers, workers)
	}
	stats := g.Stats()
	if stats.Inserted != workers || stats.Evicted != 26 || stats.Entries != 102 {
		t.Fatalf("Stats() = %+v, want 128 inserts, 26 evictions and 102 live entries", stats)
	}
	if g.Len() != 102 || g.UsedBytes() != 4080 {
		t.Fatalf("table = %d entries/%d bytes, want 102/4080", g.Len(), g.UsedBytes())
	}
	for i := uint64(0); i < 26; i++ {
		if _, err := g.Resolve(i); !errors.Is(err, impl.ErrEntryEvicted) {
			t.Fatalf("Resolve(%d) = %v, want ErrEntryEvicted", i, err)
		}
	}
	for i := uint64(26); i < workers; i++ {
		if _, err := g.Resolve(i); err != nil {
			t.Fatalf("Resolve(%d) after concurrent inserts failed: %v", i, err)
		}
	}
}

func TestConcurrentBlockedCap64(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	const workers = 128
	type outcome struct {
		stream uint64
		err    error
	}
	start := make(chan struct{})
	results := make(chan outcome, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			stream := uint64(i + 1)
			<-start
			results <- outcome{stream: stream, err: g.BeginBlock(stream)}
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)

	opened := make([]uint64, 0, 64)
	limited := 0
	other := 0
	for result := range results {
		switch {
		case result.err == nil:
			opened = append(opened, result.stream)
		case errors.Is(result.err, impl.ErrBlockedStreamLimit):
			limited++
		default:
			other++
		}
	}
	if len(opened) != 64 || limited != 64 || other != 0 {
		t.Fatalf("opens=%d limited=%d other=%d, want 64/64/0", len(opened), limited, other)
	}
	if got := g.BlockedCount(); got != 64 {
		t.Fatalf("BlockedCount() = %d, want 64", got)
	}
	if got := g.Stats().PeakBlocked; got != 64 {
		t.Fatalf("Stats().PeakBlocked = %d, want 64", got)
	}
	for _, stream := range opened {
		mustEndQpack(t, g, stream)
	}
	if got := g.BlockedCount(); got != 0 {
		t.Fatalf("BlockedCount() after releases = %d, want 0", got)
	}
	mustBeginQpack(t, g, 1000)
}

func TestConcurrentDecodeAndValidate(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	const workers = 64
	for i := 0; i < workers; i++ {
		mustInsertQpack(t, g, fmt.Sprintf("k%02d", i), "v")
	}
	mustSetDecodeQpack(t, g, workers)

	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			stream := uint64(i + 1)
			if err := g.SetDecodeInsertCount(workers); err != nil {
				errs <- err
				return
			}
			if err := g.BeginBlock(stream); err != nil {
				errs <- err
				return
			}
			if err := g.ValidateRef(stream, uint64(i)); err != nil {
				errs <- err
				return
			}
			if err := g.ValidateRef(stream, uint64((i+1)%workers)); err != nil {
				errs <- err
				return
			}
			errs <- g.EndBlock(stream)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent decode/validate failed: %v", err)
		}
	}
	if got := g.BlockedCount(); got != 0 {
		t.Fatalf("BlockedCount() = %d, want 0", got)
	}
	if g.InsertCount() != workers || g.DecodeInsertCount() != workers {
		t.Fatalf("watermarks = %d/%d, want %d/%d", g.InsertCount(), g.DecodeInsertCount(), workers, workers)
	}
	stats := g.Stats()
	if stats.DuplicateRefs != 0 || stats.Rejected != 0 || stats.Inserted != workers {
		t.Fatalf("Stats() = %+v, want no duplicate or rejected validations", stats)
	}
}

func TestInsertResolveP99Under5ms(t *testing.T) {
	g := newQpackGate(testQpackConfig())
	const samples = 200
	durations := make([]time.Duration, 0, samples)
	for i := 0; i < samples; i++ {
		start := time.Now()
		entry, err := g.Insert(fmt.Sprintf("k%03d", i), strings.Repeat("v", 8))
		if err != nil {
			t.Fatalf("Insert %d failed: %v", i, err)
		}
		if _, err := g.Resolve(entry.Index); err != nil {
			t.Fatalf("Resolve(%d) failed: %v", entry.Index, err)
		}
		durations = append(durations, time.Since(start))
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99 := durations[(len(durations)*99)/100-1]
	if p99 > 5*time.Millisecond {
		t.Fatalf("p99 insert/resolve latency = %v, want at most 5ms", p99)
	}
	stats := g.Stats()
	if stats.Inserted != samples || stats.InsertCount != samples {
		t.Fatalf("Stats() = %+v, want %d inserts", stats, samples)
	}
	if stats.Evicted != 107 || stats.Entries != 93 {
		t.Fatalf("Stats() = %+v, want 107 evictions and 93 live entries", stats)
	}
	if g.Len() != 93 || g.UsedBytes() != 4092 {
		t.Fatalf("table = %d entries/%d bytes, want 93/4092", g.Len(), g.UsedBytes())
	}
}
