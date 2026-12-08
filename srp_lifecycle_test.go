package task

import (
	"errors"
	"fmt"
	"math/big"
	"sync"
	"testing"
	"time"
)

func newLifecycleExchange(t *testing.T, maxPending int) *SrpVerifierExchange {
	t.Helper()
	exchange := NewSrpVerifierExchange(SrpConfig{
		Prime:         "23",
		Generator:     "5",
		ModulusBits:   64,
		MaxHandshakes: 100,
		MaxPending:    maxPending,
	})
	exchange.SetEpoch(1)
	return exchange
}

func lifecyclePublic(t *testing.T, secret int64) string {
	t.Helper()
	return new(big.Int).Exp(big.NewInt(5), big.NewInt(secret), big.NewInt(23)).String()
}

func TestAbortTombstoneDuplicatesAndPruning(t *testing.T) {
	exchange := newLifecycleExchange(t, 4)
	credential, err := exchange.Register("alice", "correct horse")
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	handshake, err := exchange.BeginHandshake("alice", credential.Generation, lifecyclePublic(t, 6), credential.GroupFingerprint)
	if err != nil {
		t.Fatalf("BeginHandshake failed: %v", err)
	}

	if err := exchange.Abort(handshake.ID); err != nil {
		t.Fatalf("first Abort failed: %v", err)
	}
	closedAt, ok := exchange.aborted[handshake.ID]
	if !ok || closedAt.IsZero() {
		t.Fatalf("tombstone = %v/%v, want timestamp", closedAt, ok)
	}
	if err := exchange.Abort(handshake.ID); err != nil {
		t.Fatalf("duplicate Abort within retention failed: %v", err)
	}

	exchange.sweepHandshakesLocked(time.Now().Add(srpAbortTombstoneTTL + time.Second))
	if _, ok := exchange.aborted[handshake.ID]; ok {
		t.Fatal("expired abort tombstone was not pruned")
	}
	if err := exchange.Abort(handshake.ID); !errors.Is(err, ErrHandshakeNotFound) {
		t.Fatalf("Abort after tombstone pruning error = %v, want ErrHandshakeNotFound", err)
	}
}

func TestConcurrentAbortSameHandshakeIsIdempotent(t *testing.T) {
	exchange := newLifecycleExchange(t, 4)
	credential, err := exchange.Register("alice", "correct horse")
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	handshake, err := exchange.BeginHandshake("alice", credential.Generation, lifecyclePublic(t, 6), credential.GroupFingerprint)
	if err != nil {
		t.Fatalf("BeginHandshake failed: %v", err)
	}

	const workers = 32
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- exchange.Abort(handshake.ID)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Abort failed: %v", err)
		}
	}
}

func TestAbortTombstoneQueuePrunesExpiredFrontAndCompacts(t *testing.T) {
	exchange := newLifecycleExchange(t, 4)
	now := time.Now()
	expiredCount := srpAbortQueueCompact + 10

	exchange.mu.Lock()
	for index := 0; index < expiredCount; index++ {
		exchange.addAbortTombstoneLocked(
			fmt.Sprintf("expired-%04d", index),
			now.Add(-srpAbortTombstoneTTL-time.Minute),
		)
	}
	exchange.addAbortTombstoneLocked("current", now)
	exchange.pruneAbortedLocked(now)
	orderLength := len(exchange.abortedOrder)
	head := exchange.abortedHead
	exchange.mu.Unlock()

	if _, ok := exchange.aborted["expired-0000"]; ok {
		t.Fatal("expired queue-front tombstone was not deleted")
	}
	if _, ok := exchange.aborted["current"]; !ok {
		t.Fatal("recent tombstone was incorrectly pruned")
	}
	if head != 0 || orderLength != 1 {
		t.Fatalf("queue after compaction length=%d head=%d, want length=1 head=0", orderLength, head)
	}
}

func TestRetiredGenerationSurvivesInFlightAndPrunesAfterAbort(t *testing.T) {
	exchange := newLifecycleExchange(t, 4)
	first, err := exchange.Register("alice", "first password")
	if err != nil {
		t.Fatalf("first Register failed: %v", err)
	}
	inFlight, err := exchange.BeginHandshake("alice", first.Generation, lifecyclePublic(t, 6), first.GroupFingerprint)
	if err != nil {
		t.Fatalf("old-generation Begin failed: %v", err)
	}
	second, err := exchange.Register("alice", "second password")
	if err != nil {
		t.Fatalf("second Register failed: %v", err)
	}

	if _, ok := exchange.generations["alice"][first.Generation]; !ok {
		t.Fatal("retired generation credential removed while handshake is in flight")
	}
	if _, ok := exchange.bindings["alice"][first.Generation]; !ok {
		t.Fatal("retired generation binding removed while handshake is in flight")
	}

	if err := exchange.Abort(inFlight.ID); err != nil {
		t.Fatalf("Abort in-flight old handshake failed: %v", err)
	}
	if _, ok := exchange.generations["alice"][first.Generation]; ok {
		t.Fatal("unreferenced retired generation credential was not pruned")
	}
	if _, ok := exchange.bindings["alice"][first.Generation]; ok {
		t.Fatal("unreferenced retired generation binding was not pruned")
	}
	if _, ok := exchange.generations["alice"][second.Generation]; !ok {
		t.Fatal("current generation credential was incorrectly pruned")
	}
	if _, ok := exchange.bindings["alice"][second.Generation]; !ok {
		t.Fatal("current generation binding was incorrectly pruned")
	}
}
