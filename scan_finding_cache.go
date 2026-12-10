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

// Errors reported by the scan finding cache.
var (
	ErrInvalidInput    = errors.New("invalid input")
	ErrFindingQuota    = errors.New("finding quota exhausted")
	ErrRuleQuota       = errors.New("rule quota exhausted")
	ErrEvidenceBudget  = errors.New("evidence budget exhausted")
	ErrFindingMissing  = errors.New("finding not tracked")
	ErrAlreadyClosed   = errors.New("finding already closed")
	ErrNotClosed       = errors.New("finding not closed")
	ErrCorruptSnapshot = errors.New("malformed snapshot")
)

// Lifecycle states of one finding.
const (
	StatusOpen   = "open"
	StatusClosed = "closed"
)

const (
	snapshotMagic      = "gsb-fc01"
	snapshotVersion    = uint16(1)
	snapshotHeaderSize = 18
)

// Config bounds one scan finding cache instance.
type Config struct {
	MaxFindings      int
	MaxRules         int
	MaxEvidenceBytes int
	BatchLimit       int
	RetainClosed     int
	ByteBudget       int
}

// Stats counts the activity of one scan finding cache instance.
type Stats struct {
	Findings   int
	Ingested   int
	Created    int
	Duplicates int
	Closed     int
	Reopened   int
	Purged     int
	Restored   int
	Batches    int
	Rules      int
	Bytes      int
	Generation uint64
}

// FindingInput is one finding reported by a scan agent.
type FindingInput struct {
	Rule     string
	Resource string
	Location string
	Severity string
	Evidence []byte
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

// Closure is the disposition of one close or reopen request.
type Closure struct {
	FindingID string
	Status    string
	Closed    bool
	Reopened  bool
	Hits      int
	Bytes     int
}

// Finding is the externally visible shape of one tracked finding.
type Finding struct {
	ID       string
	Rule     string
	Resource string
	Location string
	Severity string
	Status   string
	Hits     int
	Bytes    int
}

// PurgeResult reports how much one cleanup removed.
type PurgeResult struct {
	Dropped int
	Bytes   int
	Rules   int
}

// RuleBucket is the visible aggregate of one rule group in the dedup index.
type RuleBucket struct {
	Rule     string
	Findings int
	Open     int
	Closed   int
	Bytes    int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Findings   int
	Rules      int
	Bytes      int
}

// sourceKey is the exact identity used for deduplication. The three fields are
// kept separate so no separator or escaping scheme can make distinct sources
// collide.
type sourceKey struct {
	rule     string
	resource string
	location string
}

// findingRecord is the private state of one tracked finding.
type findingRecord struct {
	id       string
	key      sourceKey
	severity string
	closed   bool
	hits     int
	bytes    int
	seq      uint64
	closeSeq uint64

	rulePrev  *findingRecord
	ruleNext  *findingRecord
	closePrev *findingRecord
	closeNext *findingRecord
}

// ruleGroup keeps both the aggregate and a linked list of its findings. The
// linked list avoids a second per-finding map while still allowing the whole
// group to be removed in one pass.
type ruleGroup struct {
	rule     string
	head     *findingRecord
	tail     *findingRecord
	findings int
	open     int
	closed   int
	bytes    int
}

// ScanFindingCache keeps tracked findings, the dedup index that folds repeat
// sightings and one shared evidence budget.
type ScanFindingCache struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	seq        uint64
	closeSeq   uint64

	findings   map[string]*findingRecord
	sources    map[sourceKey]*findingRecord
	byRule     map[string]*ruleGroup
	bySeverity map[string]int

	closedHead  *findingRecord
	closedTail  *findingRecord
	closedCount int
	openCount   int

	stats  Stats
	mark   Watermark
	marked bool
}

