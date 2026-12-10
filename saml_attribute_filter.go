package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
)

// Errors reported while registering rules, filtering assertions and auditing
// the rule index.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrRuleExists      = errors.New("rule already registered")
	ErrRuleMissing     = errors.New("rule not found")
	ErrRuleLimit       = errors.New("rule limit reached")
	ErrAttributeLimit  = errors.New("attribute rule limit reached")
	ErrRuleConflict    = errors.New("rule priority already taken")
	ErrAssertionSeen   = errors.New("assertion already filtered")
	ErrDecisionLimit   = errors.New("decision limit reached")
	ErrSubjectLimit    = errors.New("subject decision limit reached")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Rule effects kept by the filter.
const (
	RuleAllow = "allow"
	RuleDeny  = "deny"
)

const (
	snapshotVersion        = 1
	maxAuditEntriesPerPass = 32
	decisionIDPrefix       = "saml-decision-"
)

// priorityKey identifies the unique priority slot of one attribute.
type priorityKey struct {
	attribute string
	priority  int
}

// attributeValueKey identifies one exact attribute/value pair.
type attributeValueKey struct {
	attribute string
	value     string
}

// SAMLFilterConfig bounds one SAML attribute filter.
type SAMLFilterConfig struct {
	MaxRules             int // rules the filter may hold
	MaxRulesPerAttribute int // rules one attribute may hold
	MaxValuesPerRule     int // values one rule may carry
	MaxAttributes        int // attributes one assertion may carry
	MaxDecisions         int // decision records
	MaxPerSubject        int // decision records one subject may hold
	AuditBudget          int // attribute index entries inspected by one audit pass
}

// RuleSpec asks to register one attribute filter rule. A smaller priority
// number wins over a larger one and each priority is unique per attribute.
type RuleSpec struct {
	RuleID    string
	Attribute string
	Values    []string
	Effect    string
	Priority  int
}

// Rule is the visible definition of one attribute filter rule.
type Rule struct {
	RuleID     string
	Attribute  string
	Values     []string
	Effect     string
	Priority   int
	Version    uint64
	Sequence   uint64
	Generation uint64
}

// AttributeValue is one attribute name and value carried by an assertion.
type AttributeValue struct {
	Name  string
	Value string
}

// AssertionSpec asks to filter one assertion.
type AssertionSpec struct {
	AssertionID string
	SubjectID   string
	Attributes  []AttributeValue
}

// Decision is the visible result of filtering one assertion. Allowed, Denied
// and Dropped count attribute values; an assertion is accepted only when every
// value is matched by an allow rule.
type Decision struct {
	DecisionID  string
	AssertionID string
	SubjectID   string
	Attributes  int
	Matched     int
	Allowed     int
	Denied      int
	Dropped     int
	Accepted    bool
	Sequence    uint64
	Generation  uint64
}

// AttributeSummary aggregates the rule index entry of one attribute.
type AttributeSummary struct {
	Attribute  string
	Rules      int
	Allow      int
	Deny       int
	Generation uint64
}

// AuditReport is the outcome of one bounded attribute index pass.
type AuditReport struct {
	Examined   int
	Repaired   int
	Retained   int
	BudgetLeft int
	Generation uint64
}

// FilterStats counts the activity of one attribute filter.
type FilterStats struct {
	Rules           int
	Attributes      int
	Decisions       int
	Accepted        int
	DeniedDecisions int
	AllowedValues   int
	DroppedValues   int
	Registered      int64
	Revised         int64
	Filters         int64
	Rotations       int64
	Repaired        int64
	Rejected        int64
	Generation      uint64
}

// attributeRecord is one attribute index entry plus its private rule order.
type attributeRecord struct {
	attribute string
	ruleIDs   []string
	gen       uint64
}

// subjectRecord is the private decision index of one subject.
type subjectRecord struct {
	assertionIDs []string
	gen          uint64
}

// SAMLAttributeFilter arbitrates attribute rules, assertion decisions and the
// attribute and subject indexes over one shared generation and audit budget.
type SAMLAttributeFilter struct {
	cfg SAMLFilterConfig

	mu             sync.RWMutex
	generation     uint64
	sequence       uint64
	cursor         int
	rules          map[string]*Rule
	ruleIDs        []string
	attributes     map[string]*attributeRecord
	attrIDs        []string
	priorityOwners map[priorityKey]struct{}
	valueOwners    map[attributeValueKey]*Rule
	decisions      map[string]*Decision
	decisionIDs    []string
	subjects       map[string]*subjectRecord
	subjectIDs     []string
	lastAudit      AuditReport
	stats          FilterStats
}

