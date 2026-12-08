package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-sys-02"
)

const (
	svcCamera     = "kTCCServiceCamera"
	svcMicrophone = "kTCCServiceMicrophone"
	appChat       = "/Applications/Chat.app/Contents/MacOS/Chat"
	appMail       = "/Applications/Mail.app/Contents/MacOS/Mail"
	agentPath     = "/bin/launchd"
)

var (
	reqChat        = impl.CodeRequirement{TeamID: "TEAM-CHAT", SigningID: "com.example.chat", RequirementHash: "hash-chat-1"}
	reqMail        = impl.CodeRequirement{TeamID: "TEAM-MAIL", SigningID: "com.example.mail", RequirementHash: "hash-mail-1"}
	reqChatUpdated = impl.CodeRequirement{TeamID: "TEAM-CHAT", SigningID: "com.example.chat", RequirementHash: "hash-chat-2"}
)

func defaultGate() *impl.MacosTccConsentGate {
	return impl.NewMacosTccConsentGate(impl.ConsentConfig{
		MaxPending:       4,
		MaxRecords:       8,
		SuppressTicks:    100,
		MaxSuppressTicks: 1000,
	})
}

func subjectFor(path string, req impl.CodeRequirement, token string) impl.SubjectIdentity {
	return impl.SubjectIdentity{
		Path:        path,
		Requirement: req,
		Responsible: impl.ResponsibleProcess{Path: agentPath, AuditToken: token},
	}
}

func keyFor(service, path, token string) impl.RecordKey {
	return impl.RecordKey{
		Service:     service,
		Path:        path,
		Responsible: impl.ResponsibleProcess{Path: agentPath, AuditToken: token},
	}
}

func TestRequestValidatesSubjectAndClock(t *testing.T) {
	g := defaultGate()
	if _, err := g.Request(impl.AccessRequest{}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty request error = %v, want ErrInvalidRequest", err)
	}
	incomplete := impl.AccessRequest{Service: svcCamera, Subject: impl.SubjectIdentity{Path: appChat}}
	if _, err := g.Request(incomplete); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("incomplete subject error = %v, want ErrInvalidRequest", err)
	}
	if err := g.AdvanceTo(-1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative tick error = %v, want ErrInvalidRequest", err)
	}
	if err := g.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo(5) failed: %v", err)
	}
	if err := g.AdvanceTo(3); !errors.Is(err, impl.ErrTickRegression) {
		t.Fatalf("regressing tick error = %v, want ErrTickRegression", err)
	}
	if g.Now() != 5 {
		t.Fatalf("Now() = %d, want 5", g.Now())
	}
}

func TestFirstRequestCreatesPendingRecord(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(10); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil {
		t.Fatalf("first Request failed: %v", err)
	}
	if verdict.Decision != impl.DecisionPending || !verdict.Prompted || verdict.Tick != 10 || verdict.Reason != impl.ReasonPending {
		t.Fatalf("verdict = %+v, want a prompted pending decision at tick 10", verdict)
	}
	record, ok := g.Record(keyFor(svcCamera, appChat, "token-chat"))
	if !ok || record.Decision != impl.DecisionPending || record.BoundTick != 10 || record.Requirement != reqChat {
		t.Fatalf("record = %+v/%v, want a pending record bound at tick 10", record, ok)
	}
	record, err = g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat)
	if err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if record.Decision != impl.DecisionAllowed || record.DecisionTick != 10 || record.Revoked {
		t.Fatalf("granted record = %+v, want an allowed decision at tick 10", record)
	}
	verdict, err = g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil {
		t.Fatalf("second Request failed: %v", err)
	}
	if verdict.Decision != impl.DecisionAllowed || verdict.Prompted || verdict.Reason != impl.ReasonAllowed {
		t.Fatalf("verdict = %+v, want a silent allowed reuse", verdict)
	}
	stats := g.Stats()
	if stats.Records != 1 || stats.Allowed != 1 || stats.Pending != 0 || stats.Prompted != 1 {
		t.Fatalf("stats = %+v, want one allowed record and one prompt", stats)
	}
}

