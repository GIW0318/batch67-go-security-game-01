package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-subscriber-backpressure"
)

func testBackpressureConfig() impl.BackpressureConfig {
	return impl.BackpressureConfig{
		MaxSubscribers: 8,
		BacklogLimit:   64,
		EvictBudget:    8,
		MaxPending:     4,
	}
}

func newRegistry(t *testing.T, cfg impl.BackpressureConfig) *impl.SubscriberRegistry {
	t.Helper()
	registry := impl.NewSubscriberRegistry(cfg)
	if registry == nil {
		t.Fatal("NewSubscriberRegistry returned nil")
	}
	return registry
}

func mustSubscribe(t *testing.T, registry *impl.SubscriberRegistry, subscriberID string) impl.SubscriptionInfo {
	t.Helper()
	info, err := registry.Subscribe(subscriberID)
	if err != nil {
		t.Fatalf("Subscribe(%s): %v", subscriberID, err)
	}
	return info
}

func mustDeliver(t *testing.T, registry *impl.SubscriberRegistry, subscriberID string, messages int) impl.DeliveryReceipt {
	t.Helper()
	receipt, err := registry.Deliver(subscriberID, messages)
	if err != nil {
		t.Fatalf("Deliver(%s, %d): %v", subscriberID, messages, err)
	}
	return receipt
}

func mustBeginDeliver(t *testing.T, registry *impl.SubscriberRegistry, subscriberID string, messages int) impl.DeliverToken {
	t.Helper()
	token, err := registry.BeginDeliver(subscriberID, messages)
	if err != nil {
		t.Fatalf("BeginDeliver(%s, %d): %v", subscriberID, messages, err)
	}
	return token
}

func mustDegrade(t *testing.T, registry *impl.SubscriberRegistry, subscriberID string) impl.DegradeReceipt {
	t.Helper()
	receipt, err := registry.Degrade(subscriberID)
	if err != nil {
		t.Fatalf("Degrade(%s): %v", subscriberID, err)
	}
	return receipt
}

