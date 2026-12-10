package task

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the DLP finding ledger.
var (
	ErrInvalidInput    = errors.New("invalid input")
	ErrFindingQuota    = errors.New("finding quota exhausted")
	ErrRuleQuota       = errors.New("rule quota exhausted")
	ErrEvidenceBudget  = errors.New("evidence budget exhausted")
	ErrFindingMissing  = errors.New("finding not tracked")
	ErrAlreadyDisposed = errors.New("finding already disposed")
	ErrNotDisposed     = errors.New("finding not disposed")
	ErrCorruptSnapshot = errors.New("malformed snapshot")
)

// Lifecycle states of one DLP finding.
const (
	StatusOpen     = "open"
	StatusDisposed = "disposed"
)

const (
	snapshotMagic   = "gsb-dlp-finding-ledger-v1"
	snapshotVersion = uint16(1)
)

// Config bounds one DLP finding ledger instance.
type Config struct {
	MaxFindings      int
	MaxRules         int
	MaxEvidenceBytes int
	BatchLimit       int
	RetainDisposed   int
	ByteBudget       int
}

// Stats counts the activity of one DLP finding ledger instance.
type Stats struct {
	Findings   int
	Ingested   int
	Created    int
	Duplicates int
	Disposed   int
	Reinstated int
	Purged     int
	Restored   int
	Batches    int
	Rules      int
	Bytes      int
	Generation uint64
}

// FindingInput is one sensitive-data finding reported by a DLP sensor.
type FindingInput struct {
	Rule      string
	DataClass string
	Resource  string
	Location  string
	Severity  string
	Evidence  []byte
}

// Receipt is the disposition of one reported finding.
type Receipt struct {
	FindingID string
	Duplicate bool
	Hits      int
	Status    string
	Rules     int
	Bytes     int
}

// BatchResult summarises one batch ingest.
type BatchResult struct {
	Submitted  int
	Created    int
	Duplicates int
	Rejected   int
	Findings   int
	Receipts   []Receipt
}

// DispositionResult is the outcome of one dispose or reinstate request.
type DispositionResult struct {
	FindingID   string
	Status      string
	Disposed    bool
	Reinstated  bool
	Disposition string
	Hits        int
	Bytes       int
}

// Finding is the externally visible shape of one tracked finding.
type Finding struct {
	ID          string
	Rule        string
	DataClass   string
	Resource    string
	Location    string
	Severity    string
	Status      string
	Disposition string
	Hits        int
	Bytes       int
}

// PurgeResult reports how much one cleanup removed.
type PurgeResult struct {
	Dropped int
	Bytes   int
	Rules   int
}

// RuleBucket is the visible aggregate of one rule group in the rule index.
type RuleBucket struct {
	Rule     string
	Findings int
	Open     int
	Disposed int
	Bytes    int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Findings   int
	Rules      int
	Bytes      int
}

// sourceKey is the exact identity used for deduplication. Keeping the three
// fields separate prevents separator or escaping collisions.
type sourceKey struct {
	rule     string
	resource string
	location string
}

// findingRecord is the private state of one tracked finding.
type findingRecord struct {
	id          string
	key         sourceKey
	dataClass   string
	severity    string
	disposed    bool
	disposition string
	hits        int
	bytes       int
	seq         uint64
	disposedSeq uint64
	rulePrev    *findingRecord
	ruleNext    *findingRecord
	disposePrev *findingRecord
	disposeNext *findingRecord
}

// ruleGroup keeps aggregate counters and an intrusive list of its findings.
// The list allows a whole rule to be removed without a second member map.
type ruleGroup struct {
	rule     string
	head     *findingRecord
	tail     *findingRecord
	findings int
	open     int
	disposed int
	bytes    int
}

// DLPFindingLedger keeps tracked findings, the rule index that groups them and
// one shared evidence budget.
type DLPFindingLedger struct {
	mu              sync.Mutex
	cfg             Config
	generation      uint64
	seq             uint64
	disposeSeq      uint64
	usedBytes       int
	openCount       int
	disposedCount   int
	findings        map[string]*findingRecord
	sources         map[sourceKey]*findingRecord
	byRule          map[string]*ruleGroup
	severityCounts  map[string]int
	dataClassCounts map[string]int
	disposedHead    *findingRecord
	disposedTail    *findingRecord
	stats           Stats
	mark            Watermark
	marked          bool
}

