package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-scim-user-provision-ledger"
)

func scimTestConfig() impl.Config {
	return impl.Config{
		MaxUsers:         8,
		MaxGroups:        8,
		MaxMemberships:   16,
		MaxGroupsPerUser: 4,
		UserRetention:    1,
		GroupRetention:   1,
	}
}

func mustProvisionUser(t *testing.T, l *impl.SCIMProvisionLedger, userID, externalID, userName string) impl.UserRecord {
	t.Helper()
	record, err := l.ProvisionUser(impl.UserSpec{
		UserID:     userID,
		ExternalID: externalID,
		UserName:   userName,
		Active:     true,
	})
	if err != nil {
		t.Fatalf("ProvisionUser(%q): %v", userID, err)
	}
	return record
}

func mustCreateGroup(t *testing.T, l *impl.SCIMProvisionLedger, groupID, displayName string) impl.GroupRecord {
	t.Helper()
	record, err := l.CreateGroup(impl.GroupSpec{GroupID: groupID, DisplayName: displayName})
	if err != nil {
		t.Fatalf("CreateGroup(%q): %v", groupID, err)
	}
	return record
}

func mustAddMember(t *testing.T, l *impl.SCIMProvisionLedger, groupID, userID string) impl.GroupRecord {
	t.Helper()
	record, err := l.AddMember(groupID, userID)
	if err != nil {
		t.Fatalf("AddMember(%q, %q): %v", groupID, userID, err)
	}
	return record
}

func TestConfigureRejectsDegenerateBounds(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	if err := l.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := l.Config(); got != scimTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesUserAndGroupCaps(t *testing.T) {
	cfg := impl.Config{
		MaxUsers:         2,
		MaxGroups:        2,
		MaxMemberships:   4,
		MaxGroupsPerUser: 1,
		UserRetention:    1,
		GroupRetention:   1,
	}
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustProvisionUser(t, l, "user-a", "ext-a", "Alice")
	mustProvisionUser(t, l, "user-b", "ext-b", "Bob")
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "user-c", ExternalID: "ext-c", UserName: "Carol", Active: true}); !errors.Is(err, impl.ErrUserCapacity) {
		t.Fatalf("over-capacity provision error = %v, want ErrUserCapacity", err)
	}
	mustCreateGroup(t, l, "group-a", "Team A")
	mustCreateGroup(t, l, "group-b", "Team B")
	if _, err := l.CreateGroup(impl.GroupSpec{GroupID: "group-c", DisplayName: "Team C"}); !errors.Is(err, impl.ErrGroupCapacity) {
		t.Fatalf("over-capacity group error = %v, want ErrGroupCapacity", err)
	}
	mustAddMember(t, l, "group-a", "user-a")
	if _, err := l.AddMember("group-b", "user-a"); !errors.Is(err, impl.ErrMembershipLimit) {
		t.Fatalf("per-user membership limit error = %v, want ErrMembershipLimit", err)
	}
	if got := l.UserCount(); got != 2 {
		t.Fatalf("UserCount = %d, want 2", got)
	}
	if got := l.GroupCount(); got != 2 {
		t.Fatalf("GroupCount = %d, want 2", got)
	}
	if got := l.MembershipCount(); got != 1 {
		t.Fatalf("MembershipCount = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.Users != 2 || stats.Groups != 2 || stats.Memberships != 1 || stats.Provisioned != 2 || stats.CreatedGroups != 2 || stats.AddedMembers != 1 {
		t.Fatalf("stats = %+v, want two users, two groups and one membership", stats)
	}
}

func TestRotateGenerationStampsRecords(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	first := mustProvisionUser(t, l, "user-first", "ext-first", "First")
	if first.Generation != 1 || first.Revision != 1 || !first.Active {
		t.Fatalf("first user = %+v, want an active record at generation 1 revision 1", first)
	}
	group := mustCreateGroup(t, l, "group-first", "First Group")
	if group.Generation != 1 || group.Revision != 2 || group.MemberCount != 0 {
		t.Fatalf("first group = %+v, want generation 1 at revision 2", group)
	}
	member := mustAddMember(t, l, "group-first", "user-first")
	if member.Generation != 1 || member.Revision != 3 || member.MemberCount != 1 {
		t.Fatalf("first membership = %+v, want generation 1 at revision 3", member)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := l.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustProvisionUser(t, l, "user-second", "ext-second", "Second")
	if second.Generation != 2 || second.Revision != 4 {
		t.Fatalf("second user = %+v, want generation 2 at revision 4", second)
	}
	secondGroup := mustCreateGroup(t, l, "group-second", "Second Group")
	if secondGroup.Generation != 2 || secondGroup.Revision != 5 {
		t.Fatalf("second group = %+v, want generation 2 at revision 5", secondGroup)
	}
	stored, ok := l.User("user-first")
	if !ok || stored.Generation != 1 || stored.Revision != 1 {
		t.Fatalf("first user after rotation = %+v/%v, want generation 1", stored, ok)
	}
	if got := l.Revision(); got != 5 {
		t.Fatalf("Revision = %d, want 5", got)
	}
	stats := l.Stats()
	if stats.Users != 2 || stats.Groups != 2 || stats.Memberships != 1 || stats.Generation != 2 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want two users and two groups at generation 2", stats)
	}
}

