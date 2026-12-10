package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-quota-raise-approval"
)

func testApprovalConfig() impl.ApprovalConfig {
	return impl.ApprovalConfig{
		PendingLimit:  8,
		MaxTenants:    8,
		MaxRequests:   32,
		CompactBudget: 4,
	}
}

func newApprovals(t *testing.T, cfg impl.ApprovalConfig) *impl.QuotaApprovals {
	t.Helper()
	ledger := impl.NewQuotaApprovals(cfg)
	if ledger == nil {
		t.Fatal("NewQuotaApprovals returned nil")
	}
	return ledger
}

func setQuota(t *testing.T, ledger *impl.QuotaApprovals, tenantID string, quota int) impl.QuotaState {
	t.Helper()
	state, err := ledger.SetQuota(tenantID, quota)
	if err != nil {
		t.Fatalf("SetQuota(%s, %d): %v", tenantID, quota, err)
	}
	return state
}

func submitRequest(t *testing.T, ledger *impl.QuotaApprovals, requestID, tenantID string, toQuota int) impl.SubmitReport {
	t.Helper()
	report, err := ledger.Submit(requestID, tenantID, toQuota)
	if err != nil {
		t.Fatalf("Submit(%s, %s, %d): %v", requestID, tenantID, toQuota, err)
	}
	return report
}

func approveRequest(t *testing.T, ledger *impl.QuotaApprovals, requestID string) impl.ApproveReport {
	t.Helper()
	report, err := ledger.Approve(requestID)
	if err != nil {
		t.Fatalf("Approve(%s): %v", requestID, err)
	}
	return report
}

