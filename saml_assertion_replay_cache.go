package task

import (
	"container/list"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrAssertionExists   = errors.New("assertion already registered")
	ErrAssertionMissing  = errors.New("assertion not found")
	ErrAssertionLimit    = errors.New("assertion limit reached")
	ErrIssuerLimit       = errors.New("issuer assertion budget exhausted")
	ErrAssertionConsumed = errors.New("assertion already consumed")
	ErrAssertionExpired  = errors.New("assertion is expired")
	ErrAssertionRevoked  = errors.New("assertion is revoked")
	ErrReplayDetected    = errors.New("assertion is retained in the replay cache")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

const (
	AssertionPending  = "pending"
	AssertionConsumed = "consumed"
	AssertionExpired  = "expired"
	AssertionRevoked  = "revoked"
)

const (
	ReasonUsable   = "usable"
	ReasonConsumed = "consumed"
	ReasonExpired  = "expired"
	ReasonRevoked  = "revoked"
)

const snapshotVersion = 1

type sweepTable uint8

const (
	sweepAssertions sweepTable = iota
	sweepReplays
)

type sweepPosition struct {
	table sweepTable
	elem  *list.Element
}

type SAMLCacheConfig struct {
	MaxAssertions     int
	MaxPerIssuer      int
	AssertionLifetime uint64
	ReplayRetention   uint64
	SweepBudget       int
}

type AssertionSpec struct {
	AssertionID string
	IssuerID    string
	SubjectID   string
	AudienceID  string
}

type Assertion struct {
	AssertionID string
	IssuerID    string
	SubjectID   string
	AudienceID  string
	Status      string
	Sequence    uint64
	Generation  uint64
	ExpiresAt   uint64
}

type Consumption struct {
	ConsumptionID string
	AssertionID   string
	IssuerID      string
	SubjectID     string
	ConsumerID    string
	Sequence      uint64
	Generation    uint64
}

type ReplayRecord struct {
	AssertionID   string
	ConsumptionID string
	IssuerID      string
	SubjectID     string
	Generation    uint64
	ExpiresAt     uint64
}

type Verdict struct {
	AssertionID string
	Usable      bool
	Reason      string
	Generation  uint64
}

type SweepReport struct {
	Examined            int
	ReclaimedAssertions int
	ReclaimedReplays    int
	Retained            int
	BudgetLeft          int
	Generation          uint64
}

type CacheStats struct {
	Assertions          int
	Pending             int
	Consumed            int
	Expired             int
	Revoked             int
	Replays             int
	Issued              int64
	Exchanged           int64
	Expirations         int64
	Revocations         int64
	Swept               int64
	ReclaimedAssertions int64
	ReclaimedReplays    int64
	Rejected            int64
	Generation          uint64
}

type assertionRecord struct {
	assertion  Assertion
	terminalAt uint64
	elem       *list.Element
}

type replayEntry struct {
	replay ReplayRecord
	elem   *list.Element
}

type SAMLAssertionReplayCache struct {
	cfg            SAMLCacheConfig
	mu             sync.Mutex
	generation     uint64
	assertionSeq   uint64
	consumptionSeq uint64
	cursor         int

	assertions       map[string]*assertionRecord
	consumptions     map[string]*Consumption
	replays          map[string]*replayEntry
	assertionList    *list.List
	replayList       *list.List
	consumptionOrder []*Consumption

	issuerLimit map[string]int
	issuerUsage map[string]int

	sweep     sweepPosition
	lastSweep SweepReport
	stats     CacheStats
}

func NewSAMLAssertionReplayCache(cfg SAMLCacheConfig) *SAMLAssertionReplayCache {
	c := &SAMLAssertionReplayCache{
		cfg:              cfg,
		generation:       1,
		assertions:       make(map[string]*assertionRecord),
		consumptions:     make(map[string]*Consumption),
		replays:          make(map[string]*replayEntry),
		assertionList:    list.New(),
		replayList:       list.New(),
		consumptionOrder: make([]*Consumption, 0),
		issuerLimit:      make(map[string]int),
		issuerUsage:      make(map[string]int),
		stats:            CacheStats{Generation: 1},
	}
	c.sweep.table = sweepAssertions
	c.sweep.elem = c.assertionList.Front()
	return c
}

func (c *SAMLAssertionReplayCache) Config() SAMLCacheConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

func (c *SAMLAssertionReplayCache) Configure(cfg SAMLCacheConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !validSAMLCacheConfig(cfg) {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	c.cfg = cfg
	c.generation++
	c.stats.Generation = c.generation
	return nil
}

func (c *SAMLAssertionReplayCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

func (c *SAMLAssertionReplayCache) RotateGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.stats.Generation = c.generation
	return c.generation
}

func (c *SAMLAssertionReplayCache) RegisterAssertion(spec AssertionSpec) (Assertion, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if spec.AssertionID == "" || spec.IssuerID == "" || spec.SubjectID == "" || spec.AudienceID == "" {
		c.stats.Rejected++
		return Assertion{}, ErrInvalidArgument
	}

	id := spec.AssertionID
	if _, ok := c.replays[id]; ok {
		c.stats.Rejected++
		return Assertion{}, ErrReplayDetected
	}
	if _, ok := c.assertions[id]; ok {
		c.stats.Rejected++
		return Assertion{}, ErrAssertionExists
	}
	if c.stats.Pending >= c.cfg.MaxAssertions {
		c.stats.Rejected++
		return Assertion{}, ErrAssertionLimit
	}

	limit := c.cfg.MaxPerIssuer
	if override, ok := c.issuerLimit[spec.IssuerID]; ok {
		limit = override
	}
	if c.issuerUsage[spec.IssuerID] >= limit {
		c.stats.Rejected++
		return Assertion{}, ErrIssuerLimit
	}

	c.assertionSeq++
	expiresAt := c.generation + c.cfg.AssertionLifetime
	record := &assertionRecord{
		assertion: Assertion{
			AssertionID: id,
			IssuerID:    spec.IssuerID,
			SubjectID:   spec.SubjectID,
			AudienceID:  spec.AudienceID,
			Status:      AssertionPending,
			Sequence:    c.assertionSeq,
			Generation:  c.generation,
			ExpiresAt:   expiresAt,
		},
		terminalAt: expiresAt + c.cfg.ReplayRetention,
	}
	element := c.assertionList.PushBack(record)
	record.elem = element
	c.assertions[id] = record

	c.issuerUsage[spec.IssuerID]++
	c.stats.Assertions++
	c.stats.Pending++
	c.stats.Issued++
	return record.assertion, nil
}

func (c *SAMLAssertionReplayCache) Assertion(assertionID string) (Assertion, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.assertions[assertionID]
	if !ok {
		return Assertion{}, false
	}
	return record.assertion, true
}

func (c *SAMLAssertionReplayCache) Assertions() []Assertion {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]Assertion, 0, c.assertionList.Len())
	for element := c.assertionList.Front(); element != nil; element = element.Next() {
		record := element.Value.(*assertionRecord)
		result = append(result, record.assertion)
	}
	return result
}

