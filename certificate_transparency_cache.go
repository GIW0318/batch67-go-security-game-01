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

// Errors reported by the certificate transparency cache.
var (
	ErrInvalidInput       = errors.New("invalid input")
	ErrEntryQuota         = errors.New("entry quota exhausted")
	ErrDomainQuota        = errors.New("domain quota exhausted")
	ErrPayloadBudget      = errors.New("payload budget exhausted")
	ErrEntryMissing       = errors.New("log entry not tracked")
	ErrAlreadyQuarantined = errors.New("entry already quarantined")
	ErrNotQuarantined     = errors.New("entry not quarantined")
	ErrCorruptSnapshot    = errors.New("malformed snapshot")
)

// Lifecycle states of one log entry.
const (
	StatusAccepted    = "accepted"
	StatusQuarantined = "quarantined"
)

// Config bounds one certificate transparency cache instance.
type Config struct {
	MaxEntries        int
	MaxDomains        int
	MaxEntryBytes     int
	BatchLimit        int
	RetainQuarantined int
	ByteBudget        int
}

// Stats counts the activity of one certificate transparency cache instance.
type Stats struct {
	Entries     int
	Recorded    int
	Added       int
	Duplicates  int
	Quarantined int
	Released    int
	Purged      int
	Restored    int
	Batches     int
	Domains     int
	Bytes       int
	Generation  uint64
}

// EntryInput is one log entry announced by a certificate transparency log.
type EntryInput struct {
	LogID  string
	Index  uint64
	Domain string
	Issuer string
	Leaf   []byte
}

// RecordReceipt is the disposition of one recorded log entry.
type RecordReceipt struct {
	EntryID   string
	Duplicate bool
	Status    string
	Entries   int
	Domains   int
	Bytes     int
}

// BatchResult summarises one batch record.
type BatchResult struct {
	Submitted  int
	Added      int
	Duplicates int
	Rejected   int
	Entries    int
	Receipts   []RecordReceipt
}

// Verdict is the outcome of one quarantine or release request.
type Verdict struct {
	EntryID     string
	Status      string
	Quarantined bool
	Released    bool
	Reason      string
	Bytes       int
}

// LogEntry is the externally visible shape of one tracked log entry.
type LogEntry struct {
	EntryID string
	LogID   string
	Index   uint64
	Domain  string
	Issuer  string
	Status  string
	Bytes   int
}

// DomainBucket is the visible aggregate of one domain group in the domain
// index.
type DomainBucket struct {
	Domain      string
	Entries     int
	Quarantined int
	Bytes       int
}

// PurgeResult reports how much one cleanup removed.
type PurgeResult struct {
	Dropped int
	Bytes   int
	Domains int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Entries    int
	Domains    int
	Bytes      int
}

// entryRecord is the private state of one tracked log entry.
type entryRecord struct {
	id             string
	identity       entryIdentity
	domain         string
	issuer         string
	status         string
	reason         string
	leaf           []byte
	bytes          int
	seq            uint64
	quarantineSeq  uint64
	domainPrev     *entryRecord
	domainNext     *entryRecord
	quarantinePrev *entryRecord
	quarantineNext *entryRecord
}

// entryIdentity is the exact log identifier and log position pair. Keeping the
// fields separate avoids separator or escaping collisions.
type entryIdentity struct {
	logID string
	index uint64
}

// domainGroup keeps the aggregate and an insertion-ordered linked list. The
// list makes whole-domain removal and index unlinking O(removed) without a
// nested map for every domain.
type domainGroup struct {
	domain      string
	head        *entryRecord
	tail        *entryRecord
	entries     int
	quarantined int
	bytes       int
}

// CertificateTransparencyCache keeps tracked log entries, the domain index
// that groups them and one shared payload budget.
type CertificateTransparencyCache struct {
	mu               sync.Mutex
	cfg              Config
	generation       uint64
	seq              uint64
	quarantineSeq    uint64
	entries          map[string]*entryRecord
	positions        map[entryIdentity]*entryRecord
	byDomain         map[string]*domainGroup
	quarantineHead   *entryRecord
	quarantineTail   *entryRecord
	acceptedCount    int
	quarantinedCount int
	stats            Stats
	mark             Watermark
	marked           bool
}

