package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-ssh-user-cert-authority"
)

func testCertAuthorityConfig() impl.CertAuthorityConfig {
	return impl.CertAuthorityConfig{
		MaxCAs:          4,
		MaxCertificates: 8,
		MaxPrincipals:   4,
		MaxComparisons:  4,
	}
}

func addTestCA(t *testing.T, a *impl.UserCertAuthority, caID string, generation uint64) impl.SigningCA {
	t.Helper()
	ca, err := a.AddCA(caID, generation)
	if err != nil {
		t.Fatalf("AddCA(%q) failed: %v", caID, err)
	}
	return ca
}

func issueTestCert(t *testing.T, a *impl.UserCertAuthority, serial uint64, caID, principal string, validAfter, validBefore uint64) impl.UserCertificate {
	t.Helper()
	certificate, err := a.Issue(serial, caID, principal, validAfter, validBefore)
	if err != nil {
		t.Fatalf("Issue(%d) failed: %v", serial, err)
	}
	return certificate
}

func TestAddCARecordsGeneration(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	ca := addTestCA(t, a, "ca-1", 2)
	if ca.ID != "ca-1" || ca.Generation != 2 || ca.State != impl.CAActive {
		t.Fatalf("ca = %+v, want an active generation-two authority", ca)
	}
	view, ok := a.CAView("ca-1")
	if !ok || view.Generation != 2 || view.State != impl.CAActive {
		t.Fatalf("CAView = %+v/%v, want the registered authority", view, ok)
	}
	if stats := a.Stats(); stats.CAs != 1 || stats.ActiveCAs != 1 {
		t.Fatalf("stats = %+v, want one active authority", stats)
	}
}

func TestConfigureReplacesAuthorityLimits(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	cfg := impl.CertAuthorityConfig{
		MaxCAs:          6,
		MaxCertificates: 12,
		MaxPrincipals:   8,
		MaxComparisons:  6,
	}
	if err := a.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := a.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		addTestCA(t, a, fmt.Sprintf("ca-%02d", i), uint64(i+1))
	}
	if stats := a.Stats(); stats.CAs != 6 || stats.ActiveCAs != 6 {
		t.Fatalf("stats = %+v, want six active authorities under the new limits", stats)
	}
}

func TestIssueCertBindsPrincipal(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 2)
	certificate := issueTestCert(t, a, 100, "ca-1", "alice", 10, 20)
	if certificate.Serial != 100 || certificate.CA != "ca-1" || certificate.CAGeneration != 2 || certificate.Principal != "alice" || certificate.ValidAfter != 10 || certificate.ValidBefore != 20 || certificate.State != impl.UserCertActive {
		t.Fatalf("certificate = %+v, want an active certificate for alice", certificate)
	}
	view, ok := a.CertificateView(100)
	if !ok || view.Principal != "alice" || view.CAGeneration != 2 {
		t.Fatalf("CertificateView = %+v/%v, want the issued certificate", view, ok)
	}
	certs, err := a.CertsByPrincipal("alice")
	if err != nil {
		t.Fatalf("CertsByPrincipal failed: %v", err)
	}
	if len(certs) != 1 || certs[0].Serial != 100 {
		t.Fatalf("principal certificates = %+v, want serial 100", certs)
	}
	if count := a.PrincipalCount(); count != 1 {
		t.Fatalf("principal count = %d, want 1", count)
	}
	if stats := a.Stats(); stats.Certificates != 1 || stats.Issued != 1 || stats.ActiveCertificates != 1 {
		t.Fatalf("stats = %+v, want one issued certificate", stats)
	}
}

func TestVerifyAcceptsValidCert(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 2)
	issueTestCert(t, a, 100, "ca-1", "alice", 10, 20)
	claim, err := a.Verify(100, "alice", "ca-1", 15)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if claim.Serial != 100 || claim.CA != "ca-1" || claim.Principal != "alice" {
		t.Fatalf("claim = %+v, want serial 100 for alice", claim)
	}
	if stats := a.Stats(); stats.Verified != 1 || stats.Rejected != 0 {
		t.Fatalf("stats = %+v, want one verified certificate", stats)
	}
	if stats := a.Stats(); stats.Comparisons == 0 || stats.Comparisons > a.Config().MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, a.Config().MaxComparisons)
	}
}

