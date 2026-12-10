package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-retained-message-window"
)

func testBrokerConfig() impl.BrokerConfig {
	return impl.BrokerConfig{
		MaxTopics:         8,
		MaxSubscribers:    8,
		MaxPayloadBytes:   64,
		WindowGenerations: 2,
		ExpireBudget:      4,
	}
}

func newBroker(t *testing.T, cfg impl.BrokerConfig) *impl.RetainedBroker {
	t.Helper()
	broker := impl.NewRetainedBroker(cfg)
	if broker == nil {
		t.Fatal("NewRetainedBroker returned nil")
	}
	return broker
}

func mustRetain(t *testing.T, broker *impl.RetainedBroker, topic, payload string) impl.RetainReceipt {
	t.Helper()
	receipt, err := broker.Retain(topic, payload)
	if err != nil {
		t.Fatalf("Retain(%s): %v", topic, err)
	}
	return receipt
}

func mustSubscribe(t *testing.T, broker *impl.RetainedBroker, subscriberID, topic string) impl.Subscription {
	t.Helper()
	subscription, err := broker.Subscribe(subscriberID, topic)
	if err != nil {
		t.Fatalf("Subscribe(%s, %s): %v", subscriberID, topic, err)
	}
	return subscription
}

func mustDeliver(t *testing.T, broker *impl.RetainedBroker, subscriberID string) impl.DeliveryReport {
	t.Helper()
	report, err := broker.Deliver(subscriberID)
	if err != nil {
		t.Fatalf("Deliver(%s): %v", subscriberID, err)
	}
	return report
}

func mustAdvance(t *testing.T, broker *impl.RetainedBroker, generation uint64) {
	t.Helper()
	if err := broker.Advance(generation); err != nil {
		t.Fatalf("Advance(%d): %v", generation, err)
	}
}

func mustExpire(t *testing.T, broker *impl.RetainedBroker) impl.ExpireReport {
	t.Helper()
	report, err := broker.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	return report
}

func mustPurge(t *testing.T, broker *impl.RetainedBroker, topic string) bool {
	t.Helper()
	purged, err := broker.Purge(topic)
	if err != nil {
		t.Fatalf("Purge(%s): %v", topic, err)
	}
	return purged
}

