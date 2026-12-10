package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-camera-occlusion-fade"
)

func testOcclusionConfig() impl.OcclusionConfig {
	return impl.OcclusionConfig{
		MaxOccluders: 8,
		MaxFades:     4,
		SweepBudget:  3,
	}
}

func newOcclusionBoard(t *testing.T, cfg impl.OcclusionConfig) *impl.OcclusionBoard {
	t.Helper()
	return impl.NewOcclusionBoard(cfg)
}

func addOccluder(t *testing.T, board *impl.OcclusionBoard, occluderID string, center, halfWidth int) impl.OccluderView {
	t.Helper()
	view, err := board.AddOccluder(occluderID, center, halfWidth)
	if err != nil {
		t.Fatalf("AddOccluder(%s, %d, %d): %v", occluderID, center, halfWidth, err)
	}
	return view
}

func fadeOccluder(t *testing.T, board *impl.OcclusionBoard, occluderID string, expectedGen uint64) impl.FadeEntry {
	t.Helper()
	entry, err := board.Fade(occluderID, expectedGen)
	if err != nil {
		t.Fatalf("Fade(%s, %d): %v", occluderID, expectedGen, err)
	}
	return entry
}

func TestNewOcclusionBoardStartsEmpty(t *testing.T) {
	cfg := testOcclusionConfig()
	board := newOcclusionBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Camera(); got != -100 {
		t.Fatalf("Camera() = %d, want -100", got)
	}
	if got := board.Avatar(); got != 100 {
		t.Fatalf("Avatar() = %d, want 100", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if _, ok := board.Occluder("occluder-a"); ok {
		t.Fatal("Occluder reported an occluder that was never registered")
	}
	if got := board.Occluders(); len(got) != 0 {
		t.Fatalf("Occluders() = %+v, want none", got)
	}
	if got := board.Blocking(); len(got) != 0 {
		t.Fatalf("Blocking() = %+v, want none", got)
	}
	if got := board.SightHits(); len(got) != 0 {
		t.Fatalf("SightHits() = %+v, want none", got)
	}
	if got := board.Faded(); len(got) != 0 {
		t.Fatalf("Faded() = %+v, want none", got)
	}
	if board.IsFaded("occluder-a") {
		t.Fatal("IsFaded reported an occluder that was never registered")
	}
	if _, ok := board.Opacity("occluder-a"); ok {
		t.Fatal("Opacity reported an occluder that was never registered")
	}
	if got := board.FadePending(); got != 0 {
		t.Fatalf("FadePending() = %d, want 0", got)
	}
	stats := board.Stats()
	if stats.Occluders != 0 || stats.Faded != 0 || stats.Ticks != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	view := addOccluder(t, board, "occluder-a", 0, 10)
	if view.OccluderID != "occluder-a" || view.Center != 0 || view.HalfWidth != 10 || view.Opacity != impl.OpacityOpaque || view.Faded || view.Generation != 1 || view.Revision != 1 {
		t.Fatalf("AddOccluder = %+v, want an opaque occluder at generation 1 and revision 1", view)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() after registration = %d, want 2", got)
	}
	if got := board.Blocking(); len(got) != 1 || got[0] != "occluder-a" {
		t.Fatalf("Blocking() = %+v, want occluder-a", got)
	}
	hits := board.SightHits()
	if len(hits) != 1 || hits[0].OccluderID != "occluder-a" || hits[0].Distance != 100 || hits[0].Faded {
		t.Fatalf("SightHits() = %+v, want one opaque hit at distance 100", hits)
	}
	stats = board.Stats()
	if stats.Occluders != 1 || stats.Faded != 0 || stats.Generation != 2 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one occluder at generation 2", stats)
	}
}

func TestConfigureOcclusionBoundsAndShrink(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", 0, 10)
	addOccluder(t, board, "occluder-b", 40, 10)
	addOccluder(t, board, "occluder-c", 80, 10)
	fadeOccluder(t, board, "occluder-a", 1)
	fadeOccluder(t, board, "occluder-b", 1)
	narrow := impl.OcclusionConfig{
		MaxOccluders: 2,
		MaxFades:     1,
		SweepBudget:  1,
	}
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := board.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6 after three registrations, two fades and one configuration", got)
	}
	if got := board.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 because configuration leaves the generation alone", got)
	}
	if got := board.Occluders(); len(got) != 3 {
		t.Fatalf("Occluders() = %+v, want the three existing occluders preserved", got)
	}
	if got := board.Faded(); len(got) != 2 {
		t.Fatalf("Faded() = %+v, want the two existing fades preserved", got)
	}
	if _, err := board.AddOccluder("occluder-d", 20, 5); !errors.Is(err, impl.ErrOccluderLimit) {
		t.Fatalf("AddOccluder beyond the narrowed bound = %v, want ErrOccluderLimit", err)
	}
	if _, err := board.Fade("occluder-c", 1); !errors.Is(err, impl.ErrFadeLimit) {
		t.Fatalf("Fade beyond the narrowed bound = %v, want ErrFadeLimit", err)
	}
	moved, err := board.MoveOccluder("occluder-a", 5, 1)
	if err != nil {
		t.Fatalf("MoveOccluder: %v", err)
	}
	if moved.Generation != 2 || moved.Center != 5 || !moved.Faded {
		t.Fatalf("MoveOccluder = %+v, want a faded occluder at centre 5 and generation 2", moved)
	}
	stats := board.Stats()
	if stats.Occluders != 3 || stats.Faded != 2 || stats.Rejected != 2 || stats.Revision != 7 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want three occluders, two fades and two rejections", stats)
	}
}

