package task

import (
	"encoding/binary"
	"errors"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the configuration hub.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrSubscriberMissing  = errors.New("subscription is not active")
	ErrSubscriberLimit    = errors.New("subscriber capacity reached")
	ErrStaleSubscription  = errors.New("subscription generation is no longer current")
	ErrRevisionOrder      = errors.New("revision does not move the hub forward")
	ErrRevisionAhead      = errors.New("revision is ahead of the hub")
	ErrRevisionLimit      = errors.New("revision retention limit reached")
	ErrAckStale           = errors.New("acknowledgement does not move the pin forward")
	ErrGenerationRollback = errors.New("snapshot generation moves backwards")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// HubConfig bounds one configuration hub. MaxSubscribers is the number of
// active subscriptions; MaxRevisions is the number of revision records
// retained; InitialRevision is the revision the hub starts at; SnapshotBudget
// is the number of revision records one capture pass may drop.
type HubConfig struct {
	MaxSubscribers  int
	MaxRevisions    int
	InitialRevision uint64
	SnapshotBudget  int
}

// Subscription identifies one active subscription and the revision it is
// pinned at. Generation distinguishes successive subscriptions of the same
// subscriber.
type Subscription struct {
	ID         string
	Generation uint64
	Revision   uint64
	Sequence   uint64
}

// RevisionRecord is one published configuration revision.
type RevisionRecord struct {
	Revision uint64
	Value    string
}

// PublishReport is the outcome of one accepted publication.
type PublishReport struct {
	Revision    uint64
	Previous    uint64
	Delivered   int
	Subscribers int
	Generation  uint64
}

// AckReport is the outcome of one accepted acknowledgement.
type AckReport struct {
	SubscriberID string
	Revision     uint64
	Previous     uint64
	Generation   uint64
}

// CaptureReport is the outcome of one bounded capture pass over retained
// revision records. Examined counts the droppable records inspected, Dropped
// the records removed, Records the records still retained after the pass and
// BudgetLeft the records the pass was allowed to inspect but did not.
type CaptureReport struct {
	Head       uint64
	Examined   int
	Dropped    int
	BudgetLeft int
	Records    int
	Generation uint64
}

// HubStats counts the activity of one configuration hub.
type HubStats struct {
	Subscribers int
	Revisions   int
	Head        uint64
	Published   int64
	Delivered   int64
	Revoked     int64
	Acked       int64
	Dropped     int64
	Rejected    int64
	Generation  uint64
}

// AuditReport reconciles the subscription table, the revision records and the
// revision watermark.
type AuditReport struct {
	Subscribers int
	Revisions   int
	Pending     int
	Head        uint64
	Consistent  bool
	Generation  uint64
}

// hubSubscriber is one subscription record plus its delivery counter.
type hubSubscriber struct {
	sub       Subscription
	delivered int
	active    bool
}

// ConfigHub arbitrates subscriptions, the revision log and the revision
// watermark.
type ConfigHub struct {
	cfg HubConfig

	mu            sync.Mutex
	generation    uint64
	head          uint64
	sequence      uint64
	subGeneration uint64
	recoveryFloor uint64
	records       []RevisionRecord
	recordHead    int
	recordCount   int
	activeCount   int
	subscribers   map[string]*hubSubscriber
	stats         HubStats
}

// NewConfigHub builds an empty hub at the configured initial revision. No
// subscriber is active and no revision record is retained.
func NewConfigHub(cfg HubConfig) *ConfigHub {
	recordCapacity := 0
	if cfg.MaxRevisions > 0 {
		recordCapacity = cfg.MaxRevisions
	}
	return &ConfigHub{
		cfg:         cfg,
		generation:  1,
		head:        cfg.InitialRevision,
		records:     make([]RevisionRecord, recordCapacity),
		subscribers: make(map[string]*hubSubscriber),
		stats: HubStats{
			Head:       cfg.InitialRevision,
			Generation: 1,
		},
	}
}

// Config returns the bounds the hub was built with.
func (h *ConfigHub) Config() HubConfig {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}

// Head reports the latest published revision.
func (h *ConfigHub) Head() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.head
}

// Generation reports the current hub generation.
func (h *ConfigHub) Generation() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.generation
}

// SubscriberCount reports how many subscriptions are active.
func (h *ConfigHub) SubscriberCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.activeCount
}