func TestNewBrokerStartsEmpty(t *testing.T) {
	cfg := testBrokerConfig()
	broker := newBroker(t, cfg)
	if got := broker.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := broker.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh broker", got)
	}
	if got := broker.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh broker", got)
	}
	if got := broker.TopicCount(); got != 0 {
		t.Fatalf("TopicCount() = %d, want 0", got)
	}
	if got := broker.RetainedCount(); got != 0 {
		t.Fatalf("RetainedCount() = %d, want 0", got)
	}
	if got := broker.SubscriberCount(); got != 0 {
		t.Fatalf("SubscriberCount() = %d, want 0", got)
	}
	if got := broker.RetainedBytes(); got != 0 {
		t.Fatalf("RetainedBytes() = %d, want 0", got)
	}
	if got := broker.Topics(); len(got) != 0 {
		t.Fatalf("Topics() = %+v, want none", got)
	}
	if got := broker.RetainedList(); len(got) != 0 {
		t.Fatalf("RetainedList() = %+v, want none", got)
	}
	if _, ok := broker.Retained("t1"); ok {
		t.Fatal("Retained reported a topic that was never retained")
	}
	if _, ok := broker.Subscriber("s1"); ok {
		t.Fatal("Subscriber reported a subscriber that never subscribed")
	}
	if got := broker.Subscribers(); len(got) != 0 {
		t.Fatalf("Subscribers() = %+v, want none", got)
	}
	if _, ok := broker.Subscription("s1", "t1"); ok {
		t.Fatal("Subscription reported a binding that was never created")
	}
	stats := broker.Stats()
	if stats.Topics != 0 || stats.Retained != 0 || stats.Subscribers != 0 || stats.Retain != 0 || stats.Delivered != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty broker", stats)
	}
	audit, err := broker.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Topics != 0 || audit.Indexed != 0 || audit.Subscribers != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty broker", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testBrokerConfig()
	broker := newBroker(t, cfg)
	wider := impl.BrokerConfig{
		MaxTopics:         16,
		MaxSubscribers:    12,
		MaxPayloadBytes:   128,
		WindowGenerations: 4,
		ExpireBudget:      8,
	}
	if err := broker.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := broker.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := broker.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want the retention generation untouched by Configure", got)
	}
	if got := broker.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	mustRetain(t, broker, "t1", "aa")
	if got := broker.RetainedCount(); got != 1 {
		t.Fatalf("RetainedCount() = %d, want the retained message preserved", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBrokerConfig()
	broker := newBroker(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BrokerConfig
	}{
		{"zero topics", impl.BrokerConfig{MaxTopics: 0, MaxSubscribers: 8, MaxPayloadBytes: 64, WindowGenerations: 2, ExpireBudget: 4}},
		{"zero subscribers", impl.BrokerConfig{MaxTopics: 8, MaxSubscribers: 0, MaxPayloadBytes: 64, WindowGenerations: 2, ExpireBudget: 4}},
		{"zero payload", impl.BrokerConfig{MaxTopics: 8, MaxSubscribers: 8, MaxPayloadBytes: 0, WindowGenerations: 2, ExpireBudget: 4}},
		{"zero window", impl.BrokerConfig{MaxTopics: 8, MaxSubscribers: 8, MaxPayloadBytes: 64, WindowGenerations: 0, ExpireBudget: 4}},
		{"negative budget", impl.BrokerConfig{MaxTopics: 8, MaxSubscribers: 8, MaxPayloadBytes: 64, WindowGenerations: 2, ExpireBudget: -1}},
	}
	for _, testCase := range cases {
		if err := broker.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustRetain(t, broker, "t1", "aa")
	mustRetain(t, broker, "t2", "bb")
	if err := broker.Configure(impl.BrokerConfig{MaxTopics: 1, MaxSubscribers: 8, MaxPayloadBytes: 64, WindowGenerations: 2, ExpireBudget: 4}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the retained topics = %v, want ErrInvalidArgument", err)
	}
	mustSubscribe(t, broker, "s1", "t1")
	mustSubscribe(t, broker, "s2", "t1")
	if err := broker.Configure(impl.BrokerConfig{MaxTopics: 8, MaxSubscribers: 1, MaxPayloadBytes: 64, WindowGenerations: 2, ExpireBudget: 4}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the subscriber records = %v, want ErrInvalidArgument", err)
	}
	if got := broker.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	wider := impl.BrokerConfig{MaxTopics: 9, MaxSubscribers: 9, MaxPayloadBytes: 128, WindowGenerations: 3, ExpireBudget: 5}
	if err := broker.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := broker.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := broker.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want the retention generation untouched by Configure", got)
	}
}

func TestRetainAndRead(t *testing.T) {
	broker := newBroker(t, testBrokerConfig())
	first := mustRetain(t, broker, "t1", "aa")
	if first.Topic != "t1" || first.Version != 1 || first.Replaced || first.ReplacedBytes != 0 || first.Generation != 1 {
		t.Fatalf("first Retain = %+v, want version 1 at generation 1", first)
	}
	stored, ok := broker.Retained("t1")
	if !ok || stored.Payload != "aa" || stored.Version != 1 || stored.Sequence != 1 || stored.Generation != 1 {
		t.Fatalf("Retained(t1) = %+v/%v, want aa at version 1", stored, ok)
	}
	if got := broker.TopicCount(); got != 1 {
		t.Fatalf("TopicCount() = %d, want 1", got)
	}
	if got := broker.RetainedCount(); got != 1 {
		t.Fatalf("RetainedCount() = %d, want 1", got)
	}
	if got := broker.RetainedBytes(); got != 2 {
		t.Fatalf("RetainedBytes() = %d, want 2", got)
	}
	second := mustRetain(t, broker, "t2", "bb")
	if second.Version != 1 || second.Replaced || second.Generation != 1 {
		t.Fatalf("second Retain = %+v, want version 1", second)
	}
	topics := broker.Topics()
	if len(topics) != 2 {
		t.Fatalf("Topics() = %+v, want two topics", topics)
	}
	seen := map[string]bool{}
	for _, topic := range topics {
		seen[topic] = true
	}
	if !seen["t1"] || !seen["t2"] {
		t.Fatalf("Topics() = %+v, want t1 and t2", topics)
	}
	messages := broker.RetainedList()
	if len(messages) != 2 {
		t.Fatalf("RetainedList() = %+v, want two messages", messages)
	}
	payloads := map[string]string{}
	for _, message := range messages {
		payloads[message.Topic] = message.Payload
	}
	if payloads["t1"] != "aa" || payloads["t2"] != "bb" {
		t.Fatalf("RetainedList() = %+v, want aa and bb", messages)
	}
	stats := broker.Stats()
	if stats.Topics != 2 || stats.Retained != 2 || stats.Retain != 2 || stats.RetainedBytes != 4 || stats.Revision != 2 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want two retained topics at generation 1", stats)
	}
}

