package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-prefetch-window-shrink"
)

func testConsumerConfig() impl.ConsumerConfig {
	return impl.ConsumerConfig{
		Window:      8,
		MaxRecords:  32,
		SweepBudget: 4,
	}
}

func newPullConsumer(t *testing.T, cfg impl.ConsumerConfig) *impl.PullConsumer {
	t.Helper()
	consumer := impl.NewPullConsumer(cfg)
	if consumer == nil {
		t.Fatal("NewPullConsumer returned nil")
	}
	return consumer
}

func mustFetch(t *testing.T, consumer *impl.PullConsumer, count int) impl.FetchReceipt {
	t.Helper()
	receipt, err := consumer.Fetch(count)
	if err != nil {
		t.Fatalf("Fetch(%d): %v", count, err)
	}
	return receipt
}

func mustAck(t *testing.T, consumer *impl.PullConsumer, count int) impl.AckReceipt {
	t.Helper()
	receipt, err := consumer.Ack(count)
	if err != nil {
		t.Fatalf("Ack(%d): %v", count, err)
	}
	return receipt
}

func mustSweep(t *testing.T, consumer *impl.PullConsumer) impl.SweepReport {
	t.Helper()
	report, err := consumer.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	return report
}

func TestNewConsumerStartsEmpty(t *testing.T) {
	cfg := testConsumerConfig()
	consumer := newPullConsumer(t, cfg)
	if got := consumer.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := consumer.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := consumer.Window(); got != 8 {
		t.Fatalf("Window() = %d, want 8", got)
	}
	if got := consumer.Inflight(); got != 0 {
		t.Fatalf("Inflight() = %d, want 0", got)
	}
	if got := consumer.SettledCount(); got != 0 {
		t.Fatalf("SettledCount() = %d, want 0", got)
	}
	if got := consumer.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() = %d, want 0", got)
	}
	if got := consumer.DeliveredCount(); got != 0 {
		t.Fatalf("DeliveredCount() = %d, want 0", got)
	}
	if consumer.Overdrawn() {
		t.Fatal("Overdrawn() = true for a fresh consumer")
	}
	if _, ok := consumer.Delivery(1); ok {
		t.Fatal("Delivery(1) reported a record that was never handed out")
	}
	if got := consumer.Deliveries(); len(got) != 0 {
		t.Fatalf("Deliveries() = %+v, want no record", got)
	}
	if got := consumer.Pending(); len(got) != 0 {
		t.Fatalf("Pending() = %+v, want no record", got)
	}
	if got := consumer.PendingOrder(); len(got) != 0 {
		t.Fatalf("PendingOrder() = %+v, want no sequence number", got)
	}
	report := consumer.Reconcile()
	wantReport := impl.WindowReconcile{Window: 8, Consistent: true, Generation: 1}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	if got := consumer.Stats(); got != (impl.ConsumerStats{Generation: 1}) {
		t.Fatalf("Stats() = %+v, want an empty consumer at generation 1", got)
	}
	if got := mustFetch(t, consumer, 3); got != (impl.FetchReceipt{Delivered: 3, First: 1, Last: 3, Inflight: 3, Records: 3, Generation: 2}) {
		t.Fatalf("Fetch(3) = %+v, want three deliveries at generation 2", got)
	}
	order := consumer.PendingOrder()
	if len(order) != 3 || order[0] != 1 || order[1] != 2 || order[2] != 3 {
		t.Fatalf("PendingOrder() = %+v, want 1, 2 and 3 in delivery order", order)
	}
	if got := consumer.DeliveredCount(); got != 3 {
		t.Fatalf("DeliveredCount() = %d, want 3", got)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testConsumerConfig()
	consumer := newPullConsumer(t, cfg)
	wider := cfg
	wider.Window = 16
	wider.MaxRecords = 64
	wider.SweepBudget = 8
	if err := consumer.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := consumer.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := consumer.Window(); got != 16 {
		t.Fatalf("Window() = %d, want 16", got)
	}
	if got := consumer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	broken := wider
	broken.SweepBudget = 0
	if err := consumer.Configure(broken); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a zero budget = %v, want ErrInvalidArgument", err)
	}
	if got := consumer.Config(); got != wider {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, wider)
	}
	if got := consumer.Generation(); got != 2 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 2", got)
	}
	widest := wider
	widest.Window = 24
	if err := consumer.Configure(widest); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := consumer.Window(); got != 24 {
		t.Fatalf("Window() = %d, want 24", got)
	}
	if got := consumer.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testConsumerConfig()
	consumer := newPullConsumer(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ConsumerConfig
	}{
		{"zero window", impl.ConsumerConfig{Window: 0, MaxRecords: 32, SweepBudget: 4}},
		{"negative window", impl.ConsumerConfig{Window: -2, MaxRecords: 32, SweepBudget: 4}},
		{"zero records", impl.ConsumerConfig{Window: 8, MaxRecords: 0, SweepBudget: 4}},
		{"zero budget", impl.ConsumerConfig{Window: 8, MaxRecords: 32, SweepBudget: 0}},
		{"negative budget", impl.ConsumerConfig{Window: 8, MaxRecords: 32, SweepBudget: -1}},
	}
	for _, testCase := range cases {
		if err := consumer.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := consumer.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := consumer.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	grown := cfg
	grown.Window = 16
	if err := consumer.Configure(grown); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := consumer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestFetchAndAckCounts(t *testing.T) {
	cfg := testConsumerConfig()
	consumer := newPullConsumer(t, cfg)
	if got := mustFetch(t, consumer, 5); got != (impl.FetchReceipt{Delivered: 5, First: 1, Last: 5, Inflight: 5, Records: 5, Generation: 2}) {
		t.Fatalf("Fetch(5) = %+v, want five deliveries at generation 2", got)
	}
	if got := mustAck(t, consumer, 2); got != (impl.AckReceipt{Acked: 2, Inflight: 3, Settled: 2, Records: 5, Generation: 3}) {
		t.Fatalf("Ack(2) = %+v, want two acknowledged deliveries at generation 3", got)
	}
	if got := mustFetch(t, consumer, 2); got != (impl.FetchReceipt{Delivered: 2, First: 6, Last: 7, Inflight: 5, Records: 7, Generation: 4}) {
		t.Fatalf("Fetch(2) = %+v, want two more deliveries at generation 4", got)
	}
	if got := consumer.Inflight(); got != 5 {
		t.Fatalf("Inflight() = %d, want 5", got)
	}
	if got := consumer.SettledCount(); got != 2 {
		t.Fatalf("SettledCount() = %d, want 2", got)
	}
	if got := consumer.RecordCount(); got != 7 {
		t.Fatalf("RecordCount() = %d, want 7", got)
	}
	if got := consumer.DeliveredCount(); got != 7 {
		t.Fatalf("DeliveredCount() = %d, want 7", got)
	}
	if got := consumer.Deliveries(); len(got) != 7 {
		t.Fatalf("Deliveries() = %+v, want seven records", got)
	}
	if got := consumer.Pending(); len(got) != 5 {
		t.Fatalf("Pending() = %+v, want five unacknowledged records", got)
	}
	if got := consumer.PendingOrder(); len(got) != 5 {
		t.Fatalf("PendingOrder() = %+v, want five sequence numbers", got)
	}
	if consumer.Overdrawn() {
		t.Fatal("Overdrawn() = true while the unacknowledged set is below the window")
	}
	stats := consumer.Stats()
	if stats.Delivered != 7 || stats.Acked != 2 || stats.Inflight != 5 || stats.Records != 7 || stats.Rejected != 0 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want seven deliveries and two acknowledgements", stats)
	}
}