func TestNewApprovalsStartsEmpty(t *testing.T) {
	cfg := testApprovalConfig()
	ledger := newApprovals(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := ledger.TenantCount(); got != 0 {
		t.Fatalf("TenantCount() = %d, want 0", got)
	}
	if got := ledger.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := ledger.RequestCount(); got != 0 {
		t.Fatalf("RequestCount() = %d, want 0", got)
	}
	if got := ledger.Tenants(); len(got) != 0 {
		t.Fatalf("Tenants() = %+v, want no tenants", got)
	}
	if got := ledger.Requests(); len(got) != 0 {
		t.Fatalf("Requests() = %+v, want no requests", got)
	}
	if got := ledger.PendingRequests(); len(got) != 0 {
		t.Fatalf("PendingRequests() = %+v, want no requests", got)
	}
	if got := ledger.ApprovalView(); len(got) != 0 {
		t.Fatalf("ApprovalView() = %+v, want no requests", got)
	}
	if _, ok := ledger.Quota("tenant-12"); ok {
		t.Fatal("Quota reported a tenant that was never configured")
	}
	if _, ok := ledger.Request("a1"); ok {
		t.Fatal("Request reported a request that was never submitted")
	}
	stats := ledger.Stats()
	if stats.Tenants != 0 || stats.Pending != 0 || stats.Approvals != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	audit, err := ledger.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Tenants != 0 || audit.Pending != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty ledger", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testApprovalConfig()
	ledger := newApprovals(t, cfg)
	wider := cfg
	wider.PendingLimit = 16
	wider.MaxTenants = 16
	wider.MaxRequests = 64
	wider.CompactBudget = 8
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	setQuota(t, ledger, "tenant-12", 8)
	if got := ledger.TenantCount(); got != 1 {
		t.Fatalf("TenantCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testApprovalConfig()
	ledger := newApprovals(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ApprovalConfig
	}{
		{"zero pending limit", impl.ApprovalConfig{PendingLimit: 0, MaxTenants: 4, MaxRequests: 8, CompactBudget: 2}},
		{"negative tenants", impl.ApprovalConfig{PendingLimit: 4, MaxTenants: -1, MaxRequests: 8, CompactBudget: 2}},
		{"zero requests", impl.ApprovalConfig{PendingLimit: 4, MaxTenants: 4, MaxRequests: 0, CompactBudget: 2}},
		{"zero compact budget", impl.ApprovalConfig{PendingLimit: 4, MaxTenants: 4, MaxRequests: 8, CompactBudget: 0}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestSubmitPendingRequest(t *testing.T) {
	ledger := newApprovals(t, testApprovalConfig())
	quota := setQuota(t, ledger, "tenant-12", 8)
	if quota.TenantID != "tenant-12" || quota.Quota != 8 || quota.Version != 1 || quota.Revision != 1 {
		t.Fatalf("SetQuota = %+v, want tenant-12 at quota 8 version 1", quota)
	}
	report := submitRequest(t, ledger, "a1", "tenant-12", 16)
	if report.Request.RequestID != "a1" || report.Request.FromQuota != 8 || report.Request.ToQuota != 16 || report.Request.BaseVersion != 1 {
		t.Fatalf("Submit = %+v, want a request from 8 to 16 based on version 1", report)
	}
	if report.Request.State != impl.ApprovalPending || report.Request.Revision != 2 || report.Pending != 1 || report.Generation != 3 {
		t.Fatalf("Submit = %+v, want one pending request at revision 2", report)
	}
	stored, ok := ledger.Request("a1")
	if !ok || stored.State != impl.ApprovalPending || stored.ToQuota != 16 {
		t.Fatalf("Request(a1) = %+v/%v, want the pending request", stored, ok)
	}
	if got := ledger.PendingRequests(); len(got) != 1 || got[0].RequestID != "a1" {
		t.Fatalf("PendingRequests() = %+v, want a1", got)
	}
	current, ok := ledger.Quota("tenant-12")
	if !ok || current.Quota != 8 || current.Version != 1 {
		t.Fatalf("Quota(tenant-12) = %+v/%v, want the unchanged quota", current, ok)
	}
	stats := ledger.Stats()
	if stats.Tenants != 1 || stats.Pending != 1 || stats.Submissions != 1 {
		t.Fatalf("Stats() = %+v, want one pending submission", stats)
	}
}

func TestApprovePendingRequest(t *testing.T) {
	ledger := newApprovals(t, testApprovalConfig())
	setQuota(t, ledger, "tenant-12", 8)
	submitRequest(t, ledger, "a1", "tenant-12", 16)
	report := approveRequest(t, ledger, "a1")
	if report.RequestID != "a1" || report.FromQuota != 8 || report.ToQuota != 16 || report.QuotaVersion != 2 || report.Revision != 3 {
		t.Fatalf("Approve = %+v, want the quota moved to 16 at version 2", report)
	}
	current, ok := ledger.Quota("tenant-12")
	if !ok || current.Quota != 16 || current.Version != 2 {
		t.Fatalf("Quota(tenant-12) = %+v/%v, want quota 16 at version 2", current, ok)
	}
	stored, ok := ledger.Request("a1")
	if !ok || stored.State != impl.ApprovalApproved {
		t.Fatalf("Request(a1) = %+v/%v, want an approved request", stored, ok)
	}
	if got := ledger.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if _, err := ledger.Approve("a1"); !errors.Is(err, impl.ErrRequestState) {
		t.Fatalf("repeated Approve = %v, want ErrRequestState", err)
	}
	stats := ledger.Stats()
	if stats.Approvals != 1 || stats.Approved != 1 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want one approved request", stats)
	}
}

func TestSetQuotaAdvancesVersion(t *testing.T) {
	ledger := newApprovals(t, testApprovalConfig())
	first := setQuota(t, ledger, "tenant-12", 8)
	second := setQuota(t, ledger, "tenant-12", 16)
	if first.Version != 1 || second.Version != 2 || second.Quota != 16 {
		t.Fatalf("SetQuota versions = %d then %d, want 1 then 2", first.Version, second.Version)
	}
	if _, err := ledger.SetQuota("tenant-12", 16); !errors.Is(err, impl.ErrQuotaUnchanged) {
		t.Fatalf("SetQuota with the same quota = %v, want ErrQuotaUnchanged", err)
	}
	if got := ledger.TenantCount(); got != 1 {
		t.Fatalf("TenantCount() = %d, want 1", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want one rejection at revision 2", stats)
	}
}

func TestWithdrawReleasesPendingSlot(t *testing.T) {
	cfg := testApprovalConfig()
	cfg.PendingLimit = 1
	ledger := newApprovals(t, cfg)
	setQuota(t, ledger, "tenant-12", 8)
	submitRequest(t, ledger, "a1", "tenant-12", 16)
	if _, err := ledger.Submit("a2", "tenant-12", 20); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("Submit at the pending ceiling = %v, want ErrPendingLimit", err)
	}
	if err := ledger.Withdraw("a1"); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	stored, ok := ledger.Request("a1")
	if !ok || stored.State != impl.ApprovalWithdrawn {
		t.Fatalf("Request(a1) = %+v/%v, want a withdrawn request", stored, ok)
	}
	submitRequest(t, ledger, "a2", "tenant-12", 20)
	if got := ledger.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want the new request", got)
	}
	stats := ledger.Stats()
	if stats.Withdrawn != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one withdrawal and one rejection", stats)
	}
}

func TestSubmitRejectsInvalidRequest(t *testing.T) {
	ledger := newApprovals(t, testApprovalConfig())
	if _, err := ledger.Submit("", "tenant-12", 16); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Submit with an empty request identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Submit("a1", "tenant-9", 16); !errors.Is(err, impl.ErrTenantMissing) {
		t.Fatalf("Submit for an unknown tenant = %v, want ErrTenantMissing", err)
	}
	setQuota(t, ledger, "tenant-12", 8)
	if _, err := ledger.Submit("a1", "tenant-12", 8); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Submit without raising the quota = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Submit("a1", "tenant-12", 4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Submit with a lower quota = %v, want ErrInvalidArgument", err)
	}
	if got := ledger.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", stats.Rejected)
	}
}

func TestSubmitRejectsDuplicateRequest(t *testing.T) {
	ledger := newApprovals(t, testApprovalConfig())
	setQuota(t, ledger, "tenant-12", 8)
	submitRequest(t, ledger, "a1", "tenant-12", 16)
	if _, err := ledger.Submit("a1", "tenant-12", 20); !errors.Is(err, impl.ErrRequestExists) {
		t.Fatalf("repeated Submit = %v, want ErrRequestExists", err)
	}
	if got := ledger.RequestCount(); got != 1 {
		t.Fatalf("RequestCount() = %d, want 1", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 1 || stats.Submissions != 1 {
		t.Fatalf("Stats() = %+v, want one submission and one rejection", stats)
	}
}

func TestCommitApproveRejectsUnknownTicket(t *testing.T) {
	ledger := newApprovals(t, testApprovalConfig())
	setQuota(t, ledger, "tenant-12", 8)
	submitRequest(t, ledger, "a1", "tenant-12", 16)
	if _, err := ledger.CommitApprove(impl.ApproveTicket{Sequence: 99, RequestID: "a1", TenantID: "tenant-12", BaseVersion: 1, FromQuota: 8, ToQuota: 16}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitApprove with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	current, ok := ledger.Quota("tenant-12")
	if !ok || current.Quota != 8 || current.Version != 1 {
		t.Fatalf("Quota(tenant-12) = %+v/%v, want the quota untouched", current, ok)
	}
	if got := ledger.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want the request still pending", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 1 || stats.Approvals != 0 {
		t.Fatalf("Stats() = %+v, want one rejection", stats)
	}
}

func TestPendingLimitQuota(t *testing.T) {
	cfg := testApprovalConfig()
	cfg.PendingLimit = 2
	ledger := newApprovals(t, cfg)
	setQuota(t, ledger, "tenant-12", 8)
	submitRequest(t, ledger, "a1", "tenant-12", 16)
	submitRequest(t, ledger, "a2", "tenant-12", 20)
	if _, err := ledger.Submit("a3", "tenant-12", 24); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("Submit beyond the pending ceiling = %v, want ErrPendingLimit", err)
	}
	if err := ledger.Reject("a1"); err != nil {
		t.Fatalf("Reject: %v", err)
	}
	submitRequest(t, ledger, "a3", "tenant-12", 24)
	if got := ledger.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() = %d, want two pending requests", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 1 || stats.Rejections != 1 || stats.Rejected == 0 {
		t.Fatalf("Stats() = %+v, want one rejection", stats)
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testApprovalConfig()
	cfg.CompactBudget = 2
	ledger := newApprovals(t, cfg)
	setQuota(t, ledger, "tenant-12", 8)
	submitRequest(t, ledger, "a1", "tenant-12", 16)
	submitRequest(t, ledger, "a2", "tenant-12", 20)
	submitRequest(t, ledger, "a3", "tenant-12", 24)
	approveRequest(t, ledger, "a1")
	if err := ledger.Reject("a2"); err != nil {
		t.Fatalf("Reject: %v", err)
	}
	if err := ledger.Withdraw("a3"); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	first, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.Remaining != 1 || first.BudgetLeft != 0 {
		t.Fatalf("first Compact = %+v, want two of three decided requests dropped", first)
	}
	if got := ledger.RequestCount(); got != 1 {
		t.Fatalf("RequestCount() = %d, want 1 after the first compaction", got)
	}
	second, err := ledger.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if second.Dropped != 1 || second.Remaining != 0 {
		t.Fatalf("second Compact = %+v, want the last decided request dropped", second)
	}
	if second.Generation <= first.Generation {
		t.Fatalf("Compact generations = %d then %d, want the second pass to advance", first.Generation, second.Generation)
	}
	empty, err := ledger.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.BudgetLeft != cfg.CompactBudget || empty.Generation != second.Generation {
		t.Fatalf("empty Compact = %+v, want no change", empty)
	}
	current, ok := ledger.Quota("tenant-12")
	if !ok || current.Quota != 16 || current.Version != 2 {
		t.Fatalf("Quota(tenant-12) = %+v/%v, want the approved quota preserved", current, ok)
	}
}

func TestSnapshotRoundTripKeepsApprovals(t *testing.T) {
	cfg := testApprovalConfig()
	ledger := newApprovals(t, cfg)
	setQuota(t, ledger, "tenant-12", 8)
	submitRequest(t, ledger, "a1", "tenant-12", 16)
	submitRequest(t, ledger, "a2", "tenant-12", 20)
	if err := ledger.Reject("a2"); err != nil {
		t.Fatalf("Reject: %v", err)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewQuotaApprovals(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.TenantCount(); got != 1 {
		t.Fatalf("TenantCount() after restore = %d, want 1", got)
	}
	current, ok := fresh.Quota("tenant-12")
	if !ok || current.Quota != 8 || current.Version != 1 {
		t.Fatalf("Quota(tenant-12) after restore = %+v/%v, want quota 8 at version 1", current, ok)
	}
	stored, ok := fresh.Request("a1")
	if !ok || stored.State != impl.ApprovalPending {
		t.Fatalf("Request(a1) after restore = %+v/%v, want the pending request", stored, ok)
	}
	if _, ok := fresh.Request("a2"); !ok {
		t.Fatal("Request(a2) missing after restore")
	}
	report := approveRequest(t, fresh, "a1")
	if report.QuotaVersion != 2 || report.ToQuota != 16 {
		t.Fatalf("Approve after restore = %+v, want quota 16 at version 2", report)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testApprovalConfig()
	ledger := newApprovals(t, cfg)
	setQuota(t, ledger, "tenant-12", 8)
	submitRequest(t, ledger, "a1", "tenant-12", 16)
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-approval-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := ledger.TenantCount(); got != 1 {
			t.Fatalf("TenantCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := ledger.RequestCount(); got != 1 {
			t.Fatalf("RequestCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := ledger.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
	}
	submitRequest(t, ledger, "a2", "tenant-12", 20)
	if got := ledger.RequestCount(); got != 2 {
		t.Fatalf("RequestCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelRequestsSeparateTenants(t *testing.T) {
	cfg := testApprovalConfig()
	cfg.MaxTenants = 16
	cfg.MaxRequests = 32
	ledger := newApprovals(t, cfg)
	const tenants = 6
	for i := 0; i < tenants; i++ {
		setQuota(t, ledger, fmt.Sprintf("tenant-%d", i), 8)
	}
	var wg sync.WaitGroup
	failures := make(chan error, tenants)
	for i := 0; i < tenants; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			requestID := fmt.Sprintf("a%d", index)
			tenantID := fmt.Sprintf("tenant-%d", index)
			if _, err := ledger.Submit(requestID, tenantID, 16); err != nil {
				failures <- fmt.Errorf("Submit(%s, %s): %w", requestID, tenantID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel submit: %v", err)
	}
	if got := ledger.RequestCount(); got != tenants {
		t.Fatalf("RequestCount() = %d, want %d", got, tenants)
	}
	if got := ledger.PendingCount(); got != tenants {
		t.Fatalf("PendingCount() = %d, want %d", got, tenants)
	}
	for i := 0; i < tenants; i++ {
		requestID := fmt.Sprintf("a%d", i)
		tenantID := fmt.Sprintf("tenant-%d", i)
		stored, ok := ledger.Request(requestID)
		if !ok || stored.TenantID != tenantID || stored.FromQuota != 8 || stored.ToQuota != 16 {
			t.Fatalf("Request(%s) = %+v/%v, want a request for %s", requestID, stored, ok, tenantID)
		}
	}
	stats := ledger.Stats()
	if stats.Tenants != tenants || stats.Pending != tenants || stats.Submissions != tenants {
		t.Fatalf("Stats() = %+v, want %d pending submissions", stats, tenants)
	}
	if got := ledger.Generation(); got != 1+2*tenants {
		t.Fatalf("Generation() = %d, want %d", got, 1+2*tenants)
	}
}
