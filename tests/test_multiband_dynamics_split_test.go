package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch67-go-game-av-02"
)

func baseDynamicsConfig() impl.DynamicsConfig {
	return impl.DynamicsConfig{
		SampleRate:  48000,
		Edges:       []float64{500},
		ThresholdDB: -20,
		Ratio:       4,
		KneeDB:      6,
		MaxGainDB:   24,
		BlockSize:   64,
		MaxBands:    4,
		MaxTaps:     8,
	}
}

func newSplit() *impl.MultibandDynamicsSplit {
	return impl.NewMultibandDynamicsSplit(baseDynamicsConfig())
}

func dbToAmp(db float64) float64 {
	return math.Pow(10, db/20)
}

func dcBlock(amp float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = amp
	}
	return out
}

func mustProcess(t *testing.T, m *impl.MultibandDynamicsSplit, left, right []float64) ([]float64, []float64, impl.BlockReport) {
	t.Helper()
	outL, outR, report, err := m.ProcessBlock(left, right)
	if err != nil {
		t.Fatalf("ProcessBlock failed: %v", err)
	}
	if len(outL) != len(left) || len(outR) != len(right) {
		t.Fatalf("output lengths = %d/%d, want %d/%d", len(outL), len(outR), len(left), len(right))
	}
	return outL, outR, report
}

func settleDC(t *testing.T, m *impl.MultibandDynamicsSplit, amp float64, blocks int) {
	t.Helper()
	for i := 0; i < blocks; i++ {
		mustProcess(t, m, dcBlock(amp, 64), dcBlock(amp, 64))
	}
}

func TestPlanBandsValidatesEdgesAndTaps(t *testing.T) {
	m := newSplit()
	bands := m.Bands()
	if len(bands) != 2 {
		t.Fatalf("bands = %+v, want two bands from the configured edge", bands)
	}
	if bands[0].Index != 0 || bands[1].Index != 1 || bands[0].UpperHz != 500 || bands[1].LowerHz != 500 || bands[1].UpperHz != 24000 {
		t.Fatalf("band plan = %+v, want 0..500 and 500..24000", bands)
	}
	if bands[0].Taps != 2 || bands[1].Taps != 2 {
		t.Fatalf("taps = %d/%d, want two per band", bands[0].Taps, bands[1].Taps)
	}
	if err := m.PlanBands([]float64{600, 300}); !errors.Is(err, impl.ErrBadPlan) {
		t.Fatalf("decreasing edges error = %v, want ErrBadPlan", err)
	}
	if err := m.PlanBands([]float64{300, 400, 500, 600, 700}); !errors.Is(err, impl.ErrBadPlan) {
		t.Fatalf("too many edges error = %v, want ErrBadPlan", err)
	}
}

func TestPlanBandsEnforcesTapBudget(t *testing.T) {
	cfg := baseDynamicsConfig()
	cfg.MaxTaps = 1
	m := impl.NewMultibandDynamicsSplit(cfg)
	if err := m.PlanBands([]float64{500}); !errors.Is(err, impl.ErrTapBudget) {
		t.Fatalf("tap budget error = %v, want ErrTapBudget", err)
	}
	version := m.Stats().PlanVersion
	if _, _, _, err := m.ProcessBlock(dcBlock(0.1, 64), dcBlock(0.1, 64)); !errors.Is(err, impl.ErrBadPlan) {
		t.Fatalf("process without plan error = %v (version %d), want ErrBadPlan", err, version)
	}
}

func TestProcessBlockValidatesLengths(t *testing.T) {
	m := newSplit()
	if _, _, _, err := m.ProcessBlock(dcBlock(0.1, 32), dcBlock(0.1, 64)); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("mismatched lengths error = %v, want ErrInvalidRequest", err)
	}
	if _, _, _, err := m.ProcessBlock(nil, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty block error = %v, want ErrInvalidRequest", err)
	}
	if _, _, _, err := m.ProcessBlock(dcBlock(0.1, 65), dcBlock(0.1, 65)); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("oversized block error = %v, want ErrInvalidRequest", err)
	}
}

func TestQuietBlockKeepsUnityGainAndFlatSum(t *testing.T) {
	cfg := baseDynamicsConfig()
	cfg.ThresholdDB = -30
	m := impl.NewMultibandDynamicsSplit(cfg)
	amp := dbToAmp(-40)
	outL, outR, report := mustProcess(t, m, dcBlock(amp, 64), dcBlock(amp, 64))
	if len(report.GainsDB) != 2 {
		t.Fatalf("report gains = %+v, want one value per band", report.GainsDB)
	}
	for i, gain := range report.GainsDB {
		if gain != 0 {
			t.Fatalf("band %d gain = %v dB, want unity below the threshold", i, gain)
		}
	}
	for i := range outL {
		if math.Abs(outL[i]-amp) > 1e-9 || math.Abs(outR[i]-amp) > 1e-9 {
			t.Fatalf("sample %d = %v/%v, want the input level %v reconstructed", i, outL[i], outR[i], amp)
		}
	}
}

