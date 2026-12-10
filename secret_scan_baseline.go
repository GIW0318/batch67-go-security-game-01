package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the secret scan baseline.
var (
	ErrInvalidInput     = errors.New("invalid input")
	ErrFindingQuota     = errors.New("finding quota exhausted")
	ErrFindingMissing   = errors.New("finding not tracked")
	ErrAlreadyBaselined = errors.New("finding already baselined")
	ErrNotBaselined     = errors.New("finding not baselined")
	ErrBaselineLimit    = errors.New("baseline limit reached")
	ErrBudget           = errors.New("material byte budget exhausted")
	ErrCorruptSnapshot  = errors.New("malformed snapshot")
)

// Lifecycle states of one finding.
const (
	StatusPending   = "pending"
	StatusBaselined = "baselined"
)

// Config bounds one secret scan baseline instance.
type Config struct {
	MaxFindings    int
	MaxBaselined   int
	MaxSecretBytes int
	ByteBudget     int
	BatchLimit     int
}

// Stats counts the activity of one secret scan baseline instance.
type Stats struct {
	Findings    int
	Recorded    int
	Created     int
	Duplicates  int
	Baselined   int
	Unbaselined int
	Rejected    int
	Batches     int
	Detectors   int
	Bytes       int
	Generation  uint64
}

// FindingInput is one secret finding reported by a scanner.
type FindingInput struct {
	Detector string
	Location string
	Digest   string
	Severity string
	Material []byte
}

// Receipt is the disposition of one recorded finding.
type Receipt struct {
	FindingID string
	Duplicate bool
	Status    string
	Hits      int
	Findings  int
	Bytes     int
}

// Finding is the externally visible shape of one tracked finding.
type Finding struct {
	ID        string
	Detector  string
	Location  string
	Digest    string
	Severity  string
	Status    string
	Hits      int
	Bytes     int
	Baselined bool
}

// BatchResult summarises one batch recording.
type BatchResult struct {
	Submitted  int
	Created    int
	Duplicates int
	Rejected   int
	Findings   int
	Receipts   []Receipt
}

// BaselineResult is the disposition of one baseline or unbaseline request.
type BaselineResult struct {
	FindingID      string
	Status         string
	Baselined      bool
	Hits           int
	BaselinedCount int
}

// Bucket is the visible aggregate of one detector group.
type Bucket struct {
	Detector  string
	Findings  int
	Baselined int
	Pending   int
	Bytes     int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Findings   int
	Detectors  int
	Baselined  int
	Bytes      int
}

// findingRecord is the private state of one tracked finding.
type findingRecord struct {
	id          string
	detector    string
	location    string
	digest      string
	severity    string
	status      string
	fingerprint string
	hits        int
	bytes       int
	seq         uint64
}

// SecretScanBaseline couples the finding table with the detector index and one
// shared material byte budget.
type SecretScanBaseline struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	seq        uint64
	findings   map[string]*findingRecord
	dedup      map[string]string
	stats      Stats
	mark       Watermark
	marked     bool
}

// NewSecretScanBaseline builds an empty baseline with the given bounds.
func NewSecretScanBaseline(cfg Config) *SecretScanBaseline {
	return &SecretScanBaseline{
		cfg:        cfg,
		generation: 1,
		findings:   make(map[string]*findingRecord),
		dedup:      make(map[string]string),
	}
}

// Config returns the bounds the instance was built with.
func (b *SecretScanBaseline) Config() Config {
	return b.cfg
}

// Configure replaces the bounds after validating them.
func (b *SecretScanBaseline) Configure(cfg Config) error {
	return errNotImplemented
}

// Record tracks one reported finding, folding a repeat of the same detector,
// location and digest into the already tracked finding.
func (b *SecretScanBaseline) Record(input FindingInput) (Receipt, error) {
	return Receipt{}, errNotImplemented
}

// RecordBatch tracks a run of reported findings in one call.
func (b *SecretScanBaseline) RecordBatch(inputs []FindingInput) (BatchResult, error) {
	return BatchResult{}, errNotImplemented
}

// Baseline accepts one pending finding into the baseline.
func (b *SecretScanBaseline) Baseline(findingID string) (BaselineResult, error) {
	return BaselineResult{}, errNotImplemented
}

// Unbaseline returns one baselined finding to the pending state.
func (b *SecretScanBaseline) Unbaseline(findingID string) (BaselineResult, error) {
	return BaselineResult{}, errNotImplemented
}

// Finding reports one tracked finding by identifier.
func (b *SecretScanBaseline) Finding(findingID string) (Finding, bool) {
	return Finding{}, false
}

// FindingIDs reports the tracked finding identifiers in lexical order.
func (b *SecretScanBaseline) FindingIDs() []string {
	return nil
}

// Lookup reports the finding folded from one detector, location and digest.
func (b *SecretScanBaseline) Lookup(detector, location, digest string) (Finding, bool) {
	return Finding{}, false
}

// DetectorBucket reports the aggregate of one detector group.
func (b *SecretScanBaseline) DetectorBucket(detector string) (Bucket, bool) {
	return Bucket{}, false
}

// Detectors reports the detector names present in the index in lexical order.
func (b *SecretScanBaseline) Detectors() []string {
	return nil
}

// SeverityCount reports how many tracked findings carry one severity.
func (b *SecretScanBaseline) SeverityCount(severity string) int {
	return 0
}

// BaselinedCount reports how many tracked findings are baselined.
func (b *SecretScanBaseline) BaselinedCount() int {
	return 0
}

// PendingCount reports how many tracked findings are pending.
func (b *SecretScanBaseline) PendingCount() int {
	return 0
}

// Bytes reports the retained material bytes of the instance.
func (b *SecretScanBaseline) Bytes() int {
	return 0
}

// Budget reports the current material byte budget.
func (b *SecretScanBaseline) Budget() int {
	return b.cfg.ByteBudget
}

// SetBudget replaces the material byte budget after validating it.
func (b *SecretScanBaseline) SetBudget(bytes int) error {
	return errNotImplemented
}

// BaselineLimit reports the current baseline limit.
func (b *SecretScanBaseline) BaselineLimit() int {
	return b.cfg.MaxBaselined
}

// SetBaselineLimit replaces the baseline limit after validating it.
func (b *SecretScanBaseline) SetBaselineLimit(limit int) error {
	return errNotImplemented
}

// Generation reports the current checkpoint generation.
func (b *SecretScanBaseline) Generation() uint64 {
	return b.generation
}

// Checkpoint advances the instance generation and returns the new marker.
func (b *SecretScanBaseline) Checkpoint() (Watermark, error) {
	return Watermark{}, errNotImplemented
}

// Watermark reports the current checkpoint marker.
func (b *SecretScanBaseline) Watermark() (Watermark, bool) {
	return Watermark{}, false
}

// Stats reports the counters of the instance.
func (b *SecretScanBaseline) Stats() Stats {
	return b.stats
}

// Snapshot exports an opaque copy of the whole instance.
func (b *SecretScanBaseline) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the instance state with a snapshot.
func (b *SecretScanBaseline) Restore(data []byte) error {
	return errNotImplemented
}
