package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-auth-09"
)

func TestExtraNonceWindowFIFOBoundary(t *testing.T) {
	s := newCmp(impl.CmpConfig{
		TransactionTTL: 100, NonceWindow: 3, MaxOpenTransactions: 8,
		TombstoneRetention: 50, MaxPolls: 4,
	})
	for i, nonce := range []string{"n1", "n2", "n3"} {
		mustSubmit(t, s, enrollmentRequest(s, fmt.Sprintf("window-t%d", i+1), nonce, fmt.Sprintf("digest-%d", i), "CN=Window"))
	}

	if _, err := s.Submit(enrollmentRequest(s, "window-t4", "n1", "digest-4", "CN=Window")); !errors.Is(err, impl.ErrNonceReuse) {
		t.Fatalf("nonce still inside window error = %v, want ErrNonceReuse", err)
	}
	mustSubmit(t, s, enrollmentRequest(s, "window-t4", "n4", "digest-4", "CN=Window"))

	if _, err := s.Submit(enrollmentRequest(s, "window-t5", "n1", "digest-5", "CN=Window")); err != nil {
		t.Fatalf("evicted oldest nonce should be accepted again, got %v", err)
	}
	if stats := s.Stats(); stats.Open != 5 || stats.Certificates != 5 {
		t.Fatalf("stats = %+v, want 5 open and 5 certificates", stats)
	}
}

func TestExtraTransactionIDConflictAndStableReplay(t *testing.T) {
	s := newCmp(impl.CmpConfig{
		TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4,
		TombstoneRetention: 50, MaxPolls: 4,
	})
	request := enrollmentRequest(s, "conflict-tx", "conflict-nonce-1", "same-digest", "CN=Same Subject")
	first := mustSubmit(t, s, request)

	differentDigest := enrollmentRequest(s, "conflict-tx", "conflict-nonce-2", "different-digest", "CN=Same Subject")
	if _, err := s.Submit(differentDigest); !errors.Is(err, impl.ErrTransactionConflict) {
		t.Fatalf("different digest error = %v, want ErrTransactionConflict", err)
	}
	differentSubject := enrollmentRequest(s, "conflict-tx", "conflict-nonce-3", "same-digest", "CN=Different Subject")
	if _, err := s.Submit(differentSubject); !errors.Is(err, impl.ErrTransactionConflict) {
		t.Fatalf("different subject error = %v, want ErrTransactionConflict", err)
	}

	retryWithFreshNonce := enrollmentRequest(s, "conflict-tx", "conflict-nonce-4", "same-digest", "CN=Same Subject")
	outcome, err := s.Submit(retryWithFreshNonce)
	if err != nil || outcome.Created || outcome.Transaction.IssuedCertificate != first.IssuedCertificate {
		t.Fatalf("matching logical retry = %+v/%v, want original certificate", outcome, err)
	}
	if stats := s.Stats(); stats.Certificates != 1 {
		t.Fatalf("certificates after conflicts = %d, want 1", stats.Certificates)
	}
}

func TestExtraPollBudget64AndConfirmationRemainsAvailable(t *testing.T) {
	s := newCmp(impl.CmpConfig{
		TransactionTTL: 100, NonceWindow: 128, MaxOpenTransactions: 4,
		TombstoneRetention: 50, MaxPolls: 64,
	})
	request := enrollmentRequest(s, "poll64-tx", "poll64-submit-nonce", "poll64-digest", "CN=Poll64")
	transaction := mustSubmit(t, s, request)

	for i := 1; i <= 64; i++ {
		polled, err := s.Poll(pollRequest(s, "poll64-tx", fmt.Sprintf("poll64-nonce-%02d", i)))
		if err != nil {
			t.Fatalf("poll %d failed: %v", i, err)
		}
		if polled.Polls != i {
			t.Fatalf("poll %d reports Polls=%d, want %d", i, polled.Polls, i)
		}
	}
	if _, err := s.Poll(pollRequest(s, "poll64-tx", "poll64-nonce-over-budget")); !errors.Is(err, impl.ErrPollBudgetExceeded) {
		t.Fatalf("65th poll error = %v, want ErrPollBudgetExceeded", err)
	}
	current, err := s.Transaction("poll64-tx")
	if err != nil || current.Polls != 64 {
		t.Fatalf("transaction = %+v/%v, want Polls=64", current, err)
	}
	confirmed, err := s.Confirm(confirmRequest(s, "poll64-tx", "poll64-confirm", transaction.IssuedCertificate))
	if err != nil || confirmed.State != impl.TransactionCompleted {
		t.Fatalf("confirm after poll budget = %+v/%v", confirmed, err)
	}
	certificate, ok := s.Certificate("poll64-tx")
	if !ok || !certificate.Usable || certificate.Digest != transaction.IssuedCertificate {
		t.Fatalf("certificate after confirm = %+v/%v", certificate, ok)
	}
}

