package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-honeypot-session-ledger"
)

func testLedgerConfig() impl.Config {
	return impl.Config{
		MaxSessions:         16,
		MaxTokens:           8,
		MaxTokensPerSession: 3,
		MaxCaptureBytes:     64,
		ByteBudget:          4096,
		BatchLimit:          8,
	}
}

func openSession(t *testing.T, l *impl.HoneypotSessionLedger, sensor, service, peer, label string) impl.OpenReceipt {
	t.Helper()
	receipt, err := l.OpenSession(impl.SessionInput{
		Sensor:  sensor,
		Service: service,
		Peer:    peer,
		Label:   label,
	})
	if err != nil {
		t.Fatalf("OpenSession(%s/%s) failed: %v", sensor, peer, err)
	}
	return receipt
}

func TestNewLedgerStartsEmptyAndRejectsUnknownSeal(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	cfg := l.Config()
	if cfg.MaxSessions != 16 || cfg.MaxTokens != 8 || cfg.MaxTokensPerSession != 3 || cfg.MaxCaptureBytes != 64 || cfg.BatchLimit != 8 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget, limit := l.Budget(), l.TokenLimit(); budget != 4096 || limit != 8 {
		t.Fatalf("budget/token limit = %d/%d, want 4096/8", budget, limit)
	}
	if generation := l.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := l.SessionIDs(); len(ids) != 0 {
		t.Fatalf("sessions = %v, want none", ids)
	}
	if values := l.Tokens(); len(values) != 0 {
		t.Fatalf("tokens = %v, want none", values)
	}
	if active, sealed, terminated := l.ActiveCount(), l.SealedCount(), l.TerminatedCount(); active != 0 || sealed != 0 || terminated != 0 {
		t.Fatalf("active/sealed/terminated = %d/%d/%d, want 0/0/0", active, sealed, terminated)
	}
	if count := l.TokenCount(); count != 0 {
		t.Fatalf("token count = %d, want 0", count)
	}
	if stats := l.Stats(); stats.Sessions != 0 || stats.TokensIssued != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	if _, ok := l.Session("sess-absent"); ok {
		t.Fatal("absent session is tracked")
	}
	if _, err := l.SealSession("sess-absent"); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("seal of an absent session error = %v, want ErrSessionMissing", err)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	zeroSessions := testLedgerConfig()
	zeroSessions.MaxSessions = 0
	if err := l.Configure(zeroSessions); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero sessions error = %v, want ErrInvalidInput", err)
	}
	zeroTokens := testLedgerConfig()
	zeroTokens.MaxTokens = 0
	if err := l.Configure(zeroTokens); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero tokens error = %v, want ErrInvalidInput", err)
	}
	zeroPerSession := testLedgerConfig()
	zeroPerSession.MaxTokensPerSession = 0
	if err := l.Configure(zeroPerSession); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero per-session tokens error = %v, want ErrInvalidInput", err)
	}
	zeroCapture := testLedgerConfig()
	zeroCapture.MaxCaptureBytes = 0
	if err := l.Configure(zeroCapture); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero capture limit error = %v, want ErrInvalidInput", err)
	}
	zeroBudget := testLedgerConfig()
	zeroBudget.ByteBudget = 0
	if err := l.Configure(zeroBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := l.Config(); cfg.MaxSessions != 16 || cfg.MaxTokens != 8 || cfg.MaxTokensPerSession != 3 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testLedgerConfig()
	good.MaxSessions = 32
	good.MaxTokens = 16
	good.ByteBudget = 8192
	if err := l.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := l.Config(); cfg.MaxSessions != 32 || cfg.MaxTokens != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 sessions and 16 tokens", cfg)
	}
	if budget, limit := l.Budget(), l.TokenLimit(); budget != 8192 || limit != 16 {
		t.Fatalf("budget/token limit after accepted update = %d/%d, want 8192/16", budget, limit)
	}
}

func TestSetBudgetAndTokenLimitValidateBounds(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	if err := l.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := l.SetBudget(-4); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := l.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := l.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := l.SetTokenLimit(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero token limit error = %v, want ErrInvalidInput", err)
	}
	if err := l.SetTokenLimit(-3); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative token limit error = %v, want ErrInvalidInput", err)
	}
	if err := l.SetTokenLimit(12); err != nil {
		t.Fatalf("SetTokenLimit(12) failed: %v", err)
	}
	if limit := l.TokenLimit(); limit != 12 {
		t.Fatalf("token limit = %d, want 12", limit)
	}
	if stats := l.Stats(); stats.Bytes != 0 || stats.Sessions != 0 {
		t.Fatalf("stats = %+v, want no session activity", stats)
	}
}

