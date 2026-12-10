package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrWallExists      = errors.New("wall already registered")
	ErrWallMissing     = errors.New("wall not registered")
	ErrWallLimit       = errors.New("wall capacity reached")
	ErrAnchorExists    = errors.New("anchor already registered")
	ErrAnchorMissing   = errors.New("anchor not registered")
	ErrAnchorRetired   = errors.New("anchor has been retired")
	ErrAnchorLimit     = errors.New("anchor capacity reached")
	ErrHandBusy        = errors.New("hand already holds a lease")
	ErrPersonLimit     = errors.New("climber capacity reached")
	ErrLeaseMissing    = errors.New("grip lease not found")
	ErrLeaseStale      = errors.New("grip lease belongs to an older anchor generation")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	HandLeft  = "left"
	HandRight = "right"

	climbSnapshotMagic   = "gsb-batch67-go-game-climb-anchor-lease-v1"
	climbSnapshotVersion = 1
)

var handOrder = []string{HandLeft, HandRight}

type ClimbConfig struct {
	MaxWalls     int
	MaxAnchors   int
	MaxPeople    int
	ExpireBudget int
}

type WallView struct {
	ID      string
	Anchors int
	Epoch   uint64
}

type AnchorView struct {
	ID         string
	WallID     string
	Level      int
	Generation uint64
	Retired    bool
	Held       int
}

type LeaseView struct {
	PersonID    string
	Hand        string
	AnchorID    string
	AnchorEpoch uint64
	Sequence    uint64
	Renewals    int
	Revision    uint64
}

type SwapReport struct {
	PersonID    string
	LeftAnchor  string
	RightAnchor string
	Generation  uint64
	Revision    uint64
}

type ExpireReport struct {
	Examined   int
	Expired    int
	BudgetLeft int
	Generation uint64
	Revision   uint64
}

type ClimbStats struct {
	Walls      int
	Anchors    int
	Retired    int
	People     int
	Leases     int
	Grabs      int64
	Transfers  int64
	Swaps      int64
	Renewals   int64
	Releases   int64
	Expired    int64
	Rejected   int64
	Generation uint64
	Revision   uint64
}

type handKey struct {
	Person string
	Hand   string
}

type anchorRecord struct {
	id         string
	wallID     string
	level      int
	generation uint64
	retired    bool
	held       int
}

type leaseRecord struct {
	personID    string
	hand        string
	anchorID    string
	anchorEpoch uint64
	sequence    uint64
	renewals    int
	revision    uint64
	scanIndex   int
}

type reviewEvent struct {
	key      handKey
	sequence uint64
}

type anchorViewCacheEntry struct {
	generation uint64
	views      []AnchorView
}

type snapshotDocument struct {
	Magic      string
	Version    int
	Config     ClimbConfig
	Generation uint64
	Revision   uint64
	Sequence   uint64
	Stats      ClimbStats
	Walls      []string
	Anchors    []AnchorView
	Leases     []LeaseView
}

var errLedgerInconsistent = errors.New("climb anchor ledger state is inconsistent")

type ClimbAnchorLedger struct {
	cfg ClimbConfig

	mu           sync.Mutex
	generation   uint64
	revision     uint64
	sequence     uint64
	reviewLog    []reviewEvent
	reviewCursor int

	stats ClimbStats

	walls        map[string]struct{}
	anchors      map[string]*anchorRecord
	wallAnchors  map[string][]*anchorRecord
	anchorCache  map[string]anchorViewCacheEntry
	leases       map[handKey]*leaseRecord
	people       map[string]struct{}
	anchorPeople map[string]map[string]int
}

func NewClimbAnchorLedger(cfg ClimbConfig) *ClimbAnchorLedger {
	return &ClimbAnchorLedger{
		cfg:          cfg,
		generation:   1,
		stats:        ClimbStats{Generation: 1},
		walls:        make(map[string]struct{}),
		anchors:      make(map[string]*anchorRecord),
		wallAnchors:  make(map[string][]*anchorRecord),
		anchorCache:  make(map[string]anchorViewCacheEntry),
		leases:       make(map[handKey]*leaseRecord),
		people:       make(map[string]struct{}),
		anchorPeople: make(map[string]map[string]int),
	}
}

func validClimbConfig(cfg ClimbConfig) bool {
	return cfg.MaxWalls > 0 && cfg.MaxAnchors > 0 && cfg.MaxPeople > 0 && cfg.ExpireBudget > 0
}

