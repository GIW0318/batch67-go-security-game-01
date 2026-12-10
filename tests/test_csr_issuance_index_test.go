package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-csr-issuance-index"
)

func testIssuerConfig() impl.IssuerConfig {
	return impl.IssuerConfig{
		MaxPending:   8,
		BatchSize:    4,
		SerialWindow: 4,
	}
}

func newTestIssuer(t *testing.T, cfg impl.IssuerConfig) *impl.Issuer {
	t.Helper()
	return impl.NewIssuer(cfg)
}

func submitRequest(t *testing.T, issuer *impl.Issuer, csrID string) impl.Request {
	t.Helper()
	request, err := issuer.Submit(csrID)
	if err != nil {
		t.Fatalf("Submit(%s): %v", csrID, err)
	}
	return request
}

func sealIssuerBatch(t *testing.T, issuer *impl.Issuer, batchID string) impl.SealReport {
	t.Helper()
	report, err := issuer.SealBatch(batchID)
	if err != nil {
		t.Fatalf("SealBatch(%s): %v", batchID, err)
	}
	return report
}

func issueCertificate(t *testing.T, issuer *impl.Issuer, csrID string, serial uint64) impl.Certificate {
	t.Helper()
	certificate, err := issuer.Issue(csrID, serial)
	if err != nil {
		t.Fatalf("Issue(%s, %d): %v", csrID, serial, err)
	}
	return certificate
}

func TestNewIssuerStartsEmpty(t *testing.T) {
	cfg := testIssuerConfig()
	issuer := newTestIssuer(t, cfg)
	if got := issuer.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := issuer.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh index", got)
	}
	if got := issuer.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh index", got)
	}
	if got := issuer.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want no pending requests", got)
	}
	if got := issuer.BatchCount(); got != 0 {
		t.Fatalf("BatchCount() = %d, want no batches", got)
	}
	if got := issuer.IssuedCount(); got != 0 {
		t.Fatalf("IssuedCount() = %d, want no certificates", got)
	}
	if got := issuer.LastSerial(); got != 0 {
		t.Fatalf("LastSerial() = %d, want 0 for a fresh index", got)
	}
	if got := issuer.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() = %d, want no tickets", got)
	}
	if _, ok := issuer.Request("csr-1"); ok {
		t.Fatal("Request reported a request that was never submitted")
	}
	if got := issuer.Requests(); len(got) != 0 {
		t.Fatalf("Requests() = %+v, want no requests", got)
	}
	if issuer.Pending("csr-1") {
		t.Fatal("Pending reported a request that was never submitted")
	}
	if _, ok := issuer.Batch("batch-9"); ok {
		t.Fatal("Batch reported a batch that was never sealed")
	}
	if got := issuer.Batches(); len(got) != 0 {
		t.Fatalf("Batches() = %+v, want no batches", got)
	}
	if got := issuer.RequestsInBatch("batch-9"); len(got) != 0 {
		t.Fatalf("RequestsInBatch(batch-9) = %+v, want no requests", got)
	}
	if _, ok := issuer.Certificate("csr-1"); ok {
		t.Fatal("Certificate reported a certificate that was never issued")
	}
	if got := issuer.Certificates(); len(got) != 0 {
		t.Fatalf("Certificates() = %+v, want no certificates", got)
	}
	if _, ok := issuer.CertificateBySerial(7); ok {
		t.Fatal("CertificateBySerial reported a serial that was never issued")
	}
	if stats := issuer.Stats(); stats.Pending != 0 || stats.Issued != 0 || stats.Submissions != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh index", stats)
	}
	audit, err := issuer.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Pending != 0 || audit.Issued != 0 || audit.Batches != 0 || audit.Indexed != 0 || audit.DualState != 0 || audit.Orphaned != 0 {
		t.Fatalf("Audit() = %+v, want an empty index", audit)
	}
	request := submitRequest(t, issuer, "csr-1")
	if request.State != impl.RequestPending || request.BatchID != "" || request.Revision != 1 {
		t.Fatalf("Submit = %+v, want a pending request at revision 1", request)
	}
	if got := issuer.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if !issuer.Pending("csr-1") {
		t.Fatal("Pending missed the submitted request")
	}
	if got := issuer.Requests(); len(got) != 1 || got[0].CSRID != "csr-1" {
		t.Fatalf("Requests() = %+v, want csr-1", got)
	}
}