func TestFetchCapsAtFreeHeadroom(t *testing.T) {
	cfg := testConsumerConfig()
	consumer := newPullConsumer(t, cfg)
	if got := mustFetch(t, consumer, 6); got != (impl.FetchReceipt{Delivered: 6, First: 1, Last: 6, Inflight: 6, Records: 6, Generation: 2}) {
		t.Fatalf("Fetch(6) = %+v, want six deliveries at generation 2", got)
	}
	if got := mustFetch(t, consumer, 5); got != (impl.FetchReceipt{Delivered: 2, First: 7, Last: 8, Inflight: 8, Records: 8, Generation: 3}) {
		t.Fatalf("Fetch(5) beyond the headroom = %+v, want two deliveries at generation 3", got)
	}
	if got := consumer.Window(); got != 8 {
		t.Fatalf("Window() = %d, want 8", got)
	}
	if got := consumer.Inflight(); got != 8 {
		t.Fatalf("Inflight() = %d, want 8", got)
	}
	if consumer.Overdrawn() {
		t.Fatal("Overdrawn() = true while the unacknowledged set equals the window")
	}
	if got := consumer.DeliveredCount(); got != 8 {
		t.Fatalf("DeliveredCount() = %d, want 8", got)
	}
	stats := consumer.Stats()
	if stats.Delivered != 8 || stats.Rejected != 0 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want eight deliveries", stats)
	}
}