// RevokedCount reports how many subscriptions were revoked and are still
// remembered for delivery accounting.
func (h *ConfigHub) RevokedCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	revoked := 0
	for _, subscriber := range h.subscribers {
		if !subscriber.active {
			revoked++
		}
	}
	return revoked
}

// RevisionCount reports how many revision records are retained.
func (h *ConfigHub) RevisionCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.recordCount
}

// Stats returns the counters of the hub.
func (h *ConfigHub) Stats() HubStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stats
}

// Audit reconciles the subscription table, the retained revision records and
// the revision watermark.
func (h *ConfigHub) Audit() (AuditReport, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	activeSubscribers := 0
	pendingRevisions := 0
	for _, subscriber := range h.subscribers {
		if !subscriber.active {
			continue
		}
		activeSubscribers++
		pin := subscriber.sub.Revision
		pendingFloor := pin
		if h.recoveryFloor > pendingFloor {
			pendingFloor = h.recoveryFloor
		}
		index := sort.Search(h.recordCount, func(i int) bool {
			return h.recordAtLocked(i).Revision > pendingFloor
		})
		pendingRevisions += h.recordCount - index
	}

	consistent := h.generation != 0 &&
		h.generation == h.stats.Generation &&
		h.head == h.stats.Head &&
		h.recordCount == h.stats.Revisions &&
		activeSubscribers == h.stats.Subscribers &&
		h.sequence == h.subGeneration &&
		h.head >= h.cfg.InitialRevision &&
		int64(h.recordCount)+h.stats.Dropped == h.stats.Published

	if consistent {
		previousRevision := uint64(0)
		for index := 0; index < h.recordCount; index++ {
			record := h.recordAtLocked(index)
			if record.Revision > h.head || (index > 0 && record.Revision <= previousRevision) {
				consistent = false
				break
			}
			previousRevision = record.Revision
		}
		if consistent && h.recordCount > 0 && h.recordAtLocked(h.recordCount-1).Revision != h.head {
			consistent = false
		}
	}

	return AuditReport{
		Subscribers: activeSubscribers,
		Revisions:   h.recordCount,
		Pending:     pendingRevisions,
		Head:        h.head,
		Consistent:  consistent,
		Generation:  h.generation,
	}, nil
}

// Configure replaces the bounds without touching subscriptions, records or the
// revision watermark. Every bound must be positive, the subscriber ceiling
// must not be smaller than the active subscription count and the revision
// ceiling must not be smaller than the retained record count. A successful
// configuration advances the generation.
func (h *ConfigHub) Configure(cfg HubConfig) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if cfg.MaxSubscribers <= 0 || cfg.MaxRevisions <= 0 || cfg.InitialRevision == 0 || cfg.SnapshotBudget <= 0 {
		h.stats.Rejected++
		return ErrInvalidArgument
	}
	if cfg.MaxSubscribers < h.activeSubscriberCountLocked() || cfg.MaxRevisions < h.recordCount {
		h.stats.Rejected++
		return ErrInvalidArgument
	}

	h.cfg = cfg
	if len(h.records) < cfg.MaxRevisions {
		ring := make([]RevisionRecord, cfg.MaxRevisions)
		for index := 0; index < h.recordCount; index++ {
			ring[index] = h.recordAtLocked(index)
		}
		h.records = ring
		h.recordHead = 0
	}
	h.generation++
	h.stats.Generation = h.generation
	return nil
}

// Subscribe activates or renews one subscription pinned at fromRevision. The
// identifier must not be empty, fromRevision must not be ahead of the head,
// the active subscriber ceiling must hold one more subscription and an
// existing active subscription may only move its pin forward. Every accepted
// subscribe advances the subscription generation and the hub generation; a
// renewed subscription starts a new delivery count.
func (h *ConfigHub) Subscribe(subscriberID string, fromRevision uint64) (Subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if subscriberID == "" || h.cfg.MaxSubscribers <= 0 || h.cfg.MaxRevisions <= 0 || h.cfg.SnapshotBudget <= 0 {
		h.stats.Rejected++
		return Subscription{}, ErrInvalidArgument
	}
	if fromRevision > h.head {
		h.stats.Rejected++
		return Subscription{}, ErrRevisionAhead
	}

	current, exists := h.subscribers[subscriberID]
	if exists && current.active {
		if fromRevision <= current.sub.Revision {
			h.stats.Rejected++
			return Subscription{}, ErrRevisionOrder
		}
	} else if h.activeCount >= h.cfg.MaxSubscribers {
		h.stats.Rejected++
		return Subscription{}, ErrSubscriberLimit
	}

	h.sequence++
	h.subGeneration++
	subscription := Subscription{
		ID:         subscriberID,
		Generation: h.subGeneration,
		Revision:   fromRevision,
		Sequence:   h.sequence,
	}
	h.subscribers[subscriberID] = &hubSubscriber{
		sub:       subscription,
		delivered: 0,
		active:    true,
	}
	if !(exists && current.active) {
		h.activeCount++
	}

	h.generation++
	h.stats.Subscribers = h.activeCount
	h.stats.Generation = h.generation
	return subscription, nil
}

