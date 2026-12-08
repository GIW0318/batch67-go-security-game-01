package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-03"
)

func newDnp3Auth() *impl.Dnp3SecureAuth {
	return impl.NewDnp3SecureAuth(impl.Dnp3Config{
		ChallengeTTL:         20,
		MaxPendingChallenges: 3,
		MaxFailures:          3,
		KeySeqWindow:         5,
		GrantTTL:             10,
	})
}

func authenticateDnp3(t *testing.T, ex *impl.Dnp3SecureAuth, sessionID string, functionCode uint8) impl.Dnp3Grant {
	t.Helper()
	ch, err := ex.IssueChallenge(sessionID, functionCode)
	if err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	tag, err := ex.ComputeTag(sessionID, ch.Value, functionCode)
	if err != nil {
		t.Fatalf("compute tag: %v", err)
	}
	grant, err := ex.Authenticate(sessionID, ch.Value, functionCode, tag)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	return grant
}

func TestRegisterUserRejectsDuplicateAndEmpty(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("", false, "key-1"); !errors.Is(err, impl.ErrInvalidUser) {
		t.Fatalf("empty user err = %v, want ErrInvalidUser", err)
	}
	if err := ex.RegisterUser("u1", false, ""); !errors.Is(err, impl.ErrInvalidUser) {
		t.Fatalf("empty key err = %v, want ErrInvalidUser", err)
	}
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register user: %v", err)
	}
	if err := ex.RegisterUser("u1", true, "key-2"); !errors.Is(err, impl.ErrUserExists) {
		t.Fatalf("duplicate user err = %v, want ErrUserExists", err)
	}
	if ex.Stats().Users != 1 {
		t.Fatalf("user count = %d, want 1", ex.Stats().Users)
	}
}

func TestOpenSessionRequiresEnabledUser(t *testing.T) {
	ex := newDnp3Auth()
	if _, err := ex.OpenSession("ghost"); !errors.Is(err, impl.ErrUserNotFound) {
		t.Fatalf("unknown user err = %v, want ErrUserNotFound", err)
	}
	if err := ex.RegisterUser("admin", true, "admin-key"); err != nil {
		t.Fatalf("register admin: %v", err)
	}
	if err := ex.RegisterUser("operator", false, "op-key"); err != nil {
		t.Fatalf("register operator: %v", err)
	}
	adminSession, err := ex.OpenSession("admin")
	if err != nil {
		t.Fatalf("open admin session: %v", err)
	}
	authenticateDnp3(t, ex, adminSession.ID, 1)
	if err := ex.ChangeUserState(adminSession.ID, "operator", false); err != nil {
		t.Fatalf("disable operator: %v", err)
	}
	if _, err := ex.OpenSession("operator"); !errors.Is(err, impl.ErrUserDisabled) {
		t.Fatalf("disabled user session err = %v, want ErrUserDisabled", err)
	}
}

func TestIssueChallengeRecordsExpiryAndBudget(t *testing.T) {
	ex := impl.NewDnp3SecureAuth(impl.Dnp3Config{
		ChallengeTTL:         20,
		MaxPendingChallenges: 1,
		MaxFailures:          3,
		KeySeqWindow:         5,
		GrantTTL:             10,
	})
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	ex.SetNow(5)
	ch, err := ex.IssueChallenge(session.ID, 7)
	if err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	if ch.ExpiresAt != 25 {
		t.Fatalf("challenge expiry = %d, want 25", ch.ExpiresAt)
	}
	if ch.FunctionCode != 7 || ch.Session != session.ID || ch.Used {
		t.Fatalf("challenge fields not bound: %+v", ch)
	}
	if _, err := ex.IssueChallenge(session.ID, 8); !errors.Is(err, impl.ErrChallengeBudget) {
		t.Fatalf("challenge budget err = %v, want ErrChallengeBudget", err)
	}
}

func TestAuthenticateAcceptsValidTag(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	grant := authenticateDnp3(t, ex, session.ID, 4)
	if grant.FunctionCode != 4 || grant.User != "u1" || grant.Session != session.ID || grant.Used {
		t.Fatalf("grant fields not bound: %+v", grant)
	}
	if grant.ExpiresAt != 10 {
		t.Fatalf("grant expiry = %d, want 10", grant.ExpiresAt)
	}
	if ex.State(session.ID) != "authenticated" {
		t.Fatalf("session state = %q, want authenticated", ex.State(session.ID))
	}
	if ex.Stats().AuthOK != 1 {
		t.Fatalf("auth ok count = %d, want 1", ex.Stats().AuthOK)
	}
}

