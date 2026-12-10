package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-patch-release-signoff"
)

func testSignoffConfig() impl.SignoffConfig {
	return impl.SignoffConfig{
		SignoffQuorum: 2,
		SignoffRounds: 4,
		MaxPatches:    8,
		ApproverCap:   8,
		ExpireBudget:  4,
	}
}

func newReleaseGate(t *testing.T, cfg impl.SignoffConfig) *impl.ReleaseGate {
	t.Helper()
	return impl.NewReleaseGate(cfg)
}

func registerPatch(t *testing.T, gate *impl.ReleaseGate, patchID, version string) impl.Patch {
	t.Helper()
	patch, err := gate.RegisterPatch(patchID, version)
	if err != nil {
		t.Fatalf("RegisterPatch(%s, %s): %v", patchID, version, err)
	}
	return patch
}

func registerApprover(t *testing.T, gate *impl.ReleaseGate, approverID, role string) impl.Approver {
	t.Helper()
	approver, err := gate.RegisterApprover(approverID, role)
	if err != nil {
		t.Fatalf("RegisterApprover(%s, %s): %v", approverID, role, err)
	}
	return approver
}

func beginSignoff(t *testing.T, gate *impl.ReleaseGate, patchID, approverID string) impl.Signoff {
	t.Helper()
	signoff, err := gate.BeginSignoff(patchID, approverID)
	if err != nil {
		t.Fatalf("BeginSignoff(%s, %s): %v", patchID, approverID, err)
	}
	return signoff
}

func commitSignoff(t *testing.T, gate *impl.ReleaseGate, patchID, approverID string) impl.Signoff {
	t.Helper()
	signoff, err := gate.CommitSignoff(patchID, approverID)
	if err != nil {
		t.Fatalf("CommitSignoff(%s, %s): %v", patchID, approverID, err)
	}
	return signoff
}

func publishPatch(t *testing.T, gate *impl.ReleaseGate, patchID string) impl.Release {
	t.Helper()
	release, err := gate.Publish(patchID)
	if err != nil {
		t.Fatalf("Publish(%s): %v", patchID, err)
	}
	return release
}

