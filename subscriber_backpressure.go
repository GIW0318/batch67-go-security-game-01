package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the subscriber registry.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrSubscriberExists   = errors.New("subscriber already exists")
	ErrSubscriberMissing  = errors.New("subscriber is not known")
	ErrSubscriberLimit    = errors.New("subscriber capacity reached")
	ErrBacklogFull        = errors.New("subscriber backlog is full")
	ErrSubscriberDegraded = errors.New("subscriber is degraded")
	ErrAlreadyDegraded    = errors.New("subscriber is already degraded")
	ErrDeliverOpen        = errors.New("subscriber already has a prepared delivery")
	ErrDeliverMissing     = errors.New("delivery token is not known")
	ErrDeliverStale       = errors.New("prepared delivery no longer matches the subscriber")
	ErrPendingLimit       = errors.New("prepared delivery ceiling reached")
	ErrSealed             = errors.New("registry is sealed")
	ErrAlreadySealed      = errors.New("registry is already sealed")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Subscriber states kept by the registry.
const (
	SubscriberActive   = "active"
	SubscriberDegraded = "degraded"
)

// BackpressureConfig bounds one subscriber registry.
type BackpressureConfig struct {
	MaxSubscribers int // subscribers the registry may hold
	BacklogLimit   int // messages one subscriber may hold
	EvictBudget    int // messages one slow-consumer pass may drop
	MaxPending     int // prepared deliveries that may be open at once
}

// SubscriptionInfo is the visible state of one subscriber.
type SubscriptionInfo struct {
	SubscriberID string
	State        string
	Backlog      int
	Limit        int
	Delivered    int64
	Dropped      int64
	Epoch        uint64
}

// DeliveryReceipt is the outcome of one accepted delivery.
type DeliveryReceipt struct {
	SubscriberID string
	Delivered    int
	Backlog      int
	Limit        int
	Generation   uint64
}

// DeliverToken identifies one prepared delivery.
type DeliverToken struct {
	ID           string
	SubscriberID string
	Messages     int
	Epoch        uint64
	Generation   uint64
}

// DegradeReceipt is the outcome of one accepted degradation.
type DegradeReceipt struct {
	SubscriberID string
	Backlog      int
	Limit        int
	Generation   uint64
}

// EvictReport is the outcome of one slow-consumer pass.
type EvictReport struct {
	Examined   int // degraded subscribers inspected
	Trimmed    int // subscribers whose backlog was reduced
	Dropped    int // messages dropped
	BudgetLeft int
	Generation uint64
}

// SealReport is the outcome of one seal.
type SealReport struct {
	Subscribers int
	Backlog     int
	Generation  uint64
}

// SubscriberStats counts the activity of one registry.
type SubscriberStats struct {
	Subscribers int
	Active      int
	Degraded    int
	Backlog     int
	Pending     int
	Delivered   int64
	Dropped     int64
	Degrades    int64
	Prepared    int64
	Rejected    int64
	Sealed      bool
	Generation  uint64
}

// SubscriberAudit reconciles the subscriber table with the backlog accounting.
type SubscriberAudit struct {
	Subscribers int
	Active      int
	Degraded    int
	Backlog     int
	Consistent  bool
	Generation  uint64
}

// subscriberNode is one subscriber plus the epoch used by prepared deliveries.
type subscriberNode struct {
	id        string
	state     string
	backlog   int
	delivered int64
	dropped   int64
	epoch     uint64
}

// deliverPrep is one prepared delivery.
type deliverPrep struct {
	id         string
	subscriber string
	messages   int
	epoch      uint64
	generation uint64
}

// SubscriberRegistry arbitrates the subscriber table, the backlog watermarks,
// the degraded states and the prepared deliveries. Delivery, degradation,
// trimming and sealing all share one generation.
type SubscriberRegistry struct {
	cfg BackpressureConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	sealed     bool
	subs       map[string]*subscriberNode
	order      []string
	pending    map[string]*deliverPrep
	bySub      map[string]string
	stats      SubscriberStats
}

// NewSubscriberRegistry builds an empty registry with the given bounds. The
// registry starts at generation 1, unsealed, with no subscribers.
func NewSubscriberRegistry(cfg BackpressureConfig) *SubscriberRegistry {
	return &SubscriberRegistry{
		cfg:        cfg,
		generation: 1,
		subs:       make(map[string]*subscriberNode),
		pending:    make(map[string]*deliverPrep),
		bySub:      make(map[string]string),
		stats:      SubscriberStats{Generation: 1},
	}
}

