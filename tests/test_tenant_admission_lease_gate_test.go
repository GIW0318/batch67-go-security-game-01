package task_test

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-tenant-admission-lease-01"
)

var leaseBaseTime = time.Date(2026, time.December, 9, 10, 0, 0, 0, time.UTC)

func leaseAt(offset time.Duration) time.Time {
	return leaseBaseTime.Add(offset)
}

func testLeaseConfig() impl.GateConfig {
	return impl.GateConfig{
		LeaseTTL:                30 * time.Second,
		QuotaTableLimit:         impl.DefaultQuotaTableLimit,
		MaxReservationsPerLease: impl.DefaultMaxReservationsPerLease,
	}
}

func newLeaseGate(t *testing.T) *impl.TenantAdmissionLeaseGate {
	t.Helper()
	return newLeaseGateWithConfig(t, testLeaseConfig())
}

func newLeaseGateWithConfig(t *testing.T, cfg impl.GateConfig) *impl.TenantAdmissionLeaseGate {
	t.Helper()
	g := impl.NewTenantAdmissionLeaseGate(cfg)
	if g == nil {
		t.Fatal("NewTenantAdmissionLeaseGate returned nil")
	}
	return g
}

func mustRegisterQuota(t *testing.T, g *impl.TenantAdmissionLeaseGate, tenant string, limit int64) impl.TenantQuota {
	t.Helper()
	q, err := g.RegisterTenantQuota(tenant, limit)
	if err != nil {
		t.Fatalf("RegisterTenantQuota(%q, %d) failed: %v", tenant, limit, err)
	}
	return q
}

func mustAcquireLease(t *testing.T, g *impl.TenantAdmissionLeaseGate, tenant string, now time.Time) impl.AdmissionLease {
	t.Helper()
	lease, err := g.AcquireLease(impl.AcquireLeaseRequest{Tenant: tenant, Now: now})
	if err != nil {
		t.Fatalf("AcquireLease(%q) at %v failed: %v", tenant, now, err)
	}
	return lease
}

func mustRenewLease(t *testing.T, g *impl.TenantAdmissionLeaseGate, handle impl.LeaseHandle, now time.Time) impl.AdmissionLease {
	t.Helper()
	lease, err := g.RenewLease(impl.RenewLeaseRequest{Handle: handle, Now: now})
	if err != nil {
		t.Fatalf("RenewLease(%+v) at %v failed: %v", handle, now, err)
	}
	return lease
}

func mustReserve(t *testing.T, g *impl.TenantAdmissionLeaseGate, handle impl.LeaseHandle, units int64, now time.Time) impl.Reservation {
	t.Helper()
	res, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: units, Now: now})
	if err != nil {
		t.Fatalf("Reserve(%+v, %d) at %v failed: %v", handle, units, now, err)
	}
	return res
}

func mustCommit(t *testing.T, g *impl.TenantAdmissionLeaseGate, handle impl.LeaseHandle, reservationID string, now time.Time) impl.Reservation {
	t.Helper()
	res, err := g.CommitReservation(impl.CloseReservationRequest{Handle: handle, ReservationID: reservationID, Now: now})
	if err != nil {
		t.Fatalf("CommitReservation(%q) at %v failed: %v", reservationID, now, err)
	}
	return res
}

func mustAbort(t *testing.T, g *impl.TenantAdmissionLeaseGate, handle impl.LeaseHandle, reservationID string, now time.Time) impl.Reservation {
	t.Helper()
	res, err := g.AbortReservation(impl.CloseReservationRequest{Handle: handle, ReservationID: reservationID, Now: now})
	if err != nil {
		t.Fatalf("AbortReservation(%q) at %v failed: %v", reservationID, now, err)
	}
	return res
}

func handleFor(lease impl.AdmissionLease) impl.LeaseHandle {
	return impl.LeaseHandle{Tenant: lease.Tenant, LeaseID: lease.LeaseID, Generation: lease.Generation}
}

// Test 1: tenant quota registration validates identifiers and positive limits.
func TestRegisterTenantQuotaValidation(t *testing.T) {
	g := newLeaseGate(t)

	if _, err := g.RegisterTenantQuota("", 10); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant: got %v, want ErrInvalidTenant", err)
	}
	if _, err := g.RegisterTenantQuota("   ", 10); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("whitespace tenant: got %v, want ErrInvalidTenant", err)
	}
	if _, err := g.RegisterTenantQuota("acme", 0); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("zero limit: got %v, want ErrInvalidQuota", err)
	}
	if _, err := g.RegisterTenantQuota("acme", -5); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("negative limit: got %v, want ErrInvalidQuota", err)
	}

	q := mustRegisterQuota(t, g, "acme", 10)
	if q.Tenant != "acme" || q.Limit != 10 || q.InFlight != 0 || q.Committed != 0 || q.Generation != 0 || q.ActiveLeaseID != "" {
		t.Fatalf("new quota = %+v, want tenant acme limit 10 and empty usage", q)
	}
	if got := g.QuotaCount(); got != 1 {
		t.Fatalf("QuotaCount = %d, want 1", got)
	}
}

// Test 2: re-registering an existing tenant updates the limit in place and
// preserves its lease generation and live usage.
func TestRegisterTenantQuotaUpdateKeepsUsage(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	mustReserve(t, g, handle, 3, leaseAt(time.Second))

	updated := mustRegisterQuota(t, g, "acme", 20)
	if updated.Limit != 20 {
		t.Fatalf("updated limit = %d, want 20", updated.Limit)
	}
	if updated.InFlight != 3 || updated.Committed != 0 {
		t.Fatalf("updated usage = %+v, want 3 in flight and 0 committed", updated)
	}
	if updated.Generation != lease.Generation || updated.ActiveLeaseID != lease.LeaseID {
		t.Fatalf("re-registration reset lease identity: %+v", updated)
	}
	if got := g.QuotaCount(); got != 1 {
		t.Fatalf("QuotaCount after update = %d, want 1", got)
	}
}