func validHand(hand string) bool {
	return hand == HandLeft || hand == HandRight
}

func handRank(hand string) int {
	if hand == HandLeft {
		return 0
	}
	return 1
}

func sortedStringKeys(values map[string]struct{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func insertSortedAnchor(values []*anchorRecord, value *anchorRecord) []*anchorRecord {
	index := sort.Search(len(values), func(i int) bool {
		return values[i].id >= value.id
	})
	if index < len(values) && values[index].id == value.id {
		return values
	}
	values = append(values, nil)
	copy(values[index+1:], values[index:])
	values[index] = value
	return values
}

func removeSortedAnchor(values []*anchorRecord, anchorID string) []*anchorRecord {
	index := sort.Search(len(values), func(i int) bool {
		return values[i].id >= anchorID
	})
	if index >= len(values) || values[index].id != anchorID {
		return values
	}
	copy(values[index:], values[index+1:])
	last := len(values) - 1
	values[last] = nil
	return values[:last]
}

func wallIndexContains(entries []*anchorRecord, anchorID string) bool {
	index := sort.Search(len(entries), func(i int) bool {
		return entries[i].id >= anchorID
	})
	return index < len(entries) && entries[index].id == anchorID
}

func lessHandKey(left, right handKey) bool {
	if left.Person != right.Person {
		return left.Person < right.Person
	}
	return handRank(left.Hand) < handRank(right.Hand)
}

func (c *ClimbAnchorLedger) sortedLeaseKeysLocked() []handKey {
	keys := make([]handKey, 0, len(c.leases))
	for key := range c.leases {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return lessHandKey(keys[i], keys[j])
	})
	return keys
}

func (c *ClimbAnchorLedger) advanceLocked() {
	c.generation++
	c.revision++
	c.stats.Generation = c.generation
	c.stats.Revision = c.revision
}

func (c *ClimbAnchorLedger) syncStatsLocked() {
	c.stats.Walls = len(c.walls)
	c.stats.Anchors = len(c.anchors)
	c.stats.Leases = len(c.leases)
	c.stats.People = len(c.people)
	c.stats.Generation = c.generation
	c.stats.Revision = c.revision
}

func (c *ClimbAnchorLedger) rejectLocked() {
	c.stats.Rejected++
}

func (c *ClimbAnchorLedger) wallViewLocked(wallID string) WallView {
	return WallView{
		ID:      wallID,
		Anchors: len(c.wallAnchors[wallID]),
		Epoch:   c.generation,
	}
}

func (c *ClimbAnchorLedger) anchorViewLocked(anchor *anchorRecord) AnchorView {
	return AnchorView{
		ID:         anchor.id,
		WallID:     anchor.wallID,
		Level:      anchor.level,
		Generation: anchor.generation,
		Retired:    anchor.retired,
		Held:       anchor.held,
	}
}

func leaseViewLocked(lease *leaseRecord) LeaseView {
	return LeaseView{
		PersonID:    lease.personID,
		Hand:        lease.hand,
		AnchorID:    lease.anchorID,
		AnchorEpoch: lease.anchorEpoch,
		Sequence:    lease.sequence,
		Renewals:    lease.renewals,
		Revision:    lease.revision,
	}
}

func (c *ClimbAnchorLedger) addOccupancyLocked(anchorID, personID string) {
	occupants := c.anchorPeople[anchorID]
	if occupants == nil {
		occupants = make(map[string]int)
		c.anchorPeople[anchorID] = occupants
	}
	occupants[personID]++
}

func (c *ClimbAnchorLedger) removeOccupancyLocked(anchorID, personID string) {
	occupants := c.anchorPeople[anchorID]
	if occupants == nil {
		return
	}
	occupants[personID]--
	if occupants[personID] <= 0 {
		delete(occupants, personID)
	}
	if len(occupants) == 0 {
		delete(c.anchorPeople, anchorID)
	}
}

func (c *ClimbAnchorLedger) removeLeaseLocked(lease *leaseRecord) {
	key := handKey{Person: lease.personID, Hand: lease.hand}
	delete(c.leases, key)
	c.removeOccupancyLocked(lease.anchorID, lease.personID)
	if anchor := c.anchors[lease.anchorID]; anchor != nil && anchor.held > 0 {
		anchor.held--
	}
	if _, leftExists := c.leases[handKey{Person: lease.personID, Hand: HandLeft}]; !leftExists {
		if _, rightExists := c.leases[handKey{Person: lease.personID, Hand: HandRight}]; !rightExists {
			delete(c.people, lease.personID)
		}
	}
	c.stats.Leases = len(c.leases)
	c.stats.People = len(c.people)
}

func (c *ClimbAnchorLedger) moveLeaseToAnchorLocked(lease *leaseRecord, target *anchorRecord) {
	oldAnchorID := lease.anchorID
	c.removeOccupancyLocked(oldAnchorID, lease.personID)
	if oldAnchor := c.anchors[oldAnchorID]; oldAnchor != nil && oldAnchor.held > 0 {
		oldAnchor.held--
	}

	lease.anchorID = target.id
	lease.anchorEpoch = target.generation
	target.held++
	c.addOccupancyLocked(target.id, lease.personID)
}

func (c *ClimbAnchorLedger) setReviewSequenceLocked(lease *leaseRecord) {
	if lease.scanIndex >= 0 && lease.scanIndex < len(c.reviewLog) {
		c.reviewLog[lease.scanIndex].sequence = lease.sequence
	}
}

func (c *ClimbAnchorLedger) Config() ClimbConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

func (c *ClimbAnchorLedger) Configure(cfg ClimbConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validClimbConfig(cfg) {
		c.rejectLocked()
		return ErrInvalidArgument
	}
	c.cfg = cfg
	c.advanceLocked()
	return nil
}

func (c *ClimbAnchorLedger) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

func (c *ClimbAnchorLedger) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

func (c *ClimbAnchorLedger) Stats() ClimbStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.syncStatsLocked()
	return c.stats
}

