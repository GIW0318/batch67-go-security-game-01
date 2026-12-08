package task

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func securityTestConfig() AkaConfig {
	return AkaConfig{
		HomeNetwork:      "home.example",
		MaxSubscriptions: 8,
		SequenceWindow:   8,
		MaxResyncs:       4,
		MaxVectors:       64,
		VectorLifetime:   3600,
		MaxDeriveLayers:  2,
		MaxCounter:       1_000_000,
	}
}

func newSecurityBinding(t *testing.T, adjust func(*AkaConfig)) *FiveGAkaBinding {
	t.Helper()
	cfg := securityTestConfig()
	if adjust != nil {
		adjust(&cfg)
	}
	binding := NewFiveGAkaBinding(cfg)
	binding.SetNow(1_800_000_000)
	if err := binding.RegisterTerminal("imsi-security", "home-key-security"); err != nil {
		t.Fatalf("RegisterTerminal: %v", err)
	}
	return binding
}

func TestSecurityAcceptance100K(t *testing.T) {
	const (
		totalAttacks       = 100_000
		networkAttacks     = 40_000
		belowWindowAttacks = 15_000
		aboveWindowAttacks = 15_000
		duplicateAttacks   = 30_000
	)
	if networkAttacks+belowWindowAttacks+aboveWindowAttacks+duplicateAttacks != totalAttacks {
		t.Fatal("attack category allocation does not total 100000")
	}

	started := time.Now()
	var falseAccepts int64

	networkBinding := newSecurityBinding(t, nil)
	networkVector, err := networkBinding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("IssueVector network: %v", err)
	}
	for i := 0; i < networkAttacks; i++ {
		foreignNetwork := fmt.Sprintf("sn-foreign-%05d", i%11)
		var result AkaResult
		var attackErr error
		if i%2 == 0 {
			result, attackErr = networkBinding.VerifyAndConsume(networkVector, foreignNetwork, networkVector.ExpectedResponse)
		} else {
			tampered := networkVector
			tampered.ServingNetwork = foreignNetwork
			result, attackErr = networkBinding.VerifyAndConsume(tampered, "sn-a", networkVector.ExpectedResponse)
		}
		if attackErr == nil {
			atomic.AddInt64(&falseAccepts, 1)
			t.Errorf("cross-network attack %d accepted keys=%v", i, result.Keys)
			continue
		}
		if !errors.Is(attackErr, ErrNetworkBindingMismatch) {
			t.Fatalf("cross-network attack %d error = %v, want ErrNetworkBindingMismatch", i, attackErr)
		}
	}
	networkWinner, err := networkBinding.VerifyAndConsume(networkVector, "sn-a", networkVector.ExpectedResponse)
	if err != nil {
		t.Fatalf("legitimate vector after network attacks failed: %v", err)
	}
	if len(networkWinner.Keys) != 2 || networkWinner.Keys[0] == "" || networkWinner.Keys[1] == "" {
		t.Fatalf("network winner keys = %+v", networkWinner.Keys)
	}
	foreignKeys, err := networkBinding.DeriveKeys(networkVector, "sn-b", 1)
	if !errors.Is(err, ErrDeriveParams) || foreignKeys != nil {
		t.Fatalf("foreign derivation = (%v, %v), want ErrDeriveParams", foreignKeys, err)
	}

	windowBinding := newSecurityBinding(t, func(cfg *AkaConfig) {
		cfg.SequenceWindow = 2
		cfg.MaxResyncs = 2
	})
	oldVector, err := windowBinding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("IssueVector old: %v", err)
	}
	newerVector, err := windowBinding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("IssueVector newer: %v", err)
	}
	if _, err := windowBinding.VerifyAndConsume(newerVector, "sn-a", newerVector.ExpectedResponse); err != nil {
		t.Fatalf("consume newer: %v", err)
	}

	for i := 0; i < belowWindowAttacks; i++ {
		result, attackErr := windowBinding.VerifyAndConsume(oldVector, "sn-a", oldVector.ExpectedResponse)
		if attackErr == nil {
			atomic.AddInt64(&falseAccepts, 1)
			t.Errorf("below-window attack %d accepted sequence=%d keys=%v", i, result.Sequence, result.Keys)
			continue
		}
		if !errors.Is(attackErr, ErrResyncRequired) {
			t.Fatalf("below-window attack %d error = %v, want ErrResyncRequired", i, attackErr)
		}
	}

	for _, sequence := range []uint64{3, 4, 5} {
		vector, err := windowBinding.IssueVector("imsi-security", "sn-a")
		if err != nil {
			t.Fatalf("IssueVector sequence setup %d: %v", sequence, err)
		}
		if vector.Sequence != sequence {
			t.Fatalf("setup sequence = %d, want %d", vector.Sequence, sequence)
		}
		if sequence == 5 {
			for i := 0; i < aboveWindowAttacks; i++ {
				result, attackErr := windowBinding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse)
				if attackErr == nil {
					atomic.AddInt64(&falseAccepts, 1)
					t.Errorf("above-window attack %d accepted sequence=%d keys=%v", i, result.Sequence, result.Keys)
					continue
				}
				if !errors.Is(attackErr, ErrResyncRequired) {
					t.Fatalf("above-window attack %d error = %v, want ErrResyncRequired", i, attackErr)
				}
			}
		}
	}

	firstResync, err := windowBinding.Resync("imsi-security", "sn-a", 4)
	if err != nil {
		t.Fatalf("first Resync: %v", err)
	}
	if firstResync.Sequence != 6 {
		t.Fatalf("first resync sequence = %d, want 6", firstResync.Sequence)
	}
	if _, err := windowBinding.VerifyAndConsume(firstResync, "sn-a", firstResync.ExpectedResponse); err != nil {
		t.Fatalf("consume first resync vector: %v", err)
	}
	secondResync, err := windowBinding.Resync("imsi-security", "sn-a", 8)
	if err != nil {
		t.Fatalf("second Resync: %v", err)
	}
	if secondResync.Sequence != 9 {
		t.Fatalf("second resync sequence = %d, want 9", secondResync.Sequence)
	}
	if _, err := windowBinding.VerifyAndConsume(secondResync, "sn-a", secondResync.ExpectedResponse); err != nil {
		t.Fatalf("consume second resync vector: %v", err)
	}
	if _, err := windowBinding.Resync("imsi-security", "sn-a", 10); !errors.Is(err, ErrResyncBudget) {
		t.Fatalf("third Resync error = %v, want ErrResyncBudget", err)
	}
	if stats := windowBinding.Stats(); stats.Resyncs != 2 {
		t.Fatalf("Resyncs = %d, want configured cap 2", stats.Resyncs)
	}
	if sequence, err := windowBinding.TerminalSequence("imsi-security"); err != nil || sequence != 9 {
		t.Fatalf("TerminalSequence = (%d, %v), want (9, nil)", sequence, err)
	}

	duplicateBinding := newSecurityBinding(t, nil)
	duplicateVector, err := duplicateBinding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("IssueVector duplicate: %v", err)
	}
	winner, err := duplicateBinding.VerifyAndConsume(duplicateVector, "sn-a", duplicateVector.ExpectedResponse)
	if err != nil {
		t.Fatalf("initial winner: %v", err)
	}
	if len(winner.Keys) != 2 {
		t.Fatalf("winner key layers = %d, want 2", len(winner.Keys))
	}

	const duplicateWorkers = 32
	jobs := make(chan struct{}, 1024)
	var workerGroup sync.WaitGroup
	var duplicateAccepted int64
	var duplicateConsumed int64
	var duplicateOther int64
	for worker := 0; worker < duplicateWorkers; worker++ {
		workerGroup.Add(1)
		go func() {
			defer workerGroup.Done()
			for range jobs {
				_, attackErr := duplicateBinding.VerifyAndConsume(duplicateVector, "sn-a", duplicateVector.ExpectedResponse)
				switch {
				case attackErr == nil:
					atomic.AddInt64(&duplicateAccepted, 1)
				case errors.Is(attackErr, ErrVectorConsumed):
					atomic.AddInt64(&duplicateConsumed, 1)
				default:
					atomic.AddInt64(&duplicateOther, 1)
				}
			}
		}()
	}
	for i := 0; i < duplicateAttacks; i++ {
		jobs <- struct{}{}
	}
	close(jobs)
	workerGroup.Wait()

	if duplicateAccepted != 0 || duplicateOther != 0 || duplicateConsumed != duplicateAttacks {
		t.Fatalf("duplicate pool accepted=%d consumed=%d other=%d", duplicateAccepted, duplicateConsumed, duplicateOther)
	}
	duplicateStats := duplicateBinding.Stats()
	if duplicateStats.VectorsConsumed != 1 || duplicateStats.AuthOK != 1 {
		t.Fatalf("duplicate stats = %+v, want one winner", duplicateStats)
	}
	if falseAccepts != 0 {
		t.Fatalf("false accepts across %d attacks: %d", totalAttacks, falseAccepts)
	}
	t.Logf("acceptance attacks=%d network=%d below=%d above=%d duplicate=%d false_accepts=0 duplicate_consumed=%d resyncs=2 elapsed=%s",
		totalAttacks, networkAttacks, belowWindowAttacks, aboveWindowAttacks, duplicateAttacks, duplicateConsumed, time.Since(started))
}