func TestConfigureAcceptsWiderBounds(t *testing.T) {
	issuer := newTestIssuer(t, testIssuerConfig())
	wider := impl.IssuerConfig{MaxPending: 128, BatchSize: 32, SerialWindow: 16}
	if err := issuer.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := issuer.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := issuer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	submitRequest(t, issuer, "csr-1")
	tighter := wider
	tighter.MaxPending = 1
	if err := issuer.Configure(tighter); err != nil {
		t.Fatalf("Configure at the current pending count: %v", err)
	}
	if got := issuer.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second accepted configuration", got)
	}
	if _, err := issuer.Submit("csr-2"); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("Submit beyond the tightened capacity = %v, want ErrPendingLimit", err)
	}
	if got := issuer.Config(); got != tighter {
		t.Fatalf("Config() after the rejected submission = %+v, want %+v", got, tighter)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testIssuerConfig()
	issuer := newTestIssuer(t, cfg)
	cases := []struct {
		name string
		cfg  impl.IssuerConfig
	}{
		{"zero pending", impl.IssuerConfig{MaxPending: 0, BatchSize: 2, SerialWindow: 2}},
		{"negative pending", impl.IssuerConfig{MaxPending: -4, BatchSize: 2, SerialWindow: 2}},
		{"zero batch size", impl.IssuerConfig{MaxPending: 4, BatchSize: 0, SerialWindow: 2}},
		{"zero serial window", impl.IssuerConfig{MaxPending: 4, BatchSize: 2, SerialWindow: 0}},
		{"negative serial window", impl.IssuerConfig{MaxPending: 4, BatchSize: 2, SerialWindow: -1}},
	}
	for _, testCase := range cases {
		if err := issuer.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := issuer.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := issuer.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestSubmitSealAndIssue(t *testing.T) {
	issuer := newTestIssuer(t, testIssuerConfig())
	submitRequest(t, issuer, "csr-1")
	submitRequest(t, issuer, "csr-2")
	if got := issuer.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() = %d, want 2", got)
	}
	report := sealIssuerBatch(t, issuer, "batch-9")
	if report.BatchID != "batch-9" || report.Sealed != 2 || report.Remaining != 0 {
		t.Fatalf("SealBatch = %+v, want two requests sealed with none remaining", report)
	}
	if report.Revision != 3 || report.Generation != 2 {
		t.Fatalf("SealBatch revision/generation = %d/%d, want 3/2", report.Revision, report.Generation)
	}
	batch, ok := issuer.Batch("batch-9")
	if !ok || batch.State != impl.BatchSealed || batch.Members != 2 || batch.Revision != 3 {
		t.Fatalf("Batch(batch-9) = %+v/%v, want a sealed batch with two members", batch, ok)
	}
	if got := issuer.Batches(); len(got) != 1 || got[0].BatchID != "batch-9" {
		t.Fatalf("Batches() = %+v, want batch-9", got)
	}
	sealed := issuer.RequestsInBatch("batch-9")
	if len(sealed) != 2 || sealed[0] != "csr-1" || sealed[1] != "csr-2" {
		t.Fatalf("RequestsInBatch(batch-9) = %+v, want both requests", sealed)
	}
	stored, ok := issuer.Request("csr-1")
	if !ok || stored.BatchID != "batch-9" || stored.State != impl.RequestPending {
		t.Fatalf("Request(csr-1) after sealing = %+v/%v, want a pending request in batch-9", stored, ok)
	}
	certificate := issueCertificate(t, issuer, "csr-1", 7)
	if certificate.CSRID != "csr-1" || certificate.Serial != 7 || certificate.Revision != 4 {
		t.Fatalf("Issue = %+v, want serial 7 at revision 4", certificate)
	}
	if issuer.Pending("csr-1") {
		t.Fatal("Pending kept a request that was issued")
	}
	if got := issuer.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if got := issuer.IssuedCount(); got != 1 {
		t.Fatalf("IssuedCount() = %d, want 1", got)
	}
	if got := issuer.LastSerial(); got != 7 {
		t.Fatalf("LastSerial() = %d, want 7", got)
	}
	bySerial, ok := issuer.CertificateBySerial(7)
	if !ok || bySerial.CSRID != "csr-1" {
		t.Fatalf("CertificateBySerial(7) = %+v/%v, want csr-1", bySerial, ok)
	}
	if stats := issuer.Stats(); stats.Pending != 1 || stats.Issued != 1 || stats.Submissions != 2 || stats.Issues != 1 {
		t.Fatalf("Stats() = %+v, want two submissions and one issuance", stats)
	}
}

func TestIssueSerialsAndLookup(t *testing.T) {
	issuer := newTestIssuer(t, testIssuerConfig())
	submitRequest(t, issuer, "csr-1")
	submitRequest(t, issuer, "csr-2")
	sealIssuerBatch(t, issuer, "batch-9")
	first := issueCertificate(t, issuer, "csr-1", 7)
	if first.Serial != 7 || first.Revision != 4 {
		t.Fatalf("first Issue = %+v, want serial 7 at revision 4", first)
	}
	second := issueCertificate(t, issuer, "csr-2", 9)
	if second.Serial != 9 || second.Revision != 5 {
		t.Fatalf("second Issue = %+v, want serial 9 at revision 5", second)
	}
	if got := issuer.LastSerial(); got != 9 {
		t.Fatalf("LastSerial() = %d, want 9", got)
	}
	if got := issuer.IssuedCount(); got != 2 {
		t.Fatalf("IssuedCount() = %d, want 2", got)
	}
	certificates := issuer.Certificates()
	if len(certificates) != 2 || certificates[0].CSRID != "csr-1" || certificates[1].CSRID != "csr-2" {
		t.Fatalf("Certificates() = %+v, want both certificates in request order", certificates)
	}
	if got, ok := issuer.Certificate("csr-2"); !ok || got.Serial != 9 {
		t.Fatalf("Certificate(csr-2) = %+v/%v, want serial 9", got, ok)
	}
	if _, ok := issuer.CertificateBySerial(8); ok {
		t.Fatal("CertificateBySerial reported a serial that was never issued")
	}
	if got := issuer.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if stats := issuer.Stats(); stats.Issued != 2 || stats.Issues != 2 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want two issued certificates", stats)
	}
}

