package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-arena-spectator-delay"
)

func testSpectatorConfig() impl.SpectatorConfig {
	return impl.SpectatorConfig{
		MaxEvents:   8,
		MaxPending:  5,
		SweepBudget: 3,
	}
}

func newSpectatorBoard(t *testing.T, cfg impl.SpectatorConfig) *impl.SpectatorBoard {
	t.Helper()
	return impl.NewSpectatorBoard(cfg)
}

func startSpectatorStream(t *testing.T, board *impl.SpectatorBoard, delay int) impl.StreamView {
	t.Helper()
	stream, err := board.StartStream(delay)
	if err != nil {
		t.Fatalf("StartStream(%d): %v", delay, err)
	}
	return stream
}

func addSpectatorEvent(t *testing.T, board *impl.SpectatorBoard, eventID, kind, team string, at uint64) impl.EventView {
	t.Helper()
	event, err := board.AddEvent(eventID, kind, team, at)
	if err != nil {
		t.Fatalf("AddEvent(%s, %s, %s, %d): %v", eventID, kind, team, at, err)
	}
	return event
}

func queueReveal(t *testing.T, board *impl.SpectatorBoard, eventID string) impl.PendingView {
	t.Helper()
	pending, err := board.QueueReveal(eventID)
	if err != nil {
		t.Fatalf("QueueReveal(%s): %v", eventID, err)
	}
	return pending
}

func TestNewSpectatorBoardStartsEmpty(t *testing.T) {
	cfg := testSpectatorConfig()
	board := newSpectatorBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 0 {
		t.Fatalf("Generation() = %d, want 0 before any stream", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if got := board.Now(); got != 0 {
		t.Fatalf("Now() = %d, want 0", got)
	}
	if _, ok := board.Stream(); ok {
		t.Fatal("Stream reported a stream that was never started")
	}
	if _, ok := board.Event("event-a"); ok {
		t.Fatal("Event reported an event that was never recorded")
	}
	if got := board.Events(); len(got) != 0 {
		t.Fatalf("Events() = %+v, want none", got)
	}
	if _, ok := board.Perspective("event-a"); ok {
		t.Fatal("Perspective reported a perspective that was never selected")
	}
	if got := board.VisibleFields("event-a"); len(got) != 0 {
		t.Fatalf("VisibleFields(event-a) = %+v, want none", got)
	}
	if _, ok := board.Pending("event-a"); ok {
		t.Fatal("Pending reported a pending reveal that was never queued")
	}
	if got := board.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := board.PendingReveals(); len(got) != 0 {
		t.Fatalf("PendingReveals() = %+v, want none", got)
	}
	if board.Revealed("event-a") {
		t.Fatal("Revealed reported an event that was never recorded")
	}
	stats := board.Stats()
	if stats.Events != 0 || stats.Pending != 0 || stats.Revealed != 0 || stats.Queued != 0 || stats.Generation != 0 {
		t.Fatalf("Stats() = %+v, want an empty board before any stream", stats)
	}
	stream := startSpectatorStream(t, board, 5)
	if stream.Generation != 1 || stream.Delay != 5 || stream.StartedAt != 0 || stream.Revision != 1 {
		t.Fatalf("StartStream = %+v, want generation 1, delay 5 and revision 1", stream)
	}
	event := addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	if event.EventID != "event-a" || event.Kind != "position" || event.Team != impl.TeamRed || event.At != 995 || event.StreamGeneration != 1 || event.Revealed || event.Revision != 2 {
		t.Fatalf("AddEvent = %+v, want an unrevealed event of stream 1 at revision 2", event)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after one stream", got)
	}
	stats = board.Stats()
	if stats.Events != 1 || stats.Pending != 0 || stats.Revealed != 0 || stats.Generation != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want one event at generation 1", stats)
	}
}

func TestConfigureSpectatorBoundsAndShrink(t *testing.T) {
	board := newSpectatorBoard(t, testSpectatorConfig())
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 990)
	addSpectatorEvent(t, board, "event-b", "equipment", impl.TeamBlue, 991)
	addSpectatorEvent(t, board, "event-c", "cooldown", impl.TeamRed, 992)
	if err := board.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	queueReveal(t, board, "event-a")
	queueReveal(t, board, "event-b")
	narrow := impl.SpectatorConfig{MaxEvents: 2, MaxPending: 1, SweepBudget: 1}
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := board.Revision(); got != 8 {
		t.Fatalf("Revision() = %d, want 8 after one stream, three events, a clock move, two queues and one configuration", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 because configuration leaves the stream generation alone", got)
	}
	if got := board.Events(); len(got) != 3 {
		t.Fatalf("Events() = %+v, want the three existing events preserved", got)
	}
	if got := board.PendingReveals(); len(got) != 2 {
		t.Fatalf("PendingReveals() = %+v, want the two existing pending entries preserved", got)
	}
	if _, err := board.AddEvent("event-d", "direction", impl.TeamRed, 998); !errors.Is(err, impl.ErrEventLimit) {
		t.Fatalf("AddEvent beyond the narrowed bound = %v, want ErrEventLimit", err)
	}
	if _, err := board.QueueReveal("event-c"); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("QueueReveal beyond the narrowed bound = %v, want ErrPendingLimit", err)
	}
	ticket, err := board.BeginReveal("event-a")
	if err != nil {
		t.Fatalf("BeginReveal(event-a): %v", err)
	}
	if _, err := board.CommitReveal(ticket); err != nil {
		t.Fatalf("CommitReveal(event-a): %v", err)
	}
	ticket, err = board.BeginReveal("event-b")
	if err != nil {
		t.Fatalf("BeginReveal(event-b): %v", err)
	}
	if _, err := board.CommitReveal(ticket); err != nil {
		t.Fatalf("CommitReveal(event-b): %v", err)
	}
	queued := queueReveal(t, board, "event-c")
	if queued.RevealAt != 997 || queued.Team != impl.TeamRed {
		t.Fatalf("QueueReveal(event-c) = %+v, want reveal at 997 for team red", queued)
	}
	stats := board.Stats()
	if stats.Events != 3 || stats.Pending != 1 || stats.Revealed != 2 || stats.Queued != 3 || stats.Reveals != 2 || stats.Rejected != 2 || stats.Revision != 11 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want three events, two reveals and two rejections", stats)
	}
}