func TestOpenSessionActivatesSession(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	receipt := openSession(t, l, "hp-sensor", "ssh", "10.0.0.7", "web")
	if receipt.SessionID == "" {
		t.Fatal("receipt carried no session identifier")
	}
	if receipt.Status != impl.StatusOpen || receipt.Active != 1 || receipt.Sessions != 1 {
		t.Fatalf("receipt = %+v, want one active open session", receipt)
	}
	session, ok := l.Session(receipt.SessionID)
	if !ok {
		t.Fatal("opened session is not retrievable")
	}
	if session.Sensor != "hp-sensor" || session.Service != "ssh" || session.Peer != "10.0.0.7" || session.Label != "web" {
		t.Fatalf("session identity = %+v, want hp-sensor/ssh/10.0.0.7/web", session)
	}
	if session.Status != impl.StatusOpen || session.Captures != 0 || session.Bytes != 0 || session.Tokens != 0 {
		t.Fatalf("session = %+v, want an open session with no captures or tokens", session)
	}
	if ids := l.SessionIDs(); len(ids) != 1 || ids[0] != receipt.SessionID {
		t.Fatalf("session ids = %v, want exactly %q", ids, receipt.SessionID)
	}
	if active := l.ActiveCount(); active != 1 {
		t.Fatalf("active count = %d, want 1", active)
	}
	stats := l.Stats()
	if stats.Sessions != 1 || stats.Active != 1 || stats.Sealed != 0 || stats.Terminated != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want one active session", stats)
	}
}

func TestAppendCaptureChargesBudget(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	receipt := openSession(t, l, "hp-sensor", "ssh", "10.0.0.8", "shell")
	first, err := l.AppendCapture(receipt.SessionID, []byte("abcdef"))
	if err != nil {
		t.Fatalf("AppendCapture(first) failed: %v", err)
	}
	if first.SessionID != receipt.SessionID || first.Captures != 1 || first.Bytes != 6 || first.Budget != 4090 {
		t.Fatalf("first capture = %+v, want one capture with six bytes and 4090 remaining", first)
	}
	second, err := l.AppendCapture(receipt.SessionID, []byte("ghij"))
	if err != nil {
		t.Fatalf("AppendCapture(second) failed: %v", err)
	}
	if second.Captures != 2 || second.Bytes != 10 || second.Budget != 4086 {
		t.Fatalf("second capture = %+v, want two captures with ten bytes and 4086 remaining", second)
	}
	session, ok := l.Session(receipt.SessionID)
	if !ok || session.Captures != 2 || session.Bytes != 10 {
		t.Fatalf("session = %+v/%v, want two captures with ten bytes", session, ok)
	}
	if bytes := l.Bytes(); bytes != 10 {
		t.Fatalf("retained bytes = %d, want 10", bytes)
	}
	stats := l.Stats()
	if stats.Captures != 2 || stats.Bytes != 10 {
		t.Fatalf("stats = %+v, want two captures with ten bytes", stats)
	}
}

