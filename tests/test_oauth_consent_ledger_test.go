package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-oauth-consent-ledger"
)

func testConsentConfig() impl.OAuthConsentConfig {
	return impl.OAuthConsentConfig{
		MaxClients:   64,
		MaxRequests:  128,
		MaxConsents:  128,
		MaxPerClient: 8,
		MaxPerUser:   8,
		MaxScopes:    8,
		AuditBudget:  4,
	}
}

func newConsentLedger(t *testing.T) *impl.OAuthConsentLedger {
	t.Helper()
	return impl.NewOAuthConsentLedger(testConsentConfig())
}

func sameScopes(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func sameConsent(got, want impl.Consent) bool {
	return got.ConsentID == want.ConsentID &&
		got.RequestID == want.RequestID &&
		got.ClientID == want.ClientID &&
		got.UserID == want.UserID &&
		got.Status == want.Status &&
		got.Version == want.Version &&
		got.Sequence == want.Sequence &&
		got.Generation == want.Generation &&
		sameScopes(got.Scopes, want.Scopes)
}

func registerOAuthClient(t *testing.T, ledger *impl.OAuthConsentLedger, spec impl.ClientSpec) impl.Client {
	t.Helper()
	client, err := ledger.RegisterClient(spec)
	if err != nil {
		t.Fatalf("RegisterClient(%s): %v", spec.ClientID, err)
	}
	return client
}

func requestConsent(t *testing.T, ledger *impl.OAuthConsentLedger, spec impl.ConsentRequestSpec) impl.RequestReport {
	t.Helper()
	report, err := ledger.RequestConsent(spec)
	if err != nil {
		t.Fatalf("RequestConsent(%s): %v", spec.RequestID, err)
	}
	return report
}

func approveRequest(t *testing.T, ledger *impl.OAuthConsentLedger, requestID string) impl.ConsentReport {
	t.Helper()
	report, err := ledger.Approve(requestID)
	if err != nil {
		t.Fatalf("Approve(%s): %v", requestID, err)
	}
	return report
}

func denyRequest(t *testing.T, ledger *impl.OAuthConsentLedger, requestID string) impl.ConsentRequest {
	t.Helper()
	request, err := ledger.Deny(requestID)
	if err != nil {
		t.Fatalf("Deny(%s): %v", requestID, err)
	}
	return request
}

func revokeConsent(t *testing.T, ledger *impl.OAuthConsentLedger, consentID string) impl.Consent {
	t.Helper()
	consent, err := ledger.Revoke(consentID)
	if err != nil {
		t.Fatalf("Revoke(%s): %v", consentID, err)
	}
	return consent
}

func amendConsent(t *testing.T, ledger *impl.OAuthConsentLedger, consentID string, scopes []string) impl.Consent {
	t.Helper()
	consent, err := ledger.AmendConsent(consentID, scopes)
	if err != nil {
		t.Fatalf("AmendConsent(%s): %v", consentID, err)
	}
	return consent
}

func TestNewConsentLedgerReportsEmptyState(t *testing.T) {
	ledger := newConsentLedger(t)
	if got := ledger.Config(); got != testConsentConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testConsentConfig())
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.ClientCount(); got != 0 {
		t.Fatalf("ClientCount() = %d, want 0", got)
	}
	if got := ledger.Clients(); len(got) != 0 {
		t.Fatalf("Clients() = %+v, want no client", got)
	}
	if _, ok := ledger.Client("c1"); ok {
		t.Fatal("Client(c1) reported a client that was never registered")
	}
	if _, ok := ledger.Request("r1"); ok {
		t.Fatal("Request(r1) reported a request that was never opened")
	}
	if got := ledger.ConsentCount(); got != 0 {
		t.Fatalf("ConsentCount() = %d, want 0", got)
	}
	if got := ledger.Consents(); len(got) != 0 {
		t.Fatalf("Consents() = %+v, want no consent", got)
	}
	if _, ok := ledger.Consent("g1"); ok {
		t.Fatal("Consent(g1) reported a consent that was never granted")
	}
	if _, ok := ledger.ConsentFor("c1", "u1"); ok {
		t.Fatal("ConsentFor(c1, u1) reported a consent that was never granted")
	}
	if got := ledger.ClientConsents("c1", 5); len(got) != 0 {
		t.Fatalf("ClientConsents(c1, 5) = %+v, want no consent", got)
	}
	if got := ledger.UserConsents("u1"); len(got) != 0 {
		t.Fatalf("UserConsents(u1) = %+v, want no consent", got)
	}
	if got := ledger.UserConsentCount("u1"); got != 0 {
		t.Fatalf("UserConsentCount(u1) = %d, want 0", got)
	}
	if got := ledger.ActiveConsentCount("u1"); got != 0 {
		t.Fatalf("ActiveConsentCount(u1) = %d, want 0", got)
	}
	if got := ledger.ScopeUsage("profile"); got != 0 {
		t.Fatalf("ScopeUsage(profile) = %d, want 0", got)
	}
	if _, ok := ledger.ClientSummary("c1"); ok {
		t.Fatal("ClientSummary(c1) reported a client without requests")
	}
	if got := ledger.LastAudit(); got != (impl.AuditReport{}) {
		t.Fatalf("LastAudit() = %+v, want a zero report", got)
	}
	stats := ledger.Stats()
	if stats.Clients != 0 || stats.Requests != 0 || stats.Pending != 0 || stats.Approved != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Denied != 0 || stats.Consents != 0 || stats.Active != 0 || stats.Revoked != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Registered != 0 || stats.Requested != 0 || stats.Approvals != 0 || stats.Denials != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	client := registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	wantClient := impl.Client{ClientID: "c1", ScopeLimit: 3, Version: 1, Sequence: 1, Generation: 1}
	if client != wantClient {
		t.Fatalf("RegisterClient(c1) = %+v, want %+v", client, wantClient)
	}
	if got := ledger.ClientCount(); got != 1 {
		t.Fatalf("ClientCount() = %d, want 1", got)
	}
	if got := ledger.Clients(); len(got) != 1 || got[0] != wantClient {
		t.Fatalf("Clients() = %+v, want the registered client", got)
	}
	summary, ok := ledger.ClientSummary("c1")
	if !ok {
		t.Fatal("ClientSummary(c1) did not report the registered client")
	}
	wantSummary := impl.ClientSummary{ClientID: "c1", Generation: 1}
	if summary != wantSummary {
		t.Fatalf("ClientSummary(c1) = %+v, want %+v", summary, wantSummary)
	}
}

