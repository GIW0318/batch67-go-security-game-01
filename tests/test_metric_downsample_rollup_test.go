package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-metric-downsample-rollup"
)

func testRollupConfig() impl.RollupConfig {
	return impl.RollupConfig{
		BaseGrain:     1,
		RollupGrain:   5,
		MaxSamples:    16,
		MaxBuckets:    16,
		MaxPending:    4,
		CompactBudget: 4,
	}
}

func newRollup(t *testing.T, cfg impl.RollupConfig) *impl.MetricRollup {
	t.Helper()
	rollup := impl.NewMetricRollup(cfg)
	if rollup == nil {
		t.Fatal("NewMetricRollup returned nil")
	}
	return rollup
}

func mustObserve(t *testing.T, rollup *impl.MetricRollup, at, value int) impl.ObserveReceipt {
	t.Helper()
	receipt, err := rollup.Observe(at, value)
	if err != nil {
		t.Fatalf("Observe(%d, %d): %v", at, value, err)
	}
	return receipt
}

func mustCompact(t *testing.T, rollup *impl.MetricRollup) impl.MergeReport {
	t.Helper()
	report, err := rollup.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	return report
}

func mustBeginObserve(t *testing.T, rollup *impl.MetricRollup, at, value int) impl.ObserveToken {
	t.Helper()
	token, err := rollup.BeginObserve(at, value)
	if err != nil {
		t.Fatalf("BeginObserve(%d, %d): %v", at, value, err)
	}
	return token
}

