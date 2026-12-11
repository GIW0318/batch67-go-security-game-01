package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-keyring-quota-ledger"
)

func testQuotaConfig() impl.QuotaConfig {
	return impl.QuotaConfig{
		MaxKeyrings:     8,
		MaxKeys:         8,
		MaxBytesPerUser: 1000,
		MaxLinksPerKey:  4,
		MaxComparisons:  8,
	}
}

func createTestKeyring(t *testing.T, l *impl.KeyringQuotaLedger, id, owner string) impl.Keyring {
	t.Helper()
	ring, err := l.CreateKeyring(id, owner)
	if err != nil {
		t.Fatalf("CreateKeyring(%q) failed: %v", id, err)
	}
	return ring
}

func addTestKey(t *testing.T, l *impl.KeyringQuotaLedger, id, owner string, bytes int64) impl.Key {
	t.Helper()
	key, err := l.AddKey(id, owner, bytes)
	if err != nil {
		t.Fatalf("AddKey(%q) failed: %v", id, err)
	}
	return key
}

func TestCreateKeyringStartsEmpty(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	ring := createTestKeyring(t, l, "ring-1", "alice")
	if ring.ID != "ring-1" || ring.Owner != "alice" || ring.Keys != 0 || ring.Bytes != 0 || ring.State != impl.KeyringActive {
		t.Fatalf("keyring = %+v, want an empty active keyring", ring)
	}
	view, ok := l.KeyringView("ring-1")
	if !ok || view.State != impl.KeyringActive {
		t.Fatalf("KeyringView = %+v/%v, want the registered keyring", view, ok)
	}
	if stats := l.Stats(); stats.Keyrings != 1 || stats.Keys != 0 {
		t.Fatalf("stats = %+v, want one keyring", stats)
	}
}

