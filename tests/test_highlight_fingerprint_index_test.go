package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-highlight-fingerprint-index"
)

func testHighlightConfig() impl.HighlightConfig {
	return impl.HighlightConfig{
		MaxReplays:         8,
		MaxEventsPerReplay: 8,
		MaxFingerprints:    6,
		SweepBudget:        3,
	}
}

func newHighlightIndex(t *testing.T, cfg impl.HighlightConfig) *impl.HighlightIndex {
	t.Helper()
	return impl.NewHighlightIndex(cfg)
}

func loadReplay(t *testing.T, index *impl.HighlightIndex, replayID string) impl.ReplayView {
	t.Helper()
	view, err := index.LoadReplay(replayID)
	if err != nil {
		t.Fatalf("LoadReplay(%s): %v", replayID, err)
	}
	return view
}

func addReplayEvent(t *testing.T, index *impl.HighlightIndex, replayID, kind string, at uint64) impl.EventView {
	t.Helper()
	replay, ok := index.Replay(replayID)
	if !ok {
		t.Fatalf("Replay(%s) is missing", replayID)
	}
	event, err := index.AddEvent(replayID, kind, at, replay.Generation)
	if err != nil {
		t.Fatalf("AddEvent(%s, %s, %d): %v", replayID, kind, at, err)
	}
	return event
}

func clipHighlight(t *testing.T, index *impl.HighlightIndex, replayID, kind string, window int) impl.ClipView {
	t.Helper()
	clip, err := index.Clip(replayID, kind, window)
	if err != nil {
		t.Fatalf("Clip(%s, %s, %d): %v", replayID, kind, window, err)
	}
	return clip
}

func TestNewHighlightIndexStartsEmpty(t *testing.T) {
	cfg := testHighlightConfig()
	index := newHighlightIndex(t, cfg)
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh index", got)
	}
	if got := index.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh index", got)
	}
	if _, ok := index.Replay("replay-a"); ok {
		t.Fatal("Replay reported a replay that was never loaded")
	}
	if got := index.Replays(); len(got) != 0 {
		t.Fatalf("Replays() = %+v, want none", got)
	}
	if _, ok := index.ClipByID("clip-a"); ok {
		t.Fatal("ClipByID reported a clip that was never created")
	}
	if got := index.Clips(); len(got) != 0 {
		t.Fatalf("Clips() = %+v, want none", got)
	}
	if _, ok := index.Fingerprint("fingerprint-a"); ok {
		t.Fatal("Fingerprint reported a fingerprint that was never indexed")
	}
	if got := index.Fingerprints(); len(got) != 0 {
		t.Fatalf("Fingerprints() = %+v, want none", got)
	}
	if _, ok := index.Lookup("fingerprint-a"); ok {
		t.Fatal("Lookup reported a fingerprint that was never indexed")
	}
	if got := index.Events("replay-a"); len(got) != 0 {
		t.Fatalf("Events(replay-a) = %+v, want none", got)
	}
	stats := index.Stats()
	if stats.Replays != 0 || stats.Events != 0 || stats.Clips != 0 || stats.Fingerprints != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty index at generation 1", stats)
	}
	replay := loadReplay(t, index, "replay-a")
	if replay.ReplayID != "replay-a" || replay.Events != 0 || replay.Generation != 1 || replay.Revision != 1 {
		t.Fatalf("LoadReplay = %+v, want an empty replay at generation 1 and revision 1", replay)
	}
	event := addReplayEvent(t, index, "replay-a", "position", 1200)
	if event.ReplayID != "replay-a" || event.Kind != "position" || event.At != 1200 || event.Sequence != 1 || event.ReplayGeneration != 2 || event.Revision != 2 {
		t.Fatalf("AddEvent = %+v, want a position event at generation 2 and revision 2", event)
	}
	stored, ok := index.Replay("replay-a")
	if !ok || stored.Events != 1 || stored.Generation != 2 || stored.Revision != 2 {
		t.Fatalf("Replay(replay-a) = %+v/%v, want one event at generation 2", stored, ok)
	}
	events := index.Events("replay-a")
	if len(events) != 1 || events[0].Kind != "position" || events[0].At != 1200 {
		t.Fatalf("Events(replay-a) = %+v, want the position event", events)
	}
	stats = index.Stats()
	if stats.Replays != 1 || stats.Events != 1 || stats.Revision != 2 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want one replay with one event", stats)
	}
}