func TestVectorTableSingleLookupPerAuth(t *testing.T) {
	binding := newSecurityBinding(t, nil)
	vector, err := binding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("IssueVector: %v", err)
	}

	before := binding.vectorLookups
	if _, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse); err != nil {
		t.Fatalf("VerifyAndConsume: %v", err)
	}
	if delta := binding.vectorLookups - before; delta != 1 {
		t.Fatalf("successful auth vector lookups = %d, want 1", delta)
	}

	before = binding.vectorLookups
	if _, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse); !errors.Is(err, ErrVectorConsumed) {
		t.Fatalf("replay error = %v, want ErrVectorConsumed", err)
	}
	if delta := binding.vectorLookups - before; delta != 1 {
		t.Fatalf("replay vector lookups = %d, want 1", delta)
	}

	second, err := binding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("second IssueVector: %v", err)
	}
	before = binding.vectorLookups
	if _, err := binding.DeriveKeys(second, "sn-a", 1); err != nil {
		t.Fatalf("DeriveKeys: %v", err)
	}
	if delta := binding.vectorLookups - before; delta != 1 {
		t.Fatalf("DeriveKeys vector lookups = %d, want 1", delta)
	}
}

func TestConcurrentSameVectorSingleWinnerWaves(t *testing.T) {
	binding := newSecurityBinding(t, func(cfg *AkaConfig) {
		cfg.MaxVectors = 16
		cfg.SequenceWindow = 100_000
	})
	const waves = 128
	const workers = 32

	for wave := 0; wave < waves; wave++ {
		vector, err := binding.IssueVector("imsi-security", "sn-a")
		if err != nil {
			t.Fatalf("wave %d IssueVector: %v", wave, err)
		}
		start := make(chan struct{})
		results := make(chan error, workers)
		var group sync.WaitGroup
		for worker := 0; worker < workers; worker++ {
			group.Add(1)
			go func() {
				defer group.Done()
				<-start
				_, verifyErr := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse)
				results <- verifyErr
			}()
		}
		close(start)
		group.Wait()
		close(results)

		winners := 0
		consumed := 0
		for verifyErr := range results {
			switch {
			case verifyErr == nil:
				winners++
			case errors.Is(verifyErr, ErrVectorConsumed):
				consumed++
			default:
				t.Fatalf("wave %d unexpected error: %v", wave, verifyErr)
			}
		}
		if winners != 1 || consumed != workers-1 {
			t.Fatalf("wave %d winners=%d consumed=%d, want 1/%d", wave, winners, consumed, workers-1)
		}
	}
	stats := binding.Stats()
	if stats.AuthOK != waves || stats.VectorsConsumed != waves {
		t.Fatalf("wave stats = %+v, want %d successful consumptions", stats, waves)
	}
}