func TestConfigureRejectsInvalidOcclusionBounds(t *testing.T) {
	cfg := testOcclusionConfig()
	board := newOcclusionBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.OcclusionConfig
	}{
		{"zero occluders", impl.OcclusionConfig{MaxOccluders: 0, MaxFades: 2, SweepBudget: 2}},
		{"negative fades", impl.OcclusionConfig{MaxOccluders: 2, MaxFades: -1, SweepBudget: 2}},
		{"zero budget", impl.OcclusionConfig{MaxOccluders: 2, MaxFades: 2, SweepBudget: 0}},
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
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxOccluders = 12
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after configuration", got)
	}
}

func TestAddOccluderTickAndMove(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", 0, 10)
	addOccluder(t, board, "occluder-b", 200, 10)
	addOccluder(t, board, "occluder-c", -60, 5)
	report, err := board.Tick()
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if report.Examined != 3 || report.Blocking != 2 || report.Faded != 2 || report.Restored != 0 || report.Mismatched != 0 {
		t.Fatalf("Tick = %+v, want two blocking occluders examined out of three", report)
	}
	if report.Generation != 4 {
		t.Fatalf("Tick generation = %d, want 4", report.Generation)
	}
	faded := board.Faded()
	if len(faded) != 2 || faded[0].OccluderID != "occluder-a" || faded[1].OccluderID != "occluder-c" {
		t.Fatalf("Faded() = %+v, want occluder-a then occluder-c", faded)
	}
	opacity, ok := board.Opacity("occluder-a")
	if !ok || opacity != impl.OpacityFaded {
		t.Fatalf("Opacity(occluder-a) = %d/%v, want faded opacity", opacity, ok)
	}
	if _, ok := board.Opacity("occluder-b"); !ok {
		t.Fatal("Opacity(occluder-b) reported a registered occluder as missing")
	}
	moved, err := board.MoveOccluder("occluder-b", 60, 1)
	if err != nil {
		t.Fatalf("MoveOccluder: %v", err)
	}
	if moved.Center != 60 || moved.Generation != 2 || moved.Faded {
		t.Fatalf("MoveOccluder = %+v, want an opaque occluder at centre 60 and generation 2", moved)
	}
	report, err = board.Tick()
	if err != nil {
		t.Fatalf("second Tick: %v", err)
	}
	if report.Examined != 3 || report.Blocking != 3 || report.Faded != 3 || report.Restored != 0 {
		t.Fatalf("second Tick = %+v, want all three occluders blocking and faded", report)
	}
	hits := board.SightHits()
	if len(hits) != 3 || hits[0].OccluderID != "occluder-c" || hits[1].OccluderID != "occluder-a" || hits[2].OccluderID != "occluder-b" {
		t.Fatalf("SightHits() = %+v, want occluder-c, occluder-a, occluder-b", hits)
	}
	if hits[0].Distance != 40 || hits[1].Distance != 100 || hits[2].Distance != 160 {
		t.Fatalf("SightHits() distances = %+v, want 40, 100, 160", hits)
	}
	moved, err = board.MoveOccluder("occluder-a", 5, 1)
	if err != nil {
		t.Fatalf("second MoveOccluder: %v", err)
	}
	if moved.Center != 5 || moved.Generation != 2 || !moved.Faded {
		t.Fatalf("second MoveOccluder = %+v, want the faded occluder kept at centre 5", moved)
	}
	if got := board.Blocking(); len(got) != 3 {
		t.Fatalf("Blocking() = %+v, want the three blocking occluders", got)
	}
	stats := board.Stats()
	if stats.Ticks != 2 || stats.Fades != 3 || stats.Restores != 0 || stats.Rejected != 0 || stats.Faded != 3 || stats.Revision != 8 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two ticks, three fades and revision 8", stats)
	}
}

