package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-destructible-cover-integrity"
)

func testIntegrityConfig() impl.IntegrityConfig {
	return impl.IntegrityConfig{
		MaxCovers:   8,
		MaxSegments: 16,
		MaxSupports: 8,
		SweepBudget: 2,
	}
}

func newIntegrityBoard(t *testing.T, cfg impl.IntegrityConfig) *impl.CoverIntegrityBoard {
	t.Helper()
	return impl.NewCoverIntegrityBoard(cfg)
}

func addIntegrityCover(t *testing.T, board *impl.CoverIntegrityBoard, coverID string, segmentIDs []string, integrity int) impl.CoverIntegrityView {
	t.Helper()
	view, err := board.AddCover(coverID, segmentIDs, integrity)
	if err != nil {
		t.Fatalf("AddCover(%s, %v, %d): %v", coverID, segmentIDs, integrity, err)
	}
	return view
}

func damageSegment(t *testing.T, board *impl.CoverIntegrityBoard, coverID, segmentID string, amount int) impl.SegmentView {
	t.Helper()
	view, err := board.Damage(coverID, segmentID, amount)
	if err != nil {
		t.Fatalf("Damage(%s, %s, %d): %v", coverID, segmentID, amount, err)
	}
	return view
}

func segmentIndex(segments []impl.SegmentView) map[string]impl.SegmentView {
	index := make(map[string]impl.SegmentView, len(segments))
	for _, segment := range segments {
		index[segment.SegmentID] = segment
	}
	return index
}

func TestNewIntegrityBoardStartsEmpty(t *testing.T) {
	cfg := testIntegrityConfig()
	board := newIntegrityBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if _, ok := board.Cover("cover-a"); ok {
		t.Fatal("Cover reported a cover that was never registered")
	}
	if got := board.Covers(); len(got) != 0 {
		t.Fatalf("Covers() = %+v, want none", got)
	}
	if _, ok := board.Segment("cover-a", "seg-a"); ok {
		t.Fatal("Segment reported a segment that was never registered")
	}
	if got := board.Segments("cover-a"); len(got) != 0 {
		t.Fatalf("Segments(cover-a) = %+v, want none", got)
	}
	if got := board.Supports("cover-a", "seg-a"); len(got) != 0 {
		t.Fatalf("Supports(cover-a, seg-a) = %+v, want none", got)
	}
	if got := board.SupportedBy("cover-a", "seg-a"); len(got) != 0 {
		t.Fatalf("SupportedBy(cover-a, seg-a) = %+v, want none", got)
	}
	if got := board.CollapsedSegments("cover-a"); len(got) != 0 {
		t.Fatalf("CollapsedSegments(cover-a) = %+v, want none", got)
	}
	if got := board.DamageLog("cover-a"); len(got) != 0 {
		t.Fatalf("DamageLog(cover-a) = %+v, want none", got)
	}
	if got := board.Integrity("cover-a"); got != 0 {
		t.Fatalf("Integrity(cover-a) = %d, want 0", got)
	}
	if got := board.DamageTotal("cover-a"); got != 0 {
		t.Fatalf("DamageTotal(cover-a) = %d, want 0", got)
	}
	view := addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b", "seg-c"}, 100)
	if view.CoverID != "cover-a" || view.Segments != 3 || view.Intact != 3 || view.Collapsed != 0 || view.Integrity != 300 || view.MaxIntegrity != 300 || view.Generation != 1 || view.Revision != 1 {
		t.Fatalf("AddCover = %+v, want three intact segments and integrity 300", view)
	}
	segments := board.Segments("cover-a")
	if len(segments) != 3 {
		t.Fatalf("Segments(cover-a) = %+v, want three segments", segments)
	}
	index := segmentIndex(segments)
	for _, segmentID := range []string{"seg-a", "seg-b", "seg-c"} {
		segment, ok := index[segmentID]
		if !ok || segment.Integrity != 100 || segment.MaxIntegrity != 100 || segment.Collapsed || segment.Generation != 1 || segment.SupportedBy != 0 || segment.Supports != 0 {
			t.Fatalf("Segment(%s) = %+v/%v, want a full intact first generation segment", segmentID, segment, ok)
		}
	}
	if got := board.Integrity("cover-a"); got != 300 {
		t.Fatalf("Integrity(cover-a) = %d, want 300", got)
	}
	stats := board.Stats()
	if stats.Covers != 1 || stats.Segments != 3 || stats.Intact != 3 || stats.Integrity != 300 || stats.Generation != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one cover with three intact segments", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	board := newIntegrityBoard(t, testIntegrityConfig())
	wider := impl.IntegrityConfig{MaxCovers: 16, MaxSegments: 32, MaxSupports: 16, SweepBudget: 4}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one configuration", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 because configuration leaves the integrity generation alone", got)
	}
	narrow := wider
	narrow.MaxSegments = 2
	narrow.MaxSupports = 1
	narrow.SweepBudget = 1
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2 after the second configuration", got)
	}
	if _, err := board.AddCover("cover-a", []string{"seg-a", "seg-b", "seg-c"}, 100); !errors.Is(err, impl.ErrSegmentLimit) {
		t.Fatalf("AddCover beyond the narrowed segment bound = %v, want ErrSegmentLimit", err)
	}
	addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b"}, 100)
	if got := board.Covers(); len(got) != 1 || got[0].Segments != 2 {
		t.Fatalf("Covers() = %+v, want the accepted cover with two segments", got)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testIntegrityConfig()
	board := newIntegrityBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.IntegrityConfig
	}{
		{"zero covers", impl.IntegrityConfig{MaxCovers: 0, MaxSegments: 4, MaxSupports: 2, SweepBudget: 2}},
		{"negative segments", impl.IntegrityConfig{MaxCovers: 4, MaxSegments: -1, MaxSupports: 2, SweepBudget: 2}},
		{"zero supports", impl.IntegrityConfig{MaxCovers: 4, MaxSegments: 4, MaxSupports: 0, SweepBudget: 2}},
		{"negative sweep budget", impl.IntegrityConfig{MaxCovers: 4, MaxSegments: 4, MaxSupports: 2, SweepBudget: -3}},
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
	wider.MaxSupports = 12
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
}

