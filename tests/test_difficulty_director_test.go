package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-difficulty-director"
)

func testDirectorConfig() impl.DirectorConfig {
	return impl.DirectorConfig{
		WindowSize:   4,
		MaxIntensity: 10,
		MaxPhase:     3,
		EvictBudget:  2,
		KeepTicks:    100,
	}
}

func newDirector(t *testing.T, cfg impl.DirectorConfig) *impl.DifficultyDirector {
	t.Helper()
	return impl.NewDifficultyDirector(cfg)
}

func recordSample(t *testing.T, director *impl.DifficultyDirector, kind string, at int64) impl.SampleView {
	t.Helper()
	sample, err := director.Record(kind, at)
	if err != nil {
		t.Fatalf("Record(%s, %d): %v", kind, at, err)
	}
	return sample
}

func advancePhase(t *testing.T, director *impl.DifficultyDirector, phase, intensity int) impl.PhaseView {
	t.Helper()
	view, err := director.AdvancePhase(phase, intensity)
	if err != nil {
		t.Fatalf("AdvancePhase(%d, %d): %v", phase, intensity, err)
	}
	return view
}

func TestNewDirectorStartsEmpty(t *testing.T) {
	cfg := testDirectorConfig()
	director := newDirector(t, cfg)
	if got := director.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := director.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh director", got)
	}
	if got := director.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh director", got)
	}
	if got := director.Now(); got != 0 {
		t.Fatalf("Now() = %d, want 0 for a fresh clock", got)
	}
	if got := director.Phase(); got != 1 {
		t.Fatalf("Phase() = %d, want the baseline phase 1", got)
	}
	if got := director.Intensity(); got != 1 {
		t.Fatalf("Intensity() = %d, want the baseline intensity 1", got)
	}
	if got := director.Headroom(); got != cfg.MaxIntensity-1 {
		t.Fatalf("Headroom() = %d, want %d", got, cfg.MaxIntensity-1)
	}
	phases := director.Phases()
	if len(phases) != 1 || phases[0].Index != 1 || phases[0].Intensity != 1 {
		t.Fatalf("Phases() = %+v, want the baseline phase only", phases)
	}
	if stored, ok := director.PhaseAt(1); !ok || stored.Intensity != 1 {
		t.Fatalf("PhaseAt(1) = %+v/%v, want the baseline phase", stored, ok)
	}
	if _, ok := director.PhaseAt(2); ok {
		t.Fatal("PhaseAt(2) reported a phase that was never committed")
	}
	window := director.Window()
	if window.Kills != 0 || window.Hurts != 0 || window.Samples != 0 || window.Since != 0 || window.Until != 0 {
		t.Fatalf("Window() = %+v, want an empty window", window)
	}
	if got := director.Samples(); len(got) != 0 {
		t.Fatalf("Samples() = %+v, want no sample", got)
	}
	if _, ok := director.Oldest(); ok {
		t.Fatal("Oldest reported a sample in an empty window")
	}
	stats := director.Stats()
	if stats.Phases != 1 || stats.Samples != 0 || stats.Adjusts != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want a fresh director at generation 1", stats)
	}
	if err := director.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the fresh director to agree with itself", err)
	}
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow(1000): %v", err)
	}
	if err := director.SetNow(999); !errors.Is(err, impl.ErrClockOrder) {
		t.Fatalf("SetNow(999) = %v, want ErrClockOrder", err)
	}
	if got := director.Now(); got != 1000 {
		t.Fatalf("Now() after the rejected clock = %d, want 1000", got)
	}
	sample := recordSample(t, director, impl.SampleKill, 1010)
	if sample.Kind != impl.SampleKill || sample.At != 1010 || sample.Sequence != 1 || sample.Revision != 1 {
		t.Fatalf("Record = %+v, want the first kill at tick 1010 on revision 1", sample)
	}
	window = director.Window()
	if window.Kills != 1 || window.Hurts != 0 || window.Samples != 1 || window.Since != 1010 || window.Until != 1010 {
		t.Fatalf("Window() = %+v, want one kill at tick 1010", window)
	}
	stats = director.Stats()
	if stats.Kills != 1 || stats.Samples != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one recorded kill", stats)
	}
}

