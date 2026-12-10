package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-rbac-policy-cache"
)

func rbacTestConfig() impl.Config {
	return impl.Config{
		MaxRoles:              8,
		MaxBindings:           8,
		MaxPermissionsPerRole: 8,
		RoleRetention:         1,
		BindingRetention:      1,
	}
}

func mustDefineRole(t *testing.T, c *impl.RBACPolicyCache, roleID string, permissions ...string) impl.RoleRecord {
	t.Helper()
	record, err := c.DefineRole(impl.RoleSpec{RoleID: roleID, Permissions: permissions})
	if err != nil {
		t.Fatalf("DefineRole(%q): %v", roleID, err)
	}
	return record
}

func mustBind(t *testing.T, c *impl.RBACPolicyCache, subjectID, roleID string) impl.BindingRecord {
	t.Helper()
	record, err := c.Bind(subjectID, roleID)
	if err != nil {
		t.Fatalf("Bind(%q, %q): %v", subjectID, roleID, err)
	}
	return record
}

func mustCheck(t *testing.T, c *impl.RBACPolicyCache, subjectID, permission string) impl.Decision {
	t.Helper()
	decision, err := c.Check(subjectID, permission)
	if err != nil {
		t.Fatalf("Check(%q, %q): %v", subjectID, permission, err)
	}
	return decision
}

