// Package task implements a byte-budgeted DNS answer cache with zone epoch
// fencing and transient query leases.
//
// A cache owns one answer table keyed by zone, name and question type, one
// resident byte budget, one zone epoch per zone and one lease table for queries
// currently being resolved. Every cached answer carries the wire length it
// occupies and the epoch of the zone it was stored under.
//
// A query lease is opened when a resolution starts and is released before the
// resolution returns, whether the answer was served from the cache or missed.
// A zone flush advances the zone epoch, drops every answer of the zone and
// makes any answer produced by an older epoch unacceptable, so a query that
// started before the flush cannot write its result back into the new epoch.
//
// Byte accounting is exact: storing, replacing, evicting and flushing all
// adjust the resident byte count by the wire length of the affected answers,
// and no operation may leave the cache above its budget.
package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

// Errors reported while validating cache limits, storing and resolving
// answers, advancing zone epochs, evicting answers and restoring snapshots.
var (
	ErrBadLimits        = errors.New("dns answer cache: invalid limits")
	ErrBudgetCeiling    = errors.New("dns answer cache: budget above the hard ceiling")
	ErrLimitsBelowUsage = errors.New("dns answer cache: limits below current usage")
	ErrBadKey           = errors.New("dns answer cache: invalid answer key")
	ErrEmptyAnswer      = errors.New("dns answer cache: empty answer payload")
	ErrAnswerTooLarge   = errors.New("dns answer cache: answer above the per-answer cap")
	ErrBadTTL           = errors.New("dns answer cache: invalid answer ttl")
	ErrCacheBudget      = errors.New("dns answer cache: resident byte budget exhausted")
	ErrAnswerMissing    = errors.New("dns answer cache: answer not cached")
	ErrBlankZone        = errors.New("dns answer cache: blank zone name")
	ErrZoneUnknown      = errors.New("dns answer cache: zone not known")
	ErrStaleAnswerEpoch = errors.New("dns answer cache: stale zone epoch")
	ErrBlankQueryID     = errors.New("dns answer cache: blank query identifier")
	ErrQueryBusy        = errors.New("dns answer cache: query identifier already in flight")
	ErrInflightLimit    = errors.New("dns answer cache: in-flight query limit reached")
	ErrQueryUnknown     = errors.New("dns answer cache: query not found")
	ErrBadClock         = errors.New("dns answer cache: clock moved backwards")
	ErrCorruptImage     = errors.New("dns answer cache: malformed snapshot")
)

// Absolute bounds enforced by every cache and the only snapshot encoding
// version accepted by Restore.
const (
	CacheByteCeiling  = 64 << 20
	AnswerSizeCeiling = 1 << 20
	InflightCeiling   = 4096
	SnapshotVersion   = 1
)

// CacheLimits carries the resident byte budget, the largest single answer the
// cache will accept and the number of query leases allowed at the same time.
// Every field is mandatory and must be positive. The byte budget may not
// exceed CacheByteCeiling, the per-answer cap may not exceed AnswerSizeCeiling
// and may not exceed the byte budget, and the in-flight bound may not exceed
// InflightCeiling.
type CacheLimits struct {
	ByteBudget     int
	MaxAnswerBytes int
	MaxInflight    int
}

// AnswerKey identifies one cached answer. Zone and Name must be non-empty and
// QType must be non-zero.
type AnswerKey struct {
	Zone  string
	Name  string
	QType uint16
}

// Answer is one cached answer together with the accounting it occupies. Wire
// is the full response payload, TTL is the lifetime in clock units, Epoch is
// the zone epoch the answer was stored under and StoredAt is the clock value
// observed when it was stored.
type Answer struct {
	Key      AnswerKey
	Wire     []byte
	TTL      uint32
	Epoch    uint64
	StoredAt int64
}

// ResolveOutcome reports one finished resolution. Hit is true when a live
// answer for the current zone epoch was served, Wire holds a private copy of
// that answer on a hit and is empty on a miss, Epoch is the zone epoch observed
// by the resolution and Inflight is the number of leases still open after the
// resolution released its own.
type ResolveOutcome struct {
	QueryID  string
	Key      AnswerKey
	Hit      bool
	Wire     []byte
	Epoch    uint64
	Inflight int
}