func TestConfigureHighlightBoundsAndShrink(t *testing.T) {
	index := newHighlightIndex(t, testHighlightConfig())
	loadReplay(t, index, "replay-a")
	loadReplay(t, index, "replay-b")
	addReplayEvent(t, index, "replay-a", "position", 1200)
	addReplayEvent(t, index, "replay-b", "equipment", 1300)
	clipHighlight(t, index, "replay-a", "position", 5)
	clipHighlight(t, index, "replay-b", "equipment", 5)
	narrow := impl.HighlightConfig{
		MaxReplays:         2,
		MaxEventsPerReplay: 1,
		MaxFingerprints:    1,
		SweepBudget:        1,
	}
	if err := index.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := index.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := index.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7 after two loads, two appends, two clips and one configuration", got)
	}
	if got := index.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 because configuration leaves the generation alone", got)
	}
	if got := index.Replays(); len(got) != 2 {
		t.Fatalf("Replays() = %+v, want the two existing replays preserved", got)
	}
	if got := index.Clips(); len(got) != 2 {
		t.Fatalf("Clips() = %+v, want the two existing clips preserved", got)
	}
	if got := index.Fingerprints(); len(got) != 2 {
		t.Fatalf("Fingerprints() = %+v, want the two existing fingerprints preserved", got)
	}
	if _, err := index.LoadReplay("replay-c"); !errors.Is(err, impl.ErrReplayLimit) {
		t.Fatalf("LoadReplay beyond the narrowed bound = %v, want ErrReplayLimit", err)
	}
	replay, _ := index.Replay("replay-a")
	if _, err := index.AddEvent("replay-a", "equipment", 1300, replay.Generation); !errors.Is(err, impl.ErrEventLimit) {
		t.Fatalf("AddEvent beyond the narrowed bound = %v, want ErrEventLimit", err)
	}
	if _, err := index.Clip("replay-a", "position", 10); !errors.Is(err, impl.ErrFingerprintLimit) {
		t.Fatalf("Clip beyond the narrowed fingerprint bound = %v, want ErrFingerprintLimit", err)
	}
	stats := index.Stats()
	if stats.Replays != 2 || stats.Events != 2 || stats.Clips != 2 || stats.Fingerprints != 2 || stats.Rejected != 3 || stats.Revision != 7 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two replays, two clips and three rejections", stats)
	}
}

func TestConfigureRejectsInvalidHighlightBounds(t *testing.T) {
	cfg := testHighlightConfig()
	index := newHighlightIndex(t, cfg)
	cases := []struct {
		name string
		cfg  impl.HighlightConfig
	}{
		{"zero replays", impl.HighlightConfig{MaxReplays: 0, MaxEventsPerReplay: 2, MaxFingerprints: 2, SweepBudget: 2}},
		{"negative events", impl.HighlightConfig{MaxReplays: 2, MaxEventsPerReplay: -1, MaxFingerprints: 2, SweepBudget: 2}},
		{"zero fingerprints", impl.HighlightConfig{MaxReplays: 2, MaxEventsPerReplay: 2, MaxFingerprints: 0, SweepBudget: 2}},
		{"negative budget", impl.HighlightConfig{MaxReplays: 2, MaxEventsPerReplay: 2, MaxFingerprints: 2, SweepBudget: -3}},
	}
	for _, testCase := range cases {
		if err := index.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := index.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxReplays = 12
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after configuration", got)
	}
}

