package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-dead-letter-handoff"
)

func testHandoffConfig() impl.HandoffConfig {
	return impl.HandoffConfig{
		MaxQueue:       16,
		MaxDead:        8,
		LeaseTicks:     3,
		RetentionTicks: 4,
		ExpireBudget:   4,
		HandoffAfter:   3,
	}
}

func newHandoff(t *testing.T, cfg impl.HandoffConfig) *impl.DeadLetterHandoff {
	t.Helper()
	handoff := impl.NewDeadLetterHandoff(cfg)
	if handoff == nil {
		t.Fatal("NewDeadLetterHandoff returned nil")
	}
	return handoff
}

func mustPublish(t *testing.T, handoff *impl.DeadLetterHandoff, messageID string) impl.QueueMessage {
	t.Helper()
	message, err := handoff.Publish(messageID)
	if err != nil {
		t.Fatalf("Publish(%s): %v", messageID, err)
	}
	return message
}

func mustConsume(t *testing.T, handoff *impl.DeadLetterHandoff, messageID string) impl.LeaseReceipt {
	t.Helper()
	receipt, err := handoff.Consume(messageID)
	if err != nil {
		t.Fatalf("Consume(%s): %v", messageID, err)
	}
	return receipt
}

func mustFail(t *testing.T, handoff *impl.DeadLetterHandoff, messageID string) impl.FailReceipt {
	t.Helper()
	receipt, err := handoff.Fail(messageID)
	if err != nil {
		t.Fatalf("Fail(%s): %v", messageID, err)
	}
	return receipt
}

func mustHandoffMessage(t *testing.T, handoff *impl.DeadLetterHandoff, messageID string) impl.HandoffReceipt {
	t.Helper()
	receipt, err := handoff.Handoff(messageID)
	if err != nil {
		t.Fatalf("Handoff(%s): %v", messageID, err)
	}
	return receipt
}

func mustTickClock(t *testing.T, handoff *impl.DeadLetterHandoff, tick uint64) {
	t.Helper()
	if err := handoff.Tick(tick); err != nil {
		t.Fatalf("Tick(%d): %v", tick, err)
	}
}

func mustExpireDead(t *testing.T, handoff *impl.DeadLetterHandoff) impl.ExpireReport {
	t.Helper()
	report, err := handoff.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	return report
}

