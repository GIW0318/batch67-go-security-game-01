package task

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
)

// Errors reported by the ticket revocation compactor.
var (
	ErrInvalidArgument = fmt.Errorf("invalid argument")
	ErrTicketExists    = fmt.Errorf("ticket already exists")
	ErrTicketNotFound  = fmt.Errorf("ticket not found")
	ErrTicketState     = fmt.Errorf("ticket is not in the required state")
	ErrTicketExpired   = fmt.Errorf("ticket is expired")
	ErrAlreadyRevoked  = fmt.Errorf("ticket already revoked")
	ErrTicketCapacity  = fmt.Errorf("ticket capacity reached")
	ErrIssuerBudget    = fmt.Errorf("issuer ticket budget exhausted")
	ErrStaleGeneration = fmt.Errorf("ticket generation is stale")
	ErrBadSnapshot     = fmt.Errorf("malformed snapshot")
)

// Ticket states kept by the compactor.
const (
	TicketValid   = "valid"
	TicketRevoked = "revoked"
	TicketExpired = "expired"
)

// Reasons recorded on verification verdicts.
const (
	ReasonUsable  = "usable"
	ReasonRevoked = "revoked"
	ReasonExpired = "expired"
	ReasonStale   = "stale-generation"
)

// snapshotMagic and snapshotVersion frame the opaque snapshot bytes.
const (
	snapshotMagic   = "RVC1"
	snapshotVersion = uint64(1)
)

// RevocationConfig bounds one revocation compactor.
type RevocationConfig struct {
	// MaxTickets caps the number of live ticket records.
	MaxTickets int
	// MaxIssuerTickets caps how many tickets one issuer may hold unless a
	// per-issuer limit overrides it.
	MaxIssuerTickets int
	// MaxTicketLifetime is how many generations an issued ticket stays
	// usable before it is considered stale.
	MaxTicketLifetime uint64
	// RevocationRetention is how many generations a revocation tombstone
	// stays authoritative before it becomes reclaimable.
	RevocationRetention uint64
}

// TicketSpec is the caller supplied identity of one ticket.
type TicketSpec struct {
	TicketID string
	Issuer   string
	Subject  string
}

// TicketRecord is the externally visible state of one ticket.
type TicketRecord struct {
	TicketID   string
	Issuer     string
	Subject    string
	State      string
	Generation uint64
}

// RevocationRecord is the externally visible state of one revocation.
type RevocationRecord struct {
	TicketID   string
	Issuer     string
	Reason     string
	Generation uint64
}

// VerifyVerdict is the disposition of one verification attempt.
type VerifyVerdict struct {
	TicketID string
	Usable   bool
	Reason   string
	// Generation is the compactor generation at verification time.
	Generation uint64
}

// CompactionReport reports the outcome of one compaction pass.
type CompactionReport struct {
	ReclaimedRevocations int
	ReclaimedTickets     int
	// Remaining is the number of live tickets left after the pass.
	Remaining  int
	Generation uint64
}

// RevocationStats counts the activity of one compactor.
type RevocationStats struct {
	Tickets              int
	Valid                int
	Revoked              int
	Expired              int
	Issued               int
	Revocations          int
	Reinstatements       int
	Expirations          int
	Compactions          int
	ReclaimedRevocations int
	ReclaimedTickets     int
	Generation           uint64
}

// ticketRecord is the single fact row for one ticket. The ticket identity and
// its revocation tombstone live on the same row so that verification needs a
// single dictionary lookup and every transition is one atomic state change.
type ticketRecord struct {
	id      string
	issuer  string
	subject string
	reason  string
	state   string
	// gen is the generation at which the ticket was issued.
	gen uint64
	// revGen is the generation at which the current tombstone was written;
	// zero while the ticket is not revoked.
	revGen uint64
	// reclaimed marks a row already removed by a compaction pass; stale
	// references kept by generation buckets must not reclaim it twice.
	reclaimed bool
}

