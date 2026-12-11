package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the domain claim registry.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrClaimExists        = errors.New("domain already claimed by this tenant")
	ErrDomainTaken        = errors.New("domain claimed by another tenant")
	ErrClaimNotFound      = errors.New("domain claim not found")
	ErrClaimPending       = errors.New("domain claim still pending")
	ErrClaimNotVerified   = errors.New("domain claim not verified")
	ErrClaimExpired       = errors.New("domain claim expired")
	ErrTokenMismatch      = errors.New("claim token mismatch")
	ErrDomainCap          = errors.New("domain capacity exhausted")
	ErrConnectionExists   = errors.New("sso connection already exists")
	ErrConnectionNotFound = errors.New("sso connection not found")
	ErrConnectionCap      = errors.New("sso connection capacity exhausted")
	ErrTenantSuspended    = errors.New("tenant suspended")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Claim, connection and tenant states kept by the registry.
const (
	ClaimPending     = "pending"
	ClaimVerified    = "verified"
	ClaimExpired     = "expired"
	ClaimRevoked     = "revoked"
	ConnectionActive = "active"
	TenantActive     = "active"
	TenantSuspended  = "suspended"
)

// DomainConfig bounds one domain claim registry.
type DomainConfig struct {
	MaxDomainsPerTenant int
	MaxConnections      int
	ClaimRounds         uint64
	MaxComparisons      int
}

// DomainClaim is one tenant claim over an email domain.
type DomainClaim struct {
	Domain        string
	Tenant        string
	State         string
	VerifiedRound uint64
}

// SSOConnection is one domain bound to a tenant connection.
type SSOConnection struct {
	ID     string
	Tenant string
	Domain string
	State  string
}

// DomainStats counts the activity of one registry.
type DomainStats struct {
	Claims      int
	Pending     int
	Verified    int
	Expired     int
	Conflicts   int
	Connections int
	Rejected    int
	Comparisons int
}

// DomainClaimRegistry tracks domain ownership challenges, verified claims and
// the sso connections bound to them.
type DomainClaimRegistry struct {
	cfg         DomainConfig
	mu          sync.Mutex
	gen         uint64
	claims      map[string]*claimEntry
	byTenant    map[string]map[string]bool
	connections map[string]*SSOConnection
	tenants     map[string]string
	stats       DomainStats
}

// claimEntry is one domain claim and the state that is not part of its public
// view.
type claimEntry struct {
	claim DomainClaim
	token string
}

// NewDomainClaimRegistry builds an empty registry with the given bounds.
func NewDomainClaimRegistry(cfg DomainConfig) *DomainClaimRegistry {
	return &DomainClaimRegistry{
		cfg:         cfg,
		claims:      make(map[string]*claimEntry),
		byTenant:    make(map[string]map[string]bool),
		connections: make(map[string]*SSOConnection),
		tenants:     make(map[string]string),
	}
}

// Configure replaces the bounds of the registry.
func (r *DomainClaimRegistry) Configure(cfg DomainConfig) error {
	return errNotImplemented
}

// Config returns the bounds the registry was built with.
func (r *DomainClaimRegistry) Config() DomainConfig {
	return r.cfg
}

// BeginClaim starts one domain ownership challenge and returns its token.
func (r *DomainClaimRegistry) BeginClaim(tenant, domain string) (DomainClaim, string, error) {
	return DomainClaim{}, "", errNotImplemented
}

// VerifyClaim consumes one challenge token and marks the domain verified.
func (r *DomainClaimRegistry) VerifyClaim(tenant, domain, token string, round uint64) (DomainClaim, error) {
	return DomainClaim{}, errNotImplemented
}

// Reverify refreshes the verification round of one claimed domain.
func (r *DomainClaimRegistry) Reverify(tenant, domain, token string, round uint64) (DomainClaim, error) {
	return DomainClaim{}, errNotImplemented
}

// ExpireClaim expires one domain claim.
func (r *DomainClaimRegistry) ExpireClaim(domain string) error {
	return errNotImplemented
}

// RevokeClaim revokes one domain claim.
func (r *DomainClaimRegistry) RevokeClaim(domain string) error {
	return errNotImplemented
}

// ClaimView returns the public view of one domain claim.
func (r *DomainClaimRegistry) ClaimView(domain string) (DomainClaim, bool) {
	return DomainClaim{}, false
}

// TenantClaims lists the domain claims of one tenant.
func (r *DomainClaimRegistry) TenantClaims(tenant string) ([]DomainClaim, error) {
	return nil, errNotImplemented
}

// BindConnection binds one verified domain to an sso connection.
func (r *DomainClaimRegistry) BindConnection(connectionID, tenant, domain string) (SSOConnection, error) {
	return SSOConnection{}, errNotImplemented
}

// UnbindConnection removes one sso connection.
func (r *DomainClaimRegistry) UnbindConnection(connectionID string) error {
	return errNotImplemented
}

// ConnectionView returns the public view of one sso connection.
func (r *DomainClaimRegistry) ConnectionView(connectionID string) (SSOConnection, bool) {
	return SSOConnection{}, false
}

// ConnectionsForTenant lists the sso connections of one tenant.
func (r *DomainClaimRegistry) ConnectionsForTenant(tenant string) ([]SSOConnection, error) {
	return nil, errNotImplemented
}

// ResolveDomain returns the sso connection serving one verified domain.
func (r *DomainClaimRegistry) ResolveDomain(domain string) (SSOConnection, error) {
	return SSOConnection{}, errNotImplemented
}

// SweepExpired expires verified claims past their retention round.
func (r *DomainClaimRegistry) SweepExpired(round uint64) (int, error) {
	return 0, errNotImplemented
}

// SuspendTenant stops a suspended tenant from claiming or resolving domains.
func (r *DomainClaimRegistry) SuspendTenant(tenant string) error {
	return errNotImplemented
}

// ResumeTenant brings a suspended tenant back into service.
func (r *DomainClaimRegistry) ResumeTenant(tenant string) error {
	return errNotImplemented
}

// PurgeTenant removes every claim and connection of a tenant.
func (r *DomainClaimRegistry) PurgeTenant(tenant string) (int, error) {
	return 0, errNotImplemented
}

// Generation reports how many claim generations the registry has accepted.
func (r *DomainClaimRegistry) Generation() uint64 {
	return 0
}

// Stats reports the counters of the registry.
func (r *DomainClaimRegistry) Stats() DomainStats {
	return DomainStats{}
}

// Snapshot exports the claims, connections, tenant states and counters.
func (r *DomainClaimRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole registry state with a snapshot.
func (r *DomainClaimRegistry) Restore(data []byte) error {
	return errNotImplemented
}

// VerifiedCount reports how many domains are currently verified.
func (r *DomainClaimRegistry) VerifiedCount() int {
	return 0
}

// domainSnapshot is the serialized form written by Snapshot.
type domainSnapshot struct {
	Config      DomainConfig
	Generation  uint64
	Claims      []DomainClaim
	Tokens      map[string]string
	Connections []SSOConnection
	Tenants     map[string]string
	Stats       DomainStats
}

// marshalDomainSnapshot encodes a snapshot.
func marshalDomainSnapshot(snap domainSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validDomainConfig reports whether the bounds are usable.
func validDomainConfig(cfg DomainConfig) bool {
	return cfg.MaxDomainsPerTenant > 0 && cfg.MaxConnections > 0 && cfg.ClaimRounds > 0 && cfg.MaxComparisons > 0
}
