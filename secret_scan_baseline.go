package task

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"sort"
	"strconv"
	"sync"
)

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

type findingKey struct {
	detector string
	location string
	digest   string
}

// findingRecord is the private state of one tracked finding.
type findingRecord struct {
	id       string
	detector string
	location string
	digest   string
	severity string
	status   string
	hits     int
	bytes    int
	group    *detectorGroup
}

type detectorGroup struct {
	detector  string
	findings  int
	baselined int
	pending   int
	bytes     int
}

// SecretScanBaseline couples the finding table with the detector index and one
// shared material byte budget.
type SecretScanBaseline struct {
	mu sync.Mutex

	cfg        Config
	generation uint64
	seq        uint64

	records    []findingRecord
	findings   map[string]int
	dedup      map[findingKey]int
	detectors  map[string]*detectorGroup
	severities map[string]int

	bytes     int
	baselined int
	stats     Stats
	mark      Watermark
	marked    bool
}

// NewSecretScanBaseline builds an empty baseline with the given bounds.
func NewSecretScanBaseline(cfg Config) *SecretScanBaseline {
	return &SecretScanBaseline{
		cfg:        cfg,
		generation: 1,
		findings:   make(map[string]int),
		dedup:      make(map[findingKey]int),
		detectors:  make(map[string]*detectorGroup),
		severities: make(map[string]int),
		stats: Stats{
			Generation: 1,
		},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxFindings > 0 &&
		cfg.MaxBaselined > 0 &&
		cfg.MaxSecretBytes > 0 &&
		cfg.ByteBudget > 0 &&
		cfg.BatchLimit > 0
}

func validFindingInput(input FindingInput) bool {
	return input.Detector != "" &&
		input.Location != "" &&
		input.Digest != "" &&
		input.Severity != "" &&
		len(input.Material) > 0
}

// Config returns the bounds the instance was built with.
func (b *SecretScanBaseline) Config() Config {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Configure replaces the bounds after validating them.
func (b *SecretScanBaseline) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	b.mu.Lock()
	b.cfg = cfg
	b.mu.Unlock()
	return nil
}

// Record tracks one reported finding, folding a repeat of the same detector,
// location and digest into the already tracked finding.
func (b *SecretScanBaseline) Record(input FindingInput) (Receipt, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.recordLocked(input)
}

func (b *SecretScanBaseline) recordLocked(input FindingInput) (Receipt, error) {
	if !validFindingInput(input) || len(input.Material) > b.cfg.MaxSecretBytes {
		b.stats.Rejected++
		return Receipt{}, ErrInvalidInput
	}

	key := findingKey{input.Detector, input.Location, input.Digest}
	if idx, ok := b.dedup[key]; ok {
		record := &b.records[idx]
		record.hits++
		b.stats.Recorded++
		b.stats.Duplicates++
		return b.receiptLocked(record, true), nil
	}

	if len(b.records) >= b.cfg.MaxFindings {
		b.stats.Rejected++
		return Receipt{}, ErrFindingQuota
	}
	materialBytes := len(input.Material)
	if materialBytes > b.cfg.ByteBudget || b.bytes > b.cfg.ByteBudget-materialBytes {
		b.stats.Rejected++
		return Receipt{}, ErrBudget
	}

	group := b.detectors[input.Detector]
	if group == nil {
		group = &detectorGroup{detector: input.Detector}
		b.detectors[input.Detector] = group
		b.stats.Detectors = len(b.detectors)
	}

	b.seq++
	record := findingRecord{
		id:       "fnd-" + strconv.FormatUint(b.seq, 10),
		detector: group.detector,
		location: input.Location,
		digest:   input.Digest,
		severity: input.Severity,
		status:   StatusPending,
		hits:     1,
		bytes:    materialBytes,
		group:    group,
	}
	idx := len(b.records)
	b.records = append(b.records, record)
	b.findings[record.id] = idx
	b.dedup[key] = idx
	b.severities[record.severity]++
	b.bytes += materialBytes
	b.stats.Findings = len(b.records)
	b.stats.Recorded++
	b.stats.Created++
	b.stats.Bytes = b.bytes
	group.findings++
	group.pending++
	group.bytes += materialBytes

	return b.receiptLocked(&b.records[idx], false), nil
}

func (b *SecretScanBaseline) receiptLocked(record *findingRecord, duplicate bool) Receipt {
	return Receipt{
		FindingID: record.id,
		Duplicate: duplicate,
		Status:    record.status,
		Hits:      record.hits,
		Findings:  len(b.records),
		Bytes:     record.bytes,
	}
}

// RecordBatch tracks a run of reported findings in one call.
func (b *SecretScanBaseline) RecordBatch(inputs []FindingInput) (BatchResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(inputs) > b.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}

	result := BatchResult{
		Submitted: len(inputs),
		Receipts:  make([]Receipt, 0, len(inputs)),
	}
	for _, input := range inputs {
		receipt, err := b.recordLocked(input)
		if err != nil {
			result.Rejected++
			continue
		}
		result.Receipts = append(result.Receipts, receipt)
		if receipt.Duplicate {
			result.Duplicates++
		} else {
			result.Created++
		}
	}
	result.Findings = len(b.records)
	b.stats.Batches++
	return result, nil
}

