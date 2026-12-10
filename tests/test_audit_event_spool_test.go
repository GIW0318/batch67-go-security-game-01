package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-audit-event-batch"
)

func testSpoolConfig() impl.Config {
	return impl.Config{
		MaxEvents:     16,
		MaxSegment:    4,
		MaxSegments:   8,
		MaxEventBytes: 64,
		BatchLimit:    8,
		ByteBudget:    4096,
	}
}

func appendAuditEvent(t *testing.T, s *impl.AuditEventSpool, id, actor, action, payload string) impl.AppendResult {
	t.Helper()
	result, err := s.Append(impl.Event{
		ID:      id,
		Actor:   actor,
		Action:  action,
		Payload: []byte(payload),
	})
	if err != nil {
		t.Fatalf("Append(%q) failed: %v", id, err)
	}
	return result
}

func TestNewEventSpoolStartsEmptyAndSealsNothing(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	cfg := s.Config()
	if cfg.MaxEvents != 16 || cfg.MaxSegment != 4 || cfg.MaxSegments != 8 || cfg.BatchLimit != 8 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := s.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := s.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if _, ok := s.Head(); ok {
		t.Fatal("empty spool reported a head")
	}
	if ids := s.SegmentIDs(); len(ids) != 0 {
		t.Fatalf("segment ids = %v, want none", ids)
	}
	if events, segments := s.EventCount(), s.SegmentCount(); events != 0 || segments != 0 {
		t.Fatalf("event/segment count = %d/%d, want 0/0", events, segments)
	}
	if stats := s.Stats(); stats.Events != 0 || stats.Sealed != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	if _, err := s.Seal(); !errors.Is(err, impl.ErrEmptySegment) {
		t.Fatalf("seal of an empty spool error = %v, want ErrEmptySegment", err)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	noEvents := testSpoolConfig()
	noEvents.MaxEvents = 0
	if err := s.Configure(noEvents); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero events error = %v, want ErrInvalidInput", err)
	}
	noSegment := testSpoolConfig()
	noSegment.MaxSegment = 0
	if err := s.Configure(noSegment); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero segment size error = %v, want ErrInvalidInput", err)
	}
	noBudget := testSpoolConfig()
	noBudget.ByteBudget = 0
	if err := s.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := s.Config(); cfg.MaxEvents != 16 || cfg.MaxSegment != 4 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testSpoolConfig()
	good.MaxEvents = 32
	good.MaxSegment = 8
	good.ByteBudget = 8192
	if err := s.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := s.Config(); cfg.MaxEvents != 32 || cfg.MaxSegment != 8 {
		t.Fatalf("config after accepted update = %+v, want 32 events per 8-segment run", cfg)
	}
	if budget := s.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetSegmentSizeAndBudgetValidateBounds(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	if err := s.SetSegmentSize(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero segment size error = %v, want ErrInvalidInput", err)
	}
	if err := s.SetSegmentSize(-4); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative segment size error = %v, want ErrInvalidInput", err)
	}
	if err := s.SetSegmentSize(8); err != nil {
		t.Fatalf("SetSegmentSize(8) failed: %v", err)
	}
	if cfg := s.Config(); cfg.MaxSegment != 8 {
		t.Fatalf("segment size = %d, want 8", cfg.MaxSegment)
	}
	if err := s.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := s.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := s.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if stats := s.Stats(); stats.Bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", stats.Bytes)
	}
}

func TestAppendAssignsFirstPosition(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	receipt := appendAuditEvent(t, s, "evt-1", "alice", "login", "open-session")
	if !receipt.Accepted || receipt.Duplicate {
		t.Fatalf("receipt = %+v, want an accepted new event", receipt)
	}
	if receipt.EventID != "evt-1" || receipt.Position != 1 || receipt.Segment != 1 || receipt.InSegment != 1 || receipt.Bytes != 12 {
		t.Fatalf("receipt = %+v, want event evt-1 at position 1 in segment 1", receipt)
	}
	view, ok := s.Event("evt-1")
	if !ok {
		t.Fatal("recorded event is not retrievable")
	}
	if view.Actor != "alice" || view.Action != "login" || view.Position != 1 || view.Segment != 1 || view.Bytes != 12 {
		t.Fatalf("event view = %+v, want alice's twelve-byte login at position 1", view)
	}
	if position, ok := s.Position("evt-1"); !ok || position != 1 {
		t.Fatalf("position = %d/%v, want 1/true", position, ok)
	}
	head, ok := s.Head()
	if !ok {
		t.Fatal("non-empty spool reported no head")
	}
	if head.Segment != 1 || head.Position != 1 || head.Events != 1 || head.Segments != 0 || head.InActive != 1 || head.Bytes != 12 {
		t.Fatalf("head = %+v, want one active event in segment 1 with twelve bytes", head)
	}
	stats := s.Stats()
	if stats.Events != 1 || stats.Appended != 1 || stats.Sealed != 0 || stats.Bytes != 12 {
		t.Fatalf("stats = %+v, want one appended event with twelve bytes", stats)
	}
}

