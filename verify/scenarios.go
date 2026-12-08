package main

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-auth-03"
)

// runScenarios encodes the exact failure narratives from the task brief as
// deterministic, repeatable regression assertions against the real
// implementation. It returns the number of failed assertions.
func runScenarios() int {
	failures := 0
	var crossMisjudge, removeResurrect, expiredAllow int64

	check := func(cond bool, format string, args ...any) {
		if !cond {
			failures++
			fmt.Printf("scenario FAIL: "+format+"\n", args...)
		} else {
			fmt.Printf("scenario ok: "+format+"\n", args...)
		}
	}

	expectRevoked := func(tag string, s *impl.DeltaCrlScope, issuer, scope, serial string, want bool) {
		got, err := s.Revoked(issuer, scope, serial)
		if err != nil {
			failures++
			fmt.Printf("scenario FAIL: %s: Revoked(%s,%s,%s) unexpected err=%v\n", tag, issuer, scope, serial, err)
			return
		}
		if got != want {
			failures++
			if serial == "DUP-1" || serial == "SHARED" {
				atomic.AddInt64(&crossMisjudge, 1)
			}
			fmt.Printf("scenario FAIL: %s: Revoked(%s,%s,%s)=%v want %v\n", tag, issuer, scope, serial, got, want)
		}
	}

	cfg := impl.CrlConfig{MaxEntries: 1_000_000, MaxDeltaChain: 1_000_000, MaxIssuers: 1_000_000}

	// ---- S1: two CRL issuers reuse the same serial --------------------
	// The original bug class: a serial-only index makes revoking DUP-1 in
	// ca-alpha either overwrite ca-beta's entry or reject both. The correct
	// key is (CRL issuer, certificate-issuer scope, serial).
	s1 := impl.NewDeltaCrlScope(cfg)
	s1.SetNow(1000)
	_, err := s1.LoadComplete(impl.CrlList{Issuer: "ca-alpha", Number: 10, ThisUpdate: 1000, NextUpdate: 100000,
		Entries: []impl.CrlEntry{
			{Serial: "DUP-1", Reason: "keyCompromise"},
			{Serial: "ALPHA-ONLY", Reason: "keyCompromise"},
		}})
	check(err == nil, "S1 load ca-alpha baseline: %v", err)
	_, err = s1.LoadComplete(impl.CrlList{Issuer: "ca-beta", Number: 10, ThisUpdate: 1000, NextUpdate: 100000,
		Entries: []impl.CrlEntry{
			{Serial: "DUP-1", Reason: "cACompromise"},
			{Serial: "BETA-ONLY", Reason: "cessationOfOperation"},
		}})
	check(err == nil, "S1 load ca-beta baseline: %v", err)

	expectRevoked("S1", s1, "ca-alpha", "ca-alpha", "DUP-1", true)
	expectRevoked("S1", s1, "ca-beta", "ca-beta", "DUP-1", true)
	expectRevoked("S1", s1, "ca-alpha", "ca-beta", "DUP-1", false)
	expectRevoked("S1", s1, "ca-beta", "ca-alpha", "DUP-1", false)
	expectRevoked("S1", s1, "ca-alpha", "ca-alpha", "ALPHA-ONLY", true)
	expectRevoked("S1", s1, "ca-beta", "ca-beta", "BETA-ONLY", true)
	expectRevoked("S1", s1, "ca-alpha", "ca-alpha", "BETA-ONLY", false)

	_, err = s1.MergeDelta(impl.CrlList{Issuer: "ca-alpha", Number: 11, BaseNumber: 10, Delta: true,
		ThisUpdate: 1100, NextUpdate: 100000,
		Entries: []impl.CrlEntry{{Serial: "DUP-1", Reason: "removeFromCRL"}}})
	check(err == nil, "S1 remove DUP-1 in ca-alpha: %v", err)
	expectRevoked("S1-after-alpha-remove", s1, "ca-alpha", "ca-alpha", "DUP-1", false)
	expectRevoked("S1-cross-issuer-survivor", s1, "ca-beta", "ca-beta", "DUP-1", true)
	if v, _ := s1.View("ca-alpha"); len(v.Entries) != 1 {
		failures++
		fmt.Printf("scenario FAIL: S1 ca-alpha view entries=%d want 1\n", len(v.Entries))
	}
	if v, _ := s1.View("ca-beta"); len(v.Entries) != 2 {
		failures++
		fmt.Printf("scenario FAIL: S1 ca-beta view entries=%d want 2 (must be untouched)\n", len(v.Entries))
	}

	// Same serial inside one issuer but different indirect scopes are also
	// isolated, and the default-scope removal must not touch org-alpha.
	_, err = s1.MergeDelta(impl.CrlList{Issuer: "ca-alpha", Number: 12, BaseNumber: 11, Delta: true,
		ThisUpdate: 1200, NextUpdate: 100000,
		Entries: []impl.CrlEntry{{Serial: "DUP-1", CertificateIssuer: "org-alpha", Reason: "keyCompromise"}}})
	check(err == nil, "S1 add DUP-1 under org-alpha scope: %v", err)
	expectRevoked("S1-scope", s1, "ca-alpha", "org-alpha", "DUP-1", true)
	expectRevoked("S1-scope-default-still-removed", s1, "ca-alpha", "ca-alpha", "DUP-1", false)

	_, err = s1.MergeDelta(impl.CrlList{Issuer: "ca-beta", Number: 11, BaseNumber: 10, Delta: true,
		ThisUpdate: 1100, NextUpdate: 100000,
		Entries: []impl.CrlEntry{{Serial: "DUP-1", Reason: "removeFromCRL"}}})
	check(err == nil, "S1 remove DUP-1 in ca-beta: %v", err)
	expectRevoked("S1-after-beta-remove", s1, "ca-beta", "ca-beta", "DUP-1", false)
	expectRevoked("S1-alpha-org-scope-survives", s1, "ca-alpha", "org-alpha", "DUP-1", true)
	check(crossMisjudge == 0, "S1 cross-issuer same-serial misjudgements=%d (want 0)", crossMisjudge)

	// ---- S2: removeFromCRL deletes; no resurrection; no collateral --------
	s2 := impl.NewDeltaCrlScope(cfg)
	s2.SetNow(1000)
	_, err = s2.LoadComplete(impl.CrlList{Issuer: "chain", Number: 10, ThisUpdate: 1000, NextUpdate: 5000,
		Entries: []impl.CrlEntry{
			{Serial: "100", Reason: "keyCompromise"},
			{Serial: "200", Reason: "cessationOfOperation"},
			{Serial: "300", Reason: "superseded"},
		}})
	check(err == nil, "S2 baseline load: %v", err)

	mustRemove := func(tag string, number, base int, serial string, thisUpdate int64) {
		_, merr := s2.MergeDelta(impl.CrlList{Issuer: "chain", Number: number, BaseNumber: base, Delta: true,
			ThisUpdate: thisUpdate, NextUpdate: 5000,
			Entries: []impl.CrlEntry{{Serial: serial, Reason: "removeFromCRL"}}})
		check(merr == nil, "%s remove %s merge: %v", tag, serial, merr)
		got, rerr := s2.Revoked("chain", "chain", serial)
		if rerr != nil || got {
			removeResurrect++
			failures++
			fmt.Printf("scenario FAIL: %s removed serial %s still revoked (got=%v err=%v)\n", tag, serial, got, rerr)
		}
	}

	_, err = s2.MergeDelta(impl.CrlList{Issuer: "chain", Number: 11, BaseNumber: 10, Delta: true,
		ThisUpdate: 1100, NextUpdate: 5000,
		Entries: []impl.CrlEntry{
			{Serial: "400", Reason: "keyCompromise"},
			{Serial: "200", Reason: "removeFromCRL"},
		}})
	check(err == nil, "S2 d1 add400+remove200: %v", err)
	expectRevoked("S2-d1", s2, "chain", "chain", "200", false)
	expectRevoked("S2-d1", s2, "chain", "chain", "100", true)
	expectRevoked("S2-d1", s2, "chain", "chain", "300", true)
	expectRevoked("S2-d1", s2, "chain", "chain", "400", true)

	_, err = s2.MergeDelta(impl.CrlList{Issuer: "chain", Number: 12, BaseNumber: 11, Delta: true,
		ThisUpdate: 1200, NextUpdate: 5000,
		Entries: []impl.CrlEntry{
			{Serial: "100", Reason: "removeFromCRL"},
			{Serial: "200", Reason: "keyCompromise"}, // legitimate re-revocation
		}})
	check(err == nil, "S2 d2 remove100+re-add200: %v", err)
	expectRevoked("S2-d2", s2, "chain", "chain", "100", false)
	expectRevoked("S2-d2-revoke", s2, "chain", "chain", "200", true)
	expectRevoked("S2-d2", s2, "chain", "chain", "300", true)
	expectRevoked("S2-d2", s2, "chain", "chain", "400", true)

	mustRemove("S2-d3", 13, 12, "200", 1300)
	expectRevoked("S2-d3", s2, "chain", "chain", "100", false)
	expectRevoked("S2-d3", s2, "chain", "chain", "300", true)
	expectRevoked("S2-d3", s2, "chain", "chain", "400", true)

	// Remove of a key with no baseline must reject the WHOLE delta and leave
	// the chain head, generation and entries untouched.
	before, _ := s2.View("chain")
	_, err = s2.MergeDelta(impl.CrlList{Issuer: "chain", Number: 14, BaseNumber: 13, Delta: true,
		ThisUpdate: 1400, NextUpdate: 5000,
		Entries: []impl.CrlEntry{{Serial: "999", Reason: "removeFromCRL"}}})
	check(errors.Is(err, impl.ErrRemoveWithoutBase), "S2 remove-without-base -> ErrRemoveWithoutBase (got %v)", err)
	after, _ := s2.View("chain")
	check(after.Generation == before.Generation && len(after.DeltaNumbers) == 3,
		"S2 rejected remove leaves gen=%d deltas=%d (want gen=%d deltas=3)", after.Generation, len(after.DeltaNumbers), before.Generation)
	expectRevoked("S2-after-reject", s2, "chain", "chain", "300", true)
	expectRevoked("S2-after-reject", s2, "chain", "chain", "400", true)
	check(removeResurrect == 0, "S2 remove-reason resurrections=%d (want 0)", removeResurrect)

	// ---- S3: consecutive deltas with slight reordering -------------------
	s3 := impl.NewDeltaCrlScope(cfg)
	s3.SetNow(1000)
	_, _ = s3.LoadComplete(impl.CrlList{Issuer: "chain3", Number: 10, ThisUpdate: 1000, NextUpdate: 9999,
		Entries: []impl.CrlEntry{{Serial: "X", Reason: "keyCompromise"}}})

	_, err = s3.MergeDelta(impl.CrlList{Issuer: "chain3", Number: 12, BaseNumber: 10, Delta: true,
		ThisUpdate: 1200, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "P1", Reason: "keyCompromise"}}})
	check(errors.Is(err, impl.ErrNumberMismatch), "S3 gap 10->12 rejected (got %v)", err)
	_, err = s3.MergeDelta(impl.CrlList{Issuer: "chain3", Number: 12, BaseNumber: 11, Delta: true,
		ThisUpdate: 1200, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "P1", Reason: "keyCompromise"}}})
	check(errors.Is(err, impl.ErrNumberMismatch), "S3 wrong base 11 at head10 rejected (got %v)", err)
	v3, _ := s3.View("chain3")
	check(v3.Generation == 1 && len(v3.DeltaNumbers) == 0, "S3 disordered attempts leave baseline view gen=1")

	_, err = s3.MergeDelta(impl.CrlList{Issuer: "chain3", Number: 11, BaseNumber: 10, Delta: true,
		ThisUpdate: 1100, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "P1", Reason: "keyCompromise"}}})
	check(err == nil, "S3 in-order delta 11 after rejected gap: %v", err)
	_, err = s3.MergeDelta(impl.CrlList{Issuer: "chain3", Number: 13, BaseNumber: 11, Delta: true,
		ThisUpdate: 1300, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "P2", Reason: "keyCompromise"}}})
	check(errors.Is(err, impl.ErrNumberMismatch), "S3 gap 11->13 rejected (got %v)", err)
	_, err = s3.MergeDelta(impl.CrlList{Issuer: "chain3", Number: 12, BaseNumber: 11, Delta: true,
		ThisUpdate: 1200, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "P2", Reason: "keyCompromise"}}})
	check(err == nil, "S3 delta 12 fills gap: %v", err)
	_, err = s3.MergeDelta(impl.CrlList{Issuer: "chain3", Number: 13, BaseNumber: 12, Delta: true,
		ThisUpdate: 1300, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "P3", Reason: "keyCompromise"}}})
	check(err == nil, "S3 delta 13 continues: %v", err)
	v3, _ = s3.View("chain3")
	check(fmt.Sprint(v3.DeltaNumbers) == "[11 12 13]", "S3 chain numbers=%v want [11 12 13]", v3.DeltaNumbers)
	check(len(v3.Entries) == 4, "S3 final entries=%d want 4 (X,P1,P2,P3)", len(v3.Entries))
	for _, serial := range []string{"X", "P1", "P2", "P3"} {
		expectRevoked("S3", s3, "chain3", "chain3", serial, true)
	}

	// ThisUpdate older than chain head is rejected; equal is accepted.
	_, err = s3.MergeDelta(impl.CrlList{Issuer: "chain3", Number: 14, BaseNumber: 13, Delta: true,
		ThisUpdate: 1290, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "STALE", Reason: "keyCompromise"}}})
	check(errors.Is(err, impl.ErrInvalidList), "S3 stale ThisUpdate rejected (got %v)", err)
	_, err = s3.MergeDelta(impl.CrlList{Issuer: "chain3", Number: 14, BaseNumber: 13, Delta: true,
		ThisUpdate: 1300, NextUpdate: 9999, Entries: []impl.CrlEntry{{Serial: "EQUAL-TU", Reason: "keyCompromise"}}})
	check(err == nil, "S3 ThisUpdate equal to head accepted: %v", err)

	// ---- S4: expiry boundary and fail-closed reads ----------------------
	s4 := impl.NewDeltaCrlScope(impl.CrlConfig{})
	s4.SetNow(1000)
	_, err = s4.LoadComplete(impl.CrlList{Issuer: "exp", Number: 1, ThisUpdate: 1000, NextUpdate: 2000,
		Entries: []impl.CrlEntry{{Serial: "SER-1", Reason: "keyCompromise"}}})
	check(err == nil, "S4 baseline: %v", err)

	probeExpiry := func(now int64, wantErr error, wantRevoked bool, tag string) {
		s4.SetNow(now)
		got, gerr := s4.Revoked("exp", "exp", "SER-1")
		if wantErr != nil {
			if !errors.Is(gerr, wantErr) {
				expiredAllow++
				failures++
				fmt.Printf("scenario FAIL: S4 %s now=%d err=%v want %v\n", tag, now, gerr, wantErr)
			}
			if got {
				expiredAllow++
				failures++
				fmt.Printf("scenario FAIL: S4 %s now=%d returned revoked=true under expiry\n", tag, now)
			}
			return
		}
		if gerr != nil || got != wantRevoked {
			failures++
			fmt.Printf("scenario FAIL: S4 %s now=%d got rev=%v err=%v want rev=%v err=nil\n", tag, now, got, gerr, wantRevoked)
		}
	}
	probeExpiry(1999, nil, true, "before boundary")
	probeExpiry(2000, impl.ErrViewExpired, false, "at boundary")
	probeExpiry(2001, impl.ErrViewExpired, false, "after boundary")

	// A fresh delta with a later NextUpdate refreshes the view window.
	s4.SetNow(1500)
	_, err = s4.MergeDelta(impl.CrlList{Issuer: "exp", Number: 2, BaseNumber: 1, Delta: true,
		ThisUpdate: 1500, NextUpdate: 3000, Entries: []impl.CrlEntry{{Serial: "SER-2", Reason: "keyCompromise"}}})
	check(err == nil, "S4 refresh delta at now=1500 NextUpdate=3000: %v", err)
	probeExpiry(2999, nil, true, "refreshed before boundary")
	if got, _ := s4.Revoked("exp", "exp", "SER-2"); !got {
		failures++
		fmt.Println("scenario FAIL: S4 SER-2 not revoked in refreshed window")
	}
	probeExpiry(3000, impl.ErrViewExpired, false, "refreshed at boundary")

	// A delta already expired at merge time is rejected atomically.
	before4, _ := s4.View("exp")
	_, err = s4.MergeDelta(impl.CrlList{Issuer: "exp", Number: 3, BaseNumber: 2, Delta: true,
		ThisUpdate: 3000, NextUpdate: 3000, Entries: []impl.CrlEntry{{Serial: "SER-3", Reason: "keyCompromise"}}})
	check(errors.Is(err, impl.ErrViewExpired), "S4 expired-at-merge delta -> ErrViewExpired (got %v)", err)
	after4, _ := s4.View("exp")
	check(after4.Generation == before4.Generation && len(after4.DeltaNumbers) == 1,
		"S4 expired merge rejected without state change gen=%d deltas=%d", after4.Generation, len(after4.DeltaNumbers))

	// Rebuild from the complete list (NextUpdate=2000) cannot un-expire.
	_, err = s4.Rebuild("exp")
	check(err == nil, "S4 rebuild: %v", err)
	probeExpiry(3000, impl.ErrViewExpired, false, "rebuilt still expired")
	// Clock correction restores reads; the store is not permanently poisoned.
	probeExpiry(1000, nil, true, "clock rollback recovery")
	check(expiredAllow == 0, "S4 expired-view false allows=%d (want 0)", expiredAllow)

	fmt.Printf("scenarios: failures=%d crossMisjudge=%d removeResurrect=%d expiredAllow=%d\n",
		failures, crossMisjudge, removeResurrect, expiredAllow)
	return failures
}

