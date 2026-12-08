package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-sys-05"
)

const (
	userAlice = "alice"
	userBob   = "bob"
	machineID = "machine-1"
)

func defaultKeyGate() *impl.DpapiMasterKeyGate {
	return impl.NewDpapiMasterKeyGate(impl.KeyConfig{
		MaxKeysPerScope: 8,
		RetainTicks:     100,
		MaxBatch:        4,
		MachineID:       machineID,
	})
}

func mustGenerate(t *testing.T, g *impl.DpapiMasterKeyGate, id string, scope impl.KeyScope, owner string) impl.MasterKey {
	t.Helper()
	key, err := g.GenerateKey(id, scope, owner)
	if err != nil {
		t.Fatalf("GenerateKey(%q, %q, %q) failed: %v", id, scope, owner, err)
	}
	return key
}

func mustRotate(t *testing.T, g *impl.DpapiMasterKeyGate, id string, scope impl.KeyScope, owner string) impl.MasterKey {
	t.Helper()
	key, err := g.Rotate(id, scope, owner)
	if err != nil {
		t.Fatalf("Rotate(%q, %q, %q) failed: %v", id, scope, owner, err)
	}
	return key
}

func mustEncrypt(t *testing.T, g *impl.DpapiMasterKeyGate, plain string, scope impl.KeyScope, owner string) impl.CipherEntry {
	t.Helper()
	header, ciphertext, err := g.Encrypt(plain, scope, owner)
	if err != nil {
		t.Fatalf("Encrypt(%q) failed: %v", plain, err)
	}
	return impl.CipherEntry{Header: header, Ciphertext: ciphertext}
}

func TestGenerateKeyValidatesScopeAndOwner(t *testing.T) {
	g := defaultKeyGate()
	if _, err := g.GenerateKey("", impl.ScopeUser, userAlice); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty key id error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.GenerateKey("k1", impl.KeyScope("tenant"), userAlice); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("unknown scope error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.GenerateKey("k1", impl.ScopeUser, ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("user scope without owner error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.GenerateKey("k1", impl.ScopeMachine, userAlice); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("machine scope with owner error = %v, want ErrInvalidRequest", err)
	}
	key := mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	if !key.Preferred || key.Historical || key.Generation != 1 || key.References != 0 {
		t.Fatalf("key = %+v, want the first preferred generation 1 key", key)
	}
	if _, err := g.GenerateKey("k1", impl.ScopeUser, userAlice); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate key id error = %v, want ErrKeyExists", err)
	}
	if _, err := g.GenerateKey("k2", impl.ScopeUser, userAlice); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("second generate for the same owner error = %v, want ErrKeyExists", err)
	}
	machineKey := mustGenerate(t, g, "m1", impl.ScopeMachine, "")
	if !machineKey.Preferred || machineKey.MachineID != machineID {
		t.Fatalf("machine key = %+v, want a preferred key bound to %q", machineKey, machineID)
	}
	if stats := g.Stats(); stats.Keys != 2 || stats.Preferred != 2 {
		t.Fatalf("stats = %+v, want two keys and two preferred entries", stats)
	}
}

func TestRotateMovesPreferredToHistory(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	rotated := mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	if !rotated.Preferred || rotated.Historical || rotated.Generation != 2 {
		t.Fatalf("rotated key = %+v, want the new preferred generation 2 key", rotated)
	}
	old, ok := g.Key("k1")
	if !ok || old.Preferred || !old.Historical || old.RetainUntil != 100 {
		t.Fatalf("old key = %+v/%v, want it moved to history until tick 100", old, ok)
	}
	preferred, ok := g.PreferredKey(impl.ScopeUser, userAlice)
	if !ok || preferred.ID != "k2" {
		t.Fatalf("PreferredKey = %+v/%v, want k2", preferred, ok)
	}
	keys := g.Keys(impl.ScopeUser, userAlice)
	if len(keys) != 2 || keys[0].ID != "k1" || keys[1].ID != "k2" {
		t.Fatalf("Keys = %+v, want generation order k1 then k2", keys)
	}
	if _, err := g.Rotate("k2", impl.ScopeUser, userAlice); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("rotate onto an existing id error = %v, want ErrKeyExists", err)
	}
	machine := mustRotate(t, g, "m1", impl.ScopeMachine, "")
	if !machine.Preferred || machine.Generation != 1 {
		t.Fatalf("first machine rotation = %+v, want a preferred generation 1 key", machine)
	}
}

