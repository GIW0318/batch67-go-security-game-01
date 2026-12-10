package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-config-watch-revision"
)

func testHubConfig() impl.HubConfig {
	return impl.HubConfig{
		MaxSubscribers:  8,
		MaxRevisions:    16,
		InitialRevision: 12,
		SnapshotBudget:  4,
	}
}

func newHub(t *testing.T, cfg impl.HubConfig) *impl.ConfigHub {
	t.Helper()
	hub := impl.NewConfigHub(cfg)
	if hub == nil {
		t.Fatal("NewConfigHub returned nil")
	}
	return hub
}

func mustSubscribe(t *testing.T, hub *impl.ConfigHub, subscriberID string, fromRevision uint64) impl.Subscription {
	t.Helper()
	sub, err := hub.Subscribe(subscriberID, fromRevision)
	if err != nil {
		t.Fatalf("Subscribe(%s, %d): %v", subscriberID, fromRevision, err)
	}
	return sub
}

func mustPublish(t *testing.T, hub *impl.ConfigHub, revision uint64, value string) impl.PublishReport {
	t.Helper()
	report, err := hub.Publish(revision, value)
	if err != nil {
		t.Fatalf("Publish(%d, %q): %v", revision, value, err)
	}
	return report
}

func mustAck(t *testing.T, hub *impl.ConfigHub, subscriberID string, revision uint64) impl.AckReport {
	t.Helper()
	report, err := hub.Ack(subscriberID, revision)
	if err != nil {
		t.Fatalf("Ack(%s, %d): %v", subscriberID, revision, err)
	}
	return report
}

func TestNewHubStartsEmpty(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	if got := hub.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := hub.Head(); got != cfg.InitialRevision {
		t.Fatalf("Head() = %d, want %d", got, cfg.InitialRevision)
	}
	if got := hub.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := hub.SubscriberCount(); got != 0 {
		t.Fatalf("SubscriberCount() = %d, want 0", got)
	}
	if got := hub.RevokedCount(); got != 0 {
		t.Fatalf("RevokedCount() = %d, want 0", got)
	}
	if got := hub.RevisionCount(); got != 0 {
		t.Fatalf("RevisionCount() = %d, want 0", got)
	}
	if got := hub.Subscriptions(); len(got) != 0 {
		t.Fatalf("Subscriptions() = %+v, want no subscriptions", got)
	}
	if got := hub.Revisions(); len(got) != 0 {
		t.Fatalf("Revisions() = %+v, want no revisions", got)
	}
	if _, ok := hub.Subscription("s1"); ok {
		t.Fatal("Subscription reported a subscriber that never subscribed")
	}
	if _, ok := hub.Revision(cfg.InitialRevision); ok {
		t.Fatal("Revision reported the baseline revision as a record")
	}
	if _, ok := hub.Delivered("s1"); ok {
		t.Fatal("Delivered reported an unknown subscriber")
	}
	stats := hub.Stats()
	if stats.Subscribers != 0 || stats.Revisions != 0 || stats.Head != cfg.InitialRevision || stats.Published != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty hub at revision %d", stats, cfg.InitialRevision)
	}
	audit, err := hub.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Subscribers != 0 || audit.Revisions != 0 || audit.Head != cfg.InitialRevision {
		t.Fatalf("Audit() = %+v, want a consistent empty hub", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	wider := cfg
	wider.MaxSubscribers = 16
	wider.MaxRevisions = 32
	wider.SnapshotBudget = 8
	if err := hub.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := hub.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := hub.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	sub := mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	if sub.ID != "s1" || sub.Generation != 1 || sub.Revision != cfg.InitialRevision || sub.Sequence != 1 {
		t.Fatalf("Subscribe = %+v, want the first subscription of s1 at revision 12", sub)
	}
	if got := hub.SubscriberCount(); got != 1 {
		t.Fatalf("SubscriberCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	cases := []struct {
		name string
		cfg  impl.HubConfig
	}{
		{"zero subscribers", impl.HubConfig{MaxSubscribers: 0, MaxRevisions: 8, InitialRevision: 1, SnapshotBudget: 2}},
		{"zero revisions", impl.HubConfig{MaxSubscribers: 4, MaxRevisions: 0, InitialRevision: 1, SnapshotBudget: 2}},
		{"zero initial revision", impl.HubConfig{MaxSubscribers: 4, MaxRevisions: 8, InitialRevision: 0, SnapshotBudget: 2}},
		{"zero snapshot budget", impl.HubConfig{MaxSubscribers: 4, MaxRevisions: 8, InitialRevision: 1, SnapshotBudget: 0}},
	}
	for _, testCase := range cases {
		if err := hub.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	mustSubscribe(t, hub, "s2", cfg.InitialRevision)
	tooFewSubscribers := cfg
	tooFewSubscribers.MaxSubscribers = 1
	if err := hub.Configure(tooFewSubscribers); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the active subscriber count = %v, want ErrInvalidArgument", err)
	}
	mustPublish(t, hub, cfg.InitialRevision+1, "value-13")
	mustPublish(t, hub, cfg.InitialRevision+2, "value-14")
	tooFewRevisions := cfg
	tooFewRevisions.MaxRevisions = 1
	if err := hub.Configure(tooFewRevisions); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the retained revision count = %v, want ErrInvalidArgument", err)
	}
	if got := hub.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := hub.Generation(); got != 5 {
		t.Fatalf("Generation() after rejected configurations = %d, want 5", got)
	}
	if err := hub.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := hub.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6 after one accepted configuration", got)
	}
}