func TestNewHandoffStartsEmpty(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	if got := handoff.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := handoff.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := handoff.CurrentTick(); got != 0 {
		t.Fatalf("CurrentTick() = %d, want 0", got)
	}
	if got := handoff.QueuedCount(); got != 0 {
		t.Fatalf("QueuedCount() = %d, want 0", got)
	}
	if got := handoff.VisibleCount(); got != 0 {
		t.Fatalf("VisibleCount() = %d, want 0", got)
	}
	if got := handoff.LeasedCount(); got != 0 {
		t.Fatalf("LeasedCount() = %d, want 0", got)
	}
	if got := handoff.DeadCount(); got != 0 {
		t.Fatalf("DeadCount() = %d, want 0", got)
	}
	if got := handoff.QueueView(); len(got) != 0 {
		t.Fatalf("QueueView() = %+v, want no message", got)
	}
	if got := handoff.LeasedView(); len(got) != 0 {
		t.Fatalf("LeasedView() = %+v, want no message", got)
	}
	if got := handoff.DeadView(); len(got) != 0 {
		t.Fatalf("DeadView() = %+v, want no dead letter", got)
	}
	if _, ok := handoff.Message("m1"); ok {
		t.Fatal("Message(m1) reported a message that was never published")
	}
	if _, ok := handoff.DeadLetter("m1"); ok {
		t.Fatal("DeadLetter(m1) reported a message that never left the queue")
	}
	report := handoff.Reconcile()
	wantReport := impl.HandoffReconcile{Consistent: true, Generation: 1}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	if got := handoff.Stats(); got != (impl.HandoffStats{Generation: 1}) {
		t.Fatalf("Stats() = %+v, want an empty handoff at generation 1", got)
	}
	message := mustPublish(t, handoff, "m1")
	want := impl.QueueMessage{MessageID: "m1", State: impl.MessageVisible}
	if message != want {
		t.Fatalf("Publish(m1) = %+v, want a visible message", message)
	}
	if got := handoff.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := handoff.QueuedCount(); got != 1 {
		t.Fatalf("QueuedCount() = %d, want 1", got)
	}
	if got := handoff.VisibleCount(); got != 1 {
		t.Fatalf("VisibleCount() = %d, want 1", got)
	}
	if stored, ok := handoff.Message("m1"); !ok || stored != want {
		t.Fatalf("Message(m1) = %+v/%v, want the published message", stored, ok)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	wider := impl.HandoffConfig{
		MaxQueue:       32,
		MaxDead:        16,
		LeaseTicks:     4,
		RetentionTicks: 8,
		ExpireBudget:   8,
		HandoffAfter:   4,
	}
	if err := handoff.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := handoff.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := handoff.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	broken := wider
	broken.ExpireBudget = 0
	if err := handoff.Configure(broken); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a zero budget = %v, want ErrInvalidArgument", err)
	}
	if got := handoff.Config(); got != wider {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, wider)
	}
	if got := handoff.Generation(); got != 2 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 2", got)
	}
	widest := wider
	widest.MaxQueue = 48
	widest.MaxDead = 24
	if err := handoff.Configure(widest); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := handoff.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	cases := []struct {
		name string
		cfg  impl.HandoffConfig
	}{
		{"zero queue", impl.HandoffConfig{MaxQueue: 0, MaxDead: 8, LeaseTicks: 3, RetentionTicks: 4, ExpireBudget: 4, HandoffAfter: 3}},
		{"negative queue", impl.HandoffConfig{MaxQueue: -1, MaxDead: 8, LeaseTicks: 3, RetentionTicks: 4, ExpireBudget: 4, HandoffAfter: 3}},
		{"zero dead", impl.HandoffConfig{MaxQueue: 16, MaxDead: 0, LeaseTicks: 3, RetentionTicks: 4, ExpireBudget: 4, HandoffAfter: 3}},
		{"zero lease", impl.HandoffConfig{MaxQueue: 16, MaxDead: 8, LeaseTicks: 0, RetentionTicks: 4, ExpireBudget: 4, HandoffAfter: 3}},
		{"zero retention", impl.HandoffConfig{MaxQueue: 16, MaxDead: 8, LeaseTicks: 3, RetentionTicks: 0, ExpireBudget: 4, HandoffAfter: 3}},
		{"zero budget", impl.HandoffConfig{MaxQueue: 16, MaxDead: 8, LeaseTicks: 3, RetentionTicks: 4, ExpireBudget: 0, HandoffAfter: 3}},
		{"zero handoff threshold", impl.HandoffConfig{MaxQueue: 16, MaxDead: 8, LeaseTicks: 3, RetentionTicks: 4, ExpireBudget: 4, HandoffAfter: 0}},
	}
	for _, testCase := range cases {
		if err := handoff.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := handoff.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := handoff.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	grown := cfg
	grown.MaxQueue = 32
	if err := handoff.Configure(grown); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := handoff.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestPublishConsumeAndFail(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	mustPublish(t, handoff, "m1")
	mustPublish(t, handoff, "m2")
	if got := mustConsume(t, handoff, "m1"); got != (impl.LeaseReceipt{MessageID: "m1", Deadline: 3, Attempts: 0, Generation: 4}) {
		t.Fatalf("Consume(m1) = %+v, want a lease until tick 3 at generation 4", got)
	}
	if stored, ok := handoff.Message("m1"); !ok || stored != (impl.QueueMessage{MessageID: "m1", State: impl.MessageLeased, Deadline: 3}) {
		t.Fatalf("Message(m1) = %+v/%v, want a leased message", stored, ok)
	}
	for i := 1; i <= 3; i++ {
		if got := mustFail(t, handoff, "m1"); got != (impl.FailReceipt{MessageID: "m1", Attempts: i, Generation: uint64(4 + i)}) {
			t.Fatalf("Fail(m1) attempt %d = %+v, want attempt %d", i, got, i)
		}
	}
	if stored, ok := handoff.Message("m1"); !ok || stored.Attempts != 3 || stored.State != impl.MessageLeased {
		t.Fatalf("Message(m1) = %+v/%v, want three attempts on a leased message", stored, ok)
	}
	if got := handoff.QueuedCount(); got != 2 {
		t.Fatalf("QueuedCount() = %d, want 2", got)
	}
	if got := handoff.VisibleCount(); got != 1 {
		t.Fatalf("VisibleCount() = %d, want 1", got)
	}
	if got := handoff.LeasedCount(); got != 1 {
		t.Fatalf("LeasedCount() = %d, want 1", got)
	}
	if got := handoff.QueueView(); len(got) != 1 || got[0].MessageID != "m2" {
		t.Fatalf("QueueView() = %+v, want m2", got)
	}
	if got := handoff.LeasedView(); len(got) != 1 || got[0].MessageID != "m1" {
		t.Fatalf("LeasedView() = %+v, want m1", got)
	}
	stats := handoff.Stats()
	if stats.Queue != 2 || stats.Published != 2 || stats.Consumed != 1 || stats.Failures != 3 || stats.Rejected != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want two published, one consumed and three failures", stats)
	}
}

