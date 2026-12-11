package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-event-time-watermark"
)

func testWatermarkConfig() impl.WatermarkConfig {
	return impl.WatermarkConfig{
		MaxWindows:  4,
		MaxKeys:     4,
		WindowSpan:  10,
		MaxLateness: 5,
	}
}

func mustAddEvent(t *testing.T, a *impl.WatermarkAggregator, key string, eventTime int, value string) impl.Event {
	t.Helper()
	event, err := a.AddEvent(key, eventTime, value)
	if err != nil {
		t.Fatalf("AddEvent(%q, %d) failed: %v", key, eventTime, err)
	}
	return event
}

func mustAdvance(t *testing.T, a *impl.WatermarkAggregator, t2 int) []impl.Window {
	t.Helper()
	fired, err := a.AdvanceWatermark(t2)
	if err != nil {
		t.Fatalf("AdvanceWatermark(%d) failed: %v", t2, err)
	}
	return fired
}

func TestNewAggregatorStartsEmpty(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	event := mustAddEvent(t, a, "user-a", 3, "click")
	if event.Key != "user-a" || event.Time != 3 || event.Value != "click" {
		t.Fatalf("event = %+v, want the accepted click", event)
	}
	if got := a.Watermark(); got != 0 {
		t.Fatalf("Watermark = %d, want 0", got)
	}
	if stats := a.Stats(); stats.Events != 1 || stats.Windows != 1 || stats.Keys != 1 {
		t.Fatalf("stats = %+v, want one event in one window", stats)
	}
}

