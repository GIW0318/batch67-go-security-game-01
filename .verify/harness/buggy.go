package main

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	impl "gsb/batch67-go-safety-auth-05"
)

// buggyGate is a deliberately vulnerable reference model of the failure
// classes described by the task narrative. It exists ONLY to prove that the
// adversarial engine can reproduce the vulnerabilities (non-zero violation
// counters on the bad implementation) and to localize each root cause. It is
// not the delivered solution.
//
// Flaws modelled:
//  1. Method/URL/host/token binding is not enforced at all.
//  2. Proof time window and nonce expiry are not enforced.
//  3. JTI dedup is check-then-act with the claim in a separate critical
//     section (TOCTOU), so concurrent refresh storms can accept the same
//     identifier more than once; purge also drops the dedup state and the
//     deterministic nonce sequence restarts, extending the replay window.
type buggyGate struct {
	mu        sync.Mutex
	keys      map[string]bool
	nonces    map[string]buggyNonce
	jtis      map[string]bool
	nonceSeq  int64
	validated int64
	rejected  int64
}

type buggyNonce struct {
	Value     string
	KeyID     string
	ExpiresAt int64
	Used      bool
}

func newBuggyGate() *buggyGate {
	return &buggyGate{
		keys:   make(map[string]bool),
		nonces: make(map[string]buggyNonce),
		jtis:   make(map[string]bool),
	}
}

func (b *buggyGate) RegisterKey(keyID, publicKey string) (impl.DPoPKey, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if keyID == "" || publicKey == "" {
		return impl.DPoPKey{}, impl.ErrInvalidRequest
	}
	if b.keys[keyID] {
		return impl.DPoPKey{}, impl.ErrKeyExists
	}
	b.keys[keyID] = true
	return impl.DPoPKey{KeyID: keyID, PublicKey: publicKey, Generation: 1}, nil
}

func (b *buggyGate) IssueNonce(keyID string, now int64) (impl.DPoPNonce, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.keys[keyID] {
		return impl.DPoPNonce{}, impl.ErrKeyNotFound
	}
	// Deterministic sequence: cleanup that resets the generator reproduces
	// "re-issued proof is identical to the previous round".
	seq := atomic.AddInt64(&b.nonceSeq, 1)
	value := fmt.Sprintf("buggy-nonce-%d", seq)
	n := buggyNonce{Value: value, KeyID: keyID, ExpiresAt: now + 30}
	b.nonces[value] = n
	return impl.DPoPNonce{Value: value, KeyID: keyID, ExpiresAt: n.ExpiresAt}, nil
}

func (b *buggyGate) ValidateProof(p impl.DPoPProof, method, targetURL, accessToken string, now int64) (impl.DPoPKey, error) {
	// Flaw 1+2: no binding, time or nonce-expiry checks.

	b.mu.Lock()
	if !b.keys[p.KeyID] {
		b.mu.Unlock()
		atomic.AddInt64(&b.rejected, 1)
		return impl.DPoPKey{}, impl.ErrKeyNotFound
	}
	_, seen := b.jtis[p.JTI]
	b.mu.Unlock()

	if seen {
		atomic.AddInt64(&b.rejected, 1)
		return impl.DPoPKey{}, impl.ErrProofReplay
	}

	// TOCTOU window: the dedup decision and the commit are not atomic.
	runtime.Gosched()

	b.mu.Lock()
	// Flaw 3 (commit without re-check): concurrent losers all reach here.
	b.jtis[p.JTI] = true
	if n, ok := b.nonces[p.Nonce]; ok {
		n.Used = true
		b.nonces[p.Nonce] = n
	}
	b.mu.Unlock()

	atomic.AddInt64(&b.validated, 1)
	return impl.DPoPKey{KeyID: p.KeyID}, nil
}

func (b *buggyGate) PurgeExpired(now int64) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	removed := 0
	for v, n := range b.nonces {
		if n.ExpiresAt < now {
			delete(b.nonces, v)
			removed++
		}
	}
	for j := range b.jtis {
		// The buggy cleaner drops replay identifiers together with expired
		// records without any retention tied to the proof window.
		delete(b.jtis, j)
		removed++
	}
	// Reset the deterministic generator so the next "issue" repeats values.
	atomic.StoreInt64(&b.nonceSeq, 0)
	return removed
}

func (b *buggyGate) Stats() impl.DPoPStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return impl.DPoPStats{Keys: len(b.keys), Validated: int(b.validated), Rejected: int(b.rejected)}
}
