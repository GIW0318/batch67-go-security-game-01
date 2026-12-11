package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-scim-provision-map"
)

func testProvisionConfig() impl.ProvisionConfig {
	return impl.ProvisionConfig{
		MaxUsers:           4,
		MaxGroups:          4,
		MaxMembersPerGroup: 4,
		MaxComparisons:     8,
	}
}

func upsertTestUser(t *testing.T, m *impl.ProvisionMap, externalID, userName string, version uint64) impl.ProvisionedUser {
	t.Helper()
	user, err := m.UpsertUser(externalID, userName, version)
	if err != nil {
		t.Fatalf("UpsertUser(%q) failed: %v", externalID, err)
	}
	return user
}

func createTestGroup(t *testing.T, m *impl.ProvisionMap, groupID string) impl.ProvisionGroup {
	t.Helper()
	group, err := m.CreateGroup(groupID)
	if err != nil {
		t.Fatalf("CreateGroup(%q) failed: %v", groupID, err)
	}
	return group
}

func addTestMember(t *testing.T, m *impl.ProvisionMap, groupID, externalID string) impl.ProvisionGroup {
	t.Helper()
	group, err := m.AddMember(groupID, externalID)
	if err != nil {
		t.Fatalf("AddMember(%q, %q) failed: %v", groupID, externalID, err)
	}
	return group
}

func TestUpsertUserRecordsVersion(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	user := upsertTestUser(t, m, "ext-1", "alice", 1)
	if user.ExternalID != "ext-1" || user.UserName != "alice" || user.Version != 1 || user.State != impl.SCIMUserActive {
		t.Fatalf("user = %+v, want an active version-one mapping for ext-1", user)
	}
	byID, ok := m.UserByExternalID("ext-1")
	if !ok || byID.UserName != "alice" {
		t.Fatalf("UserByExternalID = %+v/%v, want the mapping", byID, ok)
	}
	byName, ok := m.UserByName("alice")
	if !ok || byName.ExternalID != "ext-1" {
		t.Fatalf("UserByName = %+v/%v, want the reverse mapping", byName, ok)
	}
	if stats := m.Stats(); stats.Users != 1 || stats.ActiveUsers != 1 {
		t.Fatalf("stats = %+v, want one active user", stats)
	}
}

func TestConfigureReplacesProvisionLimits(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	cfg := impl.ProvisionConfig{
		MaxUsers:           6,
		MaxGroups:          8,
		MaxMembersPerGroup: 12,
		MaxComparisons:     10,
	}
	if err := m.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := m.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		upsertTestUser(t, m, fmt.Sprintf("ext-%02d", i), fmt.Sprintf("user-%02d", i), 1)
	}
	if stats := m.Stats(); stats.Users != 6 || stats.ActiveUsers != 6 {
		t.Fatalf("stats = %+v, want six active users under the new limits", stats)
	}
}

func TestCreateGroupIsVisible(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	group := createTestGroup(t, m, "eng")
	if group.ID != "eng" || group.Members != 0 || group.State != impl.SCIMGroupActive {
		t.Fatalf("group = %+v, want an empty active group", group)
	}
	view, ok := m.GroupView("eng")
	if !ok || view.ID != "eng" || view.Members != 0 {
		t.Fatalf("GroupView = %+v/%v, want the created group", view, ok)
	}
	if stats := m.Stats(); stats.Groups != 1 {
		t.Fatalf("stats = %+v, want one group", stats)
	}
}

func TestAddMemberUpdatesBothSides(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	upsertTestUser(t, m, "ext-1", "alice", 1)
	createTestGroup(t, m, "eng")
	group := addTestMember(t, m, "eng", "ext-1")
	if group.Members != 1 {
		t.Fatalf("group members = %d, want 1", group.Members)
	}
	members, err := m.GroupMembers("eng")
	if err != nil {
		t.Fatalf("GroupMembers failed: %v", err)
	}
	if len(members) != 1 || members[0] != "ext-1" {
		t.Fatalf("members = %v, want [ext-1]", members)
	}
	groups, err := m.GroupsOfUser("ext-1")
	if err != nil {
		t.Fatalf("GroupsOfUser failed: %v", err)
	}
	if len(groups) != 1 || groups[0] != "eng" {
		t.Fatalf("groups = %v, want [eng]", groups)
	}
	if count := m.MembershipCount(); count != 1 {
		t.Fatalf("membership count = %d, want 1", count)
	}
}

func TestUpsertAdvancesVersion(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	upsertTestUser(t, m, "ext-1", "alice", 1)
	updated := upsertTestUser(t, m, "ext-1", "alice2", 2)
	if updated.UserName != "alice2" || updated.Version != 2 {
		t.Fatalf("updated user = %+v, want the version-two name alice2", updated)
	}
	if _, ok := m.UserByName("alice"); ok {
		t.Fatalf("old user name alice is still mapped")
	}
	if byName, ok := m.UserByName("alice2"); !ok || byName.ExternalID != "ext-1" {
		t.Fatalf("UserByName = %+v/%v, want the new mapping", byName, ok)
	}
	if stats := m.Stats(); stats.Users != 1 || stats.ActiveUsers != 1 {
		t.Fatalf("stats = %+v, want one user after the update", stats)
	}
}