func TestExtraOpenSlots4096AtomicBudgetAndRelease(t *testing.T) {
	s := newCmp(impl.CmpConfig{
		TransactionTTL: 100, NonceWindow: 9000, MaxOpenTransactions: 4096,
		TombstoneRetention: 50, MaxPolls: 4,
	})
	for i := 0; i < 4096; i++ {
		id := fmt.Sprintf("extra-slot-%05d", i)
		mustSubmit(t, s, enrollmentRequest(s, id, fmt.Sprintf("extra-slot-nonce-%05d", i), fmt.Sprintf("digest-%05d", i), "CN=Slot"))
	}
	if stats := s.Stats(); stats.Open != 4096 {
		t.Fatalf("Open = %d, want 4096", stats.Open)
	}
	if _, err := s.Submit(enrollmentRequest(s, "extra-slot-overflow", "extra-overflow-nonce", "overflow", "CN=Overflow")); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("4097th submit error = %v, want ErrBudgetExceeded", err)
	}

	first, err := s.Transaction("extra-slot-00000")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(confirmRequest(s, "extra-slot-00000", "extra-confirm-0", first.IssuedCertificate)); err != nil {
		t.Fatalf("confirm releases slot: %v", err)
	}
	mustSubmit(t, s, enrollmentRequest(s, "extra-slot-after-release", "extra-after-nonce", "after", "CN=After"))
	if stats := s.Stats(); stats.Open != 4096 {
		t.Fatalf("Open after release/reuse = %d, want 4096", stats.Open)
	}
	if _, err := s.Submit(enrollmentRequest(s, "extra-slot-overflow-2", "extra-overflow-nonce-2", "overflow-2", "CN=Overflow")); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("post-release overflow error = %v, want ErrBudgetExceeded", err)
	}
	if stats := s.Stats(); stats.Certificates != 4097 {
		t.Fatalf("Certificates = %d, want 4097", stats.Certificates)
	}
}

func TestExtraConcurrentSameTransaction1000SingleCertificate(t *testing.T) {
	s := newCmp(impl.CmpConfig{
		TransactionTTL: 100, NonceWindow: 100000, MaxOpenTransactions: 4096,
		TombstoneRetention: 50, MaxPolls: 64,
	})
	request := enrollmentRequest(s, "extra-storm-1000", "extra-storm-nonce", "extra-storm-digest", "CN=Storm")
	const workers = 1000
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	var created, failed int64
	digestMu := sync.Mutex{}
	digests := make(map[string]struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			outcome, err := s.Submit(request)
			if err != nil {
				atomic.AddInt64(&failed, 1)
				return
			}
			if outcome.Created {
				atomic.AddInt64(&created, 1)
			}
			digestMu.Lock()
			digests[outcome.Transaction.IssuedCertificate] = struct{}{}
			digestMu.Unlock()
		}()
	}
	close(barrier)
	wg.Wait()
	if created != 1 || failed != 0 || len(digests) != 1 {
		t.Fatalf("storm created=%d failed=%d distinct=%d", created, failed, len(digests))
	}
	if stats := s.Stats(); stats.Certificates != 1 {
		t.Fatalf("Certificates = %d, want 1", stats.Certificates)
	}
}

