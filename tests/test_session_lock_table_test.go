package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-session-lock-table-01"
)

func newTable(t *testing.T, cfg impl.Config) *impl.SessionLockTable {
	t.Helper()
	tbl := impl.NewSessionLockTable(cfg)
	if tbl == nil {
		t.Fatal("NewSessionLockTable returned nil")
	}
	return tbl
}

func mustAcquire(t *testing.T, tbl *impl.SessionLockTable, sessionID, owner string, ttl time.Duration) impl.AcquireResult {
	t.Helper()
	res, err := tbl.Acquire(sessionID, owner, ttl)
	if err != nil {
		t.Fatalf("Acquire(%q, %q): %v", sessionID, owner, err)
	}
	return res
}

type lockClock struct {
	mu  sync.Mutex
	now time.Time
}

func newLockClock(now time.Time) *lockClock {
	return &lockClock{now: now}
}

func (c *lockClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *lockClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	cases := []impl.Config{
		{MaxSessions: 0, MaxWaiters: 4, DefaultTTL: time.Minute},
		{MaxSessions: 8, MaxWaiters: -1, DefaultTTL: time.Minute},
		{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: 0},
	}
	for i, cfg := range cases {
		if err := tbl.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure(%+v) error = %v, want ErrInvalidArgument", i, cfg, err)
		}
	}
	if got := tbl.Stats().Acquires; got != 0 {
		t.Fatalf("Acquires after rejected configurations = %d, want 0", got)
	}
}

