package task

import (
	"container/heap"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the retained message broker.
var (
	ErrInvalidArgument     = errors.New("invalid argument")
	ErrTopicLimit          = errors.New("retained topic capacity reached")
	ErrSubscriberLimit     = errors.New("subscriber capacity reached")
	ErrSubscriptionExists  = errors.New("subscription already exists")
	ErrSubscriptionMissing = errors.New("subscription is not known")
	ErrSubscriberMissing   = errors.New("subscriber is not known")
	ErrPayloadTooLarge     = errors.New("payload exceeds the retained size ceiling")
	ErrGenerationOrder     = errors.New("retention generation must move forward")
	ErrStaleSnapshot       = errors.New("snapshot revision is older than the live broker")
	ErrBadSnapshot         = errors.New("malformed snapshot")
)

const (
	retainedSnapshotMagic   = "GSB-BATCH67-GO-INFRA-RETAINED-MESSAGE-WINDOW-V1"
	retainedSnapshotVersion = 1
	maxExpireBatch          = 32
)

type retainedEntry struct {
	message   RetainedMessage
	heapIndex int
}

type retainedHeap []*retainedEntry

func (h retainedHeap) Len() int { return len(h) }

func (h retainedHeap) Less(i, j int) bool {
	left := h[i].message
	right := h[j].message
	if left.Generation != right.Generation {
		return left.Generation < right.Generation
	}
	return left.Sequence < right.Sequence
}

func (h *retainedHeap) Swap(i, j int) {
	items := *h
	items[i], items[j] = items[j], items[i]
	items[i].heapIndex = i
	items[j].heapIndex = j
}

func (h *retainedHeap) Push(value any) {
	entry := value.(*retainedEntry)
	entry.heapIndex = len(*h)
	*h = append(*h, entry)
}

func (h *retainedHeap) Pop() any {
	items := *h
	last := len(items) - 1
	entry := items[last]
	items[last] = nil
	entry.heapIndex = -1
	*h = items[:last]
	return entry
}

type snapshotRetainedMessage struct {
	Topic      string `json:"topic"`
	Payload    string `json:"payload"`
	Version    uint64 `json:"version"`
	Sequence   uint64 `json:"sequence"`
	Generation uint64 `json:"generation"`
}

type snapshotSubscription struct {
	SubscriberID string `json:"subscriber_id"`
	Topic        string `json:"topic"`
	Sequence     uint64 `json:"sequence"`
	Generation   uint64 `json:"generation"`
}

type snapshotSubscriber struct {
	ID           string                 `json:"id"`
	Deliveries   int64                  `json:"deliveries"`
	NextSequence uint64                 `json:"next_sequence"`
	Topics       []snapshotSubscription `json:"topics"`
}

type snapshotDocument struct {
	Version     int                       `json:"version"`
	Config      BrokerConfig              `json:"config"`
	Generation  uint64                    `json:"generation"`
	Revision    uint64                    `json:"revision"`
	Sequence    uint64                    `json:"sequence"`
	Stats       BrokerStats               `json:"stats"`
	Retained    []snapshotRetainedMessage `json:"retained"`
	Subscribers []snapshotSubscriber      `json:"subscribers"`
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

// BrokerConfig bounds one retained message broker. MaxTopics counts topics
// holding a retained message; MaxSubscribers counts subscriber records;
// MaxPayloadBytes is the payload ceiling of one retained message;
// WindowGenerations is how many retention generations a retained message stays
// live; ExpireBudget is how many retained messages one expire pass may drop.
type BrokerConfig struct {
	MaxTopics         int
	MaxSubscribers    int
	MaxPayloadBytes   int
	WindowGenerations uint64
	ExpireBudget      int
}

// RetainedMessage is the newest retained message of one topic.
type RetainedMessage struct {
	Topic      string
	Payload    string
	Version    uint64
	Sequence   uint64
	Generation uint64
}

// RetainReceipt is the outcome of one accepted retain.
type RetainReceipt struct {
	Topic         string
	Version       uint64
	Replaced      bool
	ReplacedBytes int
	Generation    uint64
}

// Subscription is one subscriber/topic binding.
type Subscription struct {
	SubscriberID string
	Topic        string
	Sequence     uint64
	Generation   uint64
}

// SubscriberInfo is the visible state of one subscriber.
type SubscriberInfo struct {
	ID         string
	Topics     []string
	Deliveries int64
	Generation uint64
}

// DeliveredMessage is one retained message handed to a subscriber.
type DeliveredMessage struct {
	Topic      string
	Payload    string
	Version    uint64
	Generation uint64
}

// DeliveryReport is the outcome of one delivery pass for one subscriber.
type DeliveryReport struct {
	SubscriberID string
	Delivered    []DeliveredMessage
	Missing      int
	Generation   uint64
}

// ExpireReport is the outcome of one bounded expire pass.
type ExpireReport struct {
	Examined   int
	Expired    int
	Retained   int
	BudgetLeft int
	Generation uint64
}

// BrokerStats counts the activity of one broker.
type BrokerStats struct {
	Topics        int
	Retained      int
	Subscribers   int
	Retain        int64
	Delivered     int64
	Expired       int64
	Purged        int64
	Rejected      int64
	RetainedBytes int
	Generation    uint64
	Revision      uint64
}

// BrokerAudit reconciles the retained index with the topic table.
type BrokerAudit struct {
	Topics        int
	Indexed       int
	Subscribers   int
	Subscriptions int
	Consistent    bool
	Generation    uint64
	Revision      uint64
}

// brokerSubscriber is one subscriber record plus its subscription index.
type brokerSubscriber struct {
	id           string
	topics       map[string]*Subscription
	deliveries   int64
	nextSequence uint64
	topicOrder   []string
	orderDirty   bool
}

// RetainedBroker arbitrates the retained message per topic, the topic table
// and the subscriber subscriptions of a message broker.
type RetainedBroker struct {
	cfg BrokerConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	retained   map[string]*retainedEntry
	expiry     retainedHeap
	subs       map[string]*brokerSubscriber
	stats      BrokerStats
}

// NewRetainedBroker builds an empty broker at retention generation 1 and
// revision 0. No topic holds a retained message and no subscriber is
// registered.
func NewRetainedBroker(cfg BrokerConfig) *RetainedBroker {
	return &RetainedBroker{
		cfg:        cfg,
		generation: 1,
		retained:   make(map[string]*retainedEntry),
		expiry:     make(retainedHeap, 0),
		subs:       make(map[string]*brokerSubscriber),
		stats:      BrokerStats{Generation: 1},
	}
}

// Config returns the bounds the broker was built with.
func (b *RetainedBroker) Config() BrokerConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Generation reports the current retention generation.
func (b *RetainedBroker) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision reports the current state revision.
func (b *RetainedBroker) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// TopicCount reports how many topics hold a retained message.
func (b *RetainedBroker) TopicCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.retained)
}