func TestSweepReclaimsSettledRecords(t *testing.T) {
	cfg := testConsumerConfig()
	cfg.MaxRecords = 8
	cfg.SweepBudget = 2
	consumer := newPullConsumer(t, cfg)
	mustFetch(t, consumer, 5)
	mustAck(t, consumer, 3)
	first := mustSweep(t, consumer)
	if first != (impl.SweepReport{RecordsBefore: 5, RecordsAfter: 3, Reclaimed: 2, Inflight: 2, BudgetLeft: 0, Generation: 4}) {
		t.Fatalf("first Sweep() = %+v, want two settled records reclaimed", first)
	}
	second := mustSweep(t, consumer)
	if second != (impl.SweepReport{RecordsBefore: 3, RecordsAfter: 2, Reclaimed: 1, Inflight: 2, BudgetLeft: 1, Generation: 5}) {
		t.Fatalf("second Sweep() = %+v, want the last settled record reclaimed", second)
	}
	third := mustSweep(t, consumer)
	if third != (impl.SweepReport{RecordsBefore: 2, RecordsAfter: 2, Reclaimed: 0, Inflight: 2, BudgetLeft: 2, Generation: 5}) {
		t.Fatalf("third Sweep() = %+v, want no change", third)
	}
	if got := consumer.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want the two unacknowledged records", got)
	}
	if got := consumer.Inflight(); got != 2 {
		t.Fatalf("Inflight() = %d, want 2", got)
	}
	if got := consumer.SettledCount(); got != 0 {
		t.Fatalf("SettledCount() = %d, want 0", got)
	}
	stats := consumer.Stats()
	if stats.Reclaimed != 3 || stats.Sweeps != 3 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want three reclaimed records over three passes", stats)
	}
}

func TestReconcileAndViewsAfterAck(t *testing.T) {
	cfg := testConsumerConfig()
	consumer := newPullConsumer(t, cfg)
	mustFetch(t, consumer, 5)
	mustAck(t, consumer, 2)
	report := consumer.Reconcile()
	want := impl.WindowReconcile{Delivered: 5, Inflight: 3, Settled: 2, Records: 5, Window: 8, Consistent: true, Generation: 3}
	if report != want {
		t.Fatalf("Reconcile() = %+v, want %+v", report, want)
	}
	if got := consumer.Deliveries(); len(got) != 5 {
		t.Fatalf("Deliveries() = %+v, want five records", got)
	}
	if got := consumer.Pending(); len(got) != 3 {
		t.Fatalf("Pending() = %+v, want three unacknowledged records", got)
	}
	if _, ok := consumer.Delivery(5); !ok {
		t.Fatal("Delivery(5) reported no record although five deliveries were handed out")
	}
	if _, ok := consumer.Delivery(6); ok {
		t.Fatal("Delivery(6) reported a record that was never handed out")
	}
	if got := consumer.RecordCount(); got != 5 {
		t.Fatalf("RecordCount() = %d, want 5", got)
	}
}

