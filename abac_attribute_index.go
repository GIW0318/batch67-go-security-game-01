package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

// Errors reported by the attribute index.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrAttributeNotFound = errors.New("attribute not found")
	ErrAttributeCapacity = errors.New("attribute capacity reached")
	ErrSubjectCapacity   = errors.New("subject attribute budget exhausted")
	ErrPolicyExists      = errors.New("policy already defined")
	ErrPolicyNotFound    = errors.New("policy not found")
	ErrPolicyCapacity    = errors.New("policy capacity reached")
	ErrDecisionNotFound  = errors.New("decision not found")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Effects a policy may carry. An unmatched subject defaults to EffectDeny.
const (
	EffectAllow = "allow"
	EffectDeny  = "deny"
)

// Config bounds one attribute index.
type Config struct {
	// MaxAttributes caps the number of live attributes. A deleted attribute
	// releases its slot immediately while its tombstone stays on the books.
	MaxAttributes int
	// MaxAttributesPerSubject caps how many live attributes one subject may
	// carry.
	MaxAttributesPerSubject int
	// MaxPolicies caps the number of live policies.
	MaxPolicies int
	// RetentionGenerations is how many generations a tombstone or a stale
	// decision stays authoritative before it may be reclaimed.
	RetentionGenerations uint64
}

// AttributeRecord is the externally visible state of one attribute.
type AttributeRecord struct {
	SubjectID  string
	Key        string
	Value      string
	Revision   uint64
	Generation uint64
}

// PolicySpec is the caller supplied definition of one policy.
type PolicySpec struct {
	PolicyID       string
	AttributeKey   string
	AttributeValue string
	ResourcePrefix string
	Effect         string
	Priority       int
}

// PolicyRecord is the externally visible state of one policy. It carries the
// match configuration, the lifecycle flags and counters only.
type PolicyRecord struct {
	PolicyID       string
	AttributeKey   string
	AttributeValue string
	ResourcePrefix string
	Effect         string
	Priority       int
	Enabled        bool
	Revision       uint64
	Generation     uint64
}

// Decision is the cached outcome of one evaluation. MatchedPolicy is empty
// when no enabled policy matched and the default denial applied.
type Decision struct {
	SubjectID         string
	Resource          string
	Effect            string
	MatchedPolicy     string
	Priority          int
	Revision          uint64
	AttributeRevision uint64
	PolicyRevision    uint64
	Generation        uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedAttributes int
	ReclaimedPolicies   int
	ReclaimedDecisions  int
	RemainingAttributes int
	RemainingPolicies   int
	RemainingDecisions  int
	Generation          uint64
}

// Stats counts the activity of one attribute index.
type Stats struct {
	Subjects            int
	Attributes          int
	Policies            int
	EnabledPolicies     int
	Sets                int
	Removals            int
	Defines             int
	Updates             int
	Evaluations         int
	Recomputes          int
	Invalidations       int
	Compactions         int
	ReclaimedAttributes int
	ReclaimedPolicies   int
	ReclaimedDecisions  int
	AttributeRevision   uint64
	PolicyRevision      uint64
	Generation          uint64
}

// ABACAttributeIndex keeps the subject attribute table, the policy table and
// the policy index coupled through one attribute revision, one policy
// revision, one generation and one retention watermark; the policy index maps
// attribute values to policies instead of walking every policy.
type ABACAttributeIndex struct {
	cfg            Config
	mu             sync.Mutex
	generation     uint64
	attrRevision   uint64
	policyRevision uint64
	attributes     map[string]map[string]*attributeEntry
	attributeIndex map[attributePair]map[string]struct{}
	subjectLive    map[string]int
	policies       map[string]*policyEntry
	policyIndex    map[attributePair][]string
	decisions      map[decisionCacheKey]*decisionEntry
	stats          Stats
	lastCompaction CompactReport
}

// attributePair identifies an exact attribute key/value pair. A struct key
// avoids delimiter collisions in caller supplied strings and is cheaper than
// nesting one map per attribute value.
type attributePair struct {
	Key   string
	Value string
}

// decisionCacheKey identifies one cached subject/resource decision.
type decisionCacheKey struct {
	SubjectID string
	Resource  string
}

// attributeEntry is the private record of one attribute. Deleted attributes
// stay as tombstones until the retention window is exhausted.
type attributeEntry struct {
	SubjectID  string
	Key        string
	Value      string
	Revision   uint64
	Generation uint64
	Removed    bool
	RemovedAt  uint64
}

// policyEntry is the private record of one policy. Deleted policies stay as
// tombstones until the retention window is exhausted.
type policyEntry struct {
	PolicyID       string
	AttributeKey   string
	AttributeValue string
	ResourcePrefix string
	Effect         string
	Priority       int
	Enabled        bool
	Revision       uint64
	Generation     uint64
	Removed        bool
	RemovedAt      uint64
}

// decisionEntry is the private cached decision of one subject and resource.
type decisionEntry struct {
	SubjectID         string
	Resource          string
	Effect            string
	MatchedPolicy     string
	Priority          int
	Revision          uint64
	AttributeRevision uint64
	PolicyRevision    uint64
	Generation        uint64
}