// Unsubscribe revokes one subscription. The identifier must be active and the
// supplied subscription generation must still be current; a handle issued
// before a renewal or before a restore is rejected. A revoked subscription
// receives no further revisions.
func (h *ConfigHub) Unsubscribe(sub Subscription) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if sub.ID == "" {
		h.stats.Rejected++
		return ErrInvalidArgument
	}
	subscriber, ok := h.subscribers[sub.ID]
	if !ok || !subscriber.active {
		h.stats.Rejected++
		return ErrSubscriberMissing
	}
	if sub.Generation != subscriber.sub.Generation {
		h.stats.Rejected++
		return ErrStaleSubscription
	}

	subscriber.active = false
	h.activeCount--
	h.stats.Revoked++
	h.stats.Subscribers = h.activeCount
	h.generation++
	h.stats.Generation = h.generation
	return nil
}

// Subscription reports the active subscription of one subscriber.
func (h *ConfigHub) Subscription(subscriberID string) (Subscription, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	subscriber, ok := h.subscribers[subscriberID]
	if !ok || !subscriber.active {
		return Subscription{}, false
	}
	return subscriber.sub, true
}

// Subscriptions reports every active subscription in ascending identifier
// order.
func (h *ConfigHub) Subscriptions() []Subscription {
	h.mu.Lock()
	defer h.mu.Unlock()
	subscriptions := make([]Subscription, 0, h.activeSubscriberCountLocked())
	for _, subscriber := range h.subscribers {
		if subscriber.active {
			subscriptions = append(subscriptions, subscriber.sub)
		}
	}
	sort.Slice(subscriptions, func(i, j int) bool {
		return subscriptions[i].ID < subscriptions[j].ID
	})
	return subscriptions
}

// Publish appends one revision and hands it to every active subscription
// pinned below it. The revision must be strictly greater than the head and the
// value must not be empty; the record ceiling must hold one more record. An
// accepted publication advances the hub generation.
func (h *ConfigHub) Publish(revision uint64, value string) (PublishReport, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if value == "" || h.cfg.MaxRevisions <= 0 {
		h.stats.Rejected++
		return PublishReport{}, ErrInvalidArgument
	}
	if revision <= h.head {
		h.stats.Rejected++
		return PublishReport{}, ErrRevisionOrder
	}
	if h.recordCount >= h.cfg.MaxRevisions {
		h.stats.Rejected++
		return PublishReport{}, ErrRevisionLimit
	}

	previousHead := h.head
	h.appendRecordLocked(RevisionRecord{Revision: revision, Value: value})
	h.head = revision

	delivered := 0
	for _, subscriber := range h.subscribers {
		if !subscriber.active {
			continue
		}
		if subscriber.sub.Revision < revision {
			subscriber.delivered++
			h.stats.Delivered++
			delivered++
		}
	}

	h.stats.Published++
	h.stats.Head = revision
	h.stats.Revisions = h.recordCount
	h.stats.Subscribers = h.activeCount
	h.generation++
	h.stats.Generation = h.generation

	return PublishReport{
		Revision:    revision,
		Previous:    previousHead,
		Delivered:   delivered,
		Subscribers: h.activeCount,
		Generation:  h.generation,
	}, nil
}

