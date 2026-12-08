package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-av-03"
)

func baseTrimConfig() impl.TrimConfig {
	return impl.TrimConfig{MaxTracks: 4, MaxEditEntries: 8, MaxDelaySamples: 4096, MaxPadSamples: 4096}
}

func newTrim() *impl.GaplessPrimingTrim {
	return impl.NewGaplessPrimingTrim(baseTrimConfig())
}

func numberRun(start, count int) []float64 {
	out := make([]float64, count)
	for i := range out {
		out[i] = float64(start + i)
	}
	return out
}

func mustRegisterTrack(t *testing.T, g *impl.GaplessPrimingTrim, spec impl.TrackSpec) {
	t.Helper()
	if err := g.RegisterTrack(spec); err != nil {
		t.Fatalf("RegisterTrack(%q) failed: %v", spec.ID, err)
	}
}

func mustPush(t *testing.T, g *impl.GaplessPrimingTrim, id string, samples []float64) impl.PushReport {
	t.Helper()
	report, err := g.Push(id, samples)
	if err != nil {
		t.Fatalf("Push(%q, %d samples) failed: %v", id, len(samples), err)
	}
	return report
}

func mustFinish(t *testing.T, g *impl.GaplessPrimingTrim, id string) impl.TrackSummary {
	t.Helper()
	summary, err := g.FinishTrack(id)
	if err != nil {
		t.Fatalf("FinishTrack(%q) failed: %v", id, err)
	}
	return summary
}

func mustPresented(t *testing.T, g *impl.GaplessPrimingTrim, id string) []float64 {
	t.Helper()
	samples, err := g.Presented(id)
	if err != nil {
		t.Fatalf("Presented(%q) failed: %v", id, err)
	}
	return samples
}

func TestRegisterValidatesSpecAndDuplicates(t *testing.T) {
	g := newTrim()
	if err := g.RegisterTrack(impl.TrackSpec{ID: " "}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank id error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "a", DeclaredSamples: 10, HasDelayInfo: true})
	if err := g.RegisterTrack(impl.TrackSpec{ID: "a", DeclaredSamples: 10, HasDelayInfo: true}); !errors.Is(err, impl.ErrTrackExists) {
		t.Fatalf("duplicate track error = %v, want ErrTrackExists", err)
	}
	if err := g.RegisterTrack(impl.TrackSpec{ID: "negative", PrimingSamples: -1, HasDelayInfo: true}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("negative priming error = %v, want ErrLimitExceeded", err)
	}
	if err := g.RegisterTrack(impl.TrackSpec{ID: "long", PrimingSamples: 5000, HasDelayInfo: true}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("priming over limit error = %v, want ErrLimitExceeded", err)
	}
	state, ok := g.TrackState("a")
	if !ok || !state.Verified || state.MediaReceived != 0 || state.Finished {
		t.Fatalf("state = %+v/%v, want a fresh verified track", state, ok)
	}
}

func TestTrackLimitIsEnforced(t *testing.T) {
	cfg := baseTrimConfig()
	cfg.MaxTracks = 1
	g := impl.NewGaplessPrimingTrim(cfg)
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "only", HasDelayInfo: true})
	if err := g.RegisterTrack(impl.TrackSpec{ID: "second", HasDelayInfo: true}); !errors.Is(err, impl.ErrTrackLimit) {
		t.Fatalf("second track error = %v, want ErrTrackLimit", err)
	}
	if tracks := g.Tracks(); len(tracks) != 1 || tracks[0].TrackID != "only" {
		t.Fatalf("tracks = %+v, want only the first track", tracks)
	}
}

func TestMissingDelayInfoLeavesTrackUnverified(t *testing.T) {
	g := newTrim()
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "u", DeclaredSamples: 10, PrimingSamples: 100, PaddingSamples: 50})
	state, ok := g.TrackState("u")
	if !ok || state.Verified || state.PrimingRemaining != 0 || state.PaddingRemaining != 0 {
		t.Fatalf("state = %+v, want delay and padding treated as zero without verification", state)
	}
	report := mustPush(t, g, "u", []float64{1, 2, 3, 4})
	if report.Trimmed != 0 || report.Accepted != 4 {
		t.Fatalf("push report = %+v, want nothing trimmed", report)
	}
	summary := mustFinish(t, g, "u")
	if summary.Verified || summary.Matched || summary.Presented != 4 {
		t.Fatalf("summary = %+v, want an unverified four-sample track", summary)
	}
	if got := mustPresented(t, g, "u"); !reflect.DeepEqual(got, []float64{1, 2, 3, 4}) {
		t.Fatalf("presented = %v, want the pushed samples", got)
	}
}

