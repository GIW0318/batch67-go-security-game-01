package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
)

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
	requests   int
	approved   int
	denied     int
	consents   int
	active     int
	revoked    int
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

	mu           sync.RWMutex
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
	activeByPair map[consentPairKey]string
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
		activeByPair: make(map[consentPairKey]string),
		scopeUsage:   make(map[string]int),
		stats:        ConsentStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *OAuthConsentLedger) Config() OAuthConsentConfig {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// client, request and consent in place. Invalid bounds are rejected unchanged.
func (l *OAuthConsentLedger) Configure(cfg OAuthConsentConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validOAuthConsentConfig(cfg) {
		return l.reject(ErrInvalidArgument)
	}
	l.cfg = cfg
	l.generation++
	l.cursor = 0
	l.stats.Generation = l.generation
	return nil
}

// Generation reports the current ledger generation.
func (l *OAuthConsentLedger) Generation() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.generation
}

// RotateGeneration advances the generation and reports the new one. Every
// client index entry written before the rotation is rebuilt by later audit
// passes.
func (l *OAuthConsentLedger) RotateGeneration() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	l.cursor = 0
	l.stats.Generation = l.generation
	l.stats.Rotations++
	return l.generation
}

// RegisterClient defines one OAuth client with its scope limit. Empty
// identifiers, scope limits outside the bounds and duplicate clients are
// rejected.
func (l *OAuthConsentLedger) RegisterClient(spec ClientSpec) (Client, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validIdentifier(spec.ClientID) || spec.ScopeLimit <= 0 || spec.ScopeLimit > l.cfg.MaxScopes {
		return Client{}, l.reject(ErrInvalidArgument)
	}
	if _, ok := l.clients[spec.ClientID]; ok {
		return Client{}, l.reject(ErrClientExists)
	}
	if len(l.clients) >= l.cfg.MaxClients {
		return Client{}, l.reject(ErrClientLimit)
	}
	l.sequence++
	client := Client{
		ClientID:   spec.ClientID,
		ScopeLimit: spec.ScopeLimit,
		Version:    1,
		Sequence:   l.sequence,
		Generation: l.generation,
	}
	l.clients[spec.ClientID] = &clientRecord{client: client, gen: l.generation}
	l.clientIDs = append(l.clientIDs, spec.ClientID)
	l.stats.Clients = len(l.clients)
	l.stats.Registered++
	return client, nil
}

// ReviseClient replaces the scope limit of one client and advances its version.
// Requests and consents already granted keep their scopes.
func (l *OAuthConsentLedger) ReviseClient(clientID string, scopeLimit int) (Client, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validIdentifier(clientID) || scopeLimit <= 0 || scopeLimit > l.cfg.MaxScopes {
		return Client{}, l.reject(ErrInvalidArgument)
	}
	rec, ok := l.clients[clientID]
	if !ok {
		return Client{}, l.reject(ErrClientMissing)
	}
	l.sequence++
	rec.client.ScopeLimit = scopeLimit
	rec.client.Version++
	rec.client.Sequence = l.sequence
	rec.client.Generation = l.generation
	rec.gen = l.generation
	l.stats.Revised++
	return rec.client, nil
}

// Client reports one registered client.
func (l *OAuthConsentLedger) Client(clientID string) (Client, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if rec, ok := l.clients[clientID]; ok {
		return rec.client, true
	}
	return Client{}, false
}

// Clients reports every registered client in registration order.
func (l *OAuthConsentLedger) Clients() []Client {
	l.mu.RLock()
	defer l.mu.RUnlock()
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
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.clients)
}

