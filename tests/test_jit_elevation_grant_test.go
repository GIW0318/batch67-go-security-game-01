package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-jit-elevation-grant"
)

func testElevationConfig() impl.ElevationConfig {
	return impl.ElevationConfig{
		MaxGrantRounds: 8,
		ApproverRoles:  4,
		MaxGrants:      8,
		ReapBudget:     4,
	}
}

func newElevationGate(t *testing.T, cfg impl.ElevationConfig) *impl.ElevationGate {
	t.Helper()
	return impl.NewElevationGate(cfg)
}

func declareRole(t *testing.T, gate *impl.ElevationGate, role string) {
	t.Helper()
	if err := gate.DeclareRole(role); err != nil {
		t.Fatalf("DeclareRole(%s): %v", role, err)
	}
}

func assignRole(t *testing.T, gate *impl.ElevationGate, principal, role string) impl.RoleAssignment {
	t.Helper()
	assignment, err := gate.AssignRole(principal, role)
	if err != nil {
		t.Fatalf("AssignRole(%s, %s): %v", principal, role, err)
	}
	return assignment
}

func approveGrant(t *testing.T, gate *impl.ElevationGate, subject, role, approver string) impl.Grant {
	t.Helper()
	grant, err := gate.Approve(subject, role, approver)
	if err != nil {
		t.Fatalf("Approve(%s, %s, %s): %v", subject, role, approver, err)
	}
	return grant
}

func activateGrant(t *testing.T, gate *impl.ElevationGate, grantID string) impl.ActivationReport {
	t.Helper()
	report, err := gate.Activate(grantID)
	if err != nil {
		t.Fatalf("Activate(%s): %v", grantID, err)
	}
	return report
}

func setupApprover(t *testing.T, gate *impl.ElevationGate) {
	t.Helper()
	declareRole(t, gate, impl.ApproverRole)
	declareRole(t, gate, "role-db")
	assignRole(t, gate, "bob", impl.ApproverRole)
}