func TestEncryptWritesPreferredKeyHeader(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	entry := mustEncrypt(t, g, "top-secret", impl.ScopeUser, userAlice)
	if entry.Header.KeyID != "k1" || entry.Header.Scope != impl.ScopeUser || entry.Header.Algorithm != impl.CipherAlgorithm {
		t.Fatalf("header = %+v, want the preferred user key and the supported algorithm", entry.Header)
	}
	if entry.Ciphertext == "" || entry.Header.Checksum == "" {
		t.Fatalf("entry = %+v, want a ciphertext and a checksum", entry)
	}
	key, _ := g.Key("k1")
	if key.References != 1 {
		t.Fatalf("key references = %d, want 1 after one encryption", key.References)
	}
	if stats := g.Stats(); stats.Encryptions != 1 {
		t.Fatalf("stats = %+v, want one encryption", stats)
	}
}

func TestDecryptHistoricalKeyStillWorks(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	old := mustEncrypt(t, g, "old-data", impl.ScopeUser, userAlice)
	mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	fresh := mustEncrypt(t, g, "new-data", impl.ScopeUser, userAlice)
	if fresh.Header.KeyID != "k2" {
		t.Fatalf("fresh header = %+v, want the new preferred key", fresh.Header)
	}
	plain, err := g.Decrypt(old.Header, old.Ciphertext, impl.DecryptContext{User: userAlice})
	if err != nil || plain != "old-data" {
		t.Fatalf("Decrypt(old) = %q/%v, want old-data", plain, err)
	}
	if stats := g.Stats(); stats.HistoricalHits != 1 {
		t.Fatalf("stats = %+v, want one historical hit", stats)
	}
	plain, err = g.Decrypt(fresh.Header, fresh.Ciphertext, impl.DecryptContext{User: userAlice})
	if err != nil || plain != "new-data" {
		t.Fatalf("Decrypt(fresh) = %q/%v, want new-data", plain, err)
	}
	if stats := g.Stats(); stats.Decryptions != 2 || stats.HistoricalHits != 1 {
		t.Fatalf("stats = %+v, want two decryptions and one historical hit", stats)
	}
}

func TestUserScopeRequiresMatchingLogin(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	entry := mustEncrypt(t, g, "private", impl.ScopeUser, userAlice)
	if _, err := g.Decrypt(entry.Header, entry.Ciphertext, impl.DecryptContext{User: userBob}); !errors.Is(err, impl.ErrScopeMismatch) {
		t.Fatalf("decrypt under another user error = %v, want ErrScopeMismatch", err)
	}
	if _, err := g.Decrypt(entry.Header, entry.Ciphertext, impl.DecryptContext{}); !errors.Is(err, impl.ErrScopeMismatch) {
		t.Fatalf("decrypt without a login error = %v, want ErrScopeMismatch", err)
	}
	plain, err := g.Decrypt(entry.Header, entry.Ciphertext, impl.DecryptContext{User: userAlice})
	if err != nil || plain != "private" {
		t.Fatalf("Decrypt under the owner = %q/%v, want private", plain, err)
	}
	if stats := g.Stats(); stats.ScopeRejects != 2 {
		t.Fatalf("stats = %+v, want two scope rejects", stats)
	}
}

func TestMachineScopeRejectsOtherMachine(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "m1", impl.ScopeMachine, "")
	entry := mustEncrypt(t, g, "service-data", impl.ScopeMachine, "")
	plain, err := g.Decrypt(entry.Header, entry.Ciphertext, impl.DecryptContext{MachineID: machineID})
	if err != nil || plain != "service-data" {
		t.Fatalf("Decrypt on the owning machine = %q/%v, want service-data", plain, err)
	}
	if _, err := g.Decrypt(entry.Header, entry.Ciphertext, impl.DecryptContext{MachineID: "machine-2"}); !errors.Is(err, impl.ErrScopeMismatch) {
		t.Fatalf("decrypt on another machine error = %v, want ErrScopeMismatch", err)
	}
	if _, err := g.Decrypt(entry.Header, entry.Ciphertext, impl.DecryptContext{}); !errors.Is(err, impl.ErrScopeMismatch) {
		t.Fatalf("decrypt without a machine id error = %v, want ErrScopeMismatch", err)
	}
	if stats := g.Stats(); stats.ScopeRejects != 2 {
		t.Fatalf("stats = %+v, want two scope rejects", stats)
	}
}

