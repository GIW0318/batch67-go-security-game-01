package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-sys-07"
)

func basePolicy() impl.KeyPolicy {
	return impl.KeyPolicy{
		AuthWindowTicks:  5,
		UsesPerAuth:      3,
		FailureThreshold: 3,
		BaseLockoutTicks: 10,
		MaxLockoutTicks:  100,
		MaxKeys:          8,
	}
}

func newGate() *impl.KeystoreAuthBoundKeyGate {
	return impl.NewKeystoreAuthBoundKeyGate(basePolicy())
}

func mustGenerate(t *testing.T, g *impl.KeystoreAuthBoundKeyGate, alias, screen string, now uint64) {
	t.Helper()
	if err := g.Generate(alias, screen, now); err != nil {
		t.Fatalf("Generate(%q) failed: %v", alias, err)
	}
}

func mustAuth(t *testing.T, g *impl.KeystoreAuthBoundKeyGate, alias string, now uint64) {
	t.Helper()
	if err := g.Authenticate(alias, now, true); err != nil {
		t.Fatalf("Authenticate(%q) failed: %v", alias, err)
	}
}

func mustSign(t *testing.T, g *impl.KeystoreAuthBoundKeyGate, alias string, now uint64) []byte {
	t.Helper()
	out, err := g.Sign(alias, now, []byte("payload"))
	if err != nil {
		t.Fatalf("Sign(%q) failed: %v", alias, err)
	}
	if len(out) == 0 {
		t.Fatalf("Sign(%q) returned an empty result", alias)
	}
	return out
}

func mustKey(t *testing.T, g *impl.KeystoreAuthBoundKeyGate, alias string) impl.KeyRecord {
	t.Helper()
	rec, ok := g.Key(alias)
	if !ok {
		t.Fatalf("Key(%q) not found", alias)
	}
	return rec
}

func TestGenerateRejectsBlankAliasAndDuplicate(t *testing.T) {
	g := newGate()
	if err := g.Generate("", "screen-a", 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank alias error = %v, want ErrInvalidRequest", err)
	}
	if err := g.Generate("key-a", "  ", 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank screen error = %v, want ErrInvalidRequest", err)
	}
	mustGenerate(t, g, "key-a", "screen-a", 1)
	if err := g.Generate("key-a", "screen-b", 2); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate alias error = %v, want ErrKeyExists", err)
	}
	rec := mustKey(t, g, "key-a")
	if rec.Status != impl.KeyNeedsAuth {
		t.Fatalf("new key status = %q, want needs-auth", rec.Status)
	}
	if rec.UsesLeft != basePolicy().UsesPerAuth || rec.FailedAuth != 0 || rec.Invalidated {
		t.Fatalf("new key record = %+v, want full use budget and clean state", rec)
	}
}

func TestAuthenticateMakesKeyUsable(t *testing.T) {
	g := newGate()
	mustGenerate(t, g, "key-a", "screen-a", 10)
	mustAuth(t, g, "key-a", 20)
	rec := mustKey(t, g, "key-a")
	if rec.Status != impl.KeyUsable || rec.LastAuthTick != 20 || rec.UsesLeft != 3 || rec.Generation != 1 {
		t.Fatalf("authenticated record = %+v, want usable with a fresh window", rec)
	}
	first := mustSign(t, g, "key-a", 21)
	second := mustSign(t, g, "key-a", 22)
	if string(first) != string(second) {
		t.Fatalf("signatures differ for the same key and payload: %q vs %q", first, second)
	}
	rec = mustKey(t, g, "key-a")
	if rec.UsesLeft != 1 || rec.TotalUses != 2 {
		t.Fatalf("record after two signatures = %+v, want two consumed uses", rec)
	}
}

func TestUsesExhaustAfterAuthentication(t *testing.T) {
	cfg := basePolicy()
	cfg.UsesPerAuth = 2
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", 10)
	mustAuth(t, g, "key-a", 11)
	mustSign(t, g, "key-a", 12)
	mustSign(t, g, "key-a", 13)
	if _, err := g.Sign("key-a", 14, []byte("payload")); !errors.Is(err, impl.ErrAuthRequired) {
		t.Fatalf("sign without uses error = %v, want ErrAuthRequired", err)
	}
	if rec := mustKey(t, g, "key-a"); rec.Status != impl.KeyNeedsAuth || rec.UsesLeft != 0 {
		t.Fatalf("record after exhaustion = %+v, want needs-auth with no uses left", rec)
	}
	mustAuth(t, g, "key-a", 15)
	mustSign(t, g, "key-a", 16)
}

