package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-totp-window-ledger"
)

func testTOTPConfig() impl.TOTPLedgerConfig {
	return impl.TOTPLedgerConfig{
		MaxUsers:        64,
		MaxCodesPerUser: 8,
		WindowSkew:      1,
		ReuseRetention:  2,
		CodeDigits:      6,
		SweepBudget:     16,
	}
}

func newTOTPLedger(t *testing.T) *impl.TOTPWindowLedger {
	t.Helper()
	return impl.NewTOTPWindowLedger(testTOTPConfig())
}

func mustRegisterTOTPUser(t *testing.T, ledger *impl.TOTPWindowLedger, userID string) impl.UserState {
	t.Helper()
	user, err := ledger.RegisterUser(userID)
	if err != nil {
		t.Fatalf("RegisterUser(%s): %v", userID, err)
	}
	return user
}

func mustVerifyCode(t *testing.T, ledger *impl.TOTPWindowLedger, userID, code string, step uint64) impl.Verification {
	t.Helper()
	verification, err := ledger.Verify(impl.VerifyRequest{UserID: userID, Code: code, Step: step})
	if err != nil {
		t.Fatalf("Verify(%s, %s, %d): %v", userID, code, step, err)
	}
	return verification
}

func TestNewTOTPLedgerReportsEmptyState(t *testing.T) {
	ledger := newTOTPLedger(t)
	if got := ledger.Config(); got != testTOTPConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testTOTPConfig())
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.CurrentStep(); got != 0 {
		t.Fatalf("CurrentStep() = %d, want 0", got)
	}
	if _, ok := ledger.User("user-1"); ok {
		t.Fatal("User reported a user that was never registered")
	}
	if got := ledger.Users(); len(got) != 0 {
		t.Fatalf("Users() = %+v, want no users", got)
	}
	if got := ledger.UserCount(); got != 0 {
		t.Fatalf("UserCount() = %d, want 0", got)
	}
	if _, ok := ledger.Verification("verification-1"); ok {
		t.Fatal("Verification reported a code that was never accepted")
	}
	if got := ledger.Verifications("user-1"); len(got) != 0 {
		t.Fatalf("Verifications(user-1) = %+v, want no verifications", got)
	}
	if _, ok := ledger.UsedCode("user-1", "123456"); ok {
		t.Fatal("UsedCode reported a code that was never accepted")
	}
	if got := ledger.UsedCodes("user-1"); len(got) != 0 {
		t.Fatalf("UsedCodes(user-1) = %+v, want no used codes", got)
	}
	if got := ledger.UsedCount("user-1"); got != 0 {
		t.Fatalf("UsedCount(user-1) = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Users != 0 || stats.UsedCodes != 0 || stats.Verifications != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Registered != 0 || stats.Accepted != 0 || stats.Rejected != 0 || stats.Retired != 0 {
		t.Fatalf("Stats() = %+v, want zero activity counters", stats)
	}
	if stats.Swept != 0 || stats.Reclaimed != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want zero maintenance counters", stats)
	}
	user := mustRegisterTOTPUser(t, ledger, "user-1")
	if user.UserID != "user-1" || user.Used != 0 || user.RegisteredAt != 0 || user.Generation != 1 {
		t.Fatalf("user = %+v, want a fresh user at step 0", user)
	}
	if got := ledger.UserCount(); got != 1 {
		t.Fatalf("UserCount() = %d, want 1", got)
	}
}

func TestConfigureWindowBoundsTakeEffect(t *testing.T) {
	ledger := newTOTPLedger(t)
	tight := testTOTPConfig()
	tight.MaxUsers = 2
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	mustRegisterTOTPUser(t, ledger, "user-1")
	mustRegisterTOTPUser(t, ledger, "user-2")
	if _, err := ledger.RegisterUser("user-3"); !errors.Is(err, impl.ErrUserLimit) {
		t.Fatalf("RegisterUser past the configured headroom = %v, want ErrUserLimit", err)
	}
	if stats := ledger.Stats(); stats.Users != 2 || stats.Registered != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two users and one rejection", stats)
	}
	if err := ledger.RetireUser("user-1"); err != nil {
		t.Fatalf("RetireUser: %v", err)
	}
	third := mustRegisterTOTPUser(t, ledger, "user-3")
	if third.UserID != "user-3" || third.Generation != 2 {
		t.Fatalf("third user = %+v, want user-3 at generation 2", third)
	}
	if got := ledger.UserCount(); got != 2 {
		t.Fatalf("UserCount() = %d, want the freed slot reused", got)
	}
	stats := ledger.Stats()
	if stats.Users != 2 || stats.Registered != 3 || stats.Retired != 1 {
		t.Fatalf("Stats() = %+v, want two live users after one retirement", stats)
	}
}

