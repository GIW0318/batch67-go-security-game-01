package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-bad-block-remap-table"
)

func testRemapConfig() impl.RemapConfig {
	return impl.RemapConfig{
		BlockCount:  64,
		SpareCount:  16,
		MaxMappings: 8,
		MaxHandles:  4,
		SealBudget:  4,
		MaxWriteLen: 32,
	}
}

func newRemapTable(t *testing.T, cfg impl.RemapConfig) *impl.BadBlockRemapTable {
	t.Helper()
	table := impl.NewBadBlockRemapTable(cfg)
	if table == nil {
		t.Fatal("NewBadBlockRemapTable returned nil")
	}
	return table
}

func mustWriteBlock(t *testing.T, table *impl.BadBlockRemapTable, block uint64, data string) impl.WriteReport {
	t.Helper()
	report, err := table.Write(block, []byte(data))
	if err != nil {
		t.Fatalf("Write(%d, %q): %v", block, data, err)
	}
	return report
}

func mustMarkBad(t *testing.T, table *impl.BadBlockRemapTable, block uint64) impl.MarkBadReport {
	t.Helper()
	report, err := table.MarkBad(block)
	if err != nil {
		t.Fatalf("MarkBad(%d): %v", block, err)
	}
	return report
}

func mustRemap(t *testing.T, table *impl.BadBlockRemapTable, block, spare uint64) impl.RemapReport {
	t.Helper()
	report, err := table.Remap(block, spare)
	if err != nil {
		t.Fatalf("Remap(%d, %d): %v", block, spare, err)
	}
	return report
}

