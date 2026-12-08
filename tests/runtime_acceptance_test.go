package task

import (
	"bytes"
	"errors"
	"os"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-18"
)

var runtimeAcceptNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func runtimeAcceptanceEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("AGE_RUNTIME_ACCEPTANCE") == "" {
		t.Skip("set AGE_RUNTIME_ACCEPTANCE=1 to run runtime acceptance")
	}
}

func runtimeAttestation(t *testing.T, cfg impl.AgeConfig) *impl.AgePredicateAttestation {
	t.Helper()
	a := impl.NewAgePredicateAttestation(cfg)
	a.SetNow(runtimeAcceptNow)
	return a
}

func runtimeIssue(t *testing.T, a *impl.AgePredicateAttestation, issuer, purpose string, threshold, status int) impl.AgeCredential {
	t.Helper()
	cred, err := a.IssueCredential(impl.CredentialRequest{
		Issuer:      issuer,
		Threshold:   threshold,
		Purpose:     purpose,
		NotBefore:   runtimeAcceptNow.Add(-time.Hour),
		NotAfter:    runtimeAcceptNow.Add(time.Hour),
		HolderKey:   []byte("runtime-holder-secret"),
		StatusIndex: status,
	})
	if err != nil {
		t.Fatalf("IssueCredential: %v", err)
	}
	return cred
}

func runtimePresent(t *testing.T, a *impl.AgePredicateAttestation, verifier string, requiredThreshold int, purpose string, cred impl.AgeCredential) (impl.VerifyResult, error) {
	t.Helper()
	session, err := a.BeginVerification(verifier, requiredThreshold, purpose)
	if err != nil {
		t.Fatalf("BeginVerification: %v", err)
	}
	proof, err := a.ProveHolder(cred, session.Challenge)
	if err != nil {
		t.Fatalf("ProveHolder: %v", err)
	}
	return a.Present(session.SessionID, cred, proof)
}

func TestRuntimeAcceptance100KNoFalseAllow(t *testing.T) {
	runtimeAcceptanceEnabled(t)
	const presentations = 100000
	cfg := impl.AgeConfig{
		MaxPurposes:           4,
		MaxStatusBits:         4096,
		ChallengeTTL:          10 * time.Minute,
		MaxDailyVerifications: presentations,
	}
	a := runtimeAttestation(t, cfg)
	if err := a.RegisterIssuer("issuer-runtime", []byte("issuer-runtime-key"), 1); err != nil {
		t.Fatalf("RegisterIssuer: %v", err)
	}

	low := runtimeIssue(t, a, "issuer-runtime", "age-check", 18, 0)
	wrongPurpose := runtimeIssue(t, a, "issuer-runtime", "drive-license", 21, 1)
	revoked := runtimeIssue(t, a, "issuer-runtime", "age-check", 21, 2)
	if err := a.RevokeStatus(2); err != nil {
		t.Fatalf("RevokeStatus: %v", err)
	}

	var falseAllows, wrongErrors int
	var lowCount, purposeCount, revokedCount int
	for i := 0; i < presentations; i++ {
		var cred impl.AgeCredential
		var want error
		switch i % 3 {
		case 0:
			cred, want = low, impl.ErrThresholdUnsatisfied
			lowCount++
		case 1:
			cred, want = wrongPurpose, impl.ErrPurposeMismatch
			purposeCount++
		default:
			cred, want = revoked, impl.ErrStatusRevoked
			revokedCount++
		}
		session, err := a.BeginVerification("verifier-runtime", 21, "age-check")
		if err != nil {
			t.Fatalf("BeginVerification at %d: %v", i, err)
		}
		proof, err := a.ProveHolder(cred, session.Challenge)
		if err != nil {
			t.Fatalf("ProveHolder at %d: %v", i, err)
		}
		result, err := a.Present(session.SessionID, cred, proof)
		if err == nil || result.Passed {
			falseAllows++
		}
		if !errors.Is(err, want) {
			wrongErrors++
			if wrongErrors <= 3 {
				t.Logf("presentation %d error = %v, want %v", i, err, want)
			}
		}
	}
	if falseAllows != 0 || wrongErrors != 0 {
		t.Fatalf("false_allows=%d wrong_errors=%d", falseAllows, wrongErrors)
	}
	stats := a.Stats()
	if stats.Credentials != 3 || stats.Verifications != presentations || stats.Passed != 0 ||
		stats.Rejected != presentations || stats.Replays != 0 {
		t.Fatalf("stats = %+v", stats)
	}
	t.Logf("100k result: low=%d purpose=%d revoked=%d false_allows=0 wrong_errors=0",
		lowCount, purposeCount, revokedCount)
}