func TestSubscribeAndDeliver(t *testing.T) {
	broker := newBroker(t, testBrokerConfig())
	mustRetain(t, broker, "t1", "aa")
	subscription := mustSubscribe(t, broker, "s1", "t1")
	if subscription.SubscriberID != "s1" || subscription.Topic != "t1" || subscription.Sequence != 1 || subscription.Generation != 1 {
		t.Fatalf("Subscribe = %+v, want s1 on t1", subscription)
	}
	info, ok := broker.Subscriber("s1")
	if !ok || info.ID != "s1" || len(info.Topics) != 1 || info.Topics[0] != "t1" || info.Deliveries != 0 {
		t.Fatalf("Subscriber(s1) = %+v/%v, want one binding", info, ok)
	}
	if _, ok := broker.Subscription("s1", "t1"); !ok {
		t.Fatal("Subscription(s1, t1) did not report the binding")
	}
	report := mustDeliver(t, broker, "s1")
	if report.SubscriberID != "s1" || len(report.Delivered) != 1 || report.Missing != 0 || report.Generation != 1 {
		t.Fatalf("Deliver = %+v, want one delivered message", report)
	}
	delivered := report.Delivered[0]
	if delivered.Topic != "t1" || delivered.Payload != "aa" || delivered.Version != 1 || delivered.Generation != 1 {
		t.Fatalf("delivered message = %+v, want aa at version 1", delivered)
	}
	again := mustDeliver(t, broker, "s1")
	if len(again.Delivered) != 1 || again.Delivered[0].Payload != "aa" {
		t.Fatalf("repeated Deliver = %+v, want the same retained message", again)
	}
	info, ok = broker.Subscriber("s1")
	if !ok || info.Deliveries != 2 {
		t.Fatalf("Subscriber(s1) after deliveries = %+v/%v, want two deliveries", info, ok)
	}
	stats := broker.Stats()
	if stats.Delivered != 2 || stats.Retain != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want two deliveries and two state changes", stats)
	}
}

func TestDeliverCountsMissingTopics(t *testing.T) {
	broker := newBroker(t, testBrokerConfig())
	mustSubscribe(t, broker, "s1", "t1")
	report := mustDeliver(t, broker, "s1")
	if len(report.Delivered) != 0 || report.Missing != 1 {
		t.Fatalf("Deliver before the retain = %+v, want one missing topic", report)
	}
	mustRetain(t, broker, "t1", "aa")
	report = mustDeliver(t, broker, "s1")
	if len(report.Delivered) != 1 || report.Missing != 0 || report.Delivered[0].Payload != "aa" {
		t.Fatalf("Deliver after the retain = %+v, want one delivered message", report)
	}
	mustSubscribe(t, broker, "s1", "t2")
	report = mustDeliver(t, broker, "s1")
	if len(report.Delivered) != 1 || report.Missing != 1 {
		t.Fatalf("Deliver with one empty topic = %+v, want one delivered and one missing", report)
	}
	info, ok := broker.Subscriber("s1")
	if !ok || len(info.Topics) != 2 {
		t.Fatalf("Subscriber(s1) = %+v/%v, want two bindings", info, ok)
	}
	topics := map[string]bool{}
	for _, topic := range info.Topics {
		topics[topic] = true
	}
	if !topics["t1"] || !topics["t2"] {
		t.Fatalf("Subscriber(s1).Topics = %+v, want t1 and t2", info.Topics)
	}
}

