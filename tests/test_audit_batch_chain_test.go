package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-audit-chain-batch"
)

func testChainConfig() impl.Config {
	return impl.Config{
		MaxStreams:     8,
		MaxPending:     4,
		MaxRecordBytes: 64,
		BatchLimit:     8,
		SegmentRecords: 4,
		MaxSegments:    8,
		ByteBudget:     4096,
	}
}

func openStream(t *testing.T, c *impl.AuditChainBatch, stream string) {
	t.Helper()
	if err := c.RegisterStream(stream); err != nil {
		t.Fatalf("RegisterStream(%q) failed: %v", stream, err)
	}
}

func appendEvent(t *testing.T, c *impl.AuditChainBatch, stream string, seq uint64, payload string) impl.Receipt {
	t.Helper()
	receipt, err := c.Append(stream, seq, "alice", "login", []byte(payload))
	if err != nil {
		t.Fatalf("Append(%q, %d) failed: %v", stream, seq, err)
	}
	return receipt
}

func TestChainConfigurationRejectsUnboundedSegment(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	zeroSegments := testChainConfig()
	zeroSegments.SegmentRecords = 0
	if err := c.Configure(zeroSegments); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero segment error = %v, want ErrInvalidArgument", err)
	}
	zeroBudget := testChainConfig()
	zeroBudget.ByteBudget = 0
	if err := c.Configure(zeroBudget); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero budget error = %v, want ErrInvalidArgument", err)
	}
	good := testChainConfig()
	good.SegmentRecords = 8
	if err := c.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := c.Config(); cfg.SegmentRecords != 8 {
		t.Fatalf("segment records = %d, want 8", cfg.SegmentRecords)
	}
}

func TestNewChainReportsConfiguredBounds(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	cfg := c.Config()
	if cfg.MaxStreams != 8 || cfg.MaxPending != 4 || cfg.SegmentRecords != 4 || cfg.ByteBudget != 4096 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := c.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := c.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if streams := c.Streams(); len(streams) != 0 {
		t.Fatalf("streams = %v, want none", streams)
	}
	if stats := c.Stats(); stats.Appended != 0 || stats.Streams != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	if err := c.SetBudget(8192); err != nil {
		t.Fatalf("SetBudget(8192) failed: %v", err)
	}
	if budget := c.Budget(); budget != 8192 {
		t.Fatalf("budget after resize = %d, want 8192", budget)
	}
}

func TestSetBudgetRejectsNonPositive(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	if err := c.SetBudget(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero budget error = %v, want ErrInvalidArgument", err)
	}
	if err := c.SetBudget(-8); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative budget error = %v, want ErrInvalidArgument", err)
	}
	if err := c.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := c.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if stats := c.Stats(); stats.Bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", stats.Bytes)
	}
}

func TestRegisterStreamRejectsEmptyAndRepeat(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	if err := c.RegisterStream(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty stream error = %v, want ErrInvalidArgument", err)
	}
	openStream(t, c, "audit-a")
	if err := c.RegisterStream("audit-a"); !errors.Is(err, impl.ErrStreamExists) {
		t.Fatalf("repeat stream error = %v, want ErrStreamExists", err)
	}
	streams := c.Streams()
	if len(streams) != 1 || streams[0] != "audit-a" {
		t.Fatalf("streams = %v, want exactly audit-a", streams)
	}
	if stats := c.Stats(); stats.Streams != 1 {
		t.Fatalf("stream count = %d, want 1", stats.Streams)
	}
}

func TestAppendRejectsDuplicateSequence(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	openStream(t, c, "audit-a")
	first := appendEvent(t, c, "audit-a", 1, "first")
	if !first.Committed || first.Tip != 1 {
		t.Fatalf("first receipt = %+v, want a committed tip 1", first)
	}
	if _, err := c.Append("audit-a", 1, "bob", "replay", []byte("duplicate")); !errors.Is(err, impl.ErrSequenceTaken) {
		t.Fatalf("duplicate sequence error = %v, want ErrSequenceTaken", err)
	}
	tip, ok := c.Tip("audit-a")
	if !ok || tip.Seq != 1 || tip.Records != 1 {
		t.Fatalf("tip = %+v/%v, want sequence 1 with one record", tip, ok)
	}
	if stats := c.Stats(); stats.Appended != 1 || stats.Committed != 1 {
		t.Fatalf("stats = %+v, want one appended and one committed event", stats)
	}
}