// Pending reports the retained revisions above the pin of one active
// subscription in ascending revision order.
func (h *ConfigHub) Pending(subscriberID string) ([]RevisionRecord, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	subscriber, ok := h.subscribers[subscriberID]
	if !ok || !subscriber.active {
		h.stats.Rejected++
		return nil, ErrSubscriberMissing
	}

	pin := subscriber.sub.Revision
	pendingFloor := pin
	if h.recoveryFloor > pendingFloor {
		pendingFloor = h.recoveryFloor
	}
	index := sort.Search(h.recordCount, func(i int) bool {
		return h.recordAtLocked(i).Revision > pendingFloor
	})
	pending := make([]RevisionRecord, 0, h.recordCount-index)
	for i := index; i < h.recordCount; i++ {
		pending = append(pending, h.recordAtLocked(i))
	}
	return pending, nil
}

// Delivered reports how many revisions were handed to one subscriber since its
// current subscription started. Revoked subscribers keep their last count.
func (h *ConfigHub) Delivered(subscriberID string) (int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	subscriber, ok := h.subscribers[subscriberID]
	if !ok {
		return 0, false
	}
	return subscriber.delivered, true
}

// Ack moves the pin of one active subscription forward. The revision must not
// be behind the current pin and must not be ahead of the head. An accepted
// acknowledgement advances the hub generation.
func (h *ConfigHub) Ack(subscriberID string, revision uint64) (AckReport, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	subscriber, ok := h.subscribers[subscriberID]
	if !ok || !subscriber.active {
		h.stats.Rejected++
		return AckReport{}, ErrSubscriberMissing
	}
	if revision > h.head {
		h.stats.Rejected++
		return AckReport{}, ErrRevisionAhead
	}
	if revision <= subscriber.sub.Revision {
		h.stats.Rejected++
		return AckReport{}, ErrAckStale
	}

	previous := subscriber.sub.Revision
	subscriber.sub.Revision = revision
	h.stats.Acked++
	h.generation++
	h.stats.Generation = h.generation
	return AckReport{
		SubscriberID: subscriberID,
		Revision:     revision,
		Previous:     previous,
		Generation:   h.generation,
	}, nil
}

// Revision reports one retained revision record.
func (h *ConfigHub) Revision(revision uint64) (RevisionRecord, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	index := sort.Search(h.recordCount, func(i int) bool {
		return h.recordAtLocked(i).Revision >= revision
	})
	if index >= h.recordCount {
		return RevisionRecord{}, false
	}
	record := h.recordAtLocked(index)
	if record.Revision != revision {
		return RevisionRecord{}, false
	}
	return record, true
}

// Revisions reports every retained revision record in ascending revision
// order.
func (h *ConfigHub) Revisions() []RevisionRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	revisions := make([]RevisionRecord, h.recordCount)
	for index := 0; index < h.recordCount; index++ {
		revisions[index] = h.recordAtLocked(index)
	}
	return revisions
}

// Capture drops at most SnapshotBudget revision records that are at or below
// the lowest active pin, oldest first. Subscriptions and the head are
// preserved. A pass that drops nothing leaves the generation unchanged.
func (h *ConfigHub) Capture() (CaptureReport, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	budget := h.cfg.SnapshotBudget
	if budget <= 0 {
		h.stats.Rejected++
		return CaptureReport{}, ErrInvalidArgument
	}

	lowestPin := uint64(0)
	haveActivePin := false
	for _, subscriber := range h.subscribers {
		if !subscriber.active {
			continue
		}
		if !haveActivePin || subscriber.sub.Revision < lowestPin {
			lowestPin = subscriber.sub.Revision
			haveActivePin = true
		}
	}

	dropped := 0
	for dropped < budget && h.recordCount > 0 {
		index := h.recordHead
		record := h.records[index]
		if haveActivePin && record.Revision > lowestPin {
			break
		}
		h.records[index] = RevisionRecord{}
		h.recordHead = (index + 1) % len(h.records)
		h.recordCount--
		dropped++
	}

	if dropped > 0 {
		h.stats.Dropped += int64(dropped)
		h.stats.Revisions = h.recordCount
		h.generation++
		h.stats.Generation = h.generation
	}

	return CaptureReport{
		Head:       h.head,
		Examined:   dropped,
		Dropped:    dropped,
		BudgetLeft: budget - dropped,
		Records:    h.recordCount,
		Generation: h.generation,
	}, nil
}
func (h *ConfigHub) activeSubscriberCountLocked() int {
	active := 0
	for _, subscriber := range h.subscribers {
		if subscriber.active {
			active++
		}
	}
	return active
}

