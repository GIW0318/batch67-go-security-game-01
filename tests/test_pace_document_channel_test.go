package task

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-04"
)

func newPaceChannel(t *testing.T, maxAttempts, maxAPDUs int) *impl.PaceDocumentChannel {
	t.Helper()
	d := impl.NewPaceDocumentChannel(impl.PaceConfig{
		MappingAlgorithms: []string{"generic", "integrated"},
		MaxAttempts:       maxAttempts,
		MaxAPDUs:          maxAPDUs,
		MaxChainBytes:     8,
		SessionLifetime:   100,
	}, impl.PacePassword{Reference: "MRZ", Value: "mrz-secret"})
	d.SetNow(500)
	return d
}

func openPaceChannel(t *testing.T, d *impl.PaceDocumentChannel) impl.PaceSession {
	t.Helper()
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	session, err := d.StartPace("generic", "mrz-secret")
	if err != nil {
		t.Fatalf("StartPace failed: %v", err)
	}
	if _, err := d.MapKeys(session.ID, "reader-public-1"); err != nil {
		t.Fatalf("MapKeys failed: %v", err)
	}
	documentToken, err := d.DocumentToken(session.ID)
	if err != nil {
		t.Fatalf("DocumentToken failed: %v", err)
	}
	readerToken, err := d.ReaderToken(session.ID)
	if err != nil {
		t.Fatalf("ReaderToken failed: %v", err)
	}
	established, err := d.VerifyTokens(session.ID, documentToken, readerToken)
	if err != nil {
		t.Fatalf("VerifyTokens failed: %v", err)
	}
	if established.State != impl.PaceSecureMessaging {
		t.Fatalf("session = %+v, want secure messaging", established)
	}
	return established
}

func TestSelectApplicationRequired(t *testing.T) {
	d := newPaceChannel(t, 4, 6)
	if _, err := d.StartPace("generic", "mrz-secret"); !errors.Is(err, impl.ErrStateViolation) {
		t.Fatalf("start before selection error = %v, want ErrStateViolation", err)
	}
	if err := d.SelectApplication(""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank application error = %v, want ErrInvalidRequest", err)
	}
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	if _, err := d.StartPace("generic", "mrz-secret"); err != nil {
		t.Fatalf("StartPace after selection failed: %v", err)
	}
}

func TestStartPaceNegotiatesMapping(t *testing.T) {
	d := newPaceChannel(t, 4, 6)
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	if _, err := d.StartPace("vision", "mrz-secret"); !errors.Is(err, impl.ErrUnsupportedMapping) {
		t.Fatalf("unsupported mapping error = %v, want ErrUnsupportedMapping", err)
	}
	session, err := d.StartPace("integrated", "mrz-secret")
	if err != nil {
		t.Fatalf("StartPace failed: %v", err)
	}
	if session.State != impl.PaceStarted || session.Mapping != "integrated" {
		t.Fatalf("session = %+v, want integrated mapping started", session)
	}
	if session.PasswordReference != "MRZ" || session.DocumentPublic == "" {
		t.Fatalf("session password/public = %q/%q", session.PasswordReference, session.DocumentPublic)
	}
	if d.PasswordReference() != "MRZ" {
		t.Fatalf("password reference = %q, want MRZ", d.PasswordReference())
	}
}

func TestWrongPasswordDecrementsAttempts(t *testing.T) {
	d := newPaceChannel(t, 4, 6)
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	if d.Attempts() != 4 {
		t.Fatalf("initial attempts = %d, want 4", d.Attempts())
	}
	if _, err := d.StartPace("generic", "wrong-password"); !errors.Is(err, impl.ErrPasswordMismatch) {
		t.Fatalf("wrong password error = %v, want ErrPasswordMismatch", err)
	}
	if d.Attempts() != 3 {
		t.Fatalf("attempts after failure = %d, want 3", d.Attempts())
	}
	if stats := d.Stats(); stats.Failures != 1 {
		t.Fatalf("failures = %d, want 1", stats.Failures)
	}
	if _, err := d.StartPace("generic", "mrz-secret"); err != nil {
		t.Fatalf("start with correct password failed: %v", err)
	}
}

func TestAttemptsExhaustionBlocksDocument(t *testing.T) {
	d := newPaceChannel(t, 2, 6)
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	if _, err := d.StartPace("generic", "bad-one"); !errors.Is(err, impl.ErrPasswordMismatch) {
		t.Fatalf("first failure error = %v, want ErrPasswordMismatch", err)
	}
	if _, err := d.StartPace("generic", "bad-two"); !errors.Is(err, impl.ErrPasswordMismatch) {
		t.Fatalf("second failure error = %v, want ErrPasswordMismatch", err)
	}
	if !d.Blocked() || d.Attempts() != 0 {
		t.Fatalf("blocked/attempts = %v/%d, want true/0", d.Blocked(), d.Attempts())
	}
	if _, err := d.StartPace("generic", "mrz-secret"); !errors.Is(err, impl.ErrDocumentBlocked) {
		t.Fatalf("blocked document error = %v, want ErrDocumentBlocked", err)
	}
}