// NewScanFindingCache builds an empty cache with the given bounds.
func NewScanFindingCache(cfg Config) *ScanFindingCache {
	return &ScanFindingCache{
		cfg:        cfg,
		generation: 1,
		findings:   make(map[string]*findingRecord),
		sources:    make(map[sourceKey]*findingRecord),
		byRule:     make(map[string]*ruleGroup),
		bySeverity: make(map[string]int),
		stats:      Stats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxFindings > 0 &&
		cfg.MaxRules > 0 &&
		cfg.MaxEvidenceBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.RetainClosed > 0 &&
		cfg.ByteBudget > 0
}

func validInput(in FindingInput) bool {
	return in.Rule != "" && in.Resource != "" && in.Location != "" && in.Severity != ""
}

func statusOf(rec *findingRecord) string {
	if rec.closed {
		return StatusClosed
	}
	return StatusOpen
}

func findingView(rec *findingRecord) Finding {
	return Finding{
		ID:       rec.id,
		Rule:     rec.key.rule,
		Resource: rec.key.resource,
		Location: rec.key.location,
		Severity: rec.severity,
		Status:   statusOf(rec),
		Hits:     rec.hits,
		Bytes:    rec.bytes,
	}
}

// Config returns the bounds the instance was built with.
func (c *ScanFindingCache) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds after validating them.
func (c *ScanFindingCache) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// Ingest records one reported finding, folding repeat sightings of the same
// rule, resource and location into the already tracked one.
func (c *ScanFindingCache) Ingest(in FindingInput) (Receipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ingestLocked(in)
}

func (c *ScanFindingCache) ingestLocked(in FindingInput) (Receipt, error) {
	if !validConfig(c.cfg) {
		return Receipt{}, ErrInvalidInput
	}
	if !validInput(in) || len(in.Evidence) > c.cfg.MaxEvidenceBytes {
		return Receipt{}, ErrInvalidInput
	}

	key := sourceKey{rule: in.Rule, resource: in.Resource, location: in.Location}
	if rec := c.sources[key]; rec != nil {
		rec.hits++
		c.stats.Ingested++
		c.stats.Duplicates++
		return Receipt{
			FindingID: rec.id,
			Duplicate: true,
			Hits:      rec.hits,
			Status:    statusOf(rec),
			Rules:     len(c.byRule),
			Bytes:     rec.bytes,
		}, nil
	}

	if len(c.findings) >= c.cfg.MaxFindings {
		return Receipt{}, ErrFindingQuota
	}
	if c.byRule[in.Rule] == nil && len(c.byRule) >= c.cfg.MaxRules {
		return Receipt{}, ErrRuleQuota
	}
	if len(in.Evidence) > c.cfg.ByteBudget-c.stats.Bytes {
		return Receipt{}, ErrEvidenceBudget
	}

	c.seq++
	rec := &findingRecord{
		id:       "F-" + strconv.FormatUint(c.seq, 10),
		key:      key,
		severity: in.Severity,
		hits:     1,
		bytes:    len(in.Evidence),
		seq:      c.seq,
	}
	c.findings[rec.id] = rec
	c.sources[key] = rec
	c.appendRuleLocked(rec)
	c.bySeverity[rec.severity]++
	c.openCount++
	c.stats.Ingested++
	c.stats.Created++
	c.stats.Findings++
	c.stats.Rules = len(c.byRule)
	c.stats.Bytes += rec.bytes

	return Receipt{
		FindingID: rec.id,
		Hits:      1,
		Status:    StatusOpen,
		Rules:     len(c.byRule),
		Bytes:     rec.bytes,
	}, nil
}

// IngestBatch records a run of reported findings in one call. The batch limit
// is a hard call-level bound. Individual rejected items do not undo items that
// were already accepted; the count is reported in Rejected.
func (c *ScanFindingCache) IngestBatch(items []FindingInput) (BatchResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfig(c.cfg) || len(items) > c.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}

	c.stats.Batches++
	result := BatchResult{
		Submitted: len(items),
		Receipts:  make([]Receipt, 0, len(items)),
	}
	for _, in := range items {
		receipt, err := c.ingestLocked(in)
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
	result.Findings = len(c.findings)
	return result, nil
}

// Close marks one tracked finding as closed.
func (c *ScanFindingCache) Close(findingID string) (Closure, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if findingID == "" {
		return Closure{}, ErrInvalidInput
	}
	rec := c.findings[findingID]
	if rec == nil {
		return Closure{}, ErrFindingMissing
	}
	if rec.closed {
		return Closure{}, ErrAlreadyClosed
	}

	rec.closed = true
	c.closeSeq++
	rec.closeSeq = c.closeSeq
	group := c.byRule[rec.key.rule]
	if group != nil {
		group.open--
		group.closed++
	}
	c.openCount--
	c.closedCount++
	c.appendClosedLocked(rec)
	c.stats.Closed++

	return Closure{
		FindingID: rec.id,
		Status:    StatusClosed,
		Closed:    true,
		Hits:      rec.hits,
		Bytes:     rec.bytes,
	}, nil
}

// Reopen marks one closed finding as open again.
func (c *ScanFindingCache) Reopen(findingID string) (Closure, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if findingID == "" {
		return Closure{}, ErrInvalidInput
	}
	rec := c.findings[findingID]
	if rec == nil {
		return Closure{}, ErrFindingMissing
	}
	if !rec.closed {
		return Closure{}, ErrNotClosed
	}

	c.removeClosedLocked(rec)
	rec.closed = false
	rec.closeSeq = 0
	group := c.byRule[rec.key.rule]
	if group != nil {
		group.open++
		group.closed--
	}
	c.openCount++
	c.closedCount--
	c.stats.Reopened++

	return Closure{
		FindingID: rec.id,
		Status:    StatusOpen,
		Reopened:  true,
		Hits:      rec.hits,
		Bytes:     rec.bytes,
	}, nil
}

// PurgeClosed drops the oldest closed findings beyond the retention count.
func (c *ScanFindingCache) PurgeClosed(keep int) (PurgeResult, error) {
	if keep < 0 {
		return PurgeResult{}, ErrInvalidInput
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfig(c.cfg) {
		return PurgeResult{}, ErrInvalidInput
	}

	result := PurgeResult{}
	for c.closedCount > keep && c.closedHead != nil {
		rec := c.closedHead
		result.Dropped++
		result.Bytes += rec.bytes
		c.removeRecordLocked(rec)
	}
	c.stats.Purged += result.Dropped
	result.Rules = len(c.byRule)
	return result, nil
}

// DropRule drops every finding tracked under one rule.
func (c *ScanFindingCache) DropRule(rule string) (PurgeResult, error) {
	if rule == "" {
		return PurgeResult{}, ErrInvalidInput
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	group := c.byRule[rule]
	if group == nil {
		return PurgeResult{}, ErrFindingMissing
	}

	result := PurgeResult{}
	for rec := group.head; rec != nil; {
		next := rec.ruleNext
		result.Dropped++
		result.Bytes += rec.bytes
		c.removeRecordLocked(rec)
		rec = next
	}
	c.stats.Purged += result.Dropped
	result.Rules = len(c.byRule)
	return result, nil
}

// Finding reports one tracked finding by identifier.
func (c *ScanFindingCache) Finding(findingID string) (Finding, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	rec := c.findings[findingID]
	if rec == nil {
		return Finding{}, false
	}
	return findingView(rec), true
}

// FindingIDs reports the tracked finding identifiers in lexical order.
func (c *ScanFindingCache) FindingIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	ids := make([]string, 0, len(c.findings))
	for id := range c.findings {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Lookup reports the finding folded from one rule, resource and location.
func (c *ScanFindingCache) Lookup(rule, resource, location string) (Finding, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	rec := c.sources[sourceKey{rule: rule, resource: resource, location: location}]
	if rec == nil {
		return Finding{}, false
	}
	return findingView(rec), true
}

// RuleBucket reports the index aggregate of one rule.
func (c *ScanFindingCache) RuleBucket(rule string) (RuleBucket, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	group := c.byRule[rule]
	if group == nil {
		return RuleBucket{}, false
	}
	return RuleBucket{
		Rule:     rule,
		Findings: group.findings,
		Open:     group.open,
		Closed:   group.closed,
		Bytes:    group.bytes,
	}, true
}

// Rules reports the rule names present in the index in lexical order.
func (c *ScanFindingCache) Rules() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	rules := make([]string, 0, len(c.byRule))
	for rule := range c.byRule {
		rules = append(rules, rule)
	}
	sort.Strings(rules)
	return rules
}

// SeverityCount reports how many tracked findings carry one severity.
func (c *ScanFindingCache) SeverityCount(severity string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bySeverity[severity]
}

// OpenCount reports how many tracked findings are open.
func (c *ScanFindingCache) OpenCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.openCount
}

// ClosedCount reports how many tracked findings are closed.
func (c *ScanFindingCache) ClosedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closedCount
}

// Bytes reports the retained evidence bytes of the instance.
func (c *ScanFindingCache) Bytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Bytes
}