func TestNewRemapTableStartsEmpty(t *testing.T) {
	cfg := testRemapConfig()
	table := newRemapTable(t, cfg)
	if got := table.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := table.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := table.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want 1", got)
	}
	if got := table.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if table.Sealed() {
		t.Fatal("Sealed() = true, want an unsealed table")
	}
	if got := table.Blocks(); got != 0 {
		t.Fatalf("Blocks() = %d, want 0", got)
	}
	if got := table.BadBlocks(); len(got) != 0 {
		t.Fatalf("BadBlocks() = %+v, want none", got)
	}
	if got := table.RemapView(); len(got) != 0 {
		t.Fatalf("RemapView() = %+v, want none", got)
	}
	if got := table.MapOrder(); len(got) != 0 {
		t.Fatalf("MapOrder() = %+v, want none", got)
	}
	if _, ok := table.RemapOf(0); ok {
		t.Fatal("RemapOf(0) reported an entry on an empty table")
	}
	if data, ok := table.Read(2); ok || len(data) != 0 {
		t.Fatalf("Read(2) = %q/%v, want no bytes", data, ok)
	}
	stats := table.Stats()
	if stats.Blocks != 0 || stats.Bad != 0 || stats.Mapped != 0 || stats.Writes != 0 || stats.Epoch != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty table at epoch 1", stats)
	}
	first := mustWriteBlock(t, table, 2, "alpha")
	if first.Block != 2 || first.Physical != 2 || first.Bytes != 5 || first.Revision != 1 {
		t.Fatalf("Write = %+v, want five bytes on block 2 at revision 1", first)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testRemapConfig()
	table := newRemapTable(t, cfg)
	wider := impl.RemapConfig{
		BlockCount:  96,
		SpareCount:  24,
		MaxMappings: 12,
		MaxHandles:  6,
		SealBudget:  6,
		MaxWriteLen: 48,
	}
	if err := table.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := table.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := table.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := table.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want the mapping epoch untouched by Configure", got)
	}
	report := mustWriteBlock(t, table, 0, "abcdef")
	if report.Physical != 0 || report.Bytes != 6 || report.Revision != 1 || report.Generation != 2 {
		t.Fatalf("Write = %+v, want six bytes at revision 1 and generation 2", report)
	}
	if got := table.Blocks(); got != 1 {
		t.Fatalf("Blocks() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRemapConfig()
	table := newRemapTable(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RemapConfig
	}{
		{"zero blocks", impl.RemapConfig{BlockCount: 0, SpareCount: 4, MaxMappings: 2, MaxHandles: 1, SealBudget: 1, MaxWriteLen: 8}},
		{"negative spares", impl.RemapConfig{BlockCount: 8, SpareCount: -1, MaxMappings: 2, MaxHandles: 1, SealBudget: 1, MaxWriteLen: 8}},
		{"zero mappings", impl.RemapConfig{BlockCount: 8, SpareCount: 4, MaxMappings: 0, MaxHandles: 1, SealBudget: 1, MaxWriteLen: 8}},
		{"zero handles", impl.RemapConfig{BlockCount: 8, SpareCount: 4, MaxMappings: 2, MaxHandles: 0, SealBudget: 1, MaxWriteLen: 8}},
		{"zero seal budget", impl.RemapConfig{BlockCount: 8, SpareCount: 4, MaxMappings: 2, MaxHandles: 1, SealBudget: 0, MaxWriteLen: 8}},
		{"zero write limit", impl.RemapConfig{BlockCount: 8, SpareCount: 4, MaxMappings: 2, MaxHandles: 1, SealBudget: 1, MaxWriteLen: 0}},
	}
	for _, testCase := range cases {
		if err := table.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := table.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := table.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := table.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := table.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestWriteAndReadLogicalBlocks(t *testing.T) {
	table := newRemapTable(t, testRemapConfig())
	first := mustWriteBlock(t, table, 7, "first")
	if first.Block != 7 || first.Physical != 7 || first.Bytes != 5 || first.Raw || first.ViaHandle {
		t.Fatalf("first Write = %+v, want five plain bytes on block 7", first)
	}
	if first.Epoch != 1 || first.Revision != 1 || first.Generation != 1 {
		t.Fatalf("first Write = %+v, want epoch 1 at revision 1 and generation 1", first)
	}
	second := mustWriteBlock(t, table, 7, "secondlong")
	if second.Bytes != 10 || second.Revision != 2 || second.Physical != 7 {
		t.Fatalf("second Write = %+v, want ten bytes at revision 2", second)
	}
	data, ok := table.Read(7)
	if !ok || string(data) != "secondlong" {
		t.Fatalf("Read(7) = %q/%v, want %q", data, ok, "secondlong")
	}
	if data, ok := table.Read(8); ok || len(data) != 0 {
		t.Fatalf("Read(8) = %q/%v, want an unwritten block", data, ok)
	}
	stats := table.Stats()
	if stats.Blocks != 1 || stats.Writes != 2 || stats.Bytes != 15 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two writes into one block", stats)
	}
}

func TestMarkBadAndRemapBlock(t *testing.T) {
	table := newRemapTable(t, testRemapConfig())
	mustWriteBlock(t, table, 5, "alpha")
	marked := mustMarkBad(t, table, 5)
	if marked.Block != 5 || marked.Bad != 1 || marked.Mappings != 0 || marked.Epoch != 2 || marked.Revision != 2 {
		t.Fatalf("MarkBad(5) = %+v, want one bad block at epoch 2 and revision 2", marked)
	}
	remapped := mustRemap(t, table, 5, 70)
	if remapped.Block != 5 || remapped.Spare != 70 || remapped.Mappings != 1 || remapped.Epoch != 3 || remapped.Revision != 3 {
		t.Fatalf("Remap(5, 70) = %+v, want one entry at epoch 3 and revision 3", remapped)
	}
	entry, ok := table.RemapOf(5)
	if !ok || entry.Block != 5 || entry.Spare != 70 || entry.Epoch != 3 || entry.Sequence != 1 {
		t.Fatalf("RemapOf(5) = %+v/%v, want block 5 on spare 70 at epoch 3", entry, ok)
	}
	if got := table.MapOrder(); len(got) != 1 || got[0] != 5 {
		t.Fatalf("MapOrder() = %+v, want [5]", got)
	}
	if got := table.BadBlocks(); len(got) != 1 || got[0] != 5 {
		t.Fatalf("BadBlocks() = %+v, want [5]", got)
	}
	data, ok := table.Read(5)
	if !ok || string(data) != "alpha" {
		t.Fatalf("Read(5) = %q/%v, want the bytes that moved to the spare", data, ok)
	}
	stats := table.Stats()
	if stats.Bad != 1 || stats.Mapped != 1 || stats.SpareFree != 15 || stats.Remaps != 1 || stats.Writes != 1 {
		t.Fatalf("Stats() = %+v, want one bad block on one spare", stats)
	}
}

func TestCaptureHandleAndWriteThrough(t *testing.T) {
	table := newRemapTable(t, testRemapConfig())
	handle, err := table.CaptureHandle(4)
	if err != nil {
		t.Fatalf("CaptureHandle(4): %v", err)
	}
	if handle.ID == "" || handle.Block != 4 || handle.Physical != 4 || handle.Epoch != 1 {
		t.Fatalf("CaptureHandle(4) = %+v, want a fresh handle on physical block 4", handle)
	}
	if got := table.Stats().Handles; got != 1 {
		t.Fatalf("Stats().Handles = %d, want 1", got)
	}
	report, err := table.WriteThrough(handle, []byte("wxyz"))
	if err != nil {
		t.Fatalf("WriteThrough: %v", err)
	}
	if report.Block != 4 || report.Physical != 4 || report.Bytes != 4 || !report.ViaHandle || report.Raw {
		t.Fatalf("WriteThrough = %+v, want four bytes through the handle", report)
	}
	if report.Revision != 1 || report.Epoch != 1 {
		t.Fatalf("WriteThrough = %+v, want revision 1 at epoch 1", report)
	}
	if data, ok := table.Read(4); !ok || string(data) != "wxyz" {
		t.Fatalf("Read(4) = %q/%v, want %q", data, ok, "wxyz")
	}
	if err := table.ReleaseHandle(handle); !errors.Is(err, impl.ErrHandleMissing) {
		t.Fatalf("ReleaseHandle after a commit = %v, want ErrHandleMissing", err)
	}
	again, err := table.CaptureHandle(4)
	if err != nil {
		t.Fatalf("second CaptureHandle(4): %v", err)
	}
	if err := table.ReleaseHandle(again); err != nil {
		t.Fatalf("ReleaseHandle: %v", err)
	}
	if _, err := table.WriteThrough(again, []byte("zz")); !errors.Is(err, impl.ErrHandleMissing) {
		t.Fatalf("WriteThrough after a release = %v, want ErrHandleMissing", err)
	}
}

func TestRemapViewAndTraversalOrder(t *testing.T) {
	table := newRemapTable(t, testRemapConfig())
	mustWriteBlock(t, table, 9, "nine")
	mustWriteBlock(t, table, 3, "three")
	mustWriteBlock(t, table, 6, "six")
	mustMarkBad(t, table, 9)
	mustMarkBad(t, table, 3)
	mustMarkBad(t, table, 6)
	mustRemap(t, table, 9, 72)
	mustRemap(t, table, 3, 70)
	mustRemap(t, table, 6, 71)
	if got := table.MapOrder(); len(got) != 3 || got[0] != 3 || got[1] != 6 || got[2] != 9 {
		t.Fatalf("MapOrder() = %+v, want [3 6 9]", got)
	}
	view := table.RemapView()
	if len(view) != 3 || view[0].Block != 3 || view[0].Spare != 70 || view[1].Block != 6 || view[2].Block != 9 {
		t.Fatalf("RemapView() = %+v, want entries ordered by logical block", view)
	}
	if view[0].Sequence != 2 || view[2].Sequence != 1 {
		t.Fatalf("RemapView() sequences = %d/%d, want registration order preserved", view[0].Sequence, view[2].Sequence)
	}
	for block, want := range map[uint64]string{3: "three", 6: "six", 9: "nine"} {
		data, ok := table.Read(block)
		if !ok || string(data) != want {
			t.Fatalf("Read(%d) = %q/%v, want %q", block, data, ok, want)
		}
	}
	parity, err := table.Parity()
	if err != nil {
		t.Fatalf("Parity: %v", err)
	}
	if !parity.Consistent || !parity.Covered || parity.Mappings != 3 || parity.Bad != 3 || parity.Spares != 3 {
		t.Fatalf("Parity() = %+v, want three consistent remapped blocks", parity)
	}
	if len(parity.Order) != 3 || parity.Order[0] != 3 || parity.Order[2] != 9 {
		t.Fatalf("Parity().Order = %+v, want ascending order", parity.Order)
	}
}

func TestWriteRejectsInvalidPayload(t *testing.T) {
	table := newRemapTable(t, testRemapConfig())
	if _, err := table.Write(64, []byte("x")); !errors.Is(err, impl.ErrBlockOutOfRange) {
		t.Fatalf("Write past the address space = %v, want ErrBlockOutOfRange", err)
	}
	if _, err := table.Write(0, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write with no payload = %v, want ErrInvalidArgument", err)
	}
	if _, err := table.Write(0, []byte("0123456789012345678901234567890123")); !errors.Is(err, impl.ErrWriteTooLarge) {
		t.Fatalf("Write above the payload limit = %v, want ErrWriteTooLarge", err)
	}
	if _, err := table.WriteRaw(64, []byte("x")); !errors.Is(err, impl.ErrBlockOutOfRange) {
		t.Fatalf("WriteRaw past the address space = %v, want ErrBlockOutOfRange", err)
	}
	if _, err := table.WriteRaw(0, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("WriteRaw with no payload = %v, want ErrInvalidArgument", err)
	}
	mustMarkBad(t, table, 0)
	if _, err := table.MarkBad(0); !errors.Is(err, impl.ErrBlockAlreadyBad) {
		t.Fatalf("repeated MarkBad = %v, want ErrBlockAlreadyBad", err)
	}
	if got := table.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want only the accepted registration", got)
	}
	if got := table.Epoch(); got != 2 {
		t.Fatalf("Epoch() = %d, want only the accepted registration", got)
	}
	if got := table.Stats().Rejected; got != 6 {
		t.Fatalf("Stats().Rejected = %d, want 6", got)
	}
}

func TestRemapRejectsInvalidTargets(t *testing.T) {
	table := newRemapTable(t, testRemapConfig())
	mustMarkBad(t, table, 10)
	if _, err := table.Remap(10, 5); !errors.Is(err, impl.ErrSpareOutOfRange) {
		t.Fatalf("Remap onto a logical block = %v, want ErrSpareOutOfRange", err)
	}
	if _, err := table.Remap(10, 80); !errors.Is(err, impl.ErrSpareOutOfRange) {
		t.Fatalf("Remap past the spare area = %v, want ErrSpareOutOfRange", err)
	}
	mustRemap(t, table, 10, 64)
	if _, err := table.Remap(10, 65); !errors.Is(err, impl.ErrAlreadyRemapped) {
		t.Fatalf("repeated Remap = %v, want ErrAlreadyRemapped", err)
	}
	mustMarkBad(t, table, 11)
	if _, err := table.Remap(11, 64); !errors.Is(err, impl.ErrSpareBusy) {
		t.Fatalf("Remap onto a busy spare = %v, want ErrSpareBusy", err)
	}
	mustMarkBad(t, table, 12)
	mustRemap(t, table, 12, 65)
	if got := table.MapOrder(); len(got) != 2 || got[0] != 10 || got[1] != 12 {
		t.Fatalf("MapOrder() = %+v, want [10 12]", got)
	}
	if got := table.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want five accepted changes", got)
	}
	if got := table.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestHandleRejectsUnknownAndReleased(t *testing.T) {
	table := newRemapTable(t, testRemapConfig())
	if _, err := table.WriteThrough(impl.MapHandle{ID: "ghost"}, []byte("x")); !errors.Is(err, impl.ErrHandleMissing) {
		t.Fatalf("WriteThrough with an unknown handle = %v, want ErrHandleMissing", err)
	}
	if err := table.ReleaseHandle(impl.MapHandle{ID: "ghost"}); !errors.Is(err, impl.ErrHandleMissing) {
		t.Fatalf("ReleaseHandle with an unknown handle = %v, want ErrHandleMissing", err)
	}
	handle, err := table.CaptureHandle(1)
	if err != nil {
		t.Fatalf("CaptureHandle(1): %v", err)
	}
	if err := table.ReleaseHandle(handle); err != nil {
		t.Fatalf("ReleaseHandle: %v", err)
	}
	if _, err := table.WriteThrough(handle, []byte("x")); !errors.Is(err, impl.ErrHandleMissing) {
		t.Fatalf("WriteThrough after a release = %v, want ErrHandleMissing", err)
	}
	if err := table.ReleaseHandle(handle); !errors.Is(err, impl.ErrHandleMissing) {
		t.Fatalf("repeated ReleaseHandle = %v, want ErrHandleMissing", err)
	}
	if _, err := table.CaptureHandle(64); !errors.Is(err, impl.ErrBlockOutOfRange) {
		t.Fatalf("CaptureHandle past the address space = %v, want ErrBlockOutOfRange", err)
	}
	if got := table.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
	if got := table.Stats().Handles; got != 0 {
		t.Fatalf("Stats().Handles = %d, want none outstanding", got)
	}
}

func TestMappingQuota(t *testing.T) {
	cfg := testRemapConfig()
	cfg.MaxMappings = 2
	table := newRemapTable(t, cfg)
	mustMarkBad(t, table, 0)
	mustMarkBad(t, table, 1)
	mustMarkBad(t, table, 2)
	mustRemap(t, table, 0, 64)
	mustRemap(t, table, 1, 65)
	if _, err := table.Remap(2, 66); !errors.Is(err, impl.ErrMappingLimit) {
		t.Fatalf("Remap beyond the mapping limit = %v, want ErrMappingLimit", err)
	}
	if got := table.MapOrder(); len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Fatalf("MapOrder() = %+v, want [0 1]", got)
	}
	if _, ok := table.RemapOf(2); ok {
		t.Fatal("RemapOf(2) reported a rejected entry")
	}
	stats := table.Stats()
	if stats.Mapped != 2 || stats.Bad != 3 || stats.Rejected != 1 || stats.SpareFree != 14 {
		t.Fatalf("Stats() = %+v, want two mappings and one rejection", stats)
	}
}