func TestNewRegistryStartsEmpty(t *testing.T) {
	cfg := testBackpressureConfig()
	registry := newRegistry(t, cfg)
	if got := registry.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := registry.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh registry", got)
	}
	if registry.Sealed() {
		t.Fatal("Sealed() = true for a fresh registry")
	}
	if got := registry.SubscriberCount(); got != 0 {
		t.Fatalf("SubscriberCount() = %d, want 0", got)
	}
	if got := registry.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if got := registry.DegradedCount(); got != 0 {
		t.Fatalf("DegradedCount() = %d, want 0", got)
	}
	if got := registry.PendingDelivers(); got != 0 {
		t.Fatalf("PendingDelivers() = %d, want 0", got)
	}
	if got := registry.TotalBacklog(); got != 0 {
		t.Fatalf("TotalBacklog() = %d, want 0", got)
	}
	if got := registry.BacklogLimit(); got != cfg.BacklogLimit {
		t.Fatalf("BacklogLimit() = %d, want %d", got, cfg.BacklogLimit)
	}
	if _, ok := registry.Subscription("s1"); ok {
		t.Fatal("Subscription reported a subscriber that was never added")
	}
	if got := registry.Subscriptions(); len(got) != 0 {
		t.Fatalf("Subscriptions() = %+v, want none", got)
	}
	if got := registry.Backlog("s1"); got != 0 {
		t.Fatalf("Backlog(s1) = %d, want 0", got)
	}
	if got := registry.BacklogView(); len(got) != 0 {
		t.Fatalf("BacklogView() = %+v, want none", got)
	}
	stats := registry.Stats()
	if stats.Subscribers != 0 || stats.Backlog != 0 || stats.Delivered != 0 || stats.Sealed || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty registry at generation 1", stats)
	}
	audit := registry.Audit()
	if !audit.Consistent || audit.Subscribers != 0 || audit.Backlog != 0 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want a consistent empty registry", audit)
	}
	info := mustSubscribe(t, registry, "s1")
	if info.SubscriberID != "s1" || info.State != impl.SubscriberActive || info.Backlog != 0 || info.Limit != cfg.BacklogLimit || info.Epoch != 1 {
		t.Fatalf("Subscribe(s1) = %+v, want an active subscriber at epoch 1", info)
	}
	if got := registry.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the first subscriber", got)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testBackpressureConfig()
	registry := newRegistry(t, cfg)
	mustSubscribe(t, registry, "s1")
	mustDeliver(t, registry, "s1", 3)
	wider := cfg
	wider.MaxSubscribers = 12
	wider.BacklogLimit = 128
	wider.EvictBudget = 16
	if err := registry.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := registry.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := registry.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after subscribe, delivery and configuration", got)
	}
	if got := registry.SubscriberCount(); got != 1 {
		t.Fatalf("SubscriberCount() = %d, want the existing subscriber", got)
	}
	if got := registry.Backlog("s1"); got != 3 {
		t.Fatalf("Backlog(s1) = %d, want the existing backlog", got)
	}
	if got := registry.BacklogLimit(); got != wider.BacklogLimit {
		t.Fatalf("BacklogLimit() = %d, want %d", got, wider.BacklogLimit)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBackpressureConfig()
	registry := newRegistry(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BackpressureConfig
	}{
		{"zero subscribers", impl.BackpressureConfig{MaxSubscribers: 0, BacklogLimit: 8, EvictBudget: 2, MaxPending: 2}},
		{"negative backlog", impl.BackpressureConfig{MaxSubscribers: 2, BacklogLimit: -1, EvictBudget: 2, MaxPending: 2}},
		{"zero eviction budget", impl.BackpressureConfig{MaxSubscribers: 2, BacklogLimit: 8, EvictBudget: 0, MaxPending: 2}},
		{"negative pending", impl.BackpressureConfig{MaxSubscribers: 2, BacklogLimit: 8, EvictBudget: 2, MaxPending: -2}},
	}
	for _, testCase := range cases {
		if err := registry.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := registry.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := registry.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	mustSubscribe(t, registry, "s1")
	mustSubscribe(t, registry, "s2")
	below := cfg
	below.MaxSubscribers = 1
	if err := registry.Configure(below); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the subscriber population = %v, want ErrInvalidArgument", err)
	}
	if got := registry.Generation(); got != 3 {
		t.Fatalf("Generation() after the rejected shrink = %d, want 3", got)
	}
	tight := cfg
	tight.EvictBudget = 2
	tight.MaxPending = 1
	if err := registry.Configure(tight); err != nil {
		t.Fatalf("Configure with smaller budgets: %v", err)
	}
	if got := registry.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := registry.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after one accepted configuration", got)
	}
}

func TestSubscribeAndDeliver(t *testing.T) {
	registry := newRegistry(t, testBackpressureConfig())
	mustSubscribe(t, registry, "s1")
	mustSubscribe(t, registry, "s2")
	first := mustDeliver(t, registry, "s1", 3)
	if first.SubscriberID != "s1" || first.Delivered != 3 || first.Backlog != 3 || first.Limit != 64 || first.Generation != 4 {
		t.Fatalf("Deliver(s1, 3) = %+v, want backlog 3 at generation 4", first)
	}
	second := mustDeliver(t, registry, "s2", 5)
	if second.Backlog != 5 || second.Generation != 5 {
		t.Fatalf("Deliver(s2, 5) = %+v, want backlog 5 at generation 5", second)
	}
	if got := registry.Backlog("s1"); got != 3 {
		t.Fatalf("Backlog(s1) = %d, want 3", got)
	}
	if got := registry.Backlog("s2"); got != 5 {
		t.Fatalf("Backlog(s2) = %d, want 5", got)
	}
	if got := registry.TotalBacklog(); got != 8 {
		t.Fatalf("TotalBacklog() = %d, want 8", got)
	}
	if got := registry.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() = %d, want 2", got)
	}
	if got := registry.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() = %d, want 2", got)
	}
	if got := registry.DegradedCount(); got != 0 {
		t.Fatalf("DegradedCount() = %d, want 0", got)
	}
	infos := registry.Subscriptions()
	if len(infos) != 2 || infos[0].SubscriberID != "s1" || infos[1].SubscriberID != "s2" {
		t.Fatalf("Subscriptions() = %+v, want s1 and s2", infos)
	}
	view := registry.BacklogView()
	if len(view) != 2 || view[0].Backlog != 3 || view[1].Backlog != 5 {
		t.Fatalf("BacklogView() = %+v, want the two backlogs", view)
	}
	stats := registry.Stats()
	if stats.Subscribers != 2 || stats.Active != 2 || stats.Backlog != 8 || stats.Delivered != 8 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want two subscribers and eight messages", stats)
	}
	audit := registry.Audit()
	if !audit.Consistent || audit.Subscribers != 2 || audit.Backlog != 8 {
		t.Fatalf("Audit() = %+v, want two consistent subscribers", audit)
	}
}

