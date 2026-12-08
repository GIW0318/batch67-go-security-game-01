package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-06"
)

func newPepperRing(overlap int64, maxPending, maxVerifiers int) *impl.PepperGenerationRing {
	return impl.NewPepperGenerationRing(impl.RingConfig{
		OverlapTicks:     overlap,
		MaxPendingRehash: maxPending,
		MaxVerifiers:     maxVerifiers,
	})
}

func mustPepper(t *testing.T, r *impl.PepperGenerationRing, id, secret string) {
	t.Helper()
	if err := r.RegisterPepper(impl.PepperSpec{ID: id, Secret: secret}); err != nil {
		t.Fatalf("RegisterPepper(%q) failed: %v", id, err)
	}
}

func mustVerifier(t *testing.T, r *impl.PepperGenerationRing, account, password string) {
	t.Helper()
	if err := r.RegisterVerifier(account, password); err != nil {
		t.Fatalf("RegisterVerifier(%q) failed: %v", account, err)
	}
}

func mustTick(t *testing.T, r *impl.PepperGenerationRing, tick int64) {
	t.Helper()
	if err := r.SetTick(tick); err != nil {
		t.Fatalf("SetTick(%d) failed: %v", tick, err)
	}
}

func TestSetTickMovesForwardOnly(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	if err := r.SetTick(10); err != nil {
		t.Fatalf("SetTick(10) failed: %v", err)
	}
	if r.Tick() != 10 {
		t.Fatalf("Tick() = %d, want 10", r.Tick())
	}
	if err := r.SetTick(9); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("backward SetTick error = %v, want ErrInvalidRequest", err)
	}
	if r.Tick() != 10 {
		t.Fatalf("Tick() after backward move = %d, want 10", r.Tick())
	}
	if err := r.SetTick(10); err != nil {
		t.Fatalf("SetTick to the same instant failed: %v", err)
	}
}