func TestConfigureConsentLedgerBoundsTakeEffect(t *testing.T) {
	ledger := newConsentLedger(t)
	tight := testConsentConfig()
	tight.MaxClients = 2
	tight.MaxRequests = 10
	tight.MaxConsents = 4
	tight.MaxPerClient = 2
	tight.MaxPerUser = 1
	tight.MaxScopes = 2
	tight.AuditBudget = 1
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 2})
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c2", ScopeLimit: 2})
	if _, err := ledger.RegisterClient(impl.ClientSpec{ClientID: "c3", ScopeLimit: 2}); !errors.Is(err, impl.ErrClientLimit) {
		t.Fatalf("RegisterClient past the client limit = %v, want ErrClientLimit", err)
	}
	first := requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
	})
	wantFirst := impl.RequestReport{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
		Status: impl.RequestPending, ClientRequests: 1, Generation: 2,
	}
	if first.RequestID != wantFirst.RequestID || first.Status != wantFirst.Status {
		t.Fatalf("RequestConsent(r1) = %+v, want %+v", first, wantFirst)
	}
	if !sameScopes(first.Scopes, wantFirst.Scopes) || first.ClientRequests != 1 || first.Generation != 2 {
		t.Fatalf("RequestConsent(r1) = %+v, want %+v", first, wantFirst)
	}
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r2", ClientID: "c1", UserID: "u2", Scopes: []string{"email"},
	})
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r3", ClientID: "c1", UserID: "u3", Scopes: []string{"profile"},
	}); !errors.Is(err, impl.ErrClientLimit) {
		t.Fatalf("RequestConsent past the client limit = %v, want ErrClientLimit", err)
	}
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r4", ClientID: "c2", UserID: "u1", Scopes: []string{"profile"},
	})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r5", ClientID: "c2", UserID: "u2", Scopes: []string{"email"},
	})
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r6", ClientID: "c2", UserID: "u3", Scopes: []string{"profile"},
	}); !errors.Is(err, impl.ErrClientLimit) {
		t.Fatalf("RequestConsent past the client limit = %v, want ErrClientLimit", err)
	}
	firstApproval := approveRequest(t, ledger, "r1")
	if firstApproval.Active != 1 || firstApproval.Generation != 2 {
		t.Fatalf("Approve(r1) = %+v, want one active consent at generation 2", firstApproval)
	}
	approveRequest(t, ledger, "r2")
	if _, err := ledger.Approve("r4"); !errors.Is(err, impl.ErrUserLimit) {
		t.Fatalf("Approve(r4) past the user limit = %v, want ErrUserLimit", err)
	}
	denyRequest(t, ledger, "r5")
	stats := ledger.Stats()
	if stats.Clients != 2 || stats.Requests != 4 || stats.Pending != 1 || stats.Approved != 2 {
		t.Fatalf("Stats() = %+v, want two clients, four requests and two approvals", stats)
	}
	if stats.Denied != 1 || stats.Consents != 2 || stats.Active != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one denial, two consents and four rejections", stats)
	}
	wide := testConsentConfig()
	if err := ledger.Configure(wide); err != nil {
		t.Fatalf("Configure(wide): %v", err)
	}
	if got := ledger.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second reconfiguration", got)
	}
	continued := approveRequest(t, ledger, "r4")
	if continued.Active != 2 || continued.Generation != 3 {
		t.Fatalf("Approve(r4) = %+v, want two active consents at generation 3", continued)
	}
	if _, ok := ledger.ConsentFor("c2", "u1"); !ok {
		t.Fatal("ConsentFor(c2, u1) did not report the consent approved after reconfiguration")
	}
	if got := ledger.Stats().Consents; got != 3 {
		t.Fatalf("Stats().Consents = %d, want 3", got)
	}
}

