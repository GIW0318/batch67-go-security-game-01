package task

import (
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
	id         string
	topics     map[string]*Subscription
	deliveries int64
}

// RetainedBroker arbitrates the retained message per topic, the topic table
// and the subscriber subscriptions of a message broker.
type RetainedBroker struct {
	cfg BrokerConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	retained   map[string]*RetainedMessage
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
		retained:   make(map[string]*RetainedMessage),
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
	return b.retainedBytesLocked()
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
		messages = append(messages, *b.retained[topic])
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
	return *message, true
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
	for _, message := range b.retained {
		total += len(message.Payload)
	}
	return total
}

// Configure replaces the bounds without touching retained messages,
// subscriptions or the retention generation. Every bound must be positive,
// MaxTopics must not be smaller than the number of retained topics and
// MaxSubscribers must not be smaller than the number of subscriber records. A
// successful configuration advances the revision only.
func (b *RetainedBroker) Configure(cfg BrokerConfig) error {
	return ErrNotImplemented
}

// Retain stores one payload as the newest retained message of one topic. The
// topic and the payload must not be empty, the payload must stay within
// MaxPayloadBytes and a new topic must stay within MaxTopics. An overwrite
// replaces the previous payload and advances the topic version.
func (b *RetainedBroker) Retain(topic, payload string) (RetainReceipt, error) {
	return RetainReceipt{}, ErrNotImplemented
}

// Subscribe binds one subscriber to one topic. Both identifiers must not be
// empty, a new subscriber must stay within MaxSubscribers and the same pair
// must not be bound twice.
func (b *RetainedBroker) Subscribe(subscriberID, topic string) (Subscription, error) {
	return Subscription{}, ErrNotImplemented
}

// Unsubscribe removes one subscriber/topic binding. The binding must exist.
func (b *RetainedBroker) Unsubscribe(subscriberID, topic string) error {
	return ErrNotImplemented
}

// Deliver reports, in ascending topic order, the newest retained message of
// every topic the subscriber holds. A subscribed topic without a retained
// message is counted as missing. Delivering does not change the revision.
func (b *RetainedBroker) Deliver(subscriberID string) (DeliveryReport, error) {
	return DeliveryReport{}, ErrNotImplemented
}

// Purge removes the retained message of one topic. The topic must not be
// empty. A topic without a retained message reports false.
func (b *RetainedBroker) Purge(topic string) (bool, error) {
	return false, ErrNotImplemented
}

// Advance moves the retention generation forward. The new generation must be
// strictly greater than the current one. Advancing does not change any
// retained message by itself.
func (b *RetainedBroker) Advance(generation uint64) error {
	return ErrNotImplemented
}

// Expire drops at most ExpireBudget retained messages whose age in retention
// generations has reached WindowGenerations, oldest first. It reports how many
// messages it examined, how many it dropped, how many remain and how much of
// the budget was left. A pass that drops nothing leaves the revision
// unchanged.
func (b *RetainedBroker) Expire() (ExpireReport, error) {
	return ExpireReport{}, ErrNotImplemented
}

// Audit reconciles the retained index with the topic table and counts the
// subscriber subscriptions.
func (b *RetainedBroker) Audit() (BrokerAudit, error) {
	return BrokerAudit{}, ErrNotImplemented
}

// Snapshot exports the broker as opaque bytes.
func (b *RetainedBroker) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole broker state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. A
// snapshot whose revision is older than the live revision is rejected, so a
// restored broker never moves backwards.
func (b *RetainedBroker) Restore(data []byte) error {
	return ErrNotImplemented
}