// LeaseView is the recorded state of one query identifier. Open is true only
// while the query is in flight; after a resolution returns the record stays
// queryable with Open false and Served reporting whether it produced a hit.
type LeaseView struct {
	QueryID   string
	Key       AnswerKey
	Epoch     uint64
	StartedAt int64
	Open      bool
	Served    bool
}

// CacheReport is the cumulative accounting of one cache. Answers, Bytes and
// Inflight are the current resident state; the remaining fields are counters.
// Queries always equals Hits plus Misses, Stores counts accepted store calls,
// Replacements counts accepted stores that overwrote an existing key,
// StaleWrites counts stores rejected because their epoch was not current, and
// Rejections counts rejected store calls of any reason.
type CacheReport struct {
	Answers      int
	Bytes        int
	Inflight     int
	Queries      uint64
	Hits         uint64
	Misses       uint64
	Stores       uint64
	Replacements uint64
	Evictions    uint64
	Flushes      uint64
	StaleWrites  uint64
	Restores     uint64
	Rejections   uint64
}

// CacheImage is the serialized form of a whole cache. Snapshot encodes it as
// JSON and Restore decodes it before validating; both operations deep-copy the
// payload, so the caller may keep or mutate the bytes without touching live
// state.
type CacheImage struct {
	Version  int
	Limits   CacheLimits
	ByteUsed int
	Zones    map[string]uint64
	Answers  []Answer
	Leases   []LeaseView
	Inflight int
	Report   CacheReport
}

// DNSAnswerCache is one byte-budgeted answer cache.
type DNSAnswerCache struct {
	mu       sync.Mutex
	cfg      CacheLimits
	byteUsed int
	zones    map[string]uint64
	answers  map[AnswerKey]Answer
	leases   map[string]LeaseView
	now      int64
	report   CacheReport
}

// NewDNSAnswerCache builds an empty cache with the given limits. The returned
// cache is always usable; limits are validated on Configure, StoreAnswer,
// SetBudget and Restore.
func NewDNSAnswerCache(limits CacheLimits) *DNSAnswerCache {
	return &DNSAnswerCache{
		cfg:     limits,
		zones:   make(map[string]uint64),
		answers: make(map[AnswerKey]Answer),
		leases:  make(map[string]LeaseView),
	}
}

func validKey(key AnswerKey) bool {
	return strings.TrimSpace(key.Zone) != "" &&
		strings.TrimSpace(key.Name) != "" &&
		key.QType != 0
}

func validLimits(limits CacheLimits) bool {
	if limits.ByteBudget <= 0 || limits.MaxAnswerBytes <= 0 || limits.MaxInflight <= 0 {
		return false
	}
	if limits.ByteBudget > CacheByteCeiling {
		return false
	}
	if limits.MaxAnswerBytes > AnswerSizeCeiling {
		return false
	}
	return limits.MaxInflight <= InflightCeiling
}

func validConfigureLimits(limits CacheLimits) bool {
	return validLimits(limits) && limits.MaxAnswerBytes <= limits.ByteBudget
}

func cloneWire(wire []byte) []byte {
	if len(wire) == 0 {
		return nil
	}
	clone := make([]byte, len(wire))
	copy(clone, wire)
	return clone
}

// visibleAnswer returns a deep copy of an answer only when it belongs to the
// zone's current epoch and has not expired. The caller must hold c.mu.
func (c *DNSAnswerCache) visibleAnswer(key AnswerKey) (Answer, bool) {
	answer, ok := c.answers[key]
	if !ok {
		return Answer{}, false
	}
	zoneEpoch, ok := c.zones[key.Zone]
	if !ok || answer.Epoch != zoneEpoch {
		return Answer{}, false
	}
	if !answerLiveAt(answer, c.now) {
		return Answer{}, false
	}
	answer.Wire = cloneWire(answer.Wire)
	return answer, true
}