func TestAddCoverSupportAndUnsupport(t *testing.T) {
	board := newIntegrityBoard(t, testIntegrityConfig())
	addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b", "seg-c"}, 100)
	if err := board.Support("cover-a", "seg-b", "seg-a"); err != nil {
		t.Fatalf("Support: %v", err)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() after Support = %d, want 2", got)
	}
	supported, ok := board.Segment("cover-a", "seg-b")
	if !ok || supported.SupportedBy != 1 || supported.Supports != 0 || supported.Integrity != 100 {
		t.Fatalf("Segment(seg-b) = %+v/%v, want one supporting segment", supported, ok)
	}
	support, ok := board.Segment("cover-a", "seg-a")
	if !ok || support.Supports != 1 || support.SupportedBy != 0 {
		t.Fatalf("Segment(seg-a) = %+v/%v, want one supported segment", support, ok)
	}
	if got := board.Supports("cover-a", "seg-a"); len(got) != 1 || got[0] != "seg-b" {
		t.Fatalf("Supports(seg-a) = %+v, want seg-b", got)
	}
	if got := board.SupportedBy("cover-a", "seg-b"); len(got) != 1 || got[0] != "seg-a" {
		t.Fatalf("SupportedBy(seg-b) = %+v, want seg-a", got)
	}
	if err := board.Unsupport("cover-a", "seg-b", "seg-a"); err != nil {
		t.Fatalf("Unsupport: %v", err)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() after Unsupport = %d, want 3", got)
	}
	unsupported, ok := board.Segment("cover-a", "seg-b")
	if !ok || unsupported.SupportedBy != 0 {
		t.Fatalf("Segment(seg-b) after Unsupport = %+v/%v, want no supporting segment", unsupported, ok)
	}
	if got := board.Integrity("cover-a"); got != 300 {
		t.Fatalf("Integrity(cover-a) = %d, want 300 because support edges do not change integrity", got)
	}
	stats := board.Stats()
	if stats.Covers != 1 || stats.Segments != 3 || stats.Supports != 0 || stats.Rejected != 0 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want three segments and no support edges", stats)
	}
}

