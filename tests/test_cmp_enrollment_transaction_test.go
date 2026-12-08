package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-09"
)

func newCmp(cfg impl.CmpConfig) *impl.CmpEnrollmentTransaction {
	return impl.NewCmpEnrollmentTransaction(cfg)
}

func enrollmentRequest(s *impl.CmpEnrollmentTransaction, transactionID, nonce, digest, subject string) impl.EnrollmentRequest {
	return impl.EnrollmentRequest{
		TransactionID:   transactionID,
		SenderNonce:     nonce,
		ProtectedHeader: s.ProtectedHeader(transactionID, nonce),
		RequestDigest:   digest,
		Subject:         subject,
	}
}

func pollRequest(s *impl.CmpEnrollmentTransaction, transactionID, nonce string) impl.PollRequest {
	return impl.PollRequest{
		TransactionID:   transactionID,
		SenderNonce:     nonce,
		ProtectedHeader: s.ProtectedHeader(transactionID, nonce),
	}
}

func confirmRequest(s *impl.CmpEnrollmentTransaction, transactionID, nonce, certificateDigest string) impl.ConfirmRequest {
	return impl.ConfirmRequest{
		TransactionID:     transactionID,
		SenderNonce:       nonce,
		ProtectedHeader:   s.ProtectedHeader(transactionID, nonce),
		CertificateDigest: certificateDigest,
	}
}

func mustSubmit(t *testing.T, s *impl.CmpEnrollmentTransaction, req impl.EnrollmentRequest) impl.EnrollmentTransaction {
	t.Helper()
	outcome, err := s.Submit(req)
	if err != nil {
		t.Fatalf("Submit(%q) failed: %v", req.TransactionID, err)
	}
	if !outcome.Created {
		t.Fatalf("Submit(%q) did not create the transaction", req.TransactionID)
	}
	return outcome.Transaction
}

func mustTickCmp(t *testing.T, s *impl.CmpEnrollmentTransaction, tick int64) {
	t.Helper()
	if err := s.SetTick(tick); err != nil {
		t.Fatalf("SetTick(%d) failed: %v", tick, err)
	}
}

func TestSetTickMovesForwardOnly(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 4})
	mustTickCmp(t, s, 10)
	if s.Tick() != 10 {
		t.Fatalf("Tick() = %d, want 10", s.Tick())
	}
	if err := s.SetTick(9); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("backward SetTick error = %v, want ErrInvalidRequest", err)
	}
	if s.Tick() != 10 {
		t.Fatalf("Tick() after backward move = %d, want 10", s.Tick())
	}
}

