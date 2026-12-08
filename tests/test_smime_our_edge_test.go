package task

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	. "gsb/batch67-go-safety-auth-08"
)

func TestOurCanonicalizeLineEndingBoundaries(t *testing.T) {
	cases := []struct {
		name  string
		input []byte
		want  []byte
	}{
		{name: "nil", input: nil, want: []byte{}},
		{name: "empty", input: []byte{}, want: []byte{}},
		{name: "lone_lf", input: []byte("a\nb"), want: []byte("a\r\nb")},
		{name: "lone_cr", input: []byte("a\rb"), want: []byte("a\r\nb")},
		{name: "existing_crlf", input: []byte("a\r\nb"), want: []byte("a\r\nb")},
		{name: "mixed", input: []byte("a\r\n\rb\nc"), want: []byte("a\r\n\r\nb\r\nc")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Canonicalize("crlf", tc.input)
			if err != nil {
				t.Fatalf("Canonicalize returned error: %v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("Canonicalize = %q, want %q", got, tc.want)
			}
		})
	}
	if _, err := Canonicalize("CRLF", []byte("x")); !errors.Is(err, ErrUnsupportedCanonicalization) {
		t.Fatalf("uppercase algorithm error = %v, want ErrUnsupportedCanonicalization", err)
	}
}

func TestOurExactBudgetAndEmptyBodies(t *testing.T) {
	cfg := VerifyConfig{MaxDepth: 2, MaxParts: 2, MaxPartBytes: 2, MaxChainLength: 2}
	v := NewSmimeSignatureVerify(cfg)
	boundaryCert := emailCert("c-boundary")
	boundaryCert.ChainLength = 2
	mustAddCert(t, v, boundaryCert)

	signedEmpty := mailPart("s", "text/plain", "7bit", "")
	attachmentExact := mailPart("a", "application/octet-stream", "binary", "ab")
	exact := sealMultipart(t, "boundary-ok", "alice@example.com", "c-boundary", 100,
		signedEmpty, []MailPart{attachmentExact}, []string{"a"})
	exact.Depth = 2
	mustAddMessage(t, v, exact)

	longCert := emailCert("c-long-chain")
	longCert.ChainLength = 3
	mustAddCert(t, v, longCert)
	mustStatus(t, v, StatusSnapshot{Generation: 1, ExpiresAt: 1000, Entries: []CertificateStatus{
		knownStatus("c-boundary", 0),
		knownStatus("c-long-chain", 0),
	}})
	mustTick(t, v, 150)

	result, err := v.Verify("boundary-ok")
	if err != nil {
		t.Fatalf("exact boundary message failed: %v", err)
	}
	if result.Depth != 2 || result.Cached {
		t.Fatalf("boundary result = %+v, want depth 2 and first miss", result)
	}

	deep := sealMultipart(t, "depth-over", "alice@example.com", "c-boundary", 100,
		mailPart("s2", "text/plain", "7bit", "x"), nil, nil)
	deep.Depth = 3
	if err := v.AddMessage(deep); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("depth=3 error = %v, want ErrBudgetExceeded", err)
	}

	tooLarge := sealMultipart(t, "bytes-over", "alice@example.com", "c-boundary", 100,
		mailPart("s3", "text/plain", "7bit", "abc"), nil, nil)
	if err := v.AddMessage(tooLarge); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("body bytes=3 limit=2 error = %v, want ErrBudgetExceeded", err)
	}

	chainOver := sealMultipart(t, "chain-over", "alice@example.com", "c-long-chain", 100,
		mailPart("s4", "text/plain", "7bit", "x"), nil, nil)
	mustAddMessage(t, v, chainOver)
	if _, err := v.Verify("chain-over"); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("chain length=3 limit=2 error = %v, want ErrBudgetExceeded", err)
	}
}

func TestOurDuplicateCoveredAndCrossRolePartIDs(t *testing.T) {
	v := NewSmimeSignatureVerify(VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	mustStatus(t, v, StatusSnapshot{Generation: 1, ExpiresAt: 1000, Entries: []CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)

	signed := mailPart("s", "text/plain", "7bit", "duplicate-coverage")
	attachment := mailPart("a1", "text/plain", "7bit", "one")
	duplicateCovered := sealMultipart(t, "dup-covered", "alice@example.com", "c1", 100,
		signed, []MailPart{attachment}, []string{"a1", "a1"})
	mustAddMessage(t, v, duplicateCovered)
	if _, err := v.Verify("dup-covered"); err != nil {
		t.Fatalf("duplicate CoveredParts should reproduce repeated digest input: %v", err)
	}

	duplicateAttachments := sealMultipart(t, "dup-parts", "alice@example.com", "c1", 100,
		signed, []MailPart{
			mailPart("a1", "text/plain", "7bit", "one"),
			mailPart("a1", "text/plain", "7bit", "two"),
		}, []string{"a1"})
	if err := v.AddMessage(duplicateAttachments); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("duplicate attachment IDs error = %v, want ErrInvalidRequest", err)
	}

	crossRole := sealMultipart(t, "cross-role", "alice@example.com", "c1", 100,
		mailPart("a1", "text/plain", "7bit", "signed"),
		[]MailPart{mailPart("a1", "text/plain", "7bit", "attachment")},
		[]string{"a1"})
	if err := v.AddMessage(crossRole); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("cross-role duplicate PartID error = %v, want ErrInvalidRequest", err)
	}
}