// NewDLPFindingLedger builds an empty ledger with the given bounds.
func NewDLPFindingLedger(cfg Config) *DLPFindingLedger {
	return &DLPFindingLedger{
		cfg:             cfg,
		generation:      1,
		findings:        make(map[string]*findingRecord),
		sources:         make(map[sourceKey]*findingRecord),
		byRule:          make(map[string]*ruleGroup),
		severityCounts:  make(map[string]int),
		dataClassCounts: make(map[string]int),
		stats:           Stats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxFindings > 0 &&
		cfg.MaxRules > 0 &&
		cfg.MaxEvidenceBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.RetainDisposed > 0 &&
		cfg.ByteBudget > 0
}

func validFindingInput(in FindingInput) bool {
	return in.Rule != "" &&
		in.DataClass != "" &&
		in.Resource != "" &&
		in.Location != "" &&
		in.Severity != ""
}

func statusOf(rec *findingRecord) string {
	if rec.disposed {
		return StatusDisposed
	}
	return StatusOpen
}

func findingView(rec *findingRecord) Finding {
	return Finding{
		ID:          rec.id,
		Rule:        rec.key.rule,
		DataClass:   rec.dataClass,
		Resource:    rec.key.resource,
		Location:    rec.key.location,
		Severity:    rec.severity,
		Status:      statusOf(rec),
		Disposition: rec.disposition,
		Hits:        rec.hits,
		Bytes:       rec.bytes,
	}
}

func corruptSnapshot(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorruptSnapshot, fmt.Sprintf(format, args...))
}

// Config returns the bounds the instance was built with.
func (l *DLPFindingLedger) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds after validating them.
func (l *DLPFindingLedger) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	return nil
}

// Ingest records one reported finding, folding repeat sightings of the same
// rule, resource and location into the already tracked one.
func (l *DLPFindingLedger) Ingest(in FindingInput) (Receipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ingestLocked(in)
}

func (l *DLPFindingLedger) ingestLocked(in FindingInput) (Receipt, error) {
	if !validConfig(l.cfg) {
		return Receipt{}, ErrInvalidInput
	}
	if !validFindingInput(in) || len(in.Evidence) > l.cfg.MaxEvidenceBytes {
		return Receipt{}, ErrInvalidInput
	}

	key := sourceKey{rule: in.Rule, resource: in.Resource, location: in.Location}
	if rec := l.sources[key]; rec != nil {
		rec.hits++
		l.stats.Ingested++
		l.stats.Duplicates++
		return Receipt{
			FindingID: rec.id,
			Duplicate: true,
			Hits:      rec.hits,
			Status:    statusOf(rec),
			Rules:     len(l.byRule),
			Bytes:     rec.bytes,
		}, nil
	}

	if len(l.findings) >= l.cfg.MaxFindings {
		return Receipt{}, ErrFindingQuota
	}

	group := l.byRule[key.rule]
	if group == nil && len(l.byRule) >= l.cfg.MaxRules {
		return Receipt{}, ErrRuleQuota
	}

	evidenceBytes := len(in.Evidence)
	if l.usedBytes+evidenceBytes > l.cfg.ByteBudget {
		return Receipt{}, ErrEvidenceBudget
	}

	l.seq++
	rec := &findingRecord{
		id:        "F-" + strconv.FormatUint(l.seq, 10),
		key:       key,
		dataClass: in.DataClass,
		severity:  in.Severity,
		hits:      1,
		bytes:     evidenceBytes,
		seq:       l.seq,
	}

	l.findings[rec.id] = rec
	l.sources[key] = rec
	if group == nil {
		group = &ruleGroup{rule: key.rule}
		l.byRule[key.rule] = group
	}
	l.appendRuleLocked(group, rec)
	l.severityCounts[rec.severity]++
	l.dataClassCounts[rec.dataClass]++

	l.openCount++
	l.usedBytes += evidenceBytes
	l.stats.Ingested++
	l.stats.Created++
	l.syncStatsLocked()

	return Receipt{
		FindingID: rec.id,
		Hits:      1,
		Status:    StatusOpen,
		Rules:     len(l.byRule),
		Bytes:     rec.bytes,
	}, nil
}