func TestRuntimePresentationCostAndLatency(t *testing.T) {
	runtimeAcceptanceEnabled(t)
	const presentations = 10000
	cfg := impl.AgeConfig{
		MaxPurposes:           1,
		MaxStatusBits:         4096,
		ChallengeTTL:          10 * time.Minute,
		MaxDailyVerifications: presentations,
	}
	a := runtimeAttestation(t, cfg)
	if err := a.RegisterIssuer("issuer-cost", []byte("issuer-cost-key"), 1); err != nil {
		t.Fatalf("RegisterIssuer: %v", err)
	}
	cred := runtimeIssue(t, a, "issuer-cost", "age-check", 21, 0)

	before := a.PresentationCosts()
	durations := make([]time.Duration, presentations)
	for i := 0; i < presentations; i++ {
		session, err := a.BeginVerification("verifier-cost", 21, "age-check")
		if err != nil {
			t.Fatalf("BeginVerification at %d: %v", i, err)
		}
		proof, err := a.ProveHolder(cred, session.Challenge)
		if err != nil {
			t.Fatalf("ProveHolder at %d: %v", i, err)
		}
		started := time.Now()
		result, err := a.Present(session.SessionID, cred, proof)
		durations[i] = time.Since(started)
		if err != nil || !result.Passed {
			t.Fatalf("valid presentation %d failed: passed=%v err=%v", i, result.Passed, err)
		}
	}
	after := a.PresentationCosts()
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99 := durations[(len(durations)*99)/100-1]
	maxLatency := durations[len(durations)-1]
	if maxLatency > 5*time.Millisecond {
		t.Fatalf("max presentation latency = %v, want <= 5ms (p99=%v)", maxLatency, p99)
	}

	deltaPresentations := after.Presentations - before.Presentations
	deltaSignatures := after.SignatureVerifications - before.SignatureVerifications
	deltaConsumptions := after.ChallengeConsumptions - before.ChallengeConsumptions
	deltaWords := after.StatusWordsQueried - before.StatusWordsQueried
	deltaBits := after.StatusBitsQueried - before.StatusBitsQueried
	if deltaPresentations != presentations {
		t.Fatalf("presentations delta = %d", deltaPresentations)
	}
	if deltaSignatures > presentations {
		t.Fatalf("signature verifications = %d for %d presentations", deltaSignatures, presentations)
	}
	if deltaConsumptions != presentations {
		t.Fatalf("challenge consumptions = %d for %d presentations", deltaConsumptions, presentations)
	}
	if deltaWords > presentations || deltaBits > uint64(4096)*presentations {
		t.Fatalf("status queries words=%d bits=%d for %d presentations", deltaWords, deltaBits, presentations)
	}
	t.Logf("cost: presentations=%d signatures=%d consumptions=%d status_words=%d status_bits=%d p99=%v max=%v",
		deltaPresentations, deltaSignatures, deltaConsumptions, deltaWords, deltaBits, p99, maxLatency)
}