// RetainedCount reports how many retained messages the broker holds.
func (b *RetainedBroker) RetainedCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.retained)
}

// SubscriberCount reports how many subscriber records the broker holds.
func (b *RetainedBroker) SubscriberCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

// RetainedBytes reports the total payload bytes held by retained messages.
func (b *RetainedBroker) RetainedBytes() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats.RetainedBytes
}

// Stats returns the counters of the broker.
func (b *RetainedBroker) Stats() BrokerStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// Topics reports every topic holding a retained message in ascending order.
func (b *RetainedBroker) Topics() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	topics := make([]string, 0, len(b.retained))
	for topic := range b.retained {
		topics = append(topics, topic)
	}
	sort.Strings(topics)
	return topics
}

// RetainedList reports every retained message in ascending topic order.
func (b *RetainedBroker) RetainedList() []RetainedMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	topics := make([]string, 0, len(b.retained))
	for topic := range b.retained {
		topics = append(topics, topic)
	}
	sort.Strings(topics)
	messages := make([]RetainedMessage, 0, len(topics))
	for _, topic := range topics {
		messages = append(messages, b.retained[topic].message)
	}
	return messages
}

// Retained reports the newest retained message of one topic.
func (b *RetainedBroker) Retained(topic string) (RetainedMessage, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	message, ok := b.retained[topic]
	if !ok {
		return RetainedMessage{}, false
	}
	return message.message, true
}