func answerLiveAt(answer Answer, now int64) bool {
	if answer.StoredAt < 0 || now < answer.StoredAt {
		return false
	}
	return now-answer.StoredAt < int64(answer.TTL)
}

func (c *DNSAnswerCache) syncTotals() {
	c.report.Answers = len(c.answers)
	c.report.Bytes = c.byteUsed
}

// Config returns the limits currently in force.
func (c *DNSAnswerCache) Config() CacheLimits {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces every limit after validating the new set. The call
// reports ErrBadLimits when a field is non-positive, when the byte budget
// exceeds CacheByteCeiling, when the per-answer cap exceeds AnswerSizeCeiling
// or the byte budget, or when the in-flight bound exceeds InflightCeiling. It
// reports ErrLimitsBelowUsage when the new byte budget is smaller than the
// resident bytes or the new per-answer cap is smaller than an answer already
// cached. On any rejection the previous limits stay in force and no state
// changes.
func (c *DNSAnswerCache) Configure(limits CacheLimits) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfigureLimits(limits) {
		return ErrBadLimits
	}
	if limits.ByteBudget < c.byteUsed {
		return ErrLimitsBelowUsage
	}
	for _, answer := range c.answers {
		if limits.MaxAnswerBytes < len(answer.Wire) {
			return ErrLimitsBelowUsage
		}
	}
	c.cfg = limits
	return nil
}

// SetBudget replaces only the resident byte budget. A non-positive budget
// reports ErrBadLimits, a budget above CacheByteCeiling reports
// ErrBudgetCeiling and a budget below the resident bytes reports
// ErrLimitsBelowUsage; in every rejected case the previous budget stays in
// force. A budget equal to the resident bytes is accepted.
func (c *DNSAnswerCache) SetBudget(bytes int) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if bytes <= 0 {
		return ErrBadLimits
	}
	if bytes > CacheByteCeiling {
		return ErrBudgetCeiling
	}
	if bytes < c.byteUsed {
		return ErrLimitsBelowUsage
	}
	c.cfg.ByteBudget = bytes
	return nil
}

// SetClock advances the cache clock to now and reports ErrBadClock when now is
// negative or smaller than the current value; an equal value is accepted. The
// clock never moves backwards and stored answers keep the value observed when
// they were written.
func (c *DNSAnswerCache) SetClock(now int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if now < 0 || now < c.now {
		return ErrBadClock
	}
	c.now = now
	return nil
}

// StoreAnswer writes one answer under the current zone epoch. The key must be
// valid (ErrBadKey), Wire must be non-empty (ErrEmptyAnswer), Wire must not
// exceed the per-answer cap (ErrAnswerTooLarge) and TTL must be positive
// (ErrBadTTL). An epoch of zero means the current epoch of the zone; any other
// epoch must equal it, otherwise ErrStaleAnswerEpoch is reported and the stale
// write counter advances. When the zone is not known yet it starts at epoch
// one. The write is accepted only when the resulting resident bytes stay
// within the byte budget, otherwise ErrCacheBudget is reported. Replacing an
// existing key adjusts the byte count by the difference of the two wire
// lengths, never by the new length alone. Every rejected store increments the
// rejection counter; an accepted store increments the store counter and, when
// it overwrote a key, the replacement counter.
func (c *DNSAnswerCache) StoreAnswer(key AnswerKey, wire []byte, ttl uint32, epoch uint64) (Answer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	reject := func(err error, stale bool) (Answer, error) {
		c.report.Rejections++
		if stale {
			c.report.StaleWrites++
		}
		return Answer{}, err
	}

	if !validLimits(c.cfg) {
		return reject(ErrBadLimits, false)
	}
	if !validKey(key) {
		return reject(ErrBadKey, false)
	}
	if len(wire) == 0 {
		return reject(ErrEmptyAnswer, false)
	}
	if len(wire) > c.cfg.MaxAnswerBytes {
		return reject(ErrAnswerTooLarge, false)
	}
	if ttl == 0 {
		return reject(ErrBadTTL, false)
	}

	currentEpoch, zoneKnown := c.zones[key.Zone]
	if !zoneKnown {
		currentEpoch = 1
	}
	if epoch != 0 && epoch != currentEpoch {
		return reject(ErrStaleAnswerEpoch, true)
	}
	if epoch == 0 {
		epoch = currentEpoch
	}

	old, replacing := c.answers[key]
	oldBytes := 0
	if replacing {
		oldBytes = len(old.Wire)
	}
	if c.byteUsed-oldBytes+len(wire) > c.cfg.ByteBudget {
		return reject(ErrCacheBudget, false)
	}

	stored := Answer{
		Key:      key,
		Wire:     cloneWire(wire),
		TTL:      ttl,
		Epoch:    epoch,
		StoredAt: c.now,
	}
	c.answers[key] = stored
	if !zoneKnown {
		c.zones[key.Zone] = currentEpoch
	}
	c.byteUsed += len(wire) - oldBytes
	c.report.Stores++
	if replacing {
		c.report.Replacements++
	}
	c.syncTotals()

	stored.Wire = cloneWire(stored.Wire)
	return stored, nil
}