// NewCertificateTransparencyCache builds an empty cache with the given bounds.
func NewCertificateTransparencyCache(cfg Config) *CertificateTransparencyCache {
	return &CertificateTransparencyCache{
		cfg:        cfg,
		generation: 1,
		entries:    make(map[string]*entryRecord),
		positions:  make(map[entryIdentity]*entryRecord),
		byDomain:   make(map[string]*domainGroup),
		stats:      Stats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxEntries > 0 &&
		cfg.MaxDomains > 0 &&
		cfg.MaxEntryBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.RetainQuarantined > 0 &&
		cfg.ByteBudget > 0
}

func entryView(rec *entryRecord) LogEntry {
	return LogEntry{
		EntryID: rec.id,
		LogID:   rec.identity.logID,
		Index:   rec.identity.index,
		Domain:  rec.domain,
		Issuer:  rec.issuer,
		Status:  rec.status,
		Bytes:   rec.bytes,
	}
}

func receiptFor(rec *entryRecord, duplicate bool, entryCount, domainCount int) RecordReceipt {
	return RecordReceipt{
		EntryID:   rec.id,
		Duplicate: duplicate,
		Status:    rec.status,
		Entries:   entryCount,
		Domains:   domainCount,
		Bytes:     rec.bytes,
	}
}

// Config returns the bounds the instance was built with.
func (c *CertificateTransparencyCache) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds after validating them.
func (c *CertificateTransparencyCache) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// Record stores one log entry, treating the log identifier and log index pair
// as the entry identity.
func (c *CertificateTransparencyCache) Record(in EntryInput) (RecordReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.recordLocked(in)
}

// RecordBatch stores a run of log entries in one call.
func (c *CertificateTransparencyCache) RecordBatch(items []EntryInput) (BatchResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(items) > c.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}

	c.stats.Batches++
	result := BatchResult{
		Submitted: len(items),
		Receipts:  make([]RecordReceipt, 0, len(items)),
	}
	for _, item := range items {
		receipt, err := c.recordLocked(item)
		if err != nil {
			result.Rejected++
			result.Receipts = append(result.Receipts, RecordReceipt{})
			continue
		}
		result.Receipts = append(result.Receipts, receipt)
		if receipt.Duplicate {
			result.Duplicates++
		} else {
			result.Added++
		}
	}
	result.Entries = len(c.entries)
	return result, nil
}

func (c *CertificateTransparencyCache) recordLocked(in EntryInput) (RecordReceipt, error) {
	if in.LogID == "" || in.Domain == "" || in.Issuer == "" ||
		len(in.Leaf) == 0 || len(in.Leaf) > c.cfg.MaxEntryBytes {
		return RecordReceipt{}, ErrInvalidInput
	}

	identity := entryIdentity{logID: in.LogID, index: in.Index}
	if existing := c.positions[identity]; existing != nil {
		c.stats.Recorded++
		c.stats.Duplicates++
		return receiptFor(existing, true, len(c.entries), len(c.byDomain)), nil
	}

	if len(c.entries) >= c.cfg.MaxEntries {
		return RecordReceipt{}, ErrEntryQuota
	}
	group := c.byDomain[in.Domain]
	if group == nil && len(c.byDomain) >= c.cfg.MaxDomains {
		return RecordReceipt{}, ErrDomainQuota
	}
	if c.stats.Bytes+len(in.Leaf) > c.cfg.ByteBudget {
		return RecordReceipt{}, ErrPayloadBudget
	}

	c.seq++
	leaf := make([]byte, len(in.Leaf))
	copy(leaf, in.Leaf)
	rec := &entryRecord{
		id:       "CT-" + strconv.FormatUint(c.seq, 10),
		identity: identity,
		domain:   in.Domain,
		issuer:   in.Issuer,
		status:   StatusAccepted,
		leaf:     leaf,
		bytes:    len(leaf),
		seq:      c.seq,
	}

	c.entries[rec.id] = rec
	c.positions[identity] = rec
	if group == nil {
		group = &domainGroup{domain: in.Domain}
		c.byDomain[in.Domain] = group
	}
	c.appendDomainLocked(group, rec)
	c.acceptedCount++
	c.stats.Recorded++
	c.stats.Added++
	c.stats.Entries = len(c.entries)
	c.stats.Domains = len(c.byDomain)
	c.stats.Bytes += rec.bytes

	return receiptFor(rec, false, c.stats.Entries, c.stats.Domains), nil
}