func TestDamageReducesIntegrityAndCollapses(t *testing.T) {
	board := newIntegrityBoard(t, testIntegrityConfig())
	addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b"}, 100)
	damaged := damageSegment(t, board, "cover-a", "seg-a", 40)
	if damaged.Integrity != 60 || damaged.MaxIntegrity != 100 || damaged.Collapsed || damaged.Generation != 1 || damaged.Revision != 2 {
		t.Fatalf("Damage = %+v, want 60 integrity left at revision 2", damaged)
	}
	if got := board.Integrity("cover-a"); got != 160 {
		t.Fatalf("Integrity(cover-a) = %d, want 160", got)
	}
	if got := board.DamageTotal("cover-a"); got != 40 {
		t.Fatalf("DamageTotal(cover-a) = %d, want 40", got)
	}
	log := board.DamageLog("cover-a")
	if len(log) != 1 || log[0].Kind != impl.RecordDamage || log[0].SegmentID != "seg-a" || log[0].Amount != 40 || log[0].Generation != 1 {
		t.Fatalf("DamageLog = %+v, want one forty point damage entry", log)
	}
	collapsed := damageSegment(t, board, "cover-a", "seg-b", 100)
	if !collapsed.Collapsed || collapsed.Integrity != 0 || collapsed.Revision != 3 {
		t.Fatalf("Damage to zero = %+v, want a collapsed segment at revision 3", collapsed)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3 after two damage settlements", got)
	}
	if got := board.CollapsedSegments("cover-a"); len(got) != 1 || got[0] != "seg-b" {
		t.Fatalf("CollapsedSegments() = %+v, want seg-b", got)
	}
	if got := board.DamageTotal("cover-a"); got != 140 {
		t.Fatalf("DamageTotal(cover-a) = %d, want 140", got)
	}
	if got := board.DamageLog("cover-a"); len(got) != 3 {
		t.Fatalf("DamageLog() = %+v, want one damage, one overkill damage and one collapse entry", got)
	}
	stats := board.Stats()
	if stats.Damages != 2 || stats.Collapses != 1 || stats.Intact != 1 || stats.Collapsed != 1 || stats.Integrity != 60 {
		t.Fatalf("Stats() = %+v, want one intact and one collapsed segment", stats)
	}
}

func TestRepairRebuildsCollapsedSegment(t *testing.T) {
	board := newIntegrityBoard(t, testIntegrityConfig())
	addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b"}, 100)
	report, err := board.Collapse("cover-a", "seg-a")
	if err != nil {
		t.Fatalf("Collapse: %v", err)
	}
	if len(report.Collapsed) != 1 || report.Collapsed[0] != "seg-a" {
		t.Fatalf("Collapse = %+v, want seg-a", report)
	}
	repair, err := board.Repair("cover-a", "seg-a")
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if repair.CoverID != "cover-a" || repair.SegmentID != "seg-a" || repair.Before != 0 || repair.After != 100 || repair.Revision != 3 {
		t.Fatalf("Repair = %+v, want a rebuilt segment at full integrity", repair)
	}
	restored, ok := board.Segment("cover-a", "seg-a")
	if !ok || restored.Collapsed || restored.Integrity != 100 || restored.MaxIntegrity != 100 {
		t.Fatalf("Segment after Repair = %+v/%v, want a full intact segment", restored, ok)
	}
	if got := board.Integrity("cover-a"); got != 200 {
		t.Fatalf("Integrity(cover-a) = %d, want 200", got)
	}
	if got := board.CollapsedSegments("cover-a"); len(got) != 0 {
		t.Fatalf("CollapsedSegments() = %+v, want none", got)
	}
	log := board.DamageLog("cover-a")
	if len(log) != 2 || log[0].Kind != impl.RecordCollapse || log[1].Kind != impl.RecordRepair {
		t.Fatalf("DamageLog() = %+v, want one collapse entry and one repair entry", log)
	}
	stats := board.Stats()
	if stats.Repairs != 1 || stats.Collapses != 1 || stats.Intact != 2 || stats.Collapsed != 0 || stats.Integrity != 200 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one repair and two intact segments", stats)
	}
}