func TestNewRollupStartsEmpty(t *testing.T) {
	cfg := testRollupConfig()
	rollup := newRollup(t, cfg)
	if got := rollup.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := rollup.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh rollup", got)
	}
	if got := rollup.Epoch(); got != 0 {
		t.Fatalf("Epoch() = %d, want 0", got)
	}
	if got := rollup.SampleCount(); got != 0 {
		t.Fatalf("SampleCount() = %d, want 0", got)
	}
	if got := rollup.TotalSum(); got != 0 {
		t.Fatalf("TotalSum() = %d, want 0", got)
	}
	if got := rollup.BucketCount(); got != 0 {
		t.Fatalf("BucketCount() = %d, want 0", got)
	}
	if got := rollup.RawBucketCount(); got != 0 {
		t.Fatalf("RawBucketCount() = %d, want 0", got)
	}
	if got := rollup.MergedBucketCount(); got != 0 {
		t.Fatalf("MergedBucketCount() = %d, want 0", got)
	}
	if got := rollup.PendingObserves(); got != 0 {
		t.Fatalf("PendingObserves() = %d, want 0", got)
	}
	if _, ok := rollup.Latest(); ok {
		t.Fatal("Latest reported a sample that was never observed")
	}
	if _, ok := rollup.Bucket(540, 5); ok {
		t.Fatal("Bucket reported a bucket that was never observed")
	}
	if _, ok := rollup.Value(541); ok {
		t.Fatal("Value reported a sample that was never observed")
	}
	if got := rollup.Buckets(); len(got) != 0 {
		t.Fatalf("Buckets() = %+v, want none", got)
	}
	if got := rollup.BucketView(); len(got) != 0 {
		t.Fatalf("BucketView() = %+v, want none", got)
	}
	if got := rollup.RawBuckets(); len(got) != 0 {
		t.Fatalf("RawBuckets() = %+v, want none", got)
	}
	if got := rollup.MergedBuckets(); len(got) != 0 {
		t.Fatalf("MergedBuckets() = %+v, want none", got)
	}
	stats := rollup.Stats()
	if stats.Samples != 0 || stats.Buckets != 0 || stats.Sum != 0 || stats.Epoch != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty rollup at generation 1", stats)
	}
	audit := rollup.Audit()
	if !audit.Consistent || audit.Samples != 0 || audit.Buckets != 0 || audit.Sum != 0 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want a consistent empty rollup", audit)
	}
	receipt := mustObserve(t, rollup, 541, 3)
	if receipt.At != 541 || receipt.Start != 540 || receipt.Grain != 1 || receipt.Count != 1 || receipt.Sum != 3 {
		t.Fatalf("Observe(541, 3) = %+v, want the raw bucket 541 with count 1 and sum 3", receipt)
	}
	if got := rollup.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the first sample", got)
	}
	if got := rollup.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want 1 after the first sample", got)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testRollupConfig()
	rollup := newRollup(t, cfg)
	wider := cfg
	wider.MaxSamples = 32
	wider.MaxBuckets = 32
	wider.CompactBudget = 8
	if err := rollup.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := rollup.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := rollup.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one configuration", got)
	}
	grain := wider
	grain.RollupGrain = 10
	if err := rollup.Configure(grain); err != nil {
		t.Fatalf("Configure with a wider rollup grain: %v", err)
	}
	if got := rollup.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second configuration", got)
	}
	receipt := mustObserve(t, rollup, 545, 2)
	if receipt.Start != 540 || receipt.Grain != 1 {
		t.Fatalf("Observe(545, 2) = %+v, want a raw bucket at 545", receipt)
	}
	valued, ok := rollup.Value(545)
	if !ok || valued.Start != 545 || valued.Count != 1 || valued.Sum != 2 {
		t.Fatalf("Value(545) = %+v/%v, want the raw bucket", valued, ok)
	}
	back := grain
	back.RollupGrain = 5
	if err := rollup.Configure(back); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure changing a grain with live samples = %v, want ErrInvalidArgument", err)
	}
	if got := rollup.Config(); got != grain {
		t.Fatalf("Config() after the rejected grain change = %+v, want %+v", got, grain)
	}
	if got := rollup.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 only after the accepted sample", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRollupConfig()
	rollup := newRollup(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RollupConfig
	}{
		{"zero base grain", impl.RollupConfig{BaseGrain: 0, RollupGrain: 5, MaxSamples: 8, MaxBuckets: 8, MaxPending: 2, CompactBudget: 2}},
		{"zero rollup grain", impl.RollupConfig{BaseGrain: 1, RollupGrain: 0, MaxSamples: 8, MaxBuckets: 8, MaxPending: 2, CompactBudget: 2}},
		{"rollup below base", impl.RollupConfig{BaseGrain: 5, RollupGrain: 2, MaxSamples: 8, MaxBuckets: 8, MaxPending: 2, CompactBudget: 2}},
		{"grain not a multiple", impl.RollupConfig{BaseGrain: 2, RollupGrain: 5, MaxSamples: 8, MaxBuckets: 8, MaxPending: 2, CompactBudget: 2}},
		{"zero samples", impl.RollupConfig{BaseGrain: 1, RollupGrain: 5, MaxSamples: 0, MaxBuckets: 8, MaxPending: 2, CompactBudget: 2}},
		{"negative buckets", impl.RollupConfig{BaseGrain: 1, RollupGrain: 5, MaxSamples: 8, MaxBuckets: -1, MaxPending: 2, CompactBudget: 2}},
		{"zero pending", impl.RollupConfig{BaseGrain: 1, RollupGrain: 5, MaxSamples: 8, MaxBuckets: 8, MaxPending: 0, CompactBudget: 2}},
		{"zero budget", impl.RollupConfig{BaseGrain: 1, RollupGrain: 5, MaxSamples: 8, MaxBuckets: 8, MaxPending: 2, CompactBudget: 0}},
	}
	for _, testCase := range cases {
		if err := rollup.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := rollup.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := rollup.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	mustObserve(t, rollup, 541, 3)
	mustObserve(t, rollup, 542, 5)
	below := cfg
	below.MaxSamples = 1
	if err := rollup.Configure(below); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the sample population = %v, want ErrInvalidArgument", err)
	}
	tight := cfg
	tight.MaxPending = 1
	tight.CompactBudget = 1
	if err := rollup.Configure(tight); err != nil {
		t.Fatalf("Configure with smaller budgets: %v", err)
	}
	if got := rollup.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := rollup.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after two samples and one configuration", got)
	}
}