// revGenBucket groups the ticket ids revoked in one generation. Buckets are
// appended in non-decreasing generation order, which lets compaction walk
// only the prefix that has aged past the retention window instead of
// scanning the whole ticket table.
type revGenBucket struct {
	gen  uint64
	recs []*ticketRecord
}

// TicketRevocationCompactor keeps tickets, revocation tombstones and the
// generation that couples them.
type TicketRevocationCompactor struct {
	cfg         RevocationConfig
	mu          sync.RWMutex
	generation  uint64
	records     map[string]*ticketRecord
	revBuckets  []revGenBucket
	expiredRecs []*ticketRecord
	issuerLimit map[string]int
	issuerUsage map[string]int
	stats       RevocationStats
	lastReport  CompactionReport
}

// NewTicketRevocationCompactor builds an empty compactor with the given
// bounds.
func NewTicketRevocationCompactor(cfg RevocationConfig) *TicketRevocationCompactor {
	return &TicketRevocationCompactor{
		cfg:         cfg,
		generation:  1,
		records:     make(map[string]*ticketRecord),
		issuerLimit: make(map[string]int),
		issuerUsage: make(map[string]int),
	}
}

// Config returns the bounds the compactor was built with.
func (c *TicketRevocationCompactor) Config() RevocationConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

// Configure replaces the bounds of the compactor. Invalid bounds are rejected
// without changing the compactor or its existing records.
func (c *TicketRevocationCompactor) Configure(cfg RevocationConfig) error {
	if !validRevocationConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// IssueTicket registers one valid ticket at the current generation. Empty
// identities, duplicate identifiers, a full ticket table and an exhausted
// per-issuer budget are rejected.
func (c *TicketRevocationCompactor) IssueTicket(spec TicketSpec) (TicketRecord, error) {
	if spec.TicketID == "" || spec.Issuer == "" || spec.Subject == "" {
		return TicketRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.records[spec.TicketID]; exists {
		return TicketRecord{}, ErrTicketExists
	}
	if len(c.records) >= c.cfg.MaxTickets {
		return TicketRecord{}, ErrTicketCapacity
	}
	limit := c.cfg.MaxIssuerTickets
	if override, ok := c.issuerLimit[spec.Issuer]; ok && override > 0 {
		limit = override
	}
	if c.issuerUsage[spec.Issuer] >= limit {
		return TicketRecord{}, ErrIssuerBudget
	}

	rec := &ticketRecord{
		id:      spec.TicketID,
		issuer:  spec.Issuer,
		subject: spec.Subject,
		state:   TicketValid,
		gen:     c.generation,
	}
	c.records[rec.id] = rec
	c.issuerUsage[rec.issuer]++
	c.stats.Issued++
	c.stats.Tickets++
	c.stats.Valid++
	return ticketView(rec), nil
}

// Ticket reports one ticket without exposing the private record.
func (c *TicketRevocationCompactor) Ticket(ticketID string) (TicketRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	rec, ok := c.records[ticketID]
	if !ok {
		return TicketRecord{}, false
	}
	return ticketView(rec), true
}

// Tickets reports every live ticket ordered by identifier.
func (c *TicketRevocationCompactor) Tickets() []TicketRecord {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]TicketRecord, 0, len(c.records))
	for _, rec := range c.records {
		out = append(out, ticketView(rec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TicketID < out[j].TicketID })
	return out
}

// TicketCount reports how many live ticket records the compactor holds.
func (c *TicketRevocationCompactor) TicketCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.records)
}

