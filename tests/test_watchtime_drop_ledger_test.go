package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-other-01"
)

func dropConfig() impl.DropConfig {
	return impl.DropConfig{
		MaxIntervalMinutes: 5,
		ThresholdMinutes:   10,
		ClaimWindowMinutes: 5,
		RewardTiers:        3,
		RewardPool:         2,
	}
}

func newLedger(cfg impl.DropConfig) *impl.WatchtimeDropLedger {
	return impl.NewWatchtimeDropLedger("summer-drop", cfg)
}

func heartbeat(account, session string, seq, minute int) impl.Heartbeat {
	return impl.Heartbeat{Account: account, Session: session, Seq: seq, Minute: minute}
}

func mustHeartbeat(t *testing.T, l *impl.WatchtimeDropLedger, hb impl.Heartbeat) impl.WatchState {
	t.Helper()
	state, err := l.Heartbeat(hb)
	if err != nil {
		t.Fatalf("Heartbeat(%s seq %d) failed: %v", hb.Account, hb.Seq, err)
	}
	return state
}

func unlockAccount(t *testing.T, l *impl.WatchtimeDropLedger, account string) {
	t.Helper()
	mustHeartbeat(t, l, heartbeat(account, "sess-1", 1, 0))
	mustHeartbeat(t, l, heartbeat(account, "sess-1", 2, 5))
	mustHeartbeat(t, l, heartbeat(account, "sess-1", 3, 10))
}

func TestConfigAndActivityValidation(t *testing.T) {
	bad := []impl.DropConfig{
		{MaxIntervalMinutes: 0, ThresholdMinutes: 10, ClaimWindowMinutes: 5, RewardTiers: 1, RewardPool: 1},
		{MaxIntervalMinutes: 5, ThresholdMinutes: 0, ClaimWindowMinutes: 5, RewardTiers: 1, RewardPool: 1},
		{MaxIntervalMinutes: 5, ThresholdMinutes: 10, ClaimWindowMinutes: 0, RewardTiers: 1, RewardPool: 1},
		{MaxIntervalMinutes: 5, ThresholdMinutes: 10, ClaimWindowMinutes: 5, RewardTiers: 0, RewardPool: 1},
		{MaxIntervalMinutes: 5, ThresholdMinutes: 10, ClaimWindowMinutes: 5, RewardTiers: 9, RewardPool: 1},
		{MaxIntervalMinutes: 5, ThresholdMinutes: 10, ClaimWindowMinutes: 5, RewardTiers: 1, RewardPool: 0},
	}
	for i, cfg := range bad {
		_, err := newLedger(cfg).Heartbeat(heartbeat("p1", "s1", 1, 0))
		if !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d config %+v error = %v, want ErrInvalidConfig", i, cfg, err)
		}
	}
	empty := impl.NewWatchtimeDropLedger("", dropConfig())
	if _, err := empty.Heartbeat(heartbeat("p1", "s1", 1, 0)); !errors.Is(err, impl.ErrInvalidActivity) {
		t.Fatalf("empty activity error = %v, want ErrInvalidActivity", err)
	}
	cfg := dropConfig()
	l := newLedger(cfg)
	if got := l.Config(); got != cfg {
		t.Fatalf("Config = %+v, want %+v", got, cfg)
	}
	if got := l.Activity(); got != "summer-drop" {
		t.Fatalf("Activity = %q, want summer-drop", got)
	}
}

func TestHeartbeatValidation(t *testing.T) {
	cases := []impl.Heartbeat{
		{Account: "", Session: "s1", Seq: 1, Minute: 0},
		{Account: "p1", Session: "", Seq: 1, Minute: 0},
		{Account: "p1", Session: "s1", Seq: 0, Minute: 0},
		{Account: "p1", Session: "s1", Seq: -2, Minute: 0},
		{Account: "p1", Session: "s1", Seq: 1, Minute: -1},
	}
	for i, hb := range cases {
		if _, err := newLedger(dropConfig()).Heartbeat(hb); !errors.Is(err, impl.ErrInvalidHeartbeat) {
			t.Fatalf("case %d error = %v, want ErrInvalidHeartbeat", i, err)
		}
	}
}

func TestSessionMismatch(t *testing.T) {
	l := newLedger(dropConfig())
	mustHeartbeat(t, l, heartbeat("p1", "sess-a", 1, 0))
	if _, err := l.Heartbeat(heartbeat("p1", "sess-b", 2, 5)); !errors.Is(err, impl.ErrSessionMismatch) {
		t.Fatalf("session change error = %v, want ErrSessionMismatch", err)
	}
	if got := l.Minutes("p1"); got != 0 {
		t.Fatalf("minute count = %d, want 0", got)
	}
}