func TestAppendRejectsUnknownStream(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	if _, err := c.Append("missing", 1, "alice", "login", []byte("x")); !errors.Is(err, impl.ErrStreamMissing) {
		t.Fatalf("unknown stream error = %v, want ErrStreamMissing", err)
	}
	if _, ok := c.Tip("missing"); ok {
		t.Fatal("unknown stream reported a chain tip")
	}
	if stats := c.Stats(); stats.Appended != 0 {
		t.Fatalf("appended count = %d, want 0", stats.Appended)
	}
}

func TestAppendSequentialEventsAdvanceTip(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	openStream(t, c, "audit-a")
	first := appendEvent(t, c, "audit-a", 1, "alpha")
	second := appendEvent(t, c, "audit-a", 2, "beta")
	third := appendEvent(t, c, "audit-a", 3, "gamma")
	if !first.Committed || !second.Committed || !third.Committed {
		t.Fatalf("receipts = %+v/%+v/%+v, want all committed", first, second, third)
	}
	if third.Tip != 3 || third.Pending != 0 || third.Segment != 1 {
		t.Fatalf("third receipt = %+v, want tip 3 on segment 1", third)
	}
	tip, ok := c.Tip("audit-a")
	if !ok || tip.Seq != 3 || tip.Records != 3 || tip.Pending != 0 {
		t.Fatalf("tip = %+v/%v, want sequence 3 with three records", tip, ok)
	}
	record, ok := c.Record("audit-a", 2)
	if !ok || record.Actor != "alice" || record.Action != "login" || record.Bytes != 4 {
		t.Fatalf("record 2 = %+v/%v, want the four-byte login event", record, ok)
	}
	if sequence := c.Sequence("audit-a"); sequence != 4 {
		t.Fatalf("next sequence = %d, want 4", sequence)
	}
	stats := c.Stats()
	if stats.Appended != 3 || stats.Committed != 3 || stats.Bytes != 14 {
		t.Fatalf("stats = %+v, want three events and fourteen payload bytes", stats)
	}
}

func TestAppendBatchCommitsContiguousRun(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	openStream(t, c, "audit-b")
	result, err := c.AppendBatch("audit-b", []impl.Entry{
		{Seq: 1, Actor: "alice", Action: "login", Payload: []byte("one")},
		{Seq: 2, Actor: "bob", Action: "update", Payload: []byte("two")},
		{Seq: 3, Actor: "carol", Action: "logout", Payload: []byte("three")},
	})
	if err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}
	if result.Committed != 3 || result.Pending != 0 || result.Duplicates != 0 {
		t.Fatalf("batch result = %+v, want three committed events", result)
	}
	if result.Tip != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want tip 3 with three receipts", result)
	}
	tip, ok := c.Tip("audit-b")
	if !ok || tip.Seq != 3 || tip.Records != 3 {
		t.Fatalf("tip = %+v/%v, want sequence 3 with three records", tip, ok)
	}
	record, ok := c.Record("audit-b", 3)
	if !ok || record.Actor != "carol" || record.Action != "logout" {
		t.Fatalf("record 3 = %+v/%v, want carol's logout", record, ok)
	}
	stats := c.Stats()
	if stats.Batches != 1 || stats.Committed != 3 || stats.Appended != 3 {
		t.Fatalf("stats = %+v, want one batch with three committed events", stats)
	}
}

