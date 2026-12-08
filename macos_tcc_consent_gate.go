package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while admitting protected-resource requests against consent
// records bound to code requirements.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrTickRegression = errors.New("clock tick regression")
	ErrPendingBudget  = errors.New("pending consent budget exceeded")
	ErrRecordBudget   = errors.New("consent record budget exceeded")
	ErrRecordNotFound = errors.New("consent record not found")
	ErrRevokedRecord  = errors.New("consent record revoked")
	ErrBadSnapshot    = errors.New("malformed consent snapshot")
)

// Decisions stored in a consent record.
const (
	DecisionPending = "pending"
	DecisionAllowed = "allowed"
	DecisionDenied  = "denied"
)

// Reasons reported on an access verdict.
const (
	ReasonAllowed            = "requirement_matched_allowed"
	ReasonDenied             = "requirement_matched_denied"
	ReasonPending            = "pending_consent"
	ReasonRequirementChanged = "requirement_changed"
	ReasonResponsibleChanged = "responsible_process_changed"
	ReasonRevoked            = "consent_revoked"
	ReasonSuppressed         = "suppressed_denial"
	ReasonPendingBudget      = "pending_budget_exceeded"
	ReasonRecordBudget       = "record_budget_exceeded"
)

const consentSnapshotFormat = "macos-tcc-consent-gate-snapshot"
const consentSnapshotVersion = 1

// CodeRequirement is the signing requirement a subject must satisfy. All three
// fields take part in matching.
type CodeRequirement struct {
	TeamID          string
	SigningID       string
	RequirementHash string
}

// ResponsibleProcess is the process that launched the subject. A change of
// either field makes the request a different subject.
type ResponsibleProcess struct {
	Path       string
	AuditToken string
}

// SubjectIdentity is the subject presented by one access request.
type SubjectIdentity struct {
	Path        string
	Requirement CodeRequirement
	Responsible ResponsibleProcess
}

// RecordKey addresses one consent record.
type RecordKey struct {
	Service     string
	Path        string
	Responsible ResponsibleProcess
}

// AccessRequest asks the gate whether a subject may use a protected service.
type AccessRequest struct {
	Service string
	Subject SubjectIdentity
}

// AccessVerdict is the answer for one request.
type AccessVerdict struct {
	Service    string
	Path       string
	Decision   string
	Prompted   bool
	Suppressed bool
	Reason     string
	Tick       int64
}

// ConsentRecord is the stored consent for one service and subject.
type ConsentRecord struct {
	Service       string
	Path          string
	Requirement   CodeRequirement
	Responsible   ResponsibleProcess
	Decision      string
	LastDecision  string
	BoundTick     int64
	DecisionTick  int64
	RematchTick   int64
	RevokedTick   int64
	SuppressUntil int64
	Invalidated   bool
	Revoked       bool
	Denials       int
}

// ConsentConfig carries the bounds used by the gate.
type ConsentConfig struct {
	MaxPending       int
	MaxRecords       int
	SuppressTicks    int64
	MaxSuppressTicks int64
}

// ConsentStats reports counters for the whole gate.
type ConsentStats struct {
	Records         int
	Allowed         int
	Denied          int
	Pending         int
	Revoked         int
	Invalidated     int
	Prompted        int
	Suppressed      int
	Rematched       int
	PendingRejected int
	RecordRejected  int
}

type requirementMemory struct {
	Decision      string `json:"decision"`
	Reason        string `json:"reason"`
	Prompted      bool   `json:"prompted"`
	DecisionTick  int64  `json:"decision_tick"`
	SuppressUntil int64  `json:"suppress_until"`
	Denials       int    `json:"denials"`
	Superseded    bool   `json:"superseded"`
}

type consentSlot struct {
	Record       ConsentRecord
	Requirements map[CodeRequirement]*requirementMemory
}

type subjectIndexKey struct {
	Service string
	Path    string
}

type requirementSnapshot struct {
	Requirement CodeRequirement   `json:"requirement"`
	Memory      requirementMemory `json:"memory"`
}

type slotSnapshot struct {
	Record       ConsentRecord         `json:"record"`
	Requirements []requirementSnapshot `json:"requirements"`
}