func TestConfigureConsentLedgerRejectsInvalidBounds(t *testing.T) {
	ledger := newConsentLedger(t)
	base := ledger.Config()
	invalid := []impl.OAuthConsentConfig{
		{MaxClients: 0, MaxRequests: 128, MaxConsents: 128, MaxPerClient: 8, MaxPerUser: 8, MaxScopes: 8, AuditBudget: 4},
		{MaxClients: 64, MaxRequests: 0, MaxConsents: 128, MaxPerClient: 8, MaxPerUser: 8, MaxScopes: 8, AuditBudget: 4},
		{MaxClients: 64, MaxRequests: 128, MaxConsents: 0, MaxPerClient: 8, MaxPerUser: 8, MaxScopes: 8, AuditBudget: 4},
		{MaxClients: 64, MaxRequests: 128, MaxConsents: 128, MaxPerClient: 0, MaxPerUser: 8, MaxScopes: 8, AuditBudget: 4},
		{MaxClients: 64, MaxRequests: 128, MaxConsents: 128, MaxPerClient: 8, MaxPerUser: 0, MaxScopes: 8, AuditBudget: 4},
		{MaxClients: 64, MaxRequests: 128, MaxConsents: 128, MaxPerClient: 8, MaxPerUser: 8, MaxScopes: 0, AuditBudget: 4},
		{MaxClients: 64, MaxRequests: 128, MaxConsents: 128, MaxPerClient: 8, MaxPerUser: 8, MaxScopes: 8, AuditBudget: 0},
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
	if got := ledger.Stats().Generation; got != 1 {
		t.Fatalf("Stats().Generation after rejected bounds = %d, want 1", got)
	}
}

func TestRegisterClientDefinesScopeLimit(t *testing.T) {
	ledger := newConsentLedger(t)
	client := registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	wantClient := impl.Client{ClientID: "c1", ScopeLimit: 3, Version: 1, Sequence: 1, Generation: 1}
	if client != wantClient {
		t.Fatalf("RegisterClient(c1) = %+v, want %+v", client, wantClient)
	}
	if _, err := ledger.RegisterClient(impl.ClientSpec{ClientID: "c1", ScopeLimit: 3}); !errors.Is(err, impl.ErrClientExists) {
		t.Fatalf("duplicate RegisterClient(c1) = %v, want ErrClientExists", err)
	}
	invalid := []impl.ClientSpec{
		{ClientID: "", ScopeLimit: 3},
		{ClientID: "c2", ScopeLimit: 0},
		{ClientID: "c3", ScopeLimit: 9},
	}
	for i, spec := range invalid {
		if _, err := ledger.RegisterClient(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterClient(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	revised, err := ledger.ReviseClient("c1", 2)
	if err != nil {
		t.Fatalf("ReviseClient(c1): %v", err)
	}
	wantRevised := impl.Client{ClientID: "c1", ScopeLimit: 2, Version: 2, Sequence: 2, Generation: 1}
	if revised != wantRevised {
		t.Fatalf("ReviseClient(c1) = %+v, want %+v", revised, wantRevised)
	}
	if _, err := ledger.ReviseClient("ghost", 2); !errors.Is(err, impl.ErrClientMissing) {
		t.Fatalf("ReviseClient of an unknown client = %v, want ErrClientMissing", err)
	}
	if _, err := ledger.ReviseClient("c1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReviseClient with a zero scope limit = %v, want ErrInvalidArgument", err)
	}
	stored, ok := ledger.Client("c1")
	if !ok || stored != wantRevised {
		t.Fatalf("Client(c1) = %+v/%v, want the revised client", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Registered != 1 || stats.Revised != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one client, one revision and six rejections", stats)
	}
}

func TestRequestConsentValidatesSpec(t *testing.T) {
	ledger := newConsentLedger(t)
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	report := requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile", "email"},
	})
	if report.RequestID != "r1" || report.ClientID != "c1" || report.UserID != "u1" {
		t.Fatalf("RequestConsent(r1) = %+v, want the requested identities", report)
	}
	if !sameScopes(report.Scopes, []string{"profile", "email"}) {
		t.Fatalf("RequestConsent(r1) scopes = %+v, want profile then email", report.Scopes)
	}
	if report.Status != impl.RequestPending || report.ClientRequests != 1 || report.Generation != 1 {
		t.Fatalf("RequestConsent(r1) = %+v, want a pending first request", report)
	}
	request, ok := ledger.Request("r1")
	if !ok {
		t.Fatal("Request(r1) did not report the opened request")
	}
	wantRequest := impl.ConsentRequest{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile", "email"},
		Status: impl.RequestPending, Sequence: 2, Generation: 1,
	}
	if request.RequestID != wantRequest.RequestID || request.Status != wantRequest.Status || request.Sequence != 2 {
		t.Fatalf("Request(r1) = %+v, want %+v", request, wantRequest)
	}
	if !sameScopes(request.Scopes, wantRequest.Scopes) {
		t.Fatalf("Request(r1) scopes = %+v, want %+v", request.Scopes, wantRequest.Scopes)
	}
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u2", Scopes: []string{"profile"},
	}); !errors.Is(err, impl.ErrRequestExists) {
		t.Fatalf("duplicate RequestConsent(r1) = %v, want ErrRequestExists", err)
	}
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r2", ClientID: "ghost", UserID: "u1", Scopes: []string{"profile"},
	}); !errors.Is(err, impl.ErrClientMissing) {
		t.Fatalf("RequestConsent for an unknown client = %v, want ErrClientMissing", err)
	}
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r3", ClientID: "c1", UserID: "", Scopes: []string{"profile"},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RequestConsent with an empty user = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r4", ClientID: "c1", UserID: "u1", Scopes: nil,
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RequestConsent without scopes = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r5", ClientID: "c1", UserID: "u1", Scopes: []string{"a", "b", "c", "d"},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RequestConsent beyond the client scope limit = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r6", ClientID: "c1", UserID: "u1", Scopes: []string{"profile", "profile"},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RequestConsent with a repeated scope = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r7", ClientID: "c1", UserID: "u1", Scopes: []string{"profile", ""},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RequestConsent with an empty scope = %v, want ErrInvalidArgument", err)
	}
	second := requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r2", ClientID: "c1", UserID: "u2", Scopes: []string{"email"},
	})
	if second.ClientRequests != 2 {
		t.Fatalf("RequestConsent(r2) = %+v, want two client requests", second)
	}
	secondRequest, ok := ledger.Request("r2")
	if !ok || secondRequest.Sequence != 3 {
		t.Fatalf("Request(r2) = %+v/%v, want sequence 3", secondRequest, ok)
	}
	stats := ledger.Stats()
	if stats.Requests != 2 || stats.Pending != 2 || stats.Requested != 2 || stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want two requests and seven rejections", stats)
	}
	summary, ok := ledger.ClientSummary("c1")
	if !ok {
		t.Fatal("ClientSummary(c1) did not report the client")
	}
	wantSummary := impl.ClientSummary{ClientID: "c1", Requests: 2, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("ClientSummary(c1) = %+v, want %+v", summary, wantSummary)
	}
}

