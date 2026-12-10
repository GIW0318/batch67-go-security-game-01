package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the metric rollup.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBucketMerged    = errors.New("bucket is already rolled up")
	ErrSampleLimit     = errors.New("sample ceiling reached")
	ErrBucketLimit     = errors.New("bucket ceiling reached")
	ErrObserveOpen     = errors.New("timestamp already has a prepared observation")
	ErrPendingLimit    = errors.New("prepared observation ceiling reached")
	ErrObserveMissing  = errors.New("observation token is not known")
	ErrObserveStale    = errors.New("prepared observation no longer matches the bucket table")
	ErrSnapshotStale   = errors.New("snapshot predates a rollup or sample change")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// RollupConfig bounds one metric rollup.
type RollupConfig struct {
	BaseGrain     int // smallest bucket grain
	RollupGrain   int // grain of a rolled-up bucket
	MaxSamples    int // samples the rollup may hold
	MaxBuckets    int // bucket records the rollup may hold
	MaxPending    int // prepared observations that may be open at once
	CompactBudget int // bucket records one compaction pass may inspect
}

// BucketInfo is the visible state of one bucket.
type BucketInfo struct {
	Start      int
	Grain      int
	Count      int64
	Sum        int64
	Merged     bool
	Generation uint64
}

// ObserveToken identifies one prepared observation.
type ObserveToken struct {
	ID         string
	At         int
	Value      int
	Epoch      uint64
	Generation uint64
}

// ObserveReceipt is the outcome of one accepted observation.
type ObserveReceipt struct {
	At         int
	Start      int
	Grain      int
	Count      int64
	Sum        int64
	Buckets    int
	Generation uint64
}

// MergeReport is the outcome of one compaction pass.
type MergeReport struct {
	Examined      int // raw bucket records inspected
	Merged        int // rollup windows merged
	RecordsBefore int
	RecordsAfter  int
	BudgetLeft    int
	Epoch         uint64
	Generation    uint64
}

// RollupStats counts the activity of one rollup.
type RollupStats struct {
	Samples     int
	Raw         int
	Merged      int
	Buckets     int
	Sum         int64
	Observes    int64
	Compactions int64
	Prepared    int64
	Rejected    int64
	Epoch       uint64
	Generation  uint64
}

// RollupAudit reconciles the bucket records with the sample counters.
type RollupAudit struct {
	Samples    int
	Raw        int
	Merged     int
	Buckets    int
	Sum        int64
	Consistent bool
	Epoch      uint64
	Generation uint64
}

// bucketRec is one raw or rolled-up bucket.
type bucketRec struct {
	start      int
	grain      int
	count      int64
	sum        int64
	merged     bool
	generation uint64
}

// MetricRollup arbitrates the raw buckets, the rolled-up buckets and the
// prepared observations. Observation, compaction and restore all share one
// mutation epoch and one generation.
type MetricRollup struct {
	cfg RollupConfig

	mu         sync.Mutex
	generation uint64
	epoch      uint64
	sequence   uint64
	samples    int
	totalSum   int64
	records    []bucketRec // ascending start, then raw before merged
	pending    map[string]*ObserveToken
	byAt       map[int]string
	latestAt   int
	hasLatest  bool
	stats      RollupStats
}

// NewMetricRollup builds an empty rollup with the given bounds. The rollup
// starts at generation 1 and epoch 0.
func NewMetricRollup(cfg RollupConfig) *MetricRollup {
	return &MetricRollup{
		cfg:        cfg,
		generation: 1,
		pending:    make(map[string]*ObserveToken),
		byAt:       make(map[int]string),
		stats:      RollupStats{Generation: 1},
	}
}

// Config returns the bounds the rollup was built with.
func (m *MetricRollup) Config() RollupConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// Generation reports the current rollup generation.
func (m *MetricRollup) Generation() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

// Epoch reports the mutation epoch. It advances on every accepted sample and
// every compaction pass.
func (m *MetricRollup) Epoch() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.epoch
}