func (c *SAMLAssertionReplayCache) AssertionCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.assertions)
}

func (c *SAMLAssertionReplayCache) Exchange(assertionID, consumerID string) (Consumption, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if assertionID == "" || consumerID == "" {
		c.stats.Rejected++
		return Consumption{}, ErrInvalidArgument
	}

	record, ok := c.assertions[assertionID]
	if !ok {
		c.stats.Rejected++
		return Consumption{}, ErrAssertionMissing
	}

	c.expireDueAssertionLocked(record)
	switch record.assertion.Status {
	case AssertionConsumed:
		c.stats.Rejected++
		return Consumption{}, ErrAssertionConsumed
	case AssertionExpired:
		return Consumption{}, ErrAssertionExpired
	case AssertionRevoked:
		return Consumption{}, ErrAssertionRevoked
	}

	c.consumptionSeq++
	consumptionID := fmt.Sprintf("consumption-%d", c.consumptionSeq)
	consumption := &Consumption{
		ConsumptionID: consumptionID,
		AssertionID:   record.assertion.AssertionID,
		IssuerID:      record.assertion.IssuerID,
		SubjectID:     record.assertion.SubjectID,
		ConsumerID:    consumerID,
		Sequence:      c.consumptionSeq,
		Generation:    c.generation,
	}
	c.consumptions[consumptionID] = consumption
	c.consumptionOrder = append(c.consumptionOrder, consumption)

	record.assertion.Status = AssertionConsumed
	c.releaseIssuerLocked(record.assertion.IssuerID)
	c.stats.Pending--
	c.stats.Consumed++

	replay := &replayEntry{
		replay: ReplayRecord{
			AssertionID:   record.assertion.AssertionID,
			ConsumptionID: consumptionID,
			IssuerID:      record.assertion.IssuerID,
			SubjectID:     record.assertion.SubjectID,
			Generation:    c.generation,
			ExpiresAt:     c.generation + c.cfg.ReplayRetention,
		},
	}
	replayElement := c.replayList.PushBack(replay)
	replay.elem = replayElement
	c.replays[record.assertion.AssertionID] = replay

	c.stats.Replays++
	c.stats.Exchanged++
	return *consumption, nil
}