func TestConfigureWindowBoundsRejected(t *testing.T) {
	ledger := newTOTPLedger(t)
	base := ledger.Config()
	invalid := []impl.TOTPLedgerConfig{
		{MaxUsers: 0, MaxCodesPerUser: 8, WindowSkew: 1, ReuseRetention: 2, CodeDigits: 6, SweepBudget: 16},
		{MaxUsers: 64, MaxCodesPerUser: 0, WindowSkew: 1, ReuseRetention: 2, CodeDigits: 6, SweepBudget: 16},
		{MaxUsers: 64, MaxCodesPerUser: 8, WindowSkew: 1, ReuseRetention: 0, CodeDigits: 6, SweepBudget: 16},
		{MaxUsers: 64, MaxCodesPerUser: 8, WindowSkew: 1, ReuseRetention: 2, CodeDigits: 0, SweepBudget: 16},
		{MaxUsers: 64, MaxCodesPerUser: 8, WindowSkew: 1, ReuseRetention: 2, CodeDigits: 6, SweepBudget: 0},
	}
	for i, cfg := range invalid {
		if err := ledger.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := ledger.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := ledger.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	if got := ledger.CurrentStep(); got != 1 {
		t.Fatalf("CurrentStep() = %d, want 1", got)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after advance = %d, want 2", got)
	}
	if err := ledger.AdvanceTo(0); !errors.Is(err, impl.ErrStepBackward) {
		t.Fatalf("AdvanceTo(0) = %v, want ErrStepBackward", err)
	}
	if got := ledger.CurrentStep(); got != 1 {
		t.Fatalf("CurrentStep() after backwards advance = %d, want 1", got)
	}
}

func TestRegisterUserValidatesIdentity(t *testing.T) {
	ledger := newTOTPLedger(t)
	if _, err := ledger.RegisterUser(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterUser(empty) = %v, want ErrInvalidArgument", err)
	}
	user := mustRegisterTOTPUser(t, ledger, "user-1")
	if user.UserID != "user-1" || user.Used != 0 {
		t.Fatalf("user = %+v, want a fresh user", user)
	}
	if _, err := ledger.RegisterUser("user-1"); !errors.Is(err, impl.ErrUserExists) {
		t.Fatalf("duplicate RegisterUser = %v, want ErrUserExists", err)
	}
	stats := ledger.Stats()
	if stats.Users != 1 || stats.Registered != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one user and two rejections", stats)
	}
}

func TestVerifyAcceptsCodeInCurrentWindow(t *testing.T) {
	ledger := newTOTPLedger(t)
	mustRegisterTOTPUser(t, ledger, "user-1")
	verification := mustVerifyCode(t, ledger, "user-1", "123456", 0)
	if verification.VerificationID != "verification-1" || verification.UserID != "user-1" || verification.Code != "123456" {
		t.Fatalf("verification = %+v, want the accepted identity", verification)
	}
	if verification.Step != 0 || verification.Sequence != 1 || verification.Generation != 1 {
		t.Fatalf("verification = %+v, want step 0 at sequence 1", verification)
	}
	used, ok := ledger.UsedCode("user-1", "123456")
	if !ok || used.Step != 0 || used.VerificationID != "verification-1" || used.Generation != 1 || used.ExpiresAt != 2 {
		t.Fatalf("UsedCode(user-1, 123456) = %+v/%v, want a retained code expiring at step 2", used, ok)
	}
	if got := ledger.UsedCount("user-1"); got != 1 {
		t.Fatalf("UsedCount(user-1) = %d, want 1", got)
	}
	if codes := ledger.UsedCodes("user-1"); len(codes) != 1 || codes[0].Code != "123456" {
		t.Fatalf("UsedCodes(user-1) = %+v, want 123456", codes)
	}
	if stored, ok := ledger.Verification("verification-1"); !ok || stored.Code != "123456" {
		t.Fatalf("Verification(verification-1) = %+v/%v, want the stored verification", stored, ok)
	}
	if verifications := ledger.Verifications("user-1"); len(verifications) != 1 || verifications[0].VerificationID != "verification-1" {
		t.Fatalf("Verifications(user-1) = %+v, want verification-1", verifications)
	}
	stats := ledger.Stats()
	if stats.Users != 1 || stats.UsedCodes != 1 || stats.Verifications != 1 {
		t.Fatalf("Stats() = %+v, want one used code and one verification", stats)
	}
	if stats.Accepted != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one accepted code", stats)
	}
}