func TestRotateCAInvalidatesOldCert(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 1)
	issueTestCert(t, a, 100, "ca-1", "alice", 10, 30)
	rotated, err := a.RotateCA("ca-1", 2)
	if err != nil {
		t.Fatalf("RotateCA failed: %v", err)
	}
	if rotated.Generation != 2 || rotated.State != impl.CAActive {
		t.Fatalf("rotated ca = %+v, want active generation two", rotated)
	}
	if _, err := a.Verify(100, "alice", "ca-1", 15); !errors.Is(err, impl.ErrCAGeneration) {
		t.Fatalf("old generation error = %v, want ErrCAGeneration", err)
	}
	newCert := issueTestCert(t, a, 101, "ca-1", "alice", 10, 30)
	if newCert.CAGeneration != 2 {
		t.Fatalf("new certificate generation = %d, want 2", newCert.CAGeneration)
	}
	if _, err := a.Verify(101, "alice", "ca-1", 15); err != nil {
		t.Fatalf("verification of the new generation failed: %v", err)
	}
}

func TestRevokeStopsVerification(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 1)
	issueTestCert(t, a, 100, "ca-1", "alice", 10, 30)
	if err := a.Revoke(100); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	view, ok := a.CertificateView(100)
	if !ok || view.State != impl.UserCertRevoked {
		t.Fatalf("certificate = %+v/%v, want the revoked state", view, ok)
	}
	if !a.IsRevoked(100) || a.RevokedCount() != 1 {
		t.Fatalf("revoked = %v count = %d, want true and 1", a.IsRevoked(100), a.RevokedCount())
	}
	if _, err := a.Verify(100, "alice", "ca-1", 15); !errors.Is(err, impl.ErrCertRevoked) {
		t.Fatalf("revoked certificate error = %v, want ErrCertRevoked", err)
	}
}

func TestSweepExpiredMarksExpired(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 1)
	issueTestCert(t, a, 100, "ca-1", "alice", 10, 20)
	expired, err := a.SweepExpired(20)
	if err != nil {
		t.Fatalf("SweepExpired failed: %v", err)
	}
	if expired != 1 {
		t.Fatalf("expired certificates = %d, want 1", expired)
	}
	view, ok := a.CertificateView(100)
	if !ok || view.State != impl.UserCertExpired {
		t.Fatalf("certificate = %+v/%v, want the expired state", view, ok)
	}
	if active, err := a.ActiveCertCount("alice"); err != nil || active != 0 {
		t.Fatalf("active certificates = %d/%v, want 0", active, err)
	}
	if _, err := a.Verify(100, "alice", "ca-1", 20); !errors.Is(err, impl.ErrCertExpired) {
		t.Fatalf("expired certificate error = %v, want ErrCertExpired", err)
	}
}

func TestIssueRejectsDuplicateAndBadArgument(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 1)
	issueTestCert(t, a, 100, "ca-1", "alice", 10, 20)
	if _, err := a.Issue(101, "", "bob", 10, 20); !errors.Is(err, impl.ErrCANotFound) {
		t.Fatalf("empty ca error = %v, want ErrCANotFound", err)
	}
	if _, err := a.Issue(101, "ca-1", "", 10, 20); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty principal error = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.Issue(101, "ca-1", "bob", 20, 20); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty validity window error = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.Issue(100, "ca-1", "bob", 10, 20); !errors.Is(err, impl.ErrCertExists) {
		t.Fatalf("duplicate serial error = %v, want ErrCertExists", err)
	}
	if _, err := a.Issue(101, "ghost", "bob", 10, 20); !errors.Is(err, impl.ErrCANotFound) {
		t.Fatalf("unknown ca error = %v, want ErrCANotFound", err)
	}
}

func TestVerifyRejectsPrincipalMismatch(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 1)
	issueTestCert(t, a, 100, "ca-1", "alice", 10, 30)
	if _, err := a.Verify(100, "bob", "ca-1", 15); !errors.Is(err, impl.ErrPrincipalMismatch) {
		t.Fatalf("principal mismatch error = %v, want ErrPrincipalMismatch", err)
	}
	view, ok := a.CertificateView(100)
	if !ok || view.State != impl.UserCertActive {
		t.Fatalf("certificate = %+v/%v, want it active after a principal mismatch", view, ok)
	}
}

func TestVerifyRejectsRetiredCA(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 1)
	issueTestCert(t, a, 100, "ca-1", "alice", 10, 30)
	if err := a.RetireCA("ca-1"); err != nil {
		t.Fatalf("RetireCA failed: %v", err)
	}
	if _, err := a.Issue(101, "ca-1", "bob", 10, 30); !errors.Is(err, impl.ErrCARetired) {
		t.Fatalf("issue with retired ca error = %v, want ErrCARetired", err)
	}
	if _, err := a.Verify(100, "alice", "ca-1", 15); !errors.Is(err, impl.ErrCARetired) {
		t.Fatalf("verify with retired ca error = %v, want ErrCARetired", err)
	}
}