func (c *ClimbAnchorLedger) PlaceWall(wallID string) (WallView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if wallID == "" {
		c.rejectLocked()
		return WallView{}, ErrInvalidArgument
	}
	if _, exists := c.walls[wallID]; exists {
		c.rejectLocked()
		return WallView{}, ErrWallExists
	}
	if len(c.walls) >= c.cfg.MaxWalls {
		c.rejectLocked()
		return WallView{}, ErrWallLimit
	}

	c.walls[wallID] = struct{}{}
	c.wallAnchors[wallID] = make([]*anchorRecord, 0)
	c.advanceLocked()
	c.syncStatsLocked()
	return c.wallViewLocked(wallID), nil
}

func (c *ClimbAnchorLedger) Wall(wallID string) (WallView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.walls[wallID]; !exists {
		return WallView{}, false
	}
	return c.wallViewLocked(wallID), true
}

func (c *ClimbAnchorLedger) Walls() []WallView {
	c.mu.Lock()
	defer c.mu.Unlock()

	wallIDs := sortedStringKeys(c.walls)
	views := make([]WallView, 0, len(wallIDs))
	for _, wallID := range wallIDs {
		views = append(views, c.wallViewLocked(wallID))
	}
	return views
}

func (c *ClimbAnchorLedger) PlaceAnchor(anchorID, wallID string, level int) (AnchorView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if anchorID == "" || wallID == "" || level <= 0 {
		c.rejectLocked()
		return AnchorView{}, ErrInvalidArgument
	}
	if _, wallExists := c.walls[wallID]; !wallExists {
		c.rejectLocked()
		return AnchorView{}, ErrWallMissing
	}
	if _, anchorExists := c.anchors[anchorID]; anchorExists {
		c.rejectLocked()
		return AnchorView{}, ErrAnchorExists
	}
	if len(c.anchors) >= c.cfg.MaxAnchors {
		c.rejectLocked()
		return AnchorView{}, ErrAnchorLimit
	}

	anchor := &anchorRecord{
		id:         anchorID,
		wallID:     wallID,
		level:      level,
		generation: 1,
	}
	c.anchors[anchorID] = anchor
	c.wallAnchors[wallID] = insertSortedAnchor(c.wallAnchors[wallID], anchor)
	c.advanceLocked()
	c.syncStatsLocked()
	return c.anchorViewLocked(anchor), nil
}