func TestIssueAndRevokeTokenIndexesSession(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	receipt := openSession(t, l, "hp-sensor", "ssh", "10.0.0.9", "shell")
	first, err := l.IssueToken(receipt.SessionID, "tok-1")
	if err != nil {
		t.Fatalf("IssueToken(tok-1) failed: %v", err)
	}
	if first.Value != "tok-1" || first.SessionID != receipt.SessionID || !first.Active || first.Tokens != 1 || first.SessionTokens != 1 {
		t.Fatalf("first token receipt = %+v, want one active session token", first)
	}
	second, err := l.IssueToken(receipt.SessionID, "tok-2")
	if err != nil {
		t.Fatalf("IssueToken(tok-2) failed: %v", err)
	}
	if second.Tokens != 2 || second.SessionTokens != 2 {
		t.Fatalf("second token receipt = %+v, want two issued tokens", second)
	}
	token, ok := l.Token("tok-1")
	if !ok || token.Value != "tok-1" || token.SessionID != receipt.SessionID || !token.Active {
		t.Fatalf("token = %+v/%v, want an active token of the session", token, ok)
	}
	if values := l.Tokens(); len(values) != 2 || values[0] != "tok-1" || values[1] != "tok-2" {
		t.Fatalf("tokens = %v, want [tok-1 tok-2]", values)
	}
	if values := l.SessionTokens(receipt.SessionID); len(values) != 2 || values[0] != "tok-1" || values[1] != "tok-2" {
		t.Fatalf("session tokens = %v, want [tok-1 tok-2]", values)
	}
	revoked, err := l.RevokeToken("tok-1")
	if err != nil {
		t.Fatalf("RevokeToken(tok-1) failed: %v", err)
	}
	if revoked.Active || revoked.Value != "tok-1" || revoked.Tokens != 2 || revoked.SessionTokens != 2 {
		t.Fatalf("revocation = %+v, want an inactive token with two indexed values", revoked)
	}
	if token, ok := l.Token("tok-1"); !ok || token.Active {
		t.Fatalf("revoked token = %+v/%v, want it indexed and inactive", token, ok)
	}
	if _, err := l.RevokeToken("tok-1"); !errors.Is(err, impl.ErrTokenRevoked) {
		t.Fatalf("second revocation error = %v, want ErrTokenRevoked", err)
	}
	if count := l.TokenCount(); count != 2 {
		t.Fatalf("token count = %d, want 2", count)
	}
	stats := l.Stats()
	if stats.TokensIssued != 2 || stats.TokensRevoked != 1 {
		t.Fatalf("stats = %+v, want two issued tokens and one revocation", stats)
	}
}

func TestSealSessionFinalizesLedgerEntry(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	receipt := openSession(t, l, "hp-sensor", "ssh", "10.0.0.10", "shell")
	if _, err := l.AppendCapture(receipt.SessionID, []byte("abcde")); err != nil {
		t.Fatalf("AppendCapture failed: %v", err)
	}
	seal, err := l.SealSession(receipt.SessionID)
	if err != nil {
		t.Fatalf("SealSession failed: %v", err)
	}
	if !seal.Sealed || seal.Status != impl.StatusSealed || seal.Captures != 1 || seal.Bytes != 5 {
		t.Fatalf("seal = %+v, want a sealed session with one capture and five bytes", seal)
	}
	if active, sealed := l.ActiveCount(), l.SealedCount(); active != 0 || sealed != 1 {
		t.Fatalf("active/sealed = %d/%d, want 0/1", active, sealed)
	}
	if _, err := l.SealSession(receipt.SessionID); !errors.Is(err, impl.ErrSessionSealed) {
		t.Fatalf("second seal error = %v, want ErrSessionSealed", err)
	}
	if _, err := l.AppendCapture(receipt.SessionID, []byte("x")); !errors.Is(err, impl.ErrSessionSealed) {
		t.Fatalf("capture after seal error = %v, want ErrSessionSealed", err)
	}
	if _, err := l.IssueToken(receipt.SessionID, "tok-late"); !errors.Is(err, impl.ErrSessionSealed) {
		t.Fatalf("token after seal error = %v, want ErrSessionSealed", err)
	}
	if bytes := l.Bytes(); bytes != 5 {
		t.Fatalf("retained bytes = %d, want 5", bytes)
	}
	if stats := l.Stats(); stats.Sealed != 1 || stats.Active != 0 || stats.Captures != 1 {
		t.Fatalf("stats = %+v, want one sealed session with one capture", stats)
	}
}