func TestMapKeysAndTokenFlow(t *testing.T) {
	d := newPaceChannel(t, 4, 6)
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	session, err := d.StartPace("generic", "mrz-secret")
	if err != nil {
		t.Fatalf("StartPace failed: %v", err)
	}
	if _, err := d.MapKeys(session.ID, ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty reader public error = %v, want ErrInvalidRequest", err)
	}
	if _, err := d.MapKeys(session.ID, session.DocumentPublic); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("reused document public error = %v, want ErrInvalidRequest", err)
	}
	mapped, err := d.MapKeys(session.ID, "reader-public-1")
	if err != nil {
		t.Fatalf("MapKeys failed: %v", err)
	}
	if mapped.State != impl.PaceMapped || mapped.ReaderPublic != "reader-public-1" {
		t.Fatalf("mapped session = %+v, want mapped with reader public", mapped)
	}
	documentToken, err := d.DocumentToken(session.ID)
	if err != nil {
		t.Fatalf("DocumentToken failed: %v", err)
	}
	readerToken, err := d.ReaderToken(session.ID)
	if err != nil {
		t.Fatalf("ReaderToken failed: %v", err)
	}
	if len(documentToken) == 0 || len(readerToken) == 0 {
		t.Fatal("authentication token is empty")
	}
	if bytes.Equal(documentToken, readerToken) {
		t.Fatal("document and reader tokens are identical")
	}
}

func TestVerifyTokensRejectsTamperedTokens(t *testing.T) {
	d := newPaceChannel(t, 4, 6)
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	session, err := d.StartPace("generic", "mrz-secret")
	if err != nil {
		t.Fatalf("StartPace failed: %v", err)
	}
	if _, err := d.MapKeys(session.ID, "reader-public-1"); err != nil {
		t.Fatalf("MapKeys failed: %v", err)
	}
	documentToken, err := d.DocumentToken(session.ID)
	if err != nil {
		t.Fatalf("DocumentToken failed: %v", err)
	}
	readerToken, err := d.ReaderToken(session.ID)
	if err != nil {
		t.Fatalf("ReaderToken failed: %v", err)
	}
	tampered := append([]byte(nil), documentToken...)
	tampered[0] ^= 0xff
	if _, err := d.VerifyTokens(session.ID, tampered, readerToken); !errors.Is(err, impl.ErrTokenMismatch) {
		t.Fatalf("tampered document token error = %v, want ErrTokenMismatch", err)
	}
	after, ok := d.Session(session.ID)
	if !ok || after.State != impl.PaceTerminated {
		t.Fatalf("session after token mismatch = %+v/%v, want terminated", after, ok)
	}
	if _, err := d.SealMessage(session.ID, []byte("cmd")); !errors.Is(err, impl.ErrSessionTerminated) {
		t.Fatalf("seal after token mismatch error = %v, want ErrSessionTerminated", err)
	}

	second := newPaceChannel(t, 4, 6)
	other := openPaceSessionForTamper(t, second)
	otherDocument, err := second.DocumentToken(other.ID)
	if err != nil {
		t.Fatalf("DocumentToken failed: %v", err)
	}
	otherReader, err := second.ReaderToken(other.ID)
	if err != nil {
		t.Fatalf("ReaderToken failed: %v", err)
	}
	badReader := append([]byte(nil), otherReader...)
	badReader[0] ^= 0xff
	if _, err := second.VerifyTokens(other.ID, otherDocument, badReader); !errors.Is(err, impl.ErrTokenMismatch) {
		t.Fatalf("tampered reader token error = %v, want ErrTokenMismatch", err)
	}
}

func openPaceSessionForTamper(t *testing.T, d *impl.PaceDocumentChannel) impl.PaceSession {
	t.Helper()
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	session, err := d.StartPace("generic", "mrz-secret")
	if err != nil {
		t.Fatalf("StartPace failed: %v", err)
	}
	if _, err := d.MapKeys(session.ID, "reader-public-2"); err != nil {
		t.Fatalf("MapKeys failed: %v", err)
	}
	return session
}

