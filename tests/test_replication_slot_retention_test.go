package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-replication-slot-retention"
)

func testRetentionConfig() impl.SlotRetentionConfig {
	return impl.SlotRetentionConfig{
		MaxSlots:      8,
		MaxSegments:   8,
		RecycleBudget: 2,
		MaxPending:    2,
	}
}

func newRetentionLedger(t *testing.T, cfg impl.SlotRetentionConfig) *impl.SlotRetentionLedger {
	t.Helper()
	ledger := impl.NewSlotRetentionLedger(cfg)
	if ledger == nil {
		t.Fatal("NewSlotRetentionLedger returned nil")
	}
	return ledger
}

func mustCreateSlot(t *testing.T, ledger *impl.SlotRetentionLedger, name string) impl.SlotHandle {
	t.Helper()
	handle, err := ledger.CreateSlot(name)
	if err != nil {
		t.Fatalf("CreateSlot(%s): %v", name, err)
	}
	return handle
}

func mustAdvanceSlot(t *testing.T, ledger *impl.SlotRetentionLedger, handle impl.SlotHandle, lsn uint64) impl.AdvanceReceipt {
	t.Helper()
	receipt, err := ledger.Advance(handle, lsn)
	if err != nil {
		t.Fatalf("Advance(%s, %d): %v", handle.Name, lsn, err)
	}
	return receipt
}