func TestSubmitValidatesFieldsAndProtection(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 4})
	if _, err := s.Submit(impl.EnrollmentRequest{SenderNonce: "n1", RequestDigest: "d1", Subject: "CN=Terminal"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank transaction id error = %v, want ErrInvalidRequest", err)
	}
	if _, err := s.Submit(impl.EnrollmentRequest{TransactionID: "t1", RequestDigest: "d1", Subject: "CN=Terminal"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank nonce error = %v, want ErrInvalidRequest", err)
	}
	if _, err := s.Submit(impl.EnrollmentRequest{TransactionID: "t1", SenderNonce: "n1", Subject: "CN=Terminal"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank request digest error = %v, want ErrInvalidRequest", err)
	}
	bad := enrollmentRequest(s, "t1", "n1", "d1", "CN=Terminal")
	bad.ProtectedHeader = "bogus"
	if _, err := s.Submit(bad); !errors.Is(err, impl.ErrProtectionFailed) {
		t.Fatalf("bad protected header error = %v, want ErrProtectionFailed", err)
	}
	if stats := s.Stats(); stats.Open != 0 || stats.Certificates != 0 {
		t.Fatalf("stats after rejected submission = %+v, want an empty service", stats)
	}
	mustSubmit(t, s, enrollmentRequest(s, "t1", "n1", "d1", "CN=Terminal"))
	if stats := s.Stats(); stats.Open != 1 || stats.Certificates != 1 {
		t.Fatalf("stats after submission = %+v, want one open transaction with one certificate", stats)
	}
}

func TestSubmitIssuesCertificateOnce(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 4})
	mustTickCmp(t, s, 10)
	req := enrollmentRequest(s, "t1", "n1", "d1", "CN=Terminal")
	transaction := mustSubmit(t, s, req)
	if transaction.State != impl.TransactionAwaitingConfirmation || transaction.IssuedCertificate == "" {
		t.Fatalf("transaction = %+v, want a certificate awaiting confirmation", transaction)
	}
	if transaction.ExpiresAt != 110 || transaction.IssuedAt != 10 {
		t.Fatalf("transaction times = %d/%d, want 10/110", transaction.IssuedAt, transaction.ExpiresAt)
	}
	certificate, ok := s.Certificate("t1")
	if !ok || certificate.Usable || certificate.Digest != transaction.IssuedCertificate || certificate.Subject != "CN=Terminal" {
		t.Fatalf("certificate = %+v/%v, want an issued but unusable certificate", certificate, ok)
	}
	outcome, err := s.Submit(req)
	if err != nil {
		t.Fatalf("duplicate Submit failed: %v", err)
	}
	if outcome.Created {
		t.Fatalf("duplicate Submit created a second transaction")
	}
	if outcome.Transaction.IssuedCertificate != transaction.IssuedCertificate {
		t.Fatalf("duplicate certificate = %q, want %q", outcome.Transaction.IssuedCertificate, transaction.IssuedCertificate)
	}
	if stats := s.Stats(); stats.Certificates != 1 {
		t.Fatalf("certificates = %d, want 1", stats.Certificates)
	}
}

func TestConcurrentSubmitHasSingleWinner(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 4})
	req := enrollmentRequest(s, "t1", "n1", "d1", "CN=Terminal")
	const workers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	digests := map[string]bool{}
	failures := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outcome, err := s.Submit(req)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures++
				return
			}
			if outcome.Created {
				created++
			}
			digests[outcome.Transaction.IssuedCertificate] = true
		}()
	}
	wg.Wait()
	if failures != 0 {
		t.Fatalf("concurrent submit failures = %d, want 0", failures)
	}
	if created != 1 {
		t.Fatalf("created transactions = %d, want exactly 1", created)
	}
	if len(digests) != 1 {
		t.Fatalf("distinct certificates = %d, want 1", len(digests))
	}
	if stats := s.Stats(); stats.Certificates != 1 {
		t.Fatalf("certificates = %d, want 1", stats.Certificates)
	}
}

func TestNonceReuseIsRejectedAndTerminatesOpenTransaction(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 4})
	mustSubmit(t, s, enrollmentRequest(s, "t1", "n1", "d1", "CN=One"))
	if _, err := s.Submit(enrollmentRequest(s, "t2", "n1", "d2", "CN=Two")); !errors.Is(err, impl.ErrNonceReuse) {
		t.Fatalf("nonce reuse across transactions error = %v, want ErrNonceReuse", err)
	}
	mustSubmit(t, s, enrollmentRequest(s, "t2", "n2", "d2", "CN=Two"))
	if _, err := s.Poll(pollRequest(s, "t2", "n1")); !errors.Is(err, impl.ErrNonceReuse) {
		t.Fatalf("replayed poll nonce error = %v, want ErrNonceReuse", err)
	}
	transaction, err := s.Transaction("t2")
	if err != nil {
		t.Fatalf("Transaction(t2) failed: %v", err)
	}
	if transaction.State != impl.TransactionTerminated {
		t.Fatalf("transaction state = %q, want terminated", transaction.State)
	}
	if _, ok := s.Tombstone("t2"); !ok {
		t.Fatalf("terminated transaction has no tombstone")
	}
}

