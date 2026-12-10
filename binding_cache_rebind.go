package task

import (
	"errors"
	"sort"
	"strings"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the topic binding router.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBindingExists   = errors.New("queue is already bound")
	ErrBindingMissing  = errors.New("binding is not known")
	ErrBindingLimit    = errors.New("binding capacity reached")
	ErrRebindOpen      = errors.New("queue already has a prepared rebind")
	ErrRebindMissing   = errors.New("rebind token is not known")
	ErrRebindStale     = errors.New("prepared rebind no longer matches the binding table")
	ErrPendingLimit    = errors.New("prepared rebind ceiling reached")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// RouterConfig bounds one topic binding router.
type RouterConfig struct {
	MaxBindings  int // queues that may stay bound at once
	MaxPending   int // prepared rebinds that may be open at once
	ExpireBudget int // cache entries one expiry pass may inspect
}

// BindingInfo is the visible state of one queue binding.
type BindingInfo struct {
	Queue      string
	Pattern    string
	Version    uint64 // per-queue binding version
	Generation uint64
}

// RouteReport is the outcome of one routing decision.
type RouteReport struct {
	Key        string
	Queues     []string
	Bindings   int // bindings examined for this decision
	Matches    int
	CacheHit   bool
	Generation uint64
}

// BindReceipt is the outcome of one accepted bind, unbind or rebind.
type BindReceipt struct {
	Queue      string
	Pattern    string
	Version    uint64
	Bindings   int
	Generation uint64
}

// RebindToken identifies one prepared rebind.
type RebindToken struct {
	ID         string
	Queue      string
	Pattern    string
	Version    uint64
	Generation uint64
}

// ExpireReport is the outcome of one bounded cache expiry pass.
type ExpireReport struct {
	Examined   int
	Expired    int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

// RouterStats counts the activity of one router.
type RouterStats struct {
	Bindings   int
	Queues     int
	Patterns   int
	Cached     int
	Routes     int64
	Matches    int64
	Misses     int64
	CacheHits  int64
	Prepared   int64
	Rejected   int64
	Expired    int64
	Generation uint64
}

// RouterAudit reconciles the binding table with the index and the match cache.
type RouterAudit struct {
	Bindings   int
	Queues     int
	Patterns   int
	Cached     int
	Consistent bool
	Generation uint64
}

// cacheEntry is one cached routing decision. The table version records the
// binding table the decision was computed against.
type cacheEntry struct {
	queues  []string
	version uint64
}

// TopicBindingRouter arbitrates the binding table, the per-queue versions, the
// prepared rebinds and the match cache. Unbind, rebind, routing and cache
// expiry all share one table version and one generation.
type TopicBindingRouter struct {
	cfg RouterConfig

	mu             sync.Mutex
	generation     uint64
	tableVersion   uint64
	sequence       uint64
	bindings       []BindingInfo // sorted by queue
	index          map[string]int
	pending        map[string]*RebindToken
	pendingByQueue map[string]string
	cache          map[string]*cacheEntry
	stats          RouterStats
}

// NewTopicBindingRouter builds an empty router with the given bounds. The
// router starts at generation 1 and table version 0.
func NewTopicBindingRouter(cfg RouterConfig) *TopicBindingRouter {
	return &TopicBindingRouter{
		cfg:            cfg,
		generation:     1,
		index:          make(map[string]int),
		pending:        make(map[string]*RebindToken),
		pendingByQueue: make(map[string]string),
		cache:          make(map[string]*cacheEntry),
		stats:          RouterStats{Generation: 1},
	}
}

// Config returns the bounds the router was built with.
func (r *TopicBindingRouter) Config() RouterConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// Generation reports the current router generation.
func (r *TopicBindingRouter) Generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// TableVersion reports the version of the binding table. It advances whenever
// a binding is added, removed or replaced.
func (r *TopicBindingRouter) TableVersion() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tableVersion
}

// BindingCount reports how many queues are bound.
func (r *TopicBindingRouter) BindingCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bindings)
}

// QueueCount reports how many distinct queues are bound.
func (r *TopicBindingRouter) QueueCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bindings)
}

// PatternCount reports how many distinct patterns the binding table holds.
func (r *TopicBindingRouter) PatternCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.patternCountLocked()
}

// CacheSize reports how many routing decisions are cached.
func (r *TopicBindingRouter) CacheSize() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.cache)
}

// CachedKeys reports, in ascending order, the routing keys the cache holds.
func (r *TopicBindingRouter) CachedKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys := make([]string, 0, len(r.cache))
	for key := range r.cache {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// PendingRebinds reports how many rebinds are prepared but not committed.
func (r *TopicBindingRouter) PendingRebinds() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending)
}

// Binding reports the binding of one queue.
func (r *TopicBindingRouter) Binding(queue string) (BindingInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	position, ok := r.index[queue]
	if !ok {
		return BindingInfo{}, false
	}
	return r.bindings[position], true
}

// Bindings reports every binding in ascending queue order.
func (r *TopicBindingRouter) Bindings() []BindingInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	bindings := make([]BindingInfo, len(r.bindings))
	copy(bindings, r.bindings)
	return bindings
}

