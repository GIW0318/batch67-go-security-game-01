package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Errors reported by the DLP quarantine ledger.
var (
	ErrInvalidInput    = errors.New("invalid input")
	ErrFileQuota       = errors.New("quarantine quota exhausted")
	ErrPolicyQuota     = errors.New("policy quota exhausted")
	ErrByteBudget      = errors.New("content budget exhausted")
	ErrFileMissing     = errors.New("file not tracked")
	ErrPolicyMissing   = errors.New("policy not tracked")
	ErrAlreadyReleased = errors.New("file already released")
	ErrNotReleased     = errors.New("file not released")
	ErrCorruptSnapshot = errors.New("malformed snapshot")
)

// Lifecycle states of one quarantined file.
const (
	StatusQuarantined = "quarantined"
	StatusReleased    = "released"
)

const (
	snapshotMagic   = "DLP-QUARANTINE-LEDGER"
	snapshotVersion = 1
)

// Config bounds one quarantine ledger instance.
type Config struct {
	MaxQuarantines  int
	MaxPolicies     int
	MaxContentBytes int
	BatchLimit      int
	RetainReleased  int
	ByteBudget      int
}

// Stats counts the activity of one quarantine ledger instance.
type Stats struct {
	Files      int
	Observed   int
	Created    int
	Duplicates int
	Released   int
	Reinstated int
	Purged     int
	Restored   int
	Batches    int
	Policies   int
	Bytes      int
	Generation uint64
}

// FileInput is one file observation reported by a DLP sensor.
type FileInput struct {
	Path     string
	Rule     string
	Policy   string
	Hash     string
	Severity string
	Content  []byte
}

// Receipt is the disposition of one reported file observation.
type Receipt struct {
	FileID    string
	Duplicate bool
	Hits      int
	Status    string
	Bytes     int
}

// BatchResult summarises one batch quarantine call.
type BatchResult struct {
	Submitted  int
	Created    int
	Duplicates int
	Files      int
	Receipts   []Receipt
}

// Verdict is the outcome of one release or reinstate request.
type Verdict struct {
	FileID     string
	Status     string
	Released   bool
	Reinstated bool
	Reason     string
	Hits       int
	Bytes      int
}

// QuarantinedFile is the externally visible shape of one tracked file.
type QuarantinedFile struct {
	ID       string
	Path     string
	Rule     string
	Policy   string
	Hash     string
	Severity string
	Status   string
	Reason   string
	Hits     int
	Bytes    int
}

// PurgeResult reports how much one cleanup removed.
type PurgeResult struct {
	Dropped int
	Bytes   int
}

// PolicyBucket is the visible aggregate of one policy group in the file index.
type PolicyBucket struct {
	Policy      string
	Files       int
	Quarantined int
	Released    int
	Bytes       int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Files      int
	Policies   int
	Bytes      int
}

type sourceKey struct {
	path string
	rule string
	hash string
}

type policyGroup struct {
	name        string
	head        *quarantineRecord
	tail        *quarantineRecord
	files       int
	quarantined int
	released    int
	bytes       int
}

// quarantineRecord is the private state of one tracked file.
type quarantineRecord struct {
	id          string
	source      sourceKey
	group       *policyGroup
	severity    string
	status      string
	reason      string
	hits        int
	bytes       int
	seq         uint64
	releaseSeq  uint64
	policyPrev  *quarantineRecord
	policyNext  *quarantineRecord
	releasePrev *quarantineRecord
	releaseNext *quarantineRecord
}

// QuarantineLedger keeps quarantined files, the policy index that groups them
// and one shared content budget.
type QuarantineLedger struct {
	mu           sync.Mutex
	cfg          Config
	generation   uint64
	seq          uint64
	releaseSeq   uint64
	contentBytes int
	quarantined  int
	released     int
	files        map[string]*quarantineRecord
	keys         map[sourceKey]*quarantineRecord
	byPolicy     map[string]*policyGroup
	severities   map[string]int
	rules        map[string]int
	releaseHead  *quarantineRecord
	releaseTail  *quarantineRecord
	stats        Stats
	mark         Watermark
	marked       bool
}