// Revoke records one revocation exactly once. Unknown, expired, stale and
// already revoked tickets are rejected; the state check and tombstone
// insertion are one atomic transition, and a concurrent verification must
// observe either the state before the transition or the state after it.
func (c *TicketRevocationCompactor) Revoke(ticketID, reason string) (RevocationRecord, error) {
	if ticketID == "" {
		return RevocationRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	rec, ok := c.records[ticketID]
	if !ok {
		return RevocationRecord{}, ErrTicketNotFound
	}
	switch rec.state {
	case TicketRevoked:
		return RevocationRecord{}, ErrAlreadyRevoked
	case TicketExpired:
		return RevocationRecord{}, ErrTicketExpired
	}
	if c.generation-rec.gen >= c.cfg.MaxTicketLifetime {
		return RevocationRecord{}, ErrStaleGeneration
	}

	rec.state = TicketRevoked
	rec.revGen = c.generation
	rec.reason = reason
	c.stats.Valid--
	c.stats.Revoked++
	c.stats.Revocations++

	if n := len(c.revBuckets); n > 0 && c.revBuckets[n-1].gen == c.generation {
		c.revBuckets[n-1].recs = append(c.revBuckets[n-1].recs, rec)
	} else {
		c.revBuckets = append(c.revBuckets, revGenBucket{gen: c.generation, recs: []*ticketRecord{rec}})
	}

	return RevocationRecord{
		TicketID:   rec.id,
		Issuer:     rec.issuer,
		Reason:     reason,
		Generation: rec.revGen,
	}, nil
}

// Reinstate returns one revoked ticket to the valid state while its
// revocation tombstone is still inside the retention window. Unknown, valid
// and stale tickets are rejected.
func (c *TicketRevocationCompactor) Reinstate(ticketID string) (TicketRecord, error) {
	if ticketID == "" {
		return TicketRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	rec, ok := c.records[ticketID]
	if !ok {
		return TicketRecord{}, ErrTicketNotFound
	}
	if rec.state != TicketRevoked {
		return TicketRecord{}, ErrTicketState
	}
	if c.generation-rec.gen >= c.cfg.MaxTicketLifetime {
		return TicketRecord{}, ErrStaleGeneration
	}
	if c.generation-rec.revGen > c.cfg.RevocationRetention {
		return TicketRecord{}, ErrTicketState
	}

	rec.state = TicketValid
	rec.revGen = 0
	rec.reason = ""
	c.stats.Revoked--
	c.stats.Valid++
	c.stats.Reinstatements++
	return ticketView(rec), nil
}

// Revocation reports one revocation tombstone.
func (c *TicketRevocationCompactor) Revocation(ticketID string) (RevocationRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	rec, ok := c.records[ticketID]
	if !ok || rec.state != TicketRevoked {
		return RevocationRecord{}, false
	}
	return revocationView(rec), true
}

// Revocations reports every live revocation tombstone ordered by ticket
// identifier.
func (c *TicketRevocationCompactor) Revocations() []RevocationRecord {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]RevocationRecord, 0, c.stats.Revoked)
	for _, rec := range c.records {
		if rec.state == TicketRevoked {
			out = append(out, revocationView(rec))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TicketID < out[j].TicketID })
	return out
}

// RevokedCount reports how many revocation tombstones the compactor holds.
func (c *TicketRevocationCompactor) RevokedCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats.Revoked
}

// Verify reports whether one ticket is usable without changing any state.
// Revoked, expired and stale tickets are unusable; unknown tickets are
// rejected. Verification is linearizable with revocation: a ticket may only
// verify as usable before the revocation commits.
func (c *TicketRevocationCompactor) Verify(ticketID string) (VerifyVerdict, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	verdict := VerifyVerdict{TicketID: ticketID, Generation: c.generation}
	rec, ok := c.records[ticketID]
	if !ok {
		return verdict, ErrTicketNotFound
	}

	switch rec.state {
	case TicketRevoked:
		verdict.Reason = ReasonRevoked
	case TicketExpired:
		verdict.Reason = ReasonExpired
	default:
		if c.generation-rec.gen >= c.cfg.MaxTicketLifetime {
			verdict.Reason = ReasonStale
		} else {
			verdict.Usable = true
			verdict.Reason = ReasonUsable
		}
	}
	return verdict, nil
}