// Baseline accepts one pending finding into the baseline.
func (b *SecretScanBaseline) Baseline(findingID string) (BaselineResult, error) {
	if findingID == "" {
		return BaselineResult{}, ErrInvalidInput
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	idx, ok := b.findings[findingID]
	if !ok {
		return BaselineResult{}, ErrFindingMissing
	}
	record := &b.records[idx]
	if record.status == StatusBaselined {
		return BaselineResult{}, ErrAlreadyBaselined
	}
	if b.baselined >= b.cfg.MaxBaselined {
		return BaselineResult{}, ErrBaselineLimit
	}

	record.status = StatusBaselined
	record.group.pending--
	record.group.baselined++
	b.baselined++
	b.stats.Baselined++
	return BaselineResult{
		FindingID:      record.id,
		Status:         record.status,
		Baselined:      true,
		Hits:           record.hits,
		BaselinedCount: b.baselined,
	}, nil
}

// Unbaseline returns one baselined finding to the pending state.
func (b *SecretScanBaseline) Unbaseline(findingID string) (BaselineResult, error) {
	if findingID == "" {
		return BaselineResult{}, ErrInvalidInput
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	idx, ok := b.findings[findingID]
	if !ok {
		return BaselineResult{}, ErrFindingMissing
	}
	record := &b.records[idx]
	if record.status != StatusBaselined {
		return BaselineResult{}, ErrNotBaselined
	}

	record.status = StatusPending
	record.group.pending++
	record.group.baselined--
	b.baselined--
	b.stats.Unbaselined++
	return BaselineResult{
		FindingID:      record.id,
		Status:         record.status,
		Baselined:      false,
		Hits:           record.hits,
		BaselinedCount: b.baselined,
	}, nil
}

func findingFromRecord(record *findingRecord) Finding {
	return Finding{
		ID:        record.id,
		Detector:  record.detector,
		Location:  record.location,
		Digest:    record.digest,
		Severity:  record.severity,
		Status:    record.status,
		Hits:      record.hits,
		Bytes:     record.bytes,
		Baselined: record.status == StatusBaselined,
	}
}

// Finding reports one tracked finding by identifier.
func (b *SecretScanBaseline) Finding(findingID string) (Finding, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	idx, ok := b.findings[findingID]
	if !ok {
		return Finding{}, false
	}
	return findingFromRecord(&b.records[idx]), true
}

// FindingIDs reports the tracked finding identifiers in lexical order.
func (b *SecretScanBaseline) FindingIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, len(b.records))
	for i := range b.records {
		ids[i] = b.records[i].id
	}
	sort.Strings(ids)
	return ids
}

// Lookup reports the finding folded from one detector, location and digest.
func (b *SecretScanBaseline) Lookup(detector, location, digest string) (Finding, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	idx, ok := b.dedup[findingKey{detector, location, digest}]
	if !ok {
		return Finding{}, false
	}
	return findingFromRecord(&b.records[idx]), true
}