func TestNewReleaseGateStartsEmpty(t *testing.T) {
	cfg := testSignoffConfig()
	gate := impl.NewReleaseGate(cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() = %d, want a fresh gate at round 0", got)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.PatchCount(); got != 0 {
		t.Fatalf("PatchCount() = %d, want no patches", got)
	}
	if got := gate.ApproverCount(); got != 0 {
		t.Fatalf("ApproverCount() = %d, want no approvers", got)
	}
	if _, ok := gate.Patch("patch-1"); ok {
		t.Fatal("Patch reported a patch that was never registered")
	}
	if _, ok := gate.Approver("approver-a"); ok {
		t.Fatal("Approver reported an approver that was never registered")
	}
	if _, ok := gate.Release("patch-1"); ok {
		t.Fatal("Release reported a release that never happened")
	}
	if got := gate.Patches(); len(got) != 0 {
		t.Fatalf("Patches() = %+v, want none", got)
	}
	if got := gate.Approvers(); len(got) != 0 {
		t.Fatalf("Approvers() = %+v, want none", got)
	}
	if got := gate.Signoffs("patch-1"); len(got) != 0 {
		t.Fatalf("Signoffs(patch-1) = %+v, want none", got)
	}
	if got := gate.PendingSignoffs("patch-1"); len(got) != 0 {
		t.Fatalf("PendingSignoffs(patch-1) = %+v, want none", got)
	}
	if got := gate.Releases(); len(got) != 0 {
		t.Fatalf("Releases() = %+v, want none", got)
	}
	if got := gate.SignoffCount("patch-1"); got != 0 {
		t.Fatalf("SignoffCount(patch-1) = %d, want 0", got)
	}
	stats := gate.Stats()
	if stats.Patches != 0 || stats.Approvers != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	patch := registerPatch(t, gate, "patch-1", "1.0.0")
	if patch.PatchID != "patch-1" || patch.Version != "1.0.0" || patch.State != impl.PatchOpen || patch.Approvers != 0 || patch.Releases != 0 || patch.Revision != 1 {
		t.Fatalf("RegisterPatch = %+v, want an open patch at revision 1", patch)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted registration", got)
	}
	if got := gate.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted registration", got)
	}
	stats = gate.Stats()
	if stats.Patches != 1 || stats.Revision != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one patch", stats)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	cfg := testSignoffConfig()
	gate := newReleaseGate(t, cfg)
	wider := impl.SignoffConfig{SignoffQuorum: 3, SignoffRounds: 8, MaxPatches: 16, ApproverCap: 12, ExpireBudget: 8}
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 because configuration is not a gate revision", got)
	}
	registerApprover(t, gate, "approver-a", "release")
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after one registration", got)
	}
	if got := gate.ApproverCount(); got != 1 {
		t.Fatalf("ApproverCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testSignoffConfig()
	gate := newReleaseGate(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SignoffConfig
	}{
		{"zero quorum", impl.SignoffConfig{SignoffQuorum: 0, SignoffRounds: 2, MaxPatches: 4, ApproverCap: 4, ExpireBudget: 2}},
		{"negative quorum", impl.SignoffConfig{SignoffQuorum: -1, SignoffRounds: 2, MaxPatches: 4, ApproverCap: 4, ExpireBudget: 2}},
		{"zero rounds", impl.SignoffConfig{SignoffQuorum: 1, SignoffRounds: 0, MaxPatches: 4, ApproverCap: 4, ExpireBudget: 2}},
		{"zero patches", impl.SignoffConfig{SignoffQuorum: 1, SignoffRounds: 2, MaxPatches: 0, ApproverCap: 4, ExpireBudget: 2}},
		{"zero approvers", impl.SignoffConfig{SignoffQuorum: 1, SignoffRounds: 2, MaxPatches: 4, ApproverCap: 0, ExpireBudget: 2}},
		{"zero expire budget", impl.SignoffConfig{SignoffQuorum: 1, SignoffRounds: 2, MaxPatches: 4, ApproverCap: 4, ExpireBudget: 0}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := gate.Configure(cfg); err != nil {
		t.Fatalf("Configure(original bounds): %v", err)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestRegisterAndBeginSignoff(t *testing.T) {
	gate := newReleaseGate(t, testSignoffConfig())
	registerPatch(t, gate, "patch-1", "1.0.0")
	registerApprover(t, gate, "approver-a", "release")
	signoff := beginSignoff(t, gate, "patch-1", "approver-a")
	if signoff.PatchID != "patch-1" || signoff.ApproverID != "approver-a" {
		t.Fatalf("BeginSignoff = %+v, want approver-a on patch-1", signoff)
	}
	if signoff.State != impl.SignoffPending || signoff.Round != 0 || signoff.ExpiresAt != 4 {
		t.Fatalf("BeginSignoff = %+v, want a pending signoff expiring at round 4", signoff)
	}
	if signoff.Generation != 4 || signoff.Revision != 3 {
		t.Fatalf("BeginSignoff = %+v, want generation 4 at revision 3", signoff)
	}
	if got := gate.SignoffCount("patch-1"); got != 0 {
		t.Fatalf("SignoffCount(patch-1) = %d, want 0 before the commit", got)
	}
	patch, ok := gate.Patch("patch-1")
	if !ok || patch.Approvers != 0 || patch.State != impl.PatchOpen {
		t.Fatalf("Patch(patch-1) = %+v/%v, want an open patch with no active approval", patch, ok)
	}
	if got := gate.PendingSignoffs("patch-1"); len(got) != 1 || got[0].ApproverID != "approver-a" {
		t.Fatalf("PendingSignoffs(patch-1) = %+v, want approver-a", got)
	}
	if got := gate.Signoffs("patch-1"); len(got) != 1 || got[0].State != impl.SignoffPending {
		t.Fatalf("Signoffs(patch-1) = %+v, want the pending record", got)
	}
	approver, ok := gate.Approver("approver-a")
	if !ok || approver.Signoffs != 0 {
		t.Fatalf("Approver(approver-a) = %+v/%v, want no active approval", approver, ok)
	}
	stats := gate.Stats()
	if stats.Pending != 1 || stats.Active != 0 || stats.Begins != 1 {
		t.Fatalf("Stats() = %+v, want one pending signoff", stats)
	}
}

func TestCommitSignoffCountsQuorum(t *testing.T) {
	gate := newReleaseGate(t, testSignoffConfig())
	registerPatch(t, gate, "patch-1", "1.0.0")
	registerApprover(t, gate, "approver-a", "release")
	beginSignoff(t, gate, "patch-1", "approver-a")
	committed := commitSignoff(t, gate, "patch-1", "approver-a")
	if committed.State != impl.SignoffActive || committed.Round != 0 || committed.ExpiresAt != 4 {
		t.Fatalf("CommitSignoff = %+v, want an active signoff expiring at round 4", committed)
	}
	if committed.Generation != 5 || committed.Revision != 4 {
		t.Fatalf("CommitSignoff = %+v, want generation 5 at revision 4", committed)
	}
	if got := gate.SignoffCount("patch-1"); got != 1 {
		t.Fatalf("SignoffCount(patch-1) = %d, want 1", got)
	}
	patch, ok := gate.Patch("patch-1")
	if !ok || patch.Approvers != 1 {
		t.Fatalf("Patch(patch-1) = %+v/%v, want one active approval", patch, ok)
	}
	approver, ok := gate.Approver("approver-a")
	if !ok || approver.Signoffs != 1 {
		t.Fatalf("Approver(approver-a) = %+v/%v, want one active approval", approver, ok)
	}
	if got := gate.PendingSignoffs("patch-1"); len(got) != 0 {
		t.Fatalf("PendingSignoffs(patch-1) = %+v, want none after the commit", got)
	}
	stats := gate.Stats()
	if stats.Commits != 1 || stats.Active != 1 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want one active signoff and no pending one", stats)
	}
}

func TestPublishWithQuorum(t *testing.T) {
	gate := newReleaseGate(t, testSignoffConfig())
	registerPatch(t, gate, "patch-1", "2.0.0")
	registerApprover(t, gate, "approver-a", "release")
	registerApprover(t, gate, "approver-b", "security")
	beginSignoff(t, gate, "patch-1", "approver-a")
	commitSignoff(t, gate, "patch-1", "approver-a")
	beginSignoff(t, gate, "patch-1", "approver-b")
	commitSignoff(t, gate, "patch-1", "approver-b")
	if got := gate.SignoffCount("patch-1"); got != 2 {
		t.Fatalf("SignoffCount(patch-1) = %d, want 2", got)
	}
	release := publishPatch(t, gate, "patch-1")
	if release.PatchID != "patch-1" || len(release.Approvers) != 2 {
		t.Fatalf("Publish = %+v, want patch-1 with two approvers", release)
	}
	if release.Approvers[0] != "approver-a" || release.Approvers[1] != "approver-b" {
		t.Fatalf("Publish approvers = %+v, want approver-a and approver-b in order", release.Approvers)
	}
	if release.Round != 0 || release.Generation != 9 || release.Revision != 8 {
		t.Fatalf("Publish = %+v, want generation 9 at revision 8", release)
	}
	patch, ok := gate.Patch("patch-1")
	if !ok || patch.State != impl.PatchReleased || patch.Releases != 1 || patch.Approvers != 2 {
		t.Fatalf("Patch(patch-1) = %+v/%v, want a released patch with two approvals", patch, ok)
	}
	if got := gate.Releases(); len(got) != 1 || got[0].PatchID != "patch-1" {
		t.Fatalf("Releases() = %+v, want the patch-1 release", got)
	}
	if _, err := gate.Publish("patch-1"); !errors.Is(err, impl.ErrPatchState) {
		t.Fatalf("second Publish = %v, want ErrPatchState", err)
	}
	stats := gate.Stats()
	if stats.Publishes != 1 || stats.Released != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one release and one rejection", stats)
	}
}

func TestRevokePendingThenBeginAgain(t *testing.T) {
	cfg := testSignoffConfig()
	cfg.SignoffQuorum = 1
	gate := newReleaseGate(t, cfg)
	registerPatch(t, gate, "patch-1", "1.0.1")
	registerApprover(t, gate, "approver-a", "release")
	beginSignoff(t, gate, "patch-1", "approver-a")
	revoked, err := gate.RevokeSignoff("patch-1", "approver-a")
	if err != nil {
		t.Fatalf("RevokeSignoff: %v", err)
	}
	if revoked.State != impl.SignoffRevoked {
		t.Fatalf("RevokeSignoff = %+v, want a revoked record", revoked)
	}
	again := beginSignoff(t, gate, "patch-1", "approver-a")
	if again.State != impl.SignoffPending {
		t.Fatalf("BeginSignoff after revocation = %+v, want a fresh pending record", again)
	}
	committed := commitSignoff(t, gate, "patch-1", "approver-a")
	if committed.State != impl.SignoffActive {
		t.Fatalf("CommitSignoff = %+v, want an active record", committed)
	}
	if got := gate.SignoffCount("patch-1"); got != 1 {
		t.Fatalf("SignoffCount(patch-1) = %d, want 1", got)
	}
	release := publishPatch(t, gate, "patch-1")
	if len(release.Approvers) != 1 || release.Approvers[0] != "approver-a" {
		t.Fatalf("Publish = %+v, want approver-a as the only approver", release)
	}
	stats := gate.Stats()
	if stats.Revokes != 1 || stats.Begins != 2 || stats.Commits != 1 || stats.Publishes != 1 {
		t.Fatalf("Stats() = %+v, want one revocation, two begins, one commit and one release", stats)
	}
}

func TestRegisterAndBeginRejectInvalid(t *testing.T) {
	gate := newReleaseGate(t, testSignoffConfig())
	if _, err := gate.RegisterPatch("", "1.0.0"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterPatch with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.RegisterApprover("", "release"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterApprover with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	registerPatch(t, gate, "patch-1", "1.0.0")
	registerApprover(t, gate, "approver-a", "release")
	if _, err := gate.RegisterPatch("patch-1", "1.0.1"); !errors.Is(err, impl.ErrPatchExists) {
		t.Fatalf("duplicate RegisterPatch = %v, want ErrPatchExists", err)
	}
	if _, err := gate.RegisterApprover("approver-a", "security"); !errors.Is(err, impl.ErrApproverExists) {
		t.Fatalf("duplicate RegisterApprover = %v, want ErrApproverExists", err)
	}
	if _, err := gate.BeginSignoff("patch-x", "approver-a"); !errors.Is(err, impl.ErrPatchUnknown) {
		t.Fatalf("BeginSignoff on an unknown patch = %v, want ErrPatchUnknown", err)
	}
	if _, err := gate.BeginSignoff("patch-1", "approver-x"); !errors.Is(err, impl.ErrApproverUnknown) {
		t.Fatalf("BeginSignoff for an unknown approver = %v, want ErrApproverUnknown", err)
	}
	if _, err := gate.BeginSignoff("", "approver-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginSignoff with an empty patch = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.BeginSignoff("patch-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginSignoff with an empty approver = %v, want ErrInvalidArgument", err)
	}
	if got := gate.Stats().Rejected; got != 8 {
		t.Fatalf("Stats().Rejected = %d, want 8", got)
	}
	if got := gate.PatchCount(); got != 1 {
		t.Fatalf("PatchCount() = %d, want 1", got)
	}
	if got := gate.ApproverCount(); got != 1 {
		t.Fatalf("ApproverCount() = %d, want 1", got)
	}
}

func TestSignoffRejectsDuplicateAndMissing(t *testing.T) {
	gate := newReleaseGate(t, testSignoffConfig())
	registerPatch(t, gate, "patch-1", "1.0.0")
	registerApprover(t, gate, "approver-a", "release")
	registerApprover(t, gate, "approver-b", "release")
	beginSignoff(t, gate, "patch-1", "approver-a")
	if _, err := gate.BeginSignoff("patch-1", "approver-a"); !errors.Is(err, impl.ErrSignoffExists) {
		t.Fatalf("duplicate BeginSignoff = %v, want ErrSignoffExists", err)
	}
	if _, err := gate.CommitSignoff("patch-1", "approver-b"); !errors.Is(err, impl.ErrSignoffMissing) {
		t.Fatalf("CommitSignoff without a pending record = %v, want ErrSignoffMissing", err)
	}
	if _, err := gate.RevokeSignoff("patch-1", "approver-b"); !errors.Is(err, impl.ErrSignoffMissing) {
		t.Fatalf("RevokeSignoff without a record = %v, want ErrSignoffMissing", err)
	}
	commitSignoff(t, gate, "patch-1", "approver-a")
	revoked, err := gate.RevokeSignoff("patch-1", "approver-a")
	if err != nil {
		t.Fatalf("RevokeSignoff: %v", err)
	}
	if revoked.State != impl.SignoffRevoked {
		t.Fatalf("RevokeSignoff = %+v, want a revoked record", revoked)
	}
	if _, err := gate.RevokeSignoff("patch-1", "approver-a"); !errors.Is(err, impl.ErrSignoffState) {
		t.Fatalf("repeated RevokeSignoff = %v, want ErrSignoffState", err)
	}
	if got := gate.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
	stored, ok := gate.Patch("patch-1")
	if !ok || stored.State != impl.PatchOpen {
		t.Fatalf("Patch(patch-1) = %+v/%v, want the patch still open", stored, ok)
	}
}

func TestCommitRejectsExpiredPending(t *testing.T) {
	gate := newReleaseGate(t, testSignoffConfig())
	registerPatch(t, gate, "patch-1", "1.0.0")
	registerApprover(t, gate, "approver-a", "release")
	beginSignoff(t, gate, "patch-1", "approver-a")
	if err := gate.AdvanceRound(4); err != nil {
		t.Fatalf("AdvanceRound(4): %v", err)
	}
	if _, err := gate.CommitSignoff("patch-1", "approver-a"); !errors.Is(err, impl.ErrSignoffExpired) {
		t.Fatalf("CommitSignoff of an expired signoff = %v, want ErrSignoffExpired", err)
	}
	if _, err := gate.CommitSignoff("patch-x", "approver-a"); !errors.Is(err, impl.ErrPatchUnknown) {
		t.Fatalf("CommitSignoff on an unknown patch = %v, want ErrPatchUnknown", err)
	}
	if _, err := gate.CommitSignoff("patch-1", "approver-x"); !errors.Is(err, impl.ErrApproverUnknown) {
		t.Fatalf("CommitSignoff for an unknown approver = %v, want ErrApproverUnknown", err)
	}
	expired, err := gate.ExpirePending()
	if err != nil {
		t.Fatalf("ExpirePending: %v", err)
	}
	if expired.Expired != 1 {
		t.Fatalf("ExpirePending = %+v, want one expired pending signoff", expired)
	}
	fresh := beginSignoff(t, gate, "patch-1", "approver-a")
	if fresh.ExpiresAt != 8 {
		t.Fatalf("BeginSignoff at round 4 = %+v, want expiry at round 8", fresh)
	}
	committed := commitSignoff(t, gate, "patch-1", "approver-a")
	if committed.State != impl.SignoffActive {
		t.Fatalf("CommitSignoff = %+v, want an active record", committed)
	}
	if got := gate.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
}

func TestPatchAndApproverCapacity(t *testing.T) {
	cfg := testSignoffConfig()
	cfg.MaxPatches = 2
	cfg.ApproverCap = 2
	gate := newReleaseGate(t, cfg)
	registerPatch(t, gate, "patch-1", "1.0.0")
	registerPatch(t, gate, "patch-2", "1.0.1")
	if _, err := gate.RegisterPatch("patch-3", "1.0.2"); !errors.Is(err, impl.ErrPatchLimit) {
		t.Fatalf("RegisterPatch beyond capacity = %v, want ErrPatchLimit", err)
	}
	registerApprover(t, gate, "approver-a", "release")
	registerApprover(t, gate, "approver-b", "release")
	if _, err := gate.RegisterApprover("approver-c", "release"); !errors.Is(err, impl.ErrApproverLimit) {
		t.Fatalf("RegisterApprover beyond capacity = %v, want ErrApproverLimit", err)
	}
	if got := gate.PatchCount(); got != 2 {
		t.Fatalf("PatchCount() = %d, want 2", got)
	}
	if got := gate.ApproverCount(); got != 2 {
		t.Fatalf("ApproverCount() = %d, want 2", got)
	}
	if got := gate.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
}

func TestExpirePendingStaysWithinBudget(t *testing.T) {
	cfg := testSignoffConfig()
	cfg.SignoffRounds = 2
	cfg.ExpireBudget = 2
	gate := newReleaseGate(t, cfg)
	for i := 1; i <= 5; i++ {
		registerPatch(t, gate, fmt.Sprintf("patch-%d", i), "1.0.0")
		registerApprover(t, gate, fmt.Sprintf("approver-%d", i), "release")
		beginSignoff(t, gate, fmt.Sprintf("patch-%d", i), fmt.Sprintf("approver-%d", i))
	}
	registerPatch(t, gate, "patch-6", "1.0.1")
	registerApprover(t, gate, "approver-6", "release")
	beginSignoff(t, gate, "patch-6", "approver-6")
	commitSignoff(t, gate, "patch-6", "approver-6")
	if err := gate.AdvanceRound(2); err != nil {
		t.Fatalf("AdvanceRound(2): %v", err)
	}
	genBefore := gate.Generation()
	revBefore := gate.Revision()
	first, err := gate.ExpirePending()
	if err != nil {
		t.Fatalf("ExpirePending: %v", err)
	}
	if first.Examined != 2 || first.Expired != 2 || first.Patches != 2 || first.BudgetLeft != 0 {
		t.Fatalf("ExpirePending = %+v, want two pending signoffs expired", first)
	}
	if first.Round != 2 || first.Generation != genBefore+1 || first.Revision != revBefore+1 {
		t.Fatalf("ExpirePending = %+v, want one generation and revision step from %d/%d", first, genBefore, revBefore)
	}
	if got := gate.Stats().Pending; got != 3 {
		t.Fatalf("Stats().Pending = %d, want 3", got)
	}
	second, err := gate.ExpirePending()
	if err != nil {
		t.Fatalf("second ExpirePending: %v", err)
	}
	if second.Examined != 2 || second.Expired != 2 || second.BudgetLeft != 0 {
		t.Fatalf("second ExpirePending = %+v, want the next two pending signoffs", second)
	}
	third, err := gate.ExpirePending()
	if err != nil {
		t.Fatalf("third ExpirePending: %v", err)
	}
	if third.Examined != 1 || third.Expired != 1 || third.BudgetLeft != 1 {
		t.Fatalf("third ExpirePending = %+v, want the last pending signoff", third)
	}
	if got := gate.SignoffCount("patch-6"); got != 1 {
		t.Fatalf("SignoffCount(patch-6) = %d, want the active signoff preserved", got)
	}
	empty, err := gate.ExpirePending()
	if err != nil {
		t.Fatalf("empty ExpirePending: %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.BudgetLeft != cfg.ExpireBudget {
		t.Fatalf("empty ExpirePending = %+v, want no work and the full budget", empty)
	}
	if empty.Generation != genBefore+3 || empty.Revision != revBefore+3 {
		t.Fatalf("empty ExpirePending = %+v, want no generation or revision change", empty)
	}
	if got := gate.Stats().Active; got != 1 {
		t.Fatalf("Stats().Active = %d, want the active signoff preserved", got)
	}
}

func TestSnapshotRoundTripKeepsSignoffs(t *testing.T) {
	cfg := testSignoffConfig()
	gate := newReleaseGate(t, cfg)
	registerPatch(t, gate, "patch-1", "1.0.0")
	registerPatch(t, gate, "patch-2", "1.0.1")
	registerApprover(t, gate, "approver-a", "release")
	registerApprover(t, gate, "approver-b", "security")
	beginSignoff(t, gate, "patch-1", "approver-a")
	commitSignoff(t, gate, "patch-1", "approver-a")
	beginSignoff(t, gate, "patch-1", "approver-b")
	if err := gate.AdvanceRound(1); err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	gen := gate.Generation()
	rev := gate.Revision()
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewReleaseGate(impl.SignoffConfig{SignoffQuorum: 1, SignoffRounds: 1, MaxPatches: 1, ApproverCap: 1, ExpireBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Round(); got != 1 {
		t.Fatalf("Round() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != gen {
		t.Fatalf("Generation() after restore = %d, want %d", got, gen)
	}
	if got := fresh.Revision(); got != rev {
		t.Fatalf("Revision() after restore = %d, want %d", got, rev)
	}
	if got := fresh.PatchCount(); got != 2 {
		t.Fatalf("PatchCount() after restore = %d, want 2", got)
	}
	if got := fresh.ApproverCount(); got != 2 {
		t.Fatalf("ApproverCount() after restore = %d, want 2", got)
	}
	if got := fresh.SignoffCount("patch-1"); got != 1 {
		t.Fatalf("SignoffCount(patch-1) after restore = %d, want 1", got)
	}
	records := fresh.Signoffs("patch-1")
	if len(records) != 2 || records[0].ApproverID != "approver-a" || records[0].State != impl.SignoffActive {
		t.Fatalf("Signoffs(patch-1) after restore = %+v, want the active approver-a record first", records)
	}
	if records[1].ApproverID != "approver-b" || records[1].State != impl.SignoffPending || records[1].ExpiresAt != 4 {
		t.Fatalf("Signoffs(patch-1) after restore = %+v, want the pending approver-b record", records)
	}
	if got := fresh.PendingSignoffs("patch-1"); len(got) != 1 || got[0].ApproverID != "approver-b" {
		t.Fatalf("PendingSignoffs(patch-1) after restore = %+v, want approver-b", got)
	}
	patch, ok := fresh.Patch("patch-1")
	if !ok || patch.Approvers != 1 || patch.State != impl.PatchOpen {
		t.Fatalf("Patch(patch-1) after restore = %+v/%v, want an open patch with one approval", patch, ok)
	}
	commitSignoff(t, fresh, "patch-1", "approver-b")
	release := publishPatch(t, fresh, "patch-1")
	if len(release.Approvers) != 2 || release.Approvers[0] != "approver-a" || release.Approvers[1] != "approver-b" {
		t.Fatalf("Publish after restore = %+v, want approver-a and approver-b", release)
	}
	stats := fresh.Stats()
	if stats.Commits != 2 || stats.Publishes != 1 || stats.Released != 1 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters plus the new commit and release", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newReleaseGate(t, testSignoffConfig())
	registerPatch(t, gate, "patch-1", "1.0.0")
	registerApprover(t, gate, "approver-a", "release")
	beginSignoff(t, gate, "patch-1", "approver-a")
	gen := gate.Generation()
	rev := gate.Revision()
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-signoff-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := gate.Generation(); got != gen {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, gen)
		}
		if got := gate.Revision(); got != rev {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, rev)
		}
		records := gate.Signoffs("patch-1")
		if len(records) != 1 || records[0].State != impl.SignoffPending {
			t.Fatalf("Signoffs(patch-1) after rejected payload %d = %+v, want the live pending record", i, records)
		}
	}
	if _, err := gate.CommitSignoff("patch-1", "approver-a"); err != nil {
		t.Fatalf("CommitSignoff after rejected payloads: %v", err)
	}
}

func TestParallelSignoffsOnDistinctPatches(t *testing.T) {
	cfg := testSignoffConfig()
	cfg.SignoffQuorum = 1
	cfg.MaxPatches = 8
	cfg.ApproverCap = 8
	gate := newReleaseGate(t, cfg)
	for i := 0; i < 6; i++ {
		registerPatch(t, gate, fmt.Sprintf("patch-%d", i), "1.0.0")
		registerApprover(t, gate, fmt.Sprintf("approver-%d", i), "release")
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			patchID := fmt.Sprintf("patch-%d", index)
			approverID := fmt.Sprintf("approver-%d", index)
			if _, err := gate.BeginSignoff(patchID, approverID); err != nil {
				failures <- fmt.Errorf("BeginSignoff(%s): %w", patchID, err)
				return
			}
			if _, err := gate.CommitSignoff(patchID, approverID); err != nil {
				failures <- fmt.Errorf("CommitSignoff(%s): %w", patchID, err)
				return
			}
			if _, err := gate.Publish(patchID); err != nil {
				failures <- fmt.Errorf("Publish(%s): %w", patchID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel signoff: %v", err)
	}
	for i := 0; i < 6; i++ {
		patch, ok := gate.Patch(fmt.Sprintf("patch-%d", i))
		if !ok || patch.State != impl.PatchReleased || patch.Approvers != 1 {
			t.Fatalf("Patch(patch-%d) = %+v/%v, want a released patch with one approval", i, patch, ok)
		}
	}
	stats := gate.Stats()
	if stats.Publishes != 6 || stats.Released != 6 || stats.Commits != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six released patches", stats)
	}
}