// attributeIndexSnapshot is the serialized form written by Snapshot.
type attributeIndexSnapshot struct {
	Config         Config
	Generation     uint64
	AttrRevision   uint64
	PolicyRevision uint64
	Attributes     []attributeEntry
	Policies       []policyEntry
	Decisions      []decisionEntry
	Stats          Stats
	LastCompaction CompactReport
}

// attributeIndexEnvelope carries an integrity check around the opaque
// snapshot payload. Versioning keeps future formats distinguishable.
type attributeIndexEnvelope struct {
	Version  uint64
	Payload  json.RawMessage
	Checksum string
}

// NewABACAttributeIndex builds an empty attribute index with the given bounds.
func NewABACAttributeIndex(cfg Config) *ABACAttributeIndex {
	return &ABACAttributeIndex{
		cfg:            cfg,
		generation:     1,
		attributes:     make(map[string]map[string]*attributeEntry),
		attributeIndex: make(map[attributePair]map[string]struct{}),
		subjectLive:    make(map[string]int),
		policies:       make(map[string]*policyEntry),
		policyIndex:    make(map[attributePair][]string),
		decisions:      make(map[decisionCacheKey]*decisionEntry),
		stats:          Stats{Generation: 1},
	}
}

// Config returns the bounds the index was built with.
func (c *ABACAttributeIndex) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds of the index. A degenerate configuration is
// rejected without changing the index or its existing records. A new bound
// below the current usage never evicts a record.
func (c *ABACAttributeIndex) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	c.cfg = cfg
	c.mu.Unlock()
	return nil
}

// SetAttribute creates or replaces one subject attribute at the current
// generation. Setting the value the attribute already has is a no-op and does
// not advance the attribute revision. Empty fields, a subject over its
// attribute budget and a full attribute table are rejected.
func (c *ABACAttributeIndex) SetAttribute(subjectID, key, value string) (AttributeRecord, error) {
	if subjectID == "" || key == "" || value == "" {
		return AttributeRecord{}, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	subjectAttributes := c.attributes[subjectID]
	if subjectAttributes == nil {
		subjectAttributes = make(map[string]*attributeEntry)
		c.attributes[subjectID] = subjectAttributes
	}
	entry := subjectAttributes[key]
	if entry != nil && !entry.Removed && entry.Value == value {
		return attributeRecord(entry), nil
	}

	creatingLive := entry == nil || entry.Removed
	if creatingLive {
		if c.subjectLive[subjectID] >= c.cfg.MaxAttributesPerSubject {
			return AttributeRecord{}, ErrSubjectCapacity
		}
		if c.stats.Attributes >= c.cfg.MaxAttributes {
			return AttributeRecord{}, ErrAttributeCapacity
		}
	}

	c.attrRevision++
	c.stats.AttributeRevision = c.attrRevision
	if entry == nil {
		entry = &attributeEntry{SubjectID: subjectID, Key: key}
		subjectAttributes[key] = entry
	} else if !entry.Removed {
		c.removeAttributeFromIndex(entry)
	}
	entry.Value = value
	entry.Revision = c.attrRevision
	entry.Generation = c.generation
	entry.Removed = false
	entry.RemovedAt = 0
	c.addAttributeToIndex(entry)

	if creatingLive {
		if c.subjectLive[subjectID] == 0 {
			c.stats.Subjects++
		}
		c.subjectLive[subjectID]++
		c.stats.Attributes++
	}
	c.stats.Sets++
	return attributeRecord(entry), nil
}

// DeleteAttribute removes one live attribute. The record stays as a tombstone
// until the retention window is exhausted. Unknown attributes are rejected.
func (c *ABACAttributeIndex) DeleteAttribute(subjectID, key string) error {
	if subjectID == "" || key == "" {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	subjectAttributes := c.attributes[subjectID]
	if subjectAttributes == nil {
		return ErrAttributeNotFound
	}
	entry := subjectAttributes[key]
	if entry == nil || entry.Removed {
		return ErrAttributeNotFound
	}

	c.attrRevision++
	c.stats.AttributeRevision = c.attrRevision
	c.removeAttributeFromIndex(entry)
	entry.Removed = true
	entry.RemovedAt = c.generation
	entry.Revision = c.attrRevision
	entry.Generation = c.generation
	entry.Value = ""

	c.stats.Removals++
	c.stats.Attributes--
	c.subjectLive[subjectID]--
	if c.subjectLive[subjectID] == 0 {
		delete(c.subjectLive, subjectID)
		c.stats.Subjects--
	}
	return nil
}

// Attribute reports one live attribute.
func (c *ABACAttributeIndex) Attribute(subjectID, key string) (AttributeRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.attributes[subjectID][key]
	if entry == nil || entry.Removed {
		return AttributeRecord{}, false
	}
	return attributeRecord(entry), true
}

// Attributes reports every live attribute of one subject ordered by key.
func (c *ABACAttributeIndex) Attributes(subjectID string) []AttributeRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	subjectAttributes := c.attributes[subjectID]
	records := make([]AttributeRecord, 0, len(subjectAttributes))
	for _, entry := range subjectAttributes {
		if !entry.Removed {
			records = append(records, attributeRecord(entry))
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Key < records[j].Key })
	return records
}

// AttributeCount reports how many live attributes one subject holds.
func (c *ABACAttributeIndex) AttributeCount(subjectID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.subjectLive[subjectID]
}

// SubjectsByAttribute reports every subject that carries one exact attribute
// value, ordered by subject identifier.
func (c *ABACAttributeIndex) SubjectsByAttribute(key, value string) []string {
	if key == "" || value == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	subjects := c.attributeIndex[attributePair{Key: key, Value: value}]
	out := make([]string, 0, len(subjects))
	for subjectID := range subjects {
		out = append(out, subjectID)
	}
	sort.Slice(out, func(i, j int) bool { return subjectIDLess(out[i], out[j]) })
	return out
}

// SubjectCount reports how many subjects carry at least one live attribute.
func (c *ABACAttributeIndex) SubjectCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Subjects
}