func TestApproveGrantsConsentOnce(t *testing.T) {
	ledger := newConsentLedger(t)
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile", "email"},
	})
	report := approveRequest(t, ledger, "r1")
	if report.ConsentID == "" {
		t.Fatal("Approve(r1) reported an empty consent identifier")
	}
	if report.RequestID != "r1" || report.ClientID != "c1" || report.UserID != "u1" {
		t.Fatalf("Approve(r1) = %+v, want the request identities", report)
	}
	if !sameScopes(report.Scopes, []string{"profile", "email"}) {
		t.Fatalf("Approve(r1) scopes = %+v, want profile then email", report.Scopes)
	}
	if report.Active != 1 || report.Generation != 1 {
		t.Fatalf("Approve(r1) = %+v, want the first active consent", report)
	}
	stored, ok := ledger.Consent(report.ConsentID)
	if !ok {
		t.Fatal("Consent did not report the granted consent")
	}
	wantStored := impl.Consent{
		ConsentID: report.ConsentID, RequestID: "r1", ClientID: "c1", UserID: "u1",
		Status: impl.ConsentActive, Version: 1, Sequence: 3, Generation: 1,
	}
	if stored.ConsentID != wantStored.ConsentID || stored.Status != wantStored.Status ||
		stored.Version != 1 || stored.Sequence != 3 {
		t.Fatalf("Consent = %+v, want %+v", stored, wantStored)
	}
	if !sameScopes(stored.Scopes, []string{"profile", "email"}) {
		t.Fatalf("Consent scopes = %+v, want profile then email", stored.Scopes)
	}
	request, ok := ledger.Request("r1")
	if !ok || request.Status != impl.RequestApproved || request.Sequence != 3 {
		t.Fatalf("Request(r1) after approval = %+v/%v, want approved at sequence 3", request, ok)
	}
	if _, err := ledger.Approve("r1"); !errors.Is(err, impl.ErrRequestState) {
		t.Fatalf("repeated Approve(r1) = %v, want ErrRequestState", err)
	}
	active, ok := ledger.ConsentFor("c1", "u1")
	if !ok || !sameConsent(active, stored) {
		t.Fatalf("ConsentFor(c1, u1) = %+v/%v, want the active consent", active, ok)
	}
	clientConsents := ledger.ClientConsents("c1", 5)
	if len(clientConsents) != 1 || !sameConsent(clientConsents[0], stored) {
		t.Fatalf("ClientConsents(c1, 5) = %+v, want the granted consent", clientConsents)
	}
	if got := ledger.ClientConsents("c1", 0); len(got) != 0 {
		t.Fatalf("ClientConsents(c1, 0) = %+v, want no consent", got)
	}
	if got := ledger.UserConsents("u1"); len(got) != 1 || !sameConsent(got[0], stored) {
		t.Fatalf("UserConsents(u1) = %+v, want the granted consent", got)
	}
	if got := ledger.UserConsentCount("u1"); got != 1 {
		t.Fatalf("UserConsentCount(u1) = %d, want 1", got)
	}
	if got := ledger.ActiveConsentCount("u1"); got != 1 {
		t.Fatalf("ActiveConsentCount(u1) = %d, want 1", got)
	}
	if got := ledger.ScopeUsage("profile"); got != 1 {
		t.Fatalf("ScopeUsage(profile) = %d, want 1", got)
	}
	if got := ledger.ScopeUsage("email"); got != 1 {
		t.Fatalf("ScopeUsage(email) = %d, want 1", got)
	}
	if got := ledger.ScopeUsage("openid"); got != 0 {
		t.Fatalf("ScopeUsage(openid) = %d, want 0", got)
	}
	summary, ok := ledger.ClientSummary("c1")
	if !ok {
		t.Fatal("ClientSummary(c1) did not report the client")
	}
	wantSummary := impl.ClientSummary{
		ClientID: "c1", Requests: 1, Approved: 1, Consents: 1, Active: 1, Generation: 1,
	}
	if summary != wantSummary {
		t.Fatalf("ClientSummary(c1) = %+v, want %+v", summary, wantSummary)
	}
	stats := ledger.Stats()
	if stats.Clients != 1 || stats.Requests != 1 || stats.Approved != 1 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want one approved request", stats)
	}
	if stats.Consents != 1 || stats.Active != 1 || stats.Approvals != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one active consent and one rejection", stats)
	}
	if got := ledger.ConsentCount(); got != 1 {
		t.Fatalf("ConsentCount() = %d, want 1", got)
	}
}

func TestDenyRequestLeavesNoConsent(t *testing.T) {
	ledger := newConsentLedger(t)
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
	})
	denied := denyRequest(t, ledger, "r1")
	if denied.Status != impl.RequestDenied || denied.Sequence != 3 {
		t.Fatalf("Deny(r1) = %+v, want denied at sequence 3", denied)
	}
	request, ok := ledger.Request("r1")
	if !ok || request.Status != impl.RequestDenied {
		t.Fatalf("Request(r1) after denial = %+v/%v, want denied", request, ok)
	}
	if got := ledger.ConsentCount(); got != 0 {
		t.Fatalf("ConsentCount() after denial = %d, want 0", got)
	}
	if _, ok := ledger.ConsentFor("c1", "u1"); ok {
		t.Fatal("ConsentFor(c1, u1) reported a consent after denial")
	}
	if _, err := ledger.Approve("r1"); !errors.Is(err, impl.ErrRequestState) {
		t.Fatalf("Approve of a denied request = %v, want ErrRequestState", err)
	}
	if _, err := ledger.Deny("r1"); !errors.Is(err, impl.ErrRequestState) {
		t.Fatalf("repeated Deny(r1) = %v, want ErrRequestState", err)
	}
	if _, err := ledger.Deny("ghost"); !errors.Is(err, impl.ErrRequestMissing) {
		t.Fatalf("Deny of an unknown request = %v, want ErrRequestMissing", err)
	}
	summary, ok := ledger.ClientSummary("c1")
	if !ok {
		t.Fatal("ClientSummary(c1) did not report the client")
	}
	wantSummary := impl.ClientSummary{ClientID: "c1", Requests: 1, Denied: 1, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("ClientSummary(c1) = %+v, want %+v", summary, wantSummary)
	}
	stats := ledger.Stats()
	if stats.Denied != 1 || stats.Denials != 1 || stats.Pending != 0 || stats.Approved != 0 {
		t.Fatalf("Stats() = %+v, want one denial", stats)
	}
	if stats.Rejected != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", stats.Rejected)
	}
}

