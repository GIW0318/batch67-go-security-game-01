package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-device-enrollment-quota"
)

func testEnrollmentConfig() impl.EnrollmentConfig {
	return impl.EnrollmentConfig{
		MaxDevices:     32,
		PerUserCap:     4,
		EvidenceRounds: 8,
		SweepBudget:    4,
	}
}

func newEnrollmentLedger(t *testing.T, cfg impl.EnrollmentConfig) *impl.DeviceEnrollmentLedger {
	t.Helper()
	return impl.NewDeviceEnrollmentLedger(cfg)
}

func enrollDevice(t *testing.T, ledger *impl.DeviceEnrollmentLedger, deviceID, userID, fingerprint string) impl.DeviceEnrollment {
	t.Helper()
	enrollment, err := ledger.Enroll(deviceID, userID, fingerprint)
	if err != nil {
		t.Fatalf("Enroll(%s, %s, %s): %v", deviceID, userID, fingerprint, err)
	}
	return enrollment
}

func attachPostureEvidence(t *testing.T, ledger *impl.DeviceEnrollmentLedger, deviceID, evidenceID string) impl.PostureEvidence {
	t.Helper()
	evidence, err := ledger.AttachEvidence(deviceID, evidenceID)
	if err != nil {
		t.Fatalf("AttachEvidence(%s, %s): %v", deviceID, evidenceID, err)
	}
	return evidence
}

func TestNewEnrollmentLedgerStartsEmpty(t *testing.T) {
	cfg := testEnrollmentConfig()
	ledger := newEnrollmentLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := ledger.Round(); got != 1 {
		t.Fatalf("Round() = %d, want a fresh ledger at round 1", got)
	}
	if got := ledger.DeviceCount(); got != 0 {
		t.Fatalf("DeviceCount() = %d, want 0", got)
	}
	if got := ledger.UserCount(); got != 0 {
		t.Fatalf("UserCount() = %d, want 0", got)
	}
	if got := ledger.EvidenceCount(); got != 0 {
		t.Fatalf("EvidenceCount() = %d, want 0", got)
	}
	if got := ledger.StaleEvidence(); got != 0 {
		t.Fatalf("StaleEvidence() = %d, want 0", got)
	}
	if got := ledger.PendingTickets(); got != 0 {
		t.Fatalf("PendingTickets() = %d, want 0", got)
	}
	if _, ok := ledger.Device("dev-1"); ok {
		t.Fatal("Device(dev-1) reported a device that was never enrolled")
	}
	if got := ledger.Devices(); len(got) != 0 {
		t.Fatalf("Devices() = %+v, want none", got)
	}
	if got := ledger.DevicesByUser("alice"); len(got) != 0 {
		t.Fatalf("DevicesByUser(alice) = %+v, want none", got)
	}
	if _, ok := ledger.UserOf("dev-1"); ok {
		t.Fatal("UserOf(dev-1) reported a binding that was never made")
	}
	if _, ok := ledger.Evidence("dev-1"); ok {
		t.Fatal("Evidence(dev-1) reported posture evidence that was never attached")
	}
	if _, ok := ledger.Ticket("ticket-1"); ok {
		t.Fatal("Ticket(ticket-1) reported a ticket that was never opened")
	}
	stats := ledger.Stats()
	if stats.Devices != 0 || stats.Users != 0 || stats.Evidence != 0 || stats.Indexed != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
}

func TestConfigureEnrollmentBoundsAdvancesGeneration(t *testing.T) {
	cfg := testEnrollmentConfig()
	ledger := newEnrollmentLedger(t, cfg)
	wider := cfg
	wider.MaxDevices = 48
	wider.PerUserCap = 6
	wider.EvidenceRounds = 12
	wider.SweepBudget = 8
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want the unchanged 0", got)
	}
	if got := ledger.Round(); got != 1 {
		t.Fatalf("Round() = %d, want the unchanged 1", got)
	}
	stats := ledger.Stats()
	if stats.Generation != 2 || stats.Devices != 0 {
		t.Fatalf("Stats() = %+v, want generation 2 without devices", stats)
	}
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
}