func TestDecryptRejectsUnknownRemovedAndAlgorithm(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	entry := mustEncrypt(t, g, "payload", impl.ScopeUser, userAlice)
	if _, err := g.Decrypt(impl.CipherHeader{KeyID: "missing", Scope: impl.ScopeUser, Algorithm: impl.CipherAlgorithm, Checksum: entry.Header.Checksum}, entry.Ciphertext, impl.DecryptContext{User: userAlice}); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("decrypt with an unknown key error = %v, want ErrKeyNotFound", err)
	}
	unsupported := entry.Header
	unsupported.Algorithm = "other-algorithm"
	if _, err := g.Decrypt(unsupported, entry.Ciphertext, impl.DecryptContext{User: userAlice}); !errors.Is(err, impl.ErrAlgorithmUnsupported) {
		t.Fatalf("decrypt with an unsupported algorithm error = %v, want ErrAlgorithmUnsupported", err)
	}
	mismatched := entry.Header
	mismatched.Scope = impl.ScopeMachine
	if _, err := g.Decrypt(mismatched, entry.Ciphertext, impl.DecryptContext{User: userAlice}); !errors.Is(err, impl.ErrScopeMismatch) {
		t.Fatalf("decrypt with a mismatched header scope error = %v, want ErrScopeMismatch", err)
	}
	removedGate := defaultKeyGate()
	mustGenerate(t, removedGate, "r1", impl.ScopeUser, userAlice)
	mustRotate(t, removedGate, "r2", impl.ScopeUser, userAlice)
	if err := removedGate.RetireKey("r1"); err != nil {
		t.Fatalf("RetireKey failed: %v", err)
	}
	if _, err := removedGate.Decrypt(impl.CipherHeader{KeyID: "r1", Scope: impl.ScopeUser, Algorithm: impl.CipherAlgorithm, Checksum: "checksum"}, "ciphertext", impl.DecryptContext{User: userAlice}); !errors.Is(err, impl.ErrKeyRemoved) {
		t.Fatalf("decrypt with a removed key error = %v, want ErrKeyRemoved", err)
	}
}

func TestIntegrityRejectsTamperedCiphertext(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	entry := mustEncrypt(t, g, "sensitive", impl.ScopeUser, userAlice)
	if _, err := g.Decrypt(entry.Header, entry.Ciphertext+"x", impl.DecryptContext{User: userAlice}); !errors.Is(err, impl.ErrIntegrity) {
		t.Fatalf("tampered ciphertext error = %v, want ErrIntegrity", err)
	}
	tampered := entry.Header
	tampered.Checksum = "deadbeef"
	if _, err := g.Decrypt(tampered, entry.Ciphertext, impl.DecryptContext{User: userAlice}); !errors.Is(err, impl.ErrIntegrity) {
		t.Fatalf("tampered checksum error = %v, want ErrIntegrity", err)
	}
	if stats := g.Stats(); stats.IntegrityRejects != 2 {
		t.Fatalf("stats = %+v, want two integrity rejects", stats)
	}
}

func TestKeyBudgetPerScope(t *testing.T) {
	g := impl.NewDpapiMasterKeyGate(impl.KeyConfig{MaxKeysPerScope: 2, RetainTicks: 10, MaxBatch: 4, MachineID: machineID})
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	if _, err := g.Rotate("k3", impl.ScopeUser, userAlice); !errors.Is(err, impl.ErrKeyBudget) {
		t.Fatalf("rotation over the key budget error = %v, want ErrKeyBudget", err)
	}
	if stats := g.Stats(); stats.BudgetRejects != 1 || stats.Keys != 2 {
		t.Fatalf("stats = %+v, want one budget reject and two keys", stats)
	}
	if err := g.AdvanceTo(10); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	removed, err := g.RemoveExpired()
	if err != nil || removed != 1 {
		t.Fatalf("RemoveExpired = %d/%v, want one removed key", removed, err)
	}
	rotated := mustRotate(t, g, "k3", impl.ScopeUser, userAlice)
	if !rotated.Preferred || rotated.Generation != 3 {
		t.Fatalf("rotation after pruning = %+v, want preferred generation 3", rotated)
	}
}