// DefinePolicy installs one enabled policy at the current generation. Empty
// identifiers, an effect other than allow or deny, a negative priority, a
// duplicate policy identifier and a full policy table are rejected.
func (c *ABACAttributeIndex) DefinePolicy(spec PolicySpec) (PolicyRecord, error) {
	if !validPolicySpec(spec) {
		return PolicyRecord{}, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.policies[spec.PolicyID]; exists {
		return PolicyRecord{}, ErrPolicyExists
	}
	if c.stats.Policies >= c.cfg.MaxPolicies {
		return PolicyRecord{}, ErrPolicyCapacity
	}

	c.policyRevision++
	c.stats.PolicyRevision = c.policyRevision
	entry := &policyEntry{
		PolicyID:       spec.PolicyID,
		AttributeKey:   spec.AttributeKey,
		AttributeValue: spec.AttributeValue,
		ResourcePrefix: spec.ResourcePrefix,
		Effect:         spec.Effect,
		Priority:       spec.Priority,
		Enabled:        true,
		Revision:       c.policyRevision,
		Generation:     c.generation,
	}
	c.policies[entry.PolicyID] = entry
	c.addPolicyToIndex(entry)

	c.stats.Defines++
	c.stats.Policies++
	c.stats.EnabledPolicies++
	return policyRecord(entry), nil
}

// UpdatePolicy replaces the match configuration of one live policy and
// advances the policy revision. An update with the configuration the policy
// already has is a no-op. Unknown and removed policies are rejected.
func (c *ABACAttributeIndex) UpdatePolicy(policyID, attributeKey, attributeValue, resourcePrefix, effect string, priority int) (PolicyRecord, error) {
	if policyID == "" || attributeKey == "" || attributeValue == "" || !validEffect(effect) || priority < 0 {
		return PolicyRecord{}, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.policies[policyID]
	if entry == nil || entry.Removed {
		return PolicyRecord{}, ErrPolicyNotFound
	}
	if entry.AttributeKey == attributeKey &&
		entry.AttributeValue == attributeValue &&
		entry.ResourcePrefix == resourcePrefix &&
		entry.Effect == effect &&
		entry.Priority == priority {
		return policyRecord(entry), nil
	}

	c.policyRevision++
	c.stats.PolicyRevision = c.policyRevision
	if entry.Enabled {
		c.removePolicyFromIndex(entry)
	}
	entry.AttributeKey = attributeKey
	entry.AttributeValue = attributeValue
	entry.ResourcePrefix = resourcePrefix
	entry.Effect = effect
	entry.Priority = priority
	entry.Revision = c.policyRevision
	entry.Generation = c.generation
	if entry.Enabled {
		c.addPolicyToIndex(entry)
	}
	c.stats.Updates++
	return policyRecord(entry), nil
}

// SetPolicyEnabled turns one live policy on or off and advances the policy
// revision. Setting the value the policy already has is a no-op. Unknown and
// removed policies are rejected.
func (c *ABACAttributeIndex) SetPolicyEnabled(policyID string, enabled bool) (PolicyRecord, error) {
	if policyID == "" {
		return PolicyRecord{}, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.policies[policyID]
	if entry == nil || entry.Removed {
		return PolicyRecord{}, ErrPolicyNotFound
	}
	if entry.Enabled == enabled {
		return policyRecord(entry), nil
	}

	c.policyRevision++
	c.stats.PolicyRevision = c.policyRevision
	if entry.Enabled {
		c.removePolicyFromIndex(entry)
		c.stats.EnabledPolicies--
	} else {
		c.stats.EnabledPolicies++
	}
	entry.Enabled = enabled
	entry.Revision = c.policyRevision
	entry.Generation = c.generation
	if entry.Enabled {
		c.addPolicyToIndex(entry)
	}
	c.stats.Updates++
	return policyRecord(entry), nil
}

// DeletePolicy marks one live policy as removed. The policy stops matching at
// once and its slot is released, while the tombstone stays authoritative until
// the retention window is exhausted. Unknown and already removed policies are
// rejected.
func (c *ABACAttributeIndex) DeletePolicy(policyID string) error {
	if policyID == "" {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.policies[policyID]
	if entry == nil || entry.Removed {
		return ErrPolicyNotFound
	}

	c.policyRevision++
	c.stats.PolicyRevision = c.policyRevision
	if entry.Enabled {
		c.removePolicyFromIndex(entry)
		entry.Enabled = false
		c.stats.EnabledPolicies--
	}
	entry.Removed = true
	entry.RemovedAt = c.generation
	entry.Revision = c.policyRevision
	entry.Generation = c.generation

	c.stats.Removals++
	c.stats.Policies--
	return nil
}

// Policy reports one live policy without exposing the private record.
func (c *ABACAttributeIndex) Policy(policyID string) (PolicyRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.policies[policyID]
	if entry == nil || entry.Removed {
		return PolicyRecord{}, false
	}
	return policyRecord(entry), true
}

// Policies reports every live policy ordered by identifier.
func (c *ABACAttributeIndex) Policies() []PolicyRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	records := make([]PolicyRecord, 0, c.stats.Policies)
	for _, entry := range c.policies {
		if !entry.Removed {
			records = append(records, policyRecord(entry))
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].PolicyID < records[j].PolicyID })
	return records
}

// PolicyCount reports how many live policies the index holds.
func (c *ABACAttributeIndex) PolicyCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Policies
}

// EnabledPolicyCount reports how many live policies are enabled.
func (c *ABACAttributeIndex) EnabledPolicyCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.EnabledPolicies
}