func TestProvisionUserIndexesExternalID(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	record := mustProvisionUser(t, l, "user-main", "ext-main", "Main")
	if record.UserID != "user-main" || record.ExternalID != "ext-main" || record.UserName != "Main" || !record.Active {
		t.Fatalf("provisioned user = %+v, want the recorded fields", record)
	}
	if record.GroupCount != 0 || record.Revision != 1 || record.Generation != 1 {
		t.Fatalf("provisioned user = %+v, want no groups at revision 1 generation 1", record)
	}
	if got := l.UserCount(); got != 1 {
		t.Fatalf("UserCount = %d, want 1", got)
	}
	if got := l.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount = %d, want 1", got)
	}
	looked, ok := l.UserByExternalID("ext-main")
	if !ok || looked.UserID != "user-main" {
		t.Fatalf("UserByExternalID = %+v/%v, want user-main", looked, ok)
	}
	users := l.Users()
	if len(users) != 1 || users[0].UserID != "user-main" {
		t.Fatalf("Users = %+v, want the provisioned user", users)
	}
	stats := l.Stats()
	if stats.Provisioned != 1 || stats.Users != 1 || stats.Active != 1 || stats.Revision != 1 {
		t.Fatalf("stats = %+v, want one provisioned active user", stats)
	}
}

func TestCreateGroupAndAddMembers(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	mustProvisionUser(t, l, "user-member", "ext-member", "Member")
	group := mustCreateGroup(t, l, "group-main", "Main Group")
	if group.GroupID != "group-main" || group.DisplayName != "Main Group" || group.MemberCount != 0 || group.Revision != 2 {
		t.Fatalf("created group = %+v, want an empty group at revision 2", group)
	}
	joined := mustAddMember(t, l, "group-main", "user-member")
	if joined.MemberCount != 1 || joined.Revision != 3 {
		t.Fatalf("joined group = %+v, want one member at revision 3", joined)
	}
	stored, ok := l.User("user-member")
	if !ok || stored.GroupCount != 1 {
		t.Fatalf("member user = %+v/%v, want one group", stored, ok)
	}
	groups := l.GroupsOf("user-member")
	if len(groups) != 1 || groups[0].GroupID != "group-main" {
		t.Fatalf("GroupsOf = %+v, want group-main", groups)
	}
	if !l.HasMember("group-main", "user-member") {
		t.Fatal("HasMember reported no membership")
	}
	if got := l.MembershipCount(); got != 1 {
		t.Fatalf("MembershipCount = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.CreatedGroups != 1 || stats.AddedMembers != 1 || stats.Groups != 1 || stats.Memberships != 1 {
		t.Fatalf("stats = %+v, want one group and one membership", stats)
	}
}

func TestUpdateUserChangesVisibleFields(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	mustProvisionUser(t, l, "user-edit", "ext-edit", "Before")
	updated, err := l.UpdateUser(impl.UserSpec{
		UserID:     "user-edit",
		ExternalID: "ext-edit",
		UserName:   "After",
		Active:     false,
	})
	if err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if updated.UserName != "After" || updated.Active || updated.ExternalID != "ext-edit" || updated.Revision != 2 {
		t.Fatalf("updated user = %+v, want the replaced fields at revision 2", updated)
	}
	if got := l.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount after deactivation = %d, want 0", got)
	}
	looked, ok := l.UserByExternalID("ext-edit")
	if !ok || looked.UserName != "After" {
		t.Fatalf("UserByExternalID = %+v/%v, want the updated user", looked, ok)
	}
	if _, err := l.UpdateUser(impl.UserSpec{UserID: "user-missing", UserName: "Nobody"}); !errors.Is(err, impl.ErrUserNotFound) {
		t.Fatalf("unknown update error = %v, want ErrUserNotFound", err)
	}
	stats := l.Stats()
	if stats.Updated != 1 || stats.Provisioned != 1 || stats.Users != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one update and no active users", stats)
	}
}