func TestCollapsePropagatesAlongSupports(t *testing.T) {
	board := newIntegrityBoard(t, testIntegrityConfig())
	addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b", "seg-c"}, 100)
	if err := board.Support("cover-a", "seg-b", "seg-a"); err != nil {
		t.Fatalf("Support: %v", err)
	}
	if err := board.Support("cover-a", "seg-c", "seg-b"); err != nil {
		t.Fatalf("Support: %v", err)
	}
	report, err := board.Collapse("cover-a", "seg-a")
	if err != nil {
		t.Fatalf("Collapse: %v", err)
	}
	if len(report.Collapsed) != 3 || report.Collapsed[0] != "seg-a" || report.Collapsed[1] != "seg-b" || report.Collapsed[2] != "seg-c" {
		t.Fatalf("Collapse = %+v, want all three segments to go down", report)
	}
	if report.Visited != 3 || report.Revision != 4 {
		t.Fatalf("Collapse report = %+v, want three visited segments at revision 4", report)
	}
	if got := board.Integrity("cover-a"); got != 0 {
		t.Fatalf("Integrity(cover-a) = %d, want 0", got)
	}
	if got := board.CollapsedSegments("cover-a"); len(got) != 3 {
		t.Fatalf("CollapsedSegments() = %+v, want all three segments", got)
	}
	stats := board.Stats()
	if stats.Collapses != 3 || stats.Collapsed != 3 || stats.Intact != 0 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one wave over three segments", stats)
	}
}

func TestAddCoverRejectsInvalid(t *testing.T) {
	cfg := testIntegrityConfig()
	cfg.MaxCovers = 2
	cfg.MaxSegments = 4
	board := newIntegrityBoard(t, cfg)
	addIntegrityCover(t, board, "cover-a", []string{"a1", "a2"}, 100)
	addIntegrityCover(t, board, "cover-b", []string{"b1", "b2"}, 50)
	if _, err := board.AddCover("cover-c", []string{"c1"}, 100); !errors.Is(err, impl.ErrCoverLimit) {
		t.Fatalf("AddCover beyond the cover bound = %v, want ErrCoverLimit", err)
	}
	if _, err := board.AddCover("cover-a", []string{"x1"}, 100); !errors.Is(err, impl.ErrCoverExists) {
		t.Fatalf("duplicate AddCover = %v, want ErrCoverExists", err)
	}
	if _, err := board.AddCover("", []string{"x1"}, 100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCover with an empty cover = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddCover("cover-c", nil, 100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCover without segments = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddCover("cover-c", []string{"x1", "x1"}, 100); !errors.Is(err, impl.ErrSegmentExists) {
		t.Fatalf("AddCover with a duplicate segment = %v, want ErrSegmentExists", err)
	}
	if _, err := board.AddCover("cover-c", []string{"x1"}, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCover with zero integrity = %v, want ErrInvalidArgument", err)
	}
	if err := board.RemoveCover("cover-c"); !errors.Is(err, impl.ErrCoverUnknown) {
		t.Fatalf("RemoveCover on an unknown cover = %v, want ErrCoverUnknown", err)
	}
	if err := board.RemoveCover("cover-a"); err != nil {
		t.Fatalf("RemoveCover: %v", err)
	}
	if _, ok := board.Cover("cover-a"); ok {
		t.Fatal("Cover(cover-a) survived its removal")
	}
	stats := board.Stats()
	if stats.Covers != 1 || stats.Segments != 2 || stats.Rejected != 7 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one cover and seven rejections", stats)
	}
}

func TestSupportRejectsInvalidEdges(t *testing.T) {
	cfg := testIntegrityConfig()
	cfg.MaxSupports = 2
	board := newIntegrityBoard(t, cfg)
	addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b", "seg-c"}, 100)
	if err := board.Support("cover-a", "seg-a", "seg-a"); !errors.Is(err, impl.ErrSupportSelf) {
		t.Fatalf("self Support = %v, want ErrSupportSelf", err)
	}
	if err := board.Support("cover-a", "seg-x", "seg-a"); !errors.Is(err, impl.ErrSegmentUnknown) {
		t.Fatalf("Support on an unknown segment = %v, want ErrSegmentUnknown", err)
	}
	if err := board.Support("cover-x", "seg-a", "seg-b"); !errors.Is(err, impl.ErrCoverUnknown) {
		t.Fatalf("Support on an unknown cover = %v, want ErrCoverUnknown", err)
	}
	if err := board.Support("cover-a", "seg-b", "seg-a"); err != nil {
		t.Fatalf("Support: %v", err)
	}
	if err := board.Support("cover-a", "seg-b", "seg-a"); !errors.Is(err, impl.ErrSupportExists) {
		t.Fatalf("duplicate Support = %v, want ErrSupportExists", err)
	}
	if err := board.Support("cover-a", "seg-a", "seg-b"); !errors.Is(err, impl.ErrSupportCycle) {
		t.Fatalf("Support that closes a cycle = %v, want ErrSupportCycle", err)
	}
	if err := board.Support("cover-a", "seg-c", "seg-a"); err != nil {
		t.Fatalf("Support: %v", err)
	}
	if err := board.Support("cover-a", "seg-b", "seg-c"); !errors.Is(err, impl.ErrSupportLimit) {
		t.Fatalf("Support beyond the bound = %v, want ErrSupportLimit", err)
	}
	stats := board.Stats()
	if stats.Supports != 2 || stats.Rejected != 6 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two support edges and six rejections", stats)
	}
}

