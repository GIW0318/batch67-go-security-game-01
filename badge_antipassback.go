package task

import (
	"errors"
	"sort"
	"sync"
	"unsafe"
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

const (
	snapshotMagic0 = 'B'
	snapshotMagic1 = 'A'
	snapshotMagic2 = 'P'
	snapshotMagic3 = '1'
	snapshotCRCLen = 4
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

type zoneState struct {
	id        string
	occupants int
	entries   int64
	exits     int64
	members   map[string]struct{}
}

type badgeState struct {
	id               string
	holder           string
	zone             string
	zoneIndex        int
	state            string
	generation       uint64
	entries          int64
	exits            int64
	visitZoneIndexes []int
	visitNext        int
	visitCount       int
	revokedNext      string
}

// Turnstile arbitrates zones, badge generations, the occupancy ledger and the
// passback history that gate decisions, reissues and eviction share.
type Turnstile struct {
	cfg BadgeConfig

	mu           sync.Mutex
	generation   uint64
	stats        BadgeStats
	zones        map[string]*zoneState
	zoneOrder    []string
	zoneIndex    map[string]int
	badges       map[string]*badgeState
	holderBadges map[string][]string
	revokedHead  string
	revokedTail  string

	snapshotCache      []byte
	snapshotGeneration uint64
	snapshotDenials    int64
}

// NewTurnstile builds an empty turnstile with the given bounds. It starts at
// generation 1 with no zones and no badges.
func NewTurnstile(cfg BadgeConfig) *Turnstile {
	return &Turnstile{
		cfg:          cfg,
		generation:   1,
		stats:        BadgeStats{Generation: 1},
		zones:        make(map[string]*zoneState),
		zoneIndex:    make(map[string]int),
		badges:       make(map[string]*badgeState),
		holderBadges: make(map[string][]string),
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
	return t.stats.Badges
}

// ZoneCount reports how many zones are open.
func (t *Turnstile) ZoneCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.zones)
}

// ResidentBytes reports the resident size of the badge and zone tables.
func (t *Turnstile) ResidentBytes() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.estimateResidentBytesLocked()
}

// Badge reports one badge, including revoked records that have not been evicted
// yet.
func (t *Turnstile) Badge(badgeID string) (BadgeRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	badge, ok := t.badges[badgeID]
	if !ok {
		return BadgeRecord{}, false
	}
	return badgeView(badge), true
}