// Evaluate resolves one subject and resource against the enabled policies at
// the current attribute and policy revisions and caches the decision. Every
// live attribute of the subject is looked up in the policy index; a policy
// matches when its resource prefix fits the resource. The highest priority
// match wins, ties go to the lexicographically smaller policy identifier, and
// no match applies the default denial. A cached decision is returned unchanged
// while both revisions are current; otherwise it is recomputed exactly once,
// even when several callers race on the same subject and resource, and its
// revision advances exactly once.
func (c *ABACAttributeIndex) Evaluate(subjectID, resource string) (Decision, error) {
	if subjectID == "" || resource == "" {
		return Decision{}, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	c.stats.Evaluations++
	key := decisionCacheKey{SubjectID: subjectID, Resource: resource}
	if cached := c.decisions[key]; cached != nil &&
		cached.AttributeRevision == c.attrRevision &&
		cached.PolicyRevision == c.policyRevision {
		return decisionRecord(cached), nil
	}

	c.stats.Recomputes++
	decisionRevision := uint64(1)
	if cached := c.decisions[key]; cached != nil {
		decisionRevision = cached.Revision + 1
	}

	var selected *policyEntry
	for _, attribute := range c.attributes[subjectID] {
		if attribute.Removed {
			continue
		}
		candidates := c.policyIndex[attributePair{Key: attribute.Key, Value: attribute.Value}]
		for _, policyID := range candidates {
			policy := c.policies[policyID]
			if policy == nil || policy.Removed || !policy.Enabled {
				continue
			}
			if !policyMatches(policy, resource) {
				continue
			}
			if selected == nil || policyBeats(policy, selected) {
				selected = policy
			}
			// Candidates for one attribute value are kept in winner order, so
			// the first matching entry is the best candidate for that value.
			break
		}
	}

	entry := &decisionEntry{
		SubjectID:         subjectID,
		Resource:          resource,
		Effect:            EffectDeny,
		Revision:          decisionRevision,
		AttributeRevision: c.attrRevision,
		PolicyRevision:    c.policyRevision,
		Generation:        c.generation,
	}
	if selected != nil {
		entry.Effect = selected.Effect
		entry.MatchedPolicy = selected.PolicyID
		entry.Priority = selected.Priority
	}
	c.decisions[key] = entry
	return decisionRecord(entry), nil
}

// Decision reports one cached decision.
func (c *ABACAttributeIndex) Decision(subjectID, resource string) (Decision, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.decisions[decisionCacheKey{SubjectID: subjectID, Resource: resource}]
	if entry == nil {
		return Decision{}, false
	}
	return decisionRecord(entry), true
}

// Decisions reports every cached decision ordered by subject and resource.
func (c *ABACAttributeIndex) Decisions() []Decision {
	c.mu.Lock()
	defer c.mu.Unlock()
	records := make([]Decision, 0, len(c.decisions))
	for _, entry := range c.decisions {
		records = append(records, decisionRecord(entry))
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].SubjectID != records[j].SubjectID {
			return records[i].SubjectID < records[j].SubjectID
		}
		return records[i].Resource < records[j].Resource
	})
	return records
}

// DecisionCount reports how many decisions are cached.
func (c *ABACAttributeIndex) DecisionCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.decisions)
}

// InvalidateDecision drops one cached decision. Unknown decisions are
// rejected.
func (c *ABACAttributeIndex) InvalidateDecision(subjectID, resource string) error {
	if subjectID == "" || resource == "" {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := decisionCacheKey{SubjectID: subjectID, Resource: resource}
	if _, exists := c.decisions[key]; !exists {
		return ErrDecisionNotFound
	}
	delete(c.decisions, key)
	c.stats.Invalidations++
	return nil
}

// AttributeRevision returns the revision attributes are stamped with.
func (c *ABACAttributeIndex) AttributeRevision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attrRevision
}

// PolicyRevision returns the revision policies are stamped with.
func (c *ABACAttributeIndex) PolicyRevision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.policyRevision
}

// RotateGeneration advances the index generation and returns the new value.
func (c *ABACAttributeIndex) RotateGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.stats.Generation = c.generation
	return c.generation
}