func TestConfigureReplacesWatermarkLimits(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	cfg := impl.WatermarkConfig{MaxWindows: 8, MaxKeys: 6, WindowSpan: 20, MaxLateness: 2}
	if err := a.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := a.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustAddEvent(t, a, "user-b", 21, "view")
	if windows := a.Windows(); len(windows) != 1 || windows[0].Start != 20 || windows[0].End != 40 {
		t.Fatalf("windows = %+v, want the twenty-wide window at 20", windows)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	cases := []impl.WatermarkConfig{
		{MaxWindows: 0, MaxKeys: 2, WindowSpan: 10, MaxLateness: 1},
		{MaxWindows: 2, MaxKeys: 0, WindowSpan: 10, MaxLateness: 1},
		{MaxWindows: 2, MaxKeys: 2, WindowSpan: 0, MaxLateness: 1},
		{MaxWindows: 2, MaxKeys: 2, WindowSpan: 10, MaxLateness: -1},
	}
	for i, cfg := range cases {
		if err := a.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestAddEventOpensWindow(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	mustAddEvent(t, a, "user-a", 3, "click")
	windows := a.Windows()
	if len(windows) != 1 {
		t.Fatalf("Windows = %+v, want one window", windows)
	}
	window := windows[0]
	if window.Start != 0 || window.End != 10 || window.Count != 1 || window.State != impl.WindowOpen {
		t.Fatalf("window = %+v, want the open window 0-10 with one event", window)
	}
	stored, ok := a.Window(window.ID)
	if !ok || stored.Count != 1 {
		t.Fatalf("Window(%q) = %+v/%v, want the open window", window.ID, stored, ok)
	}
	if got := a.KeyCount("user-a"); got != 1 {
		t.Fatalf("KeyCount = %d, want 1", got)
	}
}

func TestAddEventAccumulatesInSameWindow(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	mustAddEvent(t, a, "user-a", 1, "click")
	mustAddEvent(t, a, "user-b", 7, "view")
	mustAddEvent(t, a, "user-a", 9, "click")
	windows := a.Windows()
	if len(windows) != 1 || windows[0].Count != 3 {
		t.Fatalf("Windows = %+v, want one window with three events", windows)
	}
	if got := a.KeyCount("user-a"); got != 2 {
		t.Fatalf("KeyCount = %d, want 2", got)
	}
	if values := a.Values("user-a"); len(values) != 2 || values[0] != "click" || values[1] != "click" {
		t.Fatalf("Values = %+v, want the two clicks", values)
	}
	if stats := a.Stats(); stats.Values != 3 {
		t.Fatalf("stats = %+v, want three buffered values", stats)
	}
}

func TestAdvanceWatermarkFiresWindow(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	mustAddEvent(t, a, "user-a", 3, "click")
	if fired := mustAdvance(t, a, 14); len(fired) != 0 {
		t.Fatalf("fired = %+v, want nothing before end plus lateness", fired)
	}
	if got := a.Watermark(); got != 14 {
		t.Fatalf("Watermark = %d, want 14", got)
	}
	fired := mustAdvance(t, a, 15)
	if len(fired) != 1 || fired[0].Start != 0 || fired[0].Count != 1 || fired[0].State != impl.WindowFired {
		t.Fatalf("fired = %+v, want the fired window 0-10", fired)
	}
	if windows := a.Windows(); len(windows) != 0 {
		t.Fatalf("Windows = %+v, want no open windows", windows)
	}
	if firedHistory := a.Fired(); len(firedHistory) != 1 || firedHistory[0].Start != 0 {
		t.Fatalf("Fired = %+v, want the fired window", firedHistory)
	}
	if stats := a.Stats(); stats.Fired != 1 {
		t.Fatalf("stats = %+v, want one fired window", stats)
	}
}

func TestAddEventRejectsAfterWindowFired(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	mustAddEvent(t, a, "user-a", 3, "click")
	mustAdvance(t, a, 15)
	if _, err := a.AddEvent("user-a", 9, "late"); !errors.Is(err, impl.ErrLateEvent) {
		t.Fatalf("late event error = %v, want ErrLateEvent", err)
	}
	if stats := a.Stats(); stats.Late != 1 || stats.Events != 1 {
		t.Fatalf("stats = %+v, want one late rejection", stats)
	}
}

func TestAdvanceRejectsWatermarkRegression(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	mustAdvance(t, a, 10)
	if _, err := a.AdvanceWatermark(9); !errors.Is(err, impl.ErrWatermarkRegress) {
		t.Fatalf("regression error = %v, want ErrWatermarkRegress", err)
	}
	if got := a.Watermark(); got != 10 {
		t.Fatalf("Watermark = %d, want 10", got)
	}
	mustAdvance(t, a, 10)
	if got := a.Watermark(); got != 10 {
		t.Fatalf("Watermark = %d, want 10", got)
	}
}

func TestAddEventRejectsBeyondLateness(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	mustAdvance(t, a, 20)
	if _, err := a.AddEvent("user-a", 14, "stale"); !errors.Is(err, impl.ErrLateEvent) {
		t.Fatalf("beyond lateness error = %v, want ErrLateEvent", err)
	}
	mustAddEvent(t, a, "user-a", 15, "edge")
	if windows := a.Windows(); len(windows) != 1 || windows[0].Start != 10 {
		t.Fatalf("Windows = %+v, want the window at 10", windows)
	}
}

func TestSealRejectsNewEvents(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	if err := a.Seal(); err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	if !a.Sealed() {
		t.Fatalf("Sealed = false, want true")
	}
	if _, err := a.AddEvent("user-a", 3, "click"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("sealed add error = %v, want ErrSealed", err)
	}
	if stats := a.Stats(); stats.Events != 0 {
		t.Fatalf("stats = %+v, want no accepted events", stats)
	}
}

func TestWindowCapEnforced(t *testing.T) {
	cfg := testWatermarkConfig()
	cfg.MaxWindows = 1
	a := impl.NewWatermarkAggregator(cfg)
	mustAddEvent(t, a, "user-a", 3, "one")
	if _, err := a.AddEvent("user-a", 13, "two"); !errors.Is(err, impl.ErrWindowCap) {
		t.Fatalf("window cap error = %v, want ErrWindowCap", err)
	}
	if got := len(a.Windows()); got != 1 {
		t.Fatalf("Windows = %d, want 1", got)
	}
}

func TestKeyCapEnforced(t *testing.T) {
	cfg := testWatermarkConfig()
	cfg.MaxKeys = 1
	a := impl.NewWatermarkAggregator(cfg)
	mustAddEvent(t, a, "user-a", 3, "one")
	if _, err := a.AddEvent("user-b", 4, "two"); !errors.Is(err, impl.ErrKeyCap) {
		t.Fatalf("key cap error = %v, want ErrKeyCap", err)
	}
	if got := a.Stats().Keys; got != 1 {
		t.Fatalf("Keys = %d, want 1", got)
	}
}

func TestSnapshotRestoresWatermarkAndWindows(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	mustAddEvent(t, a, "user-a", 3, "click")
	mustAddEvent(t, a, "user-a", 7, "click")
	mustAddEvent(t, a, "user-b", 12, "view")
	mustAdvance(t, a, 14)
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewWatermarkAggregator(testWatermarkConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Watermark(); got != 14 {
		t.Fatalf("restored watermark = %d, want 14", got)
	}
	if windows := restored.Windows(); len(windows) != 2 {
		t.Fatalf("restored windows = %+v, want two open windows", windows)
	}
	if got := restored.KeyCount("user-a"); got != 2 {
		t.Fatalf("restored KeyCount = %d, want 2", got)
	}
	fired := mustAdvance(t, restored, 15)
	if len(fired) != 1 || fired[0].Start != 0 || fired[0].Count != 2 {
		t.Fatalf("fired after restore = %+v, want the window 0-10 with two events", fired)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	a := impl.NewWatermarkAggregator(testWatermarkConfig())
	mustAddEvent(t, a, "user-a", 3, "click")
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := a.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := a.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := a.KeyCount("user-a"); got != 1 {
		t.Fatalf("KeyCount after rejected restore = %d, want 1", got)
	}
}

func TestConcurrentEventsOnDifferentKeys(t *testing.T) {
	cfg := testWatermarkConfig()
	cfg.MaxKeys = 16
	a := impl.NewWatermarkAggregator(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = a.AddEvent(fmt.Sprintf("user-%02d", i), 3, fmt.Sprintf("v-%d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("event %d failed: %v", i, err)
		}
	}
	if windows := a.Windows(); len(windows) != 1 || windows[0].Count != workers {
		t.Fatalf("Windows = %+v, want one window with %d events", windows, workers)
	}
	if stats := a.Stats(); stats.Events != workers || stats.Keys != workers {
		t.Fatalf("stats = %+v, want %d events from distinct keys", stats, workers)
	}
}
