package task

import (
	"errors"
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

// MacosTccConsentGate owns consent records keyed by service, executable path
// and responsible process, and answers access requests deterministically.
type MacosTccConsentGate struct {
	cfg ConsentConfig
	mu  sync.Mutex
}

// NewMacosTccConsentGate builds an empty gate with the given bounds.
func NewMacosTccConsentGate(cfg ConsentConfig) *MacosTccConsentGate {
	return &MacosTccConsentGate{cfg: cfg}
}

// Config returns the bounds the gate was built with.
func (g *MacosTccConsentGate) Config() ConsentConfig {
	return g.cfg
}

// AdvanceTo moves the logical clock forward.
func (g *MacosTccConsentGate) AdvanceTo(tick int64) error {
	return errNotImplemented
}

// Now returns the current logical clock.
func (g *MacosTccConsentGate) Now() int64 {
	return 0
}

// Request decides whether the presented subject may use the service.
func (g *MacosTccConsentGate) Request(req AccessRequest) (AccessVerdict, error) {
	return AccessVerdict{}, errNotImplemented
}

// Grant records an allow decision bound to the given code requirement.
func (g *MacosTccConsentGate) Grant(key RecordKey, req CodeRequirement) (ConsentRecord, error) {
	return ConsentRecord{}, errNotImplemented
}

// Deny records a deny decision and opens a suppression window.
func (g *MacosTccConsentGate) Deny(key RecordKey, req CodeRequirement) (ConsentRecord, error) {
	return ConsentRecord{}, errNotImplemented
}

// Revoke invalidates a consent record immediately.
func (g *MacosTccConsentGate) Revoke(key RecordKey) (ConsentRecord, error) {
	return ConsentRecord{}, errNotImplemented
}

// Record returns one consent record.
func (g *MacosTccConsentGate) Record(key RecordKey) (ConsentRecord, bool) {
	return ConsentRecord{}, false
}

// Records returns all consent records in deterministic order.
func (g *MacosTccConsentGate) Records() []ConsentRecord {
	return nil
}

// Stats reports the current consent counters.
func (g *MacosTccConsentGate) Stats() ConsentStats {
	return ConsentStats{}
}

// Snapshot exports records, decisions, revocation marks and clock state.
func (g *MacosTccConsentGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *MacosTccConsentGate) Restore(data []byte) error {
	return errNotImplemented
}
