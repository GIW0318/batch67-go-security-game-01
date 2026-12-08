package task

import (
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-sys-05"
)

func acceptanceEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("GSB_ACCEPTANCE") != "1" {
		t.Skip("set GSB_ACCEPTANCE=1 to run runtime acceptance workloads")
	}
}

func acceptanceGate(maxKeys int) *impl.DpapiMasterKeyGate {
	return impl.NewDpapiMasterKeyGate(impl.KeyConfig{
		MaxKeysPerScope: maxKeys,
		RetainTicks:     100,
		MaxBatch:        8,
		MachineID:       machineID,
	})
}

func acceptanceDecryptOK(g *impl.DpapiMasterKeyGate, entry impl.CipherEntry, ctx impl.DecryptContext, want string) bool {
	plain, err := g.Decrypt(entry.Header, entry.Ciphertext, ctx)
	return err == nil && plain == want
}

func acceptanceDecryptRejected(g *impl.DpapiMasterKeyGate, entry impl.CipherEntry, ctx impl.DecryptContext) bool {
	_, err := g.Decrypt(entry.Header, entry.Ciphertext, ctx)
	return err != nil
}

func TestAcceptanceMixedDecrypt500K(t *testing.T) {
	acceptanceEnabled(t)
	g := acceptanceGate(32)
	mustGenerate(t, g, "u0", impl.ScopeUser, userAlice)
	mustGenerate(t, g, "m0", impl.ScopeMachine, "")

	userEntries := make([]impl.CipherEntry, 0, 24)
	machineEntries := make([]impl.CipherEntry, 0, 24)
	userPlain := make([]string, 0, 24)
	machinePlain := make([]string, 0, 24)
	for i := 0; i < 24; i++ {
		userPlain = append(userPlain, fmt.Sprintf("user-%d", i))
		machinePlain = append(machinePlain, fmt.Sprintf("machine-%d", i))
		userEntries = append(userEntries, acceptanceEncryptEntry(t, g, userPlain[i], impl.ScopeUser, userAlice))
		machineEntries = append(machineEntries, acceptanceEncryptEntry(t, g, machinePlain[i], impl.ScopeMachine, ""))
		mustRotate(t, g, fmt.Sprintf("u%d", i+1), impl.ScopeUser, userAlice)
		mustRotate(t, g, fmt.Sprintf("m%d", i+1), impl.ScopeMachine, "")
	}

	const iterations = 500000
	var validOK, unauthorizedAllowed, scopeRejected int64
	var expectedValid, expectedRejected int64
	for i := 0; i < iterations; i++ {
		uIndex := i % len(userEntries)
		mIndex := i % len(machineEntries)
		u := userEntries[uIndex]
		m := machineEntries[mIndex]
		switch i % 6 {
		case 0, 1:
			expectedValid++
			if acceptanceDecryptOK(g, u, impl.DecryptContext{User: userAlice}, userPlain[uIndex]) {
				atomic.AddInt64(&validOK, 1)
			}
		case 2:
			expectedRejected++
			if acceptanceDecryptRejected(g, u, impl.DecryptContext{User: userBob}) {
				atomic.AddInt64(&scopeRejected, 1)
			} else {
				atomic.AddInt64(&unauthorizedAllowed, 1)
			}
		case 3:
			expectedValid++
			if acceptanceDecryptOK(g, m, impl.DecryptContext{MachineID: machineID}, machinePlain[mIndex]) {
				atomic.AddInt64(&validOK, 1)
			}
		case 4:
			expectedRejected++
			if acceptanceDecryptRejected(g, m, impl.DecryptContext{MachineID: "machine-2"}) {
				atomic.AddInt64(&scopeRejected, 1)
			} else {
				atomic.AddInt64(&unauthorizedAllowed, 1)
			}
		case 5:
			expectedRejected++
			// A service account must not inherit a user's login scope.
			if acceptanceDecryptRejected(g, u, impl.DecryptContext{User: "service"}) {
				atomic.AddInt64(&scopeRejected, 1)
			} else {
				atomic.AddInt64(&unauthorizedAllowed, 1)
			}
		}
	}

	stats := g.Stats()
	if unauthorizedAllowed != 0 {
		t.Fatalf("unauthorized decrypts allowed = %d", unauthorizedAllowed)
	}
	if validOK != expectedValid {
		t.Fatalf("valid historical decrypts = %d, want %d", validOK, expectedValid)
	}
	if scopeRejected != expectedRejected {
		t.Fatalf("cross-scope rejects = %d, want %d", scopeRejected, expectedRejected)
	}
	if stats.ScopeRejects < int(expectedRejected) || stats.Decryptions < int(expectedValid) {
		t.Fatalf("stats do not account for mixed run: %+v", stats)
	}
	t.Logf("mixed decrypts=%d valid=%d scope-rejected=%d unauthorized=%d historicalHits=%d",
		iterations, validOK, scopeRejected, unauthorizedAllowed, stats.HistoricalHits)
}