// Subscriber reports one subscriber record.
func (b *RetainedBroker) Subscriber(subscriberID string) (SubscriberInfo, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	subscriber, ok := b.subs[subscriberID]
	if !ok {
		return SubscriberInfo{}, false
	}
	topics := make([]string, 0, len(subscriber.topics))
	for topic := range subscriber.topics {
		topics = append(topics, topic)
	}
	sort.Strings(topics)
	return SubscriberInfo{
		ID:         subscriber.id,
		Topics:     topics,
		Deliveries: subscriber.deliveries,
		Generation: b.generation,
	}, true
}

// Subscribers reports every subscriber record in ascending identifier order.
func (b *RetainedBroker) Subscribers() []SubscriberInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.subs))
	for id := range b.subs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	infos := make([]SubscriberInfo, 0, len(ids))
	for _, id := range ids {
		subscriber := b.subs[id]
		topics := make([]string, 0, len(subscriber.topics))
		for topic := range subscriber.topics {
			topics = append(topics, topic)
		}
		sort.Strings(topics)
		infos = append(infos, SubscriberInfo{
			ID:         subscriber.id,
			Topics:     topics,
			Deliveries: subscriber.deliveries,
			Generation: b.generation,
		})
	}
	return infos
}

// Subscription reports one subscriber/topic binding.
func (b *RetainedBroker) Subscription(subscriberID, topic string) (Subscription, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	subscriber, ok := b.subs[subscriberID]
	if !ok {
		return Subscription{}, false
	}
	subscription, ok := subscriber.topics[topic]
	if !ok {
		return Subscription{}, false
	}
	return *subscription, true
}

// retainedBytesLocked sums the payload bytes of the retained messages. The
// caller holds b.mu.
func (b *RetainedBroker) retainedBytesLocked() int {
	total := 0
	for _, entry := range b.retained {
		total += len(entry.message.Payload)
	}
	return total
}

func validBrokerConfig(cfg BrokerConfig) bool {
	return cfg.MaxTopics > 0 &&
		cfg.MaxSubscribers > 0 &&
		cfg.MaxPayloadBytes > 0 &&
		cfg.WindowGenerations > 0 &&
		cfg.ExpireBudget > 0
}

func (b *RetainedBroker) rejectLocked(err error) error {
	b.stats.Rejected++
	return err
}

func (b *RetainedBroker) advanceRevisionLocked() {
	b.revision++
	b.stats.Revision = b.revision
}

func (b *RetainedBroker) syncCountsLocked() {
	b.stats.Topics = len(b.retained)
	b.stats.Retained = len(b.retained)
	b.stats.Subscribers = len(b.subs)
	b.stats.Generation = b.generation
	b.stats.Revision = b.revision
}

func expireBudgetLocked(cfg BrokerConfig) int {
	budget := cfg.ExpireBudget
	if budget < 0 {
		return 0
	}
	if budget > maxExpireBatch {
		return maxExpireBatch
	}
	return budget
}

// Configure replaces the bounds without touching retained messages,
// subscriptions or the retention generation. Every bound must be positive,
// MaxTopics must not be smaller than the number of retained topics and
// MaxSubscribers must not be smaller than the number of subscriber records. A
// successful configuration advances the revision only.
func (b *RetainedBroker) Configure(cfg BrokerConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !validBrokerConfig(cfg) ||
		cfg.MaxTopics < len(b.retained) ||
		cfg.MaxSubscribers < len(b.subs) {
		return b.rejectLocked(ErrInvalidArgument)
	}

	b.cfg = cfg
	b.advanceRevisionLocked()
	return nil
}

