package task

import (
	"errors"
	"sync"
	"time"
)

// Errors reported while registering tenant quotas, issuing and renewing
// admission leases, tracking in-flight reservations and restoring snapshots.
var (
	ErrInvalidTenant        = errors.New("invalid tenant identifier")
	ErrInvalidQuota         = errors.New("invalid tenant quota")
	ErrQuotaNotFound        = errors.New("tenant quota not found")
	ErrQuotaTableFull       = errors.New("tenant quota table is full")
	ErrInvalidRequest       = errors.New("invalid admission lease request")
	ErrInvalidHandle        = errors.New("invalid admission lease handle")
	ErrLeaseNotFound        = errors.New("admission lease not found")
	ErrLeaseBusy            = errors.New("tenant already holds an active admission lease")
	ErrLeaseExpired         = errors.New("admission lease expired")
	ErrLeaseReleased        = errors.New("admission lease already released")
	ErrStaleLease           = errors.New("stale admission lease generation")
	ErrInvalidUnits         = errors.New("invalid reservation units")
	ErrQuotaExceeded        = errors.New("tenant admission quota exceeded")
	ErrReservationLimit     = errors.New("admission reservation limit reached")
	ErrReservationNotFound  = errors.New("admission reservation not found")
	ErrReservationClosed    = errors.New("admission reservation already closed")
	ErrInFlightReservations = errors.New("admission lease still owns in-flight reservations")
	ErrRenewConflict        = errors.New("admission lease renewal is not monotonically later")
	ErrBadSnapshot          = errors.New("malformed admission lease snapshot")
)

// Absolute bounds enforced by every gate. A configured QuotaTableLimit above
// MaxQuotaTableLimit is clamped to MaxQuotaTableLimit, and a configured
// MaxReservationsPerLease above MaxReservationsPerLeaseLimit is clamped to
// MaxReservationsPerLeaseLimit. The quota table ceiling is part of the
// contract and can never be raised past four thousand and ninety-six entries.
const (
	DefaultLeaseTTL                       = 30 * time.Second
	DefaultQuotaTableLimit                = 4096
	MaxQuotaTableLimit                    = 4096
	DefaultMaxReservationsPerLease        = 256
	MaxReservationsPerLeaseLimit          = 256
	SnapshotVersion                uint64 = 1
)

// LeaseState names the lifecycle position of one tenant admission lease.
type LeaseState string

// Admission lease states. A lease is active only between issuance and the
// first release or expiry; released and expired leases stay queryable as
// history but never admit a new reservation or renewal.
const (
	LeaseActive   LeaseState = "active"
	LeaseExpired  LeaseState = "expired"
	LeaseReleased LeaseState = "released"
)

// Valid reports whether the state is one of the three defined lease states.
func (s LeaseState) Valid() bool {
	return s == LeaseActive || s == LeaseExpired || s == LeaseReleased
}

// ReservationState names the lifecycle position of one in-flight admission
// reservation.
type ReservationState string

// Reservation states. Open reservations count against the tenant quota and
// the owning lease until they are committed or aborted; closed reservations
// are retained for accounting and query.
const (
	ReservationOpen      ReservationState = "open"
	ReservationCommitted ReservationState = "committed"
	ReservationAborted   ReservationState = "aborted"
)

// Valid reports whether the state is one of the three defined reservation
// states.
func (s ReservationState) Valid() bool {
	return s == ReservationOpen || s == ReservationCommitted || s == ReservationAborted
}

// GateConfig carries the lease duration and the two hard table bounds.
// Non-positive durations and limits are replaced with their defaults, and
// limits above the absolute maxima are clamped down to the maxima.
type GateConfig struct {
	LeaseTTL                time.Duration
	QuotaTableLimit         int
	MaxReservationsPerLease int
}