func TestOpenSessionRejectsIncompleteIdentity(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	inputs := []impl.SessionInput{
		{Sensor: "", Service: "ssh", Peer: "10.0.0.1", Label: "shell"},
		{Sensor: "hp-sensor", Service: "", Peer: "10.0.0.1", Label: "shell"},
		{Sensor: "hp-sensor", Service: "ssh", Peer: "", Label: "shell"},
	}
	for _, input := range inputs {
		if _, err := l.OpenSession(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete session %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := l.SessionIDs(); len(ids) != 0 {
		t.Fatalf("session ids = %v, want none after rejected sessions", ids)
	}
	if stats := l.Stats(); stats.Sessions != 0 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want no session activity after rejections", stats)
	}
}

func TestAppendCaptureRejectsUnknownOrSealed(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	if _, err := l.AppendCapture("", []byte("x")); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty session capture error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.AppendCapture("sess-absent", []byte("x")); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("unknown session capture error = %v, want ErrSessionMissing", err)
	}
	receipt := openSession(t, l, "hp-sensor", "ssh", "10.0.0.11", "shell")
	if _, err := l.AppendCapture(receipt.SessionID, nil); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty capture error = %v, want ErrInvalidInput", err)
	}
	oversized := make([]byte, 65)
	if _, err := l.AppendCapture(receipt.SessionID, oversized); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized capture error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.AppendCapture(receipt.SessionID, []byte("abc")); err != nil {
		t.Fatalf("valid capture failed: %v", err)
	}
	if _, err := l.SealSession(receipt.SessionID); err != nil {
		t.Fatalf("SealSession failed: %v", err)
	}
	if _, err := l.AppendCapture(receipt.SessionID, []byte("x")); !errors.Is(err, impl.ErrSessionSealed) {
		t.Fatalf("capture after seal error = %v, want ErrSessionSealed", err)
	}
	if bytes := l.Bytes(); bytes != 3 {
		t.Fatalf("retained bytes = %d, want 3", bytes)
	}
}

func TestTokenOperationsRejectInvalidInputs(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	if _, err := l.IssueToken("", "tok"); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty session token error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.IssueToken("sess-absent", "tok"); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("unknown session token error = %v, want ErrSessionMissing", err)
	}
	first := openSession(t, l, "hp-sensor", "ssh", "10.0.0.12", "shell")
	if _, err := l.IssueToken(first.SessionID, ""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty token value error = %v, want ErrInvalidInput", err)
	}
	second := openSession(t, l, "hp-sensor", "http", "10.0.0.13", "api")
	if _, err := l.IssueToken(first.SessionID, "tok-1"); err != nil {
		t.Fatalf("IssueToken(tok-1) failed: %v", err)
	}
	if _, err := l.IssueToken(second.SessionID, "tok-1"); !errors.Is(err, impl.ErrTokenExists) {
		t.Fatalf("duplicate token error = %v, want ErrTokenExists", err)
	}
	if _, err := l.IssueToken(first.SessionID, "tok-2"); err != nil {
		t.Fatalf("IssueToken(tok-2) failed: %v", err)
	}
	if _, err := l.IssueToken(first.SessionID, "tok-3"); err != nil {
		t.Fatalf("IssueToken(tok-3) failed: %v", err)
	}
	if _, err := l.IssueToken(first.SessionID, "tok-4"); !errors.Is(err, impl.ErrTokenLimit) {
		t.Fatalf("per-session token limit error = %v, want ErrTokenLimit", err)
	}
	if _, err := l.RevokeToken("tok-absent"); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("unknown token revocation error = %v, want ErrTokenMissing", err)
	}
	if _, err := l.RevokeToken("tok-2"); err != nil {
		t.Fatalf("RevokeToken(tok-2) failed: %v", err)
	}
	if _, err := l.RevokeToken("tok-2"); !errors.Is(err, impl.ErrTokenRevoked) {
		t.Fatalf("second revocation error = %v, want ErrTokenRevoked", err)
	}
	if count := l.TokenCount(); count != 3 {
		t.Fatalf("token count = %d, want 3", count)
	}
	stats := l.Stats()
	if stats.TokensIssued != 3 || stats.TokensRevoked != 1 {
		t.Fatalf("stats = %+v, want three issued tokens and one revocation", stats)
	}
}

func TestSessionQuotaStopsExtraSessions(t *testing.T) {
	cfg := testLedgerConfig()
	cfg.MaxSessions = 3
	l := impl.NewHoneypotSessionLedger(cfg)
	for i := 0; i < 3; i++ {
		openSession(t, l, "hp-sensor", "ssh", fmt.Sprintf("10.0.1.%d", i), "shell")
	}
	if active := l.ActiveCount(); active != 3 {
		t.Fatalf("active count = %d, want 3", active)
	}
	if _, err := l.OpenSession(impl.SessionInput{
		Sensor: "hp-sensor", Service: "ssh", Peer: "10.0.1.9", Label: "shell",
	}); !errors.Is(err, impl.ErrSessionQuota) {
		t.Fatalf("over-quota session error = %v, want ErrSessionQuota", err)
	}
	if ids := l.SessionIDs(); len(ids) != 3 {
		t.Fatalf("session ids = %v, want three entries", ids)
	}
	if stats := l.Stats(); stats.Sessions != 3 || stats.Active != 3 {
		t.Fatalf("stats = %+v, want three active sessions", stats)
	}
}

