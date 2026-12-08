package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-09"
)

var focusCfg = impl.FocusConfig{
	Range:               300,
	MaxAngleDeg:         90,
	HysteresisFrames:    5,
	SwitchMargin:        100,
	LongPressFrames:     3,
	MaxCandidates:       4,
	MaxRequestsPerFrame: 2,
	ActionBudget:        10,
	OccupiedPenalty:     500,
}

func newSelector() *impl.InteractionFocusSelector {
	return impl.NewInteractionFocusSelector(focusCfg)
}

func registerItem(t *testing.T, s *impl.InteractionFocusSelector, id string, x, y, priority int, exclusive, available bool) {
	t.Helper()
	item := impl.Interactable{ID: id, X: x, Y: y, Category: "device", Priority: priority, Exclusive: exclusive, Available: available}
	if err := s.Register(item); err != nil {
		t.Fatalf("Register(%q) failed: %v", id, err)
	}
}

func mustEvaluate(t *testing.T, s *impl.InteractionFocusSelector, frame int) impl.FocusReport {
	t.Helper()
	report, err := s.Evaluate(frame)
	if err != nil {
		t.Fatalf("Evaluate(%d) failed: %v", frame, err)
	}
	return report
}

func mustPress(t *testing.T, s *impl.InteractionFocusSelector, frame int) impl.PressResult {
	t.Helper()
	result, err := s.Press(impl.PressRequest{Frame: frame})
	if err != nil {
		t.Fatalf("Press(%d) failed: %v", frame, err)
	}
	return result
}

func TestSelectorConfigAndInitialState(t *testing.T) {
	s := newSelector()
	cfg := s.Config()
	if cfg.Range != 300 || cfg.HysteresisFrames != 5 || cfg.ActionBudget != 10 {
		t.Fatalf("Config() = %+v, want the configured focus bounds", cfg)
	}
	if s.Frame() != 0 || s.Progress() != 0 || s.HysteresisRemaining() != 0 || s.Budget() != 10 {
		t.Fatalf("initial frame/progress/hysteresis/budget = %d/%d/%d/%d",
			s.Frame(), s.Progress(), s.HysteresisRemaining(), s.Budget())
	}
	if _, ok := s.Focus(); ok {
		t.Fatal("fresh selector reports a focus")
	}
	registerItem(t, s, "A", 100, 0, 1, false, true)
}

func TestRegisterValidatesItems(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	if err := s.Register(impl.Interactable{ID: "A", X: 5, Y: 0, Priority: 1, Available: true}); !errors.Is(err, impl.ErrDuplicateInteractable) {
		t.Fatalf("duplicate item error = %v, want ErrDuplicateInteractable", err)
	}
	if err := s.Register(impl.Interactable{ID: "", X: 5, Y: 0, Priority: 1, Available: true}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank item error = %v, want ErrInvalidRequest", err)
	}
	if err := s.Register(impl.Interactable{ID: "B", X: 5, Y: 0, Priority: -1, Available: true}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative priority error = %v, want ErrInvalidRequest", err)
	}
	if err := s.Remove("Z"); !errors.Is(err, impl.ErrUnknownInteractable) {
		t.Fatalf("unknown remove error = %v, want ErrUnknownInteractable", err)
	}
	if err := s.SetOccupied("Z", true); !errors.Is(err, impl.ErrUnknownInteractable) {
		t.Fatalf("unknown occupancy error = %v, want ErrUnknownInteractable", err)
	}
	if err := s.SetAvailable("Z", false); !errors.Is(err, impl.ErrUnknownInteractable) {
		t.Fatalf("unknown availability error = %v, want ErrUnknownInteractable", err)
	}
}

func TestEvaluateFiltersRangeAngleAndAvailability(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	registerItem(t, s, "far", 400, 0, 9, false, true)
	registerItem(t, s, "behind", -100, 0, 9, false, true)
	registerItem(t, s, "side", 0, 150, 1, false, true)
	registerItem(t, s, "off", 50, 0, 9, false, false)
	report := mustEvaluate(t, s, 0)
	if report.FocusID != "A" || report.Score != 900 || report.Candidates != 2 {
		t.Fatalf("report = %+v, want focus A at score 900 with two candidates", report)
	}
	if report.HysteresisRemaining != 5 || !report.Switched {
		t.Fatalf("first evaluation = %+v, want a fresh 5 frame hysteresis", report)
	}
}

