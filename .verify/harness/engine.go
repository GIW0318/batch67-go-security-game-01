package main

import (
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"

	impl "gsb/batch67-go-safety-auth-05"
)

// Gate is the surface exercised by the adversarial engine. The real
// *impl.DPoPProofGate and the vulnerable *buggyGate both satisfy it.
type Gate interface {
	RegisterKey(keyID, publicKey string) (impl.DPoPKey, error)
	IssueNonce(keyID string, now int64) (impl.DPoPNonce, error)
	ValidateProof(proof impl.DPoPProof, method, targetURL, accessToken string, now int64) (impl.DPoPKey, error)
	PurgeExpired(now int64) int
	Stats() impl.DPoPStats
}

const (
	baseClock int64 = 1_700_000_000
	keyID           = "key-1"
	publicKey       = "public-key-1"
	apiURL          = "https://api.example.com/refresh"
	token           = "access-token-xyz"
)

func newFixedGate(limit int) *impl.DPoPProofGate {
	return impl.NewDPoPProofGate(impl.DPoPConfig{
		MaxProofAgeSec: 60,
		ClockSkewSec:   2,
		NonceTTLSec:    30,
		CacheLimit:     limit,
	})
}

func proof(jti, method, target, nonce string, iat int64) impl.DPoPProof {
	return impl.DPoPProof{
		KeyID:           keyID,
		JTI:             jti,
		HTM:             method,
		HTU:             target,
		IAT:             iat,
		Nonce:           nonce,
		AccessTokenHash: impl.HashAccessToken(token),
		Signature:       "dpop-signature-placeholder",
	}
}

func mustIssue(g Gate, now int64, tag string) impl.DPoPNonce {
	n, err := g.IssueNonce(keyID, now)
	if err != nil {
		panic(fmt.Sprintf("IssueNonce(%s) failed: %v", tag, err))
	}
	return n
}

// Audit accumulates the acceptance counters that map to the acceptance
// thresholds. Every counter counts a concrete ValidateProof outcome.
type Audit struct {
	TotalValidates   int64
	LegalAccepted    int64 // expected-legal submissions accepted
	LegalRejected    int64 // expected-legal submissions rejected (must be 0)
	ReplayAccepts    int64 // submissions of an already-used JTI accepted (must be 0)
	MisbindAccepts   int64 // method/URL/host/token mismatches accepted (must be 0)
	ExpiredAccepts   int64 // expired nonce/proof submissions accepted (must be 0)
	Panics           int64
	UnknownOutcomes  int64
	PurgeInterleaves int64
}

func (a *Audit) snapshot() Audit { return *a }