func TestLoadReplayAndAddEvents(t *testing.T) {
	index := newHighlightIndex(t, testHighlightConfig())
	loadReplay(t, index, "replay-a")
	loadReplay(t, index, "replay-b")
	replays := index.Replays()
	if len(replays) != 2 || replays[0].ReplayID != "replay-a" || replays[1].ReplayID != "replay-b" {
		t.Fatalf("Replays() = %+v, want replay-a and replay-b", replays)
	}
	first := addReplayEvent(t, index, "replay-a", "position", 1200)
	second := addReplayEvent(t, index, "replay-a", "equipment", 1300)
	third := addReplayEvent(t, index, "replay-b", "position", 800)
	if first.Revision != 3 || second.Revision != 4 || third.Revision != 5 {
		t.Fatalf("event revisions = %d, %d, %d, want 3, 4, 5", first.Revision, second.Revision, third.Revision)
	}
	if second.ReplayGeneration != 3 || third.ReplayGeneration != 2 {
		t.Fatalf("event generations = %d and %d, want 3 and 2", second.ReplayGeneration, third.ReplayGeneration)
	}
	events := index.Events("replay-a")
	if len(events) != 2 || events[0].Kind != "position" || events[1].Kind != "equipment" || events[0].At != 1200 || events[1].At != 1300 {
		t.Fatalf("Events(replay-a) = %+v, want position then equipment", events)
	}
	replay, ok := index.Replay("replay-a")
	if !ok || replay.Events != 2 || replay.Generation != 3 || replay.Revision != 4 {
		t.Fatalf("Replay(replay-a) = %+v/%v, want two events at generation 3 and revision 4", replay, ok)
	}
	stats := index.Stats()
	if stats.Replays != 2 || stats.Events != 3 || stats.Clips != 0 || stats.Fingerprints != 0 || stats.Generation != 1 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two replays and three events", stats)
	}
}

func TestClipDeduplicatesByFingerprint(t *testing.T) {
	index := newHighlightIndex(t, testHighlightConfig())
	loadReplay(t, index, "replay-a")
	addReplayEvent(t, index, "replay-a", "position", 1200)
	first := clipHighlight(t, index, "replay-a", "position", 5)
	if first.Kind != "position" || first.Window != 5 || first.Start != 1195 || first.End != 1200 || first.Events != 1 || first.Fingerprint == "" || first.Revision != 3 {
		t.Fatalf("Clip = %+v, want a position window [1195, 1200] at revision 3", first)
	}
	if _, ok := index.Lookup(first.Fingerprint); !ok {
		t.Fatalf("Lookup(%s) missed the accepted clip", first.Fingerprint)
	}
	if _, err := index.Clip("replay-a", "position", 5); !errors.Is(err, impl.ErrFingerprintExists) {
		t.Fatalf("duplicate Clip = %v, want ErrFingerprintExists", err)
	}
	loadReplay(t, index, "replay-b")
	addReplayEvent(t, index, "replay-b", "position", 800)
	if _, err := index.Clip("replay-b", "position", 5); !errors.Is(err, impl.ErrFingerprintExists) {
		t.Fatalf("Clip with the same fingerprint on another replay = %v, want ErrFingerprintExists", err)
	}
	addReplayEvent(t, index, "replay-b", "equipment", 900)
	second := clipHighlight(t, index, "replay-b", "equipment", 5)
	if second.Fingerprint == first.Fingerprint {
		t.Fatalf("two different event kinds produced the same fingerprint %s", second.Fingerprint)
	}
	if second.ReplayID != "replay-b" || second.Kind != "equipment" || second.Start != 895 || second.End != 900 || second.Revision != 7 {
		t.Fatalf("second Clip = %+v, want an equipment window [895, 900] at revision 7", second)
	}
	if got := index.Clips(); len(got) != 2 {
		t.Fatalf("Clips() = %+v, want two canonical clips", got)
	}
	if got := index.Fingerprints(); len(got) != 2 {
		t.Fatalf("Fingerprints() = %+v, want two indexed fingerprints", got)
	}
	looked, ok := index.Lookup(second.Fingerprint)
	if !ok || looked.ClipID != second.ClipID || looked.ReplayID != "replay-b" {
		t.Fatalf("Lookup(second) = %+v/%v, want the replay-b equipment clip", looked, ok)
	}
	stats := index.Stats()
	if stats.Replays != 2 || stats.Events != 3 || stats.Clips != 2 || stats.Fingerprints != 2 || stats.Rejected != 2 || stats.Revision != 7 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two clips and two deduplicated attempts", stats)
	}
}