func TestConfigureTightensDirectorBounds(t *testing.T) {
	cfg := testDirectorConfig()
	director := newDirector(t, cfg)
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	recordSample(t, director, impl.SampleKill, 1010)
	tight := impl.DirectorConfig{WindowSize: 2, MaxIntensity: 4, MaxPhase: 2, EvictBudget: 1, KeepTicks: 50}
	if err := director.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := director.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := director.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := director.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want the configuration to leave revision 1", got)
	}
	if _, err := director.AdvancePhase(2, 5); !errors.Is(err, impl.ErrIntensityLimit) {
		t.Fatalf("AdvancePhase above the ceiling = %v, want ErrIntensityLimit", err)
	}
	view := advancePhase(t, director, 2, 4)
	if view.Index != 2 || view.Intensity != 4 || view.Revision != 2 {
		t.Fatalf("AdvancePhase = %+v, want phase 2 at intensity 4 on revision 2", view)
	}
	if got := director.Headroom(); got != 0 {
		t.Fatalf("Headroom() = %d, want 0 at the ceiling", got)
	}
	if _, err := director.AdvancePhase(3, 4); !errors.Is(err, impl.ErrPhaseLimit) {
		t.Fatalf("AdvancePhase beyond the phase bound = %v, want ErrPhaseLimit", err)
	}
	if got := director.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testDirectorConfig()
	director := newDirector(t, cfg)
	cases := []struct {
		name string
		cfg  impl.DirectorConfig
	}{
		{"zero window", impl.DirectorConfig{WindowSize: 0, MaxIntensity: 10, MaxPhase: 3, EvictBudget: 2, KeepTicks: 100}},
		{"zero ceiling", impl.DirectorConfig{WindowSize: 4, MaxIntensity: 0, MaxPhase: 3, EvictBudget: 2, KeepTicks: 100}},
		{"zero phase bound", impl.DirectorConfig{WindowSize: 4, MaxIntensity: 10, MaxPhase: 0, EvictBudget: 2, KeepTicks: 100}},
		{"zero eviction budget", impl.DirectorConfig{WindowSize: 4, MaxIntensity: 10, MaxPhase: 3, EvictBudget: 0, KeepTicks: 100}},
		{"negative keep window", impl.DirectorConfig{WindowSize: 4, MaxIntensity: 10, MaxPhase: 3, EvictBudget: 2, KeepTicks: -5}},
	}
	for _, testCase := range cases {
		if err := director.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := director.Config(); got != cfg {
		t.Fatalf("Config() after the rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := director.Generation(); got != 1 {
		t.Fatalf("Generation() after the rejected configurations = %d, want 1", got)
	}
	if got := director.Revision(); got != 0 {
		t.Fatalf("Revision() after the rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.MaxPhase = 5
	if err := director.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := director.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := director.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestRecordWindowAndAdjust(t *testing.T) {
	director := newDirector(t, testDirectorConfig())
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	first := recordSample(t, director, impl.SampleKill, 1010)
	recordSample(t, director, impl.SampleKill, 1020)
	third := recordSample(t, director, impl.SampleHurt, 1030)
	if first.Sequence != 1 || third.Sequence != 3 || third.Revision != 3 {
		t.Fatalf("samples = %+v/%+v, want sequences 1 and 3 at revision 3", first, third)
	}
	window := director.Window()
	if window.Kills != 2 || window.Hurts != 1 || window.Samples != 3 || window.Since != 1010 || window.Until != 1030 {
		t.Fatalf("Window() = %+v, want two kills and one hurt between 1010 and 1030", window)
	}
	samples := director.Samples()
	if len(samples) != 3 || samples[0].Kind != impl.SampleKill || samples[2].Kind != impl.SampleHurt {
		t.Fatalf("Samples() = %+v, want the three samples in arrival order", samples)
	}
	if oldest, ok := director.Oldest(); !ok || oldest.At != 1010 || oldest.Sequence != 1 {
		t.Fatalf("Oldest() = %+v/%v, want the first sample", oldest, ok)
	}
	report, err := director.Adjust()
	if err != nil {
		t.Fatalf("Adjust: %v", err)
	}
	if report.Phase != 1 || report.Intensity != 2 || report.Previous != 1 || report.Kills != 2 || report.Hurts != 1 || report.Revision != 4 {
		t.Fatalf("Adjust = %+v, want intensity 2 at revision 4", report)
	}
	if got := director.Intensity(); got != 2 {
		t.Fatalf("Intensity() = %d, want 2 after the adjustment", got)
	}
	if got := director.Headroom(); got != 8 {
		t.Fatalf("Headroom() = %d, want 8", got)
	}
	stats := director.Stats()
	if stats.Adjusts != 1 || stats.Kills != 2 || stats.Hurts != 1 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one adjustment over three samples", stats)
	}
	if err := director.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the phase to agree with the intensity", err)
	}
}

func TestAdvancePhaseSequence(t *testing.T) {
	director := newDirector(t, testDirectorConfig())
	second := advancePhase(t, director, 2, 7)
	if second.Index != 2 || second.Intensity != 7 || second.Revision != 1 {
		t.Fatalf("AdvancePhase(2, 7) = %+v, want phase 2 at intensity 7 on revision 1", second)
	}
	if got := director.Phase(); got != 2 {
		t.Fatalf("Phase() = %d, want 2", got)
	}
	if got := director.Intensity(); got != 7 {
		t.Fatalf("Intensity() = %d, want 7", got)
	}
	third := advancePhase(t, director, 3, 9)
	if third.Index != 3 || third.Intensity != 9 || third.Revision != 2 {
		t.Fatalf("AdvancePhase(3, 9) = %+v, want phase 3 at intensity 9 on revision 2", third)
	}
	phases := director.Phases()
	if len(phases) != 3 || phases[0].Index != 1 || phases[1].Index != 2 || phases[2].Index != 3 {
		t.Fatalf("Phases() = %+v, want three continuous phases", phases)
	}
	if stored, ok := director.PhaseAt(2); !ok || stored.Intensity != 7 || stored.Revision != 1 {
		t.Fatalf("PhaseAt(2) = %+v/%v, want the second phase", stored, ok)
	}
	if _, ok := director.PhaseAt(4); ok {
		t.Fatal("PhaseAt(4) reported a phase that was never committed")
	}
	if _, err := director.AdvancePhase(4, 9); !errors.Is(err, impl.ErrPhaseLimit) {
		t.Fatalf("AdvancePhase beyond the phase bound = %v, want ErrPhaseLimit", err)
	}
	if _, err := director.AdvancePhase(3, 5); !errors.Is(err, impl.ErrPhaseStale) {
		t.Fatalf("AdvancePhase onto the current phase = %v, want ErrPhaseStale", err)
	}
	if _, err := director.AdvancePhase(5, 9); !errors.Is(err, impl.ErrPhaseOrder) {
		t.Fatalf("AdvancePhase past the next phase = %v, want ErrPhaseOrder", err)
	}
	stats := director.Stats()
	if stats.Advances != 2 || stats.Rejected != 3 || stats.Phases != 3 {
		t.Fatalf("Stats() = %+v, want two advances and three rejections", stats)
	}
}

func TestWindowSlidesAndCounts(t *testing.T) {
	cfg := testDirectorConfig()
	cfg.WindowSize = 4
	director := newDirector(t, cfg)
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	recordSample(t, director, impl.SampleKill, 1010)
	recordSample(t, director, impl.SampleKill, 1020)
	recordSample(t, director, impl.SampleHurt, 1030)
	recordSample(t, director, impl.SampleHurt, 1040)
	recordSample(t, director, impl.SampleKill, 1050)
	window := director.Window()
	if window.Samples != 4 || window.Kills != 2 || window.Hurts != 2 || window.Since != 1020 || window.Until != 1050 {
		t.Fatalf("Window() = %+v, want the last four samples between 1020 and 1050", window)
	}
	samples := director.Samples()
	if len(samples) != 4 || samples[0].At != 1020 || samples[3].At != 1050 {
		t.Fatalf("Samples() = %+v, want the last four samples only", samples)
	}
	if oldest, ok := director.Oldest(); !ok || oldest.At != 1020 {
		t.Fatalf("Oldest() = %+v/%v, want the sample at 1020", oldest, ok)
	}
	stats := director.Stats()
	if stats.Kills != 3 || stats.Hurts != 2 || stats.Samples != 4 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want five recorded samples with four kept", stats)
	}
}

func TestAdjustClampsToIntensityCap(t *testing.T) {
	director := newDirector(t, testDirectorConfig())
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	recordSample(t, director, impl.SampleKill, 1010)
	recordSample(t, director, impl.SampleKill, 1020)
	recordSample(t, director, impl.SampleKill, 1030)
	first, err := director.Adjust()
	if err != nil {
		t.Fatalf("Adjust: %v", err)
	}
	if first.Intensity != 4 || first.Previous != 1 || first.Revision != 4 {
		t.Fatalf("Adjust = %+v, want intensity 4 at revision 4", first)
	}
	for tick := int64(1040); tick <= 1090; tick += 10 {
		recordSample(t, director, impl.SampleKill, tick)
	}
	second, err := director.Adjust()
	if err != nil {
		t.Fatalf("Adjust: %v", err)
	}
	if second.Intensity != 8 || second.Previous != 4 || second.Kills != 4 {
		t.Fatalf("Adjust = %+v, want intensity 8 from four kills in the window", second)
	}
	third, err := director.Adjust()
	if err != nil {
		t.Fatalf("Adjust: %v", err)
	}
	if third.Intensity != 10 || third.Previous != 8 {
		t.Fatalf("Adjust = %+v, want the ceiling of 10", third)
	}
	if got := director.Headroom(); got != 0 {
		t.Fatalf("Headroom() = %d, want 0 at the ceiling", got)
	}
	if got := director.Stats().Adjusts; got != 3 {
		t.Fatalf("Stats().Adjusts = %d, want 3", got)
	}
}

func TestRecordRejectsInvalidInput(t *testing.T) {
	director := newDirector(t, testDirectorConfig())
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	if _, err := director.Record("", 1010); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Record with an empty kind = %v, want ErrInvalidArgument", err)
	}
	if _, err := director.Record("block", 1010); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Record with an unknown kind = %v, want ErrInvalidArgument", err)
	}
	if _, err := director.Record(impl.SampleKill, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Record at tick zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := director.Record(impl.SampleKill, -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Record at a negative tick = %v, want ErrInvalidArgument", err)
	}
	recordSample(t, director, impl.SampleKill, 1010)
	recordSample(t, director, impl.SampleHurt, 1020)
	if err := director.SetNow(900); !errors.Is(err, impl.ErrClockOrder) {
		t.Fatalf("SetNow backwards = %v, want ErrClockOrder", err)
	}
	stats := director.Stats()
	if stats.Rejected != 5 || stats.Kills != 1 || stats.Hurts != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want five rejections and two samples", stats)
	}
}