func TestBeginFadeCommitsAtomically(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", 0, 10)
	addOccluder(t, board, "occluder-b", 40, 10)
	ticket, err := board.BeginFade("occluder-a", 1)
	if err != nil {
		t.Fatalf("BeginFade(occluder-a): %v", err)
	}
	if ticket.OccluderID != "occluder-a" || ticket.Generation != 1 || ticket.Epoch != 3 {
		t.Fatalf("BeginFade = %+v, want occluder-a at generation 1 and epoch 3", ticket)
	}
	if got := board.FadePending(); got != 1 {
		t.Fatalf("FadePending() = %d, want 1", got)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() after preparing = %d, want 2", got)
	}
	entry, err := board.CommitFade(ticket)
	if err != nil {
		t.Fatalf("CommitFade: %v", err)
	}
	if entry.OccluderID != "occluder-a" || entry.Opacity != impl.OpacityFaded || entry.Epoch != 3 {
		t.Fatalf("CommitFade = %+v, want a faded occluder at epoch 3", entry)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() after commit = %d, want 3", got)
	}
	if got := board.FadePending(); got != 0 {
		t.Fatalf("FadePending() after commit = %d, want 0", got)
	}
	second, err := board.BeginFade("occluder-b", 1)
	if err != nil {
		t.Fatalf("BeginFade(occluder-b): %v", err)
	}
	if err := board.AbortFade(second); err != nil {
		t.Fatalf("AbortFade: %v", err)
	}
	if _, err := board.CommitFade(second); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitFade after abort = %v, want ErrTicketUnknown", err)
	}
	if _, err := board.CommitFade(ticket); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitFade twice = %v, want ErrTicketUnknown", err)
	}
	if _, err := board.BeginFade("occluder-a", 1); !errors.Is(err, impl.ErrAlreadyFaded) {
		t.Fatalf("BeginFade on a faded occluder = %v, want ErrAlreadyFaded", err)
	}
	stats := board.Stats()
	if stats.Fades != 1 || stats.Rejected != 3 || stats.Faded != 1 || stats.Revision != 3 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one fade and three rejections", stats)
	}
}

func TestClearFadeRestoresOpacity(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", 0, 10)
	entry := fadeOccluder(t, board, "occluder-a", 1)
	if entry.Epoch != 2 {
		t.Fatalf("Fade epoch = %d, want 2", entry.Epoch)
	}
	cleared, err := board.ClearFade("occluder-a")
	if err != nil {
		t.Fatalf("ClearFade: %v", err)
	}
	if cleared.OccluderID != "occluder-a" || cleared.Opacity != impl.OpacityFaded {
		t.Fatalf("ClearFade = %+v, want the removed occluder-a fade entry", cleared)
	}
	if board.IsFaded("occluder-a") {
		t.Fatal("IsFaded reported the cleared occluder as faded")
	}
	opacity, ok := board.Opacity("occluder-a")
	if !ok || opacity != impl.OpacityOpaque {
		t.Fatalf("Opacity(occluder-a) = %d/%v, want full opacity", opacity, ok)
	}
	if _, err := board.ClearFade("occluder-a"); !errors.Is(err, impl.ErrNotFaded) {
		t.Fatalf("repeated ClearFade = %v, want ErrNotFaded", err)
	}
	if _, err := board.Fade("occluder-a", 1); err != nil {
		t.Fatalf("Fade after clear: %v", err)
	}
	report, err := board.Tick()
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if report.Blocking != 1 || report.Faded != 1 || report.Restored != 0 {
		t.Fatalf("Tick = %+v, want the already faded occluder kept", report)
	}
	stats := board.Stats()
	if stats.Ticks != 1 || stats.Fades != 2 || stats.Restores != 1 || stats.Rejected != 1 || stats.Revision != 4 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want two fades and one restore", stats)
	}
}