// Budget reports the current evidence byte budget.
func (c *ScanFindingCache) Budget() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.ByteBudget
}

// SetBudget replaces the evidence byte budget after validating it.
func (c *ScanFindingCache) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.ByteBudget = bytes
	return nil
}

// SetRetention replaces the closed finding retention count after validating
// it.
func (c *ScanFindingCache) SetRetention(keep int) error {
	if keep <= 0 {
		return ErrInvalidInput
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.RetainClosed = keep
	return nil
}

// Checkpoint advances the instance generation and returns the new marker.
func (c *ScanFindingCache) Checkpoint() (Watermark, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.generation++
	c.stats.Generation = c.generation
	c.mark = Watermark{
		Generation: c.generation,
		Findings:   len(c.findings),
		Rules:      len(c.byRule),
		Bytes:      c.stats.Bytes,
	}
	c.marked = true
	return c.mark, nil
}

// Watermark reports the current checkpoint marker.
func (c *ScanFindingCache) Watermark() (Watermark, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.marked {
		return Watermark{}, false
	}
	return c.mark, true
}

// Generation reports the current checkpoint generation.
func (c *ScanFindingCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Stats reports the counters of the instance.
func (c *ScanFindingCache) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

func (c *ScanFindingCache) appendRuleLocked(rec *findingRecord) {
	group := c.byRule[rec.key.rule]
	if group == nil {
		group = &ruleGroup{rule: rec.key.rule}
		c.byRule[rec.key.rule] = group
	}
	rec.rulePrev = group.tail
	rec.ruleNext = nil
	if group.tail != nil {
		group.tail.ruleNext = rec
	} else {
		group.head = rec
	}
	group.tail = rec
	group.findings++
	group.open++
	group.bytes += rec.bytes
}

func (c *ScanFindingCache) unlinkRuleLocked(rec *findingRecord) {
	group := c.byRule[rec.key.rule]
	if group == nil {
		return
	}
	if rec.rulePrev != nil {
		rec.rulePrev.ruleNext = rec.ruleNext
	} else {
		group.head = rec.ruleNext
	}
	if rec.ruleNext != nil {
		rec.ruleNext.rulePrev = rec.rulePrev
	} else {
		group.tail = rec.rulePrev
	}
	rec.rulePrev = nil
	rec.ruleNext = nil

	group.findings--
	if rec.closed {
		group.closed--
	} else {
		group.open--
	}
	group.bytes -= rec.bytes
	if group.findings == 0 {
		delete(c.byRule, rec.key.rule)
	}
}

func (c *ScanFindingCache) appendClosedLocked(rec *findingRecord) {
	rec.closePrev = c.closedTail
	rec.closeNext = nil
	if c.closedTail != nil {
		c.closedTail.closeNext = rec
	} else {
		c.closedHead = rec
	}
	c.closedTail = rec
}

func (c *ScanFindingCache) removeClosedLocked(rec *findingRecord) {
	if rec.closePrev != nil {
		rec.closePrev.closeNext = rec.closeNext
	} else if c.closedHead == rec {
		c.closedHead = rec.closeNext
	}
	if rec.closeNext != nil {
		rec.closeNext.closePrev = rec.closePrev
	} else if c.closedTail == rec {
		c.closedTail = rec.closePrev
	}
	rec.closePrev = nil
	rec.closeNext = nil
}

func (c *ScanFindingCache) removeRecordLocked(rec *findingRecord) {
	delete(c.findings, rec.id)
	delete(c.sources, rec.key)
	if rec.closed {
		c.removeClosedLocked(rec)
		c.closedCount--
	} else {
		c.openCount--
	}
	c.unlinkRuleLocked(rec)
	if n := c.bySeverity[rec.severity]; n <= 1 {
		delete(c.bySeverity, rec.severity)
	} else {
		c.bySeverity[rec.severity] = n - 1
	}
	c.stats.Findings--
	c.stats.Rules = len(c.byRule)
	c.stats.Bytes -= rec.bytes
}

type snapshotFinding struct {
	ID       string
	Rule     string
	Resource string
	Location string
	Severity string
	Closed   bool
	Hits     int
	Bytes    int
	Seq      uint64
	CloseSeq uint64
}

type snapshotFile struct {
	Config     Config
	Generation uint64
	Seq        uint64
	CloseSeq   uint64
	Stats      Stats
	Mark       Watermark
	Marked     bool
	Findings   []snapshotFinding
}

func corruptSnapshot(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorruptSnapshot, fmt.Sprintf(format, args...))
}

// Snapshot exports an opaque copy of the whole instance.
func (c *ScanFindingCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	dto := snapshotFile{
		Config:     c.cfg,
		Generation: c.generation,
		Seq:        c.seq,
		CloseSeq:   c.closeSeq,
		Stats:      c.stats,
		Mark:       c.mark,
		Marked:     c.marked,
		Findings:   make([]snapshotFinding, 0, len(c.findings)),
	}

	records := make([]*findingRecord, 0, len(c.findings))
	for _, rec := range c.findings {
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].seq < records[j].seq })
	for _, rec := range records {
		dto.Findings = append(dto.Findings, snapshotFinding{
			ID:       rec.id,
			Rule:     rec.key.rule,
			Resource: rec.key.resource,
			Location: rec.key.location,
			Severity: rec.severity,
			Closed:   rec.closed,
			Hits:     rec.hits,
			Bytes:    rec.bytes,
			Seq:      rec.seq,
			CloseSeq: rec.closeSeq,
		})
	}

	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(&dto); err != nil {
		return nil, err
	}
	bodyBytes := body.Bytes()
	if uint64(len(bodyBytes)) > uint64(^uint32(0)) {
		return nil, fmt.Errorf("snapshot too large")
	}

	var out bytes.Buffer
	out.WriteString(snapshotMagic)
	_ = binary.Write(&out, binary.BigEndian, snapshotVersion)
	_ = binary.Write(&out, binary.BigEndian, uint32(len(bodyBytes)))
	_ = binary.Write(&out, binary.BigEndian, crc32.ChecksumIEEE(bodyBytes))
	out.Write(bodyBytes)
	return out.Bytes(), nil
}