// DetectorBucket reports the aggregate of one detector group.
func (b *SecretScanBaseline) DetectorBucket(detector string) (Bucket, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	group, ok := b.detectors[detector]
	if !ok {
		return Bucket{}, false
	}
	return Bucket{
		Detector:  group.detector,
		Findings:  group.findings,
		Baselined: group.baselined,
		Pending:   group.pending,
		Bytes:     group.bytes,
	}, true
}

// Detectors reports the detector names present in the index in lexical order.
func (b *SecretScanBaseline) Detectors() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	names := make([]string, 0, len(b.detectors))
	for name := range b.detectors {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// SeverityCount reports how many tracked findings carry one severity.
func (b *SecretScanBaseline) SeverityCount(severity string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.severities[severity]
}

// BaselinedCount reports how many tracked findings are baselined.
func (b *SecretScanBaseline) BaselinedCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.baselined
}

// PendingCount reports how many tracked findings are pending.
func (b *SecretScanBaseline) PendingCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.records) - b.baselined
}

// Bytes reports the retained material bytes of the instance.
func (b *SecretScanBaseline) Bytes() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bytes
}

// Budget reports the current material byte budget.
func (b *SecretScanBaseline) Budget() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg.ByteBudget
}

// SetBudget replaces the material byte budget after validating it.
func (b *SecretScanBaseline) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	b.mu.Lock()
	b.cfg.ByteBudget = bytes
	b.mu.Unlock()
	return nil
}

// BaselineLimit reports the current baseline limit.
func (b *SecretScanBaseline) BaselineLimit() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg.MaxBaselined
}

// SetBaselineLimit replaces the baseline limit after validating it.
func (b *SecretScanBaseline) SetBaselineLimit(limit int) error {
	if limit <= 0 {
		return ErrInvalidInput
	}
	b.mu.Lock()
	b.cfg.MaxBaselined = limit
	b.mu.Unlock()
	return nil
}

// Generation reports the current checkpoint generation.
func (b *SecretScanBaseline) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Checkpoint advances the instance generation and returns the new marker.
func (b *SecretScanBaseline) Checkpoint() (Watermark, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.generation++
	b.stats.Generation = b.generation
	b.mark = Watermark{
		Generation: b.generation,
		Findings:   len(b.records),
		Detectors:  len(b.detectors),
		Baselined:  b.baselined,
		Bytes:      b.bytes,
	}
	b.marked = true
	return b.mark, nil
}

// Watermark reports the current checkpoint marker.
func (b *SecretScanBaseline) Watermark() (Watermark, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.mark, b.marked
}

// Stats reports the counters of the instance.
func (b *SecretScanBaseline) Stats() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

const snapshotMagic = "GSB1"

// Snapshot exports an opaque copy of the whole instance.
func (b *SecretScanBaseline) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	var payload bytes.Buffer
	writeInt := func(value int) {
		var scratch [8]byte
		binary.LittleEndian.PutUint64(scratch[:], uint64(value))
		_, _ = payload.Write(scratch[:])
	}
	writeUint := func(value uint64) {
		var scratch [8]byte
		binary.LittleEndian.PutUint64(scratch[:], value)
		_, _ = payload.Write(scratch[:])
	}
	writeString := func(value string) error {
		if len(value) > math.MaxUint32 {
			return ErrCorruptSnapshot
		}
		var scratch [4]byte
		binary.LittleEndian.PutUint32(scratch[:], uint32(len(value)))
		_, _ = payload.Write(scratch[:])
		_, _ = payload.WriteString(value)
		return nil
	}

	writeInt(b.cfg.MaxFindings)
	writeInt(b.cfg.MaxBaselined)
	writeInt(b.cfg.MaxSecretBytes)
	writeInt(b.cfg.ByteBudget)
	writeInt(b.cfg.BatchLimit)
	writeUint(b.generation)
	writeUint(b.seq)

	writeInt(b.stats.Findings)
	writeInt(b.stats.Recorded)
	writeInt(b.stats.Created)
	writeInt(b.stats.Duplicates)
	writeInt(b.stats.Baselined)
	writeInt(b.stats.Unbaselined)
	writeInt(b.stats.Rejected)
	writeInt(b.stats.Batches)
	writeInt(b.stats.Detectors)
	writeInt(b.stats.Bytes)
	writeUint(b.stats.Generation)

	writeUint(b.mark.Generation)
	writeInt(b.mark.Findings)
	writeInt(b.mark.Detectors)
	writeInt(b.mark.Baselined)
	writeInt(b.mark.Bytes)
	if b.marked {
		writeInt(1)
	} else {
		writeInt(0)
	}

	writeInt(len(b.records))
	for i := range b.records {
		record := &b.records[i]
		if err := writeString(record.id); err != nil {
			return nil, err
		}
		if err := writeString(record.detector); err != nil {
			return nil, err
		}
		if err := writeString(record.location); err != nil {
			return nil, err
		}
		if err := writeString(record.digest); err != nil {
			return nil, err
		}
		if err := writeString(record.severity); err != nil {
			return nil, err
		}
		if record.status == StatusBaselined {
			writeInt(1)
		} else {
			writeInt(0)
		}
		writeInt(record.hits)
		writeInt(record.bytes)
	}

	out := make([]byte, len(snapshotMagic)+4+payload.Len())
	copy(out, snapshotMagic)
	binary.LittleEndian.PutUint32(out[len(snapshotMagic):], crc32.ChecksumIEEE(payload.Bytes()))
	copy(out[len(snapshotMagic)+4:], payload.Bytes())
	return out, nil
}

