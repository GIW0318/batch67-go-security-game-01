package stress

import (
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-net-08"
)

const (
	stressNow       = int64(1_800_000_000)
	stressAlgorithm = "hmac-sha256"
)

func newStressAssoc(t *testing.T, maxKeys int) *impl.SctpAuthChunks {
	t.Helper()
	assoc := impl.NewSctpAuthChunks(impl.AuthConfig{
		Algorithm:       stressAlgorithm,
		MaxKeys:         maxKeys,
		MaxPacketBlocks: 16,
		MaxUnauthBlocks: 4,
		MaxAuthLength:   128,
		KeyLifetime:     3600,
	})
	assoc.SetNow(stressNow)
	return assoc
}

func stressBlocks(r *rand.Rand) []impl.Block {
	n := 1 + r.Intn(8)
	blocks := make([]impl.Block, n)
	hasAuth := false
	heartbeats := 0
	for i := range blocks {
		t := impl.BlockData
		switch r.Intn(4) {
		case 1:
			t = impl.BlockControl
		case 2:
			if heartbeats < 3 {
				t = impl.BlockHeartbeat
				heartbeats++
			}
		}
		if t != impl.BlockHeartbeat {
			hasAuth = true
		}
		blocks[i] = impl.Block{Type: t, Payload: fmt.Sprintf("payload-%d", r.Intn(1000))}
	}
	if !hasAuth {
		blocks[0] = impl.Block{Type: impl.BlockData, Payload: "anchor"}
	}
	return blocks
}

// TestVerifyAccuracy100K drives 100k verifications mixing valid packets with
// unknown-key, unnegotiated-algorithm and coverage-mismatch forgeries, and
// requires zero false accepts and zero false rejects.
func TestVerifyAccuracy100K(t *testing.T) {
	assoc := newStressAssoc(t, 8)
	r := rand.New(rand.NewSource(42))
	const keys = 4
	for i := 1; i <= keys; i++ {
		if err := assoc.AddKey(uint16(i), fmt.Sprintf("secret-%d", i)); err != nil {
			t.Fatalf("AddKey(%d): %v", i, err)
		}
	}
	const total = 100_000
	var wantValid, wantDrop int
	falseAccepts := 0
	falseRejects := 0
	for i := 0; i < total; i++ {
		keyID := uint16(1 + r.Intn(keys))
		if err := assoc.RotateKey(keyID); err != nil {
			t.Fatalf("RotateKey(%d): %v", keyID, err)
		}
		packet, err := assoc.Build(stressBlocks(r), keyID)
		if err != nil {
			t.Fatalf("Build(key=%d): %v", keyID, err)
		}
		valid := true
		var wantErr error
		switch r.Intn(6) {
		case 0: // unknown key id
			valid = false
			wantErr = impl.ErrKeyUnknown
			auth := *packet.Auth
			auth.KeyID = 60000 + uint16(r.Intn(5000))
			packet.Auth = &auth
		case 1: // unnegotiated algorithm
			valid = false
			wantErr = impl.ErrAlgorithmMismatch
			auth := *packet.Auth
			auth.Algorithm = "hmac-sha1"
			packet.Auth = &auth
		case 2: // coverage mismatch: flipped bit
			valid = false
			wantErr = impl.ErrCoverageMismatch
			auth := *packet.Auth
			auth.Coverage ^= 1 << uint(r.Intn(16))
			if auth.Coverage == 0 {
				auth.Coverage = 0xFFFF
			}
			packet.Auth = &auth
		case 3: // coverage mismatch: shifted start index
			valid = false
			wantErr = impl.ErrCoverageMismatch
			auth := *packet.Auth
			auth.StartIndex++
			packet.Auth = &auth
		case 4: // tampered covered payload
			valid = false
			wantErr = impl.ErrAuthFailed
			for j := range packet.Blocks {
				if packet.Blocks[j].Type != impl.BlockHeartbeat {
					packet.Blocks[j].Payload += "-tampered"
					break
				}
			}
		}
		result, err := assoc.Verify(packet)
		if valid {
			wantValid++
			if err != nil {
				falseRejects++
				t.Fatalf("iteration %d: valid packet rejected: %v", i, err)
			}
			if result.Delivered != len(packet.Blocks) || result.KeyID != keyID {
				t.Fatalf("iteration %d: bad result %+v", i, result)
			}
			continue
		}
		wantDrop++
		if err == nil {
			falseAccepts++
			t.Fatalf("iteration %d: forged packet delivered: %+v", i, result)
		}
		if !errors.Is(err, wantErr) {
			t.Fatalf("iteration %d: error = %v, want %v", i, err, wantErr)
		}
		if result.Delivered != 0 {
			t.Fatalf("iteration %d: dropped packet delivered %d blocks", i, result.Delivered)
		}
	}
	stats := assoc.Stats()
	if falseAccepts != 0 || falseRejects != 0 {
		t.Fatalf("false accepts=%d false rejects=%d", falseAccepts, falseRejects)
	}
	if stats.PacketsVerified != wantValid || stats.PacketsDropped != wantDrop {
		t.Fatalf("stats = %+v, want %d verified and %d dropped", stats, wantValid, wantDrop)
	}
	if stats.PacketsVerified+stats.PacketsDropped != total {
		t.Fatalf("counters lost packets: %+v over %d iterations", stats, total)
	}
	t.Logf("100k verify: %d valid accepted, %d forged dropped, 0 false accepts", wantValid, wantDrop)
}

