package task

import (
	"bytes"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-sys-07"
)

func TestFourPrivateOperationsPerAuthentication(t *testing.T) {
	cfg := basePolicy()
	cfg.AuthWindowTicks = 8
	cfg.UsesPerAuth = 4
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", 100)
	mustAuth(t, g, "key-a", 100)

	for tick := uint64(100); tick < 104; tick++ {
		if tick%2 == 0 {
			mustSign(t, g, "key-a", tick)
		} else {
			plaintext, err := g.Decrypt("key-a", tick, []byte("ciphertext"))
			if err != nil || !bytes.Equal(plaintext, []byte("ciphertext")) {
				t.Fatalf("decrypt at tick %d = %q, %v", tick, plaintext, err)
			}
		}
	}
	if rec := mustKey(t, g, "key-a"); rec.TotalUses != 4 || rec.UsesLeft != 0 {
		t.Fatalf("key after four operations = %+v, want four uses consumed", rec)
	}
	if _, err := g.Sign("key-a", 104, []byte("payload")); !errors.Is(err, impl.ErrAuthRequired) {
		t.Fatalf("fifth operation error = %v, want ErrAuthRequired", err)
	}
}

func TestInvalidBoundariesNeverAllowPrivateOperations(t *testing.T) {
	t.Run("window expiry", func(t *testing.T) {
		cfg := basePolicy()
		cfg.AuthWindowTicks = 5
		cfg.UsesPerAuth = 10
		g := impl.NewKeystoreAuthBoundKeyGate(cfg)
		mustGenerate(t, g, "key-a", "screen-a", 0)
		mustAuth(t, g, "key-a", 0)

		allowed := 0
		for i := 0; i < 100; i++ {
			if _, err := g.Sign("key-a", 5, []byte("payload")); err == nil {
				allowed++
			}
			if _, err := g.Decrypt("key-a", 5, []byte("ciphertext")); err == nil {
				allowed++
			}
		}
		if allowed != 0 {
			t.Fatalf("expired window permitted %d private operations, want 0", allowed)
		}
	})

	t.Run("uses exhausted", func(t *testing.T) {
		cfg := basePolicy()
		cfg.UsesPerAuth = 2
		cfg.AuthWindowTicks = 100
		g := impl.NewKeystoreAuthBoundKeyGate(cfg)
		mustGenerate(t, g, "key-a", "screen-a", 10)
		mustAuth(t, g, "key-a", 10)
		mustSign(t, g, "key-a", 10)
		mustSign(t, g, "key-a", 10)

		allowed := 0
		for i := 0; i < 100; i++ {
			if _, err := g.Sign("key-a", 10, []byte("payload")); err == nil {
				allowed++
			}
			if _, err := g.Decrypt("key-a", 10, []byte("ciphertext")); err == nil {
				allowed++
			}
		}
		if allowed != 0 {
			t.Fatalf("exhausted key permitted %d private operations, want 0", allowed)
		}
	})

	t.Run("lock screen reset", func(t *testing.T) {
		g := newGate()
		mustGenerate(t, g, "key-a", "screen-a", 1)
		mustAuth(t, g, "key-a", 2)
		if removed := g.RemoveLockScreen("screen-a", 3); removed != 1 {
			t.Fatalf("reset removed %d keys, want 1", removed)
		}

		allowed := 0
		for i := 0; i < 100; i++ {
			if _, err := g.Sign("key-a", 3, []byte("payload")); err == nil {
				allowed++
			}
			if _, err := g.Decrypt("key-a", 3, []byte("ciphertext")); err == nil {
				allowed++
			}
		}
		if allowed != 0 {
			t.Fatalf("reset key permitted %d private operations, want 0", allowed)
		}
	})
}