func TestNewTableStartsEmptyAndConfigures(t *testing.T) {
	tbl := impl.NewSessionLockTable(impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if tbl == nil {
		t.Fatal("NewSessionLockTable returned nil")
	}
	got := tbl.Config()
	if got.MaxSessions != 8 || got.MaxWaiters != 4 || got.DefaultTTL != time.Minute {
		t.Fatalf("Config = %+v, want MaxSessions=8 MaxWaiters=4 DefaultTTL=1m", got)
	}
	if _, ok := tbl.Query("absent"); ok {
		t.Fatal("Query(absent) reported a session in an empty table")
	}
	if n := len(tbl.Snapshot().Sessions); n != 0 {
		t.Fatalf("empty Snapshot has %d sessions, want 0", n)
	}
	if st := tbl.Stats(); st.Acquires != 0 || st.LostWakeups != 0 {
		t.Fatalf("initial Stats = %+v, want zero counters and zero lost wakeups", st)
	}
	if err := tbl.Configure(impl.Config{MaxSessions: 16, MaxWaiters: 8, DefaultTTL: 2 * time.Minute}); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := tbl.Config(); got.MaxSessions != 16 || got.MaxWaiters != 8 || got.DefaultTTL != 2*time.Minute {
		t.Fatalf("Config after Configure = %+v, want MaxSessions=16 MaxWaiters=8 DefaultTTL=2m", got)
	}
}

func TestAcquireGrantsFreeSession(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	res, err := tbl.Acquire("session-a", "alice", time.Minute)
	if err != nil {
		t.Fatalf("Acquire(session-a, alice): %v", err)
	}
	if !res.Granted || res.SessionID != "session-a" || res.Owner != "alice" {
		t.Fatalf("Acquire result = %+v, want granted session-a to alice", res)
	}
	if res.Generation != 1 || !res.ExpiresAt.Equal(base.Add(time.Minute)) {
		t.Fatalf("Acquire generation/expiry = %d/%v, want 1 and %v", res.Generation, res.ExpiresAt, base.Add(time.Minute))
	}
	if res.Waiters != 0 || res.Position != 0 {
		t.Fatalf("Acquire waiters/position = %d/%d, want 0/0", res.Waiters, res.Position)
	}
	info, ok := tbl.Query("session-a")
	if !ok || info.Owner != "alice" || info.Generation != 1 || info.Waiters != 0 {
		t.Fatalf("Query(session-a) = %+v, %v, want alice generation 1", info, ok)
	}
	if !info.ExpiresAt.Equal(base.Add(time.Minute)) {
		t.Fatalf("Query expiry = %v, want %v", info.ExpiresAt, base.Add(time.Minute))
	}
	if got := tbl.Stats().Acquires; got != 1 {
		t.Fatalf("Acquires = %d, want 1", got)
	}
}

func TestAcquireSecondOwnerQueues(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", time.Minute)
	bob, err := tbl.Acquire("session-a", "bob", 30*time.Second)
	if err != nil {
		t.Fatalf("Acquire(session-a, bob): %v", err)
	}
	if bob.Granted || bob.Owner != "alice" || bob.Position != 1 || bob.Waiters != 1 || bob.Generation != 1 {
		t.Fatalf("bob Acquire result = %+v, want queued at position 1 behind alice", bob)
	}
	names, err := tbl.Waiters("session-a")
	if err != nil {
		t.Fatalf("Waiters(session-a): %v", err)
	}
	if len(names) != 1 || names[0] != "bob" {
		t.Fatalf("Waiters(session-a) = %v, want [bob]", names)
	}
	if got := tbl.Stats().Waits; got != 1 {
		t.Fatalf("Waits = %d, want 1", got)
	}
}

func TestAcquireQueuesContenderAndReportsPosition(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 2, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", time.Minute)
	bob, err := tbl.Acquire("session-a", "bob", 30*time.Second)
	if err != nil {
		t.Fatalf("Acquire(session-a, bob): %v", err)
	}
	if bob.Granted || bob.Owner != "alice" || bob.Position != 1 || bob.Waiters != 1 || bob.Generation != 1 {
		t.Fatalf("bob Acquire result = %+v, want queued at position 1 behind alice", bob)
	}
	carol, err := tbl.Acquire("session-a", "carol", 30*time.Second)
	if err != nil {
		t.Fatalf("Acquire(session-a, carol): %v", err)
	}
	if carol.Granted || carol.Position != 2 || carol.Waiters != 2 {
		t.Fatalf("carol Acquire result = %+v, want queued at position 2", carol)
	}
	bobAgain, err := tbl.Acquire("session-a", "bob", 30*time.Second)
	if err != nil {
		t.Fatalf("duplicate waiter Acquire: %v", err)
	}
	if bobAgain.Granted || bobAgain.Position != 1 || bobAgain.Waiters != 2 {
		t.Fatalf("duplicate waiter result = %+v, want unchanged position 1", bobAgain)
	}
	names, err := tbl.Waiters("session-a")
	if err != nil {
		t.Fatalf("Waiters(session-a): %v", err)
	}
	if len(names) != 2 || names[0] != "bob" || names[1] != "carol" {
		t.Fatalf("Waiters(session-a) = %v, want [bob carol]", names)
	}
	if _, err := tbl.Acquire("session-a", "dave", time.Second); !errors.Is(err, impl.ErrWaitQueueFull) {
		t.Fatalf("Acquire with full queue error = %v, want ErrWaitQueueFull", err)
	}
	if got := tbl.Stats().Waits; got != 2 {
		t.Fatalf("Waits = %d, want 2", got)
	}
}

func TestReleaseWithoutWaitersPromotesNobody(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", time.Minute)
	rel, err := tbl.Release("session-a", "alice")
	if err != nil {
		t.Fatalf("Release(session-a, alice): %v", err)
	}
	if !rel.Released || rel.Promoted != "" || rel.Waiters != 0 || rel.Generation != 1 {
		t.Fatalf("Release result = %+v, want unreferenced session released at generation 1", rel)
	}
	if got := tbl.Stats().Promotions; got != 0 {
		t.Fatalf("Promotions = %d, want 0", got)
	}
}

func TestReleaseRemovesSession(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", time.Minute)
	rel, err := tbl.Release("session-a", "alice")
	if err != nil {
		t.Fatalf("Release(session-a, alice): %v", err)
	}
	if !rel.Released {
		t.Fatalf("Release = %+v, want Released true", rel)
	}
	if _, ok := tbl.Query("session-a"); ok {
		t.Fatal("Query(session-a) found a released session")
	}
}

func TestReleaseRejectsWrongOwner(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", time.Minute)
	if _, err := tbl.Release("session-a", "bob"); !errors.Is(err, impl.ErrHolderMismatch) {
		t.Fatalf("Release by non-owner error = %v, want ErrHolderMismatch", err)
	}
	if _, err := tbl.Release("missing", "alice"); !errors.Is(err, impl.ErrSessionAbsent) {
		t.Fatalf("Release(missing session) error = %v, want ErrSessionAbsent", err)
	}
	info, ok := tbl.Query("session-a")
	if !ok || info.Owner != "alice" || info.Generation != 1 {
		t.Fatalf("rejected release mutated session: %+v, %v", info, ok)
	}
	if got := tbl.Stats().Releases; got != 0 {
		t.Fatalf("Releases = %d, want 0", got)
	}
}

func TestTransferMovesOwnership(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", time.Minute)
	info, err := tbl.Transfer("session-a", "alice", "bob")
	if err != nil {
		t.Fatalf("Transfer(session-a, alice, bob): %v", err)
	}
	if info.Owner != "bob" || info.Generation != 2 || info.Waiters != 0 {
		t.Fatalf("Transfer result = %+v, want bob generation 2", info)
	}
	looked, ok := tbl.Query("session-a")
	if !ok || looked.Owner != "bob" || looked.Generation != 2 {
		t.Fatalf("Query after transfer = %+v, %v, want bob generation 2", looked, ok)
	}
	if got := tbl.Stats().Transfers; got != 1 {
		t.Fatalf("Transfers = %d, want 1", got)
	}
}

func TestTransferRejectsBusyTargetAndRemovesWaiter(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", time.Minute)
	mustAcquire(t, tbl, "session-b", "bob", time.Minute)
	if _, err := tbl.Transfer("session-a", "alice", "bob"); !errors.Is(err, impl.ErrOwnerOccupied) {
		t.Fatalf("Transfer to busy owner error = %v, want ErrOwnerOccupied", err)
	}
	mustAcquire(t, tbl, "session-a", "carol", time.Minute)
	info, err := tbl.Transfer("session-a", "alice", "carol")
	if err != nil {
		t.Fatalf("Transfer(session-a, alice, carol): %v", err)
	}
	if info.Owner != "carol" || info.Generation != 2 || info.Waiters != 0 {
		t.Fatalf("Transfer to waiter = %+v, want carol generation 2 and empty queue", info)
	}
	names, err := tbl.Waiters("session-a")
	if err != nil {
		t.Fatalf("Waiters after transfer: %v", err)
	}
	if len(names) != 0 {
		t.Fatalf("Waiters after transfer = %v, want empty", names)
	}
	if _, err := tbl.Transfer("session-a", "alice", "dave"); !errors.Is(err, impl.ErrHolderMismatch) {
		t.Fatalf("Transfer by stale owner error = %v, want ErrHolderMismatch", err)
	}
	if _, err := tbl.Transfer("session-a", "carol", "carol"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Transfer to self error = %v, want ErrInvalidArgument", err)
	}
	if _, err := tbl.Transfer("missing", "carol", "dave"); !errors.Is(err, impl.ErrSessionAbsent) {
		t.Fatalf("Transfer(missing session) error = %v, want ErrSessionAbsent", err)
	}
}

func TestRenewExtendsLeaseAndRejectsWrongOwner(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", time.Minute)
	clock.Advance(30 * time.Second)
	info, err := tbl.Renew("session-a", "alice", 2*time.Minute)
	if err != nil {
		t.Fatalf("Renew(session-a, alice): %v", err)
	}
	if info.Owner != "alice" || info.Generation != 1 {
		t.Fatalf("Renew result = %+v, want alice generation 1", info)
	}
	if !info.ExpiresAt.Equal(base.Add(150 * time.Second)) {
		t.Fatalf("renewed expiry = %v, want %v", info.ExpiresAt, base.Add(150*time.Second))
	}
	if _, err := tbl.Renew("session-a", "bob", time.Minute); !errors.Is(err, impl.ErrHolderMismatch) {
		t.Fatalf("Renew by non-owner error = %v, want ErrHolderMismatch", err)
	}
	if _, err := tbl.Renew("missing", "alice", time.Minute); !errors.Is(err, impl.ErrSessionAbsent) {
		t.Fatalf("Renew(missing session) error = %v, want ErrSessionAbsent", err)
	}
	if _, err := tbl.Renew("session-a", "alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Renew with zero TTL error = %v, want ErrInvalidArgument", err)
	}
	if got := tbl.Stats().Renewals; got != 1 {
		t.Fatalf("Renewals = %d, want 1", got)
	}
}

