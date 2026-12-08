package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-sys-08"
)

func baseServicePolicy() impl.ServiceGatePolicy {
	return impl.ServiceGatePolicy{
		MaxConcurrentStarts: 2,
		MaxStartsPerCaller:  2,
		MaxConfigChanges:    4,
		WaitLimitTicks:      5,
		AllowedPaths:        []string{"/opt/svc/alpha", "/opt/svc/beta", "/opt/svc/gamma"},
		AllowedAccounts:     []string{"svc-account", "other-account"},
		AllowedSigners:      []string{"vendor-a", "vendor-b"},
	}
}

func newServiceGate() *impl.WindowsServiceControlGate {
	return impl.NewWindowsServiceControlGate(baseServicePolicy())
}

func serviceConfig(path string) impl.ServiceConfig {
	return impl.ServiceConfig{BinaryPath: path, Account: "svc-account", Signer: "vendor-a"}
}

func ace(principal string, rights impl.ServiceRight) impl.ServiceAce {
	return impl.ServiceAce{Principal: principal, Rights: rights}
}

func mustRegisterService(t *testing.T, g *impl.WindowsServiceControlGate, name, identity string, aces ...impl.ServiceAce) {
	t.Helper()
	if err := g.Register(name, serviceConfig("/opt/svc/alpha"), identity, aces); err != nil {
		t.Fatalf("Register(%q) failed: %v", name, err)
	}
}

func mustStartService(t *testing.T, g *impl.WindowsServiceControlGate, name, caller, requestID string, now uint64) impl.StartResult {
	t.Helper()
	result, err := g.Start(name, caller, requestID, now)
	if err != nil {
		t.Fatalf("Start(%q, %q) failed: %v", name, caller, err)
	}
	return result
}

func mustCompleteStart(t *testing.T, g *impl.WindowsServiceControlGate, name string, ok bool, now uint64) impl.StartResult {
	t.Helper()
	result, err := g.CompleteStart(name, ok, now)
	if err != nil {
		t.Fatalf("CompleteStart(%q) failed: %v", name, err)
	}
	return result
}

func mustServiceRecord(t *testing.T, g *impl.WindowsServiceControlGate, name string) impl.ServiceRecord {
	t.Helper()
	rec, ok := g.Service(name)
	if !ok {
		t.Fatalf("Service(%q) not found", name)
	}
	return rec
}

func TestRegisterValidationAndIdentityUniqueness(t *testing.T) {
	g := newServiceGate()
	if err := g.Register("", serviceConfig("/opt/svc/alpha"), "svc-empty$", nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank name error = %v, want ErrInvalidRequest", err)
	}
	if err := g.Register("svc-a", serviceConfig("/opt/svc/alpha"), "", nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank identity error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterService(t, g, "svc-a", "svc-a$", ace("admin", impl.RightAll))
	if err := g.Register("svc-a", serviceConfig("/opt/svc/alpha"), "svc-other$", nil); !errors.Is(err, impl.ErrServiceExists) {
		t.Fatalf("duplicate name error = %v, want ErrServiceExists", err)
	}
	if err := g.Register("svc-b", serviceConfig("/opt/svc/beta"), "svc-a$", nil); !errors.Is(err, impl.ErrIdentityInUse) {
		t.Fatalf("duplicate identity error = %v, want ErrIdentityInUse", err)
	}
	rec := mustServiceRecord(t, g, "svc-a")
	if rec.State != impl.ServiceRegistered || rec.ConfigVersion != 1 || rec.Identity != "svc-a$" {
		t.Fatalf("registered record = %+v, want a fresh registered service", rec)
	}
}

func TestAllowedAdjudicatesPerRight(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("alice", impl.RightStart|impl.RightQueryStatus),
		ace("admin", impl.RightAll))
	if ok, err := g.Allowed("svc-a", "alice", impl.RightStart); err != nil || !ok {
		t.Fatalf("Allowed(start) = %v/%v, want true", ok, err)
	}
	if ok, err := g.Allowed("svc-a", "alice", impl.RightStop); err != nil || ok {
		t.Fatalf("Allowed(stop) = %v/%v, want false", ok, err)
	}
	if ok, err := g.Allowed("svc-a", "nobody", impl.RightStart); err != nil || ok {
		t.Fatalf("Allowed(unknown principal) = %v/%v, want false", ok, err)
	}
	if _, err := g.Allowed("svc-missing", "alice", impl.RightStart); !errors.Is(err, impl.ErrServiceNotFound) {
		t.Fatalf("Allowed(unknown service) error = %v, want ErrServiceNotFound", err)
	}
}

