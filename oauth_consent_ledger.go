package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while registering clients, requesting consent, approving,
// denying, revoking and amending consent.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrClientExists    = errors.New("client already registered")
	ErrClientMissing   = errors.New("client not found")
	ErrClientLimit     = errors.New("client limit reached")
	ErrRequestExists   = errors.New("consent request already registered")
	ErrRequestMissing  = errors.New("consent request not found")
	ErrRequestLimit    = errors.New("consent request limit reached")
	ErrRequestState    = errors.New("consent request is not in the required state")
	ErrConsentMissing  = errors.New("consent not found")
	ErrConsentExists   = errors.New("active consent already granted")
	ErrConsentLimit    = errors.New("consent limit reached")
	ErrConsentState    = errors.New("consent is not in the required state")
	ErrUserLimit       = errors.New("user active consent limit reached")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Consent request statuses kept by the ledger.
const (
	RequestPending  = "pending"
	RequestApproved = "approved"
	RequestDenied   = "denied"
)

// Consent statuses kept by the ledger.
const (
	ConsentActive  = "active"
	ConsentRevoked = "revoked"
)

// OAuthConsentConfig bounds one OAuth consent ledger.
type OAuthConsentConfig struct {
	MaxClients   int // registered clients
	MaxRequests  int // consent request records
	MaxConsents  int // consent records
	MaxPerClient int // consent request records one client may hold
	MaxPerUser   int // active consents one user may hold
	MaxScopes    int // scopes one request or consent may carry
	AuditBudget  int // client index entries inspected by one audit pass
}

// ClientSpec asks to register one OAuth client.
type ClientSpec struct {
	ClientID   string
	ScopeLimit int
}

// Client is the visible definition of one OAuth client.
type Client struct {
	ClientID   string
	ScopeLimit int
	Version    uint64
	Sequence   uint64
	Generation uint64
}

// ConsentRequestSpec asks one user to authorize one client.
type ConsentRequestSpec struct {
	RequestID string
	ClientID  string
	UserID    string
	Scopes    []string
}

// RequestReport is the outcome of opening one consent request.
type RequestReport struct {
	RequestID      string
	ClientID       string
	UserID         string
	Scopes         []string
	Status         string
	ClientRequests int // request records the client holds after this request
	Generation     uint64
}

// ConsentRequest is the visible state of one authorization request.
type ConsentRequest struct {
	RequestID  string
	ClientID   string
	UserID     string
	Scopes     []string
	Status     string
	Sequence   uint64
	Generation uint64
}

// Consent is the visible record of one granted authorization.
type Consent struct {
	ConsentID  string
	RequestID  string
	ClientID   string
	UserID     string
	Scopes     []string
	Status     string
	Version    uint64
	Sequence   uint64
	Generation uint64
}

// ConsentReport is the outcome of approving one request.
type ConsentReport struct {
	ConsentID  string
	RequestID  string
	ClientID   string
	UserID     string
	Scopes     []string
	Active     int // active consents the user holds after this approval
	Generation uint64
}

// ClientSummary aggregates the authorization records of one client.
type ClientSummary struct {
	ClientID   string
	Requests   int
	Approved   int
	Denied     int
	Consents   int
	Active     int
	Revoked    int
	Generation uint64
}

// AuditReport is the outcome of one bounded client index pass.
type AuditReport struct {
	Examined   int
	Repaired   int
	Retained   int
	BudgetLeft int
	Generation uint64
}

// ConsentStats counts the activity of one consent ledger.
type ConsentStats struct {
	Clients     int
	Requests    int
	Pending     int
	Approved    int
	Denied      int
	Consents    int
	Active      int
	Revoked     int
	Registered  int64
	Revised     int64
	Requested   int64
	Approvals   int64
	Denials     int64
	Amendments  int64
	Revocations int64
	Rotations   int64
	Repaired    int64
	Rejected    int64
	Generation  uint64
}

// clientRecord is one client plus its private request and consent indexes.
type clientRecord struct {
	client     Client
	requestIDs []string
	consentIDs []string
	gen        uint64
}

