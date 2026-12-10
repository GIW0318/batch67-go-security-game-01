package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-device-posture-verdict"
)

func testPostureConfig() impl.Config {
	return impl.Config{
		PolicyVersion: 3,
		MaxDevices:    8,
		VerdictTTL:    8,
	}
}

func newTestPostureGate(t *testing.T, cfg impl.Config) *impl.PostureGate {
	t.Helper()
	return impl.NewPostureGate(cfg)
}

func passingPostureChecks() []impl.PostureCheck {
	return []impl.PostureCheck{
		{Name: "disk-encryption", Passing: true},
		{Name: "patch-level", Passing: true},
	}
}

func failingPostureChecks() []impl.PostureCheck {
	return []impl.PostureCheck{
		{Name: "disk-encryption", Passing: true},
		{Name: "patch-level", Passing: false},
	}
}

func evaluateDevice(t *testing.T, gate *impl.PostureGate, deviceID string, checks []impl.PostureCheck) impl.PostureVerdict {
	t.Helper()
	verdict, err := gate.Evaluate(deviceID, checks, gate.PolicyVersion())
	if err != nil {
		t.Fatalf("Evaluate(%s): %v", deviceID, err)
	}
	return verdict
}

func TestNewPostureGateStartsEmpty(t *testing.T) {
	cfg := testPostureConfig()
	gate := newTestPostureGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.PolicyVersion(); got != 3 {
		t.Fatalf("PolicyVersion() = %d, want 3", got)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.DeviceCount(); got != 0 {
		t.Fatalf("DeviceCount() = %d, want no devices", got)
	}
	if got := gate.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() = %d, want no open tickets", got)
	}
	if _, ok := gate.Verdict("dev-1"); ok {
		t.Fatal("Verdict(dev-1) reported a conclusion for a device that was never evaluated")
	}
	if got := gate.Verdicts(); len(got) != 0 {
		t.Fatalf("Verdicts() = %+v, want no conclusions", got)
	}
	if gate.Compliant("dev-1") {
		t.Fatal("Compliant(dev-1) is true for an unevaluated device")
	}
	if stats := gate.Stats(); stats.Devices != 0 || stats.Evaluations != 0 || stats.Publications != 0 || stats.Policy != 3 {
		t.Fatalf("Stats() = %+v, want a fresh gate at policy 3", stats)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Devices != 0 || audit.Tickets != 0 || audit.Stale != 0 || audit.Policy != 3 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want an empty gate at policy 3", audit)
	}
	verdict := evaluateDevice(t, gate, "dev-1", passingPostureChecks())
	if !verdict.Compliant || verdict.State != impl.PostureCompliant || verdict.PolicyVersion != 3 || verdict.Revision != 1 {
		t.Fatalf("Evaluate = %+v, want a compliant verdict at policy 3 and revision 1", verdict)
	}
	if verdict.Checks != 2 || verdict.Passed != 2 {
		t.Fatalf("Evaluate counts = %d/%d, want two passing checks", verdict.Passed, verdict.Checks)
	}
	if got := gate.DeviceCount(); got != 1 {
		t.Fatalf("DeviceCount() = %d, want 1", got)
	}
	stored, ok := gate.Verdict("dev-1")
	if !ok || stored.State != impl.PostureCompliant || stored.PolicyVersion != 3 {
		t.Fatalf("Verdict(dev-1) = %+v/%v, want the stored compliant verdict", stored, ok)
	}
	if !gate.Compliant("dev-1") {
		t.Fatal("Compliant(dev-1) is false after a compliant evaluation")
	}
	if stats := gate.Stats(); stats.Devices != 1 || stats.Evaluations != 1 || stats.Compliant != 1 {
		t.Fatalf("Stats() = %+v, want one compliant device", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	gate := newTestPostureGate(t, testPostureConfig())
	wider := impl.Config{PolicyVersion: 4, MaxDevices: 6, VerdictTTL: 4}
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.PolicyVersion(); got != 4 {
		t.Fatalf("PolicyVersion() = %d, want 4", got)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	evaluateDevice(t, gate, "dev-1", passingPostureChecks())
	evaluateDevice(t, gate, "dev-2", passingPostureChecks())
	backwards := wider
	backwards.PolicyVersion = 3
	if err := gate.Configure(backwards); !errors.Is(err, impl.ErrVersionOrder) {
		t.Fatalf("Configure with a lower policy version = %v, want ErrVersionOrder", err)
	}
	tooSmall := wider
	tooSmall.MaxDevices = 1
	if err := gate.Configure(tooSmall); !errors.Is(err, impl.ErrDeviceLimit) {
		t.Fatalf("Configure below the evaluated device count = %v, want ErrDeviceLimit", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected configurations = %d, want 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testPostureConfig()
	gate := newTestPostureGate(t, cfg)
	cases := []struct {
		name string
		cfg  impl.Config
	}{
		{"zero policy", impl.Config{PolicyVersion: 0, MaxDevices: 4, VerdictTTL: 4}},
		{"negative policy", impl.Config{PolicyVersion: -2, MaxDevices: 4, VerdictTTL: 4}},
		{"zero devices", impl.Config{PolicyVersion: 3, MaxDevices: 0, VerdictTTL: 4}},
		{"negative devices", impl.Config{PolicyVersion: 3, MaxDevices: -4, VerdictTTL: 4}},
		{"zero ttl", impl.Config{PolicyVersion: 3, MaxDevices: 4, VerdictTTL: 0}},
		{"negative ttl", impl.Config{PolicyVersion: 3, MaxDevices: 4, VerdictTTL: -1}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestEvaluateCompliantDevices(t *testing.T) {
	gate := newTestPostureGate(t, testPostureConfig())
	first := evaluateDevice(t, gate, "dev-1", passingPostureChecks())
	if !first.Compliant || first.State != impl.PostureCompliant || first.Revision != 1 || first.Checks != 2 || first.Passed != 2 {
		t.Fatalf("first Evaluate = %+v, want a compliant verdict at revision 1", first)
	}
	second := evaluateDevice(t, gate, "dev-2", []impl.PostureCheck{
		{Name: "disk-encryption", Passing: true},
		{Name: "patch-level", Passing: true},
		{Name: "screen-lock", Passing: true},
	})
	if !second.Compliant || second.Revision != 2 || second.Checks != 3 {
		t.Fatalf("second Evaluate = %+v, want a compliant verdict at revision 2", second)
	}
	if got := gate.DeviceCount(); got != 2 {
		t.Fatalf("DeviceCount() = %d, want 2", got)
	}
	verdicts := gate.Verdicts()
	if len(verdicts) != 2 || verdicts[0].DeviceID != "dev-1" || verdicts[1].DeviceID != "dev-2" {
		t.Fatalf("Verdicts() = %+v, want dev-1 then dev-2", verdicts)
	}
	if !gate.Compliant("dev-1") || !gate.Compliant("dev-2") {
		t.Fatal("Compliant reported false for devices with compliant verdicts")
	}
	if gate.Compliant("dev-3") {
		t.Fatal("Compliant reported true for a device that was never evaluated")
	}
	if stats := gate.Stats(); stats.Devices != 2 || stats.Compliant != 2 || stats.Evaluations != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two compliant evaluations", stats)
	}
}

func TestEvaluateNonCompliantThenReevaluate(t *testing.T) {
	gate := newTestPostureGate(t, testPostureConfig())
	first := evaluateDevice(t, gate, "dev-1", failingPostureChecks())
	if first.Compliant || first.State != impl.PostureNonCompliant || first.Passed != 1 || first.Checks != 2 || first.Revision != 1 {
		t.Fatalf("Evaluate with a failing check = %+v, want a noncompliant verdict at revision 1", first)
	}
	if gate.Compliant("dev-1") {
		t.Fatal("Compliant(dev-1) is true after a noncompliant verdict")
	}
	if stats := gate.Stats(); stats.NonCompliant != 1 || stats.Compliant != 0 {
		t.Fatalf("Stats() = %+v, want one noncompliant device", stats)
	}
	second := evaluateDevice(t, gate, "dev-1", passingPostureChecks())
	if !second.Compliant || second.State != impl.PostureCompliant || second.Revision != 2 {
		t.Fatalf("re-Evaluate = %+v, want a compliant verdict at revision 2", second)
	}
	if got := gate.DeviceCount(); got != 1 {
		t.Fatalf("DeviceCount() = %d, want one device after re-evaluation", got)
	}
	if !gate.Compliant("dev-1") {
		t.Fatal("Compliant(dev-1) is false after the passing re-evaluation")
	}
	if stats := gate.Stats(); stats.Evaluations != 2 || stats.Compliant != 1 || stats.NonCompliant != 0 {
		t.Fatalf("Stats() = %+v, want two evaluations and one compliant device", stats)
	}
}

func TestPublishPolicyAdvancesVersion(t *testing.T) {
	gate := newTestPostureGate(t, testPostureConfig())
	report, err := gate.PublishPolicy(4)
	if err != nil {
		t.Fatalf("PublishPolicy: %v", err)
	}
	if report.Previous != 3 || report.Current != 4 || report.Invalidated != 0 || report.Generation != 2 || report.Revision != 1 {
		t.Fatalf("PublishPolicy = %+v, want 3 to 4 at generation 2 and revision 1", report)
	}
	if got := gate.PolicyVersion(); got != 4 {
		t.Fatalf("PolicyVersion() = %d, want 4", got)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if _, err := gate.PublishPolicy(4); !errors.Is(err, impl.ErrVersionOrder) {
		t.Fatalf("PublishPolicy to the same version = %v, want ErrVersionOrder", err)
	}
	if _, err := gate.PublishPolicy(2); !errors.Is(err, impl.ErrVersionOrder) {
		t.Fatalf("PublishPolicy backwards = %v, want ErrVersionOrder", err)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected publications = %d, want 2", got)
	}
	verdict := evaluateDevice(t, gate, "dev-1", passingPostureChecks())
	if !verdict.Compliant || verdict.PolicyVersion != 4 || verdict.Revision != 2 {
		t.Fatalf("Evaluate after publication = %+v, want a compliant verdict at policy 4 and revision 2", verdict)
	}
	if stats := gate.Stats(); stats.Publications != 1 || stats.Policy != 4 {
		t.Fatalf("Stats() = %+v, want one publication at policy 4", stats)
	}
}

func TestTwoPhaseEvaluationCommitAndAbort(t *testing.T) {
	gate := newTestPostureGate(t, testPostureConfig())
	ticket, err := gate.BeginEvaluation("dev-1", passingPostureChecks(), gate.PolicyVersion())
	if err != nil {
		t.Fatalf("BeginEvaluation: %v", err)
	}
	if ticket.TicketID == "" || ticket.DeviceID != "dev-1" || ticket.PolicyVersion != 3 || ticket.Checks != 2 || ticket.Passed != 2 {
		t.Fatalf("BeginEvaluation = %+v, want an open ticket for dev-1 at policy 3", ticket)
	}
	if got := gate.TicketCount(); got != 1 {
		t.Fatalf("TicketCount() = %d, want 1", got)
	}
	if got := gate.DeviceCount(); got != 0 {
		t.Fatalf("DeviceCount() = %d, want no stored verdict before the commit", got)
	}
	committed, err := gate.CommitEvaluation(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitEvaluation: %v", err)
	}
	if !committed.Compliant || committed.Revision != 1 || committed.PolicyVersion != 3 {
		t.Fatalf("CommitEvaluation = %+v, want a compliant verdict at revision 1", committed)
	}
	if got := gate.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the commit = %d, want 0", got)
	}
	if got := gate.DeviceCount(); got != 1 {
		t.Fatalf("DeviceCount() after the commit = %d, want 1", got)
	}
	second, err := gate.BeginEvaluation("dev-2", failingPostureChecks(), gate.PolicyVersion())
	if err != nil {
		t.Fatalf("BeginEvaluation(dev-2): %v", err)
	}
	if err := gate.AbortEvaluation(second.TicketID); err != nil {
		t.Fatalf("AbortEvaluation: %v", err)
	}
	if got := gate.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the abort = %d, want 0", got)
	}
	if _, ok := gate.Verdict("dev-2"); ok {
		t.Fatal("Verdict(dev-2) exists after the aborted ticket")
	}
	if got := gate.DeviceCount(); got != 1 {
		t.Fatalf("DeviceCount() after the abort = %d, want 1", got)
	}
	if stats := gate.Stats(); stats.Commits != 1 || stats.Evaluations != 1 {
		t.Fatalf("Stats() = %+v, want one committed evaluation", stats)
	}
}

func TestEvaluationRejectsInvalidInput(t *testing.T) {
	gate := newTestPostureGate(t, testPostureConfig())
	cases := []struct {
		name   string
		device string
		checks []impl.PostureCheck
	}{
		{"empty device", "", passingPostureChecks()},
		{"nil checks", "dev-1", nil},
		{"empty checks", "dev-1", []impl.PostureCheck{}},
		{"unnamed check", "dev-1", []impl.PostureCheck{{Name: "", Passing: true}}},
	}
	for _, testCase := range cases {
		if _, err := gate.Evaluate(testCase.device, testCase.checks, gate.PolicyVersion()); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Evaluate(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
		if _, err := gate.BeginEvaluation(testCase.device, testCase.checks, gate.PolicyVersion()); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("BeginEvaluation(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.DeviceCount(); got != 0 {
		t.Fatalf("DeviceCount() after rejected evaluations = %d, want 0", got)
	}
	if got := gate.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after rejected evaluations = %d, want 0", got)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected evaluations = %d, want 1", got)
	}
	if stats := gate.Stats(); stats.Rejected != 8 {
		t.Fatalf("Stats() = %+v, want eight rejections", stats)
	}
}

func TestForgetRemovesVerdicts(t *testing.T) {
	gate := newTestPostureGate(t, testPostureConfig())
	evaluateDevice(t, gate, "dev-1", passingPostureChecks())
	evaluateDevice(t, gate, "dev-2", passingPostureChecks())
	dropped, err := gate.Forget("dev-1")
	if err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if !dropped {
		t.Fatal("Forget(dev-1) reported no stored verdict")
	}
	if _, ok := gate.Verdict("dev-1"); ok {
		t.Fatal("Verdict(dev-1) survived Forget")
	}
	if gate.Compliant("dev-1") {
		t.Fatal("Compliant(dev-1) is true after Forget")
	}
	if got := gate.DeviceCount(); got != 1 {
		t.Fatalf("DeviceCount() = %d, want 1", got)
	}
	again, err := gate.Forget("dev-1")
	if err != nil {
		t.Fatalf("repeated Forget: %v", err)
	}
	if again {
		t.Fatal("repeated Forget(dev-1) reported a stored verdict")
	}
	count, err := gate.ForgetBatch([]string{"dev-2", "dev-x"})
	if err != nil {
		t.Fatalf("ForgetBatch: %v", err)
	}
	if count != 1 {
		t.Fatalf("ForgetBatch dropped %d verdicts, want 1", count)
	}
	if got := gate.DeviceCount(); got != 0 {
		t.Fatalf("DeviceCount() after the batch = %d, want 0", got)
	}
	if stats := gate.Stats(); stats.Devices != 0 {
		t.Fatalf("Stats() = %+v, want no devices", stats)
	}
}

func TestCommitRejectsUnknownTickets(t *testing.T) {
	gate := newTestPostureGate(t, testPostureConfig())
	if _, err := gate.CommitEvaluation("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitEvaluation(ticket-x) = %v, want ErrTicketUnknown", err)
	}
	if err := gate.AbortEvaluation("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortEvaluation(ticket-x) = %v, want ErrTicketUnknown", err)
	}
	if _, err := gate.CommitEvaluation(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CommitEvaluation with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if err := gate.AbortEvaluation(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AbortEvaluation with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if got := gate.DeviceCount(); got != 0 {
		t.Fatalf("DeviceCount() after unknown tickets = %d, want 0", got)
	}
	if got := gate.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after unknown tickets = %d, want 0", got)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after unknown tickets = %d, want 1", got)
	}
	if stats := gate.Stats(); stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestDeviceCapacityEnforced(t *testing.T) {
	cfg := testPostureConfig()
	cfg.MaxDevices = 2
	gate := newTestPostureGate(t, cfg)
	evaluateDevice(t, gate, "dev-1", passingPostureChecks())
	evaluateDevice(t, gate, "dev-2", passingPostureChecks())
	if _, err := gate.Evaluate("dev-3", passingPostureChecks(), gate.PolicyVersion()); !errors.Is(err, impl.ErrDeviceLimit) {
		t.Fatalf("Evaluate beyond the device capacity = %v, want ErrDeviceLimit", err)
	}
	if got := gate.DeviceCount(); got != 2 {
		t.Fatalf("DeviceCount() = %d, want 2", got)
	}
	revisited := evaluateDevice(t, gate, "dev-1", failingPostureChecks())
	if revisited.Compliant || revisited.Revision != 3 {
		t.Fatalf("re-Evaluate at capacity = %+v, want a noncompliant verdict at revision 3", revisited)
	}
	if _, err := gate.Forget("dev-1"); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	third := evaluateDevice(t, gate, "dev-3", passingPostureChecks())
	if !third.Compliant || third.Revision != 4 {
		t.Fatalf("Evaluate after freeing a slot = %+v, want a compliant verdict at revision 4", third)
	}
	if got := gate.DeviceCount(); got != 2 {
		t.Fatalf("DeviceCount() after freeing a slot = %d, want 2", got)
	}
	if stats := gate.Stats(); stats.Rejected != 1 || stats.Devices != 2 {
		t.Fatalf("Stats() = %+v, want one rejection and two devices", stats)
	}
}

func TestEvictDropsVerdictsBeyondTTL(t *testing.T) {
	cfg := testPostureConfig()
	cfg.MaxDevices = 4
	cfg.VerdictTTL = 2
	gate := newTestPostureGate(t, cfg)
	for i := 0; i < 4; i++ {
		evaluateDevice(t, gate, fmt.Sprintf("dev-%d", i), passingPostureChecks())
	}
	if _, err := gate.PublishPolicy(10); err != nil {
		t.Fatalf("PublishPolicy: %v", err)
	}
	if got := gate.DeviceCount(); got != 4 {
		t.Fatalf("DeviceCount() after publication = %d, want the four stored verdicts", got)
	}
	report, err := gate.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if report.Examined != 4 || report.Evicted != 4 || report.BudgetLeft != 0 {
		t.Fatalf("Evict = %+v, want four examined and four evicted with no budget left", report)
	}
	if report.Generation != 3 {
		t.Fatalf("Evict generation = %d, want 3", report.Generation)
	}
	if got := gate.DeviceCount(); got != 0 {
		t.Fatalf("DeviceCount() after the eviction = %d, want 0", got)
	}
	empty, err := gate.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.BudgetLeft != cfg.MaxDevices || empty.Generation != 3 {
		t.Fatalf("empty Evict = %+v, want no change", empty)
	}
	fresh := evaluateDevice(t, gate, "dev-9", passingPostureChecks())
	if !fresh.Compliant || fresh.PolicyVersion != 10 {
		t.Fatalf("Evaluate after the eviction = %+v, want a compliant verdict at policy 10", fresh)
	}
	kept, err := gate.Evict()
	if err != nil {
		t.Fatalf("Evict after a fresh verdict: %v", err)
	}
	if kept.Examined != 1 || kept.Evicted != 0 || kept.BudgetLeft != cfg.MaxDevices-1 {
		t.Fatalf("Evict with a fresh verdict = %+v, want the fresh verdict kept", kept)
	}
	if stats := gate.Stats(); stats.Evictions != 4 {
		t.Fatalf("Stats() = %+v, want four evictions", stats)
	}
}

func TestSnapshotRoundTripKeepsVerdicts(t *testing.T) {
	cfg := testPostureConfig()
	gate := newTestPostureGate(t, cfg)
	evaluateDevice(t, gate, "dev-1", passingPostureChecks())
	evaluateDevice(t, gate, "dev-2", failingPostureChecks())
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPostureGate(impl.Config{PolicyVersion: 1, MaxDevices: 2, VerdictTTL: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.PolicyVersion(); got != 3 {
		t.Fatalf("PolicyVersion() after restore = %d, want 3", got)
	}
	if got := fresh.Generation(); got != gate.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, gate.Generation())
	}
	if got := fresh.DeviceCount(); got != 2 {
		t.Fatalf("DeviceCount() after restore = %d, want 2", got)
	}
	first, ok := fresh.Verdict("dev-1")
	if !ok || !first.Compliant || first.PolicyVersion != 3 {
		t.Fatalf("Verdict(dev-1) after restore = %+v/%v, want the compliant verdict", first, ok)
	}
	second, ok := fresh.Verdict("dev-2")
	if !ok || second.Compliant || second.State != impl.PostureNonCompliant {
		t.Fatalf("Verdict(dev-2) after restore = %+v/%v, want the noncompliant verdict", second, ok)
	}
	if !fresh.Compliant("dev-1") || fresh.Compliant("dev-2") {
		t.Fatal("Compliant reported the wrong set after restore")
	}
	next := evaluateDevice(t, fresh, "dev-1", failingPostureChecks())
	if next.Compliant || next.Revision != 3 {
		t.Fatalf("Evaluate after restore = %+v, want a noncompliant verdict at revision 3", next)
	}
	if stats := fresh.Stats(); stats.Devices != 2 || stats.Evaluations != 3 {
		t.Fatalf("Stats() after restore = %+v, want two devices and three evaluations", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newTestPostureGate(t, testPostureConfig())
	evaluateDevice(t, gate, "dev-1", passingPostureChecks())
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-posture-verdict"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	generation := gate.Generation()
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := gate.DeviceCount(); got != 1 {
			t.Fatalf("DeviceCount() after rejected payload %d = %d, want 1", i, got)
		}
		if !gate.Compliant("dev-1") {
			t.Fatalf("Compliant(dev-1) turned false after rejected payload %d", i)
		}
		if got := gate.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
		if got := gate.PolicyVersion(); got != 3 {
			t.Fatalf("PolicyVersion() after rejected payload %d = %d, want 3", i, got)
		}
	}
	evaluateDevice(t, gate, "dev-2", passingPostureChecks())
	if got := gate.DeviceCount(); got != 2 {
		t.Fatalf("DeviceCount() after the rejected payloads = %d, want 2", got)
	}
	if stats := gate.Stats(); stats.Rejected != 0 || stats.Devices != 2 {
		t.Fatalf("Stats() after the rejected payloads = %+v, want the live gate untouched", stats)
	}
}

func TestParallelEvaluationsDistinctDevices(t *testing.T) {
	cfg := testPostureConfig()
	cfg.MaxDevices = 16
	gate := newTestPostureGate(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			deviceID := fmt.Sprintf("dev-%d", index)
			if _, err := gate.Evaluate(deviceID, passingPostureChecks(), 3); err != nil {
				failures <- fmt.Errorf("Evaluate(%s): %w", deviceID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel evaluation: %v", err)
	}
	if got := gate.DeviceCount(); got != 6 {
		t.Fatalf("DeviceCount() = %d, want 6", got)
	}
	if got := gate.Verdicts(); len(got) != 6 {
		t.Fatalf("Verdicts() = %+v, want six verdicts", got)
	}
	seen := make(map[uint64]bool, 6)
	highest := uint64(0)
	for i := 0; i < 6; i++ {
		deviceID := fmt.Sprintf("dev-%d", i)
		verdict, ok := gate.Verdict(deviceID)
		if !ok || !verdict.Compliant {
			t.Fatalf("Verdict(%s) = %+v/%v, want a compliant verdict", deviceID, verdict, ok)
		}
		if !gate.Compliant(deviceID) {
			t.Fatalf("Compliant(%s) is false", deviceID)
		}
		if seen[verdict.Revision] {
			t.Fatalf("revision %d was handed out twice", verdict.Revision)
		}
		seen[verdict.Revision] = true
		if verdict.Revision > highest {
			highest = verdict.Revision
		}
	}
	if highest != 6 {
		t.Fatalf("highest revision = %d, want 6", highest)
	}
	if stats := gate.Stats(); stats.Devices != 6 || stats.Evaluations != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent evaluations", stats)
	}
}