func TestRevokeConsentStopsUsage(t *testing.T) {
	ledger := newConsentLedger(t)
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
	})
	granted := approveRequest(t, ledger, "r1")
	revoked := revokeConsent(t, ledger, granted.ConsentID)
	if revoked.Status != impl.ConsentRevoked || revoked.Sequence != 4 || revoked.Version != 1 {
		t.Fatalf("Revoke = %+v, want revoked at sequence 4 with version 1", revoked)
	}
	if got := ledger.ActiveConsentCount("u1"); got != 0 {
		t.Fatalf("ActiveConsentCount(u1) = %d, want 0", got)
	}
	if got := ledger.UserConsentCount("u1"); got != 1 {
		t.Fatalf("UserConsentCount(u1) = %d, want 1", got)
	}
	if _, ok := ledger.ConsentFor("c1", "u1"); ok {
		t.Fatal("ConsentFor(c1, u1) reported a revoked consent as active")
	}
	if got := ledger.ScopeUsage("profile"); got != 0 {
		t.Fatalf("ScopeUsage(profile) = %d, want 0", got)
	}
	if _, err := ledger.Revoke(granted.ConsentID); !errors.Is(err, impl.ErrConsentState) {
		t.Fatalf("repeated Revoke = %v, want ErrConsentState", err)
	}
	if _, err := ledger.Revoke("ghost"); !errors.Is(err, impl.ErrConsentMissing) {
		t.Fatalf("Revoke of an unknown consent = %v, want ErrConsentMissing", err)
	}
	if _, err := ledger.Approve("r1"); !errors.Is(err, impl.ErrRequestState) {
		t.Fatalf("Approve after revocation = %v, want ErrRequestState", err)
	}
	summary, ok := ledger.ClientSummary("c1")
	if !ok {
		t.Fatal("ClientSummary(c1) did not report the client")
	}
	wantSummary := impl.ClientSummary{
		ClientID: "c1", Requests: 1, Approved: 1, Consents: 1, Active: 0, Revoked: 1, Generation: 1,
	}
	if summary != wantSummary {
		t.Fatalf("ClientSummary(c1) = %+v, want %+v", summary, wantSummary)
	}
	stats := ledger.Stats()
	if stats.Consents != 1 || stats.Active != 0 || stats.Revoked != 1 || stats.Revocations != 1 {
		t.Fatalf("Stats() = %+v, want one revoked consent", stats)
	}
	if stats.Rejected != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", stats.Rejected)
	}
}

func TestAmendConsentReplacesScopes(t *testing.T) {
	ledger := newConsentLedger(t)
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
	})
	granted := approveRequest(t, ledger, "r1")
	amended := amendConsent(t, ledger, granted.ConsentID, []string{"profile", "email"})
	if amended.Version != 2 || amended.Sequence != 4 || amended.Status != impl.ConsentActive {
		t.Fatalf("AmendConsent = %+v, want version 2 at sequence 4", amended)
	}
	if !sameScopes(amended.Scopes, []string{"profile", "email"}) {
		t.Fatalf("AmendConsent scopes = %+v, want profile then email", amended.Scopes)
	}
	if got := ledger.ScopeUsage("email"); got != 1 {
		t.Fatalf("ScopeUsage(email) = %d, want 1", got)
	}
	narrowed := amendConsent(t, ledger, granted.ConsentID, []string{"openid"})
	if narrowed.Version != 3 || narrowed.Sequence != 5 {
		t.Fatalf("second AmendConsent = %+v, want version 3 at sequence 5", narrowed)
	}
	if got := ledger.ScopeUsage("profile"); got != 0 {
		t.Fatalf("ScopeUsage(profile) = %d, want 0 after narrowing", got)
	}
	if got := ledger.ScopeUsage("openid"); got != 1 {
		t.Fatalf("ScopeUsage(openid) = %d, want 1", got)
	}
	if _, err := ledger.AmendConsent(granted.ConsentID, []string{"a", "b", "c", "d"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AmendConsent beyond the client scope limit = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.AmendConsent(granted.ConsentID, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AmendConsent without scopes = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.AmendConsent("ghost", []string{"profile"}); !errors.Is(err, impl.ErrConsentMissing) {
		t.Fatalf("AmendConsent of an unknown consent = %v, want ErrConsentMissing", err)
	}
	revokeConsent(t, ledger, granted.ConsentID)
	if _, err := ledger.AmendConsent(granted.ConsentID, []string{"profile"}); !errors.Is(err, impl.ErrConsentState) {
		t.Fatalf("AmendConsent of a revoked consent = %v, want ErrConsentState", err)
	}
	stats := ledger.Stats()
	if stats.Amendments != 2 || stats.Revocations != 1 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two amendments, one revocation and four rejections", stats)
	}
}

func TestApproveRejectsInvalidRequest(t *testing.T) {
	cfg := testConsentConfig()
	cfg.MaxPerUser = 2
	ledger := impl.NewOAuthConsentLedger(cfg)
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c2", ScopeLimit: 3})
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c3", ScopeLimit: 3})
	if _, err := ledger.Approve("ghost"); !errors.Is(err, impl.ErrRequestMissing) {
		t.Fatalf("Approve of an unknown request = %v, want ErrRequestMissing", err)
	}
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
	})
	denyRequest(t, ledger, "r1")
	if _, err := ledger.Approve("r1"); !errors.Is(err, impl.ErrRequestState) {
		t.Fatalf("Approve of a denied request = %v, want ErrRequestState", err)
	}
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r2", ClientID: "c1", UserID: "u1", Scopes: []string{"email"},
	})
	approveRequest(t, ledger, "r2")
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r3", ClientID: "c1", UserID: "u1", Scopes: []string{"openid"},
	})
	if _, err := ledger.Approve("r3"); !errors.Is(err, impl.ErrConsentExists) {
		t.Fatalf("Approve with an active consent = %v, want ErrConsentExists", err)
	}
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r4", ClientID: "c2", UserID: "u1", Scopes: []string{"profile"},
	})
	approveRequest(t, ledger, "r4")
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r5", ClientID: "c3", UserID: "u1", Scopes: []string{"profile"},
	})
	if _, err := ledger.Approve("r5"); !errors.Is(err, impl.ErrUserLimit) {
		t.Fatalf("Approve past the user limit = %v, want ErrUserLimit", err)
	}
	stats := ledger.Stats()
	if stats.Approvals != 2 || stats.Consents != 2 || stats.Active != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two consents and four rejections", stats)
	}
	if got := ledger.ActiveConsentCount("u1"); got != 2 {
		t.Fatalf("ActiveConsentCount(u1) = %d, want 2", got)
	}
}