// Test 3: the quota table holds exactly four thousand and ninety-six tenants.
func TestQuotaTableCapacity4096(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.QuotaTableLimit = impl.MaxQuotaTableLimit
	g := newLeaseGateWithConfig(t, cfg)
	if got := g.Config().QuotaTableLimit; got != 4096 {
		t.Fatalf("QuotaTableLimit = %d, want 4096", got)
	}

	for i := 0; i < 4096; i++ {
		mustRegisterQuota(t, g, fmt.Sprintf("tenant-%04d", i), 1)
	}
	if got := g.QuotaCount(); got != 4096 {
		t.Fatalf("QuotaCount = %d, want 4096", got)
	}
	if _, err := g.RegisterTenantQuota("tenant-overflow", 1); !errors.Is(err, impl.ErrQuotaTableFull) {
		t.Fatalf("overflow registration: got %v, want ErrQuotaTableFull", err)
	}
	if got := g.QuotaCount(); got != 4096 {
		t.Fatalf("QuotaCount after overflow = %d, want 4096", got)
	}
}

// Test 4: a configured limit above the absolute ceiling is clamped to 4096,
// and the clamped table still rejects the next new tenant.
func TestQuotaTableHardCapIgnoresLargerConfig(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.QuotaTableLimit = 10000
	g := newLeaseGateWithConfig(t, cfg)
	if got := g.Config().QuotaTableLimit; got != impl.MaxQuotaTableLimit {
		t.Fatalf("clamped QuotaTableLimit = %d, want %d", got, impl.MaxQuotaTableLimit)
	}

	for i := 0; i < impl.MaxQuotaTableLimit; i++ {
		mustRegisterQuota(t, g, fmt.Sprintf("cap-%04d", i), 2)
	}
	if _, err := g.RegisterTenantQuota("cap-overflow", 2); !errors.Is(err, impl.ErrQuotaTableFull) {
		t.Fatalf("registration past clamped cap: got %v, want ErrQuotaTableFull", err)
	}
}

// Test 5: acquiring a lease requires a registered tenant and a real instant.
func TestAcquireLeaseRequiresRegisteredTenant(t *testing.T) {
	g := newLeaseGate(t)

	if _, err := g.AcquireLease(impl.AcquireLeaseRequest{Tenant: "", Now: leaseBaseTime}); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant: got %v, want ErrInvalidTenant", err)
	}
	if _, err := g.AcquireLease(impl.AcquireLeaseRequest{Tenant: "ghost", Now: leaseBaseTime}); !errors.Is(err, impl.ErrQuotaNotFound) {
		t.Fatalf("unknown tenant: got %v, want ErrQuotaNotFound", err)
	}
	mustRegisterQuota(t, g, "acme", 5)
	if _, err := g.AcquireLease(impl.AcquireLeaseRequest{Tenant: "acme", Now: time.Time{}}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero instant: got %v, want ErrInvalidRequest", err)
	}
	if got := g.QuotaCount(); got != 1 {
		t.Fatalf("QuotaCount = %d, want 1", got)
	}
}

// Test 6: a fresh lease carries generation one, a full TTL and no usage.
func TestAcquireLeaseIssuesGenerationAndExpiry(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)

	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	if lease.LeaseID == "" {
		t.Fatal("issued lease has an empty identifier")
	}
	if lease.State != impl.LeaseActive || lease.Generation != 1 {
		t.Fatalf("lease state/generation = %s/%d, want active/1", lease.State, lease.Generation)
	}
	if !lease.IssuedAt.Equal(leaseBaseTime) {
		t.Fatalf("IssuedAt = %v, want %v", lease.IssuedAt, leaseBaseTime)
	}
	if !lease.ExpiresAt.Equal(leaseAt(30 * time.Second)) {
		t.Fatalf("ExpiresAt = %v, want %v", lease.ExpiresAt, leaseAt(30*time.Second))
	}
	if lease.Renewals != 0 || lease.InFlight != 0 || lease.ActiveReservations != 0 {
		t.Fatalf("new lease usage = %+v, want empty", lease)
	}
	if got, ok := g.Lease(lease.LeaseID); !ok || got.LeaseID != lease.LeaseID {
		t.Fatalf("Lease(%q) = %+v, %v", lease.LeaseID, got, ok)
	}
	q, ok := g.Quota("acme")
	if !ok || q.ActiveLeaseID != lease.LeaseID || q.Generation != lease.Generation {
		t.Fatalf("quota after acquisition = %+v, %v", q, ok)
	}
	if got := g.ActiveLeaseCount(); got != 1 {
		t.Fatalf("ActiveLeaseCount = %d, want 1", got)
	}
	if got := g.Stats().LeasesIssued; got != 1 {
		t.Fatalf("LeasesIssued = %d, want 1", got)
	}
}

