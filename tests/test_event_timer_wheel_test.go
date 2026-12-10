package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-event-timer-wheel"
)

func testWheelConfig() impl.WheelConfig {
	return impl.WheelConfig{
		MaxTimers:    16,
		MaxPhases:    4,
		ExpireBudget: 4,
	}
}

func newTimerWheel(t *testing.T, cfg impl.WheelConfig) *impl.EventTimerWheel {
	t.Helper()
	return impl.NewEventTimerWheel(cfg)
}

func setWheelNow(t *testing.T, wheel *impl.EventTimerWheel, now uint64) {
	t.Helper()
	if err := wheel.SetNow(now); err != nil {
		t.Fatalf("SetNow(%d): %v", now, err)
	}
}

func addWheelTimer(t *testing.T, wheel *impl.EventTimerWheel, timerID string, phase, repeat int, first uint64) impl.TimerView {
	t.Helper()
	timer, err := wheel.AddTimer(timerID, phase, repeat, first, wheel.Generation())
	if err != nil {
		t.Fatalf("AddTimer(%s, %d, %d, %d): %v", timerID, phase, repeat, first, err)
	}
	return timer
}

func advanceWheel(t *testing.T, wheel *impl.EventTimerWheel, phase int, now uint64) impl.AdvanceReport {
	t.Helper()
	report, err := wheel.AdvanceTo(phase, now)
	if err != nil {
		t.Fatalf("AdvanceTo(%d, %d): %v", phase, now, err)
	}
	return report
}

func cancelWheelTimer(t *testing.T, wheel *impl.EventTimerWheel, timerID string) impl.TimerView {
	t.Helper()
	timer, err := wheel.Cancel(timerID, wheel.Generation())
	if err != nil {
		t.Fatalf("Cancel(%s): %v", timerID, err)
	}
	return timer
}

func wheelStats(t *testing.T, wheel *impl.EventTimerWheel) impl.WheelStats {
	t.Helper()
	return wheel.Stats()
}

func TestNewWheelStartsEmpty(t *testing.T) {
	cfg := testWheelConfig()
	wheel := newTimerWheel(t, cfg)
	if got := wheel.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := wheel.Now(); got != 0 {
		t.Fatalf("Now() = %d, want 0 for a fresh wheel", got)
	}
	if got := wheel.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh wheel", got)
	}
	if got := wheel.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh wheel", got)
	}
	if got := wheel.Timers(); len(got) != 0 {
		t.Fatalf("Timers() = %+v, want no timers", got)
	}
	if got := wheel.Fired(); len(got) != 0 {
		t.Fatalf("Fired() = %+v, want no fires", got)
	}
	if got := wheel.FiredCount(); got != 0 {
		t.Fatalf("FiredCount() = %d, want 0", got)
	}
	if got := wheel.Tombstones(); len(got) != 0 {
		t.Fatalf("Tombstones() = %+v, want none", got)
	}
	if got := wheel.ExpirePending(); got != 0 {
		t.Fatalf("ExpirePending() = %d, want 0", got)
	}
	if _, ok := wheel.NextDeadline(); ok {
		t.Fatal("NextDeadline reported a deadline on a fresh wheel")
	}
	if got := wheel.SlotDeadlines(); len(got) != 0 {
		t.Fatalf("SlotDeadlines() = %+v, want none", got)
	}
	if got := wheel.PhaseTimers(1); len(got) != 0 {
		t.Fatalf("PhaseTimers(1) = %+v, want none", got)
	}
	if _, ok := wheel.Timer("timer-a"); ok {
		t.Fatal("Timer reported a timer that was never defined")
	}
	stats := wheelStats(t, wheel)
	if stats.Timers != 0 || stats.Pending != 0 || stats.Fires != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty wheel at generation 1", stats)
	}
	setWheelNow(t, wheel, 1000)
	if got := wheel.Now(); got != 1000 {
		t.Fatalf("Now() after SetNow = %d, want 1000", got)
	}
	if got := wheel.Revision(); got != 1 {
		t.Fatalf("Revision() after SetNow = %d, want 1", got)
	}
	timer := addWheelTimer(t, wheel, "timer-a", 1, 0, 1100)
	if timer.TimerID != "timer-a" || timer.Phase != 1 || timer.Repeat != 0 || timer.Deadline != 1100 || timer.State != impl.TimerPending {
		t.Fatalf("AddTimer = %+v, want a pending timer at 1100", timer)
	}
	if got := wheel.Revision(); got != 2 {
		t.Fatalf("Revision() after AddTimer = %d, want 2", got)
	}
	if got := wheel.Generation(); got != 1 {
		t.Fatalf("Generation() after AddTimer = %d, want 1", got)
	}
}