func TestDeliverAccumulatesForSubscriber(t *testing.T) {
	registry := newRegistry(t, testBackpressureConfig())
	mustSubscribe(t, registry, "s1")
	mustDeliver(t, registry, "s1", 2)
	receipt := mustDeliver(t, registry, "s1", 4)
	if receipt.Delivered != 4 || receipt.Backlog != 6 {
		t.Fatalf("second Deliver = %+v, want backlog 6", receipt)
	}
	stored, ok := registry.Subscription("s1")
	if !ok || stored.Backlog != 6 || stored.Delivered != 6 || stored.Epoch != 3 || stored.State != impl.SubscriberActive {
		t.Fatalf("Subscription(s1) = %+v/%v, want six delivered messages at epoch 3", stored, ok)
	}
	if got := registry.TotalBacklog(); got != 6 {
		t.Fatalf("TotalBacklog() = %d, want 6", got)
	}
	view := registry.BacklogView()
	if len(view) != 1 || view[0].Backlog != 6 || view[0].Limit != 64 {
		t.Fatalf("BacklogView() = %+v, want the six-message backlog", view)
	}
	stats := registry.Stats()
	if stats.Delivered != 6 || stats.Backlog != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six accepted messages", stats)
	}
}

func TestTwoPhaseDeliverCommitsOnce(t *testing.T) {
	registry := newRegistry(t, testBackpressureConfig())
	mustSubscribe(t, registry, "s1")
	token := mustBeginDeliver(t, registry, "s1", 2)
	if token.SubscriberID != "s1" || token.Messages != 2 || token.Epoch != 1 || token.Generation != 2 {
		t.Fatalf("BeginDeliver(s1, 2) = %+v, want epoch 1 at generation 2", token)
	}
	if got := registry.PendingDelivers(); got != 1 {
		t.Fatalf("PendingDelivers() = %d, want 1", got)
	}
	if got := registry.Backlog("s1"); got != 0 {
		t.Fatalf("Backlog(s1) while prepared = %d, want 0", got)
	}
	if _, err := registry.BeginDeliver("s1", 3); !errors.Is(err, impl.ErrDeliverOpen) {
		t.Fatalf("duplicate BeginDeliver = %v, want ErrDeliverOpen", err)
	}
	receipt, err := registry.CommitDeliver(token)
	if err != nil {
		t.Fatalf("CommitDeliver: %v", err)
	}
	if receipt.Delivered != 2 || receipt.Backlog != 2 || receipt.Generation != 3 {
		t.Fatalf("CommitDeliver = %+v, want backlog 2 at generation 3", receipt)
	}
	if _, err := registry.CommitDeliver(token); !errors.Is(err, impl.ErrDeliverMissing) {
		t.Fatalf("repeated CommitDeliver = %v, want ErrDeliverMissing", err)
	}
	second := mustBeginDeliver(t, registry, "s1", 1)
	if err := registry.AbortDeliver(second); err != nil {
		t.Fatalf("AbortDeliver: %v", err)
	}
	if _, err := registry.CommitDeliver(second); !errors.Is(err, impl.ErrDeliverMissing) {
		t.Fatalf("CommitDeliver after the abort = %v, want ErrDeliverMissing", err)
	}
	if _, err := registry.BeginDeliver("s9", 1); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("BeginDeliver for an unknown subscriber = %v, want ErrSubscriberMissing", err)
	}
	if got := registry.PendingDelivers(); got != 0 {
		t.Fatalf("PendingDelivers() = %d, want 0", got)
	}
	stats := registry.Stats()
	if stats.Prepared != 2 || stats.Delivered != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two preparations and four rejections", stats)
	}
}