func TestAppendBatchFillsAndSealsSegment(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	result, err := s.AppendBatch([]impl.Event{
		{ID: "e1", Actor: "alice", Action: "login", Payload: []byte("aaaa")},
		{ID: "e2", Actor: "bob", Action: "update", Payload: []byte("bb")},
		{ID: "e3", Actor: "alice", Action: "delete", Payload: []byte("c")},
		{ID: "e4", Actor: "carol", Action: "logout", Payload: []byte("dd")},
	})
	if err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}
	if result.Submitted != 4 || result.Accepted != 4 || result.Duplicates != 0 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want four accepted events", result)
	}
	if result.Position != 4 || len(result.Results) != 4 {
		t.Fatalf("batch result = %+v, want position 4 with four receipts", result)
	}
	if count := s.SegmentCount(); count != 1 {
		t.Fatalf("segment count = %d, want 1 after the run filled the segment", count)
	}
	if ids := s.SegmentIDs(); len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("segment ids = %v, want [1]", ids)
	}
	segment, ok := s.Segment(1)
	if !ok {
		t.Fatal("sealed segment 1 is not visible")
	}
	if segment.FirstPosition != 1 || segment.LastPosition != 4 || segment.Events != 4 || segment.Bytes != 9 || !segment.Sealed {
		t.Fatalf("sealed segment = %+v, want positions 1..4 with nine bytes", segment)
	}
	head, ok := s.Head()
	if !ok || head.Segment != 2 || head.Position != 4 || head.Events != 4 || head.Segments != 1 || head.InActive != 0 {
		t.Fatalf("head = %+v/%v, want a fresh active segment 2 after sealing", head, ok)
	}
	stats := s.Stats()
	if stats.Batches != 1 || stats.Sealed != 1 || stats.Events != 4 || stats.Bytes != 9 {
		t.Fatalf("stats = %+v, want one batch sealing one segment", stats)
	}
}

func TestAppendDuplicateEventIsIdempotent(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	first := appendAuditEvent(t, s, "evt-1", "alice", "login", "alpha")
	repeat, err := s.Append(impl.Event{ID: "evt-1", Actor: "bob", Action: "replay", Payload: []byte("different")})
	if err != nil {
		t.Fatalf("duplicate Append failed: %v", err)
	}
	if repeat.Accepted || !repeat.Duplicate || repeat.Position != 1 || repeat.Segment != 1 || repeat.Bytes != 5 {
		t.Fatalf("repeat result = %+v, want a duplicate folded onto position 1 with five bytes", repeat)
	}
	if repeat.EventID != first.EventID {
		t.Fatalf("repeat event id = %q, want %q", repeat.EventID, first.EventID)
	}
	if count := s.EventCount(); count != 1 {
		t.Fatalf("event count = %d, want 1 after a repeat delivery", count)
	}
	view, ok := s.Event("evt-1")
	if !ok || view.Actor != "alice" || view.Action != "login" || view.Position != 1 {
		t.Fatalf("event view = %+v/%v, want the first delivery kept", view, ok)
	}
	stats := s.Stats()
	if stats.Appended != 1 || stats.Duplicates != 1 || stats.Events != 1 || stats.Bytes != 5 {
		t.Fatalf("stats = %+v, want one appended event and one duplicate", stats)
	}
}