func (c *ClimbAnchorLedger) ReplaceAnchor(oldAnchorID, newAnchorID string) (AnchorView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if oldAnchorID == "" || newAnchorID == "" {
		c.rejectLocked()
		return AnchorView{}, ErrInvalidArgument
	}
	oldAnchor := c.anchors[oldAnchorID]
	if oldAnchor == nil {
		c.rejectLocked()
		return AnchorView{}, ErrAnchorMissing
	}
	if oldAnchor.retired {
		c.rejectLocked()
		return AnchorView{}, ErrAnchorRetired
	}
	if _, exists := c.anchors[newAnchorID]; exists {
		c.rejectLocked()
		return AnchorView{}, ErrAnchorExists
	}
	if len(c.anchors) >= c.cfg.MaxAnchors {
		c.rejectLocked()
		return AnchorView{}, ErrAnchorLimit
	}

	successor := &anchorRecord{
		id:         newAnchorID,
		wallID:     oldAnchor.wallID,
		level:      oldAnchor.level,
		generation: oldAnchor.generation + 1,
	}
	c.anchors[newAnchorID] = successor
	c.wallAnchors[oldAnchor.wallID] = insertSortedAnchor(c.wallAnchors[oldAnchor.wallID], successor)

	persons := make([]string, 0, len(c.anchorPeople[oldAnchorID]))
	for personID := range c.anchorPeople[oldAnchorID] {
		persons = append(persons, personID)
	}
	sort.Strings(persons)
	migratedLeases := make([]*leaseRecord, 0, len(c.leases))
	for _, personID := range persons {
		for _, hand := range handOrder {
			lease := c.leases[handKey{Person: personID, Hand: hand}]
			if lease == nil || lease.anchorID != oldAnchorID {
				continue
			}
			c.moveLeaseToAnchorLocked(lease, successor)
			migratedLeases = append(migratedLeases, lease)
		}
	}

	oldAnchor.retired = true
	c.wallAnchors[oldAnchor.wallID] = removeSortedAnchor(c.wallAnchors[oldAnchor.wallID], oldAnchorID)
	c.stats.Retired++
	c.advanceLocked()
	for _, lease := range migratedLeases {
		lease.revision = c.revision
	}
	c.syncStatsLocked()
	return c.anchorViewLocked(successor), nil
}

func (c *ClimbAnchorLedger) RetireAnchor(anchorID string) (AnchorView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if anchorID == "" {
		c.rejectLocked()
		return AnchorView{}, ErrInvalidArgument
	}
	anchor := c.anchors[anchorID]
	if anchor == nil {
		c.rejectLocked()
		return AnchorView{}, ErrAnchorMissing
	}
	if anchor.retired {
		c.rejectLocked()
		return AnchorView{}, ErrAnchorRetired
	}

	anchor.retired = true
	c.wallAnchors[anchor.wallID] = removeSortedAnchor(c.wallAnchors[anchor.wallID], anchorID)
	c.stats.Retired++

	for personID := range c.anchorPeople[anchorID] {
		for _, hand := range handOrder {
			lease := c.leases[handKey{Person: personID, Hand: hand}]
			if lease != nil && lease.anchorID == anchorID && lease.scanIndex < c.reviewCursor {
				c.reviewCursor = lease.scanIndex
			}
		}
	}

	c.advanceLocked()
	c.syncStatsLocked()
	return c.anchorViewLocked(anchor), nil
}

func (c *ClimbAnchorLedger) Anchor(anchorID string) (AnchorView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	anchor, exists := c.anchors[anchorID]
	if !exists {
		return AnchorView{}, false
	}
	return c.anchorViewLocked(anchor), true
}

func (c *ClimbAnchorLedger) Anchors(wallID string) []AnchorView {
	c.mu.Lock()
	defer c.mu.Unlock()

	if cached, exists := c.anchorCache[wallID]; exists && cached.generation == c.generation {
		return cached.views
	}

	anchorEntries, exists := c.wallAnchors[wallID]
	if !exists {
		views := make([]AnchorView, 0)
		c.anchorCache[wallID] = anchorViewCacheEntry{generation: c.generation, views: views}
		return views
	}
	views := make([]AnchorView, len(anchorEntries))
	for index, anchor := range anchorEntries {
		views[index] = c.anchorViewLocked(anchor)
	}
	c.anchorCache[wallID] = anchorViewCacheEntry{generation: c.generation, views: views}
	return views
}