func TestDuplicateAndOutOfOrderIgnored(t *testing.T) {
	l := newLedger(dropConfig())
	mustHeartbeat(t, l, heartbeat("p1", "s1", 1, 0))
	mustHeartbeat(t, l, heartbeat("p1", "s1", 2, 5))
	mustHeartbeat(t, l, heartbeat("p1", "s1", 2, 5))
	state := mustHeartbeat(t, l, heartbeat("p1", "s1", 3, 3))
	if state.Minutes != 5 || state.Watermark != 2 {
		t.Fatalf("state = %+v, want five minutes at watermark 2", state)
	}
	stats := l.Stats()
	if stats.Heartbeats != 4 || stats.Accepted != 2 || stats.Ignored != 2 {
		t.Fatalf("stats = %+v, want 4 heartbeats, 2 accepted, 2 ignored", stats)
	}
}

func TestIntervalCappedAtMaximum(t *testing.T) {
	l := newLedger(dropConfig())
	mustHeartbeat(t, l, heartbeat("p1", "s1", 1, 0))
	mustHeartbeat(t, l, heartbeat("p1", "s1", 2, 10))
	if got := l.Minutes("p1"); got != 5 {
		t.Fatalf("minutes after a ten minute gap = %d, want the 5 minute cap", got)
	}
	mustHeartbeat(t, l, heartbeat("p1", "s1", 3, 30))
	if got := l.Minutes("p1"); got != 10 {
		t.Fatalf("minutes after a second capped gap = %d, want 10", got)
	}
}

func TestAccumulateAndUnlock(t *testing.T) {
	l := newLedger(dropConfig())
	mustHeartbeat(t, l, heartbeat("p1", "s1", 1, 0))
	mustHeartbeat(t, l, heartbeat("p1", "s1", 2, 4))
	mustHeartbeat(t, l, heartbeat("p1", "s1", 3, 8))
	if got := l.Minutes("p1"); got != 8 {
		t.Fatalf("minutes = %d, want 8", got)
	}
	if l.Eligible("p1", 20) {
		t.Fatal("account became eligible before the threshold")
	}
	state := mustHeartbeat(t, l, heartbeat("p1", "s1", 4, 12))
	if !state.Unlocked || state.UnlockedAt != 12 {
		t.Fatalf("state = %+v, want an unlock at minute 12", state)
	}
	if got := l.Minutes("p1"); got != 12 {
		t.Fatalf("minutes = %d, want 12", got)
	}
	if !l.Eligible("p1", 20) {
		t.Fatal("account is not eligible after reaching the threshold")
	}
	if got := l.PoolLeft(); got != 1 {
		t.Fatalf("pool left = %d, want 1", got)
	}
}

func TestClaimOnce(t *testing.T) {
	l := newLedger(dropConfig())
	unlockAccount(t, l, "p1")
	first, err := l.Claim("p1", 1, 11)
	if err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	if !first.Granted || first.AlreadyClaimed || first.RewardID == "" {
		t.Fatalf("first claim = %+v, want a fresh grant", first)
	}
	second, err := l.Claim("p1", 1, 12)
	if err != nil {
		t.Fatalf("repeated Claim failed: %v", err)
	}
	if !second.Granted || !second.AlreadyClaimed {
		t.Fatalf("second claim = %+v, want the first result marked as already claimed", second)
	}
	if second.RewardID != first.RewardID {
		t.Fatalf("reward ids differ: %q vs %q", second.RewardID, first.RewardID)
	}
	if stats := l.Stats(); stats.Claims != 1 {
		t.Fatalf("claim counter = %d, want 1", stats.Claims)
	}
}

func TestClaimBeforeUnlock(t *testing.T) {
	l := newLedger(dropConfig())
	mustHeartbeat(t, l, heartbeat("p1", "s1", 1, 0))
	if _, err := l.Claim("p1", 1, 1); !errors.Is(err, impl.ErrNotEligible) {
		t.Fatalf("early claim error = %v, want ErrNotEligible", err)
	}
	if _, err := l.Claim("ghost", 1, 1); !errors.Is(err, impl.ErrNotEligible) {
		t.Fatalf("unknown account claim error = %v, want ErrNotEligible", err)
	}
}

func TestClaimTierRange(t *testing.T) {
	l := newLedger(dropConfig())
	unlockAccount(t, l, "p1")
	for _, tier := range []int{-1, 0, 4} {
		if _, err := l.Claim("p1", tier, 11); !errors.Is(err, impl.ErrBadTier) {
			t.Fatalf("tier %d error = %v, want ErrBadTier", tier, err)
		}
	}
	if _, err := l.Claim("p1", 3, 11); err != nil {
		t.Fatalf("tier 3 claim failed: %v", err)
	}
}