func TestVerifyRejectsReusedCode(t *testing.T) {
	ledger := newTOTPLedger(t)
	mustRegisterTOTPUser(t, ledger, "user-1")
	mustVerifyCode(t, ledger, "user-1", "123456", 0)
	if _, err := ledger.Verify(impl.VerifyRequest{UserID: "user-1", Code: "123456", Step: 0}); !errors.Is(err, impl.ErrCodeReused) {
		t.Fatalf("repeated Verify = %v, want ErrCodeReused", err)
	}
	if err := ledger.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	if _, err := ledger.Verify(impl.VerifyRequest{UserID: "user-1", Code: "123456", Step: 1}); !errors.Is(err, impl.ErrCodeReused) {
		t.Fatalf("reused code in the retention window = %v, want ErrCodeReused", err)
	}
	if got := ledger.UsedCount("user-1"); got != 1 {
		t.Fatalf("UsedCount(user-1) = %d, want 1", got)
	}
	if got := len(ledger.Verifications("user-1")); got != 1 {
		t.Fatalf("Verifications(user-1) length = %d, want 1", got)
	}
	stats := ledger.Stats()
	if stats.Accepted != 1 || stats.Rejected != 2 || stats.UsedCodes != 1 {
		t.Fatalf("Stats() = %+v, want one accepted code and two rejections", stats)
	}
}

func TestVerifyRejectsCodeOutsideWindow(t *testing.T) {
	ledger := newTOTPLedger(t)
	mustRegisterTOTPUser(t, ledger, "user-1")
	if err := ledger.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	if _, err := ledger.Verify(impl.VerifyRequest{UserID: "user-1", Code: "123456", Step: 0}); !errors.Is(err, impl.ErrWindowOutside) {
		t.Fatalf("code behind the skew = %v, want ErrWindowOutside", err)
	}
	if _, err := ledger.Verify(impl.VerifyRequest{UserID: "user-1", Code: "123456", Step: 3}); !errors.Is(err, impl.ErrWindowOutside) {
		t.Fatalf("code ahead of the current step = %v, want ErrWindowOutside", err)
	}
	verification := mustVerifyCode(t, ledger, "user-1", "654321", 1)
	if verification.Step != 1 || verification.Sequence != 1 {
		t.Fatalf("verification inside the skew = %+v, want step 1 at sequence 1", verification)
	}
	stats := ledger.Stats()
	if stats.Accepted != 1 || stats.Rejected != 2 || stats.UsedCodes != 1 {
		t.Fatalf("Stats() = %+v, want one accepted code and two rejections", stats)
	}
}