func TestObserveAndValue(t *testing.T) {
	rollup := newRollup(t, testRollupConfig())
	first := mustObserve(t, rollup, 541, 3)
	if first.Start != 540 || first.Grain != 1 || first.Count != 1 || first.Sum != 3 {
		t.Fatalf("Observe(541, 3) = %+v, want the raw bucket 541", first)
	}
	second := mustObserve(t, rollup, 542, 5)
	if second.Start != 542 || second.Count != 1 || second.Sum != 5 {
		t.Fatalf("Observe(542, 5) = %+v, want the raw bucket 542", second)
	}
	third := mustObserve(t, rollup, 543, 1)
	if third.Buckets != 3 {
		t.Fatalf("Observe(543, 1) = %+v, want three bucket records", third)
	}
	stored, ok := rollup.Value(541)
	if !ok || stored.Start != 541 || stored.Grain != 1 || stored.Count != 1 || stored.Sum != 3 || stored.Merged {
		t.Fatalf("Value(541) = %+v/%v, want the raw bucket", stored, ok)
	}
	stored, ok = rollup.Value(543)
	if !ok || stored.Sum != 1 {
		t.Fatalf("Value(543) = %+v/%v, want sum 1", stored, ok)
	}
	if _, ok := rollup.Value(540); ok {
		t.Fatal("Value(540) reported a bucket that was never observed")
	}
	if _, ok := rollup.Value(539); ok {
		t.Fatal("Value(539) reported a bucket that was never observed")
	}
	if got := rollup.SampleCount(); got != 3 {
		t.Fatalf("SampleCount() = %d, want 3", got)
	}
	if got := rollup.TotalSum(); got != 9 {
		t.Fatalf("TotalSum() = %d, want 9", got)
	}
	if got := rollup.BucketCount(); got != 3 {
		t.Fatalf("BucketCount() = %d, want 3", got)
	}
	if got := rollup.RawBucketCount(); got != 3 {
		t.Fatalf("RawBucketCount() = %d, want 3", got)
	}
	if got := rollup.MergedBucketCount(); got != 0 {
		t.Fatalf("MergedBucketCount() = %d, want 0", got)
	}
	if got, ok := rollup.Latest(); !ok || got != 543 {
		t.Fatalf("Latest() = %d/%v, want 543", got, ok)
	}
	buckets := rollup.Buckets()
	if len(buckets) != 3 || buckets[0].Start != 541 || buckets[1].Start != 542 || buckets[2].Start != 543 {
		t.Fatalf("Buckets() = %+v, want the three raw buckets in ascending order", buckets)
	}
	stats := rollup.Stats()
	if stats.Samples != 3 || stats.Sum != 9 || stats.Observes != 3 || stats.Epoch != 3 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want three samples at generation 4", stats)
	}
	audit := rollup.Audit()
	if !audit.Consistent || audit.Samples != 3 || audit.Raw != 3 || audit.Sum != 9 {
		t.Fatalf("Audit() = %+v, want three consistent raw buckets", audit)
	}
}