// NewSAMLAttributeFilter builds a usable, empty filter with the given bounds.
// The filter starts at generation 1.
func NewSAMLAttributeFilter(cfg SAMLFilterConfig) *SAMLAttributeFilter {
	return &SAMLAttributeFilter{
		cfg:            cfg,
		generation:     1,
		rules:          make(map[string]*Rule),
		attributes:     make(map[string]*attributeRecord),
		priorityOwners: make(map[priorityKey]struct{}),
		valueOwners:    make(map[attributeValueKey]*Rule),
		decisions:      make(map[string]*Decision),
		subjects:       make(map[string]*subjectRecord),
		stats:          FilterStats{Generation: 1},
	}
}

// Config returns the bounds the filter was built with.
func (f *SAMLAttributeFilter) Config() SAMLFilterConfig {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.cfg
}

// Configure replaces the bounds, advances the generation and leaves every rule,
// decision and index entry in place. Invalid bounds are rejected unchanged.
func (f *SAMLAttributeFilter) Configure(cfg SAMLFilterConfig) error {
	if !validSAMLFilterConfig(cfg) {
		return ErrInvalidArgument
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg = cfg
	f.generation++
	f.stats.Generation = f.generation
	return nil
}

// Generation reports the current filter generation.
func (f *SAMLAttributeFilter) Generation() uint64 {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.generation
}

// RotateGeneration advances the generation and reports the new one. Every
// attribute index entry written before the rotation is rebuilt by later audit
// passes.
func (f *SAMLAttributeFilter) RotateGeneration() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.generation++
	f.stats.Generation = f.generation
	f.stats.Rotations++
	return f.generation
}

// RegisterRule adds one rule to the attribute index. Empty identifiers, empty
// or repeated values, unknown effects, priorities outside the bounds, duplicate
// rule identifiers, duplicate priorities for one attribute and a full rule or
// attribute table are rejected.
func (f *SAMLAttributeFilter) RegisterRule(spec RuleSpec) (Rule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	values, err := validateRuleSpec(spec, f.cfg)
	if err != nil {
		f.stats.Rejected++
		return Rule{}, err
	}
	if _, exists := f.rules[spec.RuleID]; exists {
		f.stats.Rejected++
		return Rule{}, ErrRuleExists
	}
	if f.cfg.MaxRules <= 0 || len(f.rules) >= f.cfg.MaxRules {
		f.stats.Rejected++
		return Rule{}, ErrRuleLimit
	}

	rec, attributeExists := f.attributes[spec.Attribute]
	if attributeExists && (f.cfg.MaxRulesPerAttribute <= 0 || len(rec.ruleIDs) >= f.cfg.MaxRulesPerAttribute) {
		f.stats.Rejected++
		return Rule{}, ErrAttributeLimit
	}

	priority := priorityKey{attribute: spec.Attribute, priority: spec.Priority}
	if _, exists := f.priorityOwners[priority]; exists {
		f.stats.Rejected++
		return Rule{}, ErrRuleConflict
	}

	f.sequence++
	rule := &Rule{
		RuleID:     spec.RuleID,
		Attribute:  spec.Attribute,
		Values:     values,
		Effect:     spec.Effect,
		Priority:   spec.Priority,
		Version:    1,
		Sequence:   f.sequence,
		Generation: f.generation,
	}
	f.rules[rule.RuleID] = rule
	f.ruleIDs = append(f.ruleIDs, rule.RuleID)

	if !attributeExists {
		rec = &attributeRecord{attribute: spec.Attribute, gen: f.generation}
		f.attributes[spec.Attribute] = rec
		f.attrIDs = append(f.attrIDs, spec.Attribute)
	}
	rec.ruleIDs = append(rec.ruleIDs, rule.RuleID)
	sortRuleIDs(rec.ruleIDs, f.rules)

	f.priorityOwners[priority] = struct{}{}
	for _, value := range rule.Values {
		f.recomputeValueOwnerLocked(rule.Attribute, value)
	}

	f.stats.Rules = len(f.rules)
	f.stats.Attributes = len(f.attrIDs)
	f.stats.Registered++
	return cloneRule(*rule), nil
}