func TestRemoveExpiredDelaysReferencedKey(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	entry := mustEncrypt(t, g, "still-encrypted", impl.ScopeUser, userAlice)
	mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	if err := g.AdvanceTo(100); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	removed, err := g.RemoveExpired()
	if err != nil || removed != 0 {
		t.Fatalf("RemoveExpired = %d/%v, want a delayed removal", removed, err)
	}
	key, _ := g.Key("k1")
	if key.Removed || key.RetainUntil != 200 {
		t.Fatalf("key = %+v, want it kept until tick 200", key)
	}
	if stats := g.Stats(); stats.DelayedRemovals != 1 {
		t.Fatalf("stats = %+v, want one delayed removal", stats)
	}
	if err := g.RetireKey("k1"); !errors.Is(err, impl.ErrKeyReferenced) {
		t.Fatalf("retire of a referenced key error = %v, want ErrKeyReferenced", err)
	}
	if _, err := g.MigrateBatch([]impl.CipherEntry{entry}, impl.ScopeUser, userAlice); err != nil {
		t.Fatalf("MigrateBatch failed: %v", err)
	}
	if err := g.RetireKey("k1"); err != nil {
		t.Fatalf("retire after migration failed: %v", err)
	}
	key, _ = g.Key("k1")
	if !key.Removed {
		t.Fatalf("key = %+v, want it removed after migration", key)
	}
}

func TestRemoveExpiredRemovesUnreferencedKey(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	if err := g.AdvanceTo(99); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if removed, err := g.RemoveExpired(); err != nil || removed != 0 {
		t.Fatalf("RemoveExpired before expiry = %d/%v, want 0", removed, err)
	}
	if err := g.AdvanceTo(100); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	removed, err := g.RemoveExpired()
	if err != nil || removed != 1 {
		t.Fatalf("RemoveExpired at expiry = %d/%v, want one removed key", removed, err)
	}
	key, ok := g.Key("k1")
	if !ok || !key.Removed || key.Historical || key.Preferred {
		t.Fatalf("key = %+v/%v, want a removed historical key", key, ok)
	}
	if stats := g.Stats(); stats.Removed != 1 {
		t.Fatalf("stats = %+v, want one removed key", stats)
	}
}

func TestRetireKeyRejectsPreferred(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	if err := g.RetireKey("k2"); !errors.Is(err, impl.ErrKeyPreferred) {
		t.Fatalf("retire of the preferred key error = %v, want ErrKeyPreferred", err)
	}
	if err := g.RetireKey("k1"); err != nil {
		t.Fatalf("retire of an unreferenced historical key failed: %v", err)
	}
	key, _ := g.Key("k1")
	if !key.Removed || key.RemovedTick != 0 {
		t.Fatalf("key = %+v, want it removed at tick 0", key)
	}
	if err := g.RetireKey("k1"); !errors.Is(err, impl.ErrKeyRemoved) {
		t.Fatalf("second retire error = %v, want ErrKeyRemoved", err)
	}
	if err := g.RetireKey("missing"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("retire of an unknown key error = %v, want ErrKeyNotFound", err)
	}
	if stats := g.Stats(); stats.Retired != 1 {
		t.Fatalf("stats = %+v, want one retired key", stats)
	}
}

func TestMigrateBatchMovesHeadersAndRespectsBudget(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	entry := mustEncrypt(t, g, "legacy", impl.ScopeUser, userAlice)
	mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	migrated, err := g.MigrateBatch([]impl.CipherEntry{entry}, impl.ScopeUser, userAlice)
	if err != nil {
		t.Fatalf("MigrateBatch failed: %v", err)
	}
	if len(migrated) != 1 || migrated[0].Header.KeyID != "k2" || migrated[0].Ciphertext != entry.Ciphertext {
		t.Fatalf("migrated = %+v, want the same ciphertext under k2", migrated)
	}
	plain, err := g.Decrypt(migrated[0].Header, migrated[0].Ciphertext, impl.DecryptContext{User: userAlice})
	if err != nil || plain != "legacy" {
		t.Fatalf("Decrypt after migration = %q/%v, want legacy", plain, err)
	}
	k1, _ := g.Key("k1")
	k2, _ := g.Key("k2")
	if k1.References != 0 || k2.References != 1 {
		t.Fatalf("references k1=%d k2=%d, want the reference moved", k1.References, k2.References)
	}
	if stats := g.Stats(); stats.Migrations != 1 || stats.MigratedHeaders != 1 {
		t.Fatalf("stats = %+v, want one migration", stats)
	}

	limited := impl.NewDpapiMasterKeyGate(impl.KeyConfig{MaxKeysPerScope: 8, RetainTicks: 100, MaxBatch: 1, MachineID: machineID})
	mustGenerate(t, limited, "k1", impl.ScopeUser, userAlice)
	first := mustEncrypt(t, limited, "one", impl.ScopeUser, userAlice)
	second := mustEncrypt(t, limited, "two", impl.ScopeUser, userAlice)
	if _, err := limited.MigrateBatch([]impl.CipherEntry{first, second}, impl.ScopeUser, userAlice); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("over-budget migration error = %v, want ErrBatchBudget", err)
	}
	key, _ := limited.Key("k1")
	if key.References != 2 {
		t.Fatalf("references after rejected migration = %d, want the batch rejected atomically", key.References)
	}
	badScope := second
	badScope.Header.Scope = impl.ScopeMachine
	if _, err := limited.MigrateBatch([]impl.CipherEntry{badScope}, impl.ScopeUser, userAlice); !errors.Is(err, impl.ErrScopeMismatch) {
		t.Fatalf("migration of a foreign-scope header error = %v, want ErrScopeMismatch", err)
	}
	if stats := limited.Stats(); stats.MigratedHeaders != 0 {
		t.Fatalf("stats = %+v, want no migrated headers", stats)
	}
}