func TestConfigureReplacesQuotaLimits(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	cfg := impl.QuotaConfig{
		MaxKeyrings:     6,
		MaxKeys:         12,
		MaxBytesPerUser: 2000,
		MaxLinksPerKey:  6,
		MaxComparisons:  10,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 5; i++ {
		createTestKeyring(t, l, fmt.Sprintf("ring-%d", i), "alice")
	}
	if count := l.KeyringCount(); count != 5 {
		t.Fatalf("KeyringCount = %d, want 5", count)
	}
}

func TestRejectsInvalidQuotaConfigAndInput(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	if err := l.Configure(impl.QuotaConfig{MaxKeyrings: 0, MaxKeys: 4, MaxBytesPerUser: 100, MaxLinksPerKey: 2, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero keyring limit error = %v, want ErrInvalidArgument", err)
	}
	if err := l.Configure(impl.QuotaConfig{MaxKeyrings: 4, MaxKeys: 4, MaxBytesPerUser: 0, MaxLinksPerKey: 2, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero byte quota error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateKeyring("", "alice"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty keyring id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateKeyring("ring", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty owner error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AddKey("key", "alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero payload error = %v, want ErrInvalidArgument", err)
	}
	if err := l.SetUserQuota("alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero user quota error = %v, want ErrInvalidArgument", err)
	}
	if got := l.Config(); got != testQuotaConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestAddKeyChargesUserUsage(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	first := addTestKey(t, l, "key-1", "alice", 100)
	second := addTestKey(t, l, "key-2", "alice", 200)
	if first.ID != "key-1" || first.Owner != "alice" || first.Bytes != 100 || first.State != impl.KeyActive || first.Links != 0 {
		t.Fatalf("key = %+v, want an active unlinked key", first)
	}
	if second.Bytes != 200 {
		t.Fatalf("key = %+v, want 200 bytes", second)
	}
	keys, bytes, err := l.UserUsage("alice")
	if err != nil || keys != 2 || bytes != 300 {
		t.Fatalf("UserUsage = %d/%d/%v, want two keys and 300 bytes", keys, bytes, err)
	}
	if stats := l.Stats(); stats.Keys != 2 || stats.Bytes != 300 {
		t.Fatalf("stats = %+v, want two keys and 300 bytes", stats)
	}
}

func TestLinkKeyChargesKeyring(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	createTestKeyring(t, l, "ring-1", "alice")
	addTestKey(t, l, "key-1", "alice", 100)
	linked, err := l.LinkKey("ring-1", "key-1")
	if err != nil {
		t.Fatalf("LinkKey failed: %v", err)
	}
	if linked.Links != 1 {
		t.Fatalf("key = %+v, want one link", linked)
	}
	ring, ok := l.KeyringView("ring-1")
	if !ok || ring.Keys != 1 || ring.Bytes != 100 {
		t.Fatalf("keyring = %+v/%v, want one key with 100 bytes", ring, ok)
	}
	keys, err := l.KeyringKeys("ring-1")
	if err != nil || len(keys) != 1 || keys[0].ID != "key-1" {
		t.Fatalf("KeyringKeys = %+v/%v, want the linked key", keys, err)
	}
	if count := l.LinkCount(); count != 1 {
		t.Fatalf("LinkCount = %d, want 1", count)
	}
	if stats := l.Stats(); stats.Links != 1 || stats.Bytes != 100 {
		t.Fatalf("stats = %+v, want one link and 100 bytes", stats)
	}
}

func TestUnlinkKeyReleasesKeyring(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	createTestKeyring(t, l, "ring-1", "alice")
	addTestKey(t, l, "key-1", "alice", 100)
	if _, err := l.LinkKey("ring-1", "key-1"); err != nil {
		t.Fatalf("LinkKey failed: %v", err)
	}
	unlinked, err := l.UnlinkKey("ring-1", "key-1")
	if err != nil {
		t.Fatalf("UnlinkKey failed: %v", err)
	}
	if unlinked.Links != 0 {
		t.Fatalf("key = %+v, want no link", unlinked)
	}
	ring, _ := l.KeyringView("ring-1")
	if ring.Keys != 0 || ring.Bytes != 0 {
		t.Fatalf("keyring = %+v, want the empty state", ring)
	}
	if _, err := l.UnlinkKey("ring-1", "key-1"); !errors.Is(err, impl.ErrNotLinked) {
		t.Fatalf("second unlink error = %v, want ErrNotLinked", err)
	}
	if count := l.LinkCount(); count != 0 {
		t.Fatalf("LinkCount = %d, want 0", count)
	}
}

func TestRevokeKeyReleasesEveryLink(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	createTestKeyring(t, l, "ring-1", "alice")
	createTestKeyring(t, l, "ring-2", "alice")
	addTestKey(t, l, "key-1", "alice", 100)
	if _, err := l.LinkKey("ring-1", "key-1"); err != nil {
		t.Fatalf("LinkKey failed: %v", err)
	}
	if _, err := l.LinkKey("ring-2", "key-1"); err != nil {
		t.Fatalf("LinkKey failed: %v", err)
	}
	revoked, err := l.RevokeKey("key-1")
	if err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}
	if revoked.State != impl.KeyRevoked || revoked.Links != 0 {
		t.Fatalf("key = %+v, want the revoked state without links", revoked)
	}
	for _, id := range []string{"ring-1", "ring-2"} {
		ring, _ := l.KeyringView(id)
		if ring.Keys != 0 || ring.Bytes != 0 {
			t.Fatalf("keyring %q = %+v, want the empty state", id, ring)
		}
	}
	if _, err := l.LinkKey("ring-1", "key-1"); !errors.Is(err, impl.ErrKeyRevoked) {
		t.Fatalf("link of revoked key error = %v, want ErrKeyRevoked", err)
	}
	if keys, bytes, _ := l.UserUsage("alice"); keys != 0 || bytes != 0 {
		t.Fatalf("UserUsage = %d/%d, want no active usage", keys, bytes)
	}
	if stats := l.Stats(); stats.Revoked != 1 || stats.Links != 0 {
		t.Fatalf("stats = %+v, want one revoked key and no links", stats)
	}
}

func TestRejectDuplicateKeyringAndKey(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	createTestKeyring(t, l, "ring-1", "alice")
	if _, err := l.CreateKeyring("ring-1", "bob"); !errors.Is(err, impl.ErrKeyringExists) {
		t.Fatalf("duplicate keyring error = %v, want ErrKeyringExists", err)
	}
	addTestKey(t, l, "key-1", "alice", 10)
	if _, err := l.AddKey("key-1", "alice", 20); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate key error = %v, want ErrKeyExists", err)
	}
	if stats := l.Stats(); stats.Keyrings != 1 || stats.Keys != 1 {
		t.Fatalf("stats = %+v, want one keyring and one key", stats)
	}
}

func TestRejectOwnerMismatchAndUnknownObjects(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	createTestKeyring(t, l, "ring-alice", "alice")
	createTestKeyring(t, l, "ring-bob", "bob")
	addTestKey(t, l, "key-alice", "alice", 10)
	if _, err := l.LinkKey("ring-bob", "key-alice"); !errors.Is(err, impl.ErrOwnerMismatch) {
		t.Fatalf("owner mismatch error = %v, want ErrOwnerMismatch", err)
	}
	if _, err := l.LinkKey("ghost-ring", "key-alice"); !errors.Is(err, impl.ErrKeyringNotFound) {
		t.Fatalf("unknown keyring error = %v, want ErrKeyringNotFound", err)
	}
	if _, err := l.LinkKey("ring-alice", "ghost-key"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unknown key error = %v, want ErrKeyNotFound", err)
	}
	if _, err := l.RevokeKey("ghost-key"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unknown revoke error = %v, want ErrKeyNotFound", err)
	}
}

func TestRejectDuplicateLinkAndLinkCap(t *testing.T) {
	cfg := testQuotaConfig()
	cfg.MaxLinksPerKey = 2
	l := impl.NewKeyringQuotaLedger(cfg)
	for i := 0; i < 3; i++ {
		createTestKeyring(t, l, fmt.Sprintf("ring-%d", i), "alice")
	}
	addTestKey(t, l, "key-1", "alice", 10)
	if _, err := l.LinkKey("ring-0", "key-1"); err != nil {
		t.Fatalf("LinkKey failed: %v", err)
	}
	if _, err := l.LinkKey("ring-0", "key-1"); !errors.Is(err, impl.ErrAlreadyLinked) {
		t.Fatalf("duplicate link error = %v, want ErrAlreadyLinked", err)
	}
	if _, err := l.LinkKey("ring-1", "key-1"); err != nil {
		t.Fatalf("second LinkKey failed: %v", err)
	}
	if _, err := l.LinkKey("ring-2", "key-1"); !errors.Is(err, impl.ErrLinkCap) {
		t.Fatalf("link over cap error = %v, want ErrLinkCap", err)
	}
	if view, ok := l.KeyView("key-1"); !ok || view.Links != 2 {
		t.Fatalf("key = %+v/%v, want two links", view, ok)
	}
}

func TestKeyCountAndByteQuotaAreEnforced(t *testing.T) {
	countCfg := testQuotaConfig()
	countCfg.MaxKeys = 2
	countLedger := impl.NewKeyringQuotaLedger(countCfg)
	addTestKey(t, countLedger, "key-a", "alice", 10)
	addTestKey(t, countLedger, "key-b", "alice", 10)
	if _, err := countLedger.AddKey("key-c", "alice", 10); !errors.Is(err, impl.ErrKeyCap) {
		t.Fatalf("key over capacity error = %v, want ErrKeyCap", err)
	}
	if _, err := countLedger.RevokeKey("key-a"); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}
	addTestKey(t, countLedger, "key-c", "alice", 10)

	byteCfg := testQuotaConfig()
	byteCfg.MaxBytesPerUser = 150
	byteLedger := impl.NewKeyringQuotaLedger(byteCfg)
	addTestKey(t, byteLedger, "key-a", "alice", 100)
	if _, err := byteLedger.AddKey("key-b", "alice", 60); !errors.Is(err, impl.ErrByteQuota) {
		t.Fatalf("byte over quota error = %v, want ErrByteQuota", err)
	}
	if keys, bytes, _ := byteLedger.UserUsage("alice"); keys != 1 || bytes != 100 {
		t.Fatalf("UserUsage = %d/%d, want one key with 100 bytes", keys, bytes)
	}
}

func TestKeyringCapAndUserQuotaOverride(t *testing.T) {
	ringCfg := testQuotaConfig()
	ringCfg.MaxKeyrings = 2
	ringLedger := impl.NewKeyringQuotaLedger(ringCfg)
	createTestKeyring(t, ringLedger, "ring-0", "alice")
	createTestKeyring(t, ringLedger, "ring-1", "alice")
	if _, err := ringLedger.CreateKeyring("ring-2", "alice"); !errors.Is(err, impl.ErrKeyringCap) {
		t.Fatalf("keyring over capacity error = %v, want ErrKeyringCap", err)
	}
	if _, err := ringLedger.DeleteKeyring("ring-0"); err != nil {
		t.Fatalf("DeleteKeyring failed: %v", err)
	}
	createTestKeyring(t, ringLedger, "ring-2", "alice")

	quotaCfg := testQuotaConfig()
	quotaCfg.MaxBytesPerUser = 50
	quotaLedger := impl.NewKeyringQuotaLedger(quotaCfg)
	if err := quotaLedger.SetUserQuota("alice", 200); err != nil {
		t.Fatalf("SetUserQuota failed: %v", err)
	}
	if quota, err := quotaLedger.UserQuota("alice"); err != nil || quota != 200 {
		t.Fatalf("UserQuota = %d/%v, want 200", quota, err)
	}
	addTestKey(t, quotaLedger, "key-a", "alice", 150)
	if _, err := quotaLedger.AddKey("key-b", "alice", 60); !errors.Is(err, impl.ErrByteQuota) {
		t.Fatalf("override quota error = %v, want ErrByteQuota", err)
	}
}

func TestSnapshotRestoresLinksAndQuotas(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	createTestKeyring(t, l, "ring-1", "alice")
	addTestKey(t, l, "key-1", "alice", 100)
	addTestKey(t, l, "key-2", "alice", 40)
	if _, err := l.LinkKey("ring-1", "key-1"); err != nil {
		t.Fatalf("LinkKey failed: %v", err)
	}
	if _, err := l.RevokeKey("key-2"); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}
	if err := l.SetUserQuota("alice", 500); err != nil {
		t.Fatalf("SetUserQuota failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewKeyringQuotaLedger(testQuotaConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	ring, ok := restored.KeyringView("ring-1")
	if !ok || ring.Keys != 1 || ring.Bytes != 100 {
		t.Fatalf("keyring = %+v/%v, want one linked key", ring, ok)
	}
	if view, ok := restored.KeyView("key-1"); !ok || view.State != impl.KeyActive || view.Links != 1 {
		t.Fatalf("key = %+v/%v, want the active linked key", view, ok)
	}
	if view, ok := restored.KeyView("key-2"); !ok || view.State != impl.KeyRevoked {
		t.Fatalf("key = %+v/%v, want the revoked key", view, ok)
	}
	if quota, err := restored.UserQuota("alice"); err != nil || quota != 500 {
		t.Fatalf("UserQuota = %d/%v, want 500", quota, err)
	}
	if _, err := restored.LinkKey("ring-1", "key-1"); !errors.Is(err, impl.ErrAlreadyLinked) {
		t.Fatalf("link state after restore error = %v, want ErrAlreadyLinked", err)
	}
	if err := restored.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if view, ok := restored.KeyView("key-1"); !ok || view.Links != 1 {
		t.Fatalf("key after rejected restore = %+v/%v, want the link intact", view, ok)
	}
}

func TestDeleteAndPurgeBehavior(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	createTestKeyring(t, l, "ring-1", "alice")
	createTestKeyring(t, l, "ring-bob", "bob")
	addTestKey(t, l, "key-1", "alice", 10)
	addTestKey(t, l, "key-bob", "bob", 20)
	if _, err := l.LinkKey("ring-1", "key-1"); err != nil {
		t.Fatalf("LinkKey failed: %v", err)
	}
	if _, err := l.DeleteKeyring("ring-1"); !errors.Is(err, impl.ErrKeyringNotEmpty) {
		t.Fatalf("delete non-empty keyring error = %v, want ErrKeyringNotEmpty", err)
	}
	if _, err := l.UnlinkKey("ring-1", "key-1"); err != nil {
		t.Fatalf("UnlinkKey failed: %v", err)
	}
	deleted, err := l.DeleteKeyring("ring-1")
	if err != nil || deleted.State != impl.KeyringRemoved {
		t.Fatalf("DeleteKeyring = %+v/%v, want the removed state", deleted, err)
	}
	if _, err := l.DeleteKeyring("ring-1"); !errors.Is(err, impl.ErrKeyringRemoved) {
		t.Fatalf("second delete error = %v, want ErrKeyringRemoved", err)
	}
	removed, err := l.PurgeUser("alice")
	if err != nil || removed != 1 {
		t.Fatalf("PurgeUser = %d/%v, want one removed key", removed, err)
	}
	if keys, bytes, _ := l.UserUsage("bob"); keys != 1 || bytes != 20 {
		t.Fatalf("bob usage = %d/%d, want one key with 20 bytes", keys, bytes)
	}
}

func TestConcurrentDistinctKeys(t *testing.T) {
	l := impl.NewKeyringQuotaLedger(testQuotaConfig())
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.AddKey(fmt.Sprintf("key-%02d", i), "alice", 10)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("add %d failed: %v", i, err)
		}
	}
	keys, bytes, err := l.UserUsage("alice")
	if err != nil || keys != workers || bytes != workers*10 {
		t.Fatalf("UserUsage = %d/%d/%v, want %d keys", keys, bytes, err, workers)
	}
	if count := l.KeyCount(); count != workers {
		t.Fatalf("KeyCount = %d, want %d", count, workers)
	}
}