func TestCompactMergesWindow(t *testing.T) {
	rollup := newRollup(t, testRollupConfig())
	mustObserve(t, rollup, 541, 3)
	mustObserve(t, rollup, 542, 5)
	report := mustCompact(t, rollup)
	if report.Examined != 2 || report.Merged != 1 || report.RecordsBefore != 2 || report.RecordsAfter != 1 || report.BudgetLeft != 2 {
		t.Fatalf("Compact = %+v, want one window merged from two records", report)
	}
	if report.Epoch != 3 || report.Generation != 4 {
		t.Fatalf("Compact report = %+v, want epoch 3 at generation 4", report)
	}
	if got := rollup.MergedBucketCount(); got != 1 {
		t.Fatalf("MergedBucketCount() = %d, want 1", got)
	}
	if got := rollup.RawBucketCount(); got != 0 {
		t.Fatalf("RawBucketCount() = %d, want 0", got)
	}
	merged, ok := rollup.Bucket(540, 5)
	if !ok || !merged.Merged || merged.Count != 2 || merged.Sum != 8 {
		t.Fatalf("Bucket(540, 5) = %+v/%v, want count 2 and sum 8", merged, ok)
	}
	stored, ok := rollup.Value(541)
	if !ok || !stored.Merged || stored.Start != 540 || stored.Count != 2 || stored.Sum != 8 {
		t.Fatalf("Value(541) = %+v/%v, want the rolled-up window", stored, ok)
	}
	if _, ok := rollup.Value(539); ok {
		t.Fatal("Value(539) reported a bucket outside the data")
	}
	if _, err := rollup.Observe(543, 1); !errors.Is(err, impl.ErrBucketMerged) {
		t.Fatalf("Observe into a rolled-up window = %v, want ErrBucketMerged", err)
	}
	if _, err := rollup.Observe(540, 1); !errors.Is(err, impl.ErrBucketMerged) {
		t.Fatalf("Observe at the window start = %v, want ErrBucketMerged", err)
	}
	stats := rollup.Stats()
	if stats.Merged != 1 || stats.Raw != 0 || stats.Buckets != 1 || stats.Samples != 2 || stats.Sum != 8 || stats.Compactions != 1 {
		t.Fatalf("Stats() = %+v, want one merged bucket from two samples", stats)
	}
	empty := mustCompact(t, rollup)
	if empty.Examined != 0 || empty.Merged != 0 || empty.RecordsBefore != 1 || empty.RecordsAfter != 1 || empty.BudgetLeft != 4 {
		t.Fatalf("second Compact = %+v, want no further merging", empty)
	}
	if empty.Epoch != 4 || empty.Generation != 5 {
		t.Fatalf("second Compact = %+v, want the pass epoch to advance", empty)
	}
}