// Test 7: two hundred and fifty-six concurrent acquisitions for one tenant
// admit exactly one active lease.
func TestConcurrent256SameTenantSingleLease(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)

	type outcome struct {
		lease impl.AdmissionLease
		err   error
	}
	results := make(chan outcome, 256)
	var wg sync.WaitGroup
	for i := 0; i < 256; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := g.AcquireLease(impl.AcquireLeaseRequest{Tenant: "acme", Now: leaseBaseTime})
			results <- outcome{lease: lease, err: err}
		}()
	}
	wg.Wait()
	close(results)

	successes := 0
	busy := 0
	for out := range results {
		switch {
		case out.err == nil:
			successes++
			if out.lease.State != impl.LeaseActive {
				t.Fatalf("winning lease is not active: %+v", out.lease)
			}
		case errors.Is(out.err, impl.ErrLeaseBusy):
			busy++
		default:
			t.Fatalf("unexpected acquisition error: %v", out.err)
		}
	}
	if successes != 1 || busy != 255 {
		t.Fatalf("successes/busy = %d/%d, want 1/255", successes, busy)
	}
	if got := g.ActiveLeaseCount(); got != 1 {
		t.Fatalf("ActiveLeaseCount = %d, want 1", got)
	}
	if got := len(g.Leases()); got != 1 {
		t.Fatalf("len(Leases) = %d, want 1", got)
	}
}

// Test 8: acquisition at the expiry instant retires the old lease, aborts its
// reservations and advances the tenant generation atomically.
func TestAcquireAfterExpiryReclaimsOldLease(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	oldLease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	oldHandle := handleFor(oldLease)
	res := mustReserve(t, g, oldHandle, 4, leaseAt(time.Second))

	nextLease, err := g.AcquireLease(impl.AcquireLeaseRequest{Tenant: "acme", Now: leaseAt(30 * time.Second)})
	if err != nil {
		t.Fatalf("AcquireLease at expiry failed: %v", err)
	}
	if nextLease.Generation != oldLease.Generation+1 {
		t.Fatalf("new generation = %d, want %d", nextLease.Generation, oldLease.Generation+1)
	}
	if nextLease.State != impl.LeaseActive {
		t.Fatalf("new lease state = %s, want active", nextLease.State)
	}
	old, ok := g.Lease(oldLease.LeaseID)
	if !ok || old.State != impl.LeaseExpired {
		t.Fatalf("old lease = %+v, %v, want expired", old, ok)
	}
	closed, ok := g.Reservation(res.ReservationID)
	if !ok || closed.State != impl.ReservationAborted {
		t.Fatalf("old reservation = %+v, %v, want aborted", closed, ok)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 0 || q.ActiveLeaseID != nextLease.LeaseID {
		t.Fatalf("quota after reclaim = %+v, want zero in flight and new lease", q)
	}
	if _, err := g.Reserve(impl.ReserveRequest{Handle: oldHandle, Units: 1, Now: leaseAt(31 * time.Second)}); !errors.Is(err, impl.ErrStaleLease) {
		t.Fatalf("old handle reserve: got %v, want ErrStaleLease", err)
	}
}

// Test 9: renewal extends from the later of the old expiry and the renewal
// instant and increments the renewal count.
func TestRenewLeaseExtendsExpiryAndRenewalCount(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	mustReserve(t, g, handle, 2, leaseAt(time.Second))

	renewed := mustRenewLease(t, g, handle, leaseAt(10*time.Second))
	if !renewed.ExpiresAt.Equal(leaseAt(40 * time.Second)) {
		t.Fatalf("renewed ExpiresAt = %v, want %v", renewed.ExpiresAt, leaseAt(40*time.Second))
	}
	if !renewed.LastRenewedAt.Equal(leaseAt(10*time.Second)) || renewed.Renewals != 1 {
		t.Fatalf("renewal metadata = %+v, want one renewal at +10s", renewed)
	}
	if renewed.InFlight != 2 || renewed.State != impl.LeaseActive {
		t.Fatalf("renewed lease = %+v, want active with 2 in flight", renewed)
	}
}

// Test 10: renewal exactly at the expiry instant is refused and does not
// move the deadline.
func TestRenewAtExpiryBoundaryRejected(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)

	if _, err := g.RenewLease(impl.RenewLeaseRequest{Handle: handle, Now: leaseAt(30 * time.Second)}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("renew at expiry: got %v, want ErrLeaseExpired", err)
	}
	unchanged, _ := g.Lease(lease.LeaseID)
	if !unchanged.ExpiresAt.Equal(lease.ExpiresAt) || unchanged.Renewals != 0 {
		t.Fatalf("lease changed after rejected renewal: %+v", unchanged)
	}
}

// Test 11: a second renewal at the same instant is a conflict, not another
// extension.
func TestDuplicateRenewalAtSameInstantRejected(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	first := mustRenewLease(t, g, handle, leaseAt(10*time.Second))

	if _, err := g.RenewLease(impl.RenewLeaseRequest{Handle: handle, Now: leaseAt(10 * time.Second)}); !errors.Is(err, impl.ErrRenewConflict) {
		t.Fatalf("duplicate renewal: got %v, want ErrRenewConflict", err)
	}
	unchanged, _ := g.Lease(first.LeaseID)
	if !unchanged.ExpiresAt.Equal(first.ExpiresAt) || unchanged.Renewals != 1 {
		t.Fatalf("duplicate renewal changed lease: %+v", unchanged)
	}
}