func TestEventViewsAndIndexesTrackActors(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	appendAuditEvent(t, s, "e1", "alice", "login", "a")
	appendAuditEvent(t, s, "e2", "bob", "update", "bb")
	appendAuditEvent(t, s, "e3", "alice", "delete", "ccc")
	view, ok := s.Event("e2")
	if !ok || view.Actor != "bob" || view.Action != "update" || view.Position != 2 || view.Segment != 1 || view.Bytes != 2 {
		t.Fatalf("event e2 = %+v/%v, want bob's two-byte update at position 2", view, ok)
	}
	if position, ok := s.Position("e3"); !ok || position != 3 {
		t.Fatalf("position of e3 = %d/%v, want 3/true", position, ok)
	}
	if _, ok := s.Event("missing"); ok {
		t.Fatal("missing event is retrievable")
	}
	if _, ok := s.Position("missing"); ok {
		t.Fatal("missing event reported a position")
	}
	alice := s.ActorEvents("alice")
	if len(alice) != 2 || alice[0] != "e1" || alice[1] != "e3" {
		t.Fatalf("alice events = %v, want [e1 e3]", alice)
	}
	updates := s.ActionEvents("update")
	if len(updates) != 1 || updates[0] != "e2" {
		t.Fatalf("update events = %v, want [e2]", updates)
	}
	actors := s.Actors()
	if len(actors) != 2 || actors[0] != "alice" || actors[1] != "bob" {
		t.Fatalf("actors = %v, want [alice bob]", actors)
	}
	if count := s.EventCount(); count != 3 {
		t.Fatalf("event count = %d, want 3", count)
	}
}

func TestSealClosesPartialSegment(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	appendAuditEvent(t, s, "e1", "alice", "login", "aa")
	appendAuditEvent(t, s, "e2", "bob", "update", "bbbb")
	segment, err := s.Seal()
	if err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	if segment.ID != 1 || segment.FirstPosition != 1 || segment.LastPosition != 2 || segment.Events != 2 || segment.Bytes != 6 || !segment.Sealed {
		t.Fatalf("sealed segment = %+v, want positions 1..2 with six bytes", segment)
	}
	if ids := s.SegmentIDs(); len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("segment ids = %v, want [1]", ids)
	}
	next := appendAuditEvent(t, s, "e3", "carol", "logout", "c")
	if !next.Accepted || next.Position != 3 || next.Segment != 2 || next.InSegment != 1 {
		t.Fatalf("next receipt = %+v, want event e3 at position 3 in segment 2", next)
	}
	head, ok := s.Head()
	if !ok || head.Segment != 2 || head.Position != 3 || head.Events != 3 || head.Segments != 1 || head.InActive != 1 || head.Bytes != 7 {
		t.Fatalf("head = %+v/%v, want one active event after the sealed segment", head, ok)
	}
	if stats := s.Stats(); stats.Sealed != 1 {
		t.Fatalf("sealed count = %d, want 1", stats.Sealed)
	}
}

func TestAppendRejectsIncompleteEvent(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	inputs := []impl.Event{
		{ID: "", Actor: "alice", Action: "login", Payload: []byte("x")},
		{ID: "e1", Actor: "", Action: "login", Payload: []byte("x")},
		{ID: "e2", Actor: "alice", Action: "", Payload: []byte("x")},
	}
	for _, ev := range inputs {
		if _, err := s.Append(ev); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete event %+v error = %v, want ErrInvalidInput", ev, err)
		}
	}
	if count := s.EventCount(); count != 0 {
		t.Fatalf("event count = %d, want 0 after rejected events", count)
	}
	if stats := s.Stats(); stats.Appended != 0 || stats.Events != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected events", stats)
	}
}

func TestAppendRejectsOversizedPayloadAndBatch(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	oversized := make([]byte, 65)
	if _, err := s.Append(impl.Event{
		ID: "big", Actor: "alice", Action: "login", Payload: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized payload error = %v, want ErrInvalidInput", err)
	}
	if bytes := s.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized payload", bytes)
	}
	batch := make([]impl.Event, 9)
	for i := range batch {
		batch[i] = impl.Event{
			ID:      fmt.Sprintf("evt-%02d", i),
			Actor:   "alice",
			Action:  "login",
			Payload: []byte("x"),
		}
	}
	if _, err := s.AppendBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := s.Stats(); stats.Batches != 0 || stats.Appended != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	receipt, err := s.Append(impl.Event{
		ID: "exact", Actor: "alice", Action: "login", Payload: exact,
	})
	if err != nil {
		t.Fatalf("Append with exactly the payload limit failed: %v", err)
	}
	if receipt.Bytes != 64 || s.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, s.Bytes())
	}
}