func TestSubscribeAndPublish(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	sub := mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	if sub.Revision != cfg.InitialRevision || sub.Generation != 1 {
		t.Fatalf("Subscribe = %+v, want s1 pinned at revision 12", sub)
	}
	report := mustPublish(t, hub, cfg.InitialRevision+1, "value-13")
	if report.Revision != 13 || report.Previous != 12 || report.Delivered != 1 || report.Subscribers != 1 || report.Generation != 3 {
		t.Fatalf("Publish = %+v, want one delivery at hub generation 3", report)
	}
	if got := hub.Head(); got != 13 {
		t.Fatalf("Head() = %d, want 13", got)
	}
	if got, ok := hub.Delivered("s1"); !ok || got != 1 {
		t.Fatalf("Delivered(s1) = %d/%v, want 1", got, ok)
	}
	pending, err := hub.Pending("s1")
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	if len(pending) != 1 || pending[0].Revision != 13 || pending[0].Value != "value-13" {
		t.Fatalf("Pending(s1) = %+v, want revision 13", pending)
	}
	stored, ok := hub.Revision(13)
	if !ok || stored.Value != "value-13" {
		t.Fatalf("Revision(13) = %+v/%v, want the published value", stored, ok)
	}
	if got := hub.Revisions(); len(got) != 1 || got[0].Revision != 13 {
		t.Fatalf("Revisions() = %+v, want revision 13", got)
	}
	stats := hub.Stats()
	if stats.Subscribers != 1 || stats.Revisions != 1 || stats.Head != 13 || stats.Published != 1 || stats.Delivered != 1 {
		t.Fatalf("Stats() = %+v, want one publication with one delivery", stats)
	}
}

func TestAckMovesPin(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	mustPublish(t, hub, 13, "value-13")
	mustPublish(t, hub, 14, "value-14")
	first := mustAck(t, hub, "s1", 13)
	if first.SubscriberID != "s1" || first.Revision != 13 || first.Previous != 12 {
		t.Fatalf("first Ack = %+v, want 12 to 13", first)
	}
	sub, ok := hub.Subscription("s1")
	if !ok || sub.Revision != 13 {
		t.Fatalf("Subscription(s1) = %+v/%v, want pin 13", sub, ok)
	}
	pending, err := hub.Pending("s1")
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	if len(pending) != 1 || pending[0].Revision != 14 {
		t.Fatalf("Pending(s1) after the ack = %+v, want revision 14", pending)
	}
	second := mustAck(t, hub, "s1", 14)
	if second.Previous != 13 || second.Revision != 14 {
		t.Fatalf("second Ack = %+v, want 13 to 14", second)
	}
	pending, err = hub.Pending("s1")
	if err != nil {
		t.Fatalf("Pending after the second ack: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("Pending(s1) = %+v, want nothing", pending)
	}
	if _, err := hub.Ack("s1", 14); !errors.Is(err, impl.ErrAckStale) {
		t.Fatalf("repeated Ack = %v, want ErrAckStale", err)
	}
	if _, err := hub.Ack("s1", 99); !errors.Is(err, impl.ErrRevisionAhead) {
		t.Fatalf("Ack ahead of the head = %v, want ErrRevisionAhead", err)
	}
	stats := hub.Stats()
	if stats.Acked != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two accepted acks and two rejections", stats)
	}
}

