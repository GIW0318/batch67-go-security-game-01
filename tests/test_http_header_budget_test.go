package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-http-header-budget"
)

func testBudgetConfig() impl.BudgetConfig {
	return impl.BudgetConfig{
		MaxStreams:  4,
		MaxBytes:    300,
		MaxFields:   6,
		WindowBytes: 1000,
	}
}

func newTestBudget(t *testing.T, cfg impl.BudgetConfig) *impl.HeaderBudget {
	t.Helper()
	return impl.NewHeaderBudget(cfg)
}

func mustBegin(t *testing.T, b *impl.HeaderBudget, streamID string) impl.HeaderExchange {
	t.Helper()
	x, err := b.Begin(streamID)
	if err != nil {
		t.Fatalf("Begin(%q) failed: %v", streamID, err)
	}
	return x
}

func mustAppend(t *testing.T, b *impl.HeaderBudget, streamID, name, value string) impl.HeaderExchange {
	t.Helper()
	x, err := b.Append(streamID, name, value)
	if err != nil {
		t.Fatalf("Append(%q, %q) failed: %v", streamID, name, err)
	}
	return x
}

func TestNewBudgetStartsEmpty(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	if got := b.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := b.BytesUsed(); got != 0 {
		t.Fatalf("BytesUsed() = %d, want 0", got)
	}
	if got := b.WindowRemaining(); got != 1000 {
		t.Fatalf("WindowRemaining() = %d, want 1000", got)
	}
	x := mustBegin(t, b, "s1")
	if x.StreamID != "s1" || x.State != impl.HeadersOpen || x.Bytes != 0 || x.Fields != 0 {
		t.Fatalf("exchange = %+v, want a fresh open exchange", x)
	}
	if got := b.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
}

