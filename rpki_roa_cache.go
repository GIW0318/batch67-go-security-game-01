package task

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Errors reported by the origin validator.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrRecordExists       = errors.New("roa record already exists")
	ErrRecordMissing      = errors.New("roa record not found")
	ErrRecordLimit        = errors.New("roa capacity reached")
	ErrSerialDuplicate    = errors.New("roa serial already registered")
	ErrSerialUnknown      = errors.New("roa serial is not known")
	ErrPrefixLength       = errors.New("prefix length is out of bounds")
	ErrGenerationMismatch = errors.New("generation does not match the roa index")
	ErrTicketUnknown      = errors.New("reload ticket is not open")
	ErrTicketStale        = errors.New("reload ticket no longer matches the index")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

const maxCachedVerdicts = 1 << 16

// Verdict statuses reported for one origin check.
const (
	OriginValid   = "valid"
	OriginInvalid = "invalid"
	OriginUnknown = "unknown"
	OriginStale   = "stale"
)

// Config bounds one origin validator. MaxROAs is how many active ROA records
// the index holds, MaxPrefixLen the longest prefix length a record or query may
// use, SerialWindow how many recent withdrawal tombstones are retained and
// SweepBudget how many tombstones one sweep pass may inspect.
type Config struct {
	MaxROAs      int
	MaxPrefixLen int
	SerialWindow int
	SweepBudget  int
}

// ROARecord is one registered route origin authorisation.
type ROARecord struct {
	ASN        string
	Prefix     string
	MaxLength  int
	Serial     string
	Generation uint64
}

// OriginQuery is one origin check with the generation the caller observed.
type OriginQuery struct {
	ASN        string
	Prefix     string
	Generation uint64
}

// OriginVerdict is the outcome of one origin check.
type OriginVerdict struct {
	ASN        string
	Prefix     string
	Status     string
	Reason     string
	Serial     string
	Generation uint64
}

// ReloadReport is the outcome of one full replacement of the ROA index.
type ReloadReport struct {
	Added      int
	Removed    int
	Kept       int
	Records    int
	Generation uint64
}

// SweepReport is the outcome of one bounded tombstone sweep.
type SweepReport struct {
	Examined   int
	Purged     int
	Retained   int
	BudgetLeft int
	Generation uint64
}

// ReloadTicket is a staged replacement of the ROA index.
type ReloadTicket struct {
	TicketID   string
	Records    int
	Generation uint64
}

// OriginAudit is a consistency read of the validator.
type OriginAudit struct {
	Records    int
	Withdrawn  int
	Cached     int
	Orphans    int
	Bytes      int
	Generation uint64
}

// OriginStats counts the activity of one origin validator.
type OriginStats struct {
	Records    int
	Valid      int64
	Invalid    int64
	Unknown    int64
	Stale      int64
	Rejected   int64
	Withdrawn  int64
	Reloads    int64
	Sweeps     int64
	Generation uint64
}

type originKey struct {
	asn    string
	prefix uint64
}

type queryKey struct {
	asn    string
	prefix uint64
}

type storedROA struct {
	rec    ROARecord
	prefix uint64
}

type reloadTicketData struct {
	records    []storedROA
	generation uint64
}