func TestTokenQuotaStopsExtraTokens(t *testing.T) {
	cfg := testLedgerConfig()
	cfg.MaxTokens = 3
	l := impl.NewHoneypotSessionLedger(cfg)
	first := openSession(t, l, "hp-sensor", "ssh", "10.0.2.1", "shell")
	second := openSession(t, l, "hp-sensor", "http", "10.0.2.2", "api")
	if _, err := l.IssueToken(first.SessionID, "tok-a"); err != nil {
		t.Fatalf("IssueToken(tok-a) failed: %v", err)
	}
	if _, err := l.IssueToken(first.SessionID, "tok-b"); err != nil {
		t.Fatalf("IssueToken(tok-b) failed: %v", err)
	}
	if _, err := l.IssueToken(second.SessionID, "tok-c"); err != nil {
		t.Fatalf("IssueToken(tok-c) failed: %v", err)
	}
	if _, err := l.IssueToken(second.SessionID, "tok-d"); !errors.Is(err, impl.ErrTokenQuota) {
		t.Fatalf("over-quota token error = %v, want ErrTokenQuota", err)
	}
	if count := l.TokenCount(); count != 3 {
		t.Fatalf("token count = %d, want 3", count)
	}
	if values := l.Tokens(); len(values) != 3 {
		t.Fatalf("tokens = %v, want three entries", values)
	}
	stats := l.Stats()
	if stats.TokensIssued != 3 {
		t.Fatalf("stats = %+v, want three issued tokens", stats)
	}
}

func TestTerminateClosesSessionWithoutSealing(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	receipt := openSession(t, l, "hp-sensor", "ssh", "10.0.3.1", "shell")
	if _, err := l.IssueToken(receipt.SessionID, "tok-live"); err != nil {
		t.Fatalf("IssueToken failed: %v", err)
	}
	terminated, err := l.TerminateSession(receipt.SessionID)
	if err != nil {
		t.Fatalf("TerminateSession failed: %v", err)
	}
	if terminated.Status != impl.StatusTerminated || terminated.Sealed || terminated.Captures != 0 {
		t.Fatalf("termination = %+v, want a terminated unsealed session", terminated)
	}
	if active, sealed, count := l.ActiveCount(), l.SealedCount(), l.TerminatedCount(); active != 0 || sealed != 0 || count != 1 {
		t.Fatalf("active/sealed/terminated = %d/%d/%d, want 0/0/1", active, sealed, count)
	}
	if _, err := l.TerminateSession(receipt.SessionID); !errors.Is(err, impl.ErrSessionTerminated) {
		t.Fatalf("second termination error = %v, want ErrSessionTerminated", err)
	}
	if _, err := l.SealSession(receipt.SessionID); !errors.Is(err, impl.ErrSessionTerminated) {
		t.Fatalf("seal after termination error = %v, want ErrSessionTerminated", err)
	}
	if _, err := l.IssueToken(receipt.SessionID, "tok-after"); !errors.Is(err, impl.ErrSessionTerminated) {
		t.Fatalf("token after termination error = %v, want ErrSessionTerminated", err)
	}
	if _, err := l.AppendCapture(receipt.SessionID, []byte("x")); !errors.Is(err, impl.ErrSessionTerminated) {
		t.Fatalf("capture after termination error = %v, want ErrSessionTerminated", err)
	}
	if token, ok := l.Token("tok-live"); !ok || !token.Active {
		t.Fatalf("token of a terminated session = %+v/%v, want it still indexed", token, ok)
	}
	stats := l.Stats()
	if stats.Terminated != 1 || stats.Active != 0 || stats.Sealed != 0 {
		t.Fatalf("stats = %+v, want one terminated session", stats)
	}
}