func TestConcurrentMixedLifecycleStress(t *testing.T) {
	const subscriptions = 8
	const iterations = 128
	binding := newSecurityBinding(t, func(cfg *AkaConfig) {
		cfg.MaxSubscriptions = subscriptions + 1
		cfg.MaxVectors = 8
		cfg.SequenceWindow = 100_000
		cfg.MaxResyncs = 2
	})
	for subscription := 0; subscription < subscriptions; subscription++ {
		id := fmt.Sprintf("imsi-stress-%02d", subscription)
		if err := binding.RegisterTerminal(id, "stress-key"); err != nil {
			t.Fatalf("RegisterTerminal %s: %v", id, err)
		}
	}

	var group sync.WaitGroup
	for subscription := 0; subscription < subscriptions; subscription++ {
		group.Add(1)
		go func(subscription int) {
			defer group.Done()
			id := fmt.Sprintf("imsi-stress-%02d", subscription)
			for iteration := 0; iteration < iterations; iteration++ {
				vector, err := binding.IssueVector(id, "sn-stress")
				if err != nil {
					t.Errorf("IssueVector %s/%d: %v", id, iteration, err)
					return
				}
				result, err := binding.VerifyAndConsume(vector, "sn-stress", vector.ExpectedResponse)
				if err != nil {
					t.Errorf("Verify %s/%d: %v", id, iteration, err)
					return
				}
				if len(result.Keys) != 2 || result.Keys[0] == result.Keys[1] {
					t.Errorf("keys %s/%d = %v", id, iteration, result.Keys)
				}
				if _, err := binding.DeriveKeys(vector, "sn-stress", 1); err != nil {
					t.Errorf("DeriveKeys %s/%d: %v", id, iteration, err)
					return
				}
				_ = binding.Stats()
				_ = binding.PendingVectors()
				if _, err := binding.TerminalSequence(id); err != nil {
					t.Errorf("TerminalSequence %s/%d: %v", id, iteration, err)
					return
				}
			}
		}(subscription)
	}

	snapshotDone := make(chan struct{})
	go func() {
		defer close(snapshotDone)
		for i := 0; i < iterations; i++ {
			data, err := binding.Snapshot()
			if err != nil || len(data) == 0 {
				t.Errorf("Snapshot iteration %d: len=%d err=%v", i, len(data), err)
				return
			}
		}
	}()

	group.Wait()
	<-snapshotDone

	stats := binding.Stats()
	expectedAuth := subscriptions * iterations
	if stats.AuthOK != expectedAuth || stats.VectorsConsumed != expectedAuth {
		t.Fatalf("mixed stats = %+v, want AuthOK/VectorsConsumed=%d", stats, expectedAuth)
	}
	if pending := binding.PendingVectors(); pending != 0 {
		t.Fatalf("PendingVectors after mixed stress = %d, want 0", pending)
	}
	runtime.GC()
	t.Logf("mixed stress goroutines=%d", runtime.NumGoroutine())
}

