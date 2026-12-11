package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-sse-event-resume"
)

func testStreamConfig() impl.StreamConfig {
	return impl.StreamConfig{
		MaxStreams:         4,
		MaxEventsPerStream: 4,
		MaxEventBytes:      100,
	}
}

func newTestEventStream(t *testing.T, cfg impl.StreamConfig) *impl.EventStream {
	t.Helper()
	return impl.NewEventStream(cfg)
}

func mustCreateStream(t *testing.T, s *impl.EventStream, id string) impl.StreamInfo {
	t.Helper()
	info, err := s.CreateStream(id)
	if err != nil {
		t.Fatalf("CreateStream(%q) failed: %v", id, err)
	}
	return info
}

func mustPublish(t *testing.T, s *impl.EventStream, stream, data string) impl.Event {
	t.Helper()
	e, err := s.Publish(stream, data)
	if err != nil {
		t.Fatalf("Publish(%q) failed: %v", stream, err)
	}
	return e
}

func TestNewEventStreamStartsEmpty(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	if got := s.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	info := mustCreateStream(t, s, "live")
	if info.ID != "live" || info.LastID != 0 || info.Buffered != 0 || info.State != impl.StreamOpen {
		t.Fatalf("stream = %+v, want an empty open stream", info)
	}
	if got := s.StreamCount(); got != 1 {
		t.Fatalf("StreamCount() = %d, want 1", got)
	}
	if got := s.Stats().Streams; got != 1 {
		t.Fatalf("Stats().Streams = %d, want 1", got)
	}
}

func TestConfigureReplacesStreamLimits(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	cfg := impl.StreamConfig{MaxStreams: 8, MaxEventsPerStream: 10, MaxEventBytes: 500}
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := s.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		mustCreateStream(t, s, fmt.Sprintf("s-%d", i))
	}
	if got := s.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
	mustPublish(t, s, "s-0", strings.Repeat("x", 400))
	if got := s.LastID("s-0"); got != 1 {
		t.Fatalf("LastID() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	cases := []impl.StreamConfig{
		{MaxStreams: 0, MaxEventsPerStream: 4, MaxEventBytes: 100},
		{MaxStreams: 4, MaxEventsPerStream: 0, MaxEventBytes: 100},
		{MaxStreams: 4, MaxEventsPerStream: 4, MaxEventBytes: 0},
	}
	for i, cfg := range cases {
		if err := s.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := s.Config(); got != testStreamConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestPublishAssignsMonotonicIDs(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	mustCreateStream(t, s, "live")
	first := mustPublish(t, s, "live", "a")
	second := mustPublish(t, s, "live", "bb")
	if first.ID != 1 || second.ID != 2 {
		t.Fatalf("ids = %d/%d, want 1 then 2", first.ID, second.ID)
	}
	if second.Stream != "live" || second.Bytes != 2 {
		t.Fatalf("event = %+v, want the live event with two bytes", second)
	}
	if got := s.LastID("live"); got != 2 {
		t.Fatalf("LastID() = %d, want 2", got)
	}
	if got := s.Buffered("live"); got != 2 {
		t.Fatalf("Buffered() = %d, want 2", got)
	}
	if got := s.BytesOf("live"); got != 3 {
		t.Fatalf("BytesOf() = %d, want 3", got)
	}
	if got := s.Stats().Published; got != 2 {
		t.Fatalf("Stats().Published = %d, want 2", got)
	}
}

func TestResumeReturnsEventsAfterCursor(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	mustCreateStream(t, s, "live")
	for i := 0; i < 3; i++ {
		mustPublish(t, s, "live", fmt.Sprintf("e%d", i))
	}
	events, err := s.Resume("live", 1)
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if len(events) != 2 || events[0].ID != 2 || events[1].ID != 3 {
		t.Fatalf("resume events = %+v, want ids 2 and 3", events)
	}
	if got := s.Stats().Resumed; got != 1 {
		t.Fatalf("Stats().Resumed = %d, want 1", got)
	}
}

func TestResumeFromZeroReturnsAll(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	mustCreateStream(t, s, "live")
	for i := 0; i < 3; i++ {
		mustPublish(t, s, "live", fmt.Sprintf("e%d", i))
	}
	events, err := s.Resume("live", 0)
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if len(events) != 3 || events[0].ID != 1 || events[2].ID != 3 {
		t.Fatalf("resume events = %+v, want all three buffered events", events)
	}
}

func TestBufferCapRetainsNewestEvents(t *testing.T) {
	cfg := testStreamConfig()
	cfg.MaxEventsPerStream = 3
	s := newTestEventStream(t, cfg)
	mustCreateStream(t, s, "live")
	for i := 0; i < 5; i++ {
		mustPublish(t, s, "live", fmt.Sprintf("e%d", i))
	}
	if got := s.Buffered("live"); got != 3 {
		t.Fatalf("Buffered() = %d, want 3", got)
	}
	if got := s.OldestID("live"); got != 3 {
		t.Fatalf("OldestID() = %d, want 3", got)
	}
	if got := s.LastID("live"); got != 5 {
		t.Fatalf("LastID() = %d, want 5", got)
	}
	events := s.Events("live")
	if len(events) != 3 || events[0].ID != 3 || events[2].ID != 5 {
		t.Fatalf("events = %+v, want ids 3 through 5", events)
	}
	if got := s.Stats().Truncated; got != 2 {
		t.Fatalf("Stats().Truncated = %d, want 2", got)
	}
}

func TestCreateRejectsDuplicateStream(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	mustCreateStream(t, s, "live")
	if _, err := s.CreateStream("live"); !errors.Is(err, impl.ErrDuplicateStream) {
		t.Fatalf("duplicate stream error = %v, want ErrDuplicateStream", err)
	}
	if got := s.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	if got := s.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestPublishRejectsUnknownStream(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	if _, err := s.Publish("missing", "x"); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("publish unknown error = %v, want ErrStreamNotFound", err)
	}
	if _, err := s.Resume("missing", 0); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("resume unknown error = %v, want ErrStreamNotFound", err)
	}
	if _, err := s.CloseStream("missing"); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("close unknown error = %v, want ErrStreamNotFound", err)
	}
}