type consentSnapshot struct {
	Format  string         `json:"format"`
	Version int            `json:"version"`
	Config  ConsentConfig  `json:"config"`
	Now     int64          `json:"now"`
	Stats   ConsentStats   `json:"stats"`
	Records []slotSnapshot `json:"records"`
}

// MacosTccConsentGate owns consent records keyed by service, executable path
// and responsible process, and answers access requests deterministically.
type MacosTccConsentGate struct {
	cfg             ConsentConfig
	mu              sync.Mutex
	now             int64
	records         map[RecordKey]*consentSlot
	subjects        map[subjectIndexKey]map[RecordKey]struct{}
	stats           ConsentStats
	scanProbes      int64
	maxRequestScans int64
}

// NewMacosTccConsentGate builds an empty gate with the given bounds.
func NewMacosTccConsentGate(cfg ConsentConfig) *MacosTccConsentGate {
	return &MacosTccConsentGate{
		cfg:      cfg,
		records:  make(map[RecordKey]*consentSlot),
		subjects: make(map[subjectIndexKey]map[RecordKey]struct{}),
	}
}

// Config returns the bounds the gate was built with.
func (g *MacosTccConsentGate) Config() ConsentConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// AdvanceTo moves the logical clock forward.
func (g *MacosTccConsentGate) AdvanceTo(tick int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if tick < 0 {
		return ErrInvalidRequest
	}
	if tick < g.now {
		return ErrTickRegression
	}
	g.now = tick
	return nil
}

// Now returns the current logical clock.
func (g *MacosTccConsentGate) Now() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

// ScanProbeCount returns the number of stored consent records examined by
// Request calls since construction or the last metric reset.
func (g *MacosTccConsentGate) ScanProbeCount() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.scanProbes
}

// MaxRequestScanProbes returns the largest number of consent records examined
// by a single Request call.
func (g *MacosTccConsentGate) MaxRequestScanProbes() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.maxRequestScans
}

// ResetScanMetrics clears the Request scan counters.
func (g *MacosTccConsentGate) ResetScanMetrics() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.scanProbes = 0
	g.maxRequestScans = 0
}