func TestUnavailableItemFallsToNextCandidate(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, true, true)
	registerItem(t, s, "B", 150, 0, 1, false, true)
	if report := mustEvaluate(t, s, 0); report.FocusID != "A" || report.Score != 900 {
		t.Fatalf("first evaluation = %+v, want A at 900", report)
	}
	if err := s.SetAvailable("A", false); err != nil {
		t.Fatalf("SetAvailable(A) failed: %v", err)
	}
	report := mustEvaluate(t, s, 1)
	if report.FocusID != "B" || report.Score != 850 || !report.Switched {
		t.Fatalf("report with A unavailable = %+v, want a switch to B at 850", report)
	}
	if err := s.SetAvailable("A", true); err != nil {
		t.Fatalf("SetAvailable(A, true) failed: %v", err)
	}
	back := mustEvaluate(t, s, 2)
	if back.FocusID != "A" || back.Score != 900 {
		t.Fatalf("report after A returns = %+v, want A at 900", back)
	}
}

func TestEvaluateRepeatsKeepFocus(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	first := mustEvaluate(t, s, 0)
	if first.FocusID != "A" || first.HysteresisRemaining != 5 {
		t.Fatalf("first evaluation = %+v, want A with 5 hysteresis frames", first)
	}
	second := mustEvaluate(t, s, 0)
	if second.FocusID != "A" || second.Switched || second.HysteresisRemaining != 4 {
		t.Fatalf("second evaluation = %+v, want A retained with 4 frames", second)
	}
	third := mustEvaluate(t, s, 1)
	if third.FocusID != "A" || third.Switched || third.HysteresisRemaining != 3 {
		t.Fatalf("third evaluation = %+v, want A retained with 3 frames", third)
	}
	if err := s.SetOccupied("A", true); err != nil {
		t.Fatalf("SetOccupied(A) failed: %v", err)
	}
	fourth := mustEvaluate(t, s, 2)
	if fourth.FocusID != "A" || fourth.Switched {
		t.Fatalf("evaluation after occupancy = %+v, want A retained", fourth)
	}
}

func TestLongPressProgressSurvivesEvaluation(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	mustEvaluate(t, s, 0)
	mustPress(t, s, 0)
	mustPress(t, s, 0)
	report := mustEvaluate(t, s, 1)
	if report.FocusID != "A" || report.Progress != 2 || report.Switched {
		t.Fatalf("evaluation = %+v, want A kept with progress 2", report)
	}
	result := mustPress(t, s, 1)
	if result.Progress != 0 || !result.Completed {
		t.Fatalf("press after evaluation = %+v, want the long press completed", result)
	}
}

func TestLongPressProgressCompletes(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	mustEvaluate(t, s, 0)
	first := mustPress(t, s, 0)
	if first.Progress != 1 || first.Completed || first.Budget != 9 {
		t.Fatalf("first press = %+v, want progress 1 and budget 9", first)
	}
	second := mustPress(t, s, 0)
	if second.Progress != 2 || second.Completed || second.Budget != 8 {
		t.Fatalf("second press = %+v, want progress 2 and budget 8", second)
	}
	third := mustPress(t, s, 1)
	if third.Progress != 0 || !third.Completed || third.Budget != 7 {
		t.Fatalf("third press = %+v, want completion and budget 7", third)
	}
	if id, ok := s.Focus(); !ok || id != "A" {
		t.Fatalf("focus after completion = %q/%v, want A", id, ok)
	}
}

func TestPressWithoutFocusKeepsBudget(t *testing.T) {
	s := newSelector()
	if _, err := s.Press(impl.PressRequest{Frame: 0}); !errors.Is(err, impl.ErrNoFocus) {
		t.Fatalf("empty press error = %v, want ErrNoFocus", err)
	}
	if s.Budget() != 10 {
		t.Fatalf("budget after empty press = %d, want 10", s.Budget())
	}
	report := mustEvaluate(t, s, 1)
	if report.FocusID != "" || report.Switched {
		t.Fatalf("empty evaluation = %+v, want no focus and no switch", report)
	}
	if _, err := s.Press(impl.PressRequest{Frame: 1}); !errors.Is(err, impl.ErrNoFocus) {
		t.Fatalf("second empty press error = %v, want ErrNoFocus", err)
	}
	if stats := s.Stats(); stats.Rejected != 2 || stats.Budget != 10 {
		t.Fatalf("stats = %+v, want two rejects and an untouched budget", stats)
	}
}

func TestLeaveAvailabilityClearsFocusAndProgress(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	mustEvaluate(t, s, 0)
	mustPress(t, s, 0)
	mustPress(t, s, 0)
	if err := s.SetAvailable("A", false); err != nil {
		t.Fatalf("SetAvailable failed: %v", err)
	}
	report := mustEvaluate(t, s, 1)
	if report.FocusID != "" || !report.Switched || report.Progress != 0 {
		t.Fatalf("report after leaving range = %+v, want the focus cleared", report)
	}
	if s.HysteresisRemaining() != 0 {
		t.Fatalf("hysteresis after leaving range = %d, want 0", s.HysteresisRemaining())
	}
	if _, err := s.Press(impl.PressRequest{Frame: 1}); !errors.Is(err, impl.ErrNoFocus) {
		t.Fatalf("press after leaving error = %v, want ErrNoFocus", err)
	}
	if s.Budget() != 8 {
		t.Fatalf("budget after rejected press = %d, want 8", s.Budget())
	}
	if err := s.SetAvailable("A", true); err != nil {
		t.Fatalf("SetAvailable(true) failed: %v", err)
	}
	again := mustEvaluate(t, s, 2)
	if again.FocusID != "A" || again.Progress != 0 {
		t.Fatalf("re-entry report = %+v, want A with fresh progress", again)
	}
}