func TestHandleQuotaAndSealBudget(t *testing.T) {
	cfg := testRemapConfig()
	cfg.MaxHandles = 2
	cfg.SealBudget = 2
	table := newRemapTable(t, cfg)
	first, err := table.CaptureHandle(0)
	if err != nil {
		t.Fatalf("CaptureHandle(0): %v", err)
	}
	if _, err := table.CaptureHandle(1); err != nil {
		t.Fatalf("CaptureHandle(1): %v", err)
	}
	if _, err := table.CaptureHandle(2); !errors.Is(err, impl.ErrHandleLimit) {
		t.Fatalf("third CaptureHandle = %v, want ErrHandleLimit", err)
	}
	if err := table.ReleaseHandle(first); err != nil {
		t.Fatalf("ReleaseHandle: %v", err)
	}
	if _, err := table.CaptureHandle(2); err != nil {
		t.Fatalf("CaptureHandle after a release: %v", err)
	}
	for _, block := range []uint64{5, 6, 7} {
		mustMarkBad(t, table, block)
	}
	mustRemap(t, table, 5, 64)
	mustRemap(t, table, 6, 65)
	mustRemap(t, table, 7, 66)
	firstPass, err := table.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if firstPass.Examined != 2 || firstPass.Verified != 2 || firstPass.Pending != 1 || firstPass.BudgetLeft != 0 || firstPass.Sealed {
		t.Fatalf("first Seal = %+v, want two of three entries inspected and no seal", firstPass)
	}
	if firstPass.Generation != 1 {
		t.Fatalf("first Seal generation = %d, want 1 while entries are pending", firstPass.Generation)
	}
	secondPass, err := table.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if secondPass.Examined != 1 || secondPass.Verified != 1 || secondPass.Pending != 0 || secondPass.BudgetLeft != 1 || !secondPass.Sealed {
		t.Fatalf("second Seal = %+v, want the last entry inspected and the table sealed", secondPass)
	}
	if secondPass.Generation != 2 {
		t.Fatalf("second Seal generation = %d, want 2 after the table sealed", secondPass.Generation)
	}
	if !table.Sealed() {
		t.Fatal("Sealed() = false, want a sealed table")
	}
	if _, err := table.MarkBad(8); !errors.Is(err, impl.ErrTableSealed) {
		t.Fatalf("MarkBad on a sealed table = %v, want ErrTableSealed", err)
	}
	if _, err := table.Remap(5, 67); !errors.Is(err, impl.ErrTableSealed) {
		t.Fatalf("Remap on a sealed table = %v, want ErrTableSealed", err)
	}
	if got := table.Stats().Seals; got != 1 {
		t.Fatalf("Stats().Seals = %d, want 1", got)
	}
}