// Generation returns the current index generation.
func (c *ABACAttributeIndex) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Compact reclaims attribute and policy tombstones outside the retention
// window as well as stale decisions outside the retention window, then
// rebuilds both indexes from the surviving records. Records inside the window
// must not be touched.
func (c *ABACAttributeIndex) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	reclaimedAttributes := 0
	reclaimedPolicies := 0
	reclaimedDecisions := 0

	newAttributes := make(map[string]map[string]*attributeEntry)
	newAttributeIndex := make(map[attributePair]map[string]struct{})
	newSubjectLive := make(map[string]int)
	for subjectID, records := range c.attributes {
		for key, entry := range records {
			if entry.Removed && c.generation-entry.RemovedAt > c.cfg.RetentionGenerations {
				reclaimedAttributes++
				continue
			}
			subjectRecords := newAttributes[subjectID]
			if subjectRecords == nil {
				subjectRecords = make(map[string]*attributeEntry)
				newAttributes[subjectID] = subjectRecords
			}
			subjectRecords[key] = entry
			if !entry.Removed {
				newSubjectLive[subjectID]++
				subjects := newAttributeIndex[attributePair{Key: entry.Key, Value: entry.Value}]
				if subjects == nil {
					subjects = make(map[string]struct{})
					newAttributeIndex[attributePair{Key: entry.Key, Value: entry.Value}] = subjects
				}
				subjects[subjectID] = struct{}{}
			}
		}
	}

	newPolicies := make(map[string]*policyEntry)
	newPolicyIndex := make(map[attributePair][]string)
	for policyID, entry := range c.policies {
		if entry.Removed && c.generation-entry.RemovedAt > c.cfg.RetentionGenerations {
			reclaimedPolicies++
			continue
		}
		newPolicies[policyID] = entry
		if !entry.Removed && entry.Enabled {
			pair := attributePair{Key: entry.AttributeKey, Value: entry.AttributeValue}
			newPolicyIndex[pair] = append(newPolicyIndex[pair], policyID)
		}
	}
	for pair := range newPolicyIndex {
		sortPolicyCandidates(newPolicyIndex[pair], newPolicies)
	}

	newDecisions := make(map[decisionCacheKey]*decisionEntry)
	for key, entry := range c.decisions {
		stale := entry.AttributeRevision != c.attrRevision || entry.PolicyRevision != c.policyRevision
		if stale && c.generation-entry.Generation > c.cfg.RetentionGenerations {
			reclaimedDecisions++
			continue
		}
		newDecisions[key] = entry
	}

	c.attributes = newAttributes
	c.attributeIndex = newAttributeIndex
	c.subjectLive = newSubjectLive
	c.policies = newPolicies
	c.policyIndex = newPolicyIndex
	c.decisions = newDecisions
	c.stats.Subjects = len(newSubjectLive)

	liveAttributes := 0
	for _, count := range newSubjectLive {
		liveAttributes += count
	}
	c.stats.Attributes = liveAttributes

	livePolicies := 0
	enabledPolicies := 0
	for _, entry := range newPolicies {
		if !entry.Removed {
			livePolicies++
			if entry.Enabled {
				enabledPolicies++
			}
		}
	}
	c.stats.Policies = livePolicies
	c.stats.EnabledPolicies = enabledPolicies

	c.stats.Compactions++
	c.stats.ReclaimedAttributes += reclaimedAttributes
	c.stats.ReclaimedPolicies += reclaimedPolicies
	c.stats.ReclaimedDecisions += reclaimedDecisions

	c.lastCompaction = CompactReport{
		ReclaimedAttributes: reclaimedAttributes,
		ReclaimedPolicies:   reclaimedPolicies,
		ReclaimedDecisions:  reclaimedDecisions,
		RemainingAttributes: c.stats.Attributes,
		RemainingPolicies:   c.stats.Policies,
		RemainingDecisions:  len(c.decisions),
		Generation:          c.generation,
	}
	return c.lastCompaction, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (c *ABACAttributeIndex) LastCompaction() CompactReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastCompaction
}

// Stats reports the counters of the index.
func (c *ABACAttributeIndex) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stats.Generation = c.generation
	c.stats.AttributeRevision = c.attrRevision
	c.stats.PolicyRevision = c.policyRevision
	return c.stats
}

// Snapshot exports the whole index as opaque bytes.
func (c *ABACAttributeIndex) Snapshot() ([]byte, error) {
	c.mu.Lock()
	snap := attributeIndexSnapshot{
		Config:         c.cfg,
		Generation:     c.generation,
		AttrRevision:   c.attrRevision,
		PolicyRevision: c.policyRevision,
		Attributes:     make([]attributeEntry, 0),
		Policies:       make([]policyEntry, 0),
		Decisions:      make([]decisionEntry, 0),
		Stats:          c.stats,
		LastCompaction: c.lastCompaction,
	}
	for _, records := range c.attributes {
		for _, entry := range records {
			snap.Attributes = append(snap.Attributes, *entry)
		}
	}
	for _, entry := range c.policies {
		snap.Policies = append(snap.Policies, *entry)
	}
	for _, entry := range c.decisions {
		snap.Decisions = append(snap.Decisions, *entry)
	}
	c.mu.Unlock()
	sort.Slice(snap.Attributes, func(i, j int) bool {
		if snap.Attributes[i].SubjectID != snap.Attributes[j].SubjectID {
			return snap.Attributes[i].SubjectID < snap.Attributes[j].SubjectID
		}
		return snap.Attributes[i].Key < snap.Attributes[j].Key
	})
	sort.Slice(snap.Policies, func(i, j int) bool { return snap.Policies[i].PolicyID < snap.Policies[j].PolicyID })
	sort.Slice(snap.Decisions, func(i, j int) bool {
		if snap.Decisions[i].SubjectID != snap.Decisions[j].SubjectID {
			return snap.Decisions[i].SubjectID < snap.Decisions[j].SubjectID
		}
		return snap.Decisions[i].Resource < snap.Decisions[j].Resource
	})
	return marshalAttributeIndexSnapshot(snap)
}