// RequestConsent opens one pending authorization request for a registered
// client. Empty identifiers, empty or repeated scopes, scopes beyond the client
// limit, duplicate request identifiers and a full client or request table are
// rejected.
func (l *OAuthConsentLedger) RequestConsent(spec ConsentRequestSpec) (RequestReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validIdentifier(spec.RequestID) || !validIdentifier(spec.ClientID) || !validIdentifier(spec.UserID) {
		return RequestReport{}, l.reject(ErrInvalidArgument)
	}
	if _, ok := l.requests[spec.RequestID]; ok {
		return RequestReport{}, l.reject(ErrRequestExists)
	}
	clientRec, ok := l.clients[spec.ClientID]
	if !ok {
		return RequestReport{}, l.reject(ErrClientMissing)
	}
	scopeLimit := l.cfg.MaxScopes
	if clientRec.client.ScopeLimit < scopeLimit {
		scopeLimit = clientRec.client.ScopeLimit
	}
	if !validConsentScopes(spec.Scopes, scopeLimit) {
		return RequestReport{}, l.reject(ErrInvalidArgument)
	}
	if len(clientRec.requestIDs) >= l.cfg.MaxPerClient {
		return RequestReport{}, l.reject(ErrClientLimit)
	}
	if len(l.requests) >= l.cfg.MaxRequests {
		return RequestReport{}, l.reject(ErrRequestLimit)
	}
	l.sequence++
	request := ConsentRequest{
		RequestID:  spec.RequestID,
		ClientID:   spec.ClientID,
		UserID:     spec.UserID,
		Scopes:     cloneScopes(spec.Scopes),
		Status:     RequestPending,
		Sequence:   l.sequence,
		Generation: l.generation,
	}
	l.requests[spec.RequestID] = &requestRecord{request: request}
	l.requestIDs = append(l.requestIDs, spec.RequestID)
	clientRec.requestIDs = append(clientRec.requestIDs, spec.RequestID)
	clientRec.requests++
	clientRec.gen = l.generation
	l.stats.Requests = len(l.requests)
	l.stats.Pending++
	l.stats.Requested++
	return RequestReport{
		RequestID:      request.RequestID,
		ClientID:       request.ClientID,
		UserID:         request.UserID,
		Scopes:         cloneScopes(request.Scopes),
		Status:         request.Status,
		ClientRequests: len(clientRec.requestIDs),
		Generation:     l.generation,
	}, nil
}

// Approve grants one pending request exactly once. The pending check, the
// active-consent check, the per-user check and the consent write are one atomic
// step: when several callers race with the same request exactly one may
// succeed.
func (l *OAuthConsentLedger) Approve(requestID string) (ConsentReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec, ok := l.requests[requestID]
	if !ok {
		return ConsentReport{}, l.reject(ErrRequestMissing)
	}
	if rec.request.Status != RequestPending {
		return ConsentReport{}, l.reject(ErrRequestState)
	}
	if _, ok := l.activeByPair[consentPair(rec.request.ClientID, rec.request.UserID)]; ok {
		return ConsentReport{}, l.reject(ErrConsentExists)
	}
	if len(l.consents) >= l.cfg.MaxConsents {
		return ConsentReport{}, l.reject(ErrConsentLimit)
	}
	active := 0
	if userRec, ok := l.users[rec.request.UserID]; ok {
		active = userRec.active
	}
	if active >= l.cfg.MaxPerUser {
		return ConsentReport{}, l.reject(ErrUserLimit)
	}
	clientRec, ok := l.clients[rec.request.ClientID]
	if !ok {
		return ConsentReport{}, l.reject(ErrClientMissing)
	}

	l.sequence++
	sequence := l.sequence
	consentID := "consent-" + strconv.FormatUint(sequence, 10)
	for {
		if _, exists := l.consents[consentID]; !exists {
			break
		}
		l.sequence++
		sequence = l.sequence
		consentID = "consent-" + strconv.FormatUint(sequence, 10)
	}
	consent := &Consent{
		ConsentID:  consentID,
		RequestID:  rec.request.RequestID,
		ClientID:   rec.request.ClientID,
		UserID:     rec.request.UserID,
		Scopes:     cloneScopes(rec.request.Scopes),
		Status:     ConsentActive,
		Version:    1,
		Sequence:   sequence,
		Generation: l.generation,
	}
	l.consents[consentID] = consent
	l.consentIDs = append(l.consentIDs, consentID)

	rec.request.Status = RequestApproved
	rec.request.Sequence = sequence
	rec.request.Generation = l.generation
	rec.consentID = consentID

	clientRec.consentIDs = append(clientRec.consentIDs, consentID)
	clientRec.approved++
	clientRec.consents++
	clientRec.active++
	clientRec.gen = l.generation

	userRec, ok := l.users[consent.UserID]
	if !ok {
		userRec = &userRecord{gen: l.generation}
		l.users[consent.UserID] = userRec
		l.userIDs = append(l.userIDs, consent.UserID)
	}
	userRec.consentIDs = append(userRec.consentIDs, consentID)
	userRec.active++
	userRec.gen = l.generation

	l.activeByPair[consentPair(consent.ClientID, consent.UserID)] = consentID
	for _, scope := range consent.Scopes {
		l.scopeUsage[scope]++
	}

	l.stats.Pending--
	l.stats.Approved++
	l.stats.Consents = len(l.consents)
	l.stats.Active++
	l.stats.Approvals++
	return ConsentReport{
		ConsentID:  consentID,
		RequestID:  consent.RequestID,
		ClientID:   consent.ClientID,
		UserID:     consent.UserID,
		Scopes:     cloneScopes(consent.Scopes),
		Active:     userRec.active,
		Generation: l.generation,
	}, nil
}

