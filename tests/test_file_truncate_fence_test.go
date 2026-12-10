package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-file-truncate-fence"
)

func testFileConfig() impl.FileConfig {
	return impl.FileConfig{
		BlockSize:   4096,
		MaxBlocks:   64,
		MaxFileSize: 1 << 20,
		MaxInflight: 4,
		SweepBudget: 8,
	}
}

func newFencedFile(t *testing.T, cfg impl.FileConfig) *impl.FencedFile {
	t.Helper()
	file := impl.NewFencedFile(cfg)
	if file == nil {
		t.Fatal("NewFencedFile returned nil")
	}
	return file
}

func mustWrite(t *testing.T, file *impl.FencedFile, offset int64, data string) impl.WriteReceipt {
	t.Helper()
	receipt, err := file.Write(offset, []byte(data))
	if err != nil {
		t.Fatalf("Write(%d, %d bytes): %v", offset, len(data), err)
	}
	return receipt
}

func mustBegin(t *testing.T, file *impl.FencedFile, offset int64, data string) impl.WriteToken {
	t.Helper()
	token, err := file.BeginWrite(offset, []byte(data))
	if err != nil {
		t.Fatalf("BeginWrite(%d, %d bytes): %v", offset, len(data), err)
	}
	return token
}

func TestNewFileStartsEmpty(t *testing.T) {
	cfg := testFileConfig()
	file := newFencedFile(t, cfg)
	if got := file.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := file.State(); got != impl.FileOpen {
		t.Fatalf("State() = %q, want %q", got, impl.FileOpen)
	}
	if got := file.Length(); got != 0 {
		t.Fatalf("Length() = %d, want 0", got)
	}
	if got := file.BlockCount(); got != 0 {
		t.Fatalf("BlockCount() = %d, want 0", got)
	}
	if got := file.FreeBlocks(); got != cfg.MaxBlocks {
		t.Fatalf("FreeBlocks() = %d, want %d", got, cfg.MaxBlocks)
	}
	if got := file.PendingWrites(); got != 0 {
		t.Fatalf("PendingWrites() = %d, want 0", got)
	}
	if got := file.Fence(); got != 1 {
		t.Fatalf("Fence() = %d, want 1", got)
	}
	if got := file.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	stats := file.Stats()
	if stats.Length != 0 || stats.Blocks != 0 || stats.Pending != 0 || stats.Writes != 0 || stats.Truncates != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty file at generation 1", stats)
	}
	report, err := file.Integrity()
	if err != nil {
		t.Fatalf("Integrity: %v", err)
	}
	if !report.Consistent || report.Length != 0 || report.Blocks != 0 || report.Pending != 0 {
		t.Fatalf("Integrity() = %+v, want a consistent empty file", report)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testFileConfig()
	file := newFencedFile(t, cfg)
	wider := cfg
	wider.MaxBlocks = 128
	wider.SweepBudget = 16
	if err := file.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := file.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := file.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := file.FreeBlocks(); got != 128 {
		t.Fatalf("FreeBlocks() = %d, want 128", got)
	}
	receipt := mustWrite(t, file, 0, "abcd")
	if receipt.Offset != 0 || receipt.Length != 4 || receipt.Blocks != 1 || receipt.Generation != 3 {
		t.Fatalf("Write = %+v, want four bytes in one block at generation 3", receipt)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testFileConfig()
	file := newFencedFile(t, cfg)
	cases := []struct {
		name string
		cfg  impl.FileConfig
	}{
		{"zero block size", impl.FileConfig{BlockSize: 0, MaxBlocks: 8, MaxFileSize: 1 << 20, MaxInflight: 2, SweepBudget: 2}},
		{"zero blocks", impl.FileConfig{BlockSize: 4096, MaxBlocks: 0, MaxFileSize: 1 << 20, MaxInflight: 2, SweepBudget: 2}},
		{"zero size ceiling", impl.FileConfig{BlockSize: 4096, MaxBlocks: 8, MaxFileSize: 0, MaxInflight: 2, SweepBudget: 2}},
		{"negative inflight", impl.FileConfig{BlockSize: 4096, MaxBlocks: 8, MaxFileSize: 1 << 20, MaxInflight: -1, SweepBudget: 2}},
		{"zero sweep budget", impl.FileConfig{BlockSize: 4096, MaxBlocks: 8, MaxFileSize: 1 << 20, MaxInflight: 2, SweepBudget: 0}},
		{"ceiling below block", impl.FileConfig{BlockSize: 4096, MaxBlocks: 8, MaxFileSize: 1024, MaxInflight: 2, SweepBudget: 2}},
	}
	for _, testCase := range cases {
		if err := file.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := file.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := file.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := file.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := file.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestWriteAndReadInsideBounds(t *testing.T) {
	file := newFencedFile(t, testFileConfig())
	first := mustWrite(t, file, 0, "abcdefgh")
	if first.Offset != 0 || first.Length != 8 || first.Blocks != 1 || first.Fence != 1 || first.Generation != 2 {
		t.Fatalf("first Write = %+v, want eight bytes in one block at generation 2", first)
	}
	second := mustWrite(t, file, 8, "ijkl")
	if second.Generation != 3 || second.Blocks != 1 {
		t.Fatalf("second Write = %+v, want four bytes in the same block at generation 3", second)
	}
	if got := file.Length(); got != 12 {
		t.Fatalf("Length() = %d, want 12", got)
	}
	data, err := file.Read(0, 12)
	if err != nil {
		t.Fatalf("Read(0, 12): %v", err)
	}
	if string(data) != "abcdefghijkl" {
		t.Fatalf("Read(0, 12) = %q, want %q", data, "abcdefghijkl")
	}
	middle, err := file.Read(4, 4)
	if err != nil {
		t.Fatalf("Read(4, 4): %v", err)
	}
	if string(middle) != "efgh" {
		t.Fatalf("Read(4, 4) = %q, want %q", middle, "efgh")
	}
	all, err := file.ReadAll()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(all) != "abcdefghijkl" {
		t.Fatalf("ReadAll = %q, want the whole file", all)
	}
	stats := file.Stats()
	if stats.Writes != 2 || stats.BytesWritten != 12 || stats.Length != 12 || stats.Blocks != 1 || stats.Free != 63 {
		t.Fatalf("Stats() = %+v, want two writes in one block", stats)
	}
}

func TestBeginAndCommitWrite(t *testing.T) {
	file := newFencedFile(t, testFileConfig())
	token := mustBegin(t, file, 0, "wxyz")
	if token.ID == "" || token.Offset != 0 || token.Length != 4 {
		t.Fatalf("BeginWrite = %+v, want a four byte token at offset 0", token)
	}
	if got := file.PendingWrites(); got != 1 {
		t.Fatalf("PendingWrites() = %d, want 1", got)
	}
	if got := file.Length(); got != 0 {
		t.Fatalf("Length() after BeginWrite = %d, want 0", got)
	}
	if got := file.Generation(); got != 1 {
		t.Fatalf("Generation() after BeginWrite = %d, want 1", got)
	}
	receipt, err := file.CommitWrite(token)
	if err != nil {
		t.Fatalf("CommitWrite: %v", err)
	}
	if receipt.TokenID != token.ID || receipt.Offset != 0 || receipt.Length != 4 || receipt.Blocks != 1 || receipt.Generation != 2 {
		t.Fatalf("CommitWrite = %+v, want the prepared bytes at generation 2", receipt)
	}
	if got := file.PendingWrites(); got != 0 {
		t.Fatalf("PendingWrites() = %d, want 0 after the commit", got)
	}
	if got := file.Length(); got != 4 {
		t.Fatalf("Length() = %d, want 4", got)
	}
	data, err := file.Read(0, 4)
	if err != nil {
		t.Fatalf("Read(0, 4): %v", err)
	}
	if string(data) != "wxyz" {
		t.Fatalf("Read(0, 4) = %q, want %q", data, "wxyz")
	}
}

func TestAbortWriteDropsPreparedBytes(t *testing.T) {
	file := newFencedFile(t, testFileConfig())
	token := mustBegin(t, file, 0, "abcd")
	if err := file.AbortWrite(token); err != nil {
		t.Fatalf("AbortWrite: %v", err)
	}
	if got := file.PendingWrites(); got != 0 {
		t.Fatalf("PendingWrites() = %d, want 0", got)
	}
	if got := file.Length(); got != 0 {
		t.Fatalf("Length() = %d, want 0", got)
	}
	if got := file.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if _, err := file.CommitWrite(token); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("CommitWrite after AbortWrite = %v, want ErrTokenMissing", err)
	}
	stats := file.Stats()
	if stats.Writes != 0 || stats.BytesWritten != 0 {
		t.Fatalf("Stats() = %+v, want no accepted writes", stats)
	}
}

func TestReadRejectsRangesOutsideTheFile(t *testing.T) {
	file := newFencedFile(t, testFileConfig())
	mustWrite(t, file, 0, "abcdefgh")
	if _, err := file.Read(-1, 4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Read with a negative offset = %v, want ErrInvalidArgument", err)
	}
	if _, err := file.Read(0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Read with a zero length = %v, want ErrInvalidArgument", err)
	}
	if _, err := file.Read(8, 1); !errors.Is(err, impl.ErrOffsetOutOfRange) {
		t.Fatalf("Read at the end of the file = %v, want ErrOffsetOutOfRange", err)
	}
	if _, err := file.Read(4, 100); !errors.Is(err, impl.ErrLengthOutOfRange) {
		t.Fatalf("Read past the end of the file = %v, want ErrLengthOutOfRange", err)
	}
	if got := file.Length(); got != 8 {
		t.Fatalf("Length() = %d, want 8", got)
	}
	if got := file.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestWriteAndCommitRejectUnknownTokens(t *testing.T) {
	file := newFencedFile(t, testFileConfig())
	if _, err := file.BeginWrite(0, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginWrite with empty data = %v, want ErrInvalidArgument", err)
	}
	token := mustBegin(t, file, 0, "ab")
	if _, err := file.CommitWrite(token); err != nil {
		t.Fatalf("CommitWrite: %v", err)
	}
	if _, err := file.CommitWrite(token); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("repeated CommitWrite = %v, want ErrTokenMissing", err)
	}
	if _, err := file.CommitWrite(impl.WriteToken{ID: "ghost"}); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("CommitWrite with an unknown token = %v, want ErrTokenMissing", err)
	}
	if err := file.AbortWrite(impl.WriteToken{ID: "ghost"}); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("AbortWrite with an unknown token = %v, want ErrTokenMissing", err)
	}
	if got := file.Length(); got != 2 {
		t.Fatalf("Length() = %d, want 2", got)
	}
	stats := file.Stats()
	if stats.Writes != 1 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one accepted write and four rejections", stats)
	}
}