// ReviseRule replaces the values, effect and priority of one rule, advances its
// version and keeps its identifier. Duplicate priorities for one attribute are
// rejected.
func (f *SAMLAttributeFilter) ReviseRule(ruleID string, values []string, effect string, priority int) (Rule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	normalizedValues, valueErr := validateRuleValues(values, f.cfg.MaxValuesPerRule)
	if ruleID == "" || priority <= 0 || (effect != RuleAllow && effect != RuleDeny) || valueErr != nil {
		f.stats.Rejected++
		return Rule{}, ErrInvalidArgument
	}

	rule, exists := f.rules[ruleID]
	if !exists {
		f.stats.Rejected++
		return Rule{}, ErrRuleMissing
	}

	attribute := rule.Attribute
	oldPriority := priorityKey{attribute: attribute, priority: rule.Priority}
	newPriority := priorityKey{attribute: attribute, priority: priority}
	if oldPriority != newPriority {
		if _, exists := f.priorityOwners[newPriority]; exists {
			f.stats.Rejected++
			return Rule{}, ErrRuleConflict
		}
	}

	if oldPriority != newPriority {
		delete(f.priorityOwners, oldPriority)
	}

	oldValues := append([]string(nil), rule.Values...)
	f.sequence++
	updated := *rule
	updated.Values = normalizedValues
	updated.Effect = effect
	updated.Priority = priority
	updated.Version = rule.Version + 1
	updated.Sequence = f.sequence
	updated.Generation = f.generation
	f.rules[ruleID] = &updated

	rec := f.attributes[attribute]
	sortRuleIDs(rec.ruleIDs, f.rules)
	f.priorityOwners[newPriority] = struct{}{}

	affectedValues := make(map[string]struct{}, len(oldValues)+len(normalizedValues))
	for _, value := range oldValues {
		affectedValues[value] = struct{}{}
	}
	for _, value := range normalizedValues {
		affectedValues[value] = struct{}{}
	}
	for value := range affectedValues {
		f.recomputeValueOwnerLocked(attribute, value)
	}

	f.stats.Revised++
	return cloneRule(updated), nil
}

// Rule reports one registered rule.
func (f *SAMLAttributeFilter) Rule(ruleID string) (Rule, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if rule, ok := f.rules[ruleID]; ok {
		return cloneRule(*rule), true
	}
	return Rule{}, false
}

// Rules reports every registered rule in registration order.
func (f *SAMLAttributeFilter) Rules() []Rule {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if len(f.ruleIDs) == 0 {
		return nil
	}
	out := make([]Rule, 0, len(f.ruleIDs))
	for _, ruleID := range f.ruleIDs {
		if rule, ok := f.rules[ruleID]; ok {
			out = append(out, cloneRule(*rule))
		}
	}
	return out
}

// RuleCount reports how many rules are registered.
func (f *SAMLAttributeFilter) RuleCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.rules)
}

// RulesFor reports every rule of one attribute in priority order.
func (f *SAMLAttributeFilter) RulesFor(attribute string) []Rule {
	f.mu.RLock()
	defer f.mu.RUnlock()
	rec, ok := f.attributes[attribute]
	if !ok || len(rec.ruleIDs) == 0 {
		return nil
	}
	out := make([]Rule, 0, len(rec.ruleIDs))
	for _, ruleID := range rec.ruleIDs {
		if rule, ok := f.rules[ruleID]; ok {
			out = append(out, cloneRule(*rule))
		}
	}
	return out
}

// AttributeSummary reports the rule index entry of one attribute.
func (f *SAMLAttributeFilter) AttributeSummary(attribute string) (AttributeSummary, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	rec, ok := f.attributes[attribute]
	if !ok {
		return AttributeSummary{}, false
	}
	summary := AttributeSummary{
		Attribute:  attribute,
		Rules:      len(rec.ruleIDs),
		Generation: f.generation,
	}
	for _, ruleID := range rec.ruleIDs {
		if rule, ok := f.rules[ruleID]; ok {
			switch rule.Effect {
			case RuleAllow:
				summary.Allow++
			case RuleDeny:
				summary.Deny++
			}
		}
	}
	return summary, true
}