func TestClaimWindowExpires(t *testing.T) {
	l := newLedger(dropConfig())
	unlockAccount(t, l, "p1")
	if err := l.EndActivity(20); err != nil {
		t.Fatalf("EndActivity failed: %v", err)
	}
	if err := l.EndActivity(21); !errors.Is(err, impl.ErrActivityEnded) {
		t.Fatalf("second EndActivity error = %v, want ErrActivityEnded", err)
	}
	if !l.Eligible("p1", 25) {
		t.Fatal("account is not eligible on the last window minute")
	}
	if _, err := l.Claim("p1", 2, 25); err != nil {
		t.Fatalf("claim on the last window minute failed: %v", err)
	}
	if l.Eligible("p1", 26) {
		t.Fatal("account is still eligible after the claim window")
	}
	if _, err := l.Claim("p1", 1, 26); !errors.Is(err, impl.ErrClaimWindowClosed) {
		t.Fatalf("late claim error = %v, want ErrClaimWindowClosed", err)
	}
	if stats := l.Stats(); stats.Expired != 1 {
		t.Fatalf("expired counter = %d, want 1", stats.Expired)
	}
}

func TestPoolExhaustionKeepsExistingClaim(t *testing.T) {
	cfg := dropConfig()
	cfg.RewardPool = 1
	l := newLedger(cfg)
	unlockAccount(t, l, "p1")
	if got := l.PoolLeft(); got != 0 {
		t.Fatalf("pool left = %d, want 0", got)
	}
	mustHeartbeat(t, l, heartbeat("p2", "s2", 1, 0))
	mustHeartbeat(t, l, heartbeat("p2", "s2", 2, 10))
	if l.Eligible("p2", 20) {
		t.Fatal("second account unlocked a reward past the pool")
	}
	if _, err := l.Claim("p2", 1, 20); !errors.Is(err, impl.ErrNotEligible) {
		t.Fatalf("second account claim error = %v, want ErrNotEligible", err)
	}
	if _, err := l.Claim("p1", 1, 20); err != nil {
		t.Fatalf("the account that already unlocked must still claim: %v", err)
	}
}

func TestClaimedTiersAndMinutes(t *testing.T) {
	l := newLedger(dropConfig())
	unlockAccount(t, l, "p1")
	for _, tier := range []int{3, 1} {
		if _, err := l.Claim("p1", tier, 11); err != nil {
			t.Fatalf("claim tier %d failed: %v", tier, err)
		}
	}
	if got := l.ClaimedTiers("p1"); !reflect.DeepEqual(got, []int{1, 3}) {
		t.Fatalf("claimed tiers = %v, want [1 3]", got)
	}
	if got := l.Minutes("p1"); got != 10 {
		t.Fatalf("minutes = %d, want 10", got)
	}
	if got := l.ClaimedTiers("ghost"); len(got) != 0 {
		t.Fatalf("unknown account tiers = %v, want empty", got)
	}
}

func TestSnapshotRestoreState(t *testing.T) {
	cfg := dropConfig()
	l := newLedger(cfg)
	unlockAccount(t, l, "p1")
	if _, err := l.Claim("p1", 2, 11); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	before := l.State("p1")
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newLedger(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after := restored.State("p1")
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("restored state = %+v, want %+v", after, before)
	}
	if got := restored.PoolLeft(); got != l.PoolLeft() {
		t.Fatalf("restored pool = %d, want %d", got, l.PoolLeft())
	}
	mustHeartbeat(t, restored, heartbeat("p1", "sess-1", 3, 20))
	if got := restored.State("p1").Watermark; got != 3 {
		t.Fatalf("watermark after resume = %d, want 3", got)
	}
}

func TestRestoreRejectsMalformed(t *testing.T) {
	l := newLedger(dropConfig())
	unlockAccount(t, l, "p1")
	for _, payload := range [][]byte{nil, []byte("junk")} {
		if err := l.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%d bytes) error = %v, want ErrBadSnapshot", len(payload), err)
		}
	}
	if got := l.Minutes("p1"); got != 10 {
		t.Fatalf("minutes after bad restore = %d, want 10", got)
	}
	if !l.Eligible("p1", 15) {
		t.Fatal("eligibility was lost by a rejected snapshot")
	}
}

func TestStatsCounters(t *testing.T) {
	cfg := dropConfig()
	cfg.MaxIntervalMinutes = 10
	l := newLedger(cfg)
	mustHeartbeat(t, l, heartbeat("p1", "s1", 1, 0))
	mustHeartbeat(t, l, heartbeat("p1", "s1", 2, 10))
	mustHeartbeat(t, l, heartbeat("p1", "s1", 2, 10))
	if _, err := l.Claim("p1", 1, 11); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	stats := l.Stats()
	if stats.Heartbeats != 3 || stats.Accepted != 2 || stats.Ignored != 1 {
		t.Fatalf("heartbeat stats = %+v, want 3/2/1", stats)
	}
	if stats.Unlocks != 1 || stats.Claims != 1 {
		t.Fatalf("reward stats = %+v, want 1 unlock and 1 claim", stats)
	}
}