// Badges reports every active badge in ascending identifier order. Revoked
// records are not listed.
func (t *Turnstile) Badges() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]string, 0, t.stats.Badges)
	for id, badge := range t.badges {
		if badge.state != BadgeRevokedState {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// Zone reports one open zone.
func (t *Turnstile) Zone(zoneID string) (ZoneRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	zone, ok := t.zones[zoneID]
	if !ok {
		return ZoneRecord{}, false
	}
	return zoneView(zone), true
}

// Zones reports every open zone in ascending identifier order.
func (t *Turnstile) Zones() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]string, 0, len(t.zones))
	for id := range t.zones {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Occupants reports, in ascending identifier order, every badge the occupancy
// ledger holds as inside one zone.
func (t *Turnstile) Occupants(zoneID string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	zone, ok := t.zones[zoneID]
	if !ok {
		return []string{}
	}
	ids := make([]string, 0, len(zone.members))
	for badgeID := range zone.members {
		ids = append(ids, badgeID)
	}
	sort.Strings(ids)
	return ids
}

// OpenZone opens one zone. The identifier must not be empty, must not already be
// open and the number of open zones must stay below MaxZones. A successful call
// advances the generation.
func (t *Turnstile) OpenZone(zoneID string) (ZoneRecord, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if zoneID == "" {
		return ZoneRecord{}, ErrInvalidArgument
	}
	if _, exists := t.zones[zoneID]; exists {
		return ZoneRecord{}, ErrZoneExists
	}
	if len(t.zones) >= t.cfg.MaxZones {
		return ZoneRecord{}, ErrZoneLimit
	}

	zoneIndex := len(t.zoneOrder)
	t.zoneOrder = append(t.zoneOrder, zoneID)
	t.zoneIndex[zoneID] = zoneIndex

	zone := &zoneState{
		id:      zoneID,
		members: make(map[string]struct{}),
	}
	t.zones[zoneID] = zone
	t.stats.Zones = len(t.zones)
	t.advanceGenerationLocked()
	return zoneView(zone), nil
}

// Enroll registers one badge for one holder in the outside state. Both
// identifiers must not be empty, the badge identifier must not be held by any
// record, and the number of active badges must stay below BadgeCap. A
// successful enrollment advances the generation.
func (t *Turnstile) Enroll(badgeID, holderID string) (BadgeReceipt, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if badgeID == "" || holderID == "" {
		return BadgeReceipt{}, ErrInvalidArgument
	}
	if _, exists := t.badges[badgeID]; exists {
		return BadgeReceipt{}, ErrBadgeExists
	}
	if t.stats.Badges >= t.cfg.BadgeCap {
		return BadgeReceipt{}, ErrBadgeLimit
	}

	badge := &badgeState{
		id:         badgeID,
		holder:     holderID,
		state:      BadgeOutside,
		generation: 1,
	}
	t.badges[badgeID] = badge
	t.holderBadges[holderID] = append(t.holderBadges[holderID], badgeID)
	t.stats.Badges++
	t.stats.Enrollments++
	t.advanceGenerationLocked()

	return BadgeReceipt{
		BadgeID:    badge.id,
		HolderID:   badge.holder,
		Generation: badge.generation,
	}, nil
}

// Reissue replaces every active badge of one holder with a new badge. The holder
// must own an active badge, the new identifier must be unused and the active
// badge count must stay within BadgeCap. The replaced badges are revoked and
// release the zones they occupy; the new badge starts outside with its own
// visit history. A successful reissue advances the generation.
func (t *Turnstile) Reissue(holderID, badgeID string) (BadgeReceipt, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if holderID == "" || badgeID == "" {
		return BadgeReceipt{}, ErrInvalidArgument
	}
	if _, exists := t.badges[badgeID]; exists {
		return BadgeReceipt{}, ErrBadgeExists
	}

	oldIDs := append([]string(nil), t.holderBadges[holderID]...)
	sort.Strings(oldIDs)
	activeOldIDs := make([]string, 0, len(oldIDs))
	for _, oldID := range oldIDs {
		oldBadge := t.badges[oldID]
		if oldBadge != nil && oldBadge.state != BadgeRevokedState && oldBadge.holder == holderID {
			activeOldIDs = append(activeOldIDs, oldID)
		}
	}
	if len(activeOldIDs) == 0 {
		return BadgeReceipt{}, ErrBadgeUnknown
	}
	if t.stats.Badges-len(activeOldIDs)+1 > t.cfg.BadgeCap {
		return BadgeReceipt{}, ErrBadgeLimit
	}

	for _, oldID := range activeOldIDs {
		t.retireBadgeLocked(t.badges[oldID])
	}

	fresh := &badgeState{
		id:         badgeID,
		holder:     holderID,
		state:      BadgeOutside,
		generation: 1,
	}
	t.badges[badgeID] = fresh
	t.holderBadges[holderID] = []string{badgeID}
	t.stats.Badges++
	t.stats.Reissues++
	t.advanceGenerationLocked()

	return BadgeReceipt{
		BadgeID:    fresh.id,
		HolderID:   fresh.holder,
		Generation: fresh.generation,
	}, nil
}

// Revoke retires one active badge. A badge that is inside a zone releases it.
// The record stays visible until an eviction pass removes it. An unknown or
// already revoked badge is rejected.
func (t *Turnstile) Revoke(badgeID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if badgeID == "" {
		return ErrInvalidArgument
	}
	badge, ok := t.badges[badgeID]
	if !ok || badge.state == BadgeRevokedState {
		return ErrBadgeUnknown
	}

	t.retireBadgeLocked(badge)
	t.advanceGenerationLocked()
	return nil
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
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.enterLocked(badgeID, zoneID)
}

// EnterBatch decides every request in order and stops at the first rejected
// request, returning the decisions produced so far together with that error.
func (t *Turnstile) EnterBatch(requests []BadgeRequest) ([]BadgeDecision, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	decisions := make([]BadgeDecision, 0, len(requests))
	for _, request := range requests {
		decision, err := t.enterLocked(request.BadgeID, request.Zone)
		if err != nil {
			return decisions, err
		}
		decisions = append(decisions, decision)
	}
	return decisions, nil
}

// Exit moves one badge out of the zone it occupies, releases the occupancy and
// records the visit in the badge's history. An unknown badge and a badge that is
// not inside are rejected. An accepted exit advances the generation.
func (t *Turnstile) Exit(badgeID string) (BadgeDecision, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if badgeID == "" {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Reason: BadgeRejected, Generation: t.generation}, ErrInvalidArgument
	}

	badge, ok := t.badges[badgeID]
	if !ok {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Reason: BadgeRejected, Generation: t.generation}, ErrBadgeUnknown
	}
	if badge.state == BadgeRevokedState {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Reason: BadgeRejected, Generation: t.generation}, ErrBadgeRevoked
	}
	if badge.state != BadgeInside || badge.zone == "" {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Reason: BadgeRejected, Generation: t.generation}, ErrBadgeOutside
	}

	zoneID := badge.zone
	zone := t.zones[zoneID]
	if zone == nil {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Generation: t.generation}, ErrZoneUnknown
	}
	zoneIndex := t.zoneIndex[zoneID]

	if _, present := zone.members[badge.id]; present {
		delete(zone.members, badge.id)
		zone.occupants--
	}
	zone.exits++
	badge.exits++
	badge.recordVisit(zoneIndex, t.cfg.PassbackWindow)
	badge.zone = ""
	badge.state = BadgeOutside

	t.stats.Exits++
	t.stats.Inside--
	t.advanceGenerationLocked()

	return BadgeDecision{
		BadgeID:    badge.id,
		Zone:       zoneID,
		Reason:     BadgeAccepted,
		Accepted:   true,
		Occupants:  zone.occupants,
		Generation: t.generation,
	}, nil
}

