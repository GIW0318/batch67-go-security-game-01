package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-outbox-relay-cursor"
)

func testRelayConfig() impl.RelayConfig {
	return impl.RelayConfig{
		BatchSize:    4,
		MaxEvents:    32,
		RetainWindow: 2,
		SweepBudget:  4,
	}
}

func newRelay(t *testing.T, cfg impl.RelayConfig) *impl.OutboxRelay {
	t.Helper()
	relay := impl.NewOutboxRelay(cfg)
	if relay == nil {
		t.Fatal("NewOutboxRelay returned nil")
	}
	return relay
}

func mustEmit(t *testing.T, relay *impl.OutboxRelay, eventID, payload string) impl.EmitReceipt {
	t.Helper()
	receipt, err := relay.Emit(eventID, payload)
	if err != nil {
		t.Fatalf("Emit(%s): %v", eventID, err)
	}
	return receipt
}

func mustRelay(t *testing.T, relay *impl.OutboxRelay) impl.RelayReport {
	t.Helper()
	report, err := relay.Relay()
	if err != nil {
		t.Fatalf("Relay: %v", err)
	}
	return report
}

func mustRelayThrough(t *testing.T, relay *impl.OutboxRelay, sequence, epoch uint64) impl.RelayReport {
	t.Helper()
	report, err := relay.RelayThrough(sequence, epoch)
	if err != nil {
		t.Fatalf("RelayThrough(%d, %d): %v", sequence, epoch, err)
	}
	return report
}

func mustSweep(t *testing.T, relay *impl.OutboxRelay) impl.SweepReport {
	t.Helper()
	report, err := relay.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	return report
}

func TestNewRelayStartsEmpty(t *testing.T) {
	cfg := testRelayConfig()
	relay := newRelay(t, cfg)
	if got := relay.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := relay.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh relay", got)
	}
	if got := relay.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want 1 for a fresh relay", got)
	}
	if got := relay.Cursor(); got != 0 {
		t.Fatalf("Cursor() = %d, want 0", got)
	}
	if got := relay.LastSequence(); got != 0 {
		t.Fatalf("LastSequence() = %d, want 0", got)
	}
	if got := relay.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
	if got := relay.EventCount(); got != 0 {
		t.Fatalf("EventCount() = %d, want 0", got)
	}
	if got := relay.Events(); len(got) != 0 {
		t.Fatalf("Events() = %+v, want none", got)
	}
	if got := relay.PendingEvents(); len(got) != 0 {
		t.Fatalf("PendingEvents() = %+v, want none", got)
	}
	if got := relay.DeliveredList(); len(got) != 0 {
		t.Fatalf("DeliveredList() = %+v, want none", got)
	}
	if got := relay.CursorOrder(); len(got) != 0 {
		t.Fatalf("CursorOrder() = %+v, want none", got)
	}
	if _, ok := relay.Emitted("e1"); ok {
		t.Fatal("Emitted reported an event that was never emitted")
	}
	if _, ok := relay.Sequence(1); ok {
		t.Fatal("Sequence reported an event that was never emitted")
	}
	if _, ok := relay.Delivered(1); ok {
		t.Fatal("Delivered reported a sequence that was never delivered")
	}
	view := relay.CursorView()
	if view.Cursor != 0 || view.Pending != 0 || view.Delivered != 0 || view.Epoch != 1 || view.Generation != 1 {
		t.Fatalf("CursorView() = %+v, want an empty cursor at epoch 1", view)
	}
	stats := relay.Stats()
	if stats.Emitted != 0 || stats.Relayed != 0 || stats.Pending != 0 || stats.Cursor != 0 || stats.Generation != 1 || stats.Epoch != 1 {
		t.Fatalf("Stats() = %+v, want an empty relay", stats)
	}
	audit, err := relay.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Pending != 0 || audit.Delivered != 0 || audit.Cursor != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty relay", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testRelayConfig()
	relay := newRelay(t, cfg)
	wider := impl.RelayConfig{BatchSize: 8, MaxEvents: 64, RetainWindow: 4, SweepBudget: 8}
	if err := relay.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := relay.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := relay.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := relay.Epoch(); got != 2 {
		t.Fatalf("Epoch() = %d, want 2 after one accepted configuration", got)
	}
	if got := relay.Cursor(); got != 0 {
		t.Fatalf("Cursor() = %d, want the cursor untouched by Configure", got)
	}
	receipt := mustEmit(t, relay, "e1", "p1")
	if receipt.Sequence != 1 || receipt.Pending != 1 || receipt.Generation != 3 {
		t.Fatalf("Emit after Configure = %+v, want sequence 1 at generation 3", receipt)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRelayConfig()
	relay := newRelay(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RelayConfig
	}{
		{"zero batch", impl.RelayConfig{BatchSize: 0, MaxEvents: 32, RetainWindow: 2, SweepBudget: 4}},
		{"zero events", impl.RelayConfig{BatchSize: 4, MaxEvents: 0, RetainWindow: 2, SweepBudget: 4}},
		{"zero window", impl.RelayConfig{BatchSize: 4, MaxEvents: 32, RetainWindow: 0, SweepBudget: 4}},
		{"zero sweep", impl.RelayConfig{BatchSize: 4, MaxEvents: 32, RetainWindow: 2, SweepBudget: 0}},
		{"negative batch", impl.RelayConfig{BatchSize: -2, MaxEvents: 32, RetainWindow: 2, SweepBudget: 4}},
	}
	for _, testCase := range cases {
		if err := relay.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustEmit(t, relay, "e1", "p1")
	mustEmit(t, relay, "e2", "p2")
	if err := relay.Configure(impl.RelayConfig{BatchSize: 4, MaxEvents: 1, RetainWindow: 2, SweepBudget: 4}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the retained events = %v, want ErrInvalidArgument", err)
	}
	if got := relay.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := relay.Generation(); got != 3 {
		t.Fatalf("Generation() after rejected configurations = %d, want 3", got)
	}
	if got := relay.Epoch(); got != 1 {
		t.Fatalf("Epoch() after rejected configurations = %d, want 1", got)
	}
	wider := impl.RelayConfig{BatchSize: 8, MaxEvents: 64, RetainWindow: 4, SweepBudget: 8}
	if err := relay.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := relay.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after one accepted configuration", got)
	}
	if got := relay.Epoch(); got != 2 {
		t.Fatalf("Epoch() = %d, want 2 after one accepted configuration", got)
	}
}