func TestExtraMixedAttackZeroReleaseUnderConcurrency(t *testing.T) {
	const count = 128
	mismatch := newCmp(impl.CmpConfig{
		TransactionTTL: 100, NonceWindow: 10000, MaxOpenTransactions: 4096,
		TombstoneRetention: 50, MaxPolls: 4,
	})
	requests := make([]impl.EnrollmentRequest, count)
	digests := make([]string, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("extra-mismatch-%03d", i)
		request := enrollmentRequest(mismatch, id, fmt.Sprintf("extra-mm-submit-%03d", i), fmt.Sprintf("digest-%03d", i), "CN=Mismatch")
		tx := mustSubmit(t, mismatch, request)
		requests[i] = request
		digests[i] = tx.IssuedCertificate
	}

	barrier := make(chan struct{})
	var wg sync.WaitGroup
	var rejected, accepted int64
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-barrier
			id := fmt.Sprintf("extra-mismatch-%03d", index)
			_, err := mismatch.Confirm(confirmRequest(mismatch, id, fmt.Sprintf("extra-mm-confirm-%03d", index), "wrong"))
			if errors.Is(err, impl.ErrConfirmationMismatch) {
				atomic.AddInt64(&rejected, 1)
			} else {
				atomic.AddInt64(&accepted, 1)
			}
		}(i)
	}
	close(barrier)
	wg.Wait()
	if rejected != count || accepted != 0 {
		t.Fatalf("mismatch rejected=%d accepted=%d", rejected, accepted)
	}
	for i, digest := range digests {
		id := fmt.Sprintf("extra-mismatch-%03d", i)
		cert, ok := mismatch.Certificate(id)
		if !ok || cert.Usable || cert.Digest != digest {
			t.Fatalf("mismatch certificate %s = %+v/%v", id, cert, ok)
		}
	}

	expired := newCmp(impl.CmpConfig{
		TransactionTTL: 10, NonceWindow: 10000, MaxOpenTransactions: 4096,
		TombstoneRetention: 100, MaxPolls: 4,
	})
	expiredRequests := make([]impl.EnrollmentRequest, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("extra-expired-%03d", i)
		request := enrollmentRequest(expired, id, fmt.Sprintf("extra-ex-submit-%03d", i), fmt.Sprintf("exp-digest-%03d", i), "CN=Expired")
		mustSubmit(t, expired, request)
		expiredRequests[i] = request
	}
	mustTickCmp(t, expired, 11)
	for i, request := range expiredRequests {
		if _, err := expired.Submit(request); err != nil {
			t.Fatalf("fresh expired replay %d: %v", i, err)
		}
	}
	mustTickCmp(t, expired, 112)
	for i, request := range expiredRequests {
		if _, err := expired.Submit(request); !errors.Is(err, impl.ErrTransactionTerminated) {
			t.Fatalf("post-retention replay %d error = %v, want ErrTransactionTerminated", i, err)
		}
	}
	if stats := expired.Stats(); stats.Certificates != count {
		t.Fatalf("expired certificates = %d, want %d", stats.Certificates, count)
	}
}