func TestTwoPhaseObserveCommitsOnce(t *testing.T) {
	rollup := newRollup(t, testRollupConfig())
	token := mustBeginObserve(t, rollup, 546, 2)
	if token.At != 546 || token.Value != 2 || token.Epoch != 0 || token.Generation != 1 {
		t.Fatalf("BeginObserve(546, 2) = %+v, want epoch 0 at generation 1", token)
	}
	if got := rollup.PendingObserves(); got != 1 {
		t.Fatalf("PendingObserves() = %d, want 1", got)
	}
	if got := rollup.SampleCount(); got != 0 {
		t.Fatalf("SampleCount() while prepared = %d, want 0", got)
	}
	if _, err := rollup.BeginObserve(546, 3); !errors.Is(err, impl.ErrObserveOpen) {
		t.Fatalf("duplicate BeginObserve = %v, want ErrObserveOpen", err)
	}
	receipt, err := rollup.CommitObserve(token)
	if err != nil {
		t.Fatalf("CommitObserve: %v", err)
	}
	if receipt.At != 546 || receipt.Start != 545 || receipt.Grain != 1 || receipt.Count != 1 || receipt.Sum != 2 || receipt.Buckets != 1 {
		t.Fatalf("CommitObserve = %+v, want the raw bucket 546", receipt)
	}
	if receipt.Generation != 2 {
		t.Fatalf("CommitObserve generation = %d, want 2", receipt.Generation)
	}
	if _, err := rollup.CommitObserve(token); !errors.Is(err, impl.ErrObserveMissing) {
		t.Fatalf("repeated CommitObserve = %v, want ErrObserveMissing", err)
	}
	second := mustBeginObserve(t, rollup, 546, 4)
	if err := rollup.AbortObserve(second); err != nil {
		t.Fatalf("AbortObserve: %v", err)
	}
	if _, err := rollup.CommitObserve(second); !errors.Is(err, impl.ErrObserveMissing) {
		t.Fatalf("CommitObserve after the abort = %v, want ErrObserveMissing", err)
	}
	if _, err := rollup.BeginObserve(540, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginObserve with a zero value = %v, want ErrInvalidArgument", err)
	}
	if got := rollup.PendingObserves(); got != 0 {
		t.Fatalf("PendingObserves() = %d, want 0", got)
	}
	stats := rollup.Stats()
	if stats.Prepared != 2 || stats.Observes != 1 || stats.Samples != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two preparations, one sample and two rejections", stats)
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testRollupConfig()
	cfg.CompactBudget = 2
	rollup := newRollup(t, cfg)
	mustObserve(t, rollup, 541, 1)
	mustObserve(t, rollup, 542, 2)
	mustObserve(t, rollup, 546, 3)
	mustObserve(t, rollup, 547, 4)
	first := mustCompact(t, rollup)
	if first.Examined != 2 || first.Merged != 1 || first.RecordsBefore != 4 || first.RecordsAfter != 3 || first.BudgetLeft != 0 {
		t.Fatalf("first Compact = %+v, want the first window merged within the budget", first)
	}
	if first.Epoch != 5 || first.Generation != 6 {
		t.Fatalf("first Compact = %+v, want epoch 5 at generation 6", first)
	}
	second := mustCompact(t, rollup)
	if second.Examined != 2 || second.Merged != 1 || second.RecordsBefore != 3 || second.RecordsAfter != 2 || second.BudgetLeft != 0 {
		t.Fatalf("second Compact = %+v, want the second window merged within the budget", second)
	}
	if second.Epoch != 6 || second.Generation != 7 {
		t.Fatalf("second Compact = %+v, want epoch 6 at generation 7", second)
	}
	third := mustCompact(t, rollup)
	if third.Examined != 0 || third.Merged != 0 || third.RecordsBefore != 2 || third.RecordsAfter != 2 || third.BudgetLeft != 2 {
		t.Fatalf("third Compact = %+v, want an empty inspection pass", third)
	}
	if got := rollup.MergedBucketCount(); got != 2 {
		t.Fatalf("MergedBucketCount() = %d, want 2", got)
	}
	if got := rollup.RawBucketCount(); got != 0 {
		t.Fatalf("RawBucketCount() = %d, want 0", got)
	}
	firstWindow, ok := rollup.Value(541)
	if !ok || firstWindow.Count != 2 || firstWindow.Sum != 3 || firstWindow.Start != 540 {
		t.Fatalf("Value(541) = %+v/%v, want sum 3 in the first window", firstWindow, ok)
	}
	secondWindow, ok := rollup.Value(546)
	if !ok || secondWindow.Count != 2 || secondWindow.Sum != 7 || secondWindow.Start != 545 {
		t.Fatalf("Value(546) = %+v/%v, want sum 7 in the second window", secondWindow, ok)
	}
}

func TestObserveRejectsInvalidInput(t *testing.T) {
	rollup := newRollup(t, testRollupConfig())
	if _, err := rollup.Observe(-1, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Observe with a negative minute = %v, want ErrInvalidArgument", err)
	}
	if _, err := rollup.Observe(1440, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Observe past the last minute = %v, want ErrInvalidArgument", err)
	}
	if _, err := rollup.Observe(60, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Observe with a zero value = %v, want ErrInvalidArgument", err)
	}
	if _, err := rollup.Observe(60, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Observe with a negative value = %v, want ErrInvalidArgument", err)
	}
	mustObserve(t, rollup, 61, 1)
	mustObserve(t, rollup, 62, 2)
	mustCompact(t, rollup)
	if _, err := rollup.Observe(63, 1); !errors.Is(err, impl.ErrBucketMerged) {
		t.Fatalf("Observe into a rolled-up window = %v, want ErrBucketMerged", err)
	}
	if _, err := rollup.Observe(1441, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Observe past the last minute = %v, want ErrInvalidArgument", err)
	}
	if got := rollup.SampleCount(); got != 2 {
		t.Fatalf("SampleCount() = %d, want 2", got)
	}
	stats := rollup.Stats()
	if stats.Rejected != 6 || stats.Observes != 2 {
		t.Fatalf("Stats() = %+v, want six rejections and two samples", stats)
	}
}