func TestLeadingTrimInOneBuffer(t *testing.T) {
	g := newTrim()
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "t", DeclaredSamples: 5, PrimingSamples: 200, HasDelayInfo: true})
	report := mustPush(t, g, "t", numberRun(0, 205))
	if report.Input != 205 || report.Trimmed != 200 || report.Accepted != 5 {
		t.Fatalf("push report = %+v, want 200 trimmed and 5 accepted", report)
	}
	summary := mustFinish(t, g, "t")
	if !summary.Matched || summary.Presented != 5 {
		t.Fatalf("summary = %+v, want five matched samples", summary)
	}
	if got, want := mustPresented(t, g, "t"), numberRun(200, 5); !reflect.DeepEqual(got, want) {
		t.Fatalf("presented = %v, want %v", got, want)
	}
}

func TestTrimContinuesAcrossBuffers(t *testing.T) {
	g := newTrim()
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "t", DeclaredSamples: 100, PrimingSamples: 100, HasDelayInfo: true})
	first := mustPush(t, g, "t", numberRun(0, 100))
	if first.Trimmed != 100 || first.Accepted != 0 {
		t.Fatalf("first push = %+v, want all samples trimmed", first)
	}
	second := mustPush(t, g, "t", numberRun(100, 100))
	if second.Trimmed != 0 || second.Accepted != 100 {
		t.Fatalf("second push = %+v, want nothing trimmed", second)
	}
	summary := mustFinish(t, g, "t")
	if !summary.Matched || summary.Presented != 100 {
		t.Fatalf("summary = %+v, want one hundred matched samples", summary)
	}
	if got, want := mustPresented(t, g, "t"), numberRun(100, 100); !reflect.DeepEqual(got, want) {
		t.Fatalf("presented starts at %v, want %v", got[0], want[0])
	}
}

func TestTrailingPaddingTrimmedAtTrackEnd(t *testing.T) {
	g := newTrim()
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "t", DeclaredSamples: 1000, PrimingSamples: 200, PaddingSamples: 50, HasDelayInfo: true})
	report := mustPush(t, g, "t", numberRun(0, 1250))
	if report.Trimmed != 200 || report.Accepted != 1050 {
		t.Fatalf("push report = %+v, want 200 trimmed and 1050 accepted", report)
	}
	summary := mustFinish(t, g, "t")
	if !summary.Matched || summary.Presented != 1000 {
		t.Fatalf("summary = %+v, want exactly one thousand presented samples", summary)
	}
	got := mustPresented(t, g, "t")
	if len(got) != 1000 || got[0] != 200 || got[999] != 1199 {
		t.Fatalf("presented bounds = %d/%v/%v, want samples 200 through 1199", len(got), got[0], got[999])
	}
}

func TestAccountingMismatchRejectsWholeTrack(t *testing.T) {
	g := newTrim()
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "t", DeclaredSamples: 1000, PaddingSamples: 50, HasDelayInfo: true})
	mustPush(t, g, "t", numberRun(0, 1000))
	if _, err := g.FinishTrack("t"); !errors.Is(err, impl.ErrAccountingMismatch) {
		t.Fatalf("finish error = %v, want ErrAccountingMismatch", err)
	}
	state, ok := g.TrackState("t")
	if !ok || !state.Rejected {
		t.Fatalf("state = %+v, want a rejected track", state)
	}
	if _, err := g.Presented("t"); !errors.Is(err, impl.ErrTrackRejected) {
		t.Fatalf("presented error = %v, want ErrTrackRejected", err)
	}
	if stats := g.Stats(); stats.Rejected != 1 {
		t.Fatalf("rejected count = %d, want 1", stats.Rejected)
	}
}

