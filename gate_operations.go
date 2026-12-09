package task

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

func canonicalTenant(tenant string) string {
	return strings.TrimSpace(tenant)
}

func leaseIDForSequence(sequence uint64) string {
	return fmt.Sprintf("lease-%012d", sequence)
}

func reservationIDForSequence(sequence uint64) string {
	return fmt.Sprintf("reservation-%012d", sequence)
}

func badSnapshotError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadSnapshot, fmt.Sprintf(format, args...))
}

func sortedStringKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (g *TenantAdmissionLeaseGate) registerTenantQuota(tenant string, limit int64) (TenantQuota, error) {
	tenant = canonicalTenant(tenant)
	if tenant == "" {
		return TenantQuota{}, ErrInvalidTenant
	}
	if limit <= 0 {
		return TenantQuota{}, ErrInvalidQuota
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if existing, ok := g.quotas[tenant]; ok {
		existing.Limit = limit
		g.quotas[tenant] = existing
		return existing, nil
	}
	if len(g.quotas) >= g.cfg.QuotaTableLimit {
		return TenantQuota{}, ErrQuotaTableFull
	}

	quota := TenantQuota{Tenant: tenant, Limit: limit}
	g.quotas[tenant] = quota
	g.stats.Tenants = len(g.quotas)
	return quota, nil
}

// retireActiveLeaseLocked moves one active lease to expired and aborts every
// open reservation owned by it. The caller must hold g.mu.
func (g *TenantAdmissionLeaseGate) retireActiveLeaseLocked(lease AdmissionLease, now time.Time) int {
	if lease.State != LeaseActive {
		return 0
	}

	quota := g.quotas[lease.Tenant]
	aborted := 0
	for reservationID, reservation := range g.reservations {
		if reservation.State != ReservationOpen || reservation.LeaseID != lease.LeaseID {
			continue
		}

		reservation.State = ReservationAborted
		reservation.ClosedAt = now
		g.reservations[reservationID] = reservation

		lease.InFlight -= reservation.Units
		lease.ActiveReservations--
		quota.InFlight -= reservation.Units
		g.stats.ReservationsAborted++
		aborted++
	}

	lease.State = LeaseExpired
	g.leases[lease.LeaseID] = lease

	if quota.ActiveLeaseID == lease.LeaseID {
		quota.ActiveLeaseID = ""
	}
	g.quotas[lease.Tenant] = quota

	g.stats.LeasesExpired++
	g.stats.ActiveLeases--
	return aborted
}

func (g *TenantAdmissionLeaseGate) acquireLease(req AcquireLeaseRequest) (AdmissionLease, error) {
	tenant := canonicalTenant(req.Tenant)
	if tenant == "" {
		return AdmissionLease{}, ErrInvalidTenant
	}
	if req.Now.IsZero() {
		return AdmissionLease{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	quota, ok := g.quotas[tenant]
	if !ok {
		return AdmissionLease{}, ErrQuotaNotFound
	}

	if quota.ActiveLeaseID != "" {
		current := g.leases[quota.ActiveLeaseID]
		if current.State == LeaseActive && req.Now.Before(current.ExpiresAt) {
			return AdmissionLease{}, ErrLeaseBusy
		}
		g.retireActiveLeaseLocked(current, req.Now)
		quota = g.quotas[tenant]
	}

	g.nextLeaseID++
	lease := AdmissionLease{
		LeaseID:    leaseIDForSequence(g.nextLeaseID),
		Tenant:     tenant,
		Generation: quota.Generation + 1,
		State:      LeaseActive,
		IssuedAt:   req.Now,
		ExpiresAt:  req.Now.Add(g.cfg.LeaseTTL),
	}

	g.leases[lease.LeaseID] = lease
	quota.Generation = lease.Generation
	quota.ActiveLeaseID = lease.LeaseID
	g.quotas[tenant] = quota

	g.stats.LeasesIssued++
	g.stats.ActiveLeases++
	return lease, nil
}

// resolveHandleLocked authenticates the complete handle against the tenant's
// current generation. A generation fence is checked before terminal lease
// state so a handle from a replaced or restored epoch is always stale.
func (g *TenantAdmissionLeaseGate) resolveHandleLocked(handle LeaseHandle) (AdmissionLease, TenantQuota, error) {
	tenant := canonicalTenant(handle.Tenant)
	if !handle.Valid() || tenant == "" {
		return AdmissionLease{}, TenantQuota{}, ErrInvalidHandle
	}

	quota, ok := g.quotas[tenant]
	if !ok {
		return AdmissionLease{}, TenantQuota{}, ErrQuotaNotFound
	}
	lease, ok := g.leases[handle.LeaseID]
	if !ok {
		return AdmissionLease{}, TenantQuota{}, ErrLeaseNotFound
	}
	if lease.Tenant != tenant {
		return AdmissionLease{}, TenantQuota{}, ErrInvalidHandle
	}
	if handle.Generation != quota.Generation || lease.Generation != quota.Generation {
		g.stats.StaleHandleRejections++
		return AdmissionLease{}, TenantQuota{}, ErrStaleLease
	}

	return lease, quota, nil
}

func validateLeaseAtInstant(lease AdmissionLease, now time.Time) error {
	switch lease.State {
	case LeaseReleased:
		return ErrLeaseReleased
	case LeaseExpired:
		return ErrLeaseExpired
	case LeaseActive:
		if !now.Before(lease.ExpiresAt) {
			return ErrLeaseExpired
		}
		return nil
	default:
		return ErrInvalidHandle
	}
}

func (g *TenantAdmissionLeaseGate) renewLease(req RenewLeaseRequest) (AdmissionLease, error) {
	if req.Now.IsZero() {
		return AdmissionLease{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	lease, _, err := g.resolveHandleLocked(req.Handle)
	if err != nil {
		return AdmissionLease{}, err
	}
	if err := validateLeaseAtInstant(lease, req.Now); err != nil {
		return AdmissionLease{}, err
	}
	if !req.Now.After(lease.LastRenewedAt) {
		return AdmissionLease{}, ErrRenewConflict
	}

	newExpiry := lease.ExpiresAt
	renewedExpiry := req.Now.Add(g.cfg.LeaseTTL)
	if renewedExpiry.After(newExpiry) {
		newExpiry = renewedExpiry
	}

	lease.ExpiresAt = newExpiry
	lease.LastRenewedAt = req.Now
	lease.Renewals++
	g.leases[lease.LeaseID] = lease
	return lease, nil
}

func (g *TenantAdmissionLeaseGate) releaseLease(req ReleaseLeaseRequest) (AdmissionLease, error) {
	if req.Now.IsZero() {
		return AdmissionLease{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	lease, quota, err := g.resolveHandleLocked(req.Handle)
	if err != nil {
		return AdmissionLease{}, err
	}
	if err := validateLeaseAtInstant(lease, req.Now); err != nil {
		return AdmissionLease{}, err
	}
	if lease.ActiveReservations != 0 || lease.InFlight != 0 {
		return AdmissionLease{}, ErrInFlightReservations
	}

	lease.State = LeaseReleased
	g.leases[lease.LeaseID] = lease

	quota.ActiveLeaseID = ""
	g.quotas[quota.Tenant] = quota

	g.stats.LeasesReleased++
	g.stats.ActiveLeases--
	return lease, nil
}

func (g *TenantAdmissionLeaseGate) reserve(req ReserveRequest) (Reservation, error) {
	if !req.Handle.Valid() || canonicalTenant(req.Handle.Tenant) == "" {
		return Reservation{}, ErrInvalidHandle
	}
	if req.Units <= 0 {
		return Reservation{}, ErrInvalidUnits
	}
	if req.Now.IsZero() {
		return Reservation{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	lease, quota, err := g.resolveHandleLocked(req.Handle)
	if err != nil {
		return Reservation{}, err
	}
	if err := validateLeaseAtInstant(lease, req.Now); err != nil {
		return Reservation{}, err
	}
	if lease.ActiveReservations >= g.cfg.MaxReservationsPerLease {
		return Reservation{}, ErrReservationLimit
	}
	if quota.InFlight > quota.Limit || req.Units > quota.Limit-quota.InFlight {
		g.stats.QuotaRejections++
		return Reservation{}, ErrQuotaExceeded
	}

	g.nextResID++
	reservation := Reservation{
		ReservationID: reservationIDForSequence(g.nextResID),
		LeaseID:       lease.LeaseID,
		Tenant:        lease.Tenant,
		Generation:    lease.Generation,
		Units:         req.Units,
		State:         ReservationOpen,
		CreatedAt:     req.Now,
	}
	g.reservations[reservation.ReservationID] = reservation

	lease.InFlight += req.Units
	lease.ActiveReservations++
	g.leases[lease.LeaseID] = lease

	quota.InFlight += req.Units
	g.quotas[quota.Tenant] = quota

	g.stats.ReservationsOpened++
	return reservation, nil
}

func (g *TenantAdmissionLeaseGate) closeReservation(req CloseReservationRequest, commit bool) (Reservation, error) {
	if !req.Handle.Valid() || canonicalTenant(req.Handle.Tenant) == "" {
		return Reservation{}, ErrInvalidHandle
	}
	if req.Now.IsZero() {
		return Reservation{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	lease, _, err := g.resolveHandleLocked(req.Handle)
	if err != nil {
		return Reservation{}, err
	}
	if err := validateLeaseAtInstant(lease, req.Now); err != nil {
		return Reservation{}, err
	}

	reservation, ok := g.reservations[req.ReservationID]
	if !ok {
		return Reservation{}, ErrReservationNotFound
	}
	if reservation.LeaseID != lease.LeaseID || reservation.Tenant != lease.Tenant {
		return Reservation{}, ErrReservationNotFound
	}
	if reservation.State != ReservationOpen {
		return Reservation{}, ErrReservationClosed
	}

	if commit {
		reservation.State = ReservationCommitted
		g.stats.ReservationsCommitted++
	} else {
		reservation.State = ReservationAborted
		g.stats.ReservationsAborted++
	}
	reservation.ClosedAt = req.Now
	g.reservations[reservation.ReservationID] = reservation

	lease.InFlight -= reservation.Units
	lease.ActiveReservations--
	g.leases[lease.LeaseID] = lease

	quota := g.quotas[lease.Tenant]
	quota.InFlight -= reservation.Units
	if commit {
		quota.Committed += reservation.Units
	}
	g.quotas[lease.Tenant] = quota

	return reservation, nil
}

func (g *TenantAdmissionLeaseGate) sweepExpired(now time.Time) (SweepResult, error) {
	if now.IsZero() {
		return SweepResult{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	expiredIDs := make([]string, 0)
	for leaseID, lease := range g.leases {
		if lease.State == LeaseActive && !now.Before(lease.ExpiresAt) {
			expiredIDs = append(expiredIDs, leaseID)
		}
	}
	sort.Strings(expiredIDs)

	result := SweepResult{}
	for _, leaseID := range expiredIDs {
		lease := g.leases[leaseID]
		result.ExpiredLeases++
		result.AbortedReservations += g.retireActiveLeaseLocked(lease, now)
	}
	return result, nil
}

func (g *TenantAdmissionLeaseGate) getQuota(tenant string) (TenantQuota, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	quota, ok := g.quotas[canonicalTenant(tenant)]
	return quota, ok
}

func (g *TenantAdmissionLeaseGate) listQuotas() []TenantQuota {
	g.mu.Lock()
	defer g.mu.Unlock()
	keys := sortedStringKeys(g.quotas)
	result := make([]TenantQuota, 0, len(keys))
	for _, key := range keys {
		result = append(result, g.quotas[key])
	}
	return result
}

func (g *TenantAdmissionLeaseGate) getLease(leaseID string) (AdmissionLease, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	lease, ok := g.leases[leaseID]
	return lease, ok
}

func (g *TenantAdmissionLeaseGate) listLeases() []AdmissionLease {
	g.mu.Lock()
	defer g.mu.Unlock()
	keys := sortedStringKeys(g.leases)
	result := make([]AdmissionLease, 0, len(keys))
	for _, key := range keys {
		result = append(result, g.leases[key])
	}
	return result
}

func (g *TenantAdmissionLeaseGate) getReservation(reservationID string) (Reservation, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	reservation, ok := g.reservations[reservationID]
	return reservation, ok
}

func (g *TenantAdmissionLeaseGate) listReservations() []Reservation {
	g.mu.Lock()
	defer g.mu.Unlock()
	keys := sortedStringKeys(g.reservations)
	result := make([]Reservation, 0, len(keys))
	for _, key := range keys {
		result = append(result, g.reservations[key])
	}
	return result
}

func (g *TenantAdmissionLeaseGate) getStats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

func (g *TenantAdmissionLeaseGate) quotaCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.quotas)
}

func (g *TenantAdmissionLeaseGate) activeLeaseCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	count := 0
	for _, lease := range g.leases {
		if lease.State == LeaseActive {
			count++
		}
	}
	return count
}

func (g *TenantAdmissionLeaseGate) createSnapshot() (GateSnapshot, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	quotas := make([]TenantQuota, 0, len(g.quotas))
	for _, key := range sortedStringKeys(g.quotas) {
		quotas = append(quotas, g.quotas[key])
	}
	leases := make([]AdmissionLease, 0, len(g.leases))
	for _, key := range sortedStringKeys(g.leases) {
		leases = append(leases, g.leases[key])
	}
	reservations := make([]Reservation, 0, len(g.reservations))
	for _, key := range sortedStringKeys(g.reservations) {
		reservations = append(reservations, g.reservations[key])
	}

	return GateSnapshot{
		Version:           SnapshotVersion,
		Config:            g.cfg,
		NextLeaseID:       g.nextLeaseID,
		NextReservationID: g.nextResID,
		Quotas:            quotas,
		Leases:            leases,
		Reservations:      reservations,
		Stats:             g.stats,
	}, nil
}

func addNonNegativeInt64(left, right int64) (int64, bool) {
	if right < 0 || left < 0 || left > (1<<63-1)-right {
		return 0, false
	}
	return left + right, true
}

func (g *TenantAdmissionLeaseGate) restoreSnapshot(snapshot GateSnapshot) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if snapshot.Version != SnapshotVersion {
		return badSnapshotError("unsupported version %d", snapshot.Version)
	}
	effectiveConfig := snapshot.Config.normalized()
	if snapshot.Config != effectiveConfig {
		return badSnapshotError("config is not normalized")
	}
	if len(snapshot.Quotas) > effectiveConfig.QuotaTableLimit {
		return badSnapshotError("quota table exceeds configured limit")
	}

	quotas := make(map[string]TenantQuota, len(snapshot.Quotas))
	for _, quota := range snapshot.Quotas {
		if canonicalTenant(quota.Tenant) == "" || quota.Limit <= 0 || quota.InFlight < 0 || quota.Committed < 0 {
			return badSnapshotError("invalid tenant quota %q", quota.Tenant)
		}
		if _, duplicate := quotas[quota.Tenant]; duplicate {
			return badSnapshotError("duplicate tenant %q", quota.Tenant)
		}
		quotas[quota.Tenant] = quota
	}

	leases := make(map[string]AdmissionLease, len(snapshot.Leases))
	leasesByTenant := make(map[string][]AdmissionLease)
	activeLeaseCount := 0
	expiredLeaseCount := 0
	releasedLeaseCount := 0
	for _, lease := range snapshot.Leases {
		if lease.LeaseID == "" || canonicalTenant(lease.Tenant) == "" || lease.Generation == 0 ||
			!lease.State.Valid() || lease.IssuedAt.IsZero() || lease.ExpiresAt.IsZero() ||
			lease.Renewals < 0 || lease.InFlight < 0 || lease.ActiveReservations < 0 {
			return badSnapshotError("invalid lease %q", lease.LeaseID)
		}
		if _, duplicate := leases[lease.LeaseID]; duplicate {
			return badSnapshotError("duplicate lease identifier %q", lease.LeaseID)
		}
		if _, ok := quotas[lease.Tenant]; !ok {
			return badSnapshotError("lease %q references missing tenant %q", lease.LeaseID, lease.Tenant)
		}
		leases[lease.LeaseID] = lease
		leasesByTenant[lease.Tenant] = append(leasesByTenant[lease.Tenant], lease)
		switch lease.State {
		case LeaseActive:
			activeLeaseCount++
		case LeaseExpired:
			expiredLeaseCount++
		case LeaseReleased:
			releasedLeaseCount++
		}
	}

	for _, quota := range snapshot.Quotas {
		maxGeneration := uint64(0)
		for _, lease := range leasesByTenant[quota.Tenant] {
			if lease.Generation > maxGeneration {
				maxGeneration = lease.Generation
			}
		}
		if quota.Generation != maxGeneration {
			return badSnapshotError("tenant %q generation %d does not match lease generations", quota.Tenant, quota.Generation)
		}

		if quota.ActiveLeaseID == "" {
			for _, lease := range leasesByTenant[quota.Tenant] {
				if lease.State == LeaseActive {
					return badSnapshotError("tenant %q has an active lease without an active slot", quota.Tenant)
				}
			}
			continue
		}

		activeLease, ok := leases[quota.ActiveLeaseID]
		if !ok || activeLease.Tenant != quota.Tenant || activeLease.State != LeaseActive || activeLease.Generation != quota.Generation {
			return badSnapshotError("tenant %q active lease slot is inconsistent", quota.Tenant)
		}
	}

	for _, lease := range snapshot.Leases {
		quota := quotas[lease.Tenant]
		if lease.State == LeaseActive && quota.ActiveLeaseID != lease.LeaseID {
			return badSnapshotError("active lease %q disagrees with quota slot", lease.LeaseID)
		}
		if lease.State != LeaseActive && quota.ActiveLeaseID == lease.LeaseID {
			return badSnapshotError("terminal lease %q still occupies active slot", lease.LeaseID)
		}
	}

	reservations := make(map[string]Reservation, len(snapshot.Reservations))
	tenantOpenUnits := make(map[string]int64)
	leaseOpenUnits := make(map[string]int64)
	leaseOpenCount := make(map[string]int)
	committedReservationCount := 0
	abortedReservationCount := 0
	for _, reservation := range snapshot.Reservations {
		if reservation.ReservationID == "" || canonicalTenant(reservation.Tenant) == "" || reservation.Generation == 0 ||
			reservation.Units <= 0 || !reservation.State.Valid() || reservation.CreatedAt.IsZero() {
			return badSnapshotError("invalid reservation %q", reservation.ReservationID)
		}
		if _, duplicate := reservations[reservation.ReservationID]; duplicate {
			return badSnapshotError("duplicate reservation identifier %q", reservation.ReservationID)
		}
		lease, ok := leases[reservation.LeaseID]
		if !ok || lease.Tenant != reservation.Tenant {
			return badSnapshotError("reservation %q references inconsistent lease", reservation.ReservationID)
		}

		switch reservation.State {
		case ReservationOpen:
			if reservation.Generation != lease.Generation || lease.State != LeaseActive {
				return badSnapshotError("open reservation %q has inconsistent generation or lease state", reservation.ReservationID)
			}
			units, ok := addNonNegativeInt64(tenantOpenUnits[reservation.Tenant], reservation.Units)
			if !ok {
				return badSnapshotError("tenant open units overflow")
			}
			tenantOpenUnits[reservation.Tenant] = units
			units, ok = addNonNegativeInt64(leaseOpenUnits[reservation.LeaseID], reservation.Units)
			if !ok {
				return badSnapshotError("lease open units overflow")
			}
			leaseOpenUnits[reservation.LeaseID] = units
			leaseOpenCount[reservation.LeaseID]++
		case ReservationCommitted:
			committedReservationCount++
			if reservation.Generation > lease.Generation {
				return badSnapshotError("committed reservation %q generation is newer than its lease", reservation.ReservationID)
			}
		case ReservationAborted:
			abortedReservationCount++
			if reservation.Generation > lease.Generation {
				return badSnapshotError("aborted reservation %q generation is newer than its lease", reservation.ReservationID)
			}
		}
		reservations[reservation.ReservationID] = reservation
	}

	for leaseID, lease := range leases {
		if lease.InFlight != leaseOpenUnits[leaseID] || lease.ActiveReservations != leaseOpenCount[leaseID] {
			return badSnapshotError("lease %q in-flight counters do not match reservations", leaseID)
		}
	}
	for tenant, quota := range quotas {
		if quota.InFlight != tenantOpenUnits[tenant] {
			return badSnapshotError("tenant %q in-flight units do not match reservations", tenant)
		}
		var leaseUnits int64
		for _, lease := range leasesByTenant[tenant] {
			units, ok := addNonNegativeInt64(leaseUnits, lease.InFlight)
			if !ok {
				return badSnapshotError("tenant lease units overflow")
			}
			leaseUnits = units
		}
		if quota.InFlight != leaseUnits {
			return badSnapshotError("tenant %q quota and lease in-flight counters diverge", tenant)
		}
	}

	expectedStats := GateStats{
		Tenants:               len(snapshot.Quotas),
		ActiveLeases:          activeLeaseCount,
		LeasesIssued:          uint64(len(snapshot.Leases)),
		LeasesExpired:         uint64(expiredLeaseCount),
		LeasesReleased:        uint64(releasedLeaseCount),
		ReservationsOpened:    uint64(len(snapshot.Reservations)),
		ReservationsCommitted: uint64(committedReservationCount),
		ReservationsAborted:   uint64(abortedReservationCount),
		QuotaRejections:       snapshot.Stats.QuotaRejections,
		StaleHandleRejections: snapshot.Stats.StaleHandleRejections,
	}
	if snapshot.Stats != expectedStats {
		return badSnapshotError("stats counters contradict retained tables")
	}

	for tenant, quota := range quotas {
		if quota.ActiveLeaseID != "" {
			quota.Generation++
			quotas[tenant] = quota
		}
	}
	for leaseID, lease := range leases {
		if lease.State == LeaseActive {
			lease.Generation++
			leases[leaseID] = lease
		}
	}
	for reservationID, reservation := range reservations {
		if reservation.State == ReservationOpen {
			reservation.Generation++
			reservations[reservationID] = reservation
		}
	}

	g.cfg = effectiveConfig
	g.quotas = quotas
	g.leases = leases
	g.reservations = reservations
	g.nextLeaseID = snapshot.NextLeaseID
	g.nextResID = snapshot.NextReservationID
	g.stats = snapshot.Stats
	return nil
}