func TestSealSegmentRollsActiveSegment(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	openStream(t, c, "audit-c")
	appendEvent(t, c, "audit-c", 1, "one")
	appendEvent(t, c, "audit-c", 2, "two")
	appendEvent(t, c, "audit-c", 3, "three")
	segment, err := c.Seal("audit-c")
	if err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	if segment.ID != 1 || segment.FirstSeq != 1 || segment.LastSeq != 3 || segment.Records != 3 || !segment.Sealed {
		t.Fatalf("sealed segment = %+v, want segment 1 covering 1..3", segment)
	}
	ids := c.SegmentIDs("audit-c")
	if len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("segment ids = %v, want [1]", ids)
	}
	if _, ok := c.Segment("audit-c", 1); !ok {
		t.Fatal("sealed segment 1 is not visible")
	}
	tip, ok := c.Tip("audit-c")
	if !ok || tip.Seq != 3 || tip.Segment != 2 {
		t.Fatalf("tip = %+v/%v, want sequence 3 waiting on segment 2", tip, ok)
	}
	next := appendEvent(t, c, "audit-c", 4, "four")
	if !next.Committed || next.Segment != 2 || next.Tip != 4 {
		t.Fatalf("next receipt = %+v, want event 4 on segment 2", next)
	}
}

func TestVerifyReportsIntactRange(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	openStream(t, c, "audit-d")
	appendEvent(t, c, "audit-d", 1, "one")
	appendEvent(t, c, "audit-d", 2, "two")
	appendEvent(t, c, "audit-d", 3, "three")
	if _, err := c.Seal("audit-d"); err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	result, err := c.VerifyRange("audit-d", 1, 3)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !result.Valid || result.Checked != 3 || result.Segments != 1 {
		t.Fatalf("verify result = %+v, want three checked records in one segment", result)
	}
	if result.FirstSeq != 1 || result.LastSeq != 3 {
		t.Fatalf("verify range = %d..%d, want 1..3", result.FirstSeq, result.LastSeq)
	}
	whole, err := c.VerifyAll("audit-d")
	if err != nil {
		t.Fatalf("VerifyAll failed: %v", err)
	}
	if !whole.Valid || whole.Checked != 3 {
		t.Fatalf("whole verify = %+v, want three valid records", whole)
	}
}

func TestCompactDropsOldestSealedSegments(t *testing.T) {
	cfg := testChainConfig()
	cfg.SegmentRecords = 2
	c := impl.NewAuditChainBatch(cfg)
	openStream(t, c, "audit-e")
	for seq := uint64(1); seq <= 6; seq++ {
		appendEvent(t, c, "audit-e", seq, "event")
		if seq%2 == 0 {
			if _, err := c.Seal("audit-e"); err != nil {
				t.Fatalf("Seal after %d failed: %v", seq, err)
			}
		}
	}
	if ids := c.SegmentIDs("audit-e"); len(ids) != 3 {
		t.Fatalf("segment ids = %v, want three sealed segments", ids)
	}
	freed, err := c.PruneSegments("audit-e", 1)
	if err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	if freed <= 0 {
		t.Fatalf("freed bytes = %d, want a positive amount", freed)
	}
	ids := c.SegmentIDs("audit-e")
	if len(ids) != 1 || ids[0] != 3 {
		t.Fatalf("segment ids after compact = %v, want [3]", ids)
	}
	if _, ok := c.Record("audit-e", 1); ok {
		t.Fatal("record 1 from a dropped segment is still visible")
	}
	if _, ok := c.Record("audit-e", 5); !ok {
		t.Fatal("record 5 from the retained segment is missing")
	}
	if stats := c.Stats(); stats.Compacted != 2 {
		t.Fatalf("compacted count = %d, want 2", stats.Compacted)
	}
}