func TestPurgeAndDeliverAfterPurge(t *testing.T) {
	broker := newBroker(t, testBrokerConfig())
	mustRetain(t, broker, "t1", "aa")
	mustSubscribe(t, broker, "s1", "t1")
	if !mustPurge(t, broker, "t1") {
		t.Fatal("Purge reported the retained message as absent")
	}
	if _, ok := broker.Retained("t1"); ok {
		t.Fatal("Retained reported a purged topic")
	}
	if got := broker.TopicCount(); got != 0 {
		t.Fatalf("TopicCount() = %d, want 0 after the purge", got)
	}
	if got := broker.RetainedBytes(); got != 0 {
		t.Fatalf("RetainedBytes() = %d, want 0 after the purge", got)
	}
	report := mustDeliver(t, broker, "s1")
	if len(report.Delivered) != 0 || report.Missing != 1 {
		t.Fatalf("Deliver after the purge = %+v, want one missing topic", report)
	}
	if mustPurge(t, broker, "t1") {
		t.Fatal("repeated Purge reported a second removal")
	}
	if err := broker.Unsubscribe("s1", "t1"); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if _, ok := broker.Subscription("s1", "t1"); ok {
		t.Fatal("Subscription reported a removed binding")
	}
	empty := mustDeliver(t, broker, "s1")
	if len(empty.Delivered) != 0 || empty.Missing != 0 {
		t.Fatalf("Deliver without bindings = %+v, want an empty report", empty)
	}
	stats := broker.Stats()
	if stats.Purged != 1 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one purge and four state changes", stats)
	}
}

func TestRetainRejectsInvalidInput(t *testing.T) {
	cfg := testBrokerConfig()
	cfg.MaxTopics = 2
	cfg.MaxPayloadBytes = 4
	broker := newBroker(t, cfg)
	if _, err := broker.Retain("", "aa"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Retain with an empty topic = %v, want ErrInvalidArgument", err)
	}
	if _, err := broker.Retain("t1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Retain with an empty payload = %v, want ErrInvalidArgument", err)
	}
	if _, err := broker.Retain("t1", "12345"); !errors.Is(err, impl.ErrPayloadTooLarge) {
		t.Fatalf("Retain beyond the payload ceiling = %v, want ErrPayloadTooLarge", err)
	}
	mustRetain(t, broker, "t1", "aa")
	mustRetain(t, broker, "t2", "bb")
	if _, err := broker.Retain("t3", "cc"); !errors.Is(err, impl.ErrTopicLimit) {
		t.Fatalf("Retain beyond the topic ceiling = %v, want ErrTopicLimit", err)
	}
	overwrite := mustRetain(t, broker, "t1", "ccc")
	if overwrite.Version != 2 || !overwrite.Replaced || overwrite.ReplacedBytes != 2 {
		t.Fatalf("overwrite at the topic ceiling = %+v, want version 2 replacing two bytes", overwrite)
	}
	stats := broker.Stats()
	if stats.Topics != 2 || stats.Retain != 3 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two topics and four rejections", stats)
	}
}

func TestSubscribeRejectsInvalidInput(t *testing.T) {
	cfg := testBrokerConfig()
	cfg.MaxSubscribers = 2
	broker := newBroker(t, cfg)
	if _, err := broker.Subscribe("", "t1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Subscribe with an empty subscriber = %v, want ErrInvalidArgument", err)
	}
	if _, err := broker.Subscribe("s1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Subscribe with an empty topic = %v, want ErrInvalidArgument", err)
	}
	mustSubscribe(t, broker, "s1", "t1")
	if _, err := broker.Subscribe("s1", "t1"); !errors.Is(err, impl.ErrSubscriptionExists) {
		t.Fatalf("duplicate Subscribe = %v, want ErrSubscriptionExists", err)
	}
	mustSubscribe(t, broker, "s2", "t1")
	if _, err := broker.Subscribe("s3", "t1"); !errors.Is(err, impl.ErrSubscriberLimit) {
		t.Fatalf("Subscribe beyond the subscriber ceiling = %v, want ErrSubscriberLimit", err)
	}
	if err := broker.Unsubscribe("ghost", "t1"); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("Unsubscribe for an unknown subscriber = %v, want ErrSubscriberMissing", err)
	}
	if err := broker.Unsubscribe("s1", "t2"); !errors.Is(err, impl.ErrSubscriptionMissing) {
		t.Fatalf("Unsubscribe for an unknown binding = %v, want ErrSubscriptionMissing", err)
	}
	if got := broker.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() = %d, want 2", got)
	}
	stats := broker.Stats()
	if stats.Rejected != 6 || stats.Subscribers != 2 {
		t.Fatalf("Stats() = %+v, want six rejections and two subscribers", stats)
	}
}