func TestClientIndexTracksRequestsAndConsents(t *testing.T) {
	cfg := testConsentConfig()
	cfg.MaxClients = 4
	cfg.MaxRequests = 10
	cfg.MaxConsents = 10
	cfg.MaxPerClient = 3
	cfg.MaxPerUser = 4
	cfg.MaxScopes = 4
	cfg.AuditBudget = 2
	ledger := impl.NewOAuthConsentLedger(cfg)
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 4})
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c2", ScopeLimit: 4})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
	})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r2", ClientID: "c1", UserID: "u2", Scopes: []string{"email"},
	})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r3", ClientID: "c1", UserID: "u3", Scopes: []string{"openid"},
	})
	firstConsent := approveRequest(t, ledger, "r1")
	secondConsent := approveRequest(t, ledger, "r2")
	denyRequest(t, ledger, "r3")
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r4", ClientID: "c2", UserID: "u1", Scopes: []string{"profile"},
	})
	fourthConsent := approveRequest(t, ledger, "r4")
	if _, err := ledger.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r5", ClientID: "c1", UserID: "u4", Scopes: []string{"profile"},
	}); !errors.Is(err, impl.ErrClientLimit) {
		t.Fatalf("RequestConsent past the per-client limit = %v, want ErrClientLimit", err)
	}
	clientConsents := ledger.ClientConsents("c1", 2)
	if len(clientConsents) != 2 {
		t.Fatalf("ClientConsents(c1, 2) has %d consents, want 2", len(clientConsents))
	}
	if clientConsents[0].ConsentID != firstConsent.ConsentID || clientConsents[1].ConsentID != secondConsent.ConsentID {
		t.Fatalf("ClientConsents(c1, 2) = %+v, want the first two consents", clientConsents)
	}
	if got := ledger.ClientConsents("c1", 0); len(got) != 0 {
		t.Fatalf("ClientConsents(c1, 0) = %+v, want no consent", got)
	}
	if got := ledger.ClientConsents("c9", 2); len(got) != 0 {
		t.Fatalf("ClientConsents(c9, 2) = %+v, want no consent", got)
	}
	userConsents := ledger.UserConsents("u1")
	if len(userConsents) != 2 {
		t.Fatalf("UserConsents(u1) has %d consents, want 2", len(userConsents))
	}
	if userConsents[0].ConsentID != firstConsent.ConsentID || userConsents[1].ConsentID != fourthConsent.ConsentID {
		t.Fatalf("UserConsents(u1) = %+v, want the two consents of u1", userConsents)
	}
	if got := ledger.UserConsentCount("u1"); got != 2 {
		t.Fatalf("UserConsentCount(u1) = %d, want 2", got)
	}
	if got := ledger.ActiveConsentCount("u1"); got != 2 {
		t.Fatalf("ActiveConsentCount(u1) = %d, want 2", got)
	}
	if got := ledger.ScopeUsage("profile"); got != 2 {
		t.Fatalf("ScopeUsage(profile) = %d, want 2", got)
	}
	if got := ledger.ScopeUsage("email"); got != 1 {
		t.Fatalf("ScopeUsage(email) = %d, want 1", got)
	}
	if got := ledger.ScopeUsage("openid"); got != 0 {
		t.Fatalf("ScopeUsage(openid) = %d, want 0", got)
	}
	firstSummary, ok := ledger.ClientSummary("c1")
	if !ok {
		t.Fatal("ClientSummary(c1) did not report the client")
	}
	wantFirst := impl.ClientSummary{
		ClientID: "c1", Requests: 3, Approved: 2, Denied: 1, Consents: 2, Active: 2, Generation: 1,
	}
	if firstSummary != wantFirst {
		t.Fatalf("ClientSummary(c1) = %+v, want %+v", firstSummary, wantFirst)
	}
	secondSummary, ok := ledger.ClientSummary("c2")
	if !ok {
		t.Fatal("ClientSummary(c2) did not report the client")
	}
	wantSecond := impl.ClientSummary{
		ClientID: "c2", Requests: 1, Approved: 1, Consents: 1, Active: 1, Generation: 1,
	}
	if secondSummary != wantSecond {
		t.Fatalf("ClientSummary(c2) = %+v, want %+v", secondSummary, wantSecond)
	}
	if _, ok := ledger.ConsentFor("c1", "u3"); ok {
		t.Fatal("ConsentFor(c1, u3) reported a consent for a denied request")
	}
	stats := ledger.Stats()
	if stats.Clients != 2 || stats.Requests != 4 || stats.Approved != 3 || stats.Denied != 1 {
		t.Fatalf("Stats() = %+v, want four requests split over two clients", stats)
	}
	if stats.Consents != 3 || stats.Active != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three active consents and one rejection", stats)
	}
}