// Filter evaluates one assertion against the rule index and records one
// decision. The duplicate check and the decision write are one atomic step:
// when several callers race with the same assertion exactly one may succeed.
func (f *SAMLAttributeFilter) Filter(spec AssertionSpec) (Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := validateAssertionSpec(spec, f.cfg); err != nil {
		f.stats.Rejected++
		return Decision{}, err
	}
	if _, exists := f.decisions[spec.AssertionID]; exists {
		f.stats.Rejected++
		return Decision{}, ErrAssertionSeen
	}
	if f.cfg.MaxDecisions <= 0 || len(f.decisions) >= f.cfg.MaxDecisions {
		f.stats.Rejected++
		return Decision{}, ErrDecisionLimit
	}

	subject := f.subjects[spec.SubjectID]
	if subject != nil && (f.cfg.MaxPerSubject <= 0 || len(subject.assertionIDs) >= f.cfg.MaxPerSubject) {
		f.stats.Rejected++
		return Decision{}, ErrSubjectLimit
	}

	var allowedValues, deniedValues, droppedValues, matchedValues int
	for _, attribute := range spec.Attributes {
		ownerKey := attributeValueKey{attribute: attribute.Name, value: attribute.Value}
		rule, matched := f.valueOwners[ownerKey]
		if !matched {
			droppedValues++
			continue
		}
		if rule == nil {
			droppedValues++
			continue
		}
		matchedValues++
		switch rule.Effect {
		case RuleAllow:
			allowedValues++
		case RuleDeny:
			deniedValues++
		default:
			droppedValues++
		}
	}

	accepted := deniedValues == 0 && droppedValues == 0 && allowedValues == len(spec.Attributes)
	f.sequence++
	decision := Decision{
		DecisionID:  decisionIDPrefix + strconv.FormatUint(f.sequence, 10),
		AssertionID: spec.AssertionID,
		SubjectID:   spec.SubjectID,
		Attributes:  len(spec.Attributes),
		Matched:     matchedValues,
		Allowed:     allowedValues,
		Denied:      deniedValues,
		Dropped:     droppedValues,
		Accepted:    accepted,
		Sequence:    f.sequence,
		Generation:  f.generation,
	}

	f.decisions[decision.AssertionID] = &decision
	f.decisionIDs = append(f.decisionIDs, decision.AssertionID)
	if subject == nil {
		subject = &subjectRecord{gen: f.generation}
		f.subjects[spec.SubjectID] = subject
		f.subjectIDs = append(f.subjectIDs, spec.SubjectID)
	}
	subject.assertionIDs = append(subject.assertionIDs, decision.AssertionID)

	f.stats.Decisions = len(f.decisions)
	if accepted {
		f.stats.Accepted++
	}
	if deniedValues > 0 {
		f.stats.DeniedDecisions++
	}
	f.stats.AllowedValues += allowedValues
	f.stats.DroppedValues += droppedValues
	f.stats.Filters++
	return decision, nil
}

// Decision reports the decision of one filtered assertion.
func (f *SAMLAttributeFilter) Decision(assertionID string) (Decision, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if decision, ok := f.decisions[assertionID]; ok {
		return *decision, true
	}
	return Decision{}, false
}

// Decisions reports every decision in filter order.
func (f *SAMLAttributeFilter) Decisions() []Decision {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if len(f.decisionIDs) == 0 {
		return nil
	}
	out := make([]Decision, 0, len(f.decisionIDs))
	for _, assertionID := range f.decisionIDs {
		if decision, ok := f.decisions[assertionID]; ok {
			out = append(out, *decision)
		}
	}
	return out
}

// DecisionCount reports how many decisions the filter holds.
func (f *SAMLAttributeFilter) DecisionCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.decisions)
}

// SubjectDecisions reports every decision of one subject in filter order.
func (f *SAMLAttributeFilter) SubjectDecisions(subjectID string) []Decision {
	f.mu.RLock()
	defer f.mu.RUnlock()
	rec, ok := f.subjects[subjectID]
	if !ok || len(rec.assertionIDs) == 0 {
		return nil
	}
	out := make([]Decision, 0, len(rec.assertionIDs))
	for _, assertionID := range rec.assertionIDs {
		if decision, ok := f.decisions[assertionID]; ok {
			out = append(out, *decision)
		}
	}
	return out
}

// SubjectDecisionCount reports how many decisions one subject holds.
func (f *SAMLAttributeFilter) SubjectDecisionCount(subjectID string) int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if rec, ok := f.subjects[subjectID]; ok {
		return len(rec.assertionIDs)
	}
	return 0
}

