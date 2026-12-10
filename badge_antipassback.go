package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the turnstile.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrZoneUnknown     = errors.New("zone is not open")
	ErrZoneExists      = errors.New("zone is already open")
	ErrZoneLimit       = errors.New("zone capacity reached")
	ErrZoneRepeat      = errors.New("zone was entered too recently")
	ErrZoneJump        = errors.New("badge may not move between zones directly")
	ErrBadgeUnknown    = errors.New("badge is not enrolled")
	ErrBadgeExists     = errors.New("badge identifier is already used")
	ErrBadgeRevoked    = errors.New("badge has been revoked")
	ErrBadgeLimit      = errors.New("badge capacity reached")
	ErrBadgeOutside    = errors.New("badge is not inside a zone")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Badge states kept by the turnstile.
const (
	BadgeOutside      = "outside"
	BadgeInside       = "inside"
	BadgeRevokedState = "revoked"
)

// Decision reasons reported for one gate decision.
const (
	BadgeAccepted = "accepted"
	BadgeRejected = "rejected"
)

// BadgeConfig bounds one turnstile. MaxZones is how many zones may be open,
// BadgeCap how many active badges may exist, PassbackWindow how many recent
// zone visits a badge remembers and EvictBudget how many revoked records one
// eviction pass may inspect.
type BadgeConfig struct {
	MaxZones       int
	BadgeCap       int
	PassbackWindow int
	EvictBudget    int
}

// BadgeRecord is the visible state of one badge. Zone names the zone the badge
// is inside, and is empty while the badge is outside.
type BadgeRecord struct {
	BadgeID    string
	HolderID   string
	Zone       string
	State      string
	Generation uint64
	Entries    int64
	Exits      int64
}

// ZoneRecord is the visible state of one zone.
type ZoneRecord struct {
	ZoneID    string
	Occupants int
	Entries   int64
	Exits     int64
}

// BadgeReceipt is the outcome of one enrollment or reissue.
type BadgeReceipt struct {
	BadgeID    string
	HolderID   string
	Generation uint64
}

// BadgeRequest is one gate request.
type BadgeRequest struct {
	BadgeID string
	Zone    string
}

// BadgeDecision is the outcome of one gate decision. Occupants is the number of
// badges the zone holds after the decision.
type BadgeDecision struct {
	BadgeID    string
	Zone       string
	Reason     string
	Accepted   bool
	Occupants  int
	Generation uint64
}

// BadgeEviction is the outcome of one bounded eviction pass over revoked
// records.
type BadgeEviction struct {
	Examined   int
	Evicted    int
	BudgetLeft int
	Generation uint64
}

// BadgeAudit is a consistency read of the turnstile.
type BadgeAudit struct {
	Badges     int // active badges
	Zones      int
	Occupants  int // badges the occupancy ledger holds as inside
	Revoked    int // revoked records not yet evicted
	Orphans    int
	Agree      bool
	Generation uint64
}

// BadgeStats counts the activity of one turnstile.
type BadgeStats struct {
	Badges      int
	Zones       int
	Inside      int
	Revoked     int
	Enrollments int64
	Entries     int64
	Exits       int64
	Denials     int64
	Reissues    int64
	Revocations int64
	Evictions   int64
	Generation  uint64
}

// Turnstile arbitrates zones, badge generations, the occupancy ledger and the
// passback history that gate decisions, reissues and eviction share.
type Turnstile struct {
	cfg BadgeConfig

	mu         sync.Mutex
	generation uint64
	stats      BadgeStats
}

// NewTurnstile builds an empty turnstile with the given bounds. It starts at
// generation 1 with no zones and no badges.
func NewTurnstile(cfg BadgeConfig) *Turnstile {
	return &Turnstile{
		cfg:        cfg,
		generation: 1,
		stats:      BadgeStats{Generation: 1},
	}
}

// Config returns the bounds the turnstile was built with.
func (t *Turnstile) Config() BadgeConfig {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cfg
}

// Generation reports the current turnstile generation.
func (t *Turnstile) Generation() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.generation
}

// Stats returns the counters of the turnstile.
func (t *Turnstile) Stats() BadgeStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stats
}

// BadgeCount reports how many active badges the turnstile holds.
func (t *Turnstile) BadgeCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return 0
}

// ZoneCount reports how many zones are open.
func (t *Turnstile) ZoneCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return 0
}

// ResidentBytes reports the resident size of the badge and zone tables.
func (t *Turnstile) ResidentBytes() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return 0
}

// Badge reports one badge, including revoked records that have not been evicted
// yet.
func (t *Turnstile) Badge(badgeID string) (BadgeRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return BadgeRecord{}, false
}

