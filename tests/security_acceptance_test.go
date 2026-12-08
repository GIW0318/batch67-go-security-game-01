package task

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-auth-12"
)

const (
	acceptanceMixedCount = 100000
	acceptanceTokens     = 16
	acceptanceWorkers    = 32
)

type mixedCase struct {
	Token  string
	OTP    string
	Kind   string
	Attack bool
}

type mixedWorkload struct {
	Cases []mixedCase
	Bases map[string]string
}

func sealAcceptanceOTP(tb testing.TB, key []byte, publicID, privateID string, counter, timestamp, session int, seed uint64) string {
	tb.Helper()
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint32(nonce[0:4], uint32(counter))
	binary.BigEndian.PutUint64(nonce[4:12], seed)
	otp, err := impl.SealOtp(key, impl.OtpPayload{
		PublicID:       publicID,
		PrivateID:      privateID,
		Counter:        counter,
		Timestamp:      timestamp,
		SessionCounter: session,
	}, nonce)
	if err != nil {
		tb.Fatalf("SealOtp(%s, counter=%d) failed: %v", publicID, counter, err)
	}
	return otp
}

func mutateAcceptanceOTP(tb testing.TB, otp string) string {
	tb.Helper()
	parts := strings.SplitN(otp, ".", 2)
	if len(parts) != 2 || parts[1] == "" {
		tb.Fatalf("cannot mutate malformed OTP %q", otp)
	}
	encoded := []byte(parts[1])
	if encoded[len(encoded)-1] == 'A' {
		encoded[len(encoded)-1] = 'B'
	} else {
		encoded[len(encoded)-1] = 'A'
	}
	return parts[0] + "." + string(encoded)
}

func buildMixedWorkload(t *testing.T, total int) mixedWorkload {
	t.Helper()
	workload := mixedWorkload{
		Cases: make([]mixedCase, 0, total),
		Bases: make(map[string]string, acceptanceTokens),
	}

	type tokenAttacks struct {
		Base           string
		SameCounter    string
		RollbackFar    string
		RollbackNear   string
		ForwardFar     string
		MalformedKnown string
		TamperedBase   string
	}

	attacks := make([]tokenAttacks, acceptanceTokens)
	for tokenIndex := 0; tokenIndex < acceptanceTokens; tokenIndex++ {
		publicID := fmt.Sprintf("audit-token-%02d", tokenIndex)
		privateID := "private-" + publicID
		base := sealAcceptanceOTP(t, otpKey, publicID, privateID, 1001, 1001, 1, uint64(tokenIndex)*1000+1)
		attacks[tokenIndex] = tokenAttacks{
			Base:           base,
			SameCounter:    sealAcceptanceOTP(t, otpKey, publicID, privateID, 1001, 1001, 2, uint64(tokenIndex)*1000+2),
			RollbackFar:    sealAcceptanceOTP(t, otpKey, publicID, privateID, 1, 1, 10, uint64(tokenIndex)*1000+10),
			RollbackNear:   sealAcceptanceOTP(t, otpKey, publicID, privateID, 999, 999, 11, uint64(tokenIndex)*1000+11),
			ForwardFar:     sealAcceptanceOTP(t, otpKey, publicID, privateID, 5000, 5000, 12, uint64(tokenIndex)*1000+12),
			MalformedKnown: publicID + ".not-a-valid-otp",
			TamperedBase:   mutateAcceptanceOTP(t, base),
		}
		workload.Bases[publicID] = base
	}

	unknownOTP := sealAcceptanceOTP(t, otpKey, "audit-unknown-token", "private-audit-unknown-token", 1001, 1001, 1, 999999)
	freshCounter := make([]int, acceptanceTokens)
	for index := 0; index < total; index++ {
		tokenIndex := index % acceptanceTokens
		publicID := fmt.Sprintf("audit-token-%02d", tokenIndex)
		att := attacks[tokenIndex]

		switch index % 12 {
		case 0:
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: att.Base, Kind: "exact-replay", Attack: true})
		case 1:
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: att.SameCounter, Kind: "same-counter-new-session", Attack: true})
		case 2:
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: att.RollbackFar, Kind: "counter-rollback-far", Attack: true})
		case 3:
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: att.RollbackNear, Kind: "counter-rollback-near", Attack: true})
		case 4:
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: att.ForwardFar, Kind: "counter-window-overflow", Attack: true})
		case 5:
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: att.MalformedKnown, Kind: "malformed-known", Attack: true})
		case 6:
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: "", Kind: "empty", Attack: true})
		case 7:
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: unknownOTP, Kind: "unknown-public-id", Attack: true})
		case 8:
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: att.TamperedBase, Kind: "tampered-ciphertext", Attack: true})
		default:
			counter := 1002 + freshCounter[tokenIndex]
			freshCounter[tokenIndex]++
			otp := sealAcceptanceOTP(t, otpKey, publicID, "private-"+publicID, counter, 1000+counter, counter%251, uint64(counter))
			workload.Cases = append(workload.Cases, mixedCase{Token: publicID, OTP: otp, Kind: "fresh-sequential", Attack: false})
		}
	}
	return workload
}