func TestTruncateMovesTheFence(t *testing.T) {
	file := newFencedFile(t, testFileConfig())
	mustWrite(t, file, 0, string(make([]byte, 8192)))
	report, err := file.Truncate(4096)
	if err != nil {
		t.Fatalf("Truncate: %v", err)
	}
	if report.Previous != 8192 || report.Current != 4096 || report.Fence != 2 || report.Generation != 3 {
		t.Fatalf("Truncate = %+v, want 8192 to 4096 at fence 2 and generation 3", report)
	}
	if got := file.Length(); got != 4096 {
		t.Fatalf("Length() = %d, want 4096", got)
	}
	if got := file.Fence(); got != 2 {
		t.Fatalf("Fence() = %d, want 2", got)
	}
	if _, err := file.Read(4096, 1); !errors.Is(err, impl.ErrOffsetOutOfRange) {
		t.Fatalf("Read past the truncation point = %v, want ErrOffsetOutOfRange", err)
	}
	grown, err := file.Truncate(8192)
	if err != nil {
		t.Fatalf("second Truncate: %v", err)
	}
	if grown.Previous != 4096 || grown.Current != 8192 || grown.Fence != 3 || grown.Generation != 4 || grown.Released != 0 {
		t.Fatalf("second Truncate = %+v, want no release and fence 3", grown)
	}
	if got := file.Length(); got != 8192 {
		t.Fatalf("Length() = %d, want 8192", got)
	}
	stats := file.Stats()
	if stats.Truncates != 2 {
		t.Fatalf("Stats().Truncates = %d, want 2", stats.Truncates)
	}
}