func (c *ClimbAnchorLedger) Grab(personID, anchorID, hand string) (LeaseView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if personID == "" || anchorID == "" {
		c.rejectLocked()
		return LeaseView{}, ErrInvalidArgument
	}
	if !validHand(hand) {
		c.rejectLocked()
		return LeaseView{}, ErrInvalidArgument
	}
	anchor := c.anchors[anchorID]
	if anchor == nil {
		c.rejectLocked()
		return LeaseView{}, ErrAnchorMissing
	}
	if anchor.retired {
		c.rejectLocked()
		return LeaseView{}, ErrAnchorRetired
	}
	key := handKey{Person: personID, Hand: hand}
	if _, exists := c.leases[key]; exists {
		c.rejectLocked()
		return LeaseView{}, ErrHandBusy
	}
	if _, personExists := c.people[personID]; !personExists && len(c.people) >= c.cfg.MaxPeople {
		c.rejectLocked()
		return LeaseView{}, ErrPersonLimit
	}

	c.advanceLocked()
	c.sequence++
	lease := &leaseRecord{
		personID:    personID,
		hand:        hand,
		anchorID:    anchor.id,
		anchorEpoch: anchor.generation,
		sequence:    c.sequence,
		renewals:    0,
		revision:    c.revision,
		scanIndex:   len(c.reviewLog),
	}
	c.leases[key] = lease
	c.people[personID] = struct{}{}
	anchor.held++
	c.addOccupancyLocked(anchor.id, personID)
	c.reviewLog = append(c.reviewLog, reviewEvent{key: key, sequence: lease.sequence})
	c.stats.Grabs++
	c.syncStatsLocked()
	return leaseViewLocked(lease), nil
}

func (c *ClimbAnchorLedger) Transfer(personID, hand, anchorID string) (LeaseView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if personID == "" || anchorID == "" {
		c.rejectLocked()
		return LeaseView{}, ErrInvalidArgument
	}
	if !validHand(hand) {
		c.rejectLocked()
		return LeaseView{}, ErrInvalidArgument
	}
	key := handKey{Person: personID, Hand: hand}
	lease := c.leases[key]
	if lease == nil {
		c.rejectLocked()
		return LeaseView{}, ErrLeaseMissing
	}
	target := c.anchors[anchorID]
	if target == nil {
		c.rejectLocked()
		return LeaseView{}, ErrAnchorMissing
	}
	if target.retired {
		c.rejectLocked()
		return LeaseView{}, ErrAnchorRetired
	}
	current := c.anchors[lease.anchorID]
	if current == nil {
		c.rejectLocked()
		return LeaseView{}, ErrAnchorMissing
	}
	if current.retired {
		c.rejectLocked()
		return LeaseView{}, ErrAnchorRetired
	}
	if target.id == lease.anchorID {
		c.rejectLocked()
		return LeaseView{}, ErrInvalidArgument
	}

	c.advanceLocked()
	c.sequence++
	lease.sequence = c.sequence
	lease.revision = c.revision
	c.moveLeaseToAnchorLocked(lease, target)
	c.setReviewSequenceLocked(lease)
	c.stats.Transfers++
	c.syncStatsLocked()
	return leaseViewLocked(lease), nil
}

func (c *ClimbAnchorLedger) SwapHands(personID string) (SwapReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if personID == "" {
		c.rejectLocked()
		return SwapReport{}, ErrInvalidArgument
	}
	left := c.leases[handKey{Person: personID, Hand: HandLeft}]
	right := c.leases[handKey{Person: personID, Hand: HandRight}]
	if left == nil || right == nil {
		c.rejectLocked()
		return SwapReport{}, ErrLeaseMissing
	}
	leftAnchor := c.anchors[left.anchorID]
	rightAnchor := c.anchors[right.anchorID]
	if leftAnchor == nil || rightAnchor == nil {
		c.rejectLocked()
		return SwapReport{}, ErrAnchorMissing
	}
	if leftAnchor.retired || rightAnchor.retired {
		c.rejectLocked()
		return SwapReport{}, ErrAnchorRetired
	}
	if left.anchorEpoch != leftAnchor.generation || right.anchorEpoch != rightAnchor.generation {
		c.rejectLocked()
		return SwapReport{}, ErrLeaseStale
	}

	c.advanceLocked()
	c.sequence++
	left.sequence = c.sequence
	left.revision = c.revision
	c.sequence++
	right.sequence = c.sequence
	right.revision = c.revision

	left.anchorID = rightAnchor.id
	left.anchorEpoch = rightAnchor.generation
	right.anchorID = leftAnchor.id
	right.anchorEpoch = leftAnchor.generation

	c.setReviewSequenceLocked(left)
	c.setReviewSequenceLocked(right)
	c.stats.Swaps++
	c.syncStatsLocked()
	return SwapReport{
		PersonID:    personID,
		LeftAnchor:  left.anchorID,
		RightAnchor: right.anchorID,
		Generation:  c.generation,
		Revision:    c.revision,
	}, nil
}

