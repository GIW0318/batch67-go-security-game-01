package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-oauth-code-pkce"
)

func testAuthCodeConfig() impl.AuthCodeConfig {
	return impl.AuthCodeConfig{
		MaxCodesPerClient:     4,
		MaxRedirectsPerClient: 4,
		CodeRounds:            4,
		MaxComparisons:        2,
	}
}

func registerTestClient(t *testing.T, l *impl.AuthCodeLedger, clientID string) impl.OAuthClient {
	t.Helper()
	client, err := l.RegisterClient(clientID)
	if err != nil {
		t.Fatalf("RegisterClient(%q) failed: %v", clientID, err)
	}
	return client
}

func addTestRedirect(t *testing.T, l *impl.AuthCodeLedger, clientID, redirect string) {
	t.Helper()
	if err := l.AddRedirect(clientID, redirect); err != nil {
		t.Fatalf("AddRedirect(%q, %q) failed: %v", clientID, redirect, err)
	}
}

func issueTestCode(t *testing.T, l *impl.AuthCodeLedger, clientID, subject, redirect, verifier string, round uint64) impl.AuthCode {
	t.Helper()
	code, err := l.IssueCode(clientID, subject, redirect, l.DeriveChallenge(verifier), round)
	if err != nil {
		t.Fatalf("IssueCode(%q) failed: %v", clientID, err)
	}
	return code
}

func TestRegisterClientRecordsActive(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	client := registerTestClient(t, l, "cli-1")
	if client.ID != "cli-1" || client.State != impl.ClientActive || client.Redirects != 0 {
		t.Fatalf("client = %+v, want an active client with no redirects", client)
	}
	view, ok := l.ClientView("cli-1")
	if !ok || view.State != impl.ClientActive {
		t.Fatalf("ClientView = %+v/%v, want the active client", view, ok)
	}
	if stats := l.Stats(); stats.Clients != 1 {
		t.Fatalf("stats = %+v, want one client", stats)
	}
}

func TestConfigureReplacesLedgerLimits(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	cfg := impl.AuthCodeConfig{
		MaxCodesPerClient:     6,
		MaxRedirectsPerClient: 8,
		CodeRounds:            6,
		MaxComparisons:        4,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		registerTestClient(t, l, fmt.Sprintf("cli-%02d", i))
	}
	if stats := l.Stats(); stats.Clients != 6 {
		t.Fatalf("stats = %+v, want six clients under the new limits", stats)
	}
}

func TestAddRedirectIsVisible(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	redirects, err := l.Redirects("cli-1")
	if err != nil {
		t.Fatalf("Redirects failed: %v", err)
	}
	if len(redirects) != 1 || redirects[0] != "https://app.example/cb" {
		t.Fatalf("redirects = %v, want the registered callback", redirects)
	}
	view, ok := l.ClientView("cli-1")
	if !ok || view.Redirects != 1 {
		t.Fatalf("client = %+v/%v, want one redirect", view, ok)
	}
}

func TestIssueCodeBindsClientAndRedirect(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	code := issueTestCode(t, l, "cli-1", "alice", "https://app.example/cb", "verifier-1", 10)
	if code.ID == "" || code.Client != "cli-1" || code.Subject != "alice" || code.Redirect != "https://app.example/cb" || code.IssuedRound != 10 || code.State != impl.CodeActive {
		t.Fatalf("code = %+v, want an active code bound to cli-1 and the callback", code)
	}
	view, ok := l.CodeView(code.ID)
	if !ok || view.Subject != "alice" || view.Family != code.Family {
		t.Fatalf("CodeView = %+v/%v, want the issued code", view, ok)
	}
	codes, err := l.SubjectCodes("alice")
	if err != nil {
		t.Fatalf("SubjectCodes failed: %v", err)
	}
	if len(codes) != 1 {
		t.Fatalf("subject codes = %+v, want one code", codes)
	}
	if stats := l.Stats(); stats.Codes != 1 || stats.ActiveCodes != 1 {
		t.Fatalf("stats = %+v, want one active code", stats)
	}
}

func TestRedeemConsumesCode(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	code := issueTestCode(t, l, "cli-1", "alice", "https://app.example/cb", "verifier-1", 10)
	redemption, err := l.Redeem("cli-1", code.ID, "https://app.example/cb", "verifier-1", 10)
	if err != nil {
		t.Fatalf("Redeem failed: %v", err)
	}
	if redemption.CodeID != code.ID || redemption.Client != "cli-1" || redemption.Subject != "alice" || redemption.Redirect != "https://app.example/cb" || redemption.Family != code.Family {
		t.Fatalf("redemption = %+v, want the code exchanged for alice", redemption)
	}
	view, ok := l.CodeView(code.ID)
	if !ok || view.State != impl.CodeRedeemed {
		t.Fatalf("code = %+v/%v, want the redeemed state", view, ok)
	}
	if stats := l.Stats(); stats.Redeemed != 1 || stats.ActiveCodes != 0 {
		t.Fatalf("stats = %+v, want one redemption and no active code", stats)
	}
}