func TestDamageCollapseAndRepairRejectWrongState(t *testing.T) {
	board := newIntegrityBoard(t, testIntegrityConfig())
	addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b"}, 100)
	if _, err := board.Damage("cover-a", "seg-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Damage with zero amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Damage("cover-a", "seg-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Damage with a negative amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Damage("cover-a", "seg-x", 10); !errors.Is(err, impl.ErrSegmentUnknown) {
		t.Fatalf("Damage on an unknown segment = %v, want ErrSegmentUnknown", err)
	}
	if _, err := board.Collapse("cover-a", "seg-a"); err != nil {
		t.Fatalf("Collapse: %v", err)
	}
	if _, err := board.Collapse("cover-a", "seg-a"); !errors.Is(err, impl.ErrSegmentCollapsed) {
		t.Fatalf("repeated Collapse = %v, want ErrSegmentCollapsed", err)
	}
	if _, err := board.Damage("cover-a", "seg-a", 10); !errors.Is(err, impl.ErrSegmentCollapsed) {
		t.Fatalf("Damage on a collapsed segment = %v, want ErrSegmentCollapsed", err)
	}
	if _, err := board.Repair("cover-a", "seg-a"); err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if _, err := board.Repair("cover-a", "seg-a"); !errors.Is(err, impl.ErrSegmentIntact) {
		t.Fatalf("repeated Repair = %v, want ErrSegmentIntact", err)
	}
	if _, err := board.Damage("cover-x", "seg-a", 10); !errors.Is(err, impl.ErrCoverUnknown) {
		t.Fatalf("Damage on an unknown cover = %v, want ErrCoverUnknown", err)
	}
	stats := board.Stats()
	if stats.Rejected != 7 || stats.Damages != 0 || stats.Collapses != 1 || stats.Repairs != 1 {
		t.Fatalf("Stats() = %+v, want one collapse, one repair and seven rejections", stats)
	}
}

func TestIntegrityCapacity(t *testing.T) {
	cfg := testIntegrityConfig()
	cfg.MaxCovers = 2
	cfg.MaxSegments = 4
	cfg.MaxSupports = 1
	board := newIntegrityBoard(t, cfg)
	addIntegrityCover(t, board, "cover-a", []string{"a1", "a2"}, 100)
	addIntegrityCover(t, board, "cover-b", []string{"b1", "b2"}, 100)
	if err := board.Support("cover-a", "a1", "a2"); err != nil {
		t.Fatalf("Support: %v", err)
	}
	if err := board.Support("cover-b", "b1", "b2"); !errors.Is(err, impl.ErrSupportLimit) {
		t.Fatalf("Support beyond the bound = %v, want ErrSupportLimit", err)
	}
	if _, err := board.AddCover("cover-c", []string{"c1"}, 100); !errors.Is(err, impl.ErrCoverLimit) {
		t.Fatalf("AddCover beyond the cover bound = %v, want ErrCoverLimit", err)
	}
	stats := board.Stats()
	if stats.Covers != 2 || stats.Segments != 4 || stats.Supports != 1 || stats.Rejected != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two covers and one support edge", stats)
	}
}