func (c *ClimbAnchorLedger) Release(personID, hand string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if personID == "" || !validHand(hand) {
		c.rejectLocked()
		return ErrInvalidArgument
	}
	key := handKey{Person: personID, Hand: hand}
	lease := c.leases[key]
	if lease == nil {
		c.rejectLocked()
		return ErrLeaseMissing
	}

	c.removeLeaseLocked(lease)
	c.stats.Releases++
	c.advanceLocked()
	c.syncStatsLocked()
	return nil
}

func (c *ClimbAnchorLedger) Renew(personID, hand string) (LeaseView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if personID == "" || !validHand(hand) {
		c.rejectLocked()
		return LeaseView{}, ErrInvalidArgument
	}
	lease := c.leases[handKey{Person: personID, Hand: hand}]
	if lease == nil {
		c.rejectLocked()
		return LeaseView{}, ErrLeaseMissing
	}
	anchor := c.anchors[lease.anchorID]
	if anchor == nil {
		c.rejectLocked()
		return LeaseView{}, ErrAnchorMissing
	}
	if anchor.retired {
		c.rejectLocked()
		return LeaseView{}, ErrAnchorRetired
	}
	if lease.anchorEpoch != anchor.generation {
		c.rejectLocked()
		return LeaseView{}, ErrLeaseStale
	}

	lease.renewals++
	c.advanceLocked()
	lease.revision = c.revision
	c.stats.Renewals++
	c.syncStatsLocked()
	return leaseViewLocked(lease), nil
}

func (c *ClimbAnchorLedger) Hand(personID, hand string) (LeaseView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	lease, exists := c.leases[handKey{Person: personID, Hand: hand}]
	if !exists {
		return LeaseView{}, false
	}
	return leaseViewLocked(lease), true
}

func (c *ClimbAnchorLedger) Hands(personID string) []LeaseView {
	c.mu.Lock()
	defer c.mu.Unlock()

	views := make([]LeaseView, 0, 2)
	if lease := c.leases[handKey{Person: personID, Hand: HandLeft}]; lease != nil {
		views = append(views, leaseViewLocked(lease))
	}
	if lease := c.leases[handKey{Person: personID, Hand: HandRight}]; lease != nil {
		views = append(views, leaseViewLocked(lease))
	}
	return views
}

func (c *ClimbAnchorLedger) Leases() []LeaseView {
	c.mu.Lock()
	defer c.mu.Unlock()

	keys := c.sortedLeaseKeysLocked()
	views := make([]LeaseView, 0, len(keys))
	for _, key := range keys {
		if lease := c.leases[key]; lease != nil {
			views = append(views, leaseViewLocked(lease))
		}
	}
	return views
}

func (c *ClimbAnchorLedger) Occupied(anchorID string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	occupants := c.anchorPeople[anchorID]
	climbers := make([]string, 0, len(occupants))
	for personID := range occupants {
		climbers = append(climbers, personID)
	}
	sort.Strings(climbers)
	return climbers
}

func (c *ClimbAnchorLedger) Expire() (ExpireReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	budget := c.cfg.ExpireBudget
	if budget < 0 {
		budget = 0
	}
	report := ExpireReport{
		BudgetLeft: budget,
		Generation: c.generation,
		Revision:   c.revision,
	}
	if budget == 0 || c.reviewCursor >= len(c.reviewLog) {
		return report, nil
	}

	examined := 0
	expired := 0
	for examined < budget && c.reviewCursor < len(c.reviewLog) {
		event := c.reviewLog[c.reviewCursor]
		c.reviewCursor++
		examined++

		lease := c.leases[event.key]
		if lease == nil || lease.sequence != event.sequence {
			continue
		}
		anchor := c.anchors[lease.anchorID]
		if anchor == nil || !anchor.retired {
			continue
		}

		c.removeLeaseLocked(lease)
		c.stats.Expired++
		expired++
	}

	if expired > 0 {
		c.advanceLocked()
	}
	c.syncStatsLocked()
	report.Examined = examined
	report.Expired = expired
	report.BudgetLeft = budget - examined
	report.Generation = c.generation
	report.Revision = c.revision
	return report, nil
}

func (c *ClimbAnchorLedger) Validate() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.validateStateLocked()
}