func TestNewRetentionLedgerStartsEmpty(t *testing.T) {
	cfg := testRetentionConfig()
	ledger := newRetentionLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := ledger.RetainedFrom(); got != 0 {
		t.Fatalf("RetainedFrom() = %d, want the start of the log", got)
	}
	if got := ledger.LogEnd(); got != 0 {
		t.Fatalf("LogEnd() = %d, want an empty log", got)
	}
	if got := ledger.SlotCount(); got != 0 {
		t.Fatalf("SlotCount() = %d, want 0", got)
	}
	if got := ledger.PendingAdvances(); got != 0 {
		t.Fatalf("PendingAdvances() = %d, want 0", got)
	}
	if got := ledger.Slots(); len(got) != 0 {
		t.Fatalf("Slots() = %v, want no slots", got)
	}
	if got := ledger.SlotView(); len(got) != 0 {
		t.Fatalf("SlotView() = %+v, want no slots", got)
	}
	if got := ledger.Segments(); len(got) != 0 {
		t.Fatalf("Segments() = %+v, want no retained segments", got)
	}
	if got := ledger.RetainedBytes(); got != 0 {
		t.Fatalf("RetainedBytes() = %d, want 0", got)
	}
	if _, ok := ledger.Slot("slot-a"); ok {
		t.Fatal("Slot reported a slot that was never created")
	}
	stats := ledger.Stats()
	if stats.Slots != 0 || stats.Segments != 0 || stats.RetainedBytes != 0 || stats.Advances != 0 || stats.Recycles != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	audit := ledger.Reconcile()
	if !audit.Consistent || audit.Slots != 0 || audit.Segments != 0 || audit.RetainedFrom != 0 || audit.LogEnd != 0 || audit.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty ledger", audit)
	}
	handle := mustCreateSlot(t, ledger, "slot-a")
	if handle.Name != "slot-a" || handle.Generation != 1 {
		t.Fatalf("CreateSlot = %+v, want slot-a at generation 1", handle)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the creation", got)
	}
	record, ok := ledger.Slot("slot-a")
	if !ok || record.RestartLSN != 0 || record.ConfirmedLSN != 0 || record.Lag != 0 || record.Generation != 1 || record.Advances != 0 {
		t.Fatalf("Slot(slot-a) = %+v/%v, want a fresh slot", record, ok)
	}
	if got := ledger.Slots(); len(got) != 1 || got[0] != "slot-a" {
		t.Fatalf("Slots() = %v, want [slot-a]", got)
	}
	if got := ledger.SlotView(); len(got) != 1 || got[0].Name != "slot-a" {
		t.Fatalf("SlotView() = %+v, want slot-a", got)
	}
	receipt := mustAdvanceSlot(t, ledger, handle, 30)
	if receipt.Name != "slot-a" || receipt.ConfirmedLSN != 30 || receipt.Lag != 0 || receipt.SlotGeneration != 1 || receipt.Generation != 3 {
		t.Fatalf("Advance = %+v, want 30 confirmed at generation 3", receipt)
	}
	if got := ledger.LogEnd(); got != 30 {
		t.Fatalf("LogEnd() = %d, want 30", got)
	}
	if got := ledger.RetainedFrom(); got != 0 {
		t.Fatalf("RetainedFrom() = %d, want 0", got)
	}
	if got := ledger.RetainedBytes(); got != 30 {
		t.Fatalf("RetainedBytes() = %d, want 30", got)
	}
	if got := ledger.Segments(); len(got) != 1 || got[0].From != 0 || got[0].To != 30 {
		t.Fatalf("Segments() = %+v, want one segment [0,30)", got)
	}
	stats = ledger.Stats()
	if stats.Slots != 1 || stats.Segments != 1 || stats.RetainedBytes != 30 || stats.Advances != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one slot and one segment", stats)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testRetentionConfig()
	ledger := newRetentionLedger(t, cfg)
	wider := impl.SlotRetentionConfig{MaxSlots: 16, MaxSegments: 12, RecycleBudget: 4, MaxPending: 4}
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	invalid := []struct {
		name string
		cfg  impl.SlotRetentionConfig
	}{
		{"zero slots", impl.SlotRetentionConfig{MaxSlots: 0, MaxSegments: 8, RecycleBudget: 2, MaxPending: 2}},
		{"negative segments", impl.SlotRetentionConfig{MaxSlots: 8, MaxSegments: -1, RecycleBudget: 2, MaxPending: 2}},
		{"zero budget", impl.SlotRetentionConfig{MaxSlots: 8, MaxSegments: 8, RecycleBudget: 0, MaxPending: 2}},
		{"zero pending", impl.SlotRetentionConfig{MaxSlots: 8, MaxSegments: 8, RecycleBudget: 2, MaxPending: 0}},
	}
	for _, testCase := range invalid {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected configurations = %d, want 2", got)
	}
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after a second accepted configuration", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRetentionConfig()
	ledger := newRetentionLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SlotRetentionConfig
	}{
		{"empty", impl.SlotRetentionConfig{}},
		{"negative slots", impl.SlotRetentionConfig{MaxSlots: -2, MaxSegments: 8, RecycleBudget: 2, MaxPending: 2}},
		{"negative budget", impl.SlotRetentionConfig{MaxSlots: 8, MaxSegments: 8, RecycleBudget: -3, MaxPending: 2}},
		{"negative pending", impl.SlotRetentionConfig{MaxSlots: 8, MaxSegments: 8, RecycleBudget: 2, MaxPending: -1}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := ledger.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAdvanceMovesConfirmedPosition(t *testing.T) {
	cfg := testRetentionConfig()
	cfg.MaxSlots = 4
	ledger := newRetentionLedger(t, cfg)
	first := mustCreateSlot(t, ledger, "slot-a")
	second := mustCreateSlot(t, ledger, "slot-b")
	firstReceipt := mustAdvanceSlot(t, ledger, first, 10)
	if firstReceipt.ConfirmedLSN != 10 || firstReceipt.Lag != 0 || firstReceipt.Generation != 4 {
		t.Fatalf("Advance(slot-a, 10) = %+v, want confirmed 10 at generation 4", firstReceipt)
	}
	secondReceipt := mustAdvanceSlot(t, ledger, second, 25)
	if secondReceipt.ConfirmedLSN != 25 || secondReceipt.Generation != 5 {
		t.Fatalf("Advance(slot-b, 25) = %+v, want confirmed 25 at generation 5", secondReceipt)
	}
	if got := ledger.LogEnd(); got != 25 {
		t.Fatalf("LogEnd() = %d, want 25", got)
	}
	lagging, ok := ledger.Slot("slot-a")
	if !ok || lagging.ConfirmedLSN != 10 || lagging.Lag != 15 {
		t.Fatalf("Slot(slot-a) = %+v/%v, want confirmed 10 with lag 15", lagging, ok)
	}
	thirdReceipt := mustAdvanceSlot(t, ledger, first, 20)
	if thirdReceipt.ConfirmedLSN != 20 || thirdReceipt.Lag != 5 || thirdReceipt.Generation != 6 {
		t.Fatalf("Advance(slot-a, 20) = %+v, want confirmed 20 at generation 6", thirdReceipt)
	}
	if got := ledger.Slots(); len(got) != 2 || got[0] != "slot-a" || got[1] != "slot-b" {
		t.Fatalf("Slots() = %v, want [slot-a slot-b]", got)
	}
	view := ledger.SlotView()
	if len(view) != 2 || view[0].Name != "slot-a" || view[0].ConfirmedLSN != 20 || view[1].Name != "slot-b" || view[1].ConfirmedLSN != 25 {
		t.Fatalf("SlotView() = %+v, want slot-a at 20 and slot-b at 25", view)
	}
	segments := ledger.Segments()
	if len(segments) != 2 || segments[0].From != 0 || segments[0].To != 10 || segments[1].From != 10 || segments[1].To != 25 {
		t.Fatalf("Segments() = %+v, want [0,10) and [10,25)", segments)
	}
	if got := ledger.RetainedBytes(); got != 25 {
		t.Fatalf("RetainedBytes() = %d, want 25", got)
	}
	stats := ledger.Stats()
	if stats.Slots != 2 || stats.Segments != 2 || stats.RetainedBytes != 25 || stats.Advances != 3 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two slots over two segments", stats)
	}
}

func TestTwoPhaseAdvanceCommitsOnce(t *testing.T) {
	cfg := testRetentionConfig()
	cfg.MaxPending = 1
	ledger := newRetentionLedger(t, cfg)
	handle := mustCreateSlot(t, ledger, "slot-a")
	token, err := ledger.BeginAdvance(handle, 50)
	if err != nil {
		t.Fatalf("BeginAdvance: %v", err)
	}
	if token.ID == "" || token.Name != "slot-a" || token.SlotGeneration != 1 || token.TargetLSN != 50 {
		t.Fatalf("BeginAdvance = %+v, want a token for slot-a at position 50", token)
	}
	if got := ledger.PendingAdvances(); got != 1 {
		t.Fatalf("PendingAdvances() = %d, want 1", got)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after BeginAdvance = %d, want 2", got)
	}
	if record, ok := ledger.Slot("slot-a"); !ok || record.ConfirmedLSN != 0 {
		t.Fatalf("Slot(slot-a) = %+v/%v, want the position unchanged while prepared", record, ok)
	}
	if _, err := ledger.BeginAdvance(handle, 60); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("second BeginAdvance = %v, want ErrPendingLimit", err)
	}
	receipt, err := ledger.CommitAdvance(token)
	if err != nil {
		t.Fatalf("CommitAdvance: %v", err)
	}
	if receipt.ConfirmedLSN != 50 || receipt.Generation != 3 || receipt.SlotGeneration != 1 {
		t.Fatalf("CommitAdvance = %+v, want confirmed 50 at generation 3", receipt)
	}
	if got := ledger.PendingAdvances(); got != 0 {
		t.Fatalf("PendingAdvances() after the commit = %d, want 0", got)
	}
	if got := ledger.LogEnd(); got != 50 {
		t.Fatalf("LogEnd() = %d, want 50", got)
	}
	if _, err := ledger.CommitAdvance(token); !errors.Is(err, impl.ErrAdvanceMissing) {
		t.Fatalf("repeated CommitAdvance = %v, want ErrAdvanceMissing", err)
	}
	second, err := ledger.BeginAdvance(handle, 70)
	if err != nil {
		t.Fatalf("BeginAdvance: %v", err)
	}
	if err := ledger.AbortAdvance(second); err != nil {
		t.Fatalf("AbortAdvance: %v", err)
	}
	if got := ledger.PendingAdvances(); got != 0 {
		t.Fatalf("PendingAdvances() after the abort = %d, want 0", got)
	}
	if got := ledger.Generation(); got != 3 {
		t.Fatalf("Generation() after the abort = %d, want 3", got)
	}
	if _, err := ledger.CommitAdvance(second); !errors.Is(err, impl.ErrAdvanceMissing) {
		t.Fatalf("CommitAdvance after the abort = %v, want ErrAdvanceMissing", err)
	}
	stats := ledger.Stats()
	if stats.Advances != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one accepted advance and three rejections", stats)
	}
}