func TestCompactEmptyAndLookup(t *testing.T) {
	rollup := newRollup(t, testRollupConfig())
	report := mustCompact(t, rollup)
	if report.Examined != 0 || report.Merged != 0 || report.RecordsBefore != 0 || report.RecordsAfter != 0 || report.BudgetLeft != 4 {
		t.Fatalf("Compact on an empty rollup = %+v, want an empty pass with the full budget", report)
	}
	if report.Epoch != 1 || report.Generation != 2 {
		t.Fatalf("Compact on an empty rollup = %+v, want epoch 1 at generation 2", report)
	}
	if _, ok := rollup.Bucket(540, 5); ok {
		t.Fatal("Bucket reported a bucket that was never observed")
	}
	if _, ok := rollup.Bucket(540, 1); ok {
		t.Fatal("Bucket reported a raw bucket that was never observed")
	}
	if _, ok := rollup.Bucket(540, 3); ok {
		t.Fatal("Bucket reported a bucket with an unknown grain")
	}
	if _, ok := rollup.Value(540); ok {
		t.Fatal("Value reported a bucket that was never observed")
	}
	mustObserve(t, rollup, 540, 4)
	valued, ok := rollup.Value(540)
	if !ok || valued.Start != 540 || valued.Grain != 1 || valued.Count != 1 || valued.Sum != 4 || valued.Merged {
		t.Fatalf("Value(540) = %+v/%v, want the raw bucket", valued, ok)
	}
	raw, ok := rollup.Bucket(540, 1)
	if !ok || raw.Sum != 4 {
		t.Fatalf("Bucket(540, 1) = %+v/%v, want the raw bucket", raw, ok)
	}
	if _, ok := rollup.Bucket(540, 5); ok {
		t.Fatal("Bucket(540, 5) reported a rolled-up bucket that does not exist")
	}
	if got := rollup.Buckets(); len(got) != 1 {
		t.Fatalf("Buckets() = %+v, want one bucket", got)
	}
	if got, ok := rollup.Latest(); !ok || got != 540 {
		t.Fatalf("Latest() = %d/%v, want 540", got, ok)
	}
	audit := rollup.Audit()
	if !audit.Consistent || audit.Samples != 1 || audit.Buckets != 1 {
		t.Fatalf("Audit() = %+v, want one consistent bucket", audit)
	}
}

func TestObserveAtGrainBoundary(t *testing.T) {
	rollup := newRollup(t, testRollupConfig())
	mustObserve(t, rollup, 540, 2)
	mustObserve(t, rollup, 544, 3)
	mustCompact(t, rollup)
	merged, ok := rollup.Bucket(540, 5)
	if !ok || !merged.Merged || merged.Count != 2 || merged.Sum != 5 {
		t.Fatalf("Bucket(540, 5) = %+v/%v, want both boundary minutes merged", merged, ok)
	}
	last, ok := rollup.Value(544)
	if !ok || last.Start != 540 || last.Sum != 5 || !last.Merged {
		t.Fatalf("Value(544) = %+v/%v, want the rolled-up window", last, ok)
	}
	mustObserve(t, rollup, 549, 1)
	if got := rollup.BucketCount(); got != 2 {
		t.Fatalf("BucketCount() = %d, want the merged window plus the new raw bucket", got)
	}
	next, ok := rollup.Value(549)
	if !ok || next.Start != 549 || next.Sum != 1 || next.Merged {
		t.Fatalf("Value(549) = %+v/%v, want a raw bucket in the next window", next, ok)
	}
	if got := rollup.SampleCount(); got != 3 {
		t.Fatalf("SampleCount() = %d, want 3", got)
	}
	if got := rollup.TotalSum(); got != 6 {
		t.Fatalf("TotalSum() = %d, want 6", got)
	}
}