type snapshotCacheEntry struct {
	ASN        string `json:"asn"`
	Prefix     uint64 `json:"prefix"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	Serial     string `json:"serial"`
	Generation uint64 `json:"generation"`
}

type snapshotTicket struct {
	TicketID   string      `json:"ticket_id"`
	Records    []ROARecord `json:"records"`
	Generation uint64      `json:"generation"`
}

type snapshotState struct {
	Version    int                  `json:"version"`
	Config     Config               `json:"config"`
	Generation uint64               `json:"generation"`
	TicketSeq  uint64               `json:"ticket_seq"`
	Records    []ROARecord          `json:"records"`
	Withdrawn  []string             `json:"withdrawn"`
	Cache      []snapshotCacheEntry `json:"cache"`
	Tickets    []snapshotTicket     `json:"tickets"`
	Stats      OriginStats          `json:"stats"`
}

// OriginValidator arbitrates ROA records, the covering index, withdrawal
// tombstones and the conclusion cache that validation, reload and sweep share.
type OriginValidator struct {
	cfg Config

	mu           sync.Mutex
	generation   uint64
	ticketSeq    uint64
	records      map[string]storedROA
	origins      map[originKey]string
	prefixCounts map[uint64]int
	withdrawn    []string
	withdrawnSet map[string]struct{}
	cache        map[queryKey]OriginVerdict
	tickets      map[string]reloadTicketData
	stats        OriginStats
}

// NewOriginValidator builds an empty validator at generation 1.
func NewOriginValidator(cfg Config) *OriginValidator {
	return &OriginValidator{
		cfg:          cfg,
		generation:   1,
		records:      make(map[string]storedROA),
		origins:      make(map[originKey]string),
		prefixCounts: make(map[uint64]int),
		withdrawn:    make([]string, 0),
		withdrawnSet: make(map[string]struct{}),
		cache:        make(map[queryKey]OriginVerdict),
		tickets:      make(map[string]reloadTicketData),
		stats:        OriginStats{Generation: 1},
	}
}

// Config returns the bounds the validator was built with.
func (v *OriginValidator) Config() Config {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cfg
}

// Generation reports the current ROA index generation.
func (v *OriginValidator) Generation() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.generation
}

// Stats returns the counters of the validator.
func (v *OriginValidator) Stats() OriginStats {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stats
}

// ROCount reports how many active ROA records the index holds.
func (v *OriginValidator) ROCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.records)
}

// ResidentBytes reports the resident size of the ROA index and its cache.
func (v *OriginValidator) ResidentBytes() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.residentLocked()
}

// Record reports one active record by serial.
func (v *OriginValidator) Record(serial string) (ROARecord, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	st, ok := v.records[serial]
	if !ok {
		return ROARecord{}, false
	}
	return st.rec, true
}

// Records reports every active record in ascending prefix then serial order.
func (v *OriginValidator) Records() []ROARecord {
	v.mu.Lock()
	defer v.mu.Unlock()
	records := make([]ROARecord, 0, len(v.records))
	for _, st := range v.records {
		records = append(records, st.rec)
	}
	sort.Slice(records, func(i, j int) bool {
		return lessRecord(records[i], records[j])
	})
	return records
}

// Covered reports every active record of one ASN in ascending prefix order.
func (v *OriginValidator) Covered(asn string) []ROARecord {
	v.mu.Lock()
	defer v.mu.Unlock()
	records := make([]ROARecord, 0)
	for _, st := range v.records {
		if st.rec.ASN == asn {
			records = append(records, st.rec)
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return lessRecord(records[i], records[j])
	})
	return records
}

// Withdrawn reports the retained withdrawal tombstones, oldest first.
func (v *OriginValidator) Withdrawn() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.withdrawn...)
}

// AddROA registers one record. The ASN, prefix and serial must not be empty,
// the prefix must carry a length inside the configured bound, the maximum
// length must lie between the prefix length and the configured bound, the
// serial must not be active or retained and the active count must stay below
// MaxROAs. A successful add advances the generation.
func (v *OriginValidator) AddROA(rec ROARecord) (ROARecord, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	stored, err := v.addBatchLocked([]ROARecord{rec})
	if err != nil {
		v.rejectLocked()
		return ROARecord{}, err
	}
	return stored[0], nil
}

// AddROABatch registers every record or none. Within one batch serials, ASN and
// prefix pairs must be unique.
func (v *OriginValidator) AddROABatch(recs []ROARecord) ([]ROARecord, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	stored, err := v.addBatchLocked(recs)
	if err != nil {
		v.rejectLocked()
		return nil, err
	}
	return stored, nil
}

// Validate checks one origin against the covering index at the generation the
// caller observed. A generation that is not current is reported as stale. A
// query covered by a record of the same ASN and within its maximum length is
// valid; a query covered only by other ASNs is invalid; a query no record
// covers is unknown.
func (v *OriginValidator) Validate(asn, prefix string, generation uint64) (OriginVerdict, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.validateInputLocked(asn, prefix, generation, true)
}

func (v *OriginValidator) validateInputLocked(asn, prefix string, generation uint64, account bool) (OriginVerdict, error) {
	if asn == "" || prefix == "" {
		if account {
			v.rejectLocked()
		}
		return OriginVerdict{}, ErrInvalidArgument
	}
	ip, bits, err := parseIPv4Prefix(prefix)
	if err != nil {
		if account {
			v.rejectLocked()
		}
		return OriginVerdict{}, err
	}
	if bits > v.cfg.MaxPrefixLen {
		if account {
			v.rejectLocked()
		}
		return OriginVerdict{}, ErrPrefixLength
	}
	verdict := v.validateLocked(asn, prefix, ip, bits, generation, account)
	return verdict, nil
}

// ValidateBatch checks every query in order and stops at the first error.
func (v *OriginValidator) ValidateBatch(queries []OriginQuery) ([]OriginVerdict, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	verdicts := make([]OriginVerdict, 0, len(queries))
	for _, query := range queries {
		verdict, err := v.validateInputLocked(query.ASN, query.Prefix, query.Generation, false)
		if err != nil {
			v.rejectLocked()
			return verdicts, err
		}
		verdicts = append(verdicts, verdict)
	}
	return verdicts, nil
}

// WithdrawROA retires the record with the given serial and reports how many
// records were retired. The serial must be active; a retired serial becomes a
// tombstone and cannot be reused while it is retained.
func (v *OriginValidator) WithdrawROA(serial string) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if serial == "" {
		v.rejectLocked()
		return 0, ErrInvalidArgument
	}
	st, ok := v.records[serial]
	if !ok {
		v.rejectLocked()
		return 0, ErrSerialUnknown
	}
	v.removeStoredLocked(st)
	v.addTombstoneLocked(serial)
	v.generation++
	v.stats.Withdrawn++
	v.clearCacheLocked()
	v.refreshLocked()
	return 1, nil
}

// WithdrawASN retires every active record of one ASN and reports how many were
// retired.
func (v *OriginValidator) WithdrawASN(asn string) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if asn == "" {
		v.rejectLocked()
		return 0, ErrInvalidArgument
	}
	retired := make([]storedROA, 0)
	for _, st := range v.records {
		if st.rec.ASN == asn {
			retired = append(retired, st)
		}
	}
	if len(retired) == 0 {
		v.rejectLocked()
		return 0, ErrRecordMissing
	}
	sort.Slice(retired, func(i, j int) bool {
		return lessRecord(retired[i].rec, retired[j].rec)
	})
	for _, st := range retired {
		v.removeStoredLocked(st)
		v.addTombstoneLocked(st.rec.Serial)
	}
	v.generation++
	v.stats.Withdrawn += int64(len(retired))
	v.clearCacheLocked()
	v.refreshLocked()
	return len(retired), nil
}

// Reload replaces the whole active index with the given records atomically. A
// record that is already active with the same ASN, prefix, maximum length and
// serial is kept rather than re-added. A successful reload advances the
// generation.
func (v *OriginValidator) Reload(recs []ROARecord) (ReloadReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	prepared, err := v.prepareReloadLocked(recs)
	if err != nil {
		v.rejectLocked()
		return ReloadReport{}, err
	}
	return v.applyReloadLocked(prepared), nil
}

// BeginReload stages one full replacement of the active index and records the
// generation the caller observed. The batch is validated exactly like Reload
// but nothing is applied.
func (v *OriginValidator) BeginReload(recs []ROARecord) (ReloadTicket, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	prepared, err := v.prepareReloadLocked(recs)
	if err != nil {
		v.rejectLocked()
		return ReloadTicket{}, err
	}
	for {
		v.ticketSeq++
		ticketID := "reload-" + strconv.FormatUint(v.ticketSeq, 10)
		if _, exists := v.tickets[ticketID]; !exists {
			v.tickets[ticketID] = reloadTicketData{records: prepared, generation: v.generation}
			return ReloadTicket{TicketID: ticketID, Records: len(prepared), Generation: v.generation}, nil
		}
	}
}

// CommitReload applies one staged replacement. The ticket must be open and the
// index generation must still be the one recorded when the batch was staged;
// otherwise the ticket is stale and no record changes.
func (v *OriginValidator) CommitReload(ticketID string) (ReloadReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	ticket, ok := v.tickets[ticketID]
	if !ok {
		v.rejectLocked()
		return ReloadReport{}, ErrTicketUnknown
	}
	if ticket.generation != v.generation {
		v.rejectLocked()
		return ReloadReport{}, ErrTicketStale
	}
	report := v.applyReloadLocked(ticket.records)
	delete(v.tickets, ticketID)
	return report, nil
}

// AbortReload closes one staged replacement without applying it.
func (v *OriginValidator) AbortReload(ticketID string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.tickets[ticketID]; !ok {
		v.rejectLocked()
		return ErrTicketUnknown
	}
	delete(v.tickets, ticketID)
	return nil
}

// Configure replaces the bounds. Every bound must be positive, MaxPrefixLen
// must not exceed 32 and MaxROAs must be able to hold the active records. A
// successful configuration advances the generation.
func (v *OriginValidator) Configure(cfg Config) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := validateConfig(cfg); err != nil {
		v.rejectLocked()
		return err
	}
	if len(v.records) > cfg.MaxROAs {
		v.rejectLocked()
		return ErrRecordLimit
	}
	for _, st := range v.records {
		if int(st.prefix&0xff) > cfg.MaxPrefixLen || st.rec.MaxLength > cfg.MaxPrefixLen {
			v.rejectLocked()
			return ErrPrefixLength
		}
	}
	v.cfg = cfg
	v.generation++
	v.clearCacheLocked()
	v.refreshLocked()
	return nil
}

// Sweep inspects at most SweepBudget retained tombstones, oldest first, and
// purges those that fall outside SerialWindow. A pass that purges anything
// advances the generation.
func (v *OriginValidator) Sweep() (SweepReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	v.stats.Sweeps++
	report := SweepReport{BudgetLeft: v.cfg.SweepBudget, Generation: v.generation}
	excess := len(v.withdrawn) - v.cfg.SerialWindow
	if excess <= 0 {
		report.Retained = len(v.withdrawn)
		return report, nil
	}
	examined := excess
	if examined > v.cfg.SweepBudget {
		examined = v.cfg.SweepBudget
	}
	report.Examined = examined
	report.BudgetLeft = v.cfg.SweepBudget - examined
	purged := examined
	if purged > 0 {
		for _, serial := range v.withdrawn[:purged] {
			delete(v.withdrawnSet, serial)
		}
		v.withdrawn = v.withdrawn[purged:]
		report.Purged = purged
		v.generation++
		v.clearCacheLocked()
	}
	report.Retained = len(v.withdrawn)
	report.Generation = v.generation
	v.refreshLocked()
	return report, nil
}

// PurgeWithdrawn drops every retained tombstone and reports how many were
// dropped. A purge that drops anything advances the generation.
func (v *OriginValidator) PurgeWithdrawn() (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	dropped := len(v.withdrawn)
	if dropped == 0 {
		return 0, nil
	}
	v.withdrawn = make([]string, 0)
	v.withdrawnSet = make(map[string]struct{})
	v.generation++
	v.clearCacheLocked()
	v.refreshLocked()
	return dropped, nil
}

// Audit reports whether the record table, the tombstones and the cache agree.
func (v *OriginValidator) Audit() (OriginAudit, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	audit := OriginAudit{
		Records:    len(v.records),
		Withdrawn:  len(v.withdrawn),
		Cached:     len(v.cache),
		Bytes:      v.residentLocked(),
		Generation: v.generation,
	}
	orphans := 0
	if len(v.origins) != len(v.records) {
		orphans++
	}
	prefixTotal := 0
	for serial, st := range v.records {
		key := originKey{asn: st.rec.ASN, prefix: st.prefix}
		if v.origins[key] != serial {
			orphans++
		}
		if v.prefixCounts[st.prefix] < 1 {
			orphans++
		}
	}
	for _, count := range v.prefixCounts {
		prefixTotal += count
	}
	if prefixTotal != len(v.records) {
		orphans++
	}
	if len(v.withdrawnSet) != len(v.withdrawn) {
		orphans++
	}
	seenWithdrawn := make(map[string]struct{}, len(v.withdrawn))
	for _, serial := range v.withdrawn {
		if serial == "" {
			orphans++
			continue
		}
		if _, duplicate := seenWithdrawn[serial]; duplicate {
			orphans++
		}
		seenWithdrawn[serial] = struct{}{}
		if _, active := v.records[serial]; active {
			orphans++
		}
		if _, retained := v.withdrawnSet[serial]; !retained {
			orphans++
		}
	}
	for key, verdict := range v.cache {
		bits := int(key.prefix & 0xff)
		ip := uint32(key.prefix >> 8)
		actual := v.validateLockedNoStats(key.asn, key.asn, ip, bits, v.generation)
		if actual.Status != verdict.Status || actual.Serial != verdict.Serial {
			orphans++
		}
	}
	audit.Orphans = orphans
	return audit, nil
}

// Snapshot exports the validator as opaque bytes.
func (v *OriginValidator) Snapshot() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	records := make([]ROARecord, 0, len(v.records))
	for _, st := range v.records {
		records = append(records, st.rec)
	}
	sort.Slice(records, func(i, j int) bool {
		return lessRecord(records[i], records[j])
	})
	withdrawn := append([]string(nil), v.withdrawn...)
	cache := make([]snapshotCacheEntry, 0, len(v.cache))
	for key, verdict := range v.cache {
		cache = append(cache, snapshotCacheEntry{
			ASN:        key.asn,
			Prefix:     key.prefix,
			Status:     verdict.Status,
			Reason:     verdict.Reason,
			Serial:     verdict.Serial,
			Generation: verdict.Generation,
		})
	}
	sort.Slice(cache, func(i, j int) bool {
		if cache[i].ASN != cache[j].ASN {
			return cache[i].ASN < cache[j].ASN
		}
		return cache[i].Prefix < cache[j].Prefix
	})
	tickets := make([]snapshotTicket, 0, len(v.tickets))
	for ticketID, ticket := range v.tickets {
		recs := make([]ROARecord, 0, len(ticket.records))
		for _, st := range ticket.records {
			recs = append(recs, st.rec)
		}
		tickets = append(tickets, snapshotTicket{TicketID: ticketID, Records: recs, Generation: ticket.generation})
	}
	sort.Slice(tickets, func(i, j int) bool { return tickets[i].TicketID < tickets[j].TicketID })
	state := snapshotState{
		Version:    1,
		Config:     v.cfg,
		Generation: v.generation,
		TicketSeq:  v.ticketSeq,
		Records:    records,
		Withdrawn:  withdrawn,
		Cache:      cache,
		Tickets:    tickets,
		Stats:      v.stats,
	}
	body, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	const magic = "RPKIROA1"
	payload := make([]byte, 0, len(magic)+4+len(body)+sha256.Size)
	payload = append(payload, magic...)
	length := make([]byte, 4)
	binary.BigEndian.PutUint32(length, uint32(len(body)))
	payload = append(payload, length...)
	payload = append(payload, body...)
	digest := sha256.Sum256(body)
	payload = append(payload, digest[:]...)
	return payload, nil
}

// Restore replaces the whole validator state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (v *OriginValidator) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildRestoredValidator(state)
	if err != nil {
		return ErrBadSnapshot
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.cfg = restored.cfg
	v.generation = restored.generation
	v.ticketSeq = restored.ticketSeq
	v.records = restored.records
	v.origins = restored.origins
	v.prefixCounts = restored.prefixCounts
	v.withdrawn = restored.withdrawn
	v.withdrawnSet = restored.withdrawnSet
	v.cache = restored.cache
	v.tickets = restored.tickets
	v.stats = restored.stats
	return nil
}

func lessRecord(a, b ROARecord) bool {
	if a.Prefix != b.Prefix {
		return a.Prefix < b.Prefix
	}
	return a.Serial < b.Serial
}

func validateConfig(cfg Config) error {
	if cfg.MaxROAs <= 0 || cfg.MaxPrefixLen <= 0 || cfg.MaxPrefixLen > 32 ||
		cfg.SerialWindow <= 0 || cfg.SweepBudget <= 0 {
		return ErrInvalidArgument
	}
	return nil
}

func parseIPv4Prefix(prefix string) (uint32, int, error) {
	if prefix == "" {
		return 0, 0, ErrInvalidArgument
	}
	slash := strings.LastIndexByte(prefix, '/')
	if slash <= 0 || slash == len(prefix)-1 || strings.IndexByte(prefix[slash+1:], '/') >= 0 {
		return 0, 0, ErrInvalidArgument
	}
	addr, err := netip.ParseAddr(prefix[:slash])
	if err != nil || !addr.Is4() {
		return 0, 0, ErrInvalidArgument
	}
	bits, err := strconv.Atoi(prefix[slash+1:])
	if err != nil {
		return 0, 0, ErrInvalidArgument
	}
	if bits < 0 || bits > 32 {
		return 0, 0, ErrPrefixLength
	}
	octets := addr.As4()
	ip := uint32(octets[0])<<24 | uint32(octets[1])<<16 | uint32(octets[2])<<8 | uint32(octets[3])
	return ip & maskForBits(bits), bits, nil
}

func maskForBits(bits int) uint32 {
	if bits <= 0 {
		return 0
	}
	if bits >= 32 {
		return ^uint32(0)
	}
	return ^uint32(0) << (32 - bits)
}

func makePrefix(ip uint32, bits int) uint64 {
	return uint64(ip)<<8 | uint64(bits)
}

func (v *OriginValidator) prepareRecord(rec ROARecord) (storedROA, error) {
	if rec.ASN == "" || rec.Prefix == "" || rec.Serial == "" {
		return storedROA{}, ErrInvalidArgument
	}
	ip, bits, err := parseIPv4Prefix(rec.Prefix)
	if err != nil {
		return storedROA{}, err
	}
	if bits > v.cfg.MaxPrefixLen || rec.MaxLength < bits || rec.MaxLength > v.cfg.MaxPrefixLen {
		return storedROA{}, ErrPrefixLength
	}
	return storedROA{rec: rec, prefix: makePrefix(ip, bits)}, nil
}

func (v *OriginValidator) addBatchLocked(recs []ROARecord) ([]ROARecord, error) {
	prepared := make([]storedROA, 0, len(recs))
	seenSerials := make(map[string]struct{}, len(recs))
	seenOrigins := make(map[originKey]struct{}, len(recs))
	for _, rec := range recs {
		st, err := v.prepareRecord(rec)
		if err != nil {
			return nil, err
		}
		if _, active := v.records[st.rec.Serial]; active {
			return nil, ErrSerialDuplicate
		}
		if _, retained := v.withdrawnSet[st.rec.Serial]; retained {
			return nil, ErrSerialDuplicate
		}
		if _, duplicate := seenSerials[st.rec.Serial]; duplicate {
			return nil, ErrSerialDuplicate
		}
		key := originKey{asn: st.rec.ASN, prefix: st.prefix}
		if _, duplicate := seenOrigins[key]; duplicate {
			return nil, ErrRecordExists
		}
		if _, duplicate := v.origins[key]; duplicate {
			return nil, ErrRecordExists
		}
		seenSerials[st.rec.Serial] = struct{}{}
		seenOrigins[key] = struct{}{}
		prepared = append(prepared, st)
	}
	if len(prepared) == 0 {
		return []ROARecord{}, nil
	}
	if len(v.records)+len(prepared) > v.cfg.MaxROAs {
		return nil, ErrRecordLimit
	}
	v.generation++
	result := make([]ROARecord, 0, len(prepared))
	for _, st := range prepared {
		st.rec.Generation = v.generation
		v.insertStoredLocked(st)
		result = append(result, st.rec)
	}
	v.clearCacheLocked()
	v.refreshLocked()
	return result, nil
}

func (v *OriginValidator) prepareReloadLocked(recs []ROARecord) ([]storedROA, error) {
	prepared := make([]storedROA, 0, len(recs))
	seenSerials := make(map[string]struct{}, len(recs))
	seenOrigins := make(map[originKey]struct{}, len(recs))
	for _, rec := range recs {
		st, err := v.prepareRecord(rec)
		if err != nil {
			return nil, err
		}
		if _, duplicate := seenSerials[st.rec.Serial]; duplicate {
			return nil, ErrSerialDuplicate
		}
		if _, retained := v.withdrawnSet[st.rec.Serial]; retained {
			return nil, ErrSerialDuplicate
		}
		key := originKey{asn: st.rec.ASN, prefix: st.prefix}
		if _, duplicate := seenOrigins[key]; duplicate {
			return nil, ErrRecordExists
		}
		seenSerials[st.rec.Serial] = struct{}{}
		seenOrigins[key] = struct{}{}
		prepared = append(prepared, st)
	}
	if len(prepared) > v.cfg.MaxROAs {
		return nil, ErrRecordLimit
	}
	return prepared, nil
}

func (v *OriginValidator) applyReloadLocked(prepared []storedROA) ReloadReport {
	v.generation++
	report := ReloadReport{Records: len(prepared), Generation: v.generation}
	newRecords := make(map[string]storedROA, len(prepared))
	newOrigins := make(map[originKey]string, len(prepared))
	newPrefixCounts := make(map[uint64]int, len(prepared))
	for _, st := range prepared {
		if active, ok := v.records[st.rec.Serial]; ok {
			activeKey := originKey{asn: active.rec.ASN, prefix: active.prefix}
			key := originKey{asn: st.rec.ASN, prefix: st.prefix}
			if activeKey == key && active.rec.MaxLength == st.rec.MaxLength {
				report.Kept++
				newRecords[st.rec.Serial] = active
				newOrigins[activeKey] = st.rec.Serial
				newPrefixCounts[active.prefix]++
				continue
			}
			report.Removed++
		}
		report.Added++
		st.rec.Generation = v.generation
		newRecords[st.rec.Serial] = st
		newOrigins[originKey{asn: st.rec.ASN, prefix: st.prefix}] = st.rec.Serial
		newPrefixCounts[st.prefix]++
	}
	for serial := range v.records {
		if _, kept := newRecords[serial]; !kept {
			report.Removed++
		}
	}
	v.records = newRecords
	v.origins = newOrigins
	v.prefixCounts = newPrefixCounts
	v.stats.Reloads++
	v.clearCacheLocked()
	v.refreshLocked()
	return report
}

func (v *OriginValidator) insertStoredLocked(st storedROA) {
	v.records[st.rec.Serial] = st
	v.origins[originKey{asn: st.rec.ASN, prefix: st.prefix}] = st.rec.Serial
	v.prefixCounts[st.prefix]++
}

func (v *OriginValidator) removeStoredLocked(st storedROA) {
	delete(v.records, st.rec.Serial)
	delete(v.origins, originKey{asn: st.rec.ASN, prefix: st.prefix})
	count := v.prefixCounts[st.prefix]
	if count <= 1 {
		delete(v.prefixCounts, st.prefix)
	} else {
		v.prefixCounts[st.prefix] = count - 1
	}
}

func (v *OriginValidator) addTombstoneLocked(serial string) {
	v.withdrawn = append(v.withdrawn, serial)
	v.withdrawnSet[serial] = struct{}{}
}

func (v *OriginValidator) clearCacheLocked() {
	if len(v.cache) != 0 {
		v.cache = make(map[queryKey]OriginVerdict)
	}
}

func (v *OriginValidator) rejectLocked() {
	v.stats.Rejected++
}

func (v *OriginValidator) refreshLocked() {
	v.stats.Records = len(v.records)
	v.stats.Generation = v.generation
}

func (v *OriginValidator) validateLocked(asn, prefix string, ip uint32, bits int, generation uint64, account bool) OriginVerdict {
	if generation != v.generation {
		if account {
			v.stats.Stale++
		}
		return OriginVerdict{
			ASN:        asn,
			Prefix:     prefix,
			Status:     OriginStale,
			Reason:     fmt.Sprintf("generation %d does not match current generation %d", generation, v.generation),
			Generation: v.generation,
		}
	}
	key := queryKey{asn: asn, prefix: makePrefix(ip, bits)}
	if verdict, ok := v.cache[key]; ok {
		verdict.ASN = asn
		verdict.Prefix = prefix
		verdict.Generation = v.generation
		return verdict
	}
	verdict := v.validateLockedNoStats(asn, prefix, ip, bits, generation)
	if account {
		switch verdict.Status {
		case OriginValid:
			v.stats.Valid++
		case OriginInvalid:
			v.stats.Invalid++
		case OriginUnknown:
			v.stats.Unknown++
		}
	}
	v.cacheVerdictLocked(key, verdict)
	return verdict
}

func (v *OriginValidator) cacheVerdictLocked(key queryKey, verdict OriginVerdict) {
	if _, exists := v.cache[key]; exists {
		v.cache[key] = verdict
		return
	}
	if len(v.cache) >= maxCachedVerdicts {
		for staleKey := range v.cache {
			delete(v.cache, staleKey)
			break
		}
	}
	v.cache[key] = verdict
}

func (v *OriginValidator) validateLockedNoStats(asn, prefix string, ip uint32, bits int, generation uint64) OriginVerdict {
	if generation != v.generation {
		return OriginVerdict{ASN: asn, Prefix: prefix, Status: OriginStale, Generation: v.generation}
	}
	covered := false
	var backing ROARecord
	found := false
	for depth := 0; depth <= bits; depth++ {
		prefixID := makePrefix(ip&maskForBits(depth), depth)
		if count := v.prefixCounts[prefixID]; count > 0 {
			covered = true
		}
		if serial, ok := v.origins[originKey{asn: asn, prefix: prefixID}]; ok {
			if st, active := v.records[serial]; active && bits <= st.rec.MaxLength {
				backing = st.rec
				found = true
			}
		}
	}
	if found {
		return OriginVerdict{
			ASN:        asn,
			Prefix:     prefix,
			Status:     OriginValid,
			Reason:     "covered by a matching ROA",
			Serial:     backing.Serial,
			Generation: v.generation,
		}
	}
	if covered {
		return OriginVerdict{
			ASN:        asn,
			Prefix:     prefix,
			Status:     OriginInvalid,
			Reason:     "covered only by non-matching ROAs",
			Generation: v.generation,
		}
	}
	return OriginVerdict{
		ASN:        asn,
		Prefix:     prefix,
		Status:     OriginUnknown,
		Reason:     "no covering ROA",
		Generation: v.generation,
	}
}

func (v *OriginValidator) residentLocked() int {
	bytes := 512
	for serial, st := range v.records {
		bytes += 56 + len(serial) + len(st.rec.ASN) + len(st.rec.Prefix)
	}
	bytes += len(v.origins) * 56
	bytes += len(v.prefixCounts) * 24
	for _, serial := range v.withdrawn {
		bytes += 24 + len(serial)
	}
	for key, verdict := range v.cache {
		bytes += 80 + len(key.asn) + len(verdict.ASN) + len(verdict.Prefix) + len(verdict.Reason) + len(verdict.Serial)
	}
	for ticketID, ticket := range v.tickets {
		bytes += 80 + len(ticketID) + len(ticket.records)*56
	}
	return bytes
}

func decodeSnapshot(data []byte) (snapshotState, error) {
	const magic = "RPKIROA1"
	headerLen := len(magic) + 4
	if len(data) < headerLen+sha256.Size || string(data[:len(magic)]) != magic {
		return snapshotState{}, ErrBadSnapshot
	}
	bodyLen := int(binary.BigEndian.Uint32(data[len(magic):headerLen]))
	if bodyLen <= 0 || len(data) != headerLen+bodyLen+sha256.Size {
		return snapshotState{}, ErrBadSnapshot
	}
	body := data[headerLen : headerLen+bodyLen]
	digest := sha256.Sum256(body)
	if string(digest[:]) != string(data[headerLen+bodyLen:]) {
		return snapshotState{}, ErrBadSnapshot
	}
	var state snapshotState
	if err := json.Unmarshal(body, &state); err != nil || state.Version != 1 {
		return snapshotState{}, ErrBadSnapshot
	}
	return state, nil
}

func buildRestoredValidator(state snapshotState) (*OriginValidator, error) {
	if err := validateConfig(state.Config); err != nil || state.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if len(state.Records) > state.Config.MaxROAs || state.Stats.Records != len(state.Records) ||
		state.Stats.Generation != state.Generation {
		return nil, ErrBadSnapshot
	}
	restored := &OriginValidator{
		cfg:          state.Config,
		generation:   state.Generation,
		ticketSeq:    state.TicketSeq,
		records:      make(map[string]storedROA, len(state.Records)),
		origins:      make(map[originKey]string, len(state.Records)),
		prefixCounts: make(map[uint64]int, len(state.Records)),
		withdrawn:    make([]string, 0, len(state.Withdrawn)),
		withdrawnSet: make(map[string]struct{}, len(state.Withdrawn)),
		cache:        make(map[queryKey]OriginVerdict, len(state.Cache)),
		tickets:      make(map[string]reloadTicketData, len(state.Tickets)),
		stats:        state.Stats,
	}
	for _, rec := range state.Records {
		st, err := restored.prepareRecord(rec)
		if err != nil {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := restored.records[st.rec.Serial]; duplicate {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := restored.origins[originKey{asn: st.rec.ASN, prefix: st.prefix}]; duplicate {
			return nil, ErrBadSnapshot
		}
		restored.insertStoredLocked(st)
	}
	seenWithdrawn := make(map[string]struct{}, len(state.Withdrawn))
	for _, serial := range state.Withdrawn {
		if serial == "" {
			return nil, ErrBadSnapshot
		}
		if _, active := restored.records[serial]; active {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := seenWithdrawn[serial]; duplicate {
			return nil, ErrBadSnapshot
		}
		seenWithdrawn[serial] = struct{}{}
		restored.withdrawn = append(restored.withdrawn, serial)
		restored.withdrawnSet[serial] = struct{}{}
	}
	for _, entry := range state.Cache {
		bits := int(entry.Prefix & 0xff)
		if entry.ASN == "" || bits < 0 || bits > state.Config.MaxPrefixLen {
			return nil, ErrBadSnapshot
		}
		if len(restored.cache) >= maxCachedVerdicts {
			return nil, ErrBadSnapshot
		}
		verdict := OriginVerdict{
			ASN:        entry.ASN,
			Status:     entry.Status,
			Reason:     entry.Reason,
			Serial:     entry.Serial,
			Generation: state.Generation,
		}
		if verdict.Status != OriginValid && verdict.Status != OriginInvalid && verdict.Status != OriginUnknown {
			return nil, ErrBadSnapshot
		}
		restored.cache[queryKey{asn: entry.ASN, prefix: entry.Prefix}] = verdict
	}
	for _, ticket := range state.Tickets {
		if ticket.TicketID == "" || ticket.Generation > state.Generation || ticket.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := restored.tickets[ticket.TicketID]; duplicate {
			return nil, ErrBadSnapshot
		}
		prepared := make([]storedROA, 0, len(ticket.Records))
		seenSerials := make(map[string]struct{}, len(ticket.Records))
		seenOrigins := make(map[originKey]struct{}, len(ticket.Records))
		for _, rec := range ticket.Records {
			st, err := restored.prepareRecord(rec)
			if err != nil {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := seenSerials[st.rec.Serial]; duplicate {
				return nil, ErrBadSnapshot
			}
			key := originKey{asn: st.rec.ASN, prefix: st.prefix}
			if _, duplicate := seenOrigins[key]; duplicate {
				return nil, ErrBadSnapshot
			}
			seenSerials[st.rec.Serial] = struct{}{}
			seenOrigins[key] = struct{}{}
			prepared = append(prepared, st)
		}
		restored.tickets[ticket.TicketID] = reloadTicketData{records: prepared, generation: ticket.Generation}
	}
	restored.refreshLocked()
	return restored, nil
}
