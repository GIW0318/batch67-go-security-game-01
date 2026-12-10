package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-hsm-pin-attempt"
)

func testPinConfig() impl.PinConfig {
	return impl.PinConfig{
		MaxAttempts: 3,
		PermitTTL:   2,
		SessionCap:  8,
	}
}

func newPinGate(t *testing.T, cfg impl.PinConfig) *impl.PinGate {
	t.Helper()
	return impl.NewPinGate(cfg)
}

func openSession(t *testing.T, gate *impl.PinGate, sessionID, pin string) impl.SessionInfo {
	t.Helper()
	info, err := gate.OpenSession(sessionID, pin)
	if err != nil {
		t.Fatalf("OpenSession(%s): %v", sessionID, err)
	}
	return info
}

func verifyPIN(t *testing.T, gate *impl.PinGate, sessionID, pin string) impl.PinVerifyReport {
	t.Helper()
	report, err := gate.VerifyPIN(sessionID, pin)
	if err != nil {
		t.Fatalf("VerifyPIN(%s): %v", sessionID, err)
	}
	return report
}

func signWithPermit(t *testing.T, gate *impl.PinGate, sessionID, keyID string) impl.Signature {
	t.Helper()
	signature, err := gate.Sign(sessionID, keyID)
	if err != nil {
		t.Fatalf("Sign(%s, %s): %v", sessionID, keyID, err)
	}
	return signature
}