func TestLoudBlockIsAttenuated(t *testing.T) {
	m := newSplit()
	settleDC(t, m, 0.5, 6)
	outL, _, report := mustProcess(t, m, dcBlock(0.5, 64), dcBlock(0.5, 64))
	if report.GainsDB[0] >= -1 {
		t.Fatalf("low band gain = %v dB, want clear attenuation above the threshold", report.GainsDB[0])
	}
	if math.Abs(outL[63]) >= 0.3 {
		t.Fatalf("last output sample = %v, want below the input level after compression", outL[63])
	}
}

func TestHigherLevelGainsMoreReduction(t *testing.T) {
	quiet := newSplit()
	loud := newSplit()
	settleDC(t, quiet, 0.3, 6)
	settleDC(t, loud, 0.7, 6)
	quietGain := quiet.BandGainsDB()[0]
	loudGain := loud.BandGainsDB()[0]
	if !(loudGain < quietGain-2) {
		t.Fatalf("gains quiet/loud = %v/%v, want more reduction for the louder block", quietGain, loudGain)
	}
}

func TestSoftKneeIsQuadraticInsideTheKnee(t *testing.T) {
	cfg := baseDynamicsConfig()
	cfg.ThresholdDB = -18
	cfg.KneeDB = 8
	cfg.Ratio = 4
	cases := []struct {
		level  float64
		expect float64
		name   string
	}{
		{-22, 0, "lower knee edge"},
		{-18, -0.75, "knee centre"},
		{-14, -3, "upper knee edge"},
	}
	for _, tc := range cases {
		m := impl.NewMultibandDynamicsSplit(cfg)
		settleDC(t, m, dbToAmp(tc.level), 8)
		if gain := m.BandGainsDB()[0]; math.Abs(gain-tc.expect) > 0.3 {
			t.Fatalf("%s gain = %v dB, want %v dB", tc.name, gain, tc.expect)
		}
	}
}

func TestGainIsConstantInsideABlock(t *testing.T) {
	cfg := baseDynamicsConfig()
	cfg.ThresholdDB = -30
	m := impl.NewMultibandDynamicsSplit(cfg)
	settleDC(t, m, 0.3, 6)
	outL, _, report := mustProcess(t, m, dcBlock(0.3, 64), dcBlock(0.3, 64))
	if math.Abs(report.GainsDB[0]-m.BandGainsDB()[0]) > 1e-12 {
		t.Fatalf("report gain %v differs from current gain %v", report.GainsDB[0], m.BandGainsDB()[0])
	}
	for i := 1; i < len(outL); i++ {
		if math.Abs(outL[i]-outL[0]) > 1e-9 {
			t.Fatalf("sample %d = %v differs from first sample %v inside one block", i, outL[i], outL[0])
		}
	}
	if !(outL[0] < 0.3) {
		t.Fatalf("output level = %v, want compressed below the input", outL[0])
	}
}

func TestLinkedDetectionAttenuatesBothChannels(t *testing.T) {
	m := newSplit()
	for i := 0; i < 6; i++ {
		mustProcess(t, m, dcBlock(0.5, 64), dcBlock(0.25, 64))
	}
	outL, outR, report := mustProcess(t, m, dcBlock(0.5, 64), dcBlock(0.25, 64))
	if report.GainsDB[0] >= -1 {
		t.Fatalf("linked low band gain = %v dB, want attenuation from the louder channel", report.GainsDB[0])
	}
	if outR[63] >= 0.1 {
		t.Fatalf("right output = %v, want the quieter channel attenuated with the linked gain", outR[63])
	}
	if !(outL[63] < outR[63]) {
		t.Fatalf("outputs left/right = %v/%v, want the louder input still louder", outL[63], outR[63])
	}
}

func TestAttenuationLimitHoldsPreviousGain(t *testing.T) {
	cfg := baseDynamicsConfig()
	cfg.ThresholdDB = -30
	cfg.MaxGainDB = 6
	m := impl.NewMultibandDynamicsSplit(cfg)
	for i := 0; i < 3; i++ {
		_, _, report := mustProcess(t, m, dcBlock(1, 64), dcBlock(1, 64))
		if !report.Limited {
			t.Fatalf("block %d was not marked limited", i)
		}
		if gain := report.GainsDB[0]; gain != 0 {
			t.Fatalf("block %d gain = %v dB, want the previous gain held instead of deepening", i, gain)
		}
	}
	if stats := m.Stats(); stats.LimitHits < 3 {
		t.Fatalf("limit hits = %d, want at least three", stats.LimitHits)
	}
}