func runMixedWorkload(t *testing.T, workload mixedWorkload, workers int) (attackFalseAccepts, accepted int64, panicCount int64) {
	t.Helper()
	counter := impl.NewYubicoOtpCounter(impl.OtpConfig{
		ResyncWindow:  64,
		DailyLimit:    0,
		MaxFailures:   0,
		TimestampSkew: 0,
	})
	counter.SetNow(otpNow)

	for publicID, baseOTP := range workload.Bases {
		if _, err := counter.Register(impl.TokenRegistration{
			PublicID:  publicID,
			Key:       otpKey,
			PrivateID: "private-" + publicID,
			Counter:   1000,
			Timestamp: 1000,
		}); err != nil {
			t.Fatalf("register %s: %v", publicID, err)
		}
		result, err := counter.Verify(baseOTP)
		if err != nil || !result.Accepted || result.HighWater != 1001 {
			t.Fatalf("setup base for %s = %+v, %v", publicID, result, err)
		}
	}

	jobs := make(chan mixedCase)
	var wg sync.WaitGroup
	var falseAccepts atomic.Int64
	var accepts atomic.Int64
	var panics atomic.Int64
	var panicMu sync.Mutex
	var panicMessages []string

	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for submission := range jobs {
				func() {
					defer func() {
						if recovered := recover(); recovered != nil {
							panics.Add(1)
							panicMu.Lock()
							panicMessages = append(panicMessages, fmt.Sprintf("%v\n%s", recovered, debug.Stack()))
							panicMu.Unlock()
						}
					}()
					result, err := counter.Verify(submission.OTP)
					if err == nil && result.Accepted {
						accepts.Add(1)
						if submission.Attack {
							falseAccepts.Add(1)
						}
					}
				}()
			}
		}()
	}

	for _, submission := range workload.Cases {
		jobs <- submission
	}
	close(jobs)
	wg.Wait()

	if panics.Load() != 0 {
		panicMu.Lock()
		messages := strings.Join(panicMessages[:min(3, len(panicMessages))], "\n---\n")
		panicMu.Unlock()
		t.Fatalf("mixed workload panicked %d times:\n%s", panics.Load(), messages)
	}

	stats := counter.Stats()
	wantAccepted := int64(len(workload.Bases)) + accepts.Load()
	if int64(stats.Accepted) != wantAccepted {
		t.Fatalf("stats.Accepted=%d, want %d; stats=%+v", stats.Accepted, wantAccepted, stats)
	}
	return falseAccepts.Load(), accepts.Load(), panics.Load()
}

func TestAcceptanceMixed100kSequentialZeroFalseAccept(t *testing.T) {
	workload := buildMixedWorkload(t, acceptanceMixedCount)
	falseAccepts, accepted, panics := runMixedWorkload(t, workload, 1)
	t.Logf("sequential 100k: workload accepts=%d attack false accepts=%d panics=%d", accepted, falseAccepts, panics)
	if falseAccepts != 0 {
		t.Fatalf("attack false accepts = %d, want 0", falseAccepts)
	}
	if panics != 0 {
		t.Fatalf("panics = %d, want 0", panics)
	}
}

func TestAcceptanceMixed100kConcurrentZeroFalseAccept(t *testing.T) {
	workload := buildMixedWorkload(t, acceptanceMixedCount)
	falseAccepts, accepted, panics := runMixedWorkload(t, workload, acceptanceWorkers)
	t.Logf("concurrent 100k workers=%d: workload accepts=%d attack false accepts=%d panics=%d", acceptanceWorkers, accepted, falseAccepts, panics)
	if falseAccepts != 0 {
		t.Fatalf("attack false accepts = %d, want 0", falseAccepts)
	}
	if panics != 0 {
		t.Fatalf("panics = %d, want 0", panics)
	}
}