// Test 12: after a replacement lease is issued, the old handle is stale for
// renewal and release while the current handle still works.
func TestRenewWithOldGenerationHandleRejected(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	oldLease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	oldHandle := handleFor(oldLease)
	nextLease := mustAcquireLease(t, g, "acme", leaseAt(30*time.Second))
	if nextLease.Generation != oldHandle.Generation+1 {
		t.Fatalf("new generation = %d, want %d", nextLease.Generation, oldHandle.Generation+1)
	}

	if _, err := g.RenewLease(impl.RenewLeaseRequest{Handle: oldHandle, Now: leaseAt(31 * time.Second)}); !errors.Is(err, impl.ErrStaleLease) {
		t.Fatalf("old handle renew: got %v, want ErrStaleLease", err)
	}
	if _, err := g.ReleaseLease(impl.ReleaseLeaseRequest{Handle: oldHandle, Now: leaseAt(31 * time.Second)}); !errors.Is(err, impl.ErrStaleLease) {
		t.Fatalf("old handle release: got %v, want ErrStaleLease", err)
	}
	if _, err := g.RenewLease(impl.RenewLeaseRequest{Handle: handleFor(nextLease), Now: leaseAt(31 * time.Second)}); err != nil {
		t.Fatalf("current handle renew failed: %v", err)
	}
}

// Test 13: a lease with open reservations cannot be released until every
// reservation is closed.
func TestReleaseRejectsOpenReservations(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	res := mustReserve(t, g, handle, 3, leaseAt(time.Second))

	if _, err := g.ReleaseLease(impl.ReleaseLeaseRequest{Handle: handle, Now: leaseAt(2 * time.Second)}); !errors.Is(err, impl.ErrInFlightReservations) {
		t.Fatalf("release with reservation: got %v, want ErrInFlightReservations", err)
	}
	active, _ := g.Lease(lease.LeaseID)
	if active.State != impl.LeaseActive || active.InFlight != 3 {
		t.Fatalf("lease after rejected release = %+v, want active with 3 in flight", active)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 3 {
		t.Fatalf("quota in flight after rejected release = %d, want 3", q.InFlight)
	}

	mustAbort(t, g, handle, res.ReservationID, leaseAt(3*time.Second))
	released, err := g.ReleaseLease(impl.ReleaseLeaseRequest{Handle: handle, Now: leaseAt(4 * time.Second)})
	if err != nil {
		t.Fatalf("release after abort failed: %v", err)
	}
	if released.State != impl.LeaseReleased {
		t.Fatalf("released state = %s, want released", released.State)
	}
}

// Test 14: releasing twice is reported as released, and a later lease makes
// the first handle stale.
func TestReleaseThenDuplicateReleaseAndReacquire(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)

	released, err := g.ReleaseLease(impl.ReleaseLeaseRequest{Handle: handle, Now: leaseAt(time.Second)})
	if err != nil {
		t.Fatalf("first release failed: %v", err)
	}
	if released.State != impl.LeaseReleased {
		t.Fatalf("first release state = %s, want released", released.State)
	}
	if _, err := g.ReleaseLease(impl.ReleaseLeaseRequest{Handle: handle, Now: leaseAt(2 * time.Second)}); !errors.Is(err, impl.ErrLeaseReleased) {
		t.Fatalf("duplicate release: got %v, want ErrLeaseReleased", err)
	}
	q, _ := g.Quota("acme")
	if q.ActiveLeaseID != "" {
		t.Fatalf("quota still points at released lease: %+v", q)
	}

	next := mustAcquireLease(t, g, "acme", leaseAt(3*time.Second))
	if next.Generation != lease.Generation+1 {
		t.Fatalf("reissued generation = %d, want %d", next.Generation, lease.Generation+1)
	}
	if _, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: 1, Now: leaseAt(4 * time.Second)}); !errors.Is(err, impl.ErrStaleLease) {
		t.Fatalf("old handle after reissue: got %v, want ErrStaleLease", err)
	}
	old, _ := g.Lease(lease.LeaseID)
	if old.State != impl.LeaseReleased {
		t.Fatalf("old lease state = %s, want released", old.State)
	}
}

// Test 15: a reservation that would cross the tenant limit is rejected
// without a partial decrement.
func TestReserveOverQuotaRejectedAtomically(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	first := mustReserve(t, g, handle, 6, leaseAt(time.Second))

	if _, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: 5, Now: leaseAt(2 * time.Second)}); !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("over-quota reservation: got %v, want ErrQuotaExceeded", err)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 6 {
		t.Fatalf("quota in flight = %d, want 6", q.InFlight)
	}
	if got := len(g.Reservations()); got != 1 {
		t.Fatalf("len(Reservations) = %d, want 1", got)
	}
	kept, ok := g.Reservation(first.ReservationID)
	if !ok || kept.State != impl.ReservationOpen {
		t.Fatalf("first reservation = %+v, %v, want open", kept, ok)
	}
	if got := g.Stats().QuotaRejections; got != 1 {
		t.Fatalf("QuotaRejections = %d, want 1", got)
	}
}

// Test 16: reservation input validation rejects empty handles, non-positive
// units and unknown lease identifiers without changing usage.
func TestReserveInvalidUnitsAndHandle(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)

	if _, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: 0, Now: leaseAt(time.Second)}); !errors.Is(err, impl.ErrInvalidUnits) {
		t.Fatalf("zero units: got %v, want ErrInvalidUnits", err)
	}
	if _, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: -3, Now: leaseAt(time.Second)}); !errors.Is(err, impl.ErrInvalidUnits) {
		t.Fatalf("negative units: got %v, want ErrInvalidUnits", err)
	}
	if _, err := g.Reserve(impl.ReserveRequest{Handle: impl.LeaseHandle{}, Units: 1, Now: leaseAt(time.Second)}); !errors.Is(err, impl.ErrInvalidHandle) {
		t.Fatalf("empty handle: got %v, want ErrInvalidHandle", err)
	}
	missing := impl.LeaseHandle{Tenant: "acme", LeaseID: "lease-missing", Generation: lease.Generation}
	if _, err := g.Reserve(impl.ReserveRequest{Handle: missing, Units: 1, Now: leaseAt(time.Second)}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("unknown lease: got %v, want ErrLeaseNotFound", err)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 0 || len(g.Reservations()) != 0 {
		t.Fatalf("invalid reservations changed state: quota=%+v reservations=%d", q, len(g.Reservations()))
	}
}

