package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-raid-lockout-ledger"
)

func testLockoutConfig() impl.LockoutConfig {
	return impl.LockoutConfig{
		MaxActiveLockouts:    4,
		MaxBossesPerRaid:     8,
		MaxMembersPerLockout: 4,
		LockoutTTL:           1000,
	}
}

func createTestLockout(t *testing.T, l *impl.RaidLockoutLedger, id string, expiresAt int64) impl.RaidLockout {
	t.Helper()
	lockout, err := l.CreateLockout(id, "raid-a", "heroic", "owner-1", expiresAt)
	if err != nil {
		t.Fatalf("CreateLockout(%q) failed: %v", id, err)
	}
	return lockout
}

func TestCreateLockoutStartsActive(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	lockout := createTestLockout(t, l, "lock-1", 500)
	if lockout.ID != "lock-1" || lockout.Raid != "raid-a" || lockout.Difficulty != "heroic" ||
		lockout.Owner != "owner-1" || lockout.Bosses != 0 || lockout.Members != 0 ||
		lockout.ExpiresAt != 500 || lockout.State != impl.LockoutActive {
		t.Fatalf("lockout = %+v, want a fresh active lockout", lockout)
	}
	stored, ok := l.Lockout("lock-1")
	if !ok || stored.State != impl.LockoutActive || stored.ExpiresAt != 500 {
		t.Fatalf("stored lockout = %+v/%v, want the active lockout", stored, ok)
	}
	if stats := l.Stats(); stats.Lockouts != 1 || stats.Active != 1 || stats.BossKills != 0 {
		t.Fatalf("stats = %+v, want one active lockout without kills", stats)
	}
}

func TestConfigureReplacesLockoutBounds(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	cfg := impl.LockoutConfig{
		MaxActiveLockouts:    6,
		MaxBossesPerRaid:     10,
		MaxMembersPerLockout: 6,
		LockoutTTL:           2000,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		createTestLockout(t, l, fmt.Sprintf("lock-cfg-%d", i), int64(600+i))
	}
	if stats := l.Stats(); stats.Lockouts != 6 || stats.Active != 6 {
		t.Fatalf("stats = %+v, want six active lockouts under the new bounds", stats)
	}
}

func TestCreateLockoutRejectsEmptyIdentity(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	if _, err := l.CreateLockout("", "raid-a", "heroic", "owner-1", 500); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identifier error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateLockout("lock-bad", "", "heroic", "owner-1", 500); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty raid error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateLockout("lock-bad", "raid-a", "", "owner-1", 500); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty difficulty error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateLockout("lock-bad", "raid-a", "heroic", "", 500); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty owner error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateLockout("lock-bad", "raid-a", "heroic", "owner-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero expiry error = %v, want ErrInvalidArgument", err)
	}
	if stats := l.Stats(); stats.Lockouts != 0 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want no lockouts after rejected creates", stats)
	}
}

func TestBindMemberJoinsOneLockout(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	createTestLockout(t, l, "lock-1", 500)
	createTestLockout(t, l, "lock-2", 500)
	member, err := l.BindMember("lock-1", "alice")
	if err != nil {
		t.Fatalf("BindMember failed: %v", err)
	}
	if member.LockoutID != "lock-1" || member.Player != "alice" || member.State != impl.LockoutActive {
		t.Fatalf("member = %+v, want alice bound to lock-1", member)
	}
	if _, err := l.BindMember("lock-2", "alice"); !errors.Is(err, impl.ErrDuplicateMember) {
		t.Fatalf("second binding error = %v, want ErrDuplicateMember", err)
	}
	if id, ok := l.PlayerLockout("alice"); !ok || id != "lock-1" {
		t.Fatalf("PlayerLockout(alice) = %q/%v, want lock-1", id, ok)
	}
	stored, ok := l.Lockout("lock-1")
	if !ok || stored.Members != 1 {
		t.Fatalf("lockout = %+v/%v, want one member", stored, ok)
	}
	if members := l.Members("lock-1"); len(members) != 1 || members[0].Player != "alice" {
		t.Fatalf("members = %+v, want only alice", members)
	}
	if stats := l.Stats(); stats.Bindings != 1 {
		t.Fatalf("stats = %+v, want one binding", stats)
	}
	smallCfg := testLockoutConfig()
	smallCfg.MaxMembersPerLockout = 1
	small := impl.NewRaidLockoutLedger(smallCfg)
	createTestLockout(t, small, "lock-small", 500)
	if _, err := small.BindMember("lock-small", "alice"); err != nil {
		t.Fatalf("first small bind failed: %v", err)
	}
	if _, err := small.BindMember("lock-small", "bob"); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("bind over member limit error = %v, want ErrMemberLimit", err)
	}
	if count := small.MemberCount("lock-small"); count != 1 {
		t.Fatalf("small member count = %d, want 1", count)
	}
}