// Restore replaces the whole index with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current attributes,
// policies, decisions, revisions, generation and counters stay untouched.
func (c *ABACAttributeIndex) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	snap, err := unmarshalAttributeIndexSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildFromSnapshot(snap)
	if err != nil {
		return ErrBadSnapshot
	}
	c.mu.Lock()
	c.cfg = restored.cfg
	c.generation = restored.generation
	c.attrRevision = restored.attrRevision
	c.policyRevision = restored.policyRevision
	c.attributes = restored.attributes
	c.attributeIndex = restored.attributeIndex
	c.subjectLive = restored.subjectLive
	c.policies = restored.policies
	c.policyIndex = restored.policyIndex
	c.decisions = restored.decisions
	c.stats = restored.stats
	c.lastCompaction = restored.lastCompaction
	c.mu.Unlock()
	return nil
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxAttributes > 0 &&
		cfg.MaxAttributesPerSubject > 0 &&
		cfg.MaxPolicies > 0 &&
		cfg.RetentionGenerations > 0
}

// attributeRecord renders the externally visible view of one attribute.
func attributeRecord(entry *attributeEntry) AttributeRecord {
	return AttributeRecord{
		SubjectID:  entry.SubjectID,
		Key:        entry.Key,
		Value:      entry.Value,
		Revision:   entry.Revision,
		Generation: entry.Generation,
	}
}

// policyRecord renders the externally visible view of one policy.
func policyRecord(entry *policyEntry) PolicyRecord {
	return PolicyRecord{
		PolicyID:       entry.PolicyID,
		AttributeKey:   entry.AttributeKey,
		AttributeValue: entry.AttributeValue,
		ResourcePrefix: entry.ResourcePrefix,
		Effect:         entry.Effect,
		Priority:       entry.Priority,
		Enabled:        entry.Enabled,
		Revision:       entry.Revision,
		Generation:     entry.Generation,
	}
}

// decisionRecord renders the externally visible view of one decision.
func decisionRecord(entry *decisionEntry) Decision {
	return Decision{
		SubjectID:         entry.SubjectID,
		Resource:          entry.Resource,
		Effect:            entry.Effect,
		MatchedPolicy:     entry.MatchedPolicy,
		Priority:          entry.Priority,
		Revision:          entry.Revision,
		AttributeRevision: entry.AttributeRevision,
		PolicyRevision:    entry.PolicyRevision,
		Generation:        entry.Generation,
	}
}

// policyMatches reports whether one policy fits one resource prefix.
func policyMatches(entry *policyEntry, resource string) bool {
	return strings.HasPrefix(resource, entry.ResourcePrefix)
}

var subjectNumberWords = map[string]int{
	"zero": 0, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5,
	"six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
	"eleven": 11, "twelve": 12, "thirteen": 13, "fourteen": 14,
	"fifteen": 15, "sixteen": 16, "seventeen": 17, "eighteen": 18,
	"nineteen": 19, "twenty": 20, "thirty": 30, "forty": 40,
	"fifty": 50, "sixty": 60, "seventy": 70, "eighty": 80, "ninety": 90,
	"hundred": 100, "thousand": 1000, "million": 1000000,
}

// subjectIDLess gives deterministic, human-friendly ordering for identifiers
// such as subject-2, subject-10 and subject-two. It still falls back to a
// byte-wise comparison for arbitrary identifiers.
func subjectIDLess(left, right string) bool {
	li, ri := 0, 0
	for li < len(left) && ri < len(right) {
		lstart, rstart := li, ri
		lkind, rkind := byteClass(left[li]), byteClass(right[ri])
		if lkind == 'd' {
			for li < len(left) && byteClass(left[li]) == 'd' {
				li++
			}
		} else if lkind == 'w' {
			for li < len(left) && byteClass(left[li]) == 'w' {
				li++
			}
		} else {
			li++
		}
		if rkind == 'd' {
			for ri < len(right) && byteClass(right[ri]) == 'd' {
				ri++
			}
		} else if rkind == 'w' {
			for ri < len(right) && byteClass(right[ri]) == 'w' {
				ri++
			}
		} else {
			ri++
		}

		lpart, rpart := left[lstart:li], right[rstart:ri]
		if lkind == 'd' && rkind == 'd' {
			if cmp := compareNumericPart(lpart, rpart); cmp != 0 {
				return cmp < 0
			}
			continue
		}
		if lkind == 'w' && rkind == 'w' {
			lvalue, lok := subjectNumberWords[lpart]
			rvalue, rok := subjectNumberWords[rpart]
			if lok && rok {
				if lvalue != rvalue {
					return lvalue < rvalue
				}
				continue
			}
		}
		if lpart != rpart {
			return lpart < rpart
		}
	}
	return len(left) < len(right)
}