type snapshotReader struct {
	data []byte
	off  int
}

func (r *snapshotReader) int() (int, bool) {
	value, ok := r.uint()
	if !ok || value > uint64(math.MaxInt) {
		return 0, false
	}
	return int(value), true
}

func (r *snapshotReader) uint() (uint64, bool) {
	if len(r.data)-r.off < 8 {
		return 0, false
	}
	value := binary.LittleEndian.Uint64(r.data[r.off : r.off+8])
	r.off += 8
	return value, true
}

func (r *snapshotReader) string() (string, bool) {
	if len(r.data)-r.off < 4 {
		return "", false
	}
	length := binary.LittleEndian.Uint32(r.data[r.off : r.off+4])
	r.off += 4
	if uint64(length) > uint64(len(r.data)-r.off) {
		return "", false
	}
	value := string(r.data[r.off : r.off+int(length)])
	r.off += int(length)
	return value, true
}

// Restore replaces the instance state with a snapshot.
func (b *SecretScanBaseline) Restore(data []byte) error {
	if len(data) < len(snapshotMagic)+4 || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrCorruptSnapshot
	}
	payload := data[len(snapshotMagic)+4:]
	if crc32.ChecksumIEEE(payload) != binary.LittleEndian.Uint32(data[len(snapshotMagic):len(snapshotMagic)+4]) {
		return ErrCorruptSnapshot
	}

	reader := snapshotReader{data: payload}
	cfg := Config{}
	for _, target := range []*int{
		&cfg.MaxFindings,
		&cfg.MaxBaselined,
		&cfg.MaxSecretBytes,
		&cfg.ByteBudget,
		&cfg.BatchLimit,
	} {
		value, ok := reader.int()
		if !ok {
			return ErrCorruptSnapshot
		}
		*target = value
	}
	if !validConfig(cfg) {
		return ErrCorruptSnapshot
	}

	generation, ok := reader.uint()
	if !ok || generation == 0 {
		return ErrCorruptSnapshot
	}
	seq, ok := reader.uint()
	if !ok {
		return ErrCorruptSnapshot
	}

	stats := Stats{}
	for _, target := range []*int{
		&stats.Findings,
		&stats.Recorded,
		&stats.Created,
		&stats.Duplicates,
		&stats.Baselined,
		&stats.Unbaselined,
		&stats.Rejected,
		&stats.Batches,
		&stats.Detectors,
		&stats.Bytes,
	} {
		value, ok := reader.int()
		if !ok {
			return ErrCorruptSnapshot
		}
		*target = value
	}
	statsGeneration, ok := reader.uint()
	if !ok {
		return ErrCorruptSnapshot
	}
	stats.Generation = statsGeneration

	mark := Watermark{}
	markGeneration, ok := reader.uint()
	if !ok {
		return ErrCorruptSnapshot
	}
	mark.Generation = markGeneration
	for _, target := range []*int{&mark.Findings, &mark.Detectors, &mark.Baselined, &mark.Bytes} {
		value, ok := reader.int()
		if !ok {
			return ErrCorruptSnapshot
		}
		*target = value
	}
	markedValue, ok := reader.int()
	if !ok || markedValue < 0 || markedValue > 1 {
		return ErrCorruptSnapshot
	}
	marked := markedValue == 1
	if marked && mark.Generation > generation {
		return ErrCorruptSnapshot
	}

	count, ok := reader.int()
	if !ok || count < 0 {
		return ErrCorruptSnapshot
	}
	records := make([]findingRecord, 0, count)
	findings := make(map[string]int, count)
	dedup := make(map[findingKey]int, count)
	detectors := make(map[string]*detectorGroup)
	severities := make(map[string]int)
	bytesRetained := 0
	baselined := 0
	duplicateEvents := 0
	for i := 0; i < count; i++ {
		var record findingRecord
		for _, target := range []*string{
			&record.id,
			&record.detector,
			&record.location,
			&record.digest,
			&record.severity,
		} {
			value, ok := reader.string()
			if !ok {
				return ErrCorruptSnapshot
			}
			*target = value
		}
		statusValue, ok := reader.int()
		if !ok || statusValue < 0 || statusValue > 1 {
			return ErrCorruptSnapshot
		}
		if statusValue == 1 {
			record.status = StatusBaselined
		} else {
			record.status = StatusPending
		}
		hits, ok := reader.int()
		if !ok || hits < 1 {
			return ErrCorruptSnapshot
		}
		record.hits = hits
		materialBytes, ok := reader.int()
		if !ok || materialBytes < 1 {
			return ErrCorruptSnapshot
		}
		record.bytes = materialBytes

		if record.id == "" || record.detector == "" || record.location == "" ||
			record.digest == "" || record.severity == "" {
			return ErrCorruptSnapshot
		}
		if _, exists := findings[record.id]; exists {
			return ErrCorruptSnapshot
		}
		key := findingKey{record.detector, record.location, record.digest}
		if _, exists := dedup[key]; exists {
			return ErrCorruptSnapshot
		}
		if bytesRetained > math.MaxInt-materialBytes {
			return ErrCorruptSnapshot
		}
		bytesRetained += materialBytes
		if hits-1 > math.MaxInt-duplicateEvents {
			return ErrCorruptSnapshot
		}
		duplicateEvents += hits - 1
		group := detectors[record.detector]
		if group == nil {
			group = &detectorGroup{detector: record.detector}
			detectors[record.detector] = group
		}
		group.findings++
		group.bytes += materialBytes
		if record.status == StatusBaselined {
			group.baselined++
			baselined++
		} else {
			group.pending++
		}
		severities[record.severity]++
		record.group = group
		findings[record.id] = i
		dedup[key] = i
		records = append(records, record)
	}
	if reader.off != len(reader.data) {
		return ErrCorruptSnapshot
	}

	if stats.Findings != len(records) ||
		stats.Created != len(records) ||
		stats.Recorded != stats.Created+stats.Duplicates ||
		stats.Duplicates != duplicateEvents ||
		stats.Bytes != bytesRetained ||
		stats.Detectors != len(detectors) ||
		stats.Baselined-stats.Unbaselined != baselined ||
		stats.Baselined < baselined ||
		stats.Unbaselined < 0 ||
		stats.Rejected < 0 ||
		stats.Batches < 0 ||
		stats.Generation != generation ||
		seq != uint64(count) ||
		mark.Findings < 0 || mark.Detectors < 0 || mark.Baselined < 0 || mark.Bytes < 0 {
		return ErrCorruptSnapshot
	}

	b.mu.Lock()
	b.cfg = cfg
	b.generation = generation
	b.seq = seq
	b.records = records
	b.findings = findings
	b.dedup = dedup
	b.detectors = detectors
	b.severities = severities
	b.bytes = bytesRetained
	b.baselined = baselined
	b.stats = stats
	b.mark = mark
	b.marked = marked
	b.mu.Unlock()
	return nil
}