func TestWindowCountsFromLatestAuthentication(t *testing.T) {
	cfg := basePolicy()
	cfg.AuthWindowTicks = 5
	cfg.UsesPerAuth = 5
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", 10)
	mustAuth(t, g, "key-a", 10)
	mustSign(t, g, "key-a", 12)
	mustAuth(t, g, "key-a", 13)
	mustSign(t, g, "key-a", 17)
	if _, err := g.Sign("key-a", 18, []byte("payload")); !errors.Is(err, impl.ErrAuthRequired) {
		t.Fatalf("sign past the refreshed window error = %v, want ErrAuthRequired", err)
	}
}

func TestBackwardTickRequiresAuthentication(t *testing.T) {
	g := newGate()
	mustGenerate(t, g, "key-a", "screen-a", 10)
	mustAuth(t, g, "key-a", 20)
	if _, err := g.Sign("key-a", 19, []byte("payload")); !errors.Is(err, impl.ErrAuthRequired) {
		t.Fatalf("sign at an earlier tick error = %v, want ErrAuthRequired", err)
	}
	if rec := mustKey(t, g, "key-a"); rec.Status != impl.KeyNeedsAuth {
		t.Fatalf("record after backward tick = %+v, want needs-auth", rec)
	}
	mustAuth(t, g, "key-a", 21)
	mustSign(t, g, "key-a", 22)
}

func TestAuthenticationFailuresLockKey(t *testing.T) {
	g := newGate()
	mustGenerate(t, g, "key-a", "screen-a", 5)
	mustAuth(t, g, "key-a", 6)
	for i := 0; i < 2; i++ {
		if err := g.Authenticate("key-a", uint64(7+i), false); !errors.Is(err, impl.ErrAuthFailed) {
			t.Fatalf("failure %d error = %v, want ErrAuthFailed", i+1, err)
		}
	}
	if rec := mustKey(t, g, "key-a"); rec.FailedAuth != 2 || rec.Status != impl.KeyUsable {
		t.Fatalf("record below threshold = %+v, want usable with two failures", rec)
	}
	if err := g.Authenticate("key-a", 10, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("threshold failure error = %v, want ErrAuthFailed", err)
	}
	rec := mustKey(t, g, "key-a")
	if rec.Status != impl.KeyLocked || rec.FailedAuth != 3 {
		t.Fatalf("record at threshold = %+v, want locked after three failures", rec)
	}
	if remain := g.LockRemaining("key-a", 10); remain != 10 {
		t.Fatalf("lock remaining = %d, want 10", remain)
	}
	if _, err := g.Sign("key-a", 11, []byte("payload")); !errors.Is(err, impl.ErrKeyLocked) {
		t.Fatalf("sign while locked error = %v, want ErrKeyLocked", err)
	}
	if err := g.Authenticate("key-a", 12, true); !errors.Is(err, impl.ErrKeyLocked) {
		t.Fatalf("authentication while locked error = %v, want ErrKeyLocked", err)
	}
}

func TestLockExpiryReturnsToAuthentication(t *testing.T) {
	cfg := basePolicy()
	cfg.FailureThreshold = 1
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", 5)
	mustAuth(t, g, "key-a", 6)
	if err := g.Authenticate("key-a", 10, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("single failure error = %v, want ErrAuthFailed", err)
	}
	if remain := g.LockRemaining("key-a", 10); remain != 10 {
		t.Fatalf("lock remaining = %d, want 10", remain)
	}
	if _, err := g.Sign("key-a", 19, []byte("payload")); !errors.Is(err, impl.ErrKeyLocked) {
		t.Fatalf("sign one tick before expiry error = %v, want ErrKeyLocked", err)
	}
	if _, err := g.Sign("key-a", 20, []byte("payload")); !errors.Is(err, impl.ErrAuthRequired) {
		t.Fatalf("sign at expiry error = %v, want ErrAuthRequired", err)
	}
	if remain := g.LockRemaining("key-a", 20); remain != 0 {
		t.Fatalf("lock remaining at expiry = %d, want 0", remain)
	}
	mustAuth(t, g, "key-a", 20)
	mustSign(t, g, "key-a", 21)
}

func TestLockoutWaitGrowsAndIsCapped(t *testing.T) {
	cfg := basePolicy()
	cfg.FailureThreshold = 1
	cfg.BaseLockoutTicks = 10
	cfg.MaxLockoutTicks = 25
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", 100)
	mustAuth(t, g, "key-a", 100)
	if err := g.Authenticate("key-a", 100, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("first failure error = %v, want ErrAuthFailed", err)
	}
	first := g.LockRemaining("key-a", 100)
	if err := g.Authenticate("key-a", 110, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("second failure error = %v, want ErrAuthFailed", err)
	}
	second := g.LockRemaining("key-a", 110)
	if err := g.Authenticate("key-a", 130, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("third failure error = %v, want ErrAuthFailed", err)
	}
	third := g.LockRemaining("key-a", 130)
	if first != 10 || second != 20 {
		t.Fatalf("waits = %d and %d, want 10 then 20", first, second)
	}
	if third != 25 {
		t.Fatalf("capped wait = %d, want the 25 tick cap", third)
	}
	mustAuth(t, g, "key-a", 155)
	if err := g.Authenticate("key-a", 155, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("failure after reset error = %v, want ErrAuthFailed", err)
	}
	if remain := g.LockRemaining("key-a", 155); remain != 10 {
		t.Fatalf("wait after success reset = %d, want 10", remain)
	}
}