func TestAuthenticateRejectsBadTagAndCountsFailure(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	ch, err := ex.IssueChallenge(session.ID, 2)
	if err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	if _, err := ex.Authenticate(session.ID, ch.Value, 2, "deadbeef"); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("bad tag err = %v, want ErrAuthFailed", err)
	}
	if ex.State(session.ID) != "open" {
		t.Fatalf("state after failed tag = %q, want open", ex.State(session.ID))
	}
	user, ok := ex.User("u1")
	if !ok || user.Failures != 1 || user.Frozen {
		t.Fatalf("failure bookkeeping = %+v/%v", user, ok)
	}
	if ex.Stats().AuthFail != 1 {
		t.Fatalf("auth failure counter = %d, want 1", ex.Stats().AuthFail)
	}
}

func TestAuthenticateRejectsExpiredChallenge(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	ch, err := ex.IssueChallenge(session.ID, 3)
	if err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	tag, err := ex.ComputeTag(session.ID, ch.Value, 3)
	if err != nil {
		t.Fatalf("compute tag: %v", err)
	}
	ex.SetNow(21)
	if _, err := ex.Authenticate(session.ID, ch.Value, 3, tag); !errors.Is(err, impl.ErrChallengeExpired) {
		t.Fatalf("expired challenge err = %v, want ErrChallengeExpired", err)
	}
}

func TestChallengeCannotBeUsedTwice(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	ch, err := ex.IssueChallenge(session.ID, 1)
	if err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	tag, err := ex.ComputeTag(session.ID, ch.Value, 1)
	if err != nil {
		t.Fatalf("compute tag: %v", err)
	}
	if _, err := ex.Authenticate(session.ID, ch.Value, 1, tag); err != nil {
		t.Fatalf("first authentication: %v", err)
	}
	if _, err := ex.Authenticate(session.ID, ch.Value, 1, tag); !errors.Is(err, impl.ErrChallengeReused) {
		t.Fatalf("reused challenge err = %v, want ErrChallengeReused", err)
	}
	if ex.Stats().Grants != 1 {
		t.Fatalf("grant count = %d, want 1", ex.Stats().Grants)
	}
}

func TestAggressiveRejectsUnissuedChallenge(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	tag, err := ex.ComputeTag(session.ID, "never-issued-challenge", 2)
	if err != nil {
		t.Fatalf("compute tag: %v", err)
	}
	if _, err := ex.AuthenticateAggressive(session.ID, "never-issued-challenge", 2, tag); !errors.Is(err, impl.ErrChallengeUnknown) {
		t.Fatalf("unissued challenge err = %v, want ErrChallengeUnknown", err)
	}
	if ex.State(session.ID) != "open" {
		t.Fatalf("state after unissued challenge = %q, want open", ex.State(session.ID))
	}
}

func TestAggressiveAcceptsOlderIssuedChallenge(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	older, err := ex.IssueChallenge(session.ID, 1)
	if err != nil {
		t.Fatalf("issue older challenge: %v", err)
	}
	if _, err := ex.IssueChallenge(session.ID, 1); err != nil {
		t.Fatalf("issue newest challenge: %v", err)
	}
	tag, err := ex.ComputeTag(session.ID, older.Value, 1)
	if err != nil {
		t.Fatalf("compute tag: %v", err)
	}
	if _, err := ex.Authenticate(session.ID, older.Value, 1, tag); !errors.Is(err, impl.ErrChallengeMismatch) {
		t.Fatalf("sequential older challenge err = %v, want ErrChallengeMismatch", err)
	}
	grant, err := ex.AuthenticateAggressive(session.ID, older.Value, 1, tag)
	if err != nil {
		t.Fatalf("aggressive older challenge: %v", err)
	}
	if grant.Session != session.ID || grant.Used {
		t.Fatalf("aggressive grant not bound: %+v", grant)
	}
}