// Expire moves one valid ticket to the expired state.
func (c *TicketRevocationCompactor) Expire(ticketID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	rec, ok := c.records[ticketID]
	if !ok {
		return ErrTicketNotFound
	}
	if rec.state != TicketValid {
		return ErrTicketState
	}
	rec.state = TicketExpired
	c.stats.Valid--
	c.stats.Expired++
	c.stats.Expirations++
	c.expiredRecs = append(c.expiredRecs, rec)
	return nil
}

// RotateGeneration advances the compactor generation and returns the new
// value.
func (c *TicketRevocationCompactor) RotateGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	return c.generation
}

// Generation returns the current compactor generation.
func (c *TicketRevocationCompactor) Generation() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.generation
}

// Compact reclaims revocation tombstones outside the retention window
// together with the revoked tickets they cover, plus expired tickets. Live
// valid and retained revoked records must not be touched.
func (c *TicketRevocationCompactor) Compact() (CompactionReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	report := CompactionReport{Generation: c.generation}

	// Revocation buckets are ordered by non-decreasing generation. Only the
	// aged prefix is due; once a bucket is inside the retention window every
	// later bucket is too.
	head := 0
	for head < len(c.revBuckets) {
		bucket := &c.revBuckets[head]
		if c.generation-bucket.gen <= c.cfg.RevocationRetention {
			break
		}
		for _, rec := range bucket.recs {
			if rec.reclaimed || rec.state != TicketRevoked || rec.revGen != bucket.gen {
				continue
			}
			c.reclaimRecordLocked(rec)
			c.stats.Revoked--
			c.stats.Tickets--
			c.stats.ReclaimedRevocations++
			c.stats.ReclaimedTickets++
			report.ReclaimedRevocations++
			report.ReclaimedTickets++
		}
		head++
	}
	if head > 0 {
		kept := append([]revGenBucket(nil), c.revBuckets[head:]...)
		c.revBuckets = kept
	}

	for _, rec := range c.expiredRecs {
		if rec.reclaimed || rec.state != TicketExpired {
			continue
		}
		c.reclaimRecordLocked(rec)
		c.stats.Expired--
		c.stats.Tickets--
		c.stats.ReclaimedTickets++
		report.ReclaimedTickets++
	}
	c.expiredRecs = nil

	report.Remaining = len(c.records)
	c.stats.Compactions++
	c.lastReport = report
	return report, nil
}

// Compaction reports the outcome of the latest compaction pass.
func (c *TicketRevocationCompactor) Compaction() CompactionReport {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastReport
}

// IssuerUsage reports how many live ticket records one issuer still holds,
// including revoked and expired records that have not been reclaimed.
func (c *TicketRevocationCompactor) IssuerUsage(issuer string) int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.issuerUsage[issuer]
}

// SetIssuerLimit overrides the per-issuer ticket budget. Existing tickets are
// never evicted; the new limit applies to later issues.
func (c *TicketRevocationCompactor) SetIssuerLimit(issuer string, limit int) error {
	if issuer == "" || limit <= 0 {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.issuerLimit[issuer] = limit
	return nil
}

// Stats reports the counters of the compactor.
func (c *TicketRevocationCompactor) Stats() RevocationStats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	stats := c.stats
	stats.Generation = c.generation
	return stats
}