// Deny rejects one pending request and leaves no consent record.
func (l *OAuthConsentLedger) Deny(requestID string) (ConsentRequest, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec, ok := l.requests[requestID]
	if !ok {
		return ConsentRequest{}, l.reject(ErrRequestMissing)
	}
	if rec.request.Status != RequestPending {
		return ConsentRequest{}, l.reject(ErrRequestState)
	}
	clientRec, ok := l.clients[rec.request.ClientID]
	if !ok {
		return ConsentRequest{}, l.reject(ErrClientMissing)
	}
	l.sequence++
	rec.request.Status = RequestDenied
	rec.request.Sequence = l.sequence
	rec.request.Generation = l.generation
	clientRec.denied++
	clientRec.gen = l.generation
	l.stats.Pending--
	l.stats.Denied++
	l.stats.Denials++
	return cloneConsentRequest(rec.request), nil
}

// Revoke revokes one active consent. Revoked and unknown consents are
// rejected.
func (l *OAuthConsentLedger) Revoke(consentID string) (Consent, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	consent, ok := l.consents[consentID]
	if !ok {
		return Consent{}, l.reject(ErrConsentMissing)
	}
	if consent.Status != ConsentActive {
		return Consent{}, l.reject(ErrConsentState)
	}
	l.sequence++
	consent.Status = ConsentRevoked
	consent.Sequence = l.sequence
	consent.Generation = l.generation
	delete(l.activeByPair, consentPair(consent.ClientID, consent.UserID))
	if userRec, ok := l.users[consent.UserID]; ok {
		if userRec.active > 0 {
			userRec.active--
		}
		userRec.gen = l.generation
	}
	for _, scope := range consent.Scopes {
		if count := l.scopeUsage[scope]; count <= 1 {
			delete(l.scopeUsage, scope)
		} else {
			l.scopeUsage[scope] = count - 1
		}
	}
	if clientRec, ok := l.clients[consent.ClientID]; ok {
		if clientRec.active > 0 {
			clientRec.active--
		}
		clientRec.revoked++
		clientRec.gen = l.generation
	}
	l.stats.Active--
	l.stats.Revoked++
	l.stats.Revocations++
	return cloneConsent(*consent), nil
}

// AmendConsent replaces the scopes of one active consent, advances its version
// and keeps the grant active.
func (l *OAuthConsentLedger) AmendConsent(consentID string, scopes []string) (Consent, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	consent, ok := l.consents[consentID]
	if !ok {
		return Consent{}, l.reject(ErrConsentMissing)
	}
	if consent.Status != ConsentActive {
		return Consent{}, l.reject(ErrConsentState)
	}
	clientRec, ok := l.clients[consent.ClientID]
	if !ok {
		return Consent{}, l.reject(ErrClientMissing)
	}
	scopeLimit := l.cfg.MaxScopes
	if clientRec.client.ScopeLimit < scopeLimit {
		scopeLimit = clientRec.client.ScopeLimit
	}
	if !validConsentScopes(scopes, scopeLimit) {
		return Consent{}, l.reject(ErrInvalidArgument)
	}
	l.sequence++
	for _, scope := range consent.Scopes {
		if count := l.scopeUsage[scope]; count <= 1 {
			delete(l.scopeUsage, scope)
		} else {
			l.scopeUsage[scope] = count - 1
		}
	}
	consent.Scopes = cloneScopes(scopes)
	for _, scope := range consent.Scopes {
		l.scopeUsage[scope]++
	}
	consent.Version++
	consent.Sequence = l.sequence
	consent.Generation = l.generation
	clientRec.gen = l.generation
	if userRec, ok := l.users[consent.UserID]; ok {
		userRec.gen = l.generation
	}
	l.stats.Amendments++
	return cloneConsent(*consent), nil
}

