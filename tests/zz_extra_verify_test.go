package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-security-scim-user-provision-ledger"
)

func TestVerifyConcurrentSameUserCreatesOneRecord(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(impl.Config{
		MaxUsers:         16,
		MaxGroups:        16,
		MaxMemberships:   256,
		MaxGroupsPerUser: 4,
		UserRetention:    2,
		GroupRetention:   2,
	})
	const workers = 16
	var successes atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := l.ProvisionUser(impl.UserSpec{UserID: "same", ExternalID: "same-ext", UserName: "Same", Active: true})
			if err == nil {
				successes.Add(1)
			} else if !errors.Is(err, impl.ErrUserExists) {
				t.Errorf("unexpected concurrent provision error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := successes.Load(); got != 1 {
		t.Fatalf("successful provisions = %d, want 1", got)
	}
	if got := l.UserCount(); got != 1 {
		t.Fatalf("UserCount = %d, want 1", got)
	}
	if got := l.MembershipCount(); got != 0 {
		t.Fatalf("MembershipCount = %d, want 0", got)
	}
	if record, ok := l.UserByExternalID("same-ext"); !ok || record.UserID != "same" {
		t.Fatalf("external lookup = %+v/%v", record, ok)
	}
}

func TestVerifyConcurrentSameExternalIDCreatesOneMapping(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(impl.Config{
		MaxUsers:         16,
		MaxGroups:        16,
		MaxMemberships:   256,
		MaxGroupsPerUser: 4,
		UserRetention:    2,
		GroupRetention:   2,
	})
	const workers = 16
	var successes atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := l.ProvisionUser(impl.UserSpec{UserID: fmt.Sprintf("u-%d", i), ExternalID: "shared", UserName: "U", Active: true})
			if err == nil {
				successes.Add(1)
			} else if !errors.Is(err, impl.ErrExternalIDExists) {
				t.Errorf("unexpected external id conflict: %v", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if got := successes.Load(); got != 1 {
		t.Fatalf("successful provisions = %d, want 1", got)
	}
	if got := l.UserCount(); got != 1 {
		t.Fatalf("UserCount = %d, want 1", got)
	}
}

func TestVerifyRestoreKeepsExternalAndMembershipIndexes(t *testing.T) {
	cfg := impl.Config{MaxUsers: 32, MaxGroups: 32, MaxMemberships: 128, MaxGroupsPerUser: 8, UserRetention: 2, GroupRetention: 2}
	l := impl.NewSCIMProvisionLedger(cfg)
	for i := 0; i < 8; i++ {
		if _, err := l.ProvisionUser(impl.UserSpec{UserID: fmt.Sprintf("u-%02d", i), ExternalID: fmt.Sprintf("ext-%02d", i), UserName: fmt.Sprintf("User %d", i), Active: i%2 == 0}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 4; i++ {
		if _, err := l.CreateGroup(impl.GroupSpec{GroupID: fmt.Sprintf("g-%02d", i), DisplayName: fmt.Sprintf("Group %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 8; i++ {
		for j := 0; j < 4; j++ {
			if _, err := l.AddMember(fmt.Sprintf("g-%02d", j), fmt.Sprintf("u-%02d", i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	before := l.Stats()
	data, err := l.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewSCIMProvisionLedger(impl.Config{})
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	if got := restored.Config(); got != cfg {
		t.Fatalf("restored config = %+v, want %+v", got, cfg)
	}
	if got := restored.MembershipCount(); got != 32 {
		t.Fatalf("MembershipCount = %d, want 32", got)
	}
	for i := 0; i < 8; i++ {
		record, ok := restored.UserByExternalID(fmt.Sprintf("ext-%02d", i))
		if !ok || record.UserID != fmt.Sprintf("u-%02d", i) || record.GroupCount != 4 {
			t.Fatalf("restored user %d = %+v/%v", i, record, ok)
		}
		if groups := restored.GroupsOf(record.UserID); len(groups) != 4 {
			t.Fatalf("restored GroupsOf(%s) = %+v", record.UserID, groups)
		}
	}
	if after := restored.Stats(); after != before {
		t.Fatalf("restored stats = %+v, want %+v", after, before)
	}
	truncated := data[:len(data)/2]
	if err := restored.Restore(truncated); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated restore error = %v", err)
	}
	if got := restored.UserCount(); got != 8 {
		t.Fatalf("UserCount after rejected restore = %d, want 8", got)
	}
}

func TestVerifyTombstoneWindowAndCompact(t *testing.T) {
	l := impl.NewSCIMProvisionLedger(impl.Config{MaxUsers: 4, MaxGroups: 4, MaxMemberships: 8, MaxGroupsPerUser: 2, UserRetention: 1, GroupRetention: 1})
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "dead", ExternalID: "dead-ext", UserName: "Dead", Active: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.CreateGroup(impl.GroupSpec{GroupID: "dead-g", DisplayName: "Dead Group"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.AddMember("dead-g", "dead"); err != nil {
		t.Fatal(err)
	}
	if err := l.RemoveUser("dead"); err != nil {
		t.Fatal(err)
	}
	if err := l.RemoveGroup("dead-g"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "dead", ExternalID: "new-ext", UserName: "Again", Active: true}); !errors.Is(err, impl.ErrUserExists) {
		t.Fatalf("reuse inside window error = %v, want ErrUserExists", err)
	}
	if _, err := l.CreateGroup(impl.GroupSpec{GroupID: "dead-g", DisplayName: "Again"}); !errors.Is(err, impl.ErrGroupExists) {
		t.Fatalf("group reuse inside window error = %v, want ErrGroupExists", err)
	}
	l.RotateGeneration()
	if report, err := l.Compact(); err != nil || report.ReclaimedUsers != 0 || report.ReclaimedGroups != 0 {
		t.Fatalf("boundary compact report=%+v err=%v", report, err)
	}
	l.RotateGeneration()
	report, err := l.Compact()
	if err != nil || report.ReclaimedUsers != 1 || report.ReclaimedGroups != 1 {
		t.Fatalf("expired compact report=%+v err=%v", report, err)
	}
	if _, err := l.ProvisionUser(impl.UserSpec{UserID: "dead", ExternalID: "dead-ext", UserName: "Again", Active: true}); err != nil {
		t.Fatalf("reuse after compact: %v", err)
	}
	if _, err := l.CreateGroup(impl.GroupSpec{GroupID: "dead-g", DisplayName: "Again"}); err != nil {
		t.Fatalf("group reuse after compact: %v", err)
	}
	if l.MembershipCount() != 0 {
		t.Fatalf("MembershipCount = %d, want 0", l.MembershipCount())
	}
}