func TestGrantIsIdempotentForSameRequirement(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	key := keyFor(svcMicrophone, appChat, "token-chat")
	if _, err := g.Request(impl.AccessRequest{Service: svcMicrophone, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Grant(key, reqChat); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	record, err := g.Grant(key, reqChat)
	if err != nil {
		t.Fatalf("repeated Grant failed: %v", err)
	}
	if record.Decision != impl.DecisionAllowed || record.DecisionTick != 4 {
		t.Fatalf("record = %+v, want the original allowed decision unchanged", record)
	}
	if stats := g.Stats(); stats.Allowed != 1 {
		t.Fatalf("stats = %+v, want a single allow decision", stats)
	}
}

func TestRequirementChangeInvalidatesRecord(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if err := g.AdvanceTo(7); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChatUpdated, "token-chat")})
	if err != nil {
		t.Fatalf("Request with new requirement failed: %v", err)
	}
	if verdict.Decision != impl.DecisionPending || !verdict.Prompted || verdict.Reason != impl.ReasonRequirementChanged {
		t.Fatalf("verdict = %+v, want a prompted pending decision for the changed requirement", verdict)
	}
	record, ok := g.Record(keyFor(svcCamera, appChat, "token-chat"))
	if !ok || !record.Invalidated || record.Decision != impl.DecisionPending || record.Requirement != reqChat {
		t.Fatalf("record = %+v/%v, want an invalidated record still bound to the original requirement", record, ok)
	}
	verdict, err = g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChatUpdated, "token-chat")})
	if err != nil {
		t.Fatalf("repeated Request failed: %v", err)
	}
	if verdict.Decision != impl.DecisionPending || verdict.Prompted {
		t.Fatalf("verdict = %+v, want a silent pending answer for the repeated request", verdict)
	}
	if stats := g.Stats(); stats.Invalidated != 1 || stats.Pending != 1 || stats.Allowed != 0 {
		t.Fatalf("stats = %+v, want one invalidation and a pending record", stats)
	}
}

func TestRequirementRematchReusesLastDecision(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if err := g.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChatUpdated, "token-chat")}); err != nil {
		t.Fatalf("Request with changed requirement failed: %v", err)
	}
	if err := g.AdvanceTo(6); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil {
		t.Fatalf("Request after rematch failed: %v", err)
	}
	if verdict.Decision != impl.DecisionAllowed || verdict.Prompted || verdict.Tick != 6 {
		t.Fatalf("verdict = %+v, want a silent allowed decision after rematch", verdict)
	}
	record, ok := g.Record(keyFor(svcCamera, appChat, "token-chat"))
	if !ok || record.RematchTick != 6 || record.Invalidated || record.DecisionTick != 3 {
		t.Fatalf("record = %+v/%v, want a rematch at tick 6 and the original decision tick", record, ok)
	}
	if stats := g.Stats(); stats.Rematched != 1 {
		t.Fatalf("stats = %+v, want one rematch", stats)
	}
}

func TestResponsibleProcessChangeRequiresFreshConsent(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if err := g.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-terminal")})
	if err != nil {
		t.Fatalf("Request from a new responsible process failed: %v", err)
	}
	if verdict.Decision != impl.DecisionPending || !verdict.Prompted || verdict.Reason != impl.ReasonResponsibleChanged {
		t.Fatalf("verdict = %+v, want a fresh prompt for the new responsible process", verdict)
	}
	if record, ok := g.Record(keyFor(svcCamera, appChat, "token-chat")); !ok || record.Decision != impl.DecisionAllowed {
		t.Fatalf("original record = %+v/%v, want it untouched", record, ok)
	}
	if record, ok := g.Record(keyFor(svcCamera, appChat, "token-terminal")); !ok || record.Decision != impl.DecisionPending {
		t.Fatalf("new record = %+v/%v, want a pending record", record, ok)
	}
	if stats := g.Stats(); stats.Records != 2 || stats.Allowed != 1 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want two records with one allow and one pending", stats)
	}
	if _, err := g.Grant(keyFor(svcCamera, appChat, "token-missing"), reqChat); !errors.Is(err, impl.ErrRecordNotFound) {
		t.Fatalf("grant of an unknown record error = %v, want ErrRecordNotFound", err)
	}
}

