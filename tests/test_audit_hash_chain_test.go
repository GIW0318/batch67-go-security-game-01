package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-audit-hash-chain"
)

func testChainConfig() impl.ChainConfig {
	return impl.ChainConfig{
		MaxEntries:      8192,
		MaxPayloadBytes: 64,
		MaxActorBytes:   64,
	}
}

func appendAudit(t *testing.T, chain *impl.AuditHashChain, actor, action, payload string) impl.Entry {
	t.Helper()
	entry, err := chain.Append(actor, action, payload)
	if err != nil {
		t.Fatalf("Append(%q, %q, %q) failed: %v", actor, action, payload, err)
	}
	return entry
}

func TestConfigureAppliesChainBounds(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	cfg := testChainConfig()
	cfg.MaxEntries = 4096
	cfg.MaxPayloadBytes = 32
	if err := chain.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	got := chain.Config()
	if got.MaxEntries != 4096 || got.MaxPayloadBytes != 32 {
		t.Fatalf("config = %+v, want the replaced bounds", got)
	}
}

func TestNewChainAcceptsFirstEntryAtGenesis(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	if got := chain.Len(); got != 0 {
		t.Fatalf("Len() = %d, want an empty chain", got)
	}
	entry := appendAudit(t, chain, "svc-auth", "session.open", "payload")
	if entry.Seq != 1 {
		t.Fatalf("first sequence = %d, want 1", entry.Seq)
	}
	if entry.PrevHash != "" {
		t.Fatalf("first predecessor = %q, want the genesis marker", entry.PrevHash)
	}
	if entry.Hash == "" {
		t.Fatal("first entry has no digest")
	}
	if entry.Actor != "svc-auth" || entry.Action != "session.open" || entry.Payload != "payload" {
		t.Fatalf("first entry = %+v, want the recorded fields", entry)
	}
	if got := chain.Len(); got != 1 {
		t.Fatalf("Len() = %d, want 1", got)
	}
	head, ok := chain.Head()
	if !ok || head.Seq != 1 || head.Hash != entry.Hash {
		t.Fatalf("head = %+v/%v, want the first entry", head, ok)
	}
	digest, ok := chain.ChainDigest()
	if !ok || digest != entry.Hash {
		t.Fatalf("digest = %q/%v, want %q", digest, ok, entry.Hash)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	bad := testChainConfig()
	bad.MaxEntries = 0
	if err := chain.Configure(bad); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero capacity error = %v, want ErrInvalidArgument", err)
	}
	bad = testChainConfig()
	bad.MaxPayloadBytes = -1
	if err := chain.Configure(bad); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative payload bound error = %v, want ErrInvalidArgument", err)
	}
	got := chain.Config()
	if got.MaxEntries != 8192 || got.MaxPayloadBytes != 64 {
		t.Fatalf("config after rejected changes = %+v, want the original bounds", got)
	}
}

func TestAppendLinksEntriesToPredecessor(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	first := appendAudit(t, chain, "svc-auth", "session.open", "one")
	second := appendAudit(t, chain, "svc-auth", "session.refresh", "two")
	third := appendAudit(t, chain, "svc-auth", "session.close", "three")
	if second.Seq != 2 || third.Seq != 3 {
		t.Fatalf("sequences = %d/%d, want 2/3", second.Seq, third.Seq)
	}
	if second.PrevHash != first.Hash {
		t.Fatalf("second predecessor = %q, want %q", second.PrevHash, first.Hash)
	}
	if third.PrevHash != second.Hash {
		t.Fatalf("third predecessor = %q, want %q", third.PrevHash, second.Hash)
	}
	if first.Hash == "" || second.Hash == "" || third.Hash == "" {
		t.Fatal("an appended entry has an empty digest")
	}
	if first.Hash == second.Hash || second.Hash == third.Hash {
		t.Fatal("two entries share the same digest")
	}
}

func TestVerifyChainAcceptsIntactLog(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	for i := 0; i < 4; i++ {
		appendAudit(t, chain, "svc-auth", "session.event", fmt.Sprintf("payload-%d", i))
	}
	if err := chain.VerifyChain(); err != nil {
		t.Fatalf("VerifyChain failed: %v", err)
	}
	stats := chain.Stats()
	if stats.Entries != 4 || stats.Appended != 4 || stats.Verifications != 1 {
		t.Fatalf("stats = %+v, want four entries, four appends and one verification", stats)
	}
}