// Snapshot exports the whole compactor as opaque bytes.
func (c *TicketRevocationCompactor) Snapshot() ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	var body snapshotWriter
	body.uvarint(snapshotVersion)
	body.uvarint(uint64(c.cfg.MaxTickets))
	body.uvarint(uint64(c.cfg.MaxIssuerTickets))
	body.uvarint(c.cfg.MaxTicketLifetime)
	body.uvarint(c.cfg.RevocationRetention)
	body.uvarint(c.generation)

	body.uvarint(uint64(len(c.issuerLimit)))
	for issuer, limit := range c.issuerLimit {
		body.str(issuer)
		body.uvarint(uint64(limit))
	}

	body.uvarint(uint64(c.stats.Issued))
	body.uvarint(uint64(c.stats.Revocations))
	body.uvarint(uint64(c.stats.Reinstatements))
	body.uvarint(uint64(c.stats.Expirations))
	body.uvarint(uint64(c.stats.Compactions))
	body.uvarint(uint64(c.stats.ReclaimedRevocations))
	body.uvarint(uint64(c.stats.ReclaimedTickets))

	body.uvarint(uint64(c.lastReport.ReclaimedRevocations))
	body.uvarint(uint64(c.lastReport.ReclaimedTickets))
	body.uvarint(uint64(c.lastReport.Remaining))
	body.uvarint(c.lastReport.Generation)

	body.uvarint(uint64(len(c.records)))
	for _, rec := range c.records {
		body.str(rec.id)
		body.str(rec.issuer)
		body.str(rec.subject)
		body.str(rec.reason)
		body.str(rec.state)
		body.uvarint(rec.gen)
		body.uvarint(rec.revGen)
	}

	payload := body.bytes()
	out := make([]byte, 0, len(snapshotMagic)+8+len(payload))
	out = append(out, snapshotMagic...)
	crcBytes := make([]byte, 4)
	binary.BigEndian.PutUint32(crcBytes, crc32.ChecksumIEEE(payload))
	out = append(out, crcBytes...)
	out = append(out, payload...)
	return out, nil
}

// Restore replaces the whole compactor with an opaque snapshot. A malformed
// snapshot is rejected without changing the current state.
func (c *TicketRevocationCompactor) Restore(data []byte) error {
	snap, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.cfg = snap.cfg
	c.generation = snap.generation
	c.issuerLimit = snap.issuerLimit
	if c.issuerLimit == nil {
		c.issuerLimit = make(map[string]int)
	}
	c.records = make(map[string]*ticketRecord, len(snap.records))
	c.issuerUsage = make(map[string]int)
	c.expiredRecs = make([]*ticketRecord, 0)

	bucketIndex := make(map[uint64][]*ticketRecord)
	validCount, revokedCount, expiredCount := 0, 0, 0
	for _, rec := range snap.records {
		c.records[rec.id] = rec
		c.issuerUsage[rec.issuer]++
		switch rec.state {
		case TicketValid:
			validCount++
		case TicketRevoked:
			revokedCount++
			bucketIndex[rec.revGen] = append(bucketIndex[rec.revGen], rec)
		case TicketExpired:
			expiredCount++
			c.expiredRecs = append(c.expiredRecs, rec)
		}
	}

	gens := make([]uint64, 0, len(bucketIndex))
	for gen := range bucketIndex {
		gens = append(gens, gen)
	}
	sort.Slice(gens, func(i, j int) bool { return gens[i] < gens[j] })
	c.revBuckets = make([]revGenBucket, 0, len(gens))
	for _, gen := range gens {
		c.revBuckets = append(c.revBuckets, revGenBucket{gen: gen, recs: bucketIndex[gen]})
	}

	c.stats = RevocationStats{
		Tickets:              len(c.records),
		Valid:                validCount,
		Revoked:              revokedCount,
		Expired:              expiredCount,
		Issued:               snap.statsIssued,
		Revocations:          snap.statsRevocations,
		Reinstatements:       snap.statsReinstatements,
		Expirations:          snap.statsExpirations,
		Compactions:          snap.statsCompactions,
		ReclaimedRevocations: snap.statsReclaimedRevocations,
		ReclaimedTickets:     snap.statsReclaimedTickets,
		Generation:           c.generation,
	}
	c.lastReport = snap.report
	return nil
}

// reclaimRecordLocked deletes one row, marks it reclaimed and releases its
// issuer quota usage. The caller must hold c.mu and adjusts state gauges.
func (c *TicketRevocationCompactor) reclaimRecordLocked(rec *ticketRecord) {
	rec.reclaimed = true
	delete(c.records, rec.id)
	c.issuerUsage[rec.issuer]--
	if c.issuerUsage[rec.issuer] <= 0 {
		delete(c.issuerUsage, rec.issuer)
	}
}