func TestSecureMessagingRoundTrip(t *testing.T) {
	d := newPaceChannel(t, 4, 8)
	session := openPaceChannel(t, d)
	if session.SendCounter != 0 || session.KeyGeneration == 0 {
		t.Fatalf("session = %+v, want zero counter and advanced key generation", session)
	}
	for _, payload := range []string{"cmd1", "cmd2", "cmd3"} {
		sealed, err := d.SealMessage(session.ID, []byte(payload))
		if err != nil {
			t.Fatalf("SealMessage failed: %v", err)
		}
		opened, err := d.OpenMessage(session.ID, sealed)
		if err != nil {
			t.Fatalf("OpenMessage failed: %v", err)
		}
		if string(opened) != payload {
			t.Fatalf("opened payload = %q, want %q", opened, payload)
		}
	}
}

func TestCounterReplayTerminatesSession(t *testing.T) {
	d := newPaceChannel(t, 4, 8)
	session := openPaceChannel(t, d)
	sealed, err := d.SealMessage(session.ID, []byte("cmd"))
	if err != nil {
		t.Fatalf("SealMessage failed: %v", err)
	}
	if _, err := d.OpenMessage(session.ID, sealed); err != nil {
		t.Fatalf("first OpenMessage failed: %v", err)
	}
	if _, err := d.OpenMessage(session.ID, sealed); !errors.Is(err, impl.ErrCounterMismatch) {
		t.Fatalf("replayed message error = %v, want ErrCounterMismatch", err)
	}
	if after, ok := d.Session(session.ID); !ok || after.State != impl.PaceTerminated {
		t.Fatalf("session after replay = %+v/%v, want terminated", after, ok)
	}
	if _, err := d.OpenMessage(session.ID, sealed); !errors.Is(err, impl.ErrSessionTerminated) {
		t.Fatalf("open after termination error = %v, want ErrSessionTerminated", err)
	}
}

func TestTamperedCiphertextTerminates(t *testing.T) {
	d := newPaceChannel(t, 4, 8)
	session := openPaceChannel(t, d)
	sealed, err := d.SealMessage(session.ID, []byte("cmd"))
	if err != nil {
		t.Fatalf("SealMessage failed: %v", err)
	}
	sealed[len(sealed)-1] ^= 0xff
	if _, err := d.OpenMessage(session.ID, sealed); !errors.Is(err, impl.ErrIntegrity) {
		t.Fatalf("tampered message error = %v, want ErrIntegrity", err)
	}
	if after, ok := d.Session(session.ID); !ok || after.State != impl.PaceTerminated {
		t.Fatalf("session after tampering = %+v/%v, want terminated", after, ok)
	}
}

func TestAPDUBudgetTerminates(t *testing.T) {
	d := newPaceChannel(t, 4, 3)
	session := openPaceChannel(t, d)
	first, err := d.SealMessage(session.ID, []byte("cmd1"))
	if err != nil {
		t.Fatalf("first SealMessage failed: %v", err)
	}
	if _, err := d.OpenMessage(session.ID, first); err != nil {
		t.Fatalf("first OpenMessage failed: %v", err)
	}
	second, err := d.SealMessage(session.ID, []byte("cmd2"))
	if err != nil {
		t.Fatalf("second SealMessage failed: %v", err)
	}
	if _, err := d.OpenMessage(session.ID, second); !errors.Is(err, impl.ErrAPDUBudget) {
		t.Fatalf("over budget error = %v, want ErrAPDUBudget", err)
	}
	if after, ok := d.Session(session.ID); !ok || after.State != impl.PaceTerminated {
		t.Fatalf("session after budget = %+v/%v, want terminated", after, ok)
	}
}

func TestChainLengthBudgetTerminates(t *testing.T) {
	d := newPaceChannel(t, 4, 8)
	session := openPaceChannel(t, d)
	if _, err := d.SealMessage(session.ID, []byte(strings.Repeat("x", 9))); !errors.Is(err, impl.ErrChainTooLong) {
		t.Fatalf("oversized payload error = %v, want ErrChainTooLong", err)
	}
	if after, ok := d.Session(session.ID); !ok || after.State != impl.PaceTerminated {
		t.Fatalf("session after oversized payload = %+v/%v, want terminated", after, ok)
	}
}

func TestSessionLifetimeExpires(t *testing.T) {
	d := newPaceChannel(t, 4, 8)
	session := openPaceChannel(t, d)
	d.SetNow(601)
	if _, err := d.SealMessage(session.ID, []byte("cmd")); !errors.Is(err, impl.ErrSessionExpired) {
		t.Fatalf("expired session error = %v, want ErrSessionExpired", err)
	}
	if after, ok := d.Session(session.ID); !ok || after.State != impl.PaceTerminated {
		t.Fatalf("session after expiry = %+v/%v, want terminated", after, ok)
	}
}