func TestPollLifecycleAndBudget(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 16, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 1})
	mustSubmit(t, s, enrollmentRequest(s, "t1", "n1", "d1", "CN=One"))
	transaction, err := s.Poll(pollRequest(s, "t1", "p1"))
	if err != nil {
		t.Fatalf("Poll failed: %v", err)
	}
	if transaction.State != impl.TransactionAwaitingConfirmation || transaction.Polls != 1 {
		t.Fatalf("transaction = %+v, want awaiting confirmation with one poll", transaction)
	}
	if _, err := s.Poll(pollRequest(s, "t1", "p2")); !errors.Is(err, impl.ErrPollBudgetExceeded) {
		t.Fatalf("poll over budget error = %v, want ErrPollBudgetExceeded", err)
	}
	mustSubmit(t, s, enrollmentRequest(s, "t2", "n2", "d2", "CN=Two"))
	if _, err := s.Poll(pollRequest(s, "t2", "p1")); !errors.Is(err, impl.ErrNonceReuse) {
		t.Fatalf("replayed poll nonce error = %v, want ErrNonceReuse", err)
	}
}

func TestConfirmMismatchTerminatesAndCompletedIsTerminal(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 16, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 4})
	mustSubmit(t, s, enrollmentRequest(s, "t1", "n1", "d1", "CN=One"))
	if _, err := s.Confirm(confirmRequest(s, "t1", "c1", "wrong-digest")); !errors.Is(err, impl.ErrConfirmationMismatch) {
		t.Fatalf("confirmation mismatch error = %v, want ErrConfirmationMismatch", err)
	}
	transaction, err := s.Transaction("t1")
	if err != nil || transaction.State != impl.TransactionTerminated {
		t.Fatalf("transaction after mismatch = %+v/%v, want terminated", transaction, err)
	}
	mustSubmit(t, s, enrollmentRequest(s, "t2", "n2", "d2", "CN=Two"))
	outcome, err := s.Submit(enrollmentRequest(s, "t2", "n2", "d2", "CN=Two"))
	if err != nil {
		t.Fatalf("duplicate submit failed: %v", err)
	}
	issued := outcome.Transaction.IssuedCertificate
	if _, err := s.Confirm(confirmRequest(s, "t2", "c2", issued)); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if _, err := s.Confirm(confirmRequest(s, "t2", "c3", issued)); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("repeated confirmation error = %v, want ErrInvalidState", err)
	}
}

func TestConfirmCompletesAndMakesCertificateUsable(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 16, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 4})
	req := enrollmentRequest(s, "t1", "n1", "d1", "CN=Terminal")
	transaction := mustSubmit(t, s, req)
	if _, err := s.Confirm(confirmRequest(s, "t1", "c1", transaction.IssuedCertificate)); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	certificate, ok := s.Certificate("t1")
	if !ok || !certificate.Usable {
		t.Fatalf("certificate = %+v/%v, want a usable certificate", certificate, ok)
	}
	outcome, err := s.Submit(req)
	if err != nil {
		t.Fatalf("duplicate Submit after completion failed: %v", err)
	}
	if outcome.Created || outcome.Transaction.State != impl.TransactionCompleted {
		t.Fatalf("duplicate outcome = %+v, want the completed transaction", outcome)
	}
	if stats := s.Stats(); stats.Completed != 1 || stats.Certificates != 1 {
		t.Fatalf("stats = %+v, want one completed transaction and one certificate", stats)
	}
}