func (c *SAMLAssertionReplayCache) Consumption(consumptionID string) (Consumption, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	consumption, ok := c.consumptions[consumptionID]
	if !ok {
		return Consumption{}, false
	}
	return *consumption, true
}

func (c *SAMLAssertionReplayCache) Consumptions() []Consumption {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]Consumption, 0, len(c.consumptionOrder))
	for _, consumption := range c.consumptionOrder {
		result = append(result, *consumption)
	}
	return result
}

func (c *SAMLAssertionReplayCache) Replay(assertionID string) (ReplayRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.replays[assertionID]
	if !ok {
		return ReplayRecord{}, false
	}
	return entry.replay, true
}

func (c *SAMLAssertionReplayCache) IsReplayed(assertionID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.replays[assertionID]
	return ok
}

func (c *SAMLAssertionReplayCache) ReplayCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.replays)
}

func (c *SAMLAssertionReplayCache) Verify(assertionID string) (Verdict, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.assertions[assertionID]
	if !ok {
		return Verdict{}, ErrAssertionMissing
	}

	status := record.assertion.Status
	if status == AssertionPending && c.generation >= record.assertion.ExpiresAt {
		status = AssertionExpired
	}
	return Verdict{
		AssertionID: assertionID,
		Usable:      status == AssertionPending,
		Reason:      verificationReason(status),
		Generation:  c.generation,
	}, nil
}

func (c *SAMLAssertionReplayCache) ExpireAssertion(assertionID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.assertions[assertionID]
	if !ok {
		c.stats.Rejected++
		return ErrAssertionMissing
	}

	assertion := &record.assertion
	if assertion.Status == AssertionPending {
		assertion.Status = AssertionExpired
		c.releaseIssuerLocked(assertion.IssuerID)
		c.stats.Pending--
		c.stats.Expired++
		c.stats.Expirations++
		return nil
	}

	c.stats.Rejected++
	return terminalStatusError(assertion.Status)
}

func (c *SAMLAssertionReplayCache) RevokeAssertion(assertionID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.assertions[assertionID]
	if !ok {
		c.stats.Rejected++
		return ErrAssertionMissing
	}

	assertion := &record.assertion
	if assertion.Status == AssertionPending {
		assertion.Status = AssertionRevoked
		c.releaseIssuerLocked(assertion.IssuerID)
		c.stats.Pending--
		c.stats.Revoked++
		c.stats.Revocations++
		return nil
	}

	c.stats.Rejected++
	return terminalStatusError(assertion.Status)
}

func (c *SAMLAssertionReplayCache) IssuerUsage(issuerID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.issuerUsage[issuerID]
}

