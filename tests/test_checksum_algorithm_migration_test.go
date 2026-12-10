package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-checksum-algorithm-migration"
)

func testVerifierConfig() impl.VerifierConfig {
	return impl.VerifierConfig{
		Algorithm:   impl.AlgorithmCRC32C,
		MaxBlocks:   64,
		MaxDataLen:  1 << 16,
		ChunkSize:   16,
		MaxVerdicts: 256,
		EvictBudget: 8,
	}
}

func newVerifier(t *testing.T, cfg impl.VerifierConfig) *impl.BlockVerifier {
	t.Helper()
	verifier := impl.NewBlockVerifier(cfg)
	if verifier == nil {
		t.Fatal("NewBlockVerifier returned nil")
	}
	return verifier
}

func mustPutBlock(t *testing.T, verifier *impl.BlockVerifier, block uint64, objectID string, data string) impl.BlockHandle {
	t.Helper()
	handle, err := verifier.Put(block, objectID, []byte(data))
	if err != nil {
		t.Fatalf("Put(%d, %s, %d bytes): %v", block, objectID, len(data), err)
	}
	return handle
}

func mustVerifyBlock(t *testing.T, verifier *impl.BlockVerifier, block uint64) impl.Verdict {
	t.Helper()
	verdict, err := verifier.Verify(block)
	if err != nil {
		t.Fatalf("Verify(%d): %v", block, err)
	}
	return verdict
}