func TestSnapshotRoundTripKeepsSessions(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	first := openSession(t, l, "hp-sensor", "ssh", "10.0.4.1", "shell")
	if _, err := l.AppendCapture(first.SessionID, []byte("abcdef")); err != nil {
		t.Fatalf("AppendCapture(first) failed: %v", err)
	}
	if _, err := l.IssueToken(first.SessionID, "tok-1"); err != nil {
		t.Fatalf("IssueToken failed: %v", err)
	}
	second := openSession(t, l, "hp-sensor", "http", "10.0.4.2", "api")
	if _, err := l.AppendCapture(second.SessionID, []byte("gh")); err != nil {
		t.Fatalf("AppendCapture(second) failed: %v", err)
	}
	if _, err := l.SealSession(second.SessionID); err != nil {
		t.Fatalf("SealSession(second) failed: %v", err)
	}
	mark, err := l.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	if mark.Generation != 2 || mark.Sessions != 2 || mark.Tokens != 1 || mark.Active != 1 || mark.Bytes != 8 {
		t.Fatalf("checkpoint = %+v, want generation 2 with two sessions and eight bytes", mark)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewHoneypotSessionLedger(testLedgerConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.SessionIDs(); len(ids) != 0 {
		t.Fatalf("session ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewHoneypotSessionLedger(testLedgerConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxSessions != 16 || cfg.MaxTokens != 8 || cfg.ByteBudget != 4096 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if active, sealed := next.ActiveCount(), next.SealedCount(); active != 1 || sealed != 1 {
		t.Fatalf("active/sealed after restore = %d/%d, want 1/1", active, sealed)
	}
	if bytes := next.Bytes(); bytes != 8 {
		t.Fatalf("retained bytes after restore = %d, want 8", bytes)
	}
	if count := next.TokenCount(); count != 1 {
		t.Fatalf("token count after restore = %d, want 1", count)
	}
	token, ok := next.Token("tok-1")
	if !ok || token.SessionID != first.SessionID || !token.Active {
		t.Fatalf("restored token = %+v/%v, want the active token of the first session", token, ok)
	}
	if values := next.SessionTokens(first.SessionID); len(values) != 1 || values[0] != "tok-1" {
		t.Fatalf("restored session tokens = %v, want [tok-1]", values)
	}
	capture, err := next.AppendCapture(first.SessionID, []byte("wxyz"))
	if err != nil {
		t.Fatalf("capture after restore failed: %v", err)
	}
	if capture.Captures != 2 || capture.Bytes != 10 || capture.Budget != 4086 {
		t.Fatalf("capture after restore = %+v, want two captures with ten bytes", capture)
	}
	if _, err := next.SealSession(first.SessionID); err != nil {
		t.Fatalf("seal after restore failed: %v", err)
	}
	if sealed := next.SealedCount(); sealed != 2 {
		t.Fatalf("sealed count after resume = %d, want 2", sealed)
	}
	watermark, ok := next.Watermark()
	if !ok || watermark.Generation != 2 || watermark.Sessions != 2 || watermark.Bytes != 8 {
		t.Fatalf("watermark after restore = %+v/%v, want the checkpoint marker", watermark, ok)
	}
}

func TestConcurrentOpenDistinctSessions(t *testing.T) {
	l := impl.NewHoneypotSessionLedger(testLedgerConfig())
	const workers = 8
	receipts := make([]impl.OpenReceipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = l.OpenSession(impl.SessionInput{
				Sensor:  "hp-concurrent",
				Service: "ssh",
				Peer:    fmt.Sprintf("10.0.5.%d", idx),
				Label:   fmt.Sprintf("worker-%02d", idx),
			})
		}(i)
	}
	wg.Wait()
	seen := make(map[string]struct{}, workers)
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent session %d failed: %v", i, err)
		}
		if receipts[i].Status != impl.StatusOpen || receipts[i].Active < 1 || receipts[i].Sessions < 1 {
			t.Fatalf("receipt %d = %+v, want an open session", i, receipts[i])
		}
		if receipts[i].SessionID == "" {
			t.Fatalf("receipt %d carried no session identifier", i)
		}
		seen[receipts[i].SessionID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct sessions = %d, want %d", len(seen), workers)
	}
	if ids := l.SessionIDs(); len(ids) != workers {
		t.Fatalf("session ids = %v, want %d entries", ids, workers)
	}
	if active := l.ActiveCount(); active != workers {
		t.Fatalf("active count = %d, want %d", active, workers)
	}
	stats := l.Stats()
	if stats.Sessions != workers || stats.Active != workers || stats.Sealed != 0 || stats.Terminated != 0 {
		t.Fatalf("stats = %+v, want %d independently opened sessions", stats, workers)
	}
}