// Quarantine moves one accepted entry into quarantine with the given reason.
func (c *CertificateTransparencyCache) Quarantine(entryID, reason string) (Verdict, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if entryID == "" {
		return Verdict{}, ErrInvalidInput
	}
	if reason == "" {
		return Verdict{}, ErrInvalidInput
	}
	rec := c.entries[entryID]
	if rec == nil {
		return Verdict{}, ErrEntryMissing
	}
	if rec.status == StatusQuarantined {
		return Verdict{}, ErrAlreadyQuarantined
	}

	rec.status = StatusQuarantined
	rec.reason = reason
	c.quarantineSeq++
	rec.quarantineSeq = c.quarantineSeq
	c.appendQuarantineLocked(rec)
	c.acceptedCount--
	c.quarantinedCount++
	if group := c.byDomain[rec.domain]; group != nil {
		group.quarantined++
	}
	c.stats.Quarantined++

	return Verdict{
		EntryID:     rec.id,
		Status:      rec.status,
		Quarantined: true,
		Reason:      rec.reason,
		Bytes:       rec.bytes,
	}, nil
}

// Release moves one quarantined entry back to accepted.
func (c *CertificateTransparencyCache) Release(entryID string) (Verdict, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if entryID == "" {
		return Verdict{}, ErrInvalidInput
	}
	rec := c.entries[entryID]
	if rec == nil {
		return Verdict{}, ErrEntryMissing
	}
	if rec.status != StatusQuarantined {
		return Verdict{}, ErrNotQuarantined
	}

	c.removeQuarantineLocked(rec)
	rec.status = StatusAccepted
	rec.reason = ""
	rec.quarantineSeq = 0
	c.quarantinedCount--
	c.acceptedCount++
	if group := c.byDomain[rec.domain]; group != nil {
		group.quarantined--
	}
	c.stats.Released++

	return Verdict{
		EntryID:  rec.id,
		Status:   rec.status,
		Released: true,
		Reason:   "",
		Bytes:    rec.bytes,
	}, nil
}