func TestConfigureReplacesBudgetLimits(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	cfg := impl.BudgetConfig{
		MaxStreams:  6,
		MaxBytes:    800,
		MaxFields:   10,
		WindowBytes: 4000,
	}
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := b.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("s-%d", i)
		mustBegin(t, b, id)
		mustAppend(t, b, id, "x", "y")
	}
	if got := b.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
	if got := b.WindowRemaining(); got != 4000-6*34 {
		t.Fatalf("WindowRemaining() = %d, want %d", got, 4000-6*34)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	cases := []impl.BudgetConfig{
		{MaxStreams: 0, MaxBytes: 300, MaxFields: 6, WindowBytes: 1000},
		{MaxStreams: 4, MaxBytes: 0, MaxFields: 6, WindowBytes: 1000},
		{MaxStreams: 4, MaxBytes: 300, MaxFields: 0, WindowBytes: 1000},
		{MaxStreams: 4, MaxBytes: 300, MaxFields: 6, WindowBytes: 0},
	}
	for i, cfg := range cases {
		if err := b.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := b.Config(); got != testBudgetConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestBeginRecordsOpenExchange(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	mustBegin(t, b, "s1")
	x, ok := b.ExchangeOf("s1")
	if !ok || x.State != impl.HeadersOpen || x.Bytes != 0 || x.Fields != 0 {
		t.Fatalf("exchange = %+v/%v, want the open exchange", x, ok)
	}
	if got := b.OpenCount(); got != 1 {
		t.Fatalf("OpenCount() = %d, want 1", got)
	}
	stats := b.Stats()
	if stats.Streams != 1 || stats.Open != 1 || stats.Committed != 0 {
		t.Fatalf("stats = %+v, want one open exchange", stats)
	}
}

func TestAppendAccountsBytesAndFields(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	mustBegin(t, b, "s1")
	mustAppend(t, b, "s1", "a", "1")
	x := mustAppend(t, b, "s1", "bb", "22")
	if x.Bytes != 70 || x.Fields != 2 || x.State != impl.HeadersOpen {
		t.Fatalf("exchange = %+v, want 70 bytes in two fields", x)
	}
	if got := b.HeaderBytes("s1"); got != 70 {
		t.Fatalf("HeaderBytes() = %d, want 70", got)
	}
	if got := b.FieldCount("s1"); got != 2 {
		t.Fatalf("FieldCount() = %d, want 2", got)
	}
	if got := b.BytesUsed(); got != 70 {
		t.Fatalf("BytesUsed() = %d, want 70", got)
	}
	if got := b.WindowRemaining(); got != 930 {
		t.Fatalf("WindowRemaining() = %d, want 930", got)
	}
}

func TestCommitSealsHeaders(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	mustBegin(t, b, "s1")
	mustAppend(t, b, "s1", "x-trace", "abc")
	committed, err := b.Commit("s1")
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if committed.State != impl.HeadersCommitted || committed.Bytes != 42 || committed.Fields != 1 {
		t.Fatalf("exchange = %+v, want the committed exchange", committed)
	}
	if got := b.CommittedCount(); got != 1 {
		t.Fatalf("CommittedCount() = %d, want 1", got)
	}
	if got := b.OpenCount(); got != 0 {
		t.Fatalf("OpenCount() = %d, want 0", got)
	}
	if v, ok := b.Lookup("s1", "x-trace"); !ok || v != "abc" {
		t.Fatalf("Lookup() = %q/%v, want abc", v, ok)
	}
	if got := b.Fields("s1"); len(got) != 1 || got[0].Name != "x-trace" {
		t.Fatalf("Fields() = %+v, want the committed field", got)
	}
	if got := b.Stats().Committed; got != 1 {
		t.Fatalf("Stats().Committed = %d, want 1", got)
	}
}

func TestResetReleasesWindow(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	mustBegin(t, b, "s1")
	mustAppend(t, b, "s1", "a", "1")
	if err := b.Reset("s1"); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if got := b.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := b.BytesUsed(); got != 0 {
		t.Fatalf("BytesUsed() = %d, want 0", got)
	}
	if got := b.WindowRemaining(); got != 1000 {
		t.Fatalf("WindowRemaining() = %d, want 1000", got)
	}
	if got := b.Stats().Discarded; got != 1 {
		t.Fatalf("Stats().Discarded = %d, want 1", got)
	}
	mustBegin(t, b, "s1")
	if got := b.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want the stream id to be reusable", got)
	}
}

func TestBeginRejectsDuplicateStream(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	mustBegin(t, b, "s1")
	if _, err := b.Begin("s1"); !errors.Is(err, impl.ErrDuplicateStream) {
		t.Fatalf("duplicate stream error = %v, want ErrDuplicateStream", err)
	}
	if got := b.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	if got := b.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestAppendRejectsUnknownStream(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	if _, err := b.Append("missing", "a", "1"); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("append unknown error = %v, want ErrStreamNotFound", err)
	}
	if _, err := b.Commit("missing"); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("commit unknown error = %v, want ErrStreamNotFound", err)
	}
	if _, ok := b.ExchangeOf("missing"); ok {
		t.Fatalf("ExchangeOf(missing) = true, want false")
	}
}

func TestAppendRejectsEmptyName(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	mustBegin(t, b, "s1")
	if _, err := b.Append("s1", "", "value"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty name error = %v, want ErrInvalidArgument", err)
	}
	if got := b.HeaderBytes("s1"); got != 0 {
		t.Fatalf("HeaderBytes() = %d, want 0", got)
	}
	if got := b.BytesUsed(); got != 0 {
		t.Fatalf("BytesUsed() = %d, want 0", got)
	}
}

func TestAppendRejectsCommittedExchange(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	mustBegin(t, b, "s1")
	mustAppend(t, b, "s1", "a", "1")
	if _, err := b.Commit("s1"); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if _, err := b.Append("s1", "b", "2"); !errors.Is(err, impl.ErrHeadersCommitted) {
		t.Fatalf("append after commit error = %v, want ErrHeadersCommitted", err)
	}
	if got := b.HeaderBytes("s1"); got != 34 {
		t.Fatalf("HeaderBytes() = %d, want the committed bytes only", got)
	}
	state, err := b.StateOf("s1")
	if err != nil || state != impl.HeadersCommitted {
		t.Fatalf("StateOf() = %q/%v, want committed", state, err)
	}
}