func TestDegradeMarksSlowConsumer(t *testing.T) {
	registry := newRegistry(t, testBackpressureConfig())
	mustSubscribe(t, registry, "s1")
	mustDeliver(t, registry, "s1", 2)
	receipt := mustDegrade(t, registry, "s1")
	if receipt.SubscriberID != "s1" || receipt.Backlog != 2 || receipt.Limit != 64 || receipt.Generation != 4 {
		t.Fatalf("Degrade(s1) = %+v, want the backlog preserved at generation 4", receipt)
	}
	stored, ok := registry.Subscription("s1")
	if !ok || stored.State != impl.SubscriberDegraded || stored.Backlog != 2 {
		t.Fatalf("Subscription(s1) = %+v/%v, want a degraded subscriber", stored, ok)
	}
	if got := registry.DegradedCount(); got != 1 {
		t.Fatalf("DegradedCount() = %d, want 1", got)
	}
	if got := registry.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if _, err := registry.Deliver("s1", 1); !errors.Is(err, impl.ErrSubscriberDegraded) {
		t.Fatalf("Deliver to a degraded subscriber = %v, want ErrSubscriberDegraded", err)
	}
	if _, err := registry.Degrade("s1"); !errors.Is(err, impl.ErrAlreadyDegraded) {
		t.Fatalf("repeated Degrade = %v, want ErrAlreadyDegraded", err)
	}
	if got := registry.Backlog("s1"); got != 2 {
		t.Fatalf("Backlog(s1) = %d, want the backlog untouched", got)
	}
	stats := registry.Stats()
	if stats.Degrades != 1 || stats.Rejected != 2 || stats.Delivered != 2 {
		t.Fatalf("Stats() = %+v, want one degradation and two rejections", stats)
	}
}

func TestSubscribeRejectsInvalidAndDuplicate(t *testing.T) {
	registry := newRegistry(t, testBackpressureConfig())
	if _, err := registry.Subscribe(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Subscribe with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	mustSubscribe(t, registry, "s1")
	if _, err := registry.Subscribe("s1"); !errors.Is(err, impl.ErrSubscriberExists) {
		t.Fatalf("duplicate Subscribe = %v, want ErrSubscriberExists", err)
	}
	if _, err := registry.Deliver("s1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Deliver with zero messages = %v, want ErrInvalidArgument", err)
	}
	if _, err := registry.Deliver("s1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Deliver with negative messages = %v, want ErrInvalidArgument", err)
	}
	if _, err := registry.Deliver("s9", 1); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("Deliver to an unknown subscriber = %v, want ErrSubscriberMissing", err)
	}
	if _, err := registry.Degrade("s9"); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("Degrade of an unknown subscriber = %v, want ErrSubscriberMissing", err)
	}
	if err := registry.Unsubscribe("s9"); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("Unsubscribe of an unknown subscriber = %v, want ErrSubscriberMissing", err)
	}
	if got := registry.SubscriberCount(); got != 1 {
		t.Fatalf("SubscriberCount() = %d, want 1", got)
	}
	stats := registry.Stats()
	if stats.Rejected != 7 || stats.Subscribers != 1 {
		t.Fatalf("Stats() = %+v, want seven rejections", stats)
	}
}

func TestUnsubscribeReleasesSubscriber(t *testing.T) {
	registry := newRegistry(t, testBackpressureConfig())
	mustSubscribe(t, registry, "s1")
	mustDeliver(t, registry, "s1", 3)
	if err := registry.Unsubscribe("s1"); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if got := registry.SubscriberCount(); got != 0 {
		t.Fatalf("SubscriberCount() = %d, want 0", got)
	}
	if got := registry.TotalBacklog(); got != 0 {
		t.Fatalf("TotalBacklog() = %d, want 0", got)
	}
	if got := registry.Backlog("s1"); got != 0 {
		t.Fatalf("Backlog(s1) = %d, want 0", got)
	}
	if _, ok := registry.Subscription("s1"); ok {
		t.Fatal("Subscription(s1) still reports the removed subscriber")
	}
	if err := registry.Unsubscribe("s1"); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("repeated Unsubscribe = %v, want ErrSubscriberMissing", err)
	}
	if got := registry.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after subscribe, delivery and unsubscribe", got)
	}
	stats := registry.Stats()
	if stats.Rejected != 1 || stats.Subscribers != 0 || stats.Backlog != 0 {
		t.Fatalf("Stats() = %+v, want one rejection and an empty registry", stats)
	}
}