func TestVerifyRejectsMalformedCode(t *testing.T) {
	ledger := newTOTPLedger(t)
	mustRegisterTOTPUser(t, ledger, "user-1")
	codes := []string{"", "12345", "1234567", "12345a"}
	for i, code := range codes {
		if _, err := ledger.Verify(impl.VerifyRequest{UserID: "user-1", Code: code, Step: 0}); !errors.Is(err, impl.ErrCodeFormat) {
			t.Fatalf("Verify(malformed %d) = %v, want ErrCodeFormat", i, err)
		}
	}
	if _, err := ledger.Verify(impl.VerifyRequest{UserID: "user-9", Code: "123456", Step: 0}); !errors.Is(err, impl.ErrUserMissing) {
		t.Fatalf("Verify for an unknown user = %v, want ErrUserMissing", err)
	}
	if got := ledger.UsedCount("user-1"); got != 0 {
		t.Fatalf("UsedCount(user-1) = %d, want no retained codes", got)
	}
	if stats := ledger.Stats(); stats.Accepted != 0 || stats.Rejected != 5 || stats.UsedCodes != 0 {
		t.Fatalf("Stats() = %+v, want no accepted codes and five rejections", stats)
	}
}

func TestVerifyEnforcesUserCodeBudget(t *testing.T) {
	cfg := testTOTPConfig()
	cfg.MaxCodesPerUser = 2
	ledger := impl.NewTOTPWindowLedger(cfg)
	mustRegisterTOTPUser(t, ledger, "user-1")
	mustVerifyCode(t, ledger, "user-1", "000001", 0)
	mustVerifyCode(t, ledger, "user-1", "000002", 0)
	if _, err := ledger.Verify(impl.VerifyRequest{UserID: "user-1", Code: "000003", Step: 0}); !errors.Is(err, impl.ErrCodeLimit) {
		t.Fatalf("third code for the same user = %v, want ErrCodeLimit", err)
	}
	if got := ledger.UsedCount("user-1"); got != 2 {
		t.Fatalf("UsedCount(user-1) = %d, want 2", got)
	}
	if err := ledger.SetCodeLimit("user-1", 3); err != nil {
		t.Fatalf("SetCodeLimit: %v", err)
	}
	mustVerifyCode(t, ledger, "user-1", "000003", 0)
	if got := ledger.UsedCount("user-1"); got != 3 {
		t.Fatalf("UsedCount(user-1) = %d, want 3", got)
	}
	if err := ledger.SetCodeLimit("user-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetCodeLimit(0) = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.SetCodeLimit("user-9", 1); !errors.Is(err, impl.ErrUserMissing) {
		t.Fatalf("SetCodeLimit for an unknown user = %v, want ErrUserMissing", err)
	}
	stats := ledger.Stats()
	if stats.Accepted != 3 || stats.Rejected != 2 || stats.UsedCodes != 3 {
		t.Fatalf("Stats() = %+v, want three accepted codes and two rejections", stats)
	}
}

func TestSweepReclaimsExpiredCodesWithinBudget(t *testing.T) {
	cfg := testTOTPConfig()
	cfg.MaxUsers = 100
	cfg.ReuseRetention = 2
	cfg.SweepBudget = 16
	ledger := impl.NewTOTPWindowLedger(cfg)
	for i := 0; i < 40; i++ {
		userID := fmt.Sprintf("user-%02d", i)
		mustRegisterTOTPUser(t, ledger, userID)
		mustVerifyCode(t, ledger, userID, fmt.Sprintf("%06d", i), 0)
	}
	if err := ledger.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	reclaimed := 0
	rounds := 0
	for reclaimed < 40 && rounds < 8 {
		report, err := ledger.Sweep()
		if err != nil {
			t.Fatalf("Sweep round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep round %d examined %d codes, want at most %d", rounds, report.Examined, cfg.SweepBudget)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep round %d left %d of the budget, want %d", rounds, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		if report.Remaining != 40-reclaimed-report.Reclaimed {
			t.Fatalf("Sweep round %d = %+v, want the retained remainder after the pass", rounds, report)
		}
		reclaimed += report.Reclaimed
		rounds++
	}
	if reclaimed != 40 {
		t.Fatalf("sweep reclaimed %d codes, want 40", reclaimed)
	}
	if rounds < 3 {
		t.Fatalf("40 codes were reclaimed in %d passes, want at least 3 bounded passes", rounds)
	}
	if stats := ledger.Stats(); stats.UsedCodes != 0 || stats.Swept != int64(rounds) || stats.Reclaimed != 40 {
		t.Fatalf("Stats() = %+v, want 40 reclaimed codes over %d sweeps", stats, rounds)
	}
	if got := ledger.UsedCount("user-00"); got != 0 {
		t.Fatalf("UsedCount(user-00) = %d, want 0 after the sweep", got)
	}
	if got := ledger.LastSweep().Reclaimed; got != 8 {
		t.Fatalf("LastSweep().Reclaimed = %d, want the final pass of 8 codes", got)
	}
}