func TestUnsubscribeRevokesSubscription(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	first := mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	mustSubscribe(t, hub, "s2", cfg.InitialRevision)
	mustPublish(t, hub, 13, "value-13")
	if err := hub.Unsubscribe(first); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if got := hub.SubscriberCount(); got != 1 {
		t.Fatalf("SubscriberCount() = %d, want 1", got)
	}
	if got := hub.RevokedCount(); got != 1 {
		t.Fatalf("RevokedCount() = %d, want 1", got)
	}
	if _, ok := hub.Subscription("s1"); ok {
		t.Fatal("Subscription(s1) still reported the revoked subscription")
	}
	subs := hub.Subscriptions()
	if len(subs) != 1 || subs[0].ID != "s2" {
		t.Fatalf("Subscriptions() = %+v, want s2 only", subs)
	}
	if got, ok := hub.Delivered("s1"); !ok || got != 1 {
		t.Fatalf("Delivered(s1) after the revocation = %d/%v, want the last count 1", got, ok)
	}
	if err := hub.Unsubscribe(first); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("repeated Unsubscribe = %v, want ErrSubscriberMissing", err)
	}
	stats := hub.Stats()
	if stats.Revoked != 1 || stats.Subscribers != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one revocation", stats)
	}
}

func TestRenewalAdvancesSubscriptionGeneration(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	first := mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	mustPublish(t, hub, 13, "value-13")
	renewed := mustSubscribe(t, hub, "s1", 13)
	if renewed.ID != "s1" || renewed.Generation <= first.Generation || renewed.Revision != 13 {
		t.Fatalf("renewed Subscribe = %+v, want a new generation pinned at 13", renewed)
	}
	if got := hub.SubscriberCount(); got != 1 {
		t.Fatalf("SubscriberCount() = %d, want 1", got)
	}
	if got, ok := hub.Delivered("s1"); !ok || got != 0 {
		t.Fatalf("Delivered(s1) after the renewal = %d/%v, want a fresh count", got, ok)
	}
	mustPublish(t, hub, 14, "value-14")
	if got, ok := hub.Delivered("s1"); !ok || got != 1 {
		t.Fatalf("Delivered(s1) after the publication = %d/%v, want 1", got, ok)
	}
	pending, err := hub.Pending("s1")
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	if len(pending) != 1 || pending[0].Revision != 14 {
		t.Fatalf("Pending(s1) = %+v, want revision 14 only", pending)
	}
}

func TestSubscribeRejectsInvalidRequests(t *testing.T) {
	cfg := testHubConfig()
	cfg.MaxSubscribers = 2
	hub := newHub(t, cfg)
	if _, err := hub.Subscribe("", cfg.InitialRevision); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Subscribe with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := hub.Subscribe("s1", 99); !errors.Is(err, impl.ErrRevisionAhead) {
		t.Fatalf("Subscribe ahead of the head = %v, want ErrRevisionAhead", err)
	}
	mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	mustSubscribe(t, hub, "s2", cfg.InitialRevision)
	if _, err := hub.Subscribe("s3", cfg.InitialRevision); !errors.Is(err, impl.ErrSubscriberLimit) {
		t.Fatalf("Subscribe beyond the subscriber ceiling = %v, want ErrSubscriberLimit", err)
	}
	if got := hub.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() = %d, want 2", got)
	}
	stats := hub.Stats()
	if stats.Rejected != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", stats.Rejected)
	}
}