// Request reports one consent request.
func (l *OAuthConsentLedger) Request(requestID string) (ConsentRequest, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if rec, ok := l.requests[requestID]; ok {
		return cloneConsentRequest(rec.request), true
	}
	return ConsentRequest{}, false
}

// Consent reports one consent record.
func (l *OAuthConsentLedger) Consent(consentID string) (Consent, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if consent, ok := l.consents[consentID]; ok {
		return cloneConsent(*consent), true
	}
	return Consent{}, false
}

// Consents reports every consent record in grant order.
func (l *OAuthConsentLedger) Consents() []Consent {
	l.mu.RLock()
	defer l.mu.RUnlock()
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
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.consents)
}

// ConsentFor reports the active consent one user granted to one client.
func (l *OAuthConsentLedger) ConsentFor(clientID, userID string) (Consent, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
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
	l.mu.RLock()
	defer l.mu.RUnlock()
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
	l.mu.RLock()
	defer l.mu.RUnlock()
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
	l.mu.RLock()
	defer l.mu.RUnlock()
	if rec, ok := l.users[userID]; ok {
		return len(rec.consentIDs)
	}
	return 0
}

// ActiveConsentCount reports how many active consents one user holds.
func (l *OAuthConsentLedger) ActiveConsentCount(userID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if rec, ok := l.users[userID]; ok {
		return rec.active
	}
	return 0
}

// ClientSummary reports the client aggregate.
func (l *OAuthConsentLedger) ClientSummary(clientID string) (ClientSummary, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	rec, ok := l.clients[clientID]
	if !ok {
		return ClientSummary{}, false
	}
	summary := ClientSummary{
		ClientID:   clientID,
		Requests:   rec.requests,
		Approved:   rec.approved,
		Denied:     rec.denied,
		Consents:   rec.consents,
		Active:     rec.active,
		Revoked:    rec.revoked,
		Generation: l.generation,
	}
	return summary, true
}

// ScopeUsage reports how many active consents carry one scope.
func (l *OAuthConsentLedger) ScopeUsage(scope string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.scopeUsage[scope]
}

// Audit rebuilds the visible counters of the next client index entries. One
// pass inspects at most AuditBudget client entries, resumes where the previous
// pass stopped and never moves requests or consents.
func (l *OAuthConsentLedger) Audit() (AuditReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	budget := l.cfg.AuditBudget
	if budget > 32 {
		budget = 32
	}
	report := AuditReport{Generation: l.generation}
	count := len(l.clientIDs)
	if count == 0 {
		report.BudgetLeft = budget
		l.lastAudit = report
		return report, nil
	}
	if l.cursor < 0 || l.cursor >= count {
		l.cursor = 0
	}
	scanned := 0
	for report.Examined < budget && scanned < count {
		clientID := l.clientIDs[l.cursor]
		rec, ok := l.clients[clientID]
		if ok {
			if rec.gen == l.generation {
				report.Retained++
			} else {
				rec.gen = l.generation
				report.Repaired++
				l.stats.Repaired++
			}
		}
		report.Examined++
		scanned++
		l.cursor++
		if l.cursor >= count {
			l.cursor = 0
			break
		}
	}
	report.BudgetLeft = budget - report.Examined
	l.lastAudit = report
	return report, nil
}

// LastAudit reports the outcome of the most recent audit pass.
func (l *OAuthConsentLedger) LastAudit() AuditReport {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.lastAudit
}

// Stats reports the counters of the ledger.
func (l *OAuthConsentLedger) Stats() ConsentStats {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats
}