func TestAcceptanceConcurrentSameOTPExactlyOneAccept(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	otp := sealOtp(t, otpKey, "token-1", 1, 1001, 1)

	const workers = 64
	const repeatsPerWorker = 100
	var wg sync.WaitGroup
	var accepted atomic.Int64
	var unexpected atomic.Int64
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for repeat := 0; repeat < repeatsPerWorker; repeat++ {
				_, err := c.Verify(otp)
				if err == nil {
					accepted.Add(1)
					continue
				}
				if !errors.Is(err, impl.ErrOtpRejected) && !errors.Is(err, impl.ErrTokenFrozen) {
					unexpected.Add(1)
				}
			}
		}()
	}
	wg.Wait()

	if accepted.Load() != 1 {
		t.Fatalf("accepted = %d, want exactly 1", accepted.Load())
	}
	if unexpected.Load() != 0 {
		t.Fatalf("unexpected errors = %d", unexpected.Load())
	}
	if stats := c.Stats(); stats.Accepted != 1 || stats.Duplicates != workers*repeatsPerWorker-1 {
		t.Fatalf("stats = %+v, want Accepted=1 Duplicates=%d", stats, workers*repeatsPerWorker-1)
	}
}

func TestAcceptanceConcurrentUniqueCountersHighWater(t *testing.T) {
	c := newCounter(1_000_000, 0, 3)
	registerToken(t, c, "linear-token", 0, 0)

	const total = 20000
	const workers = 32
	passwords := make([]string, total)
	for index := 0; index < total; index++ {
		counter := index + 1
		passwords[index] = sealAcceptanceOTP(t, otpKey, "linear-token", "private-linear-token", counter, counter, counter%251, uint64(counter))
	}

	jobs := make(chan int)
	var wg sync.WaitGroup
	var accepted atomic.Int64
	var duplicates atomic.Int64
	var unexpected atomic.Int64
	var seenMu sync.Mutex
	seen := make(map[int]struct{}, total)

	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				result, err := c.Verify(passwords[index])
				if err == nil {
					accepted.Add(1)
					seenMu.Lock()
					if _, exists := seen[result.Counter]; exists {
						duplicates.Add(1)
					}
					seen[result.Counter] = struct{}{}
					seenMu.Unlock()
					continue
				}
				if !errors.Is(err, impl.ErrOtpRejected) && !errors.Is(err, impl.ErrResyncRequired) && !errors.Is(err, impl.ErrTokenFrozen) {
					unexpected.Add(1)
				}
			}
		}()
	}

	for index := 0; index < total; index++ {
		jobs <- index
	}
	close(jobs)
	wg.Wait()

	record, ok := c.Token("linear-token")
	if !ok {
		t.Fatal("linear token missing")
	}
	if record.Counter != total {
		t.Fatalf("final high water = %d, want %d", record.Counter, total)
	}
	if duplicates.Load() != 0 {
		t.Fatalf("duplicate accepted counters = %d, want 0", duplicates.Load())
	}
	if unexpected.Load() != 0 {
		t.Fatalf("unexpected verification errors = %d", unexpected.Load())
	}
	stats := c.Stats()
	if int64(stats.Accepted) != accepted.Load() || len(seen) != int(accepted.Load()) {
		t.Fatalf("accepted=%d seen=%d stats.Accepted=%d", accepted.Load(), len(seen), stats.Accepted)
	}
}