func TestUnknownEventLookupsAndEmptyCompaction(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	if _, ok := s.Event("ghost"); ok {
		t.Fatal("ghost event is retrievable")
	}
	if _, ok := s.Position("ghost"); ok {
		t.Fatal("ghost event reported a position")
	}
	if got := s.ActorEvents("ghost"); len(got) != 0 {
		t.Fatalf("ghost actor events = %v, want none", got)
	}
	if got := s.ActionEvents("ghost"); len(got) != 0 {
		t.Fatalf("ghost action events = %v, want none", got)
	}
	if got := s.Actors(); len(got) != 0 {
		t.Fatalf("actors = %v, want none", got)
	}
	if _, ok := s.Segment(1); ok {
		t.Fatal("unsealed segment is reported as a sealed segment")
	}
	if _, err := s.CompactSegments(-1); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative compaction error = %v, want ErrInvalidInput", err)
	}
	result, err := s.CompactSegments(0)
	if err != nil {
		t.Fatalf("CompactSegments(0) on an empty spool failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 || result.Segments != 0 {
		t.Fatalf("empty compaction = %+v, want nothing dropped", result)
	}
}

func TestEventQuotaStopsExtraEvents(t *testing.T) {
	cfg := testSpoolConfig()
	cfg.MaxEvents = 3
	s := impl.NewAuditEventSpool(cfg)
	appendAuditEvent(t, s, "e1", "alice", "login", "a")
	appendAuditEvent(t, s, "e2", "bob", "update", "b")
	appendAuditEvent(t, s, "e3", "carol", "delete", "c")
	if count := s.EventCount(); count != 3 {
		t.Fatalf("event count = %d, want 3", count)
	}
	if _, err := s.Append(impl.Event{
		ID: "e4", Actor: "dave", Action: "logout", Payload: []byte("d"),
	}); !errors.Is(err, impl.ErrEventQuota) {
		t.Fatalf("over-quota append error = %v, want ErrEventQuota", err)
	}
	if ids := s.Events(); len(ids) != 3 || ids[0] != "e1" || ids[2] != "e3" {
		t.Fatalf("event ids = %v, want [e1 e2 e3]", ids)
	}
	if _, ok := s.Event("e4"); ok {
		t.Fatal("rejected event is retrievable")
	}
	stats := s.Stats()
	if stats.Events != 3 || stats.Appended != 3 || stats.Bytes != 3 {
		t.Fatalf("stats = %+v, want three events with three bytes", stats)
	}
}

func TestByteBudgetStopsExtraPayload(t *testing.T) {
	cfg := testSpoolConfig()
	cfg.ByteBudget = 100
	s := impl.NewAuditEventSpool(cfg)
	first := appendAuditEvent(t, s, "e1", "alice", "login", strings.Repeat("a", 40))
	if bytes := s.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	appendAuditEvent(t, s, "e2", "bob", "update", strings.Repeat("b", 40))
	if bytes := s.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	if _, err := s.Append(impl.Event{
		ID: "e3", Actor: "carol", Action: "delete", Payload: []byte(strings.Repeat("c", 40)),
	}); !errors.Is(err, impl.ErrEventBudget) {
		t.Fatalf("over-budget append error = %v, want ErrEventBudget", err)
	}
	if bytes := s.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if count := s.EventCount(); count != 2 {
		t.Fatalf("event count = %d, want 2", count)
	}
	repeat, err := s.Append(impl.Event{
		ID: "e1", Actor: "alice", Action: "login", Payload: []byte(strings.Repeat("z", 40)),
	})
	if err != nil {
		t.Fatalf("duplicate Append under a full budget failed: %v", err)
	}
	if !repeat.Duplicate || repeat.Position != first.Position || repeat.Bytes != 40 {
		t.Fatalf("repeat result = %+v, want a duplicate of position 1 with forty bytes", repeat)
	}
	if bytes := s.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after duplicate = %d, want 80", bytes)
	}
	stats := s.Stats()
	if stats.Duplicates != 1 || stats.Events != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two events, one duplicate and eighty bytes", stats)
	}
}