// PurgeQuarantined drops the oldest quarantined entries beyond the retention
// count.
func (c *CertificateTransparencyCache) PurgeQuarantined(keep int) (PurgeResult, error) {
	if keep < 0 {
		return PurgeResult{}, ErrInvalidInput
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	result := PurgeResult{}
	excess := c.quarantinedCount - keep
	for i := 0; i < excess && c.quarantineHead != nil; i++ {
		rec := c.quarantineHead
		result.Dropped++
		result.Bytes += rec.bytes
		if c.removeRecordLocked(rec) {
			result.Domains++
		}
	}
	c.stats.Purged += result.Dropped
	return result, nil
}

// DropDomain drops every entry tracked under one domain.
func (c *CertificateTransparencyCache) DropDomain(domain string) (PurgeResult, error) {
	if domain == "" {
		return PurgeResult{}, ErrInvalidInput
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	group := c.byDomain[domain]
	if group == nil {
		return PurgeResult{}, ErrEntryMissing
	}

	result := PurgeResult{}
	for rec := group.head; rec != nil; {
		next := rec.domainNext
		result.Dropped++
		result.Bytes += rec.bytes
		if c.removeRecordLocked(rec) {
			result.Domains++
		}
		rec = next
	}
	c.stats.Purged += result.Dropped
	return result, nil
}

func (c *CertificateTransparencyCache) appendDomainLocked(group *domainGroup, rec *entryRecord) {
	rec.domainPrev = group.tail
	rec.domainNext = nil
	if group.tail != nil {
		group.tail.domainNext = rec
	} else {
		group.head = rec
	}
	group.tail = rec
	group.entries++
	group.bytes += rec.bytes
	if rec.status == StatusQuarantined {
		group.quarantined++
	}
}

func (c *CertificateTransparencyCache) unlinkDomainLocked(rec *entryRecord) bool {
	group := c.byDomain[rec.domain]
	if group == nil {
		return false
	}
	if rec.domainPrev != nil {
		rec.domainPrev.domainNext = rec.domainNext
	} else if group.head == rec {
		group.head = rec.domainNext
	}
	if rec.domainNext != nil {
		rec.domainNext.domainPrev = rec.domainPrev
	} else if group.tail == rec {
		group.tail = rec.domainPrev
	}
	rec.domainPrev = nil
	rec.domainNext = nil

	group.entries--
	if rec.status == StatusQuarantined {
		group.quarantined--
	}
	group.bytes -= rec.bytes
	if group.entries == 0 {
		delete(c.byDomain, rec.domain)
		return true
	}
	return false
}

func (c *CertificateTransparencyCache) appendQuarantineLocked(rec *entryRecord) {
	rec.quarantinePrev = c.quarantineTail
	rec.quarantineNext = nil
	if c.quarantineTail != nil {
		c.quarantineTail.quarantineNext = rec
	} else {
		c.quarantineHead = rec
	}
	c.quarantineTail = rec
}

func (c *CertificateTransparencyCache) removeQuarantineLocked(rec *entryRecord) {
	if rec.quarantinePrev != nil {
		rec.quarantinePrev.quarantineNext = rec.quarantineNext
	} else if c.quarantineHead == rec {
		c.quarantineHead = rec.quarantineNext
	}
	if rec.quarantineNext != nil {
		rec.quarantineNext.quarantinePrev = rec.quarantinePrev
	} else if c.quarantineTail == rec {
		c.quarantineTail = rec.quarantinePrev
	}
	rec.quarantinePrev = nil
	rec.quarantineNext = nil
}

func (c *CertificateTransparencyCache) removeRecordLocked(rec *entryRecord) bool {
	delete(c.entries, rec.id)
	delete(c.positions, rec.identity)

	if rec.status == StatusQuarantined {
		c.removeQuarantineLocked(rec)
		c.quarantinedCount--
	} else {
		c.acceptedCount--
	}
	domainRemoved := c.unlinkDomainLocked(rec)

	c.stats.Entries--
	c.stats.Domains = len(c.byDomain)
	c.stats.Bytes -= rec.bytes
	return domainRemoved
}

// Entry reports one tracked log entry by identifier.
func (c *CertificateTransparencyCache) Entry(entryID string) (LogEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec := c.entries[entryID]
	if rec == nil {
		return LogEntry{}, false
	}
	return entryView(rec), true
}

// Lookup reports the entry recorded for one log identifier and log index.
func (c *CertificateTransparencyCache) Lookup(logID string, index uint64) (LogEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec := c.positions[entryIdentity{logID: logID, index: index}]
	if rec == nil {
		return LogEntry{}, false
	}
	return entryView(rec), true
}

// EntryIDs reports the tracked entry identifiers in lexical order.
func (c *CertificateTransparencyCache) EntryIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]string, 0, len(c.entries))
	for id := range c.entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// DomainBucket reports the index aggregate of one domain.
func (c *CertificateTransparencyCache) DomainBucket(domain string) (DomainBucket, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	group := c.byDomain[domain]
	if group == nil {
		return DomainBucket{}, false
	}
	return DomainBucket{
		Domain:      group.domain,
		Entries:     group.entries,
		Quarantined: group.quarantined,
		Bytes:       group.bytes,
	}, true
}

// Domains reports the domain names present in the index in lexical order.
func (c *CertificateTransparencyCache) Domains() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	domains := make([]string, 0, len(c.byDomain))
	for domain := range c.byDomain {
		domains = append(domains, domain)
	}
	sort.Strings(domains)
	return domains
}