// Audit rebuilds the visible counters of the next attribute index entries. One
// pass inspects at most AuditBudget attribute entries, resumes where the
// previous pass stopped and never moves rules or decisions.
func (f *SAMLAttributeFilter) Audit() (AuditReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	budget := f.cfg.AuditBudget
	if budget > maxAuditEntriesPerPass {
		budget = maxAuditEntriesPerPass
	}
	if budget < 0 {
		budget = 0
	}

	report := AuditReport{Generation: f.generation}
	attributeCount := len(f.attrIDs)
	if f.cursor < 0 || f.cursor > attributeCount {
		f.cursor = 0
	}

	if attributeCount > 0 && budget > 0 {
		start := f.cursor
		if start >= attributeCount {
			start = 0
			f.cursor = 0
		}
		end := start + budget
		if end > attributeCount {
			end = attributeCount
		}

		for index := start; index < end; index++ {
			attributeID := f.attrIDs[index]
			repaired := f.rebuildAttributeEntryLocked(attributeID)
			report.Examined++
			if repaired {
				report.Repaired++
			} else {
				report.Retained++
			}
		}
		f.cursor = end
	}

	report.BudgetLeft = f.cfg.AuditBudget - report.Examined
	if report.BudgetLeft < 0 {
		report.BudgetLeft = 0
	}
	f.lastAudit = report
	f.stats.Repaired += int64(report.Repaired)
	return report, nil
}

// LastAudit reports the outcome of the most recent audit pass.
func (f *SAMLAttributeFilter) LastAudit() AuditReport {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.lastAudit
}

// Stats reports the counters of the filter.
func (f *SAMLAttributeFilter) Stats() FilterStats {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.stats
}

// Snapshot exports the filter as opaque bytes.
func (f *SAMLAttributeFilter) Snapshot() ([]byte, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	snap := filterSnapshot{
		Version:              snapshotVersion,
		Config:               f.cfg,
		Generation:           f.generation,
		Sequence:             f.sequence,
		Cursor:               f.cursor,
		Rules:                make([]Rule, 0, len(f.ruleIDs)),
		Decisions:            make([]Decision, 0, len(f.decisionIDs)),
		LastAudit:            f.lastAudit,
		Stats:                f.stats,
		AttributeGenerations: make(map[string]uint64, len(f.attributes)),
	}
	for attributeID, record := range f.attributes {
		snap.AttributeGenerations[attributeID] = record.gen
	}
	for _, ruleID := range f.ruleIDs {
		if rule, ok := f.rules[ruleID]; ok {
			snap.Rules = append(snap.Rules, cloneRule(*rule))
		}
	}
	for _, assertionID := range f.decisionIDs {
		if decision, ok := f.decisions[assertionID]; ok {
			snap.Decisions = append(snap.Decisions, *decision)
		}
	}
	return marshalFilterSnapshot(snap)
}