func TestRemoveUserDropsMemberships(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	mustProvisionUser(t, l, "user-one", "ext-one", "One")
	mustProvisionUser(t, l, "user-two", "ext-two", "Two")
	mustCreateGroup(t, l, "group-one", "One Group")
	mustAddMember(t, l, "group-one", "user-one")
	mustAddMember(t, l, "group-one", "user-two")
	if err := l.RemoveUser("user-one"); err != nil {
		t.Fatalf("RemoveUser: %v", err)
	}
	if _, ok := l.User("user-one"); ok {
		t.Fatal("removed user is still reported as live")
	}
	if _, ok := l.UserByExternalID("ext-one"); ok {
		t.Fatal("removed user still occupies its external identifier")
	}
	if groups := l.GroupsOf("user-one"); len(groups) != 0 {
		t.Fatalf("GroupsOf(removed) = %+v, want none", groups)
	}
	group, ok := l.Group("group-one")
	if !ok || group.MemberCount != 1 {
		t.Fatalf("group after removal = %+v/%v, want one member", group, ok)
	}
	if l.HasMember("group-one", "user-one") {
		t.Fatal("removed user still reports a membership")
	}
	if got := l.MembershipCount(); got != 1 {
		t.Fatalf("MembershipCount = %d, want 1", got)
	}
	if err := l.RemoveUser("user-one"); !errors.Is(err, impl.ErrUserNotFound) {
		t.Fatalf("repeated removal error = %v, want ErrUserNotFound", err)
	}
	stats := l.Stats()
	if stats.RemovedUsers != 1 || stats.RemovedMembers != 1 || stats.Users != 1 || stats.Memberships != 1 {
		t.Fatalf("stats = %+v, want one removed user and one removed membership", stats)
	}
}

func TestRemoveGroupDropsMemberIndex(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	mustProvisionUser(t, l, "user-owner", "ext-owner", "Owner")
	mustCreateGroup(t, l, "group-one", "One")
	mustCreateGroup(t, l, "group-two", "Two")
	mustAddMember(t, l, "group-one", "user-owner")
	mustAddMember(t, l, "group-two", "user-owner")
	if err := l.RemoveGroup("group-one"); err != nil {
		t.Fatalf("RemoveGroup: %v", err)
	}
	if _, ok := l.Group("group-one"); ok {
		t.Fatal("removed group is still reported as live")
	}
	groups := l.GroupsOf("user-owner")
	if len(groups) != 1 || groups[0].GroupID != "group-two" {
		t.Fatalf("GroupsOf after removal = %+v, want only group-two", groups)
	}
	if l.HasMember("group-one", "user-owner") {
		t.Fatal("removed group still reports a membership")
	}
	if got := l.GroupCount(); got != 1 {
		t.Fatalf("GroupCount = %d, want 1", got)
	}
	if got := l.MembershipCount(); got != 1 {
		t.Fatalf("MembershipCount = %d, want 1", got)
	}
	if err := l.RemoveGroup("group-one"); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("repeated removal error = %v, want ErrGroupNotFound", err)
	}
	stats := l.Stats()
	if stats.RemovedGroups != 1 || stats.RemovedMembers != 1 || stats.Groups != 1 || stats.Memberships != 1 {
		t.Fatalf("stats = %+v, want one removed group and one removed membership", stats)
	}
}