func TestEmitAndRelay(t *testing.T) {
	cfg := testRelayConfig()
	cfg.BatchSize = 2
	relay := newRelay(t, cfg)
	first := mustEmit(t, relay, "e1", "p1")
	if first.EventID != "e1" || first.Sequence != 1 || first.Pending != 1 || first.Generation != 2 {
		t.Fatalf("first Emit = %+v, want sequence 1 at generation 2", first)
	}
	second := mustEmit(t, relay, "e2", "p2")
	if second.Sequence != 2 || second.Pending != 2 {
		t.Fatalf("second Emit = %+v, want sequence 2", second)
	}
	third := mustEmit(t, relay, "e3", "p3")
	if third.Sequence != 3 || third.Pending != 3 {
		t.Fatalf("third Emit = %+v, want sequence 3", third)
	}
	if got := relay.LastSequence(); got != 3 {
		t.Fatalf("LastSequence() = %d, want 3", got)
	}
	if got := relay.Pending(); got != 3 {
		t.Fatalf("Pending() = %d, want 3", got)
	}
	report := mustRelay(t, relay)
	if report.From != 0 || report.To != 2 || report.Relayed != 2 || report.Remaining != 1 || report.Cursor != 2 || report.Generation != 5 {
		t.Fatalf("first Relay = %+v, want the first two events published", report)
	}
	if _, ok := relay.Delivered(1); !ok {
		t.Fatal("Delivered(1) did not report the published event")
	}
	if _, ok := relay.Delivered(3); ok {
		t.Fatal("Delivered(3) reported an event beyond the cursor")
	}
	pending := relay.PendingEvents()
	if len(pending) != 1 || pending[0].Sequence != 3 {
		t.Fatalf("PendingEvents() = %+v, want the third event only", pending)
	}
	secondReport := mustRelay(t, relay)
	if secondReport.From != 2 || secondReport.To != 3 || secondReport.Relayed != 1 || secondReport.Remaining != 0 || secondReport.Generation != 6 {
		t.Fatalf("second Relay = %+v, want the last event published", secondReport)
	}
	empty := mustRelay(t, relay)
	if empty.Relayed != 0 || empty.From != 3 || empty.To != 3 || empty.Remaining != 0 || empty.Generation != 6 {
		t.Fatalf("empty Relay = %+v, want no change", empty)
	}
	if got := relay.CursorOrder(); len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("CursorOrder() = %+v, want sequences 1 to 3", got)
	}
	if got := relay.DeliveredList(); len(got) != 3 {
		t.Fatalf("DeliveredList() = %+v, want three events", got)
	}
	stats := relay.Stats()
	if stats.Emitted != 3 || stats.Relayed != 3 || stats.Pending != 0 || stats.Cursor != 3 {
		t.Fatalf("Stats() = %+v, want three emitted and three relayed", stats)
	}
}