func TestSnapshotRoundTripKeepsMapping(t *testing.T) {
	cfg := testRemapConfig()
	table := newRemapTable(t, cfg)
	mustWriteBlock(t, table, 5, "alpha")
	mustWriteBlock(t, table, 6, "bravo")
	mustMarkBad(t, table, 5)
	mustRemap(t, table, 5, 70)
	data, err := table.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewBadBlockRemapTable(impl.RemapConfig{
		BlockCount:  8,
		SpareCount:  2,
		MaxMappings: 1,
		MaxHandles:  1,
		SealBudget:  1,
		MaxWriteLen: 4,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Epoch(); got != 3 {
		t.Fatalf("Epoch() after restore = %d, want 3", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	entry, ok := fresh.RemapOf(5)
	if !ok || entry.Spare != 70 || entry.Epoch != 3 {
		t.Fatalf("RemapOf(5) after restore = %+v/%v, want spare 70", entry, ok)
	}
	if got := fresh.MapOrder(); len(got) != 1 || got[0] != 5 {
		t.Fatalf("MapOrder() after restore = %+v, want [5]", got)
	}
	if got := fresh.BadBlocks(); len(got) != 1 || got[0] != 5 {
		t.Fatalf("BadBlocks() after restore = %+v, want [5]", got)
	}
	if value, ok := fresh.Read(5); !ok || string(value) != "alpha" {
		t.Fatalf("Read(5) after restore = %q/%v, want %q", value, ok, "alpha")
	}
	if value, ok := fresh.Read(6); !ok || string(value) != "bravo" {
		t.Fatalf("Read(6) after restore = %q/%v, want %q", value, ok, "bravo")
	}
	continued := mustWriteBlock(t, fresh, 6, "charlie")
	if continued.Physical != 6 || continued.Revision != 5 {
		t.Fatalf("Write after restore = %+v, want block 6 at revision 5", continued)
	}
	if got := fresh.Stats().Writes; got != 3 {
		t.Fatalf("Stats().Writes after restore = %d, want 3", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	table := newRemapTable(t, testRemapConfig())
	mustWriteBlock(t, table, 1, "abcd")
	good, err := table.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-remap-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := table.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if value, ok := table.Read(1); !ok || string(value) != "abcd" {
			t.Fatalf("Read(1) after rejected payload %d = %q/%v, want abcd", i, value, ok)
		}
		if got := table.Epoch(); got != 1 {
			t.Fatalf("Epoch() after rejected payload %d = %d, want 1", i, got)
		}
		if got := table.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	report := mustWriteBlock(t, table, 2, "ef")
	if report.Revision != 2 || report.Physical != 2 {
		t.Fatalf("Write after rejected payloads = %+v, want an append at revision 2", report)
	}
}

func TestParallelWritesToSeparateBlocks(t *testing.T) {
	cfg := testRemapConfig()
	table := newRemapTable(t, cfg)
	const writers = 6
	var wg sync.WaitGroup
	failures := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			block := uint64(10 + index)
			payload := fmt.Sprintf("block-%d", index)
			if _, err := table.Write(block, []byte(payload)); err != nil {
				failures <- fmt.Errorf("Write(%d): %w", block, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel write: %v", err)
	}
	total := 0
	for i := 0; i < writers; i++ {
		block := uint64(10 + i)
		want := fmt.Sprintf("block-%d", i)
		data, ok := table.Read(block)
		if !ok || string(data) != want {
			t.Fatalf("Read(%d) = %q/%v, want %q", block, data, ok, want)
		}
		total += len(want)
	}
	stats := table.Stats()
	if stats.Blocks != writers || stats.Writes != int64(writers) || stats.Bytes != int64(total) {
		t.Fatalf("Stats() = %+v, want %d independent writes", stats, writers)
	}
	if got := table.Revision(); got != uint64(writers) {
		t.Fatalf("Revision() = %d, want %d", got, writers)
	}
	if got := table.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want plain writes to leave the mapping epoch alone", got)
	}
}