func TestSampleAndBucketCapacity(t *testing.T) {
	cfg := testRollupConfig()
	cfg.MaxSamples = 3
	cfg.MaxBuckets = 4
	rollup := newRollup(t, cfg)
	mustObserve(t, rollup, 541, 1)
	mustObserve(t, rollup, 542, 1)
	mustObserve(t, rollup, 543, 1)
	if _, err := rollup.Observe(544, 1); !errors.Is(err, impl.ErrSampleLimit) {
		t.Fatalf("Observe beyond the sample ceiling = %v, want ErrSampleLimit", err)
	}
	mustCompact(t, rollup)
	if _, err := rollup.Observe(544, 1); !errors.Is(err, impl.ErrSampleLimit) {
		t.Fatalf("Observe after compaction = %v, want ErrSampleLimit to persist", err)
	}
	tight := testRollupConfig()
	tight.MaxBuckets = 2
	buckets := newRollup(t, tight)
	mustObserve(t, buckets, 541, 1)
	mustObserve(t, buckets, 542, 1)
	if _, err := buckets.Observe(543, 1); !errors.Is(err, impl.ErrBucketLimit) {
		t.Fatalf("Observe beyond the bucket ceiling = %v, want ErrBucketLimit", err)
	}
	mustCompact(t, buckets)
	mustObserve(t, buckets, 546, 2)
	if got := buckets.BucketCount(); got != 2 {
		t.Fatalf("BucketCount() = %d, want the merged window plus one raw bucket", got)
	}
	stats := rollup.Stats()
	if stats.Samples != 3 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want three samples and two rejections", stats)
	}
}

func TestCompactBudgetAndPendingLimit(t *testing.T) {
	cfg := testRollupConfig()
	cfg.MaxPending = 2
	cfg.CompactBudget = 1
	rollup := newRollup(t, cfg)
	first := mustBeginObserve(t, rollup, 541, 1)
	second := mustBeginObserve(t, rollup, 546, 2)
	if got := rollup.PendingObserves(); got != 2 {
		t.Fatalf("PendingObserves() = %d, want 2", got)
	}
	if _, err := rollup.BeginObserve(551, 3); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("BeginObserve beyond the ceiling = %v, want ErrPendingLimit", err)
	}
	if err := rollup.AbortObserve(first); err != nil {
		t.Fatalf("AbortObserve: %v", err)
	}
	third := mustBeginObserve(t, rollup, 551, 3)
	if _, err := rollup.CommitObserve(second); err != nil {
		t.Fatalf("CommitObserve(546): %v", err)
	}
	if _, err := rollup.CommitObserve(third); err != nil {
		t.Fatalf("CommitObserve(551): %v", err)
	}
	if got := rollup.PendingObserves(); got != 0 {
		t.Fatalf("PendingObserves() = %d, want 0", got)
	}
	passOne := mustCompact(t, rollup)
	if passOne.Examined != 1 || passOne.Merged != 0 || passOne.RecordsBefore != 2 || passOne.RecordsAfter != 2 || passOne.BudgetLeft != 0 {
		t.Fatalf("first Compact = %+v, want one raw record inspected", passOne)
	}
	passTwo := mustCompact(t, rollup)
	if passTwo.Examined != 1 || passTwo.Merged != 0 || passTwo.BudgetLeft != 0 {
		t.Fatalf("second Compact = %+v, want the second raw record inspected", passTwo)
	}
	passThree := mustCompact(t, rollup)
	if passThree.Examined != 0 || passThree.Merged != 0 || passThree.BudgetLeft != 1 {
		t.Fatalf("third Compact = %+v, want an empty pass with the full budget", passThree)
	}
	if got := rollup.BucketCount(); got != 2 {
		t.Fatalf("BucketCount() = %d, want two raw buckets", got)
	}
	stats := rollup.Stats()
	if stats.Prepared != 3 || stats.Observes != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three preparations, two samples and one rejection", stats)
	}
}