func TestLookupAndExportCanonicalClip(t *testing.T) {
	index := newHighlightIndex(t, testHighlightConfig())
	loadReplay(t, index, "replay-a")
	addReplayEvent(t, index, "replay-a", "position", 1200)
	addReplayEvent(t, index, "replay-a", "equipment", 1300)
	clip := clipHighlight(t, index, "replay-a", "position", 5)
	looked, ok := index.Lookup(clip.Fingerprint)
	if !ok || looked.ClipID != clip.ClipID || looked.ReplayID != "replay-a" || looked.Events != 1 || looked.Revision != 4 {
		t.Fatalf("Lookup = %+v/%v, want the canonical position clip at revision 4", looked, ok)
	}
	indexed, ok := index.Fingerprint(clip.Fingerprint)
	if !ok || indexed.ClipID != clip.ClipID || indexed.ClipEvents != 1 || indexed.Generation != 2 || indexed.Revision != 4 {
		t.Fatalf("Fingerprint = %+v/%v, want the clip entry at generation 2 and revision 4", indexed, ok)
	}
	receipt, err := index.Export(clip.Fingerprint, 2)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if receipt.Fingerprint != clip.Fingerprint || receipt.ClipID != clip.ClipID || receipt.ReplayID != "replay-a" || receipt.Kind != "position" || receipt.Window != 5 || receipt.Events != 1 || receipt.Revision != 4 {
		t.Fatalf("Export = %+v, want the canonical position clip", receipt)
	}
	if _, err := index.Export(clip.Fingerprint, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Export with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if _, err := index.Export("fingerprint-x", 2); !errors.Is(err, impl.ErrFingerprintUnknown) {
		t.Fatalf("Export of an unknown fingerprint = %v, want ErrFingerprintUnknown", err)
	}
	if _, ok := index.Lookup("fingerprint-x"); ok {
		t.Fatal("Lookup reported an unknown fingerprint as a hit")
	}
	if got := index.Revision(); got != 4 {
		t.Fatalf("Revision() after exports = %d, want 4 because exports change nothing", got)
	}
	stats := index.Stats()
	if stats.Exported != 1 || stats.Rejected != 2 || stats.Clips != 1 || stats.Fingerprints != 1 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one export and two rejections", stats)
	}
}

func TestBeginExportCommitsAtomically(t *testing.T) {
	index := newHighlightIndex(t, testHighlightConfig())
	loadReplay(t, index, "replay-a")
	addReplayEvent(t, index, "replay-a", "position", 1200)
	clip := clipHighlight(t, index, "replay-a", "position", 5)
	ticket, err := index.BeginExport(clip.Fingerprint, 2)
	if err != nil {
		t.Fatalf("BeginExport: %v", err)
	}
	if ticket.Fingerprint != clip.Fingerprint || ticket.ClipID != clip.ClipID || ticket.Generation != 2 || ticket.Revision != 3 {
		t.Fatalf("BeginExport = %+v, want the clip handle at generation 2 and revision 3", ticket)
	}
	if got := index.Revision(); got != 3 {
		t.Fatalf("Revision() after preparing = %d, want 3", got)
	}
	receipt, err := index.CommitExport(ticket)
	if err != nil {
		t.Fatalf("CommitExport: %v", err)
	}
	if receipt.ClipID != clip.ClipID || receipt.Revision != 3 {
		t.Fatalf("CommitExport = %+v, want the canonical clip at revision 3", receipt)
	}
	second, err := index.BeginExport(clip.Fingerprint, 2)
	if err != nil {
		t.Fatalf("second BeginExport: %v", err)
	}
	if err := index.AbortExport(second); err != nil {
		t.Fatalf("AbortExport: %v", err)
	}
	if _, err := index.CommitExport(second); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitExport after abort = %v, want ErrTicketUnknown", err)
	}
	if _, err := index.CommitExport(ticket); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitExport twice = %v, want ErrTicketUnknown", err)
	}
	if _, err := index.BeginExport(clip.Fingerprint, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("BeginExport with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if _, err := index.BeginExport("fingerprint-x", 2); !errors.Is(err, impl.ErrFingerprintUnknown) {
		t.Fatalf("BeginExport of an unknown fingerprint = %v, want ErrFingerprintUnknown", err)
	}
	stats := index.Stats()
	if stats.Exported != 1 || stats.Rejected != 4 || stats.Revision != 3 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one export and four rejections", stats)
	}
}