// Transfer asks to move one badge directly into another zone without passing an
// exit. A transfer to an unopened zone is rejected as unknown; otherwise a
// transfer from a badge that is inside is rejected as a zone jump and a transfer
// from a badge that is outside is rejected as outside.
func (t *Turnstile) Transfer(badgeID, zoneID string) (BadgeDecision, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if badgeID == "" || zoneID == "" {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Generation: t.generation}, ErrInvalidArgument
	}

	zone, zoneOK := t.zones[zoneID]
	if !zoneOK {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Generation: t.generation}, ErrZoneUnknown
	}

	badge, badgeOK := t.badges[badgeID]
	if !badgeOK {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Occupants: zone.occupants, Generation: t.generation}, ErrBadgeUnknown
	}
	if badge.state == BadgeRevokedState {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Occupants: zone.occupants, Generation: t.generation}, ErrBadgeRevoked
	}
	if badge.zone != "" {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Occupants: zone.occupants, Generation: t.generation}, ErrZoneJump
	}

	t.stats.Denials++
	return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Occupants: zone.occupants, Generation: t.generation}, ErrBadgeOutside
}

// Evict inspects at most EvictBudget revoked records, oldest generation first,
// and removes them. Active badges are preserved. A pass that removes nothing
// leaves the generation unchanged.
func (t *Turnstile) Evict() (BadgeEviction, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	budget := t.cfg.EvictBudget
	if budget < 0 {
		return BadgeEviction{}, ErrInvalidArgument
	}
	examined := budget
	if examined > t.stats.Revoked {
		examined = t.stats.Revoked
	}

	evicted := 0
	currentID := t.revokedHead
	for index := 0; index < examined && currentID != ""; index++ {
		badge := t.badges[currentID]
		nextID := badge.revokedNext
		delete(t.badges, currentID)
		t.stats.Evictions++
		t.stats.Revoked--
		evicted++
		currentID = nextID
	}

	t.revokedHead = currentID
	if currentID == "" {
		t.revokedTail = ""
	}
	if evicted > 0 {
		t.advanceGenerationLocked()
	}

	return BadgeEviction{
		Examined:   examined,
		Evicted:    evicted,
		BudgetLeft: budget - examined,
		Generation: t.generation,
	}, nil
}