func TestRecycleDropsSegmentsWithinBudget(t *testing.T) {
	cfg := testRetentionConfig()
	ledger := newRetentionLedger(t, cfg)
	handle := mustCreateSlot(t, ledger, "slot-a")
	for lsn := uint64(10); lsn <= 40; lsn += 10 {
		mustAdvanceSlot(t, ledger, handle, lsn)
	}
	if got := ledger.Segments(); len(got) != 4 {
		t.Fatalf("Segments() = %+v, want four segments", got)
	}
	first, err := ledger.Recycle(30)
	if err != nil {
		t.Fatalf("Recycle(30): %v", err)
	}
	if first.Dropped != 2 || first.Deferred != 1 || first.RetainedFrom != 20 || first.Generation != 7 {
		t.Fatalf("first Recycle(30) = %+v, want two segments dropped down to 20", first)
	}
	if got := ledger.RetainedFrom(); got != 20 {
		t.Fatalf("RetainedFrom() = %d, want 20", got)
	}
	if got := ledger.RetainedBytes(); got != 20 {
		t.Fatalf("RetainedBytes() = %d, want 20", got)
	}
	second, err := ledger.Recycle(30)
	if err != nil {
		t.Fatalf("second Recycle(30): %v", err)
	}
	if second.Dropped != 1 || second.Deferred != 0 || second.RetainedFrom != 30 || second.Generation != 8 {
		t.Fatalf("second Recycle(30) = %+v, want the last segment below 30 dropped", second)
	}
	if _, err := ledger.Recycle(30); !errors.Is(err, impl.ErrRecycleOrder) {
		t.Fatalf("Recycle at the boundary = %v, want ErrRecycleOrder", err)
	}
	third, err := ledger.Recycle(40)
	if err != nil {
		t.Fatalf("Recycle(40): %v", err)
	}
	if third.Dropped != 1 || third.Deferred != 0 || third.RetainedFrom != 40 || third.Generation != 9 {
		t.Fatalf("Recycle(40) = %+v, want the last segment dropped", third)
	}
	if got := ledger.RetainedBytes(); got != 0 {
		t.Fatalf("RetainedBytes() = %d, want 0", got)
	}
	if _, err := ledger.Recycle(40); !errors.Is(err, impl.ErrRecycleOrder) {
		t.Fatalf("Recycle at the boundary = %v, want ErrRecycleOrder", err)
	}
	stats := ledger.Stats()
	if stats.Recycles != 3 || stats.Rejected != 2 || stats.Generation != 9 {
		t.Fatalf("Stats() = %+v, want three recycle passes and two rejections", stats)
	}
}

