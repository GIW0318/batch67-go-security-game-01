package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-12"
)

var otpNow = time.Date(2026, 11, 4, 8, 30, 0, 0, time.UTC)

var otpKey = []byte("0123456789abcdef0123456789abcdef")

var otpKey2 = []byte("abcdefghijklmnopqrstuvwxyz012345")

func newCounter(resync, daily, failures int) *impl.YubicoOtpCounter {
	c := impl.NewYubicoOtpCounter(impl.OtpConfig{
		ResyncWindow:  resync,
		DailyLimit:    daily,
		MaxFailures:   failures,
		TimestampSkew: 0,
	})
	c.SetNow(otpNow)
	return c
}

func registerToken(t *testing.T, c *impl.YubicoOtpCounter, publicID string, counter, timestamp int) impl.TokenRecord {
	t.Helper()
	record, err := c.Register(impl.TokenRegistration{
		PublicID:  publicID,
		Key:       otpKey,
		PrivateID: "private-" + publicID,
		Counter:   counter,
		Timestamp: timestamp,
	})
	if err != nil {
		t.Fatalf("Register(%q) failed: %v", publicID, err)
	}
	return record
}

func sealOtp(t *testing.T, key []byte, publicID string, counter, timestamp, session int) string {
	t.Helper()
	nonce := make([]byte, 12)
	nonce[0] = byte(counter)
	nonce[1] = byte(timestamp)
	nonce[2] = byte(session)
	otp, err := impl.SealOtp(key, impl.OtpPayload{
		PublicID:       publicID,
		PrivateID:      "private-" + publicID,
		Counter:        counter,
		Timestamp:      timestamp,
		SessionCounter: session,
	}, nonce)
	if err != nil {
		t.Fatalf("SealOtp(%q, %d) failed: %v", publicID, counter, err)
	}
	return otp
}

func TestRegisterValidatesAndRejectsDuplicate(t *testing.T) {
	c := newCounter(10, 0, 3)
	if _, err := c.Register(impl.TokenRegistration{PublicID: "", Key: otpKey, PrivateID: "private"}); !errors.Is(err, impl.ErrInvalidRegistration) {
		t.Fatalf("blank public id error = %v, want ErrInvalidRegistration", err)
	}
	if _, err := c.Register(impl.TokenRegistration{PublicID: "token-1", Key: []byte("short"), PrivateID: "private"}); !errors.Is(err, impl.ErrInvalidRegistration) {
		t.Fatalf("short key error = %v, want ErrInvalidRegistration", err)
	}
	if _, err := c.Register(impl.TokenRegistration{PublicID: "token-1", Key: otpKey, PrivateID: ""}); !errors.Is(err, impl.ErrInvalidRegistration) {
		t.Fatalf("blank private id error = %v, want ErrInvalidRegistration", err)
	}
	record := registerToken(t, c, "token-1", 5, 1000)
	if record.Counter != 5 || record.Timestamp != 1000 {
		t.Fatalf("registered record = %+v, want counter 5 and timestamp 1000", record)
	}
	if record.Frozen || record.ResyncRequired {
		t.Fatalf("fresh record = %+v, want neither frozen nor resync-blocked", record)
	}
	if _, err := c.Register(impl.TokenRegistration{
		PublicID:  "token-1",
		Key:       otpKey,
		PrivateID: "private-other",
		Counter:   0,
		Timestamp: 0,
	}); !errors.Is(err, impl.ErrTokenExists) {
		t.Fatalf("duplicate registration error = %v, want ErrTokenExists", err)
	}
	if stats := c.Stats(); stats.Tokens != 1 {
		t.Fatalf("token counter = %d, want 1", stats.Tokens)
	}
}

func TestVerifyAcceptsFirstOtp(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	otp := sealOtp(t, otpKey, "token-1", 1, 1001, 7)
	result, err := c.Verify(otp)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !result.Accepted {
		t.Fatalf("result = %+v, want accepted", result)
	}
	if result.Counter != 1 || result.HighWater != 1 {
		t.Fatalf("result counter = %d, high water = %d, want 1 and 1", result.Counter, result.HighWater)
	}
	if result.SessionCounter != 7 || result.Timestamp != 1001 {
		t.Fatalf("result payload = %+v, want session 7 and timestamp 1001", result)
	}
	record, ok := c.Token("token-1")
	if !ok {
		t.Fatal("Token reported no record")
	}
	if record.Counter != 1 || record.Accepted != 1 {
		t.Fatalf("token after accept = %+v, want counter 1 and one acceptance", record)
	}
	if !record.LastAcceptedAt.Equal(otpNow) {
		t.Fatalf("last accepted at = %v, want %v", record.LastAcceptedAt, otpNow)
	}
}