// Resolve runs one query identified by queryID. A blank identifier reports
// ErrBlankQueryID and an invalid key ErrBadKey. The call opens a lease, which
// counts against the in-flight bound (ErrInflightLimit) and is released before
// Resolve returns on every path, including a miss, so a completed resolution
// never holds a lease. An answer is served only when it exists, its epoch
// equals the current epoch of its zone and it has not expired; a hit returns a
// private copy of the wire payload. Each resolution increments the query
// counter and exactly one of the hit or miss counters. The returned Inflight
// is the number of leases still open after the release and is therefore zero
// for the caller's own query.
func (c *DNSAnswerCache) Resolve(queryID string, key AnswerKey) (ResolveOutcome, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if strings.TrimSpace(queryID) == "" {
		return ResolveOutcome{}, ErrBlankQueryID
	}
	if !validLimits(c.cfg) {
		return ResolveOutcome{}, ErrBadLimits
	}
	if !validKey(key) {
		return ResolveOutcome{}, ErrBadKey
	}
	if lease, ok := c.leases[queryID]; ok && lease.Open {
		return ResolveOutcome{}, ErrQueryBusy
	}
	if c.report.Inflight >= c.cfg.MaxInflight {
		return ResolveOutcome{}, ErrInflightLimit
	}

	zoneEpoch, zoneKnown := c.zones[key.Zone]
	if !zoneKnown {
		zoneEpoch = 1
		c.zones[key.Zone] = zoneEpoch
	}

	c.report.Inflight++
	c.report.Queries++
	c.leases[queryID] = LeaseView{
		QueryID:   queryID,
		Key:       key,
		Epoch:     zoneEpoch,
		StartedAt: c.now,
		Open:      true,
	}

	answer, hit := c.visibleAnswer(key)
	if hit {
		c.report.Hits++
	} else {
		c.report.Misses++
	}
	c.report.Inflight--
	c.leases[queryID] = LeaseView{
		QueryID:   queryID,
		Key:       key,
		Epoch:     zoneEpoch,
		StartedAt: c.now,
		Open:      false,
		Served:    hit,
	}

	return ResolveOutcome{
		QueryID:  queryID,
		Key:      key,
		Hit:      hit,
		Wire:     answer.Wire,
		Epoch:    zoneEpoch,
		Inflight: c.report.Inflight,
	}, nil
}

// QueryState returns the recorded state of one query identifier. Every
// identifier passed to Resolve remains queryable after the resolution with
// Open false, so the call reports ErrQueryUnknown only for identifiers that
// were never used.
func (c *DNSAnswerCache) QueryState(queryID string) (LeaseView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	lease, ok := c.leases[queryID]
	if !ok {
		return LeaseView{}, ErrQueryUnknown
	}
	return lease, nil
}

// Lookup returns a private copy of the cached answer for key without touching
// the counters or the clock. Expired answers and answers stored under a
// non-current epoch are not visible. The boolean is false when no visible
// answer exists.
func (c *DNSAnswerCache) Lookup(key AnswerKey) (Answer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validKey(key) {
		return Answer{}, false
	}
	return c.visibleAnswer(key)
}