func TestDeliverRejectsOverLimitAndBadCount(t *testing.T) {
	cfg := testBackpressureConfig()
	cfg.BacklogLimit = 8
	registry := newRegistry(t, cfg)
	mustSubscribe(t, registry, "s1")
	receipt := mustDeliver(t, registry, "s1", 8)
	if receipt.Backlog != 8 || receipt.Limit != 8 {
		t.Fatalf("Deliver at the limit = %+v, want backlog 8", receipt)
	}
	if _, err := registry.Deliver("s1", 1); !errors.Is(err, impl.ErrBacklogFull) {
		t.Fatalf("Deliver beyond the limit = %v, want ErrBacklogFull", err)
	}
	if _, err := registry.Deliver("s1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Deliver with zero messages = %v, want ErrInvalidArgument", err)
	}
	if _, err := registry.Deliver("s1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Deliver with negative messages = %v, want ErrInvalidArgument", err)
	}
	if got := registry.Backlog("s1"); got != 8 {
		t.Fatalf("Backlog(s1) = %d, want 8", got)
	}
	stats := registry.Stats()
	if stats.Rejected != 3 || stats.Delivered != 8 || stats.Backlog != 8 {
		t.Fatalf("Stats() = %+v, want three rejections over eight delivered messages", stats)
	}
}

func TestSubscriberCapacity(t *testing.T) {
	cfg := testBackpressureConfig()
	cfg.MaxSubscribers = 2
	registry := newRegistry(t, cfg)
	mustSubscribe(t, registry, "s1")
	mustSubscribe(t, registry, "s2")
	if _, err := registry.Subscribe("s3"); !errors.Is(err, impl.ErrSubscriberLimit) {
		t.Fatalf("Subscribe beyond the subscriber ceiling = %v, want ErrSubscriberLimit", err)
	}
	if got := registry.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() = %d, want 2", got)
	}
	if err := registry.Unsubscribe("s1"); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	mustSubscribe(t, registry, "s3")
	if got := registry.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() = %d, want 2", got)
	}
	if got := registry.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after two subscribes, an unsubscribe and a subscribe", got)
	}
	stats := registry.Stats()
	if stats.Rejected != 1 || stats.Subscribers != 2 {
		t.Fatalf("Stats() = %+v, want one rejection and two subscribers", stats)
	}
}

func TestEvictSlowStaysWithinBudget(t *testing.T) {
	registry := newRegistry(t, testBackpressureConfig())
	mustSubscribe(t, registry, "s1")
	mustDeliver(t, registry, "s1", 4)
	report, err := registry.EvictSlow()
	if err != nil {
		t.Fatalf("EvictSlow: %v", err)
	}
	if report.Examined != 0 || report.Trimmed != 0 || report.Dropped != 0 || report.BudgetLeft != 8 {
		t.Fatalf("EvictSlow = %+v, want no degraded subscribers inspected", report)
	}
	if report.Generation != 3 {
		t.Fatalf("EvictSlow generation = %d, want 3 unchanged", report.Generation)
	}
	if got := registry.Backlog("s1"); got != 4 {
		t.Fatalf("Backlog(s1) = %d, want the backlog untouched", got)
	}
	stats := registry.Stats()
	if stats.Dropped != 0 || stats.Backlog != 4 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want no dropped messages", stats)
	}
}