func TestStartRequiresStartRight(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("bob", impl.RightQueryStatus),
		ace("admin", impl.RightAll))
	if _, err := g.Start("svc-a", "bob", "req-1", 10); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("start without right error = %v, want ErrAccessDenied", err)
	}
	if rec := mustServiceRecord(t, g, "svc-a"); rec.State != impl.ServiceRegistered {
		t.Fatalf("state after denied start = %q, want registered", rec.State)
	}
	if stats := g.Stats(); stats.Denied == 0 {
		t.Fatalf("denied counter = %d, want a recorded denial", stats.Denied)
	}
}

func TestStartAndCompleteRunning(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("alice", impl.RightStart|impl.RightQueryStatus),
		ace("admin", impl.RightAll))
	result := mustStartService(t, g, "svc-a", "alice", "req-1", 10)
	if result.Outcome != "pending" || result.Coalesced || result.Attempts != 1 {
		t.Fatalf("start result = %+v, want one pending transaction", result)
	}
	if rec := mustServiceRecord(t, g, "svc-a"); rec.State != impl.ServiceStartPending || rec.StartAttempts != 1 {
		t.Fatalf("record while pending = %+v, want start-pending with one attempt", rec)
	}
	if waiters := g.Waiters("svc-a"); len(waiters) != 1 || waiters[0] != "req-1" {
		t.Fatalf("waiters = %v, want [req-1]", waiters)
	}
	done := mustCompleteStart(t, g, "svc-a", true, 10)
	if done.Outcome != "running" {
		t.Fatalf("completion outcome = %q, want running", done.Outcome)
	}
	if rec := mustServiceRecord(t, g, "svc-a"); rec.State != impl.ServiceRunning {
		t.Fatalf("state after completion = %q, want running", rec.State)
	}
	stats := g.Stats()
	if stats.StartTransactions != 1 || stats.Running != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one running service and one transaction", stats)
	}
}

func TestConcurrentStartRequestsCoalesce(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("alice", impl.RightStart),
		ace("bob", impl.RightStart),
		ace("admin", impl.RightAll))
	mustStartService(t, g, "svc-a", "alice", "req-1", 10)
	second := mustStartService(t, g, "svc-a", "bob", "req-2", 11)
	if !second.Coalesced || second.Outcome != "pending" {
		t.Fatalf("second start = %+v, want a coalesced pending request", second)
	}
	if waiters := g.Waiters("svc-a"); len(waiters) != 2 || waiters[0] != "req-1" || waiters[1] != "req-2" {
		t.Fatalf("waiters = %v, want both request identifiers", waiters)
	}
	if stats := g.Stats(); stats.StartTransactions != 1 || stats.Coalesced != 1 {
		t.Fatalf("stats = %+v, want one transaction and one coalesced request", stats)
	}
	mustCompleteStart(t, g, "svc-a", true, 12)
	if _, err := g.Start("svc-a", "alice", "req-3", 13); !errors.Is(err, impl.ErrStateViolation) {
		t.Fatalf("start on running service error = %v, want ErrStateViolation", err)
	}
}

func TestCallerStartBudget(t *testing.T) {
	policy := baseServicePolicy()
	policy.MaxStartsPerCaller = 1
	g := impl.NewWindowsServiceControlGate(policy)
	mustRegisterService(t, g, "svc-a", "svc-a$", ace("alice", impl.RightStart), ace("admin", impl.RightAll))
	mustRegisterService(t, g, "svc-b", "svc-b$", ace("alice", impl.RightStart), ace("admin", impl.RightAll))
	mustStartService(t, g, "svc-a", "alice", "req-1", 10)
	if _, err := g.Start("svc-b", "alice", "req-2", 11); !errors.Is(err, impl.ErrStartBudget) {
		t.Fatalf("second pending start error = %v, want ErrStartBudget", err)
	}
	mustStartService(t, g, "svc-a", "alice", "req-3", 12)
	mustCompleteStart(t, g, "svc-a", true, 12)
	mustStartService(t, g, "svc-b", "alice", "req-4", 13)
}