// runConcurrentInvariants hammers one store with a strict add-only chain
// writer and many readers while asserting every published snapshot is
// internally consistent and stays a stable, queryable point-in-time view.
func runConcurrentInvariants(duration time.Duration) int {
	failures := int64(0)
	var stop int32
	var wg sync.WaitGroup

	s := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 1_000_000_000, MaxDeltaChain: 1_000_000_000, MaxIssuers: 1000})
	s.SetNow(1000)
	_, err := s.LoadComplete(impl.CrlList{Issuer: "inv", Number: 10, ThisUpdate: 1000, NextUpdate: 10_000_000,
		Entries: []impl.CrlEntry{{Serial: "BASE", Reason: "keyCompromise"}, {Serial: "SHARED", Reason: "keyCompromise"}}})
	if err != nil {
		fmt.Println("invariants: seed load:", err)
		return 99
	}
	_, _ = s.LoadComplete(impl.CrlList{Issuer: "inv2", Number: 10, ThisUpdate: 1000, NextUpdate: 10_000_000,
		Entries: []impl.CrlEntry{{Serial: "SHARED", Reason: "cACompromise"}}})

	wg.Add(1)
	go func() {
		defer wg.Done()
		head := 10
		for atomic.LoadInt32(&stop) == 0 {
			list := impl.CrlList{Issuer: "inv", Number: head + 1, BaseNumber: head, Delta: true,
				ThisUpdate: int64(1100 + head), NextUpdate: 10_000_000,
				Entries: []impl.CrlEntry{{Serial: fmt.Sprintf("E-%d", head), Reason: "keyCompromise"}}}
			if _, merr := s.MergeDelta(list); merr == nil {
				head++
			}
		}
	}()

	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for atomic.LoadInt32(&stop) == 0 {
				for _, issuer := range []string{"inv", "inv2"} {
					v, ok := s.View(issuer)
					if !ok {
						atomic.AddInt64(&failures, 1)
						continue
					}
					checksum := viewChecksum(v)
					seenKeys := map[string]struct{}{}
					scopeSet := map[string]struct{}{}
					for _, e := range v.Entries {
						key := e.Issuer + "\x00" + e.Serial
						if _, dup := seenKeys[key]; dup {
							atomic.AddInt64(&failures, 1)
							fmt.Printf("invariants: duplicate key in snapshot %s\n", key)
						}
						seenKeys[key] = struct{}{}
						scopeSet[e.Issuer] = struct{}{}
						// Add-only workload: every entry of a published snapshot
						// must still resolve as revoked in the current state.
						got, gerr := s.Revoked(issuer, e.Issuer, e.Serial)
						if gerr != nil || !got {
							atomic.AddInt64(&failures, 1)
							fmt.Printf("invariants: snapshot entry %s/%s not queryable got=%v err=%v\n", issuer, key, got, gerr)
						}
					}
					if len(v.Scopes) != len(scopeSet) {
						atomic.AddInt64(&failures, 1)
						fmt.Printf("invariants: Scopes len %d != distinct entry scopes %d\n", len(v.Scopes), len(scopeSet))
					}
					for _, sc := range v.Scopes {
						if _, ok := scopeSet[sc]; !ok {
							atomic.AddInt64(&failures, 1)
							fmt.Printf("invariants: scope %q listed without entries\n", sc)
						}
					}
					runtime.Gosched()
					if viewChecksum(v) != checksum {
						atomic.AddInt64(&failures, 1)
						fmt.Println("invariants: published snapshot mutated")
					}
				}
			}
		}()
	}

	time.Sleep(duration)
	atomic.StoreInt32(&stop, 1)
	wg.Wait()
	fmt.Printf("invariants: duration=%s failures=%d\n", duration, atomic.LoadInt64(&failures))
	return int(atomic.LoadInt64(&failures))
}