func TestNonFiniteInputBypassesBandsSafely(t *testing.T) {
	m := newSplit()
	left := dcBlock(0.1, 64)
	right := dcBlock(0.1, 64)
	left[17] = math.NaN()
	right[33] = math.Inf(1)
	outL, outR, report := mustProcess(t, m, left, right)
	bypassed := false
	for _, flag := range report.Bypassed {
		bypassed = bypassed || flag
	}
	if !bypassed {
		t.Fatalf("report = %+v, want at least one bypassed band", report)
	}
	for i := range outL {
		if math.IsNaN(outL[i]) || math.IsInf(outL[i], 0) || math.IsNaN(outR[i]) || math.IsInf(outR[i], 0) {
			t.Fatalf("sample %d = %v/%v, want finite output", i, outL[i], outR[i])
		}
	}
	if stats := m.Stats(); stats.BypassCount < 1 {
		t.Fatalf("bypass count = %d, want at least one", stats.BypassCount)
	}
}

func TestReplayIsDeterministic(t *testing.T) {
	first := newSplit()
	second := newSplit()
	for i := 0; i < 5; i++ {
		amp := 0.2 + 0.1*float64(i)
		left := dcBlock(amp, 64)
		right := dcBlock(amp*0.5, 64)
		outL1, outR1, report1 := mustProcess(t, first, left, right)
		outL2, outR2, report2 := mustProcess(t, second, left, right)
		for j := range outL1 {
			if outL1[j] != outL2[j] || outR1[j] != outR2[j] {
				t.Fatalf("block %d sample %d diverged: %v/%v vs %v/%v", i, j, outL1[j], outR1[j], outL2[j], outR2[j])
			}
		}
		for j := range report1.GainsDB {
			if report1.GainsDB[j] != report2.GainsDB[j] {
				t.Fatalf("block %d gain %d diverged: %v vs %v", i, j, report1.GainsDB[j], report2.GainsDB[j])
			}
		}
	}
}

func TestSnapshotRestoreContinuesFromNextBlock(t *testing.T) {
	m := newSplit()
	for i := 0; i < 4; i++ {
		mustProcess(t, m, dcBlock(0.4, 64), dcBlock(0.2, 64))
	}
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newSplit()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	for i := 0; i < 3; i++ {
		outL1, outR1, report1 := mustProcess(t, m, dcBlock(0.5, 64), dcBlock(0.25, 64))
		outL2, outR2, report2 := mustProcess(t, restored, dcBlock(0.5, 64), dcBlock(0.25, 64))
		for j := range outL1 {
			if math.Abs(outL1[j]-outL2[j]) > 1e-12 || math.Abs(outR1[j]-outR2[j]) > 1e-12 {
				t.Fatalf("block %d sample %d diverged after restore", i, j)
			}
		}
		if len(report1.GainsDB) != len(report2.GainsDB) || len(report2.Bypassed) != len(report2.GainsDB) {
			t.Fatalf("restored report shape = %+v, want the planned band count", report2)
		}
		for j := range report1.GainsDB {
			if math.Abs(report1.GainsDB[j]-report2.GainsDB[j]) > 1e-12 {
				t.Fatalf("block %d gain %d diverged after restore", i, j)
			}
		}
	}
	if m.Block() != restored.Block() {
		t.Fatalf("blocks = %d/%d, want equal", m.Block(), restored.Block())
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	m := newSplit()
	settleDC(t, m, 0.4, 3)
	reference, _, _ := mustProcess(t, m, dcBlock(0.4, 64), dcBlock(0.4, 64))
	before := m.Stats()
	if err := m.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := m.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("junk restore error = %v, want ErrBadSnapshot", err)
	}
	if m.Stats() != before {
		t.Fatalf("stats changed after a rejected snapshot")
	}
	got, _, _ := mustProcess(t, m, dcBlock(0.4, 64), dcBlock(0.4, 64))
	for i := range reference {
		if got[i] != reference[i] {
			t.Fatalf("sample %d = %v, want %v and an unchanged filter state", i, got[i], reference[i])
		}
	}
}

func TestStatsResetAndCurveValidation(t *testing.T) {
	m := newSplit()
	for i := 0; i < 3; i++ {
		mustProcess(t, m, dcBlock(0.1, 64), dcBlock(0.1, 64))
	}
	stats := m.Stats()
	if stats.Blocks != 3 || stats.Samples != 192 || m.Block() != 3 {
		t.Fatalf("stats = %+v block = %d, want three blocks and 192 samples", stats, m.Block())
	}
	if err := m.SetCurve(-20, 0.5, 6); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("invalid ratio error = %v, want ErrInvalidRequest", err)
	}
	if err := m.SetCurve(-12, 2, 4); err != nil {
		t.Fatalf("valid curve rejected: %v", err)
	}
	if err := m.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if m.Block() != 0 || m.Stats() != (impl.DynamicsStats{}) {
		t.Fatalf("state after reset = block %d stats %+v, want zero", m.Block(), m.Stats())
	}
	if gains := m.BandGainsDB(); len(gains) != 2 || gains[0] != 0 || gains[1] != 0 {
		t.Fatalf("gains after reset = %v, want two unity gains", gains)
	}
	mustProcess(t, m, dcBlock(0.1, 64), dcBlock(0.1, 64))
	if m.Block() != 1 {
		t.Fatalf("block after reset = %d, want 1", m.Block())
	}
}