func TestAuthenticationSuccessResetsFailureCount(t *testing.T) {
	g := newGate()
	mustGenerate(t, g, "key-a", "screen-a", 5)
	for i := 0; i < 2; i++ {
		if err := g.Authenticate("key-a", uint64(6+i), false); !errors.Is(err, impl.ErrAuthFailed) {
			t.Fatalf("failure %d error = %v, want ErrAuthFailed", i+1, err)
		}
	}
	mustAuth(t, g, "key-a", 10)
	if rec := mustKey(t, g, "key-a"); rec.FailedAuth != 0 {
		t.Fatalf("failure count after success = %d, want 0", rec.FailedAuth)
	}
	for i := 0; i < 2; i++ {
		if err := g.Authenticate("key-a", uint64(11+i), false); !errors.Is(err, impl.ErrAuthFailed) {
			t.Fatalf("failure after reset %d error = %v, want ErrAuthFailed", i+1, err)
		}
	}
	if rec := mustKey(t, g, "key-a"); rec.Status != impl.KeyUsable {
		t.Fatalf("status after two post-reset failures = %q, want usable", rec.Status)
	}
	if stats := g.Stats(); stats.AuthFailures != 4 {
		t.Fatalf("auth failures = %d, want 4", stats.AuthFailures)
	}
}

func TestLockScreenRemovalInvalidatesBoundKeys(t *testing.T) {
	g := newGate()
	mustGenerate(t, g, "key-a", "screen-1", 1)
	mustGenerate(t, g, "key-b", "screen-1", 1)
	mustGenerate(t, g, "key-c", "screen-2", 1)
	mustAuth(t, g, "key-a", 2)
	mustAuth(t, g, "key-b", 2)
	mustAuth(t, g, "key-c", 2)
	if removed := g.RemoveLockScreen("screen-1", 3); removed != 2 {
		t.Fatalf("removed keys = %d, want 2", removed)
	}
	rec := mustKey(t, g, "key-a")
	if !rec.Invalidated || rec.Status != impl.KeyInvalidated || rec.InvalidReason == "" {
		t.Fatalf("key-a after reset = %+v, want an invalidated record with a reason", rec)
	}
	if _, err := g.Sign("key-a", 4, []byte("payload")); !errors.Is(err, impl.ErrKeyInvalidated) {
		t.Fatalf("sign on reset key error = %v, want ErrKeyInvalidated", err)
	}
	if err := g.Authenticate("key-a", 5, true); !errors.Is(err, impl.ErrKeyInvalidated) {
		t.Fatalf("authenticate on reset key error = %v, want ErrKeyInvalidated", err)
	}
	mustSign(t, g, "key-c", 4)
	if removed := g.RemoveLockScreen("screen-1", 6); removed != 0 {
		t.Fatalf("second removal count = %d, want 0", removed)
	}
	if removed := g.RemoveLockScreen("screen-2", 6); removed != 1 {
		t.Fatalf("screen-2 removal count = %d, want 1", removed)
	}
	if _, err := g.Sign("key-c", 7, []byte("payload")); !errors.Is(err, impl.ErrKeyInvalidated) {
		t.Fatalf("sign after screen-2 removal error = %v, want ErrKeyInvalidated", err)
	}
}

func TestInvalidationIsIrreversible(t *testing.T) {
	g := newGate()
	mustGenerate(t, g, "key-a", "screen-a", 1)
	mustGenerate(t, g, "key-b", "screen-a", 1)
	if err := g.Invalidate("key-b", "", 2); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank reason error = %v, want ErrInvalidRequest", err)
	}
	if err := g.Invalidate("key-a", "credential reset", 2); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	rec := mustKey(t, g, "key-a")
	if rec.InvalidReason != "credential reset" || !rec.Invalidated {
		t.Fatalf("invalidated record = %+v, want the written reason", rec)
	}
	if err := g.Invalidate("key-a", "second reason", 3); !errors.Is(err, impl.ErrKeyInvalidated) {
		t.Fatalf("second invalidation error = %v, want ErrKeyInvalidated", err)
	}
	if rec := mustKey(t, g, "key-a"); rec.InvalidReason != "credential reset" {
		t.Fatalf("reason after second invalidation = %q, want the first reason kept", rec.InvalidReason)
	}
	if err := g.Generate("key-a", "screen-a", 4); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("regenerate invalidated alias error = %v, want ErrKeyExists", err)
	}
	mustGenerate(t, g, "key-c", "screen-a", 4)
	mustAuth(t, g, "key-c", 5)
	mustSign(t, g, "key-c", 6)
}