func TestReuseRevokesFamily(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	code := issueTestCode(t, l, "cli-1", "alice", "https://app.example/cb", "verifier-1", 10)
	if _, err := l.Redeem("cli-1", code.ID, "https://app.example/cb", "verifier-1", 10); err != nil {
		t.Fatalf("first redemption failed: %v", err)
	}
	if _, err := l.Redeem("cli-1", code.ID, "https://app.example/cb", "verifier-1", 10); !errors.Is(err, impl.ErrCodeReused) {
		t.Fatalf("second redemption error = %v, want ErrCodeReused", err)
	}
	state, err := l.FamilyState(code.Family)
	if err != nil {
		t.Fatalf("FamilyState failed: %v", err)
	}
	if state != impl.FamilyRevoked {
		t.Fatalf("family state = %q, want revoked", state)
	}
	if stats := l.Stats(); stats.ReuseDetected != 1 || stats.Redeemed != 1 {
		t.Fatalf("stats = %+v, want one reuse and one redemption", stats)
	}
}

func TestExpiredCodeRejected(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	code := issueTestCode(t, l, "cli-1", "alice", "https://app.example/cb", "verifier-1", 10)
	if _, err := l.Redeem("cli-1", code.ID, "https://app.example/cb", "verifier-1", 15); !errors.Is(err, impl.ErrCodeExpired) {
		t.Fatalf("expired code error = %v, want ErrCodeExpired", err)
	}
	if stats := l.Stats(); stats.Expired != 1 || stats.Redeemed != 0 {
		t.Fatalf("stats = %+v, want one expired rejection", stats)
	}
}

func TestPKCEMismatchRejected(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	code := issueTestCode(t, l, "cli-1", "alice", "https://app.example/cb", "verifier-1", 10)
	if _, err := l.Redeem("cli-1", code.ID, "https://app.example/cb", "verifier-2", 10); !errors.Is(err, impl.ErrPKCEMismatch) {
		t.Fatalf("pkce mismatch error = %v, want ErrPKCEMismatch", err)
	}
	view, ok := l.CodeView(code.ID)
	if !ok || view.State != impl.CodeActive {
		t.Fatalf("code = %+v/%v, want it still active after a pkce mismatch", view, ok)
	}
}

func TestRedirectMismatchRejected(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	addTestRedirect(t, l, "cli-1", "https://other.example/cb")
	code := issueTestCode(t, l, "cli-1", "alice", "https://app.example/cb", "verifier-1", 10)
	if _, err := l.Redeem("cli-1", code.ID, "https://other.example/cb", "verifier-1", 10); !errors.Is(err, impl.ErrRedirectMismatch) {
		t.Fatalf("redirect mismatch error = %v, want ErrRedirectMismatch", err)
	}
	if _, err := l.Redeem("cli-1", code.ID, "https://app.example/cb", "verifier-1", 10); err != nil {
		t.Fatalf("correct redirect failed: %v", err)
	}
}

