package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func acceptanceArc(cfg ArcConfig) *ArcSealChain {
	a := NewArcSealChain(cfg)
	_ = a.RegisterAlgorithm("rfc6376")
	return a
}

func acceptanceSeal(a *ArcSealChain, chainID string, index int, instanceID string) (SealInstance, error) {
	binding, err := a.Binding(chainID)
	if err != nil {
		return SealInstance{}, err
	}
	return SealInstance{
		Index:            index,
		InstanceID:       instanceID,
		AuthResults:      []AuthResult{{Method: "spf", Verdict: "pass"}},
		MessageSignature: []byte("signature"),
		Seal:             []byte("seal-" + instanceID),
		PrevSealDigest:   binding,
		Algorithm:        "rfc6376",
	}, nil
}

func appendAcceptanceSeal(a *ArcSealChain, chainID string, index int, instanceID string) error {
	inst, err := acceptanceSeal(a, chainID, index, instanceID)
	if err != nil {
		return err
	}
	return a.AppendSeal(chainID, inst)
}

func buildAcceptanceChain(t *testing.T, a *ArcSealChain, digest string, depth int, finalize bool) string {
	t.Helper()
	id, err := a.OpenChain(digest)
	if err != nil {
		t.Fatalf("OpenChain: %v", err)
	}
	for i := 1; i <= depth; i++ {
		if err := appendAcceptanceSeal(a, id, i, fmt.Sprintf("%s-hop-%d", digest, i)); err != nil {
			t.Fatalf("AppendSeal(%d): %v", i, err)
		}
	}
	if finalize {
		verdict, err := a.Finalize(id)
		if err != nil {
			t.Fatalf("Finalize: %v", err)
		}
		if !verdict.Trusted {
			t.Fatalf("fresh chain is not trusted: %+v", verdict)
		}
	}
	return id
}

func TestIntegritySampling50K(t *testing.T) {
	const (
		total       = 50000
		batchSize   = 500
		badDeletion = iota
		badSplice
		badOutOfOrder
		badDigest
	)
	cfg := ArcConfig{MaxDepth: 20, MaxAuthResults: 4, MaxSignatureBytes: 64, MaxAlgorithms: 2}
	badAccepted := 0
	categories := make([]int, 4)

	for batchStart := 0; batchStart < total; batchStart += batchSize {
		a := acceptanceArc(cfg)
		batchEnd := batchStart + batchSize
		if batchEnd > total {
			batchEnd = total
		}
		for n := batchStart; n < batchEnd; n++ {
			kind := n % 4
			categories[kind]++
			switch kind {
			case badDeletion:
				source := buildAcceptanceChain(t, a, fmt.Sprintf("delete-%d", n), 4, true)
				seals, _ := a.Chain(source)
				target, err := a.OpenChain(fmt.Sprintf("delete-%d", n))
				if err != nil {
					t.Fatal(err)
				}
				if err := a.AppendSeal(target, seals[0]); err != nil {
					t.Fatal(err)
				}
				// Hop 3 still carries the digest of deleted hop 2.
				deletedHop := seals[2]
				deletedHop.Index = 2
				if err := a.AppendSeal(target, deletedHop); err == nil {
					badAccepted++
				} else if !errors.Is(err, ErrChainDigest) {
					t.Fatalf("deletion error = %v, want ErrChainDigest", err)
				}

			case badSplice:
				source := buildAcceptanceChain(t, a, fmt.Sprintf("splice-a-%d", n), 3, true)
				sourceSeals, _ := a.Chain(source)
				target := buildAcceptanceChain(t, a, fmt.Sprintf("splice-b-%d", n), 1, false)
				spliced := sourceSeals[1]
				spliced.Index = 2
				if err := a.AppendSeal(target, spliced); err == nil {
					badAccepted++
				} else if !errors.Is(err, ErrChainDigest) {
					t.Fatalf("splice error = %v, want ErrChainDigest", err)
				}

			case badOutOfOrder:
				id, err := a.OpenChain(fmt.Sprintf("order-%d", n))
				if err != nil {
					t.Fatal(err)
				}
				inst, err := acceptanceSeal(a, id, 3, fmt.Sprintf("order-%d-hop-3", n))
				if err != nil {
					t.Fatal(err)
				}
				if err := a.AppendSeal(id, inst); err == nil {
					badAccepted++
				} else if !errors.Is(err, ErrSealOrder) {
					t.Fatalf("out-of-order error = %v, want ErrSealOrder", err)
				}

			case badDigest:
				id := buildAcceptanceChain(t, a, fmt.Sprintf("digest-%d", n), 4, true)
				verdict, err := a.Recheck(id, fmt.Sprintf("digest-%d-tampered", n))
				if err != nil {
					t.Fatalf("Recheck: %v", err)
				}
				if verdict.Trusted {
					badAccepted++
				}
			}
		}
	}

	if badAccepted != 0 {
		t.Fatalf("false trusted chains = %d, want 0", badAccepted)
	}
	t.Logf("constructed=%d false_trusted=%d categories=%v", total, badAccepted, categories)
	for kind, count := range categories {
		if count != total/4 {
			t.Fatalf("category %d count = %d, want %d", kind, count, total/4)
		}
	}
}