// Snapshot exports the ledger as opaque bytes.
func (l *OAuthConsentLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	clients := make([]Client, 0, len(l.clientIDs))
	clientIndexGenerations := make([]uint64, 0, len(l.clientIDs))
	for _, clientID := range l.clientIDs {
		rec, ok := l.clients[clientID]
		if !ok {
			continue
		}
		clients = append(clients, rec.client)
		clientIndexGenerations = append(clientIndexGenerations, rec.gen)
	}
	requests := make([]ConsentRequest, 0, len(l.requestIDs))
	for _, requestID := range l.requestIDs {
		rec, ok := l.requests[requestID]
		if !ok {
			continue
		}
		requests = append(requests, cloneConsentRequest(rec.request))
	}
	consents := make([]Consent, 0, len(l.consentIDs))
	for _, consentID := range l.consentIDs {
		consent, ok := l.consents[consentID]
		if !ok {
			continue
		}
		consents = append(consents, cloneConsent(*consent))
	}
	return marshalConsentSnapshot(consentSnapshot{
		Version:                consentSnapshotVersion,
		Config:                 l.cfg,
		Generation:             l.generation,
		Sequence:               l.sequence,
		Cursor:                 l.cursor,
		Clients:                clients,
		ClientIndexGenerations: clientIndexGenerations,
		Requests:               requests,
		Consents:               consents,
		LastAudit:              l.lastAudit,
		Stats:                  l.stats,
	})
}

// Restore replaces the whole ledger state with one snapshot atomically. The
// snapshot carries its own bounds.
func (l *OAuthConsentLedger) Restore(data []byte) error {
	snap, err := decodeConsentSnapshot(data)
	if err != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.reject(ErrBadSnapshot)
	}
	restored, err := restoreConsentSnapshot(snap)
	if err != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.reject(ErrBadSnapshot)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.generation = restored.generation
	l.sequence = restored.sequence
	l.cursor = restored.cursor
	l.clients = restored.clients
	l.clientIDs = restored.clientIDs
	l.requests = restored.requests
	l.requestIDs = restored.requestIDs
	l.consents = restored.consents
	l.consentIDs = restored.consentIDs
	l.users = restored.users
	l.userIDs = restored.userIDs
	l.activeByPair = restored.activeByPair
	l.scopeUsage = restored.scopeUsage
	l.lastAudit = restored.lastAudit
	l.stats = restored.stats
	return nil
}

// consentSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal client, user or scope
// indexes directly.
type consentSnapshot struct {
	Version                int
	Config                 OAuthConsentConfig
	Generation             uint64
	Sequence               uint64
	Cursor                 int
	Clients                []Client
	ClientIndexGenerations []uint64 `json:"clientIndexGenerations,omitempty"`
	Requests               []ConsentRequest
	Consents               []Consent
	LastAudit              AuditReport
	Stats                  ConsentStats
}

const consentSnapshotVersion = 1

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

// reject records one rejected operation. Callers hold the write lock.
func (l *OAuthConsentLedger) reject(err error) error {
	l.stats.Rejected++
	return err
}

// validIdentifier rejects identifiers that are empty after trimming spaces.
func validIdentifier(value string) bool {
	return strings.TrimSpace(value) != ""
}

// validConsentScopes rejects empty, repeated or over-limit scope lists. A
// non-positive limit means the historical record already carries its original
// validated scope count.
func validConsentScopes(scopes []string, limit int) bool {
	if len(scopes) == 0 || (limit > 0 && len(scopes) > limit) {
		return false
	}
	for i, scope := range scopes {
		if !validIdentifier(scope) {
			return false
		}
		for j := 0; j < i; j++ {
			if scopes[j] == scope {
				return false
			}
		}
	}
	return true
}

// cloneScopes detaches a public scope list from the ledger's internal record.
func cloneScopes(scopes []string) []string {
	return append([]string(nil), scopes...)
}

// decodeConsentSnapshot accepts exactly one JSON object with no trailing data.
func decodeConsentSnapshot(data []byte) (consentSnapshot, error) {
	var snap consentSnapshot
	if len(data) == 0 {
		return snap, ErrBadSnapshot
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snap); err != nil {
		return consentSnapshot{}, ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return consentSnapshot{}, ErrBadSnapshot
	}
	return snap, nil
}