func TestLoadReplayAndAddEventRejectInvalidInput(t *testing.T) {
	index := newHighlightIndex(t, testHighlightConfig())
	loadReplay(t, index, "replay-a")
	if _, err := index.LoadReplay("replay-a"); !errors.Is(err, impl.ErrReplayExists) {
		t.Fatalf("duplicate LoadReplay = %v, want ErrReplayExists", err)
	}
	if _, err := index.LoadReplay(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("LoadReplay with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.AddEvent("replay-x", "position", 1200, 1); !errors.Is(err, impl.ErrReplayUnknown) {
		t.Fatalf("AddEvent on an unknown replay = %v, want ErrReplayUnknown", err)
	}
	if _, err := index.AddEvent("replay-a", "", 1200, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEvent with an empty kind = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.AddEvent("replay-a", "position", 0, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEvent at the clock origin = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.AddEvent("replay-a", "position", 1200, 2); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("AddEvent with a stale generation = %v, want ErrStaleGeneration", err)
	}
	addReplayEvent(t, index, "replay-a", "position", 1200)
	stats := index.Stats()
	if stats.Replays != 1 || stats.Events != 1 || stats.Rejected != 6 || stats.Revision != 2 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want one replay, one event and six rejections", stats)
	}
}

func TestAddEventRejectsStaleAndUnordered(t *testing.T) {
	index := newHighlightIndex(t, testHighlightConfig())
	loadReplay(t, index, "replay-a")
	addReplayEvent(t, index, "replay-a", "position", 1200)
	if _, err := index.AddEvent("replay-a", "equipment", 1100, 2); !errors.Is(err, impl.ErrTimeOrder) {
		t.Fatalf("AddEvent before the last event = %v, want ErrTimeOrder", err)
	}
	if _, err := index.AddEvent("replay-a", "equipment", 1200, 2); !errors.Is(err, impl.ErrTimeOrder) {
		t.Fatalf("AddEvent at the last event time = %v, want ErrTimeOrder", err)
	}
	if _, err := index.AddEvent("replay-a", "equipment", 1300, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("AddEvent with a stale generation = %v, want ErrStaleGeneration", err)
	}
	addReplayEvent(t, index, "replay-a", "equipment", 1300)
	events := index.Events("replay-a")
	if len(events) != 2 || events[0].At != 1200 || events[1].At != 1300 || events[1].ReplayGeneration != 3 {
		t.Fatalf("Events(replay-a) = %+v, want events at 1200 and 1300 at generation 3", events)
	}
	stats := index.Stats()
	if stats.Events != 2 || stats.Rejected != 3 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two events and three rejections", stats)
	}
}