// Request decides whether the presented subject may use the service.
func (g *MacosTccConsentGate) Request(req AccessRequest) (AccessVerdict, error) {
	if err := validateAccessRequest(req); err != nil {
		return AccessVerdict{}, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	scannedRecords := 0
	verdict, err := g.requestLocked(req, &scannedRecords)
	if int64(scannedRecords) > g.maxRequestScans {
		g.maxRequestScans = int64(scannedRecords)
	}
	return verdict, err
}

// Grant records an allow decision bound to the given code requirement.
func (g *MacosTccConsentGate) Grant(key RecordKey, requirement CodeRequirement) (ConsentRecord, error) {
	if !validRecordKey(key) || !validCodeRequirement(requirement) {
		return ConsentRecord{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	slot, ok := g.records[key]
	if !ok {
		return ConsentRecord{}, ErrRecordNotFound
	}

	if slot.Record.Requirement == requirement &&
		slot.Record.Decision == DecisionAllowed &&
		!slot.Record.Revoked &&
		memoryIsActiveAllowed(slot, requirement) {
		return slot.Record, nil
	}

	now := g.now
	memory := g.requirementMemoryLocked(slot, requirement)
	memory.Decision = DecisionAllowed
	memory.Reason = ReasonAllowed
	memory.Prompted = true
	memory.DecisionTick = now
	memory.SuppressUntil = 0
	memory.Superseded = false

	for otherRequirement, otherMemory := range slot.Requirements {
		if otherRequirement != requirement {
			otherMemory.Superseded = true
		}
	}

	g.transitionSlotDecisionLocked(slot, DecisionAllowed)
	slot.Record.Revoked = false
	slot.Record.Invalidated = false
	slot.Record.Decision = DecisionAllowed
	slot.Record.LastDecision = DecisionAllowed
	slot.Record.Requirement = requirement
	slot.Record.Responsible = key.Responsible
	slot.Record.DecisionTick = now
	slot.Record.SuppressUntil = 0

	return slot.Record, nil
}

// Deny records a deny decision and opens a suppression window.
func (g *MacosTccConsentGate) Deny(key RecordKey, requirement CodeRequirement) (ConsentRecord, error) {
	if !validRecordKey(key) || !validCodeRequirement(requirement) {
		return ConsentRecord{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	slot, ok := g.records[key]
	if !ok {
		return ConsentRecord{}, ErrRecordNotFound
	}

	now := g.now
	window := g.cfg.SuppressTicks
	if g.cfg.MaxSuppressTicks > 0 && window > g.cfg.MaxSuppressTicks {
		window = g.cfg.MaxSuppressTicks
	}
	if window < 0 {
		window = 0
	}
	suppressUntil := now + window

	memory := g.requirementMemoryLocked(slot, requirement)
	memory.Decision = DecisionDenied
	memory.Reason = ReasonDenied
	memory.Prompted = true
	memory.DecisionTick = now
	memory.SuppressUntil = suppressUntil
	memory.Denials++

	g.transitionSlotDecisionLocked(slot, DecisionDenied)
	slot.Record.Service = key.Service
	slot.Record.Path = key.Path
	slot.Record.Requirement = requirement
	slot.Record.Responsible = key.Responsible
	slot.Record.Decision = DecisionDenied
	slot.Record.DecisionTick = now
	slot.Record.SuppressUntil = suppressUntil
	slot.Record.Denials++
	g.stats.Denied++

	return slot.Record, nil
}

// Revoke invalidates a consent record immediately.
func (g *MacosTccConsentGate) Revoke(key RecordKey) (ConsentRecord, error) {
	if !validRecordKey(key) {
		return ConsentRecord{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	slot, ok := g.records[key]
	if !ok {
		return ConsentRecord{}, ErrRecordNotFound
	}
	if slot.Record.Revoked {
		return slot.Record, nil
	}

	now := g.now
	g.transitionSlotDecisionLocked(slot, DecisionDenied)
	slot.Record.Revoked = true
	slot.Record.RevokedTick = now
	slot.Record.Decision = DecisionDenied
	slot.Record.SuppressUntil = 0
	g.stats.Revoked++

	return slot.Record, nil
}

// Record returns one consent record.
func (g *MacosTccConsentGate) Record(key RecordKey) (ConsentRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	slot, ok := g.records[key]
	if !ok {
		return ConsentRecord{}, false
	}
	return slot.Record, true
}

// Records returns all consent records in deterministic order.
func (g *MacosTccConsentGate) Records() []ConsentRecord {
	g.mu.Lock()
	defer g.mu.Unlock()

	records := make([]ConsentRecord, 0, len(g.records))
	for _, slot := range g.records {
		records = append(records, slot.Record)
	}
	sort.Slice(records, func(i, j int) bool {
		return compareRecordKey(recordKeyOfRecord(records[i]), recordKeyOfRecord(records[j])) < 0
	})
	return records
}

// Stats reports the current consent counters.
func (g *MacosTccConsentGate) Stats() ConsentStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Snapshot exports records, decisions, revocation marks and clock state.
func (g *MacosTccConsentGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	keys := make([]RecordKey, 0, len(g.records))
	for key := range g.records {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return compareRecordKey(keys[i], keys[j]) < 0
	})

	snapshot := consentSnapshot{
		Format:  consentSnapshotFormat,
		Version: consentSnapshotVersion,
		Config:  g.cfg,
		Now:     g.now,
		Stats:   g.stats,
		Records: make([]slotSnapshot, 0, len(keys)),
	}

	for _, key := range keys {
		slot := g.records[key]
		requirements := make([]requirementSnapshot, 0, len(slot.Requirements))
		for requirement, memory := range slot.Requirements {
			requirements = append(requirements, requirementSnapshot{
				Requirement: requirement,
				Memory:      *memory,
			})
		}
		sort.Slice(requirements, func(i, j int) bool {
			return compareRequirement(requirements[i].Requirement, requirements[j].Requirement) < 0
		})
		snapshot.Records = append(snapshot.Records, slotSnapshot{
			Record:       slot.Record,
			Requirements: requirements,
		})
	}

	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the whole gate state from a snapshot.
func (g *MacosTccConsentGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot consentSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Format != consentSnapshotFormat || snapshot.Version != consentSnapshotVersion || snapshot.Now < 0 {
		return ErrBadSnapshot
	}

	records := make(map[RecordKey]*consentSlot, len(snapshot.Records))
	subjects := make(map[subjectIndexKey]map[RecordKey]struct{})
	for _, exportedSlot := range snapshot.Records {
		record := exportedSlot.Record
		key := recordKeyOfRecord(record)
		if !validRecordKey(key) || !validCodeRequirement(record.Requirement) {
			return ErrBadSnapshot
		}
		if _, exists := records[key]; exists {
			return ErrBadSnapshot
		}

		slot := &consentSlot{
			Record:       record,
			Requirements: make(map[CodeRequirement]*requirementMemory, len(exportedSlot.Requirements)),
		}
		for _, exportedRequirement := range exportedSlot.Requirements {
			requirement := exportedRequirement.Requirement
			if !validCodeRequirement(requirement) {
				return ErrBadSnapshot
			}
			memoryValue := exportedRequirement.Memory
			slot.Requirements[requirement] = &memoryValue
		}
		if len(slot.Requirements) == 0 {
			slot.Requirements[record.Requirement] = &requirementMemory{
				Decision: record.Decision,
				Reason:   reasonForDecision(record.Decision),
				Prompted: record.Decision == DecisionPending,
			}
		}

		records[key] = slot
		indexKey := subjectIndexKey{Service: key.Service, Path: key.Path}
		responsibleSet := subjects[indexKey]
		if responsibleSet == nil {
			responsibleSet = make(map[RecordKey]struct{})
			subjects[indexKey] = responsibleSet
		}
		responsibleSet[key] = struct{}{}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = snapshot.Config
	g.now = snapshot.Now
	g.stats = snapshot.Stats
	g.records = records
	g.subjects = subjects
	g.scanProbes = 0
	g.maxRequestScans = 0
	return nil
}

func (g *MacosTccConsentGate) requestLocked(req AccessRequest, scannedRecords *int) (AccessVerdict, error) {
	key := RecordKey{
		Service:     req.Service,
		Path:        req.Subject.Path,
		Responsible: req.Subject.Responsible,
	}
	verdict := AccessVerdict{
		Service: key.Service,
		Path:    key.Path,
		Tick:    g.now,
	}

	slot, exists := g.records[key]
	if !exists {
		return g.createRequestRecordLocked(req, key, verdict)
	}

	*scannedRecords++
	g.scanProbes++

	if slot.Record.Revoked {
		verdict.Decision = DecisionDenied
		verdict.Reason = ReasonRevoked
		return verdict, nil
	}

	requirement := req.Subject.Requirement
	memory, exists := slot.Requirements[requirement]
	if !exists || memory.Superseded {
		return g.startRequirementChangeLocked(slot, requirement, verdict)
	}
	return g.evaluateRequirementMemoryLocked(slot, requirement, memory, verdict)
}

func (g *MacosTccConsentGate) createRequestRecordLocked(req AccessRequest, key RecordKey, verdict AccessVerdict) (AccessVerdict, error) {
	if len(g.records) >= g.cfg.MaxRecords {
		g.stats.RecordRejected++
		verdict.Decision = DecisionDenied
		verdict.Reason = ReasonRecordBudget
		return verdict, ErrRecordBudget
	}
	if g.stats.Pending >= g.cfg.MaxPending {
		g.stats.PendingRejected++
		verdict.Decision = DecisionDenied
		verdict.Reason = ReasonPendingBudget
		return verdict, ErrPendingBudget
	}

	now := g.now
	memory := &requirementMemory{
		Decision:     DecisionPending,
		Reason:       ReasonPending,
		Prompted:     true,
		DecisionTick: now,
	}
	slot := &consentSlot{
		Record: ConsentRecord{
			Service:      key.Service,
			Path:         key.Path,
			Requirement:  req.Subject.Requirement,
			Responsible:  key.Responsible,
			Decision:     DecisionPending,
			BoundTick:    now,
			DecisionTick: now,
		},
		Requirements: map[CodeRequirement]*requirementMemory{
			req.Subject.Requirement: memory,
		},
	}

	indexKey := subjectIndexKey{Service: key.Service, Path: key.Path}
	responsibleSet := g.subjects[indexKey]
	if responsibleSet == nil {
		responsibleSet = make(map[RecordKey]struct{})
		g.subjects[indexKey] = responsibleSet
	}
	if len(responsibleSet) > 0 {
		memory.Reason = ReasonResponsibleChanged
	}
	responsibleSet[key] = struct{}{}

	g.records[key] = slot
	g.stats.Records = len(g.records)
	g.stats.Pending++
	g.stats.Prompted++

	verdict.Decision = DecisionPending
	verdict.Prompted = true
	verdict.Reason = memory.Reason
	return verdict, nil
}

func (g *MacosTccConsentGate) startRequirementChangeLocked(slot *consentSlot, requirement CodeRequirement, verdict AccessVerdict) (AccessVerdict, error) {
	now := g.now
	memory := g.requirementMemoryLocked(slot, requirement)
	if slot.Record.Decision != DecisionPending && g.stats.Pending >= g.cfg.MaxPending {
		g.stats.PendingRejected++
		return pendingBudgetVerdict(verdict), ErrPendingBudget
	}
	memory.Decision = DecisionPending
	memory.Reason = ReasonRequirementChanged
	memory.Prompted = true
	memory.DecisionTick = now
	memory.SuppressUntil = 0
	memory.Superseded = false

	previousDecision := slot.Record.Decision
	g.transitionSlotDecisionLocked(slot, DecisionPending)
	slot.Record.LastDecision = previousDecision
	slot.Record.Invalidated = true
	slot.Record.SuppressUntil = 0
	g.stats.Invalidated++
	g.stats.Prompted++

	verdict.Decision = DecisionPending
	verdict.Prompted = true
	verdict.Reason = ReasonRequirementChanged
	return verdict, nil
}

func (g *MacosTccConsentGate) evaluateRequirementMemoryLocked(slot *consentSlot, requirement CodeRequirement, memory *requirementMemory, verdict AccessVerdict) (AccessVerdict, error) {
	now := g.now

	switch memory.Decision {
	case DecisionAllowed:
		if slot.Record.Decision != DecisionAllowed {
			g.transitionSlotDecisionLocked(slot, DecisionAllowed)
			slot.Record.Requirement = requirement
			slot.Record.Invalidated = false
			slot.Record.RematchTick = now
			slot.Record.LastDecision = DecisionAllowed
			if memory.DecisionTick > 0 {
				slot.Record.DecisionTick = memory.DecisionTick
			}
			g.stats.Rematched++
		}
		slot.Record.Invalidated = false
		verdict.Decision = DecisionAllowed
		verdict.Reason = ReasonAllowed
		return verdict, nil

	case DecisionDenied:
		if now < memory.SuppressUntil {
			if slot.Record.Decision != DecisionDenied {
				g.transitionSlotDecisionLocked(slot, DecisionDenied)
			}
			slot.Record.SuppressUntil = memory.SuppressUntil
			verdict.Decision = DecisionDenied
			verdict.Suppressed = true
			verdict.Reason = ReasonSuppressed
			g.stats.Suppressed++
			return verdict, nil
		}

		if slot.Record.Decision != DecisionPending && g.stats.Pending >= g.cfg.MaxPending {
			g.stats.PendingRejected++
			return pendingBudgetVerdict(verdict), ErrPendingBudget
		}
		memory.Decision = DecisionPending
		memory.Reason = ReasonPending
		memory.Prompted = true
		memory.DecisionTick = now
		memory.SuppressUntil = 0
		g.transitionSlotDecisionLocked(slot, DecisionPending)
		slot.Record.SuppressUntil = 0
		slot.Record.Invalidated = slot.Record.Requirement != requirement
		g.stats.Prompted++

		verdict.Decision = DecisionPending
		verdict.Prompted = true
		verdict.Reason = ReasonPending
		return verdict, nil

	case DecisionPending:
		if slot.Record.Decision != DecisionPending {
			if g.stats.Pending >= g.cfg.MaxPending {
				g.stats.PendingRejected++
				return pendingBudgetVerdict(verdict), ErrPendingBudget
			}
			g.transitionSlotDecisionLocked(slot, DecisionPending)
		}
		if slot.Record.Requirement != requirement {
			slot.Record.Invalidated = true
		}
		if memory.Reason == "" {
			memory.Reason = ReasonPending
		}
		verdict.Decision = DecisionPending
		verdict.Prompted = false
		verdict.Reason = memory.Reason
		return verdict, nil

	default:
		if slot.Record.Decision != DecisionPending && g.stats.Pending >= g.cfg.MaxPending {
			g.stats.PendingRejected++
			return pendingBudgetVerdict(verdict), ErrPendingBudget
		}
		memory.Decision = DecisionPending
		memory.Reason = ReasonPending
		memory.Prompted = true
		memory.DecisionTick = now
		g.transitionSlotDecisionLocked(slot, DecisionPending)
		g.stats.Prompted++
		verdict.Decision = DecisionPending
		verdict.Prompted = true
		verdict.Reason = ReasonPending
		return verdict, nil
	}
}

func memoryIsActiveAllowed(slot *consentSlot, requirement CodeRequirement) bool {
	memory := slot.Requirements[requirement]
	return memory != nil && memory.Decision == DecisionAllowed && !memory.Superseded
}

func pendingBudgetVerdict(verdict AccessVerdict) AccessVerdict {
	verdict.Decision = DecisionDenied
	verdict.Prompted = false
	verdict.Suppressed = false
	verdict.Reason = ReasonPendingBudget
	return verdict
}

func (g *MacosTccConsentGate) requirementMemoryLocked(slot *consentSlot, requirement CodeRequirement) *requirementMemory {
	memory := slot.Requirements[requirement]
	if memory == nil {
		memory = &requirementMemory{}
		slot.Requirements[requirement] = memory
	}
	return memory
}

func (g *MacosTccConsentGate) transitionSlotDecisionLocked(slot *consentSlot, next string) {
	previous := slot.Record.Decision
	if previous == next {
		return
	}
	switch previous {
	case DecisionAllowed:
		g.stats.Allowed--
	case DecisionPending:
		g.stats.Pending--
	}
	switch next {
	case DecisionAllowed:
		g.stats.Allowed++
	case DecisionPending:
		g.stats.Pending++
	}
	slot.Record.Decision = next
}

func validateAccessRequest(request AccessRequest) error {
	if request.Service == "" ||
		request.Subject.Path == "" ||
		!validCodeRequirement(request.Subject.Requirement) ||
		request.Subject.Responsible.Path == "" ||
		request.Subject.Responsible.AuditToken == "" {
		return ErrInvalidRequest
	}
	return nil
}

func validRecordKey(key RecordKey) bool {
	return key.Service != "" &&
		key.Path != "" &&
		key.Responsible.Path != "" &&
		key.Responsible.AuditToken != ""
}

func validCodeRequirement(requirement CodeRequirement) bool {
	return requirement.TeamID != "" &&
		requirement.SigningID != "" &&
		requirement.RequirementHash != ""
}

func recordKeyOfRecord(record ConsentRecord) RecordKey {
	return RecordKey{
		Service:     record.Service,
		Path:        record.Path,
		Responsible: record.Responsible,
	}
}

func compareRecordKey(left, right RecordKey) int {
	if left.Service != right.Service {
		if left.Service < right.Service {
			return -1
		}
		return 1
	}
	if left.Path != right.Path {
		if left.Path < right.Path {
			return -1
		}
		return 1
	}
	if left.Responsible.Path != right.Responsible.Path {
		if left.Responsible.Path < right.Responsible.Path {
			return -1
		}
		return 1
	}
	if left.Responsible.AuditToken != right.Responsible.AuditToken {
		if left.Responsible.AuditToken < right.Responsible.AuditToken {
			return -1
		}
		return 1
	}
	return 0
}

func compareRequirement(left, right CodeRequirement) int {
	if left.TeamID != right.TeamID {
		if left.TeamID < right.TeamID {
			return -1
		}
		return 1
	}
	if left.SigningID != right.SigningID {
		if left.SigningID < right.SigningID {
			return -1
		}
		return 1
	}
	if left.RequirementHash != right.RequirementHash {
		if left.RequirementHash < right.RequirementHash {
			return -1
		}
		return 1
	}
	return 0
}

func reasonForDecision(decision string) string {
	switch decision {
	case DecisionAllowed:
		return ReasonAllowed
	case DecisionDenied:
		return ReasonDenied
	default:
		return ReasonPending
	}
}