// Restore replaces the instance state with a snapshot.
func (c *ScanFindingCache) Restore(data []byte) error {
	dto, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	restored, err := buildRestoredCache(dto)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = restored.cfg
	c.generation = restored.generation
	c.seq = restored.seq
	c.closeSeq = restored.closeSeq
	c.findings = restored.findings
	c.sources = restored.sources
	c.byRule = restored.byRule
	c.bySeverity = restored.bySeverity
	c.closedHead = restored.closedHead
	c.closedTail = restored.closedTail
	c.closedCount = restored.closedCount
	c.openCount = restored.openCount
	c.stats = restored.stats
	c.mark = restored.mark
	c.marked = restored.marked
	return nil
}

func decodeSnapshot(data []byte) (*snapshotFile, error) {
	if len(data) < snapshotHeaderSize || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, corruptSnapshot("bad magic or length")
	}
	version := binary.BigEndian.Uint16(data[8:10])
	bodyLength := int(binary.BigEndian.Uint32(data[10:14]))
	checksum := binary.BigEndian.Uint32(data[14:18])
	if version != snapshotVersion || snapshotHeaderSize+bodyLength != len(data) {
		return nil, corruptSnapshot("unsupported framing")
	}
	body := data[snapshotHeaderSize:]
	if crc32.ChecksumIEEE(body) != checksum {
		return nil, corruptSnapshot("checksum mismatch")
	}

	var dto snapshotFile
	if err := gob.NewDecoder(bytes.NewReader(body)).Decode(&dto); err != nil {
		return nil, corruptSnapshot("decode failed: %v", err)
	}
	return &dto, nil
}

