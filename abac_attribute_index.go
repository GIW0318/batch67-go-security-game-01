package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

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
	attributeIndex map[string]map[string]bool
	policies       map[string]*policyEntry
	policyIndex    map[string]map[string]bool
	decisions      map[string]*decisionEntry
	stats          Stats
	lastCompaction CompactReport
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

// NewABACAttributeIndex builds an empty attribute index with the given bounds.
func NewABACAttributeIndex(cfg Config) *ABACAttributeIndex {
	return &ABACAttributeIndex{
		cfg:            cfg,
		generation:     1,
		attributes:     make(map[string]map[string]*attributeEntry),
		attributeIndex: make(map[string]map[string]bool),
		policies:       make(map[string]*policyEntry),
		policyIndex:    make(map[string]map[string]bool),
		decisions:      make(map[string]*decisionEntry),
	}
}

// Config returns the bounds the index was built with.
func (c *ABACAttributeIndex) Config() Config {
	return c.cfg
}

// Configure replaces the bounds of the index. A degenerate configuration is
// rejected without changing the index or its existing records. A new bound
// below the current usage never evicts a record.
func (c *ABACAttributeIndex) Configure(cfg Config) error {
	return errNotImplemented
}

// SetAttribute creates or replaces one subject attribute at the current
// generation. Setting the value the attribute already has is a no-op and does
// not advance the attribute revision. Empty fields, a subject over its
// attribute budget and a full attribute table are rejected.
func (c *ABACAttributeIndex) SetAttribute(subjectID, key, value string) (AttributeRecord, error) {
	return AttributeRecord{}, errNotImplemented
}

// DeleteAttribute removes one live attribute. The record stays as a tombstone
// until the retention window is exhausted. Unknown attributes are rejected.
func (c *ABACAttributeIndex) DeleteAttribute(subjectID, key string) error {
	return errNotImplemented
}

// Attribute reports one live attribute.
func (c *ABACAttributeIndex) Attribute(subjectID, key string) (AttributeRecord, bool) {
	return AttributeRecord{}, false
}

// Attributes reports every live attribute of one subject ordered by key.
func (c *ABACAttributeIndex) Attributes(subjectID string) []AttributeRecord {
	return nil
}

// AttributeCount reports how many live attributes one subject holds.
func (c *ABACAttributeIndex) AttributeCount(subjectID string) int {
	return 0
}

// SubjectsByAttribute reports every subject that carries one exact attribute
// value, ordered by subject identifier.
func (c *ABACAttributeIndex) SubjectsByAttribute(key, value string) []string {
	return nil
}

// SubjectCount reports how many subjects carry at least one live attribute.
func (c *ABACAttributeIndex) SubjectCount() int {
	return 0
}

// DefinePolicy installs one enabled policy at the current generation. Empty
// identifiers, an effect other than allow or deny, a negative priority, a
// duplicate policy identifier and a full policy table are rejected.
func (c *ABACAttributeIndex) DefinePolicy(spec PolicySpec) (PolicyRecord, error) {
	return PolicyRecord{}, errNotImplemented
}

// UpdatePolicy replaces the match configuration of one live policy and
// advances the policy revision. An update with the configuration the policy
// already has is a no-op. Unknown and removed policies are rejected.
func (c *ABACAttributeIndex) UpdatePolicy(policyID, attributeKey, attributeValue, resourcePrefix, effect string, priority int) (PolicyRecord, error) {
	return PolicyRecord{}, errNotImplemented
}

// SetPolicyEnabled turns one live policy on or off and advances the policy
// revision. Setting the value the policy already has is a no-op. Unknown and
// removed policies are rejected.
func (c *ABACAttributeIndex) SetPolicyEnabled(policyID string, enabled bool) (PolicyRecord, error) {
	return PolicyRecord{}, errNotImplemented
}

// DeletePolicy marks one live policy as removed. The policy stops matching at
// once and its slot is released, while the tombstone stays authoritative until
// the retention window is exhausted. Unknown and already removed policies are
// rejected.
func (c *ABACAttributeIndex) DeletePolicy(policyID string) error {
	return errNotImplemented
}

// Policy reports one live policy without exposing the private record.
func (c *ABACAttributeIndex) Policy(policyID string) (PolicyRecord, bool) {
	return PolicyRecord{}, false
}

// Policies reports every live policy ordered by identifier.
func (c *ABACAttributeIndex) Policies() []PolicyRecord {
	return nil
}

// PolicyCount reports how many live policies the index holds.
func (c *ABACAttributeIndex) PolicyCount() int {
	return 0
}

// EnabledPolicyCount reports how many live policies are enabled.
func (c *ABACAttributeIndex) EnabledPolicyCount() int {
	return 0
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
	return Decision{}, errNotImplemented
}

// Decision reports one cached decision.
func (c *ABACAttributeIndex) Decision(subjectID, resource string) (Decision, bool) {
	return Decision{}, false
}

// Decisions reports every cached decision ordered by subject and resource.
func (c *ABACAttributeIndex) Decisions() []Decision {
	return nil
}

// DecisionCount reports how many decisions are cached.
func (c *ABACAttributeIndex) DecisionCount() int {
	return 0
}

// InvalidateDecision drops one cached decision. Unknown decisions are
// rejected.
func (c *ABACAttributeIndex) InvalidateDecision(subjectID, resource string) error {
	return errNotImplemented
}

// AttributeRevision returns the revision attributes are stamped with.
func (c *ABACAttributeIndex) AttributeRevision() uint64 {
	return 0
}

// PolicyRevision returns the revision policies are stamped with.
func (c *ABACAttributeIndex) PolicyRevision() uint64 {
	return 0
}

// RotateGeneration advances the index generation and returns the new value.
func (c *ABACAttributeIndex) RotateGeneration() uint64 {
	return 0
}

// Generation returns the current index generation.
func (c *ABACAttributeIndex) Generation() uint64 {
	return 0
}

// Compact reclaims attribute and policy tombstones outside the retention
// window as well as stale decisions outside the retention window, then
// rebuilds both indexes from the surviving records. Records inside the window
// must not be touched.
func (c *ABACAttributeIndex) Compact() (CompactReport, error) {
	return CompactReport{}, errNotImplemented
}

// LastCompaction reports the outcome of the latest compaction pass.
func (c *ABACAttributeIndex) LastCompaction() CompactReport {
	return CompactReport{}
}

// Stats reports the counters of the index.
func (c *ABACAttributeIndex) Stats() Stats {
	return c.stats
}

// Snapshot exports the whole index as opaque bytes.
func (c *ABACAttributeIndex) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole index with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current attributes,
// policies, decisions, revisions, generation and counters stay untouched.
func (c *ABACAttributeIndex) Restore(data []byte) error {
	return errNotImplemented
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

// attributeIndexKey renders the composite key used by the attribute index.
func attributeIndexKey(key, value string) string {
	return key + "\x1f" + value
}

// decisionKey renders the composite key used by the decision cache.
func decisionKey(subjectID, resource string) string {
	return subjectID + "\x1f" + resource
}

// policyMatches reports whether one policy fits one resource prefix.
func policyMatches(entry *policyEntry, resource string) bool {
	return strings.HasPrefix(resource, entry.ResourcePrefix)
}

// sortedPolicyIDs returns the sorted keys of a policy identifier set.
func sortedPolicyIDs(values map[string]bool) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// marshalAttributeIndexSnapshot encodes a snapshot.
func marshalAttributeIndexSnapshot(snap attributeIndexSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