func TestDropSlotAndRecreateWithNewGeneration(t *testing.T) {
	cfg := testRetentionConfig()
	ledger := newRetentionLedger(t, cfg)
	first := mustCreateSlot(t, ledger, "slot-a")
	mustAdvanceSlot(t, ledger, first, 20)
	if err := ledger.DropSlot(first); err != nil {
		t.Fatalf("DropSlot: %v", err)
	}
	if got := ledger.SlotCount(); got != 0 {
		t.Fatalf("SlotCount() = %d, want 0 after the drop", got)
	}
	if got := ledger.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after the drop", got)
	}
	second, err := ledger.CreateSlot("slot-a")
	if err != nil {
		t.Fatalf("CreateSlot after the drop: %v", err)
	}
	if second.Name != "slot-a" || second.Generation != 2 {
		t.Fatalf("CreateSlot = %+v, want slot-a at generation 2", second)
	}
	if got := ledger.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after the re-creation", got)
	}
	record, ok := ledger.Slot("slot-a")
	if !ok || record.Generation != 2 || record.RestartLSN != 20 || record.ConfirmedLSN != 20 || record.Advances != 0 {
		t.Fatalf("Slot(slot-a) = %+v/%v, want a fresh generation 2 slot at the log end", record, ok)
	}
	receipt := mustAdvanceSlot(t, ledger, second, 40)
	if receipt.ConfirmedLSN != 40 || receipt.SlotGeneration != 2 || receipt.Generation != 6 {
		t.Fatalf("Advance = %+v, want 40 confirmed at generation 6", receipt)
	}
	if got := ledger.SlotView(); len(got) != 1 || got[0].Generation != 2 {
		t.Fatalf("SlotView() = %+v, want one generation 2 slot", got)
	}
	stats := ledger.Stats()
	if stats.Slots != 1 || stats.Advances != 2 || stats.RetainedBytes != 40 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want one recreated slot", stats)
	}
}