func (h *ConfigHub) recordAtLocked(index int) RevisionRecord {
	return h.records[(h.recordHead+index)%len(h.records)]
}

func (h *ConfigHub) appendRecordLocked(record RevisionRecord) {
	if h.recordCount >= len(h.records) {
		capacity := h.cfg.MaxRevisions
		if capacity < h.recordCount+1 {
			capacity = h.recordCount + 1
		}
		if capacity < len(h.records)*2 {
			capacity = len(h.records) * 2
		}
		ring := make([]RevisionRecord, capacity)
		for index := 0; index < h.recordCount; index++ {
			ring[index] = h.recordAtLocked(index)
		}
		h.records = ring
		h.recordHead = 0
	}

	index := (h.recordHead + h.recordCount) % len(h.records)
	h.records[index] = record
	h.recordCount++
}

const (
	snapshotMagic   = "CWRHUB01"
	snapshotVersion = uint16(1)
)

type snapshotEncoder struct {
	data []byte
}

func (e *snapshotEncoder) raw(value []byte) {
	e.data = append(e.data, value...)
}

func (e *snapshotEncoder) u16(value uint16) {
	var buffer [2]byte
	binary.LittleEndian.PutUint16(buffer[:], value)
	e.raw(buffer[:])
}

func (e *snapshotEncoder) u64(value uint64) {
	var buffer [8]byte
	binary.LittleEndian.PutUint64(buffer[:], value)
	e.raw(buffer[:])
}

func (e *snapshotEncoder) boolean(value bool) {
	if value {
		e.data = append(e.data, 1)
	} else {
		e.data = append(e.data, 0)
	}
}

func (e *snapshotEncoder) text(value string) {
	e.u64(uint64(len(value)))
	e.raw([]byte(value))
}

type snapshotDecoder struct {
	data []byte
	pos  int
}

func (d *snapshotDecoder) u16() (uint16, error) {
	if d.pos+2 > len(d.data) {
		return 0, ErrBadSnapshot
	}
	value := binary.LittleEndian.Uint16(d.data[d.pos:])
	d.pos += 2
	return value, nil
}

func (d *snapshotDecoder) u64() (uint64, error) {
	if d.pos+8 > len(d.data) {
		return 0, ErrBadSnapshot
	}
	value := binary.LittleEndian.Uint64(d.data[d.pos:])
	d.pos += 8
	return value, nil
}

func (d *snapshotDecoder) boolean() (bool, error) {
	if d.pos >= len(d.data) {
		return false, ErrBadSnapshot
	}
	value := d.data[d.pos]
	d.pos++
	if value > 1 {
		return false, ErrBadSnapshot
	}
	return value == 1, nil
}

func (d *snapshotDecoder) text() (string, error) {
	length, err := d.u64()
	if err != nil {
		return "", err
	}
	remaining := uint64(len(d.data) - d.pos)
	if length > remaining {
		return "", ErrBadSnapshot
	}
	value := string(d.data[d.pos : d.pos+int(length)])
	d.pos += int(length)
	return value, nil
}

type snapshotSubscriber struct {
	subscription Subscription
	delivered    int64
	active       bool
}

type snapshotState struct {
	cfg           HubConfig
	generation    uint64
	head          uint64
	sequence      uint64
	subGeneration uint64
	stats         HubStats
	records       []RevisionRecord
	subscribers   []snapshotSubscriber
}