func TestSweepOnEmptyFileChangesNothing(t *testing.T) {
	file := newFencedFile(t, testFileConfig())
	report, err := file.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 0 || report.Released != 0 || report.Bytes != 0 || report.BudgetLeft != 8 {
		t.Fatalf("Sweep = %+v, want an empty pass with the whole budget left", report)
	}
	if report.Fence != 1 {
		t.Fatalf("Sweep fence = %d, want 1", report.Fence)
	}
	if got := file.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after an empty sweep", got)
	}
	if got := file.Length(); got != 0 {
		t.Fatalf("Length() = %d, want 0", got)
	}
}

func TestBlockBudgetIsEnforced(t *testing.T) {
	cfg := testFileConfig()
	cfg.MaxBlocks = 2
	file := newFencedFile(t, cfg)
	mustWrite(t, file, 0, string(make([]byte, 4096)))
	mustWrite(t, file, 4096, string(make([]byte, 4096)))
	if got := file.Length(); got != 8192 {
		t.Fatalf("Length() = %d, want 8192", got)
	}
	if got := file.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() = %d, want 2", got)
	}
	if got := file.FreeBlocks(); got != 0 {
		t.Fatalf("FreeBlocks() = %d, want 0", got)
	}
	if _, err := file.Write(8192, []byte("x")); !errors.Is(err, impl.ErrBlockBudget) {
		t.Fatalf("Write without a free block = %v, want ErrBlockBudget", err)
	}
	if got := file.Length(); got != 8192 {
		t.Fatalf("Length() after the rejected write = %d, want 8192", got)
	}
	stats := file.Stats()
	if stats.Rejected != 1 || stats.Writes != 2 {
		t.Fatalf("Stats() = %+v, want two accepted writes and one rejection", stats)
	}
}