func TestNewElevationGateStartsEmpty(t *testing.T) {
	cfg := testElevationConfig()
	gate := newElevationGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.GrantCount(); got != 0 {
		t.Fatalf("GrantCount() = %d, want no grants", got)
	}
	if got := gate.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want no active grants", got)
	}
	if got := gate.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want no pending grants", got)
	}
	if got := gate.RoleCount(); got != 0 {
		t.Fatalf("RoleCount() = %d, want no roles", got)
	}
	if got := gate.AssignmentCount(); got != 0 {
		t.Fatalf("AssignmentCount() = %d, want no assignments", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if got := gate.Roles(); len(got) != 0 {
		t.Fatalf("Roles() = %+v, want none", got)
	}
	if _, ok := gate.Grant("grant-1"); ok {
		t.Fatal("Grant reported a grant that was never approved")
	}
	if got := gate.Grants(); len(got) != 0 {
		t.Fatalf("Grants() = %+v, want none", got)
	}
	if got := gate.GrantsBySubject("alice"); len(got) != 0 {
		t.Fatalf("GrantsBySubject(alice) = %+v, want none", got)
	}
	if got := gate.GrantsByState(impl.GrantPending); len(got) != 0 {
		t.Fatalf("GrantsByState(pending) = %+v, want none", got)
	}
	if got := gate.RoleVersion("bob", impl.ApproverRole); got != 0 {
		t.Fatalf("RoleVersion(bob, approver) = %d, want 0", got)
	}
	if gate.HasRole("bob", impl.ApproverRole) {
		t.Fatal("HasRole reported an assignment that was never made")
	}
	if got := gate.RolesOf("bob"); len(got) != 0 {
		t.Fatalf("RolesOf(bob) = %+v, want none", got)
	}
	if got := gate.RoleHolders(impl.ApproverRole); len(got) != 0 {
		t.Fatalf("RoleHolders(approver) = %+v, want none", got)
	}
	if gate.Active("grant-1") {
		t.Fatal("Active reported a grant that was never approved")
	}
	stats := gate.Stats()
	if stats.Grants != 0 || stats.Active != 0 || stats.Approved != 0 || stats.Activated != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh gate", stats)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Grants != 0 || audit.Pending != 0 || audit.Active != 0 || audit.RoleAssignments != 0 || audit.Roles != 0 || audit.StaleApprovals != 0 {
		t.Fatalf("Audit() = %+v, want an empty gate", audit)
	}
	setupApprover(t, gate)
	if got := gate.RoleCount(); got != 2 {
		t.Fatalf("RoleCount() = %d, want 2", got)
	}
	if got := gate.RoleVersion("bob", impl.ApproverRole); got != 1 {
		t.Fatalf("RoleVersion(bob, approver) = %d, want 1", got)
	}
	if !gate.HasRole("bob", impl.ApproverRole) {
		t.Fatal("HasRole(bob, approver) = false, want true")
	}
	if got := gate.RolesOf("bob"); len(got) != 1 || got[0] != impl.ApproverRole {
		t.Fatalf("RolesOf(bob) = %+v, want the approver role", got)
	}
	if got := gate.RoleHolders(impl.ApproverRole); len(got) != 1 || got[0] != "bob" {
		t.Fatalf("RoleHolders(approver) = %+v, want bob", got)
	}
	grant := approveGrant(t, gate, "alice", "role-db", "bob")
	if grant.Subject != "alice" || grant.Role != "role-db" || grant.State != impl.GrantPending || grant.ApproverVersion != 1 {
		t.Fatalf("Approve = %+v, want a pending grant at approver version 1", grant)
	}
	report := activateGrant(t, gate, grant.GrantID)
	if report.State != impl.GrantActive || report.ExpiresRound != 8 {
		t.Fatalf("Activate = %+v, want an active grant expiring at round 8", report)
	}
	if !gate.Active(grant.GrantID) {
		t.Fatal("Active(grant) = false, want true")
	}
	if got := gate.RolesOf("alice"); len(got) != 1 || got[0] != "role-db" {
		t.Fatalf("RolesOf(alice) = %+v, want role-db", got)
	}
	stats = gate.Stats()
	if stats.Grants != 1 || stats.Active != 1 || stats.Approved != 1 || stats.Activated != 1 || stats.Round != 0 {
		t.Fatalf("Stats() = %+v, want one active grant", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testElevationConfig()
	gate := newElevationGate(t, cfg)
	wider := cfg
	wider.MaxGrantRounds = 12
	wider.ApproverRoles = 6
	wider.MaxGrants = 12
	wider.ReapBudget = 8
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := gate.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	setupApprover(t, gate)
	first := approveGrant(t, gate, "alice", "role-db", "bob")
	activateGrant(t, gate, first.GrantID)
	approveGrant(t, gate, "bob", "role-db", "bob")
	tight := wider
	tight.MaxGrants = 1
	if err := gate.Configure(tight); !errors.Is(err, impl.ErrGrantLimit) {
		t.Fatalf("Configure below the grant count = %v, want ErrGrantLimit", err)
	}
	tight = wider
	tight.ApproverRoles = 1
	if err := gate.Configure(tight); !errors.Is(err, impl.ErrRoleLimit) {
		t.Fatalf("Configure below the role count = %v, want ErrRoleLimit", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() after rejected configurations = %d, want 4", got)
	}
	if got := gate.Revision(); got != 7 {
		t.Fatalf("Revision() after rejected configurations = %d, want 7", got)
	}
	accepted := wider
	accepted.MaxGrants = 16
	if err := gate.Configure(accepted); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after two accepted configurations", got)
	}
	if got := gate.Revision(); got != 8 {
		t.Fatalf("Revision() = %d, want 8 after two accepted configurations", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testElevationConfig()
	gate := newElevationGate(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ElevationConfig
	}{
		{"zero rounds", impl.ElevationConfig{MaxGrantRounds: 0, ApproverRoles: 4, MaxGrants: 8, ReapBudget: 4}},
		{"negative rounds", impl.ElevationConfig{MaxGrantRounds: -2, ApproverRoles: 4, MaxGrants: 8, ReapBudget: 4}},
		{"zero roles", impl.ElevationConfig{MaxGrantRounds: 8, ApproverRoles: 0, MaxGrants: 8, ReapBudget: 4}},
		{"negative roles", impl.ElevationConfig{MaxGrantRounds: 8, ApproverRoles: -1, MaxGrants: 8, ReapBudget: 4}},
		{"zero grants", impl.ElevationConfig{MaxGrantRounds: 8, ApproverRoles: 4, MaxGrants: 0, ReapBudget: 4}},
		{"negative grants", impl.ElevationConfig{MaxGrantRounds: 8, ApproverRoles: 4, MaxGrants: -3, ReapBudget: 4}},
		{"zero budget", impl.ElevationConfig{MaxGrantRounds: 8, ApproverRoles: 4, MaxGrants: 8, ReapBudget: 0}},
		{"negative budget", impl.ElevationConfig{MaxGrantRounds: 8, ApproverRoles: 4, MaxGrants: 8, ReapBudget: -2}},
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
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.MaxGrants = 10
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestRoleAssignmentLifecycle(t *testing.T) {
	gate := newElevationGate(t, testElevationConfig())
	declareRole(t, gate, impl.ApproverRole)
	declareRole(t, gate, "role-db")
	first := assignRole(t, gate, "bob", impl.ApproverRole)
	if first.Version != 1 || !first.Active || first.Principal != "bob" || first.Role != impl.ApproverRole {
		t.Fatalf("AssignRole = %+v, want an active version 1 assignment", first)
	}
	second := assignRole(t, gate, "bob", "role-db")
	if second.Version != 1 || !second.Active {
		t.Fatalf("AssignRole(role-db) = %+v, want an active version 1 assignment", second)
	}
	roles := gate.RolesOf("bob")
	if len(roles) != 2 || roles[0] != impl.ApproverRole || roles[1] != "role-db" {
		t.Fatalf("RolesOf(bob) = %+v, want both roles in ascending order", roles)
	}
	if got := gate.AssignmentCount(); got != 2 {
		t.Fatalf("AssignmentCount() = %d, want 2", got)
	}
	revoked, err := gate.RevokeRole("bob", impl.ApproverRole)
	if err != nil {
		t.Fatalf("RevokeRole: %v", err)
	}
	if revoked.Active || revoked.Version != 2 {
		t.Fatalf("RevokeRole = %+v, want an inactive version 2 binding", revoked)
	}
	if gate.HasRole("bob", impl.ApproverRole) {
		t.Fatal("HasRole after revocation = true, want false")
	}
	if got := gate.RoleVersion("bob", impl.ApproverRole); got != 2 {
		t.Fatalf("RoleVersion after revocation = %d, want 2", got)
	}
	if got := gate.RolesOf("bob"); len(got) != 1 || got[0] != "role-db" {
		t.Fatalf("RolesOf(bob) = %+v, want role-db only", got)
	}
	if got := gate.RoleHolders(impl.ApproverRole); len(got) != 0 {
		t.Fatalf("RoleHolders(approver) = %+v, want none", got)
	}
	if _, err := gate.RevokeRole("bob", impl.ApproverRole); !errors.Is(err, impl.ErrRoleMissing) {
		t.Fatalf("repeated RevokeRole = %v, want ErrRoleMissing", err)
	}
	again := assignRole(t, gate, "bob", impl.ApproverRole)
	if again.Version != 3 || !again.Active {
		t.Fatalf("AssignRole after revocation = %+v, want version 3", again)
	}
	if got := gate.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after four changes", got)
	}
	if got := gate.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6", got)
	}
	if got := gate.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestApproveAndActivate(t *testing.T) {
	gate := newElevationGate(t, testElevationConfig())
	setupApprover(t, gate)
	grant := approveGrant(t, gate, "alice", "role-db", "bob")
	if grant.GrantID == "" || grant.State != impl.GrantPending || grant.ApproverVersion != 1 || grant.ExpiresRound != 0 {
		t.Fatalf("Approve = %+v, want a pending grant with approver version 1", grant)
	}
	if got := gate.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	report := activateGrant(t, gate, grant.GrantID)
	if report.GrantID != grant.GrantID || report.State != impl.GrantActive || report.ExpiresRound != 8 {
		t.Fatalf("Activate = %+v, want an active grant expiring at round 8", report)
	}
	stored, ok := gate.Grant(grant.GrantID)
	if !ok || stored.State != impl.GrantActive || stored.ActivatedRound != 0 || stored.ExpiresRound != 8 {
		t.Fatalf("Grant = %+v/%v, want an active grant expiring at round 8", stored, ok)
	}
	if !gate.Active(grant.GrantID) {
		t.Fatal("Active(grant) = false, want true")
	}
	if got := gate.RolesOf("alice"); len(got) != 1 || got[0] != "role-db" {
		t.Fatalf("RolesOf(alice) = %+v, want role-db", got)
	}
	if _, err := gate.Activate(grant.GrantID); !errors.Is(err, impl.ErrGrantState) {
		t.Fatalf("repeated Activate = %v, want ErrGrantState", err)
	}
	if err := gate.RevokeGrant(grant.GrantID); err != nil {
		t.Fatalf("RevokeGrant: %v", err)
	}
	if gate.Active(grant.GrantID) {
		t.Fatal("Active after revocation = true, want false")
	}
	revoked, ok := gate.Grant(grant.GrantID)
	if !ok || revoked.State != impl.GrantRevoked {
		t.Fatalf("Grant after revocation = %+v/%v, want revoked", revoked, ok)
	}
	if got := gate.RolesOf("alice"); len(got) != 0 {
		t.Fatalf("RolesOf(alice) after revocation = %+v, want none", got)
	}
	if got := gate.AssignmentCount(); got != 1 {
		t.Fatalf("AssignmentCount() = %d, want the approver only", got)
	}
	stats := gate.Stats()
	if stats.Grants != 1 || stats.Active != 0 || stats.Approved != 1 || stats.Activated != 1 || stats.Revoked != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one approved, activated and revoked grant", stats)
	}
}

func TestTwoPhaseActivation(t *testing.T) {
	gate := newElevationGate(t, testElevationConfig())
	setupApprover(t, gate)
	grant := approveGrant(t, gate, "alice", "role-db", "bob")
	ticket, err := gate.BeginActivate(grant.GrantID)
	if err != nil {
		t.Fatalf("BeginActivate: %v", err)
	}
	if ticket.TicketID == "" || ticket.GrantID != grant.GrantID || ticket.ApproverVersion != 1 {
		t.Fatalf("BeginActivate = %+v, want a ticket for the grant at approver version 1", ticket)
	}
	if gate.Active(grant.GrantID) {
		t.Fatal("Active after BeginActivate = true, want false")
	}
	report, err := gate.CommitActivate(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitActivate: %v", err)
	}
	if report.State != impl.GrantActive || report.ExpiresRound != 8 {
		t.Fatalf("CommitActivate = %+v, want an active grant expiring at round 8", report)
	}
	if _, err := gate.CommitActivate(ticket.TicketID); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("repeated CommitActivate = %v, want ErrTicketUnknown", err)
	}
	second := approveGrant(t, gate, "bob", "role-db", "bob")
	aborted, err := gate.BeginActivate(second.GrantID)
	if err != nil {
		t.Fatalf("BeginActivate(second): %v", err)
	}
	if err := gate.AbortActivate(aborted.TicketID); err != nil {
		t.Fatalf("AbortActivate: %v", err)
	}
	if gate.Active(second.GrantID) {
		t.Fatal("Active after AbortActivate = true, want false")
	}
	if _, err := gate.BeginActivate(grant.GrantID); !errors.Is(err, impl.ErrGrantState) {
		t.Fatalf("BeginActivate on an active grant = %v, want ErrGrantState", err)
	}
	if _, err := gate.CommitActivate("missing"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitActivate(missing) = %v, want ErrTicketUnknown", err)
	}
	if got := gate.GrantCount(); got != 2 {
		t.Fatalf("GrantCount() = %d, want 2", got)
	}
	if got := gate.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount() = %d, want 1", got)
	}
	if got := gate.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if got := gate.Revision(); got != 9 {
		t.Fatalf("Revision() = %d, want 9", got)
	}
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	stats := gate.Stats()
	if stats.Activated != 1 || stats.Aborted != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one activation, one abort and three rejections", stats)
	}
}

func TestAdvanceRoundExpiresGrant(t *testing.T) {
	gate := newElevationGate(t, testElevationConfig())
	setupApprover(t, gate)
	grant := approveGrant(t, gate, "alice", "role-db", "bob")
	activateGrant(t, gate, grant.GrantID)
	first, err := gate.AdvanceRound(3)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if first.Previous != 0 || first.Current != 3 || first.Expired != 0 {
		t.Fatalf("AdvanceRound = %+v, want round 3 without expiry", first)
	}
	if !gate.Active(grant.GrantID) {
		t.Fatal("Active before expiry = false, want true")
	}
	second, err := gate.AdvanceRound(5)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if second.Previous != 3 || second.Current != 8 || second.Expired != 1 {
		t.Fatalf("AdvanceRound = %+v, want one expiry at round 8", second)
	}
	if gate.Active(grant.GrantID) {
		t.Fatal("Active after expiry = true, want false")
	}
	stored, ok := gate.Grant(grant.GrantID)
	if !ok || stored.State != impl.GrantExpired {
		t.Fatalf("Grant after expiry = %+v/%v, want expired", stored, ok)
	}
	if got := gate.RolesOf("alice"); len(got) != 0 {
		t.Fatalf("RolesOf(alice) after expiry = %+v, want none", got)
	}
	if _, err := gate.AdvanceRound(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound by zero = %v, want ErrInvalidArgument", err)
	}
	if got := gate.Round(); got != 8 {
		t.Fatalf("Round() = %d, want 8", got)
	}
	if got := gate.Stats().Expired; got != 1 {
		t.Fatalf("Stats().Expired = %d, want 1", got)
	}
	if got := gate.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7", got)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
}

func TestApproveRejectsInvalidApprovers(t *testing.T) {
	gate := newElevationGate(t, testElevationConfig())
	declareRole(t, gate, impl.ApproverRole)
	declareRole(t, gate, "role-db")
	if _, err := gate.Approve("alice", "role-db", "bob"); !errors.Is(err, impl.ErrApproverMissing) {
		t.Fatalf("Approve without an approver role = %v, want ErrApproverMissing", err)
	}
	assignRole(t, gate, "bob", impl.ApproverRole)
	if _, err := gate.Approve("", "role-db", "bob"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Approve with an empty subject = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Approve("alice", "", "bob"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Approve with an empty role = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Approve("alice", "role-db", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Approve with an empty approver = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Approve("alice", "role-x", "bob"); !errors.Is(err, impl.ErrRoleUndefined) {
		t.Fatalf("Approve for an undeclared role = %v, want ErrRoleUndefined", err)
	}
	grant := approveGrant(t, gate, "alice", "role-db", "bob")
	if grant.State != impl.GrantPending {
		t.Fatalf("Approve = %+v, want a pending grant", grant)
	}
	stats := gate.Stats()
	if stats.Rejected != 5 || stats.Approved != 1 || stats.Grants != 1 {
		t.Fatalf("Stats() = %+v, want five rejections and one grant", stats)
	}
	if got := gate.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4", got)
	}
}

func TestActivateRejectsStaleApprover(t *testing.T) {
	gate := newElevationGate(t, testElevationConfig())
	setupApprover(t, gate)
	grant := approveGrant(t, gate, "alice", "role-db", "bob")
	if _, err := gate.Activate("missing"); !errors.Is(err, impl.ErrGrantMissing) {
		t.Fatalf("Activate(missing) = %v, want ErrGrantMissing", err)
	}
	if _, err := gate.Activate(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Activate with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.RevokeRole("bob", impl.ApproverRole); err != nil {
		t.Fatalf("RevokeRole: %v", err)
	}
	if _, err := gate.Activate(grant.GrantID); !errors.Is(err, impl.ErrApproverStale) {
		t.Fatalf("Activate after the approver role was revoked = %v, want ErrApproverStale", err)
	}
	if _, err := gate.BeginActivate(grant.GrantID); !errors.Is(err, impl.ErrApproverStale) {
		t.Fatalf("BeginActivate after the approver role was revoked = %v, want ErrApproverStale", err)
	}
	if gate.Active(grant.GrantID) {
		t.Fatal("Active after a stale activation = true, want false")
	}
	stored, ok := gate.Grant(grant.GrantID)
	if !ok || stored.State != impl.GrantPending {
		t.Fatalf("Grant after a stale activation = %+v/%v, want pending", stored, ok)
	}
	stats := gate.Stats()
	if stats.Rejected != 4 || stats.Activated != 0 {
		t.Fatalf("Stats() = %+v, want four rejections and no activation", stats)
	}
	if got := gate.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
}

func TestRejectInvalidIdentifiers(t *testing.T) {
	gate := newElevationGate(t, testElevationConfig())
	cases := []struct {
		name string
		call func() error
	}{
		{"empty role", func() error { return gate.DeclareRole("") }},
		{"duplicate role", func() error { return gate.DeclareRole(impl.ApproverRole) }},
		{"empty assign principal", func() error { _, err := gate.AssignRole("", impl.ApproverRole); return err }},
		{"empty assign role", func() error { _, err := gate.AssignRole("bob", ""); return err }},
		{"unknown assign role", func() error { _, err := gate.AssignRole("bob", "role-x"); return err }},
		{"empty revoke principal", func() error { _, err := gate.RevokeRole("", impl.ApproverRole); return err }},
		{"inactive revoke", func() error { _, err := gate.RevokeRole("bob", impl.ApproverRole); return err }},
		{"empty approve", func() error { _, err := gate.Approve("", "role-db", ""); return err }},
		{"empty revoke grant", func() error { return gate.RevokeGrant("") }},
		{"unknown revoke grant", func() error { return gate.RevokeGrant("missing") }},
	}
	declareRole(t, gate, impl.ApproverRole)
	for _, testCase := range cases {
		if err := testCase.call(); !errors.Is(err, impl.ErrInvalidArgument) && !errors.Is(err, impl.ErrRoleExists) && !errors.Is(err, impl.ErrRoleUndefined) && !errors.Is(err, impl.ErrRoleMissing) && !errors.Is(err, impl.ErrGrantMissing) {
			t.Fatalf("%s = %v, want an invalid-argument, role or grant error", testCase.name, err)
		}
	}
	if got := gate.Revision(); got != 1 {
		t.Fatalf("Revision() after rejected calls = %d, want 1", got)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() after rejected calls = %d, want 0", got)
	}
	if got := gate.Stats().Rejected; got != int64(len(cases)) {
		t.Fatalf("Stats().Rejected = %d, want %d", got, len(cases))
	}
}

func TestGrantAndRoleCapacity(t *testing.T) {
	cfg := testElevationConfig()
	cfg.ApproverRoles = 2
	cfg.MaxGrants = 2
	gate := newElevationGate(t, cfg)
	declareRole(t, gate, impl.ApproverRole)
	declareRole(t, gate, "role-db")
	if err := gate.DeclareRole("role-extra"); !errors.Is(err, impl.ErrRoleLimit) {
		t.Fatalf("DeclareRole beyond the role capacity = %v, want ErrRoleLimit", err)
	}
	assignRole(t, gate, "bob", impl.ApproverRole)
	first := approveGrant(t, gate, "alice", "role-db", "bob")
	approveGrant(t, gate, "bob", "role-db", "bob")
	if _, err := gate.Approve("carol", "role-db", "bob"); !errors.Is(err, impl.ErrGrantLimit) {
		t.Fatalf("Approve at the grant capacity = %v, want ErrGrantLimit", err)
	}
	if err := gate.RevokeGrant(first.GrantID); err != nil {
		t.Fatalf("RevokeGrant: %v", err)
	}
	third := approveGrant(t, gate, "carol", "role-db", "bob")
	if third.State != impl.GrantPending {
		t.Fatalf("Approve after freeing a slot = %+v, want pending", third)
	}
	if got := gate.GrantCount(); got != 3 {
		t.Fatalf("GrantCount() = %d, want 3 stored grants", got)
	}
	if got := gate.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() = %d, want 2", got)
	}
	tight := cfg
	tight.MaxGrants = 1
	if err := gate.Configure(tight); !errors.Is(err, impl.ErrGrantLimit) {
		t.Fatalf("Configure below the nonterminal grant count = %v, want ErrGrantLimit", err)
	}
	wider := cfg
	wider.MaxGrants = 4
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	stats := gate.Stats()
	if stats.Rejected != 3 || stats.Approved != 3 || stats.Revoked != 1 {
		t.Fatalf("Stats() = %+v, want three approvals and one revocation", stats)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	if got := gate.Revision(); got != 8 {
		t.Fatalf("Revision() = %d, want 8", got)
	}
}

func TestReapExpiredStaysWithinBudget(t *testing.T) {
	cfg := testElevationConfig()
	cfg.MaxGrantRounds = 2
	cfg.ReapBudget = 2
	cfg.MaxGrants = 8
	gate := newElevationGate(t, cfg)
	declareRole(t, gate, impl.ApproverRole)
	declareRole(t, gate, "role-db")
	assignRole(t, gate, "bob", impl.ApproverRole)
	subjects := []string{"alice", "bob", "carol", "dave"}
	for _, subject := range subjects {
		grant := approveGrant(t, gate, subject, "role-db", "bob")
		activateGrant(t, gate, grant.GrantID)
	}
	if got := gate.ActiveCount(); got != 4 {
		t.Fatalf("ActiveCount() = %d, want 4", got)
	}
	advance, err := gate.AdvanceRound(2)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if advance.Previous != 0 || advance.Current != 2 || advance.Expired != 2 {
		t.Fatalf("AdvanceRound = %+v, want two of four grants expired at round 2", advance)
	}
	if got := gate.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() after the bounded step = %d, want 2", got)
	}
	first, err := gate.ReapExpired()
	if err != nil {
		t.Fatalf("ReapExpired: %v", err)
	}
	if first.Examined != 2 || first.Expired != 2 || first.Kept != 0 || first.BudgetLeft != 0 {
		t.Fatalf("ReapExpired = %+v, want the remaining two expired", first)
	}
	if first.Round != 2 || first.Generation != 8 {
		t.Fatalf("ReapExpired = %+v, want round 2 at generation 8", first)
	}
	if got := gate.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() after reaping = %d, want 0", got)
	}
	empty, err := gate.ReapExpired()
	if err != nil {
		t.Fatalf("empty ReapExpired: %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.BudgetLeft != cfg.ReapBudget || empty.Generation != 8 {
		t.Fatalf("empty ReapExpired = %+v, want no change at generation 8", empty)
	}
	if got := gate.Stats().Expired; got != 4 {
		t.Fatalf("Stats().Expired = %d, want 4", got)
	}
	if got := gate.Revision(); got != 13 {
		t.Fatalf("Revision() = %d, want 13", got)
	}
}

func TestSnapshotRoundTripKeepsGrants(t *testing.T) {
	cfg := testElevationConfig()
	gate := newElevationGate(t, cfg)
	setupApprover(t, gate)
	grant := approveGrant(t, gate, "alice", "role-db", "bob")
	activateGrant(t, gate, grant.GrantID)
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewElevationGate(impl.ElevationConfig{MaxGrantRounds: 1, ApproverRoles: 1, MaxGrants: 1, ReapBudget: 1})
	declareRole(t, fresh, impl.ApproverRole)
	declareRole(t, fresh, "role-db")
	assignRole(t, fresh, "bob", impl.ApproverRole)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after restore = %d, want 5", got)
	}
	if got := fresh.GrantCount(); got != 1 {
		t.Fatalf("GrantCount() after restore = %d, want 1", got)
	}
	if !fresh.Active(grant.GrantID) {
		t.Fatal("Active after restore = false, want true")
	}
	stored, ok := fresh.Grant(grant.GrantID)
	if !ok || stored.State != impl.GrantActive || stored.ApproverVersion != 1 || stored.ExpiresRound != 8 {
		t.Fatalf("Grant after restore = %+v/%v, want the active grant", stored, ok)
	}
	if got := fresh.RolesOf("alice"); len(got) != 1 || got[0] != "role-db" {
		t.Fatalf("RolesOf(alice) after restore = %+v, want role-db", got)
	}
	if got := fresh.AssignmentCount(); got != 2 {
		t.Fatalf("AssignmentCount() after restore = %d, want 2", got)
	}
	next := approveGrant(t, fresh, "carol", "role-db", "bob")
	nextReport := activateGrant(t, fresh, next.GrantID)
	if nextReport.ExpiresRound != 8 {
		t.Fatalf("Activate after restore = %+v, want the restored grant duration", nextReport)
	}
	stats := fresh.Stats()
	if stats.Grants != 2 || stats.Active != 2 {
		t.Fatalf("Stats() after restore = %+v, want two active grants", stats)
	}
	audit, err := fresh.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Grants != 2 || audit.Active != 2 || audit.StaleApprovals != 0 || audit.Mismatched != 0 {
		t.Fatalf("Audit() after restore = %+v, want two valid active grants", audit)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newElevationGate(t, testElevationConfig())
	setupApprover(t, gate)
	grant := approveGrant(t, gate, "alice", "role-db", "bob")
	activateGrant(t, gate, grant.GrantID)
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-elevation-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := gate.GrantCount(); got != 1 {
			t.Fatalf("GrantCount() after payload %d = %d, want 1", i, got)
		}
		if !gate.Active(grant.GrantID) {
			t.Fatalf("Active after payload %d = false, want the live grant", i)
		}
		if got := gate.Generation(); got != 3 {
			t.Fatalf("Generation() after payload %d = %d, want 3", i, got)
		}
		if got := gate.Revision(); got != 5 {
			t.Fatalf("Revision() after payload %d = %d, want 5", i, got)
		}
		if got := gate.RolesOf("alice"); len(got) != 1 {
			t.Fatalf("RolesOf(alice) after payload %d = %+v, want role-db", i, got)
		}
	}
	if err := gate.Restore(good); err != nil {
		t.Fatalf("Restore of a complete payload: %v", err)
	}
	next := approveGrant(t, gate, "carol", "role-db", "bob")
	activateGrant(t, gate, next.GrantID)
	if got := gate.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() after a complete restore = %d, want 2", got)
	}
}

func TestParallelGrantsDistinctSubjects(t *testing.T) {
	cfg := testElevationConfig()
	cfg.MaxGrants = 16
	gate := newElevationGate(t, cfg)
	declareRole(t, gate, impl.ApproverRole)
	declareRole(t, gate, "role-db")
	assignRole(t, gate, "bob", impl.ApproverRole)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			subject := fmt.Sprintf("subject-%02d", n)
			grant, err := gate.Approve(subject, "role-db", "bob")
			if err != nil {
				failures <- fmt.Errorf("Approve(%s): %w", subject, err)
				return
			}
			if _, err := gate.Activate(grant.GrantID); err != nil {
				failures <- fmt.Errorf("Activate(%s): %w", subject, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel grant: %v", err)
	}
	if got := gate.GrantCount(); got != 6 {
		t.Fatalf("GrantCount() = %d, want 6", got)
	}
	if got := gate.ActiveCount(); got != 6 {
		t.Fatalf("ActiveCount() = %d, want 6", got)
	}
	if got := gate.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	for i := 0; i < 6; i++ {
		subject := fmt.Sprintf("subject-%02d", i)
		grants := gate.GrantsBySubject(subject)
		if len(grants) != 1 || grants[0].State != impl.GrantActive || grants[0].ExpiresRound != 8 {
			t.Fatalf("GrantsBySubject(%s) = %+v, want one active grant", subject, grants)
		}
		if got := gate.RolesOf(subject); len(got) != 1 || got[0] != "role-db" {
			t.Fatalf("RolesOf(%s) = %+v, want role-db", subject, got)
		}
	}
	if got := gate.RoleHolders("role-db"); len(got) != 6 {
		t.Fatalf("RoleHolders(role-db) = %+v, want six subjects", got)
	}
	if got := gate.Revision(); got != 15 {
		t.Fatalf("Revision() = %d, want 15", got)
	}
	if got := gate.Generation(); got != 8 {
		t.Fatalf("Generation() = %d, want 8", got)
	}
	stats := gate.Stats()
	if stats.Approved != 6 || stats.Activated != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six approved and activated grants", stats)
	}
}