func TestRecordBossKillAdvancesProgress(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	createTestLockout(t, l, "lock-1", 500)
	if _, err := l.RecordBossKill("lock-1", "boss-a"); err != nil {
		t.Fatalf("first kill failed: %v", err)
	}
	if _, err := l.RecordBossKill("lock-1", "boss-b"); err != nil {
		t.Fatalf("second kill failed: %v", err)
	}
	stored, ok := l.Lockout("lock-1")
	if !ok || stored.Bosses != 2 {
		t.Fatalf("lockout = %+v/%v, want two boss kills", stored, ok)
	}
	if bosses := l.Bosses("lock-1"); len(bosses) != 2 || bosses[0] != "boss-a" || bosses[1] != "boss-b" {
		t.Fatalf("bosses = %v, want boss-a then boss-b", bosses)
	}
	if kill, ok := l.BossKillAt("lock-1", "boss-a"); !ok || kill.Boss != "boss-a" || !kill.First {
		t.Fatalf("kill = %+v/%v, want the first boss-a kill", kill, ok)
	}
	if stats := l.Stats(); stats.BossKills != 2 {
		t.Fatalf("stats = %+v, want two boss kills", stats)
	}
}

func TestRecordBossKillRejectsDuplicateBoss(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	createTestLockout(t, l, "lock-1", 500)
	if _, err := l.RecordBossKill("lock-1", "boss-a"); err != nil {
		t.Fatalf("first kill failed: %v", err)
	}
	if _, err := l.RecordBossKill("lock-1", "boss-a"); !errors.Is(err, impl.ErrBossAlreadyKilled) {
		t.Fatalf("duplicate kill error = %v, want ErrBossAlreadyKilled", err)
	}
	if count := l.BossCount("lock-1"); count != 1 {
		t.Fatalf("boss count = %d, want 1 after the rejected duplicate", count)
	}
	if stats := l.Stats(); stats.BossKills != 1 {
		t.Fatalf("stats = %+v, want a single recorded kill", stats)
	}
}

func TestSealAndExpireStopFurtherChanges(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	createTestLockout(t, l, "lock-1", 500)
	if _, err := l.RecordBossKill("lock-1", "boss-a"); err != nil {
		t.Fatalf("kill failed: %v", err)
	}
	if _, err := l.SealLockout("lock-1"); err != nil {
		t.Fatalf("SealLockout failed: %v", err)
	}
	if _, err := l.RecordBossKill("lock-1", "boss-b"); !errors.Is(err, impl.ErrLockoutClosed) {
		t.Fatalf("kill after seal error = %v, want ErrLockoutClosed", err)
	}
	if _, err := l.BindMember("lock-1", "alice"); !errors.Is(err, impl.ErrLockoutClosed) {
		t.Fatalf("bind after seal error = %v, want ErrLockoutClosed", err)
	}
	stored, ok := l.Lockout("lock-1")
	if !ok || stored.State != impl.LockoutSealed || stored.Bosses != 1 {
		t.Fatalf("lockout after seal = %+v/%v, want a sealed lockout with one kill", stored, ok)
	}
	createTestLockout(t, l, "lock-2", 500)
	if _, err := l.ExpireLockout("lock-2"); err != nil {
		t.Fatalf("ExpireLockout failed: %v", err)
	}
	if _, err := l.RecordBossKill("lock-2", "boss-a"); !errors.Is(err, impl.ErrLockoutExpired) {
		t.Fatalf("kill after expiry error = %v, want ErrLockoutExpired", err)
	}
	if _, err := l.BindMember("lock-2", "bob"); !errors.Is(err, impl.ErrLockoutExpired) {
		t.Fatalf("bind after expiry error = %v, want ErrLockoutExpired", err)
	}
	if stats := l.Stats(); stats.Expired != 1 || stats.Sealed != 1 || stats.BossKills != 1 {
		t.Fatalf("stats = %+v, want one sealed, one expired and one kill", stats)
	}
}