func TestConfigureRejectsInvalidEnrollmentBounds(t *testing.T) {
	cfg := testEnrollmentConfig()
	ledger := newEnrollmentLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.EnrollmentConfig
	}{
		{"zero devices", impl.EnrollmentConfig{MaxDevices: 0, PerUserCap: 2, EvidenceRounds: 2, SweepBudget: 2}},
		{"negative per user", impl.EnrollmentConfig{MaxDevices: 2, PerUserCap: -1, EvidenceRounds: 2, SweepBudget: 2}},
		{"zero rounds", impl.EnrollmentConfig{MaxDevices: 2, PerUserCap: 2, EvidenceRounds: 0, SweepBudget: 2}},
		{"negative sweep", impl.EnrollmentConfig{MaxDevices: 2, PerUserCap: 2, EvidenceRounds: 2, SweepBudget: -3}},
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
	wider := cfg
	wider.EvidenceRounds = 16
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestEnrollBindsDeviceUserAndFingerprint(t *testing.T) {
	cfg := testEnrollmentConfig()
	ledger := newEnrollmentLedger(t, cfg)
	enrollment := enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
	if enrollment.DeviceID != "dev-1" || enrollment.UserID != "alice" || enrollment.Fingerprint != "fp-1" {
		t.Fatalf("Enroll = %+v, want dev-1 bound to alice under fp-1", enrollment)
	}
	if enrollment.State != impl.EnrollmentActive || enrollment.Round != 1 || enrollment.Revision != 1 || enrollment.Generation != 2 {
		t.Fatalf("Enroll = %+v, want an active device at round 1 and revision 1", enrollment)
	}
	stored, ok := ledger.Device("dev-1")
	if !ok || stored.UserID != "alice" || stored.Fingerprint != "fp-1" {
		t.Fatalf("Device(dev-1) = %+v/%v, want the accepted enrollment", stored, ok)
	}
	if got := ledger.DeviceCount(); got != 1 {
		t.Fatalf("DeviceCount() = %d, want 1", got)
	}
	if got := ledger.UserCount(); got != 1 {
		t.Fatalf("UserCount() = %d, want 1", got)
	}
	if owner, ok := ledger.UserOf("dev-1"); !ok || owner != "alice" {
		t.Fatalf("UserOf(dev-1) = %q/%v, want alice", owner, ok)
	}
	if got := ledger.Devices(); len(got) != 1 || got[0].DeviceID != "dev-1" {
		t.Fatalf("Devices() = %+v, want dev-1", got)
	}
	if got := ledger.DevicesByUser("alice"); len(got) != 1 || got[0].DeviceID != "dev-1" {
		t.Fatalf("DevicesByUser(alice) = %+v, want dev-1", got)
	}
	stats := ledger.Stats()
	if stats.Devices != 1 || stats.Users != 1 || stats.Indexed != 1 || stats.Enrolls != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one enrolled device", stats)
	}
}

