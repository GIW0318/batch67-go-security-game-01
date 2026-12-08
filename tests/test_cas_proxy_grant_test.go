package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-15"
)

var casNow = time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)

func newCas(tgt, service, proxy time.Duration, depth, budget int) *impl.CasProxyGrant {
	c := impl.NewCasProxyGrant(impl.CasConfig{
		TGTLifetime:          tgt,
		ServiceLifetime:      service,
		ProxyLifetime:        proxy,
		MaxProxyDepth:        depth,
		MaxUnredeemedPerUser: budget,
	})
	c.SetNow(casNow)
	return c
}

func newDefaultCas() *impl.CasProxyGrant {
	return newCas(10*time.Minute, 30*time.Minute, time.Hour, 2, 10)
}

func issueTGT(t *testing.T, c *impl.CasProxyGrant, subject string) impl.Credential {
	t.Helper()
	credential, err := c.IssueTGT(subject)
	if err != nil {
		t.Fatalf("IssueTGT(%q) failed: %v", subject, err)
	}
	return credential
}

func issueService(t *testing.T, c *impl.CasProxyGrant, tgt, service string) impl.Credential {
	t.Helper()
	credential, err := c.IssueServiceCredential(tgt, service)
	if err != nil {
		t.Fatalf("IssueServiceCredential(%q) failed: %v", service, err)
	}
	return credential
}

func issuePGC(t *testing.T, c *impl.CasProxyGrant, parent, service string) impl.Credential {
	t.Helper()
	credential, err := c.IssueProxyGrantingCredential(parent, service)
	if err != nil {
		t.Fatalf("IssueProxyGrantingCredential(%q) failed: %v", service, err)
	}
	return credential
}

func issueProxy(t *testing.T, c *impl.CasProxyGrant, pgc, target string) impl.Credential {
	t.Helper()
	credential, err := c.IssueProxyCredential(pgc, target)
	if err != nil {
		t.Fatalf("IssueProxyCredential(%q) failed: %v", target, err)
	}
	return credential
}

func TestIssueTGTValidatesSubject(t *testing.T) {
	c := newDefaultCas()
	if _, err := c.IssueTGT(""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank subject error = %v, want ErrInvalidRequest", err)
	}
	tgt := issueTGT(t, c, "alice")
	if tgt.Kind != impl.KindTGT {
		t.Fatalf("kind = %q, want %q", tgt.Kind, impl.KindTGT)
	}
	if tgt.Subject != "alice" || tgt.ID == "" {
		t.Fatalf("credential = %+v, want subject alice and a non-empty id", tgt)
	}
	if !tgt.ExpiresAt.Equal(casNow.Add(10 * time.Minute)) {
		t.Fatalf("expires at = %v, want %v", tgt.ExpiresAt, casNow.Add(10*time.Minute))
	}
	if tgt.Redeemed || tgt.Revoked {
		t.Fatalf("fresh credential = %+v, want neither redeemed nor revoked", tgt)
	}
	if stats := c.Stats(); stats.Subjects != 1 {
		t.Fatalf("stats = %+v, want one subject", stats)
	}
}

func TestIssueServiceCredentialBindsTarget(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	if _, err := c.IssueServiceCredential("missing-tgt", "svc-a"); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("unknown tgt error = %v, want ErrCredentialUnknown", err)
	}
	if _, err := c.IssueServiceCredential(tgt.ID, ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank service error = %v, want ErrInvalidRequest", err)
	}
	credential := issueService(t, c, tgt.ID, "svc-a")
	if credential.Kind != impl.KindService {
		t.Fatalf("kind = %q, want %q", credential.Kind, impl.KindService)
	}
	if credential.Service != "svc-a" || credential.Parent != tgt.ID {
		t.Fatalf("credential = %+v, want service svc-a under tgt %q", credential, tgt.ID)
	}
	if credential.Subject != "alice" || credential.Depth != 0 {
		t.Fatalf("credential = %+v, want subject alice at depth 0", credential)
	}
	if !credential.ExpiresAt.Equal(casNow.Add(30 * time.Minute)) {
		t.Fatalf("expires at = %v, want %v", credential.ExpiresAt, casNow.Add(30*time.Minute))
	}
}