// Badges reports every active badge in ascending identifier order. Revoked
// records are not listed.
func (t *Turnstile) Badges() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return nil
}

// Zone reports one open zone.
func (t *Turnstile) Zone(zoneID string) (ZoneRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return ZoneRecord{}, false
}

// Zones reports every open zone in ascending identifier order.
func (t *Turnstile) Zones() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return nil
}

// Occupants reports, in ascending identifier order, every badge the occupancy
// ledger holds as inside one zone.
func (t *Turnstile) Occupants(zoneID string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return nil
}

// OpenZone opens one zone. The identifier must not be empty, must not already be
// open and the number of open zones must stay below MaxZones. A successful call
// advances the generation.
func (t *Turnstile) OpenZone(zoneID string) (ZoneRecord, error) {
	return ZoneRecord{}, errNotImplemented
}

// Enroll registers one badge for one holder in the outside state. Both
// identifiers must not be empty, the badge identifier must not be held by any
// record, and the number of active badges must stay below BadgeCap. A
// successful enrollment advances the generation.
func (t *Turnstile) Enroll(badgeID, holderID string) (BadgeReceipt, error) {
	return BadgeReceipt{}, errNotImplemented
}

// Reissue replaces every active badge of one holder with a new badge. The holder
// must own an active badge, the new identifier must be unused and the active
// badge count must stay within BadgeCap. The replaced badges are revoked and
// release the zones they occupy; the new badge starts outside with its own
// visit history. A successful reissue advances the generation.
func (t *Turnstile) Reissue(holderID, badgeID string) (BadgeReceipt, error) {
	return BadgeReceipt{}, errNotImplemented
}

// Revoke retires one active badge. A badge that is inside a zone releases it.
// The record stays visible until an eviction pass removes it. An unknown or
// already revoked badge is rejected.
func (t *Turnstile) Revoke(badgeID string) error {
	return errNotImplemented
}

// Enter admits one badge into one zone. The badge must be active and the zone
// must be open. A badge that is already inside the same zone is rejected as a
// repeated entry, one that is inside another zone is rejected as a zone jump,
// and a zone that appears in the badge's recent visit history is rejected as a
// passback. Empty identifiers are rejected as invalid, an unknown badge as
// unknown, a revoked badge as revoked and an unopened zone as unknown. An
// accepted entry moves the badge inside, grows the zone occupancy and the
// generation.
func (t *Turnstile) Enter(badgeID, zoneID string) (BadgeDecision, error) {
	return BadgeDecision{}, errNotImplemented
}

// EnterBatch decides every request in order and stops at the first rejected
// request, returning the decisions produced so far together with that error.
func (t *Turnstile) EnterBatch(requests []BadgeRequest) ([]BadgeDecision, error) {
	return nil, errNotImplemented
}

// Exit moves one badge out of the zone it occupies, releases the occupancy and
// records the visit in the badge's history. An unknown badge and a badge that is
// not inside are rejected. An accepted exit advances the generation.
func (t *Turnstile) Exit(badgeID string) (BadgeDecision, error) {
	return BadgeDecision{}, errNotImplemented
}

// Transfer asks to move one badge directly into another zone without passing an
// exit. A transfer to an unopened zone is rejected as unknown; otherwise a
// transfer from a badge that is inside is rejected as a zone jump and a transfer
// from a badge that is outside is rejected as outside.
func (t *Turnstile) Transfer(badgeID, zoneID string) (BadgeDecision, error) {
	return BadgeDecision{}, errNotImplemented
}

// Evict inspects at most EvictBudget revoked records, oldest generation first,
// and removes them. Active badges are preserved. A pass that removes nothing
// leaves the generation unchanged.
func (t *Turnstile) Evict() (BadgeEviction, error) {
	return BadgeEviction{}, errNotImplemented
}

// Audit reports whether the badge table, the zone occupancy ledger and the
// counters agree. Orphans counts occupancy entries that no active inside badge
// accounts for.
func (t *Turnstile) Audit() (BadgeAudit, error) {
	return BadgeAudit{}, errNotImplemented
}

// Configure replaces the bounds without touching open zones, badges or
// occupancy. Every bound must be positive, and the new bounds must be able to
// hold the zones and active badges already present. A successful configuration
// advances the generation.
func (t *Turnstile) Configure(cfg BadgeConfig) error {
	return errNotImplemented
}

// Snapshot exports the turnstile as opaque bytes.
func (t *Turnstile) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole turnstile state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (t *Turnstile) Restore(data []byte) error {
	return errNotImplemented
}