func TestDeprovisionRemovesMemberships(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	upsertTestUser(t, m, "ext-1", "alice", 1)
	createTestGroup(t, m, "eng")
	addTestMember(t, m, "eng", "ext-1")
	user, err := m.DeprovisionUser("ext-1")
	if err != nil {
		t.Fatalf("DeprovisionUser failed: %v", err)
	}
	if user.State != impl.SCIMUserDeprovisioned {
		t.Fatalf("user = %+v, want the deprovisioned state", user)
	}
	members, err := m.GroupMembers("eng")
	if err != nil {
		t.Fatalf("GroupMembers failed: %v", err)
	}
	if len(members) != 0 {
		t.Fatalf("members = %v, want none after deprovision", members)
	}
	if count := m.MembershipCount(); count != 0 {
		t.Fatalf("membership count = %d, want 0", count)
	}
	if count := m.TombstoneCount(); count != 1 {
		t.Fatalf("tombstone count = %d, want 1", count)
	}
	if count := m.UserCount(); count != 1 {
		t.Fatalf("user count = %d, want the tombstone retained", count)
	}
	if count := m.ActiveUserCount(); count != 0 {
		t.Fatalf("active user count = %d, want 0", count)
	}
}

func TestDeleteGroupClearsMemberships(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	upsertTestUser(t, m, "ext-1", "alice", 1)
	upsertTestUser(t, m, "ext-2", "bob", 1)
	createTestGroup(t, m, "eng")
	addTestMember(t, m, "eng", "ext-1")
	addTestMember(t, m, "eng", "ext-2")
	removed, err := m.DeleteGroup("eng")
	if err != nil {
		t.Fatalf("DeleteGroup failed: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed memberships = %d, want 2", removed)
	}
	if _, ok := m.GroupView("eng"); ok {
		t.Fatalf("group eng is still present after deletion")
	}
	if count := m.MembershipCount(); count != 0 {
		t.Fatalf("membership count = %d, want 0", count)
	}
	groups, err := m.GroupsOfUser("ext-1")
	if err != nil {
		t.Fatalf("GroupsOfUser failed: %v", err)
	}
	if len(groups) != 0 {
		t.Fatalf("groups = %v, want none after group deletion", groups)
	}
}

func TestUpsertRejectsDuplicateAndBadArgument(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	if _, err := m.UpsertUser("", "alice", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty external id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := m.UpsertUser("ext-1", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty user name error = %v, want ErrInvalidArgument", err)
	}
	if _, err := m.UpsertUser("ext-1", "alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero version error = %v, want ErrInvalidArgument", err)
	}
	upsertTestUser(t, m, "ext-1", "alice", 1)
	upsertTestUser(t, m, "ext-2", "bob", 1)
	if _, err := m.UpsertUser("ext-3", "alice", 1); !errors.Is(err, impl.ErrUserNameTaken) {
		t.Fatalf("taken user name error = %v, want ErrUserNameTaken", err)
	}
	if _, err := m.UpsertUser("ext-1", "alice", 1); !errors.Is(err, impl.ErrStaleVersion) {
		t.Fatalf("stale version error = %v, want ErrStaleVersion", err)
	}
}

func TestUpsertRejectsDeprovisionedUser(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	upsertTestUser(t, m, "ext-1", "alice", 1)
	if _, err := m.DeprovisionUser("ext-1"); err != nil {
		t.Fatalf("DeprovisionUser failed: %v", err)
	}
	if _, err := m.UpsertUser("ext-1", "alice2", 2); !errors.Is(err, impl.ErrUserDeprovisioned) {
		t.Fatalf("upsert of deprovisioned user error = %v, want ErrUserDeprovisioned", err)
	}
	if _, err := m.ReactivateUser("ext-1"); err != nil {
		t.Fatalf("ReactivateUser failed: %v", err)
	}
	updated := upsertTestUser(t, m, "ext-1", "alice2", 2)
	if updated.Version != 2 || updated.State != impl.SCIMUserActive {
		t.Fatalf("updated user = %+v, want active version two", updated)
	}
}

func TestAddMemberRejectsUnknownAndDuplicate(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	upsertTestUser(t, m, "ext-1", "alice", 1)
	createTestGroup(t, m, "eng")
	if _, err := m.AddMember("ghost", "ext-1"); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("unknown group error = %v, want ErrGroupNotFound", err)
	}
	if _, err := m.AddMember("eng", "ext-ghost"); !errors.Is(err, impl.ErrUserNotFound) {
		t.Fatalf("unknown user error = %v, want ErrUserNotFound", err)
	}
	addTestMember(t, m, "eng", "ext-1")
	if _, err := m.AddMember("eng", "ext-1"); !errors.Is(err, impl.ErrMemberExists) {
		t.Fatalf("duplicate member error = %v, want ErrMemberExists", err)
	}
	if stats := m.Stats(); stats.Memberships != 1 {
		t.Fatalf("stats = %+v, want one membership", stats)
	}
}

