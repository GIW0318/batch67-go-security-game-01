package task

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Errors reported by the WAF rule cache.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrRuleExists      = errors.New("rule already exists")
	ErrRuleNotFound    = errors.New("rule not found")
	ErrRuleCapacity    = errors.New("rule capacity reached")
	ErrRequestExists   = errors.New("request already admitted")
	ErrRequestNotFound = errors.New("request not found")
	ErrEntryCapacity   = errors.New("request cache capacity reached")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Actions a rule may carry. An unmatched request defaults to ActionAllow.
const (
	ActionAllow = "allow"
	ActionBlock = "block"
)

// CacheConfig bounds one rule cache.
type CacheConfig struct {
	// MaxRules caps the number of live rules, including disabled rules.
	MaxRules int
	// MaxRequests caps the number of cached request decisions.
	MaxRequests int
	// RuleRetention is how many generations a removed rule stays
	// authoritative before it may be reclaimed.
	RuleRetention uint64
	// EntryRetention is how many generations a cached request decision stays
	// usable before it may be reclaimed.
	EntryRetention uint64
}

// RuleSpec is the caller supplied definition of one rule.
type RuleSpec struct {
	RuleID   string
	Pattern  string
	Action   string
	Priority int
}

// RuleRecord is the externally visible state of one rule. It carries
// identifiers, the match configuration, the lifecycle flags and counters
// only.
type RuleRecord struct {
	RuleID     string
	Pattern    string
	Action     string
	Priority   int
	Enabled    bool
	Revision   uint64
	Generation uint64
}

// Decision is the cached outcome of one request. Matched never carries more
// than the winning rule identifier; an empty result means no enabled rule
// matched and the default action applied.
type Decision struct {
	RequestID string
	Action    string
	Matched   []string
	Priority  int
	// Revision advances once every time this request is recomputed.
	Revision uint64
	// RuleRevision is the cache wide rule revision the decision was computed
	// at.
	RuleRevision uint64
	Generation   uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedRules   int
	ReclaimedEntries int
	RemainingRules   int
	RemainingEntries int
	Generation       uint64
}

// RuleCacheStats counts the activity of one rule cache.
type RuleCacheStats struct {
	Rules            int
	Enabled          int
	Disabled         int
	Installs         int
	Updates          int
	Removals         int
	Requests         int
	Recomputes       int
	Invalidations    int
	Compactions      int
	ReclaimedRules   int
	ReclaimedEntries int
	Generation       uint64
	RuleRevision     uint64
}

// WAFRuleCache keeps the rule table, the cached request decisions and the
// revision, generation and retention watermarks that couple both sides.
type WAFRuleCache struct {
	cfg            CacheConfig
	mu             sync.Mutex
	generation     uint64
	ruleRevision   uint64
	rules          map[string]*ruleEntry
	requests       map[string]*requestEntry
	index          *prefixIndex
	stats          RuleCacheStats
	lastCompaction CompactReport
}

// ruleEntry is the private record of one rule. Removed rules stay as
// tombstones until the retention window is exhausted.
type ruleEntry struct {
	spec       RuleSpec
	enabled    bool
	revision   uint64
	generation uint64
	removed    bool
	removedAt  uint64
	heapIndex  int
}

// requestEntry is the private record of one cached decision.
type requestEntry struct {
	requestID    string
	sample       string
	action       string
	matched      string
	priority     int
	revision     uint64
	ruleRevision uint64
	generation   uint64
}

// NewWAFRuleCache builds an empty rule cache with the given bounds.
func NewWAFRuleCache(cfg CacheConfig) *WAFRuleCache {
	return &WAFRuleCache{
		cfg:        cfg,
		generation: 1,
		rules:      make(map[string]*ruleEntry),
		requests:   make(map[string]*requestEntry),
		index:      newPrefixIndex(),
	}
}