func TestAdvanceRejectsInvalidPositions(t *testing.T) {
	cfg := testRetentionConfig()
	ledger := newRetentionLedger(t, cfg)
	first := mustCreateSlot(t, ledger, "slot-a")
	mustAdvanceSlot(t, ledger, first, 20)
	if _, err := ledger.Advance(first, 20); !errors.Is(err, impl.ErrPositionOrder) {
		t.Fatalf("Advance to the confirmed position = %v, want ErrPositionOrder", err)
	}
	if _, err := ledger.Advance(first, 15); !errors.Is(err, impl.ErrPositionOrder) {
		t.Fatalf("Advance backwards = %v, want ErrPositionOrder", err)
	}
	if _, err := ledger.Advance(impl.SlotHandle{Name: "slot-x", Generation: 1}, 30); !errors.Is(err, impl.ErrSlotMissing) {
		t.Fatalf("Advance on an unknown slot = %v, want ErrSlotMissing", err)
	}
	second, err := ledger.CreateSlot("slot-b")
	if err != nil {
		t.Fatalf("CreateSlot: %v", err)
	}
	mustAdvanceSlot(t, ledger, second, 30)
	if _, err := ledger.Recycle(30); err != nil {
		t.Fatalf("Recycle(30): %v", err)
	}
	if _, err := ledger.Advance(first, 25); !errors.Is(err, impl.ErrPositionRecycled) {
		t.Fatalf("Advance below the retained boundary = %v, want ErrPositionRecycled", err)
	}
	if got := ledger.LogEnd(); got != 30 {
		t.Fatalf("LogEnd() = %d, want 30 after the rejected advances", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 4 || stats.Advances != 2 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want four rejections and two accepted advances", stats)
	}
}

func TestRecycleRejectsInvalidBoundary(t *testing.T) {
	cfg := testRetentionConfig()
	ledger := newRetentionLedger(t, cfg)
	handle := mustCreateSlot(t, ledger, "slot-a")
	mustAdvanceSlot(t, ledger, handle, 20)
	if _, err := ledger.Recycle(20); err != nil {
		t.Fatalf("Recycle(20): %v", err)
	}
	if got := ledger.RetainedFrom(); got != 20 {
		t.Fatalf("RetainedFrom() = %d, want 20", got)
	}
	if _, err := ledger.Recycle(20); !errors.Is(err, impl.ErrRecycleOrder) {
		t.Fatalf("Recycle at the retained boundary = %v, want ErrRecycleOrder", err)
	}
	if _, err := ledger.Recycle(25); !errors.Is(err, impl.ErrRecycleAhead) {
		t.Fatalf("Recycle beyond the log end = %v, want ErrRecycleAhead", err)
	}
	if got := ledger.LogEnd(); got != 20 {
		t.Fatalf("LogEnd() = %d, want 20", got)
	}
	if got := ledger.RetainedBytes(); got != 0 {
		t.Fatalf("RetainedBytes() = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Recycles != 1 || stats.Rejected != 2 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one recycle pass and two rejections", stats)
	}
}

func TestUnknownSlotAndTokenAreRejected(t *testing.T) {
	ledger := newRetentionLedger(t, testRetentionConfig())
	if _, err := ledger.Advance(impl.SlotHandle{Name: "slot-x", Generation: 1}, 10); !errors.Is(err, impl.ErrSlotMissing) {
		t.Fatalf("Advance on an unknown slot = %v, want ErrSlotMissing", err)
	}
	if err := ledger.DropSlot(impl.SlotHandle{Name: "slot-x", Generation: 1}); !errors.Is(err, impl.ErrSlotMissing) {
		t.Fatalf("DropSlot on an unknown slot = %v, want ErrSlotMissing", err)
	}
	if _, err := ledger.CommitAdvance(impl.AdvanceToken{ID: "ghost"}); !errors.Is(err, impl.ErrAdvanceMissing) {
		t.Fatalf("CommitAdvance with an unknown token = %v, want ErrAdvanceMissing", err)
	}
	if err := ledger.AbortAdvance(impl.AdvanceToken{ID: "ghost"}); !errors.Is(err, impl.ErrAdvanceMissing) {
		t.Fatalf("AbortAdvance with an unknown token = %v, want ErrAdvanceMissing", err)
	}
	if _, ok := ledger.Slot("slot-x"); ok {
		t.Fatal("Slot reported a slot that was never created")
	}
	if got := ledger.SlotCount(); got != 0 {
		t.Fatalf("SlotCount() = %d, want 0", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after rejected operations", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 4 || stats.Advances != 0 {
		t.Fatalf("Stats() = %+v, want four rejections and no accepted advance", stats)
	}
}

func TestSlotCapacityIsEnforced(t *testing.T) {
	cfg := testRetentionConfig()
	cfg.MaxSlots = 2
	ledger := newRetentionLedger(t, cfg)
	first := mustCreateSlot(t, ledger, "slot-a")
	second := mustCreateSlot(t, ledger, "slot-b")
	if _, err := ledger.CreateSlot("slot-c"); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("CreateSlot beyond the ceiling = %v, want ErrSlotLimit", err)
	}
	if got := ledger.SlotCount(); got != 2 {
		t.Fatalf("SlotCount() = %d, want 2", got)
	}
	if err := ledger.DropSlot(second); err != nil {
		t.Fatalf("DropSlot: %v", err)
	}
	third, err := ledger.CreateSlot("slot-c")
	if err != nil {
		t.Fatalf("CreateSlot after freeing a slot: %v", err)
	}
	if third.Generation != 1 || third.Name != "slot-c" {
		t.Fatalf("CreateSlot = %+v, want slot-c", third)
	}
	if first.Name != "slot-a" || first.Generation != 1 {
		t.Fatalf("first CreateSlot = %+v, want slot-a at generation 1", first)
	}
	if got := ledger.Slots(); len(got) != 2 || got[0] != "slot-a" || got[1] != "slot-c" {
		t.Fatalf("Slots() = %v, want [slot-a slot-c]", got)
	}
	stats := ledger.Stats()
	if stats.Slots != 2 || stats.Rejected != 1 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want two slots and one rejection at generation 5", stats)
	}
}