func TestFailuresPerUserFreezeSession(t *testing.T) {
	ex := impl.NewDnp3SecureAuth(impl.Dnp3Config{
		ChallengeTTL:         20,
		MaxPendingChallenges: 6,
		MaxFailures:          3,
		KeySeqWindow:         5,
		GrantTTL:             10,
	})
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	for attempt := 0; attempt < 3; attempt++ {
		ch, err := ex.IssueChallenge(session.ID, 1)
		if err != nil {
			t.Fatalf("issue challenge %d: %v", attempt, err)
		}
		tag, err := ex.ComputeTag(session.ID, ch.Value, 1)
		if err != nil {
			t.Fatalf("compute tag %d: %v", attempt, err)
		}
		_, authErr := ex.Authenticate(session.ID, ch.Value, 1, tag+"00")
		if attempt < 2 && !errors.Is(authErr, impl.ErrAuthFailed) {
			t.Fatalf("failure %d err = %v, want ErrAuthFailed", attempt, authErr)
		}
		if attempt == 2 && !errors.Is(authErr, impl.ErrUserFrozen) {
			t.Fatalf("freeze err = %v, want ErrUserFrozen", authErr)
		}
	}
	user, _ := ex.User("u1")
	if !user.Frozen || user.Failures != 3 {
		t.Fatalf("user not frozen after threshold: %+v", user)
	}
	ch, err := ex.IssueChallenge(session.ID, 2)
	if err != nil {
		t.Fatalf("issue challenge for frozen user: %v", err)
	}
	tag, err := ex.ComputeTag(session.ID, ch.Value, 2)
	if err != nil {
		t.Fatalf("compute tag: %v", err)
	}
	if _, err := ex.Authenticate(session.ID, ch.Value, 2, tag); !errors.Is(err, impl.ErrUserFrozen) {
		t.Fatalf("frozen authentication err = %v, want ErrUserFrozen", err)
	}
	if ex.Stats().Frozen != 1 {
		t.Fatalf("frozen counter = %d, want 1", ex.Stats().Frozen)
	}
}

func TestExecuteConsumesGrantOnce(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	grant := authenticateDnp3(t, ex, session.ID, 5)
	if err := ex.Execute(session.ID, grant.ID, 5); err != nil {
		t.Fatalf("execute critical operation: %v", err)
	}
	if err := ex.Execute(session.ID, grant.ID, 5); !errors.Is(err, impl.ErrGrantUsed) {
		t.Fatalf("replayed grant err = %v, want ErrGrantUsed", err)
	}
	if err := ex.Execute(session.ID, "grant-unknown", 5); !errors.Is(err, impl.ErrGrantNotFound) {
		t.Fatalf("unknown grant err = %v, want ErrGrantNotFound", err)
	}
	if ex.Stats().Executed != 1 {
		t.Fatalf("executed counter = %d, want 1", ex.Stats().Executed)
	}
}

func TestRotateKeyInvalidatesOldGrants(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	grant := authenticateDnp3(t, ex, session.ID, 1)
	if err := ex.RotateKey(session.ID, "key-2"); err != nil {
		t.Fatalf("rotate key: %v", err)
	}
	rotated, ok := ex.Session(session.ID)
	if !ok || rotated.KeySeq != 2 || rotated.Key != "key-2" {
		t.Fatalf("rotated session = %+v/%v", rotated, ok)
	}
	if err := ex.Execute(session.ID, grant.ID, 1); !errors.Is(err, impl.ErrGrantStale) {
		t.Fatalf("grant before rotation err = %v, want ErrGrantStale", err)
	}
	fresh := authenticateDnp3(t, ex, session.ID, 1)
	if err := ex.Execute(session.ID, fresh.ID, 1); err != nil {
		t.Fatalf("execute with key after rotation: %v", err)
	}
}

func TestConcurrentAuthenticateSingleGrant(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("u1", false, "key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	session, err := ex.OpenSession("u1")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	ch, err := ex.IssueChallenge(session.ID, 2)
	if err != nil {
		t.Fatalf("issue challenge: %v", err)
	}
	tag, err := ex.ComputeTag(session.ID, ch.Value, 2)
	if err != nil {
		t.Fatalf("compute tag: %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, errs[slot] = ex.Authenticate(session.ID, ch.Value, 2, tag)
		}(i)
	}
	wg.Wait()
	success, reused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrChallengeReused):
			reused++
		}
	}
	if success != 1 || reused != 1 {
		t.Fatalf("success=%d reused=%d, want exactly one grant", success, reused)
	}
	if ex.Stats().Grants != 1 {
		t.Fatalf("grant count = %d, want 1", ex.Stats().Grants)
	}
}

func TestChangeUserStateRequiresAdmin(t *testing.T) {
	ex := newDnp3Auth()
	if err := ex.RegisterUser("admin", true, "admin-key"); err != nil {
		t.Fatalf("register admin: %v", err)
	}
	if err := ex.RegisterUser("member", false, "member-key"); err != nil {
		t.Fatalf("register member: %v", err)
	}
	adminSession, err := ex.OpenSession("admin")
	if err != nil {
		t.Fatalf("open admin session: %v", err)
	}
	if err := ex.ChangeUserState(adminSession.ID, "member", false); !errors.Is(err, impl.ErrNotAuthenticated) {
		t.Fatalf("unauthenticated admin err = %v, want ErrNotAuthenticated", err)
	}
	authenticateDnp3(t, ex, adminSession.ID, 1)
	memberSession, err := ex.OpenSession("member")
	if err != nil {
		t.Fatalf("open member session: %v", err)
	}
	authenticateDnp3(t, ex, memberSession.ID, 1)
	if err := ex.ChangeUserState(memberSession.ID, "admin", false); !errors.Is(err, impl.ErrNotAuthorized) {
		t.Fatalf("non admin change err = %v, want ErrNotAuthorized", err)
	}
	if err := ex.ChangeUserState(adminSession.ID, "member", false); err != nil {
		t.Fatalf("admin change state: %v", err)
	}
	member, ok := ex.User("member")
	if !ok || member.Enabled {
		t.Fatalf("member state = %+v/%v, want disabled", member, ok)
	}
	if member.Generation != 2 {
		t.Fatalf("member generation = %d, want 2", member.Generation)
	}
}