// Audit reports whether the badge table, the zone occupancy ledger and the
// counters agree. Orphans counts occupancy entries that no active inside badge
// accounts for.
func (t *Turnstile) Audit() (BadgeAudit, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	activeBadges := 0
	revokedBadges := 0
	insideBadges := 0
	for _, badge := range t.badges {
		switch badge.state {
		case BadgeOutside, BadgeInside:
			activeBadges++
		case BadgeRevokedState:
			revokedBadges++
		}
		if badge.state == BadgeInside {
			insideBadges++
		}
	}

	occupancy := 0
	orphans := 0
	agree := activeBadges == t.stats.Badges &&
		len(t.zones) == t.stats.Zones &&
		insideBadges == t.stats.Inside &&
		revokedBadges == t.stats.Revoked
	if len(t.zoneOrder) != len(t.zones) {
		agree = false
	}
	for index, zoneID := range t.zoneOrder {
		zone := t.zones[zoneID]
		if zone == nil || t.zoneIndex[zoneID] != index {
			agree = false
		}
	}
	for zoneID, index := range t.zoneIndex {
		if index < 0 || index >= len(t.zoneOrder) || t.zoneOrder[index] != zoneID || t.zones[zoneID] == nil {
			agree = false
		}
	}

	for zoneID, zone := range t.zones {
		occupancy += len(zone.members)
		if zone.occupants != len(zone.members) {
			agree = false
		}
		for badgeID := range zone.members {
			badge, exists := t.badges[badgeID]
			if !exists || badge.state != BadgeInside || badge.zone != zoneID {
				orphans++
				agree = false
			}
		}
	}
	if occupancy != t.stats.Inside {
		agree = false
	}

	for badgeID, badge := range t.badges {
		if badge.state != BadgeInside {
			continue
		}
		if badge.zoneIndex != t.zoneIndex[badge.zone] {
			agree = false
		}
		zone := t.zones[badge.zone]
		if zone == nil {
			agree = false
			continue
		}
		if _, present := zone.members[badgeID]; !present {
			agree = false
		}
	}
	for _, badge := range t.badges {
		for _, visitIndex := range badge.visitZoneIndexes {
			if visitIndex < 0 || visitIndex >= len(t.zoneOrder) {
				agree = false
			}
		}
	}

	holderEntries := 0
	for holderID, badgeIDs := range t.holderBadges {
		for _, badgeID := range badgeIDs {
			holderEntries++
			badge, exists := t.badges[badgeID]
			if !exists || badge.state == BadgeRevokedState || badge.holder != holderID {
				agree = false
			}
		}
	}
	if holderEntries != activeBadges {
		agree = false
	}

	queueCount := 0
	for currentID := t.revokedHead; currentID != ""; {
		badge := t.badges[currentID]
		if badge == nil || badge.state != BadgeRevokedState {
			agree = false
			break
		}
		queueCount++
		currentID = badge.revokedNext
	}
	if queueCount != revokedBadges {
		agree = false
	}

	return BadgeAudit{
		Badges:     activeBadges,
		Zones:      len(t.zones),
		Occupants:  occupancy,
		Revoked:    revokedBadges,
		Orphans:    orphans,
		Agree:      agree,
		Generation: t.generation,
	}, nil
}

// Configure replaces the bounds without touching open zones, badges or
// occupancy. Every bound must be positive, and the new bounds must be able to
// hold the zones and active badges already present. A successful configuration
// advances the generation.
func (t *Turnstile) Configure(cfg BadgeConfig) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if cfg.MaxZones <= 0 || cfg.BadgeCap <= 0 || cfg.PassbackWindow <= 0 || cfg.EvictBudget <= 0 {
		return ErrInvalidArgument
	}
	if len(t.zones) > cfg.MaxZones || t.stats.Badges > cfg.BadgeCap {
		return ErrInvalidArgument
	}

	t.cfg = cfg
	t.advanceGenerationLocked()
	return nil
}

// Snapshot exports the turnstile as opaque bytes.
func (t *Turnstile) Snapshot() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.snapshotCache != nil && t.snapshotGeneration == t.generation && t.snapshotDenials == t.stats.Denials {
		return cloneCompactSnapshotBytes(t.snapshotCache), nil
	}

	data := encodeCompactSnapshot(t)
	t.snapshotCache = data
	t.snapshotGeneration = t.generation
	t.snapshotDenials = t.stats.Denials
	return cloneCompactSnapshotBytes(data), nil
}

// Restore replaces the whole turnstile state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (t *Turnstile) Restore(data []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	restored, err := decodeCompactSnapshot(data)
	if err != nil {
		return err
	}

	t.cfg = restored.cfg
	t.generation = restored.generation
	t.stats = restored.stats
	t.zones = restored.zones
	t.zoneOrder = restored.zoneOrder
	t.zoneIndex = restored.zoneIndex
	t.badges = restored.badges
	t.holderBadges = restored.holderBadges
	t.revokedHead = restored.revokedHead
	t.revokedTail = restored.revokedTail
	t.snapshotCache = nil
	t.snapshotGeneration = 0
	t.snapshotDenials = 0
	return nil
}

