package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-cert-expiry-notice"
)

func testCertConfig() impl.CertConfig {
	return impl.CertConfig{
		RenewWindow:   30,
		MaxCerts:      16,
		MaxBatch:      8,
		CaptureBudget: 4,
	}
}

func newScanner(t *testing.T, cfg impl.CertConfig) *impl.CertScanner {
	t.Helper()
	scanner := impl.NewCertScanner(cfg)
	if scanner == nil {
		t.Fatal("NewCertScanner returned nil")
	}
	return scanner
}

func loadCert(t *testing.T, scanner *impl.CertScanner, certID, subject string, daysLeft int) impl.CertHandle {
	t.Helper()
	handle, err := scanner.Load(certID, subject, daysLeft)
	if err != nil {
		t.Fatalf("Load(%s, %s, %d): %v", certID, subject, daysLeft, err)
	}
	return handle
}

func beginRenewal(t *testing.T, scanner *impl.CertScanner, handle impl.CertHandle) impl.RenewTicket {
	t.Helper()
	ticket, err := scanner.BeginRenew(handle)
	if err != nil {
		t.Fatalf("BeginRenew(%+v): %v", handle, err)
	}
	return ticket
}

func commitRenewal(t *testing.T, scanner *impl.CertScanner, ticket impl.RenewTicket) impl.RenewReport {
	t.Helper()
	report, err := scanner.CommitRenew(ticket)
	if err != nil {
		t.Fatalf("CommitRenew(%+v): %v", ticket, err)
	}
	return report
}

func renewCert(t *testing.T, scanner *impl.CertScanner, handle impl.CertHandle) impl.RenewReport {
	t.Helper()
	report, err := scanner.Renew(handle)
	if err != nil {
		t.Fatalf("Renew(%+v): %v", handle, err)
	}
	return report
}