func TestPublishAndLookupRejectUnknownTargets(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	if _, err := hub.Publish(13, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Publish with an empty value = %v, want ErrInvalidArgument", err)
	}
	if _, err := hub.Pending("s1"); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("Pending for an unknown subscriber = %v, want ErrSubscriberMissing", err)
	}
	if _, err := hub.Ack("s1", 13); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("Ack for an unknown subscriber = %v, want ErrSubscriberMissing", err)
	}
	if err := hub.Unsubscribe(impl.Subscription{ID: "s1", Generation: 1}); !errors.Is(err, impl.ErrSubscriberMissing) {
		t.Fatalf("Unsubscribe for an unknown subscriber = %v, want ErrSubscriberMissing", err)
	}
	if got := hub.Head(); got != cfg.InitialRevision {
		t.Fatalf("Head() after rejected publications = %d, want %d", got, cfg.InitialRevision)
	}
	stats := hub.Stats()
	if stats.Rejected != 4 || stats.Published != 0 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestSubscriberCapacityQuota(t *testing.T) {
	cfg := testHubConfig()
	cfg.MaxSubscribers = 2
	hub := newHub(t, cfg)
	first := mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	mustSubscribe(t, hub, "s2", cfg.InitialRevision)
	if _, err := hub.Subscribe("s3", cfg.InitialRevision); !errors.Is(err, impl.ErrSubscriberLimit) {
		t.Fatalf("Subscribe at the ceiling = %v, want ErrSubscriberLimit", err)
	}
	if err := hub.Unsubscribe(first); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	third := mustSubscribe(t, hub, "s3", cfg.InitialRevision)
	if third.ID != "s3" || third.Generation != 3 {
		t.Fatalf("Subscribe after the revocation = %+v, want s3 at subscription generation 3", third)
	}
	if got := hub.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() = %d, want 2", got)
	}
	if got := hub.RevokedCount(); got != 1 {
		t.Fatalf("RevokedCount() = %d, want 1", got)
	}
}