func TestFetchRejectsInvalidInput(t *testing.T) {
	cfg := testConsumerConfig()
	cfg.MaxRecords = 4
	consumer := newPullConsumer(t, cfg)
	if _, err := consumer.Fetch(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fetch(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := consumer.Fetch(-2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fetch(-2) = %v, want ErrInvalidArgument", err)
	}
	if got := mustFetch(t, consumer, 4); got.Inflight != 4 || got.Records != 4 || got.Generation != 2 {
		t.Fatalf("Fetch(4) = %+v, want four records at generation 2", got)
	}
	if _, err := consumer.Fetch(1); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Fetch beyond the record ceiling = %v, want ErrRecordLimit", err)
	}
	if got := consumer.RecordCount(); got != 4 {
		t.Fatalf("RecordCount() = %d, want 4", got)
	}
	stats := consumer.Stats()
	if stats.Rejected != 3 || stats.Delivered != 4 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want four deliveries and three rejections", stats)
	}
}

func TestAckRejectsInvalidInput(t *testing.T) {
	cfg := testConsumerConfig()
	consumer := newPullConsumer(t, cfg)
	if _, err := consumer.Ack(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Ack(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := consumer.Ack(-1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Ack(-1) = %v, want ErrInvalidArgument", err)
	}
	mustFetch(t, consumer, 2)
	if _, err := consumer.Ack(3); !errors.Is(err, impl.ErrAckAhead) {
		t.Fatalf("Ack beyond the unacknowledged set = %v, want ErrAckAhead", err)
	}
	if got := mustAck(t, consumer, 2); got != (impl.AckReceipt{Acked: 2, Inflight: 0, Settled: 2, Records: 2, Generation: 3}) {
		t.Fatalf("Ack(2) = %+v, want the two deliveries acknowledged at generation 3", got)
	}
	if got := consumer.Inflight(); got != 0 {
		t.Fatalf("Inflight() = %d, want 0", got)
	}
	stats := consumer.Stats()
	if stats.Rejected != 3 || stats.Acked != 2 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two acknowledgements and three rejections", stats)
	}
}

func TestDeliveryLookupsAndEmptyViews(t *testing.T) {
	cfg := testConsumerConfig()
	consumer := newPullConsumer(t, cfg)
	if _, ok := consumer.Delivery(0); ok {
		t.Fatal("Delivery(0) reported an unknown record")
	}
	if _, ok := consumer.Delivery(1); ok {
		t.Fatal("Delivery(1) reported a record that was never handed out")
	}
	if got := consumer.Deliveries(); len(got) != 0 {
		t.Fatalf("Deliveries() = %+v, want no record", got)
	}
	if got := consumer.Pending(); len(got) != 0 {
		t.Fatalf("Pending() = %+v, want no record", got)
	}
	if got := consumer.PendingOrder(); len(got) != 0 {
		t.Fatalf("PendingOrder() = %+v, want no sequence number", got)
	}
	if got := consumer.SettledCount(); got != 0 {
		t.Fatalf("SettledCount() = %d, want 0", got)
	}
	if consumer.Overdrawn() {
		t.Fatal("Overdrawn() = true for a fresh consumer")
	}
	report := consumer.Reconcile()
	if !report.Consistent || report.Delivered != 0 || report.Window != 8 || report.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty consumer", report)
	}
	mustFetch(t, consumer, 2)
	if delivery, ok := consumer.Delivery(1); !ok || delivery != (impl.Delivery{Seq: 1, State: impl.DeliveryInflight}) {
		t.Fatalf("Delivery(1) = %+v/%v, want the first unacknowledged record", delivery, ok)
	}
	if delivery, ok := consumer.Delivery(2); !ok || delivery != (impl.Delivery{Seq: 2, State: impl.DeliveryInflight}) {
		t.Fatalf("Delivery(2) = %+v/%v, want the second unacknowledged record", delivery, ok)
	}
	if _, ok := consumer.Delivery(3); ok {
		t.Fatal("Delivery(3) reported a record that was never handed out")
	}
	order := consumer.PendingOrder()
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Fatalf("PendingOrder() = %+v, want 1 and 2", order)
	}
}