func TestPendingAdvanceBudgetIsEnforced(t *testing.T) {
	cfg := testRetentionConfig()
	cfg.MaxPending = 1
	ledger := newRetentionLedger(t, cfg)
	first := mustCreateSlot(t, ledger, "slot-a")
	second := mustCreateSlot(t, ledger, "slot-b")
	firstToken, err := ledger.BeginAdvance(first, 10)
	if err != nil {
		t.Fatalf("BeginAdvance(slot-a): %v", err)
	}
	if _, err := ledger.BeginAdvance(second, 10); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("BeginAdvance beyond the pending budget = %v, want ErrPendingLimit", err)
	}
	if err := ledger.AbortAdvance(firstToken); err != nil {
		t.Fatalf("AbortAdvance: %v", err)
	}
	secondToken, err := ledger.BeginAdvance(second, 10)
	if err != nil {
		t.Fatalf("BeginAdvance(slot-b): %v", err)
	}
	receipt, err := ledger.CommitAdvance(secondToken)
	if err != nil {
		t.Fatalf("CommitAdvance: %v", err)
	}
	if receipt.ConfirmedLSN != 10 || receipt.Generation != 4 {
		t.Fatalf("CommitAdvance = %+v, want confirmed 10 at generation 4", receipt)
	}
	if got := ledger.PendingAdvances(); got != 0 {
		t.Fatalf("PendingAdvances() = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Advances != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one accepted advance and one rejection", stats)
	}
}