func TestClipRejectsInvalidRequest(t *testing.T) {
	index := newHighlightIndex(t, testHighlightConfig())
	loadReplay(t, index, "replay-a")
	addReplayEvent(t, index, "replay-a", "position", 1200)
	if _, err := index.Clip("replay-x", "position", 5); !errors.Is(err, impl.ErrReplayUnknown) {
		t.Fatalf("Clip on an unknown replay = %v, want ErrReplayUnknown", err)
	}
	if _, err := index.Clip("replay-a", "", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Clip with an empty kind = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Clip("replay-a", "position", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Clip with a zero window = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Clip("replay-a", "position", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Clip with a negative window = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Clip("replay-a", "equipment", 5); !errors.Is(err, impl.ErrEventMissing) {
		t.Fatalf("Clip with no anchor event = %v, want ErrEventMissing", err)
	}
	clipHighlight(t, index, "replay-a", "position", 5)
	if _, err := index.Clip("replay-a", "position", 5); !errors.Is(err, impl.ErrFingerprintExists) {
		t.Fatalf("duplicate Clip = %v, want ErrFingerprintExists", err)
	}
	stats := index.Stats()
	if stats.Clips != 1 || stats.Fingerprints != 1 || stats.Rejected != 6 || stats.Revision != 3 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one clip and six rejections", stats)
	}
}

func TestReplayAndEventCapacity(t *testing.T) {
	cfg := impl.HighlightConfig{
		MaxReplays:         2,
		MaxEventsPerReplay: 2,
		MaxFingerprints:    2,
		SweepBudget:        2,
	}
	index := newHighlightIndex(t, cfg)
	loadReplay(t, index, "replay-a")
	loadReplay(t, index, "replay-b")
	if _, err := index.LoadReplay("replay-c"); !errors.Is(err, impl.ErrReplayLimit) {
		t.Fatalf("LoadReplay beyond the replay capacity = %v, want ErrReplayLimit", err)
	}
	addReplayEvent(t, index, "replay-a", "position", 1200)
	addReplayEvent(t, index, "replay-a", "equipment", 1300)
	replay, _ := index.Replay("replay-a")
	if _, err := index.AddEvent("replay-a", "cooldown", 1400, replay.Generation); !errors.Is(err, impl.ErrEventLimit) {
		t.Fatalf("AddEvent beyond the replay event capacity = %v, want ErrEventLimit", err)
	}
	clipHighlight(t, index, "replay-a", "position", 5)
	clipHighlight(t, index, "replay-a", "equipment", 5)
	addReplayEvent(t, index, "replay-b", "position", 800)
	if _, err := index.Clip("replay-b", "position", 5); !errors.Is(err, impl.ErrFingerprintExists) {
		t.Fatalf("Clip with an existing fingerprint = %v, want ErrFingerprintExists", err)
	}
	addReplayEvent(t, index, "replay-b", "direction", 900)
	if _, err := index.Clip("replay-b", "direction", 5); !errors.Is(err, impl.ErrFingerprintLimit) {
		t.Fatalf("Clip beyond the fingerprint capacity = %v, want ErrFingerprintLimit", err)
	}
	stats := index.Stats()
	if stats.Replays != 2 || stats.Events != 4 || stats.Clips != 2 || stats.Fingerprints != 2 || stats.Rejected != 4 || stats.Revision != 8 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two replays, two clips and four rejections", stats)
	}
}

func TestReconcileStaysWithinBudget(t *testing.T) {
	cfg := testHighlightConfig()
	cfg.SweepBudget = 2
	index := newHighlightIndex(t, cfg)
	loadReplay(t, index, "replay-a")
	addReplayEvent(t, index, "replay-a", "position", 1200)
	addReplayEvent(t, index, "replay-a", "equipment", 1300)
	clipHighlight(t, index, "replay-a", "position", 5)
	clipHighlight(t, index, "replay-a", "equipment", 5)
	loadReplay(t, index, "replay-b")
	addReplayEvent(t, index, "replay-b", "position", 800)
	if _, err := index.Clip("replay-b", "position", 5); !errors.Is(err, impl.ErrFingerprintExists) {
		t.Fatalf("Clip with an existing fingerprint = %v, want ErrFingerprintExists", err)
	}
	report, err := index.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if report.Replays != 2 || report.Events != 3 || report.Clips != 2 || report.Fingerprints != 2 || report.Examined != 2 || report.BudgetLeft != 0 || report.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want two clips and two fingerprints over a two fingerprint pass", report)
	}
	if report.Generation != 3 {
		t.Fatalf("Reconcile generation = %d, want 3", report.Generation)
	}
	again, err := index.Reconcile()
	if err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	if again != report {
		t.Fatalf("second Reconcile = %+v, want the same report %+v", again, report)
	}
	if err := index.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	addReplayEvent(t, index, "replay-b", "cooldown", 860)
	clipHighlight(t, index, "replay-b", "cooldown", 5)
	after, err := index.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile after the third clip: %v", err)
	}
	if after.Replays != 2 || after.Events != 4 || after.Clips != 3 || after.Fingerprints != 3 || after.Examined != 2 || after.BudgetLeft != 1 || after.Mismatched != 0 {
		t.Fatalf("Reconcile after the third clip = %+v, want three clips over a two fingerprint pass", after)
	}
	if after.Generation != 4 {
		t.Fatalf("Reconcile generation after the third clip = %d, want 4", after.Generation)
	}
	stats := index.Stats()
	if stats.Audits != 3 || stats.Clips != 3 || stats.Fingerprints != 3 || stats.Rejected != 1 || stats.Revision != 9 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want three audits and three clips", stats)
	}
}