func TestRelayThroughDirectCursor(t *testing.T) {
	relay := newRelay(t, testRelayConfig())
	for i := 1; i <= 5; i++ {
		mustEmit(t, relay, fmt.Sprintf("e%d", i), fmt.Sprintf("p%d", i))
	}
	report := mustRelayThrough(t, relay, 3, relay.Epoch())
	if report.From != 0 || report.To != 3 || report.Relayed != 3 || report.Remaining != 2 || report.Cursor != 3 || report.Generation != 7 {
		t.Fatalf("RelayThrough(3) = %+v, want the first three events published", report)
	}
	for sequence := uint64(1); sequence <= 3; sequence++ {
		if _, ok := relay.Delivered(sequence); !ok {
			t.Fatalf("Delivered(%d) did not report the direct cursor publish", sequence)
		}
	}
	if _, ok := relay.Delivered(4); ok {
		t.Fatal("Delivered(4) reported an event beyond the direct cursor")
	}
	if got := relay.Pending(); got != 2 {
		t.Fatalf("Pending() = %d, want 2", got)
	}
	second := mustRelayThrough(t, relay, 5, relay.Epoch())
	if second.From != 3 || second.To != 5 || second.Relayed != 2 || second.Remaining != 0 || second.Generation != 8 {
		t.Fatalf("RelayThrough(5) = %+v, want the remaining events published", second)
	}
	if got := relay.Cursor(); got != 5 {
		t.Fatalf("Cursor() = %d, want 5", got)
	}
	if got := relay.CursorOrder(); len(got) != 5 || got[4] != 5 {
		t.Fatalf("CursorOrder() = %+v, want five delivered sequences", got)
	}
	audit, err := relay.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Pending != 0 || audit.Delivered != 5 || audit.Retained != 5 || audit.Cursor != 5 {
		t.Fatalf("Audit() = %+v, want a consistent cursor at five", audit)
	}
}

