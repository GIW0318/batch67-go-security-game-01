package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
)

const (
	// The lease table has a hard ceiling even if a caller asks for more.
	maxLeaseTableSize = 2048
	defaultHopLimit   = 64
	maxRetransTimer   = int64(1<<32 - 1)
	maxRouterLifetime = int64(1<<16 - 1)
	maxInt64          = int64(1<<63 - 1)
	snapshotVersion   = 1
)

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
	leases  map[string]RAPrefixLease
	stats   RAStats
	mu      sync.RWMutex
}

// NewRAGuardPrefixLease builds an empty guard with the supplied bounds.
func NewRAGuardPrefixLease(cfg RAConfig) *RAGuardPrefixLease {
	return &RAGuardPrefixLease{
		cfg:     cfg,
		trusted: make(map[string]bool),
		leases:  make(map[string]RAPrefixLease),
	}
}

// Config returns the configured lease lifetime, bounds and capacity.
func (g *RAGuardPrefixLease) Config() RAConfig {
	return g.cfg
}

// SetTrustedPort marks one port as allowed to advertise prefixes.
func (g *RAGuardPrefixLease) SetTrustedPort(port string, trusted bool) error {
	if strings.TrimSpace(port) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if trusted {
		g.trusted[port] = true
		return nil
	}

	delete(g.trusted, port)
	// Removing trust must also remove ownership derived from that port, so an
	// old lease cannot keep forwarding after the trust decision changes.
	for key, lease := range g.leases {
		if lease.Port == port {
			delete(g.leases, key)
			g.stats.Revoked++
		}
	}
	return nil
}

// ProcessAdvertisement validates one advertisement and creates, renews or
// rejects the prefix lease.
func (g *RAGuardPrefixLease) ProcessAdvertisement(ra RAAdvertisement, now int64) (RAPrefixLease, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.stats.Advertisements++

	if strings.TrimSpace(ra.Port) == "" {
		return g.reject(ErrInvalidRequest)
	}
	if !g.trusted[ra.Port] {
		return g.reject(ErrUntrustedPort)
	}

	prefix, prefixLen, key, err := canonicalPrefix(ra.Prefix, ra.PrefixLen)
	if err != nil {
		return g.reject(ErrInvalidPrefix)
	}
	if !hopLimitAllowed(ra.HopLimit, g.cfg.MinHopLimit, g.cfg.MaxHopLimit) {
		return g.reject(ErrHopLimit)
	}
	if ra.MTU < g.cfg.MinMTU || ra.MTU > g.cfg.MaxMTU {
		return g.reject(ErrMTU)
	}
	if ra.RetransTimer < 0 || ra.RetransTimer > maxRetransTimer {
		return g.reject(ErrInvalidRequest)
	}
	if ra.RouterLifetime < 0 || ra.RouterLifetime > maxRouterLifetime {
		return g.reject(ErrInvalidRequest)
	}
	if g.cfg.LeaseTTLSec <= 0 {
		return g.reject(ErrInvalidRequest)
	}

	// Expired entries must not consume capacity or block a new claim.
	g.purgeExpiredLocked(now)

	if current, ok := g.leases[key]; ok {
		if current.Port != ra.Port {
			return g.reject(ErrLeaseConflict)
		}
		expiresAt := addLeaseTTL(now, g.cfg.LeaseTTLSec)
		if current.ExpiresAt > expiresAt {
			// Out-of-order renewals must not shorten an already longer lease.
			expiresAt = current.ExpiresAt
		}
		updated := RAPrefixLease{
			Prefix:    prefix,
			PrefixLen: prefixLen,
			Port:      ra.Port,
			ExpiresAt: expiresAt,
			Active:    true,
		}
		g.leases[key] = updated
		g.stats.Accepted++
		return updated, nil
	}

	if len(g.leases) >= g.capacity() {
		return g.reject(ErrLeaseTableFull)
	}

	lease := RAPrefixLease{
		Prefix:    prefix,
		PrefixLen: prefixLen,
		Port:      ra.Port,
		ExpiresAt: addLeaseTTL(now, g.cfg.LeaseTTLSec),
		Active:    true,
	}
	g.leases[key] = lease
	g.stats.Accepted++
	return lease, nil
}