func TestRuntimeReplayPrivacyAndSnapshot(t *testing.T) {
	runtimeAcceptanceEnabled(t)
	cfg := impl.AgeConfig{
		MaxPurposes:           2,
		MaxStatusBits:         64,
		ChallengeTTL:          5 * time.Minute,
		MaxDailyVerifications: 3,
	}
	a := runtimeAttestation(t, cfg)
	if err := a.RegisterIssuer("issuer-privacy", []byte("issuer-privacy-key"), 1); err != nil {
		t.Fatalf("RegisterIssuer: %v", err)
	}
	credA := runtimeIssue(t, a, "issuer-privacy", "age-check", 21, 0)
	credB := credA
	credB.CredentialID = "alternate-credential"
	credB.StatusIndex = 1
	credB.Signature = nil
	// Reissue an independently signed credential for the same holder.
	var err error
	credB, err = a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-privacy", Threshold: 21, Purpose: "age-check",
		NotBefore: runtimeAcceptNow.Add(-time.Hour), NotAfter: runtimeAcceptNow.Add(time.Hour),
		HolderKey: []byte("runtime-holder-secret"), StatusIndex: 1,
	})
	if err != nil {
		t.Fatalf("IssueCredential second: %v", err)
	}

	pA1, err := a.Pseudonym(credA, "verifier-one")
	if err != nil {
		t.Fatal(err)
	}
	pB1, err := a.Pseudonym(credB, "verifier-one")
	if err != nil {
		t.Fatal(err)
	}
	pA2, err := a.Pseudonym(credA, "verifier-two")
	if err != nil {
		t.Fatal(err)
	}
	if pA1 != pB1 {
		t.Fatalf("same holder/verifier pseudonyms differ: %q != %q", pA1, pB1)
	}
	if pA1 == pA2 {
		t.Fatalf("cross-verifier pseudonyms are linkable: %q", pA1)
	}

	session, err := a.BeginVerification("verifier-one", 21, "age-check")
	if err != nil {
		t.Fatal(err)
	}
	proof, err := a.ProveHolder(credA, session.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	result, err := a.Present(session.SessionID, credA, proof)
	if err != nil || !result.Passed || result.Pseudonym != pA1 {
		t.Fatalf("first presentation result=%+v err=%v pseudonym=%q", result, err, pA1)
	}
	proofB, err := a.ProveHolder(credB, session.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Present(session.SessionID, credB, proofB); !errors.Is(err, impl.ErrChallengeReused) {
		t.Fatalf("second-credential replay error = %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	for _, forbidden := range []string{
		`"birth"`, `"birthdate"`, `"date_of_birth"`, `"birth_date"`, `"dob"`,
		"runtime-holder-secret",
	} {
		if bytes.Contains(bytes.ToLower(data), []byte(forbidden)) {
			t.Fatalf("snapshot contains forbidden raw field %q", forbidden)
		}
	}
	restored := impl.NewAgePredicateAttestation(impl.AgeConfig{})
	restored.SetNow(runtimeAcceptNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	pAfter, err := restored.Pseudonym(credA, "verifier-one")
	if err != nil || pAfter != pA1 {
		t.Fatalf("pseudonym after restore = %q err=%v", pAfter, err)
	}
	if _, err := restored.Present(session.SessionID, credB, proofB); !errors.Is(err, impl.ErrChallengeReused) {
		t.Fatalf("replay after restore error = %v", err)
	}
}

func TestRuntimeConcurrentSingleConsumer(t *testing.T) {
	runtimeAcceptanceEnabled(t)
	const rounds = 200
	cfg := impl.AgeConfig{
		MaxPurposes:           1,
		MaxStatusBits:         64,
		ChallengeTTL:          5 * time.Minute,
		MaxDailyVerifications: rounds,
	}
	a := runtimeAttestation(t, cfg)
	if err := a.RegisterIssuer("issuer-concurrent", []byte("issuer-concurrent-key"), 1); err != nil {
		t.Fatal(err)
	}
	cred := runtimeIssue(t, a, "issuer-concurrent", "age-check", 21, 0)
	const workers = 16
	for round := 0; round < rounds; round++ {
		session, err := a.BeginVerification("verifier-concurrent", 21, "age-check")
		if err != nil {
			t.Fatalf("BeginVerification %d: %v", round, err)
		}
		proof, err := a.ProveHolder(cred, session.Challenge)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		results := make(chan error, workers)
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go func() {
				defer wg.Done()
				_, err := a.Present(session.SessionID, cred, proof)
				results <- err
			}()
		}
		wg.Wait()
		close(results)
		success, reused := 0, 0
		for err := range results {
			switch {
			case err == nil:
				success++
			case errors.Is(err, impl.ErrChallengeReused):
				reused++
			default:
				t.Fatalf("round %d unexpected error: %v", round, err)
			}
		}
		if success != 1 || reused != workers-1 {
			t.Fatalf("round %d success/reused=%d/%d", round, success, reused)
		}
	}
	stats := a.Stats()
	if stats.Passed != rounds || stats.Rejected != rounds*(workers-1) || stats.Replays != rounds*(workers-1) {
		t.Fatalf("concurrent stats = %+v", stats)
	}
}

func TestRuntimeConcurrentIndependentOnline(t *testing.T) {
	runtimeAcceptanceEnabled(t)
	const workers = 32
	const perWorker = 500
	const total = workers * perWorker
	cfg := impl.AgeConfig{
		MaxPurposes:           1,
		MaxStatusBits:         4096,
		ChallengeTTL:          5 * time.Minute,
		MaxDailyVerifications: total,
	}
	a := runtimeAttestation(t, cfg)
	if err := a.RegisterIssuer("issuer-online", []byte("issuer-online-key"), 1); err != nil {
		t.Fatal(err)
	}
	cred := runtimeIssue(t, a, "issuer-online", "age-check", 21, 0)
	runtime.GC()
	goroutinesBefore := runtime.NumGoroutine()
	errCh := make(chan error, total)
	var wg sync.WaitGroup
	wg.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func(worker int) {
			defer wg.Done()
			verifier := "verifier-online-" + strconv.Itoa(worker)
			for i := 0; i < perWorker; i++ {
				session, err := a.BeginVerification(verifier, 21, "age-check")
				if err != nil {
					errCh <- err
					return
				}
				proof, err := a.ProveHolder(cred, session.Challenge)
				if err != nil {
					errCh <- err
					return
				}
				result, err := a.Present(session.SessionID, cred, proof)
				if err != nil {
					errCh <- err
					return
				}
				if !result.Passed {
					errCh <- errors.New("presentation did not pass")
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("independent online error: %v", err)
	}
	runtime.GC()
	goroutinesAfter := runtime.NumGoroutine()
	if goroutinesAfter > goroutinesBefore+2 {
		t.Fatalf("goroutine growth: before=%d after=%d", goroutinesBefore, goroutinesAfter)
	}
	stats := a.Stats()
	if stats.Passed != total || stats.Rejected != 0 || stats.Verifications != total {
		t.Fatalf("online stats = %+v", stats)
	}
	t.Logf("online workers=%d total=%d goroutines=%d->%d", workers, total, goroutinesBefore, goroutinesAfter)
}

func BenchmarkRuntimePresent(b *testing.B) {
	cfg := impl.AgeConfig{
		MaxPurposes:           1,
		MaxStatusBits:         4096,
		ChallengeTTL:          10 * time.Minute,
		MaxDailyVerifications: b.N,
	}
	a := impl.NewAgePredicateAttestation(cfg)
	a.SetNow(runtimeAcceptNow)
	if err := a.RegisterIssuer("issuer-bench", []byte("issuer-bench-key"), 1); err != nil {
		b.Fatal(err)
	}
	cred, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-bench", Threshold: 21, Purpose: "age-check",
		NotBefore: runtimeAcceptNow.Add(-time.Hour), NotAfter: runtimeAcceptNow.Add(time.Hour),
		HolderKey: []byte("bench-holder"), StatusIndex: 0,
	})
	if err != nil {
		b.Fatal(err)
	}
	sessions := make([]string, b.N)
	proofs := make([][]byte, b.N)
	for i := 0; i < b.N; i++ {
		session, err := a.BeginVerification("verifier-bench", 21, "age-check")
		if err != nil {
			b.Fatal(err)
		}
		proof, err := a.ProveHolder(cred, session.Challenge)
		if err != nil {
			b.Fatal(err)
		}
		sessions[i] = session.SessionID
		proofs[i] = proof
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := a.Present(sessions[i], cred, proofs[i])
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestRuntimeBoundariesAndMalformedRestore(t *testing.T) {
	runtimeAcceptanceEnabled(t)
	cfg := impl.AgeConfig{
		MaxPurposes:           2,
		MaxStatusBits:         4096,
		ChallengeTTL:          5 * time.Minute,
		MaxDailyVerifications: 10,
	}
	a := runtimeAttestation(t, cfg)
	if err := a.RegisterIssuer("", []byte("key"), 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank issuer error = %v", err)
	}
	if err := a.RegisterIssuer("issuer-edge", nil, 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank key error = %v", err)
	}
	if err := a.RegisterIssuer("issuer-edge", []byte("key"), 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero generation error = %v", err)
	}
	if err := a.RegisterIssuer("issuer-edge", []byte("key"), 1); err != nil {
		t.Fatal(err)
	}
	if err := a.RegisterIssuer("issuer-edge", []byte("key"), 1); !errors.Is(err, impl.ErrTrustChainStale) {
		t.Fatalf("stale registration error = %v", err)
	}
	if _, err := a.BeginVerification("", 21, "age-check"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank verifier error = %v", err)
	}
	if _, err := a.BeginVerification("verifier-edge", 0, "age-check"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero threshold error = %v", err)
	}
	if _, err := a.BeginVerification("verifier-edge", 21, ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank purpose error = %v", err)
	}
	if err := a.RevokeStatus(-1); !errors.Is(err, impl.ErrStatusIndex) {
		t.Fatalf("negative status error = %v", err)
	}
	if err := a.RevokeStatus(4096); !errors.Is(err, impl.ErrStatusIndex) {
		t.Fatalf("status overflow error = %v", err)
	}
	if a.IsRevoked(-1) || a.IsRevoked(4096) {
		t.Fatal("out-of-range status unexpectedly revoked")
	}
	if err := a.RevokeStatus(4095); err != nil {
		t.Fatalf("last status bit: %v", err)
	}
	if !a.IsRevoked(4095) {
		t.Fatal("last status bit was not stored")
	}
	if _, err := a.Present("", impl.AgeCredential{}, nil); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("blank session error = %v", err)
	}
	if _, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-edge", Threshold: 21, Purpose: "age-check",
		NotBefore: runtimeAcceptNow.Add(-time.Hour), NotAfter: runtimeAcceptNow.Add(time.Hour),
		HolderKey: []byte("holder"), StatusIndex: 4096,
	}); !errors.Is(err, impl.ErrStatusIndex) {
		t.Fatalf("issue overflow status error = %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v", err)
	}
	if !a.IsRevoked(4095) {
		t.Fatal("malformed restore cleared state")
	}
	corrupt := append([]byte(nil), data...)
	corrupt[len(corrupt)-1] ^= 0xff
	if err := a.Restore(corrupt); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v", err)
	}
	if !a.IsRevoked(4095) {
		t.Fatal("corrupt restore cleared state")
	}
}