func buildRestoredCache(dto *snapshotFile) (*ScanFindingCache, error) {
	if !validConfig(dto.Config) {
		return nil, corruptSnapshot("invalid config")
	}
	if dto.Generation == 0 || dto.Generation == ^uint64(0) {
		return nil, corruptSnapshot("invalid generation")
	}
	if dto.Stats.Generation != dto.Generation {
		return nil, corruptSnapshot("generation counter mismatch")
	}
	if dto.Stats.Findings != len(dto.Findings) {
		return nil, corruptSnapshot("finding count mismatch")
	}
	if dto.Stats.Created < 0 || dto.Stats.Purged < 0 || dto.Stats.Created-dto.Stats.Purged != len(dto.Findings) {
		return nil, corruptSnapshot("created or purged counter mismatch")
	}
	if dto.Stats.Ingested != dto.Stats.Created+dto.Stats.Duplicates {
		return nil, corruptSnapshot("ingest counters mismatch")
	}
	if dto.Stats.Batches < 0 || dto.Stats.Closed < 0 || dto.Stats.Reopened < 0 || dto.Stats.Restored < 0 {
		return nil, corruptSnapshot("negative activity counter")
	}

	c := &ScanFindingCache{
		cfg:        dto.Config,
		generation: dto.Generation + 1,
		seq:        dto.Seq,
		closeSeq:   dto.CloseSeq,
		findings:   make(map[string]*findingRecord, len(dto.Findings)),
		sources:    make(map[sourceKey]*findingRecord, len(dto.Findings)),
		byRule:     make(map[string]*ruleGroup),
		bySeverity: make(map[string]int),
		stats:      dto.Stats,
	}

	maxSeq := uint64(0)
	maxCloseSeq := uint64(0)
	totalBytes := 0
	closed := make([]*findingRecord, 0)
	for _, item := range dto.Findings {
		if item.ID == "" || item.Rule == "" || item.Resource == "" || item.Location == "" || item.Severity == "" {
			return nil, corruptSnapshot("empty finding field")
		}
		if item.Hits < 1 || item.Bytes < 0 || item.Seq == 0 || item.Seq > dto.Seq {
			return nil, corruptSnapshot("invalid finding %q", item.ID)
		}
		key := sourceKey{rule: item.Rule, resource: item.Resource, location: item.Location}
		if _, exists := c.findings[item.ID]; exists {
			return nil, corruptSnapshot("duplicate finding id %q", item.ID)
		}
		if _, exists := c.sources[key]; exists {
			return nil, corruptSnapshot("duplicate finding source %q", item.ID)
		}
		if item.Closed {
			if item.CloseSeq == 0 || item.CloseSeq > dto.CloseSeq {
				return nil, corruptSnapshot("invalid close order for %q", item.ID)
			}
			if item.CloseSeq > maxCloseSeq {
				maxCloseSeq = item.CloseSeq
			}
		} else if item.CloseSeq != 0 {
			return nil, corruptSnapshot("open finding has close order")
		}
		if item.Seq > maxSeq {
			maxSeq = item.Seq
		}

		rec := &findingRecord{
			id:       item.ID,
			key:      key,
			severity: item.Severity,
			closed:   item.Closed,
			hits:     item.Hits,
			bytes:    item.Bytes,
			seq:      item.Seq,
			closeSeq: item.CloseSeq,
		}
		c.findings[rec.id] = rec
		c.sources[key] = rec
		c.appendRuleLocked(rec)
		c.bySeverity[rec.severity]++
		if rec.closed {
			group := c.byRule[rec.key.rule]
			group.open--
			group.closed++
			c.closedCount++
			closed = append(closed, rec)
		} else {
			c.openCount++
		}
		totalBytes += rec.bytes
	}
	if maxSeq > dto.Seq || maxCloseSeq > dto.CloseSeq {
		return nil, corruptSnapshot("sequence progress mismatch")
	}
	if totalBytes != dto.Stats.Bytes {
		return nil, corruptSnapshot("byte accounting mismatch")
	}
	if len(c.byRule) != dto.Stats.Rules {
		return nil, corruptSnapshot("rule accounting mismatch")
	}

	sort.Slice(closed, func(i, j int) bool { return closed[i].closeSeq < closed[j].closeSeq })
	seenCloseSeq := uint64(0)
	for _, rec := range closed {
		if rec.closeSeq <= seenCloseSeq {
			return nil, corruptSnapshot("close order is not unique")
		}
		seenCloseSeq = rec.closeSeq
		c.appendClosedLocked(rec)
	}

	c.stats.Restored++
	c.stats.Generation = c.generation
	c.mark = Watermark{
		Generation: c.generation,
		Findings:   len(c.findings),
		Rules:      len(c.byRule),
		Bytes:      c.stats.Bytes,
	}
	c.marked = true
	return c, nil
}