// IngestBatch records a run of reported findings in one call. The batch size is
// a hard call-level bound. Item-level failures are counted in Rejected and do
// not undo items accepted earlier in the same batch.
func (l *DLPFindingLedger) IngestBatch(items []FindingInput) (BatchResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validConfig(l.cfg) || len(items) > l.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}

	l.stats.Batches++
	result := BatchResult{
		Submitted: len(items),
		Receipts:  make([]Receipt, 0, len(items)),
	}

	for _, in := range items {
		receipt, err := l.ingestLocked(in)
		if err != nil {
			result.Rejected++
			result.Receipts = append(result.Receipts, Receipt{})
			continue
		}
		result.Receipts = append(result.Receipts, receipt)
		if receipt.Duplicate {
			result.Duplicates++
		} else {
			result.Created++
		}
	}

	result.Findings = len(l.findings)
	return result, nil
}

// Dispose marks one open finding as disposed with the given disposition code.
func (l *DLPFindingLedger) Dispose(findingID, disposition string) (DispositionResult, error) {
	if findingID == "" || disposition == "" {
		return DispositionResult{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.findings[findingID]
	if rec == nil {
		return DispositionResult{}, ErrFindingMissing
	}
	if rec.disposed {
		return DispositionResult{}, ErrAlreadyDisposed
	}

	rec.disposed = true
	rec.disposition = disposition
	l.disposeSeq++
	rec.disposedSeq = l.disposeSeq

	if group := l.byRule[rec.key.rule]; group != nil {
		group.open--
		group.disposed++
	}
	l.openCount--
	l.disposedCount++
	l.appendDisposedLocked(rec)
	l.stats.Disposed++

	return DispositionResult{
		FindingID:   rec.id,
		Status:      StatusDisposed,
		Disposed:    true,
		Disposition: rec.disposition,
		Hits:        rec.hits,
		Bytes:       rec.bytes,
	}, nil
}

// Reinstate marks one disposed finding as open again.
func (l *DLPFindingLedger) Reinstate(findingID string) (DispositionResult, error) {
	if findingID == "" {
		return DispositionResult{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.findings[findingID]
	if rec == nil {
		return DispositionResult{}, ErrFindingMissing
	}
	if !rec.disposed {
		return DispositionResult{}, ErrNotDisposed
	}

	l.removeDisposedLocked(rec)
	rec.disposed = false
	rec.disposition = ""
	rec.disposedSeq = 0

	if group := l.byRule[rec.key.rule]; group != nil {
		group.open++
		group.disposed--
	}
	l.disposedCount--
	l.openCount++
	l.stats.Reinstated++

	return DispositionResult{
		FindingID:   rec.id,
		Status:      StatusOpen,
		Reinstated:  true,
		Disposition: "",
		Hits:        rec.hits,
		Bytes:       rec.bytes,
	}, nil
}

// PurgeDisposed drops the oldest disposed findings beyond the retention count.
func (l *DLPFindingLedger) PurgeDisposed(keep int) (PurgeResult, error) {
	if keep < 0 {
		return PurgeResult{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if !validConfig(l.cfg) {
		return PurgeResult{}, ErrInvalidInput
	}

	result := PurgeResult{}
	for l.disposedCount > keep && l.disposedHead != nil {
		rec := l.disposedHead
		result.Dropped++
		result.Bytes += rec.bytes
		l.removeRecordLocked(rec)
	}

	l.stats.Purged += result.Dropped
	result.Rules = len(l.byRule)
	return result, nil
}

// DropRule drops every finding tracked under one rule.
func (l *DLPFindingLedger) DropRule(rule string) (PurgeResult, error) {
	if rule == "" {
		return PurgeResult{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	group := l.byRule[rule]
	if group == nil {
		return PurgeResult{}, ErrFindingMissing
	}

	result := PurgeResult{}
	for rec := group.head; rec != nil; {
		next := rec.ruleNext
		result.Dropped++
		result.Bytes += rec.bytes
		l.removeRecordLocked(rec)
		rec = next
	}

	l.stats.Purged += result.Dropped
	result.Rules = len(l.byRule)
	return result, nil
}

// Finding reports one tracked finding by identifier.
func (l *DLPFindingLedger) Finding(findingID string) (Finding, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.findings[findingID]
	if rec == nil {
		return Finding{}, false
	}
	return findingView(rec), true
}

// FindingIDs reports the tracked finding identifiers in lexical order.
func (l *DLPFindingLedger) FindingIDs() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	ids := make([]string, 0, len(l.findings))
	for id := range l.findings {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Lookup reports the finding folded from one rule, resource and location.
func (l *DLPFindingLedger) Lookup(rule, resource, location string) (Finding, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.sources[sourceKey{rule: rule, resource: resource, location: location}]
	if rec == nil {
		return Finding{}, false
	}
	return findingView(rec), true
}

// RuleBucket reports the index aggregate of one rule.
func (l *DLPFindingLedger) RuleBucket(rule string) (RuleBucket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	group := l.byRule[rule]
	if group == nil {
		return RuleBucket{}, false
	}
	return RuleBucket{
		Rule:     group.rule,
		Findings: group.findings,
		Open:     group.open,
		Disposed: group.disposed,
		Bytes:    group.bytes,
	}, true
}

// Rules reports the rule names present in the index in lexical order.
func (l *DLPFindingLedger) Rules() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	rules := make([]string, 0, len(l.byRule))
	for rule := range l.byRule {
		rules = append(rules, rule)
	}
	sort.Strings(rules)
	return rules
}

// SeverityCount reports how many tracked findings carry one severity.
func (l *DLPFindingLedger) SeverityCount(severity string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.severityCounts[severity]
}

// DataClassCount reports how many tracked findings carry one data class.
func (l *DLPFindingLedger) DataClassCount(dataClass string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dataClassCounts[dataClass]
}

// OpenCount reports how many tracked findings are open.
func (l *DLPFindingLedger) OpenCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.openCount
}

// DisposedCount reports how many tracked findings are disposed.
func (l *DLPFindingLedger) DisposedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.disposedCount
}

// Bytes reports the retained evidence bytes of the instance.
func (l *DLPFindingLedger) Bytes() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.usedBytes
}

// Budget reports the current evidence byte budget.
func (l *DLPFindingLedger) Budget() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg.ByteBudget
}

// SetBudget replaces the evidence byte budget after validating it.
func (l *DLPFindingLedger) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg.ByteBudget = bytes
	return nil
}

// SetRetention replaces the disposed finding retention count after validating
// it.
func (l *DLPFindingLedger) SetRetention(keep int) error {
	if keep <= 0 {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg.RetainDisposed = keep
	return nil
}

// Checkpoint advances the instance generation and returns the new marker.
func (l *DLPFindingLedger) Checkpoint() (Watermark, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.generation++
	l.syncStatsLocked()
	l.mark = Watermark{
		Generation: l.generation,
		Findings:   len(l.findings),
		Rules:      len(l.byRule),
		Bytes:      l.usedBytes,
	}
	l.marked = true
	return l.mark, nil
}

// Watermark reports the current checkpoint marker.
func (l *DLPFindingLedger) Watermark() (Watermark, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mark, l.marked
}

// Generation reports the current checkpoint generation.
func (l *DLPFindingLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Stats reports the counters of the instance.
func (l *DLPFindingLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.syncStatsLocked()
	return l.stats
}

func (l *DLPFindingLedger) syncStatsLocked() {
	l.stats.Findings = len(l.findings)
	l.stats.Rules = len(l.byRule)
	l.stats.Bytes = l.usedBytes
	l.stats.Generation = l.generation
}

func (l *DLPFindingLedger) appendRuleLocked(group *ruleGroup, rec *findingRecord) {
	rec.rulePrev = group.tail
	rec.ruleNext = nil
	if group.tail != nil {
		group.tail.ruleNext = rec
	} else {
		group.head = rec
	}
	group.tail = rec

	group.findings++
	group.bytes += rec.bytes
	if rec.disposed {
		group.disposed++
	} else {
		group.open++
	}
}

func (l *DLPFindingLedger) unlinkRuleLocked(rec *findingRecord) {
	group := l.byRule[rec.key.rule]
	if group == nil {
		return
	}

	if rec.rulePrev != nil {
		rec.rulePrev.ruleNext = rec.ruleNext
	} else if group.head == rec {
		group.head = rec.ruleNext
	}
	if rec.ruleNext != nil {
		rec.ruleNext.rulePrev = rec.rulePrev
	} else if group.tail == rec {
		group.tail = rec.rulePrev
	}
	rec.rulePrev = nil
	rec.ruleNext = nil

	group.findings--
	group.bytes -= rec.bytes
	if rec.disposed {
		group.disposed--
	} else {
		group.open--
	}

	if group.findings == 0 {
		delete(l.byRule, rec.key.rule)
	}
}

func (l *DLPFindingLedger) appendDisposedLocked(rec *findingRecord) {
	rec.disposePrev = l.disposedTail
	rec.disposeNext = nil
	if l.disposedTail != nil {
		l.disposedTail.disposeNext = rec
	} else {
		l.disposedHead = rec
	}
	l.disposedTail = rec
}

func (l *DLPFindingLedger) removeDisposedLocked(rec *findingRecord) {
	if rec.disposePrev != nil {
		rec.disposePrev.disposeNext = rec.disposeNext
	} else if l.disposedHead == rec {
		l.disposedHead = rec.disposeNext
	}
	if rec.disposeNext != nil {
		rec.disposeNext.disposePrev = rec.disposePrev
	} else if l.disposedTail == rec {
		l.disposedTail = rec.disposePrev
	}
	rec.disposePrev = nil
	rec.disposeNext = nil
}

func (l *DLPFindingLedger) removeRecordLocked(rec *findingRecord) {
	delete(l.findings, rec.id)
	delete(l.sources, rec.key)

	if rec.disposed {
		l.removeDisposedLocked(rec)
		l.disposedCount--
	} else {
		l.openCount--
	}

	l.unlinkRuleLocked(rec)

	if count := l.severityCounts[rec.severity]; count <= 1 {
		delete(l.severityCounts, rec.severity)
	} else {
		l.severityCounts[rec.severity] = count - 1
	}
	if count := l.dataClassCounts[rec.dataClass]; count <= 1 {
		delete(l.dataClassCounts, rec.dataClass)
	} else {
		l.dataClassCounts[rec.dataClass] = count - 1
	}

	l.usedBytes -= rec.bytes
	l.syncStatsLocked()
}

type snapshotFinding struct {
	ID          string
	Rule        string
	DataClass   string
	Resource    string
	Location    string
	Severity    string
	Disposed    bool
	Disposition string
	Hits        int
	Bytes       int
	Seq         uint64
	DisposedSeq uint64
}

type snapshotFile struct {
	Config     Config
	Generation uint64
	Seq        uint64
	DisposeSeq uint64
	Stats      Stats
	Mark       Watermark
	Marked     bool
	Findings   []snapshotFinding
}

// Snapshot exports an opaque copy of the whole instance.
func (l *DLPFindingLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.syncStatsLocked()
	dto := snapshotFile{
		Config:     l.cfg,
		Generation: l.generation,
		Seq:        l.seq,
		DisposeSeq: l.disposeSeq,
		Stats:      l.stats,
		Mark:       l.mark,
		Marked:     l.marked,
		Findings:   make([]snapshotFinding, 0, len(l.findings)),
	}

	records := make([]*findingRecord, 0, len(l.findings))
	for _, rec := range l.findings {
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].seq < records[j].seq })

	for _, rec := range records {
		dto.Findings = append(dto.Findings, snapshotFinding{
			ID:          rec.id,
			Rule:        rec.key.rule,
			DataClass:   rec.dataClass,
			Resource:    rec.key.resource,
			Location:    rec.key.location,
			Severity:    rec.severity,
			Disposed:    rec.disposed,
			Disposition: rec.disposition,
			Hits:        rec.hits,
			Bytes:       rec.bytes,
			Seq:         rec.seq,
			DisposedSeq: rec.disposedSeq,
		})
	}

	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(&dto); err != nil {
		return nil, err
	}
	bodyBytes := body.Bytes()

	header := make([]byte, snapshotHeaderSize)
	copy(header, snapshotMagic)
	magicLength := len(snapshotMagic)
	binary.BigEndian.PutUint16(header[magicLength:magicLength+2], snapshotVersion)
	binary.BigEndian.PutUint32(header[magicLength+2:magicLength+6], uint32(len(bodyBytes)))
	binary.BigEndian.PutUint32(header[magicLength+6:magicLength+10], crc32.ChecksumIEEE(bodyBytes))

	out := make([]byte, 0, snapshotHeaderSize+len(bodyBytes))
	out = append(out, header...)
	out = append(out, bodyBytes...)
	return out, nil
}

const snapshotHeaderSize = len(snapshotMagic) + 10

// Restore replaces the instance state with a snapshot. The snapshot is decoded
// and rebuilt outside the live lock; any validation failure leaves the current
// ledger untouched.
func (l *DLPFindingLedger) Restore(data []byte) error {
	dto, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	restored, err := buildRestoredLedger(dto)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.cfg = restored.cfg
	l.generation = restored.generation
	l.seq = restored.seq
	l.disposeSeq = restored.disposeSeq
	l.usedBytes = restored.usedBytes
	l.openCount = restored.openCount
	l.disposedCount = restored.disposedCount
	l.findings = restored.findings
	l.sources = restored.sources
	l.byRule = restored.byRule
	l.severityCounts = restored.severityCounts
	l.dataClassCounts = restored.dataClassCounts
	l.disposedHead = restored.disposedHead
	l.disposedTail = restored.disposedTail
	l.stats = restored.stats
	l.mark = restored.mark
	l.marked = restored.marked
	return nil
}

func decodeSnapshot(data []byte) (*snapshotFile, error) {
	magicLength := len(snapshotMagic)
	if len(data) < snapshotHeaderSize || string(data[:magicLength]) != snapshotMagic {
		return nil, corruptSnapshot("bad magic or length")
	}

	version := binary.BigEndian.Uint16(data[magicLength : magicLength+2])
	bodyLength := int(binary.BigEndian.Uint32(data[magicLength+2 : magicLength+6]))
	expectedCRC := binary.BigEndian.Uint32(data[magicLength+6 : magicLength+10])

	if version != snapshotVersion || snapshotHeaderSize+bodyLength != len(data) {
		return nil, corruptSnapshot("unsupported snapshot framing")
	}

	body := data[snapshotHeaderSize:]
	if crc32.ChecksumIEEE(body) != expectedCRC {
		return nil, corruptSnapshot("checksum mismatch")
	}

	var dto snapshotFile
	if err := gob.NewDecoder(bytes.NewReader(body)).Decode(&dto); err != nil {
		return nil, corruptSnapshot("decode failed: %v", err)
	}
	return &dto, nil
}

func buildRestoredLedger(dto *snapshotFile) (*DLPFindingLedger, error) {
	if !validConfig(dto.Config) {
		return nil, corruptSnapshot("invalid configuration")
	}
	if dto.Generation == 0 {
		return nil, corruptSnapshot("invalid generation")
	}
	if dto.Stats.Generation != dto.Generation {
		return nil, corruptSnapshot("generation accounting mismatch")
	}
	if dto.Stats.Findings != len(dto.Findings) {
		return nil, corruptSnapshot("finding count mismatch")
	}
	if dto.Stats.Created < 0 || dto.Stats.Purged < 0 || dto.Stats.Created-dto.Stats.Purged != len(dto.Findings) {
		return nil, corruptSnapshot("created or purged accounting mismatch")
	}
	if dto.Stats.Ingested != dto.Stats.Created+dto.Stats.Duplicates {
		return nil, corruptSnapshot("ingest accounting mismatch")
	}
	if dto.Marked && dto.Mark.Generation != dto.Generation {
		return nil, corruptSnapshot("checkpoint generation mismatch")
	}

	l := &DLPFindingLedger{
		cfg:             dto.Config,
		generation:      dto.Generation,
		seq:             dto.Seq,
		disposeSeq:      dto.DisposeSeq,
		findings:        make(map[string]*findingRecord, len(dto.Findings)),
		sources:         make(map[sourceKey]*findingRecord, len(dto.Findings)),
		byRule:          make(map[string]*ruleGroup),
		severityCounts:  make(map[string]int),
		dataClassCounts: make(map[string]int),
		stats:           dto.Stats,
		mark:            dto.Mark,
		marked:          dto.Marked,
	}

	seenIDs := make(map[string]struct{}, len(dto.Findings))
	seenKeys := make(map[sourceKey]struct{}, len(dto.Findings))
	seenDisposeSeq := make(map[uint64]struct{})
	disposedRecords := make([]*findingRecord, 0)
	totalBytes := 0
	openCount := 0
	disposedCount := 0
	maxSeq := uint64(0)
	maxDisposeSeq := uint64(0)

	for _, item := range dto.Findings {
		if item.ID == "" || item.Rule == "" || item.DataClass == "" || item.Resource == "" || item.Location == "" || item.Severity == "" {
			return nil, corruptSnapshot("empty finding field")
		}
		if item.Hits < 1 || item.Bytes < 0 || item.Bytes > dto.Config.MaxEvidenceBytes || item.Seq == 0 || item.Seq > dto.Seq {
			return nil, corruptSnapshot("invalid finding %q", item.ID)
		}

		key := sourceKey{rule: item.Rule, resource: item.Resource, location: item.Location}
		if _, exists := seenIDs[item.ID]; exists {
			return nil, corruptSnapshot("duplicate finding id %q", item.ID)
		}
		if _, exists := seenKeys[key]; exists {
			return nil, corruptSnapshot("duplicate source key %q", item.ID)
		}
		seenIDs[item.ID] = struct{}{}
		seenKeys[key] = struct{}{}

		if item.Seq > maxSeq {
			maxSeq = item.Seq
		}

		rec := &findingRecord{
			id:          item.ID,
			key:         key,
			dataClass:   item.DataClass,
			severity:    item.Severity,
			disposed:    item.Disposed,
			disposition: item.Disposition,
			hits:        item.Hits,
			bytes:       item.Bytes,
			seq:         item.Seq,
			disposedSeq: item.DisposedSeq,
		}

		if item.Disposed {
			if item.Disposition == "" || item.DisposedSeq == 0 || item.DisposedSeq > dto.DisposeSeq {
				return nil, corruptSnapshot("invalid disposed state for %q", item.ID)
			}
			if _, exists := seenDisposeSeq[item.DisposedSeq]; exists {
				return nil, corruptSnapshot("duplicate disposition sequence %d", item.DisposedSeq)
			}
			seenDisposeSeq[item.DisposedSeq] = struct{}{}
			if item.DisposedSeq > maxDisposeSeq {
				maxDisposeSeq = item.DisposedSeq
			}
			disposedCount++
			disposedRecords = append(disposedRecords, rec)
		} else if item.Disposition != "" || item.DisposedSeq != 0 {
			return nil, corruptSnapshot("open finding carries disposition state for %q", item.ID)
		} else {
			openCount++
		}

		l.findings[rec.id] = rec
		l.sources[key] = rec
		group := l.byRule[key.rule]
		if group == nil {
			group = &ruleGroup{rule: key.rule}
			l.byRule[key.rule] = group
		}
		l.appendRuleLocked(group, rec)
		l.severityCounts[rec.severity]++
		l.dataClassCounts[rec.dataClass]++
		totalBytes += rec.bytes
	}

	if maxSeq > dto.Seq || maxDisposeSeq > dto.DisposeSeq {
		return nil, corruptSnapshot("sequence progress mismatch")
	}
	if totalBytes != dto.Stats.Bytes {
		return nil, corruptSnapshot("evidence byte accounting mismatch")
	}
	if len(l.byRule) != dto.Stats.Rules {
		return nil, corruptSnapshot("rule index accounting mismatch")
	}
	if openCount+disposedCount != len(dto.Findings) {
		return nil, corruptSnapshot("lifecycle count mismatch")
	}

	sort.Slice(disposedRecords, func(i, j int) bool {
		return disposedRecords[i].disposedSeq < disposedRecords[j].disposedSeq
	})
	for _, rec := range disposedRecords {
		l.appendDisposedLocked(rec)
	}

	l.usedBytes = totalBytes
	l.openCount = openCount
	l.disposedCount = disposedCount
	l.syncStatsLocked()
	l.stats.Restored++
	return l, nil
}