// requestRecord is one consent request plus the private consent it produced.
type requestRecord struct {
	request   ConsentRequest
	consentID string
}

// userRecord is the private consent index of one user.
type userRecord struct {
	consentIDs []string
	active     int
	gen        uint64
}

// OAuthConsentLedger arbitrates client definitions, consent requests, consent
// records and the client, user and scope indexes over one shared generation and
// audit budget.
type OAuthConsentLedger struct {
	cfg OAuthConsentConfig

	mu           sync.Mutex
	generation   uint64
	sequence     uint64
	cursor       int
	clients      map[string]*clientRecord
	clientIDs    []string
	requests     map[string]*requestRecord
	requestIDs   []string
	consents     map[string]*Consent
	consentIDs   []string
	users        map[string]*userRecord
	userIDs      []string
	activeByPair map[string]string
	scopeUsage   map[string]int
	lastAudit    AuditReport
	stats        ConsentStats
}

// NewOAuthConsentLedger builds a usable, empty ledger with the given bounds.
// The ledger starts at generation 1.
func NewOAuthConsentLedger(cfg OAuthConsentConfig) *OAuthConsentLedger {
	return &OAuthConsentLedger{
		cfg:          cfg,
		generation:   1,
		clients:      make(map[string]*clientRecord),
		requests:     make(map[string]*requestRecord),
		consents:     make(map[string]*Consent),
		users:        make(map[string]*userRecord),
		activeByPair: make(map[string]string),
		scopeUsage:   make(map[string]int),
		stats:        ConsentStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *OAuthConsentLedger) Config() OAuthConsentConfig {
	return l.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// client, request and consent in place. Invalid bounds are rejected unchanged.
func (l *OAuthConsentLedger) Configure(cfg OAuthConsentConfig) error {
	return errNotImplemented
}

// Generation reports the current ledger generation.
func (l *OAuthConsentLedger) Generation() uint64 {
	return l.generation
}

// RotateGeneration advances the generation and reports the new one. Every
// client index entry written before the rotation is rebuilt by later audit
// passes.
func (l *OAuthConsentLedger) RotateGeneration() uint64 {
	return 0
}

// RegisterClient defines one OAuth client with its scope limit. Empty
// identifiers, scope limits outside the bounds and duplicate clients are
// rejected.
func (l *OAuthConsentLedger) RegisterClient(spec ClientSpec) (Client, error) {
	return Client{}, errNotImplemented
}

// ReviseClient replaces the scope limit of one client and advances its version.
// Requests and consents already granted keep their scopes.
func (l *OAuthConsentLedger) ReviseClient(clientID string, scopeLimit int) (Client, error) {
	return Client{}, errNotImplemented
}

// Client reports one registered client.
func (l *OAuthConsentLedger) Client(clientID string) (Client, bool) {
	if rec, ok := l.clients[clientID]; ok {
		return rec.client, true
	}
	return Client{}, false
}

// Clients reports every registered client in registration order.
func (l *OAuthConsentLedger) Clients() []Client {
	if len(l.clientIDs) == 0 {
		return nil
	}
	out := make([]Client, 0, len(l.clientIDs))
	for _, clientID := range l.clientIDs {
		if rec, ok := l.clients[clientID]; ok {
			out = append(out, rec.client)
		}
	}
	return out
}

// ClientCount reports how many clients are registered.
func (l *OAuthConsentLedger) ClientCount() int {
	return len(l.clients)
}

// RequestConsent opens one pending authorization request for a registered
// client. Empty identifiers, empty or repeated scopes, scopes beyond the client
// limit, duplicate request identifiers and a full client or request table are
// rejected.
func (l *OAuthConsentLedger) RequestConsent(spec ConsentRequestSpec) (RequestReport, error) {
	return RequestReport{}, errNotImplemented
}

// Approve grants one pending request exactly once. The pending check, the
// active-consent check, the per-user check and the consent write are one atomic
// step: when several callers race with the same request exactly one may
// succeed.
func (l *OAuthConsentLedger) Approve(requestID string) (ConsentReport, error) {
	return ConsentReport{}, errNotImplemented
}

// Deny rejects one pending request and leaves no consent record.
func (l *OAuthConsentLedger) Deny(requestID string) (ConsentRequest, error) {
	return ConsentRequest{}, errNotImplemented
}

// Revoke revokes one active consent. Revoked and unknown consents are
// rejected.
func (l *OAuthConsentLedger) Revoke(consentID string) (Consent, error) {
	return Consent{}, errNotImplemented
}

// AmendConsent replaces the scopes of one active consent, advances its version
// and keeps the grant active.
func (l *OAuthConsentLedger) AmendConsent(consentID string, scopes []string) (Consent, error) {
	return Consent{}, errNotImplemented
}

// Request reports one consent request.
func (l *OAuthConsentLedger) Request(requestID string) (ConsentRequest, bool) {
	if rec, ok := l.requests[requestID]; ok {
		return cloneConsentRequest(rec.request), true
	}
	return ConsentRequest{}, false
}

// Consent reports one consent record.
func (l *OAuthConsentLedger) Consent(consentID string) (Consent, bool) {
	if consent, ok := l.consents[consentID]; ok {
		return cloneConsent(*consent), true
	}
	return Consent{}, false
}

// Consents reports every consent record in grant order.
func (l *OAuthConsentLedger) Consents() []Consent {
	if len(l.consentIDs) == 0 {
		return nil
	}
	out := make([]Consent, 0, len(l.consentIDs))
	for _, consentID := range l.consentIDs {
		if consent, ok := l.consents[consentID]; ok {
			out = append(out, cloneConsent(*consent))
		}
	}
	return out
}

// ConsentCount reports how many consent records the ledger holds.
func (l *OAuthConsentLedger) ConsentCount() int {
	return len(l.consents)
}

// ConsentFor reports the active consent one user granted to one client.
func (l *OAuthConsentLedger) ConsentFor(clientID, userID string) (Consent, bool) {
	consentID, ok := l.activeByPair[consentPair(clientID, userID)]
	if !ok {
		return Consent{}, false
	}
	if consent, ok := l.consents[consentID]; ok {
		return cloneConsent(*consent), true
	}
	return Consent{}, false
}

// ClientConsents reports the first limit consent records of one client in grant
// order. A non-positive limit reports no consent.
func (l *OAuthConsentLedger) ClientConsents(clientID string, limit int) []Consent {
	if limit <= 0 {
		return nil
	}
	rec, ok := l.clients[clientID]
	if !ok || len(rec.consentIDs) == 0 {
		return nil
	}
	if limit > len(rec.consentIDs) {
		limit = len(rec.consentIDs)
	}
	out := make([]Consent, 0, limit)
	for _, consentID := range rec.consentIDs[:limit] {
		if consent, ok := l.consents[consentID]; ok {
			out = append(out, cloneConsent(*consent))
		}
	}
	return out
}

// UserConsents reports every consent record of one user in grant order.
func (l *OAuthConsentLedger) UserConsents(userID string) []Consent {
	rec, ok := l.users[userID]
	if !ok || len(rec.consentIDs) == 0 {
		return nil
	}
	out := make([]Consent, 0, len(rec.consentIDs))
	for _, consentID := range rec.consentIDs {
		if consent, ok := l.consents[consentID]; ok {
			out = append(out, cloneConsent(*consent))
		}
	}
	return out
}

// UserConsentCount reports how many consent records one user holds.
func (l *OAuthConsentLedger) UserConsentCount(userID string) int {
	if rec, ok := l.users[userID]; ok {
		return len(rec.consentIDs)
	}
	return 0
}

// ActiveConsentCount reports how many active consents one user holds.
func (l *OAuthConsentLedger) ActiveConsentCount(userID string) int {
	if rec, ok := l.users[userID]; ok {
		return rec.active
	}
	return 0
}

// ClientSummary reports the client aggregate.
func (l *OAuthConsentLedger) ClientSummary(clientID string) (ClientSummary, bool) {
	rec, ok := l.clients[clientID]
	if !ok {
		return ClientSummary{}, false
	}
	summary := ClientSummary{
		ClientID:   clientID,
		Requests:   len(rec.requestIDs),
		Consents:   len(rec.consentIDs),
		Generation: l.generation,
	}
	for _, requestID := range rec.requestIDs {
		if request, ok := l.requests[requestID]; ok {
			switch request.request.Status {
			case RequestApproved:
				summary.Approved++
			case RequestDenied:
				summary.Denied++
			}
		}
	}
	for _, consentID := range rec.consentIDs {
		if consent, ok := l.consents[consentID]; ok {
			switch consent.Status {
			case ConsentActive:
				summary.Active++
			case ConsentRevoked:
				summary.Revoked++
			}
		}
	}
	return summary, true
}

// ScopeUsage reports how many active consents carry one scope.
func (l *OAuthConsentLedger) ScopeUsage(scope string) int {
	return l.scopeUsage[scope]
}

// Audit rebuilds the visible counters of the next client index entries. One
// pass inspects at most AuditBudget client entries, resumes where the previous
// pass stopped and never moves requests or consents.
func (l *OAuthConsentLedger) Audit() (AuditReport, error) {
	return AuditReport{}, errNotImplemented
}

// LastAudit reports the outcome of the most recent audit pass.
func (l *OAuthConsentLedger) LastAudit() AuditReport {
	return l.lastAudit
}

// Stats reports the counters of the ledger.
func (l *OAuthConsentLedger) Stats() ConsentStats {
	return l.stats
}

// Snapshot exports the ledger as opaque bytes.
func (l *OAuthConsentLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with one snapshot atomically. The
// snapshot carries its own bounds.
func (l *OAuthConsentLedger) Restore(data []byte) error {
	return errNotImplemented
}

// consentSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal client, user or scope
// indexes directly.
type consentSnapshot struct {
	Version    int
	Config     OAuthConsentConfig
	Generation uint64
	Sequence   uint64
	Cursor     int
	Clients    []Client
	Requests   []ConsentRequest
	Consents   []Consent
	LastAudit  AuditReport
	Stats      ConsentStats
}

// validOAuthConsentConfig reports whether the bounds are usable.
func validOAuthConsentConfig(cfg OAuthConsentConfig) bool {
	return cfg.MaxClients > 0 &&
		cfg.MaxRequests > 0 &&
		cfg.MaxConsents > 0 &&
		cfg.MaxPerClient > 0 &&
		cfg.MaxPerUser > 0 &&
		cfg.MaxScopes > 0 &&
		cfg.AuditBudget > 0
}

// consentPair is the private key of one client and user combination.
func consentPair(clientID, userID string) string {
	return clientID + "\x00" + userID
}

// cloneConsentRequest copies one request so callers cannot alias the internal
// scope slice.
func cloneConsentRequest(request ConsentRequest) ConsentRequest {
	return ConsentRequest{
		RequestID:  request.RequestID,
		ClientID:   request.ClientID,
		UserID:     request.UserID,
		Scopes:     append([]string(nil), request.Scopes...),
		Status:     request.Status,
		Sequence:   request.Sequence,
		Generation: request.Generation,
	}
}

// cloneConsent copies one consent so callers cannot alias the internal scope
// slice.
func cloneConsent(consent Consent) Consent {
	return Consent{
		ConsentID:  consent.ConsentID,
		RequestID:  consent.RequestID,
		ClientID:   consent.ClientID,
		UserID:     consent.UserID,
		Scopes:     append([]string(nil), consent.Scopes...),
		Status:     consent.Status,
		Version:    consent.Version,
		Sequence:   consent.Sequence,
		Generation: consent.Generation,
	}
}

// marshalConsentSnapshot encodes a snapshot.
func marshalConsentSnapshot(snap consentSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