func TestEntryAtReturnsRecordedEntry(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	appendAudit(t, chain, "svc-auth", "session.open", "one")
	second := appendAudit(t, chain, "svc-auth", "session.refresh", "two")
	got, ok := chain.EntryAt(2)
	if !ok {
		t.Fatal("EntryAt(2) reported no entry")
	}
	if got.Seq != second.Seq || got.Actor != second.Actor || got.Action != second.Action ||
		got.Payload != second.Payload || got.PrevHash != second.PrevHash || got.Hash != second.Hash {
		t.Fatalf("entry = %+v, want %+v", got, second)
	}
	if _, ok := chain.EntryAt(0); ok {
		t.Fatal("EntryAt(0) returned an entry")
	}
	if _, ok := chain.EntryAt(3); ok {
		t.Fatal("EntryAt(3) returned an entry beyond the tail")
	}
}

func TestHeadAndDigestTrackChainTail(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	first := appendAudit(t, chain, "svc-auth", "session.open", "one")
	head, ok := chain.Head()
	if !ok || head.Seq != 1 || head.Hash != first.Hash {
		t.Fatalf("head = %+v/%v, want the first entry", head, ok)
	}
	second := appendAudit(t, chain, "svc-auth", "session.close", "two")
	head, ok = chain.Head()
	if !ok || head.Seq != 2 || head.Hash != second.Hash {
		t.Fatalf("head = %+v/%v, want the second entry", head, ok)
	}
	digest, ok := chain.ChainDigest()
	if !ok || digest != second.Hash {
		t.Fatalf("digest = %q/%v, want %q", digest, ok, second.Hash)
	}
}

func TestAppendRejectsEmptyActorOrAction(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	if _, err := chain.Append("", "session.open", "payload"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty actor error = %v, want ErrInvalidArgument", err)
	}
	if _, err := chain.Append("svc-auth", "", "payload"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty action error = %v, want ErrInvalidArgument", err)
	}
	if got := chain.Len(); got != 0 {
		t.Fatalf("Len() = %d, want no entries", got)
	}
	stats := chain.Stats()
	if stats.Entries != 0 || stats.Rejected != 2 || stats.Appended != 0 {
		t.Fatalf("stats = %+v, want two rejected appends and no entries", stats)
	}
}

func TestAppendRejectsOversizePayload(t *testing.T) {
	cfg := testChainConfig()
	cfg.MaxPayloadBytes = 4
	chain := impl.NewAuditHashChain(cfg)
	atLimit := appendAudit(t, chain, "svc-auth", "session.event", "1234")
	if atLimit.Payload != "1234" {
		t.Fatalf("payload = %q, want the accepted four-byte payload", atLimit.Payload)
	}
	if _, err := chain.Append("svc-auth", "session.event", "12345"); !errors.Is(err, impl.ErrPayloadTooLarge) {
		t.Fatalf("oversize payload error = %v, want ErrPayloadTooLarge", err)
	}
	if got := chain.Len(); got != 1 {
		t.Fatalf("Len() = %d, want 1", got)
	}
	stats := chain.Stats()
	if stats.Appended != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one append and one rejection", stats)
	}
}

func TestEntryLookupRejectsUnknownSequence(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	appendAudit(t, chain, "svc-auth", "session.open", "one")
	appendAudit(t, chain, "svc-auth", "session.close", "two")
	if _, ok := chain.EntryAt(0); ok {
		t.Fatal("EntryAt(0) returned an entry")
	}
	if _, ok := chain.EntryAt(3); ok {
		t.Fatal("EntryAt(3) returned an entry past the tail")
	}
	if _, ok := chain.EntryAt(^uint64(0)); ok {
		t.Fatal("EntryAt(max) returned an entry")
	}
}

func TestAppendEnforcesEntryCapacity(t *testing.T) {
	cfg := testChainConfig()
	cfg.MaxEntries = 2
	chain := impl.NewAuditHashChain(cfg)
	appendAudit(t, chain, "svc-auth", "session.open", "one")
	appendAudit(t, chain, "svc-auth", "session.close", "two")
	if _, err := chain.Append("svc-auth", "session.event", "three"); !errors.Is(err, impl.ErrEntryBudget) {
		t.Fatalf("capacity error = %v, want ErrEntryBudget", err)
	}
	if got := chain.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2", got)
	}
	head, ok := chain.Head()
	if !ok || head.Seq != 2 {
		t.Fatalf("head = %+v/%v, want sequence 2", head, ok)
	}
	stats := chain.Stats()
	if stats.Entries != 2 || stats.Appended != 2 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want two entries, two appends and one rejection", stats)
	}
}