func TestWithdrawAndResubmit(t *testing.T) {
	issuer := newTestIssuer(t, testIssuerConfig())
	submitRequest(t, issuer, "csr-1")
	withdrawn, err := issuer.Withdraw("csr-1")
	if err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	if withdrawn.CSRID != "csr-1" || withdrawn.State != impl.RequestWithdrawn || withdrawn.Revision != 2 {
		t.Fatalf("Withdraw = %+v, want a withdrawn request at revision 2", withdrawn)
	}
	if issuer.Pending("csr-1") {
		t.Fatal("Pending kept a withdrawn request")
	}
	if got := issuer.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	resubmitted := submitRequest(t, issuer, "csr-1")
	if resubmitted.State != impl.RequestPending || resubmitted.Revision != 3 {
		t.Fatalf("Submit after withdrawal = %+v, want a pending request at revision 3", resubmitted)
	}
	sealIssuerBatch(t, issuer, "batch-9")
	certificate := issueCertificate(t, issuer, "csr-1", 7)
	if certificate.Serial != 7 || certificate.Revision != 5 {
		t.Fatalf("Issue after resubmission = %+v, want serial 7 at revision 5", certificate)
	}
	if stats := issuer.Stats(); stats.Withdrawals != 1 || stats.Submissions != 2 || stats.Issues != 1 {
		t.Fatalf("Stats() = %+v, want one withdrawal and one issuance", stats)
	}
}