// NewQuarantineLedger builds an empty ledger with the given bounds.
func NewQuarantineLedger(cfg Config) *QuarantineLedger {
	return &QuarantineLedger{
		cfg:        cfg,
		generation: 1,
		files:      make(map[string]*quarantineRecord),
		keys:       make(map[sourceKey]*quarantineRecord),
		byPolicy:   make(map[string]*policyGroup),
		severities: make(map[string]int),
		rules:      make(map[string]int),
		stats:      Stats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxQuarantines > 0 &&
		cfg.MaxPolicies > 0 &&
		cfg.MaxContentBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.RetainReleased > 0 &&
		cfg.ByteBudget > 0
}

func validSourceInput(in FileInput) bool {
	return strings.TrimSpace(in.Path) != "" &&
		strings.TrimSpace(in.Rule) != "" &&
		strings.TrimSpace(in.Policy) != "" &&
		strings.TrimSpace(in.Hash) != "" &&
		strings.TrimSpace(in.Severity) != ""
}

func validIdentifier(id string) bool {
	return strings.TrimSpace(id) != ""
}

func fileView(rec *quarantineRecord) QuarantinedFile {
	policy := ""
	if rec.group != nil {
		policy = rec.group.name
	}
	return QuarantinedFile{
		ID:       rec.id,
		Path:     rec.source.path,
		Rule:     rec.source.rule,
		Policy:   policy,
		Hash:     rec.source.hash,
		Severity: rec.severity,
		Status:   rec.status,
		Reason:   rec.reason,
		Hits:     rec.hits,
		Bytes:    rec.bytes,
	}
}

func receiptFor(rec *quarantineRecord, duplicate bool) Receipt {
	return Receipt{
		FileID:    rec.id,
		Duplicate: duplicate,
		Hits:      rec.hits,
		Status:    rec.status,
		Bytes:     rec.bytes,
	}
}

// Config returns the bounds the instance was built with.
func (l *QuarantineLedger) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds after validating them.
func (l *QuarantineLedger) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	return nil
}

// SetBudget replaces the content byte budget after validating it.
func (l *QuarantineLedger) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg.ByteBudget = bytes
	return nil
}