func encodeHubSnapshotLocked(h *ConfigHub) ([]byte, error) {
	encoder := snapshotEncoder{
		data: make([]byte, 0, 512+h.recordCount*32+len(h.subscribers)*80),
	}

	encoder.raw([]byte(snapshotMagic))
	encoder.u16(snapshotVersion)
	encoder.u64(uint64(h.cfg.MaxSubscribers))
	encoder.u64(uint64(h.cfg.MaxRevisions))
	encoder.u64(h.cfg.InitialRevision)
	encoder.u64(uint64(h.cfg.SnapshotBudget))

	encoder.u64(h.generation)
	encoder.u64(h.head)
	encoder.u64(h.sequence)
	encoder.u64(h.subGeneration)

	stats := h.stats
	encoder.u64(uint64(stats.Subscribers))
	encoder.u64(uint64(stats.Revisions))
	encoder.u64(stats.Head)
	encoder.u64(uint64(stats.Published))
	encoder.u64(uint64(stats.Delivered))
	encoder.u64(uint64(stats.Revoked))
	encoder.u64(uint64(stats.Acked))
	encoder.u64(uint64(stats.Dropped))
	encoder.u64(uint64(stats.Rejected))
	encoder.u64(stats.Generation)

	encoder.u64(uint64(h.recordCount))
	for index := 0; index < h.recordCount; index++ {
		record := h.recordAtLocked(index)
		encoder.u64(record.Revision)
		encoder.text(record.Value)
	}

	encoder.u64(uint64(len(h.subscribers)))
	for _, subscriber := range h.subscribers {
		encoder.text(subscriber.sub.ID)
		encoder.u64(subscriber.sub.Generation)
		encoder.u64(subscriber.sub.Revision)
		encoder.u64(subscriber.sub.Sequence)
		encoder.u64(uint64(subscriber.delivered))
		encoder.boolean(subscriber.active)
	}

	return encoder.data, nil
}

func decodeHubSnapshot(data []byte) (*snapshotState, error) {
	decoder := snapshotDecoder{data: data}
	if len(data) < len(snapshotMagic)+2 {
		return nil, ErrBadSnapshot
	}

	magic := make([]byte, len(snapshotMagic))
	copy(magic, data[:len(snapshotMagic)])
	decoder.pos = len(snapshotMagic)
	if string(magic) != snapshotMagic {
		return nil, ErrBadSnapshot
	}

	version, err := decoder.u16()
	if err != nil || version != snapshotVersion {
		return nil, ErrBadSnapshot
	}

	maxSubscribers, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	maxRevisions, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	initialRevision, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	snapshotBudget, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}

	generation, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	head, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	sequence, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	subGeneration, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}

	statsSubscribers, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	statsRevisions, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	statsHead, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	published, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	deliveredTotal, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	revokedTotal, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	ackedTotal, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	droppedTotal, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	rejectedTotal, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	statsGeneration, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}

	recordCount, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if recordCount > uint64(len(decoder.data)-decoder.pos)/16 {
		return nil, ErrBadSnapshot
	}
	records := make([]RevisionRecord, 0, int(recordCount))
	for index := uint64(0); index < recordCount; index++ {
		revision, err := decoder.u64()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		value, err := decoder.text()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		records = append(records, RevisionRecord{Revision: revision, Value: value})
	}

	subscriberCount, err := decoder.u64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if subscriberCount > uint64(len(decoder.data)-decoder.pos)/41 {
		return nil, ErrBadSnapshot
	}
	subscribers := make([]snapshotSubscriber, 0, int(subscriberCount))
	for index := uint64(0); index < subscriberCount; index++ {
		subscriberID, err := decoder.text()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		subscriberGeneration, err := decoder.u64()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		pin, err := decoder.u64()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		sequenceValue, err := decoder.u64()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		delivered, err := decoder.u64()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		active, err := decoder.boolean()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		subscribers = append(subscribers, snapshotSubscriber{
			subscription: Subscription{
				ID:         subscriberID,
				Generation: subscriberGeneration,
				Revision:   pin,
				Sequence:   sequenceValue,
			},
			delivered: int64(delivered),
			active:    active,
		})
	}

	if decoder.pos != len(decoder.data) {
		return nil, ErrBadSnapshot
	}

	state := &snapshotState{
		cfg: HubConfig{
			MaxSubscribers:  int(maxSubscribers),
			MaxRevisions:    int(maxRevisions),
			InitialRevision: initialRevision,
			SnapshotBudget:  int(snapshotBudget),
		},
		generation:    generation,
		head:          head,
		sequence:      sequence,
		subGeneration: subGeneration,
		stats: HubStats{
			Subscribers: int(statsSubscribers),
			Revisions:   int(statsRevisions),
			Head:        statsHead,
			Published:   int64(published),
			Delivered:   int64(deliveredTotal),
			Revoked:     int64(revokedTotal),
			Acked:       int64(ackedTotal),
			Dropped:     int64(droppedTotal),
			Rejected:    int64(rejectedTotal),
			Generation:  statsGeneration,
		},
		records:     records,
		subscribers: subscribers,
	}
	if err := validateSnapshotState(state); err != nil {
		return nil, err
	}
	return state, nil
}