func TestAcceptanceCloneEvidenceAndBoundaries(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "clone-token", 1000, 1000)
	base := sealAcceptanceOTP(t, otpKey, "clone-token", "private-clone-token", 1001, 1001, 1, 1)
	if _, err := c.Verify(base); err != nil {
		t.Fatalf("base verify: %v", err)
	}
	sameCounterNewSession := sealAcceptanceOTP(t, otpKey, "clone-token", "private-clone-token", 1001, 1001, 2, 2)
	if _, err := c.Verify(sameCounterNewSession); !errors.Is(err, impl.ErrTokenFrozen) {
		t.Fatalf("same counter/new session error = %v, want ErrTokenFrozen", err)
	}
	record, ok := c.Token("clone-token")
	if !ok || !record.Frozen {
		t.Fatalf("clone record = %+v ok=%v, want frozen", record, ok)
	}
	freshAfterClone := sealAcceptanceOTP(t, otpKey, "clone-token", "private-clone-token", 1002, 1002, 3, 3)
	if _, err := c.Verify(freshAfterClone); !errors.Is(err, impl.ErrTokenFrozen) {
		t.Fatalf("fresh OTP after clone freeze error = %v, want ErrTokenFrozen", err)
	}

	boundary := newCounter(3, 0, 0)
	registerToken(t, boundary, "boundary-token", 0, 0)
	validOne := sealAcceptanceOTP(t, otpKey, "boundary-token", "private-boundary-token", 1, 1, 1, 10)
	if _, err := boundary.Verify(validOne); err != nil {
		t.Fatalf("counter 1 verify: %v", err)
	}
	windowEdge := sealAcceptanceOTP(t, otpKey, "boundary-token", "private-boundary-token", 4, 4, 2, 11)
	if _, err := boundary.Verify(windowEdge); err != nil {
		t.Fatalf("counter exactly at window edge: %v", err)
	}
	emptyAndMalformed := []string{
		"",
		".",
		"boundary-token.",
		"boundary-token",
		"boundary-token.!!!",
		"boundary-token." + strings.Repeat("A", 200000),
	}
	for index, otp := range emptyAndMalformed {
		if _, err := boundary.Verify(otp); !errors.Is(err, impl.ErrOtpRejected) && !errors.Is(err, impl.ErrResyncRequired) {
			t.Fatalf("boundary OTP %d %q error = %v, want rejection", index, truncateForLog(otp), err)
		}
	}
	beyondWindow := sealAcceptanceOTP(t, otpKey, "boundary-token", "private-boundary-token", 8, 8, 3, 12)
	if _, err := boundary.Verify(beyondWindow); !errors.Is(err, impl.ErrResyncRequired) {
		t.Fatalf("counter beyond window error = %v, want ErrResyncRequired", err)
	}

	if _, err := impl.SealOtp(nil, impl.OtpPayload{PublicID: "x", PrivateID: "y"}, make([]byte, 12)); !errors.Is(err, impl.ErrInvalidRegistration) {
		t.Fatalf("SealOtp nil key error = %v, want ErrInvalidRegistration", err)
	}
	if _, err := impl.SealOtp(otpKey, impl.OtpPayload{}, make([]byte, 12)); !errors.Is(err, impl.ErrInvalidRegistration) {
		t.Fatalf("SealOtp empty payload error = %v, want ErrInvalidRegistration", err)
	}
	if _, err := impl.SealOtp(otpKey, impl.OtpPayload{PublicID: "x", PrivateID: "y"}, make([]byte, 11)); !errors.Is(err, impl.ErrInvalidOtpEncoding) {
		t.Fatalf("SealOtp bad nonce error = %v, want ErrInvalidOtpEncoding", err)
	}
	if _, err := boundary.Register(impl.TokenRegistration{PublicID: "", Key: otpKey, PrivateID: "p"}); !errors.Is(err, impl.ErrInvalidRegistration) {
		t.Fatalf("blank registration error = %v", err)
	}
	if err := boundary.Freeze("missing-token"); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("freeze missing token error = %v, want ErrTokenNotFound", err)
	}
}

func truncateForLog(value string) string {
	if len(value) <= 80 {
		return value
	}
	return value[:80] + "...(truncated)"
}

func BenchmarkSingleTokenVerifyThroughput(b *testing.B) {
	c := impl.NewYubicoOtpCounter(impl.OtpConfig{ResyncWindow: 1000, DailyLimit: 0, MaxFailures: 0})
	c.SetNow(otpNow)
	if _, err := c.Register(impl.TokenRegistration{
		PublicID:  "bench-token",
		Key:       otpKey,
		PrivateID: "private-bench-token",
		Counter:   0,
		Timestamp: 0,
	}); err != nil {
		b.Fatalf("register benchmark token: %v", err)
	}

	passwords := make([]string, b.N)
	for index := 0; index < b.N; index++ {
		counter := index + 1
		passwords[index] = sealAcceptanceOTP(b, otpKey, "bench-token", "private-bench-token", counter, counter, counter%251, uint64(counter))
	}

	beforeDecryptOperations := c.DecryptOperations()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		result, err := c.Verify(passwords[index])
		if err != nil {
			b.Fatalf("Verify counter=%d: %v", index+1, err)
		}
		if !result.Accepted || result.HighWater != index+1 {
			b.Fatalf("result counter=%+v, want high water %d", result, index+1)
		}
	}

	decryptOperations := c.DecryptOperations() - beforeDecryptOperations
	if decryptOperations != int64(b.N) {
		b.Fatalf("decrypt operations = %d, want %d", decryptOperations, b.N)
	}
	b.ReportMetric(float64(decryptOperations)/float64(b.N), "decrypt-op/op")
}