func TestRegisterPepperValidatesSpecAndOrder(t *testing.T) {
	bad := newPepperRing(-1, 0, 0)
	if err := bad.RegisterPepper(impl.PepperSpec{ID: "p1", Secret: "s1"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative overlap error = %v, want ErrInvalidRequest", err)
	}
	r := newPepperRing(50, 0, 0)
	if err := r.RegisterPepper(impl.PepperSpec{ID: "", Secret: "s1"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank pepper id error = %v, want ErrInvalidRequest", err)
	}
	if err := r.RegisterPepper(impl.PepperSpec{ID: "p1", Secret: ""}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank pepper secret error = %v, want ErrInvalidRequest", err)
	}
	mustPepper(t, r, "p1", "s1")
	if err := r.RegisterPepper(impl.PepperSpec{ID: "p1", Secret: "s2"}); !errors.Is(err, impl.ErrGenerationOrder) {
		t.Fatalf("reused pepper id error = %v, want ErrGenerationOrder", err)
	}
	pepper, err := r.Pepper("p1")
	if err != nil {
		t.Fatalf("Pepper(p1) failed: %v", err)
	}
	if pepper.State != impl.PepperActive || pepper.EffectiveAt != 0 || pepper.RetireAt != 0 {
		t.Fatalf("pepper = %+v, want an active generation effective at 0", pepper)
	}
	if stats := r.Stats(); stats.Generations != 1 {
		t.Fatalf("generations = %d, want 1", stats.Generations)
	}
}

func TestSecondPepperOpensOverlapWindow(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	mustTick(t, r, 100)
	mustPepper(t, r, "p2", "s2")
	first, err := r.Pepper("p1")
	if err != nil {
		t.Fatalf("Pepper(p1) failed: %v", err)
	}
	if first.State != impl.PepperOverlap || first.RetireAt != 150 {
		t.Fatalf("first pepper = %+v, want overlap ending at 150", first)
	}
	second, err := r.Pepper("p2")
	if err != nil {
		t.Fatalf("Pepper(p2) failed: %v", err)
	}
	if second.State != impl.PepperActive || second.EffectiveAt != 100 {
		t.Fatalf("second pepper = %+v, want active at 100", second)
	}
	mustTick(t, r, 120)
	mustPepper(t, r, "p3", "s3")
	first, err = r.Pepper("p1")
	if err != nil {
		t.Fatalf("Pepper(p1) after second rotation failed: %v", err)
	}
	if first.State != impl.PepperRetired || first.RetireAt != 120 {
		t.Fatalf("first pepper after rotation = %+v, want retired at 120", first)
	}
	second, err = r.Pepper("p2")
	if err != nil {
		t.Fatalf("Pepper(p2) after second rotation failed: %v", err)
	}
	if second.State != impl.PepperOverlap || second.RetireAt != 170 {
		t.Fatalf("second pepper after rotation = %+v, want overlap ending at 170", second)
	}
}

func TestRegisterVerifierValidatesInputAndBudget(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	if err := r.RegisterVerifier("", "pw"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank account error = %v, want ErrInvalidRequest", err)
	}
	if err := r.RegisterVerifier("alice", ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank password error = %v, want ErrInvalidRequest", err)
	}
	if err := r.RegisterVerifier("alice", "pw"); !errors.Is(err, impl.ErrPepperMissing) {
		t.Fatalf("missing active pepper error = %v, want ErrPepperMissing", err)
	}
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	if err := r.RegisterVerifier("alice", "pw2"); !errors.Is(err, impl.ErrAccountExists) {
		t.Fatalf("duplicate account error = %v, want ErrAccountExists", err)
	}
	capped := newPepperRing(50, 0, 1)
	mustPepper(t, capped, "p1", "s1")
	mustVerifier(t, capped, "alice", "pw")
	if err := capped.RegisterVerifier("bob", "pw"); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("verifier budget error = %v, want ErrBudgetExceeded", err)
	}
}

func TestAuthenticateChecksDigestAndCreatesSession(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	if _, err := r.Authenticate("", "pw"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank account error = %v, want ErrInvalidRequest", err)
	}
	if _, err := r.Authenticate("alice", "pw"); !errors.Is(err, impl.ErrVerifierMissing) {
		t.Fatalf("unknown account error = %v, want ErrVerifierMissing", err)
	}
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	if _, err := r.Authenticate("alice", "wrong"); !errors.Is(err, impl.ErrPasswordMismatch) {
		t.Fatalf("wrong password error = %v, want ErrPasswordMismatch", err)
	}
	if r.SessionCount() != 0 {
		t.Fatalf("sessions after rejected login = %d, want 0", r.SessionCount())
	}
	result, err := r.Authenticate("alice", "pw")
	if err != nil {
		t.Fatalf("Authenticate failed: %v", err)
	}
	if result.AccountID != "alice" || result.PepperID != "p1" || result.Rotated || result.SessionID == "" {
		t.Fatalf("login result = %+v, want an unrotated session on p1", result)
	}
	if r.SessionCount() != 1 {
		t.Fatalf("sessions = %d, want 1", r.SessionCount())
	}
	verifier, err := r.Verifier("alice")
	if err != nil {
		t.Fatalf("Verifier failed: %v", err)
	}
	if verifier.PepperID != "p1" || verifier.Digest == "" || verifier.Salt == "" || verifier.Algorithm == "" {
		t.Fatalf("verifier = %+v, want a sealed verifier bound to p1", verifier)
	}
}

func TestOverlapLoginRotatesToActivePepper(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	mustVerifier(t, r, "bob", "pw")
	mustTick(t, r, 100)
	mustPepper(t, r, "p2", "s2")
	result, err := r.Authenticate("alice", "pw")
	if err != nil {
		t.Fatalf("overlap Authenticate failed: %v", err)
	}
	if !result.Rotated || result.PepperID != "p2" {
		t.Fatalf("overlap login = %+v, want a rotation to p2", result)
	}
	verifier, err := r.Verifier("alice")
	if err != nil {
		t.Fatalf("Verifier failed: %v", err)
	}
	if verifier.PepperID != "p2" {
		t.Fatalf("rotated verifier pepper = %q, want p2", verifier.PepperID)
	}
	if _, err := r.Authenticate("bob", "wrong"); !errors.Is(err, impl.ErrPasswordMismatch) {
		t.Fatalf("wrong password during overlap error = %v, want ErrPasswordMismatch", err)
	}
	if bob, err := r.Verifier("bob"); err != nil || bob.PepperID != "p1" {
		t.Fatalf("bob verifier = %+v/%v, want still on p1", bob, err)
	}
	second, err := r.Authenticate("alice", "pw")
	if err != nil {
		t.Fatalf("second Authenticate failed: %v", err)
	}
	if second.Rotated || second.PepperID != "p2" {
		t.Fatalf("second login = %+v, want no second rotation", second)
	}
	stats := r.Stats()
	if stats.Rehashed != 1 || stats.Sessions != 2 || stats.PendingRehash != 1 {
		t.Fatalf("stats = %+v, want one rehash, two sessions and one pending verifier", stats)
	}
}

func TestOverlapEndRetiresOldGeneration(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	mustVerifier(t, r, "bob", "pw")
	mustTick(t, r, 100)
	mustPepper(t, r, "p2", "s2")
	mustTick(t, r, 149)
	if _, err := r.Authenticate("alice", "pw"); err != nil {
		t.Fatalf("login at overlap end minus one failed: %v", err)
	}
	mustTick(t, r, 150)
	if _, err := r.Authenticate("bob", "pw"); !errors.Is(err, impl.ErrGenerationRetired) {
		t.Fatalf("login at retirement instant error = %v, want ErrGenerationRetired", err)
	}
	if err := r.ResetVerifier("bob", "pw"); err != nil {
		t.Fatalf("ResetVerifier failed: %v", err)
	}
	result, err := r.Authenticate("bob", "pw")
	if err != nil {
		t.Fatalf("login after reset failed: %v", err)
	}
	if result.PepperID != "p2" {
		t.Fatalf("login after reset pepper = %q, want p2", result.PepperID)
	}
}

func TestRetirePepperBlocksVerificationUntilReset(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	mustTick(t, r, 100)
	mustPepper(t, r, "p2", "s2")
	if err := r.RetirePepper("p1"); err != nil {
		t.Fatalf("RetirePepper(p1) failed: %v", err)
	}
	if _, err := r.Authenticate("alice", "pw"); !errors.Is(err, impl.ErrGenerationRetired) {
		t.Fatalf("login on retired pepper error = %v, want ErrGenerationRetired", err)
	}
	if err := r.RetirePepper("p1"); !errors.Is(err, impl.ErrGenerationRetired) {
		t.Fatalf("repeated retirement error = %v, want ErrGenerationRetired", err)
	}
	if err := r.RetirePepper("p2"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("retiring the active pepper error = %v, want ErrInvalidRequest", err)
	}
	if err := r.RetirePepper("ghost"); !errors.Is(err, impl.ErrPepperUnknown) {
		t.Fatalf("unknown retirement error = %v, want ErrPepperUnknown", err)
	}
	if err := r.ResetVerifier("alice", "pw"); err != nil {
		t.Fatalf("ResetVerifier failed: %v", err)
	}
	if _, err := r.Authenticate("alice", "pw"); err != nil {
		t.Fatalf("login after reset failed: %v", err)
	}
}

func TestSecondRotationRetiresTheFirstOverlap(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	mustTick(t, r, 100)
	mustPepper(t, r, "p2", "s2")
	mustTick(t, r, 110)
	mustVerifier(t, r, "bob", "pw")
	mustTick(t, r, 120)
	mustPepper(t, r, "p3", "s3")
	mustTick(t, r, 130)
	if _, err := r.Authenticate("alice", "pw"); !errors.Is(err, impl.ErrGenerationRetired) {
		t.Fatalf("login on twice-overlapped pepper error = %v, want ErrGenerationRetired", err)
	}
	result, err := r.Authenticate("bob", "pw")
	if err != nil {
		t.Fatalf("login on the previous generation failed: %v", err)
	}
	if !result.Rotated || result.PepperID != "p3" {
		t.Fatalf("bob login = %+v, want a rotation to p3", result)
	}
}

func TestMissingActivePepperFailsClosed(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	if err := r.RemovePepper("p1"); err != nil {
		t.Fatalf("RemovePepper(p1) failed: %v", err)
	}
	pepper, err := r.Pepper("p1")
	if err != nil {
		t.Fatalf("Pepper(p1) failed: %v", err)
	}
	if pepper.State != impl.PepperMissing {
		t.Fatalf("pepper state = %q, want missing", pepper.State)
	}
	if _, err := r.Authenticate("alice", "pw"); !errors.Is(err, impl.ErrPepperMissing) {
		t.Fatalf("login with missing active pepper error = %v, want ErrPepperMissing", err)
	}
	if err := r.RegisterVerifier("bob", "pw"); !errors.Is(err, impl.ErrPepperMissing) {
		t.Fatalf("registration with missing pepper error = %v, want ErrPepperMissing", err)
	}
	if err := r.ResetVerifier("alice", "pw"); !errors.Is(err, impl.ErrPepperMissing) {
		t.Fatalf("reset with missing pepper error = %v, want ErrPepperMissing", err)
	}
	if stats := r.Stats(); stats.Missing != 1 || stats.Sessions != 0 {
		t.Fatalf("stats = %+v, want one missing generation and no sessions", stats)
	}
}

func TestRehashQueueBudgetRejectsRotation(t *testing.T) {
	r := newPepperRing(50, 1, 0)
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	mustVerifier(t, r, "bob", "pw")
	if err := r.RegisterPepper(impl.PepperSpec{ID: "p2", Secret: "s2"}); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("rotation over the rehash budget error = %v, want ErrBudgetExceeded", err)
	}
	if _, err := r.Pepper("p2"); !errors.Is(err, impl.ErrPepperUnknown) {
		t.Fatalf("rejected pepper lookup error = %v, want ErrPepperUnknown", err)
	}
	if stats := r.Stats(); stats.Generations != 1 {
		t.Fatalf("generations after rejected rotation = %d, want 1", stats.Generations)
	}
	wide := newPepperRing(50, 2, 0)
	mustPepper(t, wide, "p1", "s1")
	mustVerifier(t, wide, "alice", "pw")
	mustVerifier(t, wide, "bob", "pw")
	mustPepper(t, wide, "p2", "s2")
	if stats := wide.Stats(); stats.PendingRehash != 2 {
		t.Fatalf("pending rehash = %d, want 2", stats.PendingRehash)
	}
}