// Evict removes one cached answer and returns the wire bytes it released. An
// invalid key reports ErrBadKey and a key without a cached answer reports
// ErrAnswerMissing; in both cases the byte count is untouched. A successful
// eviction decrements the resident bytes by exactly the wire length of the
// removed answer and increments the eviction counter. Eviction does not change
// the zone epoch, so other answers of the same zone stay visible.
func (c *DNSAnswerCache) Evict(key AnswerKey) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validKey(key) {
		return 0, ErrBadKey
	}
	answer, ok := c.answers[key]
	if !ok {
		return 0, ErrAnswerMissing
	}

	freed := len(answer.Wire)
	delete(c.answers, key)
	c.byteUsed -= freed
	c.report.Evictions++
	c.syncTotals()
	return freed, nil
}

// FlushZone removes every answer of one zone and advances that zone's epoch by
// one, so answers and query results produced under the old epoch can never be
// observed or written back afterwards. A blank zone reports ErrBlankZone and an
// unknown zone reports ErrZoneUnknown. The call returns the number of answers
// removed, releases their bytes exactly once and increments the flush counter.
// Flushing an existing zone that currently holds no answers is allowed and
// still advances its epoch.
func (c *DNSAnswerCache) FlushZone(zone string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if strings.TrimSpace(zone) == "" {
		return 0, ErrBlankZone
	}
	epoch, ok := c.zones[zone]
	if !ok {
		return 0, ErrZoneUnknown
	}

	removed := 0
	freed := 0
	for key, answer := range c.answers {
		if key.Zone != zone {
			continue
		}
		delete(c.answers, key)
		removed++
		freed += len(answer.Wire)
	}
	c.byteUsed -= freed
	if epoch == ^uint64(0) {
		c.zones[zone] = epoch
	} else {
		c.zones[zone] = epoch + 1
	}
	c.report.Flushes++
	c.syncTotals()
	return removed, nil
}

// Snapshot returns the JSON encoding of the whole cache: limits, zone epochs,
// answers, query records, resident counters and cumulative report. The answer
// list is ordered by key and the lease list by query identifier so equal
// states produce equal payloads.
func (c *DNSAnswerCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	image := CacheImage{
		Version:  SnapshotVersion,
		Limits:   c.cfg,
		ByteUsed: c.byteUsed,
		Zones:    make(map[string]uint64, len(c.zones)),
		Answers:  make([]Answer, 0, len(c.answers)),
		Leases:   make([]LeaseView, 0, len(c.leases)),
		Inflight: c.report.Inflight,
		Report:   c.report,
	}
	for zone, epoch := range c.zones {
		image.Zones[zone] = epoch
	}
	for _, answer := range c.answers {
		answer.Wire = cloneWire(answer.Wire)
		image.Answers = append(image.Answers, answer)
	}
	sort.Slice(image.Answers, func(i, j int) bool {
		left, right := image.Answers[i].Key, image.Answers[j].Key
		if left.Zone != right.Zone {
			return left.Zone < right.Zone
		}
		if left.Name != right.Name {
			return left.Name < right.Name
		}
		return left.QType < right.QType
	})
	for _, lease := range c.leases {
		image.Leases = append(image.Leases, lease)
	}
	sort.Slice(image.Leases, func(i, j int) bool {
		return image.Leases[i].QueryID < image.Leases[j].QueryID
	})

	return marshalCacheImage(image)
}