func TestCaptureStaysWithinBudget(t *testing.T) {
	cfg := testHubConfig()
	cfg.MaxRevisions = 4
	cfg.SnapshotBudget = 2
	hub := newHub(t, cfg)
	mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	for revision := uint64(13); revision <= 16; revision++ {
		mustPublish(t, hub, revision, fmt.Sprintf("value-%d", revision))
		mustAck(t, hub, "s1", revision)
	}
	if _, err := hub.Publish(17, "value-17"); !errors.Is(err, impl.ErrRevisionLimit) {
		t.Fatalf("Publish at the revision ceiling = %v, want ErrRevisionLimit", err)
	}
	first, err := hub.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.BudgetLeft != 0 || first.Records != 2 || first.Head != 16 {
		t.Fatalf("first Capture = %+v, want two records dropped", first)
	}
	mustPublish(t, hub, 17, "value-17")
	second, err := hub.Capture()
	if err != nil {
		t.Fatalf("second Capture: %v", err)
	}
	if second.Dropped != 2 || second.Records != 1 || second.Generation <= first.Generation {
		t.Fatalf("second Capture = %+v, want the next two records dropped", second)
	}
	empty, err := hub.Capture()
	if err != nil {
		t.Fatalf("empty Capture: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.BudgetLeft != cfg.SnapshotBudget || empty.Generation != second.Generation {
		t.Fatalf("empty Capture = %+v, want no change", empty)
	}
	if got := hub.RevisionCount(); got != 1 {
		t.Fatalf("RevisionCount() after the captures = %d, want 1", got)
	}
}

func TestAuditReconcilesSubscriptionsAndRevisions(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	second := mustSubscribe(t, hub, "s2", cfg.InitialRevision)
	mustPublish(t, hub, 13, "value-13")
	mustAck(t, hub, "s1", 13)
	audit, err := hub.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Subscribers != 2 || audit.Revisions != 1 || audit.Pending != 1 || audit.Head != 13 {
		t.Fatalf("Audit() = %+v, want two subscriptions with one pending revision", audit)
	}
	if err := hub.Unsubscribe(second); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	audit, err = hub.Audit()
	if err != nil {
		t.Fatalf("Audit after Unsubscribe: %v", err)
	}
	if !audit.Consistent || audit.Subscribers != 1 || audit.Pending != 0 {
		t.Fatalf("Audit() after Unsubscribe = %+v, want no pending revision", audit)
	}
	capture, err := hub.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if capture.Dropped != 1 || capture.Records != 0 {
		t.Fatalf("Capture = %+v, want the acknowledged revision dropped", capture)
	}
	audit, err = hub.Audit()
	if err != nil {
		t.Fatalf("Audit after Capture: %v", err)
	}
	if !audit.Consistent || audit.Revisions != 0 || audit.Head != 13 {
		t.Fatalf("Audit() after Capture = %+v, want a consistent hub at head 13", audit)
	}
}

func TestSnapshotRoundTripKeepsSubscriptions(t *testing.T) {
	cfg := testHubConfig()
	cfg.MaxSubscribers = 4
	hub := newHub(t, cfg)
	mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	mustPublish(t, hub, 13, "value-13")
	generation := hub.Generation()
	data, err := hub.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewConfigHub(impl.HubConfig{
		MaxSubscribers:  1,
		MaxRevisions:    1,
		InitialRevision: 5,
		SnapshotBudget:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Head(); got != 13 {
		t.Fatalf("Head() after restore = %d, want 13", got)
	}
	if got := fresh.Generation(); got != generation {
		t.Fatalf("Generation() after restore = %d, want %d", got, generation)
	}
	if got := fresh.SubscriberCount(); got != 1 {
		t.Fatalf("SubscriberCount() after restore = %d, want 1", got)
	}
	sub, ok := fresh.Subscription("s1")
	if !ok || sub.Generation != 1 || sub.Revision != cfg.InitialRevision {
		t.Fatalf("Subscription(s1) after restore = %+v/%v, want the original pin", sub, ok)
	}
	if got, ok := fresh.Delivered("s1"); !ok || got != 1 {
		t.Fatalf("Delivered(s1) after restore = %d/%v, want 1", got, ok)
	}
	if got := fresh.Revisions(); len(got) != 1 || got[0].Revision != 13 {
		t.Fatalf("Revisions() after restore = %+v, want revision 13", got)
	}
	report := mustPublish(t, fresh, 14, "value-14")
	if report.Delivered != 1 {
		t.Fatalf("Publish after restore = %+v, want one delivery", report)
	}
	if got, ok := fresh.Delivered("s1"); !ok || got != 2 {
		t.Fatalf("Delivered(s1) after the publication = %d/%v, want 2", got, ok)
	}
	pending, err := fresh.Pending("s1")
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	if len(pending) != 1 || pending[0].Revision != 14 {
		t.Fatalf("Pending(s1) after restore = %+v, want revision 14", pending)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testHubConfig()
	hub := newHub(t, cfg)
	mustSubscribe(t, hub, "s1", cfg.InitialRevision)
	mustPublish(t, hub, 13, "value-13")
	good, err := hub.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-hub-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := hub.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := hub.Head(); got != 13 {
			t.Fatalf("Head() after rejected payload %d = %d, want 13", i, got)
		}
		if got := hub.SubscriberCount(); got != 1 {
			t.Fatalf("SubscriberCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := hub.RevisionCount(); got != 1 {
			t.Fatalf("RevisionCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := hub.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	mustPublish(t, hub, 14, "value-14")
	if got := hub.Head(); got != 14 {
		t.Fatalf("Head() after the rejected payloads = %d, want 14", got)
	}
}

func TestParallelSubscriptionsSeparateSubscribers(t *testing.T) {
	cfg := testHubConfig()
	cfg.MaxSubscribers = 16
	hub := newHub(t, cfg)
	const subscribers = 6
	var wg sync.WaitGroup
	failures := make(chan error, subscribers)
	for i := 0; i < subscribers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			subscriberID := fmt.Sprintf("s%d", index)
			if _, err := hub.Subscribe(subscriberID, cfg.InitialRevision); err != nil {
				failures <- fmt.Errorf("Subscribe(%s): %w", subscriberID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel subscribe: %v", err)
	}
	if got := hub.SubscriberCount(); got != subscribers {
		t.Fatalf("SubscriberCount() = %d, want %d", got, subscribers)
	}
	if got := len(hub.Subscriptions()); got != subscribers {
		t.Fatalf("len(Subscriptions()) = %d, want %d", got, subscribers)
	}
	if got := hub.Generation(); got != 1+subscribers {
		t.Fatalf("Generation() = %d, want %d after %d subscriptions", got, 1+subscribers, subscribers)
	}
	report := mustPublish(t, hub, 13, "value-13")
	if report.Delivered != subscribers || report.Subscribers != subscribers {
		t.Fatalf("Publish = %+v, want one delivery to each of the six subscribers", report)
	}
	for i := 0; i < subscribers; i++ {
		subscriberID := fmt.Sprintf("s%d", i)
		if got, ok := hub.Delivered(subscriberID); !ok || got != 1 {
			t.Fatalf("Delivered(%s) = %d/%v, want 1", subscriberID, got, ok)
		}
	}
	stats := hub.Stats()
	if stats.Subscribers != subscribers || stats.Published != 1 || stats.Delivered != int64(subscribers) {
		t.Fatalf("Stats() = %+v, want six subscribers with one delivery each", stats)
	}
}