func TestTwoPhaseIssue(t *testing.T) {
	issuer := newTestIssuer(t, testIssuerConfig())
	submitRequest(t, issuer, "csr-1")
	submitRequest(t, issuer, "csr-2")
	sealIssuerBatch(t, issuer, "batch-9")
	ticket, err := issuer.BeginIssue("csr-1")
	if err != nil {
		t.Fatalf("BeginIssue: %v", err)
	}
	if ticket.TicketID == "" || ticket.CSRID != "csr-1" {
		t.Fatalf("BeginIssue = %+v, want a ticket for csr-1", ticket)
	}
	if got := issuer.TicketCount(); got != 1 {
		t.Fatalf("TicketCount() = %d, want 1", got)
	}
	if got := issuer.IssuedCount(); got != 0 {
		t.Fatalf("IssuedCount() = %d, want no certificate before the commit", got)
	}
	committed, err := issuer.CommitIssue(ticket.TicketID, 7)
	if err != nil {
		t.Fatalf("CommitIssue: %v", err)
	}
	if committed.CSRID != "csr-1" || committed.Serial != 7 || committed.Revision != 4 {
		t.Fatalf("CommitIssue = %+v, want serial 7 at revision 4", committed)
	}
	if got := issuer.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the commit = %d, want 0", got)
	}
	aborted, err := issuer.BeginIssue("csr-2")
	if err != nil {
		t.Fatalf("BeginIssue for the abort: %v", err)
	}
	if err := issuer.AbortIssue(aborted.TicketID); err != nil {
		t.Fatalf("AbortIssue: %v", err)
	}
	if !issuer.Pending("csr-2") {
		t.Fatal("Pending lost a request whose ticket was aborted")
	}
	if got := issuer.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the abort = %d, want 0", got)
	}
	if _, err := issuer.CommitIssue("ticket-unknown", 8); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitIssue on an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if got := issuer.IssuedCount(); got != 1 {
		t.Fatalf("IssuedCount() = %d, want 1", got)
	}
}