func TestAdvanceRejectsBackwards(t *testing.T) {
	broker := newBroker(t, testBrokerConfig())
	if err := broker.Advance(1); !errors.Is(err, impl.ErrGenerationOrder) {
		t.Fatalf("Advance to the same generation = %v, want ErrGenerationOrder", err)
	}
	if err := broker.Advance(0); !errors.Is(err, impl.ErrGenerationOrder) {
		t.Fatalf("Advance backwards = %v, want ErrGenerationOrder", err)
	}
	mustAdvance(t, broker, 2)
	if got := broker.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := broker.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted advance", got)
	}
	mustRetain(t, broker, "t1", "aa")
	stored, ok := broker.Retained("t1")
	if !ok || stored.Generation != 2 {
		t.Fatalf("Retained(t1) = %+v/%v, want the message stamped at generation 2", stored, ok)
	}
	if err := broker.Advance(1); !errors.Is(err, impl.ErrGenerationOrder) {
		t.Fatalf("Advance after moving forward = %v, want ErrGenerationOrder", err)
	}
}

func TestExpireDropsDueMessagesWithinBudget(t *testing.T) {
	cfg := testBrokerConfig()
	cfg.WindowGenerations = 2
	cfg.ExpireBudget = 2
	broker := newBroker(t, cfg)
	mustRetain(t, broker, "t1", "aa")
	mustRetain(t, broker, "t2", "bb")
	mustRetain(t, broker, "t3", "cc")
	mustAdvance(t, broker, 2)
	early := mustExpire(t, broker)
	if early.Examined != 0 || early.Expired != 0 || early.Retained != 3 || early.BudgetLeft != 2 || early.Generation != 2 {
		t.Fatalf("Expire before the window = %+v, want nothing due", early)
	}
	mustAdvance(t, broker, 3)
	first := mustExpire(t, broker)
	if first.Examined != 2 || first.Expired != 2 || first.Retained != 1 || first.BudgetLeft != 0 || first.Generation != 3 {
		t.Fatalf("first Expire = %+v, want two of three messages dropped", first)
	}
	second := mustExpire(t, broker)
	if second.Examined != 1 || second.Expired != 1 || second.Retained != 0 || second.BudgetLeft != 1 {
		t.Fatalf("second Expire = %+v, want the last message dropped", second)
	}
	revision := broker.Revision()
	empty := mustExpire(t, broker)
	if empty.Examined != 0 || empty.Expired != 0 || empty.Retained != 0 || empty.BudgetLeft != 2 || empty.Generation != 3 {
		t.Fatalf("empty Expire = %+v, want no change", empty)
	}
	if got := broker.Revision(); got != revision {
		t.Fatalf("Revision() = %d, want %d after an empty expire", got, revision)
	}
	stats := broker.Stats()
	if stats.Expired != 3 || stats.Retained != 0 {
		t.Fatalf("Stats() = %+v, want three expired messages", stats)
	}
}

func TestSubscriberCapacityEnforced(t *testing.T) {
	cfg := testBrokerConfig()
	cfg.MaxSubscribers = 2
	broker := newBroker(t, cfg)
	mustSubscribe(t, broker, "s1", "t1")
	mustSubscribe(t, broker, "s2", "t1")
	if _, err := broker.Subscribe("s3", "t1"); !errors.Is(err, impl.ErrSubscriberLimit) {
		t.Fatalf("Subscribe beyond the subscriber ceiling = %v, want ErrSubscriberLimit", err)
	}
	if err := broker.Unsubscribe("s1", "t1"); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	mustSubscribe(t, broker, "s3", "t1")
	if got := broker.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() = %d, want 2", got)
	}
	stats := broker.Stats()
	if stats.Subscribers != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two subscribers and one rejection", stats)
	}
}