func TestExpiryTerminatesTransaction(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 50, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 100, MaxPolls: 4})
	req := enrollmentRequest(s, "t1", "n1", "d1", "CN=Terminal")
	mustSubmit(t, s, req)
	mustTickCmp(t, s, 60)
	if _, err := s.Poll(pollRequest(s, "t1", "p1")); !errors.Is(err, impl.ErrTransactionExpired) {
		t.Fatalf("expired poll error = %v, want ErrTransactionExpired", err)
	}
	transaction, err := s.Transaction("t1")
	if err != nil || transaction.State != impl.TransactionTerminated {
		t.Fatalf("expired transaction = %+v/%v, want terminated", transaction, err)
	}
	if _, ok := s.Tombstone("t1"); !ok {
		t.Fatalf("expired transaction has no tombstone")
	}
	certificate, ok := s.Certificate("t1")
	if !ok || certificate.Usable {
		t.Fatalf("expired certificate = %+v/%v, want unusable", certificate, ok)
	}
	outcome, err := s.Submit(req)
	if err != nil || outcome.Created || outcome.Transaction.State != impl.TransactionTerminated {
		t.Fatalf("replayed expired submission = %+v/%v, want the terminated state", outcome, err)
	}
}

func TestTombstoneReplayAndRetention(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 4})
	mustTickCmp(t, s, 10)
	req := enrollmentRequest(s, "t1", "n1", "d1", "CN=Terminal")
	mustSubmit(t, s, req)
	if _, err := s.Confirm(confirmRequest(s, "t1", "c1", "wrong")); !errors.Is(err, impl.ErrConfirmationMismatch) {
		t.Fatalf("confirmation mismatch error = %v, want ErrConfirmationMismatch", err)
	}
	mustTickCmp(t, s, 20)
	outcome, err := s.Submit(req)
	if err != nil {
		t.Fatalf("tombstone replay failed: %v", err)
	}
	if outcome.Created || outcome.Transaction.State != impl.TransactionTerminated {
		t.Fatalf("tombstone outcome = %+v, want the terminated state", outcome)
	}
	if stats := s.Stats(); stats.Certificates != 1 {
		t.Fatalf("certificates after replay = %d, want 1", stats.Certificates)
	}
	mustTickCmp(t, s, 100)
	if _, err := s.Submit(req); !errors.Is(err, impl.ErrTransactionTerminated) {
		t.Fatalf("expired tombstone error = %v, want ErrTransactionTerminated", err)
	}
}

func TestProtectionFailureTerminatesOpenTransaction(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 50, MaxPolls: 4})
	transaction := mustSubmit(t, s, enrollmentRequest(s, "t1", "n1", "d1", "CN=Terminal"))
	bad := pollRequest(s, "t1", "p1")
	bad.ProtectedHeader = "tampered"
	if _, err := s.Poll(bad); !errors.Is(err, impl.ErrProtectionFailed) {
		t.Fatalf("poll protection error = %v, want ErrProtectionFailed", err)
	}
	current, err := s.Transaction("t1")
	if err != nil || current.State != impl.TransactionTerminated {
		t.Fatalf("transaction after protection failure = %+v/%v, want terminated", current, err)
	}
	if _, ok := s.Certificate("t1"); !ok {
		t.Fatalf("issued certificate disappeared")
	}
	if certificate, _ := s.Certificate("t1"); certificate.Usable || certificate.Digest != transaction.IssuedCertificate {
		t.Fatalf("certificate after protection failure = %+v, want unusable", certificate)
	}
}

func TestMaxOpenTransactionsBudget(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 1, TombstoneRetention: 50, MaxPolls: 4})
	first := mustSubmit(t, s, enrollmentRequest(s, "t1", "n1", "d1", "CN=One"))
	if _, err := s.Submit(enrollmentRequest(s, "t2", "n2", "d2", "CN=Two")); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("open transaction budget error = %v, want ErrBudgetExceeded", err)
	}
	if _, err := s.Confirm(confirmRequest(s, "t1", "c1", first.IssuedCertificate)); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	mustSubmit(t, s, enrollmentRequest(s, "t2", "n2", "d2", "CN=Two"))
}