func TestInflightBudgetIsReleasedByAbort(t *testing.T) {
	cfg := testFileConfig()
	cfg.MaxInflight = 2
	file := newFencedFile(t, cfg)
	first := mustBegin(t, file, 0, "aa")
	second := mustBegin(t, file, 0, "bb")
	if _, err := file.BeginWrite(0, []byte("cc")); !errors.Is(err, impl.ErrInflightBudget) {
		t.Fatalf("third BeginWrite = %v, want ErrInflightBudget", err)
	}
	if err := file.AbortWrite(second); err != nil {
		t.Fatalf("AbortWrite: %v", err)
	}
	third := mustBegin(t, file, 2, "cc")
	if got := file.PendingWrites(); got != 2 {
		t.Fatalf("PendingWrites() = %d, want 2", got)
	}
	if _, err := file.CommitWrite(first); err != nil {
		t.Fatalf("CommitWrite(first): %v", err)
	}
	receipt, err := file.CommitWrite(third)
	if err != nil {
		t.Fatalf("CommitWrite(third): %v", err)
	}
	if receipt.Generation != 3 || receipt.Length != 4 {
		t.Fatalf("CommitWrite(third) = %+v, want four bytes at generation 3", receipt)
	}
	data, err := file.Read(0, 4)
	if err != nil {
		t.Fatalf("Read(0, 4): %v", err)
	}
	if string(data) != "aacc" {
		t.Fatalf("Read(0, 4) = %q, want %q", data, "aacc")
	}
	stats := file.Stats()
	if stats.Writes != 2 {
		t.Fatalf("Stats().Writes = %d, want 2", stats.Writes)
	}
}