// restoreConsentSnapshot rebuilds all private indexes and validates the
// snapshot before it can replace a live ledger.
func restoreConsentSnapshot(snap consentSnapshot) (*OAuthConsentLedger, error) {
	if snap.Version != consentSnapshotVersion || !validOAuthConsentConfig(snap.Config) || snap.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if snap.Cursor < 0 || snap.Cursor > len(snap.Clients) {
		return nil, ErrBadSnapshot
	}
	indexGenerations := snap.ClientIndexGenerations
	if len(indexGenerations) != 0 && len(indexGenerations) != len(snap.Clients) {
		return nil, ErrBadSnapshot
	}
	restored := &OAuthConsentLedger{
		cfg:          snap.Config,
		generation:   snap.Generation,
		sequence:     snap.Sequence,
		cursor:       snap.Cursor,
		clients:      make(map[string]*clientRecord, len(snap.Clients)),
		clientIDs:    make([]string, 0, len(snap.Clients)),
		requests:     make(map[string]*requestRecord, len(snap.Requests)),
		requestIDs:   make([]string, 0, len(snap.Requests)),
		consents:     make(map[string]*Consent, len(snap.Consents)),
		consentIDs:   make([]string, 0, len(snap.Consents)),
		users:        make(map[string]*userRecord),
		activeByPair: make(map[consentPairKey]string, len(snap.Consents)),
		scopeUsage:   make(map[string]int),
		lastAudit:    snap.LastAudit,
		stats:        snap.Stats,
	}
	if len(snap.Clients) != 0 && restored.cursor == len(snap.Clients) {
		restored.cursor = 0
	}

	revisions := 0
	for i, client := range snap.Clients {
		if !validIdentifier(client.ClientID) || client.ScopeLimit <= 0 ||
			client.Version == 0 || client.Sequence == 0 || client.Sequence > snap.Sequence ||
			client.Generation == 0 || client.Generation > snap.Generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.clients[client.ClientID]; exists {
			return nil, ErrBadSnapshot
		}
		indexGeneration := snap.Generation
		if len(indexGenerations) != 0 {
			indexGeneration = indexGenerations[i]
			if indexGeneration == 0 || indexGeneration > snap.Generation {
				return nil, ErrBadSnapshot
			}
		}
		record := &clientRecord{client: client, gen: indexGeneration}
		restored.clients[client.ClientID] = record
		restored.clientIDs = append(restored.clientIDs, client.ClientID)
		revisions += int(client.Version - 1)
	}
	if int64(revisions) != snap.Stats.Revised {
		return nil, ErrBadSnapshot
	}

	pending := 0
	approved := 0
	denied := 0
	for _, request := range snap.Requests {
		if !validIdentifier(request.RequestID) || !validIdentifier(request.ClientID) ||
			!validIdentifier(request.UserID) || request.Sequence == 0 ||
			request.Sequence > snap.Sequence || request.Generation == 0 ||
			request.Generation > snap.Generation || !validConsentScopes(request.Scopes, 0) {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.requests[request.RequestID]; exists {
			return nil, ErrBadSnapshot
		}
		clientRecord, ok := restored.clients[request.ClientID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		switch request.Status {
		case RequestPending:
			pending++
		case RequestApproved:
			approved++
		case RequestDenied:
			denied++
		default:
			return nil, ErrBadSnapshot
		}
		record := &requestRecord{request: cloneConsentRequest(request)}
		restored.requests[request.RequestID] = record
		restored.requestIDs = append(restored.requestIDs, request.RequestID)
		clientRecord.requestIDs = append(clientRecord.requestIDs, request.RequestID)
		clientRecord.requests++
		switch request.Status {
		case RequestApproved:
			clientRecord.approved++
		case RequestDenied:
			clientRecord.denied++
		}
	}

	active := 0
	revoked := 0
	consentsByRequest := make(map[string]string, len(snap.Consents))
	for _, consent := range snap.Consents {
		if !validIdentifier(consent.ConsentID) || !validIdentifier(consent.RequestID) ||
			!validIdentifier(consent.ClientID) || !validIdentifier(consent.UserID) ||
			consent.Version == 0 || consent.Sequence == 0 || consent.Sequence > snap.Sequence ||
			consent.Generation == 0 || consent.Generation > snap.Generation ||
			!validConsentScopes(consent.Scopes, 0) {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.consents[consent.ConsentID]; exists {
			return nil, ErrBadSnapshot
		}
		requestRecord, ok := restored.requests[consent.RequestID]
		if !ok || requestRecord.request.Status != RequestApproved {
			return nil, ErrBadSnapshot
		}
		if requestRecord.request.ClientID != consent.ClientID || requestRecord.request.UserID != consent.UserID {
			return nil, ErrBadSnapshot
		}
		if _, exists := consentsByRequest[consent.RequestID]; exists {
			return nil, ErrBadSnapshot
		}
		clientRecord, ok := restored.clients[consent.ClientID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		switch consent.Status {
		case ConsentActive:
			active++
			pair := consentPair(consent.ClientID, consent.UserID)
			if _, exists := restored.activeByPair[pair]; exists {
				return nil, ErrBadSnapshot
			}
			restored.activeByPair[pair] = consent.ConsentID
			for _, scope := range consent.Scopes {
				restored.scopeUsage[scope]++
			}
			clientRecord.active++
		case ConsentRevoked:
			revoked++
			clientRecord.revoked++
		default:
			return nil, ErrBadSnapshot
		}
		consentRecord := cloneConsent(consent)
		restored.consents[consent.ConsentID] = &consentRecord
		restored.consentIDs = append(restored.consentIDs, consent.ConsentID)
		consentsByRequest[consent.RequestID] = consent.ConsentID
		clientRecord.consentIDs = append(clientRecord.consentIDs, consent.ConsentID)
		clientRecord.consents++

		userIndex, ok := restored.users[consent.UserID]
		if !ok {
			userIndex = &userRecord{gen: snap.Generation}
			restored.users[consent.UserID] = userIndex
			restored.userIDs = append(restored.userIDs, consent.UserID)
		}
		userIndex.consentIDs = append(userIndex.consentIDs, consent.ConsentID)
		if consent.Status == ConsentActive {
			userIndex.active++
		}
	}
	for _, requestID := range restored.requestIDs {
		record := restored.requests[requestID]
		_, hasConsent := consentsByRequest[requestID]
		switch record.request.Status {
		case RequestApproved:
			if !hasConsent {
				return nil, ErrBadSnapshot
			}
		case RequestPending, RequestDenied:
			if hasConsent {
				return nil, ErrBadSnapshot
			}
		}
	}

	stats := snap.Stats
	if stats.Clients != len(restored.clients) ||
		stats.Requests != len(restored.requests) ||
		stats.Pending != pending ||
		stats.Approved != approved ||
		stats.Denied != denied ||
		stats.Consents != len(restored.consents) ||
		stats.Active != active ||
		stats.Revoked != revoked ||
		stats.Generation != snap.Generation ||
		stats.Registered != int64(len(restored.clients)) ||
		stats.Requested != int64(len(restored.requests)) ||
		stats.Approvals != int64(len(restored.consents)) ||
		stats.Denials != int64(denied) ||
		stats.Revocations != int64(revoked) ||
		stats.Revised != int64(revisions) ||
		stats.Amendments < 0 || stats.Rotations < 0 || stats.Repaired < 0 || stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}
	audit := snap.LastAudit
	if audit.Examined < 0 || audit.Repaired < 0 || audit.Retained < 0 || audit.BudgetLeft < 0 ||
		audit.Repaired+audit.Retained != audit.Examined ||
		(audit.Examined != 0 && audit.Generation == 0) ||
		audit.Generation > snap.Generation {
		return nil, ErrBadSnapshot
	}
	restored.lastAudit = audit
	restored.stats = stats
	return restored, nil
}

// consentPairKey is the private key of one client and user combination.
type consentPairKey struct {
	clientID string
	userID   string
}

// consentPair is the private key of one client and user combination.
func consentPair(clientID, userID string) consentPairKey {
	return consentPairKey{clientID: clientID, userID: userID}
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