func TestNewPinGateStartsEmpty(t *testing.T) {
	cfg := testPinConfig()
	gate := newPinGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.SessionCount(); got != 0 {
		t.Fatalf("SessionCount() = %d, want 0", got)
	}
	if got := gate.PermitCount(); got != 0 {
		t.Fatalf("PermitCount() = %d, want 0", got)
	}
	if got := gate.SignatureCount(); got != 0 {
		t.Fatalf("SignatureCount() = %d, want 0", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if _, ok := gate.Session("sess-1"); ok {
		t.Fatal("Session reported a session that was never opened")
	}
	if got := gate.Sessions(); len(got) != 0 {
		t.Fatalf("Sessions() = %+v, want none", got)
	}
	if got := gate.Attempts("sess-1"); got != 0 {
		t.Fatalf("Attempts(sess-1) = %d, want 0", got)
	}
	if got := gate.Locked("sess-1"); got {
		t.Fatal("Locked(sess-1) = true, want an unknown session to be unlocked")
	}
	if got := gate.PINGeneration("sess-1"); got != 0 {
		t.Fatalf("PINGeneration(sess-1) = %d, want 0 for an unknown session", got)
	}
	if got := gate.Permits("sess-1"); got != 0 {
		t.Fatalf("Permits(sess-1) = %d, want 0", got)
	}
	if got := gate.PermitsOf("sess-1"); len(got) != 0 {
		t.Fatalf("PermitsOf(sess-1) = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Sessions != 0 || stats.Permits != 0 || stats.Signatures != 0 || stats.Verified != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	info := openSession(t, gate, "sess-1", "4821")
	if info.SessionID != "sess-1" || info.PINGeneration != 1 || info.Attempts != 0 || info.Locked || info.Permits != 0 {
		t.Fatalf("OpenSession = %+v, want a fresh unlocked session at PIN generation 1", info)
	}
	if info.Revision != 1 || info.Generation != 2 {
		t.Fatalf("OpenSession = %+v, want revision 1 and generation 2", info)
	}
	if got := gate.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() = %d, want 1", got)
	}
}

func TestConfigureAppliesWiderBounds(t *testing.T) {
	cfg := testPinConfig()
	cfg.SessionCap = 4
	gate := newPinGate(t, cfg)
	for index := 1; index <= 4; index++ {
		openSession(t, gate, fmt.Sprintf("sess-%d", index), "4821")
	}
	wider := cfg
	wider.SessionCap = 8
	wider.PermitTTL = 3
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5 after one accepted configuration", got)
	}
	if got := gate.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6 after one accepted configuration", got)
	}
	for index := 5; index <= 8; index++ {
		openSession(t, gate, fmt.Sprintf("sess-%d", index), "4821")
	}
	if got := gate.SessionCount(); got != 8 {
		t.Fatalf("SessionCount() = %d, want the eight sessions the widened cap allows", got)
	}
	if _, err := gate.OpenSession("sess-9", "4821"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("OpenSession beyond the widened cap = %v, want ErrSessionLimit", err)
	}
	report := verifyPIN(t, gate, "sess-1", "4821")
	if report.Revision != 10 || report.Permits != 1 {
		t.Fatalf("VerifyPIN = %+v, want revision 10 with one permit", report)
	}
	permits := gate.PermitsOf("sess-1")
	if len(permits) != 1 || permits[0].ExpiresRound != 3 {
		t.Fatalf("PermitsOf(sess-1) = %+v, want a permit expiring in round 3", permits)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testPinConfig()
	cfg.SessionCap = 2
	gate := newPinGate(t, cfg)
	openSession(t, gate, "sess-1", "4821")
	openSession(t, gate, "sess-2", "4821")
	cases := []struct {
		name string
		cfg  impl.PinConfig
	}{
		{"zero attempts", impl.PinConfig{MaxAttempts: 0, PermitTTL: 2, SessionCap: 2}},
		{"negative ttl", impl.PinConfig{MaxAttempts: 2, PermitTTL: -1, SessionCap: 2}},
		{"zero session cap", impl.PinConfig{MaxAttempts: 2, PermitTTL: 2, SessionCap: 0}},
		{"cap below the open sessions", impl.PinConfig{MaxAttempts: 2, PermitTTL: 2, SessionCap: 1}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := gate.Revision(); got != 2 {
		t.Fatalf("Revision() after rejected configurations = %d, want 2", got)
	}
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() after rejected configurations = %d, want 3", got)
	}
}

func TestVerifyPINIssuesSinglePermit(t *testing.T) {
	gate := newPinGate(t, testPinConfig())
	openSession(t, gate, "sess-1", "4821")
	report := verifyPIN(t, gate, "sess-1", "4821")
	if report.SessionID != "sess-1" || report.PINGeneration != 1 || report.Permits != 1 {
		t.Fatalf("VerifyPIN = %+v, want one permit at PIN generation 1", report)
	}
	if report.Round != 0 || report.Revision != 2 || report.Generation != 2 {
		t.Fatalf("VerifyPIN = %+v, want revision 2 and generation 2", report)
	}
	if got := gate.Attempts("sess-1"); got != 0 {
		t.Fatalf("Attempts(sess-1) = %d, want 0 after a successful verification", got)
	}
	if got := gate.PermitCount(); got != 1 {
		t.Fatalf("PermitCount() = %d, want 1", got)
	}
	permits := gate.PermitsOf("sess-1")
	if len(permits) != 1 {
		t.Fatalf("PermitsOf(sess-1) = %+v, want one permit", permits)
	}
	permit := permits[0]
	if permit.PermitID != "permit-1" || permit.PINGeneration != 1 || permit.IssuedRound != 0 || permit.ExpiresRound != 2 || permit.Remaining != 1 {
		t.Fatalf("PermitsOf(sess-1) = %+v, want a single-use permit from round 0 expiring in round 2", permit)
	}
	signature := signWithPermit(t, gate, "sess-1", "key-app")
	if signature.PermitID != "permit-1" || signature.KeyID != "key-app" || signature.PINGeneration != 1 {
		t.Fatalf("Sign = %+v, want a signature from permit-1 at PIN generation 1", signature)
	}
	if signature.Round != 0 || signature.Revision != 3 {
		t.Fatalf("Sign = %+v, want round 0 and revision 3", signature)
	}
	if got := gate.SignatureCount(); got != 1 {
		t.Fatalf("SignatureCount() = %d, want 1", got)
	}
	info, ok := gate.Session("sess-1")
	if !ok || info.Signatures != 1 {
		t.Fatalf("Session(sess-1) = %+v/%v, want one signature", info, ok)
	}
	stats := gate.Stats()
	if stats.Sessions != 1 || stats.Signatures != 1 || stats.Verified != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one verification and one signature", stats)
	}
}

func TestWrongPINCountsAttemptsAndLocks(t *testing.T) {
	gate := newPinGate(t, testPinConfig())
	openSession(t, gate, "sess-1", "4821")
	for attempt := 1; attempt <= 3; attempt++ {
		if _, err := gate.VerifyPIN("sess-1", "0000"); !errors.Is(err, impl.ErrPINMismatch) {
			t.Fatalf("VerifyPIN attempt %d = %v, want ErrPINMismatch", attempt, err)
		}
		if got := gate.Attempts("sess-1"); got != attempt {
			t.Fatalf("Attempts(sess-1) = %d, want %d", got, attempt)
		}
	}
	if !gate.Locked("sess-1") {
		t.Fatal("Locked(sess-1) = false, want the session locked at the attempt limit")
	}
	if got := gate.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want rejected attempts to leave it at 1", got)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want rejected attempts to leave it at 2", got)
	}
	if _, err := gate.VerifyPIN("sess-1", "4821"); !errors.Is(err, impl.ErrSessionLocked) {
		t.Fatalf("VerifyPIN on a locked session = %v, want ErrSessionLocked", err)
	}
	stats := gate.Stats()
	if stats.Lockouts != 1 || stats.Locked != 1 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one lockout and four rejections", stats)
	}
	info, err := gate.Unlock("sess-1")
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if info.Locked || info.Attempts != 0 || info.PINGeneration != 1 {
		t.Fatalf("Unlock = %+v, want an unlocked session at PIN generation 1", info)
	}
	if info.Revision != 2 || info.Generation != 3 {
		t.Fatalf("Unlock = %+v, want revision 2 and generation 3", info)
	}
	recovered := verifyPIN(t, gate, "sess-1", "4821")
	if recovered.Revision != 3 || recovered.Permits != 1 {
		t.Fatalf("VerifyPIN after Unlock = %+v, want revision 3 with one permit", recovered)
	}
	if got := gate.PermitCount(); got != 1 {
		t.Fatalf("PermitCount() = %d, want 1", got)
	}
}