func TestSetCameraRefreshesBlockers(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", -80, 10)
	addOccluder(t, board, "occluder-b", -40, 10)
	report, err := board.Tick()
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if report.Blocking != 2 || report.Faded != 2 || report.Restored != 0 {
		t.Fatalf("Tick = %+v, want two blocking occluders faded", report)
	}
	if err := board.SetCamera(-80); err != nil {
		t.Fatalf("SetCamera: %v", err)
	}
	if got := board.Camera(); got != -80 {
		t.Fatalf("Camera() = %d, want -80", got)
	}
	report, err = board.Tick()
	if err != nil {
		t.Fatalf("Tick after the camera move: %v", err)
	}
	if report.Examined != 2 || report.Blocking != 2 || report.Faded != 2 || report.Restored != 0 {
		t.Fatalf("Tick after the camera move = %+v, want both occluders still blocking", report)
	}
	if err := board.SetAvatar(60); err != nil {
		t.Fatalf("SetAvatar: %v", err)
	}
	if got := board.Avatar(); got != 60 {
		t.Fatalf("Avatar() = %d, want 60", got)
	}
	report, err = board.Tick()
	if err != nil {
		t.Fatalf("Tick after the avatar move: %v", err)
	}
	if report.Blocking != 2 || report.Faded != 2 || report.Restored != 0 {
		t.Fatalf("Tick after the avatar move = %+v, want both occluders still blocking", report)
	}
	if got := board.Blocking(); len(got) != 2 || got[0] != "occluder-a" || got[1] != "occluder-b" {
		t.Fatalf("Blocking() = %+v, want occluder-a and occluder-b", got)
	}
	stats := board.Stats()
	if stats.Ticks != 3 || stats.Fades != 2 || stats.Restores != 0 || stats.Revision != 6 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want three ticks and two fades", stats)
	}
}

func TestAddOccluderRejectsInvalidInput(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", 0, 10)
	if _, err := board.AddOccluder("occluder-a", 20, 10); !errors.Is(err, impl.ErrOccluderExists) {
		t.Fatalf("duplicate AddOccluder = %v, want ErrOccluderExists", err)
	}
	if _, err := board.AddOccluder("", 20, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddOccluder with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddOccluder("occluder-b", 20, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddOccluder with a zero half width = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddOccluder("occluder-c", 20, -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddOccluder with a negative half width = %v, want ErrInvalidArgument", err)
	}
	addOccluder(t, board, "occluder-d", 20, 1)
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2", got)
	}
	stats := board.Stats()
	if stats.Occluders != 2 || stats.Rejected != 4 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two occluders and four rejections", stats)
	}
}

func TestFadeRejectsDuplicateStaleAndUnblocked(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", 0, 10)
	addOccluder(t, board, "occluder-b", 300, 10)
	if _, err := board.Fade("occluder-b", 1); !errors.Is(err, impl.ErrNotBlocking) {
		t.Fatalf("Fade on an occluder behind the avatar = %v, want ErrNotBlocking", err)
	}
	if _, err := board.Fade("occluder-a", 2); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Fade with a stale generation = %v, want ErrStaleGeneration", err)
	}
	fadeOccluder(t, board, "occluder-a", 1)
	if _, err := board.Fade("occluder-a", 1); !errors.Is(err, impl.ErrAlreadyFaded) {
		t.Fatalf("repeated Fade = %v, want ErrAlreadyFaded", err)
	}
	if _, err := board.Fade("occluder-x", 1); !errors.Is(err, impl.ErrOccluderUnknown) {
		t.Fatalf("Fade on an unknown occluder = %v, want ErrOccluderUnknown", err)
	}
	if _, err := board.ClearFade("occluder-b"); !errors.Is(err, impl.ErrNotFaded) {
		t.Fatalf("ClearFade on an opaque occluder = %v, want ErrNotFaded", err)
	}
	if !board.IsFaded("occluder-a") {
		t.Fatal("IsFaded reported the faded occluder as opaque")
	}
	if board.IsFaded("occluder-b") {
		t.Fatal("IsFaded reported the opaque occluder as faded")
	}
	stats := board.Stats()
	if stats.Fades != 1 || stats.Rejected != 5 || stats.Faded != 1 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one fade and five rejections", stats)
	}
}