func TestConcurrentPasswordAttemptsConsumeOnce(t *testing.T) {
	d := newPaceChannel(t, 8, 8)
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := d.StartPace("generic", "wrong-password")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	mismatch := 0
	blocked := 0
	for err := range errs {
		switch {
		case errors.Is(err, impl.ErrPasswordMismatch):
			mismatch++
		case errors.Is(err, impl.ErrDocumentBlocked):
			blocked++
		default:
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	if mismatch != 8 || blocked != workers-8 {
		t.Fatalf("mismatch/blocked = %d/%d, want 8/%d", mismatch, blocked, workers-8)
	}
	if d.Attempts() != 0 || !d.Blocked() {
		t.Fatalf("attempts/blocked = %d/%v, want 0/true", d.Attempts(), d.Blocked())
	}
}

func TestSnapshotRestorePreservesCounterAndBlocked(t *testing.T) {
	d := newPaceChannel(t, 4, 10)
	if err := d.SelectApplication("eMRTD"); err != nil {
		t.Fatalf("SelectApplication failed: %v", err)
	}
	if _, err := d.StartPace("generic", "bad-one"); !errors.Is(err, impl.ErrPasswordMismatch) {
		t.Fatalf("first bad password error = %v", err)
	}
	if _, err := d.StartPace("generic", "bad-two"); !errors.Is(err, impl.ErrPasswordMismatch) {
		t.Fatalf("second bad password error = %v", err)
	}
	session, err := d.StartPace("generic", "mrz-secret")
	if err != nil {
		t.Fatalf("StartPace failed: %v", err)
	}
	if _, err := d.MapKeys(session.ID, "reader-public-1"); err != nil {
		t.Fatalf("MapKeys failed: %v", err)
	}
	documentToken, err := d.DocumentToken(session.ID)
	if err != nil {
		t.Fatalf("DocumentToken failed: %v", err)
	}
	readerToken, err := d.ReaderToken(session.ID)
	if err != nil {
		t.Fatalf("ReaderToken failed: %v", err)
	}
	if _, err := d.VerifyTokens(session.ID, documentToken, readerToken); err != nil {
		t.Fatalf("VerifyTokens failed: %v", err)
	}
	first, err := d.SealMessage(session.ID, []byte("cmd1"))
	if err != nil {
		t.Fatalf("SealMessage failed: %v", err)
	}
	if _, err := d.OpenMessage(session.ID, first); err != nil {
		t.Fatalf("OpenMessage failed: %v", err)
	}
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPaceDocumentChannel(impl.PaceConfig{
		MappingAlgorithms: []string{"generic", "integrated"},
		MaxAttempts:       4,
		MaxAPDUs:          10,
		MaxChainBytes:     8,
		SessionLifetime:   100,
	}, impl.PacePassword{Reference: "MRZ", Value: "mrz-secret"})
	restored.SetNow(500)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Attempts() != 2 {
		t.Fatalf("restored attempts = %d, want 2", restored.Attempts())
	}
	got, ok := restored.Session(session.ID)
	if !ok || got.State != impl.PaceSecureMessaging || got.SendCounter != 2 {
		t.Fatalf("restored session = %+v/%v, want secure messaging with counter 2", got, ok)
	}
	second, err := restored.SealMessage(session.ID, []byte("cmd2"))
	if err != nil {
		t.Fatalf("seal after restore failed: %v", err)
	}
	opened, err := restored.OpenMessage(session.ID, second)
	if err != nil || string(opened) != "cmd2" {
		t.Fatalf("open after restore = %q/%v, want cmd2", opened, err)
	}
	if _, err := restored.OpenMessage(session.ID, first); !errors.Is(err, impl.ErrCounterMismatch) {
		t.Fatalf("replayed pre-snapshot message error = %v, want ErrCounterMismatch", err)
	}
}

func TestRestoreMalformedAndStats(t *testing.T) {
	d := newPaceChannel(t, 4, 8)
	if err := d.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := d.Restore([]byte("not-a-paced-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage snapshot error = %v, want ErrBadSnapshot", err)
	}
	session := openPaceChannel(t, d)
	if err := d.Terminate(session.ID); err != nil {
		t.Fatalf("Terminate failed: %v", err)
	}
	if err := d.Terminate(session.ID); err != nil {
		t.Fatalf("repeated Terminate failed: %v", err)
	}
	if _, ok := d.Session("session-ghost"); ok {
		t.Fatal("Session reported an unknown session")
	}
	if _, err := d.SealMessage("session-ghost", []byte("cmd")); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("unknown session seal error = %v, want ErrSessionNotFound", err)
	}
	if stats := d.Stats(); stats.Sessions != 1 || stats.Terminated == 0 {
		t.Fatalf("stats = %+v, want one session and a terminate", stats)
	}
}