func TestChangePINAdvancesPINGeneration(t *testing.T) {
	gate := newPinGate(t, testPinConfig())
	openSession(t, gate, "sess-1", "4821")
	verifyPIN(t, gate, "sess-1", "4821")
	if got := gate.PINGeneration("sess-1"); got != 1 {
		t.Fatalf("PINGeneration(sess-1) = %d, want 1", got)
	}
	report, err := gate.ChangePIN("sess-1", "7391")
	if err != nil {
		t.Fatalf("ChangePIN: %v", err)
	}
	if report.PINGeneration != 2 || report.Revision != 3 || report.Generation != 3 {
		t.Fatalf("ChangePIN = %+v, want PIN generation 2 at revision 3 and generation 3", report)
	}
	if got := gate.PINGeneration("sess-1"); got != 2 {
		t.Fatalf("PINGeneration(sess-1) = %d, want 2", got)
	}
	if _, err := gate.VerifyPIN("sess-1", "4821"); !errors.Is(err, impl.ErrPINMismatch) {
		t.Fatalf("VerifyPIN with the old PIN = %v, want ErrPINMismatch", err)
	}
	if got := gate.Attempts("sess-1"); got != 1 {
		t.Fatalf("Attempts(sess-1) = %d, want 1", got)
	}
	fresh := verifyPIN(t, gate, "sess-1", "7391")
	if fresh.PINGeneration != 2 || fresh.Revision != 4 {
		t.Fatalf("VerifyPIN with the new PIN = %+v, want one permit at PIN generation 2", fresh)
	}
	if _, err := gate.ChangePIN("sess-1", "7391"); !errors.Is(err, impl.ErrPINReused) {
		t.Fatalf("ChangePIN to the current PIN = %v, want ErrPINReused", err)
	}
	if _, err := gate.ChangePIN("sess-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ChangePIN to an empty PIN = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.ChangePIN("sess-9", "1111"); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("ChangePIN on an unknown session = %v, want ErrSessionMissing", err)
	}
	signature := signWithPermit(t, gate, "sess-1", "key-app")
	if signature.SessionID != "sess-1" || signature.KeyID != "key-app" || signature.Revision != 5 {
		t.Fatalf("Sign after the change = %+v, want a signature at revision 5", signature)
	}
	if got := gate.PINGeneration("sess-1"); got != 2 {
		t.Fatalf("PINGeneration(sess-1) = %d, want 2 after the signature", got)
	}
	stats := gate.Stats()
	if stats.Changed != 1 || stats.Signatures != 1 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one change, one signature and four rejections", stats)
	}
}