// normalized returns a copy with every zero, negative and over-limit value
// replaced by a supported bound. It never returns an unbounded configuration.
func (c GateConfig) normalized() GateConfig {
	if c.LeaseTTL <= 0 {
		c.LeaseTTL = DefaultLeaseTTL
	}
	if c.QuotaTableLimit <= 0 {
		c.QuotaTableLimit = DefaultQuotaTableLimit
	}
	if c.QuotaTableLimit > MaxQuotaTableLimit {
		c.QuotaTableLimit = MaxQuotaTableLimit
	}
	if c.MaxReservationsPerLease <= 0 {
		c.MaxReservationsPerLease = DefaultMaxReservationsPerLease
	}
	if c.MaxReservationsPerLease > MaxReservationsPerLeaseLimit {
		c.MaxReservationsPerLease = MaxReservationsPerLeaseLimit
	}
	return c
}

// TenantQuota is one tenant's admission budget. Limit is the maximum number
// of units that may be in flight at the same time; committed usage is a
// cumulative counter that no longer occupies admission capacity. Generation
// is the current lease epoch for the tenant and advances whenever a new lease
// is issued or an active lease survives a snapshot restore.
type TenantQuota struct {
	Tenant        string
	Limit         int64
	InFlight      int64
	Committed     int64
	Generation    uint64
	ActiveLeaseID string
}

// LeaseHandle is the capability a caller presents for renewal, release,
// reservation and reservation closure. The tuple must match the live lease
// exactly; a handle whose generation is older than the tenant's current
// generation is rejected as stale, even when its lease identifier still
// exists as history.
type LeaseHandle struct {
	Tenant     string
	LeaseID    string
	Generation uint64
}

// Valid reports whether all three identity components are present. It does
// not check that the handle still matches a live lease.
func (h LeaseHandle) Valid() bool {
	return h.Tenant != "" && h.LeaseID != "" && h.Generation != 0
}

// AdmissionLease is the per-tenant lease that admits reservations. One tenant
// can hold at most one active lease; replacing an expired or released lease
// advances the tenant generation. ExpiresAt is the instant at which the lease
// stops admitting work; InFlight and ActiveReservations mirror the units and
// reservations currently covered by this lease.
type AdmissionLease struct {
	LeaseID            string
	Tenant             string
	Generation         uint64
	State              LeaseState
	IssuedAt           time.Time
	ExpiresAt          time.Time
	LastRenewedAt      time.Time
	Renewals           int
	InFlight           int64
	ActiveReservations int
}

// Reservation is one in-flight admission claim created under a lease. Units
// are held against the tenant quota until the reservation is committed or
// aborted. ReservationID is unique across the gate and is never reused.
type Reservation struct {
	ReservationID string
	LeaseID       string
	Tenant        string
	Generation    uint64
	Units         int64
	State         ReservationState
	CreatedAt     time.Time
	ClosedAt      time.Time
}

// AcquireLeaseRequest asks for a tenant's admission lease at one explicit
// instant so that expiry boundaries are deterministic.
type AcquireLeaseRequest struct {
	Tenant string
	Now    time.Time
}

// RenewLeaseRequest extends one active lease from the supplied instant.
type RenewLeaseRequest struct {
	Handle LeaseHandle
	Now    time.Time
}

// ReleaseLeaseRequest returns one active lease after all its reservations
// have been closed.
type ReleaseLeaseRequest struct {
	Handle LeaseHandle
	Now    time.Time
}

// ReserveRequest opens one in-flight reservation against an active lease.
type ReserveRequest struct {
	Handle LeaseHandle
	Units  int64
	Now    time.Time
}

// CloseReservationRequest commits or aborts one open reservation. The handle
// must still match the live lease; a handle captured before a snapshot restore
// is rejected even though the reservation itself survives the restore under a
// refreshed generation.
type CloseReservationRequest struct {
	Handle        LeaseHandle
	ReservationID string
	Now           time.Time
}

// SweepResult reports the work performed by one expiry sweep.
type SweepResult struct {
	ExpiredLeases       int
	AbortedReservations int
}

// GateStats is the cumulative admission accounting for one gate.
type GateStats struct {
	Tenants               int
	ActiveLeases          int
	LeasesIssued          uint64
	LeasesExpired         uint64
	LeasesReleased        uint64
	ReservationsOpened    uint64
	ReservationsCommitted uint64
	ReservationsAborted   uint64
	QuotaRejections       uint64
	StaleHandleRejections uint64
}

