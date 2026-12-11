package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-role-graph-grant"
)

func testGraphConfig() impl.GraphConfig {
	return impl.GraphConfig{
		MaxRoles:       8,
		MaxDepth:       3,
		MaxGrants:      16,
		MaxComparisons: 32,
	}
}

func addTestRole(t *testing.T, g *impl.GrantGraph, id string) impl.Role {
	t.Helper()
	role, err := g.AddRole(id)
	if err != nil {
		t.Fatalf("AddRole(%q) failed: %v", id, err)
	}
	return role
}

func grantTestRole(t *testing.T, g *impl.GrantGraph, principal, role string) impl.Grant {
	t.Helper()
	grant, err := g.Grant(principal, role)
	if err != nil {
		t.Fatalf("Grant(%q, %q) failed: %v", principal, role, err)
	}
	return grant
}

func TestAddRoleRegistersActiveRole(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	role := addTestRole(t, g, "member")
	if role.ID != "member" || role.State != impl.RoleActive {
		t.Fatalf("role = %+v, want an active member role", role)
	}
	view, ok := g.RoleView("member")
	if !ok || view.ID != "member" || view.State != impl.RoleActive {
		t.Fatalf("RoleView = %+v/%v, want the registered role", view, ok)
	}
	if g.Revision() != 1 {
		t.Fatalf("Revision = %d, want 1 after one accepted change", g.Revision())
	}
	stats := g.Stats()
	if stats.Roles != 1 || stats.ActiveRoles != 1 || stats.Grants != 0 || stats.Edges != 0 {
		t.Fatalf("stats = %+v, want one active role and no grants or edges", stats)
	}
}