func (c *SAMLAssertionReplayCache) SetIssuerLimit(issuerID string, limit int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if issuerID == "" || limit <= 0 {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	c.issuerLimit[issuerID] = limit
	return nil
}

func (c *SAMLAssertionReplayCache) Sweep() (SweepReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	report := SweepReport{Generation: c.generation}
	budget := c.cfg.SweepBudget
	if budget < 0 {
		budget = 0
	}

	if c.sweep.elem == nil {
		c.sweep.table = sweepAssertions
		c.sweep.elem = c.assertionList.Front()
		if c.sweep.elem == nil {
			c.sweep.table = sweepReplays
			c.sweep.elem = c.replayList.Front()
		}
	}
	if c.sweep.elem == nil {
		report.BudgetLeft = budget
		report.Retained = len(c.assertions)
		c.stats.Swept++
		c.lastSweep = report
		return report, nil
	}

	for examined := 0; examined < budget; examined++ {
		element := c.sweep.elem
		if element == nil {
			break
		}

		table := c.sweep.table
		next := element.Next()
		report.Examined++

		switch table {
		case sweepAssertions:
			record := element.Value.(*assertionRecord)
			if c.reclaimAssertionLocked(record, &report) {
				c.assertionList.Remove(element)
				delete(c.assertions, record.assertion.AssertionID)
			}
		case sweepReplays:
			entry := element.Value.(*replayEntry)
			if c.reclaimReplayLocked(entry, &report) {
				c.replayList.Remove(element)
				delete(c.replays, entry.replay.AssertionID)
			}
		}

		if next != nil {
			c.sweep.elem = next
			continue
		}

		if table == sweepAssertions {
			c.sweep.table = sweepReplays
			c.sweep.elem = c.replayList.Front()
			if c.sweep.elem == nil {
				c.sweep.table = sweepAssertions
				c.sweep.elem = c.assertionList.Front()
				break
			}
		} else {
			c.sweep.table = sweepAssertions
			c.sweep.elem = c.assertionList.Front()
			break
		}
	}

	report.BudgetLeft = budget - report.Examined
	report.Retained = len(c.assertions)
	c.stats.Swept++
	c.lastSweep = report
	return report, nil
}

func (c *SAMLAssertionReplayCache) LastSweep() SweepReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastSweep
}

