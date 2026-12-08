package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-05"
)

const (
	suppURL   = "https://api.example.com/refresh"
	suppToken = "supp-token"
)

func suppGate(t *testing.T, limit int) *impl.DPoPProofGate {
	t.Helper()
	g := impl.NewDPoPProofGate(impl.DPoPConfig{
		MaxProofAgeSec: 60,
		ClockSkewSec:   2,
		NonceTTLSec:    30,
		CacheLimit:     limit,
	})
	if _, err := g.RegisterKey("key-1", "public-key-1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	return g
}

func suppProof(jti, method, target, nonce string, iat int64) impl.DPoPProof {
	return impl.DPoPProof{
		KeyID:           "key-1",
		JTI:             jti,
		HTM:             method,
		HTU:             target,
		IAT:             iat,
		Nonce:           nonce,
		AccessTokenHash: impl.HashAccessToken(suppToken),
		Signature:       "sig",
	}
}

func suppNonce(t *testing.T, g *impl.DPoPProofGate, now int64) string {
	t.Helper()
	n, err := g.IssueNonce("key-1", now)
	if err != nil {
		t.Fatalf("IssueNonce: %v", err)
	}
	return n.Value
}

// TestSuppDPoPReplayStormExactlyOneWins runs several concurrent waves over a
// shared proof and asserts exactly one acceptance per wave, with zero extra
// duplicate-JTI accepts.
func TestSuppDPoPReplayStormExactlyOneWins(t *testing.T) {
	g := suppGate(t, 4096)
	const waves, workers = 12, 32
	for w := 0; w < waves; w++ {
		now := int64(1_700_000_000 + w)
		nonce := suppNonce(t, g, now)
		p := suppProof(fmt.Sprintf("supp-storm-%d", w), "POST", suppURL, nonce, now)
		var wins int64
		var wg sync.WaitGroup
		start := make(chan struct{})
		for c := 0; c < workers; c++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if _, err := g.ValidateProof(p, "POST", suppURL, suppToken, now); err == nil {
					atomic.AddInt64(&wins, 1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if wins != 1 {
			t.Fatalf("wave %d: wins=%d, want exactly 1", w, wins)
		}
	}

	// Sequential same-JTI with a fresh nonce must always be ErrProofReplay.
	for i := 0; i < 200; i++ {
		now := int64(1_700_001_000 + i)
		n1 := suppNonce(t, g, now)
		jti := fmt.Sprintf("supp-seq-jti-%d", i)
		p1 := suppProof(jti, "POST", suppURL, n1, now)
		if _, err := g.ValidateProof(p1, "POST", suppURL, suppToken, now); err != nil {
			t.Fatalf("first proof %d: %v", i, err)
		}
		n2 := suppNonce(t, g, now)
		p2 := suppProof(jti, "POST", suppURL, n2, now)
		if _, err := g.ValidateProof(p2, "POST", suppURL, suppToken, now); !errors.Is(err, impl.ErrProofReplay) {
			t.Fatalf("same jti %d error=%v, want ErrProofReplay", i, err)
		}
	}
}

// TestSuppDPoPMisbindingNeverAccepted covers method, host, path, scheme, port
// and token rewrites, including concurrent submission. A rejection must never
// consume state: the canonical proof for the same nonce still succeeds.
func TestSuppDPoPMisbindingNeverAccepted(t *testing.T) {
	g := suppGate(t, 4096)
	mutations := []struct {
		name   string
		method string
		target string
		token  string
		want   error
	}{
		{"method", "GET", suppURL, suppToken, impl.ErrMethodMismatch},
		{"method-lower", "post", suppURL, suppToken, impl.ErrMethodMismatch},
		{"host", "POST", "https://evil.example.com/refresh", suppToken, impl.ErrURLMismatch},
		{"host-other", "POST", "https://api.other.example/refresh", suppToken, impl.ErrURLMismatch},
		{"scheme", "POST", "http://api.example.com/refresh", suppToken, impl.ErrURLMismatch},
		{"port", "POST", "https://api.example.com:8443/refresh", suppToken, impl.ErrURLMismatch},
		{"path", "POST", "https://api.example.com/other", suppToken, impl.ErrURLMismatch},
		{"query", "POST", suppURL + "?a=b", suppToken, impl.ErrURLMismatch},
		{"token", "POST", suppURL, "wrong-token", impl.ErrTokenBinding},
	}
	for i, m := range mutations {
		now := int64(1_700_002_000 + i)
		nonce := suppNonce(t, g, now)
		p := suppProof(fmt.Sprintf("supp-bind-%s", m.name), "POST", suppURL, nonce, now)
		if _, err := g.ValidateProof(p, m.method, m.target, m.token, now); !errors.Is(err, m.want) {
			t.Fatalf("%s: err=%v want %v", m.name, err, m.want)
		}
		// The rejected attempt must not have consumed the nonce/JTI.
		if _, err := g.ValidateProof(p, "POST", suppURL, suppToken, now); err != nil {
			t.Fatalf("%s: canonical retry after rejection failed: %v", m.name, err)
		}
	}

	// Concurrent mutation storm: zero accepts.
	const workers, rounds = 24, 16
	var accepts int64
	var wg sync.WaitGroup
	for c := 0; c < workers; c++ {
		wg.Add(1)
		go func(c int) {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				idx := int64(c*rounds + r)
				now := int64(1_700_003_000) + idx
				nonce := suppNonce(t, g, now)
				m := mutations[(c+r)%len(mutations)]
				p := suppProof(fmt.Sprintf("supp-bind-storm-%d-%d", c, r), "POST", suppURL, nonce, now)
				if _, err := g.ValidateProof(p, m.method, m.target, m.token, now); err == nil {
					atomic.AddInt64(&accepts, 1)
				}
			}
		}(c)
	}
	wg.Wait()
	if accepts != 0 {
		t.Fatalf("concurrent misbinding accepts = %d, want 0", accepts)
	}
}

// TestSuppDPoPTimeAndNonceBoundaries pins inclusive boundary semantics and
// strict expiry.
func TestSuppDPoPTimeAndNonceBoundaries(t *testing.T) {
	g := suppGate(t, 4096)
	const now int64 = 1_700_004_000

	// IAT == now-62 (age 60 + skew 2) is the oldest accepted instant.
	oldEdgeNonce := suppNonce(t, g, now)
	oldEdge := suppProof("supp-edge-old", "POST", suppURL, oldEdgeNonce, now-62)
	if _, err := g.ValidateProof(oldEdge, "POST", suppURL, suppToken, now); err != nil {
		t.Fatalf("old boundary (now-62) rejected: %v", err)
	}
	if _, err := g.ValidateProof(suppProof("supp-edge-old-too", "POST", suppURL, suppNonce(t, g, now), now-63),
		"POST", suppURL, suppToken, now); !errors.Is(err, impl.ErrProofExpired) {
		t.Fatalf("now-63 want ErrProofExpired, got %v", err)
	}
	// IAT == now+2 is the newest accepted future instant.
	futureEdgeNonce := suppNonce(t, g, now)
	futureEdge := suppProof("supp-edge-future", "POST", suppURL, futureEdgeNonce, now+2)
	if _, err := g.ValidateProof(futureEdge, "POST", suppURL, suppToken, now); err != nil {
		t.Fatalf("future boundary (now+2) rejected: %v", err)
	}
	if _, err := g.ValidateProof(suppProof("supp-edge-future-too", "POST", suppURL, suppNonce(t, g, now), now+3),
		"POST", suppURL, suppToken, now); !errors.Is(err, impl.ErrProofExpired) {
		t.Fatalf("now+3 want ErrProofExpired, got %v", err)
	}

	// Nonce TTL boundary: ExpiresAt == issue+30 is still valid at that clock.
	boundaryNonce := suppNonce(t, g, now)
	if err := g.ConsumeNonce(boundaryNonce, now+30); err != nil {
		t.Fatalf("consume at ExpiresAt (now+30): %v", err)
	}
	expiredNonce := suppNonce(t, g, now)
	p := suppProof("supp-nonce-exp", "POST", suppURL, expiredNonce, now+31)
	if _, err := g.ValidateProof(p, "POST", suppURL, suppToken, now+31); !errors.Is(err, impl.ErrNonceExpired) {
		t.Fatalf("nonce at now+31 want ErrNonceExpired, got %v", err)
	}
}

// TestSuppDPoPCacheCap4096AndPurge verifies the operational ceiling and the
// purge-then-continue turnover.
func TestSuppDPoPCacheCap4096AndPurge(t *testing.T) {
	g := suppGate(t, 4096)
	const now int64 = 1_700_005_000
	for i := 0; i < 4096; i++ {
		nonce := suppNonce(t, g, now)
		p := suppProof(fmt.Sprintf("supp-cap-%05d", i), "POST", suppURL, nonce, now)
		if _, err := g.ValidateProof(p, "POST", suppURL, suppToken, now); err != nil {
			t.Fatalf("cap proof %d: %v", i, err)
		}
	}
	tr := g.CacheTrace()
	if tr.JTIs != 4096 || tr.CacheLimit != 4096 {
		t.Fatalf("trace = %+v, want JTIs=4096 limit=4096", tr)
	}
	overNonce := suppNonce(t, g, now)
	over := suppProof("supp-cap-overflow", "POST", suppURL, overNonce, now)
	if _, err := g.ValidateProof(over, "POST", suppURL, suppToken, now); !errors.Is(err, impl.ErrCacheFull) {
		t.Fatalf("4097th proof err=%v want ErrCacheFull", err)
	}
	if tr := g.CacheTrace(); tr.JTIs > 4096 {
		t.Fatalf("JTI cache exceeded cap: %d", tr.JTIs)
	}

	removed := g.PurgeExpired(now + 63)
	if removed == 0 {
		t.Fatal("purge removed nothing")
	}
	if tr := g.CacheTrace(); tr.JTIs != 0 || tr.Nonces != 0 {
		t.Fatalf("after purge trace=%+v want empty caches", tr)
	}
	nextNonce := suppNonce(t, g, now+10_000)
	next := suppProof("supp-cap-after-purge", "POST", suppURL, nextNonce, now+10_000)
	if _, err := g.ValidateProof(next, "POST", suppURL, suppToken, now+10_000); err != nil {
		t.Fatalf("proof after purge failed: %v", err)
	}
}

// TestSuppDPoPNoncesAreRandomAndUnique checks re-issued nonces never repeat.
func TestSuppDPoPNoncesAreRandomAndUnique(t *testing.T) {
	g := suppGate(t, 4096)
	seen := make(map[string]struct{}, 5000)
	for i := 0; i < 5000; i++ {
		n := suppNonce(t, g, 1_700_006_000)
		if n == "" {
			t.Fatal("empty nonce")
		}
		if _, dup := seen[n]; dup {
			t.Fatalf("duplicate nonce after re-issue: %s", n)
		}
		seen[n] = struct{}{}
	}
}

// TestSuppDPoPEdgeInputsAndSnapshots exercises empty/extreme inputs and
// snapshot corruption without panics or state loss.
func TestSuppDPoPEdgeInputsAndSnapshots(t *testing.T) {
	// Zero-value gate is usable.
	var zero impl.DPoPProofGate
	key, err := zero.RegisterKey("z", "pk")
	if err != nil || key.KeyID != "z" {
		t.Fatalf("zero gate register: key=%+v err=%v", key, err)
	}

	g := suppGate(t, 4)
	// Empty / malformed proof fields must be rejected, never panic/accept.
	bad := []impl.DPoPProof{
		{},
		{KeyID: "key-1", JTI: "j", HTM: "POST", HTU: suppURL, Nonce: "n"}, // missing token hash
		{KeyID: "", JTI: "j", HTM: "POST", HTU: suppURL, Nonce: "n"},
		{KeyID: "key-1", JTI: "", HTM: "POST", HTU: suppURL, Nonce: "n"},
		{KeyID: "key-1", JTI: "j", HTM: "", HTU: suppURL, Nonce: "n"},
		{KeyID: "key-1", JTI: "j", HTM: "POST", HTU: "", Nonce: "n"},
		{KeyID: "key-1", JTI: "j", HTM: "POST", HTU: suppURL, Nonce: ""},
	}
	for i, p := range bad {
		if _, err := g.ValidateProof(p, "POST", suppURL, suppToken, 1_700_007_000); err == nil {
			t.Fatalf("bad proof %d accepted", i)
		}
	}

	// Extreme clock coordinates must not overflow or panic.
	for _, now := range []int64{1<<62 - 1, -1 << 62, 1 << 63 >> 1, -1 << 63} {
		n := suppNonce(t, g, now)
		p := suppProof(fmt.Sprintf("supp-extreme-%d", now), "POST", suppURL, n, now)
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic at now=%d: %v", now, r)
				}
			}()
			_, _ = g.ValidateProof(p, "POST", suppURL, suppToken, now)
			_ = g.PurgeExpired(now)
			_ = g.CacheTrace()
		}()
	}

	// Corrupt / nil snapshots are ErrBadSnapshot and preserve state.
	data, err := g.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("snapshot: %v len=%d", err, len(data))
	}
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore err=%v want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("{not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore err=%v want ErrBadSnapshot", err)
	}
	if _, ok := g.KeyInfo("key-1"); !ok {
		t.Fatal("failed restore dropped existing key")
	}
	if err := g.Restore(data); err != nil {
		t.Fatalf("valid restore: %v", err)
	}
}