func TestExchangeByteLimitEnforced(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.MaxBytes = 100
	b := newTestBudget(t, cfg)
	mustBegin(t, b, "s1")
	mustAppend(t, b, "s1", "aaaa", strings.Repeat("v", 24))
	if _, err := b.Append("s1", "aaaa", strings.Repeat("v", 24)); !errors.Is(err, impl.ErrExchangeBytes) {
		t.Fatalf("exchange byte error = %v, want ErrExchangeBytes", err)
	}
	if got := b.HeaderBytes("s1"); got != 60 {
		t.Fatalf("HeaderBytes() = %d, want 60", got)
	}
	if got := b.BytesUsed(); got != 60 {
		t.Fatalf("BytesUsed() = %d, want 60", got)
	}
	if got := b.FieldCount("s1"); got != 1 {
		t.Fatalf("FieldCount() = %d, want 1", got)
	}
}

func TestWindowBudgetEnforcedAndReleased(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.MaxBytes = 200
	cfg.WindowBytes = 100
	b := newTestBudget(t, cfg)
	mustBegin(t, b, "s1")
	mustBegin(t, b, "s2")
	mustAppend(t, b, "s1", "aaaa", strings.Repeat("v", 44))
	if got := b.WindowRemaining(); got != 20 {
		t.Fatalf("WindowRemaining() = %d, want 20", got)
	}
	if _, err := b.Append("s2", "aaaa", "vvvv"); !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("window budget error = %v, want ErrByteBudget", err)
	}
	if got := b.HeaderBytes("s2"); got != 0 {
		t.Fatalf("HeaderBytes(s2) = %d, want 0", got)
	}
	if err := b.Reset("s1"); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	mustAppend(t, b, "s2", "aaaa", "vvvv")
	if got := b.HeaderBytes("s2"); got != 40 {
		t.Fatalf("HeaderBytes(s2) = %d, want 40", got)
	}
}

func TestSnapshotRestoresExchangesAndWindow(t *testing.T) {
	b := newTestBudget(t, testBudgetConfig())
	mustBegin(t, b, "s1")
	mustAppend(t, b, "s1", "a", "1")
	mustAppend(t, b, "s1", "bb", "22")
	if _, err := b.Commit("s1"); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	mustBegin(t, b, "s2")
	mustAppend(t, b, "s2", "c", "3")
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewHeaderBudget(testBudgetConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	s1, ok := restored.ExchangeOf("s1")
	if !ok || s1.State != impl.HeadersCommitted || s1.Bytes != 70 || s1.Fields != 2 {
		t.Fatalf("restored exchange = %+v/%v, want the committed 70-byte exchange", s1, ok)
	}
	s2, ok := restored.ExchangeOf("s2")
	if !ok || s2.State != impl.HeadersOpen || s2.Bytes != 34 || s2.Fields != 1 {
		t.Fatalf("restored exchange = %+v/%v, want the open 34-byte exchange", s2, ok)
	}
	if got := restored.BytesUsed(); got != 104 {
		t.Fatalf("BytesUsed() = %d, want 104", got)
	}
	if got := restored.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != "s1" || order[1] != "s2" {
		t.Fatalf("Order() = %v, want [s1 s2]", order)
	}
}

func TestConcurrentBeginDifferentStreams(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.MaxStreams = 16
	b := newTestBudget(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = b.Begin(fmt.Sprintf("con-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Begin %d failed: %v", i, err)
		}
	}
	if got := b.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	if got := b.OpenCount(); got != workers {
		t.Fatalf("OpenCount() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := b.ExchangeOf(fmt.Sprintf("con-%02d", i)); !ok {
			t.Fatalf("stream %d missing after concurrent begins", i)
		}
	}
}