func (c *SAMLAssertionReplayCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

func (c *SAMLAssertionReplayCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snapshot := samlSnapshot{
		Version:        snapshotVersion,
		Config:         c.cfg,
		Generation:     c.generation,
		AssertionSeq:   c.assertionSeq,
		ConsumptionSeq: c.consumptionSeq,
		Cursor:         c.cursor,
		LastSweep:      c.lastSweep,
		SweepTable:     int(c.sweep.table),
		IssuerLimit:    make(map[string]int, len(c.issuerLimit)),
		IssuerUsage:    make(map[string]int, len(c.issuerUsage)),
		Stats:          c.stats,
	}

	for issuer, limit := range c.issuerLimit {
		snapshot.IssuerLimit[issuer] = limit
	}
	for issuer, usage := range c.issuerUsage {
		snapshot.IssuerUsage[issuer] = usage
	}

	snapshot.Assertions = make([]Assertion, 0, c.assertionList.Len())
	snapshot.AssertionMarkers = make([]uint64, 0, c.assertionList.Len())
	for element := c.assertionList.Front(); element != nil; element = element.Next() {
		record := element.Value.(*assertionRecord)
		snapshot.Assertions = append(snapshot.Assertions, record.assertion)
		snapshot.AssertionMarkers = append(snapshot.AssertionMarkers, record.terminalAt)
		if c.sweep.elem == element {
			snapshot.SweepCursorID = record.assertion.AssertionID
		}
	}

	snapshot.Consumptions = make([]Consumption, 0, len(c.consumptionOrder))
	for _, consumption := range c.consumptionOrder {
		snapshot.Consumptions = append(snapshot.Consumptions, *consumption)
	}

	snapshot.Replays = make([]ReplayRecord, 0, c.replayList.Len())
	for element := c.replayList.Front(); element != nil; element = element.Next() {
		entry := element.Value.(*replayEntry)
		snapshot.Replays = append(snapshot.Replays, entry.replay)
		if c.sweep.elem == element {
			snapshot.SweepCursorID = entry.replay.AssertionID
		}
	}

	return marshalSAMLSnapshot(snapshot)
}

func (c *SAMLAssertionReplayCache) Restore(data []byte) error {
	snapshot, err := parseSAMLSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildRestoredCache(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = restored.cfg
	c.generation = restored.generation
	c.assertionSeq = restored.assertionSeq
	c.consumptionSeq = restored.consumptionSeq
	c.cursor = restored.cursor
	c.assertions = restored.assertions
	c.consumptions = restored.consumptions
	c.replays = restored.replays
	c.assertionList = restored.assertionList
	c.replayList = restored.replayList
	c.consumptionOrder = restored.consumptionOrder
	c.issuerLimit = restored.issuerLimit
	c.issuerUsage = restored.issuerUsage
	c.sweep = restored.sweep
	c.lastSweep = restored.lastSweep
	c.stats = restored.stats
	return nil
}

func (c *SAMLAssertionReplayCache) expireDueAssertionLocked(record *assertionRecord) {
	assertion := &record.assertion
	if assertion.Status != AssertionPending || c.generation < assertion.ExpiresAt {
		return
	}
	assertion.Status = AssertionExpired
	c.releaseIssuerLocked(assertion.IssuerID)
	c.stats.Pending--
	c.stats.Expired++
	c.stats.Expirations++
}

func (c *SAMLAssertionReplayCache) releaseIssuerLocked(issuerID string) {
	if c.issuerUsage[issuerID] > 0 {
		c.issuerUsage[issuerID]--
	}
	if c.issuerUsage[issuerID] == 0 {
		delete(c.issuerUsage, issuerID)
	}
}

func (c *SAMLAssertionReplayCache) reclaimAssertionLocked(record *assertionRecord, report *SweepReport) bool {
	assertion := &record.assertion
	if assertion.Status == AssertionPending && c.generation >= assertion.ExpiresAt {
		assertion.Status = AssertionExpired
		c.releaseIssuerLocked(assertion.IssuerID)
		c.stats.Pending--
		c.stats.Expired++
		c.stats.Expirations++
	}
	if c.generation < record.terminalAt {
		return false
	}

	c.stats.Assertions--
	switch assertion.Status {
	case AssertionConsumed:
		c.stats.Consumed--
	case AssertionExpired:
		c.stats.Expired--
	case AssertionRevoked:
		c.stats.Revoked--
	}
	c.stats.ReclaimedAssertions++
	report.ReclaimedAssertions++
	return true
}

func (c *SAMLAssertionReplayCache) reclaimReplayLocked(entry *replayEntry, report *SweepReport) bool {
	if c.generation < entry.replay.ExpiresAt {
		return false
	}
	c.stats.Replays--
	c.stats.ReclaimedReplays++
	report.ReclaimedReplays++
	return true
}

func verificationReason(status string) string {
	switch status {
	case AssertionConsumed:
		return ReasonConsumed
	case AssertionExpired:
		return ReasonExpired
	case AssertionRevoked:
		return ReasonRevoked
	default:
		return ReasonUsable
	}
}

func terminalStatusError(status string) error {
	switch status {
	case AssertionConsumed:
		return ErrAssertionConsumed
	case AssertionExpired:
		return ErrAssertionExpired
	case AssertionRevoked:
		return ErrAssertionRevoked
	default:
		return ErrInvalidArgument
	}
}

type samlSnapshot struct {
	Version          int
	Config           SAMLCacheConfig
	Generation       uint64
	AssertionSeq     uint64
	ConsumptionSeq   uint64
	Cursor           int
	LastSweep        SweepReport
	SweepTable       int
	SweepCursorID    string
	Assertions       []Assertion
	AssertionMarkers []uint64
	Consumptions     []Consumption
	Replays          []ReplayRecord
	IssuerLimit      map[string]int
	IssuerUsage      map[string]int
	Stats            CacheStats
}

func parseSAMLSnapshot(data []byte) (*samlSnapshot, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}

	var snapshot samlSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || !validSAMLCacheConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if len(snapshot.AssertionMarkers) != 0 && len(snapshot.AssertionMarkers) != len(snapshot.Assertions) {
		return nil, ErrBadSnapshot
	}
	if snapshot.SweepTable < 0 || snapshot.SweepTable > 1 {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Assertions < 0 || snapshot.Stats.Pending < 0 || snapshot.Stats.Consumed < 0 ||
		snapshot.Stats.Expired < 0 || snapshot.Stats.Revoked < 0 || snapshot.Stats.Replays < 0 ||
		snapshot.Stats.Issued < 0 || snapshot.Stats.Exchanged < 0 || snapshot.Stats.Expirations < 0 ||
		snapshot.Stats.Revocations < 0 || snapshot.Stats.Swept < 0 || snapshot.Stats.ReclaimedAssertions < 0 ||
		snapshot.Stats.ReclaimedReplays < 0 || snapshot.Stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}

	assertionByID := make(map[string]Assertion, len(snapshot.Assertions))
	for index := range snapshot.Assertions {
		assertion := &snapshot.Assertions[index]
		if assertion.AssertionID == "" || assertion.IssuerID == "" || assertion.SubjectID == "" || assertion.AudienceID == "" {
			return nil, ErrBadSnapshot
		}
		if assertion.Sequence == 0 || assertion.Sequence > snapshot.AssertionSeq ||
			assertion.Generation == 0 || assertion.Generation > snapshot.Generation ||
			assertion.ExpiresAt <= assertion.Generation || !validAssertionStatus(assertion.Status) {
			return nil, ErrBadSnapshot
		}
		if _, exists := assertionByID[assertion.AssertionID]; exists {
			return nil, ErrBadSnapshot
		}
		assertionByID[assertion.AssertionID] = *assertion
		if len(snapshot.AssertionMarkers) == len(snapshot.Assertions) &&
			snapshot.AssertionMarkers[index] < assertion.ExpiresAt {
			return nil, ErrBadSnapshot
		}
	}

	consumptionIDs := make(map[string]struct{}, len(snapshot.Consumptions))
	consumptionByID := make(map[string]*Consumption, len(snapshot.Consumptions))
	for index := range snapshot.Consumptions {
		consumption := &snapshot.Consumptions[index]
		if consumption.ConsumptionID == "" || consumption.AssertionID == "" || consumption.IssuerID == "" ||
			consumption.SubjectID == "" || consumption.ConsumerID == "" {
			return nil, ErrBadSnapshot
		}
		if consumption.Sequence == 0 || consumption.Sequence > snapshot.ConsumptionSeq ||
			consumption.Generation == 0 || consumption.Generation > snapshot.Generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := consumptionIDs[consumption.ConsumptionID]; exists {
			return nil, ErrBadSnapshot
		}
		if assertion, exists := assertionByID[consumption.AssertionID]; exists && assertion.Status != AssertionConsumed {
			return nil, ErrBadSnapshot
		}
		consumptionIDs[consumption.ConsumptionID] = struct{}{}
		consumptionByID[consumption.ConsumptionID] = consumption
	}

	replayIDs := make(map[string]struct{}, len(snapshot.Replays))
	for index := range snapshot.Replays {
		replay := &snapshot.Replays[index]
		if replay.AssertionID == "" || replay.ConsumptionID == "" || replay.IssuerID == "" || replay.SubjectID == "" {
			return nil, ErrBadSnapshot
		}
		if replay.Generation == 0 || replay.Generation > snapshot.Generation || replay.ExpiresAt <= replay.Generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := replayIDs[replay.AssertionID]; exists {
			return nil, ErrBadSnapshot
		}
		assertion, assertionExists := assertionByID[replay.AssertionID]
		if assertionExists && assertion.Status != AssertionConsumed {
			return nil, ErrBadSnapshot
		}
		consumption, ok := consumptionByID[replay.ConsumptionID]
		if !ok || consumption.AssertionID != replay.AssertionID {
			return nil, ErrBadSnapshot
		}
		replayIDs[replay.AssertionID] = struct{}{}
	}

	for issuer, limit := range snapshot.IssuerLimit {
		if issuer == "" || limit <= 0 {
			return nil, ErrBadSnapshot
		}
	}
	for issuer, usage := range snapshot.IssuerUsage {
		if issuer == "" || usage < 0 {
			return nil, ErrBadSnapshot
		}
	}

	return &snapshot, nil
}

func buildRestoredCache(snapshot *samlSnapshot) (*SAMLAssertionReplayCache, error) {
	restored := NewSAMLAssertionReplayCache(snapshot.Config)
	restored.generation = snapshot.Generation
	restored.assertionSeq = snapshot.AssertionSeq
	restored.consumptionSeq = snapshot.ConsumptionSeq
	restored.cursor = snapshot.Cursor

	for index := range snapshot.Assertions {
		assertion := snapshot.Assertions[index]
		terminalAt := assertion.ExpiresAt + snapshot.Config.ReplayRetention
		if len(snapshot.AssertionMarkers) == len(snapshot.Assertions) {
			terminalAt = snapshot.AssertionMarkers[index]
		}
		record := &assertionRecord{assertion: assertion, terminalAt: terminalAt}
		element := restored.assertionList.PushBack(record)
		record.elem = element
		restored.assertions[assertion.AssertionID] = record
	}

	for index := range snapshot.Consumptions {
		consumption := snapshot.Consumptions[index]
		pointer := &consumption
		restored.consumptions[consumption.ConsumptionID] = pointer
		restored.consumptionOrder = append(restored.consumptionOrder, pointer)
	}

	for index := range snapshot.Replays {
		replay := snapshot.Replays[index]
		entry := &replayEntry{replay: replay}
		element := restored.replayList.PushBack(entry)
		entry.elem = element
		restored.replays[replay.AssertionID] = entry
	}

	if snapshot.IssuerLimit != nil {
		restored.issuerLimit = snapshot.IssuerLimit
	}
	restored.issuerUsage = make(map[string]int)
	var pending, consumed, expired, revoked int
	for _, assertion := range snapshot.Assertions {
		switch assertion.Status {
		case AssertionPending:
			pending++
			restored.issuerUsage[assertion.IssuerID]++
		case AssertionConsumed:
			consumed++
		case AssertionExpired:
			expired++
		case AssertionRevoked:
			revoked++
		}
	}

	stats := snapshot.Stats
	stats.Generation = snapshot.Generation
	stats.Assertions = len(snapshot.Assertions)
	stats.Pending = pending
	stats.Consumed = consumed
	stats.Expired = expired
	stats.Revoked = revoked
	stats.Replays = len(snapshot.Replays)
	stats.Issued = int64(snapshot.AssertionSeq)
	stats.Exchanged = int64(snapshot.ConsumptionSeq)
	restored.stats = stats
	restored.lastSweep = snapshot.LastSweep

	restored.sweep.table = sweepTable(snapshot.SweepTable)
	if snapshot.SweepCursorID != "" {
		var element *list.Element
		if restored.sweep.table == sweepAssertions {
			if record := restored.assertions[snapshot.SweepCursorID]; record != nil {
				element = record.elem
			}
		} else {
			if entry := restored.replays[snapshot.SweepCursorID]; entry != nil {
				element = entry.elem
			}
		}
		if element == nil {
			return nil, ErrBadSnapshot
		}
		restored.sweep.elem = element
	}
	if restored.sweep.elem == nil {
		restored.sweep.table = sweepAssertions
		restored.sweep.elem = restored.assertionList.Front()
		if restored.sweep.elem == nil {
			restored.sweep.table = sweepReplays
			restored.sweep.elem = restored.replayList.Front()
		}
	}

	return restored, nil
}

func validAssertionStatus(status string) bool {
	switch status {
	case AssertionPending, AssertionConsumed, AssertionExpired, AssertionRevoked:
		return true
	default:
		return false
	}
}

func validSAMLCacheConfig(cfg SAMLCacheConfig) bool {
	return cfg.MaxAssertions > 0 &&
		cfg.MaxPerIssuer > 0 &&
		cfg.AssertionLifetime > 0 &&
		cfg.ReplayRetention > 0 &&
		cfg.SweepBudget > 0
}

func marshalSAMLSnapshot(snap samlSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