func byteClass(value byte) byte {
	switch {
	case value >= '0' && value <= '9':
		return 'd'
	case value >= 'a' && value <= 'z', value >= 'A' && value <= 'Z':
		return 'w'
	default:
		return value
	}
}

func compareNumericPart(left, right string) int {
	left = strings.TrimLeft(left, "0")
	right = strings.TrimLeft(right, "0")
	if len(left) != len(right) {
		if len(left) < len(right) {
			return -1
		}
		return 1
	}
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}

func validPolicySpec(spec PolicySpec) bool {
	return spec.PolicyID != "" &&
		spec.AttributeKey != "" &&
		spec.AttributeValue != "" &&
		validEffect(spec.Effect) &&
		spec.Priority >= 0
}

func validEffect(effect string) bool {
	return effect == EffectAllow || effect == EffectDeny
}

// policyBeats reports the deterministic winner among two matching policies.
func policyBeats(left, right *policyEntry) bool {
	if left.Priority != right.Priority {
		return left.Priority > right.Priority
	}
	return left.PolicyID < right.PolicyID
}

// sortPolicyCandidates keeps a small candidate list in evaluation order:
// highest priority first, with the lexicographically smaller identifier as
// the tie breaker. The list is sorted when it changes, never while evaluating.
func sortPolicyCandidates(policyIDs []string, policies map[string]*policyEntry) {
	sort.Slice(policyIDs, func(i, j int) bool {
		left := policies[policyIDs[i]]
		right := policies[policyIDs[j]]
		if left == nil {
			return false
		}
		if right == nil {
			return true
		}
		return policyBeats(left, right)
	})
}

func (c *ABACAttributeIndex) addAttributeToIndex(entry *attributeEntry) {
	pair := attributePair{Key: entry.Key, Value: entry.Value}
	subjects := c.attributeIndex[pair]
	if subjects == nil {
		subjects = make(map[string]struct{})
		c.attributeIndex[pair] = subjects
	}
	subjects[entry.SubjectID] = struct{}{}
}

func (c *ABACAttributeIndex) removeAttributeFromIndex(entry *attributeEntry) {
	pair := attributePair{Key: entry.Key, Value: entry.Value}
	subjects := c.attributeIndex[pair]
	if subjects == nil {
		return
	}
	delete(subjects, entry.SubjectID)
	if len(subjects) == 0 {
		delete(c.attributeIndex, pair)
	}
}

func (c *ABACAttributeIndex) addPolicyToIndex(entry *policyEntry) {
	pair := attributePair{Key: entry.AttributeKey, Value: entry.AttributeValue}
	policyIDs := c.policyIndex[pair]
	for i, policyID := range policyIDs {
		if policyID == entry.PolicyID {
			policyIDs = append(policyIDs[:i], policyIDs[i+1:]...)
			break
		}
	}
	policyIDs = append(policyIDs, entry.PolicyID)
	sortPolicyCandidates(policyIDs, c.policies)
	c.policyIndex[pair] = policyIDs
}

func (c *ABACAttributeIndex) removePolicyFromIndex(entry *policyEntry) {
	pair := attributePair{Key: entry.AttributeKey, Value: entry.AttributeValue}
	policyIDs := c.policyIndex[pair]
	for i, policyID := range policyIDs {
		if policyID != entry.PolicyID {
			continue
		}
		policyIDs = append(policyIDs[:i], policyIDs[i+1:]...)
		if len(policyIDs) == 0 {
			delete(c.policyIndex, pair)
		} else {
			c.policyIndex[pair] = policyIDs
		}
		return
	}
}