func TestConfigureRejectsInvalidSpectatorBounds(t *testing.T) {
	cfg := testSpectatorConfig()
	board := newSpectatorBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SpectatorConfig
	}{
		{"zero events", impl.SpectatorConfig{MaxEvents: 0, MaxPending: 2, SweepBudget: 2}},
		{"negative pending", impl.SpectatorConfig{MaxEvents: 2, MaxPending: -1, SweepBudget: 2}},
		{"zero budget", impl.SpectatorConfig{MaxEvents: 2, MaxPending: 2, SweepBudget: 0}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	if got := board.Generation(); got != 0 {
		t.Fatalf("Generation() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.MaxEvents = 12
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	if got := board.Generation(); got != 0 {
		t.Fatalf("Generation() = %d, want 0 after configuration", got)
	}
}

func TestStartStreamAndAddEvents(t *testing.T) {
	board := newSpectatorBoard(t, testSpectatorConfig())
	if _, err := board.AddEvent("event-a", "position", impl.TeamRed, 995); !errors.Is(err, impl.ErrNoStream) {
		t.Fatalf("AddEvent before any stream = %v, want ErrNoStream", err)
	}
	stream := startSpectatorStream(t, board, 10)
	if stream.Generation != 1 || stream.Delay != 10 || stream.StartedAt != 0 {
		t.Fatalf("StartStream = %+v, want generation 1, delay 10 and start 0", stream)
	}
	first := addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 1200)
	second := addSpectatorEvent(t, board, "event-b", "equipment", impl.TeamBlue, 1300)
	if first.StreamGeneration != 1 || second.StreamGeneration != 1 {
		t.Fatalf("events = %+v and %+v, want stream generation 1", first, second)
	}
	events := board.Events()
	if len(events) != 2 || events[0].EventID != "event-a" || events[1].EventID != "event-b" {
		t.Fatalf("Events() = %+v, want event-a and event-b in ascending order", events)
	}
	next := startSpectatorStream(t, board, 20)
	if next.Generation != 2 || next.Delay != 20 || next.Revision != 4 {
		t.Fatalf("second StartStream = %+v, want generation 2, delay 20 and revision 4", next)
	}
	third := addSpectatorEvent(t, board, "event-c", "direction", impl.TeamRed, 1400)
	if third.StreamGeneration != 2 {
		t.Fatalf("third event = %+v, want stream generation 2", third)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	stats := board.Stats()
	if stats.Events != 3 || stats.Rejected != 1 || stats.Generation != 2 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want three events and one rejection", stats)
	}
}

func TestPerspectiveVisibility(t *testing.T) {
	board := newSpectatorBoard(t, testSpectatorConfig())
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	addSpectatorEvent(t, board, "event-b", "equipment", impl.TeamBlue, 996)
	own, err := board.SelectPerspective("event-a", impl.TeamRed)
	if err != nil {
		t.Fatalf("SelectPerspective(event-a): %v", err)
	}
	if own.EventID != "event-a" || own.Team != impl.TeamRed || own.Generation != 1 || own.Revision != 4 {
		t.Fatalf("SelectPerspective(event-a) = %+v, want team red at generation 1 and revision 4", own)
	}
	enemy, err := board.SelectPerspective("event-b", impl.TeamRed)
	if err != nil {
		t.Fatalf("SelectPerspective(event-b): %v", err)
	}
	if enemy.Team != impl.TeamRed || enemy.Generation != 1 {
		t.Fatalf("SelectPerspective(event-b) = %+v, want team red at generation 1", enemy)
	}
	ownFields := board.VisibleFields("event-a")
	if len(ownFields) != 3 || ownFields[0] != "team" || ownFields[1] != "time" || ownFields[2] != "position" {
		t.Fatalf("VisibleFields(event-a) = %+v, want team, time and position", ownFields)
	}
	enemyFields := board.VisibleFields("event-b")
	if len(enemyFields) != 2 || enemyFields[0] != "team" || enemyFields[1] != "time" {
		t.Fatalf("VisibleFields(event-b) = %+v, want team and time only", enemyFields)
	}
	stored, ok := board.Perspective("event-b")
	if !ok || stored.Team != impl.TeamRed || stored.Generation != 1 {
		t.Fatalf("Perspective(event-b) = %+v/%v, want team red at generation 1", stored, ok)
	}
	if got := board.VisibleFields("event-x"); len(got) != 0 {
		t.Fatalf("VisibleFields(event-x) = %+v, want none", got)
	}
	stats := board.Stats()
	if stats.Rejected != 0 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want no rejection and revision 5", stats)
	}
}

func TestQueueAndRevealOnTime(t *testing.T) {
	board := newSpectatorBoard(t, testSpectatorConfig())
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	addSpectatorEvent(t, board, "event-b", "position", impl.TeamBlue, 996)
	if err := board.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	first := queueReveal(t, board, "event-a")
	if first.EventID != "event-a" || first.Team != impl.TeamRed || first.RevealAt != 1000 || first.Sequence != 1 || first.Revision != 5 {
		t.Fatalf("QueueReveal(event-a) = %+v, want team red, reveal at 1000 and revision 5", first)
	}
	second := queueReveal(t, board, "event-b")
	if second.EventID != "event-b" || second.Team != impl.TeamBlue || second.RevealAt != 1001 || second.Sequence != 2 || second.Revision != 6 {
		t.Fatalf("QueueReveal(event-b) = %+v, want team blue, reveal at 1001 and revision 6", second)
	}
	if got := board.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() = %d, want 2", got)
	}
	pending := board.PendingReveals()
	if len(pending) != 2 || pending[0].EventID != "event-a" || pending[1].EventID != "event-b" {
		t.Fatalf("PendingReveals() = %+v, want event-a then event-b", pending)
	}
	if _, err := board.Reveal("event-b"); !errors.Is(err, impl.ErrTooEarly) {
		t.Fatalf("Reveal(event-b) before its reveal time = %v, want ErrTooEarly", err)
	}
	receipt, err := board.Reveal("event-a")
	if err != nil {
		t.Fatalf("Reveal(event-a): %v", err)
	}
	if receipt.EventID != "event-a" || receipt.Team != impl.TeamRed || receipt.RevealAt != 1000 || receipt.Now != 1000 || receipt.Fields != 3 || receipt.Revision != 7 {
		t.Fatalf("Reveal(event-a) = %+v, want three visible fields at revision 7", receipt)
	}
	if !board.Revealed("event-a") {
		t.Fatal("Revealed(event-a) = false after the reveal")
	}
	if err := board.SetNow(1001); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	receipt, err = board.Reveal("event-b")
	if err != nil {
		t.Fatalf("Reveal(event-b): %v", err)
	}
	if receipt.Team != impl.TeamBlue || receipt.RevealAt != 1001 || receipt.Now != 1001 || receipt.Fields != 3 || receipt.Revision != 9 {
		t.Fatalf("Reveal(event-b) = %+v, want three visible fields at revision 9", receipt)
	}
	if _, err := board.QueueReveal("event-a"); !errors.Is(err, impl.ErrAlreadyRevealed) {
		t.Fatalf("QueueReveal after the reveal = %v, want ErrAlreadyRevealed", err)
	}
	stats := board.Stats()
	if stats.Events != 2 || stats.Pending != 0 || stats.Revealed != 2 || stats.Queued != 2 || stats.Reveals != 2 || stats.Rejected != 2 || stats.Revision != 9 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want two reveals and two rejections", stats)
	}
}