func TestStopRequiresStopRight(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("alice", impl.RightStart),
		ace("bob", impl.RightStop),
		ace("dave", impl.RightQueryStatus),
		ace("admin", impl.RightAll))
	mustStartService(t, g, "svc-a", "alice", "req-1", 10)
	mustCompleteStart(t, g, "svc-a", true, 10)
	if err := g.Stop("svc-a", "dave", 11); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("stop without right error = %v, want ErrAccessDenied", err)
	}
	if err := g.Stop("svc-a", "bob", 12); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if rec := mustServiceRecord(t, g, "svc-a"); rec.State != impl.ServiceStopped {
		t.Fatalf("state after stop = %q, want stopped", rec.State)
	}
}

func TestPauseAndQueryRights(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("alice", impl.RightPause|impl.RightQueryStatus),
		ace("bob", impl.RightStart),
		ace("admin", impl.RightAll))
	mustStartService(t, g, "svc-a", "admin", "req-1", 10)
	mustCompleteStart(t, g, "svc-a", true, 10)
	if err := g.Pause("svc-a", "alice", 11); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	rec, err := g.Query("svc-a", "alice")
	if err != nil || rec.State != impl.ServicePaused {
		t.Fatalf("Query = %+v/%v, want paused state", rec, err)
	}
	if _, err := g.Query("svc-a", "bob"); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("query without right error = %v, want ErrAccessDenied", err)
	}
}

func TestConfigureRequiresBothRights(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("alice", impl.RightChangeConfig),
		ace("admin", impl.RightAll))
	if err := g.Configure("svc-a", "alice", serviceConfig("/opt/svc/beta"), 10); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("single right configure error = %v, want ErrAccessDenied", err)
	}
	if rec := mustServiceRecord(t, g, "svc-a"); rec.ConfigVersion != 1 {
		t.Fatalf("config version after denial = %d, want 1", rec.ConfigVersion)
	}
	if err := g.Configure("svc-a", "admin", serviceConfig("/opt/svc/beta"), 11); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	rec := mustServiceRecord(t, g, "svc-a")
	if rec.Config.BinaryPath != "/opt/svc/beta" || rec.ConfigVersion != 2 {
		t.Fatalf("record after configure = %+v, want the new path at version 2", rec)
	}
}

func TestConfigureValidatesTarget(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$", ace("admin", impl.RightAll))
	if err := g.Configure("svc-a", "admin", serviceConfig("/opt/evil"), 10); !errors.Is(err, impl.ErrConfigInvalid) {
		t.Fatalf("disallowed path error = %v, want ErrConfigInvalid", err)
	}
	badSigner := serviceConfig("/opt/svc/beta")
	badSigner.Signer = "vendor-z"
	if err := g.Configure("svc-a", "admin", badSigner, 11); !errors.Is(err, impl.ErrConfigInvalid) {
		t.Fatalf("disallowed signer error = %v, want ErrConfigInvalid", err)
	}
	badAccount := serviceConfig("/opt/svc/beta")
	badAccount.Account = "root"
	if err := g.Configure("svc-a", "admin", badAccount, 12); !errors.Is(err, impl.ErrConfigInvalid) {
		t.Fatalf("disallowed account error = %v, want ErrConfigInvalid", err)
	}
	if err := g.Configure("svc-a", "admin", serviceConfig("/opt/svc/beta"), 13); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if rec := mustServiceRecord(t, g, "svc-a"); rec.ConfigVersion != 2 {
		t.Fatalf("config version after valid change = %d, want 2", rec.ConfigVersion)
	}
}

func TestConfigChangeBudget(t *testing.T) {
	policy := baseServicePolicy()
	policy.MaxConfigChanges = 2
	g := impl.NewWindowsServiceControlGate(policy)
	mustRegisterService(t, g, "svc-a", "svc-a$", ace("admin", impl.RightAll))
	if err := g.Configure("svc-a", "admin", serviceConfig("/opt/svc/beta"), 10); err != nil {
		t.Fatalf("first configure failed: %v", err)
	}
	if err := g.Configure("svc-a", "admin", serviceConfig("/opt/svc/gamma"), 11); err != nil {
		t.Fatalf("second configure failed: %v", err)
	}
	if err := g.Configure("svc-a", "admin", serviceConfig("/opt/svc/alpha"), 12); !errors.Is(err, impl.ErrConfigBudget) {
		t.Fatalf("third configure error = %v, want ErrConfigBudget", err)
	}
	if rec := mustServiceRecord(t, g, "svc-a"); rec.ConfigVersion != 3 || rec.Config.BinaryPath != "/opt/svc/gamma" {
		t.Fatalf("record after budget hit = %+v, want the second configuration kept", rec)
	}
}