func TestVerificationScanBudgetAndLatency(t *testing.T) {
	cfg := ArcConfig{MaxDepth: 20, MaxAuthResults: 4, MaxSignatureBytes: 64, MaxAlgorithms: 2}
	a := acceptanceArc(cfg)
	id := buildAcceptanceChain(t, a, "scan-budget", 20, false)

	started := time.Now()
	verdict, err := a.Finalize(id)
	elapsed := time.Since(started)
	if err != nil || !verdict.Trusted || verdict.Depth != 20 {
		t.Fatalf("Finalize = %+v, %v", verdict, err)
	}
	if elapsed > 10*time.Millisecond {
		t.Fatalf("single-chain conclusion took %v, want <= 10ms", elapsed)
	}
	t.Logf("20-hop initial conclusion=%v scans=%d hops=%d", elapsed, a.scans, a.scanHops)
	if a.scans != 1 || a.maxScanDepth != 20 {
		t.Fatalf("scans/max depth = %d/%d, want 1/20", a.scans, a.maxScanDepth)
	}
	scanCount, scanHops := a.scans, a.scanHops

	for i := 0; i < 100; i++ {
		if cached, err := a.Finalize(id); err != nil || !cached.Trusted {
			t.Fatalf("cached Finalize = %+v, %v", cached, err)
		}
		if cached, err := a.Recheck(id, "scan-budget"); err != nil || !cached.Trusted {
			t.Fatalf("cached Recheck = %+v, %v", cached, err)
		}
	}
	if a.scans != scanCount || a.scanHops != scanHops {
		t.Fatalf("cache caused extra scans: scans %d->%d, hops %d->%d", scanCount, a.scans, scanHops, a.scanHops)
	}

	started = time.Now()
	broken, err := a.Recheck(id, "scan-budget-tampered")
	elapsed = time.Since(started)
	if err != nil || broken.Trusted || broken.State != ChainBroken {
		t.Fatalf("changed-digest Recheck = %+v, %v", broken, err)
	}
	if elapsed > 10*time.Millisecond {
		t.Fatalf("changed-digest conclusion took %v, want <= 10ms", elapsed)
	}
	t.Logf("changed-digest conclusion=%v scans=%d max_depth=%d", elapsed, a.scans, a.maxScanDepth)
	if a.scans != scanCount+1 || a.maxScanDepth > 20 {
		t.Fatalf("scans/max depth = %d/%d, want <= %d/20", a.scans, a.maxScanDepth, scanCount+1)
	}
}