func (c *ClimbAnchorLedger) validateStateLocked() error {
	if !validClimbConfig(c.cfg) || c.generation == 0 {
		return errLedgerInconsistent
	}
	if c.stats.Generation != c.generation || c.stats.Revision != c.revision {
		return errLedgerInconsistent
	}
	if c.stats.Walls != len(c.walls) || c.stats.Anchors != len(c.anchors) ||
		c.stats.Leases != len(c.leases) || c.stats.People != len(c.people) {
		return errLedgerInconsistent
	}

	retiredCount := 0
	for anchorID, anchor := range c.anchors {
		if anchor.id != anchorID || anchor.wallID == "" || anchor.level <= 0 || anchor.generation == 0 {
			return errLedgerInconsistent
		}
		if _, exists := c.walls[anchor.wallID]; !exists {
			return errLedgerInconsistent
		}
		if anchor.retired {
			retiredCount++
		}
		present := wallIndexContains(c.wallAnchors[anchor.wallID], anchorID)
		if anchor.retired && present {
			return errLedgerInconsistent
		}
		if !anchor.retired && !present {
			return errLedgerInconsistent
		}
	}
	if c.stats.Retired != retiredCount {
		return errLedgerInconsistent
	}

	for wallID, anchorEntries := range c.wallAnchors {
		if _, exists := c.walls[wallID]; !exists {
			return errLedgerInconsistent
		}
		if !sort.SliceIsSorted(anchorEntries, func(i, j int) bool {
			return anchorEntries[i].id < anchorEntries[j].id
		}) {
			return errLedgerInconsistent
		}
		seen := make(map[string]struct{}, len(anchorEntries))
		for _, anchor := range anchorEntries {
			if anchor == nil {
				return errLedgerInconsistent
			}
			anchorID := anchor.id
			if _, duplicate := seen[anchorID]; duplicate {
				return errLedgerInconsistent
			}
			seen[anchorID] = struct{}{}
			if anchor == nil || anchor.wallID != wallID || anchor.retired {
				return errLedgerInconsistent
			}
		}
	}
	for wallID := range c.walls {
		if _, exists := c.wallAnchors[wallID]; !exists {
			return errLedgerInconsistent
		}
	}

	persons := make(map[string]struct{})
	leaseCounts := make(map[string]int)
	for key, lease := range c.leases {
		if key.Person != lease.personID || key.Hand != lease.hand {
			return errLedgerInconsistent
		}
		if lease.personID == "" || !validHand(lease.hand) || lease.anchorID == "" || lease.sequence == 0 {
			return errLedgerInconsistent
		}
		anchor := c.anchors[lease.anchorID]
		if anchor == nil || anchor.id != lease.anchorID || lease.anchorEpoch != anchor.generation {
			return errLedgerInconsistent
		}
		persons[lease.personID] = struct{}{}
		leaseCounts[lease.anchorID]++
	}
	if len(c.people) != len(persons) {
		return errLedgerInconsistent
	}
	for personID := range persons {
		if _, exists := c.people[personID]; !exists {
			return errLedgerInconsistent
		}
	}
	for anchorID, count := range leaseCounts {
		if c.anchors[anchorID].held != count {
			return errLedgerInconsistent
		}
	}

	for anchorID, occupants := range c.anchorPeople {
		anchor := c.anchors[anchorID]
		if anchor == nil {
			return errLedgerInconsistent
		}
		total := 0
		for personID, count := range occupants {
			if count <= 0 {
				return errLedgerInconsistent
			}
			actual := 0
			for _, hand := range handOrder {
				lease := c.leases[handKey{Person: personID, Hand: hand}]
				if lease != nil && lease.anchorID == anchorID {
					actual++
				}
			}
			if actual != count {
				return errLedgerInconsistent
			}
			total += count
		}
		if total != anchor.held {
			return errLedgerInconsistent
		}
	}
	for anchorID := range leaseCounts {
		if _, exists := c.anchorPeople[anchorID]; !exists {
			return errLedgerInconsistent
		}
	}
	return nil
}

func (c *ClimbAnchorLedger) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.syncStatsLocked()
	document := snapshotDocument{
		Magic:      climbSnapshotMagic,
		Version:    climbSnapshotVersion,
		Config:     c.cfg,
		Generation: c.generation,
		Revision:   c.revision,
		Sequence:   c.sequence,
		Stats:      c.stats,
		Walls:      sortedStringKeys(c.walls),
		Anchors:    make([]AnchorView, 0, len(c.anchors)),
		Leases:     make([]LeaseView, 0, len(c.leases)),
	}
	for _, anchorID := range sortedStringKeysWithAnchors(c.anchors) {
		document.Anchors = append(document.Anchors, c.anchorViewLocked(c.anchors[anchorID]))
	}
	for _, key := range c.sortedLeaseKeysLocked() {
		document.Leases = append(document.Leases, leaseViewLocked(c.leases[key]))
	}
	return json.Marshal(document)
}