func TestRedeemServiceCredentialOnce(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	credential := issueService(t, c, tgt.ID, "svc-a")
	redemption, err := c.RedeemServiceCredential(credential.ID, "svc-a")
	if err != nil {
		t.Fatalf("RedeemServiceCredential failed: %v", err)
	}
	if redemption.CredentialID != credential.ID || redemption.Subject != "alice" || redemption.Service != "svc-a" {
		t.Fatalf("redemption = %+v, want the credential, subject alice and service svc-a", redemption)
	}
	if !redemption.RedeemedAt.Equal(casNow) {
		t.Fatalf("redeemed at = %v, want %v", redemption.RedeemedAt, casNow)
	}
	stored, ok := c.Credential(credential.ID)
	if !ok || !stored.Redeemed {
		t.Fatalf("stored credential = %+v/%v, want redeemed", stored, ok)
	}
	if stats := c.Stats(); stats.Redeemed != 1 {
		t.Fatalf("redeemed counter = %d, want 1", stats.Redeemed)
	}
}

func TestRedeemServiceCredentialWrongTarget(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	credential := issueService(t, c, tgt.ID, "svc-a")
	if _, err := c.RedeemServiceCredential(credential.ID, "svc-b"); !errors.Is(err, impl.ErrServiceMismatch) {
		t.Fatalf("wrong target error = %v, want ErrServiceMismatch", err)
	}
	stored, _ := c.Credential(credential.ID)
	if stored.Redeemed {
		t.Fatal("credential redeemed despite a wrong target")
	}
	if _, err := c.RedeemServiceCredential(credential.ID, "svc-a"); err != nil {
		t.Fatalf("correct redemption failed: %v", err)
	}
}

func TestServiceCredentialExpires(t *testing.T) {
	c := newCas(30*time.Minute, 5*time.Minute, time.Hour, 2, 10)
	tgt := issueTGT(t, c, "alice")
	credential := issueService(t, c, tgt.ID, "svc-a")
	c.SetNow(casNow.Add(6 * time.Minute))
	if _, err := c.RedeemServiceCredential(credential.ID, "svc-a"); !errors.Is(err, impl.ErrCredentialExpired) {
		t.Fatalf("expired credential error = %v, want ErrCredentialExpired", err)
	}
	stored, _ := c.Credential(credential.ID)
	if stored.Redeemed {
		t.Fatal("expired credential marked as redeemed")
	}
}

func TestIssueServiceCredentialRejectsExpiredTGT(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	c.SetNow(casNow.Add(11 * time.Minute))
	if _, err := c.IssueServiceCredential(tgt.ID, "svc-a"); !errors.Is(err, impl.ErrCredentialExpired) {
		t.Fatalf("expired tgt error = %v, want ErrCredentialExpired", err)
	}
}

func TestUnredeemedCredentialBudget(t *testing.T) {
	c := newCas(30*time.Minute, 30*time.Minute, time.Hour, 2, 2)
	tgt := issueTGT(t, c, "alice")
	first := issueService(t, c, tgt.ID, "svc-a")
	issueService(t, c, tgt.ID, "svc-b")
	if _, err := c.IssueServiceCredential(tgt.ID, "svc-c"); !errors.Is(err, impl.ErrCredentialBudget) {
		t.Fatalf("third credential error = %v, want ErrCredentialBudget", err)
	}
	if _, err := c.RedeemServiceCredential(first.ID, "svc-a"); err != nil {
		t.Fatalf("redemption failed: %v", err)
	}
	issueService(t, c, tgt.ID, "svc-c")
}

func TestIssueProxyGrantingCredential(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	pgc := issuePGC(t, c, tgt.ID, "svc-a")
	if pgc.Kind != impl.KindProxyGranting {
		t.Fatalf("kind = %q, want %q", pgc.Kind, impl.KindProxyGranting)
	}
	if pgc.Subject != "alice" || pgc.Service != "svc-a" || pgc.Parent != tgt.ID {
		t.Fatalf("proxy granting credential = %+v, want alice/svc-a under tgt", pgc)
	}
	if pgc.Depth != 0 {
		t.Fatalf("depth = %d, want 0", pgc.Depth)
	}
	if _, err := c.IssueProxyGrantingCredential("missing-parent", "svc-a"); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("unknown parent error = %v, want ErrCredentialUnknown", err)
	}
}

func TestProxyCredentialDepthAndIssuer(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	pgc := issuePGC(t, c, tgt.ID, "svc-a")
	proxy := issueProxy(t, c, pgc.ID, "svc-b")
	if proxy.Kind != impl.KindProxy {
		t.Fatalf("kind = %q, want %q", proxy.Kind, impl.KindProxy)
	}
	if proxy.Depth != 1 {
		t.Fatalf("depth = %d, want 1", proxy.Depth)
	}
	if proxy.Issuer != "svc-a" || proxy.Service != "svc-b" {
		t.Fatalf("proxy credential = %+v, want issuer svc-a and target svc-b", proxy)
	}
	if proxy.Parent != pgc.ID || proxy.Subject != "alice" {
		t.Fatalf("proxy credential = %+v, want parent %q and subject alice", proxy, pgc.ID)
	}
}