func TestDenySuppressesRepeatedPrompts(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(10); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	record, err := g.Deny(keyFor(svcCamera, appChat, "token-chat"), reqChat)
	if err != nil {
		t.Fatalf("Deny failed: %v", err)
	}
	if record.Decision != impl.DecisionDenied || record.SuppressUntil != 110 || record.Denials != 1 {
		t.Fatalf("record = %+v, want a denial suppressed until tick 110", record)
	}
	if err := g.AdvanceTo(11); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil {
		t.Fatalf("Request inside suppression failed: %v", err)
	}
	if verdict.Decision != impl.DecisionDenied || !verdict.Suppressed || verdict.Prompted || verdict.Reason != impl.ReasonSuppressed {
		t.Fatalf("verdict = %+v, want a suppressed denial", verdict)
	}
	if err := g.AdvanceTo(110); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	verdict, err = g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil {
		t.Fatalf("Request after suppression failed: %v", err)
	}
	if verdict.Decision != impl.DecisionPending || !verdict.Prompted {
		t.Fatalf("verdict = %+v, want a fresh prompt after the suppression window", verdict)
	}
	if _, err := g.Deny(keyFor(svcCamera, appMail, "token-mail"), reqMail); !errors.Is(err, impl.ErrRecordNotFound) {
		t.Fatalf("deny of unknown record error = %v, want ErrRecordNotFound", err)
	}
	if stats := g.Stats(); stats.Suppressed != 1 || stats.Denied != 1 {
		t.Fatalf("stats = %+v, want one denial and one suppressed request", stats)
	}
}

func TestRevokeDeniesRunningAndNewRequests(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if err := g.AdvanceTo(6); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	record, err := g.Revoke(keyFor(svcCamera, appChat, "token-chat"))
	if err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if !record.Revoked || record.RevokedTick != 6 || record.Decision != impl.DecisionDenied {
		t.Fatalf("record = %+v, want an allowed record revoked at tick 6", record)
	}
	verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil {
		t.Fatalf("running process Request failed: %v", err)
	}
	if verdict.Decision != impl.DecisionDenied || verdict.Prompted || verdict.Reason != impl.ReasonRevoked {
		t.Fatalf("verdict = %+v, want the running process denied by the revocation", verdict)
	}
	if err := g.AdvanceTo(7); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	verdict, err = g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChatUpdated, "token-chat")})
	if err != nil {
		t.Fatalf("changed signature Request failed: %v", err)
	}
	if verdict.Decision != impl.DecisionDenied || verdict.Reason != impl.ReasonRevoked {
		t.Fatalf("verdict = %+v, want the revoked record to stay closed for a changed signature", verdict)
	}
	if _, err := g.Revoke(keyFor(svcCamera, appChat, "token-chat")); err != nil {
		t.Fatalf("repeated Revoke failed: %v", err)
	}
	if stats := g.Stats(); stats.Revoked != 1 || stats.Allowed != 0 {
		t.Fatalf("stats = %+v, want one revoked record and no reusable allow", stats)
	}
}

func TestGrantAfterRevokeNeedsExplicitConsent(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if err := g.AdvanceTo(6); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Revoke(keyFor(svcCamera, appChat, "token-chat")); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if err := g.AdvanceTo(8); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	record, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChatUpdated)
	if err != nil {
		t.Fatalf("Grant after revoke failed: %v", err)
	}
	if record.Decision != impl.DecisionAllowed || record.Revoked || record.Requirement != reqChatUpdated {
		t.Fatalf("record = %+v, want a fresh allow bound to the new requirement", record)
	}
	verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChatUpdated, "token-chat")})
	if err != nil {
		t.Fatalf("Request with new requirement failed: %v", err)
	}
	if verdict.Decision != impl.DecisionAllowed || verdict.Prompted {
		t.Fatalf("verdict = %+v, want the fresh consent to apply", verdict)
	}
	verdict, err = g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil {
		t.Fatalf("Request with old requirement failed: %v", err)
	}
	if verdict.Decision != impl.DecisionPending || !verdict.Prompted {
		t.Fatalf("verdict = %+v, want a fresh prompt for the old requirement", verdict)
	}
}