func TestSweepDropsOldDelivered(t *testing.T) {
	cfg := testRelayConfig()
	cfg.BatchSize = 3
	cfg.RetainWindow = 2
	cfg.SweepBudget = 2
	relay := newRelay(t, cfg)
	for i := 1; i <= 6; i++ {
		mustEmit(t, relay, fmt.Sprintf("e%d", i), fmt.Sprintf("p%d", i))
	}
	mustRelay(t, relay)
	mustRelay(t, relay)
	if got := relay.Cursor(); got != 6 {
		t.Fatalf("Cursor() = %d, want 6", got)
	}
	first := mustSweep(t, relay)
	if first.Examined != 2 || first.Dropped != 2 || first.Retained != 4 || first.BudgetLeft != 0 || first.Cursor != 6 || first.Epoch != 2 || first.Generation != 10 {
		t.Fatalf("first Sweep = %+v, want two of four due events dropped", first)
	}
	if _, ok := relay.Delivered(1); ok {
		t.Fatal("Delivered(1) reported a swept event")
	}
	if _, ok := relay.Sequence(1); ok {
		t.Fatal("Sequence(1) reported a swept event")
	}
	second := mustSweep(t, relay)
	if second.Examined != 2 || second.Dropped != 2 || second.Retained != 2 || second.BudgetLeft != 0 || second.Epoch != 3 {
		t.Fatalf("second Sweep = %+v, want the remaining due events dropped", second)
	}
	empty := mustSweep(t, relay)
	if empty.Examined != 0 || empty.Dropped != 0 || empty.Retained != 2 || empty.BudgetLeft != 2 || empty.Epoch != 3 || empty.Generation != second.Generation {
		t.Fatalf("empty Sweep = %+v, want no change", empty)
	}
	if got := relay.EventCount(); got != 2 {
		t.Fatalf("EventCount() = %d, want 2", got)
	}
	if got := relay.CursorOrder(); len(got) != 2 || got[0] != 5 || got[1] != 6 {
		t.Fatalf("CursorOrder() = %+v, want sequences 5 and 6", got)
	}
	if got := relay.DeliveredList(); len(got) != 2 || got[0].Sequence != 5 || got[1].Sequence != 6 {
		t.Fatalf("DeliveredList() = %+v, want sequences 5 and 6", got)
	}
	if got := relay.Cursor(); got != 6 {
		t.Fatalf("Cursor() = %d, want the sweep to leave the cursor at 6", got)
	}
}

func TestEmitRejectsInvalidAndDuplicate(t *testing.T) {
	cfg := testRelayConfig()
	cfg.MaxEvents = 3
	cfg.BatchSize = 2
	cfg.RetainWindow = 1
	cfg.SweepBudget = 4
	relay := newRelay(t, cfg)
	if _, err := relay.Emit("", "p"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Emit with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := relay.Emit("e0", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Emit with an empty payload = %v, want ErrInvalidArgument", err)
	}
	mustEmit(t, relay, "e1", "p1")
	if _, err := relay.Emit("e1", "p1b"); !errors.Is(err, impl.ErrDuplicateEvent) {
		t.Fatalf("duplicate Emit = %v, want ErrDuplicateEvent", err)
	}
	mustEmit(t, relay, "e2", "p2")
	mustEmit(t, relay, "e3", "p3")
	if _, err := relay.Emit("e4", "p4"); !errors.Is(err, impl.ErrEventLimit) {
		t.Fatalf("Emit beyond the event ceiling = %v, want ErrEventLimit", err)
	}
	mustRelay(t, relay)
	mustSweep(t, relay)
	if _, ok := relay.Emitted("e1"); ok {
		t.Fatal("Emitted reported an event that was already swept")
	}
	if _, err := relay.Emit("e1", "p1c"); !errors.Is(err, impl.ErrDuplicateEvent) {
		t.Fatalf("duplicate Emit after a sweep = %v, want ErrDuplicateEvent", err)
	}
	stats := relay.Stats()
	if stats.Rejected != 5 || stats.Emitted != 3 || stats.Dropped != 1 {
		t.Fatalf("Stats() = %+v, want five rejections and three accepted emits", stats)
	}
}

func TestRelayThroughRejectsBadTargets(t *testing.T) {
	cfg := testRelayConfig()
	cfg.BatchSize = 2
	relay := newRelay(t, cfg)
	for i := 1; i <= 3; i++ {
		mustEmit(t, relay, fmt.Sprintf("e%d", i), fmt.Sprintf("p%d", i))
	}
	mustRelay(t, relay)
	if _, err := relay.RelayThrough(1, relay.Epoch()); !errors.Is(err, impl.ErrCursorOrder) {
		t.Fatalf("RelayThrough behind the cursor = %v, want ErrCursorOrder", err)
	}
	if _, err := relay.RelayThrough(9, relay.Epoch()); !errors.Is(err, impl.ErrEventMissing) {
		t.Fatalf("RelayThrough beyond the last sequence = %v, want ErrEventMissing", err)
	}
	same := mustRelayThrough(t, relay, 2, relay.Epoch())
	if same.From != 2 || same.To != 2 || same.Relayed != 0 || same.Cursor != 2 || same.Generation != 5 {
		t.Fatalf("RelayThrough at the cursor = %+v, want no change", same)
	}
	last := mustRelayThrough(t, relay, 3, relay.Epoch())
	if last.Relayed != 1 || last.Cursor != 3 || last.Generation != 6 {
		t.Fatalf("RelayThrough(3) = %+v, want the last event published", last)
	}
	empty := mustRelay(t, relay)
	if empty.Relayed != 0 || empty.Generation != 6 {
		t.Fatalf("empty Relay = %+v, want no change", empty)
	}
	stats := relay.Stats()
	if stats.Rejected != 2 || stats.Relayed != 3 {
		t.Fatalf("Stats() = %+v, want two rejections and three published events", stats)
	}
}

func TestCursorViewsTrackDelivered(t *testing.T) {
	relay := newRelay(t, testRelayConfig())
	mustEmit(t, relay, "e1", "p1")
	mustEmit(t, relay, "e2", "p2")
	view := relay.CursorView()
	if view.Cursor != 0 || view.Pending != 2 || view.Delivered != 0 || view.Epoch != 1 || view.Generation != 3 {
		t.Fatalf("CursorView() = %+v, want two pending events", view)
	}
	if got := relay.DeliveredList(); len(got) != 0 {
		t.Fatalf("DeliveredList() = %+v, want none", got)
	}
	if got := relay.CursorOrder(); len(got) != 0 {
		t.Fatalf("CursorOrder() = %+v, want none", got)
	}
	mustRelay(t, relay)
	view = relay.CursorView()
	if view.Cursor != 2 || view.Pending != 0 || view.Delivered != 2 || view.Generation != 4 {
		t.Fatalf("CursorView() after the relay = %+v, want two delivered events", view)
	}
	if got := relay.CursorOrder(); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("CursorOrder() = %+v, want 1 and 2", got)
	}
	if got := relay.DeliveredList(); len(got) != 2 {
		t.Fatalf("DeliveredList() = %+v, want two events", got)
	}
	info, ok := relay.Emitted("e1")
	if !ok || info.Sequence != 1 || info.Payload != "p1" || info.Generation != 1 {
		t.Fatalf("Emitted(e1) = %+v/%v, want the first event", info, ok)
	}
	if found, ok := relay.Sequence(1); !ok || found.EventID != "e1" {
		t.Fatalf("Sequence(1) = %+v/%v, want e1", found, ok)
	}
	if _, ok := relay.Sequence(9); ok {
		t.Fatal("Sequence(9) reported an event that was never emitted")
	}
	if _, ok := relay.Delivered(1); !ok {
		t.Fatal("Delivered(1) did not report the published event")
	}
}