func TestPressFrameBudget(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	mustEvaluate(t, s, 0)
	mustPress(t, s, 0)
	mustPress(t, s, 0)
	if _, err := s.Press(impl.PressRequest{Frame: 0}); !errors.Is(err, impl.ErrFrameBudget) {
		t.Fatalf("third press in one frame error = %v, want ErrFrameBudget", err)
	}
	if s.Budget() != 8 {
		t.Fatalf("budget after frame budget reject = %d, want 8", s.Budget())
	}
	result := mustPress(t, s, 1)
	if result.Progress != 3 || !result.Completed || result.Budget != 7 {
		t.Fatalf("next-frame press = %+v, want completion at budget 7", result)
	}
}

func TestSnapshotRestoreKeepsProgress(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	mustEvaluate(t, s, 0)
	mustPress(t, s, 0)
	mustPress(t, s, 0)
	mustEvaluate(t, s, 0)
	data, err := s.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newSelector()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if id, ok := restored.Focus(); !ok || id != "A" {
		t.Fatalf("restored focus = %q/%v, want A", id, ok)
	}
	if restored.Progress() != 2 || restored.Budget() != 8 || restored.HysteresisRemaining() != 4 {
		t.Fatalf("restored progress/budget/hysteresis = %d/%d/%d, want 2/8/4",
			restored.Progress(), restored.Budget(), restored.HysteresisRemaining())
	}
	result := mustPress(t, restored, 1)
	if result.Progress != 0 || !result.Completed || result.Budget != 7 {
		t.Fatalf("restored press = %+v, want the long press completed", result)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	mustEvaluate(t, s, 0)
	mustPress(t, s, 0)
	mustPress(t, s, 0)
	if err := s.Restore([]byte("not-a-focus")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := s.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if id, ok := s.Focus(); !ok || id != "A" || s.Progress() != 2 {
		t.Fatalf("state after bad restore = %q/%v progress %d, want A with progress 2", id, ok, s.Progress())
	}
}

func TestInvalidFramesRejected(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	if _, err := s.Evaluate(-1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative evaluate error = %v, want ErrInvalidRequest", err)
	}
	mustEvaluate(t, s, 5)
	if _, err := s.Evaluate(4); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("regressed evaluate error = %v, want ErrFrameRegression", err)
	}
	if _, err := s.Press(impl.PressRequest{Frame: -1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative press error = %v, want ErrInvalidRequest", err)
	}
	if _, err := s.Press(impl.PressRequest{Frame: 4}); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("regressed press error = %v, want ErrFrameRegression", err)
	}
	if s.Frame() != 5 {
		t.Fatalf("frame after rejected calls = %d, want 5", s.Frame())
	}
}

func TestStatsReportSwitchesAndCompletions(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "A", 100, 0, 1, false, true)
	mustEvaluate(t, s, 0)
	registerItem(t, s, "C", 100, 0, 3, false, true)
	mustEvaluate(t, s, 1)
	mustPress(t, s, 1)
	mustPress(t, s, 2)
	mustPress(t, s, 3)
	stats := s.Stats()
	if stats.Evaluates != 2 || stats.Switches != 2 || stats.Presses != 3 || stats.Completions != 1 {
		t.Fatalf("stats = %+v, want 2 evaluations, 2 switches, 3 presses and 1 completion", stats)
	}
	if stats.Budget != 7 || stats.Frame != 3 || stats.FocusID != "C" || stats.Progress != 0 {
		t.Fatalf("stats tail = %+v, want budget 7, frame 3, focus C and progress 0", stats)
	}
	if stats.Rejected != 0 {
		t.Fatalf("rejects = %d, want 0", stats.Rejected)
	}
}

func TestEvaluateTieKeepsSmallerIdentifier(t *testing.T) {
	s := newSelector()
	registerItem(t, s, "B", 100, 0, 1, false, true)
	registerItem(t, s, "A", 100, 0, 1, false, true)
	first := mustEvaluate(t, s, 0)
	if first.FocusID != "A" || first.Score != 900 {
		t.Fatalf("tie report = %+v, want the smaller identifier A at 900", first)
	}
	second := mustEvaluate(t, s, 1)
	if second.FocusID != "A" || second.Switched || second.HysteresisRemaining != 4 {
		t.Fatalf("second tie report = %+v, want A retained with 4 frames left", second)
	}
}