func TestRedeemProxyCredentialAtTarget(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	pgc := issuePGC(t, c, tgt.ID, "svc-a")
	proxy := issueProxy(t, c, pgc.ID, "svc-b")
	redemption, err := c.RedeemProxyCredential(proxy.ID, "svc-b")
	if err != nil {
		t.Fatalf("RedeemProxyCredential failed: %v", err)
	}
	if redemption.Depth != 1 || redemption.Service != "svc-b" {
		t.Fatalf("redemption = %+v, want depth 1 at svc-b", redemption)
	}
	if _, err := c.RedeemProxyCredential(proxy.ID, "svc-b"); !errors.Is(err, impl.ErrCredentialRedeemed) {
		t.Fatalf("second proxy redemption error = %v, want ErrCredentialRedeemed", err)
	}
}

func TestProxyDepthLimit(t *testing.T) {
	c := newCas(30*time.Minute, 30*time.Minute, time.Hour, 1, 10)
	tgt := issueTGT(t, c, "alice")
	pgc := issuePGC(t, c, tgt.ID, "svc-a")
	first := issueProxy(t, c, pgc.ID, "svc-b")
	secondPGC := issuePGC(t, c, first.ID, "svc-b")
	if secondPGC.Depth != 1 {
		t.Fatalf("second proxy granting depth = %d, want 1", secondPGC.Depth)
	}
	if _, err := c.IssueProxyCredential(secondPGC.ID, "svc-c"); !errors.Is(err, impl.ErrProxyDepthExceeded) {
		t.Fatalf("depth limit error = %v, want ErrProxyDepthExceeded", err)
	}
}

func TestChainExpiryInvalidatesProxyCredential(t *testing.T) {
	c := newCas(10*time.Minute, 30*time.Minute, time.Hour, 2, 10)
	tgt := issueTGT(t, c, "alice")
	pgc := issuePGC(t, c, tgt.ID, "svc-a")
	proxy := issueProxy(t, c, pgc.ID, "svc-b")
	c.SetNow(casNow.Add(11 * time.Minute))
	if _, err := c.RedeemProxyCredential(proxy.ID, "svc-b"); !errors.Is(err, impl.ErrCredentialExpired) {
		t.Fatalf("chain expiry error = %v, want ErrCredentialExpired", err)
	}
	stored, _ := c.Credential(proxy.ID)
	if stored.Redeemed {
		t.Fatal("proxy credential redeemed despite an expired ancestor")
	}
}

func TestSnapshotRestoreBeforeRedemption(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	credential := issueService(t, c, tgt.ID, "svc-a")
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newDefaultCas()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, ok := restored.Credential(tgt.ID); !ok {
		t.Fatal("tgt missing after restore")
	}
	if _, err := restored.RedeemServiceCredential(credential.ID, "svc-a"); err != nil {
		t.Fatalf("redemption after restore failed: %v", err)
	}
	if _, err := restored.RedeemServiceCredential(credential.ID, "svc-a"); !errors.Is(err, impl.ErrCredentialRedeemed) {
		t.Fatalf("second redemption after restore error = %v, want ErrCredentialRedeemed", err)
	}
	if stats := restored.Stats(); stats.Redeemed != 1 {
		t.Fatalf("redeemed counter after restore = %d, want 1", stats.Redeemed)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	if err := c.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := c.Credential(tgt.ID); !ok {
		t.Fatal("credential lost after malformed restore")
	}
	if stats := c.Stats(); stats.Subjects != 1 {
		t.Fatalf("subject counter after malformed restore = %d, want 1", stats.Subjects)
	}
}

func TestConcurrentRedeemServiceCredentialSingleWinner(t *testing.T) {
	c := newDefaultCas()
	tgt := issueTGT(t, c, "alice")
	credential := issueService(t, c, tgt.ID, "svc-a")
	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i += 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.RedeemServiceCredential(credential.ID, "svc-a")
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	winners, losers := 0, 0
	for err := range results {
		switch {
		case err == nil:
			winners += 1
		case errors.Is(err, impl.ErrCredentialRedeemed):
			losers += 1
		default:
			t.Fatalf("concurrent redemption error = %v, want nil or ErrCredentialRedeemed", err)
		}
	}
	if winners != 1 || losers != workers-1 {
		t.Fatalf("concurrent redemptions = %d winners and %d losers, want 1 and %d", winners, losers, workers-1)
	}
	if stats := c.Stats(); stats.Redeemed != 1 {
		t.Fatalf("redeemed counter = %d, want 1", stats.Redeemed)
	}
}