func TestDepthOverflowBreaksWholeChain(t *testing.T) {
	cfg := ArcConfig{MaxDepth: 3, MaxAuthResults: 4, MaxSignatureBytes: 64, MaxAlgorithms: 2}
	a := acceptanceArc(cfg)
	id := buildAcceptanceChain(t, a, "depth-overflow", 3, false)
	if err := appendAcceptanceSeal(a, id, 4, "depth-overflow-hop-4"); !errors.Is(err, ErrDepthBudget) {
		t.Fatalf("depth overflow error = %v, want ErrDepthBudget", err)
	}
	verdict, err := a.Finalize(id)
	if err != nil {
		t.Fatalf("Finalize after depth overflow: %v", err)
	}
	if verdict.Trusted || verdict.State != ChainBroken || verdict.BrokenAt != 4 || verdict.Depth != 3 {
		t.Fatalf("depth-overflow verdict = %+v, want whole-chain failure", verdict)
	}
	if seals, _ := a.Chain(id); len(seals) != 3 {
		t.Fatalf("depth overflow changed chain length to %d", len(seals))
	}
	if err := appendAcceptanceSeal(a, id, 4, "depth-overflow-hop-4b"); !errors.Is(err, ErrStateViolation) {
		t.Fatalf("append after depth failure = %v, want ErrStateViolation", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := NewArcSealChain(ArcConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore depth failure: %v", err)
	}
	restoredVerdict, ok := restored.Verdict(id)
	if !ok || restoredVerdict.Trusted || restoredVerdict.State != ChainBroken {
		t.Fatalf("restored depth failure verdict = %+v/%v", restoredVerdict, ok)
	}
}

func TestRestoreRejectsDeletedMiddleHop(t *testing.T) {
	cfg := ArcConfig{MaxDepth: 8, MaxAuthResults: 4, MaxSignatureBytes: 64, MaxAlgorithms: 2}
	a := acceptanceArc(cfg)
	id := buildAcceptanceChain(t, a, "restore-delete", 4, true)
	data, err := a.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	var env snapshotEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatal(err)
	}
	var payload snapshotPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Chains) != 1 || len(payload.Chains[0].Seals) != 4 {
		t.Fatalf("unexpected snapshot shape: %+v", payload.Chains)
	}
	seals := payload.Chains[0].Seals
	deleted := append([]SealInstance(nil), seals[0], seals[2], seals[3])
	deleted[1].Index = 2
	deleted[2].Index = 3
	payload.Chains[0].Seals = deleted
	payload.Stats.Appended = len(deleted)
	env.Payload, err = json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(env.Payload)
	env.Checksum = hex.EncodeToString(sum[:])
	tampered, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}

	restored := NewArcSealChain(ArcConfig{})
	if err := restored.Restore(tampered); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("tampered restore error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Verdict(id); ok {
		t.Fatal("tampered restore exposed a verdict")
	}
}

func TestConcurrentOnlineStability(t *testing.T) {
	cfg := ArcConfig{MaxDepth: 20, MaxAuthResults: 4, MaxSignatureBytes: 64, MaxAlgorithms: 2}
	a := acceptanceArc(cfg)
	shared := buildAcceptanceChain(t, a, "concurrent-shared", 20, true)

	const (
		workers    = 32
		iterations = 100
	)
	done := make(chan struct{})
	errCh := make(chan error, workers+9)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				id, err := a.OpenChain(fmt.Sprintf("concurrent-%d-%d", worker, i))
				if err != nil {
					errCh <- err
					return
				}
				for hop := 1; hop <= 5; hop++ {
					if err := appendAcceptanceSeal(a, id, hop, fmt.Sprintf("concurrent-%d-%d-hop-%d", worker, i, hop)); err != nil {
						errCh <- err
						return
					}
				}
				if verdict, err := a.Finalize(id); err != nil || !verdict.Trusted {
					errCh <- fmt.Errorf("worker finalize = %+v, %v", verdict, err)
					return
				}
				if verdict, err := a.Recheck(id, fmt.Sprintf("concurrent-%d-%d", worker, i)); err != nil || !verdict.Trusted {
					errCh <- fmt.Errorf("worker recheck = %+v, %v", verdict, err)
					return
				}
				if seals, ok := a.Chain(id); !ok || len(seals) != 5 {
					errCh <- fmt.Errorf("worker chain = %d/%v", len(seals), ok)
					return
				}
			}
		}(w)
	}
	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations*4; i++ {
				if verdict, err := a.Finalize(shared); err != nil || !verdict.Trusted {
					errCh <- fmt.Errorf("reader finalize = %+v, %v", verdict, err)
					return
				}
				if _, ok := a.Verdict(shared); !ok {
					errCh <- errors.New("reader lost verdict")
					return
				}
				if _, ok := a.Chain(shared); !ok {
					errCh <- errors.New("reader lost chain")
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if _, err := a.Snapshot(); err != nil {
				errCh <- err
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("concurrent workload timed out (possible deadlock)")
	}
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent operation failed: %v", err)
		}
	}
	if got := a.Stats().Chains; got != 1+workers*iterations {
		t.Fatalf("chain count = %d, want %d", got, 1+workers*iterations)
	}
}