func TestPendingBudgetFailsClosed(t *testing.T) {
	g := impl.NewMacosTccConsentGate(impl.ConsentConfig{MaxPending: 1, MaxRecords: 4, SuppressTicks: 10, MaxSuppressTicks: 10})
	if err := g.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("first Request failed: %v", err)
	}
	verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appMail, reqMail, "token-mail")})
	if !errors.Is(err, impl.ErrPendingBudget) {
		t.Fatalf("second pending request error = %v, want ErrPendingBudget", err)
	}
	if verdict.Decision != impl.DecisionDenied || verdict.Prompted || verdict.Reason != impl.ReasonPendingBudget {
		t.Fatalf("verdict = %+v, want a silent denial at the pending budget", verdict)
	}
	if _, ok := g.Record(keyFor(svcCamera, appMail, "token-mail")); ok {
		t.Fatal("over-budget request created a record")
	}
	if stats := g.Stats(); stats.PendingRejected != 1 || stats.Records != 1 {
		t.Fatalf("stats = %+v, want one rejected pending request", stats)
	}
	if _, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appMail, reqMail, "token-mail")}); err != nil {
		t.Fatalf("Request after the pending slot was freed failed: %v", err)
	}
}

func TestRecordBudgetFailsClosed(t *testing.T) {
	g := impl.NewMacosTccConsentGate(impl.ConsentConfig{MaxPending: 5, MaxRecords: 1, SuppressTicks: 10, MaxSuppressTicks: 10})
	if err := g.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("first Request failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appMail, reqMail, "token-mail")}); !errors.Is(err, impl.ErrRecordBudget) {
		t.Fatalf("second record error = %v, want ErrRecordBudget", err)
	}
	if stats := g.Stats(); stats.RecordRejected != 1 || stats.Records != 1 {
		t.Fatalf("stats = %+v, want one rejected record", stats)
	}
}

func TestGrantBindsNewRequirementAfterInvalidation(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if err := g.AdvanceTo(3); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChatUpdated, "token-chat")}); err != nil {
		t.Fatalf("Request with new requirement failed: %v", err)
	}
	if err := g.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	record, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChatUpdated)
	if err != nil {
		t.Fatalf("Grant with the new requirement failed: %v", err)
	}
	if record.Requirement != reqChatUpdated || record.Invalidated || record.Decision != impl.DecisionAllowed {
		t.Fatalf("record = %+v, want the bind moved to the new requirement", record)
	}
	verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChatUpdated, "token-chat")})
	if err != nil || verdict.Decision != impl.DecisionAllowed {
		t.Fatalf("Request with new requirement = %+v/%v, want allowed", verdict, err)
	}
	verdict, err = g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil {
		t.Fatalf("Request with old requirement failed: %v", err)
	}
	if verdict.Decision != impl.DecisionPending || !verdict.Prompted {
		t.Fatalf("verdict = %+v, want a prompt because the binding moved", verdict)
	}
}