// BindingVersion reports the per-queue binding version, or zero for an unknown
// queue.
func (r *TopicBindingRouter) BindingVersion(queue string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	position, ok := r.index[queue]
	if !ok {
		return 0
	}
	return r.bindings[position].Version
}

// QueuesFor reports, in ascending order, the queues bound to one exact pattern.
func (r *TopicBindingRouter) QueuesFor(pattern string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	queues := make([]string, 0)
	for _, binding := range r.bindings {
		if binding.Pattern == pattern {
			queues = append(queues, binding.Queue)
		}
	}
	sort.Strings(queues)
	return queues
}

// Stats returns the counters of the router.
func (r *TopicBindingRouter) Stats() RouterStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

// Audit compares the binding table with the queue index and the match cache,
// and reports whether they agree.
func (r *TopicBindingRouter) Audit() RouterAudit {
	r.mu.Lock()
	defer r.mu.Unlock()
	audit := RouterAudit{
		Bindings:   len(r.bindings),
		Queues:     len(r.bindings),
		Patterns:   r.patternCountLocked(),
		Cached:     len(r.cache),
		Consistent: true,
		Generation: r.generation,
	}
	if len(r.index) != len(r.bindings) {
		audit.Consistent = false
	}
	for position, binding := range r.bindings {
		if got, ok := r.index[binding.Queue]; !ok || got != position {
			audit.Consistent = false
		}
		if !validPattern(binding.Pattern) || binding.Version == 0 {
			audit.Consistent = false
		}
	}
	for key, entry := range r.cache {
		if key == "" || entry.version > r.tableVersion {
			audit.Consistent = false
		}
	}
	return audit
}

// Configure replaces the bounds without touching the binding table, the cache
// or the prepared rebinds. Every bound must be positive and MaxBindings must
// not fall below the number of bound queues. Shrinking MaxPending or
// ExpireBudget is accepted. A successful configuration advances the generation.
func (r *TopicBindingRouter) Configure(cfg RouterConfig) error {
	return errNotImplemented
}

// Bind binds one queue to one pattern. The queue and pattern must not be empty,
// the pattern may use a trailing star as its only wildcard, the queue must not
// be bound already and the binding capacity must not be reached. A successful
// bind advances the per-queue version, the table version and the generation.
func (r *TopicBindingRouter) Bind(queue, pattern string) (BindReceipt, error) {
	return BindReceipt{}, errNotImplemented
}

// Unbind removes the binding of one queue. An unknown queue reports
// ErrBindingMissing. An accepted unbind advances the table version and the
// generation.
func (r *TopicBindingRouter) Unbind(queue string) (BindReceipt, error) {
	return BindReceipt{}, errNotImplemented
}

// BeginRebind prepares a new pattern for a queue that is bound already. It
// records the queue, the new pattern, the current per-queue version and the
// table version. A queue may have only one preparation open and at most
// MaxPending preparations may be open at once. Preparation changes neither the
// binding table nor the generation.
func (r *TopicBindingRouter) BeginRebind(queue, pattern string) (RebindToken, error) {
	return RebindToken{}, errNotImplemented
}

// CommitRebind applies one prepared rebind. The queue must still be bound and
// its per-queue version must still match the preparation; a queue that was
// unbound or rebound since the preparation is rejected with ErrRebindStale and
// the router is left untouched. An accepted commit advances the per-queue
// version, the table version and the generation.
func (r *TopicBindingRouter) CommitRebind(token RebindToken) (BindReceipt, error) {
	return BindReceipt{}, errNotImplemented
}

// AbortRebind drops one prepared rebind and releases its slot.
func (r *TopicBindingRouter) AbortRebind(token RebindToken) error {
	return errNotImplemented
}

// Route resolves one routing key against the current binding table. An empty
// key is rejected. The decision is cached together with the table version it
// was computed against; a cached decision is reused only while the table
// version still matches. The returned queue list is sorted and is a copy.
func (r *TopicBindingRouter) Route(key string) (RouteReport, error) {
	return RouteReport{}, errNotImplemented
}

// Expire inspects at most ExpireBudget cached decisions in ascending key order
// and removes those computed against an older table version. A pass that
// removes anything advances the generation.
func (r *TopicBindingRouter) Expire() (ExpireReport, error) {
	return ExpireReport{}, errNotImplemented
}

// Snapshot exports the whole router as opaque bytes.
func (r *TopicBindingRouter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole router state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot and leaves the live router
// untouched.
func (r *TopicBindingRouter) Restore(data []byte) error {
	return errNotImplemented
}

// patternCountLocked counts distinct patterns. The caller holds r.mu.
func (r *TopicBindingRouter) patternCountLocked() int {
	patterns := make(map[string]struct{}, len(r.bindings))
	for _, binding := range r.bindings {
		patterns[binding.Pattern] = struct{}{}
	}
	return len(patterns)
}

// validPattern reports whether one binding pattern is usable.
func validPattern(pattern string) bool {
	if pattern == "" {
		return false
	}
	star := strings.Index(pattern, "*")
	if star < 0 {
		return true
	}
	return star == len(pattern)-1 && !strings.Contains(pattern[:star], "*")
}

// patternMatches reports whether one binding pattern covers one routing key.
func patternMatches(pattern, key string) bool {
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(key, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == key
}