func TestSubmitRejectsInvalidAndDuplicate(t *testing.T) {
	issuer := newTestIssuer(t, testIssuerConfig())
	if _, err := issuer.Submit(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Submit with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	submitRequest(t, issuer, "csr-1")
	if _, err := issuer.Submit("csr-1"); !errors.Is(err, impl.ErrCsrExists) {
		t.Fatalf("duplicate Submit = %v, want ErrCsrExists", err)
	}
	if _, err := issuer.Withdraw("csr-unknown"); !errors.Is(err, impl.ErrCsrMissing) {
		t.Fatalf("Withdraw on an unknown request = %v, want ErrCsrMissing", err)
	}
	if _, err := issuer.Issue("csr-unknown", 7); !errors.Is(err, impl.ErrCsrMissing) {
		t.Fatalf("Issue on an unknown request = %v, want ErrCsrMissing", err)
	}
	if _, err := issuer.BeginIssue("csr-unknown"); !errors.Is(err, impl.ErrCsrMissing) {
		t.Fatalf("BeginIssue on an unknown request = %v, want ErrCsrMissing", err)
	}
	if got := issuer.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() after the rejected calls = %d, want 1", got)
	}
	if stats := issuer.Stats(); stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestSealBatchRejectsInvalid(t *testing.T) {
	issuer := newTestIssuer(t, testIssuerConfig())
	if _, err := issuer.SealBatch(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SealBatch with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := issuer.SealBatch("batch-1"); !errors.Is(err, impl.ErrBatchEmpty) {
		t.Fatalf("SealBatch without pending requests = %v, want ErrBatchEmpty", err)
	}
	submitRequest(t, issuer, "csr-1")
	sealIssuerBatch(t, issuer, "batch-1")
	if _, err := issuer.SealBatch("batch-1"); !errors.Is(err, impl.ErrBatchExists) {
		t.Fatalf("duplicate SealBatch = %v, want ErrBatchExists", err)
	}
	if got := issuer.BatchCount(); got != 1 {
		t.Fatalf("BatchCount() after the rejected passes = %d, want 1", got)
	}
	if stats := issuer.Stats(); stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three rejections", stats)
	}
}

func TestIssueRejectsWrongState(t *testing.T) {
	issuer := newTestIssuer(t, testIssuerConfig())
	submitRequest(t, issuer, "csr-1")
	submitRequest(t, issuer, "csr-2")
	if _, err := issuer.Issue("csr-1", 7); !errors.Is(err, impl.ErrBatchRequired) {
		t.Fatalf("Issue before sealing = %v, want ErrBatchRequired", err)
	}
	sealIssuerBatch(t, issuer, "batch-9")
	if _, err := issuer.Issue("csr-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Issue with serial 0 = %v, want ErrInvalidArgument", err)
	}
	issueCertificate(t, issuer, "csr-1", 7)
	if _, err := issuer.Issue("csr-1", 8); !errors.Is(err, impl.ErrCsrMissing) {
		t.Fatalf("repeated Issue = %v, want ErrCsrMissing", err)
	}
	if _, err := issuer.Issue("csr-2", 7); !errors.Is(err, impl.ErrSerialUsed) {
		t.Fatalf("Issue with an already used serial = %v, want ErrSerialUsed", err)
	}
	second := issueCertificate(t, issuer, "csr-2", 8)
	if second.Serial != 8 || second.Revision != 5 {
		t.Fatalf("Issue after the rejections = %+v, want serial 8 at revision 5", second)
	}
	if stats := issuer.Stats(); stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestPendingCapacity(t *testing.T) {
	cfg := testIssuerConfig()
	cfg.MaxPending = 2
	issuer := newTestIssuer(t, cfg)
	submitRequest(t, issuer, "csr-1")
	submitRequest(t, issuer, "csr-2")
	if _, err := issuer.Submit("csr-3"); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("Submit beyond the pending capacity = %v, want ErrPendingLimit", err)
	}
	if _, err := issuer.Withdraw("csr-1"); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	submitRequest(t, issuer, "csr-3")
	if got := issuer.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() = %d, want 2", got)
	}
	if stats := issuer.Stats(); stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one rejection", stats)
	}
}

func TestSealBatchStaysWithinBudget(t *testing.T) {
	cfg := testIssuerConfig()
	cfg.MaxPending = 8
	cfg.BatchSize = 2
	issuer := newTestIssuer(t, cfg)
	for i := 0; i < 5; i++ {
		submitRequest(t, issuer, fmt.Sprintf("csr-%d", i+1))
	}
	first := sealIssuerBatch(t, issuer, "batch-a")
	if first.Sealed != 2 || first.Remaining != 3 {
		t.Fatalf("first SealBatch = %+v, want two sealed and three remaining", first)
	}
	second := sealIssuerBatch(t, issuer, "batch-b")
	if second.Sealed != 2 || second.Remaining != 1 {
		t.Fatalf("second SealBatch = %+v, want two sealed and one remaining", second)
	}
	third := sealIssuerBatch(t, issuer, "batch-c")
	if third.Sealed != 1 || third.Remaining != 0 {
		t.Fatalf("third SealBatch = %+v, want the last request sealed", third)
	}
	if _, err := issuer.SealBatch("batch-d"); !errors.Is(err, impl.ErrBatchEmpty) {
		t.Fatalf("SealBatch without pending requests = %v, want ErrBatchEmpty", err)
	}
	if got := issuer.BatchCount(); got != 3 {
		t.Fatalf("BatchCount() = %d, want 3", got)
	}
	firstBatch, ok := issuer.Batch("batch-a")
	if !ok || firstBatch.Members != 2 {
		t.Fatalf("Batch(batch-a) = %+v/%v, want two members", firstBatch, ok)
	}
	lastBatch, ok := issuer.Batch("batch-c")
	if !ok || lastBatch.Members != 1 {
		t.Fatalf("Batch(batch-c) = %+v/%v, want one member", lastBatch, ok)
	}
	if stats := issuer.Stats(); stats.Seals != 3 {
		t.Fatalf("Stats() = %+v, want three sealing passes", stats)
	}
}