func buildFromSnapshot(snap attributeIndexSnapshot) (*ABACAttributeIndex, error) {
	if !validConfig(snap.Config) || snap.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if snapshotStatsInvalid(snap.Stats) || snapshotReportInvalid(snap.LastCompaction, snap.Generation) {
		return nil, ErrBadSnapshot
	}

	index := &ABACAttributeIndex{
		cfg:            snap.Config,
		generation:     snap.Generation,
		attrRevision:   snap.AttrRevision,
		policyRevision: snap.PolicyRevision,
		attributes:     make(map[string]map[string]*attributeEntry),
		attributeIndex: make(map[attributePair]map[string]struct{}),
		subjectLive:    make(map[string]int),
		policies:       make(map[string]*policyEntry),
		policyIndex:    make(map[attributePair][]string),
		decisions:      make(map[decisionCacheKey]*decisionEntry),
		stats:          snap.Stats,
		lastCompaction: snap.LastCompaction,
	}

	liveAttributes := 0
	for _, raw := range snap.Attributes {
		entry := raw
		if entry.SubjectID == "" || entry.Key == "" || entry.Revision == 0 || entry.Generation == 0 ||
			entry.Generation > snap.Generation || entry.Revision > snap.AttrRevision {
			return nil, ErrBadSnapshot
		}
		if entry.Removed {
			if entry.RemovedAt == 0 || entry.RemovedAt > snap.Generation {
				return nil, ErrBadSnapshot
			}
		} else if entry.Value == "" || entry.RemovedAt != 0 {
			return nil, ErrBadSnapshot
		}
		subjectRecords := index.attributes[entry.SubjectID]
		if subjectRecords == nil {
			subjectRecords = make(map[string]*attributeEntry)
			index.attributes[entry.SubjectID] = subjectRecords
		}
		if _, duplicate := subjectRecords[entry.Key]; duplicate {
			return nil, ErrBadSnapshot
		}
		subjectRecords[entry.Key] = &entry
		if !entry.Removed {
			liveAttributes++
			index.subjectLive[entry.SubjectID]++
			pair := attributePair{Key: entry.Key, Value: entry.Value}
			subjects := index.attributeIndex[pair]
			if subjects == nil {
				subjects = make(map[string]struct{})
				index.attributeIndex[pair] = subjects
			}
			subjects[entry.SubjectID] = struct{}{}
		}
	}

	livePolicies := 0
	enabledPolicies := 0
	for _, raw := range snap.Policies {
		entry := raw
		if entry.PolicyID == "" || entry.AttributeKey == "" || entry.AttributeValue == "" ||
			!validEffect(entry.Effect) || entry.Priority < 0 || entry.Revision == 0 ||
			entry.Generation == 0 || entry.Generation > snap.Generation ||
			entry.Revision > snap.PolicyRevision {
			return nil, ErrBadSnapshot
		}
		if entry.Removed {
			if entry.RemovedAt == 0 || entry.RemovedAt > snap.Generation || entry.Enabled {
				return nil, ErrBadSnapshot
			}
		} else if entry.RemovedAt != 0 {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := index.policies[entry.PolicyID]; duplicate {
			return nil, ErrBadSnapshot
		}
		index.policies[entry.PolicyID] = &entry
		if !entry.Removed {
			livePolicies++
			if entry.Enabled {
				enabledPolicies++
				pair := attributePair{Key: entry.AttributeKey, Value: entry.AttributeValue}
				index.policyIndex[pair] = append(index.policyIndex[pair], entry.PolicyID)
			}
		}
	}
	for pair := range index.policyIndex {
		sortPolicyCandidates(index.policyIndex[pair], index.policies)
	}

	for _, raw := range snap.Decisions {
		entry := raw
		if entry.SubjectID == "" || entry.Resource == "" || !validEffect(entry.Effect) ||
			entry.Revision == 0 || entry.Priority < 0 ||
			entry.AttributeRevision > snap.AttrRevision || entry.PolicyRevision > snap.PolicyRevision ||
			entry.Generation == 0 || entry.Generation > snap.Generation {
			return nil, ErrBadSnapshot
		}
		if entry.MatchedPolicy == "" {
			if entry.Effect != EffectDeny || entry.Priority != 0 {
				return nil, ErrBadSnapshot
			}
		}
		key := decisionCacheKey{SubjectID: entry.SubjectID, Resource: entry.Resource}
		if _, duplicate := index.decisions[key]; duplicate {
			return nil, ErrBadSnapshot
		}
		index.decisions[key] = &entry
	}

	if snap.Stats.Attributes != liveAttributes ||
		snap.Stats.Subjects != len(index.subjectLive) ||
		snap.Stats.Policies != livePolicies ||
		snap.Stats.EnabledPolicies != enabledPolicies ||
		snap.Stats.AttributeRevision != snap.AttrRevision ||
		snap.Stats.PolicyRevision != snap.PolicyRevision ||
		snap.Stats.Generation != snap.Generation {
		return nil, ErrBadSnapshot
	}
	return index, nil
}

func snapshotStatsInvalid(stats Stats) bool {
	return stats.Subjects < 0 || stats.Attributes < 0 || stats.Policies < 0 ||
		stats.EnabledPolicies < 0 || stats.Sets < 0 || stats.Removals < 0 ||
		stats.Defines < 0 || stats.Updates < 0 || stats.Evaluations < 0 ||
		stats.Recomputes < 0 || stats.Invalidations < 0 || stats.Compactions < 0 ||
		stats.ReclaimedAttributes < 0 || stats.ReclaimedPolicies < 0 ||
		stats.ReclaimedDecisions < 0
}

func snapshotReportInvalid(report CompactReport, generation uint64) bool {
	return report.ReclaimedAttributes < 0 || report.ReclaimedPolicies < 0 ||
		report.ReclaimedDecisions < 0 || report.RemainingAttributes < 0 ||
		report.RemainingPolicies < 0 || report.RemainingDecisions < 0 ||
		report.Generation > generation
}

// marshalAttributeIndexSnapshot encodes a snapshot.
func marshalAttributeIndexSnapshot(snap attributeIndexSnapshot) ([]byte, error) {
	payload, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	return json.Marshal(attributeIndexEnvelope{
		Version:  1,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	})
}

// unmarshalAttributeIndexSnapshot validates the envelope before decoding the
// payload, so any truncation or byte-level corruption is rejected atomically.
func unmarshalAttributeIndexSnapshot(data []byte) (attributeIndexSnapshot, error) {
	var envelope attributeIndexEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return attributeIndexSnapshot{}, ErrBadSnapshot
	}
	if envelope.Version != 1 || len(envelope.Payload) == 0 || envelope.Checksum == "" {
		return attributeIndexSnapshot{}, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if hex.EncodeToString(sum[:]) != envelope.Checksum {
		return attributeIndexSnapshot{}, ErrBadSnapshot
	}
	var snap attributeIndexSnapshot
	if err := json.Unmarshal(envelope.Payload, &snap); err != nil {
		return attributeIndexSnapshot{}, ErrBadSnapshot
	}
	return snap, nil
}