// GateSnapshot is a complete, self-contained copy of the gate. Quotas,
// leases and reservations are ordered deterministically so that an unchanged
// gate always produces the same snapshot. The snapshot includes historical
// leases and closed reservations, because their identifiers and counters are
// part of the accounting surface.
type GateSnapshot struct {
	Version           uint64
	Config            GateConfig
	NextLeaseID       uint64
	NextReservationID uint64
	Quotas            []TenantQuota
	Leases            []AdmissionLease
	Reservations      []Reservation
	Stats             GateStats
}

// TenantAdmissionLeaseGate owns the tenant quota table, the lease history,
// the in-flight reservation table and the admission counters. Every mutation,
// every expiry decision and every snapshot replacement is linearised under
// one lock, so concurrent callers observe complete state transitions rather
// than a mixture of old and new generations.
type TenantAdmissionLeaseGate struct {
	cfg          GateConfig
	mu           sync.Mutex
	quotas       map[string]TenantQuota
	leases       map[string]AdmissionLease
	reservations map[string]Reservation
	nextLeaseID  uint64
	nextResID    uint64
	stats        GateStats
}

// NewTenantAdmissionLeaseGate builds an empty gate with normalised bounds.
// Until the first quota is registered the gate holds no tenants, no leases
// and no reservations.
func NewTenantAdmissionLeaseGate(cfg GateConfig) *TenantAdmissionLeaseGate {
	return &TenantAdmissionLeaseGate{
		cfg:          cfg.normalized(),
		quotas:       make(map[string]TenantQuota),
		leases:       make(map[string]AdmissionLease),
		reservations: make(map[string]Reservation),
	}
}

// Config returns the effective gate bounds after normalisation.
func (g *TenantAdmissionLeaseGate) Config() GateConfig {
	return g.cfg
}

// RegisterTenantQuota creates or updates one tenant quota. A blank tenant
// reports ErrInvalidTenant and a non-positive limit reports ErrInvalidQuota.
// Updating an existing tenant replaces its limit without consuming another
// table slot and without resetting its generation, in-flight units or
// committed counter. A new tenant when the table already holds
// QuotaTableLimit entries reports ErrQuotaTableFull and the table is
// unchanged. Lowering a limit below current in-flight usage is allowed: the
// existing reservations remain, but new reservations are refused until
// enough in-flight units are closed.
func (g *TenantAdmissionLeaseGate) RegisterTenantQuota(tenant string, limit int64) (TenantQuota, error) {
	return g.registerTenantQuota(tenant, limit)
}

// AcquireLease issues the tenant's admission lease at req.Now. A blank tenant
// reports ErrInvalidTenant, a zero instant ErrInvalidRequest and an unknown
// tenant ErrQuotaNotFound. When the tenant already holds an active lease that
// has not expired, the call reports ErrLeaseBusy and the current lease is
// untouched. When the previous lease is expired or released, the call first
// retires it, aborting any reservations it still covers, then issues a lease
// with the next generation, expiry req.Now plus LeaseTTL, zero renewals and
// zero in-flight units. Concurrent calls for the same tenant admit exactly
// one winner; every other caller observes ErrLeaseBusy.
func (g *TenantAdmissionLeaseGate) AcquireLease(req AcquireLeaseRequest) (AdmissionLease, error) {
	return g.acquireLease(req)
}

// RenewLease extends one active lease. The handle must be complete
// (ErrInvalidHandle) and must match the live lease exactly; a handle from an
// older generation reports ErrStaleLease and counts one stale rejection. A
// released lease reports ErrLeaseReleased, an expired lease or a renewal at
// or after ExpiresAt reports ErrLeaseExpired. Renewal is accepted only at an
// instant strictly later than the previous renewal; the same instant and a
// backwards clock report ErrRenewConflict. A successful renewal sets the
// expiry to the later of the old expiry and req.Now plus LeaseTTL, records
// req.Now as the last renewal instant and increments the renewal count.
// In-flight units and reservations are unchanged.
func (g *TenantAdmissionLeaseGate) RenewLease(req RenewLeaseRequest) (AdmissionLease, error) {
	return g.renewLease(req)
}