func TestSnapshotBytesAreStableAndRestorable(t *testing.T) {
	cfg := ArcConfig{MaxDepth: 8, MaxAuthResults: 4, MaxSignatureBytes: 64, MaxAlgorithms: 2}
	a := acceptanceArc(cfg)
	id := buildAcceptanceChain(t, a, "stable-snapshot", 4, true)
	first, err := a.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("snapshot output is not stable across reads")
	}
	restored := NewArcSealChain(ArcConfig{})
	if err := restored.Restore(first); err != nil {
		t.Fatal(err)
	}
	if verdict, ok := restored.Verdict(id); !ok || !verdict.Trusted {
		t.Fatalf("restored verdict = %+v/%v", verdict, ok)
	}
}

func TestZeroValueRegistryDoesNotPanic(t *testing.T) {
	var a ArcSealChain
	if err := a.RegisterAlgorithm("rfc6376"); err != nil {
		t.Fatalf("zero-value RegisterAlgorithm: %v", err)
	}
	id, err := a.OpenChain("zero-value")
	if err != nil {
		t.Fatalf("zero-value OpenChain: %v", err)
	}
	if err := appendAcceptanceSeal(&a, id, 1, "zero-value-hop-1"); err != nil {
		t.Fatalf("zero-value append: %v", err)
	}
	verdict, err := a.Finalize(id)
	if err != nil || !verdict.Trusted {
		t.Fatalf("zero-value finalize = %+v, %v", verdict, err)
	}
}

func TestSnapshotRoundTripPreservesOpenAndBrokenStates(t *testing.T) {
	cfg := ArcConfig{MaxDepth: 8, MaxAuthResults: 4, MaxSignatureBytes: 64, MaxAlgorithms: 2}
	a := acceptanceArc(cfg)
	openID := buildAcceptanceChain(t, a, "snapshot-open", 3, false)
	brokenID := buildAcceptanceChain(t, a, "snapshot-broken", 2, true)
	if verdict, err := a.Recheck(brokenID, "snapshot-broken-tampered"); err != nil || verdict.Trusted {
		t.Fatalf("prepare broken chain = %+v, %v", verdict, err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := NewArcSealChain(ArcConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}

	if err := appendAcceptanceSeal(restored, openID, 4, "snapshot-open-hop-4"); err != nil {
		t.Fatalf("append after snapshot restore: %v", err)
	}
	if verdict, err := restored.Finalize(openID); err != nil || !verdict.Trusted || verdict.Depth != 4 {
		t.Fatalf("finalize restored open chain = %+v, %v", verdict, err)
	}
	if verdict, ok := restored.Verdict(brokenID); !ok || verdict.Trusted || verdict.State != ChainBroken {
		t.Fatalf("restored broken verdict = %+v/%v", verdict, ok)
	}
	if verdict, err := restored.Recheck(brokenID, "snapshot-broken"); err != nil || !verdict.Trusted {
		t.Fatalf("recover restored broken chain = %+v, %v", verdict, err)
	}
}