func TestExtraSnapshotRestoresCompletedIdempotentReplay(t *testing.T) {
	cfg := impl.CmpConfig{
		TransactionTTL: 100, NonceWindow: 16, MaxOpenTransactions: 4,
		TombstoneRetention: 50, MaxPolls: 4,
	}
	s := newCmp(cfg)
	request := enrollmentRequest(s, "extra-restart-completed", "extra-restart-nonce", "extra-restart-digest", "CN=Restart")
	transaction := mustSubmit(t, s, request)
	if _, err := s.Confirm(confirmRequest(s, "extra-restart-completed", "extra-restart-confirm", transaction.IssuedCertificate)); err != nil {
		t.Fatal(err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := newCmp(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	tx, err := restored.Transaction("extra-restart-completed")
	if err != nil || tx.State != impl.TransactionCompleted {
		t.Fatalf("restored tx = %+v/%v", tx, err)
	}
	cert, ok := restored.Certificate("extra-restart-completed")
	if !ok || !cert.Usable || cert.Digest != transaction.IssuedCertificate {
		t.Fatalf("restored cert = %+v/%v", cert, ok)
	}
	outcome, err := restored.Submit(request)
	if err != nil || outcome.Created || outcome.Transaction.State != impl.TransactionCompleted {
		t.Fatalf("restart replay = %+v/%v", outcome, err)
	}
}

func TestExtraBlankBoundaryRequestsRejectedWithoutState(t *testing.T) {
	s := newCmp(impl.CmpConfig{
		TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4,
		TombstoneRetention: 50, MaxPolls: 4,
	})
	badRequests := []impl.EnrollmentRequest{
		{TransactionID: " ", SenderNonce: "n", RequestDigest: "d", Subject: "CN=X", ProtectedHeader: "x"},
		{TransactionID: "t", SenderNonce: " ", RequestDigest: "d", Subject: "CN=X", ProtectedHeader: "x"},
		{TransactionID: "t", SenderNonce: "n", RequestDigest: " ", Subject: "CN=X", ProtectedHeader: "x"},
		{TransactionID: "t", SenderNonce: "n", RequestDigest: "d", Subject: " ", ProtectedHeader: "x"},
	}
	for i, request := range badRequests {
		if _, err := s.Submit(request); !errors.Is(err, impl.ErrInvalidRequest) {
			t.Fatalf("bad request %d error = %v, want ErrInvalidRequest", i, err)
		}
	}
	if stats := s.Stats(); stats.Open != 0 || stats.Certificates != 0 {
		t.Fatalf("stats after blank requests = %+v", stats)
	}
}

func TestExtraSnapshotRestoreDoesNotResurrectExpiredTombstoneIndex(t *testing.T) {
	cfg := impl.CmpConfig{
		TransactionTTL:      100,
		NonceWindow:         8,
		MaxOpenTransactions: 4,
		TombstoneRetention:  10,
		MaxPolls:            4,
	}
	service := newCmp(cfg)
	mustTickCmp(t, service, 10)
	request := enrollmentRequest(service, "extra-retention-restart", "extra-retention-nonce",
		"extra-retention-digest", "CN=Retention Restart")
	transaction := mustSubmit(t, service, request)
	if transaction.IssuedAt != 10 || transaction.ExpiresAt != 110 {
		t.Fatalf("timing = %d/%d, want 10/110", transaction.IssuedAt, transaction.ExpiresAt)
	}
	if _, err := service.Confirm(confirmRequest(service, request.TransactionID,
		"extra-retention-wrong-confirm", "wrong-digest")); !errors.Is(err, impl.ErrConfirmationMismatch) {
		t.Fatalf("mismatch error = %v, want ErrConfirmationMismatch", err)
	}
	if _, ok := service.Tombstone(request.TransactionID); !ok {
		t.Fatal("terminated transaction should have an active tombstone")
	}

	mustTickCmp(t, service, 21)
	if _, ok := service.Tombstone(request.TransactionID); ok {
		t.Fatal("expired tombstone index should be removed before snapshot")
	}
	if stats := service.Stats(); stats.Tombstones != 0 || stats.Terminated != 1 {
		t.Fatalf("stats after retention = %+v, want zero tombstones and one terminated", stats)
	}

	data, err := service.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCmp(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, ok := restored.Tombstone(request.TransactionID); ok {
		t.Fatal("Restore resurrected an expired tombstone index")
	}
	current, err := restored.Transaction(request.TransactionID)
	if err != nil || current.State != impl.TransactionTerminated {
		t.Fatalf("restored transaction = %+v/%v, want terminated record", current, err)
	}
	if _, err := restored.Submit(request); !errors.Is(err, impl.ErrTransactionTerminated) {
		t.Fatalf("post-retention replay after restart error = %v, want ErrTransactionTerminated", err)
	}
}