func TestSnapshotRestorePreservesKeysAndRemoved(t *testing.T) {
	g := defaultKeyGate()
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	old := mustEncrypt(t, g, "old", impl.ScopeUser, userAlice)
	mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	mustEncrypt(t, g, "new", impl.ScopeUser, userAlice)
	mustGenerate(t, g, "m1", impl.ScopeMachine, "")
	mustEncrypt(t, g, "machine", impl.ScopeMachine, "")
	mustGenerate(t, g, "r1", impl.ScopeUser, userBob)
	mustRotate(t, g, "r2", impl.ScopeUser, userBob)
	if err := g.AdvanceTo(100); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if removed, err := g.RemoveExpired(); err != nil || removed != 1 {
		t.Fatalf("RemoveExpired = %d/%v, want the unreferenced bob key removed", removed, err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDpapiMasterKeyGate(impl.KeyConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != g.Config() || restored.Stats() != g.Stats() {
		t.Fatalf("restored cfg %+v stats %+v, want %+v and %+v", restored.Config(), restored.Stats(), g.Config(), g.Stats())
	}
	removedKey, ok := restored.Key("r1")
	if !ok || !removedKey.Removed {
		t.Fatalf("restored removed key = %+v/%v, want it still removed", removedKey, ok)
	}
	if err := restored.RetireKey("r1"); !errors.Is(err, impl.ErrKeyRemoved) {
		t.Fatalf("retire of the restored removed key error = %v, want ErrKeyRemoved", err)
	}
	k1, _ := restored.Key("k1")
	if !k1.Historical || k1.References != 1 || k1.RetainUntil != 200 {
		t.Fatalf("restored k1 = %+v, want the delayed historical key", k1)
	}
	plain, err := restored.Decrypt(old.Header, old.Ciphertext, impl.DecryptContext{User: userAlice})
	if err != nil || plain != "old" {
		t.Fatalf("Decrypt after restore = %q/%v, want old", plain, err)
	}
	before := restored.Stats()
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("not a key snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if after := restored.Stats(); after != before {
		t.Fatalf("stats after failed restore = %+v, want %+v", after, before)
	}
}

func TestConcurrentRotateKeepsSinglePreferred(t *testing.T) {
	g := impl.NewDpapiMasterKeyGate(impl.KeyConfig{MaxKeysPerScope: 16, RetainTicks: 100, MaxBatch: 4, MachineID: machineID})
	mustGenerate(t, g, "k0", impl.ScopeUser, userAlice)
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, err := g.Rotate(rotationName(n), impl.ScopeUser, userAlice)
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Rotate failed: %v", err)
		}
	}
	keys := g.Keys(impl.ScopeUser, userAlice)
	if len(keys) != workers+1 {
		t.Fatalf("len(Keys) = %d, want %d", len(keys), workers+1)
	}
	preferred := 0
	generations := make(map[int]bool, len(keys))
	for _, key := range keys {
		if key.Preferred {
			preferred++
		}
		if generations[key.Generation] {
			t.Fatalf("duplicate generation %d in %+v", key.Generation, keys)
		}
		generations[key.Generation] = true
	}
	if preferred != 1 {
		t.Fatalf("preferred keys = %d, want exactly 1", preferred)
	}
	if stats := g.Stats(); stats.Preferred != 1 || stats.Keys != workers+1 {
		t.Fatalf("stats = %+v, want one preferred key out of %d", stats, workers+1)
	}
}

func rotationName(n int) string {
	const digits = "0123456789"
	if n < 10 {
		return "r" + digits[n:n+1]
	}
	return "r" + digits[n/10:n/10+1] + digits[n%10:n%10+1]
}