func TestSnapshotRoundTripKeepsClip(t *testing.T) {
	cfg := testHighlightConfig()
	index := newHighlightIndex(t, cfg)
	loadReplay(t, index, "replay-a")
	addReplayEvent(t, index, "replay-a", "position", 1200)
	addReplayEvent(t, index, "replay-a", "equipment", 1300)
	first := clipHighlight(t, index, "replay-a", "position", 5)
	second := clipHighlight(t, index, "replay-a", "equipment", 5)
	data, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewHighlightIndex(impl.HighlightConfig{
		MaxReplays:         2,
		MaxEventsPerReplay: 2,
		MaxFingerprints:    2,
		SweepBudget:        1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after restore = %d, want 5", got)
	}
	replays := fresh.Replays()
	if len(replays) != 1 || replays[0].ReplayID != "replay-a" || replays[0].Events != 2 || replays[0].Generation != 3 {
		t.Fatalf("Replays() after restore = %+v, want replay-a with two events at generation 3", replays)
	}
	clips := fresh.Clips()
	if len(clips) != 2 {
		t.Fatalf("Clips() after restore = %+v, want the two canonical clips", clips)
	}
	restoredIDs := map[string]struct{}{clips[0].ClipID: {}, clips[1].ClipID: {}}
	if _, ok := restoredIDs[first.ClipID]; !ok {
		t.Fatalf("Clips() after restore = %+v, want the first canonical clip %s", clips, first.ClipID)
	}
	if _, ok := restoredIDs[second.ClipID]; !ok {
		t.Fatalf("Clips() after restore = %+v, want the second canonical clip %s", clips, second.ClipID)
	}
	if got := fresh.Fingerprints(); len(got) != 2 {
		t.Fatalf("Fingerprints() after restore = %+v, want two fingerprints", got)
	}
	looked, ok := fresh.Lookup(first.Fingerprint)
	if !ok || looked.ClipID != first.ClipID || looked.ReplayID != "replay-a" || looked.Kind != "position" || looked.Events != 1 || looked.Revision != 4 {
		t.Fatalf("Lookup after restore = %+v/%v, want the restored position clip", looked, ok)
	}
	addReplayEvent(t, fresh, "replay-a", "direction", 1400)
	third := clipHighlight(t, fresh, "replay-a", "direction", 5)
	if third.Revision != 7 || third.Fingerprint == first.Fingerprint || third.Fingerprint == second.Fingerprint {
		t.Fatalf("third Clip = %+v, want a new fingerprint at revision 7", third)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after the third clip = %d, want 5", got)
	}
	if _, err := fresh.EvictClip(first.ClipID); err != nil {
		t.Fatalf("EvictClip: %v", err)
	}
	if _, ok := fresh.ClipByID(first.ClipID); ok {
		t.Fatal("ClipByID reported an evicted clip")
	}
	remaining := fresh.Clips()
	if len(remaining) != 2 {
		t.Fatalf("Clips() after the eviction = %+v, want the two remaining clips", remaining)
	}
	remainingIDs := map[string]struct{}{remaining[0].ClipID: {}, remaining[1].ClipID: {}}
	if _, ok := remainingIDs[second.ClipID]; !ok {
		t.Fatalf("Clips() after the eviction = %+v, want %s preserved", remaining, second.ClipID)
	}
	if _, ok := remainingIDs[third.ClipID]; !ok {
		t.Fatalf("Clips() after the eviction = %+v, want %s preserved", remaining, third.ClipID)
	}
	stats := fresh.Stats()
	if stats.Events != 3 || stats.Clips != 2 || stats.Evicted != 1 || stats.Generation != 6 || stats.Revision != 8 {
		t.Fatalf("Stats() after restore and later changes = %+v, want three events, two clips and one eviction", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	index := newHighlightIndex(t, testHighlightConfig())
	loadReplay(t, index, "replay-a")
	addReplayEvent(t, index, "replay-a", "position", 1200)
	clip := clipHighlight(t, index, "replay-a", "position", 5)
	good, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-highlight-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := index.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := index.Clips(); len(got) != 1 || got[0].ClipID != clip.ClipID {
			t.Fatalf("Clips() after rejected payload %d = %+v, want the live clip", i, got)
		}
		if _, ok := index.Lookup(clip.Fingerprint); !ok {
			t.Fatalf("Lookup after rejected payload %d missed the live clip", i)
		}
		if got := index.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		if got := index.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", i, got)
		}
	}
	addReplayEvent(t, index, "replay-a", "equipment", 1300)
	clipHighlight(t, index, "replay-a", "equipment", 5)
	stats := index.Stats()
	if stats.Events != 2 || stats.Clips != 2 || stats.Fingerprints != 2 || stats.Rejected != 0 || stats.Revision != 5 || stats.Generation != 3 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live index untouched", stats)
	}
}