// Restore decodes and validates a snapshot and only then replaces the whole
// cache state. An empty payload or one that is not valid JSON is rejected with
// ErrCorruptImage. A decoded image is rejected with the same error when its
// version is not SnapshotVersion, its limits are invalid, a zone epoch is zero,
// an answer key is repeated or invalid, an answer refers to an unknown zone, an
// answer epoch is not the zone epoch, an answer is empty or above the
// per-answer cap, the answer bytes do not sum to ByteUsed, ByteUsed exceeds the
// byte budget, a lease identifier is repeated, a lease epoch is ahead of its
// zone epoch, an open lease is counted wrongly, or the report's Answers, Bytes,
// Inflight or Queries/Hits/Misses figures disagree with the payload. A rejected
// restore changes nothing, including counters. A successful restore deep-copies
// the payload and increments the restore counter by one.
func (c *DNSAnswerCache) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrCorruptImage
	}
	var image CacheImage
	if err := json.Unmarshal(data, &image); err != nil {
		return ErrCorruptImage
	}
	if err := validateCacheImage(image); err != nil {
		return ErrCorruptImage
	}

	zones := make(map[string]uint64, len(image.Zones))
	for zone, epoch := range image.Zones {
		zones[zone] = epoch
	}
	answers := make(map[AnswerKey]Answer, len(image.Answers))
	for _, answer := range image.Answers {
		answer.Wire = cloneWire(answer.Wire)
		answers[answer.Key] = answer
	}
	leases := make(map[string]LeaseView, len(image.Leases))
	for _, lease := range image.Leases {
		leases[lease.QueryID] = lease
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = image.Limits
	c.byteUsed = image.ByteUsed
	c.zones = zones
	c.answers = answers
	c.leases = leases
	c.report = image.Report
	c.report.Restores++
	c.syncTotals()
	return nil
}

// Stats returns the cumulative report of the cache.
func (c *DNSAnswerCache) Stats() CacheReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.report
}

func validateCacheImage(image CacheImage) error {
	if image.Version != SnapshotVersion {
		return ErrCorruptImage
	}
	if !validLimits(image.Limits) {
		return ErrCorruptImage
	}
	if image.ByteUsed < 0 || image.ByteUsed > image.Limits.ByteBudget {
		return ErrCorruptImage
	}

	for zone, epoch := range image.Zones {
		if strings.TrimSpace(zone) == "" || epoch == 0 {
			return ErrCorruptImage
		}
	}

	seenAnswers := make(map[AnswerKey]struct{}, len(image.Answers))
	total := 0
	for _, answer := range image.Answers {
		if !validKey(answer.Key) {
			return ErrCorruptImage
		}
		if _, duplicate := seenAnswers[answer.Key]; duplicate {
			return ErrCorruptImage
		}
		seenAnswers[answer.Key] = struct{}{}
		zoneEpoch, ok := image.Zones[answer.Key.Zone]
		if !ok || answer.Epoch != zoneEpoch {
			return ErrCorruptImage
		}
		if answer.TTL == 0 || answer.StoredAt < 0 {
			return ErrCorruptImage
		}
		if len(answer.Wire) == 0 || len(answer.Wire) > image.Limits.MaxAnswerBytes {
			return ErrCorruptImage
		}
		total += len(answer.Wire)
		if total > image.ByteUsed {
			return ErrCorruptImage
		}
	}
	if total != image.ByteUsed {
		return ErrCorruptImage
	}

	seenLeases := make(map[string]struct{}, len(image.Leases))
	openLeases := 0
	for _, lease := range image.Leases {
		if strings.TrimSpace(lease.QueryID) == "" {
			return ErrCorruptImage
		}
		if _, duplicate := seenLeases[lease.QueryID]; duplicate {
			return ErrCorruptImage
		}
		seenLeases[lease.QueryID] = struct{}{}
		if !validKey(lease.Key) || lease.StartedAt < 0 || lease.Epoch == 0 {
			return ErrCorruptImage
		}
		zoneEpoch, ok := image.Zones[lease.Key.Zone]
		if !ok || lease.Epoch > zoneEpoch {
			return ErrCorruptImage
		}
		if lease.Open {
			if lease.Served {
				return ErrCorruptImage
			}
			openLeases++
		}
	}
	if image.Inflight != openLeases {
		return ErrCorruptImage
	}

	report := image.Report
	if report.Answers != len(image.Answers) ||
		report.Bytes != image.ByteUsed ||
		report.Inflight != image.Inflight ||
		report.Queries != report.Hits+report.Misses {
		return ErrCorruptImage
	}
	return nil
}

// marshalCacheImage encodes one snapshot payload.
func marshalCacheImage(image CacheImage) ([]byte, error) {
	return json.Marshal(image)
}