func TestEventCapacityAndSweepFree(t *testing.T) {
	cfg := testRelayConfig()
	cfg.MaxEvents = 4
	cfg.BatchSize = 2
	cfg.RetainWindow = 1
	cfg.SweepBudget = 4
	relay := newRelay(t, cfg)
	for i := 1; i <= 4; i++ {
		mustEmit(t, relay, fmt.Sprintf("e%d", i), fmt.Sprintf("p%d", i))
	}
	if _, err := relay.Emit("e5", "p5"); !errors.Is(err, impl.ErrEventLimit) {
		t.Fatalf("Emit at the event ceiling = %v, want ErrEventLimit", err)
	}
	mustRelay(t, relay)
	mustRelay(t, relay)
	swept := mustSweep(t, relay)
	if swept.Dropped != 3 || swept.Retained != 1 || swept.Epoch != 2 {
		t.Fatalf("Sweep = %+v, want three of four delivered events dropped", swept)
	}
	fifth := mustEmit(t, relay, "e5", "p5")
	if fifth.Sequence != 5 || fifth.Pending != 1 {
		t.Fatalf("Emit after the sweep = %+v, want sequence 5", fifth)
	}
	if got := relay.EventCount(); got != 2 {
		t.Fatalf("EventCount() = %d, want 2", got)
	}
	if got := relay.LastSequence(); got != 5 {
		t.Fatalf("LastSequence() = %d, want 5", got)
	}
	stats := relay.Stats()
	if stats.Emitted != 5 || stats.Rejected != 1 || stats.Dropped != 3 {
		t.Fatalf("Stats() = %+v, want five emitted and three dropped", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testRelayConfig()
	cfg.BatchSize = 16
	cfg.RetainWindow = 1
	cfg.SweepBudget = 3
	relay := newRelay(t, cfg)
	for i := 1; i <= 10; i++ {
		mustEmit(t, relay, fmt.Sprintf("e%d", i), fmt.Sprintf("p%d", i))
	}
	mustRelay(t, relay)
	first := mustSweep(t, relay)
	if first.Examined != 3 || first.Dropped != 3 || first.Retained != 7 || first.BudgetLeft != 0 || first.Epoch != 2 {
		t.Fatalf("first Sweep = %+v, want three events dropped", first)
	}
	second := mustSweep(t, relay)
	if second.Dropped != 3 || second.Retained != 4 || second.Epoch != 3 {
		t.Fatalf("second Sweep = %+v, want three more events dropped", second)
	}
	third := mustSweep(t, relay)
	if third.Dropped != 3 || third.Retained != 1 || third.Epoch != 4 {
		t.Fatalf("third Sweep = %+v, want the last due events dropped", third)
	}
	generation := third.Generation
	empty := mustSweep(t, relay)
	if empty.Examined != 0 || empty.Dropped != 0 || empty.Retained != 1 || empty.BudgetLeft != 3 || empty.Generation != generation || empty.Epoch != 4 {
		t.Fatalf("empty Sweep = %+v, want no change", empty)
	}
	if got := relay.Cursor(); got != 10 {
		t.Fatalf("Cursor() = %d, want the sweep to leave the cursor at 10", got)
	}
	if got := relay.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
}

func TestSnapshotRoundTripKeepsCursor(t *testing.T) {
	cfg := testRelayConfig()
	cfg.BatchSize = 2
	cfg.RetainWindow = 1
	cfg.SweepBudget = 4
	relay := newRelay(t, cfg)
	for i := 1; i <= 5; i++ {
		mustEmit(t, relay, fmt.Sprintf("e%d", i), fmt.Sprintf("p%d", i))
	}
	mustRelay(t, relay)
	mustRelayThrough(t, relay, 5, relay.Epoch())
	mustSweep(t, relay)
	generation := relay.Generation()
	epoch := relay.Epoch()
	data, err := relay.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewOutboxRelay(impl.RelayConfig{BatchSize: 1, MaxEvents: 1, RetainWindow: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != generation {
		t.Fatalf("Generation() after restore = %d, want %d", got, generation)
	}
	if got := fresh.Epoch(); got != epoch {
		t.Fatalf("Epoch() after restore = %d, want %d", got, epoch)
	}
	if got := fresh.Cursor(); got != 5 {
		t.Fatalf("Cursor() after restore = %d, want 5", got)
	}
	if got := fresh.Pending(); got != 0 {
		t.Fatalf("Pending() after restore = %d, want 0", got)
	}
	if got := fresh.EventCount(); got != 1 {
		t.Fatalf("EventCount() after restore = %d, want 1", got)
	}
	if got := fresh.CursorOrder(); len(got) != 1 || got[0] != 5 {
		t.Fatalf("CursorOrder() after restore = %+v, want sequence 5", got)
	}
	info, ok := fresh.Sequence(5)
	if !ok || info.EventID != "e5" || info.Payload != "p5" {
		t.Fatalf("Sequence(5) after restore = %+v/%v, want e5", info, ok)
	}
	if _, ok := fresh.Delivered(1); ok {
		t.Fatal("Delivered(1) reported a swept event after restore")
	}
	sixth := mustEmit(t, fresh, "e6", "p6")
	if sixth.Sequence != 6 {
		t.Fatalf("Emit after restore = %+v, want sequence 6", sixth)
	}
	report := mustRelay(t, fresh)
	if report.Cursor != 6 || report.Relayed != 1 {
		t.Fatalf("Relay after restore = %+v, want the new event published", report)
	}
	mustSweep(t, fresh)
	if got := fresh.EventCount(); got != 1 {
		t.Fatalf("EventCount() after the sweep = %d, want the newest event only", got)
	}
	audit, err := fresh.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Cursor != 6 || audit.Pending != 0 {
		t.Fatalf("Audit() = %+v, want a consistent cursor at six", audit)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	relay := newRelay(t, testRelayConfig())
	mustEmit(t, relay, "e1", "p1")
	mustEmit(t, relay, "e2", "p2")
	good, err := relay.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-outbox-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := relay.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := relay.EventCount(); got != 2 {
			t.Fatalf("EventCount() after rejected payload %d = %d, want 2", i, got)
		}
		if got := relay.Pending(); got != 2 {
			t.Fatalf("Pending() after rejected payload %d = %d, want 2", i, got)
		}
		if got := relay.Cursor(); got != 0 {
			t.Fatalf("Cursor() after rejected payload %d = %d, want 0", i, got)
		}
		if got := relay.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	next := mustEmit(t, relay, "e3", "p3")
	if next.Sequence != 3 || next.Pending != 3 {
		t.Fatalf("Emit after rejected payloads = %+v, want sequence 3", next)
	}
}

func TestParallelEmitSeparateEvents(t *testing.T) {
	cfg := testRelayConfig()
	cfg.MaxEvents = 32
	relay := newRelay(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			eventID := fmt.Sprintf("e-%d", index)
			if _, err := relay.Emit(eventID, fmt.Sprintf("p-%d", index)); err != nil {
				failures <- fmt.Errorf("Emit(%s): %w", eventID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel emit: %v", err)
	}
	if got := relay.EventCount(); got != workers {
		t.Fatalf("EventCount() = %d, want %d", got, workers)
	}
	if got := relay.Pending(); got != workers {
		t.Fatalf("Pending() = %d, want %d", got, workers)
	}
	if got := relay.LastSequence(); got != workers {
		t.Fatalf("LastSequence() = %d, want %d", got, workers)
	}
	events := relay.Events()
	sequences := map[uint64]bool{}
	for _, event := range events {
		if sequences[event.Sequence] {
			t.Fatalf("sequence %d was handed out twice", event.Sequence)
		}
		sequences[event.Sequence] = true
	}
	if len(sequences) != workers {
		t.Fatalf("Events() = %+v, want %d distinct sequences", events, workers)
	}
	stats := relay.Stats()
	if stats.Emitted != workers || stats.Rejected != 0 || stats.Pending != workers {
		t.Fatalf("Stats() = %+v, want %d emitted events", stats, workers)
	}
}

func TestAuditReconcilesCursorAndDelivered(t *testing.T) {
	cfg := testRelayConfig()
	cfg.BatchSize = 2
	relay := newRelay(t, cfg)
	for i := 1; i <= 4; i++ {
		mustEmit(t, relay, fmt.Sprintf("e%d", i), fmt.Sprintf("p%d", i))
	}
	pendingAudit, err := relay.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !pendingAudit.Consistent || pendingAudit.Pending != 4 || pendingAudit.Delivered != 0 || pendingAudit.Retained != 4 || pendingAudit.Cursor != 0 || pendingAudit.Generation != 5 || pendingAudit.Epoch != 1 {
		t.Fatalf("Audit() before the relay = %+v, want four pending events", pendingAudit)
	}
	mustRelay(t, relay)
	partialAudit, err := relay.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !partialAudit.Consistent || partialAudit.Pending != 2 || partialAudit.Delivered != 2 || partialAudit.Retained != 4 || partialAudit.Cursor != 2 || partialAudit.Generation != 6 {
		t.Fatalf("Audit() after the relay = %+v, want two delivered and two pending", partialAudit)
	}
	mustRelayThrough(t, relay, 4, relay.Epoch())
	doneAudit, err := relay.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !doneAudit.Consistent || doneAudit.Pending != 0 || doneAudit.Delivered != 4 || doneAudit.Retained != 4 || doneAudit.Cursor != 4 || doneAudit.Generation != 7 {
		t.Fatalf("Audit() after the direct cursor = %+v, want everything delivered", doneAudit)
	}
}