func TestPostureEvidenceMakesDeviceCompliant(t *testing.T) {
	cfg := testEnrollmentConfig()
	ledger := newEnrollmentLedger(t, cfg)
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
	evidence := attachPostureEvidence(t, ledger, "dev-1", "ev-1")
	if evidence.DeviceID != "dev-1" || evidence.EvidenceID != "ev-1" || evidence.Round != 1 || evidence.Revision != 2 {
		t.Fatalf("AttachEvidence = %+v, want ev-1 at round 1 and revision 2", evidence)
	}
	if got := ledger.EvidenceCount(); got != 1 {
		t.Fatalf("EvidenceCount() = %d, want 1", got)
	}
	attached, ok := ledger.Evidence("dev-1")
	if !ok || len(attached) != 1 || attached[0].EvidenceID != "ev-1" {
		t.Fatalf("Evidence(dev-1) = %+v/%v, want ev-1", attached, ok)
	}
	verdict, err := ledger.EvaluatePosture("dev-1")
	if err != nil {
		t.Fatalf("EvaluatePosture: %v", err)
	}
	if !verdict.Compliant || verdict.Evidence != 1 || verdict.Reason != impl.PostureCurrent || verdict.Round != 1 {
		t.Fatalf("EvaluatePosture = %+v, want a compliant device", verdict)
	}
	for i := 0; i < cfg.EvidenceRounds; i++ {
		if _, err := ledger.AdvanceRound(); err != nil {
			t.Fatalf("AdvanceRound %d: %v", i, err)
		}
	}
	if got := ledger.Round(); got != 9 {
		t.Fatalf("Round() = %d, want 9", got)
	}
	stale, err := ledger.EvaluatePosture("dev-1")
	if err != nil {
		t.Fatalf("EvaluatePosture after aging: %v", err)
	}
	if stale.Compliant || stale.Evidence != 0 || stale.Reason != impl.PostureStale {
		t.Fatalf("EvaluatePosture after aging = %+v, want a stale verdict", stale)
	}
	if got := ledger.StaleEvidence(); got != 1 {
		t.Fatalf("StaleEvidence() = %d, want 1", got)
	}
	refreshed := attachPostureEvidence(t, ledger, "dev-1", "ev-2")
	if refreshed.Round != 9 || refreshed.Revision != 3 {
		t.Fatalf("AttachEvidence after aging = %+v, want round 9 and revision 3", refreshed)
	}
	current, err := ledger.EvaluatePosture("dev-1")
	if err != nil {
		t.Fatalf("EvaluatePosture after refresh: %v", err)
	}
	if !current.Compliant || current.Evidence != 1 || current.Reason != impl.PostureCurrent {
		t.Fatalf("EvaluatePosture after refresh = %+v, want a compliant device", current)
	}
	stats := ledger.Stats()
	if stats.Evidence != 2 || stats.EvidenceAdded != 2 || stats.Stale != 1 || stats.Enrolls != 1 {
		t.Fatalf("Stats() = %+v, want two evidence records with one stale", stats)
	}
}

func TestTwoPhaseEnrollmentCommitAndAbort(t *testing.T) {
	ledger := newEnrollmentLedger(t, testEnrollmentConfig())
	ticket, err := ledger.BeginEnroll("dev-1", "alice", "fp-1")
	if err != nil {
		t.Fatalf("BeginEnroll: %v", err)
	}
	if ticket.DeviceID != "dev-1" || ticket.UserID != "alice" || ticket.Fingerprint != "fp-1" || ticket.Generation != 1 {
		t.Fatalf("BeginEnroll = %+v, want dev-1 for alice at generation 1", ticket)
	}
	if got := ledger.PendingTickets(); got != 1 {
		t.Fatalf("PendingTickets() = %d, want 1", got)
	}
	if got := ledger.DeviceCount(); got != 0 {
		t.Fatalf("DeviceCount() after BeginEnroll = %d, want 0", got)
	}
	if stored, ok := ledger.Ticket(ticket.TicketID); !ok || stored.DeviceID != "dev-1" {
		t.Fatalf("Ticket(%s) = %+v/%v, want the open ticket", ticket.TicketID, stored, ok)
	}
	enrollment, err := ledger.CommitEnroll(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitEnroll: %v", err)
	}
	if enrollment.DeviceID != "dev-1" || enrollment.Revision != 1 || enrollment.Generation != 2 {
		t.Fatalf("CommitEnroll = %+v, want dev-1 at revision 1", enrollment)
	}
	if got := ledger.PendingTickets(); got != 0 {
		t.Fatalf("PendingTickets() after commit = %d, want 0", got)
	}
	if _, ok := ledger.Ticket(ticket.TicketID); ok {
		t.Fatal("Ticket reported a ticket that was already committed")
	}
	second, err := ledger.BeginEnroll("dev-2", "bob", "fp-2")
	if err != nil {
		t.Fatalf("BeginEnroll(dev-2): %v", err)
	}
	if err := ledger.AbortEnroll(second.TicketID); err != nil {
		t.Fatalf("AbortEnroll: %v", err)
	}
	if got := ledger.DeviceCount(); got != 1 {
		t.Fatalf("DeviceCount() after abort = %d, want the one committed device", got)
	}
	if _, ok := ledger.Ticket(second.TicketID); ok {
		t.Fatal("Ticket reported an aborted ticket")
	}
	if _, err := ledger.CommitEnroll("ticket-unknown"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitEnroll(unknown) = %v, want ErrTicketUnknown", err)
	}
	if err := ledger.AbortEnroll("ticket-unknown"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortEnroll(unknown) = %v, want ErrTicketUnknown", err)
	}
	stats := ledger.Stats()
	if stats.Enrolls != 1 || stats.Rejected != 2 || stats.Devices != 1 {
		t.Fatalf("Stats() = %+v, want one enrollment and two rejections", stats)
	}
}