func TestSnapshotRoundTripKeepsSegments(t *testing.T) {
	cfg := testSpoolConfig()
	cfg.MaxSegment = 2
	s := impl.NewAuditEventSpool(cfg)
	appendAuditEvent(t, s, "e1", "alice", "login", "aa")
	appendAuditEvent(t, s, "e2", "bob", "update", "bb")
	appendAuditEvent(t, s, "e3", "carol", "delete", "ccc")
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewAuditEventSpool(testSpoolConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if count := broken.EventCount(); count != 0 {
		t.Fatalf("event count after rejected snapshot = %d, want 0", count)
	}
	next := impl.NewAuditEventSpool(testSpoolConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if restored := next.Config(); restored.MaxSegment != 2 || restored.MaxEvents != 16 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", restored)
	}
	if ids := next.SegmentIDs(); len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("segment ids after restore = %v, want [1]", ids)
	}
	segment, ok := next.Segment(1)
	if !ok || segment.FirstPosition != 1 || segment.LastPosition != 2 || segment.Events != 2 || segment.Bytes != 4 {
		t.Fatalf("restored segment = %+v/%v, want positions 1..2 with four bytes", segment, ok)
	}
	if position, ok := next.Position("e3"); !ok || position != 3 {
		t.Fatalf("position of e3 after restore = %d/%v, want 3/true", position, ok)
	}
	if view, ok := next.Event("e3"); !ok || view.Segment != 2 || view.Actor != "carol" {
		t.Fatalf("event e3 after restore = %+v/%v, want carol on segment 2", view, ok)
	}
	repeat, err := next.Append(impl.Event{ID: "e2", Actor: "bob", Action: "update", Payload: []byte("zz")})
	if err != nil {
		t.Fatalf("duplicate Append after restore failed: %v", err)
	}
	if !repeat.Duplicate || repeat.Position != 2 || repeat.Segment != 1 {
		t.Fatalf("repeat result = %+v, want a duplicate of position 2 on segment 1", repeat)
	}
	resumed := appendAuditEvent(t, next, "e4", "dave", "rotate", "dd")
	if !resumed.Accepted || resumed.Position != 4 || resumed.Segment != 2 || resumed.InSegment != 2 {
		t.Fatalf("resumed receipt = %+v, want event e4 at position 4 completing segment 2", resumed)
	}
	if ids := next.SegmentIDs(); len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("segment ids after resume = %v, want [1 2]", ids)
	}
	head, ok := next.Head()
	if !ok || head.Segment != 3 || head.Position != 4 || head.InActive != 0 || head.Segments != 2 || head.Bytes != 9 {
		t.Fatalf("head after resume = %+v/%v, want a fresh segment 3 with two sealed segments", head, ok)
	}
	if stats := next.Stats(); stats.Sealed != 2 || stats.Events != 4 || stats.Bytes != 9 {
		t.Fatalf("stats after resume = %+v, want four events in two sealed segments", stats)
	}
}

func TestConcurrentAppendDistinctEvents(t *testing.T) {
	s := impl.NewAuditEventSpool(testSpoolConfig())
	const workers = 8
	results := make([]impl.AppendResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = s.Append(impl.Event{
				ID:      fmt.Sprintf("evt-%02d", idx),
				Actor:   "collector",
				Action:  "record",
				Payload: []byte("payload"),
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Append on event %d failed: %v", i, err)
		}
	}
	positions := make(map[uint64]struct{}, workers)
	for i, result := range results {
		if !result.Accepted || result.Duplicate {
			t.Fatalf("result %d = %+v, want a newly accepted event", i, result)
		}
		if result.Bytes != 7 {
			t.Fatalf("result %d bytes = %d, want 7", i, result.Bytes)
		}
		positions[result.Position] = struct{}{}
	}
	if len(positions) != workers {
		t.Fatalf("distinct positions = %d, want %d", len(positions), workers)
	}
	for position := uint64(1); position <= workers; position++ {
		if _, ok := positions[position]; !ok {
			t.Fatalf("position %d is missing from %v", position, positions)
		}
	}
	if count := s.EventCount(); count != workers {
		t.Fatalf("event count = %d, want %d", count, workers)
	}
	if recorded := s.ActorEvents("collector"); len(recorded) != workers {
		t.Fatalf("collector events = %v, want %d entries", recorded, workers)
	}
	if segments, sealed := s.SegmentCount(), s.Stats().Sealed; segments != 2 || sealed != 2 {
		t.Fatalf("segments/sealed = %d/%d, want 2/2", segments, sealed)
	}
	stats := s.Stats()
	if stats.Appended != workers || stats.Duplicates != 0 || stats.Events != workers || stats.Bytes != 7*workers {
		t.Fatalf("stats = %+v, want %d independently appended events", stats, workers)
	}
}