func TestRecordLimitIsEnforced(t *testing.T) {
	cfg := testConsumerConfig()
	cfg.MaxRecords = 4
	cfg.SweepBudget = 2
	consumer := newPullConsumer(t, cfg)
	mustFetch(t, consumer, 4)
	if _, err := consumer.Fetch(1); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Fetch beyond the record ceiling = %v, want ErrRecordLimit", err)
	}
	mustAck(t, consumer, 2)
	if _, err := consumer.Fetch(1); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Fetch with settled records still held = %v, want ErrRecordLimit", err)
	}
	if got := mustSweep(t, consumer); got != (impl.SweepReport{RecordsBefore: 4, RecordsAfter: 2, Reclaimed: 2, Inflight: 2, BudgetLeft: 0, Generation: 4}) {
		t.Fatalf("Sweep() = %+v, want two settled records reclaimed", got)
	}
	if got := mustFetch(t, consumer, 2); got != (impl.FetchReceipt{Delivered: 2, First: 5, Last: 6, Inflight: 4, Records: 4, Generation: 5}) {
		t.Fatalf("Fetch after the sweep = %+v, want two deliveries at generation 5", got)
	}
	if _, err := consumer.Fetch(1); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Fetch at the record ceiling = %v, want ErrRecordLimit", err)
	}
	stats := consumer.Stats()
	if stats.Delivered != 6 || stats.Acked != 2 || stats.Rejected != 3 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want six deliveries and three rejections", stats)
	}
}

func TestSweepBudgetIsEnforced(t *testing.T) {
	cfg := testConsumerConfig()
	cfg.MaxRecords = 8
	cfg.SweepBudget = 2
	consumer := newPullConsumer(t, cfg)
	mustFetch(t, consumer, 4)
	mustAck(t, consumer, 4)
	first := mustSweep(t, consumer)
	if first != (impl.SweepReport{RecordsBefore: 4, RecordsAfter: 2, Reclaimed: 2, Inflight: 0, BudgetLeft: 0, Generation: 4}) {
		t.Fatalf("first Sweep() = %+v, want two records reclaimed", first)
	}
	second := mustSweep(t, consumer)
	if second != (impl.SweepReport{RecordsBefore: 2, RecordsAfter: 0, Reclaimed: 2, Inflight: 0, BudgetLeft: 0, Generation: 5}) {
		t.Fatalf("second Sweep() = %+v, want the last two records reclaimed", second)
	}
	third := mustSweep(t, consumer)
	if third != (impl.SweepReport{BudgetLeft: 2, Generation: 5}) {
		t.Fatalf("third Sweep() = %+v, want no change", third)
	}
	if got := consumer.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() = %d, want 0", got)
	}
	stats := consumer.Stats()
	if stats.Reclaimed != 4 || stats.Sweeps != 3 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want four reclaimed records over three passes", stats)
	}
}