func TestSnapshotRoundTripKeepsFenceAndContent(t *testing.T) {
	cfg := testFileConfig()
	file := newFencedFile(t, cfg)
	mustWrite(t, file, 0, string(make([]byte, 4096)))
	mustWrite(t, file, 4096, string(make([]byte, 4096)))
	if _, err := file.Truncate(4096); err != nil {
		t.Fatalf("Truncate: %v", err)
	}
	data, err := file.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewFencedFile(impl.FileConfig{
		BlockSize:   4096,
		MaxBlocks:   8,
		MaxFileSize: 1 << 20,
		MaxInflight: 1,
		SweepBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Length(); got != 4096 {
		t.Fatalf("Length() after restore = %d, want 4096", got)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.Fence(); got != 2 {
		t.Fatalf("Fence() after restore = %d, want 2", got)
	}
	if got := fresh.Stats().Writes; got != 2 {
		t.Fatalf("Stats().Writes after restore = %d, want 2", got)
	}
	head, err := fresh.Read(0, 4)
	if err != nil {
		t.Fatalf("Read(0, 4) after restore: %v", err)
	}
	if string(head) != string(make([]byte, 4)) {
		t.Fatalf("Read(0, 4) after restore = %v, want the stored bytes", head)
	}
	if _, err := fresh.Read(4096, 1); !errors.Is(err, impl.ErrOffsetOutOfRange) {
		t.Fatalf("Read past the restored length = %v, want ErrOffsetOutOfRange", err)
	}
	receipt, err := fresh.Write(4096, []byte("new"))
	if err != nil {
		t.Fatalf("Write after restore: %v", err)
	}
	if receipt.Generation != 5 || receipt.Length != 3 {
		t.Fatalf("Write after restore = %+v, want three bytes at generation 5", receipt)
	}
	if got := fresh.Length(); got != 4099 {
		t.Fatalf("Length() = %d, want 4099", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	file := newFencedFile(t, testFileConfig())
	mustWrite(t, file, 0, "abcd")
	good, err := file.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-file-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := file.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := file.Length(); got != 4 {
			t.Fatalf("Length() after rejected payload %d = %d, want 4", i, got)
		}
		if got := file.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		data, err := file.Read(0, 4)
		if err != nil || string(data) != "abcd" {
			t.Fatalf("Read after rejected payload %d = %q/%v, want abcd", i, data, err)
		}
	}
	receipt := mustWrite(t, file, 4, "ef")
	if receipt.Generation != 3 || receipt.Offset != 4 {
		t.Fatalf("Write after rejected payloads = %+v, want an append at generation 3", receipt)
	}
}

func TestParallelWritesToSeparateBlocks(t *testing.T) {
	cfg := testFileConfig()
	cfg.MaxInflight = 8
	file := newFencedFile(t, cfg)
	const writers = 6
	mustWrite(t, file, 0, string(make([]byte, writers*4096)))
	if got := file.BlockCount(); got != writers {
		t.Fatalf("BlockCount() = %d, want %d", got, writers)
	}
	var wg sync.WaitGroup
	failures := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			offset := int64(index) * 4096
			token, err := file.BeginWrite(offset, []byte(fmt.Sprintf("w%d-payload", index)))
			if err != nil {
				failures <- fmt.Errorf("BeginWrite(%d): %w", index, err)
				return
			}
			if _, err := file.CommitWrite(token); err != nil {
				failures <- fmt.Errorf("CommitWrite(%d): %w", index, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel write: %v", err)
	}
	for i := 0; i < writers; i++ {
		want := fmt.Sprintf("w%d-payload", i)
		data, err := file.Read(int64(i)*4096, len(want))
		if err != nil {
			t.Fatalf("Read(%d): %v", i, err)
		}
		if string(data) != want {
			t.Fatalf("Read(%d) = %q, want %q", i, data, want)
		}
	}
	if got := file.Length(); got != writers*4096 {
		t.Fatalf("Length() = %d, want %d", got, writers*4096)
	}
	if got := file.Generation(); got != 2+writers {
		t.Fatalf("Generation() = %d, want %d", got, 2+writers)
	}
	if got := file.PendingWrites(); got != 0 {
		t.Fatalf("PendingWrites() = %d, want 0", got)
	}
}