func TestVerifyAdvancesHighWater(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	first := sealOtp(t, otpKey, "token-1", 5, 1005, 1)
	if _, err := c.Verify(first); err != nil {
		t.Fatalf("first verify failed: %v", err)
	}
	second := sealOtp(t, otpKey, "token-1", 7, 1007, 2)
	result, err := c.Verify(second)
	if err != nil {
		t.Fatalf("second verify failed: %v", err)
	}
	if result.HighWater != 7 {
		t.Fatalf("high water = %d, want 7", result.HighWater)
	}
	record, _ := c.Token("token-1")
	if record.Counter != 7 || record.Timestamp != 1007 {
		t.Fatalf("token after two accepts = %+v, want counter 7 and timestamp 1007", record)
	}
	if stats := c.Stats(); stats.Accepted != 2 || stats.Rejected != 0 {
		t.Fatalf("stats = %+v, want two accepted and no rejection", stats)
	}
}

func TestVerifyRejectsReplayedOtp(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	otp := sealOtp(t, otpKey, "token-1", 3, 1003, 4)
	if _, err := c.Verify(otp); err != nil {
		t.Fatalf("first verify failed: %v", err)
	}
	if _, err := c.Verify(otp); !errors.Is(err, impl.ErrOtpRejected) {
		t.Fatalf("replayed otp error = %v, want ErrOtpRejected", err)
	}
	record, _ := c.Token("token-1")
	if record.Counter != 3 || record.Frozen {
		t.Fatalf("token after replay = %+v, want counter 3 and not frozen", record)
	}
	if stats := c.Stats(); stats.Duplicates != 1 {
		t.Fatalf("duplicate counter = %d, want 1", stats.Duplicates)
	}
}

func TestVerifyRejectsMalformedOtp(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	if _, err := c.Verify("token-1.not-a-valid-otp"); !errors.Is(err, impl.ErrOtpRejected) {
		t.Fatalf("malformed otp error = %v, want ErrOtpRejected", err)
	}
	record, _ := c.Token("token-1")
	if record.Failed != 1 {
		t.Fatalf("failed counter = %d, want 1", record.Failed)
	}
	if stats := c.Stats(); stats.Rejected != 1 {
		t.Fatalf("rejected counter = %d, want 1", stats.Rejected)
	}
}

func TestVerifyRejectsUnknownPublicID(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	unknown := sealOtp(t, otpKey, "token-2", 1, 1001, 1)
	if _, err := c.Verify(unknown); !errors.Is(err, impl.ErrOtpRejected) {
		t.Fatalf("unknown token error = %v, want ErrOtpRejected", err)
	}
	if stats := c.Stats(); stats.Accepted != 0 {
		t.Fatalf("accepted counter = %d, want 0", stats.Accepted)
	}
}

func TestVerifyAcceptsWithinResyncWindow(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 5, 1000)
	otp := sealOtp(t, otpKey, "token-1", 15, 1015, 1)
	result, err := c.Verify(otp)
	if err != nil {
		t.Fatalf("verify within resync window failed: %v", err)
	}
	if result.HighWater != 15 {
		t.Fatalf("high water = %d, want 15", result.HighWater)
	}
	record, _ := c.Token("token-1")
	if record.Counter != 15 || record.ResyncRequired {
		t.Fatalf("token after resync accept = %+v, want counter 15 and no resync mark", record)
	}
}

func TestVerifyRequiresReRegistrationBeyondWindow(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 5, 1000)
	tooFar := sealOtp(t, otpKey, "token-1", 20, 1020, 1)
	if _, err := c.Verify(tooFar); !errors.Is(err, impl.ErrResyncRequired) {
		t.Fatalf("counter beyond window error = %v, want ErrResyncRequired", err)
	}
	record, _ := c.Token("token-1")
	if !record.ResyncRequired {
		t.Fatalf("token after counter beyond window = %+v, want resync mark", record)
	}
	if record.Frozen {
		t.Fatalf("token after counter beyond window = %+v, want not frozen", record)
	}
	if record.Counter != 5 {
		t.Fatalf("high water after rejected resync = %d, want 5", record.Counter)
	}
	later := sealOtp(t, otpKey, "token-1", 21, 1021, 2)
	if _, err := c.Verify(later); !errors.Is(err, impl.ErrResyncRequired) {
		t.Fatalf("verification before re-registration error = %v, want ErrResyncRequired", err)
	}
}

func TestReRegisterRestoresToken(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 5, 1000)
	if _, err := c.Verify(sealOtp(t, otpKey, "token-1", 30, 1030, 1)); !errors.Is(err, impl.ErrResyncRequired) {
		t.Fatalf("setup resync error = %v, want ErrResyncRequired", err)
	}
	record, err := c.ReRegister(impl.TokenRegistration{
		PublicID:  "token-1",
		Key:       otpKey2,
		PrivateID: "private-token-1",
		Counter:   100,
		Timestamp: 2000,
	})
	if err != nil {
		t.Fatalf("ReRegister failed: %v", err)
	}
	if record.Counter != 100 || record.Timestamp != 2000 {
		t.Fatalf("re-registered record = %+v, want counter 100 and timestamp 2000", record)
	}
	if record.Frozen || record.ResyncRequired {
		t.Fatalf("re-registered record = %+v, want cleared freeze and resync marks", record)
	}
	result, err := c.Verify(sealOtp(t, otpKey2, "token-1", 101, 2001, 2))
	if err != nil {
		t.Fatalf("verify after re-registration failed: %v", err)
	}
	if result.HighWater != 101 {
		t.Fatalf("high water after re-registration = %d, want 101", result.HighWater)
	}
	registerToken(t, c, "token-2", 0, 1000)
	if _, err := c.ReRegister(impl.TokenRegistration{
		PublicID:  "token-2",
		Key:       otpKey,
		PrivateID: "private-token-2",
		Counter:   0,
		Timestamp: 1000,
	}); !errors.Is(err, impl.ErrReRegisterDenied) {
		t.Fatalf("re-registration of healthy token error = %v, want ErrReRegisterDenied", err)
	}
}