// DomainEntryIDs reports the entry identifiers filed under one domain, ordered
// by log index.
func (c *CertificateTransparencyCache) DomainEntryIDs(domain string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	group := c.byDomain[domain]
	if group == nil {
		return nil
	}
	records := make([]*entryRecord, 0, group.entries)
	for rec := group.head; rec != nil; rec = rec.domainNext {
		records = append(records, rec)
	}
	sort.SliceStable(records, func(i, j int) bool {
		left := records[i].identity
		right := records[j].identity
		if left.index != right.index {
			return left.index < right.index
		}
		if left.logID != right.logID {
			return left.logID < right.logID
		}
		return records[i].id < records[j].id
	})
	ids := make([]string, 0, len(records))
	for _, rec := range records {
		ids = append(ids, rec.id)
	}
	return ids
}

// EntryCount reports how many log entries are tracked.
func (c *CertificateTransparencyCache) EntryCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// DomainCount reports how many domains are present in the index.
func (c *CertificateTransparencyCache) DomainCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.byDomain)
}

// AcceptedCount reports how many tracked entries are accepted.
func (c *CertificateTransparencyCache) AcceptedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acceptedCount
}

// QuarantinedCount reports how many tracked entries are quarantined.
func (c *CertificateTransparencyCache) QuarantinedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.quarantinedCount
}

// Bytes reports the retained payload bytes of the instance.
func (c *CertificateTransparencyCache) Bytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Bytes
}

// Budget reports the current payload byte budget.
func (c *CertificateTransparencyCache) Budget() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.ByteBudget
}

// SetBudget replaces the payload byte budget after validating it.
func (c *CertificateTransparencyCache) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.ByteBudget = bytes
	return nil
}

// SetRetention replaces the quarantined entry retention count after validating
// it.
func (c *CertificateTransparencyCache) SetRetention(keep int) error {
	if keep <= 0 {
		return ErrInvalidInput
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.RetainQuarantined = keep
	return nil
}

// Checkpoint advances the instance generation and returns the new marker.
func (c *CertificateTransparencyCache) Checkpoint() (Watermark, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.generation++
	c.stats.Generation = c.generation
	c.mark = Watermark{
		Generation: c.generation,
		Entries:    len(c.entries),
		Domains:    len(c.byDomain),
		Bytes:      c.stats.Bytes,
	}
	c.marked = true
	return c.mark, nil
}

// Watermark reports the current checkpoint marker.
func (c *CertificateTransparencyCache) Watermark() (Watermark, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.marked {
		return Watermark{}, false
	}
	return c.mark, true
}

// Generation reports the current checkpoint generation.
func (c *CertificateTransparencyCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Stats reports the counters of the instance.
func (c *CertificateTransparencyCache) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Snapshot exports an opaque copy of the whole instance.
func (c *CertificateTransparencyCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	records := make([]*entryRecord, 0, len(c.entries))
	for _, rec := range c.entries {
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].seq < records[j].seq })

	dto := snapshotData{
		Config:        c.cfg,
		Generation:    c.generation,
		Seq:           c.seq,
		QuarantineSeq: c.quarantineSeq,
		Stats:         c.stats,
		Mark:          c.mark,
		Marked:        c.marked,
		Entries:       make([]snapshotEntry, 0, len(records)),
	}
	for _, rec := range records {
		dto.Entries = append(dto.Entries, snapshotEntry{
			ID:            rec.id,
			LogID:         rec.identity.logID,
			Index:         rec.identity.index,
			Domain:        rec.domain,
			Issuer:        rec.issuer,
			Status:        rec.status,
			Reason:        rec.reason,
			Leaf:          rec.leaf,
			Bytes:         rec.bytes,
			Seq:           rec.seq,
			QuarantineSeq: rec.quarantineSeq,
		})
	}

	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(&dto); err != nil {
		return nil, err
	}
	bodyBytes := body.Bytes()
	if uint64(len(bodyBytes)) > uint64(^uint32(0)) {
		return nil, fmt.Errorf("snapshot is too large")
	}

	out := make([]byte, snapshotHeaderSize+len(bodyBytes))
	copy(out[:snapshotMagicLen], snapshotMagic)
	binary.BigEndian.PutUint16(out[8:10], snapshotVersion)
	binary.BigEndian.PutUint32(out[10:14], uint32(len(bodyBytes)))
	binary.BigEndian.PutUint32(out[14:18], crc32.ChecksumIEEE(bodyBytes))
	copy(out[snapshotHeaderSize:], bodyBytes)
	return out, nil
}