func TestEditListGapInsertsSilence(t *testing.T) {
	g := newTrim()
	spec := impl.TrackSpec{
		ID:              "t",
		DeclaredSamples: 100,
		HasDelayInfo:    true,
		EditList: []impl.EditEntry{
			{MediaStart: 0, Duration: 50},
			{Gap: true, Duration: 25},
			{MediaStart: 50, Duration: 50},
		},
	}
	mustRegisterTrack(t, g, spec)
	mustPush(t, g, "t", numberRun(0, 100))
	summary := mustFinish(t, g, "t")
	if !summary.Matched || summary.Presented != 100 {
		t.Fatalf("summary = %+v, want the media accounting unchanged by gaps", summary)
	}
	got := mustPresented(t, g, "t")
	if len(got) != 125 {
		t.Fatalf("timeline length = %d, want 125 including the gap", len(got))
	}
	for i := 0; i < 50; i++ {
		if got[i] != float64(i) {
			t.Fatalf("sample %d = %v, want %v", i, got[i], float64(i))
		}
	}
	for i := 50; i < 75; i++ {
		if got[i] != 0 {
			t.Fatalf("gap sample %d = %v, want silence", i, got[i])
		}
	}
	for i := 0; i < 50; i++ {
		if got[75+i] != float64(50+i) {
			t.Fatalf("sample %d = %v, want %v", 75+i, got[75+i], float64(50+i))
		}
	}
}

func TestEditListOverlapTruncatesPreviousSegment(t *testing.T) {
	g := newTrim()
	spec := impl.TrackSpec{
		ID:              "t",
		DeclaredSamples: 100,
		HasDelayInfo:    true,
		EditList: []impl.EditEntry{
			{MediaStart: 0, Duration: 60},
			{MediaStart: 50, Duration: 50},
		},
	}
	mustRegisterTrack(t, g, spec)
	mustPush(t, g, "t", numberRun(0, 100))
	mustFinish(t, g, "t")
	got := mustPresented(t, g, "t")
	if len(got) != 100 {
		t.Fatalf("timeline length = %d, want 100 after overlap truncation", len(got))
	}
	if got[49] != 49 || got[50] != 50 || got[99] != 99 {
		t.Fatalf("timeline samples = %v/%v/%v, want 49/50/99 with the overlap removed", got[49], got[50], got[99])
	}
}

func TestEditListLimitsAndEntryValidation(t *testing.T) {
	cfg := baseTrimConfig()
	cfg.MaxEditEntries = 2
	g := impl.NewGaplessPrimingTrim(cfg)
	tooMany := impl.TrackSpec{
		ID:           "many",
		HasDelayInfo: true,
		EditList: []impl.EditEntry{
			{MediaStart: 0, Duration: 10},
			{MediaStart: 10, Duration: 10},
			{MediaStart: 20, Duration: 10},
		},
	}
	if err := g.RegisterTrack(tooMany); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("too many edits error = %v, want ErrLimitExceeded", err)
	}
	zeroDuration := impl.TrackSpec{
		ID:           "zero",
		HasDelayInfo: true,
		EditList:     []impl.EditEntry{{MediaStart: 0, Duration: 0}},
	}
	if err := g.RegisterTrack(zeroDuration); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero duration error = %v, want ErrInvalidRequest", err)
	}
}

func TestPushRejectsUnknownAndFinishedTracks(t *testing.T) {
	g := newTrim()
	if _, err := g.Push("ghost", []float64{1}); !errors.Is(err, impl.ErrTrackNotFound) {
		t.Fatalf("unknown track error = %v, want ErrTrackNotFound", err)
	}
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "t", DeclaredSamples: 2, HasDelayInfo: true})
	mustPush(t, g, "t", []float64{1, 2})
	mustFinish(t, g, "t")
	if _, err := g.Push("t", []float64{3}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("push after finish error = %v, want ErrInvalidRequest", err)
	}
}

