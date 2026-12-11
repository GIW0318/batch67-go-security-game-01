package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the tenant directory.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrTenantExists       = errors.New("tenant already exists")
	ErrTenantNotFound     = errors.New("tenant not found")
	ErrTenantSuspended    = errors.New("tenant suspended")
	ErrTenantCap          = errors.New("tenant capacity exhausted")
	ErrPrincipalExists    = errors.New("principal already exists in tenant")
	ErrPrincipalNotFound  = errors.New("principal not found")
	ErrPrincipalSuspended = errors.New("principal suspended")
	ErrPrincipalCap       = errors.New("principal capacity exhausted")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Tenant and principal states kept by the directory.
const (
	TenantActive       = "active"
	TenantSuspended    = "suspended"
	PrincipalActive    = "active"
	PrincipalSuspended = "suspended"
)

// TenantConfig bounds one tenant directory.
type TenantConfig struct {
	MaxTenants     int
	MaxPrincipals  int
	MaxComparisons int
}

// Tenant is one tenant namespace.
type Tenant struct {
	ID    string
	State string
}

// TenantPrincipal is one user principal inside a tenant.
type TenantPrincipal struct {
	ID     string
	Tenant string
	Name   string
	State  string
}

// TenantStats counts the activity of one directory.
type TenantStats struct {
	Tenants          int
	ActiveTenants    int
	Principals       int
	ActivePrincipals int
	Rejected         int
	Comparisons      int
}

// TenantPrincipalDirectory tracks tenants and the principals registered
// inside each tenant namespace.
type TenantPrincipalDirectory struct {
	cfg        TenantConfig
	mu         sync.Mutex
	seq        uint64
	tenants    map[string]*Tenant
	principals map[string]map[string]*TenantPrincipal
	stats      TenantStats
}

// NewTenantPrincipalDirectory builds an empty directory with the given bounds.
func NewTenantPrincipalDirectory(cfg TenantConfig) *TenantPrincipalDirectory {
	return &TenantPrincipalDirectory{
		cfg:        cfg,
		tenants:    make(map[string]*Tenant),
		principals: make(map[string]map[string]*TenantPrincipal),
	}
}

// Configure replaces the bounds of the directory.
func (d *TenantPrincipalDirectory) Configure(cfg TenantConfig) error {
	return errNotImplemented
}

// Config returns the bounds the directory was built with.
func (d *TenantPrincipalDirectory) Config() TenantConfig {
	return d.cfg
}

// RegisterTenant records one tenant namespace.
func (d *TenantPrincipalDirectory) RegisterTenant(id string) (Tenant, error) {
	return Tenant{}, errNotImplemented
}

// SuspendTenant stops every principal in one tenant from resolving.
func (d *TenantPrincipalDirectory) SuspendTenant(id string) error {
	return errNotImplemented
}

// ResumeTenant brings a suspended tenant back into service.
func (d *TenantPrincipalDirectory) ResumeTenant(id string) error {
	return errNotImplemented
}

// TenantView returns the public view of one tenant.
func (d *TenantPrincipalDirectory) TenantView(id string) (Tenant, bool) {
	return Tenant{}, false
}

// RegisterPrincipal records one principal inside a tenant namespace.
func (d *TenantPrincipalDirectory) RegisterPrincipal(tenantID, name string) (TenantPrincipal, error) {
	return TenantPrincipal{}, errNotImplemented
}

// SuspendPrincipal stops one principal from resolving.
func (d *TenantPrincipalDirectory) SuspendPrincipal(tenantID, name string) error {
	return errNotImplemented
}

// ResumePrincipal brings a suspended principal back into service.
func (d *TenantPrincipalDirectory) ResumePrincipal(tenantID, name string) error {
	return errNotImplemented
}

// PrincipalView returns the public view of one principal.
func (d *TenantPrincipalDirectory) PrincipalView(tenantID, name string) (TenantPrincipal, bool) {
	return TenantPrincipal{}, false
}

// ResolvePrincipal returns one principal by tenant and name.
func (d *TenantPrincipalDirectory) ResolvePrincipal(tenantID, name string) (TenantPrincipal, error) {
	return TenantPrincipal{}, errNotImplemented
}

// TenantPrincipals lists the principals of one tenant.
func (d *TenantPrincipalDirectory) TenantPrincipals(tenantID string) ([]TenantPrincipal, error) {
	return nil, errNotImplemented
}

// PrincipalCount reports how many principals one tenant has.
func (d *TenantPrincipalDirectory) PrincipalCount(tenantID string) (int, error) {
	return 0, errNotImplemented
}

// HasPrincipal reports whether one tenant has a principal with the name.
func (d *TenantPrincipalDirectory) HasPrincipal(tenantID, name string) bool {
	return false
}

// PurgeTenant removes one tenant and all of its principals.
func (d *TenantPrincipalDirectory) PurgeTenant(tenantID string) (int, error) {
	return 0, errNotImplemented
}

// PurgePrincipal removes one principal from a tenant.
func (d *TenantPrincipalDirectory) PurgePrincipal(tenantID, name string) error {
	return errNotImplemented
}

// ActiveTenantCount reports how many tenants are active.
func (d *TenantPrincipalDirectory) ActiveTenantCount() int {
	return 0
}

// TotalPrincipalCount reports how many principals are active.
func (d *TenantPrincipalDirectory) TotalPrincipalCount() int {
	return 0
}

// Generation reports how many principals the directory has accepted.
func (d *TenantPrincipalDirectory) Generation() uint64 {
	return 0
}

// Stats reports the counters of the directory.
func (d *TenantPrincipalDirectory) Stats() TenantStats {
	return TenantStats{}
}

// Snapshot exports the tenants, principals and counters.
func (d *TenantPrincipalDirectory) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole directory state with a snapshot.
func (d *TenantPrincipalDirectory) Restore(data []byte) error {
	return errNotImplemented
}

// tenantSnapshot is the serialized form written by Snapshot.
type tenantSnapshot struct {
	Config     TenantConfig
	Seq        uint64
	Tenants    []Tenant
	Principals []TenantPrincipal
	Stats      TenantStats
}

// marshalTenantSnapshot encodes a snapshot.
func marshalTenantSnapshot(snap tenantSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validTenantConfig reports whether the bounds are usable.
func validTenantConfig(cfg TenantConfig) bool {
	return cfg.MaxTenants > 0 && cfg.MaxPrincipals > 0 && cfg.MaxComparisons > 0
}