// Test 17: one hundred concurrent reservations against a forty-unit quota
// admit exactly forty and never overshoot.
func TestConcurrentReservationsNeverExceedQuota(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 40)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)

	type outcome struct {
		res impl.Reservation
		err error
	}
	results := make(chan outcome, 100)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: 1, Now: leaseAt(time.Second)})
			results <- outcome{res: res, err: err}
		}()
	}
	wg.Wait()
	close(results)

	successes := 0
	rejected := 0
	seen := make(map[string]bool)
	for out := range results {
		switch {
		case out.err == nil:
			successes++
			if out.res.ReservationID == "" || seen[out.res.ReservationID] {
				t.Fatalf("duplicate or empty reservation id: %q", out.res.ReservationID)
			}
			seen[out.res.ReservationID] = true
		case errors.Is(out.err, impl.ErrQuotaExceeded):
			rejected++
		default:
			t.Fatalf("unexpected reservation error: %v", out.err)
		}
	}
	if successes != 40 || rejected != 60 {
		t.Fatalf("successes/rejected = %d/%d, want 40/60", successes, rejected)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 40 || q.InFlight > q.Limit {
		t.Fatalf("quota after concurrency = %+v, want in flight 40", q)
	}
	current, _ := g.Lease(lease.LeaseID)
	if current.InFlight != 40 || current.ActiveReservations != 40 {
		t.Fatalf("lease after concurrency = %+v, want 40 in flight and 40 reservations", current)
	}
}

// Test 18: the expiry instant itself refuses new reservations.
func TestReserveAfterLeaseExpiryRejected(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)

	if _, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: 1, Now: leaseAt(30 * time.Second)}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("reserve at expiry: got %v, want ErrLeaseExpired", err)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 0 {
		t.Fatalf("quota in flight after expiry rejection = %d, want 0", q.InFlight)
	}
	if got := len(g.Reservations()); got != 0 {
		t.Fatalf("len(Reservations) = %d, want 0", got)
	}
}

// Test 19: the per-lease open reservation cap is enforced and freed by a
// closure.
func TestReservationPerLeaseLimitEnforced(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.MaxReservationsPerLease = 2
	g := newLeaseGateWithConfig(t, cfg)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	first := mustReserve(t, g, handle, 1, leaseAt(time.Second))
	mustReserve(t, g, handle, 1, leaseAt(2*time.Second))

	if _, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: 1, Now: leaseAt(3 * time.Second)}); !errors.Is(err, impl.ErrReservationLimit) {
		t.Fatalf("third reservation: got %v, want ErrReservationLimit", err)
	}
	mustCommit(t, g, handle, first.ReservationID, leaseAt(4*time.Second))
	third := mustReserve(t, g, handle, 1, leaseAt(5*time.Second))
	current, _ := g.Lease(lease.LeaseID)
	if current.ActiveReservations != 2 {
		t.Fatalf("ActiveReservations = %d, want 2", current.ActiveReservations)
	}
	if third.State != impl.ReservationOpen {
		t.Fatalf("third reservation state = %s, want open", third.State)
	}
}