func TestRetireUserReleasesRetainedCodes(t *testing.T) {
	ledger := newTOTPLedger(t)
	mustRegisterTOTPUser(t, ledger, "user-1")
	mustVerifyCode(t, ledger, "user-1", "123456", 0)
	if err := ledger.RetireUser("user-1"); err != nil {
		t.Fatalf("RetireUser: %v", err)
	}
	if _, ok := ledger.User("user-1"); ok {
		t.Fatal("User still reports a retired user")
	}
	if got := ledger.UsedCount("user-1"); got != 0 {
		t.Fatalf("UsedCount(user-1) = %d, want the retained codes released", got)
	}
	if got := ledger.UsedCodes("user-1"); len(got) != 0 {
		t.Fatalf("UsedCodes(user-1) = %+v, want no used codes", got)
	}
	if got := len(ledger.Verifications("user-1")); got != 1 {
		t.Fatalf("Verifications(user-1) length = %d, want the verification retained", got)
	}
	if err := ledger.RetireUser("user-9"); !errors.Is(err, impl.ErrUserMissing) {
		t.Fatalf("RetireUser of an unknown user = %v, want ErrUserMissing", err)
	}
	user := mustRegisterTOTPUser(t, ledger, "user-1")
	if user.UserID != "user-1" || user.Used != 0 {
		t.Fatalf("re-registered user = %+v, want a fresh user", user)
	}
	stats := ledger.Stats()
	if stats.Users != 1 || stats.Registered != 2 || stats.Retired != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one live user after one retirement", stats)
	}
}

func TestVerificationsKeepSequence(t *testing.T) {
	ledger := newTOTPLedger(t)
	mustRegisterTOTPUser(t, ledger, "user-1")
	mustRegisterTOTPUser(t, ledger, "user-2")
	first := mustVerifyCode(t, ledger, "user-1", "111111", 0)
	second := mustVerifyCode(t, ledger, "user-2", "222222", 0)
	if err := ledger.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	third := mustVerifyCode(t, ledger, "user-1", "333333", 1)
	if first.VerificationID != "verification-1" || second.VerificationID != "verification-2" || third.VerificationID != "verification-3" {
		t.Fatalf("verification identifiers = %s, %s, %s, want verification-1 through verification-3", first.VerificationID, second.VerificationID, third.VerificationID)
	}
	if second.Sequence != 2 || third.Sequence != 3 {
		t.Fatalf("verification sequences = %d and %d, want 2 and 3", second.Sequence, third.Sequence)
	}
	verifications := ledger.Verifications("user-1")
	if len(verifications) != 2 || verifications[0].VerificationID != "verification-1" || verifications[1].VerificationID != "verification-3" {
		t.Fatalf("Verifications(user-1) = %+v, want verification-1 and verification-3", verifications)
	}
	if stored, ok := ledger.Verification("verification-2"); !ok || stored.UserID != "user-2" {
		t.Fatalf("Verification(verification-2) = %+v/%v, want the second user's code", stored, ok)
	}
	if _, ok := ledger.Verification("verification-9"); ok {
		t.Fatal("Verification reported a code that was never accepted")
	}
	stats := ledger.Stats()
	if stats.Accepted != 3 || stats.Verifications != 3 || stats.UsedCodes != 3 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three accepted codes", stats)
	}
}