func TestConsentQuotasAreSharedPerLedger(t *testing.T) {
	perClient := testConsentConfig()
	perClient.MaxPerClient = 1
	first := impl.NewOAuthConsentLedger(perClient)
	registerOAuthClient(t, first, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	registerOAuthClient(t, first, impl.ClientSpec{ClientID: "c2", ScopeLimit: 3})
	requestConsent(t, first, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
	})
	if _, err := first.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r2", ClientID: "c1", UserID: "u2", Scopes: []string{"profile"},
	}); !errors.Is(err, impl.ErrClientLimit) {
		t.Fatalf("RequestConsent past the per-client limit = %v, want ErrClientLimit", err)
	}
	requestConsent(t, first, impl.ConsentRequestSpec{
		RequestID: "r3", ClientID: "c2", UserID: "u1", Scopes: []string{"profile"},
	})
	if got := first.Stats().Requests; got != 2 {
		t.Fatalf("Stats().Requests = %d, want 2", got)
	}

	global := testConsentConfig()
	global.MaxRequests = 2
	global.MaxPerClient = 5
	second := impl.NewOAuthConsentLedger(global)
	registerOAuthClient(t, second, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	registerOAuthClient(t, second, impl.ClientSpec{ClientID: "c2", ScopeLimit: 3})
	registerOAuthClient(t, second, impl.ClientSpec{ClientID: "c3", ScopeLimit: 3})
	requestConsent(t, second, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
	})
	requestConsent(t, second, impl.ConsentRequestSpec{
		RequestID: "r2", ClientID: "c2", UserID: "u2", Scopes: []string{"profile"},
	})
	if _, err := second.RequestConsent(impl.ConsentRequestSpec{
		RequestID: "r3", ClientID: "c3", UserID: "u3", Scopes: []string{"profile"},
	}); !errors.Is(err, impl.ErrRequestLimit) {
		t.Fatalf("RequestConsent past the request limit = %v, want ErrRequestLimit", err)
	}

	userCap := testConsentConfig()
	userCap.MaxPerUser = 2
	userCap.MaxConsents = 3
	userCap.MaxPerClient = 5
	third := impl.NewOAuthConsentLedger(userCap)
	registerOAuthClient(t, third, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	registerOAuthClient(t, third, impl.ClientSpec{ClientID: "c2", ScopeLimit: 3})
	registerOAuthClient(t, third, impl.ClientSpec{ClientID: "c3", ScopeLimit: 3})
	requestConsent(t, third, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile"},
	})
	requestConsent(t, third, impl.ConsentRequestSpec{
		RequestID: "r2", ClientID: "c2", UserID: "u1", Scopes: []string{"profile"},
	})
	requestConsent(t, third, impl.ConsentRequestSpec{
		RequestID: "r3", ClientID: "c3", UserID: "u1", Scopes: []string{"profile"},
	})
	requestConsent(t, third, impl.ConsentRequestSpec{
		RequestID: "r4", ClientID: "c1", UserID: "u2", Scopes: []string{"profile"},
	})
	requestConsent(t, third, impl.ConsentRequestSpec{
		RequestID: "r5", ClientID: "c2", UserID: "u3", Scopes: []string{"profile"},
	})
	approveRequest(t, third, "r1")
	approveRequest(t, third, "r2")
	if _, err := third.Approve("r3"); !errors.Is(err, impl.ErrUserLimit) {
		t.Fatalf("Approve past the user limit = %v, want ErrUserLimit", err)
	}
	approveRequest(t, third, "r4")
	if _, err := third.Approve("r5"); !errors.Is(err, impl.ErrConsentLimit) {
		t.Fatalf("Approve past the consent limit = %v, want ErrConsentLimit", err)
	}
	stats := third.Stats()
	if stats.Requests != 5 || stats.Approved != 3 || stats.Pending != 2 || stats.Consents != 3 {
		t.Fatalf("Stats() = %+v, want five requests, three consents and two pending", stats)
	}
	if stats.Active != 3 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want three active consents and two rejections", stats)
	}
}