// Retain stores one payload as the newest retained message of one topic. The
// topic and the payload must not be empty, the payload must stay within
// MaxPayloadBytes and a new topic must stay within MaxTopics. An overwrite
// replaces the previous payload and advances the topic version.
func (b *RetainedBroker) Retain(topic, payload string) (RetainReceipt, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if topic == "" || payload == "" {
		return RetainReceipt{}, b.rejectLocked(ErrInvalidArgument)
	}
	if len(payload) > b.cfg.MaxPayloadBytes {
		return RetainReceipt{}, b.rejectLocked(ErrPayloadTooLarge)
	}

	existing, exists := b.retained[topic]
	if !exists && len(b.retained) >= b.cfg.MaxTopics {
		return RetainReceipt{}, b.rejectLocked(ErrTopicLimit)
	}

	b.sequence++
	sequence := b.sequence
	generation := b.generation

	if exists {
		previous := existing.message
		replacedBytes := len(previous.Payload)
		version := previous.Version + 1
		existing.message = RetainedMessage{
			Topic:      topic,
			Payload:    payload,
			Version:    version,
			Sequence:   sequence,
			Generation: generation,
		}
		b.stats.RetainedBytes += len(payload) - replacedBytes
		heap.Fix(&b.expiry, existing.heapIndex)
		b.advanceRevisionLocked()
		b.stats.Retain++
		b.syncCountsLocked()
		return RetainReceipt{
			Topic:         topic,
			Version:       version,
			Replaced:      true,
			ReplacedBytes: replacedBytes,
			Generation:    generation,
		}, nil
	}

	entry := &retainedEntry{
		message: RetainedMessage{
			Topic:      topic,
			Payload:    payload,
			Version:    1,
			Sequence:   sequence,
			Generation: generation,
		},
		heapIndex: -1,
	}
	b.retained[topic] = entry
	heap.Push(&b.expiry, entry)
	b.stats.RetainedBytes += len(payload)
	b.advanceRevisionLocked()
	b.stats.Retain++
	b.syncCountsLocked()
	return RetainReceipt{
		Topic:      topic,
		Version:    1,
		Replaced:   false,
		Generation: generation,
	}, nil
}

// Subscribe binds one subscriber to one topic. Both identifiers must not be
// empty, a new subscriber must stay within MaxSubscribers and the same pair
// must not be bound twice.
func (b *RetainedBroker) Subscribe(subscriberID, topic string) (Subscription, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if subscriberID == "" || topic == "" {
		return Subscription{}, b.rejectLocked(ErrInvalidArgument)
	}

	subscriber, exists := b.subs[subscriberID]
	if exists {
		if _, duplicated := subscriber.topics[topic]; duplicated {
			return Subscription{}, b.rejectLocked(ErrSubscriptionExists)
		}
	} else if len(b.subs) >= b.cfg.MaxSubscribers {
		return Subscription{}, b.rejectLocked(ErrSubscriberLimit)
	}

	b.advanceRevisionLocked()
	if !exists {
		subscriber = &brokerSubscriber{
			id:     subscriberID,
			topics: make(map[string]*Subscription),
		}
		b.subs[subscriberID] = subscriber
	}

	subscriber.nextSequence++
	subscription := &Subscription{
		SubscriberID: subscriberID,
		Topic:        topic,
		Sequence:     subscriber.nextSequence,
		Generation:   b.generation,
	}
	subscriber.topics[topic] = subscription
	subscriber.orderDirty = true
	b.syncCountsLocked()
	return *subscription, nil
}