// TestSuppDPoPChaosConcurrent runs mixed traffic with clock jumps and a
// concurrent purger/snapshotter under the race detector; it must finish with
// no panic and never exceed the cap.
func TestSuppDPoPChaosConcurrent(t *testing.T) {
	g := suppGate(t, 4096)
	const duration = 900 * time.Millisecond
	deadline := time.Now().Add(duration)
	var wg sync.WaitGroup
	var panics int64
	var maxJTI int64

	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				g.PurgeExpired(time.Now().Unix())
				if tr := g.CacheTrace(); int64(tr.JTIs) > atomic.LoadInt64(&maxJTI) {
					atomic.StoreInt64(&maxJTI, int64(tr.JTIs))
				}
				_, _ = g.Snapshot()
			}
		}
	}()

	var clk int64 = 1_700_008_000
	var seq int64
	for c := 0; c < 12; c++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&panics, 1)
					t.Errorf("worker %d panic: %v", worker, r)
				}
			}()
			for time.Now().Before(deadline) {
				if (atomic.AddInt64(&seq, 1) % 17) == 0 {
					atomic.AddInt64(&clk, int64(worker*137%900-450))
				}
				now := atomic.LoadInt64(&clk)
				n, err := g.IssueNonce("key-1", now)
				if err != nil {
					continue
				}
				p := suppProof(fmt.Sprintf("supp-chaos-%d-%d", worker, atomic.LoadInt64(&seq)), "POST", suppURL, n.Value, now)
				_, _ = g.ValidateProof(p, "POST", suppURL, suppToken, now)
			}
		}(c)
	}
	time.Sleep(duration + 100*time.Millisecond)
	close(stop)
	wg.Wait()
	if panics != 0 {
		t.Fatalf("chaos panics=%d", panics)
	}
	if maxJTI > 4096 {
		t.Fatalf("max JTI observed %d > 4096", maxJTI)
	}
}