// Config returns the bounds the registry was built with.
func (s *SubscriberRegistry) Config() BackpressureConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Generation reports the current registry generation.
func (s *SubscriberRegistry) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// Sealed reports whether the registry is sealed.
func (s *SubscriberRegistry) Sealed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sealed
}

// SubscriberCount reports how many subscribers the registry holds.
func (s *SubscriberRegistry) SubscriberCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs)
}

// ActiveCount reports how many subscribers are active.
func (s *SubscriberRegistry) ActiveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.countStateLocked(SubscriberActive)
}

// DegradedCount reports how many subscribers are degraded.
func (s *SubscriberRegistry) DegradedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.countStateLocked(SubscriberDegraded)
}

// PendingDelivers reports how many deliveries are prepared but not committed.
func (s *SubscriberRegistry) PendingDelivers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}

// TotalBacklog reports the backlog of every subscriber.
func (s *SubscriberRegistry) TotalBacklog() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalBacklogLocked()
}

// BacklogLimit reports the current per-subscriber backlog limit.
func (s *SubscriberRegistry) BacklogLimit() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.BacklogLimit
}

// Subscription reports one subscriber.
func (s *SubscriberRegistry) Subscription(subscriberID string) (SubscriptionInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	node, ok := s.subs[subscriberID]
	if !ok {
		return SubscriptionInfo{}, false
	}
	return s.infoLocked(node), true
}

// Subscriptions reports every subscriber in ascending identifier order.
func (s *SubscriberRegistry) Subscriptions() []SubscriptionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	infos := make([]SubscriptionInfo, 0, len(s.subs))
	for _, subscriberID := range s.order {
		if node, ok := s.subs[subscriberID]; ok {
			infos = append(infos, s.infoLocked(node))
		}
	}
	return infos
}

// Backlog reports the backlog of one subscriber, or zero for an unknown
// subscriber.
func (s *SubscriberRegistry) Backlog(subscriberID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	node, ok := s.subs[subscriberID]
	if !ok {
		return 0
	}
	return node.backlog
}

// BacklogView reports every subscriber in ascending identifier order. The view
// is a copy and does not alias the subscriber table.
func (s *SubscriberRegistry) BacklogView() []SubscriptionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	view := make([]SubscriptionInfo, 0, len(s.subs))
	for _, subscriberID := range s.order {
		if node, ok := s.subs[subscriberID]; ok {
			view = append(view, s.infoLocked(node))
		}
	}
	return view
}

// Stats returns the counters of the registry.
func (s *SubscriberRegistry) Stats() SubscriberStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Audit compares the subscriber table with the backlog accounting and reports
// whether they agree.
func (s *SubscriberRegistry) Audit() SubscriberAudit {
	s.mu.Lock()
	defer s.mu.Unlock()
	audit := SubscriberAudit{
		Subscribers: len(s.subs),
		Active:      s.countStateLocked(SubscriberActive),
		Degraded:    s.countStateLocked(SubscriberDegraded),
		Backlog:     s.totalBacklogLocked(),
		Consistent:  true,
		Generation:  s.generation,
	}
	if audit.Active+audit.Degraded != audit.Subscribers {
		audit.Consistent = false
	}
	seen := make(map[string]struct{}, len(s.order))
	for _, subscriberID := range s.order {
		node, ok := s.subs[subscriberID]
		if !ok {
			continue
		}
		if _, ok := seen[subscriberID]; ok {
			audit.Consistent = false
		}
		seen[subscriberID] = struct{}{}
		if node.backlog < 0 || node.epoch == 0 {
			audit.Consistent = false
		}
		if node.state != SubscriberActive && node.state != SubscriberDegraded {
			audit.Consistent = false
		}
	}
	if len(seen) != len(s.subs) {
		audit.Consistent = false
	}
	return audit
}

// Configure replaces the bounds without touching subscribers or their backlog.
// Every bound must be positive and MaxSubscribers must not fall below the number
// of live subscribers. Shrinking BacklogLimit or EvictBudget is accepted and
// leaves the existing backlog intact. A successful configuration advances the
// generation.
func (s *SubscriberRegistry) Configure(cfg BackpressureConfig) error {
	return errNotImplemented
}