func TestConfigureReplacesGraphLimits(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	cfg := impl.GraphConfig{
		MaxRoles:       12,
		MaxDepth:       4,
		MaxGrants:      24,
		MaxComparisons: 48,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 10; i++ {
		addTestRole(t, g, fmt.Sprintf("role-%02d", i))
	}
	if stats := g.Stats(); stats.Roles != 10 || stats.ActiveRoles != 10 {
		t.Fatalf("stats = %+v, want ten roles under the new limits", stats)
	}
}

func TestAddPermissionAppearsInRoleView(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	addTestRole(t, g, "viewer")
	if err := g.AddPermission("viewer", "read"); err != nil {
		t.Fatalf("AddPermission failed: %v", err)
	}
	view, ok := g.RoleView("viewer")
	if !ok || len(view.Permissions) != 1 || view.Permissions[0] != "read" {
		t.Fatalf("RoleView = %+v/%v, want the direct read permission", view, ok)
	}
	if stats := g.Stats(); stats.Permissions != 1 {
		t.Fatalf("stats = %+v, want one permission", stats)
	}
}

func TestInheritanceCarriesParentPermissions(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	addTestRole(t, g, "viewer")
	addTestRole(t, g, "member")
	if err := g.AddPermission("viewer", "read"); err != nil {
		t.Fatalf("AddPermission failed: %v", err)
	}
	if err := g.AddInheritance("member", "viewer"); err != nil {
		t.Fatalf("AddInheritance failed: %v", err)
	}
	grantTestRole(t, g, "alice", "member")
	allowed, err := g.Authorize("alice", "read")
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if !allowed {
		t.Fatalf("Authorize(alice, read) = false, want the inherited permission")
	}
	roles, err := g.EffectiveRoles("alice")
	if err != nil {
		t.Fatalf("EffectiveRoles failed: %v", err)
	}
	if len(roles) != 2 {
		t.Fatalf("effective roles = %+v, want member and viewer", roles)
	}
	if stats := g.Stats(); stats.Edges != 1 {
		t.Fatalf("stats = %+v, want one inheritance edge", stats)
	}
}

func TestRevokeDropsEffectivePermission(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	addTestRole(t, g, "viewer")
	if err := g.AddPermission("viewer", "read"); err != nil {
		t.Fatalf("AddPermission failed: %v", err)
	}
	grantTestRole(t, g, "alice", "viewer")
	if err := g.Revoke("alice", "viewer"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	allowed, err := g.Authorize("alice", "read")
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if allowed {
		t.Fatalf("Authorize(alice, read) = true after revoke, want false")
	}
	grants, err := g.PrincipalGrants("alice")
	if err != nil {
		t.Fatalf("PrincipalGrants failed: %v", err)
	}
	if len(grants) != 0 {
		t.Fatalf("grants = %+v, want none after revoke", grants)
	}
	if stats := g.Stats(); stats.ActiveGrants != 0 {
		t.Fatalf("stats = %+v, want no active grants", stats)
	}
}

func TestTwoRolesUnionTheirPermissions(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	addTestRole(t, g, "reader")
	addTestRole(t, g, "writer")
	if err := g.AddPermission("reader", "read"); err != nil {
		t.Fatalf("AddPermission(read) failed: %v", err)
	}
	if err := g.AddPermission("writer", "write"); err != nil {
		t.Fatalf("AddPermission(write) failed: %v", err)
	}
	grantTestRole(t, g, "bob", "reader")
	grantTestRole(t, g, "bob", "writer")
	for _, permission := range []string{"read", "write"} {
		allowed, err := g.Authorize("bob", permission)
		if err != nil {
			t.Fatalf("Authorize(%q) failed: %v", permission, err)
		}
		if !allowed {
			t.Fatalf("Authorize(bob, %q) = false, want true", permission)
		}
	}
	if stats := g.Stats(); stats.ActiveGrants != 2 {
		t.Fatalf("stats = %+v, want two active grants", stats)
	}
}

func TestRemoveRoleDetachesInheritance(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	addTestRole(t, g, "viewer")
	addTestRole(t, g, "member")
	if err := g.AddInheritance("member", "viewer"); err != nil {
		t.Fatalf("AddInheritance failed: %v", err)
	}
	if err := g.RemoveRole("viewer"); err != nil {
		t.Fatalf("RemoveRole failed: %v", err)
	}
	view, ok := g.RoleView("member")
	if !ok || len(view.Parents) != 0 {
		t.Fatalf("RoleView(member) = %+v/%v, want no dangling parent", view, ok)
	}
	if _, ok := g.RoleView("viewer"); ok {
		t.Fatalf("RoleView(viewer) still reports the removed role")
	}
	if stats := g.Stats(); stats.Roles != 1 || stats.Edges != 0 {
		t.Fatalf("stats = %+v, want one role and no edges", stats)
	}
}

func TestAddInheritanceRejectsCycle(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	addTestRole(t, g, "alpha")
	addTestRole(t, g, "beta")
	if err := g.AddInheritance("alpha", "beta"); err != nil {
		t.Fatalf("AddInheritance failed: %v", err)
	}
	if err := g.AddInheritance("beta", "alpha"); !errors.Is(err, impl.ErrInheritanceCycle) {
		t.Fatalf("cyclic inheritance error = %v, want ErrInheritanceCycle", err)
	}
	view, ok := g.RoleView("beta")
	if !ok || len(view.Parents) != 0 {
		t.Fatalf("RoleView(beta) = %+v/%v, want the rejected edge absent", view, ok)
	}
	if stats := g.Stats(); stats.Edges != 1 || stats.CycleRejects != 1 {
		t.Fatalf("stats = %+v, want one edge and one cycle rejection", stats)
	}
}

func TestGrantRejectsUnknownRole(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	if _, err := g.Grant("alice", "ghost"); !errors.Is(err, impl.ErrRoleNotFound) {
		t.Fatalf("unknown role error = %v, want ErrRoleNotFound", err)
	}
	if stats := g.Stats(); stats.Grants != 0 || stats.ActiveGrants != 0 {
		t.Fatalf("stats = %+v, want no grants after the rejection", stats)
	}
}

func TestInheritanceRejectsDepthBeyondLimit(t *testing.T) {
	cfg := testGraphConfig()
	cfg.MaxDepth = 2
	g := impl.NewGrantGraph(cfg)
	for _, role := range []string{"r0", "r1", "r2", "r3"} {
		addTestRole(t, g, role)
	}
	if err := g.AddInheritance("r1", "r0"); err != nil {
		t.Fatalf("AddInheritance(r1, r0) failed: %v", err)
	}
	if err := g.AddInheritance("r2", "r1"); err != nil {
		t.Fatalf("AddInheritance(r2, r1) failed: %v", err)
	}
	if err := g.AddInheritance("r3", "r2"); !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("depth error = %v, want ErrDepthExceeded", err)
	}
	if stats := g.Stats(); stats.Edges != 2 || stats.DepthRejects != 1 {
		t.Fatalf("stats = %+v, want two edges and one depth rejection", stats)
	}
}

func TestSuspendedRoleRejectsAuthorization(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	addTestRole(t, g, "viewer")
	if err := g.AddPermission("viewer", "read"); err != nil {
		t.Fatalf("AddPermission failed: %v", err)
	}
	grantTestRole(t, g, "alice", "viewer")
	if err := g.SuspendRole("viewer"); err != nil {
		t.Fatalf("SuspendRole failed: %v", err)
	}
	if _, err := g.Authorize("alice", "read"); !errors.Is(err, impl.ErrRoleSuspended) {
		t.Fatalf("authorize through suspended role error = %v, want ErrRoleSuspended", err)
	}
	if err := g.ResumeRole("viewer"); err != nil {
		t.Fatalf("ResumeRole failed: %v", err)
	}
	allowed, err := g.Authorize("alice", "read")
	if err != nil {
		t.Fatalf("Authorize after resume failed: %v", err)
	}
	if !allowed {
		t.Fatalf("Authorize after resume = false, want true")
	}
}

func TestRoleCapacityIsEnforced(t *testing.T) {
	cfg := testGraphConfig()
	cfg.MaxRoles = 2
	g := impl.NewGrantGraph(cfg)
	addTestRole(t, g, "one")
	addTestRole(t, g, "two")
	if _, err := g.AddRole("three"); !errors.Is(err, impl.ErrGraphFull) {
		t.Fatalf("role over capacity error = %v, want ErrGraphFull", err)
	}
	if stats := g.Stats(); stats.Roles != 2 {
		t.Fatalf("stats = %+v, want two roles", stats)
	}
	if err := g.RemoveRole("one"); err != nil {
		t.Fatalf("RemoveRole failed: %v", err)
	}
	addTestRole(t, g, "three")
	if stats := g.Stats(); stats.Roles != 2 {
		t.Fatalf("stats = %+v, want the released capacity to be reusable", stats)
	}
}

func TestAuthorizeHonorsComparisonBudget(t *testing.T) {
	cfg := testGraphConfig()
	cfg.MaxDepth = 5
	cfg.MaxComparisons = 8
	g := impl.NewGrantGraph(cfg)
	for _, role := range []string{"r0", "r1", "r2", "r3"} {
		addTestRole(t, g, role)
	}
	if err := g.AddPermission("r0", "read"); err != nil {
		t.Fatalf("AddPermission failed: %v", err)
	}
	for i := 1; i < 4; i++ {
		if err := g.AddInheritance(fmt.Sprintf("r%d", i), fmt.Sprintf("r%d", i-1)); err != nil {
			t.Fatalf("AddInheritance failed: %v", err)
		}
	}
	grantTestRole(t, g, "alice", "r3")
	allowed, err := g.Authorize("alice", "read")
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if !allowed {
		t.Fatalf("Authorize(alice, read) = false, want the deep inherited permission")
	}
	if stats := g.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresGraphAndGrants(t *testing.T) {
	g := impl.NewGrantGraph(testGraphConfig())
	addTestRole(t, g, "viewer")
	addTestRole(t, g, "member")
	if err := g.AddPermission("viewer", "read"); err != nil {
		t.Fatalf("AddPermission failed: %v", err)
	}
	if err := g.AddInheritance("member", "viewer"); err != nil {
		t.Fatalf("AddInheritance failed: %v", err)
	}
	grantTestRole(t, g, "alice", "member")
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewGrantGraph(testGraphConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view, ok := restored.RoleView("member")
	if !ok || len(view.Parents) != 1 || view.Parents[0] != "viewer" {
		t.Fatalf("restored member = %+v/%v, want the viewer parent", view, ok)
	}
	allowed, err := restored.Authorize("alice", "read")
	if err != nil {
		t.Fatalf("Authorize after restore failed: %v", err)
	}
	if !allowed {
		t.Fatalf("Authorize after restore = false, want the restored inheritance")
	}
	if stats := restored.Stats(); stats.Roles != 2 || stats.ActiveGrants != 1 || stats.Edges != 1 {
		t.Fatalf("stats = %+v, want two roles, one grant and one edge", stats)
	}
	if restored.Revision() != g.Revision() {
		t.Fatalf("Revision = %d, want %d", restored.Revision(), g.Revision())
	}
}

func TestConcurrentGrantsOnDistinctPrincipalsAllRecorded(t *testing.T) {
	cfg := testGraphConfig()
	cfg.MaxGrants = 32
	g := impl.NewGrantGraph(cfg)
	addTestRole(t, g, "member")
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = g.Grant(fmt.Sprintf("user-%02d", i), "member")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("grant %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.ActiveGrants != workers {
		t.Fatalf("stats = %+v, want %d active grants", stats, workers)
	}
	for i := 0; i < workers; i++ {
		grants, err := g.PrincipalGrants(fmt.Sprintf("user-%02d", i))
		if err != nil {
			t.Fatalf("PrincipalGrants(%d) failed: %v", i, err)
		}
		if len(grants) != 1 {
			t.Fatalf("grants of user-%02d = %+v, want one", i, grants)
		}
	}
}