func TestRejectEmptyAndDuplicateIdentifiers(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	if _, err := l.ProvisionUser(impl.UserSpec{UserName: "No ID"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty user id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "user-no-name"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty user name error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateGroup(impl.GroupSpec{DisplayName: "No ID"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty group id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateGroup(impl.GroupSpec{GroupID: "group-no-name"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty group name error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AddMember("", "user-missing"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty membership group error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AddMember("group-missing", "user-missing"); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("unknown group membership error = %v, want ErrGroupNotFound", err)
	}
	mustProvisionUser(t, l, "user-dup", "ext-dup", "Dup")
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "user-dup", ExternalID: "ext-other", UserName: "Again", Active: true}); !errors.Is(err, impl.ErrUserExists) {
		t.Fatalf("duplicate user error = %v, want ErrUserExists", err)
	}
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "user-other", ExternalID: "ext-dup", UserName: "Other", Active: true}); !errors.Is(err, impl.ErrExternalIDExists) {
		t.Fatalf("duplicate external id error = %v, want ErrExternalIDExists", err)
	}
	mustCreateGroup(t, l, "group-dup", "Dup")
	if _, err := l.CreateGroup(impl.GroupSpec{GroupID: "group-dup", DisplayName: "Again"}); !errors.Is(err, impl.ErrGroupExists) {
		t.Fatalf("duplicate group error = %v, want ErrGroupExists", err)
	}
	if _, err := l.RenameGroup("group-missing", "Renamed"); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("unknown rename error = %v, want ErrGroupNotFound", err)
	}
	if _, err := l.RenameGroup("group-dup", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty rename error = %v, want ErrInvalidArgument", err)
	}
	mustAddMember(t, l, "group-dup", "user-dup")
	if _, err := l.AddMember("group-dup", "user-dup"); !errors.Is(err, impl.ErrMembershipExists) {
		t.Fatalf("duplicate membership error = %v, want ErrMembershipExists", err)
	}
	if err := l.RemoveMember("group-dup", "user-missing"); !errors.Is(err, impl.ErrMembershipNotFound) {
		t.Fatalf("unknown membership removal error = %v, want ErrMembershipNotFound", err)
	}
	if got := l.UserCount(); got != 1 {
		t.Fatalf("UserCount after rejected inputs = %d, want 1", got)
	}
	if got := l.GroupCount(); got != 1 {
		t.Fatalf("GroupCount after rejected inputs = %d, want 1", got)
	}
	if got := l.MembershipCount(); got != 1 {
		t.Fatalf("MembershipCount after rejected inputs = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.Provisioned != 1 || stats.CreatedGroups != 1 || stats.AddedMembers != 1 || stats.Users != 1 || stats.Groups != 1 {
		t.Fatalf("stats = %+v, want one user, one group and one membership", stats)
	}
}

func TestUserCapacityStopsAtLimit(t *testing.T) {
	cfg := scimTestConfig()
	cfg.MaxUsers = 2
	l := impl.NewSCIMProvisionLedger(cfg)
	mustProvisionUser(t, l, "user-cap-a", "ext-cap-a", "A")
	mustProvisionUser(t, l, "user-cap-b", "ext-cap-b", "B")
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "user-cap-c", ExternalID: "ext-cap-c", UserName: "C", Active: true}); !errors.Is(err, impl.ErrUserCapacity) {
		t.Fatalf("over-capacity provision error = %v, want ErrUserCapacity", err)
	}
	if err := l.RemoveUser("user-cap-b"); err != nil {
		t.Fatalf("RemoveUser: %v", err)
	}
	mustProvisionUser(t, l, "user-cap-c", "ext-cap-c", "C")
	if got := l.UserCount(); got != 2 {
		t.Fatalf("UserCount after reinstall = %d, want 2", got)
	}
	if _, ok := l.User("user-cap-b"); ok {
		t.Fatal("removed user is still reported as live")
	}
	stats := l.Stats()
	if stats.Provisioned != 3 || stats.RemovedUsers != 1 || stats.Users != 2 {
		t.Fatalf("stats = %+v, want three provisions and one removal", stats)
	}
}