func TestSnapshotRoundTripKeepsDeliveries(t *testing.T) {
	cfg := testConsumerConfig()
	cfg.MaxRecords = 16
	consumer := newPullConsumer(t, cfg)
	mustFetch(t, consumer, 6)
	mustAck(t, consumer, 2)
	data, err := consumer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPullConsumer(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Window(); got != 8 {
		t.Fatalf("Window() after restore = %d, want 8", got)
	}
	if got := fresh.Inflight(); got != 4 {
		t.Fatalf("Inflight() after restore = %d, want 4", got)
	}
	if got := fresh.SettledCount(); got != 2 {
		t.Fatalf("SettledCount() after restore = %d, want 2", got)
	}
	if got := fresh.RecordCount(); got != 6 {
		t.Fatalf("RecordCount() after restore = %d, want 6", got)
	}
	if got := fresh.DeliveredCount(); got != 6 {
		t.Fatalf("DeliveredCount() after restore = %d, want 6", got)
	}
	report := fresh.Reconcile()
	wantReport := impl.WindowReconcile{Delivered: 6, Inflight: 4, Settled: 2, Records: 6, Window: 8, Consistent: true, Generation: 3}
	if report != wantReport {
		t.Fatalf("Reconcile() after restore = %+v, want %+v", report, wantReport)
	}
	if got := mustFetch(t, fresh, 2); got != (impl.FetchReceipt{Delivered: 2, First: 7, Last: 8, Inflight: 6, Records: 8, Generation: 4}) {
		t.Fatalf("Fetch after restore = %+v, want two deliveries at generation 4", got)
	}
	if got := mustAck(t, fresh, 1); got != (impl.AckReceipt{Acked: 1, Inflight: 5, Settled: 3, Records: 8, Generation: 5}) {
		t.Fatalf("Ack after restore = %+v, want one acknowledgement at generation 5", got)
	}
	if got := mustSweep(t, fresh); got != (impl.SweepReport{RecordsBefore: 8, RecordsAfter: 5, Reclaimed: 3, Inflight: 5, BudgetLeft: 1, Generation: 6}) {
		t.Fatalf("Sweep after restore = %+v, want three settled records reclaimed", got)
	}
	stats := fresh.Stats()
	if stats.Delivered != 8 || stats.Acked != 3 || stats.Reclaimed != 3 || stats.Sweeps != 1 || stats.Generation != 6 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters continued", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testConsumerConfig()
	consumer := newPullConsumer(t, cfg)
	mustFetch(t, consumer, 3)
	mustAck(t, consumer, 1)
	good, err := consumer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-prefetch-window-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := consumer.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := consumer.Inflight(); got != 2 {
			t.Fatalf("Inflight() after rejected payload %d = %d, want 2", i, got)
		}
		if got := consumer.RecordCount(); got != 3 {
			t.Fatalf("RecordCount() after rejected payload %d = %d, want 3", i, got)
		}
		if got := consumer.DeliveredCount(); got != 3 {
			t.Fatalf("DeliveredCount() after rejected payload %d = %d, want 3", i, got)
		}
		if got := consumer.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	if got := mustFetch(t, consumer, 2); got != (impl.FetchReceipt{Delivered: 2, First: 4, Last: 5, Inflight: 4, Records: 5, Generation: 4}) {
		t.Fatalf("Fetch after rejected payloads = %+v, want two deliveries at generation 4", got)
	}
	stats := consumer.Stats()
	if stats.Rejected != 4 || stats.Delivered != 5 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want five deliveries and four rejections", stats)
	}
}

func TestParallelDistinctFetches(t *testing.T) {
	cfg := testConsumerConfig()
	cfg.Window = 32
	cfg.MaxRecords = 64
	consumer := newPullConsumer(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := consumer.Fetch(1); err != nil {
				failures <- fmt.Errorf("Fetch(1): %w", err)
			}
		}()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel fetch: %v", err)
	}
	if got := consumer.Inflight(); got != workers {
		t.Fatalf("Inflight() = %d, want %d", got, workers)
	}
	if got := consumer.RecordCount(); got != workers {
		t.Fatalf("RecordCount() = %d, want %d", got, workers)
	}
	if got := consumer.DeliveredCount(); got != workers {
		t.Fatalf("DeliveredCount() = %d, want %d", got, workers)
	}
	if got := consumer.Generation(); got != workers+1 {
		t.Fatalf("Generation() = %d, want %d", got, workers+1)
	}
	order := consumer.PendingOrder()
	if len(order) != workers {
		t.Fatalf("PendingOrder() = %+v, want %d sequence numbers", order, workers)
	}
	seen := make(map[uint64]bool, workers)
	for _, seq := range order {
		if seq < 1 || seq > workers {
			t.Fatalf("PendingOrder() reported sequence %d outside 1 through %d", seq, workers)
		}
		if seen[seq] {
			t.Fatalf("PendingOrder() reported sequence %d twice", seq)
		}
		seen[seq] = true
	}
	stats := consumer.Stats()
	if stats.Delivered != workers || stats.Rejected != 0 || stats.Inflight != workers {
		t.Fatalf("Stats() = %+v, want %d accepted fetches", stats, workers)
	}
}