func TestPendingBufferStopsAtLimit(t *testing.T) {
	cfg := testChainConfig()
	cfg.MaxPending = 3
	c := impl.NewAuditChainBatch(cfg)
	openStream(t, c, "audit-f")
	for offset, seq := range []uint64{3, 4, 5} {
		receipt := appendEvent(t, c, "audit-f", seq, "gap")
		if receipt.Committed {
			t.Fatalf("sequence %d committed while its gap was open", seq)
		}
		if receipt.Pending != offset+1 {
			t.Fatalf("pending after sequence %d = %d, want %d", seq, receipt.Pending, offset+1)
		}
	}
	if pending := c.BufferedCount("audit-f"); pending != 3 {
		t.Fatalf("pending count = %d, want 3", pending)
	}
	tip, ok := c.Tip("audit-f")
	if !ok || tip.Seq != 0 || tip.Pending != 3 {
		t.Fatalf("tip = %+v/%v, want no committed sequence and three pending", tip, ok)
	}
	if _, err := c.Append("audit-f", 6, "alice", "login", []byte("overflow")); !errors.Is(err, impl.ErrPendingBudget) {
		t.Fatalf("overflow error = %v, want ErrPendingBudget", err)
	}
	if pending := c.BufferedCount("audit-f"); pending != 3 {
		t.Fatalf("pending count after rejection = %d, want 3", pending)
	}
	if stats := c.Stats(); stats.Pending != 3 {
		t.Fatalf("stats pending = %d, want 3", stats.Pending)
	}
}

func TestByteBudgetStopsExtraPayload(t *testing.T) {
	cfg := testChainConfig()
	cfg.ByteBudget = 100
	cfg.MaxRecordBytes = 64
	c := impl.NewAuditChainBatch(cfg)
	openStream(t, c, "audit-g")
	appendEvent(t, c, "audit-g", 1, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if bytes := c.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	appendEvent(t, c, "audit-g", 2, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	if bytes := c.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	if _, err := c.Append("audit-g", 3, "alice", "login", []byte("cccccccccccccccccccccccccccccccccccccccc")); !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("over-budget error = %v, want ErrByteBudget", err)
	}
	if bytes := c.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if pending := c.BufferedCount("audit-g"); pending != 0 {
		t.Fatalf("pending count = %d, want 0", pending)
	}
	if stats := c.Stats(); stats.Bytes != 80 {
		t.Fatalf("stats bytes = %d, want 80", stats.Bytes)
	}
}

func TestCheckpointRoundTripKeepsTip(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	openStream(t, c, "audit-h")
	appendEvent(t, c, "audit-h", 1, "one")
	appendEvent(t, c, "audit-h", 2, "two")
	appendEvent(t, c, "audit-h", 3, "three")
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	next := impl.NewAuditChainBatch(testChainConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	tip, ok := next.Tip("audit-h")
	if !ok || tip.Seq != 3 || tip.Records != 3 {
		t.Fatalf("restored tip = %+v/%v, want sequence 3 with three records", tip, ok)
	}
	record, ok := next.Record("audit-h", 2)
	if !ok || record.Actor != "alice" || record.Action != "login" {
		t.Fatalf("restored record 2 = %+v/%v, want alice's login", record, ok)
	}
	resumed := appendEvent(t, next, "audit-h", 4, "four")
	if !resumed.Committed || resumed.Tip != 4 {
		t.Fatalf("resumed receipt = %+v, want a committed tip 4", resumed)
	}
}

func TestConcurrentStreamsAppendIndependently(t *testing.T) {
	c := impl.NewAuditChainBatch(testChainConfig())
	const workers = 8
	names := make([]string, workers)
	for i := 0; i < workers; i++ {
		names[i] = fmt.Sprintf("stream-%02d", i)
		openStream(t, c, names[i])
	}
	receipts := make([]impl.Receipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = c.Append(names[idx], 1, "alice", "login", []byte("payload"))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Append on %q failed: %v", names[i], err)
		}
	}
	for i, receipt := range receipts {
		if !receipt.Committed || receipt.Tip != 1 {
			t.Fatalf("receipt for %q = %+v, want a committed tip 1", names[i], receipt)
		}
	}
	stats := c.Stats()
	if stats.Streams != workers || stats.Committed != workers || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want %d independent committed streams", stats, workers)
	}
}