// Lease returns a copy of the lease for one prefix.
func (g *RAGuardPrefixLease) Lease(prefix string, prefixLen int) (RAPrefixLease, bool) {
	_, _, key, err := canonicalPrefix(prefix, prefixLen)
	if err != nil {
		return RAPrefixLease{}, false
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	lease, ok := g.leases[key]
	return lease, ok
}

// RevokePrefix immediately removes one prefix from the active set.
func (g *RAGuardPrefixLease) RevokePrefix(prefix string, prefixLen int) error {
	_, _, key, err := canonicalPrefix(prefix, prefixLen)
	if err != nil {
		return ErrInvalidPrefix
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	lease, ok := g.leases[key]
	if !ok || !lease.Active {
		return ErrLeaseNotFound
	}
	delete(g.leases, key)
	g.stats.Revoked++
	return nil
}

// ActivePrefixes returns the currently active leases.
func (g *RAGuardPrefixLease) ActivePrefixes() []RAPrefixLease {
	g.mu.RLock()
	defer g.mu.RUnlock()

	active := make([]RAPrefixLease, 0, len(g.leases))
	for _, lease := range g.leases {
		if lease.Active {
			active = append(active, lease)
		}
	}
	sortLeases(active)
	return active
}

// PurgeExpired removes expired and revoked leases and reports how many were
// removed.
func (g *RAGuardPrefixLease) PurgeExpired(now int64) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.purgeExpiredLocked(now)
}

// Stats reports advertisement, acceptance, rejection and purge counters.
func (g *RAGuardPrefixLease) Stats() RAStats {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.stats
}

// Snapshot exports trusted ports and prefix leases.
func (g *RAGuardPrefixLease) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	ports := make([]string, 0, len(g.trusted))
	for port := range g.trusted {
		ports = append(ports, port)
	}
	sort.Strings(ports)

	leases := make([]RAPrefixLease, 0, len(g.leases))
	for _, lease := range g.leases {
		leases = append(leases, lease)
	}
	sortLeases(leases)

	snapshot := raGuardSnapshot{
		Version:      snapshotVersion,
		TrustedPorts: ports,
		Leases:       leases,
		Stats:        g.stats,
	}
	return json.Marshal(snapshot)
}

// Restore replaces the guard state from a snapshot.
func (g *RAGuardPrefixLease) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot raGuardSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil ||
		snapshot.Version != snapshotVersion ||
		snapshot.TrustedPorts == nil ||
		snapshot.Leases == nil {
		return ErrBadSnapshot
	}
	if !validStats(snapshot.Stats) {
		return ErrBadSnapshot
	}

	trusted := make(map[string]bool, len(snapshot.TrustedPorts))
	for _, port := range snapshot.TrustedPorts {
		if strings.TrimSpace(port) == "" {
			return ErrBadSnapshot
		}
		if trusted[port] {
			return ErrBadSnapshot
		}
		trusted[port] = true
	}

	leases := make(map[string]RAPrefixLease, len(snapshot.Leases))
	for _, lease := range snapshot.Leases {
		if !lease.Active || strings.TrimSpace(lease.Port) == "" || !trusted[lease.Port] {
			return ErrBadSnapshot
		}
		prefix, prefixLen, key, err := canonicalPrefix(lease.Prefix, lease.PrefixLen)
		if err != nil {
			return ErrBadSnapshot
		}
		lease.Prefix = prefix
		lease.PrefixLen = prefixLen
		if _, exists := leases[key]; exists {
			return ErrBadSnapshot
		}
		leases[key] = lease
	}
	if len(leases) > g.capacity() {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.trusted = trusted
	g.leases = leases
	g.stats = snapshot.Stats
	return nil
}

type raGuardSnapshot struct {
	Version      int             `json:"version"`
	TrustedPorts []string        `json:"trusted_ports"`
	Leases       []RAPrefixLease `json:"leases"`
	Stats        RAStats         `json:"stats"`
}

func (g *RAGuardPrefixLease) reject(err error) (RAPrefixLease, error) {
	g.stats.Rejected++
	return RAPrefixLease{}, err
}

func (g *RAGuardPrefixLease) capacity() int {
	if g.cfg.MaxPrefixes <= 0 {
		return 0
	}
	if g.cfg.MaxPrefixes > maxLeaseTableSize {
		return maxLeaseTableSize
	}
	return g.cfg.MaxPrefixes
}

func (g *RAGuardPrefixLease) purgeExpiredLocked(now int64) int {
	removed := 0
	for key, lease := range g.leases {
		if !lease.Active || now >= lease.ExpiresAt {
			delete(g.leases, key)
			removed++
		}
	}
	g.stats.Purged += removed
	return removed
}

func canonicalPrefix(prefix string, prefixLen int) (string, int, string, error) {
	if prefixLen < 0 || prefixLen > 128 || strings.TrimSpace(prefix) == "" {
		return "", 0, "", ErrInvalidPrefix
	}
	parsed, err := netip.ParsePrefix(fmt.Sprintf("%s/%d", prefix, prefixLen))
	if err != nil {
		return "", 0, "", ErrInvalidPrefix
	}
	addr := parsed.Addr()
	if !addr.Is6() || addr.Is4In6() {
		return "", 0, "", ErrInvalidPrefix
	}
	parsed = parsed.Masked()
	return parsed.Addr().String(), prefixLen, parsed.String(), nil
}

func hopLimitAllowed(hop, min, max int) bool {
	if hop == defaultHopLimit {
		return true
	}
	return hop >= min && hop <= max
}

func addLeaseTTL(now, ttl int64) int64 {
	if ttl > 0 && now > maxInt64-ttl {
		return maxInt64
	}
	return now + ttl
}

func validStats(stats RAStats) bool {
	return stats.Advertisements >= 0 &&
		stats.Accepted >= 0 &&
		stats.Rejected >= 0 &&
		stats.Revoked >= 0 &&
		stats.Purged >= 0
}

func sortLeases(leases []RAPrefixLease) {
	sort.Slice(leases, func(i, j int) bool {
		if leases[i].PrefixLen != leases[j].PrefixLen {
			return leases[i].PrefixLen < leases[j].PrefixLen
		}
		if leases[i].Prefix != leases[j].Prefix {
			return leases[i].Prefix < leases[j].Prefix
		}
		return leases[i].Port < leases[j].Port
	})
}