func TestSnapshotRoundTripKeepsBacklog(t *testing.T) {
	cfg := testBackpressureConfig()
	registry := newRegistry(t, cfg)
	mustSubscribe(t, registry, "s1")
	mustSubscribe(t, registry, "s2")
	mustDeliver(t, registry, "s1", 3)
	mustDeliver(t, registry, "s2", 5)
	mustDegrade(t, registry, "s2")
	data, err := registry.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSubscriberRegistry(impl.BackpressureConfig{
		MaxSubscribers: 2,
		BacklogLimit:   4,
		EvictBudget:    1,
		MaxPending:     1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 6 {
		t.Fatalf("Generation() after restore = %d, want 6", got)
	}
	if fresh.Sealed() {
		t.Fatal("Sealed() after restore = true, want the unsealed snapshot state")
	}
	if got := fresh.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() after restore = %d, want 2", got)
	}
	if got := fresh.Backlog("s1"); got != 3 {
		t.Fatalf("Backlog(s1) after restore = %d, want 3", got)
	}
	if got := fresh.Backlog("s2"); got != 5 {
		t.Fatalf("Backlog(s2) after restore = %d, want 5", got)
	}
	if got := fresh.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount() after restore = %d, want 1", got)
	}
	if got := fresh.DegradedCount(); got != 1 {
		t.Fatalf("DegradedCount() after restore = %d, want 1", got)
	}
	if got := fresh.TotalBacklog(); got != 8 {
		t.Fatalf("TotalBacklog() after restore = %d, want 8", got)
	}
	stored, ok := fresh.Subscription("s2")
	if !ok || stored.State != impl.SubscriberDegraded || stored.Backlog != 5 {
		t.Fatalf("Subscription(s2) after restore = %+v/%v, want a degraded subscriber", stored, ok)
	}
	mustDeliver(t, fresh, "s1", 2)
	if got := fresh.Backlog("s1"); got != 5 {
		t.Fatalf("Backlog(s1) after the new delivery = %d, want 5", got)
	}
	if _, err := fresh.Deliver("s2", 1); !errors.Is(err, impl.ErrSubscriberDegraded) {
		t.Fatalf("Deliver to the restored degraded subscriber = %v, want ErrSubscriberDegraded", err)
	}
	sealed, err := fresh.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if sealed.Subscribers != 2 || sealed.Backlog != 10 || sealed.Generation != 8 {
		t.Fatalf("Seal = %+v, want two subscribers with ten messages at generation 8", sealed)
	}
	if !fresh.Sealed() {
		t.Fatal("Sealed() = false after an accepted seal")
	}
	if _, err := fresh.Deliver("s1", 1); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("Deliver after the seal = %v, want ErrSealed", err)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	registry := newRegistry(t, testBackpressureConfig())
	mustSubscribe(t, registry, "s1")
	mustDeliver(t, registry, "s1", 2)
	good, err := registry.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-subscriber-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := registry.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := registry.SubscriberCount(); got != 1 {
			t.Fatalf("SubscriberCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := registry.Backlog("s1"); got != 2 {
			t.Fatalf("Backlog(s1) after rejected payload %d = %d, want 2", i, got)
		}
		if got := registry.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	mustSubscribe(t, registry, "s2")
	if got := registry.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() = %d, want the live subscriber plus s2", got)
	}
}

func TestParallelDeliveriesDistinctSubscribers(t *testing.T) {
	cfg := testBackpressureConfig()
	cfg.MaxSubscribers = 16
	registry := newRegistry(t, cfg)
	const workers = 6
	for i := 0; i < workers; i++ {
		mustSubscribe(t, registry, fmt.Sprintf("sub-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			subscriberID := fmt.Sprintf("sub-%d", index)
			if _, err := registry.Deliver(subscriberID, 2); err != nil {
				failures <- fmt.Errorf("Deliver(%s): %w", subscriberID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel delivery: %v", err)
	}
	if got := registry.TotalBacklog(); got != workers*2 {
		t.Fatalf("TotalBacklog() = %d, want %d", got, workers*2)
	}
	for i := 0; i < workers; i++ {
		if got := registry.Backlog(fmt.Sprintf("sub-%d", i)); got != 2 {
			t.Fatalf("Backlog(sub-%d) = %d, want 2", i, got)
		}
	}
	stats := registry.Stats()
	if stats.Subscribers != workers || stats.Delivered != workers*2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d subscribers with two messages each", stats, workers)
	}
	if got := registry.Generation(); got != workers*2+1 {
		t.Fatalf("Generation() = %d, want %d after the subscribes and deliveries", got, workers*2+1)
	}
}