func TestNewScannerStartsEmpty(t *testing.T) {
	cfg := testCertConfig()
	scanner := newScanner(t, cfg)
	if got := scanner.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := scanner.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := scanner.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := scanner.CertCount(); got != 0 {
		t.Fatalf("CertCount() = %d, want 0", got)
	}
	if got := scanner.DueCount(); got != 0 {
		t.Fatalf("DueCount() = %d, want 0", got)
	}
	if got := scanner.Certs(); len(got) != 0 {
		t.Fatalf("Certs() = %+v, want no certificates", got)
	}
	if got := scanner.CertView(); len(got) != 0 {
		t.Fatalf("CertView() = %+v, want no certificates", got)
	}
	if got := scanner.DueCerts(); len(got) != 0 {
		t.Fatalf("DueCerts() = %+v, want no certificates", got)
	}
	if _, ok := scanner.Cert("cert-a"); ok {
		t.Fatal("Cert reported a certificate that was never loaded")
	}
	if _, ok := scanner.Handle("cert-a"); ok {
		t.Fatal("Handle reported a certificate that was never loaded")
	}
	stats := scanner.Stats()
	if stats.Certs != 0 || stats.Due != 0 || stats.Renewed != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty scanner", stats)
	}
	audit, err := scanner.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Certs != 0 || audit.Due != 0 || audit.Window != cfg.RenewWindow {
		t.Fatalf("Audit() = %+v, want a consistent empty scanner", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testCertConfig()
	scanner := newScanner(t, cfg)
	wider := cfg
	wider.RenewWindow = 45
	wider.MaxCerts = 32
	wider.MaxBatch = 4
	wider.CaptureBudget = 8
	if err := scanner.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := scanner.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := scanner.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	loadCert(t, scanner, "cert-a", "gateway", 40)
	if got := scanner.DueCount(); got != 1 {
		t.Fatalf("DueCount() = %d, want the certificate inside the wider window", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCertConfig()
	scanner := newScanner(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CertConfig
	}{
		{"zero window", impl.CertConfig{RenewWindow: 0, MaxCerts: 4, MaxBatch: 2, CaptureBudget: 2}},
		{"zero certificates", impl.CertConfig{RenewWindow: 30, MaxCerts: 0, MaxBatch: 2, CaptureBudget: 2}},
		{"zero batch", impl.CertConfig{RenewWindow: 30, MaxCerts: 4, MaxBatch: 0, CaptureBudget: 2}},
		{"zero capture budget", impl.CertConfig{RenewWindow: 30, MaxCerts: 4, MaxBatch: 2, CaptureBudget: 0}},
	}
	for _, testCase := range cases {
		if err := scanner.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := scanner.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := scanner.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestLoadAndScanDueCerts(t *testing.T) {
	scanner := newScanner(t, testCertConfig())
	loadCert(t, scanner, "cert-a", "gateway", 25)
	loadCert(t, scanner, "cert-b", "billing", 60)
	if got := scanner.CertCount(); got != 2 {
		t.Fatalf("CertCount() = %d, want 2", got)
	}
	if got := scanner.DueCount(); got != 1 {
		t.Fatalf("DueCount() = %d, want cert-a only", got)
	}
	report, err := scanner.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if report.Window != 30 || report.Examined != 2 || report.Due != 1 || report.Batch != 1 || report.Watermark != 30 {
		t.Fatalf("Scan() = %+v, want one due certificate inside a 30 day window", report)
	}
	due := scanner.DueCerts()
	if len(due) != 1 || due[0].CertID != "cert-a" || due[0].DaysLeft != 25 {
		t.Fatalf("DueCerts() = %+v, want cert-a with 25 days left", due)
	}
	certs := scanner.Certs()
	if len(certs) != 2 || certs[0].CertID != "cert-a" || certs[1].CertID != "cert-b" {
		t.Fatalf("Certs() = %+v, want cert-a then cert-b", certs)
	}
	stats := scanner.Stats()
	if stats.Certs != 2 || stats.Due != 1 || stats.Scans != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two certificates and one scan", stats)
	}
}

func TestBeginAndCommitRenewal(t *testing.T) {
	scanner := newScanner(t, testCertConfig())
	handle := loadCert(t, scanner, "cert-a", "gateway", 25)
	ticket := beginRenewal(t, scanner, handle)
	if ticket.CertID != "cert-a" || ticket.CertGeneration != 1 || ticket.DaysLeft != 25 || ticket.Window != 30 {
		t.Fatalf("BeginRenew = %+v, want cert-a at generation 1 inside a 30 day window", ticket)
	}
	if got := scanner.Revision(); got != 1 {
		t.Fatalf("Revision() before the commit = %d, want the load revision 1", got)
	}
	report := commitRenewal(t, scanner, ticket)
	if report.CertID != "cert-a" || report.DaysLeft != 25 || report.CertGeneration != 1 || report.Revision != 2 {
		t.Fatalf("CommitRenew = %+v, want the accepted renewal at revision 2", report)
	}
	stored, ok := scanner.Cert("cert-a")
	if !ok || stored.State != impl.CertRenewed {
		t.Fatalf("Cert(cert-a) = %+v/%v, want a renewed certificate", stored, ok)
	}
	if got := scanner.DueCount(); got != 0 {
		t.Fatalf("DueCount() after the renewal = %d, want 0", got)
	}
	stats := scanner.Stats()
	if stats.Renewals != 1 || stats.Pending != 0 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one renewal and no pending preparation", stats)
	}
}

func TestRenewMarksCertRenewed(t *testing.T) {
	scanner := newScanner(t, testCertConfig())
	handle := loadCert(t, scanner, "cert-b", "billing", 10)
	report := renewCert(t, scanner, handle)
	if report.CertID != "cert-b" || report.DaysLeft != 10 || report.Revision != 2 {
		t.Fatalf("Renew = %+v, want cert-b renewed at revision 2", report)
	}
	if _, err := scanner.Renew(handle); !errors.Is(err, impl.ErrCertState) {
		t.Fatalf("repeated Renew = %v, want ErrCertState", err)
	}
	if got := scanner.DueCount(); got != 0 {
		t.Fatalf("DueCount() = %d, want 0 after the renewal", got)
	}
	stats := scanner.Stats()
	if stats.Renewals != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one renewal and one rejection", stats)
	}
}

func TestReloadAdvancesGeneration(t *testing.T) {
	scanner := newScanner(t, testCertConfig())
	first := loadCert(t, scanner, "cert-a", "gateway", 25)
	reissued, err := scanner.Reload("cert-a", 120)
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if reissued.CertID != "cert-a" || reissued.Generation != 2 {
		t.Fatalf("Reload = %+v, want the second generation of cert-a", reissued)
	}
	if got := first.Generation; got != 1 {
		t.Fatalf("the original handle generation = %d, want 1", got)
	}
	stored, ok := scanner.Cert("cert-a")
	if !ok || stored.DaysLeft != 120 || stored.Generation != 2 || stored.State != impl.CertActive {
		t.Fatalf("Cert(cert-a) after the reload = %+v/%v, want an active certificate with 120 days", stored, ok)
	}
	current, ok := scanner.Handle("cert-a")
	if !ok || current.Generation != 2 {
		t.Fatalf("Handle(cert-a) = %+v/%v, want generation 2", current, ok)
	}
	if got := scanner.DueCount(); got != 0 {
		t.Fatalf("DueCount() after the reload = %d, want 0", got)
	}
	if got := scanner.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2", got)
	}
}

func TestLoadRejectsInvalidCert(t *testing.T) {
	scanner := newScanner(t, testCertConfig())
	if _, err := scanner.Load("", "gateway", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := scanner.Load("cert-a", "", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with an empty subject = %v, want ErrInvalidArgument", err)
	}
	if _, err := scanner.Load("cert-a", "gateway", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with zero remaining days = %v, want ErrInvalidArgument", err)
	}
	loadCert(t, scanner, "cert-a", "gateway", 5)
	if _, err := scanner.Load("cert-a", "gateway", 5); !errors.Is(err, impl.ErrCertExists) {
		t.Fatalf("repeated Load = %v, want ErrCertExists", err)
	}
	if got := scanner.CertCount(); got != 1 {
		t.Fatalf("CertCount() = %d, want 1", got)
	}
	stats := scanner.Stats()
	if stats.Rejected != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", stats.Rejected)
	}
}

func TestRenewRejectsNotDueOrUnknown(t *testing.T) {
	scanner := newScanner(t, testCertConfig())
	if _, err := scanner.Renew(impl.CertHandle{CertID: "cert-x", Generation: 1}); !errors.Is(err, impl.ErrCertMissing) {
		t.Fatalf("Renew for an unknown certificate = %v, want ErrCertMissing", err)
	}
	handle := loadCert(t, scanner, "cert-a", "gateway", 120)
	if _, err := scanner.Renew(handle); !errors.Is(err, impl.ErrNotDue) {
		t.Fatalf("Renew outside the window = %v, want ErrNotDue", err)
	}
	if got := scanner.DueCount(); got != 0 {
		t.Fatalf("DueCount() = %d, want 0", got)
	}
	stats := scanner.Stats()
	if stats.Rejected != 2 || stats.Renewals != 0 {
		t.Fatalf("Stats() = %+v, want two rejections", stats)
	}
}

func TestCommitRejectsUnknownTicket(t *testing.T) {
	scanner := newScanner(t, testCertConfig())
	loadCert(t, scanner, "cert-a", "gateway", 25)
	if _, err := scanner.CommitRenew(impl.RenewTicket{Sequence: 99, CertID: "cert-a", CertGeneration: 1, DaysLeft: 25, Window: 30}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitRenew with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if got := scanner.DueCount(); got != 1 {
		t.Fatalf("DueCount() = %d, want the certificate still due", got)
	}
	stats := scanner.Stats()
	if stats.Rejected != 1 || stats.Renewals != 0 {
		t.Fatalf("Stats() = %+v, want one rejection", stats)
	}
}

func TestCertCapacityQuota(t *testing.T) {
	cfg := testCertConfig()
	cfg.MaxCerts = 2
	scanner := newScanner(t, cfg)
	first := loadCert(t, scanner, "cert-a", "gateway", 5)
	loadCert(t, scanner, "cert-b", "billing", 5)
	if _, err := scanner.Load("cert-c", "search", 5); !errors.Is(err, impl.ErrCertLimit) {
		t.Fatalf("Load beyond the certificate ceiling = %v, want ErrCertLimit", err)
	}
	if err := scanner.Dismiss(first); err != nil {
		t.Fatalf("Dismiss: %v", err)
	}
	loadCert(t, scanner, "cert-c", "search", 5)
	if got := scanner.CertCount(); got != 2 {
		t.Fatalf("CertCount() = %d, want 2", got)
	}
	if _, ok := scanner.Cert("cert-a"); ok {
		t.Fatal("Cert(cert-a) still reported the dismissed certificate")
	}
	stats := scanner.Stats()
	if stats.Rejected != 1 || stats.Certs != 2 {
		t.Fatalf("Stats() = %+v, want two certificates and one rejection", stats)
	}
}

func TestCaptureStaysWithinBudget(t *testing.T) {
	cfg := testCertConfig()
	cfg.CaptureBudget = 2
	scanner := newScanner(t, cfg)
	for _, certID := range []string{"cert-a", "cert-b", "cert-c"} {
		handle := loadCert(t, scanner, certID, "service", 5)
		renewCert(t, scanner, handle)
	}
	first, err := scanner.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.Remaining != 1 || first.BudgetLeft != 0 {
		t.Fatalf("first Capture = %+v, want two of three receipts dropped", first)
	}
	second, err := scanner.Capture()
	if err != nil {
		t.Fatalf("second Capture: %v", err)
	}
	if second.Examined != 1 || second.Dropped != 1 || second.Remaining != 0 {
		t.Fatalf("second Capture = %+v, want the last receipt dropped", second)
	}
	empty, err := scanner.Capture()
	if err != nil {
		t.Fatalf("empty Capture: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.BudgetLeft != cfg.CaptureBudget || empty.Generation != second.Generation {
		t.Fatalf("empty Capture = %+v, want no change", empty)
	}
	if got := scanner.CertCount(); got != 3 {
		t.Fatalf("CertCount() = %d, want the certificates preserved", got)
	}
}

func TestSnapshotRoundTripKeepsCerts(t *testing.T) {
	cfg := testCertConfig()
	scanner := newScanner(t, cfg)
	loadCert(t, scanner, "cert-a", "gateway", 25)
	handle := loadCert(t, scanner, "cert-b", "billing", 10)
	renewCert(t, scanner, handle)
	data, err := scanner.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCertScanner(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.CertCount(); got != 2 {
		t.Fatalf("CertCount() after restore = %d, want 2", got)
	}
	stored, ok := fresh.Cert("cert-b")
	if !ok || stored.State != impl.CertRenewed || stored.DaysLeft != 10 {
		t.Fatalf("Cert(cert-b) after restore = %+v/%v, want the renewed certificate", stored, ok)
	}
	if got := fresh.DueCount(); got != 1 {
		t.Fatalf("DueCount() after restore = %d, want cert-a only", got)
	}
	report, err := fresh.Scan()
	if err != nil {
		t.Fatalf("Scan after restore: %v", err)
	}
	if report.Due != 1 || report.Batch != 1 || report.Window != 30 {
		t.Fatalf("Scan after restore = %+v, want one due certificate", report)
	}
	current, ok := fresh.Handle("cert-a")
	if !ok || current.Generation != 1 {
		t.Fatalf("Handle(cert-a) after restore = %+v/%v, want generation 1", current, ok)
	}
	renewCert(t, fresh, current)
	if got := fresh.DueCount(); got != 0 {
		t.Fatalf("DueCount() after the renewed certificate = %d, want 0", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testCertConfig()
	scanner := newScanner(t, cfg)
	loadCert(t, scanner, "cert-a", "gateway", 25)
	good, err := scanner.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-certificate-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := scanner.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := scanner.CertCount(); got != 1 {
			t.Fatalf("CertCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := scanner.Revision(); got != 1 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 1", i, got)
		}
		if got := scanner.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	loadCert(t, scanner, "cert-b", "billing", 5)
	if got := scanner.CertCount(); got != 2 {
		t.Fatalf("CertCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelCertsLoadSeparately(t *testing.T) {
	cfg := testCertConfig()
	cfg.MaxCerts = 16
	scanner := newScanner(t, cfg)
	const certs = 6
	var wg sync.WaitGroup
	failures := make(chan error, certs)
	for i := 0; i < certs; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			certID := fmt.Sprintf("cert-%d", index)
			if _, err := scanner.Load(certID, "service", 5); err != nil {
				failures <- fmt.Errorf("Load(%s): %w", certID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel load: %v", err)
	}
	if got := scanner.CertCount(); got != certs {
		t.Fatalf("CertCount() = %d, want %d", got, certs)
	}
	for i := 0; i < certs; i++ {
		certID := fmt.Sprintf("cert-%d", i)
		stored, ok := scanner.Cert(certID)
		if !ok || stored.State != impl.CertActive || stored.DaysLeft != 5 {
			t.Fatalf("Cert(%s) = %+v/%v, want an active certificate", certID, stored, ok)
		}
	}
	stats := scanner.Stats()
	if stats.Certs != certs || stats.Due != certs || stats.Generation != 1+certs {
		t.Fatalf("Stats() = %+v, want %d certificates at generation %d", stats, certs, 1+certs)
	}
}