func TestConfigureRejectsDegenerateBounds(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	if err := c.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config(); got != rbacTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterRoleAndBindingCaps(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	cfg := impl.Config{
		MaxRoles:              3,
		MaxBindings:           2,
		MaxPermissionsPerRole: 2,
		RoleRetention:         1,
		BindingRetention:      1,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustDefineRole(t, c, "role-a")
	mustDefineRole(t, c, "role-b")
	mustDefineRole(t, c, "role-c")
	if _, err := c.DefineRole(impl.RoleSpec{RoleID: "role-d"}); !errors.Is(err, impl.ErrRoleCapacity) {
		t.Fatalf("over-capacity define error = %v, want ErrRoleCapacity", err)
	}
	mustBind(t, c, "subject-a", "role-a")
	mustBind(t, c, "subject-a", "role-b")
	if _, err := c.Bind("subject-a", "role-c"); !errors.Is(err, impl.ErrBindingCapacity) {
		t.Fatalf("over-capacity bind error = %v, want ErrBindingCapacity", err)
	}
	if _, err := c.GrantPermission("role-a", "doc:read"); err != nil {
		t.Fatalf("GrantPermission(first): %v", err)
	}
	if _, err := c.GrantPermission("role-a", "doc:write"); err != nil {
		t.Fatalf("GrantPermission(second): %v", err)
	}
	if _, err := c.GrantPermission("role-a", "doc:delete"); !errors.Is(err, impl.ErrPermissionCapacity) {
		t.Fatalf("over-capacity grant error = %v, want ErrPermissionCapacity", err)
	}
	if got := c.RoleCount(); got != 3 {
		t.Fatalf("RoleCount = %d, want 3", got)
	}
	if got := c.BindingCount("subject-a"); got != 2 {
		t.Fatalf("BindingCount = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Roles != 3 || stats.Bindings != 2 || stats.Defined != 3 || stats.Bound != 2 || stats.Grants != 2 {
		t.Fatalf("stats = %+v, want three roles and two bindings", stats)
	}
}

func TestRotateGenerationStampsRolesAndBindings(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	first := mustDefineRole(t, c, "role-first")
	if first.Revision != 1 || first.Generation != 1 || !first.Enabled {
		t.Fatalf("first role = %+v, want an enabled role at revision 1 generation 1", first)
	}
	firstBinding := mustBind(t, c, "subject-first", "role-first")
	if firstBinding.Generation != 1 || firstBinding.Revision != 2 {
		t.Fatalf("first binding = %+v, want generation 1 at revision 2", firstBinding)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := c.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustDefineRole(t, c, "role-second")
	if second.Generation != 2 || second.Revision != 3 {
		t.Fatalf("second role = %+v, want generation 2 at revision 3", second)
	}
	secondBinding := mustBind(t, c, "subject-first", "role-second")
	if secondBinding.Generation != 2 || secondBinding.Revision != 4 {
		t.Fatalf("second binding = %+v, want generation 2 at revision 4", secondBinding)
	}
	if stored, ok := c.Role("role-first"); !ok || stored.Generation != 1 || stored.Revision != 1 {
		t.Fatalf("first role after rotation = %+v/%v, want generation 1", stored, ok)
	}
	if got := c.Revision(); got != 4 {
		t.Fatalf("Revision = %d, want 4", got)
	}
	if stats := c.Stats(); stats.Roles != 2 || stats.Bindings != 2 || stats.Generation != 2 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want two roles and two bindings at generation 2", stats)
	}
}

func TestDefineRoleInstallsPermissionsAndIndex(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	record := mustDefineRole(t, c, "role-main", "doc:read", "doc:write")
	if record.RoleID != "role-main" || record.PermissionCount != 2 || !record.Enabled || record.Revision != 1 || record.Generation != 1 {
		t.Fatalf("defined role = %+v, want an enabled role with two permissions at revision 1", record)
	}
	if got := c.RoleCount(); got != 1 {
		t.Fatalf("RoleCount = %d, want 1", got)
	}
	if got := c.EnabledCount(); got != 1 {
		t.Fatalf("EnabledCount = %d, want 1", got)
	}
	if roles := c.Roles(); len(roles) != 1 || roles[0].RoleID != "role-main" || roles[0].PermissionCount != 2 {
		t.Fatalf("Roles = %+v, want the defined role", roles)
	}
	mustBind(t, c, "subject-main", "role-main")
	decision := mustCheck(t, c, "subject-main", "doc:read")
	if !decision.Allowed || decision.MatchedRole != "role-main" || decision.SubjectID != "subject-main" || decision.Permission != "doc:read" {
		t.Fatalf("decision = %+v, want an allow through role-main", decision)
	}
	if decision.Revision != 2 || decision.Generation != 1 {
		t.Fatalf("decision = %+v, want revision 2 at generation 1", decision)
	}
	stats := c.Stats()
	if stats.Defined != 1 || stats.Bound != 1 || stats.Checks != 1 || stats.Allowed != 1 || stats.Denied != 0 {
		t.Fatalf("stats = %+v, want one define, one bind and one allow", stats)
	}
}

func TestCheckPicksLexicographicallySmallestRole(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	mustDefineRole(t, c, "role-b", "doc:read")
	mustDefineRole(t, c, "role-a", "doc:read")
	mustBind(t, c, "subject-tie", "role-b")
	mustBind(t, c, "subject-tie", "role-a")
	allowed := mustCheck(t, c, "subject-tie", "doc:read")
	if !allowed.Allowed || allowed.MatchedRole != "role-a" {
		t.Fatalf("decision = %+v, want an allow through the lexicographically smaller role", allowed)
	}
	if allowed.Revision != 4 {
		t.Fatalf("decision revision = %d, want 4", allowed.Revision)
	}
	denied := mustCheck(t, c, "subject-tie", "doc:write")
	if denied.Allowed || denied.MatchedRole != "" {
		t.Fatalf("denied decision = %+v, want a default denial", denied)
	}
	stats := c.Stats()
	if stats.Checks != 2 || stats.Allowed != 1 || stats.Denied != 1 {
		t.Fatalf("stats = %+v, want one allow and one denial", stats)
	}
}

func TestGrantPermissionEnablesCheck(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	mustDefineRole(t, c, "role-grant")
	mustBind(t, c, "subject-grant", "role-grant")
	denied := mustCheck(t, c, "subject-grant", "doc:read")
	if denied.Allowed || denied.Revision != 2 {
		t.Fatalf("decision before grant = %+v, want a denial at revision 2", denied)
	}
	granted, err := c.GrantPermission("role-grant", "doc:read")
	if err != nil {
		t.Fatalf("GrantPermission: %v", err)
	}
	if granted.PermissionCount != 1 || granted.Revision != 3 {
		t.Fatalf("granted role = %+v, want one permission at revision 3", granted)
	}
	allowed := mustCheck(t, c, "subject-grant", "doc:read")
	if !allowed.Allowed || allowed.MatchedRole != "role-grant" || allowed.Revision != 3 {
		t.Fatalf("decision after grant = %+v, want an allow at revision 3", allowed)
	}
	if stats := c.Stats(); stats.Grants != 1 || stats.Checks != 2 || stats.Allowed != 1 || stats.Denied != 1 {
		t.Fatalf("stats = %+v, want one grant and one allow", stats)
	}
}

func TestRevokePermissionStopsCheck(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	mustDefineRole(t, c, "role-revoke", "doc:read")
	mustBind(t, c, "subject-revoke", "role-revoke")
	if decision := mustCheck(t, c, "subject-revoke", "doc:read"); !decision.Allowed {
		t.Fatalf("decision before revoke = %+v, want an allow", decision)
	}
	revoked, err := c.RevokePermission("role-revoke", "doc:read")
	if err != nil {
		t.Fatalf("RevokePermission: %v", err)
	}
	if revoked.PermissionCount != 0 || revoked.Revision != 3 {
		t.Fatalf("revoked role = %+v, want no permissions at revision 3", revoked)
	}
	if decision := mustCheck(t, c, "subject-revoke", "doc:read"); decision.Allowed {
		t.Fatalf("decision after revoke = %+v, want a denial", decision)
	}
	if _, err := c.RevokePermission("role-revoke", "doc:read"); !errors.Is(err, impl.ErrPermissionUnknown) {
		t.Fatalf("repeated revoke error = %v, want ErrPermissionUnknown", err)
	}
	stats := c.Stats()
	if stats.Revokes != 1 || stats.Checks != 2 || stats.Allowed != 1 || stats.Denied != 1 {
		t.Fatalf("stats = %+v, want one revoke and one denial", stats)
	}
}

func TestSetRoleEnabledIdempotent(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	mustDefineRole(t, c, "role-toggle", "doc:read")
	mustBind(t, c, "subject-toggle", "role-toggle")
	disabled, err := c.SetRoleEnabled("role-toggle", false)
	if err != nil {
		t.Fatalf("SetRoleEnabled(false): %v", err)
	}
	if disabled.Enabled || disabled.Revision != 3 {
		t.Fatalf("disabled role = %+v, want a disabled role at revision 3", disabled)
	}
	if decision := mustCheck(t, c, "subject-toggle", "doc:read"); decision.Allowed {
		t.Fatalf("decision with disabled role = %+v, want a denial", decision)
	}
	again, err := c.SetRoleEnabled("role-toggle", false)
	if err != nil {
		t.Fatalf("repeated SetRoleEnabled(false): %v", err)
	}
	if again.Revision != 3 {
		t.Fatalf("repeated disable revision = %d, want 3", again.Revision)
	}
	if got := c.Revision(); got != 3 {
		t.Fatalf("revision after repeated disable = %d, want 3", got)
	}
	enabled, err := c.SetRoleEnabled("role-toggle", true)
	if err != nil {
		t.Fatalf("SetRoleEnabled(true): %v", err)
	}
	if !enabled.Enabled || enabled.Revision != 4 {
		t.Fatalf("enabled role = %+v, want an enabled role at revision 4", enabled)
	}
	if decision := mustCheck(t, c, "subject-toggle", "doc:read"); !decision.Allowed || decision.Revision != 4 {
		t.Fatalf("decision after enable = %+v, want an allow at revision 4", decision)
	}
	if stats := c.Stats(); stats.Updates != 2 {
		t.Fatalf("stats = %+v, want exactly two effective updates", stats)
	}
}

func TestRemoveRoleDropsBindingsAndIndex(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	mustDefineRole(t, c, "role-remove", "doc:read")
	mustBind(t, c, "subject-remove", "role-remove")
	if err := c.RemoveRole("role-remove"); err != nil {
		t.Fatalf("RemoveRole: %v", err)
	}
	if _, ok := c.Role("role-remove"); ok {
		t.Fatal("removed role is still reported as live")
	}
	if got := c.RoleCount(); got != 0 {
		t.Fatalf("RoleCount after removal = %d, want 0", got)
	}
	if bindings := c.Bindings("subject-remove"); len(bindings) != 0 {
		t.Fatalf("Bindings after removal = %+v, want none", bindings)
	}
	if got := c.BindingCount("subject-remove"); got != 0 {
		t.Fatalf("BindingCount after removal = %d, want 0", got)
	}
	if c.HasBinding("subject-remove", "role-remove") {
		t.Fatal("removed role still reports a live binding")
	}
	if decision := mustCheck(t, c, "subject-remove", "doc:read"); decision.Allowed {
		t.Fatalf("decision after removal = %+v, want a denial", decision)
	}
	if err := c.RemoveRole("role-remove"); !errors.Is(err, impl.ErrRoleNotFound) {
		t.Fatalf("repeated removal error = %v, want ErrRoleNotFound", err)
	}
	if _, err := c.DefineRole(impl.RoleSpec{RoleID: "role-remove"}); !errors.Is(err, impl.ErrRoleExists) {
		t.Fatalf("redefine over a tombstone error = %v, want ErrRoleExists", err)
	}
	stats := c.Stats()
	if stats.Removals != 1 || stats.Roles != 0 || stats.Bindings != 0 || stats.Checks != 1 || stats.Denied != 1 {
		t.Fatalf("stats = %+v, want one removal and one denial", stats)
	}
}

func TestRejectEmptyAndDuplicateInputs(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	if _, err := c.DefineRole(impl.RoleSpec{RoleID: ""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty role id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.DefineRole(impl.RoleSpec{RoleID: "role-bad", Permissions: []string{""}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty permission error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.DefineRole(impl.RoleSpec{RoleID: "role-bad", Permissions: []string{"doc:read", "doc:read"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate permission error = %v, want ErrInvalidArgument", err)
	}
	mustDefineRole(t, c, "role-dup")
	if _, err := c.DefineRole(impl.RoleSpec{RoleID: "role-dup"}); !errors.Is(err, impl.ErrRoleExists) {
		t.Fatalf("duplicate role error = %v, want ErrRoleExists", err)
	}
	if _, err := c.Bind("", "role-dup"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty subject error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Bind("subject-dup", "role-missing"); !errors.Is(err, impl.ErrRoleNotFound) {
		t.Fatalf("unknown role bind error = %v, want ErrRoleNotFound", err)
	}
	mustBind(t, c, "subject-dup", "role-dup")
	if _, err := c.Bind("subject-dup", "role-dup"); !errors.Is(err, impl.ErrBindingExists) {
		t.Fatalf("duplicate bind error = %v, want ErrBindingExists", err)
	}
	if err := c.Unbind("subject-missing", "role-dup"); !errors.Is(err, impl.ErrBindingNotFound) {
		t.Fatalf("unknown subject unbind error = %v, want ErrBindingNotFound", err)
	}
	if err := c.Unbind("subject-dup", "role-missing"); !errors.Is(err, impl.ErrBindingNotFound) {
		t.Fatalf("unknown role unbind error = %v, want ErrBindingNotFound", err)
	}
	if _, err := c.GrantPermission("role-dup", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty grant error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.GrantPermission("role-missing", "doc:read"); !errors.Is(err, impl.ErrRoleNotFound) {
		t.Fatalf("unknown role grant error = %v, want ErrRoleNotFound", err)
	}
	if _, err := c.RevokePermission("role-missing", "doc:read"); !errors.Is(err, impl.ErrRoleNotFound) {
		t.Fatalf("unknown role revoke error = %v, want ErrRoleNotFound", err)
	}
	if _, err := c.RevokePermission("role-dup", "doc:read"); !errors.Is(err, impl.ErrPermissionUnknown) {
		t.Fatalf("missing permission revoke error = %v, want ErrPermissionUnknown", err)
	}
	if _, err := c.SetRoleEnabled("role-missing", false); !errors.Is(err, impl.ErrRoleNotFound) {
		t.Fatalf("unknown role toggle error = %v, want ErrRoleNotFound", err)
	}
	if _, err := c.Check("", "doc:read"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty check subject error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Check("subject-dup", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty check permission error = %v, want ErrInvalidArgument", err)
	}
	if got := c.RoleCount(); got != 1 {
		t.Fatalf("RoleCount after rejected inputs = %d, want 1", got)
	}
	if got := c.BindingCount("subject-dup"); got != 1 {
		t.Fatalf("BindingCount after rejected inputs = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Roles != 1 || stats.Bindings != 1 || stats.Defined != 1 || stats.Bound != 1 || stats.Grants != 0 {
		t.Fatalf("stats = %+v, want one role and one binding", stats)
	}
}

func TestRoleCapacityStopsAtLimit(t *testing.T) {
	cfg := rbacTestConfig()
	cfg.MaxRoles = 3
	c := impl.NewRBACPolicyCache(cfg)
	mustDefineRole(t, c, "role-cap-a")
	mustDefineRole(t, c, "role-cap-b")
	mustDefineRole(t, c, "role-cap-c")
	if _, err := c.DefineRole(impl.RoleSpec{RoleID: "role-cap-d"}); !errors.Is(err, impl.ErrRoleCapacity) {
		t.Fatalf("over-capacity define error = %v, want ErrRoleCapacity", err)
	}
	if err := c.RemoveRole("role-cap-b"); err != nil {
		t.Fatalf("RemoveRole: %v", err)
	}
	if got := c.RoleCount(); got != 2 {
		t.Fatalf("RoleCount after removal = %d, want 2", got)
	}
	mustDefineRole(t, c, "role-cap-d")
	if got := c.RoleCount(); got != 3 {
		t.Fatalf("RoleCount after reinstall = %d, want 3", got)
	}
	if _, ok := c.Role("role-cap-b"); ok {
		t.Fatal("removed role is still reported as live")
	}
	stats := c.Stats()
	if stats.Defined != 4 || stats.Removals != 1 || stats.Roles != 3 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want four defines and one removal at revision 5", stats)
	}
}

func TestBindingCapacityStopsAtLimit(t *testing.T) {
	cfg := rbacTestConfig()
	cfg.MaxBindings = 3
	c := impl.NewRBACPolicyCache(cfg)
	mustDefineRole(t, c, "role-bind-a")
	mustDefineRole(t, c, "role-bind-b")
	mustBind(t, c, "subject-one", "role-bind-a")
	mustBind(t, c, "subject-one", "role-bind-b")
	mustBind(t, c, "subject-two", "role-bind-a")
	if _, err := c.Bind("subject-two", "role-bind-b"); !errors.Is(err, impl.ErrBindingCapacity) {
		t.Fatalf("over-capacity bind error = %v, want ErrBindingCapacity", err)
	}
	if got := c.BindingCount("subject-two"); got != 1 {
		t.Fatalf("BindingCount(subject-two) = %d, want 1", got)
	}
	if err := c.Unbind("subject-one", "role-bind-a"); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if c.HasBinding("subject-one", "role-bind-a") {
		t.Fatal("unbound role still reports a live binding")
	}
	mustBind(t, c, "subject-two", "role-bind-b")
	if got := c.BindingCount("subject-two"); got != 2 {
		t.Fatalf("BindingCount(subject-two) after bind = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Bound != 4 || stats.Unbound != 1 || stats.Bindings != 3 {
		t.Fatalf("stats = %+v, want four binds and one unbind", stats)
	}
}

func TestCompactReclaimsRoleAndBindingTombstones(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	mustDefineRole(t, c, "role-compact-one")
	mustDefineRole(t, c, "role-compact-two", "doc:read")
	mustBind(t, c, "subject-compact", "role-compact-two")
	if err := c.RemoveRole("role-compact-one"); err != nil {
		t.Fatalf("RemoveRole: %v", err)
	}
	if err := c.Unbind("subject-compact", "role-compact-two"); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedRoles != 0 || report.ReclaimedBindings != 0 || report.RemainingRoles != 1 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedRoles != 1 || report.ReclaimedBindings != 1 || report.RemainingRoles != 1 || report.RemainingBindings != 0 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want both tombstones reclaimed", report)
	}
	redefined := mustDefineRole(t, c, "role-compact-one")
	if redefined.Revision != 6 || redefined.Generation != 3 {
		t.Fatalf("redefined role = %+v, want revision 6 at generation 3", redefined)
	}
	if got := c.RoleCount(); got != 2 {
		t.Fatalf("RoleCount after redefine = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Compactions != 2 || stats.ReclaimedRoles != 1 || stats.ReclaimedBindings != 1 || stats.Roles != 2 || stats.Revision != 6 {
		t.Fatalf("stats = %+v, want two compactions and two live roles", stats)
	}
	if last := c.LastCompaction(); last.ReclaimedRoles != 1 || last.ReclaimedBindings != 1 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestSnapshotRestorePreservesPolicyCache(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	mustDefineRole(t, c, "role-snap-reader", "doc:read")
	mustDefineRole(t, c, "role-snap-writer", "doc:write")
	mustBind(t, c, "subject-snap", "role-snap-reader")
	if _, err := c.SetRoleEnabled("role-snap-writer", false); err != nil {
		t.Fatalf("SetRoleEnabled: %v", err)
	}
	before := mustCheck(t, c, "subject-snap", "doc:read")
	if !before.Allowed || before.MatchedRole != "role-snap-reader" || before.Revision != 4 {
		t.Fatalf("decision before snapshot = %+v, want an allow at revision 4", before)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewRBACPolicyCache(rbacTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("restored generation = %d, want 2", got)
	}
	if got := restored.Revision(); got != 4 {
		t.Fatalf("restored revision = %d, want 4", got)
	}
	if got := restored.RoleCount(); got != 2 {
		t.Fatalf("restored RoleCount = %d, want 2", got)
	}
	if got := restored.EnabledCount(); got != 1 {
		t.Fatalf("restored EnabledCount = %d, want 1", got)
	}
	if got := restored.BindingCount("subject-snap"); got != 1 {
		t.Fatalf("restored BindingCount = %d, want 1", got)
	}
	reader, ok := restored.Role("role-snap-reader")
	if !ok || reader.PermissionCount != 1 || !reader.Enabled || reader.Revision != 1 || reader.Generation != 1 {
		t.Fatalf("restored reader = %+v/%v, want the snapshotted enabled role", reader, ok)
	}
	writer, ok := restored.Role("role-snap-writer")
	if !ok || writer.Enabled || writer.Revision != 4 || writer.Generation != 1 {
		t.Fatalf("restored writer = %+v/%v, want the snapshotted disabled role", writer, ok)
	}
	granted, err := restored.GrantPermission("role-snap-reader", "doc:write")
	if err != nil {
		t.Fatalf("GrantPermission after restore: %v", err)
	}
	if granted.PermissionCount != 2 || granted.Revision != 5 {
		t.Fatalf("granted role after restore = %+v, want two permissions at revision 5", granted)
	}
	after := mustCheck(t, restored, "subject-snap", "doc:write")
	if !after.Allowed || after.MatchedRole != "role-snap-reader" || after.Revision != 5 {
		t.Fatalf("decision after restore = %+v, want an allow at revision 5", after)
	}
	stats := restored.Stats()
	if stats.Defined != 2 || stats.Bound != 1 || stats.Updates != 1 || stats.Grants != 1 || stats.Checks != 2 || stats.Allowed != 2 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one grant and one check", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.RoleCount(); got != 2 {
		t.Fatalf("RoleCount after rejected restore = %d, want 2", got)
	}
	if got := restored.Revision(); got != 5 {
		t.Fatalf("revision after rejected restore = %d, want 5", got)
	}
	if decision := mustCheck(t, restored, "subject-snap", "doc:write"); !decision.Allowed || decision.Revision != 5 {
		t.Fatalf("decision after rejected restore = %+v, want the granted allow", decision)
	}
}

func TestConcurrentGrantDistinctRoles(t *testing.T) {
	c := impl.NewRBACPolicyCache(rbacTestConfig())
	const count = 8
	for i := 0; i < count; i++ {
		mustDefineRole(t, c, fmt.Sprintf("role-concurrent-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			record, err := c.GrantPermission(fmt.Sprintf("role-concurrent-%d", index), fmt.Sprintf("doc:read-%d", index))
			if err != nil {
				failures <- fmt.Errorf("GrantPermission(%d): %w", index, err)
				return
			}
			if record.PermissionCount != 1 {
				failures <- fmt.Errorf("granted role %d = %+v", index, record)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent grant: %v", err)
	}
	if got := c.Revision(); got != 2*count {
		t.Fatalf("Revision = %d, want %d", got, 2*count)
	}
	for i := 0; i < count; i++ {
		record, ok := c.Role(fmt.Sprintf("role-concurrent-%d", i))
		if !ok || record.PermissionCount != 1 || record.Revision < count+1 || record.Revision > 2*count {
			t.Fatalf("role %d = %+v/%v, want one permission at a concurrent revision", i, record, ok)
		}
	}
	stats := c.Stats()
	if stats.Grants != count || stats.Defined != count || stats.Roles != count {
		t.Fatalf("stats = %+v, want %d grants over %d roles", stats, count, count)
	}
}