// Unsubscribe removes one subscriber/topic binding. The binding must exist.
func (b *RetainedBroker) Unsubscribe(subscriberID, topic string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if subscriberID == "" || topic == "" {
		return b.rejectLocked(ErrInvalidArgument)
	}

	subscriber, exists := b.subs[subscriberID]
	if !exists {
		return b.rejectLocked(ErrSubscriberMissing)
	}
	if _, exists := subscriber.topics[topic]; !exists {
		return b.rejectLocked(ErrSubscriptionMissing)
	}

	delete(subscriber.topics, topic)
	if len(subscriber.topics) == 0 {
		delete(b.subs, subscriberID)
	} else {
		subscriber.orderDirty = true
	}
	b.advanceRevisionLocked()
	b.syncCountsLocked()
	return nil
}

// Deliver reports, in ascending topic order, the newest retained message of
// every topic the subscriber holds. A subscribed topic without a retained
// message is counted as missing. Delivering does not change the revision.
func (b *RetainedBroker) Deliver(subscriberID string) (DeliveryReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if subscriberID == "" {
		return DeliveryReport{}, b.rejectLocked(ErrInvalidArgument)
	}
	subscriber, exists := b.subs[subscriberID]
	if !exists {
		return DeliveryReport{
			SubscriberID: subscriberID,
			Delivered:    make([]DeliveredMessage, 0),
			Missing:      0,
			Generation:   b.generation,
		}, nil
	}

	if subscriber.orderDirty || subscriber.topicOrder == nil {
		topics := make([]string, 0, len(subscriber.topics))
		for topic := range subscriber.topics {
			topics = append(topics, topic)
		}
		sort.Strings(topics)
		subscriber.topicOrder = topics
		subscriber.orderDirty = false
	}
	topics := subscriber.topicOrder

	delivered := make([]DeliveredMessage, 0, len(topics))
	missing := 0
	for _, topic := range topics {
		entry, exists := b.retained[topic]
		if !exists {
			missing++
			continue
		}
		message := entry.message
		delivered = append(delivered, DeliveredMessage{
			Topic:      message.Topic,
			Payload:    message.Payload,
			Version:    message.Version,
			Generation: message.Generation,
		})
	}

	subscriber.deliveries++
	b.stats.Delivered += int64(len(delivered))
	return DeliveryReport{
		SubscriberID: subscriberID,
		Delivered:    delivered,
		Missing:      missing,
		Generation:   b.generation,
	}, nil
}

// Purge removes the retained message of one topic. The topic must not be
// empty. A topic without a retained message reports false.
func (b *RetainedBroker) Purge(topic string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if topic == "" {
		return false, b.rejectLocked(ErrInvalidArgument)
	}
	entry, exists := b.retained[topic]
	if !exists {
		return false, nil
	}

	heap.Remove(&b.expiry, entry.heapIndex)
	delete(b.retained, topic)
	b.stats.Purged++
	b.stats.RetainedBytes -= len(entry.message.Payload)
	b.advanceRevisionLocked()
	b.syncCountsLocked()
	return true, nil
}

// Advance moves the retention generation forward. The new generation must be
// strictly greater than the current one. Advancing does not change any
// retained message by itself.
func (b *RetainedBroker) Advance(generation uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if generation <= b.generation {
		return b.rejectLocked(ErrGenerationOrder)
	}

	b.generation = generation
	b.advanceRevisionLocked()
	b.syncCountsLocked()
	return nil
}

// Expire drops at most ExpireBudget retained messages whose age in retention
// generations has reached WindowGenerations, oldest first. It reports how many
// messages it examined, how many it dropped, how many remain and how much of
// the budget was left. A pass that drops nothing leaves the revision
// unchanged.
func (b *RetainedBroker) Expire() (ExpireReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	budget := expireBudgetLocked(b.cfg)
	report := ExpireReport{
		Examined:   0,
		Expired:    0,
		Retained:   len(b.retained),
		BudgetLeft: budget,
		Generation: b.generation,
	}

	expired := 0
	for expired < budget && len(b.expiry) > 0 {
		oldest := b.expiry[0]
		age := b.generation - oldest.message.Generation
		if b.generation < oldest.message.Generation || age < b.cfg.WindowGenerations {
			break
		}

		heap.Pop(&b.expiry)
		topic := oldest.message.Topic
		delete(b.retained, topic)
		b.stats.Expired++
		b.stats.RetainedBytes -= len(oldest.message.Payload)
		expired++
	}

	if expired > 0 {
		b.advanceRevisionLocked()
	}
	b.syncCountsLocked()

	report.Examined = expired
	report.Expired = expired
	report.Retained = len(b.retained)
	report.BudgetLeft = budget - expired
	report.Generation = b.generation
	return report, nil
}