func sortedStringKeysWithAnchors(values map[string]*anchorRecord) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func decodeSnapshotDocument(data []byte) (*snapshotDocument, error) {
	document := &snapshotDocument{}
	if err := json.Unmarshal(data, document); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if document.Magic != climbSnapshotMagic || document.Version != climbSnapshotVersion {
		return nil, ErrBadSnapshot
	}
	if !validClimbConfig(document.Config) || document.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if document.Stats.Generation != document.Generation || document.Stats.Revision != document.Revision {
		return nil, ErrBadSnapshot
	}
	return document, nil
}

func buildSnapshotLedger(document *snapshotDocument) (*ClimbAnchorLedger, error) {
	restored := NewClimbAnchorLedger(document.Config)
	restored.generation = document.Generation
	restored.revision = document.Revision
	restored.sequence = document.Sequence
	restored.stats = document.Stats

	for _, wallID := range document.Walls {
		if wallID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.walls[wallID]; exists {
			return nil, ErrBadSnapshot
		}
		restored.walls[wallID] = struct{}{}
		restored.wallAnchors[wallID] = make([]*anchorRecord, 0)
	}

	for _, saved := range document.Anchors {
		if saved.ID == "" || saved.WallID == "" || saved.Level <= 0 || saved.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.anchors[saved.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.walls[saved.WallID]; !exists {
			return nil, ErrBadSnapshot
		}
		restored.anchors[saved.ID] = &anchorRecord{
			id:         saved.ID,
			wallID:     saved.WallID,
			level:      saved.Level,
			generation: saved.Generation,
			retired:    saved.Retired,
		}
	}

	for _, anchor := range restored.anchors {
		if !anchor.retired {
			restored.wallAnchors[anchor.wallID] = insertSortedAnchor(restored.wallAnchors[anchor.wallID], anchor)
		}
	}

	for _, saved := range document.Leases {
		key := handKey{Person: saved.PersonID, Hand: saved.Hand}
		if saved.PersonID == "" || !validHand(saved.Hand) || saved.AnchorID == "" || saved.Sequence == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.leases[key]; exists {
			return nil, ErrBadSnapshot
		}
		anchor := restored.anchors[saved.AnchorID]
		if anchor == nil || saved.AnchorEpoch != anchor.generation {
			return nil, ErrBadSnapshot
		}
		lease := &leaseRecord{
			personID:    saved.PersonID,
			hand:        saved.Hand,
			anchorID:    saved.AnchorID,
			anchorEpoch: saved.AnchorEpoch,
			sequence:    saved.Sequence,
			renewals:    saved.Renewals,
			revision:    saved.Revision,
			scanIndex:   len(restored.reviewLog),
		}
		restored.leases[key] = lease
		restored.people[saved.PersonID] = struct{}{}
		anchor.held++
		restored.addOccupancyLocked(anchor.id, saved.PersonID)
		restored.reviewLog = append(restored.reviewLog, reviewEvent{key: key, sequence: lease.sequence})
	}

	restored.syncStatsLocked()
	retiredCount := 0
	for _, anchor := range restored.anchors {
		if anchor.retired {
			retiredCount++
		}
	}
	if restored.stats.Retired != retiredCount {
		return nil, ErrBadSnapshot
	}
	if err := restored.validateStateLocked(); err != nil {
		return nil, ErrBadSnapshot
	}
	return restored, nil
}

func (c *ClimbAnchorLedger) Restore(data []byte) error {
	document, err := decodeSnapshotDocument(data)
	if err != nil {
		c.mu.Lock()
		c.stats.Rejected++
		c.mu.Unlock()
		return ErrBadSnapshot
	}
	restored, err := buildSnapshotLedger(document)
	if err != nil {
		c.mu.Lock()
		c.stats.Rejected++
		c.mu.Unlock()
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = restored.cfg
	c.generation = restored.generation
	c.revision = restored.revision
	c.sequence = restored.sequence
	c.reviewLog = restored.reviewLog
	c.reviewCursor = 0
	c.stats = restored.stats
	c.walls = restored.walls
	c.anchors = restored.anchors
	c.wallAnchors = restored.wallAnchors
	c.anchorCache = make(map[string]anchorViewCacheEntry)
	c.leases = restored.leases
	c.people = restored.people
	c.anchorPeople = restored.anchorPeople
	return nil
}