func TestRegisterRejectsDuplicateAndBadArgument(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	if _, err := l.RegisterClient(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty client error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterClient("cli-1"); !errors.Is(err, impl.ErrClientExists) {
		t.Fatalf("duplicate client error = %v, want ErrClientExists", err)
	}
	if err := l.AddRedirect("ghost", "https://app.example/cb"); !errors.Is(err, impl.ErrClientNotFound) {
		t.Fatalf("unknown client redirect error = %v, want ErrClientNotFound", err)
	}
	if err := l.AddRedirect("cli-1", "https://app.example/cb"); err != nil {
		t.Fatalf("first AddRedirect failed: %v", err)
	}
	if err := l.AddRedirect("cli-1", "https://app.example/cb"); !errors.Is(err, impl.ErrRedirectExists) {
		t.Fatalf("duplicate redirect error = %v, want ErrRedirectExists", err)
	}
}

func TestSuspendClientRejectsIssuance(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	if err := l.SuspendClient("cli-1"); err != nil {
		t.Fatalf("SuspendClient failed: %v", err)
	}
	if _, err := l.IssueCode("cli-1", "alice", "https://app.example/cb", l.DeriveChallenge("verifier-1"), 10); !errors.Is(err, impl.ErrClientSuspended) {
		t.Fatalf("suspended client error = %v, want ErrClientSuspended", err)
	}
	if err := l.ResumeClient("cli-1"); err != nil {
		t.Fatalf("ResumeClient failed: %v", err)
	}
	if _, err := l.IssueCode("cli-1", "alice", "https://app.example/cb", l.DeriveChallenge("verifier-1"), 10); err != nil {
		t.Fatalf("issuance after resume failed: %v", err)
	}
}

func TestCodeCapacityIsEnforced(t *testing.T) {
	cfg := testAuthCodeConfig()
	cfg.MaxCodesPerClient = 2
	l := impl.NewAuthCodeLedger(cfg)
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	first := issueTestCode(t, l, "cli-1", "alice", "https://app.example/cb", "verifier-1", 10)
	issueTestCode(t, l, "cli-1", "bob", "https://app.example/cb", "verifier-2", 10)
	if _, err := l.IssueCode("cli-1", "carol", "https://app.example/cb", l.DeriveChallenge("verifier-3"), 10); !errors.Is(err, impl.ErrCodeCap) {
		t.Fatalf("code over capacity error = %v, want ErrCodeCap", err)
	}
	if err := l.RevokeCode(first.ID); err != nil {
		t.Fatalf("RevokeCode failed: %v", err)
	}
	issueTestCode(t, l, "cli-1", "carol", "https://app.example/cb", "verifier-3", 10)
	if stats := l.Stats(); stats.Codes != 3 || stats.ActiveCodes != 2 {
		t.Fatalf("stats = %+v, want three codes and two active", stats)
	}
}

func TestRedirectCapacityAndComparisonBudget(t *testing.T) {
	cfg := testAuthCodeConfig()
	cfg.MaxRedirectsPerClient = 2
	l := impl.NewAuthCodeLedger(cfg)
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://one.example/cb")
	addTestRedirect(t, l, "cli-1", "https://two.example/cb")
	if err := l.AddRedirect("cli-1", "https://three.example/cb"); !errors.Is(err, impl.ErrRedirectCap) {
		t.Fatalf("redirect over capacity error = %v, want ErrRedirectCap", err)
	}
	if err := l.RemoveRedirect("cli-1", "https://one.example/cb"); err != nil {
		t.Fatalf("RemoveRedirect failed: %v", err)
	}
	addTestRedirect(t, l, "cli-1", "https://three.example/cb")
	code := issueTestCode(t, l, "cli-1", "alice", "https://three.example/cb", "verifier-1", 10)
	if _, err := l.Redeem("cli-1", code.ID, "https://three.example/cb", "verifier-1", 10); err != nil {
		t.Fatalf("redemption failed: %v", err)
	}
	if stats := l.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresCodeStates(t *testing.T) {
	l := impl.NewAuthCodeLedger(testAuthCodeConfig())
	registerTestClient(t, l, "cli-1")
	addTestRedirect(t, l, "cli-1", "https://app.example/cb")
	first := issueTestCode(t, l, "cli-1", "alice", "https://app.example/cb", "verifier-1", 10)
	if _, err := l.Redeem("cli-1", first.ID, "https://app.example/cb", "verifier-1", 10); err != nil {
		t.Fatalf("first redemption failed: %v", err)
	}
	second := issueTestCode(t, l, "cli-1", "bob", "https://app.example/cb", "verifier-2", 10)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAuthCodeLedger(testAuthCodeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view, ok := restored.CodeView(second.ID)
	if !ok || view.State != impl.CodeActive || view.Subject != "bob" {
		t.Fatalf("restored code = %+v/%v, want the active code for bob", view, ok)
	}
	if _, err := restored.Redeem("cli-1", second.ID, "https://app.example/cb", "verifier-2", 10); err != nil {
		t.Fatalf("redemption after restore failed: %v", err)
	}
	if _, err := restored.Redeem("cli-1", first.ID, "https://app.example/cb", "verifier-1", 10); !errors.Is(err, impl.ErrCodeReused) {
		t.Fatalf("replayed code after restore error = %v, want ErrCodeReused", err)
	}
	if state, err := restored.FamilyState(first.Family); err != nil || state != impl.FamilyRevoked {
		t.Fatalf("family state = %q/%v, want revoked", state, err)
	}
}

func TestConcurrentRedemptionsOnDistinctCodes(t *testing.T) {
	cfg := testAuthCodeConfig()
	cfg.MaxCodesPerClient = 2
	l := impl.NewAuthCodeLedger(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			clientID := fmt.Sprintf("cli-%02d", i)
			if _, err := l.RegisterClient(clientID); err != nil {
				errs[i] = err
				return
			}
			redirect := "https://app.example/cb"
			if err := l.AddRedirect(clientID, redirect); err != nil {
				errs[i] = err
				return
			}
			code, err := l.IssueCode(clientID, fmt.Sprintf("user-%02d", i), redirect, l.DeriveChallenge("verifier"), uint64(10+i))
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = l.Redeem(clientID, code.ID, redirect, "verifier", uint64(10+i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("redemption %d failed: %v", i, err)
		}
	}
	if stats := l.Stats(); stats.Clients != workers || stats.Redeemed != workers || stats.ActiveCodes != 0 {
		t.Fatalf("stats = %+v, want %d redemptions and no active code", stats, workers)
	}
}