func TestRebindMovesDeviceBetweenUsers(t *testing.T) {
	cfg := testEnrollmentConfig()
	cfg.MaxDevices = 8
	cfg.PerUserCap = 2
	ledger := newEnrollmentLedger(t, cfg)
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
	enrollDevice(t, ledger, "dev-2", "bob", "fp-2")
	rebound, err := ledger.Rebind("dev-1", "bob")
	if err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	if rebound.UserID != "bob" || rebound.Revision != 3 || rebound.Generation != 4 {
		t.Fatalf("Rebind = %+v, want dev-1 at bob and revision 3", rebound)
	}
	if owner, ok := ledger.UserOf("dev-1"); !ok || owner != "bob" {
		t.Fatalf("UserOf(dev-1) = %q/%v, want bob", owner, ok)
	}
	if got := ledger.DevicesByUser("bob"); len(got) != 2 || got[0].DeviceID != "dev-1" || got[1].DeviceID != "dev-2" {
		t.Fatalf("DevicesByUser(bob) = %+v, want dev-1 before dev-2", got)
	}
	if got := ledger.UserCount(); got != 1 {
		t.Fatalf("UserCount() = %d, want the one user still holding devices", got)
	}
	if _, err := ledger.Unenroll("dev-2"); err != nil {
		t.Fatalf("Unenroll(dev-2): %v", err)
	}
	if got := ledger.DeviceCount(); got != 1 {
		t.Fatalf("DeviceCount() = %d, want 1", got)
	}
	if got := ledger.DevicesByUser("bob"); len(got) != 1 || got[0].DeviceID != "dev-1" {
		t.Fatalf("DevicesByUser(bob) = %+v, want dev-1 only", got)
	}
	if _, err := ledger.Rebind("dev-1", "alice"); err != nil {
		t.Fatalf("Rebind(dev-1, alice): %v", err)
	}
	stats := ledger.Stats()
	if stats.Enrolls != 2 || stats.Rebinds != 2 || stats.Unenrolls != 1 || stats.Devices != 1 {
		t.Fatalf("Stats() = %+v, want two enrollments, two rebinds and one removal", stats)
	}
}