func TestBeginRevealCommitsAtomically(t *testing.T) {
	board := newSpectatorBoard(t, testSpectatorConfig())
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	if err := board.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	queueReveal(t, board, "event-a")
	ticket, err := board.BeginReveal("event-a")
	if err != nil {
		t.Fatalf("BeginReveal(event-a): %v", err)
	}
	if ticket.EventID != "event-a" || ticket.Team != impl.TeamRed || ticket.RevealAt != 1000 || ticket.Revision != 4 {
		t.Fatalf("BeginReveal(event-a) = %+v, want team red at reveal 1000 and revision 4", ticket)
	}
	if got := board.Revision(); got != 4 {
		t.Fatalf("Revision() after preparing = %d, want 4", got)
	}
	receipt, err := board.CommitReveal(ticket)
	if err != nil {
		t.Fatalf("CommitReveal(event-a): %v", err)
	}
	if receipt.Fields != 3 || receipt.Revision != 5 {
		t.Fatalf("CommitReveal(event-a) = %+v, want three fields at revision 5", receipt)
	}
	if _, err := board.BeginReveal("event-a"); !errors.Is(err, impl.ErrNotPending) {
		t.Fatalf("BeginReveal after the reveal = %v, want ErrNotPending", err)
	}
	addSpectatorEvent(t, board, "event-b", "equipment", impl.TeamBlue, 996)
	queueReveal(t, board, "event-b")
	if err := board.SetNow(1001); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	second, err := board.BeginReveal("event-b")
	if err != nil {
		t.Fatalf("BeginReveal(event-b): %v", err)
	}
	if err := board.AbortReveal(second); err != nil {
		t.Fatalf("AbortReveal: %v", err)
	}
	if _, err := board.CommitReveal(second); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitReveal after abort = %v, want ErrTicketUnknown", err)
	}
	if _, err := board.CommitReveal(ticket); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitReveal twice = %v, want ErrTicketUnknown", err)
	}
	second, err = board.BeginReveal("event-b")
	if err != nil {
		t.Fatalf("second BeginReveal(event-b): %v", err)
	}
	receipt, err = board.CommitReveal(second)
	if err != nil {
		t.Fatalf("second CommitReveal(event-b): %v", err)
	}
	if receipt.Revision != 9 {
		t.Fatalf("second CommitReveal(event-b) = %+v, want revision 9", receipt)
	}
	stats := board.Stats()
	if stats.Events != 2 || stats.Pending != 0 || stats.Revealed != 2 || stats.Queued != 2 || stats.Reveals != 2 || stats.Rejected != 3 || stats.Revision != 9 {
		t.Fatalf("Stats() = %+v, want two reveals and three rejections", stats)
	}
}