// ReleaseLease returns one active lease to the tenant history. The handle
// must match the live lease generation (ErrStaleLease otherwise). A released
// lease reports ErrLeaseReleased and an expired lease or an instant at or
// after ExpiresAt reports ErrLeaseExpired. A lease that still covers open
// reservations reports ErrInFlightReservations and stays active; every
// reservation must be committed or aborted first. On success the lease becomes
// released, the tenant's active lease slot is cleared and the tenant
// generation is left unchanged until the next acquisition. Releasing twice
// with the same handle therefore reports ErrLeaseReleased; after a new lease
// is issued the old handle reports ErrStaleLease.
func (g *TenantAdmissionLeaseGate) ReleaseLease(req ReleaseLeaseRequest) (AdmissionLease, error) {
	return g.releaseLease(req)
}

// Reserve opens one in-flight reservation under an active lease. The handle
// must be complete (ErrInvalidHandle) and current (ErrStaleLease), units must
// be positive (ErrInvalidUnits) and the instant non-zero (ErrInvalidRequest).
// Unknown tenants report ErrQuotaNotFound and unknown lease identifiers
// ErrLeaseNotFound. A released lease reports ErrLeaseReleased; an expired
// lease or an instant at or after ExpiresAt reports ErrLeaseExpired without
// opening a reservation. A lease already holding MaxReservationsPerLease open
// reservations reports ErrReservationLimit. When units exceed the tenant's
// remaining Limit minus InFlight the call reports ErrQuotaExceeded and leaves
// the quota, the lease and the reservation table untouched. A successful
// reservation consumes a fresh identifier, increments InFlight on both the
// quota and the lease, increments the open reservation count and never
// exceeds the configured quota under concurrency.
func (g *TenantAdmissionLeaseGate) Reserve(req ReserveRequest) (Reservation, error) {
	return g.reserve(req)
}

// CommitReservation closes one open reservation as committed at req.Now. The
// handle must match the live lease (ErrStaleLease otherwise). A released
// lease reports ErrLeaseReleased; an expired lease or an instant at or after
// ExpiresAt reports ErrLeaseExpired and the reservation stays open for the
// next sweep. Unknown reservation identifiers report ErrReservationNotFound
// and already closed reservations ErrReservationClosed. On success the units
// move out of InFlight on the quota and the lease, Committed grows by the
// same units exactly once, the open reservation count decreases and the
// reservation retains the committing instant. A committed reservation never
// counts against admission capacity again.
func (g *TenantAdmissionLeaseGate) CommitReservation(req CloseReservationRequest) (Reservation, error) {
	return g.closeReservation(req, true)
}

// AbortReservation closes one open reservation as aborted at req.Now without
// committing usage. The handle, lease state and expiry checks are identical to
// CommitReservation. On success the units leave InFlight on both the quota and
// the lease exactly once, Committed is unchanged and the capacity becomes
// available to later reservations. Double abort reports ErrReservationClosed.
func (g *TenantAdmissionLeaseGate) AbortReservation(req CloseReservationRequest) (Reservation, error) {
	return g.closeReservation(req, false)
}

// SweepExpired retires every active lease whose ExpiresAt is at or before
// now. Each expired lease becomes LeaseExpired, every reservation still open
// under it becomes ReservationAborted, the covered units leave both InFlight
// counters, and the tenant's active lease slot is cleared. Leases expiring
// after now and inactive leases are untouched. The returned result counts the
// leases expired and reservations aborted by this call; a second sweep at the
// same instant changes nothing and returns zero counts.
func (g *TenantAdmissionLeaseGate) SweepExpired(now time.Time) (SweepResult, error) {
	return g.sweepExpired(now)
}

// Quota returns one tenant quota by identifier. The boolean is false when the
// tenant has never been registered.
func (g *TenantAdmissionLeaseGate) Quota(tenant string) (TenantQuota, bool) {
	return g.getQuota(tenant)
}