func (t *Turnstile) advanceGenerationLocked() {
	t.generation++
	t.stats.Generation = t.generation
	t.snapshotCache = nil
}

func (t *Turnstile) enterLocked(badgeID, zoneID string) (BadgeDecision, error) {
	if badgeID == "" || zoneID == "" {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Generation: t.generation}, ErrInvalidArgument
	}

	badge, exists := t.badges[badgeID]
	if !exists {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Generation: t.generation}, ErrBadgeUnknown
	}
	if badge.state == BadgeRevokedState {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Generation: t.generation}, ErrBadgeRevoked
	}

	zone, exists := t.zones[zoneID]
	if !exists {
		t.stats.Denials++
		return BadgeDecision{BadgeID: badgeID, Zone: zoneID, Reason: BadgeRejected, Generation: t.generation}, ErrZoneUnknown
	}
	zoneIndex := t.zoneIndex[zoneID]

	if badge.zone != "" {
		t.stats.Denials++
		return BadgeDecision{
			BadgeID:    badgeID,
			Zone:       zoneID,
			Reason:     BadgeRejected,
			Occupants:  zone.occupants,
			Generation: t.generation,
		}, zoneTransitionError(badge.zone, zoneID)
	}

	if badge.containsRecentVisit(zoneIndex, t.cfg.PassbackWindow) {
		t.stats.Denials++
		return BadgeDecision{
			BadgeID:    badgeID,
			Zone:       zoneID,
			Reason:     BadgeRejected,
			Occupants:  zone.occupants,
			Generation: t.generation,
		}, ErrZoneRepeat
	}

	zone.members[badge.id] = struct{}{}
	zone.occupants++
	zone.entries++
	badge.state = BadgeInside
	badge.zone = zoneID
	badge.zoneIndex = zoneIndex
	badge.entries++

	t.stats.Entries++
	t.stats.Inside++
	t.advanceGenerationLocked()

	return BadgeDecision{
		BadgeID:    badge.id,
		Zone:       zoneID,
		Reason:     BadgeAccepted,
		Accepted:   true,
		Occupants:  zone.occupants,
		Generation: t.generation,
	}, nil
}

func zoneTransitionError(currentZone, requestedZone string) error {
	if currentZone == requestedZone {
		return ErrZoneRepeat
	}
	return ErrZoneJump
}

func (t *Turnstile) retireBadgeLocked(badge *badgeState) {
	if badge.state == BadgeRevokedState {
		return
	}

	wasInside := badge.state == BadgeInside
	if badge.zone != "" {
		if zone := t.zones[badge.zone]; zone != nil {
			if _, present := zone.members[badge.id]; present {
				delete(zone.members, badge.id)
				zone.occupants--
			}
		}
		badge.zone = ""
		badge.zoneIndex = 0
	}
	if wasInside {
		t.stats.Inside--
	}

	t.removeHolderBadgeLocked(badge.holder, badge.id)
	badge.state = BadgeRevokedState
	badge.revokedNext = ""
	if t.revokedHead == "" {
		t.revokedHead = badge.id
		t.revokedTail = badge.id
	} else {
		t.badges[t.revokedTail].revokedNext = badge.id
		t.revokedTail = badge.id
	}

	t.stats.Badges--
	t.stats.Revoked++
	t.stats.Revocations++
}

func (t *Turnstile) removeHolderBadgeLocked(holderID, badgeID string) {
	badgeIDs := t.holderBadges[holderID]
	kept := badgeIDs[:0]
	for _, existingID := range badgeIDs {
		if existingID != badgeID {
			kept = append(kept, existingID)
		}
	}
	if len(kept) == 0 {
		delete(t.holderBadges, holderID)
	} else {
		t.holderBadges[holderID] = kept
	}
}

func badgeView(badge *badgeState) BadgeRecord {
	return BadgeRecord{
		BadgeID:    badge.id,
		HolderID:   badge.holder,
		Zone:       badge.zone,
		State:      badge.state,
		Generation: badge.generation,
		Entries:    badge.entries,
		Exits:      badge.exits,
	}
}