// Restore replaces the whole filter state with one snapshot atomically. The
// snapshot carries its own bounds.
func (f *SAMLAttributeFilter) Restore(data []byte) error {
	var snap filterSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if err := validateFilterSnapshot(&snap); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildRestoredFilter(&snap)
	if err != nil {
		return ErrBadSnapshot
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg = restored.cfg
	f.generation = restored.generation
	f.sequence = restored.sequence
	f.cursor = restored.cursor
	f.rules = restored.rules
	f.ruleIDs = restored.ruleIDs
	f.attributes = restored.attributes
	f.attrIDs = restored.attrIDs
	f.priorityOwners = restored.priorityOwners
	f.valueOwners = restored.valueOwners
	f.decisions = restored.decisions
	f.decisionIDs = restored.decisionIDs
	f.subjects = restored.subjects
	f.subjectIDs = restored.subjectIDs
	f.lastAudit = restored.lastAudit
	f.stats = restored.stats
	return nil
}

// filterSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal attribute or subject
// indexes directly.
type filterSnapshot struct {
	Version              int
	Config               SAMLFilterConfig
	Generation           uint64
	Sequence             uint64
	Cursor               int
	Rules                []Rule
	Decisions            []Decision
	LastAudit            AuditReport
	Stats                FilterStats
	AttributeGenerations map[string]uint64
}

// validSAMLFilterConfig reports whether the bounds are usable.
func validSAMLFilterConfig(cfg SAMLFilterConfig) bool {
	return cfg.MaxRules > 0 &&
		cfg.MaxRulesPerAttribute > 0 &&
		cfg.MaxValuesPerRule > 0 &&
		cfg.MaxAttributes > 0 &&
		cfg.MaxDecisions > 0 &&
		cfg.MaxPerSubject > 0 &&
		cfg.AuditBudget > 0
}

// cloneRule copies one rule so callers cannot alias the internal value slice.
func cloneRule(rule Rule) Rule {
	return Rule{
		RuleID:     rule.RuleID,
		Attribute:  rule.Attribute,
		Values:     append([]string(nil), rule.Values...),
		Effect:     rule.Effect,
		Priority:   rule.Priority,
		Version:    rule.Version,
		Sequence:   rule.Sequence,
		Generation: rule.Generation,
	}
}

// sortRuleIDs orders rule identifiers by priority and then by registration
// order. It only runs on the small per-attribute rule lists.
func sortRuleIDs(ids []string, rules map[string]*Rule) {
	sort.SliceStable(ids, func(i, j int) bool {
		left, lok := rules[ids[i]]
		right, rok := rules[ids[j]]
		if !lok || !rok {
			return lok
		}
		return left.Priority < right.Priority
	})
}

// marshalFilterSnapshot encodes a snapshot.
func marshalFilterSnapshot(snap filterSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func validateRuleValues(values []string, limit int) ([]string, error) {
	if limit <= 0 || len(values) == 0 || len(values) > limit {
		return nil, ErrInvalidArgument
	}

	normalized := make([]string, len(values))
	seen := make(map[string]struct{}, len(values))
	for index, value := range values {
		if value == "" {
			return nil, ErrInvalidArgument
		}
		if _, duplicate := seen[value]; duplicate {
			return nil, ErrInvalidArgument
		}
		seen[value] = struct{}{}
		normalized[index] = value
	}
	return normalized, nil
}

func validateRuleSpec(spec RuleSpec, cfg SAMLFilterConfig) ([]string, error) {
	if spec.RuleID == "" ||
		spec.Attribute == "" ||
		spec.Priority <= 0 ||
		(spec.Effect != RuleAllow && spec.Effect != RuleDeny) {
		return nil, ErrInvalidArgument
	}
	return validateRuleValues(spec.Values, cfg.MaxValuesPerRule)
}

func validateAssertionSpec(spec AssertionSpec, cfg SAMLFilterConfig) error {
	if spec.AssertionID == "" ||
		spec.SubjectID == "" ||
		len(spec.Attributes) == 0 ||
		cfg.MaxAttributes <= 0 ||
		len(spec.Attributes) > cfg.MaxAttributes {
		return ErrInvalidArgument
	}

	seen := make(map[attributeValueKey]struct{}, len(spec.Attributes))
	for _, attribute := range spec.Attributes {
		if attribute.Name == "" || attribute.Value == "" {
			return ErrInvalidArgument
		}
		key := attributeValueKey{attribute: attribute.Name, value: attribute.Value}
		if _, duplicate := seen[key]; duplicate {
			return ErrInvalidArgument
		}
		seen[key] = struct{}{}
	}
	return nil
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// recomputeValueOwnerLocked selects the highest-priority rule containing one
// exact value. rec.ruleIDs is always priority ordered.
func (f *SAMLAttributeFilter) recomputeValueOwnerLocked(attribute string, value string) {
	key := attributeValueKey{attribute: attribute, value: value}
	rec := f.attributes[attribute]
	if rec == nil {
		delete(f.valueOwners, key)
		return
	}
	for _, ruleID := range rec.ruleIDs {
		rule := f.rules[ruleID]
		if rule != nil && containsString(rule.Values, value) {
			f.valueOwners[key] = rule
			return
		}
	}
	delete(f.valueOwners, key)
}

// rebuildAttributeEntryLocked realigns one bounded attribute index entry and
// returns whether it had to be repaired.
func (f *SAMLAttributeFilter) rebuildAttributeEntryLocked(attributeID string) bool {
	rec := f.attributes[attributeID]
	if rec == nil {
		return false
	}

	repaired := rec.gen != f.generation
	keptIDs := rec.ruleIDs[:0]
	for _, ruleID := range rec.ruleIDs {
		if _, exists := f.rules[ruleID]; exists {
			keptIDs = append(keptIDs, ruleID)
		} else {
			repaired = true
		}
	}
	rec.ruleIDs = keptIDs

	ordered := sort.SliceIsSorted(rec.ruleIDs, func(i, j int) bool {
		left := f.rules[rec.ruleIDs[i]]
		right := f.rules[rec.ruleIDs[j]]
		return left.Priority < right.Priority
	})
	if !ordered {
		sortRuleIDs(rec.ruleIDs, f.rules)
		repaired = true
	}

	for _, ruleID := range rec.ruleIDs {
		rule := f.rules[ruleID]
		f.priorityOwners[priorityKey{attribute: attributeID, priority: rule.Priority}] = struct{}{}
		for _, value := range rule.Values {
			f.recomputeValueOwnerLocked(attributeID, value)
		}
	}

	rec.gen = f.generation
	return repaired
}

func validateFilterSnapshot(snap *filterSnapshot) error {
	if snap.Version != snapshotVersion ||
		!validSAMLFilterConfig(snap.Config) ||
		snap.Generation == 0 ||
		snap.Cursor < 0 ||
		len(snap.Rules) > snap.Config.MaxRules {
		return ErrBadSnapshot
	}

	ruleIDs := make(map[string]struct{}, len(snap.Rules))
	sequenceIDs := make(map[uint64]struct{}, len(snap.Rules)+len(snap.Decisions))
	prioritySlots := make(map[priorityKey]string, len(snap.Rules))
	attributeOrder := make([]string, 0)
	attributeSeen := make(map[string]struct{})

	for index := range snap.Rules {
		rule := snap.Rules[index]
		if _, err := validateRuleSpec(RuleSpec{
			RuleID:    rule.RuleID,
			Attribute: rule.Attribute,
			Values:    rule.Values,
			Effect:    rule.Effect,
			Priority:  rule.Priority,
		}, snap.Config); err != nil {
			return ErrBadSnapshot
		}
		if rule.Version == 0 ||
			rule.Sequence == 0 ||
			rule.Generation == 0 ||
			rule.Generation > snap.Generation ||
			rule.Sequence > snap.Sequence {
			return ErrBadSnapshot
		}
		if _, exists := ruleIDs[rule.RuleID]; exists {
			return ErrBadSnapshot
		}
		ruleIDs[rule.RuleID] = struct{}{}
		if _, exists := sequenceIDs[rule.Sequence]; exists {
			return ErrBadSnapshot
		}
		sequenceIDs[rule.Sequence] = struct{}{}

		slot := priorityKey{attribute: rule.Attribute, priority: rule.Priority}
		if owner, exists := prioritySlots[slot]; exists && owner != rule.RuleID {
			return ErrBadSnapshot
		}
		prioritySlots[slot] = rule.RuleID

		if _, exists := attributeSeen[rule.Attribute]; !exists {
			attributeSeen[rule.Attribute] = struct{}{}
			attributeOrder = append(attributeOrder, rule.Attribute)
		}
	}
	if snap.Cursor > len(attributeOrder) {
		return ErrBadSnapshot
	}

	decisionIDs := make(map[string]struct{}, len(snap.Decisions))
	assertionIDs := make(map[string]struct{}, len(snap.Decisions))
	subjectCounts := make(map[string]int)
	var acceptedCount, deniedDecisionCount int64
	var allowedValues, droppedValues int

	for index := range snap.Decisions {
		decision := snap.Decisions[index]
		if decision.DecisionID == "" ||
			decision.AssertionID == "" ||
			decision.SubjectID == "" ||
			decision.Sequence == 0 ||
			decision.Generation == 0 ||
			decision.Generation > snap.Generation ||
			decision.Sequence > snap.Sequence ||
			decision.Attributes <= 0 ||
			decision.Attributes > snap.Config.MaxAttributes ||
			decision.Allowed < 0 ||
			decision.Denied < 0 ||
			decision.Dropped < 0 ||
			decision.Matched < 0 {
			return ErrBadSnapshot
		}
		if decision.Allowed+decision.Denied+decision.Dropped != decision.Attributes ||
			decision.Matched != decision.Allowed+decision.Denied {
			return ErrBadSnapshot
		}
		wantAccepted := decision.Allowed == decision.Attributes &&
			decision.Denied == 0 &&
			decision.Dropped == 0
		if decision.Accepted != wantAccepted {
			return ErrBadSnapshot
		}
		if _, exists := decisionIDs[decision.DecisionID]; exists {
			return ErrBadSnapshot
		}
		decisionIDs[decision.DecisionID] = struct{}{}
		if _, exists := assertionIDs[decision.AssertionID]; exists {
			return ErrBadSnapshot
		}
		assertionIDs[decision.AssertionID] = struct{}{}
		if _, exists := sequenceIDs[decision.Sequence]; exists {
			return ErrBadSnapshot
		}
		sequenceIDs[decision.Sequence] = struct{}{}

		subjectCounts[decision.SubjectID]++
		if subjectCounts[decision.SubjectID] > snap.Config.MaxPerSubject {
			return ErrBadSnapshot
		}
		if decision.Accepted {
			acceptedCount++
		}
		if decision.Denied > 0 {
			deniedDecisionCount++
		}
		allowedValues += decision.Allowed
		droppedValues += decision.Dropped
	}
	if len(snap.Decisions) > snap.Config.MaxDecisions {
		return ErrBadSnapshot
	}

	stats := snap.Stats
	if stats.Generation != snap.Generation ||
		stats.Rules != len(snap.Rules) ||
		stats.Attributes != len(attributeOrder) ||
		stats.Decisions != len(snap.Decisions) ||
		stats.Accepted != int(acceptedCount) ||
		stats.DeniedDecisions != int(deniedDecisionCount) ||
		stats.AllowedValues != allowedValues ||
		stats.DroppedValues != droppedValues ||
		stats.Filters != int64(len(snap.Decisions)) ||
		stats.Registered != int64(len(snap.Rules)) ||
		stats.Rejected < 0 ||
		stats.Revised < 0 ||
		stats.Rotations < 0 ||
		stats.Repaired < 0 {
		return ErrBadSnapshot
	}

	auditReport := snap.LastAudit
	if auditReport != (AuditReport{}) {
		if auditReport.Examined < 0 ||
			auditReport.Repaired < 0 ||
			auditReport.Retained < 0 ||
			auditReport.Repaired+auditReport.Retained != auditReport.Examined ||
			auditReport.Examined > snap.Config.AuditBudget ||
			auditReport.Examined > maxAuditEntriesPerPass ||
			auditReport.BudgetLeft != snap.Config.AuditBudget-auditReport.Examined ||
			auditReport.Generation > snap.Generation {
			return ErrBadSnapshot
		}
	}
	return nil
}

func buildRestoredFilter(snap *filterSnapshot) (*SAMLAttributeFilter, error) {
	restored := NewSAMLAttributeFilter(snap.Config)
	restored.generation = snap.Generation
	restored.sequence = snap.Sequence
	restored.cursor = snap.Cursor
	restored.lastAudit = snap.LastAudit
	restored.stats = snap.Stats

	for index := range snap.Rules {
		rule := snap.Rules[index]
		rule.Values = append([]string(nil), rule.Values...)
		restored.rules[rule.RuleID] = &rule
		restored.ruleIDs = append(restored.ruleIDs, rule.RuleID)

		rec, exists := restored.attributes[rule.Attribute]
		if !exists {
			gen := snap.AttributeGenerations[rule.Attribute]
			if gen == 0 {
				gen = snap.Generation
			}
			rec = &attributeRecord{attribute: rule.Attribute, gen: gen}
			restored.attributes[rule.Attribute] = rec
			restored.attrIDs = append(restored.attrIDs, rule.Attribute)
		}
		rec.ruleIDs = append(rec.ruleIDs, rule.RuleID)
		restored.priorityOwners[priorityKey{attribute: rule.Attribute, priority: rule.Priority}] = struct{}{}
	}

	for _, attributeID := range restored.attrIDs {
		rec := restored.attributes[attributeID]
		sortRuleIDs(rec.ruleIDs, restored.rules)
		for _, ruleID := range rec.ruleIDs {
			rule := restored.rules[ruleID]
			for _, value := range rule.Values {
				restored.recomputeValueOwnerLocked(attributeID, value)
			}
		}
		if rec.gen == 0 {
			rec.gen = snap.Generation
		}
	}

	for index := range snap.Decisions {
		decision := snap.Decisions[index]
		restored.decisions[decision.AssertionID] = &decision
		restored.decisionIDs = append(restored.decisionIDs, decision.AssertionID)

		subject, exists := restored.subjects[decision.SubjectID]
		if !exists {
			subject = &subjectRecord{gen: snap.Generation}
			restored.subjects[decision.SubjectID] = subject
			restored.subjectIDs = append(restored.subjectIDs, decision.SubjectID)
		}
		subject.assertionIDs = append(subject.assertionIDs, decision.AssertionID)
	}

	return restored, nil
}