// Quotas returns every registered tenant quota ordered by tenant identifier.
func (g *TenantAdmissionLeaseGate) Quotas() []TenantQuota {
	return g.listQuotas()
}

// Lease returns one admission lease by identifier, including released and
// expired history. The boolean is false when the identifier is unknown.
func (g *TenantAdmissionLeaseGate) Lease(leaseID string) (AdmissionLease, bool) {
	return g.getLease(leaseID)
}

// Leases returns every retained lease ordered by lease identifier.
func (g *TenantAdmissionLeaseGate) Leases() []AdmissionLease {
	return g.listLeases()
}

// Reservation returns one reservation by identifier, including committed and
// aborted history. The boolean is false when the identifier is unknown.
func (g *TenantAdmissionLeaseGate) Reservation(reservationID string) (Reservation, bool) {
	return g.getReservation(reservationID)
}

// Reservations returns every retained reservation ordered by reservation
// identifier.
func (g *TenantAdmissionLeaseGate) Reservations() []Reservation {
	return g.listReservations()
}

// Stats returns the cumulative admission counters.
func (g *TenantAdmissionLeaseGate) Stats() GateStats {
	return g.getStats()
}

// QuotaCount returns the number of registered tenant quotas.
func (g *TenantAdmissionLeaseGate) QuotaCount() int {
	return g.quotaCount()
}

// ActiveLeaseCount returns the number of leases currently in LeaseActive.
func (g *TenantAdmissionLeaseGate) ActiveLeaseCount() int {
	return g.activeLeaseCount()
}

// Snapshot deep-copies the configuration, quota table, lease history,
// reservation history and counters. The returned value never aliases live
// state. The schema is:
//
//	{
//	  "version": 1,
//	  "config": {"leaseTTL":n,"quotaTableLimit":n,"maxReservationsPerLease":n},
//	  "nextLeaseID": n,
//	  "nextReservationID": n,
//	  "quotas": [{"tenant":"...","limit":n,"inFlight":n,"committed":n,
//	              "generation":n,"activeLeaseID":"..."}],
//	  "leases": [{"leaseID":"...","tenant":"...","generation":n,"state":"...",
//	              "issuedAt":"...","expiresAt":"...","lastRenewedAt":"...",
//	              "renewals":n,"inFlight":n,"activeReservations":n}],
//	  "reservations": [{"reservationID":"...","leaseID":"...","tenant":"...",
//	                    "generation":n,"units":n,"state":"...",
//	                    "createdAt":"...","closedAt":"..."}],
//	  "stats": {"tenants":n,"activeLeases":n,...}
//	}
func (g *TenantAdmissionLeaseGate) Snapshot() (GateSnapshot, error) {
	return g.createSnapshot()
}

// Restore validates a snapshot completely and then replaces the whole gate in
// one atomic step. A zero or unsupported version, unnormalised or over-limit
// config, more quotas than the table limit, duplicate tenant or lease or
// reservation identifiers, a lease whose tenant quota is missing, an active
// lease that disagrees with the tenant's active lease slot, a reservation
// whose lease, tenant or generation does not match, open reservation units
// that do not add up to the quota and lease InFlight counters, or counters
// that contradict the retained tables all report ErrBadSnapshot. On any
// failure the current config, quota table, lease history, reservation history
// and counters are untouched.
//
// A successful restore advances the generation of every active lease and its
// tenant quota by exactly one, and advances every open reservation with them.
// Expiry instants, limits, in-flight units, committed counters and historical
// records are preserved. A handle captured before the restore therefore
// reports ErrStaleLease on its next renewal, release, reservation or
// reservation closure, while the refreshed handle obtained from Lease or
// Quota continues the same lease under the new generation. Because the whole
// replacement happens under the gate lock, a concurrent request either
// completes entirely against the old generation before the swap or observes
// the new generation after it; it can never be split across both.
func (g *TenantAdmissionLeaseGate) Restore(s GateSnapshot) error {
	return g.restoreSnapshot(s)
}