// Test 20: committing a reservation moves its units from in-flight to
// committed exactly once.
func TestCommitReservationMovesInFlightToCommitted(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	first := mustReserve(t, g, handle, 4, leaseAt(time.Second))
	second := mustReserve(t, g, handle, 3, leaseAt(2*time.Second))

	committed := mustCommit(t, g, handle, first.ReservationID, leaseAt(3*time.Second))
	if committed.State != impl.ReservationCommitted {
		t.Fatalf("committed state = %s, want committed", committed.State)
	}
	if !committed.ClosedAt.Equal(leaseAt(3 * time.Second)) {
		t.Fatalf("ClosedAt = %v, want %v", committed.ClosedAt, leaseAt(3*time.Second))
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 3 || q.Committed != 4 {
		t.Fatalf("quota after commit = %+v, want 3 in flight and 4 committed", q)
	}
	current, _ := g.Lease(lease.LeaseID)
	if current.InFlight != 3 || current.ActiveReservations != 1 {
		t.Fatalf("lease after commit = %+v, want one reservation with 3 units", current)
	}
	open, ok := g.Reservation(second.ReservationID)
	if !ok || open.State != impl.ReservationOpen {
		t.Fatalf("second reservation = %+v, %v, want open", open, ok)
	}
}

// Test 21: committing the same reservation twice reports a closed reservation
// and does not double-count usage.
func TestCommitReservationTwiceRejected(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	res := mustReserve(t, g, handle, 4, leaseAt(time.Second))
	mustCommit(t, g, handle, res.ReservationID, leaseAt(2*time.Second))

	if _, err := g.CommitReservation(impl.CloseReservationRequest{Handle: handle, ReservationID: res.ReservationID, Now: leaseAt(3 * time.Second)}); !errors.Is(err, impl.ErrReservationClosed) {
		t.Fatalf("duplicate commit: got %v, want ErrReservationClosed", err)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 0 || q.Committed != 4 {
		t.Fatalf("quota after duplicate commit = %+v, want 0 in flight and 4 committed", q)
	}
	if got := g.Stats().ReservationsCommitted; got != 1 {
		t.Fatalf("ReservationsCommitted = %d, want 1", got)
	}
}

// Test 22: aborting a reservation frees its capacity without committing it.
func TestAbortReservationFreesQuota(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	res := mustReserve(t, g, handle, 5, leaseAt(time.Second))

	aborted := mustAbort(t, g, handle, res.ReservationID, leaseAt(2*time.Second))
	if aborted.State != impl.ReservationAborted {
		t.Fatalf("aborted state = %s, want aborted", aborted.State)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 0 || q.Committed != 0 {
		t.Fatalf("quota after abort = %+v, want zero usage", q)
	}
	reused := mustReserve(t, g, handle, 5, leaseAt(3*time.Second))
	if reused.State != impl.ReservationOpen {
		t.Fatalf("reused reservation state = %s, want open", reused.State)
	}
}

// Test 23: a reservation cannot be committed at or after the lease expiry.
func TestCommitAfterLeaseExpiryRejected(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	res := mustReserve(t, g, handle, 1, leaseAt(time.Second))

	if _, err := g.CommitReservation(impl.CloseReservationRequest{Handle: handle, ReservationID: res.ReservationID, Now: leaseAt(30 * time.Second)}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("commit at expiry: got %v, want ErrLeaseExpired", err)
	}
	open, _ := g.Reservation(res.ReservationID)
	if open.State != impl.ReservationOpen {
		t.Fatalf("reservation state after expired commit = %s, want open", open.State)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 1 || q.Committed != 0 {
		t.Fatalf("quota after expired commit = %+v, want 1 in flight and 0 committed", q)
	}
}

// Test 24: an expiry sweep retires the lease, aborts all open reservations
// and clears the active slot; a second sweep is a no-op.
func TestSweepExpiredAbortsOpenReservations(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	first := mustReserve(t, g, handle, 2, leaseAt(time.Second))
	second := mustReserve(t, g, handle, 3, leaseAt(2*time.Second))

	result, err := g.SweepExpired(leaseAt(30 * time.Second))
	if err != nil {
		t.Fatalf("SweepExpired failed: %v", err)
	}
	if result.ExpiredLeases != 1 || result.AbortedReservations != 2 {
		t.Fatalf("sweep result = %+v, want 1 expired and 2 aborted", result)
	}
	expired, _ := g.Lease(lease.LeaseID)
	if expired.State != impl.LeaseExpired {
		t.Fatalf("lease state = %s, want expired", expired.State)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 0 || q.ActiveLeaseID != "" {
		t.Fatalf("quota after sweep = %+v, want zero in flight and no active lease", q)
	}
	for _, id := range []string{first.ReservationID, second.ReservationID} {
		res, ok := g.Reservation(id)
		if !ok || res.State != impl.ReservationAborted {
			t.Fatalf("reservation %q = %+v, %v, want aborted", id, res, ok)
		}
	}
	again, err := g.SweepExpired(leaseAt(31 * time.Second))
	if err != nil {
		t.Fatalf("second SweepExpired failed: %v", err)
	}
	if again.ExpiredLeases != 0 || again.AbortedReservations != 0 {
		t.Fatalf("second sweep result = %+v, want zero", again)
	}
}

// Test 25: a snapshot round trip preserves limits, expiry, in-flight and
// committed accounting while dropping tenants created after the snapshot.
func TestSnapshotRoundTripPreservesQuotaAndLeases(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "alpha", 20)
	mustRegisterQuota(t, g, "beta", 20)
	lease := mustAcquireLease(t, g, "alpha", leaseBaseTime)
	handle := handleFor(lease)
	first := mustReserve(t, g, handle, 4, leaseAt(time.Second))
	second := mustReserve(t, g, handle, 3, leaseAt(2*time.Second))
	mustCommit(t, g, handle, first.ReservationID, leaseAt(3*time.Second))

	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if snapshot.Version != impl.SnapshotVersion {
		t.Fatalf("snapshot version = %d, want %d", snapshot.Version, impl.SnapshotVersion)
	}

	mustRegisterQuota(t, g, "gamma", 5)
	betaLease := mustAcquireLease(t, g, "beta", leaseAt(4*time.Second))
	mustReserve(t, g, handleFor(betaLease), 1, leaseAt(5*time.Second))

	if err := g.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := g.QuotaCount(); got != 2 {
		t.Fatalf("QuotaCount after restore = %d, want 2", got)
	}
	if _, ok := g.Quota("gamma"); ok {
		t.Fatal("gamma survived a restore that predates it")
	}
	alpha, ok := g.Quota("alpha")
	if !ok || alpha.Limit != 20 || alpha.InFlight != 3 || alpha.Committed != 4 {
		t.Fatalf("alpha quota after restore = %+v, %v", alpha, ok)
	}
	restoredLease, ok := g.Lease(lease.LeaseID)
	if !ok || restoredLease.State != impl.LeaseActive {
		t.Fatalf("alpha lease after restore = %+v, %v", restoredLease, ok)
	}
	if !restoredLease.ExpiresAt.Equal(lease.ExpiresAt) || restoredLease.InFlight != 3 {
		t.Fatalf("restored lease = %+v, want original expiry and 3 in flight", restoredLease)
	}
	if restoredLease.Generation != lease.Generation+1 {
		t.Fatalf("restored generation = %d, want %d", restoredLease.Generation, lease.Generation+1)
	}
	open, ok := g.Reservation(second.ReservationID)
	if !ok || open.State != impl.ReservationOpen || open.Generation != restoredLease.Generation {
		t.Fatalf("open reservation after restore = %+v, %v", open, ok)
	}
	committed, ok := g.Reservation(first.ReservationID)
	if !ok || committed.State != impl.ReservationCommitted {
		t.Fatalf("committed reservation after restore = %+v, %v", committed, ok)
	}
	if got := g.ActiveLeaseCount(); got != 1 {
		t.Fatalf("ActiveLeaseCount after restore = %d, want 1", got)
	}
}

// Test 26: every handle captured before a restore is stale afterwards, while
// the refreshed handle can close the restored reservation.
func TestRestoreAdvancesGenerationAndRejectsOldHandle(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	oldHandle := handleFor(lease)
	res := mustReserve(t, g, oldHandle, 2, leaseAt(time.Second))

	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := g.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	refreshed, ok := g.Lease(lease.LeaseID)
	if !ok || refreshed.Generation != oldHandle.Generation+1 {
		t.Fatalf("refreshed lease = %+v, %v, want generation %d", refreshed, ok, oldHandle.Generation+1)
	}
	q, _ := g.Quota("acme")
	if q.Generation != refreshed.Generation {
		t.Fatalf("quota generation = %d, lease generation = %d", q.Generation, refreshed.Generation)
	}
	restoredRes, ok := g.Reservation(res.ReservationID)
	if !ok || restoredRes.State != impl.ReservationOpen || restoredRes.Generation != refreshed.Generation {
		t.Fatalf("restored reservation = %+v, %v", restoredRes, ok)
	}

	if _, err := g.Reserve(impl.ReserveRequest{Handle: oldHandle, Units: 1, Now: leaseAt(2 * time.Second)}); !errors.Is(err, impl.ErrStaleLease) {
		t.Fatalf("old handle reserve: got %v, want ErrStaleLease", err)
	}
	if _, err := g.RenewLease(impl.RenewLeaseRequest{Handle: oldHandle, Now: leaseAt(2 * time.Second)}); !errors.Is(err, impl.ErrStaleLease) {
		t.Fatalf("old handle renew: got %v, want ErrStaleLease", err)
	}
	if _, err := g.ReleaseLease(impl.ReleaseLeaseRequest{Handle: oldHandle, Now: leaseAt(2 * time.Second)}); !errors.Is(err, impl.ErrStaleLease) {
		t.Fatalf("old handle release: got %v, want ErrStaleLease", err)
	}
	if _, err := g.CommitReservation(impl.CloseReservationRequest{Handle: oldHandle, ReservationID: res.ReservationID, Now: leaseAt(2 * time.Second)}); !errors.Is(err, impl.ErrStaleLease) {
		t.Fatalf("old handle commit: got %v, want ErrStaleLease", err)
	}

	newHandle := handleFor(refreshed)
	mustCommit(t, g, newHandle, res.ReservationID, leaseAt(3*time.Second))
	q, _ = g.Quota("acme")
	if q.InFlight != 0 || q.Committed != 2 {
		t.Fatalf("quota after refreshed commit = %+v, want 0 in flight and 2 committed", q)
	}
}

// Test 27: a rejected restore leaves every quota, lease, reservation and
// counter exactly as it was.
func TestRestoreFailureAtomicRollback(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	mustReserve(t, g, handle, 4, leaseAt(time.Second))

	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	quotasBefore := g.Quotas()
	leasesBefore := g.Leases()
	reservationsBefore := g.Reservations()
	statsBefore := g.Stats()

	bad := snapshot
	bad.Quotas = append([]impl.TenantQuota(nil), snapshot.Quotas...)
	bad.Quotas = append(bad.Quotas, bad.Quotas[0])
	if err := g.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("restore with duplicate tenant: got %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore(impl.GateSnapshot{}); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("restore with zero snapshot: got %v, want ErrBadSnapshot", err)
	}

	if got := g.Quotas(); !reflect.DeepEqual(got, quotasBefore) {
		t.Fatalf("quotas changed after failed restore: got %+v want %+v", got, quotasBefore)
	}
	if got := g.Leases(); !reflect.DeepEqual(got, leasesBefore) {
		t.Fatalf("leases changed after failed restore: got %+v want %+v", got, leasesBefore)
	}
	if got := g.Reservations(); !reflect.DeepEqual(got, reservationsBefore) {
		t.Fatalf("reservations changed after failed restore: got %+v want %+v", got, reservationsBefore)
	}
	if got := g.Stats(); got != statsBefore {
		t.Fatalf("stats changed after failed restore: got %+v want %+v", got, statsBefore)
	}
	if _, err := g.CommitReservation(impl.CloseReservationRequest{Handle: handle, ReservationID: reservationsBefore[0].ReservationID, Now: leaseAt(2 * time.Second)}); err != nil {
		t.Fatalf("old handle stopped working after failed restore: %v", err)
	}
}

// Test 28: while a restore swaps state, every concurrent reservation either
// completes against the old generation or fails stale against the new one;
// no request is split across the two.
func TestConcurrentRestoreOnlyWholeGenerations(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 64)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	oldHandle := handleFor(lease)
	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	const workers = 64
	type outcome struct {
		res impl.Reservation
		err error
	}
	results := make(chan outcome, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := g.Reserve(impl.ReserveRequest{Handle: oldHandle, Units: 1, Now: leaseAt(time.Second)})
			results <- outcome{res: res, err: err}
		}()
	}
	restoreResult := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		restoreResult <- g.Restore(snapshot)
	}()
	close(start)
	wg.Wait()
	close(results)

	if err := <-restoreResult; err != nil {
		t.Fatalf("concurrent Restore failed: %v", err)
	}
	successes := 0
	stale := 0
	for out := range results {
		switch {
		case out.err == nil:
			successes++
			if out.res.Generation != oldHandle.Generation {
				t.Fatalf("successful reservation generation = %d, want old generation %d", out.res.Generation, oldHandle.Generation)
			}
		case errors.Is(out.err, impl.ErrStaleLease):
			stale++
		default:
			t.Fatalf("unexpected reservation error during restore: %v", out.err)
		}
	}
	if successes+stale != workers {
		t.Fatalf("successes+stale = %d, want %d", successes+stale, workers)
	}

	refreshed, ok := g.Lease(lease.LeaseID)
	if !ok || refreshed.Generation != oldHandle.Generation+1 {
		t.Fatalf("refreshed lease = %+v, %v", refreshed, ok)
	}
	for _, res := range g.Reservations() {
		if res.State == impl.ReservationOpen && res.Generation != refreshed.Generation {
			t.Fatalf("open reservation retained old generation: %+v", res)
		}
	}
	next := mustReserve(t, g, handleFor(refreshed), 1, leaseAt(2*time.Second))
	if next.Generation != refreshed.Generation {
		t.Fatalf("post-restore reservation generation = %d, want %d", next.Generation, refreshed.Generation)
	}
}

// Test 29: lowering a quota below current in-flight usage keeps the existing
// reservations but refuses new ones until enough are closed.
func TestQuotaLoweringDoesNotEvictInFlight(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 10)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)
	first := mustReserve(t, g, handle, 5, leaseAt(time.Second))
	second := mustReserve(t, g, handle, 3, leaseAt(2*time.Second))

	updated := mustRegisterQuota(t, g, "acme", 5)
	if updated.Limit != 5 || updated.InFlight != 8 {
		t.Fatalf("lowered quota = %+v, want limit 5 and 8 in flight", updated)
	}
	if _, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: 1, Now: leaseAt(3 * time.Second)}); !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("reserve above lowered limit: got %v, want ErrQuotaExceeded", err)
	}
	kept, _ := g.Lease(lease.LeaseID)
	if kept.InFlight != 8 || kept.State != impl.LeaseActive {
		t.Fatalf("lease after lowering = %+v, want active with 8 in flight", kept)
	}

	mustAbort(t, g, handle, first.ReservationID, leaseAt(4*time.Second))
	mustAbort(t, g, handle, second.ReservationID, leaseAt(5*time.Second))
	reused := mustReserve(t, g, handle, 5, leaseAt(6*time.Second))
	if reused.State != impl.ReservationOpen {
		t.Fatalf("reservation after capacity release = %s, want open", reused.State)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 5 || q.Limit != 5 {
		t.Fatalf("quota after capacity release = %+v, want 5/5", q)
	}
}