func TestGroupAndMembershipCapacityStopsAtLimit(t *testing.T) {
	cfg := scimTestConfig()
	cfg.MaxGroups = 2
	cfg.MaxMemberships = 2
	cfg.MaxGroupsPerUser = 2
	l := impl.NewSCIMProvisionLedger(cfg)
	mustProvisionUser(t, l, "user-a", "ext-a", "A")
	mustProvisionUser(t, l, "user-b", "ext-b", "B")
	mustCreateGroup(t, l, "group-a", "A")
	mustCreateGroup(t, l, "group-b", "B")
	if _, err := l.CreateGroup(impl.GroupSpec{GroupID: "group-c", DisplayName: "C"}); !errors.Is(err, impl.ErrGroupCapacity) {
		t.Fatalf("over-capacity group error = %v, want ErrGroupCapacity", err)
	}
	mustAddMember(t, l, "group-a", "user-a")
	mustAddMember(t, l, "group-b", "user-a")
	if _, err := l.AddMember("group-a", "user-b"); !errors.Is(err, impl.ErrMembershipCapacity) {
		t.Fatalf("over-capacity membership error = %v, want ErrMembershipCapacity", err)
	}
	if err := l.RemoveMember("group-a", "user-a"); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	mustAddMember(t, l, "group-a", "user-b")
	if got := l.MembershipCount(); got != 2 {
		t.Fatalf("MembershipCount after reinstall = %d, want 2", got)
	}

	limited := impl.NewSCIMProvisionLedger(impl.Config{
		MaxUsers:         4,
		MaxGroups:        4,
		MaxMemberships:   8,
		MaxGroupsPerUser: 1,
		UserRetention:    1,
		GroupRetention:   1,
	})
	mustProvisionUser(t, limited, "user-limit", "ext-limit", "Limit")
	mustCreateGroup(t, limited, "group-limit-a", "A")
	mustCreateGroup(t, limited, "group-limit-b", "B")
	mustAddMember(t, limited, "group-limit-a", "user-limit")
	if _, err := limited.AddMember("group-limit-b", "user-limit"); !errors.Is(err, impl.ErrMembershipLimit) {
		t.Fatalf("per-user membership limit error = %v, want ErrMembershipLimit", err)
	}
	stats := l.Stats()
	if stats.Groups != 2 || stats.Memberships != 2 || stats.AddedMembers != 3 || stats.RemovedMembers != 1 {
		t.Fatalf("stats = %+v, want two groups and two memberships", stats)
	}
}