func TestExpireRemovesSession(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", 5*time.Second)
	clock.Advance(6 * time.Second)
	n, err := tbl.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if n != 1 {
		t.Fatalf("Expire returned %d, want 1", n)
	}
	if _, ok := tbl.Query("session-a"); ok {
		t.Fatal("expired session still visible")
	}
}

func TestExpireWithoutWaitersDropsSessionAndOwnerIndex(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustAcquire(t, tbl, "session-a", "alice", 5*time.Second)
	mustAcquire(t, tbl, "session-b", "bob", time.Minute)
	clock.Advance(6 * time.Second)
	n, err := tbl.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if n != 1 {
		t.Fatalf("Expire returned %d, want 1", n)
	}
	if _, ok := tbl.Query("session-a"); ok {
		t.Fatal("expired session still visible")
	}
	if info, ok := tbl.Query("session-b"); !ok || info.Owner != "bob" {
		t.Fatalf("live session damaged by expiry: %+v, %v", info, ok)
	}
	res, err := tbl.Acquire("session-a", "alice", time.Minute)
	if err != nil {
		t.Fatalf("Acquire after expiry: %v", err)
	}
	if !res.Granted || res.Generation != 1 {
		t.Fatalf("Acquire after expiry = %+v, want free grant generation 1", res)
	}
}