func TestVerifyRejectsUnknownCert(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 1)
	if _, err := a.Verify(999, "alice", "ca-1", 15); !errors.Is(err, impl.ErrCertNotFound) {
		t.Fatalf("unknown serial error = %v, want ErrCertNotFound", err)
	}
	issueTestCert(t, a, 100, "ca-1", "alice", 10, 30)
	if _, err := a.Verify(100, "alice", "ghost", 15); !errors.Is(err, impl.ErrCANotFound) {
		t.Fatalf("unknown ca error = %v, want ErrCANotFound", err)
	}
}

func TestCACapacityIsEnforced(t *testing.T) {
	cfg := testCertAuthorityConfig()
	cfg.MaxCAs = 2
	a := impl.NewUserCertAuthority(cfg)
	addTestCA(t, a, "ca-1", 1)
	addTestCA(t, a, "ca-2", 1)
	if _, err := a.AddCA("ca-3", 1); !errors.Is(err, impl.ErrCACap) {
		t.Fatalf("ca over capacity error = %v, want ErrCACap", err)
	}
	if stats := a.Stats(); stats.CAs != 2 {
		t.Fatalf("stats = %+v, want two authorities", stats)
	}
	if err := a.RetireCA("ca-1"); err != nil {
		t.Fatalf("RetireCA failed: %v", err)
	}
	addTestCA(t, a, "ca-3", 1)
	if stats := a.Stats(); stats.CAs != 3 || stats.ActiveCAs != 2 {
		t.Fatalf("stats = %+v, want three authorities and two active", stats)
	}
}

func TestCertCapacityAndComparisonBudget(t *testing.T) {
	cfg := testCertAuthorityConfig()
	cfg.MaxCertificates = 2
	a := impl.NewUserCertAuthority(cfg)
	addTestCA(t, a, "ca-1", 1)
	first := issueTestCert(t, a, 100, "ca-1", "alice", 10, 30)
	issueTestCert(t, a, 101, "ca-1", "bob", 10, 30)
	if _, err := a.Issue(102, "ca-1", "carol", 10, 30); !errors.Is(err, impl.ErrCertCap) {
		t.Fatalf("certificate over capacity error = %v, want ErrCertCap", err)
	}
	if err := a.Revoke(first.Serial); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	third := issueTestCert(t, a, 102, "ca-1", "carol", 10, 30)
	if _, err := a.Verify(third.Serial, "carol", "ca-1", 15); err != nil {
		t.Fatalf("verification failed: %v", err)
	}
	if stats := a.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresRevocations(t *testing.T) {
	a := impl.NewUserCertAuthority(testCertAuthorityConfig())
	addTestCA(t, a, "ca-1", 1)
	issueTestCert(t, a, 100, "ca-1", "alice", 10, 30)
	if err := a.Revoke(100); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	issueTestCert(t, a, 101, "ca-1", "bob", 10, 30)
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewUserCertAuthority(testCertAuthorityConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := restored.Verify(101, "bob", "ca-1", 15); err != nil {
		t.Fatalf("verification after restore failed: %v", err)
	}
	if _, err := restored.Verify(100, "alice", "ca-1", 15); !errors.Is(err, impl.ErrCertRevoked) {
		t.Fatalf("revoked certificate after restore error = %v, want ErrCertRevoked", err)
	}
	if !restored.IsRevoked(100) || restored.RevokedCount() != 1 {
		t.Fatalf("revoked = %v count = %d, want true and 1", restored.IsRevoked(100), restored.RevokedCount())
	}
}

func TestConcurrentIssuesOnDistinctPrincipals(t *testing.T) {
	cfg := testCertAuthorityConfig()
	cfg.MaxCertificates = 16
	cfg.MaxPrincipals = 16
	a := impl.NewUserCertAuthority(cfg)
	addTestCA(t, a, "ca-1", 1)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			principal := fmt.Sprintf("user-%02d", i)
			_, err := a.Issue(uint64(100+i), "ca-1", principal, 10, 30)
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = a.Verify(uint64(100+i), principal, "ca-1", 15)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("issue %d failed: %v", i, err)
		}
	}
	if stats := a.Stats(); stats.Certificates != workers || stats.Verified != workers || stats.Issued != workers {
		t.Fatalf("stats = %+v, want %d issued and verified certificates", stats, workers)
	}
	if count := a.PrincipalCount(); count != workers {
		t.Fatalf("principal count = %d, want %d", count, workers)
	}
}