// Config returns the bounds the cache was built with.
func (c *WAFRuleCache) Config() CacheConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds of the cache. Invalid bounds are rejected
// without changing the cache or its existing records. A new bound below the
// current usage never evicts an existing record.
func (c *WAFRuleCache) Configure(cfg CacheConfig) error {
	if !validCacheConfig(cfg) {
		return fmt.Errorf("%w: bounds must have positive limits and retention", ErrInvalidArgument)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// InstallRule registers one enabled rule at the current generation. A rule
// matches a request when its pattern is a prefix of the request sample. Empty
// identifiers, an action other than allow or block, a negative priority, a
// duplicate identifier and a full rule table are rejected; a rejected install
// changes nothing.
func (c *WAFRuleCache) InstallRule(spec RuleSpec) (RuleRecord, error) {
	if err := validateRuleSpec(spec); err != nil {
		return RuleRecord{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.rules[spec.RuleID]; exists {
		return RuleRecord{}, fmt.Errorf("%w: %q", ErrRuleExists, spec.RuleID)
	}
	if c.stats.Rules >= c.cfg.MaxRules {
		return RuleRecord{}, fmt.Errorf("%w: %d live rules", ErrRuleCapacity, c.cfg.MaxRules)
	}

	entry := &ruleEntry{
		spec:       spec,
		enabled:    true,
		revision:   1,
		generation: c.generation,
	}
	c.rules[spec.RuleID] = entry
	c.ruleRevision++
	c.index.add(entry)

	c.stats.Installs++
	c.stats.Rules++
	c.stats.Enabled++
	c.stats.Generation = c.generation
	c.stats.RuleRevision = c.ruleRevision
	return entry.record(), nil
}

// UpdateRule replaces the match configuration of one live rule and advances
// its revision together with the cache wide rule revision. An update with the
// configuration the rule already has is a no-op. Unknown and removed rules are
// rejected.
func (c *WAFRuleCache) UpdateRule(ruleID, pattern, action string, priority int) (RuleRecord, error) {
	spec := RuleSpec{RuleID: ruleID, Pattern: pattern, Action: action, Priority: priority}
	if err := validateRuleSpec(spec); err != nil {
		return RuleRecord{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.rules[ruleID]
	if !ok || entry.removed {
		return RuleRecord{}, fmt.Errorf("%w: %q", ErrRuleNotFound, ruleID)
	}
	if entry.spec.Pattern == pattern && entry.spec.Action == action && entry.spec.Priority == priority {
		return entry.record(), nil
	}

	c.index.remove(entry)
	entry.spec.Pattern = pattern
	entry.spec.Action = action
	entry.spec.Priority = priority
	entry.revision++
	c.ruleRevision++
	if entry.enabled {
		c.index.add(entry)
	}

	c.stats.Updates++
	c.stats.RuleRevision = c.ruleRevision
	return entry.record(), nil
}

// SetRuleEnabled turns one live rule on or off and advances its revision
// together with the cache wide rule revision. Setting the value the rule
// already has is a no-op. Unknown and removed rules are rejected.
func (c *WAFRuleCache) SetRuleEnabled(ruleID string, enabled bool) (RuleRecord, error) {
	if ruleID == "" {
		return RuleRecord{}, fmt.Errorf("%w: rule identifier is empty", ErrInvalidArgument)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.rules[ruleID]
	if !ok || entry.removed {
		return RuleRecord{}, fmt.Errorf("%w: %q", ErrRuleNotFound, ruleID)
	}
	if entry.enabled == enabled {
		return entry.record(), nil
	}

	if enabled {
		entry.enabled = true
		c.stats.Enabled++
		c.stats.Disabled--
		c.index.add(entry)
	} else {
		c.index.remove(entry)
		entry.enabled = false
		c.stats.Enabled--
		c.stats.Disabled++
	}

	entry.revision++
	c.ruleRevision++
	c.stats.Updates++
	c.stats.RuleRevision = c.ruleRevision
	return entry.record(), nil
}

// RemoveRule marks one live rule as removed. The rule stops matching at once
// and its slot is released, while the tombstone stays authoritative until the
// retention window is exhausted. Unknown and already removed rules are
// rejected.
func (c *WAFRuleCache) RemoveRule(ruleID string) error {
	if ruleID == "" {
		return fmt.Errorf("%w: rule identifier is empty", ErrInvalidArgument)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.rules[ruleID]
	if !ok || entry.removed {
		return fmt.Errorf("%w: %q", ErrRuleNotFound, ruleID)
	}

	c.index.remove(entry)
	entry.removed = true
	entry.removedAt = c.generation
	c.stats.Rules--
	if entry.enabled {
		c.stats.Enabled--
	} else {
		c.stats.Disabled--
	}
	c.stats.Removals++
	c.ruleRevision++
	c.stats.RuleRevision = c.ruleRevision
	return nil
}

// Rule reports one live rule without exposing the private record.
func (c *WAFRuleCache) Rule(ruleID string) (RuleRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.rules[ruleID]
	if !ok || entry.removed {
		return RuleRecord{}, false
	}
	return entry.record(), true
}

// Rules reports every live rule ordered by identifier.
func (c *WAFRuleCache) Rules() []RuleRecord {
	c.mu.Lock()
	defer c.mu.Unlock()

	records := make([]RuleRecord, 0, c.stats.Rules)
	for _, entry := range c.rules {
		if !entry.removed {
			records = append(records, entry.record())
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].RuleID < records[j].RuleID
	})
	return records
}

// RuleCount reports how many live rules the cache holds.
func (c *WAFRuleCache) RuleCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Rules
}

// EnabledCount reports how many live rules are enabled.
func (c *WAFRuleCache) EnabledCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Enabled
}

// Admit evaluates one request against the enabled rules at the current rule
// revision and caches the decision. The highest priority match wins; ties go
// to the lexicographically smaller rule identifier; no match applies the
// default allow action. Empty identifiers, duplicate requests and a full
// request cache are rejected.
func (c *WAFRuleCache) Admit(requestID, sample string) (Decision, error) {
	if requestID == "" || sample == "" {
		return Decision{}, fmt.Errorf("%w: request identifier and sample must be non-empty", ErrInvalidArgument)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.requests[requestID]; exists {
		return Decision{}, fmt.Errorf("%w: %q", ErrRequestExists, requestID)
	}
	if len(c.requests) >= c.cfg.MaxRequests {
		return Decision{}, fmt.Errorf("%w: %d cached decisions", ErrEntryCapacity, c.cfg.MaxRequests)
	}

	entry := &requestEntry{
		requestID:    requestID,
		sample:       sample,
		action:       ActionAllow,
		revision:     1,
		ruleRevision: c.ruleRevision,
		generation:   c.generation,
	}
	if winner := c.index.match(sample); winner != nil {
		entry.action = winner.spec.Action
		entry.matched = winner.spec.RuleID
		entry.priority = winner.spec.Priority
	}

	c.requests[requestID] = entry
	c.stats.Requests++
	c.stats.Generation = c.generation
	c.stats.RuleRevision = c.ruleRevision
	return entry.decision(), nil
}

// Revise re-evaluates one cached request against the current rules. When the
// cached decision is already at the current rule revision it is returned
// unchanged and the request revision does not move. Otherwise the decision is
// recomputed and the request revision advances exactly once, even when several
// callers race on the same request; every successful caller observes the same
// recomputed decision. Unknown requests are rejected.
func (c *WAFRuleCache) Revise(requestID string) (Decision, error) {
	if requestID == "" {
		return Decision{}, fmt.Errorf("%w: request identifier is empty", ErrInvalidArgument)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.requests[requestID]
	if !ok {
		return Decision{}, fmt.Errorf("%w: %q", ErrRequestNotFound, requestID)
	}
	if entry.ruleRevision == c.ruleRevision {
		return entry.decision(), nil
	}

	winner := c.index.match(entry.sample)
	entry.action = ActionAllow
	entry.matched = ""
	entry.priority = 0
	if winner != nil {
		entry.action = winner.spec.Action
		entry.matched = winner.spec.RuleID
		entry.priority = winner.spec.Priority
	}

	entry.revision++
	entry.ruleRevision = c.ruleRevision
	entry.generation = c.generation
	c.stats.Recomputes++
	c.stats.Generation = c.generation
	c.stats.RuleRevision = c.ruleRevision
	return entry.decision(), nil
}

// Decision reports one cached decision.
func (c *WAFRuleCache) Decision(requestID string) (Decision, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.requests[requestID]
	if !ok {
		return Decision{}, false
	}
	return entry.decision(), true
}

// Decisions reports every cached decision ordered by request identifier.
func (c *WAFRuleCache) Decisions() []Decision {
	c.mu.Lock()
	defer c.mu.Unlock()

	decisions := make([]Decision, 0, len(c.requests))
	for _, entry := range c.requests {
		decisions = append(decisions, entry.decision())
	}
	sort.Slice(decisions, func(i, j int) bool {
		return decisions[i].RequestID < decisions[j].RequestID
	})
	return decisions
}

// RequestCount reports how many cached request decisions the cache holds.
func (c *WAFRuleCache) RequestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests)
}

// Invalidate drops one cached decision. Unknown requests are rejected.
func (c *WAFRuleCache) Invalidate(requestID string) error {
	if requestID == "" {
		return fmt.Errorf("%w: request identifier is empty", ErrInvalidArgument)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.requests[requestID]; !ok {
		return fmt.Errorf("%w: %q", ErrRequestNotFound, requestID)
	}
	delete(c.requests, requestID)
	c.stats.Invalidations++
	return nil
}

// RotateGeneration advances the cache generation and returns the new value.
func (c *WAFRuleCache) RotateGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.stats.Generation = c.generation
	return c.generation
}

// Generation returns the current cache generation.
func (c *WAFRuleCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Compact reclaims removed rules outside the rule retention window and cached
// decisions outside the entry retention window. Rule removals already update
// the match index immediately, so ordinary passes only delete expired records;
// a pass that reclaims rule tombstones rebuilds the index as a consistency
// check. Retained records must not be touched.
func (c *WAFRuleCache) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	reclaimedRules := 0
	for ruleID, entry := range c.rules {
		if entry.removed && c.generation-entry.removedAt > c.cfg.RuleRetention {
			c.index.remove(entry)
			delete(c.rules, ruleID)
			reclaimedRules++
		}
	}

	reclaimedEntries := 0
	for requestID, entry := range c.requests {
		if c.generation-entry.generation > c.cfg.EntryRetention {
			delete(c.requests, requestID)
			reclaimedEntries++
		}
	}

	if reclaimedRules > 0 {
		c.index.rebuild(c.rules)
	}

	report := CompactReport{
		ReclaimedRules:   reclaimedRules,
		ReclaimedEntries: reclaimedEntries,
		RemainingRules:   c.stats.Rules,
		RemainingEntries: len(c.requests),
		Generation:       c.generation,
	}
	c.lastCompaction = report
	c.stats.Compactions++
	c.stats.ReclaimedRules += reclaimedRules
	c.stats.ReclaimedEntries += reclaimedEntries
	return report, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (c *WAFRuleCache) LastCompaction() CompactReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastCompaction
}

// RuleRevision reports the cache wide rule revision that decisions are
// compared against.
func (c *WAFRuleCache) RuleRevision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ruleRevision
}

// Stats reports the counters of the cache.
func (c *WAFRuleCache) Stats() RuleCacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Generation = c.generation
	stats.RuleRevision = c.ruleRevision
	return stats
}

func (entry *ruleEntry) record() RuleRecord {
	return RuleRecord{
		RuleID:     entry.spec.RuleID,
		Pattern:    entry.spec.Pattern,
		Action:     entry.spec.Action,
		Priority:   entry.spec.Priority,
		Enabled:    entry.enabled,
		Revision:   entry.revision,
		Generation: entry.generation,
	}
}

func (entry *requestEntry) decision() Decision {
	matched := []string{}
	if entry.matched != "" {
		matched = []string{entry.matched}
	}
	return Decision{
		RequestID:    entry.requestID,
		Action:       entry.action,
		Matched:      matched,
		Priority:     entry.priority,
		Revision:     entry.revision,
		RuleRevision: entry.ruleRevision,
		Generation:   entry.generation,
	}
}

// validCacheConfig reports whether the bounds are usable.
func validCacheConfig(cfg CacheConfig) bool {
	return cfg.MaxRules > 0 &&
		cfg.MaxRequests > 0 &&
		cfg.RuleRetention > 0 &&
		cfg.EntryRetention > 0
}

func validateRuleSpec(spec RuleSpec) error {
	if spec.RuleID == "" || spec.Pattern == "" || spec.Priority < 0 ||
		(spec.Action != ActionAllow && spec.Action != ActionBlock) {
		return fmt.Errorf("%w: rule identifier, pattern, action and priority are invalid", ErrInvalidArgument)
	}
	return nil
}