func TestRestoreAcceptsValidSnapshotAndRejectsMalformed(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 4, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	legal := impl.Snapshot{
		Version: 3,
		Sessions: []impl.SnapshotSession{
			{
				SessionID:   "session-a",
				Owner:       "alice",
				Generation:  2,
				ExpiresAt:   base.Add(time.Minute),
				WaiterCount: 2,
				Waiters: []impl.Waiter{
					{Owner: "bob", TTL: 30 * time.Second, Seq: 1},
					{Owner: "carol", TTL: 30 * time.Second, Seq: 2},
				},
			},
			{
				SessionID:   "session-b",
				Owner:       "dave",
				Generation:  1,
				ExpiresAt:   base.Add(2 * time.Minute),
				WaiterCount: 0,
			},
		},
	}
	if err := tbl.Restore(legal); err != nil {
		t.Fatalf("Restore(legal): %v", err)
	}
	info, ok := tbl.Query("session-a")
	if !ok || info.Owner != "alice" || info.Generation != 2 {
		t.Fatalf("Query(session-a) after restore = %+v, %v, want alice generation 2", info, ok)
	}
	info, ok = tbl.Query("session-b")
	if !ok || info.Owner != "dave" || info.Generation != 1 {
		t.Fatalf("Query(session-b) after restore = %+v, %v, want dave generation 1", info, ok)
	}

	snap := tbl.Snapshot()
	if len(snap.Sessions) != 2 || snap.Sessions[0].SessionID != "session-a" || snap.Sessions[1].SessionID != "session-b" {
		t.Fatalf("Snapshot sessions = %+v, want sorted session-a then session-b", snap.Sessions)
	}
	snap.Sessions[0].Owner = "tampered"
	if info, ok := tbl.Query("session-a"); !ok || info.Owner != "alice" {
		t.Fatalf("snapshot mutation leaked into table: %+v, %v", info, ok)
	}

	bad := []impl.Snapshot{
		{
			Sessions: []impl.SnapshotSession{
				{SessionID: "session-a", Owner: "alice", Generation: 1, ExpiresAt: base.Add(time.Minute), WaiterCount: 0},
				{SessionID: "session-a", Owner: "bob", Generation: 1, ExpiresAt: base.Add(time.Minute), WaiterCount: 0},
			},
		},
		{
			Sessions: []impl.SnapshotSession{
				{SessionID: "", Owner: "", Generation: 0, ExpiresAt: base.Add(time.Minute), WaiterCount: 0},
			},
		},
	}
	for i, s := range bad {
		if err := tbl.Restore(s); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(bad[%d]) error = %v, want ErrBadSnapshot", i, err)
		}
	}
	if info, ok := tbl.Query("session-a"); !ok || info.Owner != "alice" || info.Generation != 2 {
		t.Fatalf("rejected restores mutated session-a: %+v, %v", info, ok)
	}
	if info, ok := tbl.Query("session-b"); !ok || info.Owner != "dave" || info.Generation != 1 {
		t.Fatalf("rejected restores mutated session-b: %+v, %v", info, ok)
	}
}

func TestConcurrent64WayDoesNotPanic(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newLockClock(base)
	tbl := newTable(t, impl.Config{MaxSessions: 8, MaxWaiters: 64, DefaultTTL: time.Minute})
	if err := tbl.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	const contenders = 64
	start := make(chan struct{})
	errs := make([]error, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = tbl.Acquire("session-hot", fmt.Sprintf("owner-%02d", i), time.Minute)
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("contender %d: %v", i, err)
		}
	}
}