func TestSnapshotRoundTripKeepsBroker(t *testing.T) {
	cfg := testBrokerConfig()
	broker := newBroker(t, cfg)
	mustRetain(t, broker, "t1", "aa")
	mustRetain(t, broker, "t2", "bb")
	mustAdvance(t, broker, 2)
	mustSubscribe(t, broker, "s1", "t1")
	mustSubscribe(t, broker, "s1", "t2")
	generation := broker.Generation()
	revision := broker.Revision()
	data, err := broker.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRetainedBroker(impl.BrokerConfig{
		MaxTopics:         1,
		MaxSubscribers:    1,
		MaxPayloadBytes:   2,
		WindowGenerations: 1,
		ExpireBudget:      1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != generation {
		t.Fatalf("Generation() after restore = %d, want %d", got, generation)
	}
	if got := fresh.Revision(); got != revision {
		t.Fatalf("Revision() after restore = %d, want %d", got, revision)
	}
	if got := fresh.TopicCount(); got != 2 {
		t.Fatalf("TopicCount() after restore = %d, want 2", got)
	}
	if got := fresh.RetainedBytes(); got != 4 {
		t.Fatalf("RetainedBytes() after restore = %d, want 4", got)
	}
	stored, ok := fresh.Retained("t1")
	if !ok || stored.Payload != "aa" || stored.Version != 1 || stored.Generation != 1 {
		t.Fatalf("Retained(t1) after restore = %+v/%v, want aa at generation 1", stored, ok)
	}
	info, ok := fresh.Subscriber("s1")
	if !ok || len(info.Topics) != 2 {
		t.Fatalf("Subscriber(s1) after restore = %+v/%v, want two bindings", info, ok)
	}
	report := mustDeliver(t, fresh, "s1")
	if len(report.Delivered) != 2 || report.Missing != 0 {
		t.Fatalf("Deliver after restore = %+v, want two delivered messages", report)
	}
	mustRetain(t, fresh, "t3", "cc")
	mustAdvance(t, fresh, 3)
	mustExpire(t, fresh)
	if got := fresh.TopicCount(); got != 1 {
		t.Fatalf("TopicCount() after the expire = %d, want the newest topic only", got)
	}
	report = mustDeliver(t, fresh, "s1")
	if len(report.Delivered) != 0 || report.Missing != 2 {
		t.Fatalf("Deliver after the expire = %+v, want both bindings missing", report)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	broker := newBroker(t, testBrokerConfig())
	mustRetain(t, broker, "t1", "aa")
	good, err := broker.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-broker-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := broker.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		stored, ok := broker.Retained("t1")
		if !ok || stored.Payload != "aa" {
			t.Fatalf("Retained(t1) after rejected payload %d = %+v/%v, want the live message", i, stored, ok)
		}
		if got := broker.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
		if got := broker.Revision(); got != 1 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 1", i, got)
		}
	}
	next := mustRetain(t, broker, "t2", "bb")
	if next.Version != 1 {
		t.Fatalf("Retain after rejected payloads = %+v, want version 1", next)
	}
}

func TestParallelRetainSeparateTopics(t *testing.T) {
	cfg := testBrokerConfig()
	cfg.MaxTopics = 32
	broker := newBroker(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			topic := fmt.Sprintf("t-%d", index)
			receipt, err := broker.Retain(topic, fmt.Sprintf("m-%d", index))
			if err != nil {
				failures <- fmt.Errorf("Retain(%s): %w", topic, err)
				return
			}
			if receipt.Version != 1 {
				failures <- fmt.Errorf("Retain(%s) version %d, want 1", topic, receipt.Version)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel retain: %v", err)
	}
	if got := broker.TopicCount(); got != workers {
		t.Fatalf("TopicCount() = %d, want %d", got, workers)
	}
	if got := broker.RetainedBytes(); got != workers*3 {
		t.Fatalf("RetainedBytes() = %d, want %d", got, workers*3)
	}
	stats := broker.Stats()
	if stats.Retain != workers || stats.Rejected != 0 || stats.Topics != workers {
		t.Fatalf("Stats() = %+v, want %d retained topics", stats, workers)
	}
	audit, err := broker.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Topics != workers || audit.Indexed != workers {
		t.Fatalf("Audit() = %+v, want %d consistent topics", audit, workers)
	}
}