// Subscribe adds one subscriber. The identifier must not be empty, must not be
// known already and the subscriber capacity must not be reached. A new
// subscriber is active with an empty backlog. An accepted subscribe advances the
// generation.
func (s *SubscriberRegistry) Subscribe(subscriberID string) (SubscriptionInfo, error) {
	return SubscriptionInfo{}, errNotImplemented
}

// Unsubscribe removes one subscriber and its backlog. An unknown subscriber
// reports ErrSubscriberMissing. An accepted unsubscribe advances the generation.
func (s *SubscriberRegistry) Unsubscribe(subscriberID string) error {
	return errNotImplemented
}

// Deliver appends messages to one active subscriber. The message count must be
// positive, the subscriber must exist, must still be active and the appended
// backlog must not exceed the current per-subscriber limit. An accepted delivery
// advances the generation.
func (s *SubscriberRegistry) Deliver(subscriberID string, messages int) (DeliveryReceipt, error) {
	return DeliveryReceipt{}, errNotImplemented
}

// BeginDeliver prepares one delivery without changing the backlog. It records
// the subscriber, the message count, the subscriber epoch and the current
// generation. A degraded subscriber, a second open preparation for the same
// subscriber and the preparation ceiling are rejected. Preparation advances
// neither the epoch nor the generation.
func (s *SubscriberRegistry) BeginDeliver(subscriberID string, messages int) (DeliverToken, error) {
	return DeliverToken{}, errNotImplemented
}

// CommitDeliver applies one prepared delivery. The subscriber must still exist,
// must still be active, its epoch must still match and the appended backlog must
// still fit the current limit; otherwise the commit is rejected with
// ErrDeliverStale and the registry is left untouched. An accepted commit advances
// the generation.
func (s *SubscriberRegistry) CommitDeliver(token DeliverToken) (DeliveryReceipt, error) {
	return DeliveryReceipt{}, errNotImplemented
}

// AbortDeliver drops one prepared delivery and releases its slot.
func (s *SubscriberRegistry) AbortDeliver(token DeliverToken) error {
	return errNotImplemented
}

// Degrade marks one subscriber as a slow consumer. An unknown subscriber reports
// ErrSubscriberMissing and a degraded subscriber reports ErrAlreadyDegraded. The
// backlog is preserved. An accepted degradation advances the generation.
func (s *SubscriberRegistry) Degrade(subscriberID string) (DegradeReceipt, error) {
	return DegradeReceipt{}, errNotImplemented
}

// EvictSlow walks degraded subscribers in ascending identifier order and trims
// the backlog above the current per-subscriber limit, dropping at most
// EvictBudget messages per pass. The report counts inspected subscribers, trimmed
// subscribers and dropped messages, and the dropped count must equal the backlog
// actually removed. A pass that drops anything advances the generation.
func (s *SubscriberRegistry) EvictSlow() (EvictReport, error) {
	return EvictReport{}, errNotImplemented
}

// Seal closes the registry. After a seal every mutation is rejected with
// ErrSealed. An accepted seal advances the generation.
func (s *SubscriberRegistry) Seal() (SealReport, error) {
	return SealReport{}, errNotImplemented
}

// Snapshot exports the whole registry as opaque bytes.
func (s *SubscriberRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole registry state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot and leaves the live registry
// untouched.
func (s *SubscriberRegistry) Restore(data []byte) error {
	return errNotImplemented
}

// countStateLocked counts subscribers in one state. The caller holds s.mu.
func (s *SubscriberRegistry) countStateLocked(state string) int {
	count := 0
	for _, node := range s.subs {
		if node.state == state {
			count++
		}
	}
	return count
}

// totalBacklogLocked sums the backlog of every subscriber. The caller holds
// s.mu.
func (s *SubscriberRegistry) totalBacklogLocked() int {
	backlog := 0
	for _, node := range s.subs {
		backlog += node.backlog
	}
	return backlog
}

// infoLocked builds the visible state of one subscriber. The caller holds s.mu.
func (s *SubscriberRegistry) infoLocked(node *subscriberNode) SubscriptionInfo {
	return SubscriptionInfo{
		SubscriberID: node.id,
		State:        node.state,
		Backlog:      node.backlog,
		Limit:        s.cfg.BacklogLimit,
		Delivered:    node.delivered,
		Dropped:      node.dropped,
		Epoch:        node.epoch,
	}
}