func TestVerifyEnforcesDailyLimit(t *testing.T) {
	c := newCounter(10, 2, 3)
	registerToken(t, c, "token-1", 0, 1000)
	if _, err := c.Verify(sealOtp(t, otpKey, "token-1", 1, 1001, 1)); err != nil {
		t.Fatalf("first verify failed: %v", err)
	}
	if _, err := c.Verify(sealOtp(t, otpKey, "token-1", 2, 1002, 2)); err != nil {
		t.Fatalf("second verify failed: %v", err)
	}
	if _, err := c.Verify(sealOtp(t, otpKey, "token-1", 3, 1003, 3)); !errors.Is(err, impl.ErrDailyLimit) {
		t.Fatalf("third verify error = %v, want ErrDailyLimit", err)
	}
	record, _ := c.Token("token-1")
	if record.Counter != 2 {
		t.Fatalf("high water after daily limit = %d, want 2", record.Counter)
	}
}

func TestFreezeBlocksVerification(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	if err := c.Freeze("token-1"); err != nil {
		t.Fatalf("Freeze failed: %v", err)
	}
	if _, err := c.Verify(sealOtp(t, otpKey, "token-1", 1, 1001, 1)); !errors.Is(err, impl.ErrTokenFrozen) {
		t.Fatalf("verify on frozen token error = %v, want ErrTokenFrozen", err)
	}
	if err := c.Freeze("token-unknown"); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("freeze unknown token error = %v, want ErrTokenNotFound", err)
	}
}

func TestFailuresFreezeToken(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	for i := 0; i < 3; i += 1 {
		if _, err := c.Verify("token-1.bad-segment"); !errors.Is(err, impl.ErrOtpRejected) {
			t.Fatalf("failure %d error = %v, want ErrOtpRejected", i+1, err)
		}
	}
	record, _ := c.Token("token-1")
	if !record.Frozen {
		t.Fatalf("token after three failures = %+v, want frozen", record)
	}
	if record.Failed != 3 {
		t.Fatalf("failed counter = %d, want 3", record.Failed)
	}
	if _, err := c.Verify(sealOtp(t, otpKey, "token-1", 1, 1001, 1)); !errors.Is(err, impl.ErrTokenFrozen) {
		t.Fatalf("valid otp on frozen token error = %v, want ErrTokenFrozen", err)
	}
}

func TestSnapshotRestorePreservesHighWater(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	accepted := sealOtp(t, otpKey, "token-1", 5, 1005, 1)
	if _, err := c.Verify(accepted); err != nil {
		t.Fatalf("verify before snapshot failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCounter(10, 0, 3)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	record, ok := restored.Token("token-1")
	if !ok || record.Counter != 5 {
		t.Fatalf("restored token = %+v/%v, want counter 5", record, ok)
	}
	if _, err := restored.Verify(accepted); !errors.Is(err, impl.ErrOtpRejected) {
		t.Fatalf("pre-snapshot otp after restore error = %v, want ErrOtpRejected", err)
	}
	result, err := restored.Verify(sealOtp(t, otpKey, "token-1", 6, 1006, 2))
	if err != nil {
		t.Fatalf("verify after restore failed: %v", err)
	}
	if result.HighWater != 6 {
		t.Fatalf("high water after restore = %d, want 6", result.HighWater)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 5, 1000)
	if err := c.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	record, ok := c.Token("token-1")
	if !ok || record.Counter != 5 {
		t.Fatalf("token after malformed restore = %+v/%v, want counter 5", record, ok)
	}
}

func TestConcurrentVerifySameOtpSingleSuccess(t *testing.T) {
	c := newCounter(10, 0, 3)
	registerToken(t, c, "token-1", 0, 1000)
	otp := sealOtp(t, otpKey, "token-1", 1, 1001, 1)
	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i += 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.Verify(otp)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	accepted, rejected := 0, 0
	for err := range results {
		switch {
		case err == nil:
			accepted += 1
		case errors.Is(err, impl.ErrOtpRejected):
			rejected += 1
		default:
			t.Fatalf("concurrent verify error = %v, want nil or ErrOtpRejected", err)
		}
	}
	if accepted != 1 || rejected != workers-1 {
		t.Fatalf("concurrent verifies = %d accepted and %d rejected, want 1 and %d", accepted, rejected, workers-1)
	}
	if stats := c.Stats(); stats.Accepted != 1 {
		t.Fatalf("accepted counter = %d, want 1", stats.Accepted)
	}
}