func TestRedeliverReturnsMessageToQueue(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	mustPublish(t, handoff, "m1")
	mustTickClock(t, handoff, 2)
	if err := handoff.Tick(2); !errors.Is(err, impl.ErrTickOrder) {
		t.Fatalf("Tick(2) again = %v, want ErrTickOrder", err)
	}
	if err := handoff.Tick(1); !errors.Is(err, impl.ErrTickOrder) {
		t.Fatalf("Tick(1) = %v, want ErrTickOrder", err)
	}
	if got := handoff.CurrentTick(); got != 2 {
		t.Fatalf("CurrentTick() = %d, want 2", got)
	}
	if got := mustConsume(t, handoff, "m1"); got != (impl.LeaseReceipt{MessageID: "m1", Deadline: 5, Attempts: 0, Generation: 4}) {
		t.Fatalf("Consume(m1) = %+v, want a lease until tick 5", got)
	}
	mustFail(t, handoff, "m1")
	if err := handoff.Redeliver("m1"); err != nil {
		t.Fatalf("Redeliver(m1): %v", err)
	}
	if stored, ok := handoff.Message("m1"); !ok || stored != (impl.QueueMessage{MessageID: "m1", State: impl.MessageVisible, Attempts: 1}) {
		t.Fatalf("Message(m1) after the release = %+v/%v, want a visible message with one attempt", stored, ok)
	}
	if got := mustConsume(t, handoff, "m1"); got != (impl.LeaseReceipt{MessageID: "m1", Deadline: 5, Attempts: 1, Generation: 7}) {
		t.Fatalf("Consume(m1) after the release = %+v, want the attempt count kept", got)
	}
	stats := handoff.Stats()
	if stats.Requeued != 1 || stats.Consumed != 2 || stats.Failures != 1 || stats.Rejected != 2 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want one release and two rejections", stats)
	}
}

func TestHandoffTransfersToDeadTable(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	mustPublish(t, handoff, "m1")
	mustConsume(t, handoff, "m1")
	for i := 0; i < 3; i++ {
		mustFail(t, handoff, "m1")
	}
	receipt := mustHandoffMessage(t, handoff, "m1")
	if receipt != (impl.HandoffReceipt{MessageID: "m1", Attempts: 3, DeadCount: 1, Tick: 0, Generation: 7}) {
		t.Fatalf("Handoff(m1) = %+v, want one dead letter at generation 7", receipt)
	}
	if got := handoff.QueuedCount(); got != 0 {
		t.Fatalf("QueuedCount() = %d, want 0", got)
	}
	if got := handoff.DeadCount(); got != 1 {
		t.Fatalf("DeadCount() = %d, want 1", got)
	}
	if _, ok := handoff.Message("m1"); ok {
		t.Fatal("Message(m1) still reported the transferred message")
	}
	dead, ok := handoff.DeadLetter("m1")
	if !ok || dead != (impl.DeadLetter{MessageID: "m1", Attempts: 3, HandedOffTick: 0, ExpireAt: 4}) {
		t.Fatalf("DeadLetter(m1) = %+v/%v, want a dead letter retained until tick 4", dead, ok)
	}
	view := handoff.DeadView()
	if len(view) != 1 || view[0] != dead {
		t.Fatalf("DeadView() = %+v, want the transferred message", view)
	}
	report := handoff.Reconcile()
	wantReport := impl.HandoffReconcile{Dead: 1, Published: 1, HandedOff: 1, Consistent: true, Generation: 7}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	stats := handoff.Stats()
	if stats.HandedOff != 1 || stats.Dead != 1 || stats.Queue != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want one transferred message", stats)
	}
}