// Restore replaces the instance state with a snapshot.
func (c *CertificateTransparencyCache) Restore(data []byte) error {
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
	c.quarantineSeq = restored.quarantineSeq
	c.entries = restored.entries
	c.positions = restored.positions
	c.byDomain = restored.byDomain
	c.quarantineHead = restored.quarantineHead
	c.quarantineTail = restored.quarantineTail
	c.acceptedCount = restored.acceptedCount
	c.quarantinedCount = restored.quarantinedCount
	c.stats = restored.stats
	c.mark = restored.mark
	c.marked = restored.marked
	return nil
}

const (
	snapshotMagic      = "CTTCACHE"
	snapshotMagicLen   = 8
	snapshotVersion    = uint16(1)
	snapshotHeaderSize = 18
)

type snapshotEntry struct {
	ID            string
	LogID         string
	Index         uint64
	Domain        string
	Issuer        string
	Status        string
	Reason        string
	Leaf          []byte
	Bytes         int
	Seq           uint64
	QuarantineSeq uint64
}

type snapshotData struct {
	Config        Config
	Generation    uint64
	Seq           uint64
	QuarantineSeq uint64
	Stats         Stats
	Mark          Watermark
	Marked        bool
	Entries       []snapshotEntry
}

func corruptSnapshot(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorruptSnapshot, fmt.Sprintf(format, args...))
}

func decodeSnapshot(data []byte) (*snapshotData, error) {
	if len(data) < snapshotHeaderSize || string(data[:snapshotMagicLen]) != snapshotMagic {
		return nil, corruptSnapshot("bad magic or snapshot length")
	}
	version := binary.BigEndian.Uint16(data[8:10])
	bodyLength := int(binary.BigEndian.Uint32(data[10:14]))
	checksum := binary.BigEndian.Uint32(data[14:18])
	if version != snapshotVersion || snapshotHeaderSize+bodyLength != len(data) {
		return nil, corruptSnapshot("unsupported snapshot framing")
	}
	body := data[snapshotHeaderSize:]
	if crc32.ChecksumIEEE(body) != checksum {
		return nil, corruptSnapshot("snapshot checksum mismatch")
	}

	var dto snapshotData
	if err := gob.NewDecoder(bytes.NewReader(body)).Decode(&dto); err != nil {
		return nil, corruptSnapshot("snapshot decode failed: %v", err)
	}
	return &dto, nil
}