func TestSweepRespectsBudget(t *testing.T) {
	cfg := testIntegrityConfig()
	cfg.MaxCovers = 1
	cfg.MaxSegments = 8
	cfg.SweepBudget = 2
	board := newIntegrityBoard(t, cfg)
	addIntegrityCover(t, board, "cover-a", []string{"seg-0", "seg-1", "seg-2", "seg-3", "seg-4", "seg-5"}, 100)
	if _, err := board.Collapse("cover-a", "seg-0"); err != nil {
		t.Fatalf("Collapse: %v", err)
	}
	for index := 1; index < 6; index++ {
		if err := board.Support("cover-a", fmt.Sprintf("seg-%d", index), "seg-0"); err != nil {
			t.Fatalf("Support(seg-%d): %v", index, err)
		}
	}
	if got := board.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7", got)
	}
	first, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Collapsed != 1 || first.Remaining != 4 || first.BudgetLeft != 0 {
		t.Fatalf("first Sweep = %+v, want seg-1 to go down in the first pass", first)
	}
	second, err := board.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if second.Examined != 2 || second.Collapsed != 2 || second.Remaining != 2 || second.BudgetLeft != 0 {
		t.Fatalf("second Sweep = %+v, want seg-2 and seg-3 to go down", second)
	}
	third, err := board.Sweep()
	if err != nil {
		t.Fatalf("third Sweep: %v", err)
	}
	if third.Examined != 2 || third.Collapsed != 2 || third.Remaining != 0 || third.BudgetLeft != 0 {
		t.Fatalf("third Sweep = %+v, want seg-4 and seg-5 to go down", third)
	}
	fourth, err := board.Sweep()
	if err != nil {
		t.Fatalf("fourth Sweep: %v", err)
	}
	if fourth.Examined != 2 || fourth.Collapsed != 0 || fourth.Remaining != 4 || fourth.BudgetLeft != 0 {
		t.Fatalf("fourth Sweep = %+v, want the cycle to wrap with no new collapses", fourth)
	}
	stats := board.Stats()
	if stats.Collapses != 6 || stats.Collapsed != 6 || stats.Sweeps != 4 || stats.Revision != 10 {
		t.Fatalf("Stats() = %+v, want six collapsed segments over four sweeps", stats)
	}
}