func TestAddSpectatorEventRejectsInvalidInput(t *testing.T) {
	board := newSpectatorBoard(t, testSpectatorConfig())
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	if _, err := board.AddEvent("event-a", "position", impl.TeamRed, 995); !errors.Is(err, impl.ErrEventExists) {
		t.Fatalf("duplicate AddEvent = %v, want ErrEventExists", err)
	}
	if _, err := board.AddEvent("", "position", impl.TeamRed, 995); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEvent with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddEvent("event-b", "", impl.TeamRed, 995); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEvent with an empty kind = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddEvent("event-c", "position", "green", 995); !errors.Is(err, impl.ErrTeamUnknown) {
		t.Fatalf("AddEvent with an unknown team = %v, want ErrTeamUnknown", err)
	}
	if _, err := board.AddEvent("event-d", "position", impl.TeamRed, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEvent at the clock origin = %v, want ErrInvalidArgument", err)
	}
	addSpectatorEvent(t, board, "event-e", "position", impl.TeamRed, 100)
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	stats := board.Stats()
	if stats.Events != 2 || stats.Rejected != 5 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want two events and five rejections", stats)
	}
}

func TestSelectPerspectiveRejectsUnknownTeam(t *testing.T) {
	board := newSpectatorBoard(t, testSpectatorConfig())
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	if _, err := board.SelectPerspective("event-x", impl.TeamRed); !errors.Is(err, impl.ErrEventUnknown) {
		t.Fatalf("SelectPerspective on an unknown event = %v, want ErrEventUnknown", err)
	}
	if _, err := board.SelectPerspective("event-a", "green"); !errors.Is(err, impl.ErrTeamUnknown) {
		t.Fatalf("SelectPerspective with an unknown team = %v, want ErrTeamUnknown", err)
	}
	if _, err := board.SelectPerspective("event-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SelectPerspective with an empty team = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.SelectPerspective("event-a", impl.TeamBlue); err != nil {
		t.Fatalf("SelectPerspective(event-a): %v", err)
	}
	changed, err := board.SelectPerspective("event-a", impl.TeamRed)
	if err != nil {
		t.Fatalf("second SelectPerspective(event-a): %v", err)
	}
	if changed.Team != impl.TeamRed || changed.Generation != 2 || changed.Revision != 4 {
		t.Fatalf("second SelectPerspective(event-a) = %+v, want team red at generation 2 and revision 4", changed)
	}
	stats := board.Stats()
	if stats.Rejected != 3 || stats.Revision != 4 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and revision 4", stats)
	}
}