func TestSnapshotRestoresTOTPLedger(t *testing.T) {
	ledger := newTOTPLedger(t)
	mustRegisterTOTPUser(t, ledger, "user-1")
	mustRegisterTOTPUser(t, ledger, "user-2")
	mustVerifyCode(t, ledger, "user-1", "123456", 0)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTOTPWindowLedger(impl.TOTPLedgerConfig{
		MaxUsers:        2,
		MaxCodesPerUser: 1,
		WindowSkew:      0,
		ReuseRetention:  9,
		CodeDigits:      9,
		SweepBudget:     1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testTOTPConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.CurrentStep(); got != 0 {
		t.Fatalf("CurrentStep() after restore = %d, want 0", got)
	}
	if got := fresh.UserCount(); got != 2 {
		t.Fatalf("UserCount() after restore = %d, want 2", got)
	}
	if used, ok := fresh.UsedCode("user-1", "123456"); !ok || used.VerificationID != "verification-1" || used.ExpiresAt != 2 {
		t.Fatalf("UsedCode(user-1, 123456) after restore = %+v/%v, want the retained code", used, ok)
	}
	if got := fresh.UsedCount("user-1"); got != 1 {
		t.Fatalf("UsedCount(user-1) after restore = %d, want 1", got)
	}
	if got := len(fresh.Verifications("user-1")); got != 1 {
		t.Fatalf("Verifications(user-1) after restore = %d, want 1", got)
	}
	if err := fresh.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1) after restore: %v", err)
	}
	added := mustVerifyCode(t, fresh, "user-2", "654321", 1)
	if added.VerificationID != "verification-2" || added.Sequence != 2 {
		t.Fatalf("verification after restore = %+v, want verification-2 at sequence 2", added)
	}
	if got := fresh.UsedCount("user-2"); got != 1 {
		t.Fatalf("UsedCount(user-2) after restore = %d, want 1", got)
	}
	stats := fresh.Stats()
	if stats.Accepted != 2 || stats.Verifications != 2 || stats.UsedCodes != 2 {
		t.Fatalf("Stats() after restore = %+v, want the counters to continue", stats)
	}
}

func TestRestoreRejectsUnreadableTOTPPayload(t *testing.T) {
	ledger := newTOTPLedger(t)
	mustRegisterTOTPUser(t, ledger, "user-1")
	mustVerifyCode(t, ledger, "user-1", "123456", 0)
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if _, ok := ledger.User("user-1"); !ok {
			t.Fatalf("User(user-1) after rejected payload %d disappeared", i)
		}
		if got := ledger.UsedCount("user-1"); got != 1 {
			t.Fatalf("UsedCount(user-1) after rejected payload %d = %d, want 1", i, got)
		}
		if _, ok := ledger.Verification("verification-1"); !ok {
			t.Fatalf("Verification(verification-1) after rejected payload %d disappeared", i)
		}
	}
	second := mustVerifyCode(t, ledger, "user-1", "654321", 0)
	if second.VerificationID != "verification-2" {
		t.Fatalf("verification after rejected payloads = %+v, want verification-2", second)
	}
	if stats := ledger.Stats(); stats.Accepted != 2 || stats.UsedCodes != 2 || stats.Users != 1 {
		t.Fatalf("Stats() = %+v, want the ledger still usable", stats)
	}
}

func TestParallelVerificationsForSeparateUsers(t *testing.T) {
	ledger := newTOTPLedger(t)
	const users = 6
	for i := 0; i < users; i++ {
		mustRegisterTOTPUser(t, ledger, fmt.Sprintf("user-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, users)
	for i := 0; i < users; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			_, err := ledger.Verify(impl.VerifyRequest{
				UserID: fmt.Sprintf("user-%d", worker),
				Code:   fmt.Sprintf("%06d", 100+worker),
				Step:   0,
			})
			if err != nil {
				failures <- err
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("Verify: %v", err)
	}
	for i := 0; i < users; i++ {
		if got := ledger.UsedCount(fmt.Sprintf("user-%d", i)); got != 1 {
			t.Fatalf("UsedCount(user-%d) = %d, want 1", i, got)
		}
		if got := len(ledger.Verifications(fmt.Sprintf("user-%d", i))); got != 1 {
			t.Fatalf("Verifications(user-%d) length = %d, want 1", i, got)
		}
	}
	stats := ledger.Stats()
	if stats.Users != users || stats.UsedCodes != users || stats.Verifications != users {
		t.Fatalf("Stats() = %+v, want %d users with one code each", stats, users)
	}
	if stats.Accepted != users || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d accepted codes and no rejection", stats, users)
	}
}