func validateSnapshotState(state *snapshotState) error {
	cfg := state.cfg
	if cfg.MaxSubscribers <= 0 || cfg.MaxRevisions <= 0 || cfg.InitialRevision == 0 || cfg.SnapshotBudget <= 0 {
		return ErrBadSnapshot
	}
	if state.generation == 0 || state.stats.Generation != state.generation {
		return ErrBadSnapshot
	}
	if state.stats.Head != state.head || state.stats.Revisions != len(state.records) {
		return ErrBadSnapshot
	}
	if state.head < cfg.InitialRevision || len(state.records) > cfg.MaxRevisions {
		return ErrBadSnapshot
	}
	if state.stats.Published < 0 || state.stats.Delivered < 0 || state.stats.Revoked < 0 ||
		state.stats.Acked < 0 || state.stats.Dropped < 0 || state.stats.Rejected < 0 {
		return ErrBadSnapshot
	}
	if int64(len(state.records))+state.stats.Dropped != state.stats.Published {
		return ErrBadSnapshot
	}

	var previousRevision uint64
	for index, record := range state.records {
		if record.Value == "" || record.Revision <= cfg.InitialRevision {
			return ErrBadSnapshot
		}
		if index > 0 && record.Revision <= previousRevision {
			return ErrBadSnapshot
		}
		previousRevision = record.Revision
	}
	if len(state.records) > 0 && previousRevision != state.head {
		return ErrBadSnapshot
	}

	seenIDs := make(map[string]struct{}, len(state.subscribers))
	activeSubscribers := 0
	inactiveSubscribers := 0
	var maxSubscriptionGeneration uint64
	var maxSequence uint64
	for _, item := range state.subscribers {
		subscription := item.subscription
		if subscription.ID == "" || subscription.Generation == 0 || subscription.Sequence == 0 {
			return ErrBadSnapshot
		}
		if _, exists := seenIDs[subscription.ID]; exists {
			return ErrBadSnapshot
		}
		seenIDs[subscription.ID] = struct{}{}
		if subscription.Revision > state.head || item.delivered < 0 {
			return ErrBadSnapshot
		}
		if item.active {
			activeSubscribers++
		} else {
			inactiveSubscribers++
		}
		if subscription.Generation > maxSubscriptionGeneration {
			maxSubscriptionGeneration = subscription.Generation
		}
		if subscription.Sequence > maxSequence {
			maxSequence = subscription.Sequence
		}
	}

	if state.stats.Subscribers != activeSubscribers || state.stats.Revoked < int64(inactiveSubscribers) {
		return ErrBadSnapshot
	}
	if state.subGeneration < maxSubscriptionGeneration || state.sequence < maxSequence {
		return ErrBadSnapshot
	}
	if state.sequence != state.subGeneration {
		return ErrBadSnapshot
	}
	return nil
}

func restoreHubSnapshotLocked(h *ConfigHub, data []byte) error {
	snapshot, err := decodeHubSnapshot(data)
	if err != nil {
		h.stats.Rejected++
		return err
	}
	if snapshot.generation < h.generation {
		h.stats.Rejected++
		return ErrGenerationRollback
	}
	if snapshot.head < h.head {
		h.stats.Rejected++
		return ErrGenerationRollback
	}

	h.cfg = snapshot.cfg
	h.generation = snapshot.generation
	h.head = snapshot.head
	h.sequence = snapshot.sequence
	h.subGeneration = snapshot.subGeneration
	h.recoveryFloor = snapshot.head
	h.records = snapshot.records
	h.recordHead = 0
	h.recordCount = len(snapshot.records)
	h.activeCount = snapshot.stats.Subscribers
	h.subscribers = make(map[string]*hubSubscriber, len(snapshot.subscribers))
	for index := range snapshot.subscribers {
		item := snapshot.subscribers[index]
		h.subscribers[item.subscription.ID] = &hubSubscriber{
			sub:       item.subscription,
			delivered: int(item.delivered),
			active:    item.active,
		}
	}
	h.stats = snapshot.stats
	return nil
}

func (h *ConfigHub) Snapshot() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return encodeHubSnapshotLocked(h)
}

func (h *ConfigHub) Restore(data []byte) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return restoreHubSnapshotLocked(h, data)
}