func TestSnapshotRoundTripKeepsSlots(t *testing.T) {
	cfg := testRetentionConfig()
	ledger := newRetentionLedger(t, cfg)
	first := mustCreateSlot(t, ledger, "slot-a")
	second := mustCreateSlot(t, ledger, "slot-b")
	mustAdvanceSlot(t, ledger, first, 20)
	mustAdvanceSlot(t, ledger, second, 40)
	if _, err := ledger.Recycle(20); err != nil {
		t.Fatalf("Recycle(20): %v", err)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSlotRetentionLedger(impl.SlotRetentionConfig{MaxSlots: 2, MaxSegments: 2, RecycleBudget: 1, MaxPending: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 6 {
		t.Fatalf("Generation() after restore = %d, want 6", got)
	}
	if got := fresh.RetainedFrom(); got != 20 {
		t.Fatalf("RetainedFrom() after restore = %d, want 20", got)
	}
	if got := fresh.LogEnd(); got != 40 {
		t.Fatalf("LogEnd() after restore = %d, want 40", got)
	}
	if got := fresh.SlotCount(); got != 2 {
		t.Fatalf("SlotCount() after restore = %d, want 2", got)
	}
	if got := fresh.Slots(); len(got) != 2 || got[0] != "slot-a" || got[1] != "slot-b" {
		t.Fatalf("Slots() after restore = %v, want [slot-a slot-b]", got)
	}
	segments := fresh.Segments()
	if len(segments) != 1 || segments[0].From != 20 || segments[0].To != 40 {
		t.Fatalf("Segments() after restore = %+v, want [20,40)", segments)
	}
	if got := fresh.RetainedBytes(); got != 20 {
		t.Fatalf("RetainedBytes() after restore = %d, want 20", got)
	}
	record, ok := fresh.Slot("slot-a")
	if !ok || record.ConfirmedLSN != 20 || record.Generation != 1 {
		t.Fatalf("Slot(slot-a) after restore = %+v/%v, want confirmed 20 at generation 1", record, ok)
	}
	other, ok := fresh.Slot("slot-b")
	if !ok || other.ConfirmedLSN != 40 {
		t.Fatalf("Slot(slot-b) after restore = %+v/%v, want confirmed 40", other, ok)
	}
	stats := fresh.Stats()
	if stats.Slots != 2 || stats.Segments != 1 || stats.RetainedBytes != 20 || stats.Advances != 2 || stats.Recycles != 1 || stats.Generation != 6 {
		t.Fatalf("Stats() after restore = %+v, want the snapshot counters", stats)
	}
	receipt, err := fresh.Advance(impl.SlotHandle{Name: "slot-a", Generation: 1}, 50)
	if err != nil {
		t.Fatalf("Advance after restore: %v", err)
	}
	if receipt.ConfirmedLSN != 50 || receipt.Generation != 7 {
		t.Fatalf("Advance after restore = %+v, want confirmed 50 at generation 7", receipt)
	}
	if got := fresh.LogEnd(); got != 50 {
		t.Fatalf("LogEnd() after the advance = %d, want 50", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newRetentionLedger(t, testRetentionConfig())
	handle := mustCreateSlot(t, ledger, "slot-a")
	mustAdvanceSlot(t, ledger, handle, 20)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(data))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-retention-snapshot"),
		data[:len(data)/2],
		data[:len(data)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if record, ok := ledger.Slot("slot-a"); !ok || record.ConfirmedLSN != 20 {
			t.Fatalf("Slot(slot-a) after rejected payload %d = %+v/%v, want the live slot", i, record, ok)
		}
		if got := ledger.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
		if got := ledger.RetainedFrom(); got != 0 {
			t.Fatalf("RetainedFrom() after rejected payload %d = %d, want 0", i, got)
		}
	}
	receipt, err := ledger.Advance(handle, 30)
	if err != nil {
		t.Fatalf("Advance after rejected payloads: %v", err)
	}
	if receipt.ConfirmedLSN != 30 || receipt.Generation != 4 {
		t.Fatalf("Advance after rejected payloads = %+v, want confirmed 30 at generation 4", receipt)
	}
	stats := ledger.Stats()
	if stats.Slots != 1 || stats.Advances != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live slot untouched", stats)
	}
}

func TestParallelSlotsAdvanceIndependently(t *testing.T) {
	cfg := testRetentionConfig()
	cfg.MaxSlots = 8
	ledger := newRetentionLedger(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			name := fmt.Sprintf("slot-%d", index)
			handle, err := ledger.CreateSlot(name)
			if err != nil {
				failures <- fmt.Errorf("CreateSlot(%s): %w", name, err)
				return
			}
			if _, err := ledger.Advance(handle, uint64((index+1)*10)); err != nil {
				failures <- fmt.Errorf("Advance(%s): %w", name, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel slot: %v", err)
	}
	if got := ledger.SlotCount(); got != workers {
		t.Fatalf("SlotCount() = %d, want %d", got, workers)
	}
	if got := ledger.Generation(); got != 13 {
		t.Fatalf("Generation() = %d, want 13 after six creations and six advances", got)
	}
	view := ledger.SlotView()
	if len(view) != workers {
		t.Fatalf("SlotView() = %+v, want %d slots", view, workers)
	}
	total := uint64(0)
	for i, record := range view {
		if record.Name != fmt.Sprintf("slot-%d", i) {
			t.Fatalf("SlotView()[%d] = %+v, want slot-%d", i, record, i)
		}
		total += record.ConfirmedLSN
	}
	if total != 210 {
		t.Fatalf("confirmed positions sum to %d, want 210", total)
	}
	if got := ledger.LogEnd(); got != 60 {
		t.Fatalf("LogEnd() = %d, want 60", got)
	}
	stats := ledger.Stats()
	if stats.Slots != workers || stats.Advances != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent slots", stats)
	}
}