func TestAdvanceRejectsInvalidInput(t *testing.T) {
	director := newDirector(t, testDirectorConfig())
	if _, err := director.AdvancePhase(0, 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvancePhase at phase zero = %v, want ErrInvalidArgument", err)
	}
	if got := director.Phase(); got != 1 {
		t.Fatalf("Phase() = %d, want the baseline phase kept", got)
	}
	if _, err := director.AdvancePhase(4, 5); !errors.Is(err, impl.ErrPhaseOrder) {
		t.Fatalf("AdvancePhase past the next phase = %v, want ErrPhaseOrder", err)
	}
	if got := director.Phase(); got != 1 {
		t.Fatalf("Phase() = %d, want the baseline phase kept after a skipped phase", got)
	}
	if _, err := director.AdvancePhase(2, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvancePhase at intensity zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := director.AdvancePhase(2, 11); !errors.Is(err, impl.ErrIntensityLimit) {
		t.Fatalf("AdvancePhase above the ceiling = %v, want ErrIntensityLimit", err)
	}
	advancePhase(t, director, 2, 5)
	if got := director.Phase(); got != 2 {
		t.Fatalf("Phase() = %d, want 2 after the accepted advance", got)
	}
	if got := director.Intensity(); got != 5 {
		t.Fatalf("Intensity() = %d, want 5 after the accepted advance", got)
	}
	if got := director.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestPhaseAndWindowBoundaries(t *testing.T) {
	director := newDirector(t, testDirectorConfig())
	if _, ok := director.PhaseAt(0); ok {
		t.Fatal("PhaseAt(0) reported a phase")
	}
	if _, ok := director.PhaseAt(2); ok {
		t.Fatal("PhaseAt(2) reported a phase that was never committed")
	}
	if got := director.Phases(); len(got) != 1 {
		t.Fatalf("Phases() = %+v, want the baseline phase only", got)
	}
	if _, err := director.Adjust(); !errors.Is(err, impl.ErrWindowShort) {
		t.Fatalf("Adjust on an empty window = %v, want ErrWindowShort", err)
	}
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	recordSample(t, director, impl.SampleHurt, 1010)
	if _, err := director.Adjust(); !errors.Is(err, impl.ErrWindowShort) {
		t.Fatalf("Adjust on a single sample = %v, want ErrWindowShort", err)
	}
	if got := director.Intensity(); got != 1 {
		t.Fatalf("Intensity() = %d, want the baseline intensity kept", got)
	}
	stats := director.Stats()
	if stats.Rejected != 2 || stats.Samples != 1 || stats.Hurts != 1 {
		t.Fatalf("Stats() = %+v, want two rejections and one sample", stats)
	}
}

func TestIntensityBudgetEnforced(t *testing.T) {
	cfg := testDirectorConfig()
	cfg.MaxIntensity = 3
	cfg.MaxPhase = 4
	director := newDirector(t, cfg)
	view := advancePhase(t, director, 2, 3)
	if view.Intensity != 3 || view.Index != 2 {
		t.Fatalf("AdvancePhase = %+v, want phase 2 at intensity 3", view)
	}
	if got := director.Headroom(); got != 0 {
		t.Fatalf("Headroom() = %d, want 0 at the ceiling", got)
	}
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	recordSample(t, director, impl.SampleKill, 1010)
	recordSample(t, director, impl.SampleKill, 1020)
	report, err := director.Adjust()
	if err != nil {
		t.Fatalf("Adjust: %v", err)
	}
	if report.Intensity != 3 || report.Previous != 3 || report.Phase != 2 {
		t.Fatalf("Adjust = %+v, want the intensity held at the ceiling", report)
	}
	if _, err := director.AdvancePhase(3, 4); !errors.Is(err, impl.ErrIntensityLimit) {
		t.Fatalf("AdvancePhase above the ceiling = %v, want ErrIntensityLimit", err)
	}
	if got := director.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestEvictStaysWithinBudget(t *testing.T) {
	cfg := testDirectorConfig()
	cfg.WindowSize = 6
	cfg.EvictBudget = 2
	cfg.KeepTicks = 100
	director := newDirector(t, cfg)
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	for _, tick := range []int64{1010, 1020, 1030, 1040} {
		recordSample(t, director, impl.SampleKill, tick)
	}
	if err := director.SetNow(1100); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	early, err := director.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if early.Examined != 0 || early.Evicted != 0 || early.BudgetLeft != cfg.EvictBudget || early.Generation != 1 || early.Revision != 4 {
		t.Fatalf("Evict before the keep window = %+v, want no change at generation 1", early)
	}
	if err := director.SetNow(1200); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	first, err := director.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if first.Examined != 2 || first.Evicted != 2 || first.BudgetLeft != 0 || first.Generation != 2 || first.Revision != 5 {
		t.Fatalf("first Evict = %+v, want two samples dropped at generation 2", first)
	}
	second, err := director.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if second.Examined != 2 || second.Evicted != 2 || second.BudgetLeft != 0 || second.Generation != 3 || second.Revision != 6 {
		t.Fatalf("second Evict = %+v, want the last two samples dropped at generation 3", second)
	}
	third, err := director.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if third.Examined != 0 || third.Evicted != 0 || third.BudgetLeft != cfg.EvictBudget || third.Generation != 3 || third.Revision != 6 {
		t.Fatalf("empty Evict = %+v, want no change at generation 3", third)
	}
	window := director.Window()
	if window.Samples != 0 || window.Kills != 0 {
		t.Fatalf("Window() = %+v, want an empty window after the evictions", window)
	}
	stats := director.Stats()
	if stats.Evicted != 4 || stats.Kills != 4 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want four evicted samples of four recorded", stats)
	}
}

func TestSnapshotRoundTripKeepsDirector(t *testing.T) {
	cfg := testDirectorConfig()
	director := newDirector(t, cfg)
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	recordSample(t, director, impl.SampleKill, 1010)
	recordSample(t, director, impl.SampleHurt, 1020)
	advancePhase(t, director, 2, 7)
	data, err := director.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewDifficultyDirector(impl.DirectorConfig{WindowSize: 1, MaxIntensity: 1, MaxPhase: 1, EvictBudget: 1, KeepTicks: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after the restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after the restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after the restore = %d, want 3", got)
	}
	if got := fresh.Now(); got != 1000 {
		t.Fatalf("Now() after the restore = %d, want 1000", got)
	}
	if got := fresh.Phase(); got != 2 {
		t.Fatalf("Phase() after the restore = %d, want 2", got)
	}
	if got := fresh.Intensity(); got != 7 {
		t.Fatalf("Intensity() after the restore = %d, want 7", got)
	}
	if got := fresh.Headroom(); got != 3 {
		t.Fatalf("Headroom() after the restore = %d, want 3", got)
	}
	phases := fresh.Phases()
	if len(phases) != 2 || phases[0].Index != 1 || phases[1].Index != 2 || phases[1].Intensity != 7 {
		t.Fatalf("Phases() after the restore = %+v, want the baseline and the second phase", phases)
	}
	window := fresh.Window()
	if window.Kills != 1 || window.Hurts != 1 || window.Samples != 2 || window.Since != 1010 || window.Until != 1020 {
		t.Fatalf("Window() after the restore = %+v, want one kill and one hurt", window)
	}
	next := advancePhase(t, fresh, 3, 9)
	if next.Revision != 4 || next.Index != 3 {
		t.Fatalf("AdvancePhase after the restore = %+v, want phase 3 at revision 4", next)
	}
	recordSample(t, fresh, impl.SampleKill, 1030)
	report, err := fresh.Adjust()
	if err != nil {
		t.Fatalf("Adjust after the restore: %v", err)
	}
	if report.Intensity != 10 || report.Previous != 9 || report.Phase != 3 {
		t.Fatalf("Adjust after the restore = %+v, want the ceiling of 10", report)
	}
	stats := fresh.Stats()
	if stats.Advances != 2 || stats.Adjusts != 1 || stats.Kills != 2 || stats.Hurts != 1 {
		t.Fatalf("Stats() after the restore = %+v, want two advances and one adjustment", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	director := newDirector(t, testDirectorConfig())
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	recordSample(t, director, impl.SampleKill, 1010)
	advancePhase(t, director, 2, 7)
	good, err := director.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		{},
		[]byte("not-a-difficulty-director-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := director.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if got := director.Phase(); got != 2 {
			t.Fatalf("Phase() after the rejected payload %d = %d, want 2", index, got)
		}
		if got := director.Intensity(); got != 7 {
			t.Fatalf("Intensity() after the rejected payload %d = %d, want 7", index, got)
		}
		if got := director.Window().Samples; got != 1 {
			t.Fatalf("Window() after the rejected payload %d holds %d samples, want 1", index, got)
		}
		if got := director.Revision(); got != 2 {
			t.Fatalf("Revision() after the rejected payload %d = %d, want 2", index, got)
		}
	}
	recordSample(t, director, impl.SampleHurt, 1020)
	if got := director.Revision(); got != 3 {
		t.Fatalf("Revision() after the rejected payloads = %d, want 3", got)
	}
	if got := director.Stats().Hurts; got != 1 {
		t.Fatalf("Stats().Hurts = %d, want the sample recorded after the rejected payloads", got)
	}
	if got := director.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want the rejected payloads not to count as operations", got)
	}
}

func TestParallelRecordDistinctSamples(t *testing.T) {
	cfg := testDirectorConfig()
	cfg.WindowSize = 8
	director := newDirector(t, cfg)
	if err := director.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			at := int64(1010 + position*10)
			if _, err := director.Record(impl.SampleKill, at); err != nil {
				failures <- fmt.Errorf("Record(kill, %d): %w", at, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel sample: %v", err)
	}
	window := director.Window()
	if window.Samples != 6 || window.Kills != 6 || window.Hurts != 0 {
		t.Fatalf("Window() = %+v, want six recorded kills", window)
	}
	stats := director.Stats()
	if stats.Kills != 6 || stats.Samples != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent samples", stats)
	}
	if err := director.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the window counters to agree with the samples", err)
	}
}