func TestExtendLockoutMovesDeadline(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	createTestLockout(t, l, "lock-1", 500)
	extended, err := l.ExtendLockout("lock-1", 900)
	if err != nil {
		t.Fatalf("ExtendLockout failed: %v", err)
	}
	if extended.ExpiresAt != 900 || extended.State != impl.LockoutActive {
		t.Fatalf("extended lockout = %+v, want the deadline at 900", extended)
	}
	stored, ok := l.Lockout("lock-1")
	if !ok || stored.ExpiresAt != 900 || stored.State != impl.LockoutActive {
		t.Fatalf("stored lockout = %+v/%v, want the extended active lockout", stored, ok)
	}
	if _, err := l.ExtendLockout("lock-1", 400); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("backwards extension error = %v, want ErrInvalidArgument", err)
	}
}

func TestCreateRejectsDuplicateLockout(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	createTestLockout(t, l, "lock-1", 500)
	if _, err := l.CreateLockout("lock-1", "raid-b", "normal", "owner-2", 900); !errors.Is(err, impl.ErrLockoutExists) {
		t.Fatalf("duplicate lockout error = %v, want ErrLockoutExists", err)
	}
	stored, ok := l.Lockout("lock-1")
	if !ok || stored.Raid != "raid-a" || stored.Difficulty != "heroic" || stored.ExpiresAt != 500 {
		t.Fatalf("stored lockout = %+v/%v, want the original row untouched", stored, ok)
	}
	if stats := l.Stats(); stats.Lockouts != 1 {
		t.Fatalf("stats = %+v, want the original lockout only", stats)
	}
}

func TestRecordBossKillRejectsUnknownLockout(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	if _, err := l.RecordBossKill("lock-missing", "boss-a"); !errors.Is(err, impl.ErrLockoutNotFound) {
		t.Fatalf("unknown kill error = %v, want ErrLockoutNotFound", err)
	}
	if _, err := l.BindMember("lock-missing", "alice"); !errors.Is(err, impl.ErrLockoutNotFound) {
		t.Fatalf("unknown bind error = %v, want ErrLockoutNotFound", err)
	}
	if stats := l.Stats(); stats.BossKills != 0 || stats.Bindings != 0 {
		t.Fatalf("stats = %+v, want no kills and no bindings", stats)
	}
}

func TestCreateEnforcesActiveLockoutCap(t *testing.T) {
	cfg := testLockoutConfig()
	cfg.MaxActiveLockouts = 2
	l := impl.NewRaidLockoutLedger(cfg)
	createTestLockout(t, l, "lock-1", 500)
	createTestLockout(t, l, "lock-2", 500)
	if _, err := l.CreateLockout("lock-3", "raid-a", "heroic", "owner-1", 500); !errors.Is(err, impl.ErrLockoutCap) {
		t.Fatalf("create over capacity error = %v, want ErrLockoutCap", err)
	}
	if stats := l.Stats(); stats.Lockouts != 2 || stats.Active != 2 {
		t.Fatalf("stats after rejected create = %+v, want two active lockouts", stats)
	}
	if _, err := l.SealLockout("lock-1"); err != nil {
		t.Fatalf("SealLockout failed: %v", err)
	}
	createTestLockout(t, l, "lock-3", 500)
	if stats := l.Stats(); stats.Lockouts != 3 || stats.Active != 2 || stats.Sealed != 1 {
		t.Fatalf("stats after capacity was released = %+v, want three lockouts and two active", stats)
	}
}