func TestMoveAndDestroyRejectUnknown(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", 0, 10)
	if _, err := board.MoveOccluder("occluder-x", 10, 1); !errors.Is(err, impl.ErrOccluderUnknown) {
		t.Fatalf("Move on an unknown occluder = %v, want ErrOccluderUnknown", err)
	}
	if _, err := board.MoveOccluder("occluder-a", 10, 2); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Move with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if _, err := board.MoveOccluder("", 10, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Move with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.DestroyOccluder("occluder-x"); !errors.Is(err, impl.ErrOccluderUnknown) {
		t.Fatalf("Destroy on an unknown occluder = %v, want ErrOccluderUnknown", err)
	}
	if _, err := board.DestroyOccluder(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Destroy with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	moved, err := board.MoveOccluder("occluder-a", 10, 1)
	if err != nil {
		t.Fatalf("MoveOccluder: %v", err)
	}
	if moved.Center != 10 || moved.Generation != 2 {
		t.Fatalf("MoveOccluder = %+v, want centre 10 and generation 2", moved)
	}
	destroyed, err := board.DestroyOccluder("occluder-a")
	if err != nil {
		t.Fatalf("DestroyOccluder: %v", err)
	}
	if destroyed.OccluderID != "occluder-a" || destroyed.Revision != 3 {
		t.Fatalf("DestroyOccluder = %+v, want the removed occluder at revision 3", destroyed)
	}
	if _, ok := board.Occluder("occluder-a"); ok {
		t.Fatal("Occluder reported an occluder that was destroyed")
	}
	if got := board.Occluders(); len(got) != 0 {
		t.Fatalf("Occluders() = %+v, want none", got)
	}
	if _, err := board.DestroyOccluder("occluder-a"); !errors.Is(err, impl.ErrOccluderUnknown) {
		t.Fatalf("repeated Destroy = %v, want ErrOccluderUnknown", err)
	}
	stats := board.Stats()
	if stats.Occluders != 0 || stats.Destroyed != 1 || stats.Rejected != 6 || stats.Revision != 3 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one destruction and six rejections", stats)
	}
}

func TestOccluderAndFadeCapacity(t *testing.T) {
	cfg := impl.OcclusionConfig{
		MaxOccluders: 4,
		MaxFades:     2,
		SweepBudget:  2,
	}
	board := newOcclusionBoard(t, cfg)
	for index := 0; index < 4; index++ {
		addOccluder(t, board, fmt.Sprintf("occluder-%d", index), -60+40*index, 5)
	}
	if _, err := board.AddOccluder("occluder-over", 0, 5); !errors.Is(err, impl.ErrOccluderLimit) {
		t.Fatalf("AddOccluder beyond the capacity = %v, want ErrOccluderLimit", err)
	}
	report, err := board.Tick()
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if report.Examined != 4 || report.Blocking != 4 || report.Faded != 2 || report.Restored != 0 {
		t.Fatalf("Tick = %+v, want four blocking occluders and two fades", report)
	}
	faded := board.Faded()
	if len(faded) != 2 || faded[0].OccluderID != "occluder-0" || faded[1].OccluderID != "occluder-1" {
		t.Fatalf("Faded() = %+v, want occluder-0 and occluder-1", faded)
	}
	if _, err := board.ClearFade("occluder-0"); err != nil {
		t.Fatalf("ClearFade: %v", err)
	}
	report, err = board.Tick()
	if err != nil {
		t.Fatalf("second Tick: %v", err)
	}
	if report.Blocking != 4 || report.Faded != 2 || report.Restored != 0 {
		t.Fatalf("second Tick = %+v, want the fade capacity refilled", report)
	}
	faded = board.Faded()
	if len(faded) != 2 || faded[0].OccluderID != "occluder-1" || faded[1].OccluderID != "occluder-0" {
		t.Fatalf("Faded() = %+v, want occluder-1 then occluder-0", faded)
	}
	if board.IsFaded("occluder-2") {
		t.Fatal("IsFaded reported occluder-2 faded beyond the fade capacity")
	}
	audit, err := board.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if audit.Examined != 2 || audit.Blocking != 4 || audit.Faded != 2 || audit.BudgetLeft != 0 || audit.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want a two occluder pass over four blockers", audit)
	}
	stats := board.Stats()
	if stats.Ticks != 2 || stats.Fades != 3 || stats.Restores != 1 || stats.Rejected != 1 || stats.Revision != 8 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want three fades and one restore", stats)
	}
}