func TestAuditStaysWithinBudget(t *testing.T) {
	cfg := testConsentConfig()
	cfg.MaxClients = 100
	cfg.MaxRequests = 100
	cfg.MaxConsents = 100
	cfg.MaxPerClient = 2
	cfg.MaxPerUser = 2
	cfg.MaxScopes = 2
	cfg.AuditBudget = 16
	ledger := impl.NewOAuthConsentLedger(cfg)
	for i := 0; i < 40; i++ {
		clientID := fmt.Sprintf("client-%02d", i)
		requestID := fmt.Sprintf("request-%02d", i)
		userID := fmt.Sprintf("user-%02d", i)
		registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: clientID, ScopeLimit: 2})
		requestConsent(t, ledger, impl.ConsentRequestSpec{
			RequestID: requestID, ClientID: clientID, UserID: userID, Scopes: []string{"profile"},
		})
		approveRequest(t, ledger, requestID)
	}
	if got := ledger.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after rotation = %d, want 2", got)
	}
	examined := 0
	rounds := 0
	var last impl.AuditReport
	for examined < 40 && rounds < 8 {
		report, err := ledger.Audit()
		if err != nil {
			t.Fatalf("Audit round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.AuditBudget {
			t.Fatalf("Audit round %d examined %d entries, want at most %d", rounds, report.Examined, cfg.AuditBudget)
		}
		if report.Repaired != report.Examined || report.Retained != 0 {
			t.Fatalf("Audit round %d = %+v, want every stale entry rebuilt", rounds, report)
		}
		if report.BudgetLeft != cfg.AuditBudget-report.Examined {
			t.Fatalf("Audit round %d left %d entries of budget, want %d", rounds, report.BudgetLeft, cfg.AuditBudget-report.Examined)
		}
		if report.Generation != 2 {
			t.Fatalf("Audit round %d generation = %d, want 2", rounds, report.Generation)
		}
		examined += report.Examined
		rounds++
		last = report
	}
	if examined != 40 {
		t.Fatalf("audited %d entries over %d passes, want 40", examined, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 entries were audited in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := ledger.LastAudit(); got != last {
		t.Fatalf("LastAudit() = %+v, want the latest pass %+v", got, last)
	}
	if got := ledger.Stats().Repaired; got != 40 {
		t.Fatalf("Stats().Repaired = %d, want 40", got)
	}
	summary, ok := ledger.ClientSummary("client-00")
	if !ok {
		t.Fatal("ClientSummary(client-00) did not report the client")
	}
	wantSummary := impl.ClientSummary{
		ClientID: "client-00", Requests: 1, Approved: 1, Consents: 1, Active: 1, Generation: 2,
	}
	if summary != wantSummary {
		t.Fatalf("ClientSummary(client-00) = %+v, want %+v", summary, wantSummary)
	}
	if got := ledger.ScopeUsage("profile"); got != 40 {
		t.Fatalf("ScopeUsage(profile) = %d, want 40", got)
	}
}

func TestSnapshotRestoresConsentLedger(t *testing.T) {
	ledger := newConsentLedger(t)
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c1", ScopeLimit: 3})
	registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: "c2", ScopeLimit: 2})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r1", ClientID: "c1", UserID: "u1", Scopes: []string{"profile", "email"},
	})
	requestConsent(t, ledger, impl.ConsentRequestSpec{
		RequestID: "r2", ClientID: "c2", UserID: "u1", Scopes: []string{"profile"},
	})
	granted := approveRequest(t, ledger, "r1")
	denyRequest(t, ledger, "r2")
	amendConsent(t, ledger, granted.ConsentID, []string{"openid"})
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewOAuthConsentLedger(impl.OAuthConsentConfig{
		MaxClients:   1,
		MaxRequests:  1,
		MaxConsents:  1,
		MaxPerClient: 1,
		MaxPerUser:   1,
		MaxScopes:    1,
		AuditBudget:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testConsentConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.ClientCount(); got != 2 {
		t.Fatalf("ClientCount() after restore = %d, want 2", got)
	}
	request, ok := fresh.Request("r1")
	if !ok || request.Status != impl.RequestApproved {
		t.Fatalf("Request(r1) after restore = %+v/%v, want approved", request, ok)
	}
	denied, ok := fresh.Request("r2")
	if !ok || denied.Status != impl.RequestDenied {
		t.Fatalf("Request(r2) after restore = %+v/%v, want denied", denied, ok)
	}
	consent, ok := fresh.Consent(granted.ConsentID)
	if !ok {
		t.Fatal("Consent after restore did not report the granted consent")
	}
	if !sameScopes(consent.Scopes, []string{"openid"}) || consent.Version != 2 || consent.Sequence != 7 {
		t.Fatalf("Consent after restore = %+v, want the amended consent at version 2", consent)
	}
	active, ok := fresh.ConsentFor("c1", "u1")
	if !ok || active.ConsentID != granted.ConsentID {
		t.Fatalf("ConsentFor(c1, u1) after restore = %+v/%v, want the active consent", active, ok)
	}
	if got := fresh.ScopeUsage("openid"); got != 1 {
		t.Fatalf("ScopeUsage(openid) after restore = %d, want 1", got)
	}
	summary, ok := fresh.ClientSummary("c1")
	if !ok {
		t.Fatal("ClientSummary(c1) after restore did not report the client")
	}
	wantSummary := impl.ClientSummary{
		ClientID: "c1", Requests: 1, Approved: 1, Consents: 1, Active: 1, Generation: 1,
	}
	if summary != wantSummary {
		t.Fatalf("ClientSummary(c1) after restore = %+v, want %+v", summary, wantSummary)
	}
	requestConsent(t, fresh, impl.ConsentRequestSpec{
		RequestID: "r3", ClientID: "c2", UserID: "u2", Scopes: []string{"email"},
	})
	continued := approveRequest(t, fresh, "r3")
	if continued.Active != 1 || continued.Generation != 1 {
		t.Fatalf("Approve(r3) after restore = %+v, want one active consent", continued)
	}
	if got := fresh.ScopeUsage("email"); got != 1 {
		t.Fatalf("ScopeUsage(email) after restore = %d, want 1", got)
	}
	if got := fresh.Stats().Consents; got != 2 {
		t.Fatalf("Stats().Consents after restore = %d, want 2", got)
	}
	payloads := [][]byte{
		nil,
		{},
		[]byte("not-a-snapshot"),
		data[:len(data)/2],
		append(append([]byte{}, data...), 0),
	}
	for i, payload := range payloads {
		if err := fresh.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d) = %v, want ErrBadSnapshot", i, err)
		}
		if got := fresh.ClientCount(); got != 2 {
			t.Fatalf("ClientCount() after payload %d = %d, want 2", i, got)
		}
		if got := fresh.ConsentCount(); got != 2 {
			t.Fatalf("ConsentCount() after payload %d = %d, want 2", i, got)
		}
		if got := fresh.Generation(); got != 1 {
			t.Fatalf("Generation() after payload %d = %d, want 1", i, got)
		}
	}
}

func TestParallelApprovalsForSeparateRequests(t *testing.T) {
	ledger := newConsentLedger(t)
	const approvals = 6
	for i := 0; i < approvals; i++ {
		clientID := fmt.Sprintf("client-%d", i)
		registerOAuthClient(t, ledger, impl.ClientSpec{ClientID: clientID, ScopeLimit: 3})
		requestConsent(t, ledger, impl.ConsentRequestSpec{
			RequestID: fmt.Sprintf("request-%d", i),
			ClientID:  clientID,
			UserID:    fmt.Sprintf("user-%d", i),
			Scopes:    []string{fmt.Sprintf("scope-%d", i)},
		})
	}
	var wg sync.WaitGroup
	results := make(chan impl.ConsentReport, approvals)
	failures := make(chan error, approvals)
	for i := 0; i < approvals; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			report, err := ledger.Approve(fmt.Sprintf("request-%d", index))
			if err != nil {
				failures <- err
				return
			}
			results <- report
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Approve: %v", err)
	}
	seen := make(map[string]bool)
	for report := range results {
		if report.ConsentID == "" {
			t.Fatalf("parallel approval = %+v, want a consent identifier", report)
		}
		if report.Active != 1 {
			t.Fatalf("parallel approval = %+v, want one active consent", report)
		}
		if seen[report.ConsentID] {
			t.Fatalf("duplicate consent %s", report.ConsentID)
		}
		seen[report.ConsentID] = true
	}
	if len(seen) != approvals {
		t.Fatalf("collected %d consents, want %d", len(seen), approvals)
	}
	if got := ledger.ConsentCount(); got != approvals {
		t.Fatalf("ConsentCount() = %d, want %d", got, approvals)
	}
	if got := ledger.Stats().Approvals; got != approvals {
		t.Fatalf("Stats().Approvals = %d, want %d", got, approvals)
	}
	if got := ledger.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", got)
	}
	for i := 0; i < approvals; i++ {
		if got := ledger.ScopeUsage(fmt.Sprintf("scope-%d", i)); got != 1 {
			t.Fatalf("ScopeUsage(scope-%d) = %d, want 1", i, got)
		}
		if got := ledger.ActiveConsentCount(fmt.Sprintf("user-%d", i)); got != 1 {
			t.Fatalf("ActiveConsentCount(user-%d) = %d, want 1", i, got)
		}
	}
}