// Audit reconciles the retained index with the topic table and counts the
// subscriber subscriptions.
func (b *RetainedBroker) Audit() (BrokerAudit, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	audit := BrokerAudit{
		Topics:      len(b.retained),
		Indexed:     len(b.retained),
		Subscribers: len(b.subs),
		Generation:  b.generation,
		Revision:    b.revision,
		Consistent:  true,
	}

	for index, entry := range b.expiry {
		if entry.heapIndex != index {
			audit.Consistent = false
		}
		stored, ok := b.retained[entry.message.Topic]
		if !ok || stored != entry {
			audit.Consistent = false
		}
		message := entry.message
		if message.Topic == "" || message.Payload == "" ||
			message.Version == 0 || message.Sequence == 0 || message.Generation == 0 {
			audit.Consistent = false
		}
	}
	if len(b.expiry) != len(b.retained) {
		audit.Consistent = false
	}

	for topic, entry := range b.retained {
		if entry.message.Topic != topic {
			audit.Consistent = false
		}
		if entry.heapIndex < 0 || entry.heapIndex >= len(b.expiry) ||
			b.expiry[entry.heapIndex] != entry {
			audit.Consistent = false
		}
	}

	subscriptionCount := 0
	for subscriberID, subscriber := range b.subs {
		if subscriber.id != subscriberID || len(subscriber.topics) == 0 {
			audit.Consistent = false
		}
		for topic, subscription := range subscriber.topics {
			subscriptionCount++
			if subscription == nil ||
				subscription.SubscriberID != subscriberID ||
				subscription.Topic != topic ||
				subscription.Sequence == 0 ||
				subscription.Generation == 0 {
				audit.Consistent = false
			}
		}
	}
	audit.Subscriptions = subscriptionCount

	if b.stats.Topics != audit.Topics ||
		b.stats.Retained != audit.Indexed ||
		b.stats.Subscribers != audit.Subscribers ||
		b.stats.RetainedBytes != b.retainedBytesLocked() ||
		b.stats.Generation != b.generation ||
		b.stats.Revision != b.revision {
		audit.Consistent = false
	}

	return audit, nil
}