func TestReconcileStaysWithinBudget(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", -40, 5)
	addOccluder(t, board, "occluder-b", 0, 5)
	addOccluder(t, board, "occluder-c", 40, 5)
	report, err := board.Tick()
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if report.Blocking != 3 || report.Faded != 3 || report.Examined != 3 {
		t.Fatalf("Tick = %+v, want three faded blockers", report)
	}
	audit, err := board.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if audit.Examined != 3 || audit.BudgetLeft != 0 {
		t.Fatalf("Reconcile examined = %d with %d left, want all three inspected", audit.Examined, audit.BudgetLeft)
	}
	if audit.Blocking != 3 || audit.Faded != 3 || audit.Restored != 0 || audit.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want three blocking and three faded occluders", audit)
	}
	if audit.Generation != 4 {
		t.Fatalf("Reconcile generation = %d, want 4", audit.Generation)
	}
	again, err := board.Reconcile()
	if err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	if again != audit {
		t.Fatalf("second Reconcile = %+v, want the same report %+v", again, audit)
	}
	if _, err := board.ClearFade("occluder-b"); err != nil {
		t.Fatalf("ClearFade: %v", err)
	}
	after, err := board.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile after the clear: %v", err)
	}
	if after.Blocking != 3 || after.Faded != 2 || after.Mismatched != 0 {
		t.Fatalf("Reconcile after the clear = %+v, want three blocking and two faded", after)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	stats := board.Stats()
	if stats.Audits != 3 || stats.Fades != 3 || stats.Restores != 1 || stats.Faded != 2 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want three audits, three fades and one restore", stats)
	}
}