func TestFailedStartRetryWait(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$", ace("admin", impl.RightAll))
	mustStartService(t, g, "svc-a", "admin", "req-1", 10)
	failed := mustCompleteStart(t, g, "svc-a", false, 10)
	if failed.Outcome != "failed" {
		t.Fatalf("failure outcome = %q, want failed", failed.Outcome)
	}
	rec := mustServiceRecord(t, g, "svc-a")
	if rec.State != impl.ServiceStopped || rec.StartDeadline != 15 || rec.StartAttempts != 1 {
		t.Fatalf("record after failure = %+v, want stopped with a wait deadline", rec)
	}
	if _, err := g.Start("svc-a", "admin", "req-2", 14); !errors.Is(err, impl.ErrStartThrottled) {
		t.Fatalf("early retry error = %v, want ErrStartThrottled", err)
	}
	retry := mustStartService(t, g, "svc-a", "admin", "req-3", 15)
	if retry.Attempts != 2 {
		t.Fatalf("retry attempts = %d, want 2", retry.Attempts)
	}
	if stats := g.Stats(); stats.StartFailures != 1 {
		t.Fatalf("start failures = %d, want 1", stats.StartFailures)
	}
}

func TestDescriptorChangeTakesEffect(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("alice", impl.RightStart),
		ace("admin", impl.RightAll))
	if err := g.SetDescriptor("svc-a", "alice", []impl.ServiceAce{ace("admin", impl.RightAll)}, 10); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("descriptor change without right error = %v, want ErrAccessDenied", err)
	}
	if err := g.SetDescriptor("svc-a", "admin", []impl.ServiceAce{ace("admin", impl.RightAll)}, 11); err != nil {
		t.Fatalf("SetDescriptor failed: %v", err)
	}
	rec := mustServiceRecord(t, g, "svc-a")
	if rec.DescriptorVersion != 2 {
		t.Fatalf("descriptor version = %d, want 2", rec.DescriptorVersion)
	}
	if ok, err := g.Allowed("svc-a", "alice", impl.RightStart); err != nil || ok {
		t.Fatalf("Allowed after descriptor change = %v/%v, want false", ok, err)
	}
	if _, err := g.Start("svc-a", "alice", "req-1", 12); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("start after removal error = %v, want ErrAccessDenied", err)
	}
}

func TestSnapshotRestorePreservesStateAndDeadline(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("alice", impl.RightStart|impl.RightQueryStatus),
		ace("admin", impl.RightAll))
	mustStartService(t, g, "svc-a", "alice", "req-1", 10)
	mustCompleteStart(t, g, "svc-a", false, 10)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewWindowsServiceControlGate(baseServicePolicy())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	rec := mustServiceRecord(t, restored, "svc-a")
	if rec.State != impl.ServiceStopped || rec.StartDeadline != 15 || rec.Identity != "svc-a$" {
		t.Fatalf("restored record = %+v, want the failed start state", rec)
	}
	if ok, err := restored.Allowed("svc-a", "alice", impl.RightStart); err != nil || !ok {
		t.Fatalf("restored Allowed(start) = %v/%v, want true", ok, err)
	}
	if _, err := restored.Start("svc-a", "alice", "req-2", 12); !errors.Is(err, impl.ErrStartThrottled) {
		t.Fatalf("early retry after restore error = %v, want ErrStartThrottled", err)
	}
	mustStartService(t, restored, "svc-a", "alice", "req-3", 15)
}

func TestRestoreRejectsBadSnapshotAndStats(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$",
		ace("alice", impl.RightQueryStatus),
		ace("admin", impl.RightAll))
	if _, err := g.Start("svc-a", "alice", "req-1", 10); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("denied start error = %v, want ErrAccessDenied", err)
	}
	before := mustServiceRecord(t, g, "svc-a")
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if after := mustServiceRecord(t, g, "svc-a"); after != before {
		t.Fatalf("record changed after bad restore:\n%+v\n%+v", before, after)
	}
	stats := g.Stats()
	if stats.Services != 1 || stats.Denied != 1 {
		t.Fatalf("stats = %+v, want one service and one denial", stats)
	}
}