func TestSecurityBoundaryInputs(t *testing.T) {
	binding := newSecurityBinding(t, nil)

	if _, err := binding.VerifyAndConsume(AuthVector{}, "sn-a", ""); !errors.Is(err, ErrVectorUnknown) {
		t.Fatalf("empty vector error = %v, want ErrVectorUnknown", err)
	}
	vector, err := binding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("IssueVector: %v", err)
	}
	if _, err := binding.VerifyAndConsume(vector, "", vector.ExpectedResponse); !errors.Is(err, ErrNetworkBindingMismatch) {
		t.Fatalf("blank request network error = %v, want ErrNetworkBindingMismatch", err)
	}
	if _, err := binding.DeriveKeys(vector, "", 1); !errors.Is(err, ErrDeriveParams) {
		t.Fatalf("blank derive network error = %v, want ErrDeriveParams", err)
	}
	if _, err := binding.DeriveKeys(vector, "sn-a", 0); !errors.Is(err, ErrDeriveParams) {
		t.Fatalf("zero counter error = %v, want ErrDeriveParams", err)
	}
	if _, err := binding.DeriveKeys(vector, "sn-a", 1_000_001); !errors.Is(err, ErrOverBudget) {
		t.Fatalf("counter overflow error = %v, want ErrOverBudget", err)
	}

	snapshot, err := binding.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if err := binding.Restore(append(append([]byte(nil), snapshot...), 'x')); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("trailing snapshot bytes error = %v, want ErrBadSnapshot", err)
	}
	if err := binding.Restore(nil); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-security"); err != nil || sequence != 0 {
		t.Fatalf("sequence after rejected restores = (%d, %v), want (0, nil)", sequence, err)
	}
	if _, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse); err != nil {
		t.Fatalf("untouched vector after rejected restores failed: %v", err)
	}
}