func TestEnrollRejectsInvalidDuplicateAndFingerprint(t *testing.T) {
	ledger := newEnrollmentLedger(t, testEnrollmentConfig())
	if _, err := ledger.Enroll("", "alice", "fp-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty device = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Enroll("dev-1", "", "fp-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty user = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Enroll("dev-1", "alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty fingerprint = %v, want ErrInvalidArgument", err)
	}
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
	if _, err := ledger.Enroll("dev-1", "bob", "fp-2"); !errors.Is(err, impl.ErrDeviceExists) {
		t.Fatalf("duplicate Enroll = %v, want ErrDeviceExists", err)
	}
	if _, err := ledger.Enroll("dev-2", "bob", "fp-1"); !errors.Is(err, impl.ErrFingerprintTaken) {
		t.Fatalf("Enroll with a bound fingerprint = %v, want ErrFingerprintTaken", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 5 || stats.Devices != 1 || stats.Enrolls != 1 {
		t.Fatalf("Stats() = %+v, want five rejections and one enrollment", stats)
	}
}

func TestUnenrollAndEvidenceRejectUnknown(t *testing.T) {
	ledger := newEnrollmentLedger(t, testEnrollmentConfig())
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
	if _, err := ledger.Unenroll(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Unenroll with an empty device = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Unenroll("dev-x"); !errors.Is(err, impl.ErrDeviceMissing) {
		t.Fatalf("Unenroll(dev-x) = %v, want ErrDeviceMissing", err)
	}
	if _, err := ledger.AttachEvidence("dev-x", "ev-1"); !errors.Is(err, impl.ErrDeviceMissing) {
		t.Fatalf("AttachEvidence(dev-x) = %v, want ErrDeviceMissing", err)
	}
	if _, err := ledger.AttachEvidence("", "ev-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AttachEvidence with an empty device = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.AttachEvidence("dev-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AttachEvidence with an empty evidence = %v, want ErrInvalidArgument", err)
	}
	attachPostureEvidence(t, ledger, "dev-1", "ev-1")
	if _, err := ledger.AttachEvidence("dev-1", "ev-1"); !errors.Is(err, impl.ErrEvidenceExists) {
		t.Fatalf("duplicate AttachEvidence = %v, want ErrEvidenceExists", err)
	}
	if _, err := ledger.EvaluatePosture("dev-x"); !errors.Is(err, impl.ErrDeviceMissing) {
		t.Fatalf("EvaluatePosture(dev-x) = %v, want ErrDeviceMissing", err)
	}
	if _, err := ledger.EvaluatePosture(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("EvaluatePosture with an empty device = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 8 || stats.Devices != 1 || stats.Evidence != 1 {
		t.Fatalf("Stats() = %+v, want eight rejections and one evidence record", stats)
	}
}

func TestRebindRejectsInvalidAndUnknown(t *testing.T) {
	ledger := newEnrollmentLedger(t, testEnrollmentConfig())
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
	if _, err := ledger.Rebind("", "bob"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Rebind with an empty device = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Rebind("dev-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Rebind with an empty user = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Rebind("dev-x", "bob"); !errors.Is(err, impl.ErrDeviceMissing) {
		t.Fatalf("Rebind(dev-x) = %v, want ErrDeviceMissing", err)
	}
	if _, err := ledger.Rebind("dev-1", "alice"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Rebind to the same user = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 4 || stats.Rebinds != 0 || stats.Devices != 1 {
		t.Fatalf("Stats() = %+v, want four rejections without rebinds", stats)
	}
}

func TestDeviceCapRejectsExtraEnrollment(t *testing.T) {
	cfg := testEnrollmentConfig()
	cfg.MaxDevices = 8
	cfg.PerUserCap = 8
	ledger := newEnrollmentLedger(t, cfg)
	for i := 0; i < 8; i++ {
		enrollDevice(t, ledger, fmt.Sprintf("dev-%02d", i), fmt.Sprintf("user-%02d", i), fmt.Sprintf("fp-%02d", i))
	}
	if _, err := ledger.Enroll("dev-08", "user-08", "fp-08"); !errors.Is(err, impl.ErrDeviceLimit) {
		t.Fatalf("Enroll beyond the device cap = %v, want ErrDeviceLimit", err)
	}
	if got := ledger.DeviceCount(); got != 8 {
		t.Fatalf("DeviceCount() = %d, want 8", got)
	}
	if _, err := ledger.Unenroll("dev-03"); err != nil {
		t.Fatalf("Unenroll(dev-03): %v", err)
	}
	enrollDevice(t, ledger, "dev-08", "user-08", "fp-08")
	if got := ledger.DeviceCount(); got != 8 {
		t.Fatalf("DeviceCount() after freeing a slot = %d, want 8", got)
	}
	if stored, ok := ledger.Device("dev-08"); !ok || stored.UserID != "user-08" {
		t.Fatalf("Device(dev-08) = %+v/%v, want the replacement enrollment", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Enrolls != 9 || stats.Unenrolls != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want nine enrollments and one rejection", stats)
	}
}

func TestPerUserCapAndSweepBudget(t *testing.T) {
	cfg := testEnrollmentConfig()
	cfg.MaxDevices = 16
	cfg.PerUserCap = 2
	cfg.EvidenceRounds = 4
	cfg.SweepBudget = 2
	ledger := newEnrollmentLedger(t, cfg)
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
	enrollDevice(t, ledger, "dev-2", "alice", "fp-2")
	enrollDevice(t, ledger, "dev-3", "bob", "fp-3")
	if _, err := ledger.Enroll("dev-4", "alice", "fp-4"); !errors.Is(err, impl.ErrUserLimit) {
		t.Fatalf("Enroll beyond the per-user cap = %v, want ErrUserLimit", err)
	}
	attachPostureEvidence(t, ledger, "dev-1", "ev-1")
	attachPostureEvidence(t, ledger, "dev-1", "ev-2")
	attachPostureEvidence(t, ledger, "dev-1", "ev-3")
	for i := 0; i < 5; i++ {
		if _, err := ledger.AdvanceRound(); err != nil {
			t.Fatalf("AdvanceRound %d: %v", i, err)
		}
	}
	if got := ledger.StaleEvidence(); got != 3 {
		t.Fatalf("StaleEvidence() = %d, want 3", got)
	}
	first, err := ledger.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Removed != 2 || first.BudgetLeft != 0 {
		t.Fatalf("Sweep = %+v, want two removed within the budget", first)
	}
	second, err := ledger.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if second.Examined != 1 || second.Removed != 1 || second.BudgetLeft != 1 {
		t.Fatalf("second Sweep = %+v, want the last stale record removed", second)
	}
	third, err := ledger.Sweep()
	if err != nil {
		t.Fatalf("third Sweep: %v", err)
	}
	if third.Examined != 0 || third.Removed != 0 || third.BudgetLeft != cfg.SweepBudget {
		t.Fatalf("third Sweep = %+v, want no work left", third)
	}
	if got := ledger.EvidenceCount(); got != 0 {
		t.Fatalf("EvidenceCount() = %d, want no stale evidence left", got)
	}
	stats := ledger.Stats()
	if stats.Users != 2 || stats.Devices != 3 || stats.Sweeps != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three devices and three sweep passes", stats)
	}
}

func TestSnapshotRoundTripKeepsEnrollments(t *testing.T) {
	cfg := testEnrollmentConfig()
	cfg.MaxDevices = 12
	cfg.PerUserCap = 4
	cfg.EvidenceRounds = 8
	cfg.SweepBudget = 3
	ledger := newEnrollmentLedger(t, cfg)
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
	enrollDevice(t, ledger, "dev-2", "bob", "fp-2")
	attachPostureEvidence(t, ledger, "dev-1", "ev-1")
	if _, err := ledger.AdvanceRound(); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewDeviceEnrollmentLedger(impl.EnrollmentConfig{
		MaxDevices:     3,
		PerUserCap:     1,
		EvidenceRounds: 2,
		SweepBudget:    1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore = %d, want 5", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.Round(); got != 2 {
		t.Fatalf("Round() after restore = %d, want 2", got)
	}
	if got := fresh.DeviceCount(); got != 2 {
		t.Fatalf("DeviceCount() after restore = %d, want 2", got)
	}
	if got := fresh.UserCount(); got != 2 {
		t.Fatalf("UserCount() after restore = %d, want 2", got)
	}
	first, ok := fresh.Device("dev-1")
	if !ok || first.UserID != "alice" || first.Fingerprint != "fp-1" || first.Round != 1 || first.Revision != 1 || first.Generation != 2 {
		t.Fatalf("Device(dev-1) after restore = %+v/%v, want the original binding", first, ok)
	}
	second, ok := fresh.Device("dev-2")
	if !ok || second.UserID != "bob" || second.Fingerprint != "fp-2" || second.Revision != 2 {
		t.Fatalf("Device(dev-2) after restore = %+v/%v, want bob's device", second, ok)
	}
	evidence, ok := fresh.Evidence("dev-1")
	if !ok || len(evidence) != 1 || evidence[0].EvidenceID != "ev-1" || evidence[0].Round != 1 {
		t.Fatalf("Evidence(dev-1) after restore = %+v/%v, want ev-1", evidence, ok)
	}
	if owner, ok := fresh.UserOf("dev-1"); !ok || owner != "alice" {
		t.Fatalf("UserOf(dev-1) after restore = %q/%v, want alice", owner, ok)
	}
	if owner, ok := fresh.UserOf("dev-2"); !ok || owner != "bob" {
		t.Fatalf("UserOf(dev-2) after restore = %q/%v, want bob", owner, ok)
	}
	next := enrollDevice(t, fresh, "dev-3", "carol", "fp-3")
	if next.Revision != 4 || next.Generation != 6 {
		t.Fatalf("Enroll after restore = %+v, want revision 4 at generation 6", next)
	}
	stats := fresh.Stats()
	if stats.Devices != 3 || stats.Users != 3 || stats.Enrolls != 3 || stats.EvidenceAdded != 1 {
		t.Fatalf("Stats() after restore = %+v, want three devices and one evidence record", stats)
	}
}

func TestRestoreRejectsUnreadableEnrollmentPayload(t *testing.T) {
	ledger := newEnrollmentLedger(t, testEnrollmentConfig())
	enrollDevice(t, ledger, "dev-1", "alice", "fp-1")
	attachPostureEvidence(t, ledger, "dev-1", "ev-1")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-device-enrollment-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := ledger.DeviceCount(); got != 1 {
			t.Fatalf("DeviceCount() after rejected payload %d = %d, want 1", i, got)
		}
		stored, ok := ledger.Device("dev-1")
		if !ok || stored.UserID != "alice" || stored.Fingerprint != "fp-1" {
			t.Fatalf("Device(dev-1) after rejected payload %d = %+v/%v, want the live binding", i, stored, ok)
		}
		if got := ledger.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := ledger.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	enrollDevice(t, ledger, "dev-2", "bob", "fp-2")
	if got := ledger.DeviceCount(); got != 2 {
		t.Fatalf("DeviceCount() after the rejected payloads = %d, want 2", got)
	}
	stats := ledger.Stats()
	if stats.Enrolls != 2 || stats.Rejected != 0 || stats.EvidenceAdded != 1 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live ledger untouched", stats)
	}
}

func TestParallelEnrollmentsUseDistinctDevices(t *testing.T) {
	cfg := testEnrollmentConfig()
	cfg.MaxDevices = 16
	cfg.PerUserCap = 4
	ledger := newEnrollmentLedger(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			deviceID := fmt.Sprintf("dev-%d", index)
			userID := fmt.Sprintf("user-%d", index)
			fingerprint := fmt.Sprintf("fp-%d", index)
			if _, err := ledger.Enroll(deviceID, userID, fingerprint); err != nil {
				failures <- fmt.Errorf("Enroll(%s): %w", deviceID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel enrollment: %v", err)
	}
	for i := 0; i < 6; i++ {
		deviceID := fmt.Sprintf("dev-%d", i)
		stored, ok := ledger.Device(deviceID)
		if !ok || stored.UserID != fmt.Sprintf("user-%d", i) || stored.Fingerprint != fmt.Sprintf("fp-%d", i) {
			t.Fatalf("Device(%s) = %+v/%v, want its own user and fingerprint", deviceID, stored, ok)
		}
	}
	if got := ledger.DeviceCount(); got != 6 {
		t.Fatalf("DeviceCount() = %d, want 6", got)
	}
	if got := ledger.UserCount(); got != 6 {
		t.Fatalf("UserCount() = %d, want 6", got)
	}
	if got := ledger.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6", got)
	}
	stats := ledger.Stats()
	if stats.Enrolls != 6 || stats.Rejected != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent enrollments", stats)
	}
}
