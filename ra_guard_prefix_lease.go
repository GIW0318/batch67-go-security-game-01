package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while processing router advertisements and prefix leases.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrUntrustedPort  = errors.New("router advertisement arrived on an untrusted port")
	ErrInvalidPrefix  = errors.New("invalid prefix or prefix length")
	ErrHopLimit       = errors.New("hop limit outside the allowed range")
	ErrMTU            = errors.New("mtu outside the allowed range")
	ErrLeaseConflict  = errors.New("prefix is leased to another port")
	ErrLeaseTableFull = errors.New("prefix lease table is full")
	ErrLeaseNotFound  = errors.New("prefix lease not found")
	ErrBadSnapshot    = errors.New("malformed snapshot")
)

// RAConfig carries the lease lifetime, parameter bounds and table capacity.
type RAConfig struct {
	MaxPrefixes int
	LeaseTTLSec int64
	MinHopLimit int
	MaxHopLimit int
	MinMTU      int
	MaxMTU      int
}

// RAAdvertisement is one router advertisement observed on a port.
type RAAdvertisement struct {
	Port           string
	Prefix         string
	PrefixLen      int
	HopLimit       int
	MTU            int
	RetransTimer   int64
	RouterLifetime int64
}

// RAPrefixLease is the ownership record for one prefix.
type RAPrefixLease struct {
	Prefix    string
	PrefixLen int
	Port      string
	ExpiresAt int64
	Active    bool
}

// RAStats reports advertisement, lease and purge counters.
type RAStats struct {
	Advertisements int
	Accepted       int
	Rejected       int
	Revoked        int
	Purged         int
}

// RAGuardPrefixLease owns trusted ports and prefix leases.
type RAGuardPrefixLease struct {
	cfg     RAConfig
	trusted map[string]bool
	mu      sync.Mutex
}

// NewRAGuardPrefixLease builds an empty guard with the supplied bounds.
func NewRAGuardPrefixLease(cfg RAConfig) *RAGuardPrefixLease {
	return &RAGuardPrefixLease{cfg: cfg, trusted: make(map[string]bool)}
}

// Config returns the configured lease lifetime, bounds and capacity.
func (g *RAGuardPrefixLease) Config() RAConfig {
	return g.cfg
}

// SetTrustedPort marks one port as allowed to advertise prefixes.
func (g *RAGuardPrefixLease) SetTrustedPort(port string, trusted bool) error {
	return errNotImplemented
}

// ProcessAdvertisement validates one advertisement and creates, renews or
// rejects the prefix lease.
func (g *RAGuardPrefixLease) ProcessAdvertisement(ra RAAdvertisement, now int64) (RAPrefixLease, error) {
	return RAPrefixLease{}, errNotImplemented
}

// Lease returns a copy of the lease for one prefix.
func (g *RAGuardPrefixLease) Lease(prefix string, prefixLen int) (RAPrefixLease, bool) {
	return RAPrefixLease{}, false
}

// RevokePrefix immediately removes one prefix from the active set.
func (g *RAGuardPrefixLease) RevokePrefix(prefix string, prefixLen int) error {
	return errNotImplemented
}

// ActivePrefixes returns the currently active leases.
func (g *RAGuardPrefixLease) ActivePrefixes() []RAPrefixLease {
	return nil
}

// PurgeExpired removes expired and revoked leases and reports how many were
// removed.
func (g *RAGuardPrefixLease) PurgeExpired(now int64) int {
	return 0
}

// Stats reports advertisement, acceptance, rejection and purge counters.
func (g *RAGuardPrefixLease) Stats() RAStats {
	return RAStats{}
}

// Snapshot exports trusted ports and prefix leases.
func (g *RAGuardPrefixLease) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the guard state from a snapshot.
func (g *RAGuardPrefixLease) Restore(data []byte) error {
	return errNotImplemented
}