// Snapshot exports the broker as opaque bytes.
func (b *RetainedBroker) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	document := snapshotDocument{
		Version:     retainedSnapshotVersion,
		Config:      b.cfg,
		Generation:  b.generation,
		Revision:    b.revision,
		Sequence:    b.sequence,
		Stats:       b.stats,
		Retained:    make([]snapshotRetainedMessage, 0, len(b.retained)),
		Subscribers: make([]snapshotSubscriber, 0, len(b.subs)),
	}

	topics := make([]string, 0, len(b.retained))
	for topic := range b.retained {
		topics = append(topics, topic)
	}
	sort.Strings(topics)
	for _, topic := range topics {
		message := b.retained[topic].message
		document.Retained = append(document.Retained, snapshotRetainedMessage{
			Topic:      message.Topic,
			Payload:    message.Payload,
			Version:    message.Version,
			Sequence:   message.Sequence,
			Generation: message.Generation,
		})
	}

	subscriberIDs := make([]string, 0, len(b.subs))
	for subscriberID := range b.subs {
		subscriberIDs = append(subscriberIDs, subscriberID)
	}
	sort.Strings(subscriberIDs)
	for _, subscriberID := range subscriberIDs {
		subscriber := b.subs[subscriberID]
		subscriberTopics := make([]string, 0, len(subscriber.topics))
		for topic := range subscriber.topics {
			subscriberTopics = append(subscriberTopics, topic)
		}
		sort.Strings(subscriberTopics)

		snapshotSubscriberRecord := snapshotSubscriber{
			ID:           subscriber.id,
			Deliveries:   subscriber.deliveries,
			NextSequence: subscriber.nextSequence,
			Topics:       make([]snapshotSubscription, 0, len(subscriberTopics)),
		}
		for _, topic := range subscriberTopics {
			subscription := subscriber.topics[topic]
			snapshotSubscriberRecord.Topics = append(snapshotSubscriberRecord.Topics, snapshotSubscription{
				SubscriberID: subscription.SubscriberID,
				Topic:        subscription.Topic,
				Sequence:     subscription.Sequence,
				Generation:   subscription.Generation,
			})
		}
		document.Subscribers = append(document.Subscribers, snapshotSubscriberRecord)
	}

	payload, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	checksum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Magic:    retainedSnapshotMagic,
		Version:  retainedSnapshotVersion,
		Checksum: hex.EncodeToString(checksum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the whole broker state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. A
// snapshot whose revision is older than the live revision is rejected, so a
// restored broker never moves backwards.
func (b *RetainedBroker) Restore(data []byte) error {
	document, err := decodeRetainedSnapshot(data)
	if err != nil {
		b.mu.Lock()
		b.stats.Rejected++
		b.mu.Unlock()
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if document.Revision < b.revision {
		b.stats.Rejected++
		return ErrStaleSnapshot
	}

	retained := make(map[string]*retainedEntry, len(document.Retained))
	expiry := make(retainedHeap, 0, len(document.Retained))
	for _, message := range document.Retained {
		messageCopy := RetainedMessage{
			Topic:      message.Topic,
			Payload:    message.Payload,
			Version:    message.Version,
			Sequence:   message.Sequence,
			Generation: message.Generation,
		}
		entry := &retainedEntry{
			message:   messageCopy,
			heapIndex: len(expiry),
		}
		retained[message.Topic] = entry
		expiry = append(expiry, entry)
	}
	heap.Init(&expiry)

	subscribers := make(map[string]*brokerSubscriber, len(document.Subscribers))
	for _, snapshotSubscriberRecord := range document.Subscribers {
		subscriber := &brokerSubscriber{
			id:           snapshotSubscriberRecord.ID,
			topics:       make(map[string]*Subscription, len(snapshotSubscriberRecord.Topics)),
			deliveries:   snapshotSubscriberRecord.Deliveries,
			nextSequence: snapshotSubscriberRecord.NextSequence,
		}
		for _, snapshotSubscriptionRecord := range snapshotSubscriberRecord.Topics {
			subscription := Subscription{
				SubscriberID: snapshotSubscriptionRecord.SubscriberID,
				Topic:        snapshotSubscriptionRecord.Topic,
				Sequence:     snapshotSubscriptionRecord.Sequence,
				Generation:   snapshotSubscriptionRecord.Generation,
			}
			subscriber.topics[snapshotSubscriptionRecord.Topic] = &subscription
		}
		subscribers[snapshotSubscriberRecord.ID] = subscriber
	}

	b.cfg = document.Config
	b.generation = document.Generation
	b.revision = document.Revision
	b.sequence = document.Sequence
	b.retained = retained
	b.expiry = expiry
	b.subs = subscribers
	b.stats = document.Stats
	b.syncCountsLocked()
	return nil
}

func decodeRetainedSnapshot(data []byte) (*snapshotDocument, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, ErrBadSnapshot
	}
	if envelope.Magic != retainedSnapshotMagic ||
		envelope.Version != retainedSnapshotVersion ||
		len(envelope.Payload) == 0 ||
		len(envelope.Checksum) != sha256.Size*2 {
		return nil, ErrBadSnapshot
	}

	checksum, err := hex.DecodeString(envelope.Checksum)
	if err != nil || len(checksum) != sha256.Size {
		return nil, ErrBadSnapshot
	}
	actualChecksum := sha256.Sum256(envelope.Payload)
	if subtle.ConstantTimeCompare(checksum, actualChecksum[:]) != 1 {
		return nil, ErrBadSnapshot
	}

	document := new(snapshotDocument)
	if err := json.Unmarshal(envelope.Payload, document); err != nil {
		return nil, ErrBadSnapshot
	}
	if err := validateRetainedSnapshot(document); err != nil {
		return nil, err
	}
	return document, nil
}

func validateRetainedSnapshot(document *snapshotDocument) error {
	if document == nil ||
		document.Version != retainedSnapshotVersion ||
		!validBrokerConfig(document.Config) ||
		document.Generation == 0 ||
		document.Stats.Generation != document.Generation ||
		document.Stats.Revision != document.Revision {
		return ErrBadSnapshot
	}
	if document.Stats.Topics != len(document.Retained) ||
		document.Stats.Retained != len(document.Retained) ||
		document.Stats.Subscribers != len(document.Subscribers) ||
		document.Stats.Retain < 0 ||
		document.Stats.Delivered < 0 ||
		document.Stats.Expired < 0 ||
		document.Stats.Purged < 0 ||
		document.Stats.Rejected < 0 {
		return ErrBadSnapshot
	}
	if len(document.Retained) > document.Config.MaxTopics ||
		len(document.Subscribers) > document.Config.MaxSubscribers {
		return ErrBadSnapshot
	}

	retainedTopics := make(map[string]struct{}, len(document.Retained))
	retainedSequences := make(map[uint64]struct{}, len(document.Retained))
	retainedBytes := 0
	maxRetainedSequence := uint64(0)
	for _, message := range document.Retained {
		if message.Topic == "" || message.Payload == "" ||
			message.Version == 0 || message.Sequence == 0 ||
			message.Generation == 0 || message.Generation > document.Generation ||
			len(message.Payload) > document.Config.MaxPayloadBytes {
			return ErrBadSnapshot
		}
		if _, exists := retainedTopics[message.Topic]; exists {
			return ErrBadSnapshot
		}
		if _, exists := retainedSequences[message.Sequence]; exists {
			return ErrBadSnapshot
		}
		retainedTopics[message.Topic] = struct{}{}
		retainedSequences[message.Sequence] = struct{}{}
		retainedBytes += len(message.Payload)
		if message.Sequence > maxRetainedSequence {
			maxRetainedSequence = message.Sequence
		}
	}
	if document.Stats.RetainedBytes != retainedBytes || document.Sequence < maxRetainedSequence {
		return ErrBadSnapshot
	}

	subscriberIDs := make(map[string]struct{}, len(document.Subscribers))
	for _, subscriber := range document.Subscribers {
		if subscriber.ID == "" || subscriber.Deliveries < 0 ||
			subscriber.NextSequence == 0 || len(subscriber.Topics) == 0 {
			return ErrBadSnapshot
		}
		if _, exists := subscriberIDs[subscriber.ID]; exists {
			return ErrBadSnapshot
		}
		subscriberIDs[subscriber.ID] = struct{}{}

		topics := make(map[string]struct{}, len(subscriber.Topics))
		maxSubscriptionSequence := uint64(0)
		for _, subscription := range subscriber.Topics {
			if subscription.SubscriberID != subscriber.ID ||
				subscription.Topic == "" || subscription.Sequence == 0 ||
				subscription.Generation == 0 || subscription.Generation > document.Generation {
				return ErrBadSnapshot
			}
			if _, exists := topics[subscription.Topic]; exists {
				return ErrBadSnapshot
			}
			topics[subscription.Topic] = struct{}{}
			if subscription.Sequence > maxSubscriptionSequence {
				maxSubscriptionSequence = subscription.Sequence
			}
		}
		if subscriber.NextSequence < maxSubscriptionSequence {
			return ErrBadSnapshot
		}
	}

	return nil
}