func zoneView(zone *zoneState) ZoneRecord {
	return ZoneRecord{
		ZoneID:    zone.id,
		Occupants: zone.occupants,
		Entries:   zone.entries,
		Exits:     zone.exits,
	}
}

func (b *badgeState) ensureVisitRing(window int) {
	if window <= 0 {
		window = 1
	}
	if len(b.visitZoneIndexes) == window {
		return
	}

	oldVisits := b.chronologicalVisitIndexes()
	if len(oldVisits) > window {
		oldVisits = oldVisits[len(oldVisits)-window:]
	}
	ring := make([]int, window)
	copy(ring, oldVisits)
	b.visitZoneIndexes = ring
	b.visitCount = len(oldVisits)
	b.visitNext = b.visitCount % window
}

func (b *badgeState) recordVisit(zoneIndex int, window int) {
	b.ensureVisitRing(window)
	ringSize := len(b.visitZoneIndexes)
	b.visitZoneIndexes[b.visitNext] = zoneIndex
	b.visitNext = (b.visitNext + 1) % ringSize
	if b.visitCount < ringSize {
		b.visitCount++
	}
}

func (b *badgeState) chronologicalVisitIndexes() []int {
	if b.visitCount == 0 || len(b.visitZoneIndexes) == 0 {
		return nil
	}
	ringSize := len(b.visitZoneIndexes)
	start := (b.visitNext - b.visitCount + ringSize) % ringSize
	visits := make([]int, 0, b.visitCount)
	for offset := 0; offset < b.visitCount; offset++ {
		visits = append(visits, b.visitZoneIndexes[(start+offset)%ringSize])
	}
	return visits
}

func (b *badgeState) containsRecentVisit(targetZoneIndex int, window int) bool {
	if b.visitCount == 0 || len(b.visitZoneIndexes) == 0 || window <= 0 {
		return false
	}
	comparisons := b.visitCount
	if comparisons > window {
		comparisons = window
	}
	ringSize := len(b.visitZoneIndexes)
	start := (b.visitNext - comparisons + ringSize) % ringSize
	for offset := 0; offset < comparisons; offset++ {
		if b.visitZoneIndexes[(start+offset)%ringSize] == targetZoneIndex {
			return true
		}
	}
	return false
}

func (t *Turnstile) estimateResidentBytesLocked() int {
	if len(t.zones) == 0 && len(t.badges) == 0 && len(t.holderBadges) == 0 && t.revokedHead == "" {
		return 0
	}

	bytesTotal := int(unsafe.Sizeof(Turnstile{}))
	stringHeader := int(unsafe.Sizeof(""))
	pointerSize := int(unsafe.Sizeof((*zoneState)(nil)))

	bytesTotal += mapTableBytes(len(t.zones), stringHeader, pointerSize)
	bytesTotal += mapTableBytes(len(t.zoneIndex), stringHeader, int(unsafe.Sizeof(0)))
	bytesTotal += cap(t.zoneOrder) * stringHeader
	bytesTotal += mapTableBytes(len(t.badges), stringHeader, int(unsafe.Sizeof((*badgeState)(nil))))
	bytesTotal += mapTableBytes(len(t.holderBadges), stringHeader, int(unsafe.Sizeof([]string{})))

	for _, zone := range t.zones {
		bytesTotal += int(unsafe.Sizeof(zoneState{})) + len(zone.id)
		bytesTotal += mapTableBytes(len(zone.members), stringHeader, 0)
	}

	for _, badge := range t.badges {
		bytesTotal += int(unsafe.Sizeof(badgeState{}))
		bytesTotal += len(badge.id) + len(badge.holder) + len(badge.zone)
		bytesTotal += cap(badge.visitZoneIndexes) * int(unsafe.Sizeof(0))
	}

	for _, badgeIDs := range t.holderBadges {
		bytesTotal += cap(badgeIDs) * stringHeader
	}
	bytesTotal += len(t.snapshotCache)
	return bytesTotal
}

func mapTableBytes(entryCount, keySize, elementSize int) int {
	if entryCount <= 0 {
		return 0
	}
	bucketCount := (entryCount*2 + 12) / 13
	if bucketCount < 1 {
		bucketCount = 1
	}
	bucketBytes := 8 + 8*keySize + 8*elementSize
	return bucketCount*bucketBytes + 64
}