func acceptanceEncryptEntry(t *testing.T, g *impl.DpapiMasterKeyGate, plain string, scope impl.KeyScope, owner string) impl.CipherEntry {
	t.Helper()
	header, ciphertext, err := g.Encrypt(plain, scope, owner)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	return impl.CipherEntry{Header: header, Ciphertext: ciphertext}
}

func TestAcceptanceRotationBudget200(t *testing.T) {
	acceptanceEnabled(t)
	g := impl.NewDpapiMasterKeyGate(impl.KeyConfig{
		MaxKeysPerScope: 4,
		RetainTicks:     1,
		MaxBatch:        4,
		MachineID:       machineID,
	})
	mustGenerate(t, g, "k0", impl.ScopeUser, userAlice)
	for i := 1; i <= 200; i++ {
		if err := g.AdvanceTo(int64(i)); err != nil {
			t.Fatalf("AdvanceTo(%d): %v", i, err)
		}
		if _, err := g.RemoveExpired(); err != nil {
			t.Fatalf("RemoveExpired at %d: %v", i, err)
		}
		mustRotate(t, g, fmt.Sprintf("k%d", i), impl.ScopeUser, userAlice)
		keys := g.Keys(impl.ScopeUser, userAlice)
		if len(keys) > 4 {
			t.Fatalf("rotation %d active keys=%d, over budget", i, len(keys))
		}
		if stats := g.Stats(); stats.Keys > 4 {
			t.Fatalf("rotation %d stats.Keys=%d, over budget", i, stats.Keys)
		}
	}

	entry := acceptanceEncryptEntry(t, g, "batch-check", impl.ScopeUser, userAlice)
	more := []impl.CipherEntry{entry, entry, entry, entry, entry}
	if _, err := g.MigrateBatch(more, impl.ScopeUser, userAlice); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("five-entry migration error = %v, want ErrBatchBudget", err)
	}
	t.Logf("rotations=200 activeKeys=%d generations=%d", len(g.Keys(impl.ScopeUser, userAlice)), 201)
}

func TestAcceptanceConcurrentOnlineStability(t *testing.T) {
	acceptanceEnabled(t)
	g := acceptanceGate(64)
	mustGenerate(t, g, "u0", impl.ScopeUser, userAlice)
	mustGenerate(t, g, "m0", impl.ScopeMachine, "")
	base := acceptanceEncryptEntry(t, g, "baseline", impl.ScopeUser, userAlice)
	goroutinesBefore := runtime.NumGoroutine()

	var wg sync.WaitGroup
	var unauthorized int64
	var unexpected int64
	const workers = 32
	const rounds = 4000
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := 0; round < rounds; round++ {
				switch (worker + round) % 6 {
				case 0:
					if _, _, err := g.Encrypt(fmt.Sprintf("w%d-r%d", worker, round), impl.ScopeUser, userAlice); err != nil && !errors.Is(err, impl.ErrKeyBudget) {
						atomic.AddInt64(&unexpected, 1)
					}
				case 1:
					if _, err := g.Decrypt(base.Header, base.Ciphertext, impl.DecryptContext{User: userBob}); err == nil {
						atomic.AddInt64(&unauthorized, 1)
					}
				case 2:
					if _, err := g.Decrypt(base.Header, base.Ciphertext, impl.DecryptContext{User: userAlice}); err != nil {
						atomic.AddInt64(&unexpected, 1)
					}
				case 3:
					_, _ = g.Rotate(fmt.Sprintf("w%d-r%d", worker, round), impl.ScopeUser, userAlice)
				case 4:
					_, _ = g.RemoveExpired()
				case 5:
					if snapshot, err := g.Snapshot(); err != nil {
						atomic.AddInt64(&unexpected, 1)
					} else if err := g.Restore(snapshot); err != nil {
						atomic.AddInt64(&unexpected, 1)
					}
				}
			}
		}(worker)
	}
	wg.Wait()
	time.Sleep(20 * time.Millisecond)
	if goroutinesAfter := runtime.NumGoroutine(); goroutinesAfter > goroutinesBefore+2 {
		t.Fatalf("goroutine leak suspected: before=%d after=%d", goroutinesBefore, goroutinesAfter)
	}
	if unauthorized != 0 || unexpected != 0 {
		t.Fatalf("concurrent run unauthorized=%d unexpected=%d", unauthorized, unexpected)
	}
	t.Logf("concurrent workers=%d rounds=%d stats=%+v", workers, rounds, g.Stats())
}