func ticketView(rec *ticketRecord) TicketRecord {
	return TicketRecord{
		TicketID:   rec.id,
		Issuer:     rec.issuer,
		Subject:    rec.subject,
		State:      rec.state,
		Generation: rec.gen,
	}
}

func revocationView(rec *ticketRecord) RevocationRecord {
	return RevocationRecord{
		TicketID:   rec.id,
		Issuer:     rec.issuer,
		Reason:     rec.reason,
		Generation: rec.revGen,
	}
}

// validRevocationConfig reports whether the bounds are usable.
func validRevocationConfig(cfg RevocationConfig) bool {
	return cfg.MaxTickets > 0 &&
		cfg.MaxIssuerTickets > 0 &&
		cfg.MaxTicketLifetime > 0 &&
		cfg.RevocationRetention >= 0
}

// snapshotWriter appends length-prefixed values to a snapshot body.
type snapshotWriter struct {
	buf []byte
}

func (w *snapshotWriter) uvarint(value uint64) {
	var encoded [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(encoded[:], value)
	w.buf = append(w.buf, encoded[:n]...)
}

func (w *snapshotWriter) str(value string) {
	w.uvarint(uint64(len(value)))
	w.buf = append(w.buf, value...)
}

func (w *snapshotWriter) bytes() []byte {
	return w.buf
}

// snapshotReader is a bounds-checked decoder over a snapshot body.
type snapshotReader struct {
	data []byte
	off  int
}

func (r *snapshotReader) uvarint() (uint64, error) {
	value, n := binary.Uvarint(r.data[r.off:])
	if n <= 0 {
		return 0, fmt.Errorf("%w: truncated varint", ErrBadSnapshot)
	}
	r.off += n
	return value, nil
}

func (r *snapshotReader) str() (string, error) {
	length, err := r.uvarint()
	if err != nil {
		return "", err
	}
	if length > uint64(len(r.data)-r.off) {
		return "", fmt.Errorf("%w: string out of bounds", ErrBadSnapshot)
	}
	start := r.off
	r.off += int(length)
	return string(r.data[start:r.off]), nil
}

// snapshotState is the fully decoded and validated content of a snapshot.
type snapshotState struct {
	cfg                       RevocationConfig
	generation                uint64
	issuerLimit               map[string]int
	statsIssued               int
	statsRevocations          int
	statsReinstatements       int
	statsExpirations          int
	statsCompactions          int
	statsReclaimedRevocations int
	statsReclaimedTickets     int
	report                    CompactionReport
	records                   []*ticketRecord
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	if len(data) < 8 || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, fmt.Errorf("%w: bad magic", ErrBadSnapshot)
	}
	storedCRC := binary.BigEndian.Uint32(data[4:8])
	body := data[8:]
	if crc32.ChecksumIEEE(body) != storedCRC {
		return nil, fmt.Errorf("%w: checksum mismatch", ErrBadSnapshot)
	}

	r := &snapshotReader{data: body}
	version, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	if version != snapshotVersion {
		return nil, fmt.Errorf("%w: unsupported version", ErrBadSnapshot)
	}

	maxTickets, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	maxIssuerTickets, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	maxTicketLifetime, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	retention, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	cfg := RevocationConfig{
		MaxTickets:          int(maxTickets),
		MaxIssuerTickets:    int(maxIssuerTickets),
		MaxTicketLifetime:   maxTicketLifetime,
		RevocationRetention: retention,
	}
	if !validRevocationConfig(cfg) {
		return nil, fmt.Errorf("%w: invalid config", ErrBadSnapshot)
	}

	generation, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	if generation == 0 {
		return nil, fmt.Errorf("%w: zero generation", ErrBadSnapshot)
	}

	limitCount, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	issuerLimit := make(map[string]int, limitCount)
	for i := uint64(0); i < limitCount; i++ {
		issuer, err := r.str()
		if err != nil {
			return nil, err
		}
		limit, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		if issuer == "" || limit == 0 {
			return nil, fmt.Errorf("%w: bad issuer limit", ErrBadSnapshot)
		}
		issuerLimit[issuer] = int(limit)
	}

	state := &snapshotState{cfg: cfg, generation: generation, issuerLimit: issuerLimit}

	readCounter := func() (int, error) {
		value, err := r.uvarint()
		if err != nil {
			return 0, err
		}
		return int(value), nil
	}
	if state.statsIssued, err = readCounter(); err != nil {
		return nil, err
	}
	if state.statsRevocations, err = readCounter(); err != nil {
		return nil, err
	}
	if state.statsReinstatements, err = readCounter(); err != nil {
		return nil, err
	}
	if state.statsExpirations, err = readCounter(); err != nil {
		return nil, err
	}
	if state.statsCompactions, err = readCounter(); err != nil {
		return nil, err
	}
	if state.statsReclaimedRevocations, err = readCounter(); err != nil {
		return nil, err
	}
	if state.statsReclaimedTickets, err = readCounter(); err != nil {
		return nil, err
	}

	if state.report.ReclaimedRevocations, err = readCounter(); err != nil {
		return nil, err
	}
	if state.report.ReclaimedTickets, err = readCounter(); err != nil {
		return nil, err
	}
	if state.report.Remaining, err = readCounter(); err != nil {
		return nil, err
	}
	if state.report.Generation, err = r.uvarint(); err != nil {
		return nil, err
	}

	recordCount, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	state.records = make([]*ticketRecord, 0, recordCount)
	seen := make(map[string]struct{}, recordCount)
	for i := uint64(0); i < recordCount; i++ {
		rec := &ticketRecord{}
		if rec.id, err = r.str(); err != nil {
			return nil, err
		}
		if rec.issuer, err = r.str(); err != nil {
			return nil, err
		}
		if rec.subject, err = r.str(); err != nil {
			return nil, err
		}
		if rec.reason, err = r.str(); err != nil {
			return nil, err
		}
		if rec.state, err = r.str(); err != nil {
			return nil, err
		}
		if rec.gen, err = r.uvarint(); err != nil {
			return nil, err
		}
		if rec.revGen, err = r.uvarint(); err != nil {
			return nil, err
		}

		if rec.id == "" || rec.issuer == "" || rec.subject == "" {
			return nil, fmt.Errorf("%w: empty ticket identity", ErrBadSnapshot)
		}
		if _, dup := seen[rec.id]; dup {
			return nil, fmt.Errorf("%w: duplicate ticket %q", ErrBadSnapshot, rec.id)
		}
		seen[rec.id] = struct{}{}
		switch rec.state {
		case TicketValid:
			if rec.revGen != 0 {
				return nil, fmt.Errorf("%w: valid ticket carries tombstone", ErrBadSnapshot)
			}
		case TicketRevoked:
			if rec.revGen == 0 || rec.revGen > generation || rec.gen > generation {
				return nil, fmt.Errorf("%w: inconsistent revoked ticket", ErrBadSnapshot)
			}
		case TicketExpired:
			if rec.revGen != 0 || rec.gen > generation {
				return nil, fmt.Errorf("%w: inconsistent expired ticket", ErrBadSnapshot)
			}
		default:
			return nil, fmt.Errorf("%w: unknown ticket state %q", ErrBadSnapshot, rec.state)
		}
		if rec.gen == 0 || rec.gen > generation {
			return nil, fmt.Errorf("%w: inconsistent ticket generation", ErrBadSnapshot)
		}
		state.records = append(state.records, rec)
	}

	if r.off != len(r.data) {
		return nil, fmt.Errorf("%w: trailing snapshot bytes", ErrBadSnapshot)
	}
	return state, nil
}