func TestConcurrentOperationsConsumeExactlyTheBudget(t *testing.T) {
	cfg := basePolicy()
	cfg.AuthWindowTicks = 100
	cfg.UsesPerAuth = 4
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", 10)
	mustAuth(t, g, "key-a", 10)

	const workers = 64
	var allowed atomic.Int64
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			<-start
			var err error
			if i%2 == 0 {
				_, err = g.Sign("key-a", 11, []byte("payload"))
			} else {
				_, err = g.Decrypt("key-a", 11, []byte("ciphertext"))
			}
			if err == nil {
				allowed.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if got := allowed.Load(); got != 4 {
		t.Fatalf("concurrent private operations allowed = %d, want exactly 4", got)
	}
	rec := mustKey(t, g, "key-a")
	if rec.TotalUses != 4 || rec.UsesLeft != 0 || rec.Status != impl.KeyNeedsAuth {
		t.Fatalf("record after concurrent operations = %+v", rec)
	}
}

func TestFailureCountSurvivesRestoreAndStillLocks(t *testing.T) {
	cfg := basePolicy()
	cfg.FailureThreshold = 3
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", 10)
	mustAuth(t, g, "key-a", 11)
	for i := 0; i < 2; i++ {
		if err := g.Authenticate("key-a", uint64(12+i), false); !errors.Is(err, impl.ErrAuthFailed) {
			t.Fatalf("failure %d error = %v", i+1, err)
		}
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restarted := impl.NewKeystoreAuthBoundKeyGate(cfg)
	if err := restarted.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if rec := mustKey(t, restarted, "key-a"); rec.FailedAuth != 2 {
		t.Fatalf("restored failure count = %d, want 2", rec.FailedAuth)
	}
	if err := restarted.Authenticate("key-a", 14, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("threshold failure after restart error = %v", err)
	}
	if _, err := restarted.Sign("key-a", 15, []byte("payload")); !errors.Is(err, impl.ErrKeyLocked) {
		t.Fatalf("post-restart sign error = %v, want ErrKeyLocked", err)
	}
}

func TestConcurrentSnapshotAndRestoreIsAtomic(t *testing.T) {
	cfg := basePolicy()
	cfg.AuthWindowTicks = 100
	cfg.UsesPerAuth = 50
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", 1)
	mustAuth(t, g, "key-a", 2)
	base, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				switch i % 4 {
				case 0:
					_, _ = g.Snapshot()
				case 1:
					_ = g.Restore(base)
				case 2:
					_, _ = g.Sign("key-a", 3, []byte("payload"))
				case 3:
					_, _ = g.Key("key-a")
					_ = g.Policy()
					_ = g.Stats()
				}
			}
		}(i)
	}
	for i := 0; i < 2000; i++ {
		if _, err := g.Sign("key-a", 3, []byte("payload")); err != nil && !errors.Is(err, impl.ErrAuthRequired) {
			t.Fatalf("sign during restore loop error = %v", err)
		}
	}
	close(stop)
	wg.Wait()
}

func TestTickBoundariesDoNotPanicOrWrap(t *testing.T) {
	cfg := basePolicy()
	cfg.AuthWindowTicks = 10
	cfg.UsesPerAuth = 4
	g := impl.NewKeystoreAuthBoundKeyGate(cfg)
	mustGenerate(t, g, "key-a", "screen-a", math.MaxUint64-1)
	mustAuth(t, g, "key-a", math.MaxUint64-1)
	if _, err := g.Sign("key-a", math.MaxUint64, []byte("payload")); err != nil {
		t.Fatalf("sign across uint64 top error = %v", err)
	}
	if _, err := g.Sign("key-a", math.MaxUint64-2, []byte("payload")); !errors.Is(err, impl.ErrAuthRequired) {
		t.Fatalf("backward tick error = %v, want ErrAuthRequired", err)
	}
	if _, err := g.Sign("", math.MaxUint64, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank alias error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.Sign("missing", math.MaxUint64, nil); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("missing alias error = %v, want ErrKeyNotFound", err)
	}

	locked := impl.NewKeystoreAuthBoundKeyGate(basePolicy())
	mustGenerate(t, locked, "key-a", "screen-a", math.MaxUint64-1)
	mustAuth(t, locked, "key-a", math.MaxUint64-1)
	for i := 0; i < int(basePolicy().FailureThreshold); i++ {
		if err := locked.Authenticate("key-a", math.MaxUint64-1, false); !errors.Is(err, impl.ErrAuthFailed) {
			t.Fatalf("failure at top tick error = %v", err)
		}
	}
	if remain := locked.LockRemaining("key-a", math.MaxUint64); remain == 0 {
		t.Fatalf("saturated lock reported a zero wait before expiry")
	}
	data, err := locked.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewKeystoreAuthBoundKeyGate(basePolicy())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if remain := restored.LockRemaining("key-a", math.MaxUint64); remain == 0 {
		t.Fatalf("restored saturated lock reported a zero wait")
	}
	if _, err := restored.Sign("key-a", math.MaxUint64, []byte("payload")); !errors.Is(err, impl.ErrKeyLocked) {
		t.Fatalf("restored saturated lock sign error = %v, want ErrKeyLocked", err)
	}

	exact := impl.NewKeystoreAuthBoundKeyGate(impl.KeyPolicy{
		AuthWindowTicks:  1,
		UsesPerAuth:      1,
		FailureThreshold: 1,
		BaseLockoutTicks: 10,
		MaxLockoutTicks:  10,
		MaxKeys:          1,
	})
	mustGenerate(t, exact, "key-a", "screen-a", math.MaxUint64-10)
	mustAuth(t, exact, "key-a", math.MaxUint64-10)
	if err := exact.Authenticate("key-a", math.MaxUint64-10, false); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("exact-deadline failure error = %v", err)
	}
	if _, err := exact.Sign("key-a", math.MaxUint64-1, []byte("payload")); !errors.Is(err, impl.ErrKeyLocked) {
		t.Fatalf("sign before exact deadline error = %v, want ErrKeyLocked", err)
	}
	if _, err := exact.Sign("key-a", math.MaxUint64, []byte("payload")); !errors.Is(err, impl.ErrAuthRequired) {
		t.Fatalf("sign at exact deadline error = %v, want ErrAuthRequired", err)
	}
}
