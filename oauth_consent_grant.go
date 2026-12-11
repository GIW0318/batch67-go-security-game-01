package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the consent registry.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrClientExists    = errors.New("client already exists")
	ErrClientNotFound  = errors.New("client not found")
	ErrClientSuspended = errors.New("client suspended")
	ErrGrantExists     = errors.New("consent grant already exists")
	ErrGrantNotFound   = errors.New("consent grant not found")
	ErrScopeNotGranted = errors.New("scope not granted")
	ErrGrantCap        = errors.New("consent grant capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Client and grant states kept by the registry.
const (
	ClientActive    = "active"
	ClientSuspended = "suspended"
	GrantActive     = "active"
	GrantRevoked    = "revoked"
)

// ConsentConfig bounds one consent registry.
type ConsentConfig struct {
	MaxClients     int
	MaxGrants      int
	MaxComparisons int
}

// ConsentClient is one client that may receive scoped consent.
type ConsentClient struct {
	ID    string
	State string
}

// ConsentGrant is one account's consent for one client and scope.
type ConsentGrant struct {
	ID      string
	Account string
	Client  string
	Scope   string
	State   string
}

// ConsentDecision is the outcome of one authorization check.
type ConsentDecision struct {
	Account string
	Client  string
	Scope   string
	Allowed bool
}

// ConsentStats counts the activity of one registry.
type ConsentStats struct {
	Clients       int
	ActiveClients int
	Grants        int
	ActiveGrants  int
	Revoked       int
	Rejected      int
	Comparisons   int
}

// ConsentGrantRegistry tracks clients, the scopes each account has granted
// and the authorization decision for one scope.
type ConsentGrantRegistry struct {
	cfg       ConsentConfig
	mu        sync.Mutex
	seq       uint64
	clients   map[string]*ConsentClient
	grants    map[string]*ConsentGrant
	byAccount map[string][]string
	byClient  map[string][]string
	stats     ConsentStats
}

// NewConsentGrantRegistry builds an empty registry with the given bounds.
func NewConsentGrantRegistry(cfg ConsentConfig) *ConsentGrantRegistry {
	return &ConsentGrantRegistry{
		cfg:       cfg,
		clients:   make(map[string]*ConsentClient),
		grants:    make(map[string]*ConsentGrant),
		byAccount: make(map[string][]string),
		byClient:  make(map[string][]string),
	}
}

// Configure replaces the bounds of the registry.
func (r *ConsentGrantRegistry) Configure(cfg ConsentConfig) error {
	return errNotImplemented
}

// Config returns the bounds the registry was built with.
func (r *ConsentGrantRegistry) Config() ConsentConfig {
	return r.cfg
}

// RegisterClient records one client that may receive scoped consent.
func (r *ConsentGrantRegistry) RegisterClient(id string) (ConsentClient, error) {
	return ConsentClient{}, errNotImplemented
}

// SuspendClient stops a client from granting or using consent.
func (r *ConsentGrantRegistry) SuspendClient(id string) error {
	return errNotImplemented
}

// ResumeClient brings a suspended client back into service.
func (r *ConsentGrantRegistry) ResumeClient(id string) error {
	return errNotImplemented
}

// ClientView returns the public view of one client.
func (r *ConsentGrantRegistry) ClientView(id string) (ConsentClient, bool) {
	return ConsentClient{}, false
}

// Grant records one account's consent for one client and scope.
func (r *ConsentGrantRegistry) Grant(account, clientID, scope string) (ConsentGrant, error) {
	return ConsentGrant{}, errNotImplemented
}

// Revoke retires one consent grant.
func (r *ConsentGrantRegistry) Revoke(account, clientID, scope string) error {
	return errNotImplemented
}

// Authorize reports whether one account has granted a scope to a client.
func (r *ConsentGrantRegistry) Authorize(account, clientID, scope string) (ConsentDecision, error) {
	return ConsentDecision{}, errNotImplemented
}

// GrantView returns the public view of one consent grant.
func (r *ConsentGrantRegistry) GrantView(account, clientID, scope string) (ConsentGrant, bool) {
	return ConsentGrant{}, false
}

// AccountGrants lists the active grants of one account.
func (r *ConsentGrantRegistry) AccountGrants(account string) ([]ConsentGrant, error) {
	return nil, errNotImplemented
}

// ClientGrants lists the active grants of one client.
func (r *ConsentGrantRegistry) ClientGrants(clientID string) ([]ConsentGrant, error) {
	return nil, errNotImplemented
}

// GrantCount reports how many active grants an account has.
func (r *ConsentGrantRegistry) GrantCount(account string) (int, error) {
	return 0, errNotImplemented
}

// HasGrant reports whether one scope is actively granted.
func (r *ConsentGrantRegistry) HasGrant(account, clientID, scope string) bool {
	return false
}

// PurgeAccount removes every grant of one account.
func (r *ConsentGrantRegistry) PurgeAccount(account string) (int, error) {
	return 0, errNotImplemented
}

// RevokeClientGrants retires every grant of one client.
func (r *ConsentGrantRegistry) RevokeClientGrants(clientID string) (int, error) {
	return 0, errNotImplemented
}

// ActiveClientCount reports how many clients are active.
func (r *ConsentGrantRegistry) ActiveClientCount() int {
	return 0
}

// TotalGrantCount reports how many grants are active.
func (r *ConsentGrantRegistry) TotalGrantCount() int {
	return 0
}

// Generation reports how many grants the registry has accepted.
func (r *ConsentGrantRegistry) Generation() uint64 {
	return 0
}

// Stats reports the counters of the registry.
func (r *ConsentGrantRegistry) Stats() ConsentStats {
	return ConsentStats{}
}

// Snapshot exports the clients, grants and counters.
func (r *ConsentGrantRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole registry state with a snapshot.
func (r *ConsentGrantRegistry) Restore(data []byte) error {
	return errNotImplemented
}

// consentSnapshot is the serialized form written by Snapshot.
type consentSnapshot struct {
	Config  ConsentConfig
	Seq     uint64
	Clients []ConsentClient
	Grants  []ConsentGrant
	Stats   ConsentStats
}

// marshalConsentSnapshot encodes a snapshot.
func marshalConsentSnapshot(snap consentSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validConsentConfig reports whether the bounds are usable.
func validConsentConfig(cfg ConsentConfig) bool {
	return cfg.MaxClients > 0 && cfg.MaxGrants > 0 && cfg.MaxComparisons > 0
}