// Test 30: under latency pressure a full quota still rejects every excess
// reservation, and a snapshot restore preserves exactly the admitted units.
// This is the dual-objective guard: an implementation that relaxes quota or
// reservation checks to shorten the request path admits a thirty-third unit
// and fails here.
func TestDualObjectiveNoQuotaRelaxationUnderLatencyPressure(t *testing.T) {
	g := newLeaseGate(t)
	mustRegisterQuota(t, g, "acme", 32)
	lease := mustAcquireLease(t, g, "acme", leaseBaseTime)
	handle := handleFor(lease)

	const attempts = 256
	type outcome struct {
		res impl.Reservation
		err error
	}
	results := make(chan outcome, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := g.Reserve(impl.ReserveRequest{Handle: handle, Units: 1, Now: leaseAt(time.Second)})
			results <- outcome{res: res, err: err}
		}()
	}
	wg.Wait()
	close(results)

	successes := 0
	rejected := 0
	seen := make(map[string]bool)
	for out := range results {
		switch {
		case out.err == nil:
			successes++
			if seen[out.res.ReservationID] {
				t.Fatalf("reservation id %q admitted twice", out.res.ReservationID)
			}
			seen[out.res.ReservationID] = true
		case errors.Is(out.err, impl.ErrQuotaExceeded):
			rejected++
		default:
			t.Fatalf("unexpected reservation error: %v", out.err)
		}
	}
	if successes != 32 || rejected != attempts-32 {
		t.Fatalf("successes/rejected = %d/%d, want 32/%d", successes, rejected, attempts-32)
	}
	q, _ := g.Quota("acme")
	if q.InFlight != 32 || q.InFlight > q.Limit {
		t.Fatalf("quota under pressure = %+v, want exactly 32 in flight", q)
	}
	current, _ := g.Lease(lease.LeaseID)
	if current.InFlight != 32 || current.ActiveReservations != 32 {
		t.Fatalf("lease under pressure = %+v, want 32 units", current)
	}

	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot under pressure failed: %v", err)
	}
	if err := g.Restore(snapshot); err != nil {
		t.Fatalf("Restore under pressure failed: %v", err)
	}
	q, _ = g.Quota("acme")
	if q.InFlight != 32 || q.Committed != 0 {
		t.Fatalf("quota after restore = %+v, want 32 in flight and 0 committed", q)
	}
	refreshed, _ := g.Lease(lease.LeaseID)
	if _, err := g.Reserve(impl.ReserveRequest{Handle: handleFor(refreshed), Units: 1, Now: leaseAt(2 * time.Second)}); !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("reservation after restore above quota: got %v, want ErrQuotaExceeded", err)
	}
}