func TestSnapshotRoundTripKeepsIntegrity(t *testing.T) {
	cfg := testIntegrityConfig()
	board := newIntegrityBoard(t, cfg)
	addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b"}, 100)
	damageSegment(t, board, "cover-a", "seg-a", 40)
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2", got)
	}
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCoverIntegrityBoard(impl.IntegrityConfig{MaxCovers: 1, MaxSegments: 1, MaxSupports: 1, SweepBudget: 1})
	if err := fresh.Restore(payload); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after Restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after Restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 2 {
		t.Fatalf("Revision() after Restore = %d, want 2", got)
	}
	if got := fresh.Integrity("cover-a"); got != 160 {
		t.Fatalf("Integrity(cover-a) after Restore = %d, want 160", got)
	}
	if got := fresh.DamageTotal("cover-a"); got != 40 {
		t.Fatalf("DamageTotal(cover-a) after Restore = %d, want 40", got)
	}
	restored, ok := fresh.Segment("cover-a", "seg-a")
	if !ok || restored.Integrity != 60 || restored.Collapsed || restored.Generation != 1 {
		t.Fatalf("Segment(seg-a) after Restore = %+v/%v, want the saved sixty integrity", restored, ok)
	}
	if got := fresh.DamageLog("cover-a"); len(got) != 1 {
		t.Fatalf("DamageLog(cover-a) after Restore = %+v, want one entry", got)
	}
	damaged := damageSegment(t, fresh, "cover-a", "seg-b", 10)
	if damaged.Integrity != 90 || damaged.Revision != 3 {
		t.Fatalf("Damage after Restore = %+v, want 90 integrity at revision 3", damaged)
	}
	if got := fresh.Integrity("cover-a"); got != 150 {
		t.Fatalf("Integrity(cover-a) after the new damage = %d, want 150", got)
	}
	stats := fresh.Stats()
	if stats.Covers != 1 || stats.Segments != 2 || stats.Damages != 2 || stats.Collapsed != 0 || stats.Integrity != 150 {
		t.Fatalf("Stats() after Restore = %+v, want the saved cover plus one damage", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newIntegrityBoard(t, testIntegrityConfig())
	addIntegrityCover(t, board, "cover-a", []string{"seg-a", "seg-b"}, 100)
	damageSegment(t, board, "cover-a", "seg-a", 30)
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-cover-integrity-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := board.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
		if got := board.Covers(); len(got) != 1 {
			t.Fatalf("Covers() after rejected payload %d = %+v, want the live cover", index, got)
		}
		if got := board.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", index, got)
		}
		if got := board.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", index, got)
		}
		if got := board.Integrity("cover-a"); got != 170 {
			t.Fatalf("Integrity(cover-a) after rejected payload %d = %d, want 170", index, got)
		}
	}
	damaged := damageSegment(t, board, "cover-a", "seg-b", 10)
	if damaged.Revision != 3 || damaged.Integrity != 90 {
		t.Fatalf("Damage after rejected payloads = %+v, want 90 integrity at revision 3", damaged)
	}
}

func TestParallelDamageOnSeparateCovers(t *testing.T) {
	cfg := testIntegrityConfig()
	cfg.MaxCovers = 8
	cfg.MaxSegments = 8
	board := newIntegrityBoard(t, cfg)
	for index := 0; index < 6; index++ {
		addIntegrityCover(t, board, fmt.Sprintf("cover-%d", index), []string{"seg-main"}, 100)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			coverID := fmt.Sprintf("cover-%d", slot)
			view, err := board.Damage(coverID, "seg-main", 10)
			if err != nil {
				failures <- fmt.Errorf("Damage(%s): %w", coverID, err)
				return
			}
			if view.Integrity != 90 || view.Collapsed {
				failures <- fmt.Errorf("Damage(%s) = %+v, want 90 integrity", coverID, view)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel damage: %v", err)
	}
	for index := 0; index < 6; index++ {
		coverID := fmt.Sprintf("cover-%d", index)
		if got := board.Integrity(coverID); got != 90 {
			t.Fatalf("Integrity(%s) = %d, want 90", coverID, got)
		}
		if got := board.DamageTotal(coverID); got != 10 {
			t.Fatalf("DamageTotal(%s) = %d, want 10", coverID, got)
		}
	}
	stats := board.Stats()
	if stats.Covers != 6 || stats.Segments != 6 || stats.Damages != 6 || stats.Collapses != 0 || stats.Rejected != 0 || stats.Revision != 12 {
		t.Fatalf("Stats() = %+v, want six independent damage settlements at revision 12", stats)
	}
}