func TestAdvanceRoundExpiresPermits(t *testing.T) {
	gate := newPinGate(t, testPinConfig())
	openSession(t, gate, "sess-1", "4821")
	verifyPIN(t, gate, "sess-1", "4821")
	first, err := gate.AdvanceRound(1)
	if err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	if first.Previous != 0 || first.Current != 1 || first.ExpiredPermits != 0 {
		t.Fatalf("AdvanceRound(1) = %+v, want a move from round 0 to 1 without expiry", first)
	}
	if first.Revision != 3 || first.Generation != 2 {
		t.Fatalf("AdvanceRound(1) = %+v, want revision 3 and an unchanged generation", first)
	}
	second, err := gate.AdvanceRound(1)
	if err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	if second.Previous != 1 || second.Current != 2 || second.ExpiredPermits != 1 {
		t.Fatalf("AdvanceRound(1) = %+v, want the permit expired at round 2", second)
	}
	if second.Revision != 4 || second.Generation != 3 {
		t.Fatalf("AdvanceRound(1) = %+v, want revision 4 and generation 3", second)
	}
	if got := gate.PermitCount(); got != 0 {
		t.Fatalf("PermitCount() = %d, want 0", got)
	}
	if got := gate.Permits("sess-1"); got != 0 {
		t.Fatalf("Permits(sess-1) = %d, want 0", got)
	}
	if _, err := gate.Sign("sess-1", "key-app"); !errors.Is(err, impl.ErrPermitMissing) {
		t.Fatalf("Sign after the expiry = %v, want ErrPermitMissing", err)
	}
	if _, err := gate.AdvanceRound(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.AdvanceRound(-2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound(-2) = %v, want ErrInvalidArgument", err)
	}
	stats := gate.Stats()
	if stats.Expired != 1 || stats.Permits != 0 || stats.Round != 2 {
		t.Fatalf("Stats() = %+v, want one expiry at round 2", stats)
	}
}

func TestOpenSessionRejectsInvalidInput(t *testing.T) {
	gate := newPinGate(t, testPinConfig())
	if _, err := gate.OpenSession("", "4821"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenSession with an empty session = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.OpenSession("sess-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenSession with an empty PIN = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.OpenSession("", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenSession with two empty values = %v, want ErrInvalidArgument", err)
	}
	openSession(t, gate, "sess-1", "4821")
	if _, err := gate.OpenSession("sess-1", "7391"); !errors.Is(err, impl.ErrSessionExists) {
		t.Fatalf("duplicate OpenSession = %v, want ErrSessionExists", err)
	}
	if got := gate.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
	small := testPinConfig()
	small.SessionCap = 2
	capped := newPinGate(t, small)
	openSession(t, capped, "sess-1", "4821")
	openSession(t, capped, "sess-2", "4821")
	if _, err := capped.OpenSession("sess-3", "4821"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("OpenSession beyond the cap = %v, want ErrSessionLimit", err)
	}
	if got := capped.SessionCount(); got != 2 {
		t.Fatalf("SessionCount() = %d, want 2", got)
	}
	if got := capped.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestVerifyRejectsEmptyLockedAndPermitLimit(t *testing.T) {
	cfg := testPinConfig()
	cfg.MaxAttempts = 2
	gate := newPinGate(t, cfg)
	if _, err := gate.VerifyPIN("", "4821"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("VerifyPIN with an empty session = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.VerifyPIN("sess-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("VerifyPIN with an empty PIN = %v, want ErrInvalidArgument", err)
	}
	enrolled := verifyPIN(t, gate, "sess-9", "4242")
	if enrolled.PINGeneration != 1 || enrolled.Permits != 1 || enrolled.Revision != 2 || enrolled.Generation != 2 {
		t.Fatalf("first VerifyPIN on an unknown session = %+v, want a provisioned session at revision 2", enrolled)
	}
	if got := gate.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() = %d, want the session provisioned by the verification", got)
	}
	verifyPIN(t, gate, "sess-9", "4242")
	if _, err := gate.VerifyPIN("sess-9", "4242"); !errors.Is(err, impl.ErrPermitLimit) {
		t.Fatalf("third VerifyPIN without signing = %v, want ErrPermitLimit", err)
	}
	if got := gate.PermitCount(); got != 2 {
		t.Fatalf("PermitCount() = %d, want the two outstanding permits", got)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := gate.VerifyPIN("sess-9", "0000"); !errors.Is(err, impl.ErrPINMismatch) {
			t.Fatalf("VerifyPIN with a wrong PIN = %v, want ErrPINMismatch", err)
		}
	}
	if !gate.Locked("sess-9") {
		t.Fatal("Locked(sess-9) = false, want the session locked")
	}
	if _, err := gate.VerifyPIN("sess-9", "4242"); !errors.Is(err, impl.ErrSessionLocked) {
		t.Fatalf("VerifyPIN on the locked session = %v, want ErrSessionLocked", err)
	}
	if got := gate.Stats().Rejected; got != 6 {
		t.Fatalf("Stats().Rejected = %d, want 6", got)
	}
}

func TestSignRejectsMissingAndLocked(t *testing.T) {
	gate := newPinGate(t, testPinConfig())
	if _, err := gate.Sign("", "key-app"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Sign with an empty session = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Sign("sess-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Sign with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Sign("sess-1", "key-app"); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("Sign on an unknown session = %v, want ErrSessionMissing", err)
	}
	openSession(t, gate, "sess-1", "4821")
	if _, err := gate.Sign("sess-1", "key-app"); !errors.Is(err, impl.ErrPermitMissing) {
		t.Fatalf("Sign without a verification = %v, want ErrPermitMissing", err)
	}
	verifyPIN(t, gate, "sess-1", "4821")
	for attempt := 1; attempt <= 3; attempt++ {
		if _, err := gate.VerifyPIN("sess-1", "0000"); !errors.Is(err, impl.ErrPINMismatch) {
			t.Fatalf("VerifyPIN with a wrong PIN = %v, want ErrPINMismatch", err)
		}
	}
	if _, err := gate.Sign("sess-1", "key-app"); !errors.Is(err, impl.ErrSessionLocked) {
		t.Fatalf("Sign on a locked session = %v, want ErrSessionLocked", err)
	}
	if got := gate.PermitCount(); got != 1 {
		t.Fatalf("PermitCount() = %d, want the permit kept while the session is locked", got)
	}
	if got := gate.SignatureCount(); got != 0 {
		t.Fatalf("SignatureCount() = %d, want no signature from a locked session", got)
	}
	if got := gate.Stats().Rejected; got != 8 {
		t.Fatalf("Stats().Rejected = %d, want 8", got)
	}
}

func TestPermitQuotaPerSession(t *testing.T) {
	cfg := testPinConfig()
	cfg.MaxAttempts = 2
	cfg.PermitTTL = 4
	gate := newPinGate(t, cfg)
	openSession(t, gate, "sess-1", "4821")
	verifyPIN(t, gate, "sess-1", "4821")
	verifyPIN(t, gate, "sess-1", "4821")
	if _, err := gate.VerifyPIN("sess-1", "4821"); !errors.Is(err, impl.ErrPermitLimit) {
		t.Fatalf("VerifyPIN beyond the permit quota = %v, want ErrPermitLimit", err)
	}
	if got := gate.Permits("sess-1"); got != 2 {
		t.Fatalf("Permits(sess-1) = %d, want the two outstanding permits", got)
	}
	openSession(t, gate, "sess-2", "5150")
	second := verifyPIN(t, gate, "sess-2", "5150")
	if second.Permits != 1 {
		t.Fatalf("VerifyPIN on a second session = %+v, want one permit", second)
	}
	if got := gate.Permits("sess-1"); got != 2 {
		t.Fatalf("Permits(sess-1) = %d, want the quorum of the first session untouched", got)
	}
	if got := gate.PermitCount(); got != 3 {
		t.Fatalf("PermitCount() = %d, want three permits across two sessions", got)
	}
	if got := gate.SessionCount(); got != 2 {
		t.Fatalf("SessionCount() = %d, want 2", got)
	}
	stats := gate.Stats()
	if stats.Permits != 3 || stats.Rejected != 1 || stats.Verified != 3 {
		t.Fatalf("Stats() = %+v, want three permits across two sessions and one rejection", stats)
	}
}

func TestRoundSweepCountsExpiredPermits(t *testing.T) {
	cfg := testPinConfig()
	cfg.SessionCap = 12
	gate := newPinGate(t, cfg)
	for index := 0; index < 10; index++ {
		sessionID := fmt.Sprintf("sess-%02d", index)
		openSession(t, gate, sessionID, "4821")
		verifyPIN(t, gate, sessionID, "4821")
		verifyPIN(t, gate, sessionID, "4821")
	}
	if got := gate.Revision(); got != 30 {
		t.Fatalf("Revision() = %d, want 30 after ten sessions and twenty verifications", got)
	}
	if got := gate.Generation(); got != 11 {
		t.Fatalf("Generation() = %d, want 11 after ten sessions", got)
	}
	report, err := gate.AdvanceRound(2)
	if err != nil {
		t.Fatalf("AdvanceRound(2): %v", err)
	}
	if report.Current != 2 || report.ExpiredPermits != 20 {
		t.Fatalf("AdvanceRound(2) = %+v, want twenty expired permits at round 2", report)
	}
	if report.Revision != 31 || report.Generation != 12 {
		t.Fatalf("AdvanceRound(2) = %+v, want revision 31 and generation 12", report)
	}
	if got := gate.PermitCount(); got != 0 {
		t.Fatalf("PermitCount() = %d, want 0", got)
	}
	stats := gate.Stats()
	if stats.Expired != 20 || stats.Permits != 0 || stats.Sessions != 10 {
		t.Fatalf("Stats() = %+v, want twenty expiries and ten sessions", stats)
	}
}

func TestSnapshotRoundTripKeepsLedger(t *testing.T) {
	cfg := testPinConfig()
	gate := newPinGate(t, cfg)
	openSession(t, gate, "sess-1", "4821")
	verifyPIN(t, gate, "sess-1", "4821")
	if _, err := gate.VerifyPIN("sess-1", "0000"); !errors.Is(err, impl.ErrPINMismatch) {
		t.Fatalf("VerifyPIN with a wrong PIN = %v, want ErrPINMismatch", err)
	}
	openSession(t, gate, "sess-2", "5150")
	verifyPIN(t, gate, "sess-2", "5150")
	if _, err := gate.AdvanceRound(1); err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPinGate(impl.PinConfig{MaxAttempts: 1, PermitTTL: 1, SessionCap: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.SessionCount(); got != 2 {
		t.Fatalf("SessionCount() after restore = %d, want 2", got)
	}
	if got := fresh.Round(); got != 1 {
		t.Fatalf("Round() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after restore = %d, want 5", got)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	info, ok := fresh.Session("sess-1")
	if !ok || info.PINGeneration != 1 || info.Attempts != 1 || info.Locked || info.Permits != 1 || info.Signatures != 0 {
		t.Fatalf("Session(sess-1) after restore = %+v/%v, want the saved attempt and permit", info, ok)
	}
	if got := fresh.PINGeneration("sess-2"); got != 1 {
		t.Fatalf("PINGeneration(sess-2) after restore = %d, want 1", got)
	}
	if got := fresh.PermitCount(); got != 2 {
		t.Fatalf("PermitCount() after restore = %d, want 2", got)
	}
	stats := fresh.Stats()
	if stats.Sessions != 2 || stats.Permits != 2 || stats.Verified != 2 || stats.Rejected != 1 || stats.Signatures != 0 {
		t.Fatalf("Stats() after restore = %+v, want the saved counters", stats)
	}
	first := signWithPermit(t, fresh, "sess-1", "key-app")
	if first.PermitID != "permit-1" || first.PINGeneration != 1 || first.Revision != 6 {
		t.Fatalf("Sign after restore = %+v, want permit-1 at revision 6", first)
	}
	changed, err := fresh.ChangePIN("sess-2", "6262")
	if err != nil {
		t.Fatalf("ChangePIN after restore: %v", err)
	}
	if changed.PINGeneration != 2 || changed.Revision != 7 || changed.Generation != 4 {
		t.Fatalf("ChangePIN after restore = %+v, want PIN generation 2 at revision 7", changed)
	}
	renewed := verifyPIN(t, fresh, "sess-2", "6262")
	if renewed.PINGeneration != 2 || renewed.Revision != 8 {
		t.Fatalf("VerifyPIN after restore = %+v, want one permit at revision 8", renewed)
	}
	second := signWithPermit(t, fresh, "sess-2", "key-app")
	if second.SessionID != "sess-2" || second.Revision != 9 {
		t.Fatalf("Sign after restore = %+v, want a signature at revision 9", second)
	}
	if got := fresh.SignatureCount(); got != 2 {
		t.Fatalf("SignatureCount() after restore = %d, want 2", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newPinGate(t, testPinConfig())
	openSession(t, gate, "sess-1", "4821")
	verifyPIN(t, gate, "sess-1", "4821")
	if _, err := gate.VerifyPIN("sess-1", "0000"); !errors.Is(err, impl.ErrPINMismatch) {
		t.Fatalf("VerifyPIN with a wrong PIN = %v, want ErrPINMismatch", err)
	}
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-hsm-pin-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if got := gate.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", index, got)
		}
		if got := gate.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", index, got)
		}
		if got := gate.SessionCount(); got != 1 {
			t.Fatalf("SessionCount() after rejected payload %d = %d, want 1", index, got)
		}
		if got := gate.Permits("sess-1"); got != 1 {
			t.Fatalf("Permits(sess-1) after rejected payload %d = %d, want 1", index, got)
		}
		if got := gate.Attempts("sess-1"); got != 1 {
			t.Fatalf("Attempts(sess-1) after rejected payload %d = %d, want 1", index, got)
		}
	}
	if got := gate.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want unreadable payloads to stay out of the business counters", got)
	}
	renewed := verifyPIN(t, gate, "sess-1", "4821")
	if renewed.Permits != 2 || renewed.Revision != 3 || renewed.Generation != 2 {
		t.Fatalf("VerifyPIN after rejected payloads = %+v, want two permits at revision 3", renewed)
	}
}

func TestParallelSessionsVerifyAndSign(t *testing.T) {
	cfg := testPinConfig()
	cfg.SessionCap = 16
	gate := newPinGate(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(sessionIndex int) {
			defer wg.Done()
			sessionID := fmt.Sprintf("sess-%d", sessionIndex)
			if _, err := gate.OpenSession(sessionID, "4821"); err != nil {
				failures <- fmt.Errorf("OpenSession(%s): %w", sessionID, err)
				return
			}
			if _, err := gate.VerifyPIN(sessionID, "4821"); err != nil {
				failures <- fmt.Errorf("VerifyPIN(%s): %w", sessionID, err)
				return
			}
			if _, err := gate.Sign(sessionID, "key-app"); err != nil {
				failures <- fmt.Errorf("Sign(%s): %w", sessionID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel session: %v", err)
	}
	if got := gate.SessionCount(); got != 6 {
		t.Fatalf("SessionCount() = %d, want 6", got)
	}
	if got := gate.SignatureCount(); got != 6 {
		t.Fatalf("SignatureCount() = %d, want 6", got)
	}
	if got := gate.Revision(); got != 18 {
		t.Fatalf("Revision() = %d, want 18", got)
	}
	if got := gate.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7", got)
	}
	audit, err := gate.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if audit.Sessions != 6 || audit.Signatures != 6 || audit.Locked != 0 || audit.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want six sessions and no mismatch", audit)
	}
	if audit.Bytes <= 0 || audit.Bytes != gate.ResidentBytes() {
		t.Fatalf("Reconcile bytes = %d, want a positive size equal to ResidentBytes() %d", audit.Bytes, gate.ResidentBytes())
	}
	for index := 0; index < 6; index++ {
		sessionID := fmt.Sprintf("sess-%d", index)
		if got := gate.PINGeneration(sessionID); got != 1 {
			t.Fatalf("PINGeneration(%s) = %d, want 1", sessionID, got)
		}
	}
}