func TestParallelReplaysClipIndependently(t *testing.T) {
	cfg := testHighlightConfig()
	cfg.MaxReplays = 8
	cfg.MaxFingerprints = 8
	index := newHighlightIndex(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(number int) {
			defer wg.Done()
			replayID := fmt.Sprintf("replay-%d", number)
			kind := fmt.Sprintf("kind-%d", number)
			if _, err := index.LoadReplay(replayID); err != nil {
				failures <- fmt.Errorf("LoadReplay(%s): %w", replayID, err)
				return
			}
			replay, ok := index.Replay(replayID)
			if !ok {
				failures <- fmt.Errorf("Replay(%s) disappeared after loading", replayID)
				return
			}
			if _, err := index.AddEvent(replayID, kind, uint64(1000+100*number), replay.Generation); err != nil {
				failures <- fmt.Errorf("AddEvent(%s): %w", replayID, err)
				return
			}
			if _, err := index.Clip(replayID, kind, 5); err != nil {
				failures <- fmt.Errorf("Clip(%s): %w", replayID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel replay: %v", err)
	}
	if got := index.Replays(); len(got) != 6 {
		t.Fatalf("Replays() = %+v, want six replays", got)
	}
	if got := index.Clips(); len(got) != 6 {
		t.Fatalf("Clips() = %+v, want six clips", got)
	}
	if got := index.Fingerprints(); len(got) != 6 {
		t.Fatalf("Fingerprints() = %+v, want six fingerprints", got)
	}
	seen := make(map[string]struct{}, 6)
	for i := 0; i < 6; i++ {
		replayID := fmt.Sprintf("replay-%d", i)
		replay, ok := index.Replay(replayID)
		if !ok || replay.Events != 1 || replay.Generation != 2 {
			t.Fatalf("Replay(%s) = %+v/%v, want one event at generation 2", replayID, replay, ok)
		}
		events := index.Events(replayID)
		if len(events) != 1 || events[0].Kind != fmt.Sprintf("kind-%d", i) {
			t.Fatalf("Events(%s) = %+v, want one event of its own kind", replayID, events)
		}
		clips := index.Clips()
		found := false
		for _, clip := range clips {
			if clip.ReplayID == replayID {
				found = true
				if _, ok := index.Lookup(clip.Fingerprint); !ok {
					t.Fatalf("Lookup(%s) missed the clip of %s", clip.Fingerprint, replayID)
				}
				if _, duplicate := seen[clip.Fingerprint]; duplicate {
					t.Fatalf("two replays produced the same fingerprint %s", clip.Fingerprint)
				}
				seen[clip.Fingerprint] = struct{}{}
			}
		}
		if !found {
			t.Fatalf("no clip found for %s", replayID)
		}
	}
	if got := index.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six clips", got)
	}
	if got := index.Revision(); got != 18 {
		t.Fatalf("Revision() = %d, want 18 after six loads, six appends and six clips", got)
	}
	stats := index.Stats()
	if stats.Replays != 6 || stats.Events != 6 || stats.Clips != 6 || stats.Fingerprints != 6 || stats.Rejected != 0 || stats.Revision != 18 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent replays and clips", stats)
	}
}