func TestStatsCountGenerationsVerifiersAndSessions(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	mustVerifier(t, r, "bob", "pw")
	mustTick(t, r, 100)
	mustPepper(t, r, "p2", "s2")
	if _, err := r.Authenticate("alice", "pw"); err != nil {
		t.Fatalf("Authenticate failed: %v", err)
	}
	stats := r.Stats()
	if stats.Generations != 2 || stats.Verifiers != 2 || stats.PendingRehash != 1 || stats.Sessions != 1 || stats.Rehashed != 1 {
		t.Fatalf("stats = %+v, want two generations, two verifiers, one pending and one rehash", stats)
	}
	if err := r.RetirePepper("p1"); err != nil {
		t.Fatalf("RetirePepper failed: %v", err)
	}
	stats = r.Stats()
	if stats.Retired != 1 || stats.PendingRehash != 1 {
		t.Fatalf("stats after retirement = %+v, want one retired generation", stats)
	}
}

func TestSnapshotRestorePreservesRingState(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	mustTick(t, r, 100)
	mustPepper(t, r, "p2", "s2")
	if _, err := r.Authenticate("alice", "pw"); err != nil {
		t.Fatalf("overlap login failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newPepperRing(50, 0, 0)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Tick() != 100 || restored.SessionCount() != 1 {
		t.Fatalf("restored tick/sessions = %d/%d, want 100/1", restored.Tick(), restored.SessionCount())
	}
	if stats := restored.Stats(); stats.Rehashed != 1 || stats.PendingRehash != 0 {
		t.Fatalf("restored stats = %+v, want one rehash and no pending verifier", stats)
	}
	verifier, err := restored.Verifier("alice")
	if err != nil || verifier.PepperID != "p2" {
		t.Fatalf("restored verifier = %+v/%v, want sealed under p2", verifier, err)
	}
	first, err := restored.Pepper("p1")
	if err != nil || first.State != impl.PepperOverlap || first.RetireAt != 150 {
		t.Fatalf("restored first pepper = %+v/%v, want overlap ending at 150", first, err)
	}
	mustTick(t, restored, 110)
	mustPepper(t, restored, "p3", "s3")
	result, err := restored.Authenticate("alice", "pw")
	if err != nil {
		t.Fatalf("login after restore and rotation failed: %v", err)
	}
	if !result.Rotated || result.PepperID != "p3" {
		t.Fatalf("login after restore = %+v, want a rotation to p3", result)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	mustVerifier(t, r, "alice", "pw")
	if err := r.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := r.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if _, err := r.Authenticate("alice", "pw"); err != nil {
		t.Fatalf("state after malformed restore is broken: %v", err)
	}
	if r.SessionCount() != 1 {
		t.Fatalf("sessions after malformed restore = %d, want 1", r.SessionCount())
	}
}

func TestConcurrentVerifierRegistrationHasSingleWinner(t *testing.T) {
	r := newPepperRing(50, 0, 0)
	mustPepper(t, r, "p1", "s1")
	const workers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	success := 0
	unexpected := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := r.RegisterVerifier("alice", "pw")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				success++
			case errors.Is(err, impl.ErrAccountExists):
			default:
				unexpected++
			}
		}()
	}
	wg.Wait()
	if unexpected != 0 {
		t.Fatalf("unexpected concurrent errors = %d", unexpected)
	}
	if success != 1 {
		t.Fatalf("successful registrations = %d, want exactly 1", success)
	}
	if stats := r.Stats(); stats.Verifiers != 1 {
		t.Fatalf("verifiers = %d, want 1", stats.Verifiers)
	}
	if _, err := r.Authenticate("alice", "pw"); err != nil {
		t.Fatalf("login after concurrent registration failed: %v", err)
	}
}