func TestOurDualEnvelopeConversionConsistency(t *testing.T) {
	v := NewSmimeSignatureVerify(VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	mustStatus(t, v, StatusSnapshot{Generation: 1, ExpiresAt: 1000, Entries: []CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)

	multipart := sealMultipart(t, "dual-m", "alice@example.com", "c1", 100,
		mailPart("s1", "text/plain", "7bit", "dual\ncontent"), nil, nil)
	opaque := sealOpaque(t, "dual-o", "alice@example.com", "c1", 100, "dual\ncontent")
	if multipart.Signature.SignedDigest != opaque.Signature.SignedDigest {
		t.Fatalf("same canonical content produced different digests: %s vs %s",
			multipart.Signature.SignedDigest, opaque.Signature.SignedDigest)
	}
	mustAddMessage(t, v, multipart)
	mustAddMessage(t, v, opaque)

	multipartResult, err := v.Verify("dual-m")
	if err != nil {
		t.Fatalf("multipart conversion copy failed: %v", err)
	}
	opaqueResult, err := v.Verify("dual-o")
	if err != nil {
		t.Fatalf("opaque conversion copy failed: %v", err)
	}
	if multipartResult.Status != StatusVerified || opaqueResult.Status != StatusVerified {
		t.Fatalf("results = %+v / %+v, want both verified", multipartResult, opaqueResult)
	}
	if multipartResult.CertificateStatus != opaqueResult.CertificateStatus ||
		multipartResult.SignedAt != opaqueResult.SignedAt ||
		multipartResult.StatusGeneration != opaqueResult.StatusGeneration {
		t.Fatalf("time/generation conclusions diverged: %+v / %+v", multipartResult, opaqueResult)
	}
}

func TestOurTickSnapshotBoundaryAndRestoreIsolation(t *testing.T) {
	v := NewSmimeSignatureVerify(VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	message := sealMultipart(t, "boundary-time", "alice@example.com", "c1", 100,
		mailPart("s1", "text/plain", "7bit", "time boundary"), nil, nil)
	mustAddMessage(t, v, message)
	mustStatus(t, v, StatusSnapshot{Generation: 1, ExpiresAt: 200, Entries: []CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 100)
	if _, err := v.Verify("boundary-time"); err != nil {
		t.Fatalf("initial verify failed: %v", err)
	}
	if err := v.SetTick(100); err != nil {
		t.Fatalf("equal tick should be allowed: %v", err)
	}
	if err := v.SetTick(99); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("tick backwards error = %v, want ErrInvalidRequest", err)
	}
	if err := v.RefreshStatus(StatusSnapshot{Generation: 1, ExpiresAt: 300}); !errors.Is(err, ErrStatusOrder) {
		t.Fatalf("same generation error = %v, want ErrStatusOrder", err)
	}
	mustTick(t, v, 200)
	cachedAtExpiry, err := v.Verify("boundary-time")
	if err != nil || !cachedAtExpiry.Cached {
		t.Fatalf("tick equal ExpiresAt should use fresh cache: result=%+v err=%v", cachedAtExpiry, err)
	}
	mustTick(t, v, 201)
	if _, err := v.Verify("boundary-time"); !errors.Is(err, ErrStatusStale) {
		t.Fatalf("tick after expiry error = %v, want ErrStatusStale", err)
	}
	mustStatus(t, v, StatusSnapshot{Generation: 2, ExpiresAt: 400, Entries: []CertificateStatus{knownStatus("c1", 0)}})
	if _, ok := v.CachedResult("boundary-time"); ok {
		t.Fatal("cache survived generation refresh")
	}
	fresh, err := v.Verify("boundary-time")
	if err != nil || fresh.Cached || fresh.StatusGeneration != 2 || fresh.EvaluatedAt != 201 {
		t.Fatalf("post-refresh verify = %+v, err=%v", fresh, err)
	}

	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := NewSmimeSignatureVerify(v.Config())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("broken Restore error = %v, want ErrBadSnapshot", err)
	}
	if stats := restored.Stats(); stats.Cached != 1 || stats.Generation != 2 || stats.Verified != 3 || stats.Rejected != 1 {
		t.Fatalf("restored stats = %+v, want cached=1 generation=2 verified=3 rejected=1", stats)
	}
}

func TestOurConcurrentVerifyAndRefreshInterleaving(t *testing.T) {
	v := NewSmimeSignatureVerify(VerifyConfig{MaxDepth: 4, MaxParts: 8, MaxPartBytes: 4096, MaxChainLength: 4})
	mustAddCert(t, v, emailCert("c1"))
	for index := 0; index < 8; index++ {
		message := sealMultipart(t, fmt.Sprintf("edge-conc-%02d", index), "alice@example.com", "c1", 100,
			mailPart(fmt.Sprintf("s%d", index), "text/plain", "7bit", fmt.Sprintf("concurrent body %d\n", index)), nil, nil)
		mustAddMessage(t, v, message)
	}
	mustStatus(t, v, StatusSnapshot{Generation: 1, ExpiresAt: 2000, Entries: []CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 400)

	var workerWaitGroup sync.WaitGroup
	var refreshWaitGroup sync.WaitGroup
	var failures atomic.Int64
	var refreshFailures atomic.Int64
	start := make(chan struct{})
	refreshWaitGroup.Add(1)
	go func() {
		defer refreshWaitGroup.Done()
		for generation := uint64(2); generation <= 20; generation++ {
			snapshot := StatusSnapshot{Generation: generation, ExpiresAt: 2000, Entries: []CertificateStatus{knownStatus("c1", 0)}}
			if err := v.RefreshStatus(snapshot); err != nil {
				refreshFailures.Add(1)
				return
			}
		}
	}()

	for worker := 0; worker < 16; worker++ {
		workerWaitGroup.Add(1)
		go func(workerID int) {
			defer workerWaitGroup.Done()
			<-start
			for iteration := 0; iteration < 100; iteration++ {
				messageID := fmt.Sprintf("edge-conc-%02d", (workerID+iteration)%8)
				if _, err := v.Verify(messageID); err != nil {
					failures.Add(1)
				}
			}
		}(worker)
	}
	close(start)
	workerWaitGroup.Wait()
	refreshWaitGroup.Wait()

	if failures.Load() != 0 || refreshFailures.Load() != 0 {
		t.Fatalf("concurrent failures verify=%d refresh=%d", failures.Load(), refreshFailures.Load())
	}
	stats := v.Stats()
	if stats.Verified != 1600 || stats.Rejected != 0 || stats.Generation != 20 {
		t.Fatalf("stats = %+v, want verified=1600 rejected=0 generation=20", stats)
	}
}

func TestOurTraceOrderContract(t *testing.T) {
	v := NewSmimeSignatureVerify(VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	message := sealMultipart(t, "trace-edge", "alice@example.com", "c1", 100,
		mailPart("s1", "text/plain", "7bit", "trace body\n"), nil, nil)
	mustAddMessage(t, v, message)
	mustStatus(t, v, StatusSnapshot{Generation: 1, ExpiresAt: 2000, Entries: []CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 400)

	result, trace, err := v.VerifyWithTrace("trace-edge")
	if err != nil {
		t.Fatalf("VerifyWithTrace failed: %v", err)
	}
	if result.Status != StatusVerified || result.EvaluatedAt != 400 || result.StatusGeneration != 1 {
		t.Fatalf("trace result = %+v", result)
	}
	wantSteps := []string{
		"lookup_message", "cache_miss", "scan_parts", "check_status_snapshot",
		"envelope_declarations_match", "coverage_complete", "digest_computed",
		"digest_verified", "certificate_policy_ok", "certificate_time_status",
	}
	if got := traceStepNames(trace); !reflect.DeepEqual(got, wantSteps) {
		t.Fatalf("trace steps = %v, want %v", got, wantSteps)
	}

	cachedResult, cachedTrace, err := v.VerifyWithTrace("trace-edge")
	if err != nil || !cachedResult.Cached || cachedTrace.CacheHit != true {
		t.Fatalf("cached trace result=%+v trace=%+v err=%v", cachedResult, cachedTrace, err)
	}
	if got := traceStepNames(cachedTrace); !reflect.DeepEqual(got, []string{"lookup_message", "cache_hit"}) {
		t.Fatalf("cache trace steps = %v", got)
	}
}

func traceStepNames(trace VerificationTrace) []string {
	names := make([]string, 0, len(trace.Steps))
	for _, step := range trace.Steps {
		names = append(names, step.Step)
	}
	return names
}