func TestPublishRejectsOversizedEvent(t *testing.T) {
	cfg := testStreamConfig()
	cfg.MaxEventBytes = 10
	s := newTestEventStream(t, cfg)
	mustCreateStream(t, s, "live")
	if _, err := s.Publish("live", strings.Repeat("x", 11)); !errors.Is(err, impl.ErrEventTooLarge) {
		t.Fatalf("oversized event error = %v, want ErrEventTooLarge", err)
	}
	if got := s.LastID("live"); got != 0 {
		t.Fatalf("LastID() = %d, want 0", got)
	}
	if got := s.Buffered("live"); got != 0 {
		t.Fatalf("Buffered() = %d, want 0", got)
	}
}

func TestResumeRejectsExpiredAndFutureCursor(t *testing.T) {
	cfg := testStreamConfig()
	cfg.MaxEventsPerStream = 3
	s := newTestEventStream(t, cfg)
	mustCreateStream(t, s, "live")
	for i := 0; i < 5; i++ {
		mustPublish(t, s, "live", fmt.Sprintf("e%d", i))
	}
	if _, err := s.Resume("live", 1); !errors.Is(err, impl.ErrCursorExpired) {
		t.Fatalf("expired cursor error = %v, want ErrCursorExpired", err)
	}
	if _, err := s.Resume("live", 99); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("future cursor error = %v, want ErrInvalidArgument", err)
	}
	events, err := s.Resume("live", 2)
	if err != nil {
		t.Fatalf("Resume from the oldest cursor failed: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("resume events = %d, want 3", len(events))
	}
}

func TestStreamCapEnforced(t *testing.T) {
	cfg := testStreamConfig()
	cfg.MaxStreams = 2
	s := newTestEventStream(t, cfg)
	mustCreateStream(t, s, "s1")
	mustCreateStream(t, s, "s2")
	if _, err := s.CreateStream("s3"); !errors.Is(err, impl.ErrStreamCap) {
		t.Fatalf("stream cap error = %v, want ErrStreamCap", err)
	}
	if got := s.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if _, err := s.CloseStream("s1"); err != nil {
		t.Fatalf("CloseStream failed: %v", err)
	}
	mustCreateStream(t, s, "s3")
	if got := s.Usage(); got != 3 {
		t.Fatalf("Usage() = %d, want the capacity to be reused", got)
	}
}

func TestTruncateRemovesRangedEvents(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	mustCreateStream(t, s, "live")
	for i := 0; i < 4; i++ {
		mustPublish(t, s, "live", fmt.Sprintf("e%d", i))
	}
	if got := s.Truncate("live", 2); got != 2 {
		t.Fatalf("Truncate() = %d, want 2", got)
	}
	if got := s.Buffered("live"); got != 2 {
		t.Fatalf("Buffered() = %d, want 2", got)
	}
	if got := s.OldestID("live"); got != 3 {
		t.Fatalf("OldestID() = %d, want 3", got)
	}
	events := s.Events("live")
	if len(events) != 2 || events[0].ID != 3 || events[1].ID != 4 {
		t.Fatalf("events = %+v, want ids 3 and 4", events)
	}
	if got := s.Truncate("live", 0); got != 0 {
		t.Fatalf("Truncate(0) = %d, want 0", got)
	}
	if got := s.Truncate("missing", 1); got != 0 {
		t.Fatalf("Truncate(missing) = %d, want 0", got)
	}
}

func TestSnapshotRestoresStreamsAndBuffers(t *testing.T) {
	s := newTestEventStream(t, testStreamConfig())
	mustCreateStream(t, s, "a")
	for i := 0; i < 3; i++ {
		mustPublish(t, s, "a", fmt.Sprintf("e%d", i))
	}
	mustCreateStream(t, s, "b")
	mustPublish(t, s, "b", "only")
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewEventStream(testStreamConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	a, ok := restored.StreamOf("a")
	if !ok || a.LastID != 3 || a.Buffered != 3 || a.State != impl.StreamOpen {
		t.Fatalf("restored stream = %+v/%v, want the three-event stream", a, ok)
	}
	events, err := restored.Resume("a", 2)
	if err != nil || len(events) != 1 || events[0].ID != 3 {
		t.Fatalf("Resume after restore = %+v/%v, want event 3", events, err)
	}
	b, ok := restored.StreamOf("b")
	if !ok || b.LastID != 1 || b.Buffered != 1 {
		t.Fatalf("restored stream = %+v/%v, want the one-event stream", b, ok)
	}
	if got := restored.Stats().Published; got != 4 {
		t.Fatalf("Stats().Published = %d, want 4", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != "a" || order[1] != "b" {
		t.Fatalf("Order() = %v, want [a b]", order)
	}
}

func TestConcurrentPublishDifferentStreams(t *testing.T) {
	cfg := testStreamConfig()
	cfg.MaxStreams = 16
	s := newTestEventStream(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		mustCreateStream(t, s, fmt.Sprintf("con-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Publish(fmt.Sprintf("con-%02d", i), "payload")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Publish %d failed: %v", i, err)
		}
	}
	if got := s.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	if got := s.Stats().Published; got != workers {
		t.Fatalf("Stats().Published = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if got := s.LastID(fmt.Sprintf("con-%02d", i)); got != 1 {
			t.Fatalf("stream %d last id = %d, want 1", i, got)
		}
	}
}