func TestQueueAndRevealRejectInvalidRequest(t *testing.T) {
	board := newSpectatorBoard(t, testSpectatorConfig())
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	addSpectatorEvent(t, board, "event-b", "position", impl.TeamBlue, 996)
	if _, err := board.Reveal("event-a"); !errors.Is(err, impl.ErrNotPending) {
		t.Fatalf("Reveal of an event that was never queued = %v, want ErrNotPending", err)
	}
	queueReveal(t, board, "event-a")
	if _, err := board.QueueReveal("event-a"); !errors.Is(err, impl.ErrAlreadyPending) {
		t.Fatalf("duplicate QueueReveal = %v, want ErrAlreadyPending", err)
	}
	if _, err := board.Reveal("event-a"); !errors.Is(err, impl.ErrTooEarly) {
		t.Fatalf("Reveal before the reveal time = %v, want ErrTooEarly", err)
	}
	if _, err := board.QueueReveal("event-x"); !errors.Is(err, impl.ErrEventUnknown) {
		t.Fatalf("QueueReveal on an unknown event = %v, want ErrEventUnknown", err)
	}
	startSpectatorStream(t, board, 5)
	if _, err := board.QueueReveal("event-b"); !errors.Is(err, impl.ErrStaleStream) {
		t.Fatalf("QueueReveal of an event from an older stream = %v, want ErrStaleStream", err)
	}
	stats := board.Stats()
	if stats.Events != 2 || stats.Pending != 1 || stats.Revealed != 0 || stats.Queued != 1 || stats.Rejected != 5 || stats.Revision != 5 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one pending entry and five rejections", stats)
	}
}