// SampleCount reports how many samples the rollup holds.
func (m *MetricRollup) SampleCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.samples
}

// TotalSum reports the sum of every accepted sample.
func (m *MetricRollup) TotalSum() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.totalSum
}

// BucketCount reports how many bucket records the rollup holds.
func (m *MetricRollup) BucketCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.records)
}

// RawBucketCount reports how many records are still raw.
func (m *MetricRollup) RawBucketCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rawCountLocked()
}

// MergedBucketCount reports how many records are rolled up.
func (m *MetricRollup) MergedBucketCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mergedCountLocked()
}

// PendingObserves reports how many observations are prepared but not committed.
func (m *MetricRollup) PendingObserves() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

// Latest reports the newest observed minute.
func (m *MetricRollup) Latest() (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hasLatest {
		return 0, false
	}
	return m.latestAt, true
}

// Bucket reports one exact bucket.
func (m *MetricRollup) Bucket(start, grain int) (BucketInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, record := range m.records {
		if record.start != start || record.grain != grain {
			continue
		}
		return m.bucketInfoLocked(record), true
	}
	return BucketInfo{}, false
}

// Value reports the bucket covering one minute, preferring a rolled-up bucket.
func (m *MetricRollup) Value(at int) (BucketInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.valueLocked(at)
}

// Buckets reports every bucket in ascending start then grain order.
func (m *MetricRollup) Buckets() []BucketInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	buckets := make([]BucketInfo, 0, len(m.records))
	for _, record := range m.records {
		buckets = append(buckets, m.bucketInfoLocked(record))
	}
	return buckets
}

// BucketView reports every bucket in ascending start then grain order. The view
// is a copy and does not alias the bucket table.
func (m *MetricRollup) BucketView() []BucketInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	view := make([]BucketInfo, 0, len(m.records))
	for _, record := range m.records {
		view = append(view, m.bucketInfoLocked(record))
	}
	return view
}

// RawBuckets reports the buckets that have not been rolled up, in ascending
// start order.
func (m *MetricRollup) RawBuckets() []BucketInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	buckets := make([]BucketInfo, 0, len(m.records))
	for _, record := range m.records {
		if !record.merged {
			buckets = append(buckets, m.bucketInfoLocked(record))
		}
	}
	return buckets
}

// MergedBuckets reports the rolled-up buckets in ascending start order.
func (m *MetricRollup) MergedBuckets() []BucketInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	buckets := make([]BucketInfo, 0, len(m.records))
	for _, record := range m.records {
		if record.merged {
			buckets = append(buckets, m.bucketInfoLocked(record))
		}
	}
	return buckets
}

// Stats returns the counters of the rollup.
func (m *MetricRollup) Stats() RollupStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// Audit compares the bucket records with the sample counters and reports
// whether they agree.
func (m *MetricRollup) Audit() RollupAudit {
	m.mu.Lock()
	defer m.mu.Unlock()
	audit := RollupAudit{
		Samples:    m.samples,
		Raw:        m.rawCountLocked(),
		Merged:     m.mergedCountLocked(),
		Buckets:    len(m.records),
		Sum:        m.totalSum,
		Consistent: true,
		Epoch:      m.epoch,
		Generation: m.generation,
	}
	count := int64(0)
	sum := int64(0)
	var lastStart, lastGrain int
	for index, record := range m.records {
		count += record.count
		sum += record.sum
		if record.count <= 0 || record.sum <= 0 {
			audit.Consistent = false
		}
		if index > 0 && (record.start < lastStart || (record.start == lastStart && record.grain <= lastGrain)) {
			audit.Consistent = false
		}
		lastStart = record.start
		lastGrain = record.grain
	}
	if count != int64(m.samples) || sum != m.totalSum {
		audit.Consistent = false
	}
	for _, record := range m.records {
		if record.merged && record.grain != m.cfg.RollupGrain {
			audit.Consistent = false
		}
		if !record.merged && record.grain != m.cfg.BaseGrain {
			audit.Consistent = false
		}
	}
	return audit
}