func TestNewVerifierStartsEmpty(t *testing.T) {
	cfg := testVerifierConfig()
	verifier := newVerifier(t, cfg)
	if got := verifier.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := verifier.Algorithm(); got != impl.AlgorithmCRC32C {
		t.Fatalf("Algorithm() = %q, want %q", got, impl.AlgorithmCRC32C)
	}
	if got := verifier.AlgorithmVersion(); got != 1 {
		t.Fatalf("AlgorithmVersion() = %d, want 1", got)
	}
	if got := verifier.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := verifier.BlockCount(); got != 0 {
		t.Fatalf("BlockCount() = %d, want 0", got)
	}
	if got := verifier.RetiredCount(); got != 0 {
		t.Fatalf("RetiredCount() = %d, want 0", got)
	}
	if got := verifier.Blocks(); len(got) != 0 {
		t.Fatalf("Blocks() = %+v, want no blocks", got)
	}
	if _, ok := verifier.Block(12); ok {
		t.Fatal("Block reported a block that was never registered")
	}
	if _, ok := verifier.Verdict(12); ok {
		t.Fatal("Verdict reported a conclusion that was never computed")
	}
	if _, ok := verifier.VerdictView(12); ok {
		t.Fatal("VerdictView reported a conclusion that was never computed")
	}
	if got := verifier.PendingVerdicts(); got != 0 {
		t.Fatalf("PendingVerdicts() = %d, want 0", got)
	}
	stats := verifier.Stats()
	if stats.Blocks != 0 || stats.Verdicts != 0 || stats.Puts != 0 || stats.Verifies != 0 || stats.Generation != 1 || stats.AlgorithmVersion != 1 {
		t.Fatalf("Stats() = %+v, want an empty verifier at version 1", stats)
	}
	audit, err := verifier.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Blocks != 0 || audit.Verdicts != 0 || audit.Algorithm != impl.AlgorithmCRC32C || audit.Version != 1 {
		t.Fatalf("Audit() = %+v, want a consistent empty verifier", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testVerifierConfig()
	verifier := newVerifier(t, cfg)
	wider := cfg
	wider.MaxBlocks = 128
	wider.MaxVerdicts = 512
	wider.EvictBudget = 16
	if err := verifier.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := verifier.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := verifier.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	handle := mustPutBlock(t, verifier, 12, "object-a", "alpha")
	if handle.Block != 12 || handle.ObjectID != "object-a" || handle.Generation != 1 || handle.AlgorithmVersion != 1 {
		t.Fatalf("Put = %+v, want the first registration of block 12 at algorithm version 1", handle)
	}
	if got := verifier.BlockCount(); got != 1 {
		t.Fatalf("BlockCount() = %d, want 1", got)
	}
	info, ok := verifier.Block(12)
	if !ok || info.Length != 5 || info.State != impl.BlockLive || info.ObjectID != "object-a" {
		t.Fatalf("Block(12) = %+v/%v, want a live five byte block", info, ok)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testVerifierConfig()
	verifier := newVerifier(t, cfg)
	cases := []struct {
		name string
		cfg  impl.VerifierConfig
	}{
		{"zero blocks", impl.VerifierConfig{Algorithm: impl.AlgorithmCRC32C, MaxBlocks: 0, MaxDataLen: 1024, ChunkSize: 16, MaxVerdicts: 8, EvictBudget: 2}},
		{"zero data length", impl.VerifierConfig{Algorithm: impl.AlgorithmCRC32C, MaxBlocks: 8, MaxDataLen: 0, ChunkSize: 16, MaxVerdicts: 8, EvictBudget: 2}},
		{"zero chunk size", impl.VerifierConfig{Algorithm: impl.AlgorithmCRC32C, MaxBlocks: 8, MaxDataLen: 1024, ChunkSize: 0, MaxVerdicts: 8, EvictBudget: 2}},
		{"zero verdicts", impl.VerifierConfig{Algorithm: impl.AlgorithmCRC32C, MaxBlocks: 8, MaxDataLen: 1024, ChunkSize: 16, MaxVerdicts: 0, EvictBudget: 2}},
		{"zero eviction budget", impl.VerifierConfig{Algorithm: impl.AlgorithmCRC32C, MaxBlocks: 8, MaxDataLen: 1024, ChunkSize: 16, MaxVerdicts: 8, EvictBudget: 0}},
	}
	for _, testCase := range cases {
		if err := verifier.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	unsupported := cfg
	unsupported.Algorithm = "md5"
	if err := verifier.Configure(unsupported); !errors.Is(err, impl.ErrAlgorithmUnknown) {
		t.Fatalf("Configure with an unsupported algorithm = %v, want ErrAlgorithmUnknown", err)
	}
	if got := verifier.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := verifier.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := verifier.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := verifier.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestPutAndReadBlock(t *testing.T) {
	verifier := newVerifier(t, testVerifierConfig())
	first := mustPutBlock(t, verifier, 12, "object-a", "alpha")
	if first.Block != 12 || first.ObjectID != "object-a" || first.Generation != 1 || first.AlgorithmVersion != 1 {
		t.Fatalf("first Put = %+v, want the first registration of block 12", first)
	}
	second := mustPutBlock(t, verifier, 13, "object-b", "beta")
	if second.Block != 13 || second.Generation != 1 {
		t.Fatalf("second Put = %+v, want the first registration of block 13", second)
	}
	data, err := verifier.Read(12)
	if err != nil {
		t.Fatalf("Read(12): %v", err)
	}
	if string(data) != "alpha" {
		t.Fatalf("Read(12) = %q, want alpha", data)
	}
	data[0] = 'z'
	again, err := verifier.Read(12)
	if err != nil || string(again) != "alpha" {
		t.Fatalf("Read(12) after a caller write = %q/%v, want the stored content", again, err)
	}
	if got := verifier.Blocks(); len(got) != 2 || got[0] != 12 || got[1] != 13 {
		t.Fatalf("Blocks() = %+v, want 12 and 13", got)
	}
	if got := verifier.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() = %d, want 2", got)
	}
	stats := verifier.Stats()
	if stats.Blocks != 2 || stats.Puts != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two registered blocks", stats)
	}
}

func TestVerifyStampsCurrentAlgorithm(t *testing.T) {
	verifier := newVerifier(t, testVerifierConfig())
	mustPutBlock(t, verifier, 12, "object-a", "alpha")
	verdict := mustVerifyBlock(t, verifier, 12)
	if verdict.Block != 12 || verdict.Algorithm != impl.AlgorithmCRC32C || verdict.Version != 1 {
		t.Fatalf("Verify(12) = %+v, want block 12 under crc32c version 1", verdict)
	}
	if verdict.Chunks != 1 || !verdict.OK {
		t.Fatalf("Verify(12) = %+v, want one passing chunk for five bytes", verdict)
	}
	stored, ok := verifier.Verdict(12)
	if !ok || !stored.OK || stored.Algorithm != impl.AlgorithmCRC32C || stored.Version != 1 {
		t.Fatalf("Verdict(12) = %+v/%v, want the cached conclusion", stored, ok)
	}
	if got := verifier.Verdicts(); len(got) != 1 || got[0].Block != 12 {
		t.Fatalf("Verdicts() = %+v, want the conclusion of block 12", got)
	}
	if got := verifier.PendingVerdicts(); got != 0 {
		t.Fatalf("PendingVerdicts() = %d, want no stale conclusions", got)
	}
	stats := verifier.Stats()
	if stats.Verifies != 1 || stats.Verdicts != 1 || stats.Chunks != 1 {
		t.Fatalf("Stats() = %+v, want one verification of one chunk", stats)
	}
}

func TestSwitchAlgorithmAdvancesVersion(t *testing.T) {
	verifier := newVerifier(t, testVerifierConfig())
	mustPutBlock(t, verifier, 12, "object-a", "alpha")
	mustPutBlock(t, verifier, 13, "object-b", "beta")
	mustVerifyBlock(t, verifier, 12)
	mustVerifyBlock(t, verifier, 13)
	report, err := verifier.SwitchAlgorithm(impl.AlgorithmXXHash)
	if err != nil {
		t.Fatalf("SwitchAlgorithm: %v", err)
	}
	if report.From != impl.AlgorithmCRC32C || report.To != impl.AlgorithmXXHash || report.FromVersion != 1 || report.ToVersion != 2 {
		t.Fatalf("SwitchAlgorithm = %+v, want crc32c version 1 to xxhash version 2", report)
	}
	if report.Blocks != 2 {
		t.Fatalf("SwitchAlgorithm blocks = %d, want 2", report.Blocks)
	}
	if got := verifier.Algorithm(); got != impl.AlgorithmXXHash {
		t.Fatalf("Algorithm() = %q, want %q", got, impl.AlgorithmXXHash)
	}
	if got := verifier.AlgorithmVersion(); got != 2 {
		t.Fatalf("AlgorithmVersion() = %d, want 2", got)
	}
	stats := verifier.Stats()
	if stats.Migrations != 1 || stats.AlgorithmVersion != 2 {
		t.Fatalf("Stats() = %+v, want one migration at version 2", stats)
	}
}

func TestWriteThroughLiveHandle(t *testing.T) {
	verifier := newVerifier(t, testVerifierConfig())
	handle := mustPutBlock(t, verifier, 12, "object-a", "alpha")
	receipt, err := verifier.WriteThrough(handle, []byte("beta!"))
	if err != nil {
		t.Fatalf("WriteThrough: %v", err)
	}
	if receipt.Block != 12 || receipt.ObjectID != "object-a" || receipt.Length != 5 || receipt.Generation != 1 {
		t.Fatalf("WriteThrough = %+v, want five bytes through the first registration", receipt)
	}
	data, err := verifier.Read(12)
	if err != nil || string(data) != "beta!" {
		t.Fatalf("Read(12) = %q/%v, want beta!", data, err)
	}
	stats := verifier.Stats()
	if stats.Writes != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one accepted write", stats)
	}
	verdict := mustVerifyBlock(t, verifier, 12)
	if !verdict.OK || verdict.Chunks != 1 {
		t.Fatalf("Verify after the write = %+v, want one passing chunk", verdict)
	}
}

func TestRetireAndReuseBlock(t *testing.T) {
	verifier := newVerifier(t, testVerifierConfig())
	first := mustPutBlock(t, verifier, 12, "object-a", "alpha")
	if err := verifier.Retire(12); err != nil {
		t.Fatalf("Retire: %v", err)
	}
	info, ok := verifier.Block(12)
	if !ok || info.State != impl.BlockRetired {
		t.Fatalf("Block(12) after Retire = %+v/%v, want a retired block", info, ok)
	}
	if got := verifier.RetiredCount(); got != 1 {
		t.Fatalf("RetiredCount() = %d, want 1", got)
	}
	if _, err := verifier.Read(12); !errors.Is(err, impl.ErrBlockRetired) {
		t.Fatalf("Read of a retired block = %v, want ErrBlockRetired", err)
	}
	if _, err := verifier.Verify(12); !errors.Is(err, impl.ErrBlockRetired) {
		t.Fatalf("Verify of a retired block = %v, want ErrBlockRetired", err)
	}
	second, err := verifier.Reuse(12, "object-b")
	if err != nil {
		t.Fatalf("Reuse: %v", err)
	}
	if second.Block != 12 || second.ObjectID != "object-b" || second.Generation != first.Generation+1 {
		t.Fatalf("Reuse = %+v, want a new registration generation for block 12", second)
	}
	if got := verifier.RetiredCount(); got != 0 {
		t.Fatalf("RetiredCount() after Reuse = %d, want 0", got)
	}
	if got := verifier.BlockCount(); got != 1 {
		t.Fatalf("BlockCount() = %d, want the block number to stay reserved", got)
	}
	empty, err := verifier.Read(12)
	if err != nil || len(empty) != 0 {
		t.Fatalf("Read of a freshly reused block = %q/%v, want an empty content", empty, err)
	}
	if _, err := verifier.WriteThrough(second, []byte("gamma")); err != nil {
		t.Fatalf("WriteThrough after Reuse: %v", err)
	}
	data, err := verifier.Read(12)
	if err != nil || string(data) != "gamma" {
		t.Fatalf("Read after the reused write = %q/%v, want gamma", data, err)
	}
}

func TestPutRejectsInvalidInput(t *testing.T) {
	verifier := newVerifier(t, testVerifierConfig())
	if _, err := verifier.Put(0, "object-a", []byte("alpha")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with block zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := verifier.Put(12, "", []byte("alpha")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty object = %v, want ErrInvalidArgument", err)
	}
	if _, err := verifier.Put(12, "object-a", nil); !errors.Is(err, impl.ErrDataEmpty) {
		t.Fatalf("Put with empty content = %v, want ErrDataEmpty", err)
	}
	cfg := testVerifierConfig()
	cfg.MaxDataLen = 4
	tight := newVerifier(t, cfg)
	if _, err := tight.Put(12, "object-a", []byte("alpha")); !errors.Is(err, impl.ErrDataTooLarge) {
		t.Fatalf("Put beyond the content ceiling = %v, want ErrDataTooLarge", err)
	}
	mustPutBlock(t, verifier, 12, "object-a", "alpha")
	if _, err := verifier.Put(12, "object-b", []byte("beta")); !errors.Is(err, impl.ErrBlockExists) {
		t.Fatalf("duplicate Put = %v, want ErrBlockExists", err)
	}
	if got := verifier.BlockCount(); got != 1 {
		t.Fatalf("BlockCount() after rejected Put calls = %d, want 1", got)
	}
	stats := verifier.Stats()
	if stats.Rejected != 4 {
		t.Fatalf("Stats().Rejected = %d, want the four rejected calls on this verifier", stats.Rejected)
	}
}

func TestVerifyRetireAndSwitchRejectUnknownInput(t *testing.T) {
	verifier := newVerifier(t, testVerifierConfig())
	if _, err := verifier.Verify(99); !errors.Is(err, impl.ErrBlockMissing) {
		t.Fatalf("Verify of an unknown block = %v, want ErrBlockMissing", err)
	}
	if err := verifier.Retire(99); !errors.Is(err, impl.ErrBlockMissing) {
		t.Fatalf("Retire of an unknown block = %v, want ErrBlockMissing", err)
	}
	mustPutBlock(t, verifier, 12, "object-a", "alpha")
	if _, err := verifier.SwitchAlgorithm("md5"); !errors.Is(err, impl.ErrAlgorithmUnknown) {
		t.Fatalf("SwitchAlgorithm with an unsupported algorithm = %v, want ErrAlgorithmUnknown", err)
	}
	if _, err := verifier.SwitchAlgorithm(impl.AlgorithmCRC32C); !errors.Is(err, impl.ErrAlgorithmSame) {
		t.Fatalf("SwitchAlgorithm to the active algorithm = %v, want ErrAlgorithmSame", err)
	}
	if err := verifier.Retire(12); err != nil {
		t.Fatalf("Retire: %v", err)
	}
	if err := verifier.Retire(12); !errors.Is(err, impl.ErrBlockRetired) {
		t.Fatalf("repeated Retire = %v, want ErrBlockRetired", err)
	}
	if got := verifier.Algorithm(); got != impl.AlgorithmCRC32C {
		t.Fatalf("Algorithm() after rejected switches = %q, want crc32c", got)
	}
	if got := verifier.AlgorithmVersion(); got != 1 {
		t.Fatalf("AlgorithmVersion() after rejected switches = %d, want 1", got)
	}
	if got := verifier.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the accepted Put and Retire", got)
	}
}

func TestBlockCapacityKeepsNumbersReserved(t *testing.T) {
	cfg := testVerifierConfig()
	cfg.MaxBlocks = 2
	verifier := newVerifier(t, cfg)
	mustPutBlock(t, verifier, 12, "object-a", "alpha")
	mustPutBlock(t, verifier, 13, "object-b", "beta")
	if _, err := verifier.Put(14, "object-c", []byte("gamma")); !errors.Is(err, impl.ErrBlockLimit) {
		t.Fatalf("Put beyond the block ceiling = %v, want ErrBlockLimit", err)
	}
	if err := verifier.Retire(12); err != nil {
		t.Fatalf("Retire: %v", err)
	}
	if _, err := verifier.Put(14, "object-c", []byte("gamma")); !errors.Is(err, impl.ErrBlockLimit) {
		t.Fatalf("Put after a retire = %v, want the retired number to stay reserved", err)
	}
	if _, err := verifier.Reuse(12, "object-c"); err != nil {
		t.Fatalf("Reuse: %v", err)
	}
	if _, err := verifier.Put(14, "object-c", []byte("gamma")); !errors.Is(err, impl.ErrBlockLimit) {
		t.Fatalf("Put after a reuse = %v, want ErrBlockLimit", err)
	}
	if got := verifier.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() = %d, want 2", got)
	}
	if got := verifier.RetiredCount(); got != 0 {
		t.Fatalf("RetiredCount() = %d, want 0", got)
	}
}

func TestEvictStaysWithinBudget(t *testing.T) {
	cfg := testVerifierConfig()
	cfg.MaxVerdicts = 4
	cfg.EvictBudget = 2
	verifier := newVerifier(t, cfg)
	for block := uint64(12); block < 15; block++ {
		mustPutBlock(t, verifier, block, fmt.Sprintf("object-%d", block), "payload")
		mustVerifyBlock(t, verifier, block)
	}
	first, err := verifier.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.Cached != 1 || first.BudgetLeft != 0 {
		t.Fatalf("first Evict = %+v, want two dropped records and one cached", first)
	}
	if got := verifier.Verdicts(); len(got) != 1 {
		t.Fatalf("Verdicts() after the first eviction = %+v, want one conclusion", got)
	}
	second, err := verifier.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if second.Dropped != 1 || second.Cached != 0 || second.Generation <= first.Generation {
		t.Fatalf("second Evict = %+v, want the last conclusion dropped", second)
	}
	empty, err := verifier.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.BudgetLeft != cfg.EvictBudget || empty.Generation != second.Generation {
		t.Fatalf("empty Evict = %+v, want no change", empty)
	}
	if got := verifier.BlockCount(); got != 3 {
		t.Fatalf("BlockCount() after evictions = %d, want the block table untouched", got)
	}
	if _, err := verifier.Read(12); err != nil {
		t.Fatalf("Read after evictions: %v", err)
	}
	if _, err := verifier.Verify(12); err != nil {
		t.Fatalf("Verify after evictions: %v", err)
	}
}

func TestSnapshotRoundTripKeepsAlgorithmAndContent(t *testing.T) {
	cfg := testVerifierConfig()
	cfg.MaxBlocks = 8
	verifier := newVerifier(t, cfg)
	handle := mustPutBlock(t, verifier, 12, "object-a", "alpha")
	mustVerifyBlock(t, verifier, 12)
	if _, err := verifier.WriteThrough(handle, []byte("beta")); err != nil {
		t.Fatalf("WriteThrough: %v", err)
	}
	generation := verifier.Generation()
	data, err := verifier.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewBlockVerifier(impl.VerifierConfig{
		Algorithm:   impl.AlgorithmSHA256,
		MaxBlocks:   1,
		MaxDataLen:  8,
		ChunkSize:   1,
		MaxVerdicts: 1,
		EvictBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Algorithm(); got != impl.AlgorithmCRC32C {
		t.Fatalf("Algorithm() after restore = %q, want crc32c", got)
	}
	if got := fresh.AlgorithmVersion(); got != 1 {
		t.Fatalf("AlgorithmVersion() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != generation {
		t.Fatalf("Generation() after restore = %d, want %d", got, generation)
	}
	if got := fresh.BlockCount(); got != 1 {
		t.Fatalf("BlockCount() after restore = %d, want 1", got)
	}
	content, err := fresh.Read(12)
	if err != nil || string(content) != "beta" {
		t.Fatalf("Read(12) after restore = %q/%v, want beta", content, err)
	}
	if stored, ok := fresh.Verdict(12); ok && stored.OK {
		t.Fatalf("Verdict(12) after restore = %+v, want the stale conclusion invalidated", stored)
	}
	mustPutBlock(t, fresh, 13, "object-b", "gamma")
	verdict := mustVerifyBlock(t, fresh, 13)
	if verdict.Block != 13 || !verdict.OK {
		t.Fatalf("Verify(13) after restore = %+v, want a passing conclusion", verdict)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	verifier := newVerifier(t, testVerifierConfig())
	mustPutBlock(t, verifier, 12, "object-a", "alpha")
	mustVerifyBlock(t, verifier, 12)
	good, err := verifier.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-checksum-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := verifier.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := verifier.BlockCount(); got != 1 {
			t.Fatalf("BlockCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := verifier.Algorithm(); got != impl.AlgorithmCRC32C {
			t.Fatalf("Algorithm() after rejected payload %d = %q, want crc32c", i, got)
		}
		data, err := verifier.Read(12)
		if err != nil || string(data) != "alpha" {
			t.Fatalf("Read after rejected payload %d = %q/%v, want alpha", i, data, err)
		}
	}
	mustPutBlock(t, verifier, 13, "object-b", "beta")
	if got := verifier.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelBlocksAreIndependent(t *testing.T) {
	cfg := testVerifierConfig()
	cfg.MaxBlocks = 16
	cfg.MaxVerdicts = 64
	verifier := newVerifier(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			block := uint64(100 + index)
			payload := fmt.Sprintf("payload-%d", index)
			if _, err := verifier.Put(block, fmt.Sprintf("object-%d", index), []byte(payload)); err != nil {
				failures <- fmt.Errorf("Put(%d): %w", block, err)
				return
			}
			verdict, err := verifier.Verify(block)
			if err != nil {
				failures <- fmt.Errorf("Verify(%d): %w", block, err)
				return
			}
			if !verdict.OK {
				failures <- fmt.Errorf("Verify(%d) = %+v, want a passing conclusion", block, verdict)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel block: %v", err)
	}
	for i := 0; i < workers; i++ {
		block := uint64(100 + i)
		data, err := verifier.Read(block)
		if err != nil {
			t.Fatalf("Read(%d): %v", block, err)
		}
		if want := fmt.Sprintf("payload-%d", i); string(data) != want {
			t.Fatalf("Read(%d) = %q, want %q", block, data, want)
		}
		if _, ok := verifier.Verdict(block); !ok {
			t.Fatalf("Verdict(%d) missing after the parallel verifications", block)
		}
	}
	stats := verifier.Stats()
	if stats.Blocks != workers || stats.Puts != workers || stats.Verifies != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent blocks", stats)
	}
	if got := verifier.Generation(); got != 1+2*workers {
		t.Fatalf("Generation() = %d, want %d after %d accepted operations", got, 1+2*workers, 2*workers)
	}
}