func TestSnapshotRoundTripKeepsFades(t *testing.T) {
	cfg := testOcclusionConfig()
	board := newOcclusionBoard(t, cfg)
	addOccluder(t, board, "occluder-a", 0, 10)
	addOccluder(t, board, "occluder-b", 200, 10)
	if _, err := board.Tick(); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if _, err := board.MoveOccluder("occluder-b", 60, 1); err != nil {
		t.Fatalf("MoveOccluder: %v", err)
	}
	if _, err := board.Tick(); err != nil {
		t.Fatalf("second Tick: %v", err)
	}
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewOcclusionBoard(impl.OcclusionConfig{
		MaxOccluders: 2,
		MaxFades:     2,
		SweepBudget:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Camera(); got != -100 {
		t.Fatalf("Camera() after restore = %d, want -100", got)
	}
	if got := fresh.Avatar(); got != 100 {
		t.Fatalf("Avatar() after restore = %d, want 100", got)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after restore = %d, want 5", got)
	}
	if got := fresh.Occluders(); len(got) != 2 {
		t.Fatalf("Occluders() after restore = %+v, want two occluders", got)
	}
	faded := fresh.Faded()
	if len(faded) != 2 || faded[0].OccluderID != "occluder-a" || faded[1].OccluderID != "occluder-b" {
		t.Fatalf("Faded() after restore = %+v, want occluder-a then occluder-b", faded)
	}
	if faded[0].Epoch != 3 || faded[1].Epoch != 4 {
		t.Fatalf("Faded() epochs = %+v, want 3 and 4", faded)
	}
	second, ok := fresh.Occluder("occluder-b")
	if !ok || second.Center != 60 || second.Generation != 2 || !second.Faded || second.Opacity != impl.OpacityFaded {
		t.Fatalf("Occluder(occluder-b) after restore = %+v/%v, want a faded occluder at centre 60 and generation 2", second, ok)
	}
	hits := fresh.SightHits()
	if len(hits) != 2 || hits[0].OccluderID != "occluder-a" || hits[1].OccluderID != "occluder-b" {
		t.Fatalf("SightHits() after restore = %+v, want occluder-a then occluder-b", hits)
	}
	if _, err := fresh.ClearFade("occluder-a"); err != nil {
		t.Fatalf("ClearFade after restore: %v", err)
	}
	addOccluder(t, fresh, "occluder-c", 80, 5)
	report, err := fresh.Tick()
	if err != nil {
		t.Fatalf("Tick after restore: %v", err)
	}
	if report.Examined != 3 || report.Blocking != 3 || report.Faded != 3 || report.Restored != 0 {
		t.Fatalf("Tick after restore = %+v, want three blocking occluders faded", report)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore and one registration = %d, want 5", got)
	}
	if got := fresh.Revision(); got != 9 {
		t.Fatalf("Revision() after restore and later changes = %d, want 9", got)
	}
	stats := fresh.Stats()
	if stats.Ticks != 3 || stats.Fades != 4 || stats.Restores != 1 || stats.Faded != 3 || stats.Revision != 9 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters plus the later operations", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newOcclusionBoard(t, testOcclusionConfig())
	addOccluder(t, board, "occluder-a", 0, 10)
	if _, err := board.Tick(); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-occlusion-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := board.Occluders(); len(got) != 1 {
			t.Fatalf("Occluders() after rejected payload %d = %+v, want one occluder", i, got)
		}
		if !board.IsFaded("occluder-a") {
			t.Fatalf("IsFaded after rejected payload %d = false, want the live fade", i)
		}
		if got := board.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		if got := board.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
	}
	addOccluder(t, board, "occluder-b", 40, 5)
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() after the rejected payloads = %d, want 3", got)
	}
	stats := board.Stats()
	if stats.Occluders != 2 || stats.Faded != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live board untouched", stats)
	}
}

func TestParallelOccludersFadeIndependently(t *testing.T) {
	cfg := testOcclusionConfig()
	cfg.MaxOccluders = 8
	cfg.MaxFades = 6
	board := newOcclusionBoard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			occluderID := fmt.Sprintf("occluder-%d", i)
			center := -50 + 20*i
			view, err := board.AddOccluder(occluderID, center, 5)
			if err != nil {
				failures <- fmt.Errorf("AddOccluder(%s): %w", occluderID, err)
				return
			}
			if view.Center != center || view.Generation != 1 {
				failures <- fmt.Errorf("AddOccluder(%s) = %+v, want centre %d at generation 1", occluderID, view, center)
				return
			}
			if _, err := board.Fade(occluderID, 1); err != nil {
				failures <- fmt.Errorf("Fade(%s): %w", occluderID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel occluder: %v", err)
	}
	if got := board.Occluders(); len(got) != 6 {
		t.Fatalf("Occluders() = %+v, want six independent occluders", got)
	}
	if got := board.Faded(); len(got) != 6 {
		t.Fatalf("Faded() = %+v, want six fades", got)
	}
	if got := board.Blocking(); len(got) != 6 {
		t.Fatalf("Blocking() = %+v, want six blockers", got)
	}
	for index := 0; index < 6; index++ {
		occluderID := fmt.Sprintf("occluder-%d", index)
		opacity, ok := board.Opacity(occluderID)
		if !ok || opacity != impl.OpacityFaded {
			t.Fatalf("Opacity(%s) = %d/%v, want faded opacity", occluderID, opacity, ok)
		}
	}
	if got := board.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six registrations", got)
	}
	if got := board.Revision(); got != 12 {
		t.Fatalf("Revision() = %d, want 12 after six registrations and six fades", got)
	}
	stats := board.Stats()
	if stats.Occluders != 6 || stats.Faded != 6 || stats.Fades != 6 || stats.Rejected != 0 || stats.Revision != 12 {
		t.Fatalf("Stats() = %+v, want six independent fades", stats)
	}
}