func TestSnapshotRestoreKeepsFreezeAndConsumedChallenge(t *testing.T) {
	ex := impl.NewDnp3SecureAuth(impl.Dnp3Config{
		ChallengeTTL:         20,
		MaxPendingChallenges: 6,
		MaxFailures:          3,
		KeySeqWindow:         5,
		GrantTTL:             10,
	})
	if err := ex.RegisterUser("alpha", false, "alpha-key"); err != nil {
		t.Fatalf("register alpha: %v", err)
	}
	if err := ex.RegisterUser("beta", false, "beta-key"); err != nil {
		t.Fatalf("register beta: %v", err)
	}
	alphaSession, err := ex.OpenSession("alpha")
	if err != nil {
		t.Fatalf("open alpha session: %v", err)
	}
	alphaChallenge, err := ex.IssueChallenge(alphaSession.ID, 1)
	if err != nil {
		t.Fatalf("issue alpha challenge: %v", err)
	}
	alphaTag, err := ex.ComputeTag(alphaSession.ID, alphaChallenge.Value, 1)
	if err != nil {
		t.Fatalf("compute alpha tag: %v", err)
	}
	if _, err := ex.Authenticate(alphaSession.ID, alphaChallenge.Value, 1, alphaTag); err != nil {
		t.Fatalf("authenticate alpha: %v", err)
	}
	betaSession, err := ex.OpenSession("beta")
	if err != nil {
		t.Fatalf("open beta session: %v", err)
	}
	for attempt := 0; attempt < 3; attempt++ {
		ch, err := ex.IssueChallenge(betaSession.ID, 2)
		if err != nil {
			t.Fatalf("issue beta challenge %d: %v", attempt, err)
		}
		tag, err := ex.ComputeTag(betaSession.ID, ch.Value, 2)
		if err != nil {
			t.Fatalf("compute beta tag %d: %v", attempt, err)
		}
		_, authErr := ex.Authenticate(betaSession.ID, ch.Value, 2, tag+"ff")
		if attempt < 2 && !errors.Is(authErr, impl.ErrAuthFailed) {
			t.Fatalf("beta failure %d err = %v, want ErrAuthFailed", attempt, authErr)
		}
		if attempt == 2 && !errors.Is(authErr, impl.ErrUserFrozen) {
			t.Fatalf("beta freeze err = %v, want ErrUserFrozen", authErr)
		}
	}
	data, err := ex.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := impl.NewDnp3SecureAuth(impl.Dnp3Config{
		ChallengeTTL:         20,
		MaxPendingChallenges: 6,
		MaxFailures:          3,
		KeySeqWindow:         5,
		GrantTTL:             10,
	})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, err := restored.Authenticate(alphaSession.ID, alphaChallenge.Value, 1, alphaTag); !errors.Is(err, impl.ErrChallengeReused) {
		t.Fatalf("consumed challenge after restore err = %v, want ErrChallengeReused", err)
	}
	fresh, err := restored.IssueChallenge(betaSession.ID, 2)
	if err != nil {
		t.Fatalf("issue challenge after restore: %v", err)
	}
	freshTag, err := restored.ComputeTag(betaSession.ID, fresh.Value, 2)
	if err != nil {
		t.Fatalf("compute tag after restore: %v", err)
	}
	if _, err := restored.Authenticate(betaSession.ID, fresh.Value, 2, freshTag); !errors.Is(err, impl.ErrUserFrozen) {
		t.Fatalf("frozen user after restore err = %v, want ErrUserFrozen", err)
	}
	user, ok := restored.User("beta")
	if !ok || !user.Frozen {
		t.Fatalf("restored freeze flag = %+v/%v", user, ok)
	}
	if err := restored.Restore([]byte(`{"version":99}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot err = %v, want ErrBadSnapshot", err)
	}
	if got := restored.State(alphaSession.ID); got != "authenticated" {
		t.Fatalf("state changed after rejected restore: %q", got)
	}
}