// SetRetention replaces the released file retention count after validating it.
func (l *QuarantineLedger) SetRetention(keep int) error {
	if keep <= 0 {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg.RetainReleased = keep
	return nil
}

// Quarantine records one reported file observation, folding repeat sightings
// of the same path, rule and content hash into the already tracked file.
func (l *QuarantineLedger) Quarantine(in FileInput) (Receipt, error) {
	if !validSourceInput(in) {
		return Receipt{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(in.Content) > l.cfg.MaxContentBytes {
		return Receipt{}, ErrInvalidInput
	}
	return l.observeLocked(in)
}

// QuarantineBatch records a run of file observations in one call. The whole
// batch is validated and capacity-checked before any fact is committed.
func (l *QuarantineLedger) QuarantineBatch(items []FileInput) (BatchResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(items) > l.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}
	for _, item := range items {
		if !validSourceInput(item) || len(item.Content) > l.cfg.MaxContentBytes {
			return BatchResult{}, ErrInvalidInput
		}
	}
	if err := l.preflightBatchLocked(items); err != nil {
		return BatchResult{}, err
	}

	l.stats.Batches++
	result := BatchResult{
		Submitted: len(items),
		Receipts:  make([]Receipt, 0, len(items)),
	}
	for _, item := range items {
		receipt, err := l.observeLocked(item)
		if err != nil {
			return BatchResult{}, err
		}
		result.Receipts = append(result.Receipts, receipt)
		if receipt.Duplicate {
			result.Duplicates++
		} else {
			result.Created++
		}
	}
	result.Files = len(l.files)
	return result, nil
}

func (l *QuarantineLedger) preflightBatchLocked(items []FileInput) error {
	seenKeys := make(map[sourceKey]struct{}, len(items))
	newPolicies := make(map[string]struct{})
	newFiles := 0
	newBytes := 0

	for _, item := range items {
		key := sourceKey{path: item.Path, rule: item.Rule, hash: item.Hash}
		if _, exists := l.keys[key]; exists {
			continue
		}
		if _, seen := seenKeys[key]; seen {
			continue
		}
		seenKeys[key] = struct{}{}
		newFiles++
		newBytes += len(item.Content)
		if _, exists := l.byPolicy[item.Policy]; !exists {
			newPolicies[item.Policy] = struct{}{}
		}
	}

	if len(l.files)+newFiles > l.cfg.MaxQuarantines {
		return ErrFileQuota
	}
	if len(l.byPolicy)+len(newPolicies) > l.cfg.MaxPolicies {
		return ErrPolicyQuota
	}
	if l.contentBytes+newBytes > l.cfg.ByteBudget {
		return ErrByteBudget
	}
	return nil
}

func (l *QuarantineLedger) observeLocked(in FileInput) (Receipt, error) {
	key := sourceKey{path: in.Path, rule: in.Rule, hash: in.Hash}
	if existing := l.keys[key]; existing != nil {
		existing.hits++
		l.stats.Observed++
		l.stats.Duplicates++
		return receiptFor(existing, true), nil
	}

	if len(l.files) >= l.cfg.MaxQuarantines {
		return Receipt{}, ErrFileQuota
	}
	group := l.byPolicy[in.Policy]
	if group == nil && len(l.byPolicy) >= l.cfg.MaxPolicies {
		return Receipt{}, ErrPolicyQuota
	}
	contentBytes := len(in.Content)
	if l.contentBytes+contentBytes > l.cfg.ByteBudget {
		return Receipt{}, ErrByteBudget
	}

	l.seq++
	record := &quarantineRecord{
		id:       "Q-" + strconv.FormatUint(l.seq, 10),
		source:   key,
		severity: in.Severity,
		status:   StatusQuarantined,
		hits:     1,
		bytes:    contentBytes,
		seq:      l.seq,
	}

	l.files[record.id] = record
	l.keys[key] = record
	if group == nil {
		group = &policyGroup{name: in.Policy}
		l.byPolicy[in.Policy] = group
	}
	record.group = group
	l.appendPolicyLocked(group, record)
	l.severities[in.Severity]++
	l.rules[in.Rule]++
	l.quarantined++
	l.contentBytes += contentBytes

	l.stats.Observed++
	l.stats.Created++
	return receiptFor(record, false), nil
}

// Release marks one quarantined file as released with the given reason.
func (l *QuarantineLedger) Release(fileID, reason string) (Verdict, error) {
	if !validIdentifier(fileID) || strings.TrimSpace(reason) == "" {
		return Verdict{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	record := l.files[fileID]
	if record == nil {
		return Verdict{}, ErrFileMissing
	}
	if record.status == StatusReleased {
		return Verdict{}, ErrAlreadyReleased
	}

	record.status = StatusReleased
	record.reason = reason
	l.releaseSeq++
	record.releaseSeq = l.releaseSeq
	l.appendReleaseLocked(record)

	l.quarantined--
	l.released++
	record.group.quarantined--
	record.group.released++
	l.stats.Released++

	return Verdict{
		FileID:   record.id,
		Status:   record.status,
		Released: true,
		Reason:   record.reason,
		Hits:     record.hits,
		Bytes:    record.bytes,
	}, nil
}

// Reinstate marks one released file as quarantined again and clears its reason.
func (l *QuarantineLedger) Reinstate(fileID string) (Verdict, error) {
	if !validIdentifier(fileID) {
		return Verdict{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	record := l.files[fileID]
	if record == nil {
		return Verdict{}, ErrFileMissing
	}
	if record.status != StatusReleased {
		return Verdict{}, ErrNotReleased
	}

	l.removeReleaseLocked(record)
	record.status = StatusQuarantined
	record.reason = ""
	record.releaseSeq = 0

	l.released--
	l.quarantined++
	record.group.released--
	record.group.quarantined++
	l.stats.Reinstated++

	return Verdict{
		FileID:     record.id,
		Status:     record.status,
		Reinstated: true,
		Reason:     "",
		Hits:       record.hits,
		Bytes:      record.bytes,
	}, nil
}

// PurgeReleased drops the oldest released files beyond the retention count.
func (l *QuarantineLedger) PurgeReleased(keep int) (PurgeResult, error) {
	if keep < 0 {
		return PurgeResult{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	result := PurgeResult{}
	excess := l.released - keep
	for removed := 0; removed < excess && l.releaseHead != nil; removed++ {
		record := l.releaseHead
		result.Dropped++
		result.Bytes += record.bytes
		l.removeRecordLocked(record)
	}
	l.stats.Purged += result.Dropped
	return result, nil
}

// DropPolicy drops every file tracked under one policy.
func (l *QuarantineLedger) DropPolicy(policy string) (PurgeResult, error) {
	if !validIdentifier(policy) {
		return PurgeResult{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	group := l.byPolicy[policy]
	if group == nil {
		return PurgeResult{}, ErrPolicyMissing
	}

	result := PurgeResult{}
	for record := group.head; record != nil; {
		next := record.policyNext
		result.Dropped++
		result.Bytes += record.bytes
		l.removeRecordLocked(record)
		record = next
	}
	l.stats.Purged += result.Dropped
	return result, nil
}

func (l *QuarantineLedger) appendPolicyLocked(group *policyGroup, record *quarantineRecord) {
	record.policyPrev = group.tail
	record.policyNext = nil
	if group.tail != nil {
		group.tail.policyNext = record
	} else {
		group.head = record
	}
	group.tail = record

	group.files++
	group.bytes += record.bytes
	if record.status == StatusQuarantined {
		group.quarantined++
	} else {
		group.released++
	}
}

func (l *QuarantineLedger) unlinkPolicyLocked(record *quarantineRecord) {
	group := record.group
	if group == nil {
		return
	}

	if record.policyPrev != nil {
		record.policyPrev.policyNext = record.policyNext
	} else if group.head == record {
		group.head = record.policyNext
	}
	if record.policyNext != nil {
		record.policyNext.policyPrev = record.policyPrev
	} else if group.tail == record {
		group.tail = record.policyPrev
	}
	record.policyPrev = nil
	record.policyNext = nil

	group.files--
	group.bytes -= record.bytes
	if record.status == StatusQuarantined {
		group.quarantined--
	} else {
		group.released--
	}

	if group.files == 0 {
		delete(l.byPolicy, group.name)
		record.group = nil
	}
}

func (l *QuarantineLedger) appendReleaseLocked(record *quarantineRecord) {
	record.releasePrev = l.releaseTail
	record.releaseNext = nil
	if l.releaseTail != nil {
		l.releaseTail.releaseNext = record
	} else {
		l.releaseHead = record
	}
	l.releaseTail = record
}

func (l *QuarantineLedger) removeReleaseLocked(record *quarantineRecord) {
	if record.releasePrev != nil {
		record.releasePrev.releaseNext = record.releaseNext
	} else if l.releaseHead == record {
		l.releaseHead = record.releaseNext
	}
	if record.releaseNext != nil {
		record.releaseNext.releasePrev = record.releasePrev
	} else if l.releaseTail == record {
		l.releaseTail = record.releasePrev
	}
	record.releasePrev = nil
	record.releaseNext = nil
}

func (l *QuarantineLedger) removeRecordLocked(record *quarantineRecord) {
	delete(l.files, record.id)
	delete(l.keys, record.source)

	if record.status == StatusReleased {
		l.removeReleaseLocked(record)
		l.released--
	} else {
		l.quarantined--
	}

	l.unlinkPolicyLocked(record)

	if count := l.severities[record.severity]; count <= 1 {
		delete(l.severities, record.severity)
	} else {
		l.severities[record.severity] = count - 1
	}
	if count := l.rules[record.source.rule]; count <= 1 {
		delete(l.rules, record.source.rule)
	} else {
		l.rules[record.source.rule] = count - 1
	}
	l.contentBytes -= record.bytes
}

// File reports one tracked file by identifier.
func (l *QuarantineLedger) File(fileID string) (QuarantinedFile, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record := l.files[fileID]
	if record == nil {
		return QuarantinedFile{}, false
	}
	return fileView(record), true
}

// FileIDs reports the tracked file identifiers in lexical order.
func (l *QuarantineLedger) FileIDs() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := make([]string, 0, len(l.files))
	for id := range l.files {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Lookup reports the file folded from one path, rule and content hash.
func (l *QuarantineLedger) Lookup(path, rule, hash string) (QuarantinedFile, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record := l.keys[sourceKey{path: path, rule: rule, hash: hash}]
	if record == nil {
		return QuarantinedFile{}, false
	}
	return fileView(record), true
}

// PolicyBucket reports the index aggregate of one policy.
func (l *QuarantineLedger) PolicyBucket(policy string) (PolicyBucket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	group := l.byPolicy[policy]
	if group == nil {
		return PolicyBucket{}, false
	}
	return PolicyBucket{
		Policy:      group.name,
		Files:       group.files,
		Quarantined: group.quarantined,
		Released:    group.released,
		Bytes:       group.bytes,
	}, true
}

// Policies reports the policy names present in the index in lexical order.
func (l *QuarantineLedger) Policies() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	policies := make([]string, 0, len(l.byPolicy))
	for policy := range l.byPolicy {
		policies = append(policies, policy)
	}
	sort.Strings(policies)
	return policies
}

// SeverityCount reports how many tracked files carry one severity.
func (l *QuarantineLedger) SeverityCount(severity string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.severities[severity]
}

// RuleCount reports how many tracked files carry one rule.
func (l *QuarantineLedger) RuleCount(rule string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rules[rule]
}

// QuarantinedCount reports how many tracked files are quarantined.
func (l *QuarantineLedger) QuarantinedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.quarantined
}

// ReleasedCount reports how many tracked files are released.
func (l *QuarantineLedger) ReleasedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.released
}

// Bytes reports the retained content bytes of the instance.
func (l *QuarantineLedger) Bytes() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.contentBytes
}

// Budget reports the current content byte budget.
func (l *QuarantineLedger) Budget() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg.ByteBudget
}

// Checkpoint advances the instance generation and returns the new marker.
func (l *QuarantineLedger) Checkpoint() (Watermark, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.generation++
	l.mark = Watermark{
		Generation: l.generation,
		Files:      len(l.files),
		Policies:   len(l.byPolicy),
		Bytes:      l.contentBytes,
	}
	l.marked = true
	return l.mark, nil
}

// Watermark reports the current checkpoint marker.
func (l *QuarantineLedger) Watermark() (Watermark, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mark, l.marked
}

// Generation reports the current checkpoint generation.
func (l *QuarantineLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Stats reports the counters of the instance.
func (l *QuarantineLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	stats := l.stats
	stats.Files = len(l.files)
	stats.Policies = len(l.byPolicy)
	stats.Bytes = l.contentBytes
	stats.Generation = l.generation
	return stats
}

type snapshotFileDTO struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Rule       string `json:"rule"`
	Policy     string `json:"policy"`
	Hash       string `json:"hash"`
	Severity   string `json:"severity"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	Hits       int    `json:"hits"`
	Bytes      int    `json:"bytes"`
	Seq        uint64 `json:"seq"`
	ReleaseSeq uint64 `json:"release_seq"`
}

type snapshotDTO struct {
	Magic       string            `json:"magic"`
	Version     int               `json:"version"`
	Config      Config            `json:"config"`
	Generation  uint64            `json:"generation"`
	Seq         uint64            `json:"seq"`
	ReleaseSeq  uint64            `json:"release_seq"`
	TotalBytes  int               `json:"total_bytes"`
	Quarantined int               `json:"quarantined"`
	Released    int               `json:"released"`
	Stats       Stats             `json:"stats"`
	Mark        Watermark         `json:"mark"`
	Marked      bool              `json:"marked"`
	Files       []snapshotFileDTO `json:"files"`
}

// Snapshot exports an opaque copy of the whole instance.
func (l *QuarantineLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	records := make([]*quarantineRecord, 0, len(l.files))
	for _, record := range l.files {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].seq < records[j].seq
	})

	files := make([]snapshotFileDTO, 0, len(records))
	for _, record := range records {
		policy := ""
		if record.group != nil {
			policy = record.group.name
		}
		files = append(files, snapshotFileDTO{
			ID:         record.id,
			Path:       record.source.path,
			Rule:       record.source.rule,
			Policy:     policy,
			Hash:       record.source.hash,
			Severity:   record.severity,
			Status:     record.status,
			Reason:     record.reason,
			Hits:       record.hits,
			Bytes:      record.bytes,
			Seq:        record.seq,
			ReleaseSeq: record.releaseSeq,
		})
	}

	stats := l.stats
	stats.Files = len(l.files)
	stats.Policies = len(l.byPolicy)
	stats.Bytes = l.contentBytes
	stats.Generation = l.generation

	dto := snapshotDTO{
		Magic:       snapshotMagic,
		Version:     snapshotVersion,
		Config:      l.cfg,
		Generation:  l.generation,
		Seq:         l.seq,
		ReleaseSeq:  l.releaseSeq,
		TotalBytes:  l.contentBytes,
		Quarantined: l.quarantined,
		Released:    l.released,
		Stats:       stats,
		Mark:        l.mark,
		Marked:      l.marked,
		Files:       files,
	}
	return json.Marshal(dto)
}

// Restore replaces the instance state with a snapshot. A malformed snapshot is
// rejected before the live ledger is touched.
func (l *QuarantineLedger) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	dto, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	restored, err := buildRestoredLedger(dto)
	if err != nil {
		return err
	}

	l.cfg = restored.cfg
	l.generation = restored.generation
	l.seq = restored.seq
	l.releaseSeq = restored.releaseSeq
	l.contentBytes = restored.contentBytes
	l.quarantined = restored.quarantined
	l.released = restored.released
	l.files = restored.files
	l.keys = restored.keys
	l.byPolicy = restored.byPolicy
	l.severities = restored.severities
	l.rules = restored.rules
	l.releaseHead = restored.releaseHead
	l.releaseTail = restored.releaseTail
	l.stats = restored.stats
	l.mark = restored.mark
	l.marked = restored.marked
	return nil
}

func decodeSnapshot(data []byte) (*snapshotDTO, error) {
	var dto snapshotDTO
	if err := json.Unmarshal(data, &dto); err != nil {
		return nil, corruptSnapshot("decode failed: %v", err)
	}
	if dto.Magic != snapshotMagic || dto.Version != snapshotVersion {
		return nil, ErrCorruptSnapshot
	}
	return &dto, nil
}

func corruptSnapshot(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorruptSnapshot, fmt.Sprintf(format, args...))
}

func buildRestoredLedger(dto *snapshotDTO) (*QuarantineLedger, error) {
	if !validConfig(dto.Config) {
		return nil, corruptSnapshot("invalid configuration")
	}
	if dto.Generation == 0 || dto.Stats.Generation != dto.Generation {
		return nil, corruptSnapshot("generation accounting mismatch")
	}
	if dto.Stats.Files != len(dto.Files) || dto.Stats.Bytes != dto.TotalBytes {
		return nil, corruptSnapshot("file or byte accounting mismatch")
	}
	if dto.Stats.Observed != dto.Stats.Created+dto.Stats.Duplicates {
		return nil, corruptSnapshot("observation counter mismatch")
	}
	if dto.Stats.Created < dto.Stats.Purged || dto.Stats.Created-dto.Stats.Purged != len(dto.Files) {
		return nil, corruptSnapshot("create or purge counter mismatch")
	}
	if dto.Quarantined+dto.Released != len(dto.Files) {
		return nil, corruptSnapshot("lifecycle count mismatch")
	}
	if dto.Marked && dto.Mark.Generation != dto.Generation {
		return nil, corruptSnapshot("checkpoint generation mismatch")
	}

	ledger := &QuarantineLedger{
		cfg:          dto.Config,
		generation:   dto.Generation,
		seq:          dto.Seq,
		releaseSeq:   dto.ReleaseSeq,
		contentBytes: dto.TotalBytes,
		quarantined:  dto.Quarantined,
		released:     dto.Released,
		files:        make(map[string]*quarantineRecord, len(dto.Files)),
		keys:         make(map[sourceKey]*quarantineRecord, len(dto.Files)),
		byPolicy:     make(map[string]*policyGroup),
		severities:   make(map[string]int),
		rules:        make(map[string]int),
		stats:        dto.Stats,
		mark:         dto.Mark,
		marked:       dto.Marked,
	}

	seenIDs := make(map[string]struct{}, len(dto.Files))
	seenKeys := make(map[sourceKey]struct{}, len(dto.Files))
	seenReleaseSequences := make(map[uint64]struct{})
	releasedRecords := make([]*quarantineRecord, 0, dto.Released)
	totalBytes := 0
	quarantinedCount := 0
	releasedCount := 0

	for _, item := range dto.Files {
		if !validSourceInput(FileInput{
			Path: item.Path, Rule: item.Rule, Policy: item.Policy,
			Hash: item.Hash, Severity: item.Severity,
		}) {
			return nil, corruptSnapshot("empty source field for %q", item.ID)
		}
		if item.ID == "" || item.Hits < 1 || item.Bytes < 0 || item.Bytes > dto.Config.MaxContentBytes {
			return nil, corruptSnapshot("invalid record fields for %q", item.ID)
		}
		if item.Seq == 0 || item.Seq > dto.Seq {
			return nil, corruptSnapshot("invalid creation sequence for %q", item.ID)
		}
		if _, exists := seenIDs[item.ID]; exists {
			return nil, corruptSnapshot("duplicate file identifier %q", item.ID)
		}
		key := sourceKey{path: item.Path, rule: item.Rule, hash: item.Hash}
		if _, exists := seenKeys[key]; exists {
			return nil, corruptSnapshot("duplicate source key for %q", item.ID)
		}

		switch item.Status {
		case StatusQuarantined:
			if item.Reason != "" || item.ReleaseSeq != 0 {
				return nil, corruptSnapshot("quarantined record carries release state %q", item.ID)
			}
			quarantinedCount++
		case StatusReleased:
			if strings.TrimSpace(item.Reason) == "" || item.ReleaseSeq == 0 || item.ReleaseSeq > dto.ReleaseSeq {
				return nil, corruptSnapshot("invalid release state for %q", item.ID)
			}
			if _, exists := seenReleaseSequences[item.ReleaseSeq]; exists {
				return nil, corruptSnapshot("duplicate release sequence %d", item.ReleaseSeq)
			}
			seenReleaseSequences[item.ReleaseSeq] = struct{}{}
			releasedCount++
		default:
			return nil, corruptSnapshot("unknown status %q", item.Status)
		}

		seenIDs[item.ID] = struct{}{}
		seenKeys[key] = struct{}{}
		record := &quarantineRecord{
			id:         item.ID,
			source:     key,
			severity:   item.Severity,
			status:     item.Status,
			reason:     item.Reason,
			hits:       item.Hits,
			bytes:      item.Bytes,
			seq:        item.Seq,
			releaseSeq: item.ReleaseSeq,
		}

		ledger.files[record.id] = record
		ledger.keys[key] = record
		group := ledger.byPolicy[item.Policy]
		if group == nil {
			group = &policyGroup{name: item.Policy}
			ledger.byPolicy[item.Policy] = group
		}
		record.group = group
		ledger.appendPolicyLocked(group, record)
		ledger.severities[item.Severity]++
		ledger.rules[item.Rule]++
		totalBytes += record.bytes
		if record.status == StatusReleased {
			releasedRecords = append(releasedRecords, record)
		}
	}

	if totalBytes != dto.TotalBytes {
		return nil, corruptSnapshot("byte accounting mismatch")
	}
	if quarantinedCount != dto.Quarantined || releasedCount != dto.Released {
		return nil, corruptSnapshot("status count mismatch")
	}
	if len(ledger.byPolicy) != dto.Stats.Policies {
		return nil, corruptSnapshot("policy index accounting mismatch")
	}

	sort.Slice(releasedRecords, func(i, j int) bool {
		return releasedRecords[i].releaseSeq < releasedRecords[j].releaseSeq
	})
	for _, record := range releasedRecords {
		ledger.appendReleaseLocked(record)
	}

	ledger.stats.Files = len(ledger.files)
	ledger.stats.Policies = len(ledger.byPolicy)
	ledger.stats.Bytes = totalBytes
	ledger.stats.Generation = ledger.generation
	ledger.stats.Restored++
	return ledger, nil
}