func TestBeginCommitHandoff(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	mustPublish(t, handoff, "m1")
	mustConsume(t, handoff, "m1")
	for i := 0; i < 3; i++ {
		mustFail(t, handoff, "m1")
	}
	token, err := handoff.BeginHandoff("m1")
	if err != nil {
		t.Fatalf("BeginHandoff: %v", err)
	}
	if token.ID == "" || token.MessageID != "m1" || token.Attempts != 3 || token.Deadline != 3 || token.Generation != 6 {
		t.Fatalf("BeginHandoff = %+v, want a preparation over three attempts at generation 6", token)
	}
	if got := handoff.Generation(); got != 6 {
		t.Fatalf("Generation() after the preparation = %d, want 6", got)
	}
	if _, err := handoff.BeginHandoff("m1"); !errors.Is(err, impl.ErrHandoffOpen) {
		t.Fatalf("second BeginHandoff = %v, want ErrHandoffOpen", err)
	}
	receipt, err := handoff.CommitHandoff(token)
	if err != nil {
		t.Fatalf("CommitHandoff: %v", err)
	}
	if receipt != (impl.HandoffReceipt{MessageID: "m1", Attempts: 3, DeadCount: 1, Tick: 0, Generation: 7}) {
		t.Fatalf("CommitHandoff() = %+v, want one dead letter at generation 7", receipt)
	}
	if _, err := handoff.CommitHandoff(token); !errors.Is(err, impl.ErrHandoffMissing) {
		t.Fatalf("second CommitHandoff = %v, want ErrHandoffMissing", err)
	}
	mustPublish(t, handoff, "m2")
	mustConsume(t, handoff, "m2")
	for i := 0; i < 3; i++ {
		mustFail(t, handoff, "m2")
	}
	second, err := handoff.BeginHandoff("m2")
	if err != nil {
		t.Fatalf("BeginHandoff: %v", err)
	}
	if err := handoff.AbortHandoff(second); err != nil {
		t.Fatalf("AbortHandoff: %v", err)
	}
	if _, err := handoff.CommitHandoff(second); !errors.Is(err, impl.ErrHandoffMissing) {
		t.Fatalf("CommitHandoff after the abort = %v, want ErrHandoffMissing", err)
	}
	if err := handoff.AbortHandoff(second); !errors.Is(err, impl.ErrHandoffMissing) {
		t.Fatalf("second AbortHandoff = %v, want ErrHandoffMissing", err)
	}
	if got := handoff.DeadCount(); got != 1 {
		t.Fatalf("DeadCount() = %d, want 1", got)
	}
	if got := handoff.Generation(); got != 12 {
		t.Fatalf("Generation() = %d, want 12", got)
	}
	stats := handoff.Stats()
	if stats.HandedOff != 1 || stats.Rejected != 4 || stats.Generation != 12 {
		t.Fatalf("Stats() = %+v, want one transfer and four rejections", stats)
	}
}