func TestEventAndPendingCapacity(t *testing.T) {
	cfg := impl.SpectatorConfig{
		MaxEvents:   4,
		MaxPending:  2,
		SweepBudget: 2,
	}
	board := newSpectatorBoard(t, cfg)
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	addSpectatorEvent(t, board, "event-b", "equipment", impl.TeamBlue, 996)
	addSpectatorEvent(t, board, "event-c", "cooldown", impl.TeamRed, 997)
	addSpectatorEvent(t, board, "event-d", "direction", impl.TeamBlue, 998)
	if _, err := board.AddEvent("event-e", "resources", impl.TeamRed, 999); !errors.Is(err, impl.ErrEventLimit) {
		t.Fatalf("AddEvent beyond the event capacity = %v, want ErrEventLimit", err)
	}
	if err := board.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	queueReveal(t, board, "event-a")
	queueReveal(t, board, "event-b")
	if _, err := board.QueueReveal("event-c"); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("QueueReveal beyond the pending capacity = %v, want ErrPendingLimit", err)
	}
	if err := board.SetNow(1001); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	if _, err := board.Reveal("event-a"); err != nil {
		t.Fatalf("Reveal(event-a): %v", err)
	}
	if _, err := board.Reveal("event-b"); err != nil {
		t.Fatalf("Reveal(event-b): %v", err)
	}
	queueReveal(t, board, "event-c")
	queueReveal(t, board, "event-d")
	if got := board.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() = %d, want the capacity refilled to 2", got)
	}
	stats := board.Stats()
	if stats.Events != 4 || stats.Pending != 2 || stats.Revealed != 2 || stats.Queued != 4 || stats.Reveals != 2 || stats.Rejected != 2 || stats.Revision != 13 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want four events, two reveals and two rejections", stats)
	}
}

func TestReconcileStaysWithinBudget(t *testing.T) {
	cfg := testSpectatorConfig()
	cfg.SweepBudget = 2
	board := newSpectatorBoard(t, cfg)
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	addSpectatorEvent(t, board, "event-b", "equipment", impl.TeamBlue, 996)
	addSpectatorEvent(t, board, "event-c", "cooldown", impl.TeamRed, 997)
	if err := board.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	queueReveal(t, board, "event-a")
	queueReveal(t, board, "event-b")
	report, err := board.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if report.Events != 3 || report.Pending != 2 || report.Revealed != 0 || report.Examined != 2 || report.BudgetLeft != 0 || report.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want three events and two pending entries over a two entry pass", report)
	}
	if report.Generation != 1 {
		t.Fatalf("Reconcile generation = %d, want 1", report.Generation)
	}
	again, err := board.Reconcile()
	if err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	if again != report {
		t.Fatalf("second Reconcile = %+v, want the same report %+v", again, report)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if _, err := board.Reveal("event-a"); err != nil {
		t.Fatalf("Reveal: %v", err)
	}
	after, err := board.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile after the reveal: %v", err)
	}
	if after.Events != 3 || after.Pending != 1 || after.Revealed != 1 || after.Examined != 1 || after.BudgetLeft != 1 || after.Mismatched != 0 {
		t.Fatalf("Reconcile after the reveal = %+v, want one pending entry and one entry of budget left", after)
	}
	stats := board.Stats()
	if stats.Audits != 3 || stats.Queued != 2 || stats.Reveals != 1 || stats.Pending != 1 || stats.Revealed != 1 || stats.Revision != 8 {
		t.Fatalf("Stats() = %+v, want three audits and one reveal", stats)
	}
}