func TestRecordsOrderingAndStats(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	requests := []impl.AccessRequest{
		{Service: svcMicrophone, Subject: subjectFor(appChat, reqChat, "token-c")},
		{Service: svcCamera, Subject: subjectFor(appMail, reqMail, "token-m")},
		{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-c")},
	}
	for _, req := range requests {
		if _, err := g.Request(req); err != nil {
			t.Fatalf("Request(%s, %s) failed: %v", req.Service, req.Subject.Path, err)
		}
	}
	records := g.Records()
	if len(records) != 3 {
		t.Fatalf("len(Records()) = %d, want 3", len(records))
	}
	if records[0].Service != svcCamera || records[0].Path != appChat {
		t.Fatalf("records[0] = %+v, want camera/chat first", records[0])
	}
	if records[1].Service != svcCamera || records[1].Path != appMail {
		t.Fatalf("records[1] = %+v, want camera/mail second", records[1])
	}
	if records[2].Service != svcMicrophone || records[2].Path != appChat {
		t.Fatalf("records[2] = %+v, want microphone/chat last", records[2])
	}
	if _, err := g.Deny(keyFor(svcCamera, appChat, "token-c"), reqChat); err != nil {
		t.Fatalf("Deny failed: %v", err)
	}
	if _, err := g.Grant(keyFor(svcCamera, appMail, "token-m"), reqMail); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	stats := g.Stats()
	if stats.Records != 3 || stats.Allowed != 1 || stats.Denied != 1 || stats.Pending != 1 || stats.Prompted != 3 {
		t.Fatalf("stats = %+v, want three records split into one each", stats)
	}
}

func TestConcurrentRequestsCreateSingleRecord(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	verdicts := make(chan impl.AccessVerdict, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			verdict, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
			errs <- err
			verdicts <- verdict
		}()
	}
	wg.Wait()
	close(errs)
	close(verdicts)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Request failed: %v", err)
		}
	}
	for verdict := range verdicts {
		if verdict.Decision != impl.DecisionPending {
			t.Fatalf("verdict = %+v, want every concurrent request pending", verdict)
		}
	}
	if stats := g.Stats(); stats.Records != 1 || stats.Prompted != 1 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want one record and one prompt", stats)
	}
	errs = make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Grant failed: %v", err)
		}
	}
	if stats := g.Stats(); stats.Allowed != 1 {
		t.Fatalf("stats after concurrent grants = %+v, want a single allow decision", stats)
	}
}

func TestSnapshotRestorePreservesDecisions(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(10); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Grant(keyFor(svcCamera, appChat, "token-chat"), reqChat); err != nil {
		t.Fatalf("Grant failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appMail, reqMail, "token-mail")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Deny(keyFor(svcCamera, appMail, "token-mail"), reqMail); err != nil {
		t.Fatalf("Deny failed: %v", err)
	}
	if _, err := g.Request(impl.AccessRequest{Service: svcMicrophone, Subject: subjectFor(appChat, reqChat, "token-chat")}); err != nil {
		t.Fatalf("Request failed: %v", err)
	}
	if _, err := g.Revoke(keyFor(svcMicrophone, appChat, "token-chat")); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := defaultGate()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != g.Config() || restored.Stats() != g.Stats() || restored.Now() != 10 {
		t.Fatalf("restored gate = cfg %+v stats %+v now %d, want a faithful copy", restored.Config(), restored.Stats(), restored.Now())
	}
	if record, ok := restored.Record(keyFor(svcCamera, appChat, "token-chat")); !ok || record.Decision != impl.DecisionAllowed {
		t.Fatalf("restored allowed record = %+v/%v, want allowed", record, ok)
	}
	if record, ok := restored.Record(keyFor(svcMicrophone, appChat, "token-chat")); !ok || !record.Revoked || record.Decision != impl.DecisionDenied {
		t.Fatalf("restored revoked record = %+v/%v, want revoked and denied", record, ok)
	}
	verdict, err := restored.Request(impl.AccessRequest{Service: svcCamera, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil || verdict.Decision != impl.DecisionAllowed || verdict.Prompted {
		t.Fatalf("allowed request after restore = %+v/%v, want a silent allow", verdict, err)
	}
	verdict, err = restored.Request(impl.AccessRequest{Service: svcMicrophone, Subject: subjectFor(appChat, reqChat, "token-chat")})
	if err != nil || verdict.Decision != impl.DecisionDenied || verdict.Reason != impl.ReasonRevoked {
		t.Fatalf("revoked request after restore = %+v/%v, want a revoked denial", verdict, err)
	}
	before := restored.Stats()
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("not a consent snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if after := restored.Stats(); after != before {
		t.Fatalf("stats after failed restore = %+v, want %+v", after, before)
	}
}