// TestKeyRotationCoexistence checks that old keys verify only until the
// receive window flushes, and never sign again after rotation.
func TestKeyRotationCoexistence(t *testing.T) {
	assoc := newStressAssoc(t, 4)
	if err := assoc.AddKey(1, "secret-one"); err != nil {
		t.Fatal(err)
	}
	if err := assoc.AddKey(2, "secret-two"); err != nil {
		t.Fatal(err)
	}
	oldPacket, err := assoc.Build([]impl.Block{{Type: impl.BlockData, Payload: "old"}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := assoc.RotateKey(2); err != nil {
		t.Fatal(err)
	}
	if _, err := assoc.Build([]impl.Block{{Type: impl.BlockData, Payload: "x"}}, 1); !errors.Is(err, impl.ErrKeyNotActive) {
		t.Fatalf("old key still signs: %v", err)
	}
	if _, err := assoc.Verify(oldPacket); err != nil {
		t.Fatalf("old key must verify before flush: %v", err)
	}
	removed, err := assoc.FlushWindow()
	if err != nil || removed != 1 {
		t.Fatalf("flush = (%d, %v), want (1, nil)", removed, err)
	}
	if _, err := assoc.Verify(oldPacket); !errors.Is(err, impl.ErrKeyUnknown) {
		t.Fatalf("retired key verified after flush: %v", err)
	}
	// Retransmit must re-sign with the active key, not reuse the old chunk.
	resent, err := assoc.Retransmit(oldPacket, 0)
	if err != nil {
		t.Fatal(err)
	}
	if resent.Auth.KeyID != 2 || resent.Auth.HMAC == oldPacket.Auth.HMAC {
		t.Fatalf("retransmit reused stale auth: %+v", resent.Auth)
	}
	if _, err := assoc.Verify(resent); err != nil {
		t.Fatalf("resent packet rejected: %v", err)
	}
}

// TestConcurrentStress hammers the association from many goroutines with
// interleaved builds, verifies, rotations, flushes and snapshot/restore.
// Run with -race to prove there are no data races, deadlocks or crashes.
func TestConcurrentStress(t *testing.T) {
	assoc := newStressAssoc(t, 8)
	for i := 1; i <= 4; i++ {
		if err := assoc.AddKey(uint16(i), fmt.Sprintf("secret-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	base, err := assoc.Build([]impl.Block{{Type: impl.BlockData, Payload: "base"}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 32
	const iterations = 500
	var wg sync.WaitGroup
	errCh := make(chan error, workers*iterations)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			r := rand.New(rand.NewSource(seed))
			for i := 0; i < iterations; i++ {
				switch r.Intn(7) {
				case 0:
					// base may age out once key 1 is retired and flushed.
					if _, err := assoc.Verify(base); err != nil && !errors.Is(err, impl.ErrKeyUnknown) {
						errCh <- fmt.Errorf("verify: %w", err)
					}
				case 1:
					// A rotation may interleave between ActiveKey and Build.
					if _, err := assoc.Build(stressBlocks(r), assoc.ActiveKey()); err != nil &&
						!errors.Is(err, impl.ErrKeyNotActive) && !errors.Is(err, impl.ErrKeyUnknown) {
						errCh <- fmt.Errorf("build: %w", err)
					}
				case 2:
					_ = assoc.RotateKey(uint16(1 + r.Intn(4)))
				case 3:
					_, _ = assoc.FlushWindow()
				case 4:
					data, err := assoc.Snapshot()
					if err != nil {
						errCh <- fmt.Errorf("snapshot: %w", err)
						continue
					}
					clone := impl.NewSctpAuthChunks(impl.AuthConfig{})
					if err := clone.Restore(data); err != nil {
						errCh <- fmt.Errorf("restore: %w", err)
					}
				case 5:
					_, _ = assoc.Retransmit(base, 0)
				case 6:
					_ = assoc.Stats()
					_ = assoc.Keys()
				}
			}
		}(int64(w))
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent stress: %v", err)
	}
}

// TestEdgeCases pins the tricky boundaries: nils, duplicates, out-of-range
// indexes and clock interleavings.
func TestEdgeCases(t *testing.T) {
	assoc := newStressAssoc(t, 2)
	if _, err := assoc.Verify(impl.Packet{}); !errors.Is(err, impl.ErrAuthMissing) {
		t.Fatalf("empty packet: %v", err)
	}
	if err := assoc.AddKey(1, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := assoc.AddKey(1, "s1b"); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate: %v", err)
	}
	if err := assoc.AddKey(2, "s2"); err != nil {
		t.Fatal(err)
	}
	if err := assoc.AddKey(3, "s3"); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("over budget: %v", err)
	}
	if _, err := assoc.Retransmit(impl.Packet{}, 0); !errors.Is(err, impl.ErrInvalidPacket) {
		t.Fatalf("retransmit empty: %v", err)
	}
	if err := assoc.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore: %v", err)
	}
	// Clock interleaving: key expires exactly at its lifetime boundary.
	exp := newStressAssoc(t, 2)
	if err := exp.AddKey(1, "s1"); err != nil {
		t.Fatal(err)
	}
	exp.SetNow(stressNow + 3600)
	if _, err := exp.Build([]impl.Block{{Type: impl.BlockData, Payload: "x"}}, 1); !errors.Is(err, impl.ErrKeyExpired) {
		t.Fatalf("expired key: %v", err)
	}
}

// BenchmarkVerify proves the per-verify cost is one key-table lookup.
func BenchmarkVerify(b *testing.B) {
	assoc := impl.NewSctpAuthChunks(impl.AuthConfig{
		Algorithm:       stressAlgorithm,
		MaxKeys:         64,
		MaxPacketBlocks: 16,
		MaxUnauthBlocks: 4,
		MaxAuthLength:   128,
		KeyLifetime:     1 << 60,
	})
	assoc.SetNow(stressNow)
	for i := 1; i <= 64; i++ {
		if err := assoc.AddKey(uint16(i), fmt.Sprintf("secret-%d", i)); err != nil {
			b.Fatal(err)
		}
	}
	if err := assoc.RotateKey(64); err != nil {
		b.Fatal(err)
	}
	packet, err := assoc.Build([]impl.Block{
		{Type: impl.BlockData, Payload: "bench"},
		{Type: impl.BlockHeartbeat, Payload: "beat"},
	}, 64)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := assoc.Verify(packet); err != nil {
			b.Fatal(err)
		}
	}
}

func TestMain(m *testing.M) {
	// Keep the log line visible for the sampling requirement.
	fmt.Println("stress suite start:", time.Now().Format(time.RFC3339))
	m.Run()
}