func TestHandoffRejectsWrongState(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	mustPublish(t, handoff, "m1")
	mustConsume(t, handoff, "m1")
	mustFail(t, handoff, "m1")
	if _, err := handoff.Handoff("m1"); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("Handoff after one failure = %v, want ErrNotReady", err)
	}
	mustPublish(t, handoff, "m2")
	if _, err := handoff.Handoff("m2"); !errors.Is(err, impl.ErrNotLeased) {
		t.Fatalf("Handoff of a visible message = %v, want ErrNotLeased", err)
	}
	if _, err := handoff.Handoff("m9"); !errors.Is(err, impl.ErrMessageMissing) {
		t.Fatalf("Handoff of an unknown message = %v, want ErrMessageMissing", err)
	}
	if _, err := handoff.BeginHandoff("m9"); !errors.Is(err, impl.ErrMessageMissing) {
		t.Fatalf("BeginHandoff of an unknown message = %v, want ErrMessageMissing", err)
	}
	if _, err := handoff.CommitHandoff(impl.HandoffToken{ID: "handoff-9", MessageID: "m1"}); !errors.Is(err, impl.ErrHandoffMissing) {
		t.Fatalf("CommitHandoff with an unknown token = %v, want ErrHandoffMissing", err)
	}
	if got := handoff.DeadCount(); got != 0 {
		t.Fatalf("DeadCount() = %d, want 0", got)
	}
	if got := handoff.QueuedCount(); got != 2 {
		t.Fatalf("QueuedCount() = %d, want 2", got)
	}
	stats := handoff.Stats()
	if stats.HandedOff != 0 || stats.Rejected != 5 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestExpireLeaseRejectsCurrentLease(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	mustPublish(t, handoff, "m1")
	mustConsume(t, handoff, "m1")
	if err := handoff.ExpireLease("m1"); !errors.Is(err, impl.ErrLeaseCurrent) {
		t.Fatalf("ExpireLease before the deadline = %v, want ErrLeaseCurrent", err)
	}
	mustTickClock(t, handoff, 3)
	if err := handoff.ExpireLease("m1"); err != nil {
		t.Fatalf("ExpireLease at the deadline: %v", err)
	}
	if stored, ok := handoff.Message("m1"); !ok || stored != (impl.QueueMessage{MessageID: "m1", State: impl.MessageVisible}) {
		t.Fatalf("Message(m1) after the expiry = %+v/%v, want a visible message", stored, ok)
	}
	if err := handoff.ExpireLease("m1"); !errors.Is(err, impl.ErrNotLeased) {
		t.Fatalf("ExpireLease of a visible message = %v, want ErrNotLeased", err)
	}
	if err := handoff.ExpireLease("m9"); !errors.Is(err, impl.ErrMessageMissing) {
		t.Fatalf("ExpireLease of an unknown message = %v, want ErrMessageMissing", err)
	}
	if err := handoff.ExpireLease(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ExpireLease with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	stats := handoff.Stats()
	if stats.Rejected != 4 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestLookupsAndViews(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	if _, ok := handoff.Message("m1"); ok {
		t.Fatal("Message(m1) reported a message that was never published")
	}
	if _, ok := handoff.DeadLetter("m1"); ok {
		t.Fatal("DeadLetter(m1) reported a message that never left the queue")
	}
	mustPublish(t, handoff, "m2")
	mustPublish(t, handoff, "m1")
	view := handoff.QueueView()
	if len(view) != 2 || view[0].MessageID != "m1" || view[1].MessageID != "m2" {
		t.Fatalf("QueueView() = %+v, want m1 and m2 in order", view)
	}
	mustConsume(t, handoff, "m1")
	if got := handoff.VisibleCount(); got != 1 {
		t.Fatalf("VisibleCount() = %d, want 1", got)
	}
	if got := handoff.LeasedCount(); got != 1 {
		t.Fatalf("LeasedCount() = %d, want 1", got)
	}
	leased := handoff.LeasedView()
	if len(leased) != 1 || leased[0].MessageID != "m1" || leased[0].Deadline != 3 {
		t.Fatalf("LeasedView() = %+v, want the leased m1 until tick 3", leased)
	}
	queue := handoff.QueueView()
	if len(queue) != 1 || queue[0].MessageID != "m2" {
		t.Fatalf("QueueView() = %+v, want m2", queue)
	}
	report := handoff.Reconcile()
	wantReport := impl.HandoffReconcile{Queue: 2, Visible: 1, Leased: 1, Published: 2, Consistent: true, Generation: 4}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
}

func TestQueueAndDeadLimits(t *testing.T) {
	cfg := testHandoffConfig()
	cfg.MaxQueue = 2
	cfg.MaxDead = 1
	handoff := newHandoff(t, cfg)
	mustPublish(t, handoff, "m1")
	mustPublish(t, handoff, "m2")
	if _, err := handoff.Publish("m3"); !errors.Is(err, impl.ErrQueueLimit) {
		t.Fatalf("Publish beyond the queue ceiling = %v, want ErrQueueLimit", err)
	}
	mustConsume(t, handoff, "m1")
	for i := 0; i < 3; i++ {
		mustFail(t, handoff, "m1")
	}
	mustHandoffMessage(t, handoff, "m1")
	mustConsume(t, handoff, "m2")
	for i := 0; i < 3; i++ {
		mustFail(t, handoff, "m2")
	}
	if _, err := handoff.Handoff("m2"); !errors.Is(err, impl.ErrDeadLimit) {
		t.Fatalf("Handoff beyond the dead ceiling = %v, want ErrDeadLimit", err)
	}
	if got := handoff.DeadCount(); got != 1 {
		t.Fatalf("DeadCount() = %d, want 1", got)
	}
	if got := handoff.QueuedCount(); got != 1 {
		t.Fatalf("QueuedCount() = %d, want the leased m2", got)
	}
	stats := handoff.Stats()
	if stats.Rejected != 2 || stats.HandedOff != 1 || stats.Dead != 1 {
		t.Fatalf("Stats() = %+v, want one transfer and two rejections", stats)
	}
}

func TestExpireBudgetIsEnforced(t *testing.T) {
	cfg := testHandoffConfig()
	cfg.ExpireBudget = 2
	handoff := newHandoff(t, cfg)
	for i := 1; i <= 4; i++ {
		messageID := fmt.Sprintf("m%d", i)
		mustPublish(t, handoff, messageID)
		mustConsume(t, handoff, messageID)
		for j := 0; j < 3; j++ {
			mustFail(t, handoff, messageID)
		}
		mustHandoffMessage(t, handoff, messageID)
	}
	if got := handoff.DeadCount(); got != 4 {
		t.Fatalf("DeadCount() = %d, want 4", got)
	}
	mustTickClock(t, handoff, 4)
	first := mustExpireDead(t, handoff)
	if first != (impl.ExpireReport{DeadBefore: 4, DeadAfter: 2, Expired: 2, BudgetLeft: 0, Tick: 4, Generation: 27}) {
		t.Fatalf("first Expire() = %+v, want two dead letters expired", first)
	}
	second := mustExpireDead(t, handoff)
	if second != (impl.ExpireReport{DeadBefore: 2, DeadAfter: 0, Expired: 2, BudgetLeft: 0, Tick: 4, Generation: 28}) {
		t.Fatalf("second Expire() = %+v, want the last two dead letters expired", second)
	}
	third := mustExpireDead(t, handoff)
	if third != (impl.ExpireReport{DeadAfter: 0, BudgetLeft: 2, Tick: 4, Generation: 28}) {
		t.Fatalf("third Expire() = %+v, want no change", third)
	}
	report := handoff.Reconcile()
	wantReport := impl.HandoffReconcile{Published: 4, HandedOff: 4, Retired: 4, Consistent: true, Generation: 28}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	stats := handoff.Stats()
	if stats.Retired != 4 || stats.HandedOff != 4 || stats.Dead != 0 || stats.Generation != 28 {
		t.Fatalf("Stats() = %+v, want four retired dead letters", stats)
	}
}

func TestSnapshotRoundTripKeepsHandoff(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	mustPublish(t, handoff, "m1")
	mustPublish(t, handoff, "m2")
	mustConsume(t, handoff, "m1")
	for i := 0; i < 3; i++ {
		mustFail(t, handoff, "m1")
	}
	mustHandoffMessage(t, handoff, "m1")
	mustPublish(t, handoff, "m3")
	mustTickClock(t, handoff, 2)
	mustConsume(t, handoff, "m2")
	if got := handoff.Generation(); got != 11 {
		t.Fatalf("Generation() = %d, want 11", got)
	}
	data, err := handoff.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewDeadLetterHandoff(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 11 {
		t.Fatalf("Generation() after restore = %d, want 11", got)
	}
	if got := fresh.CurrentTick(); got != 2 {
		t.Fatalf("CurrentTick() after restore = %d, want 2", got)
	}
	if got := fresh.QueuedCount(); got != 2 {
		t.Fatalf("QueuedCount() after restore = %d, want 2", got)
	}
	if got := fresh.VisibleCount(); got != 1 {
		t.Fatalf("VisibleCount() after restore = %d, want 1", got)
	}
	if got := fresh.LeasedCount(); got != 1 {
		t.Fatalf("LeasedCount() after restore = %d, want 1", got)
	}
	if got := fresh.DeadCount(); got != 1 {
		t.Fatalf("DeadCount() after restore = %d, want 1", got)
	}
	if stored, ok := fresh.Message("m2"); !ok || stored.Deadline != 5 || stored.State != impl.MessageLeased {
		t.Fatalf("Message(m2) after restore = %+v/%v, want a lease until tick 5", stored, ok)
	}
	if dead, ok := fresh.DeadLetter("m1"); !ok || dead != (impl.DeadLetter{MessageID: "m1", Attempts: 3, HandedOffTick: 0, ExpireAt: 4}) {
		t.Fatalf("DeadLetter(m1) after restore = %+v/%v, want the retained transfer", dead, ok)
	}
	for i := 0; i < 3; i++ {
		mustFail(t, fresh, "m2")
	}
	if got := mustHandoffMessage(t, fresh, "m2"); got != (impl.HandoffReceipt{MessageID: "m2", Attempts: 3, DeadCount: 2, Tick: 2, Generation: 15}) {
		t.Fatalf("Handoff(m2) after restore = %+v, want a second dead letter at generation 15", got)
	}
	if dead, ok := fresh.DeadLetter("m2"); !ok || dead.ExpireAt != 6 {
		t.Fatalf("DeadLetter(m2) = %+v/%v, want retention until tick 6", dead, ok)
	}
	mustTickClock(t, fresh, 6)
	report := mustExpireDead(t, fresh)
	if report != (impl.ExpireReport{DeadBefore: 2, DeadAfter: 0, Expired: 2, BudgetLeft: 2, Tick: 6, Generation: 17}) {
		t.Fatalf("Expire() after restore = %+v, want both dead letters expired", report)
	}
	stats := fresh.Stats()
	if stats.Published != 3 || stats.Consumed != 2 || stats.Failures != 6 || stats.HandedOff != 2 || stats.Retired != 2 || stats.Generation != 17 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters continued", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testHandoffConfig()
	handoff := newHandoff(t, cfg)
	mustPublish(t, handoff, "m1")
	mustConsume(t, handoff, "m1")
	for i := 0; i < 3; i++ {
		mustFail(t, handoff, "m1")
	}
	good, err := handoff.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-dead-letter-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := handoff.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := handoff.QueuedCount(); got != 1 {
			t.Fatalf("QueuedCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := handoff.LeasedCount(); got != 1 {
			t.Fatalf("LeasedCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := handoff.DeadCount(); got != 0 {
			t.Fatalf("DeadCount() after rejected payload %d = %d, want 0", i, got)
		}
		if got := handoff.Generation(); got != 6 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 6", i, got)
		}
	}
	if got := mustFail(t, handoff, "m1"); got != (impl.FailReceipt{MessageID: "m1", Attempts: 4, Generation: 7}) {
		t.Fatalf("Fail after rejected payloads = %+v, want attempt 4 at generation 7", got)
	}
	stats := handoff.Stats()
	if stats.Rejected != 4 || stats.Failures != 4 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want four failures and four rejections", stats)
	}
}

func TestParallelDistinctPublishes(t *testing.T) {
	cfg := testHandoffConfig()
	cfg.MaxQueue = 32
	handoff := newHandoff(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			messageID := fmt.Sprintf("m%d", worker)
			if _, err := handoff.Publish(messageID); err != nil {
				failures <- fmt.Errorf("Publish(%s): %w", messageID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel publish: %v", err)
	}
	if got := handoff.QueuedCount(); got != workers {
		t.Fatalf("QueuedCount() = %d, want %d", got, workers)
	}
	if got := handoff.Generation(); got != workers+1 {
		t.Fatalf("Generation() = %d, want %d", got, workers+1)
	}
	view := handoff.QueueView()
	if len(view) != workers {
		t.Fatalf("QueueView() = %+v, want %d messages", view, workers)
	}
	for i := 0; i < workers; i++ {
		want := fmt.Sprintf("m%d", i)
		if view[i].MessageID != want || view[i].State != impl.MessageVisible {
			t.Fatalf("QueueView()[%d] = %+v, want the visible %s", i, view[i], want)
		}
	}
	stats := handoff.Stats()
	if stats.Published != workers || stats.Rejected != 0 || stats.Queue != workers {
		t.Fatalf("Stats() = %+v, want %d accepted publishes", stats, workers)
	}
}