func TestDeleteGroupRejectsUnknown(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	if _, err := m.DeleteGroup("ghost"); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("unknown group error = %v, want ErrGroupNotFound", err)
	}
	upsertTestUser(t, m, "ext-1", "alice", 1)
	createTestGroup(t, m, "eng")
	if _, err := m.RemoveMember("eng", "ext-1"); !errors.Is(err, impl.ErrMemberNotFound) {
		t.Fatalf("unknown membership error = %v, want ErrMemberNotFound", err)
	}
}

func TestUserCapacityIsEnforced(t *testing.T) {
	cfg := testProvisionConfig()
	cfg.MaxUsers = 2
	m := impl.NewProvisionMap(cfg)
	upsertTestUser(t, m, "ext-1", "alice", 1)
	upsertTestUser(t, m, "ext-2", "bob", 1)
	if _, err := m.UpsertUser("ext-3", "carol", 1); !errors.Is(err, impl.ErrUserCap) {
		t.Fatalf("user over capacity error = %v, want ErrUserCap", err)
	}
	if stats := m.Stats(); stats.Users != 2 {
		t.Fatalf("stats = %+v, want two users", stats)
	}
	if _, err := m.DeprovisionUser("ext-1"); err != nil {
		t.Fatalf("DeprovisionUser failed: %v", err)
	}
	upsertTestUser(t, m, "ext-3", "carol", 1)
	if stats := m.Stats(); stats.ActiveUsers != 2 || stats.Users != 3 {
		t.Fatalf("stats = %+v, want three users with two active", stats)
	}
}

func TestMemberCapacityAndComparisonBudget(t *testing.T) {
	cfg := testProvisionConfig()
	cfg.MaxMembersPerGroup = 2
	m := impl.NewProvisionMap(cfg)
	upsertTestUser(t, m, "ext-1", "alice", 1)
	upsertTestUser(t, m, "ext-2", "bob", 1)
	upsertTestUser(t, m, "ext-3", "carol", 1)
	createTestGroup(t, m, "eng")
	addTestMember(t, m, "eng", "ext-1")
	addTestMember(t, m, "eng", "ext-2")
	if _, err := m.AddMember("eng", "ext-3"); !errors.Is(err, impl.ErrMemberCap) {
		t.Fatalf("member over capacity error = %v, want ErrMemberCap", err)
	}
	if _, err := m.RemoveMember("eng", "ext-1"); err != nil {
		t.Fatalf("RemoveMember failed: %v", err)
	}
	addTestMember(t, m, "eng", "ext-3")
	if stats := m.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresMappingsAndMemberships(t *testing.T) {
	m := impl.NewProvisionMap(testProvisionConfig())
	upsertTestUser(t, m, "ext-1", "alice", 1)
	upsertTestUser(t, m, "ext-2", "bob", 1)
	createTestGroup(t, m, "eng")
	addTestMember(t, m, "eng", "ext-1")
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewProvisionMap(testProvisionConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	byName, ok := restored.UserByName("bob")
	if !ok || byName.ExternalID != "ext-2" {
		t.Fatalf("UserByName = %+v/%v, want ext-2", byName, ok)
	}
	members, err := restored.GroupMembers("eng")
	if err != nil {
		t.Fatalf("GroupMembers failed: %v", err)
	}
	if len(members) != 1 || members[0] != "ext-1" {
		t.Fatalf("members = %v, want [ext-1]", members)
	}
	addTestMember(t, restored, "eng", "ext-2")
	if _, err := restored.AddMember("eng", "ext-1"); !errors.Is(err, impl.ErrMemberExists) {
		t.Fatalf("duplicate member after restore error = %v, want ErrMemberExists", err)
	}
}

func TestConcurrentUpsertsOnDistinctExternalIDs(t *testing.T) {
	cfg := testProvisionConfig()
	cfg.MaxUsers = 16
	m := impl.NewProvisionMap(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = m.UpsertUser(fmt.Sprintf("ext-%02d", i), fmt.Sprintf("user-%02d", i), 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("upsert %d failed: %v", i, err)
		}
	}
	if stats := m.Stats(); stats.Users != workers || stats.ActiveUsers != workers {
		t.Fatalf("stats = %+v, want %d active users", stats, workers)
	}
	for i := 0; i < workers; i++ {
		byID, ok := m.UserByExternalID(fmt.Sprintf("ext-%02d", i))
		if !ok || byID.UserName != fmt.Sprintf("user-%02d", i) {
			t.Fatalf("mapping %d = %+v/%v, want the synchronized user", i, byID, ok)
		}
	}
}