func TestSnapshotRoundTripKeepsBuckets(t *testing.T) {
	cfg := testRollupConfig()
	rollup := newRollup(t, cfg)
	mustObserve(t, rollup, 541, 3)
	mustObserve(t, rollup, 542, 5)
	data, err := rollup.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMetricRollup(impl.RollupConfig{
		BaseGrain:     1,
		RollupGrain:   1,
		MaxSamples:    1,
		MaxBuckets:    1,
		MaxPending:    1,
		CompactBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Epoch(); got != 2 {
		t.Fatalf("Epoch() after restore = %d, want 2", got)
	}
	if got := fresh.SampleCount(); got != 2 {
		t.Fatalf("SampleCount() after restore = %d, want 2", got)
	}
	if got := fresh.TotalSum(); got != 8 {
		t.Fatalf("TotalSum() after restore = %d, want 8", got)
	}
	if got := fresh.RawBucketCount(); got != 2 {
		t.Fatalf("RawBucketCount() after restore = %d, want 2", got)
	}
	if got := fresh.PendingObserves(); got != 0 {
		t.Fatalf("PendingObserves() after restore = %d, want 0", got)
	}
	stored, ok := fresh.Value(541)
	if !ok || stored.Count != 1 || stored.Sum != 3 || stored.Merged {
		t.Fatalf("Value(541) after restore = %+v/%v, want the raw bucket", stored, ok)
	}
	merged := mustCompact(t, fresh)
	if merged.Merged != 1 || merged.Epoch != 3 || merged.Generation != 4 {
		t.Fatalf("Compact after restore = %+v, want one window merged at generation 4", merged)
	}
	window, ok := fresh.Value(542)
	if !ok || !window.Merged || window.Start != 540 || window.Count != 2 || window.Sum != 8 {
		t.Fatalf("Value(542) after restore and compaction = %+v/%v, want the rolled-up window", window, ok)
	}
	mustObserve(t, fresh, 549, 1)
	if got := fresh.BucketCount(); got != 2 {
		t.Fatalf("BucketCount() after the new sample = %d, want the window plus the new bucket", got)
	}
	next, ok := fresh.Value(549)
	if !ok || next.Sum != 1 || next.Merged {
		t.Fatalf("Value(549) = %+v/%v, want a raw bucket", next, ok)
	}
	stats := fresh.Stats()
	if stats.Samples != 3 || stats.Sum != 9 || stats.Compactions != 1 {
		t.Fatalf("Stats() after restore = %+v, want three samples and one compaction", stats)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	rollup := newRollup(t, testRollupConfig())
	mustObserve(t, rollup, 541, 3)
	mustObserve(t, rollup, 542, 5)
	good, err := rollup.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-rollup-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := rollup.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := rollup.SampleCount(); got != 2 {
			t.Fatalf("SampleCount() after rejected payload %d = %d, want 2", i, got)
		}
		if got := rollup.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
		stored, ok := rollup.Value(541)
		if !ok || stored.Sum != 3 {
			t.Fatalf("Value(541) after rejected payload %d = %+v/%v, want the live sample", i, stored, ok)
		}
	}
	mustObserve(t, rollup, 543, 1)
	if got := rollup.SampleCount(); got != 3 {
		t.Fatalf("SampleCount() = %d, want the live samples plus the new one", got)
	}
}

func TestParallelObservesDistinctWindows(t *testing.T) {
	cfg := testRollupConfig()
	cfg.MaxSamples = 16
	cfg.MaxBuckets = 16
	rollup := newRollup(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			at := 601 + index*5
			if _, err := rollup.Observe(at, index+1); err != nil {
				failures <- fmt.Errorf("Observe(%d): %w", at, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel observe: %v", err)
	}
	if got := rollup.SampleCount(); got != workers {
		t.Fatalf("SampleCount() = %d, want %d", got, workers)
	}
	if got := rollup.TotalSum(); got != 21 {
		t.Fatalf("TotalSum() = %d, want 21", got)
	}
	if got := rollup.RawBucketCount(); got != workers {
		t.Fatalf("RawBucketCount() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		at := 601 + i*5
		stored, ok := rollup.Value(at)
		if !ok || stored.Sum != int64(i+1) || stored.Count != 1 {
			t.Fatalf("Value(%d) = %+v/%v, want sum %d", at, stored, ok, i+1)
		}
	}
	stats := rollup.Stats()
	if stats.Observes != workers || stats.Rejected != 0 || stats.Samples != workers {
		t.Fatalf("Stats() = %+v, want %d accepted samples", stats, workers)
	}
	if got := rollup.Generation(); got != workers+1 {
		t.Fatalf("Generation() = %d, want %d after the samples", got, workers+1)
	}
}