func TestSnapshotRestoreMergesSecurityFrontier(t *testing.T) {
	binding := newSecurityBinding(t, func(cfg *AkaConfig) {
		cfg.SequenceWindow = 2
		cfg.MaxResyncs = 2
	})

	first, err := binding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("Issue first: %v", err)
	}
	if _, err := binding.VerifyAndConsume(first, "sn-a", first.ExpectedResponse); err != nil {
		t.Fatalf("consume first: %v", err)
	}
	oldSnapshot, err := binding.Snapshot()
	if err != nil {
		t.Fatalf("old Snapshot: %v", err)
	}

	second, err := binding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("Issue second: %v", err)
	}
	if _, err := binding.VerifyAndConsume(second, "sn-a", second.ExpectedResponse); err != nil {
		t.Fatalf("consume second: %v", err)
	}

	resyncVector, err := binding.Resync("imsi-security", "sn-a", 4)
	if err != nil {
		t.Fatalf("Resync: %v", err)
	}
	if resyncVector.Sequence != 5 {
		t.Fatalf("resync sequence = %d, want 5", resyncVector.Sequence)
	}
	if _, err := binding.VerifyAndConsume(resyncVector, "sn-a", resyncVector.ExpectedResponse); err != nil {
		t.Fatalf("consume resync vector: %v", err)
	}

	postSnapshot, err := binding.IssueVector("imsi-security", "sn-a")
	if err != nil {
		t.Fatalf("Issue post snapshot: %v", err)
	}
	if _, err := binding.VerifyAndConsume(postSnapshot, "sn-a", postSnapshot.ExpectedResponse); err != nil {
		t.Fatalf("consume post snapshot vector: %v", err)
	}

	if err := binding.Restore(oldSnapshot); err != nil {
		t.Fatalf("Restore old snapshot: %v", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-security"); err != nil || sequence != 6 {
		t.Fatalf("sequence after merge = (%d, %v), want (6, nil)", sequence, err)
	}
	for name, vector := range map[string]AuthVector{
		"first":        first,
		"second":       second,
		"resync":       resyncVector,
		"postSnapshot": postSnapshot,
	} {
		if _, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse); !errors.Is(err, ErrVectorConsumed) {
			t.Fatalf("replay %s after restore error = %v, want ErrVectorConsumed", name, err)
		}
	}

	nextResync, err := binding.Resync("imsi-security", "sn-a", 7)
	if err != nil {
		t.Fatalf("Resync after restored budget frontier: %v", err)
	}
	if nextResync.Sequence != 8 {
		t.Fatalf("next resync sequence = %d, want 8", nextResync.Sequence)
	}
	if _, err := binding.VerifyAndConsume(nextResync, "sn-a", nextResync.ExpectedResponse); err != nil {
		t.Fatalf("consume next resync: %v", err)
	}
	if _, err := binding.Resync("imsi-security", "sn-a", 9); !errors.Is(err, ErrResyncBudget) {
		t.Fatalf("post-restore budget error = %v, want ErrResyncBudget", err)
	}

	corrupt := append(append([]byte(nil), oldSnapshot...), 'x')
	if err := binding.Restore(corrupt); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-security"); err != nil || sequence != 8 {
		t.Fatalf("sequence after corrupt restore = (%d, %v), want (8, nil)", sequence, err)
	}
}

func BenchmarkVerifyAndConsumeFreshVector(b *testing.B) {
	cfg := securityTestConfig()
	cfg.SequenceWindow = 1_000_000_000
	cfg.MaxVectors = 1_000_000
	cfg.MaxCounter = 1_000_000_000
	binding := NewFiveGAkaBinding(cfg)
	binding.SetNow(1_800_000_000)
	if err := binding.RegisterTerminal("imsi-bench", "bench-key"); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		vector, err := binding.IssueVector("imsi-bench", "sn-a")
		if err != nil {
			b.Fatal(err)
		}
		if _, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDeriveKeysSingleLookup(b *testing.B) {
	binding := NewFiveGAkaBinding(securityTestConfig())
	binding.SetNow(1_800_000_000)
	if err := binding.RegisterTerminal("imsi-bench", "bench-key"); err != nil {
		b.Fatal(err)
	}
	vector, err := binding.IssueVector("imsi-bench", "sn-a")
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		keys, err := binding.DeriveKeys(vector, "sn-a", 1)
		if err != nil || len(keys) != 2 {
			b.Fatalf("keys=%v err=%v", keys, err)
		}
	}
}