func TestConfigureAppliesBoundsAndAdvancesGeneration(t *testing.T) {
	wheel := newTimerWheel(t, testWheelConfig())
	setWheelNow(t, wheel, 1000)
	addWheelTimer(t, wheel, "timer-a", 1, 0, 1100)
	wider := impl.WheelConfig{MaxTimers: 24, MaxPhases: 6, ExpireBudget: 8}
	if err := wheel.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := wheel.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := wheel.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := wheel.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2 because configuration leaves the revision alone", got)
	}
	if got := wheel.Timers(); len(got) != 1 {
		t.Fatalf("Timers() = %+v, want the timer preserved", got)
	}
	narrow := wider
	narrow.MaxTimers = 1
	narrow.MaxPhases = 1
	narrow.ExpireBudget = 2
	if err := wheel.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := wheel.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted configurations", got)
	}
	if _, err := wheel.AddTimer("timer-b", 1, 0, 1200, wheel.Generation()); !errors.Is(err, impl.ErrTimerLimit) {
		t.Fatalf("AddTimer beyond the narrowed timer bound = %v, want ErrTimerLimit", err)
	}
	if got := wheel.Timers(); len(got) != 1 {
		t.Fatalf("Timers() = %+v, want the accepted timer only", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testWheelConfig()
	wheel := newTimerWheel(t, cfg)
	cases := []struct {
		name string
		cfg  impl.WheelConfig
	}{
		{"zero timers", impl.WheelConfig{MaxTimers: 0, MaxPhases: 2, ExpireBudget: 2}},
		{"negative phases", impl.WheelConfig{MaxTimers: 4, MaxPhases: -1, ExpireBudget: 2}},
		{"zero budget", impl.WheelConfig{MaxTimers: 4, MaxPhases: 2, ExpireBudget: 0}},
		{"negative budget", impl.WheelConfig{MaxTimers: 4, MaxPhases: 2, ExpireBudget: -3}},
	}
	for _, testCase := range cases {
		if err := wheel.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := wheel.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := wheel.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.ExpireBudget = 8
	if err := wheel.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := wheel.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAddAndAdvanceOnce(t *testing.T) {
	wheel := newTimerWheel(t, testWheelConfig())
	setWheelNow(t, wheel, 1000)
	addWheelTimer(t, wheel, "timer-a", 1, 0, 1100)
	if got := wheel.Timers(); len(got) != 1 || got[0].TimerID != "timer-a" || got[0].State != impl.TimerPending || got[0].Deadline != 1100 {
		t.Fatalf("Timers() = %+v, want one pending timer at 1100", got)
	}
	if got, ok := wheel.NextDeadline(); !ok || got != 1100 {
		t.Fatalf("NextDeadline() = %d/%v, want 1100", got, ok)
	}
	if got := wheel.SlotDeadlines(); len(got) != 1 || got[0] != 1100 {
		t.Fatalf("SlotDeadlines() = %+v, want 1100", got)
	}
	if got := wheel.PhaseTimers(1); len(got) != 1 || got[0].TimerID != "timer-a" {
		t.Fatalf("PhaseTimers(1) = %+v, want timer-a", got)
	}
	if got := wheel.PhaseTimers(2); len(got) != 0 {
		t.Fatalf("PhaseTimers(2) = %+v, want none", got)
	}
	report := advanceWheel(t, wheel, 1, 1100)
	if report.Fired != 1 || report.Repeated != 0 || report.Now != 1100 || report.Generation != 1 || report.Revision != 3 {
		t.Fatalf("AdvanceTo = %+v, want one fired timer at revision 3", report)
	}
	fired := wheel.Fired()
	if len(fired) != 1 || fired[0].TimerID != "timer-a" || fired[0].Deadline != 1100 || fired[0].Phase != 1 || fired[0].Repeat != 0 {
		t.Fatalf("Fired() = %+v, want timer-a at 1100", fired)
	}
	stored, ok := wheel.Timer("timer-a")
	if !ok || stored.State != impl.TimerFired {
		t.Fatalf("Timer(timer-a) = %+v/%v, want the fired state", stored, ok)
	}
	if _, ok := wheel.NextDeadline(); ok {
		t.Fatal("NextDeadline reported a deadline after the once timer fired")
	}
	empty := advanceWheel(t, wheel, 1, 1200)
	if empty.Fired != 0 {
		t.Fatalf("AdvanceTo after the fire = %+v, want no fire", empty)
	}
	if got := wheel.FiredCount(); got != 1 {
		t.Fatalf("FiredCount() = %d, want 1", got)
	}
	stats := wheelStats(t, wheel)
	if stats.Fires != 1 || stats.Adds != 1 || stats.Advances != 2 || stats.Pending != 0 || stats.Completed != 1 {
		t.Fatalf("Stats() = %+v, want one fire and one completed timer", stats)
	}
}

func TestRepeatReschedulesAfterFiring(t *testing.T) {
	wheel := newTimerWheel(t, testWheelConfig())
	setWheelNow(t, wheel, 1000)
	addWheelTimer(t, wheel, "timer-a", 1, 100, 1100)
	first := advanceWheel(t, wheel, 1, 1100)
	if first.Fired != 1 || first.Repeated != 1 {
		t.Fatalf("first advance = %+v, want one fired and repeated timer", first)
	}
	stored, ok := wheel.Timer("timer-a")
	if !ok || stored.State != impl.TimerPending || stored.Deadline != 1200 {
		t.Fatalf("Timer after the first fire = %+v/%v, want pending at 1200", stored, ok)
	}
	if got, ok := wheel.NextDeadline(); !ok || got != 1200 {
		t.Fatalf("NextDeadline() = %d/%v, want 1200", got, ok)
	}
	second := advanceWheel(t, wheel, 1, 1200)
	if second.Fired != 1 || second.Repeated != 1 {
		t.Fatalf("second advance = %+v, want another fire", second)
	}
	fired := wheel.Fired()
	if len(fired) != 2 || fired[0].Deadline != 1100 || fired[1].Deadline != 1200 {
		t.Fatalf("Fired() = %+v, want deadlines 1100 and 1200", fired)
	}
	stored, ok = wheel.Timer("timer-a")
	if !ok || stored.Deadline != 1300 || stored.State != impl.TimerPending {
		t.Fatalf("Timer after the second fire = %+v/%v, want pending at 1300", stored, ok)
	}
	stats := wheelStats(t, wheel)
	if stats.Fires != 2 || stats.Pending != 1 || stats.Completed != 0 {
		t.Fatalf("Stats() = %+v, want two fires and one pending timer", stats)
	}
}

func TestPhaseGatesAdvance(t *testing.T) {
	wheel := newTimerWheel(t, testWheelConfig())
	setWheelNow(t, wheel, 1000)
	addWheelTimer(t, wheel, "timer-a", 1, 0, 1100)
	advanceWheel(t, wheel, 1, 1100)
	addWheelTimer(t, wheel, "timer-b", 2, 0, 1200)
	report := advanceWheel(t, wheel, 2, 1300)
	if report.Fired != 1 || report.Phase != 2 {
		t.Fatalf("AdvanceTo(phase 2) = %+v, want the second phase timer", report)
	}
	fired := wheel.Fired()
	if len(fired) != 2 || fired[0].TimerID != "timer-a" || fired[1].TimerID != "timer-b" {
		t.Fatalf("Fired() = %+v, want timer-a then timer-b", fired)
	}
	if stored, ok := wheel.Timer("timer-b"); !ok || stored.State != impl.TimerFired {
		t.Fatalf("Timer(timer-b) = %+v/%v, want the fired state", stored, ok)
	}
	if got := wheel.FiredCount(); got != 2 {
		t.Fatalf("FiredCount() = %d, want 2", got)
	}
}

func TestRescheduleMovesDeadline(t *testing.T) {
	wheel := newTimerWheel(t, testWheelConfig())
	setWheelNow(t, wheel, 1000)
	addWheelTimer(t, wheel, "timer-a", 1, 0, 1100)
	moved, err := wheel.Reschedule("timer-a", 1300, wheel.Generation())
	if err != nil {
		t.Fatalf("Reschedule: %v", err)
	}
	if moved.Deadline != 1300 || moved.State != impl.TimerPending {
		t.Fatalf("Reschedule = %+v, want pending at 1300", moved)
	}
	tombstones := wheel.Tombstones()
	if len(tombstones) != 1 || tombstones[0].TimerID != "timer-a" || tombstones[0].Deadline != 1100 || tombstones[0].Kind != "reschedule" || tombstones[0].NewDeadline != 1300 {
		t.Fatalf("Tombstones() = %+v, want the reschedule record", tombstones)
	}
	cancelled := cancelWheelTimer(t, wheel, "timer-a")
	if cancelled.State != impl.TimerCancelled || cancelled.Deadline != 1300 {
		t.Fatalf("Cancel = %+v, want the cancelled state at 1300", cancelled)
	}
	if got := wheel.Tombstones(); len(got) != 2 {
		t.Fatalf("Tombstones() = %+v, want the cancel record added", got)
	}
	stats := wheelStats(t, wheel)
	if stats.Reschedules != 1 || stats.Cancels != 1 || stats.Pending != 0 || stats.Cancelled != 1 {
		t.Fatalf("Stats() = %+v, want one reschedule and one cancel", stats)
	}
}

func TestAddTimerRejectsInvalid(t *testing.T) {
	cfg := testWheelConfig()
	cfg.MaxTimers = 2
	wheel := newTimerWheel(t, cfg)
	setWheelNow(t, wheel, 1000)
	cases := []struct {
		name    string
		timerID string
		phase   int
		repeat  int
		first   uint64
		want    error
	}{
		{"empty id", "", 1, 0, 1100, impl.ErrInvalidArgument},
		{"zero phase", "timer-a", 0, 0, 1100, impl.ErrInvalidArgument},
		{"phase too high", "timer-a", 5, 0, 1100, impl.ErrInvalidArgument},
		{"negative repeat", "timer-a", 1, -1, 1100, impl.ErrInvalidArgument},
		{"past deadline", "timer-a", 1, 0, 900, impl.ErrDeadlineOrder},
		{"stale generation", "timer-a", 1, 0, 1100, impl.ErrStaleGeneration},
	}
	for _, testCase := range cases {
		var err error
		if testCase.name == "stale generation" {
			_, err = wheel.AddTimer(testCase.timerID, testCase.phase, testCase.repeat, testCase.first, 0)
		} else {
			_, err = wheel.AddTimer(testCase.timerID, testCase.phase, testCase.repeat, testCase.first, wheel.Generation())
		}
		if !errors.Is(err, testCase.want) {
			t.Fatalf("AddTimer(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	addWheelTimer(t, wheel, "timer-a", 1, 0, 1100)
	if _, err := wheel.AddTimer("timer-a", 1, 0, 1300, wheel.Generation()); !errors.Is(err, impl.ErrTimerExists) {
		t.Fatalf("AddTimer with a used identifier = %v, want ErrTimerExists", err)
	}
	addWheelTimer(t, wheel, "timer-b", 1, 0, 1200)
	if _, err := wheel.AddTimer("timer-c", 1, 0, 1300, wheel.Generation()); !errors.Is(err, impl.ErrTimerLimit) {
		t.Fatalf("AddTimer beyond the timer bound = %v, want ErrTimerLimit", err)
	}
	stats := wheelStats(t, wheel)
	if stats.Timers != 2 || stats.Rejected != 8 {
		t.Fatalf("Stats() = %+v, want two timers and eight rejections", stats)
	}
}

func TestRescheduleAndCancelRejects(t *testing.T) {
	wheel := newTimerWheel(t, testWheelConfig())
	setWheelNow(t, wheel, 1000)
	addWheelTimer(t, wheel, "timer-a", 1, 0, 1100)
	addWheelTimer(t, wheel, "timer-b", 1, 0, 1100)
	if _, err := wheel.Reschedule("timer-x", 1200, wheel.Generation()); !errors.Is(err, impl.ErrTimerUnknown) {
		t.Fatalf("Reschedule on an unknown timer = %v, want ErrTimerUnknown", err)
	}
	if _, err := wheel.Cancel("timer-x", wheel.Generation()); !errors.Is(err, impl.ErrTimerUnknown) {
		t.Fatalf("Cancel on an unknown timer = %v, want ErrTimerUnknown", err)
	}
	if _, err := wheel.Reschedule("timer-a", 900, wheel.Generation()); !errors.Is(err, impl.ErrDeadlineOrder) {
		t.Fatalf("Reschedule into the past = %v, want ErrDeadlineOrder", err)
	}
	if _, err := wheel.Reschedule("timer-a", 1300, 0); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Reschedule with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if _, err := wheel.Cancel("timer-a", 0); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Cancel with a stale generation = %v, want ErrStaleGeneration", err)
	}
	advanceWheel(t, wheel, 1, 1200)
	if _, err := wheel.Reschedule("timer-a", 1300, wheel.Generation()); !errors.Is(err, impl.ErrTimerState) {
		t.Fatalf("Reschedule of a fired timer = %v, want ErrTimerState", err)
	}
	if _, err := wheel.Cancel("timer-b", wheel.Generation()); !errors.Is(err, impl.ErrTimerState) {
		t.Fatalf("Cancel of a fired timer = %v, want ErrTimerState", err)
	}
	stats := wheelStats(t, wheel)
	if stats.Fires != 2 || stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want two fires and seven rejections", stats)
	}
}

func TestSetNowAndTimeOrder(t *testing.T) {
	wheel := newTimerWheel(t, testWheelConfig())
	setWheelNow(t, wheel, 1000)
	if got := wheel.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1", got)
	}
	setWheelNow(t, wheel, 1000)
	if got := wheel.Revision(); got != 1 {
		t.Fatalf("Revision() after setting the same time = %d, want 1", got)
	}
	if err := wheel.SetNow(900); !errors.Is(err, impl.ErrTimeOrder) {
		t.Fatalf("SetNow backwards = %v, want ErrTimeOrder", err)
	}
	setWheelNow(t, wheel, 1200)
	if got := wheel.Now(); got != 1200 {
		t.Fatalf("Now() = %d, want 1200", got)
	}
	if got := wheel.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2", got)
	}
	if _, err := wheel.AddTimer("timer-a", 1, 0, 1100, wheel.Generation()); !errors.Is(err, impl.ErrDeadlineOrder) {
		t.Fatalf("AddTimer with a past deadline = %v, want ErrDeadlineOrder", err)
	}
	if _, err := wheel.AdvanceTo(1, 1100); !errors.Is(err, impl.ErrTimeOrder) {
		t.Fatalf("AdvanceTo backwards = %v, want ErrTimeOrder", err)
	}
	if _, err := wheel.AdvanceTo(0, 1300); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceTo with phase zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := wheel.AdvanceTo(5, 1300); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceTo with an unknown phase = %v, want ErrInvalidArgument", err)
	}
	advanceWheel(t, wheel, 1, 1300)
	if got := wheel.Now(); got != 1300 {
		t.Fatalf("Now() after the advance = %d, want 1300", got)
	}
	stats := wheelStats(t, wheel)
	if stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestTimerCapacity(t *testing.T) {
	cfg := testWheelConfig()
	cfg.MaxTimers = 2
	wheel := newTimerWheel(t, cfg)
	setWheelNow(t, wheel, 1000)
	addWheelTimer(t, wheel, "timer-a", 1, 0, 1100)
	addWheelTimer(t, wheel, "timer-b", 1, 0, 1200)
	if _, err := wheel.AddTimer("timer-c", 1, 0, 1300, wheel.Generation()); !errors.Is(err, impl.ErrTimerLimit) {
		t.Fatalf("AddTimer beyond the timer bound = %v, want ErrTimerLimit", err)
	}
	cancelWheelTimer(t, wheel, "timer-a")
	if got := wheel.ExpirePending(); got != 1 {
		t.Fatalf("ExpirePending() = %d, want 1", got)
	}
	report, err := wheel.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Examined != 1 || report.Expired != 1 || report.Remaining != 0 {
		t.Fatalf("Expire = %+v, want the cancel tombstone removed", report)
	}
	if got := wheel.Timers(); len(got) != 1 || got[0].TimerID != "timer-b" {
		t.Fatalf("Timers() after expiry = %+v, want timer-b only", got)
	}
	addWheelTimer(t, wheel, "timer-c", 1, 0, 1300)
	if got := wheel.Timers(); len(got) != 2 {
		t.Fatalf("Timers() = %+v, want two timers after freeing capacity", got)
	}
	stats := wheelStats(t, wheel)
	if stats.Timers != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two timers and one rejection", stats)
	}
}

func TestExpireRespectsBudget(t *testing.T) {
	cfg := testWheelConfig()
	cfg.ExpireBudget = 4
	wheel := newTimerWheel(t, cfg)
	setWheelNow(t, wheel, 1000)
	for i := 0; i < 12; i++ {
		addWheelTimer(t, wheel, fmt.Sprintf("timer-%02d", i), 1, 0, uint64(1100+i))
	}
	for i := 0; i < 12; i++ {
		cancelWheelTimer(t, wheel, fmt.Sprintf("timer-%02d", i))
	}
	if got := wheel.ExpirePending(); got != 12 {
		t.Fatalf("ExpirePending() = %d, want 12", got)
	}
	generation := wheel.Generation()
	examined := 0
	passes := 0
	for wheel.ExpirePending() > 0 && passes < 6 {
		report, err := wheel.Expire()
		if err != nil {
			t.Fatalf("Expire pass %d: %v", passes, err)
		}
		if report.Examined < 1 || report.Examined > cfg.ExpireBudget {
			t.Fatalf("Expire pass %d examined %d tombstones, want between 1 and %d", passes, report.Examined, cfg.ExpireBudget)
		}
		if report.BudgetLeft != cfg.ExpireBudget-report.Examined {
			t.Fatalf("Expire pass %d budget left = %d, want %d", passes, report.BudgetLeft, cfg.ExpireBudget-report.Examined)
		}
		if report.Remaining != wheel.ExpirePending() {
			t.Fatalf("Expire pass %d remaining = %d, want %d", passes, report.Remaining, wheel.ExpirePending())
		}
		if report.Generation != generation {
			t.Fatalf("Expire pass %d generation = %d, want %d", passes, report.Generation, generation)
		}
		examined += report.Examined
		passes++
	}
	if examined != 12 || passes != 3 || wheel.ExpirePending() != 0 {
		t.Fatalf("expired %d tombstones over %d passes with %d pending, want 12 over 3 with none pending", examined, passes, wheel.ExpirePending())
	}
	if got := wheel.Timers(); len(got) != 0 {
		t.Fatalf("Timers() after expiry = %+v, want the cancelled records removed", got)
	}
	revision := wheel.Revision()
	empty, err := wheel.Expire()
	if err != nil {
		t.Fatalf("empty Expire: %v", err)
	}
	if empty.Examined != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.ExpireBudget {
		t.Fatalf("empty Expire = %+v, want no work", empty)
	}
	if got := wheel.Revision(); got != revision {
		t.Fatalf("Revision() after the empty pass = %d, want %d", got, revision)
	}
	stats := wheelStats(t, wheel)
	if stats.Expirations != 3 || stats.Timers != 0 {
		t.Fatalf("Stats() = %+v, want three expiry passes over twelve tombstones", stats)
	}
}

func TestSnapshotRoundTripKeepsWheel(t *testing.T) {
	cfg := testWheelConfig()
	wheel := newTimerWheel(t, cfg)
	setWheelNow(t, wheel, 1000)
	addWheelTimer(t, wheel, "timer-a", 1, 200, 1100)
	advanceWheel(t, wheel, 1, 1100)
	addWheelTimer(t, wheel, "timer-b", 2, 0, 1200)
	data, err := wheel.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewEventTimerWheel(impl.WheelConfig{MaxTimers: 2, MaxPhases: 2, ExpireBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Now(); got != 1100 {
		t.Fatalf("Now() after restore = %d, want 1100", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	timers := fresh.Timers()
	if len(timers) != 2 || timers[0].TimerID != "timer-a" || timers[0].Deadline != 1300 || timers[1].TimerID != "timer-b" || timers[1].Deadline != 1200 {
		t.Fatalf("Timers() after restore = %+v, want timer-a at 1300 and timer-b at 1200", timers)
	}
	if got := fresh.Fired(); len(got) != 1 || got[0].TimerID != "timer-a" || got[0].Deadline != 1100 {
		t.Fatalf("Fired() after restore = %+v, want the first fire", got)
	}
	if got := fresh.Tombstones(); len(got) != 0 {
		t.Fatalf("Tombstones() after restore = %+v, want none", got)
	}
	second := advanceWheel(t, fresh, 2, 1200)
	if second.Fired != 1 || second.Now != 1200 {
		t.Fatalf("phase 2 advance after restore = %+v, want timer-b fired", second)
	}
	first := advanceWheel(t, fresh, 1, 1300)
	if first.Fired != 1 {
		t.Fatalf("phase 1 advance after restore = %+v, want timer-a fired", first)
	}
	if got := fresh.FiredCount(); got != 3 {
		t.Fatalf("FiredCount() = %d, want 3", got)
	}
	stats := fresh.Stats()
	if stats.Fires != 3 || stats.Timers != 2 || stats.Pending != 1 {
		t.Fatalf("Stats() after restore = %+v, want three fires and one pending timer", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	wheel := newTimerWheel(t, testWheelConfig())
	setWheelNow(t, wheel, 1000)
	addWheelTimer(t, wheel, "timer-a", 1, 0, 1100)
	good, err := wheel.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-timer-wheel-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := wheel.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := wheel.Timers(); len(got) != 1 {
			t.Fatalf("Timers() after rejected payload %d = %+v, want the live timer", i, got)
		}
		if got := wheel.Now(); got != 1000 {
			t.Fatalf("Now() after rejected payload %d = %d, want 1000", i, got)
		}
		if got := wheel.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
	}
	addWheelTimer(t, wheel, "timer-b", 1, 0, 1200)
	stats := wheelStats(t, wheel)
	if stats.Timers != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live wheel untouched", stats)
	}
}

func TestParallelAddTimers(t *testing.T) {
	cfg := testWheelConfig()
	cfg.MaxTimers = 8
	wheel := newTimerWheel(t, cfg)
	setWheelNow(t, wheel, 1000)
	generation := wheel.Generation()
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			timerID := fmt.Sprintf("timer-%d", index)
			if _, err := wheel.AddTimer(timerID, 1, 0, uint64(1100+index), generation); err != nil {
				failures <- fmt.Errorf("AddTimer(%s): %w", timerID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel AddTimer: %v", err)
	}
	if got := wheel.Timers(); len(got) != 6 {
		t.Fatalf("Timers() = %+v, want six timers", got)
	}
	stats := wheelStats(t, wheel)
	if stats.Adds != 6 || stats.Timers != 6 || stats.Pending != 6 || stats.Rejected != 0 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want six pending timers at revision 7", stats)
	}
}