func TestSnapshotRoundTripKeepsPending(t *testing.T) {
	cfg := testIssuerConfig()
	issuer := newTestIssuer(t, cfg)
	submitRequest(t, issuer, "csr-1")
	submitRequest(t, issuer, "csr-2")
	sealIssuerBatch(t, issuer, "batch-9")
	data, err := issuer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewIssuer(impl.IssuerConfig{MaxPending: 2, BatchSize: 1, SerialWindow: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() after restore = %d, want 2", got)
	}
	if got := fresh.BatchCount(); got != 1 {
		t.Fatalf("BatchCount() after restore = %d, want 1", got)
	}
	batch, ok := fresh.Batch("batch-9")
	if !ok || batch.State != impl.BatchSealed || batch.Members != 2 {
		t.Fatalf("Batch(batch-9) after restore = %+v/%v, want the sealed batch with two members", batch, ok)
	}
	sealed := fresh.RequestsInBatch("batch-9")
	if len(sealed) != 2 || sealed[0] != "csr-1" || sealed[1] != "csr-2" {
		t.Fatalf("RequestsInBatch(batch-9) after restore = %+v, want both requests", sealed)
	}
	if got := fresh.LastSerial(); got != 0 {
		t.Fatalf("LastSerial() after restore = %d, want the live issuance index at 0", got)
	}
	certificate := issueCertificate(t, fresh, "csr-1", 7)
	if certificate.Serial != 7 || certificate.Revision != 4 {
		t.Fatalf("Issue after restore = %+v, want serial 7 at revision 4", certificate)
	}
	if fresh.Pending("csr-1") {
		t.Fatal("Pending kept the issued request after restore")
	}
	if got := fresh.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() after the issuance = %d, want 1", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	issuer := newTestIssuer(t, testIssuerConfig())
	submitRequest(t, issuer, "csr-1")
	sealIssuerBatch(t, issuer, "batch-9")
	good, err := issuer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-csr-index"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := issuer.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if !issuer.Pending("csr-1") {
			t.Fatalf("Pending after rejected payload %d = false, want the live request", i)
		}
		if got := issuer.BatchCount(); got != 1 {
			t.Fatalf("BatchCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := issuer.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := issuer.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	certificate := issueCertificate(t, issuer, "csr-1", 7)
	if certificate.Serial != 7 || certificate.Revision != 3 {
		t.Fatalf("Issue after the rejected payloads = %+v, want serial 7 at revision 3", certificate)
	}
}

func TestParallelSubmitsDistinct(t *testing.T) {
	cfg := testIssuerConfig()
	cfg.MaxPending = 16
	issuer := newTestIssuer(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			csrID := fmt.Sprintf("csr-%d", index)
			if _, err := issuer.Submit(csrID); err != nil {
				failures <- fmt.Errorf("Submit(%s): %w", csrID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel submission: %v", err)
	}
	if got := issuer.PendingCount(); got != 6 {
		t.Fatalf("PendingCount() = %d, want 6", got)
	}
	seen := make(map[uint64]bool, 6)
	for i := 0; i < 6; i++ {
		csrID := fmt.Sprintf("csr-%d", i)
		request, ok := issuer.Request(csrID)
		if !ok || request.State != impl.RequestPending {
			t.Fatalf("Request(%s) = %+v/%v, want a pending request", csrID, request, ok)
		}
		if seen[request.Revision] {
			t.Fatalf("revision %d was handed out twice", request.Revision)
		}
		seen[request.Revision] = true
	}
	if got := issuer.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6 after six submissions", got)
	}
	if stats := issuer.Stats(); stats.Pending != 6 || stats.Submissions != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent submissions", stats)
	}
}