func buildRestoredCache(dto *snapshotData) (*CertificateTransparencyCache, error) {
	if !validSnapshotConfig(dto.Config) {
		return nil, corruptSnapshot("invalid configuration")
	}
	if dto.Generation == 0 || dto.Stats.Generation != dto.Generation {
		return nil, corruptSnapshot("generation accounting mismatch")
	}
	if dto.Stats.Entries != len(dto.Entries) || dto.Stats.Bytes < 0 || dto.Stats.Domains < 0 {
		return nil, corruptSnapshot("entry or byte accounting mismatch")
	}
	if dto.Stats.Recorded != dto.Stats.Added+dto.Stats.Duplicates {
		return nil, corruptSnapshot("record counter mismatch")
	}
	if dto.Stats.Added < dto.Stats.Purged || dto.Stats.Added-dto.Stats.Purged != len(dto.Entries) {
		return nil, corruptSnapshot("add or purge counter mismatch")
	}
	if dto.Marked && dto.Mark.Generation != dto.Generation {
		return nil, corruptSnapshot("checkpoint generation mismatch")
	}

	c := &CertificateTransparencyCache{
		cfg:           dto.Config,
		generation:    dto.Generation,
		seq:           dto.Seq,
		quarantineSeq: dto.QuarantineSeq,
		entries:       make(map[string]*entryRecord, len(dto.Entries)),
		positions:     make(map[entryIdentity]*entryRecord, len(dto.Entries)),
		byDomain:      make(map[string]*domainGroup),
		stats:         dto.Stats,
		mark:          dto.Mark,
		marked:        dto.Marked,
	}

	seenIDs := make(map[string]struct{}, len(dto.Entries))
	seenIdentities := make(map[entryIdentity]struct{}, len(dto.Entries))
	seenQuarantineSeqs := make(map[uint64]struct{}, len(dto.Entries))
	quarantined := make([]*entryRecord, 0)
	totalBytes := 0

	for _, item := range dto.Entries {
		if item.ID == "" || item.LogID == "" || item.Domain == "" || item.Issuer == "" {
			return nil, corruptSnapshot("empty entry field")
		}
		if item.Bytes <= 0 || item.Bytes != len(item.Leaf) {
			return nil, corruptSnapshot("invalid payload bytes for %q", item.ID)
		}
		if item.Seq == 0 || item.Seq > dto.Seq {
			return nil, corruptSnapshot("invalid entry sequence for %q", item.ID)
		}
		identity := entryIdentity{logID: item.LogID, index: item.Index}
		if _, exists := seenIDs[item.ID]; exists {
			return nil, corruptSnapshot("duplicate entry identifier %q", item.ID)
		}
		if _, exists := seenIdentities[identity]; exists {
			return nil, corruptSnapshot("duplicate log identity %q/%d", item.LogID, item.Index)
		}
		switch item.Status {
		case StatusAccepted:
			if item.Reason != "" || item.QuarantineSeq != 0 {
				return nil, corruptSnapshot("accepted entry carries quarantine state %q", item.ID)
			}
		case StatusQuarantined:
			if item.Reason == "" || item.QuarantineSeq == 0 || item.QuarantineSeq > dto.QuarantineSeq {
				return nil, corruptSnapshot("invalid quarantine order for %q", item.ID)
			}
			if _, exists := seenQuarantineSeqs[item.QuarantineSeq]; exists {
				return nil, corruptSnapshot("duplicate quarantine sequence %d", item.QuarantineSeq)
			}
			seenQuarantineSeqs[item.QuarantineSeq] = struct{}{}
		default:
			return nil, corruptSnapshot("unknown entry status %q", item.Status)
		}

		seenIDs[item.ID] = struct{}{}
		seenIdentities[identity] = struct{}{}
		rec := &entryRecord{
			id:            item.ID,
			identity:      identity,
			domain:        item.Domain,
			issuer:        item.Issuer,
			status:        item.Status,
			reason:        item.Reason,
			leaf:          append([]byte(nil), item.Leaf...),
			bytes:         item.Bytes,
			seq:           item.Seq,
			quarantineSeq: item.QuarantineSeq,
		}
		c.entries[rec.id] = rec
		c.positions[identity] = rec
		group := c.byDomain[rec.domain]
		if group == nil {
			group = &domainGroup{domain: rec.domain}
			c.byDomain[rec.domain] = group
		}
		c.appendDomainLocked(group, rec)
		totalBytes += rec.bytes
		if rec.status == StatusQuarantined {
			c.quarantinedCount++
			quarantined = append(quarantined, rec)
		} else {
			c.acceptedCount++
		}
	}

	if totalBytes != c.stats.Bytes {
		return nil, corruptSnapshot("payload byte accounting mismatch")
	}
	if len(c.byDomain) != c.stats.Domains {
		return nil, corruptSnapshot("domain index accounting mismatch")
	}
	if c.acceptedCount+c.quarantinedCount != len(c.entries) {
		return nil, corruptSnapshot("lifecycle count mismatch")
	}

	sort.Slice(quarantined, func(i, j int) bool {
		return quarantined[i].quarantineSeq < quarantined[j].quarantineSeq
	})
	for _, rec := range quarantined {
		c.appendQuarantineLocked(rec)
	}

	c.stats.Restored++
	c.stats.Generation = c.generation
	return c, nil
}

func validSnapshotConfig(cfg Config) bool {
	return cfg.MaxEntries >= 0 &&
		cfg.MaxDomains >= 0 &&
		cfg.MaxEntryBytes >= 0 &&
		cfg.BatchLimit >= 0 &&
		cfg.RetainQuarantined >= 0 &&
		cfg.ByteBudget >= 0
}