// Configure replaces the bounds without touching samples or buckets. Every bound
// must be positive, the rollup grain must be a multiple of the base grain,
// MaxSamples must not fall below the current sample count and MaxBuckets must
// not fall below the current bucket count. Changing a grain while samples exist
// is rejected. Shrinking MaxPending or CompactBudget is accepted. A successful
// configuration advances the generation.
func (m *MetricRollup) Configure(cfg RollupConfig) error {
	return errNotImplemented
}

// Observe adds one sample at one minute. The minute must be inside one day, must
// fall on the base grain, the value must be positive, the window must not be
// rolled up already and the sample and bucket ceilings must not be reached. An
// accepted sample advances the epoch and the generation.
func (m *MetricRollup) Observe(at, value int) (ObserveReceipt, error) {
	return ObserveReceipt{}, errNotImplemented
}

// BeginObserve prepares one observation without changing the sample or bucket
// tables. It records the minute, the value, the mutation epoch and the
// generation. A rolled-up window, an open preparation for the same minute and the
// preparation ceiling are rejected. Preparation advances neither the epoch nor
// the generation.
func (m *MetricRollup) BeginObserve(at, value int) (ObserveToken, error) {
	return ObserveToken{}, errNotImplemented
}

// CommitObserve applies one prepared observation. The window must still be raw
// and the ceilings must still hold; a window rolled up since the preparation is
// rejected with ErrObserveStale. An accepted commit advances the epoch and the
// generation.
func (m *MetricRollup) CommitObserve(token ObserveToken) (ObserveReceipt, error) {
	return ObserveReceipt{}, errNotImplemented
}

// AbortObserve drops one prepared observation and releases its slot.
func (m *MetricRollup) AbortObserve(token ObserveToken) error {
	return errNotImplemented
}

// Compact inspects at most CompactBudget raw bucket records and merges every
// window that holds at least two raw records into one rolled-up bucket. Every
// pass advances the epoch and the generation, even when nothing is merged.
func (m *MetricRollup) Compact() (MergeReport, error) {
	return MergeReport{}, errNotImplemented
}

// Snapshot exports the whole rollup as opaque bytes.
func (m *MetricRollup) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole rollup state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot. A snapshot whose recorded
// epoch is older than the live epoch of a rollup that already holds samples is
// rejected with ErrSnapshotStale. Every rejected restore leaves the live rollup
// untouched.
func (m *MetricRollup) Restore(data []byte) error {
	return errNotImplemented
}

// rawCountLocked counts raw bucket records. The caller holds m.mu.
func (m *MetricRollup) rawCountLocked() int {
	raw := 0
	for _, record := range m.records {
		if !record.merged {
			raw++
		}
	}
	return raw
}

// mergedCountLocked counts rolled-up bucket records. The caller holds m.mu.
func (m *MetricRollup) mergedCountLocked() int {
	merged := 0
	for _, record := range m.records {
		if record.merged {
			merged++
		}
	}
	return merged
}

// bucketInfoLocked builds the visible state of one bucket. The caller holds
// m.mu.
func (m *MetricRollup) bucketInfoLocked(record bucketRec) BucketInfo {
	return BucketInfo{
		Start:      record.start,
		Grain:      record.grain,
		Count:      record.count,
		Sum:        record.sum,
		Merged:     record.merged,
		Generation: record.generation,
	}
}

// valueLocked finds the bucket covering one minute. The caller holds m.mu.
func (m *MetricRollup) valueLocked(at int) (BucketInfo, bool) {
	if m.cfg.RollupGrain <= 0 {
		return BucketInfo{}, false
	}
	windowStart := at - at%m.cfg.RollupGrain
	for _, record := range m.records {
		if record.merged && record.start == windowStart {
			return m.bucketInfoLocked(record), true
		}
	}
	for _, record := range m.records {
		if !record.merged && record.start == at {
			return m.bucketInfoLocked(record), true
		}
	}
	return BucketInfo{}, false
}