func TestAppendStaysWithinHashBudget(t *testing.T) {
	cfg := testChainConfig()
	cfg.MaxEntries = 8192
	cfg.MaxPayloadBytes = 1
	chain := impl.NewAuditHashChain(cfg)
	for i := 0; i < 8192; i++ {
		appendAudit(t, chain, "svc-auth", "session.event", "p")
	}
	stats := chain.Stats()
	if stats.Entries != 8192 || stats.Appended != 8192 {
		t.Fatalf("stats = %+v, want 8192 entries and appends", stats)
	}
	if stats.AppendHashes > 8192 {
		t.Fatalf("append hashes = %d, want at most one per entry", stats.AppendHashes)
	}
	if stats.AppendHashes == 0 {
		t.Fatal("appends recorded no digest computation at all")
	}
	head, ok := chain.Head()
	if !ok || head.Seq != 8192 || head.Hash == "" {
		t.Fatalf("head = %+v/%v, want a filled tail at sequence 8192", head, ok)
	}
}

func TestCheckpointReopensAuditLog(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	first := appendAudit(t, chain, "svc-auth", "session.open", "one")
	appendAudit(t, chain, "svc-auth", "session.refresh", "two")
	third := appendAudit(t, chain, "svc-auth", "session.close", "three")
	data, err := chain.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	resumed := impl.NewAuditHashChain(testChainConfig())
	if err := resumed.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := resumed.Len(); got != 3 {
		t.Fatalf("resumed Len() = %d, want 3", got)
	}
	opened, ok := resumed.EntryAt(1)
	if !ok || opened.Seq != first.Seq || opened.Actor != first.Actor || opened.Payload != first.Payload || opened.Hash != first.Hash {
		t.Fatalf("resumed entry 1 = %+v/%v, want %+v", opened, ok, first)
	}
	opened, ok = resumed.EntryAt(3)
	if !ok || opened.Seq != third.Seq || opened.Actor != third.Actor || opened.Payload != third.Payload || opened.Hash != third.Hash {
		t.Fatalf("resumed entry 3 = %+v/%v, want %+v", opened, ok, third)
	}
	stats := resumed.Stats()
	if stats.Entries != 3 || stats.Restores != 1 {
		t.Fatalf("resumed stats = %+v, want three entries and one restore", stats)
	}
}

func TestDamagedAuditCheckpointIsRefused(t *testing.T) {
	chain := impl.NewAuditHashChain(testChainConfig())
	first := appendAudit(t, chain, "svc-auth", "session.open", "one")
	appendAudit(t, chain, "svc-auth", "session.close", "two")
	data, err := chain.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	truncated := append([]byte(nil), data...)
	truncated = truncated[:len(truncated)/2]
	if err := chain.Restore([]byte("not-a-checkpoint")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if err := chain.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := chain.Restore(truncated); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated restore error = %v, want ErrBadSnapshot", err)
	}
	if got := chain.Len(); got != 2 {
		t.Fatalf("Len() after rejected restores = %d, want 2", got)
	}
	kept, ok := chain.EntryAt(1)
	if !ok || kept.Hash != first.Hash || kept.Payload != "one" {
		t.Fatalf("entry 1 after rejected restores = %+v/%v, want %+v", kept, ok, first)
	}
}

func TestConcurrentAuditAppendsAreCounted(t *testing.T) {
	const workers = 32
	chain := impl.NewAuditHashChain(testChainConfig())
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			<-start
			_, errs[n] = chain.Append(fmt.Sprintf("worker-%02d", n), "concurrent", fmt.Sprintf("payload-%02d", n))
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("append %d failed: %v", i, err)
		}
	}
	if got := chain.Len(); got != workers {
		t.Fatalf("Len() = %d, want %d", got, workers)
	}
	stats := chain.Stats()
	if stats.Appended != workers || stats.Entries != workers {
		t.Fatalf("stats = %+v, want %d appends and entries", stats, workers)
	}
	if stats.AppendHashes > workers || stats.AppendHashes == 0 {
		t.Fatalf("append hashes = %d, want at most one per appended entry", stats.AppendHashes)
	}
}