func TestRecordBossKillEnforcesBossCap(t *testing.T) {
	cfg := testLockoutConfig()
	cfg.MaxBossesPerRaid = 2
	l := impl.NewRaidLockoutLedger(cfg)
	createTestLockout(t, l, "lock-1", 500)
	if _, err := l.RecordBossKill("lock-1", "boss-a"); err != nil {
		t.Fatalf("first kill failed: %v", err)
	}
	if _, err := l.RecordBossKill("lock-1", "boss-b"); err != nil {
		t.Fatalf("second kill failed: %v", err)
	}
	if _, err := l.RecordBossKill("lock-1", "boss-c"); !errors.Is(err, impl.ErrBossLimit) {
		t.Fatalf("kill over cap error = %v, want ErrBossLimit", err)
	}
	if count := l.BossCount("lock-1"); count != 2 {
		t.Fatalf("boss count = %d, want 2", count)
	}
	if stats := l.Stats(); stats.BossKills != 2 {
		t.Fatalf("stats = %+v, want two recorded kills", stats)
	}
}

func TestSnapshotRestoresMembersAndKills(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	createTestLockout(t, l, "lock-1", 500)
	if _, err := l.BindMember("lock-1", "alice"); err != nil {
		t.Fatalf("BindMember failed: %v", err)
	}
	if _, err := l.RecordBossKill("lock-1", "boss-a"); err != nil {
		t.Fatalf("RecordBossKill failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRaidLockoutLedger(testLockoutConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, ok := restored.Lockout("lock-1")
	if !ok || stored.State != impl.LockoutActive || stored.Bosses != 1 || stored.Members != 1 || stored.ExpiresAt != 500 {
		t.Fatalf("restored lockout = %+v/%v, want the one-kill one-member lockout", stored, ok)
	}
	if id, ok := restored.PlayerLockout("alice"); !ok || id != "lock-1" {
		t.Fatalf("PlayerLockout after restore = %q/%v, want lock-1", id, ok)
	}
	if _, err := restored.RecordBossKill("lock-1", "boss-b"); err != nil {
		t.Fatalf("RecordBossKill after restore failed: %v", err)
	}
	if _, err := restored.BindMember("lock-1", "bob"); err != nil {
		t.Fatalf("BindMember after restore failed: %v", err)
	}
	if count := restored.BossCount("lock-1"); count != 2 {
		t.Fatalf("boss count after restore = %d, want 2", count)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := impl.NewRaidLockoutLedger(testLockoutConfig())
	createTestLockout(t, l, "lock-1", 500)
	if _, err := l.BindMember("lock-1", "alice"); err != nil {
		t.Fatalf("BindMember failed: %v", err)
	}
	if _, err := l.RecordBossKill("lock-1", "boss-a"); err != nil {
		t.Fatalf("RecordBossKill failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	stored, ok := l.Lockout("lock-1")
	if !ok || stored.Bosses != 1 || stored.Members != 1 || stored.State != impl.LockoutActive {
		t.Fatalf("lockout after rejected restore = %+v/%v, want the untouched lockout", stored, ok)
	}
	if id, ok := l.PlayerLockout("alice"); !ok || id != "lock-1" {
		t.Fatalf("PlayerLockout after rejected restore = %q/%v, want lock-1", id, ok)
	}
}

func TestConcurrentDistinctLockoutsAreIsolated(t *testing.T) {
	cfg := testLockoutConfig()
	cfg.MaxActiveLockouts = 16
	l := impl.NewRaidLockoutLedger(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("lock-c%02d", i)
			if _, err := l.CreateLockout(id, "raid-a", "heroic", fmt.Sprintf("owner-%d", i), 500+int64(i)); err != nil {
				errs[i] = err
				return
			}
			if _, err := l.BindMember(id, fmt.Sprintf("player-%02d", i)); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = l.RecordBossKill(id, "boss-a")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("lockout %d failed: %v", i, err)
		}
	}
	if stats := l.Stats(); stats.Lockouts != workers || stats.Active != workers || stats.BossKills != workers {
		t.Fatalf("stats = %+v, want %d active lockouts with one kill each", stats, workers)
	}
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("lock-c%02d", i)
		if stored, ok := l.Lockout(id); !ok || stored.Bosses != 1 || stored.Members != 1 {
			t.Fatalf("lockout %s = %+v/%v, want one member and one kill", id, stored, ok)
		}
	}
}