func TestSnapshotRestoreResumesSampleAccounting(t *testing.T) {
	spec := impl.TrackSpec{ID: "t", DeclaredSamples: 300, PrimingSamples: 100, HasDelayInfo: true}
	reference := newTrim()
	mustRegisterTrack(t, reference, spec)
	mustPush(t, reference, "t", numberRun(0, 120))
	mustPush(t, reference, "t", numberRun(120, 280))
	referenceSummary := mustFinish(t, reference, "t")

	g := newTrim()
	mustRegisterTrack(t, g, spec)
	mustPush(t, g, "t", numberRun(0, 120))
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newTrim()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	mustPush(t, restored, "t", numberRun(120, 280))
	restoredSummary := mustFinish(t, restored, "t")
	if restoredSummary != referenceSummary {
		t.Fatalf("restored summary = %+v, want %+v", restoredSummary, referenceSummary)
	}
	if got, want := mustPresented(t, restored, "t"), mustPresented(t, reference, "t"); !reflect.DeepEqual(got, want) {
		t.Fatalf("restored timeline differs from the uninterrupted one")
	}
	if got, want := restored.Stats(), reference.Stats(); got != want {
		t.Fatalf("restored stats = %+v, want %+v", got, want)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	spec := impl.TrackSpec{ID: "t", DeclaredSamples: 200, HasDelayInfo: true}
	reference := newTrim()
	mustRegisterTrack(t, reference, spec)
	mustPush(t, reference, "t", numberRun(0, 200))
	mustFinish(t, reference, "t")

	g := newTrim()
	mustRegisterTrack(t, g, spec)
	mustPush(t, g, "t", numberRun(0, 50))
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("junk")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("junk restore error = %v, want ErrBadSnapshot", err)
	}
	mustPush(t, g, "t", numberRun(50, 150))
	mustFinish(t, g, "t")
	if got, want := mustPresented(t, g, "t"), mustPresented(t, reference, "t"); !reflect.DeepEqual(got, want) {
		t.Fatalf("state changed after a rejected snapshot")
	}
}

func TestReplayIsDeterministic(t *testing.T) {
	spec := impl.TrackSpec{ID: "t", DeclaredSamples: 400, PrimingSamples: 40, PaddingSamples: 20, HasDelayInfo: true}
	first := newTrim()
	second := newTrim()
	for _, g := range []*impl.GaplessPrimingTrim{first, second} {
		mustRegisterTrack(t, g, spec)
		mustPush(t, g, "t", numberRun(0, 130))
		mustPush(t, g, "t", numberRun(130, 130))
		mustPush(t, g, "t", numberRun(260, 200))
	}
	firstSummary := mustFinish(t, first, "t")
	secondSummary := mustFinish(t, second, "t")
	if firstSummary != secondSummary {
		t.Fatalf("summaries diverged: %+v vs %+v", firstSummary, secondSummary)
	}
	if got, want := mustPresented(t, second, "t"), mustPresented(t, first, "t"); !reflect.DeepEqual(got, want) {
		t.Fatalf("timelines diverged between two identical runs")
	}
	if got, want := second.Stats(), first.Stats(); got != want {
		t.Fatalf("stats diverged: %+v vs %+v", got, want)
	}
}

func TestRemoveAndStats(t *testing.T) {
	g := newTrim()
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "a", HasDelayInfo: true})
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "b", HasDelayInfo: true})
	if err := g.RemoveTrack("ghost"); !errors.Is(err, impl.ErrTrackNotFound) {
		t.Fatalf("remove unknown error = %v, want ErrTrackNotFound", err)
	}
	if err := g.RemoveTrack("a"); err != nil {
		t.Fatalf("RemoveTrack failed: %v", err)
	}
	tracks := g.Tracks()
	if len(tracks) != 1 || tracks[0].TrackID != "b" {
		t.Fatalf("tracks = %+v, want only b", tracks)
	}
	if stats := g.Stats(); stats.Tracks != 1 || stats.Registered != 2 {
		t.Fatalf("stats = %+v, want one live and two registered tracks", stats)
	}
	mustRegisterTrack(t, g, impl.TrackSpec{ID: "a", HasDelayInfo: true})
	if stats := g.Stats(); stats.Tracks != 2 || stats.Registered != 3 {
		t.Fatalf("stats after re-registration = %+v, want two live tracks", stats)
	}
}