func TestSnapshotRestoreKeepsLockAndUses(t *testing.T) {
	cfg := basePolicy()
	cfg.FailureThreshold = 2
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", 5)
	mustAuth(t, g, "key-a", 6)
	mustSign(t, g, "key-a", 7)
	if err := g.Authenticate("key-a", 8, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("first failure error = %v, want ErrAuthFailed", err)
	}
	if err := g.Authenticate("key-a", 9, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("second failure error = %v, want ErrAuthFailed", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewKeystoreAuthBoundKeyGate(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	rec := mustKey(t, restored, "key-a")
	if rec.Status != impl.KeyLocked || rec.LockedUntil != 19 || rec.UsesLeft != 2 || rec.FailedAuth != 2 {
		t.Fatalf("restored record = %+v, want the locked state and remaining uses", rec)
	}
	if _, err := restored.Sign("key-a", 12, []byte("payload")); !errors.Is(err, impl.ErrKeyLocked) {
		t.Fatalf("sign after restore error = %v, want ErrKeyLocked", err)
	}
	if remain := restored.LockRemaining("key-a", 12); remain != 7 {
		t.Fatalf("restored remaining wait = %d, want 7", remain)
	}
	mustAuth(t, restored, "key-a", 19)
	mustSign(t, restored, "key-a", 20)
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	g := newGate()
	mustGenerate(t, g, "key-a", "screen-a", 10)
	mustAuth(t, g, "key-a", 11)
	mustSign(t, g, "key-a", 12)
	before := mustKey(t, g, "key-a")
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	after := mustKey(t, g, "key-a")
	if after != before {
		t.Fatalf("record changed after bad restore:\n%+v\n%+v", before, after)
	}
	mustSign(t, g, "key-a", 13)
}

func TestKeysOrderAndStats(t *testing.T) {
	g := newGate()
	mustGenerate(t, g, "key-a", "screen-1", 1)
	mustGenerate(t, g, "key-b", "screen-2", 1)
	mustGenerate(t, g, "key-c", "screen-3", 1)
	keys := g.Keys()
	if len(keys) != 3 || keys[0].Alias != "key-a" || keys[1].Alias != "key-b" || keys[2].Alias != "key-c" {
		t.Fatalf("keys = %+v, want generation order", keys)
	}
	if stats := g.Stats(); stats.Keys != 3 || stats.NeedsAuth != 3 {
		t.Fatalf("initial stats = %+v, want three keys needing authentication", stats)
	}
	mustAuth(t, g, "key-a", 2)
	if stats := g.Stats(); stats.Usable != 1 || stats.NeedsAuth != 2 {
		t.Fatalf("stats after authentication = %+v, want one usable key", stats)
	}
	if err := g.Invalidate("key-b", "policy revoke", 3); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := g.Authenticate("key-c", uint64(4+i), false); !errors.Is(err, impl.ErrAuthFailed) {
			t.Fatalf("failure %d error = %v, want ErrAuthFailed", i+1, err)
		}
	}
	mustSign(t, g, "key-a", 4)
	if _, err := g.Sign("key-b", 5, []byte("payload")); !errors.Is(err, impl.ErrKeyInvalidated) {
		t.Fatalf("sign on invalidated key error = %v, want ErrKeyInvalidated", err)
	}
	stats := g.Stats()
	if stats.Invalidated != 1 || stats.Locked != 1 || stats.Usable != 1 {
		t.Fatalf("final stats = %+v, want one invalidated, one locked and one usable", stats)
	}
	if stats.AuthFailures != 3 || stats.DeniedOperations == 0 {
		t.Fatalf("counter stats = %+v, want failures and denied operations recorded", stats)
	}
}

func TestKeyBudgetAndPolicyValidation(t *testing.T) {
	cfg := basePolicy()
	cfg.MaxKeys = 2
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-1", 1)
	mustGenerate(t, g, "key-b", "screen-2", 1)
	if err := g.Generate("key-c", "screen-3", 1); !errors.Is(err, impl.ErrKeyBudget) {
		t.Fatalf("budget error = %v, want ErrKeyBudget", err)
	}
	bad := basePolicy()
	bad.AuthWindowTicks = 0
	g2 := impl.NewKeystoreAuthBoundKeyGate(bad)
	if err := g2.Generate("key-x", "screen-x", 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero window policy error = %v, want ErrInvalidRequest", err)
	}
}