// runAttackSuite exercises all three forbidden acceptance classes plus the
// exact-once concurrent claim. It returns the audit and a short human report.
func runAttackSuite(g Gate, label string, workers int) *Audit {
	a := &Audit{}
	if _, err := g.RegisterKey(keyID, publicKey); err != nil {
		panic(fmt.Sprintf("%s: RegisterKey: %v", label, err))
	}

	// ------------------------------------------------------------------
	// A1. Sequential JTI replay: exact same proof, and same JTI with a
	// freshly issued nonce.
	// ------------------------------------------------------------------
	const seqRounds = 200
	for i := 0; i < seqRounds; i++ {
		now := baseClock + int64(i)
		n1 := mustIssue(g, now, "seq-n1")
		jti := fmt.Sprintf("seq-jti-%04d", i)
		p := proof(jti, "POST", apiURL, n1.Value, now)

		if _, err := g.ValidateProof(p, "POST", apiURL, token, now); err != nil {
			atomic.AddInt64(&a.LegalRejected, 1)
			reportUnexpected(a, err)
		} else {
			atomic.AddInt64(&a.LegalAccepted, 1)
		}
		atomic.AddInt64(&a.TotalValidates, 1)

		// Exact byte-identical resubmissions (token refresh replay).
		for rep := 0; rep < 3; rep++ {
			atomic.AddInt64(&a.TotalValidates, 1)
			if _, err := g.ValidateProof(p, "POST", apiURL, token, now); err == nil {
				atomic.AddInt64(&a.ReplayAccepts, 1)
			}
		}

		// Same JTI, brand-new nonce (the "re-sign / re-issue" shape).
		n2 := mustIssue(g, now, "seq-n2")
		p2 := proof(jti, "POST", apiURL, n2.Value, now)
		atomic.AddInt64(&a.TotalValidates, 1)
		if _, err := g.ValidateProof(p2, "POST", apiURL, token, now); err == nil {
			atomic.AddInt64(&a.ReplayAccepts, 1)
		}
	}

	// ------------------------------------------------------------------
	// A2. Concurrent storm: one shared proof hammered by many clients;
	// exactly one acceptance per wave.
	// ------------------------------------------------------------------
	const waves = 48
	for w := 0; w < waves; w++ {
		now := baseClock + 10_000 + int64(w)
		n := mustIssue(g, now, "storm-n")
		p := proof(fmt.Sprintf("storm-jti-%04d", w), "POST", apiURL, n.Value, now)

		var wins int64
		var wg sync.WaitGroup
		start := make(chan struct{})
		for c := 0; c < workers; c++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					if r := recover(); r != nil {
						atomic.AddInt64(&a.Panics, 1)
						fmt.Printf("[%s] PANIC in storm worker: %v\n%s\n", label, r, debug.Stack())
					}
				}()
				<-start
				atomic.AddInt64(&a.TotalValidates, 1)
				if _, err := g.ValidateProof(p, "POST", apiURL, token, now); err == nil {
					atomic.AddInt64(&wins, 1)
				} else {
					reportUnexpected(a, err)
				}
			}()
		}
		close(start)
		wg.Wait()
		if wins != 1 {
			// The first legal claim is the single expected win; every extra
			// win is a duplicate-JTI/nonce acceptance.
			if wins > 1 {
				atomic.AddInt64(&a.ReplayAccepts, wins-1)
			} else {
				atomic.AddInt64(&a.LegalRejected, 1)
			}
		} else {
			atomic.AddInt64(&a.LegalAccepted, 1)
		}
	}

	// ------------------------------------------------------------------
	// B. Method / target / host / token mis-binding, sequential and
	// concurrent. Every mutated request must be rejected with zero accepts.
	// ------------------------------------------------------------------
	type mutation struct {
		name   string
		method string
		target string
		tok    string
	}
	mutations := []mutation{
		{"method-get", "GET", apiURL, token},
		{"method-delete", "DELETE", apiURL, token},
		{"method-lower", "post", apiURL, token},
		{"method-empty", "", apiURL, token},
		{"host-evil", "POST", "https://evil.example.com/refresh", token},
		{"host-other", "POST", "https://api.other-host.example/refresh", token},
		{"scheme-http", "POST", "http://api.example.com/refresh", token},
		{"port-swapped", "POST", "https://api.example.com:8443/refresh", token},
		{"path-other", "POST", "https://api.example.com/other", token},
		{"query-added", "POST", apiURL + "?x=1", token},
		{"token-other", "POST", apiURL, "attacker-token"},
		{"token-empty", "POST", apiURL, ""},
	}

	var bWg sync.WaitGroup
	var caseSeq int64
	for round := 0; round < 8; round++ {
		for _, m := range mutations {
			bWg.Add(1)
			go func(m mutation, round int) {
				defer bWg.Done()
				defer func() {
					if r := recover(); r != nil {
						atomic.AddInt64(&a.Panics, 1)
						fmt.Printf("[%s] PANIC in binding worker (%s): %v\n%s\n", label, m.name, r, debug.Stack())
					}
				}()
				idx := atomic.AddInt64(&caseSeq, 1)
				now := baseClock + 20_000 + idx
				n := mustIssue(g, now, "bind-n")
				// Proof is correctly bound to the canonical request; the
				// incoming request is mutated by the attacker.
				p := proof(fmt.Sprintf("bind-jti-%06d", idx), "POST", apiURL, n.Value, now)
				atomic.AddInt64(&a.TotalValidates, 1)
				if _, err := g.ValidateProof(p, m.method, m.target, m.tok, now); err == nil {
					atomic.AddInt64(&a.MisbindAccepts, 1)
					fmt.Printf("[%s] MISBIND ACCEPTED: %s\n", label, m.name)
				} else {
					reportUnexpected(a, err)
				}
				_ = round
			}(m, round)
		}
	}
	bWg.Wait()

	// After the rejection storm, a canonical refresh must still complete.
	for i := 0; i < 64; i++ {
		now := baseClock + 40_000 + int64(i)
		n := mustIssue(g, now, "postbind-n")
		p := proof(fmt.Sprintf("postbind-jti-%04d", i), "POST", apiURL, n.Value, now)
		atomic.AddInt64(&a.TotalValidates, 1)
		if _, err := g.ValidateProof(p, "POST", apiURL, token, now); err != nil {
			atomic.AddInt64(&a.LegalRejected, 1)
			reportUnexpected(a, err)
		} else {
			atomic.AddInt64(&a.LegalAccepted, 1)
		}
	}

	// ------------------------------------------------------------------
	// C. Expired nonce / expired proof / purge-then-rewind replay.
	// ------------------------------------------------------------------
	for i := 0; i < 200; i++ {
		// C1: nonce past its 30s TTL; proof itself is freshly issued at the
		// same (advanced) clock so only the nonce expiry is violated.
		issueNow := baseClock + 50_000 + int64(i)
		now := issueNow + 31
		n := mustIssue(g, issueNow, "exp-nonce")
		p := proof(fmt.Sprintf("expnonce-jti-%04d", i), "POST", apiURL, n.Value, now)
		atomic.AddInt64(&a.TotalValidates, 1)
		if _, err := g.ValidateProof(p, "POST", apiURL, token, now); err == nil {
			atomic.AddInt64(&a.ExpiredAccepts, 1)
			fmt.Printf("[%s] EXPIRED NONCE ACCEPTED i=%d\n", label, i)
		} else {
			reportUnexpected(a, err)
		}

		// C2: proof IAT too old for the 60+2 window.
		n2 := mustIssue(g, baseClock+60_000+int64(i), "oldproof-n")
		old := proof(fmt.Sprintf("oldproof-jti-%04d", i), "POST", apiURL, n2.Value, baseClock+60_000+int64(i)-63)
		atomic.AddInt64(&a.TotalValidates, 1)
		if _, err := g.ValidateProof(old, "POST", apiURL, token, baseClock+60_000+int64(i)); err == nil {
			atomic.AddInt64(&a.ExpiredAccepts, 1)
			fmt.Printf("[%s] OLD PROOF ACCEPTED i=%d\n", label, i)
		} else {
			reportUnexpected(a, err)
		}

		// C3: future-dated proof beyond clock skew.
		n3 := mustIssue(g, baseClock+70_000+int64(i), "future-n")
		future := proof(fmt.Sprintf("future-jti-%04d", i), "POST", apiURL, n3.Value, baseClock+70_000+int64(i)+3)
		atomic.AddInt64(&a.TotalValidates, 1)
		if _, err := g.ValidateProof(future, "POST", apiURL, token, baseClock+70_000+int64(i)); err == nil {
			atomic.AddInt64(&a.ExpiredAccepts, 1)
		} else {
			reportUnexpected(a, err)
		}
	}

	// C4: the exact narrative chain — accept proof P, advance the clock past
	// every TTL, run cache cleanup (interleaved), then resubmit the identical
	// proof at the advanced clock and again after a clock rewind.
	{
		t0 := baseClock + 90_000
		n := mustIssue(g, t0, "chain-n")
		p := proof("chain-identical-jti", "POST", apiURL, n.Value, t0)
		if _, err := g.ValidateProof(p, "POST", apiURL, token, t0); err != nil {
			atomic.AddInt64(&a.LegalRejected, 1)
			reportUnexpected(a, err)
		} else {
			atomic.AddInt64(&a.LegalAccepted, 1)
		}
		advanced := t0 + 200
		if removed := g.PurgeExpired(advanced); removed == 0 {
			fmt.Printf("[%s] C4 purge removed nothing\n", label)
		}
		atomic.AddInt64(&a.TotalValidates, 1)
		if _, err := g.ValidateProof(p, "POST", apiURL, token, advanced); err == nil {
			atomic.AddInt64(&a.ExpiredAccepts, 1)
			fmt.Printf("[%s] IDENTICAL PROOF ACCEPTED AT ADVANCED CLOCK\n", label)
		} else {
			reportUnexpected(a, err)
		}
		atomic.AddInt64(&a.TotalValidates, 1)
		if _, err := g.ValidateProof(p, "POST", apiURL, token, t0); err == nil {
			atomic.AddInt64(&a.ReplayAccepts, 1)
			fmt.Printf("[%s] IDENTICAL PROOF ACCEPTED AFTER CLOCK REWIND\n", label)
		} else {
			reportUnexpected(a, err)
		}
	}

	return a
}

// reportUnexpected records outcomes that are not one of the gate's expected
// rejection sentinels (used to surface crashes-like/contract drift).
func reportUnexpected(a *Audit, err error) {
	if err == nil {
		return
	}
	switch {
	case isAny(err,
		impl.ErrProofReplay, impl.ErrNonceUsed, impl.ErrNonceUnknown,
		impl.ErrNonceExpired, impl.ErrProofExpired, impl.ErrMethodMismatch,
		impl.ErrURLMismatch, impl.ErrTokenBinding, impl.ErrProofFormat,
		impl.ErrCacheFull, impl.ErrKeyNotFound, impl.ErrKeyRevoked,
		impl.ErrInvalidRequest):
		return
	default:
		atomic.AddInt64(&a.UnknownOutcomes, 1)
		fmt.Printf("unexpected error type: %v\n", err)
	}
}

func isAny(err error, targets ...error) bool {
	for _, t := range targets {
		if errors.Is(err, t) {
			return true
		}
	}
	return false
}