func TestSnapshotRoundTripKeepsPending(t *testing.T) {
	cfg := testSpectatorConfig()
	board := newSpectatorBoard(t, cfg)
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	addSpectatorEvent(t, board, "event-b", "equipment", impl.TeamBlue, 996)
	if _, err := board.SelectPerspective("event-a", impl.TeamBlue); err != nil {
		t.Fatalf("SelectPerspective(event-a): %v", err)
	}
	if _, err := board.SelectPerspective("event-b", impl.TeamRed); err != nil {
		t.Fatalf("SelectPerspective(event-b): %v", err)
	}
	if err := board.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	queueReveal(t, board, "event-a")
	queueReveal(t, board, "event-b")
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSpectatorBoard(impl.SpectatorConfig{MaxEvents: 2, MaxPending: 2, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Now(); got != 1000 {
		t.Fatalf("Now() after restore = %d, want 1000", got)
	}
	stream, ok := fresh.Stream()
	if !ok || stream.Generation != 1 || stream.Delay != 5 || stream.StartedAt != 0 {
		t.Fatalf("Stream() after restore = %+v/%v, want stream 1 with delay 5", stream, ok)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 8 {
		t.Fatalf("Revision() after restore = %d, want 8", got)
	}
	if got := fresh.Events(); len(got) != 2 {
		t.Fatalf("Events() after restore = %+v, want two events", got)
	}
	pending := fresh.PendingReveals()
	if len(pending) != 2 || pending[0].EventID != "event-a" || pending[1].EventID != "event-b" {
		t.Fatalf("PendingReveals() after restore = %+v, want event-a then event-b", pending)
	}
	if pending[0].Team != impl.TeamBlue || pending[0].RevealAt != 1000 || pending[1].Team != impl.TeamRed || pending[1].RevealAt != 1001 {
		t.Fatalf("PendingReveals() after restore = %+v, want the recorded teams and reveal times", pending)
	}
	firstView, ok := fresh.Perspective("event-a")
	if !ok || firstView.Team != impl.TeamBlue || firstView.Generation != 1 {
		t.Fatalf("Perspective(event-a) after restore = %+v/%v, want team blue at generation 1", firstView, ok)
	}
	receipt, err := fresh.Reveal("event-a")
	if err != nil {
		t.Fatalf("Reveal(event-a) after restore: %v", err)
	}
	if receipt.Team != impl.TeamBlue || receipt.Fields != 2 || receipt.Revision != 9 {
		t.Fatalf("Reveal(event-a) after restore = %+v, want two visible fields at revision 9", receipt)
	}
	if err := fresh.SetNow(1001); err != nil {
		t.Fatalf("SetNow after restore: %v", err)
	}
	receipt, err = fresh.Reveal("event-b")
	if err != nil {
		t.Fatalf("Reveal(event-b) after restore: %v", err)
	}
	if receipt.Team != impl.TeamRed || receipt.Fields != 2 || receipt.Revision != 11 {
		t.Fatalf("Reveal(event-b) after restore = %+v, want two visible fields at revision 11", receipt)
	}
	addSpectatorEvent(t, fresh, "event-c", "direction", impl.TeamRed, 998)
	queued := queueReveal(t, fresh, "event-c")
	if queued.RevealAt != 1003 || queued.Team != impl.TeamRed || queued.Revision != 13 {
		t.Fatalf("QueueReveal(event-c) after restore = %+v, want reveal at 1003 at revision 13", queued)
	}
	stats := fresh.Stats()
	if stats.Events != 3 || stats.Pending != 1 || stats.Revealed != 2 || stats.Queued != 3 || stats.Reveals != 2 || stats.Rejected != 0 || stats.Revision != 13 || stats.Generation != 1 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters plus the later operations", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newSpectatorBoard(t, testSpectatorConfig())
	startSpectatorStream(t, board, 5)
	addSpectatorEvent(t, board, "event-a", "position", impl.TeamRed, 995)
	if err := board.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	queueReveal(t, board, "event-a")
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-spectator-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := board.PendingCount(); got != 1 {
			t.Fatalf("PendingCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := board.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
		if got := board.Revision(); got != 4 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 4", i, got)
		}
		if got := board.Now(); got != 1000 {
			t.Fatalf("Now() after rejected payload %d = %d, want 1000", i, got)
		}
	}
	if _, err := board.Reveal("event-a"); err != nil {
		t.Fatalf("Reveal after the rejected payloads: %v", err)
	}
	stats := board.Stats()
	if stats.Events != 1 || stats.Pending != 0 || stats.Revealed != 1 || stats.Queued != 1 || stats.Reveals != 1 || stats.Rejected != 0 || stats.Revision != 5 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live board untouched", stats)
	}
}

func TestParallelEventsQueueIndependently(t *testing.T) {
	cfg := testSpectatorConfig()
	cfg.MaxEvents = 8
	cfg.MaxPending = 8
	board := newSpectatorBoard(t, cfg)
	startSpectatorStream(t, board, 5)
	if err := board.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			eventID := fmt.Sprintf("event-%d", i)
			if _, err := board.AddEvent(eventID, "position", impl.TeamRed, uint64(995+i)); err != nil {
				failures <- fmt.Errorf("AddEvent(%s): %w", eventID, err)
				return
			}
			if _, err := board.QueueReveal(eventID); err != nil {
				failures <- fmt.Errorf("QueueReveal(%s): %w", eventID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel event: %v", err)
	}
	if got := board.Events(); len(got) != 6 {
		t.Fatalf("Events() = %+v, want six events", got)
	}
	if got := board.PendingCount(); got != 6 {
		t.Fatalf("PendingCount() = %d, want 6", got)
	}
	for index := 0; index < 6; index++ {
		eventID := fmt.Sprintf("event-%d", index)
		pending, ok := board.Pending(eventID)
		if !ok || pending.Team != impl.TeamRed || pending.RevealAt != uint64(1000+index) {
			t.Fatalf("Pending(%s) = %+v/%v, want team red with reveal at %d", eventID, pending, ok, 1000+index)
		}
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := board.Revision(); got != 14 {
		t.Fatalf("Revision() = %d, want 14 after one stream, a clock move, six events and six queues", got)
	}
	stats := board.Stats()
	if stats.Events != 6 || stats.Pending != 6 || stats.Queued != 6 || stats.Rejected != 0 || stats.Revision != 14 {
		t.Fatalf("Stats() = %+v, want six independent pending events", stats)
	}
	if err := board.SetNow(1010); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	for index := 0; index < 6; index++ {
		if _, err := board.Reveal(fmt.Sprintf("event-%d", index)); err != nil {
			t.Fatalf("Reveal(event-%d): %v", index, err)
		}
	}
	stats = board.Stats()
	if stats.Pending != 0 || stats.Revealed != 6 || stats.Reveals != 6 || stats.Revision != 21 {
		t.Fatalf("Stats() after the reveals = %+v, want six reveals", stats)
	}
}