func TestCopiedCiphertextIsRejectedAcrossInstances(t *testing.T) {
	ownerGate := acceptanceGate(8)
	mustGenerate(t, ownerGate, "u1", impl.ScopeUser, userAlice)
	entry := acceptanceEncryptEntry(t, ownerGate, "copied", impl.ScopeUser, userAlice)

	otherAccount := acceptanceGate(8)
	mustGenerate(t, otherAccount, "u1", impl.ScopeUser, userAlice)
	if plain, err := otherAccount.Decrypt(entry.Header, entry.Ciphertext, impl.DecryptContext{User: userAlice}); err == nil || plain != "" {
		t.Fatalf("cross-instance decrypt unexpectedly succeeded: %q/%v", plain, err)
	}

	machineGate := acceptanceGate(8)
	mustGenerate(t, machineGate, "m1", impl.ScopeMachine, "")
	machineEntry := acceptanceEncryptEntry(t, machineGate, "machine-copied", impl.ScopeMachine, "")
	otherMachine := impl.NewDpapiMasterKeyGate(impl.KeyConfig{
		MaxKeysPerScope: 8,
		RetainTicks:     100,
		MaxBatch:        8,
		MachineID:       "machine-2",
	})
	mustGenerate(t, otherMachine, "m1", impl.ScopeMachine, "")
	if plain, err := otherMachine.Decrypt(machineEntry.Header, machineEntry.Ciphertext, impl.DecryptContext{MachineID: "machine-2"}); err == nil || plain != "" {
		t.Fatalf("cross-machine decrypt unexpectedly succeeded: %q/%v", plain, err)
	}
	if _, err := otherMachine.Decrypt(machineEntry.Header, machineEntry.Ciphertext, impl.DecryptContext{MachineID: machineID}); !errors.Is(err, impl.ErrScopeMismatch) {
		t.Fatalf("foreign machine context error = %v, want ErrScopeMismatch", err)
	}
}

func TestEmptySnapshotAndMaxTickSaturation(t *testing.T) {
	g := acceptanceGate(8)
	payload, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewDpapiMasterKeyGate(impl.KeyConfig{})
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("empty snapshot restore: %v", err)
	}
	if restored.Config() != g.Config() || restored.Stats() != g.Stats() {
		t.Fatalf("empty snapshot mismatch: cfg=%+v/%+v stats=%+v/%+v", restored.Config(), g.Config(), restored.Stats(), g.Stats())
	}

	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	if err := g.AdvanceTo(math.MaxInt64 - 5); err != nil {
		t.Fatal(err)
	}
	mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	old, _ := g.Key("k1")
	if old.RetainUntil != math.MaxInt64 {
		t.Fatalf("retain deadline = %d, want saturation at %d", old.RetainUntil, int64(math.MaxInt64))
	}
	if err := g.AdvanceTo(math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	removed, err := g.RemoveExpired()
	if err != nil || removed != 1 {
		t.Fatalf("expiry at max tick = %d/%v, want 1", removed, err)
	}
}

func TestDuplicateAndEmptyMigrationEdges(t *testing.T) {
	g := acceptanceGate(8)
	mustGenerate(t, g, "k1", impl.ScopeUser, userAlice)
	entry := acceptanceEncryptEntry(t, g, "", impl.ScopeUser, userAlice)
	if plain, err := g.Decrypt(entry.Header, entry.Ciphertext, impl.DecryptContext{User: userAlice}); err != nil || plain != "" {
		t.Fatalf("empty plaintext round trip = %q/%v", plain, err)
	}
	if migrated, err := g.MigrateBatch(nil, impl.ScopeUser, userAlice); err != nil || len(migrated) != 0 {
		t.Fatalf("empty migration = %+v/%v", migrated, err)
	}
	mustRotate(t, g, "k2", impl.ScopeUser, userAlice)
	migrated, err := g.MigrateBatch([]impl.CipherEntry{entry, entry}, impl.ScopeUser, userAlice)
	if err != nil {
		t.Fatalf("duplicate migration failed: %v", err)
	}
	if len(migrated) != 2 || migrated[0].Header.KeyID != "k2" || migrated[1].Header.KeyID != "k2" {
		t.Fatalf("duplicate migration = %+v", migrated)
	}
	k1, _ := g.Key("k1")
	k2, _ := g.Key("k2")
	if k1.References != 0 || k2.References != 1 {
		t.Fatalf("duplicate reference move k1=%d k2=%d, want 0/1", k1.References, k2.References)
	}
	if err := g.AdvanceTo(1); err != nil {
		t.Fatal(err)
	}
	if err := g.AdvanceTo(0); !errors.Is(err, impl.ErrTickRegression) {
		t.Fatalf("tick regression error = %v", err)
	}
}