func TestStatsAndAccessors(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 5, TombstoneRetention: 50, MaxPolls: 4})
	first := mustSubmit(t, s, enrollmentRequest(s, "t1", "n1", "d1", "CN=One"))
	if _, err := s.Poll(pollRequest(s, "t1", "p1")); err != nil {
		t.Fatalf("Poll failed: %v", err)
	}
	if _, err := s.Confirm(confirmRequest(s, "t1", "c1", first.IssuedCertificate)); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	mustSubmit(t, s, enrollmentRequest(s, "t2", "n2", "d2", "CN=Two"))
	if _, err := s.Confirm(confirmRequest(s, "t2", "c2", "wrong")); !errors.Is(err, impl.ErrConfirmationMismatch) {
		t.Fatalf("confirmation mismatch error = %v, want ErrConfirmationMismatch", err)
	}
	stats := s.Stats()
	if stats.Open != 0 || stats.Completed != 1 || stats.Terminated != 1 || stats.Tombstones != 1 || stats.Certificates != 2 || stats.Polls != 1 {
		t.Fatalf("stats = %+v, want one completed, one terminated and two certificates", stats)
	}
	if _, err := s.Transaction("ghost"); !errors.Is(err, impl.ErrTransactionUnknown) {
		t.Fatalf("unknown transaction error = %v, want ErrTransactionUnknown", err)
	}
	if _, ok := s.Tombstone("t1"); ok {
		t.Fatalf("completed transaction was tombstoned")
	}
}

func TestSnapshotRestorePreservesTransactions(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 0, MaxPolls: 4})
	req := enrollmentRequest(s, "t1", "n1", "d1", "CN=One")
	mustSubmit(t, s, req)
	if _, err := s.Poll(pollRequest(s, "t1", "p1")); err != nil {
		t.Fatalf("Poll failed: %v", err)
	}
	mustSubmit(t, s, enrollmentRequest(s, "t2", "n2", "d2", "CN=Two"))
	if _, err := s.Confirm(confirmRequest(s, "t2", "c1", "wrong")); !errors.Is(err, impl.ErrConfirmationMismatch) {
		t.Fatalf("confirmation mismatch error = %v, want ErrConfirmationMismatch", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 8, MaxOpenTransactions: 4, TombstoneRetention: 0, MaxPolls: 4})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	transaction, err := restored.Transaction("t1")
	if err != nil || transaction.State != impl.TransactionAwaitingConfirmation || transaction.Polls != 1 {
		t.Fatalf("restored transaction = %+v/%v, want awaiting confirmation with one poll", transaction, err)
	}
	outcome, err := restored.Submit(req)
	if err != nil || outcome.Created {
		t.Fatalf("restored duplicate submit = %+v/%v, want the existing transaction", outcome, err)
	}
	terminated, err := restored.Submit(enrollmentRequest(restored, "t2", "n2", "d2", "CN=Two"))
	if err != nil || terminated.Created || terminated.Transaction.State != impl.TransactionTerminated {
		t.Fatalf("restored tombstone submit = %+v/%v, want the terminated state", terminated, err)
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if _, err := restored.Transaction("t1"); err != nil {
		t.Fatalf("state after malformed restore failed: %v", err)
	}
}

func TestNonceWindowBoundsReplays(t *testing.T) {
	s := newCmp(impl.CmpConfig{TransactionTTL: 100, NonceWindow: 2, MaxOpenTransactions: 8, TombstoneRetention: 50, MaxPolls: 4})
	mustSubmit(t, s, enrollmentRequest(s, "t1", "n1", "d1", "CN=One"))
	mustSubmit(t, s, enrollmentRequest(s, "t2", "n2", "d2", "CN=Two"))
	mustSubmit(t, s, enrollmentRequest(s, "t3", "n3", "d3", "CN=Three"))
	mustSubmit(t, s, enrollmentRequest(s, "t4", "n1", "d4", "CN=Four"))
	if stats := s.Stats(); stats.Open != 4 || stats.Certificates != 4 {
		t.Fatalf("stats = %+v, want four open transactions", stats)
	}
}