func TestCompactReclaimsTombstones(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	mustProvisionUser(t, l, "user-compact", "ext-compact", "Compact")
	mustProvisionUser(t, l, "user-keep", "ext-keep", "Keep")
	mustCreateGroup(t, l, "group-compact", "Compact")
	mustCreateGroup(t, l, "group-keep", "Keep")
	mustAddMember(t, l, "group-keep", "user-keep")
	if err := l.RemoveUser("user-compact"); err != nil {
		t.Fatalf("RemoveUser: %v", err)
	}
	if err := l.RemoveGroup("group-compact"); err != nil {
		t.Fatalf("RemoveGroup: %v", err)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedUsers != 0 || report.ReclaimedGroups != 0 || report.RemainingUsers != 1 || report.RemainingGroups != 1 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := l.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = l.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedUsers != 1 || report.ReclaimedGroups != 1 || report.RemainingUsers != 1 || report.RemainingGroups != 1 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want both tombstones reclaimed", report)
	}
	if _, ok := l.User("user-compact"); ok {
		t.Fatal("reclaimed user is still reported as live")
	}
	mustProvisionUser(t, l, "user-compact", "ext-compact", "Compact Again")
	if got := l.UserCount(); got != 2 {
		t.Fatalf("UserCount after reuse = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.Compactions != 2 || stats.ReclaimedUsers != 1 || stats.ReclaimedGroups != 1 || stats.Provisioned != 3 || stats.Users != 2 {
		t.Fatalf("stats = %+v, want two compactions and one reclaimed tombstone pair", stats)
	}
	if last := l.LastCompaction(); last.ReclaimedUsers != 1 || last.ReclaimedGroups != 1 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestSnapshotRestorePreservesLedger(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	mustProvisionUser(t, l, "user-snap-one", "ext-snap-one", "One")
	mustProvisionUser(t, l, "user-snap-two", "ext-snap-two", "Two")
	mustCreateGroup(t, l, "group-snap", "Snapshot Group")
	mustAddMember(t, l, "group-snap", "user-snap-one")
	if _, err := l.SetUserActive("user-snap-two", false); err != nil {
		t.Fatalf("SetUserActive: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewSCIMProvisionLedger(scimTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.UserCount(); got != 2 {
		t.Fatalf("restored UserCount = %d, want 2", got)
	}
	if got := restored.ActiveCount(); got != 1 {
		t.Fatalf("restored ActiveCount = %d, want 1", got)
	}
	if got := restored.GroupCount(); got != 1 {
		t.Fatalf("restored GroupCount = %d, want 1", got)
	}
	if got := restored.MembershipCount(); got != 1 {
		t.Fatalf("restored MembershipCount = %d, want 1", got)
	}
	one, ok := restored.UserByExternalID("ext-snap-one")
	if !ok || one.UserID != "user-snap-one" || one.GroupCount != 1 {
		t.Fatalf("restored user one = %+v/%v, want one group", one, ok)
	}
	two, ok := restored.User("user-snap-two")
	if !ok || two.Active {
		t.Fatalf("restored user two = %+v/%v, want an inactive user", two, ok)
	}
	groups := restored.GroupsOf("user-snap-one")
	if len(groups) != 1 || groups[0].GroupID != "group-snap" {
		t.Fatalf("restored GroupsOf = %+v, want group-snap", groups)
	}
	added, err := restored.ProvisionUser(impl.UserSpec{UserID: "user-snap-three", ExternalID: "ext-snap-three", UserName: "Three", Active: true})
	if err != nil {
		t.Fatalf("ProvisionUser after restore: %v", err)
	}
	if added.Revision != 6 || added.Generation != 1 {
		t.Fatalf("provisioned user after restore = %+v, want revision 6 at generation 1", added)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.UserCount(); got != 3 {
		t.Fatalf("UserCount after rejected restore = %d, want 3", got)
	}
	if got := restored.Revision(); got != 6 {
		t.Fatalf("Revision after rejected restore = %d, want 6", got)
	}
	stats := restored.Stats()
	if stats.Provisioned != 3 || stats.CreatedGroups != 1 || stats.AddedMembers != 1 || stats.Updated != 1 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one provision", stats)
	}
}

func TestConcurrentProvisionDistinctUsers(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	const workerCount = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	failures := make(chan error, workerCount)
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			record, err := l.ProvisionUser(impl.UserSpec{
				UserID:     fmt.Sprintf("user-concurrent-%02d", index),
				ExternalID: fmt.Sprintf("ext-concurrent-%02d", index),
				UserName:   fmt.Sprintf("User %02d", index),
				Active:     true,
			})
			if err != nil {
				failures <- fmt.Errorf("ProvisionUser(%d): %w", index, err)
				return
			}
			if record.Revision < 1 || record.Revision > workerCount {
				failures <- fmt.Errorf("provisioned user %d = %+v", index, record)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent provision: %v", err)
	}
	if got := l.UserCount(); got != workerCount {
		t.Fatalf("UserCount = %d, want %d", got, workerCount)
	}
	if got := l.ActiveCount(); got != workerCount {
		t.Fatalf("ActiveCount = %d, want %d", got, workerCount)
	}
	for i := 0; i < workerCount; i++ {
		record, ok := l.User(fmt.Sprintf("user-concurrent-%02d", i))
		if !ok || record.UserName != fmt.Sprintf("User %02d", i) {
			t.Fatalf("concurrent user %d = %+v/%v, want the provisioned record", i, record, ok)
		}
	}
	stats := l.Stats()
	if stats.Provisioned != workerCount || stats.Users != workerCount || stats.Active != workerCount {
		t.Fatalf("stats = %+v, want %d provisioned users", stats, workerCount)
	}
}

func TestExternalIDIndexRejectsDuplicateAndReusesAfterClear(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(scimTestConfig())
	mustProvisionUser(t, l, "user-ext-one", "ext-shared", "One")
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "user-ext-two", ExternalID: "ext-shared", UserName: "Two", Active: true}); !errors.Is(err, impl.ErrExternalIDExists) {
		t.Fatalf("duplicate external id error = %v, want ErrExternalIDExists", err)
	}
	if got := l.UserCount(); got != 1 {
		t.Fatalf("UserCount after rejected duplicate = %d, want 1", got)
	}
	cleared, err := l.UpdateUser(impl.UserSpec{UserID: "user-ext-one", ExternalID: "", UserName: "One", Active: true})
	if err != nil {
		t.Fatalf("UpdateUser(clear external id): %v", err)
	}
	if cleared.ExternalID != "" {
		t.Fatalf("cleared user = %+v, want an empty external identifier", cleared)
	}
	if _, ok := l.UserByExternalID("ext-shared"); ok {
		t.Fatal("cleared external identifier is still mapped")
	}
	mustProvisionUser(t, l, "user-ext-two", "ext-shared", "Two")
	looked, ok := l.UserByExternalID("ext-shared")
	if !ok || looked.UserID != "user-ext-two" {
		t.Fatalf("UserByExternalID = %+v/%v, want user-ext-two", looked, ok)
	}
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "user-ext-two", ExternalID: "ext-other", UserName: "Again", Active: true}); !errors.Is(err, impl.ErrUserExists) {
		t.Fatalf("duplicate user id error = %v, want ErrUserExists", err)
	}
	stats := l.Stats()
	if stats.Provisioned != 2 || stats.Updated != 1 || stats.Users != 2 {
		t.Fatalf("stats = %+v, want two provisions and one update", stats)
	}
}
