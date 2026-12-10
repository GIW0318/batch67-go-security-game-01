package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-raid-attendance-ledger"
)

func testRaidConfig() impl.RaidConfig {
	return impl.RaidConfig{
		MaxRaids:      8,
		MaxMembers:    16,
		MaxAttendance: 32,
		CloseBudget:   16,
		CompactBudget: 16,
	}
}

func newRaidLedger(t *testing.T, cfg impl.RaidConfig) *impl.RaidAttendanceLedger {
	t.Helper()
	return impl.NewRaidAttendanceLedger(cfg)
}

func registerRaidMember(t *testing.T, ledger *impl.RaidAttendanceLedger, memberID string) {
	t.Helper()
	if err := ledger.RegisterMember(memberID); err != nil {
		t.Fatalf("RegisterMember(%s): %v", memberID, err)
	}
}

func scheduleRaid(t *testing.T, ledger *impl.RaidAttendanceLedger, raidID string, capacity int, credit int64) impl.Raid {
	t.Helper()
	raid, err := ledger.ScheduleRaid(impl.RaidRequest{RaidID: raidID, Capacity: capacity, Credit: credit})
	if err != nil {
		t.Fatalf("ScheduleRaid(%s, %d, %d): %v", raidID, capacity, credit, err)
	}
	return raid
}

func enrollRaidMember(t *testing.T, ledger *impl.RaidAttendanceLedger, raidID, memberID string) impl.Attendance {
	t.Helper()
	attendance, err := ledger.Enroll(raidID, memberID)
	if err != nil {
		t.Fatalf("Enroll(%s, %s): %v", raidID, memberID, err)
	}
	return attendance
}

func checkInRaidMember(t *testing.T, ledger *impl.RaidAttendanceLedger, raidID, memberID string) impl.Attendance {
	t.Helper()
	attendance, err := ledger.CheckIn(raidID, memberID)
	if err != nil {
		t.Fatalf("CheckIn(%s, %s): %v", raidID, memberID, err)
	}
	return attendance
}

func TestNewRaidLedgerStartsEmpty(t *testing.T) {
	cfg := testRaidConfig()
	ledger := newRaidLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Members(); len(got) != 0 {
		t.Fatalf("Members() = %+v, want no members", got)
	}
	if _, ok := ledger.Member("alice"); ok {
		t.Fatal("Member reported a member that was never registered")
	}
	if got := ledger.Raids(); len(got) != 0 {
		t.Fatalf("Raids() = %+v, want no raids", got)
	}
	if _, ok := ledger.Raid("raid-a"); ok {
		t.Fatal("Raid reported a raid that was never scheduled")
	}
	if _, ok := ledger.Attendance("raid-a", "alice"); ok {
		t.Fatal("Attendance reported a record that was never enrolled")
	}
	if got := ledger.MemberAttendance("alice"); len(got) != 0 {
		t.Fatalf("MemberAttendance(alice) = %+v, want none", got)
	}
	if got := ledger.RaidAttendance("raid-a"); len(got) != 0 {
		t.Fatalf("RaidAttendance(raid-a) = %+v, want none", got)
	}
	if got := ledger.MembersByStatus(impl.AttendanceEnrolled); len(got) != 0 {
		t.Fatalf("MembersByStatus(enrolled) = %+v, want none", got)
	}
	if got := ledger.MemberCredits("alice"); got != 0 {
		t.Fatalf("MemberCredits(alice) = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Raids != 0 || stats.Members != 0 || stats.CheckIns != 0 || stats.Credits != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	registerRaidMember(t, ledger, "alice")
	member, ok := ledger.Member("alice")
	if !ok || member.MemberID != "alice" || member.Raids != 0 || member.Credits != 0 {
		t.Fatalf("Member(alice) = %+v/%v, want a fresh member", member, ok)
	}
	if got := ledger.Members(); len(got) != 1 || got[0].MemberID != "alice" {
		t.Fatalf("Members() = %+v, want alice only", got)
	}
	raid := scheduleRaid(t, ledger, "raid-a", 3, 100)
	if raid.Status != impl.RaidOpen || raid.Capacity != 3 || raid.Credit != 100 || raid.Revision != 1 {
		t.Fatalf("ScheduleRaid = %+v, want an open raid at revision 1", raid)
	}
	enrolled := enrollRaidMember(t, ledger, "raid-a", "alice")
	if enrolled.Status != impl.AttendanceEnrolled || enrolled.Revision != 2 {
		t.Fatalf("Enroll = %+v, want enrolled at revision 2", enrolled)
	}
	if stored, ok := ledger.Raid("raid-a"); !ok || stored.Enrolled != 1 || stored.Attended != 0 {
		t.Fatalf("Raid after enrollment = %+v/%v, want one enrolled member", stored, ok)
	}
	checked := checkInRaidMember(t, ledger, "raid-a", "alice")
	if checked.Status != impl.AttendanceAttended || checked.Revision != 3 {
		t.Fatalf("CheckIn = %+v, want attended at revision 3", checked)
	}
	receipt, err := ledger.Award("raid-a", "alice")
	if err != nil {
		t.Fatalf("Award: %v", err)
	}
	if receipt.Credit != 100 || receipt.Revision != 4 {
		t.Fatalf("Award = %+v, want 100 credits at revision 4", receipt)
	}
	if got := ledger.MemberCredits("alice"); got != 100 {
		t.Fatalf("MemberCredits(alice) = %d, want 100", got)
	}
	stored, ok := ledger.Attendance("raid-a", "alice")
	if !ok || stored.Status != impl.AttendanceCredited {
		t.Fatalf("Attendance after award = %+v/%v, want credited", stored, ok)
	}
	stats = ledger.Stats()
	if stats.Raids != 1 || stats.Members != 1 || stats.Open != 1 || stats.Attended != 1 || stats.Credited != 1 || stats.CheckIns != 1 || stats.Awards != 1 || stats.Credits != 100 {
		t.Fatalf("Stats() = %+v, want one fully attended and awarded raid", stats)
	}
}

func TestConfigureShrinksRaidHeadroom(t *testing.T) {
	cfg := testRaidConfig()
	cfg.MaxMembers = 3
	cfg.MaxRaids = 3
	ledger := newRaidLedger(t, cfg)
	registerRaidMember(t, ledger, "member-a")
	registerRaidMember(t, ledger, "member-b")
	registerRaidMember(t, ledger, "member-c")
	tight := cfg
	tight.MaxMembers = 2
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after Configure", got)
	}
	if err := ledger.RegisterMember("member-d"); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("RegisterMember beyond the tightened capacity = %v, want ErrMemberLimit", err)
	}
	if got := ledger.Members(); len(got) != 3 {
		t.Fatalf("Members() = %+v, want the three existing members", got)
	}
	scheduleRaid(t, ledger, "raid-a", 2, 10)
	scheduleRaid(t, ledger, "raid-b", 2, 10)
	scheduleRaid(t, ledger, "raid-c", 2, 10)
	if _, err := ledger.ScheduleRaid(impl.RaidRequest{RaidID: "raid-d", Capacity: 2, Credit: 10}); !errors.Is(err, impl.ErrRaidLimit) {
		t.Fatalf("ScheduleRaid beyond the raid capacity = %v, want ErrRaidLimit", err)
	}
	if got := ledger.Raids(); len(got) != 3 {
		t.Fatalf("Raids() = %+v, want the three scheduled raids", got)
	}
	stats := ledger.Stats()
	if stats.Members != 3 || stats.Raids != 3 || stats.Open != 3 || stats.Rejected != 2 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want three members, three raids and two rejections", stats)
	}
}

func TestConfigureRejectsInvalidRaidBounds(t *testing.T) {
	cfg := testRaidConfig()
	ledger := newRaidLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RaidConfig
	}{
		{"zero raids", impl.RaidConfig{MaxRaids: 0, MaxMembers: 2, MaxAttendance: 2, CloseBudget: 2, CompactBudget: 2}},
		{"negative members", impl.RaidConfig{MaxRaids: 2, MaxMembers: -1, MaxAttendance: 2, CloseBudget: 2, CompactBudget: 2}},
		{"zero attendance", impl.RaidConfig{MaxRaids: 2, MaxMembers: 2, MaxAttendance: 0, CloseBudget: 2, CompactBudget: 2}},
		{"zero close budget", impl.RaidConfig{MaxRaids: 2, MaxMembers: 2, MaxAttendance: 2, CloseBudget: 0, CompactBudget: 2}},
		{"negative compact budget", impl.RaidConfig{MaxRaids: 2, MaxMembers: 2, MaxAttendance: 2, CloseBudget: 2, CompactBudget: -3}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxRaids = 12
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestScheduleAndEnrollRaid(t *testing.T) {
	ledger := newRaidLedger(t, testRaidConfig())
	registerRaidMember(t, ledger, "alice")
	registerRaidMember(t, ledger, "bob")
	first := scheduleRaid(t, ledger, "raid-a", 2, 50)
	second := scheduleRaid(t, ledger, "raid-b", 1, 20)
	if first.Revision != 1 || second.Revision != 2 {
		t.Fatalf("schedule revisions = %d/%d, want 1/2", first.Revision, second.Revision)
	}
	if got := ledger.Raids(); len(got) != 2 || got[0].RaidID != "raid-a" || got[1].RaidID != "raid-b" {
		t.Fatalf("Raids() = %+v, want raid-a then raid-b", got)
	}
	aliceRecord := enrollRaidMember(t, ledger, "raid-a", "alice")
	bobRecord := enrollRaidMember(t, ledger, "raid-a", "bob")
	if aliceRecord.Revision != 3 || bobRecord.Revision != 4 {
		t.Fatalf("enrollment revisions = %d/%d, want 3/4", aliceRecord.Revision, bobRecord.Revision)
	}
	if _, err := ledger.Enroll("raid-a", "alice"); !errors.Is(err, impl.ErrAttendanceExists) {
		t.Fatalf("duplicate Enroll = %v, want ErrAttendanceExists", err)
	}
	raid, ok := ledger.Raid("raid-a")
	if !ok || raid.Enrolled != 2 || raid.Attended != 0 || raid.Status != impl.RaidOpen {
		t.Fatalf("Raid(raid-a) = %+v/%v, want two enrolled members", raid, ok)
	}
	roster := ledger.RaidAttendance("raid-a")
	if len(roster) != 2 || roster[0].MemberID != "alice" || roster[1].MemberID != "bob" {
		t.Fatalf("RaidAttendance(raid-a) = %+v, want alice then bob", roster)
	}
	history := ledger.MemberAttendance("alice")
	if len(history) != 1 || history[0].RaidID != "raid-a" || history[0].Status != impl.AttendanceEnrolled {
		t.Fatalf("MemberAttendance(alice) = %+v, want raid-a enrolled", history)
	}
	if got := ledger.MembersByStatus(impl.AttendanceEnrolled); len(got) != 2 || got[0].MemberID != "alice" || got[1].MemberID != "bob" {
		t.Fatalf("MembersByStatus(enrolled) = %+v, want both members in raid order", got)
	}
	if _, err := ledger.ScheduleRaid(impl.RaidRequest{RaidID: "raid-a", Capacity: 1, Credit: 5}); !errors.Is(err, impl.ErrRaidExists) {
		t.Fatalf("duplicate ScheduleRaid = %v, want ErrRaidExists", err)
	}
	if _, err := ledger.ScheduleRaid(impl.RaidRequest{RaidID: "raid-c", Capacity: 0, Credit: 5}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ScheduleRaid with zero capacity = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Raids != 2 || stats.Members != 2 || stats.Enrolled != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two raids, two enrollments and three rejections", stats)
	}
}

func TestCheckInCountsOnce(t *testing.T) {
	ledger := newRaidLedger(t, testRaidConfig())
	registerRaidMember(t, ledger, "alice")
	scheduleRaid(t, ledger, "raid-a", 2, 10)
	enrollRaidMember(t, ledger, "raid-a", "alice")
	attended := checkInRaidMember(t, ledger, "raid-a", "alice")
	if attended.Status != impl.AttendanceAttended || attended.Revision != 3 {
		t.Fatalf("CheckIn = %+v, want attended at revision 3", attended)
	}
	if _, err := ledger.CheckIn("raid-a", "alice"); !errors.Is(err, impl.ErrAttendanceState) {
		t.Fatalf("repeated CheckIn = %v, want ErrAttendanceState", err)
	}
	if err := ledger.Leave("raid-a", "alice"); !errors.Is(err, impl.ErrAttendanceState) {
		t.Fatalf("Leave after check-in = %v, want ErrAttendanceState", err)
	}
	raid, ok := ledger.Raid("raid-a")
	if !ok || raid.Enrolled != 0 || raid.Attended != 1 {
		t.Fatalf("Raid(raid-a) = %+v/%v, want one attended member", raid, ok)
	}
	stats := ledger.Stats()
	if stats.CheckIns != 1 || stats.Enrolled != 0 || stats.Attended != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one check-in and two rejections", stats)
	}
}

func TestLeaveReleasesRaidSlot(t *testing.T) {
	ledger := newRaidLedger(t, testRaidConfig())
	registerRaidMember(t, ledger, "alice")
	registerRaidMember(t, ledger, "bob")
	scheduleRaid(t, ledger, "raid-a", 2, 10)
	enrollRaidMember(t, ledger, "raid-a", "alice")
	enrollRaidMember(t, ledger, "raid-a", "bob")
	if err := ledger.Leave("raid-a", "alice"); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	stored, ok := ledger.Attendance("raid-a", "alice")
	if !ok || stored.Status != impl.AttendanceWithdrawn || stored.Revision != 4 {
		t.Fatalf("Attendance after leave = %+v/%v, want withdrawn at revision 4", stored, ok)
	}
	raid, ok := ledger.Raid("raid-a")
	if !ok || raid.Enrolled != 1 || raid.Withdrawn != 1 {
		t.Fatalf("Raid(raid-a) = %+v/%v, want one enrolled and one withdrawn", raid, ok)
	}
	if _, err := ledger.CheckIn("raid-a", "alice"); !errors.Is(err, impl.ErrAttendanceState) {
		t.Fatalf("CheckIn after leave = %v, want ErrAttendanceState", err)
	}
	if _, err := ledger.Enroll("raid-a", "alice"); !errors.Is(err, impl.ErrAttendanceExists) {
		t.Fatalf("re-Enroll after leave = %v, want ErrAttendanceExists", err)
	}
	if _, err := ledger.Award("raid-a", "alice"); !errors.Is(err, impl.ErrAttendanceState) {
		t.Fatalf("Award after leave = %v, want ErrAttendanceState", err)
	}
	if got := ledger.RaidAttendance("raid-a"); len(got) != 2 {
		t.Fatalf("RaidAttendance(raid-a) = %+v, want both records kept", got)
	}
	if got := ledger.MembersByStatus(impl.AttendanceWithdrawn); len(got) != 1 || got[0].MemberID != "alice" {
		t.Fatalf("MembersByStatus(withdrawn) = %+v, want alice", got)
	}
	stats := ledger.Stats()
	if stats.Enrolled != 1 || stats.Withdrawn != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one enrolled, one withdrawn and three rejections", stats)
	}
}

func TestAwardCreditsOnce(t *testing.T) {
	ledger := newRaidLedger(t, testRaidConfig())
	registerRaidMember(t, ledger, "alice")
	scheduleRaid(t, ledger, "raid-a", 2, 40)
	enrollRaidMember(t, ledger, "raid-a", "alice")
	checkInRaidMember(t, ledger, "raid-a", "alice")
	receipt, err := ledger.Award("raid-a", "alice")
	if err != nil {
		t.Fatalf("Award: %v", err)
	}
	if receipt.Credit != 40 || receipt.Revision != 4 {
		t.Fatalf("Award = %+v, want 40 credits at revision 4", receipt)
	}
	if _, err := ledger.Award("raid-a", "alice"); !errors.Is(err, impl.ErrAttendanceState) {
		t.Fatalf("repeated Award = %v, want ErrAttendanceState", err)
	}
	if got := ledger.MemberCredits("alice"); got != 40 {
		t.Fatalf("MemberCredits(alice) = %d, want 40", got)
	}
	member, ok := ledger.Member("alice")
	if !ok || member.Raids != 1 || member.Credits != 40 {
		t.Fatalf("Member(alice) = %+v/%v, want one raid and 40 credits", member, ok)
	}
	raid, ok := ledger.Raid("raid-a")
	if !ok || raid.Credited != 1 || raid.Attended != 1 {
		t.Fatalf("Raid(raid-a) = %+v/%v, want one credited member", raid, ok)
	}
	stats := ledger.Stats()
	if stats.Awards != 1 || stats.Credits != 40 || stats.Credited != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one award and one rejection", stats)
	}
}

func TestEnrollRejectsUnknownAndClosedRaid(t *testing.T) {
	ledger := newRaidLedger(t, testRaidConfig())
	registerRaidMember(t, ledger, "alice")
	registerRaidMember(t, ledger, "bob")
	scheduleRaid(t, ledger, "raid-a", 1, 10)
	scheduleRaid(t, ledger, "raid-b", 1, 10)
	if _, err := ledger.Enroll("raid-x", "alice"); !errors.Is(err, impl.ErrRaidMissing) {
		t.Fatalf("Enroll for an unknown raid = %v, want ErrRaidMissing", err)
	}
	if _, err := ledger.Enroll("raid-a", "carol"); !errors.Is(err, impl.ErrMemberMissing) {
		t.Fatalf("Enroll for an unregistered member = %v, want ErrMemberMissing", err)
	}
	if _, err := ledger.Enroll("", "alice"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty raid = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Enroll("raid-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty member = %v, want ErrInvalidArgument", err)
	}
	enrollRaidMember(t, ledger, "raid-a", "alice")
	if _, err := ledger.Enroll("raid-a", "bob"); !errors.Is(err, impl.ErrRaidCapacity) {
		t.Fatalf("Enroll into a full raid = %v, want ErrRaidCapacity", err)
	}
	closed, err := ledger.CloseRaid("raid-b")
	if err != nil {
		t.Fatalf("CloseRaid: %v", err)
	}
	if closed.Examined != 0 || closed.MarkedAbsent != 0 || closed.Remaining != 0 || closed.Status != impl.RaidClosed || closed.Generation != 2 {
		t.Fatalf("CloseRaid(raid-b) = %+v, want an empty closed raid at generation 2", closed)
	}
	if _, err := ledger.Enroll("raid-b", "alice"); !errors.Is(err, impl.ErrRaidState) {
		t.Fatalf("Enroll into a closed raid = %v, want ErrRaidState", err)
	}
	stats := ledger.Stats()
	if stats.Raids != 2 || stats.Members != 2 || stats.Open != 1 || stats.Closed != 1 || stats.Enrolled != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one open and one closed raid with six rejections", stats)
	}
}

func TestMembersByStatusFollowsTransitions(t *testing.T) {
	ledger := newRaidLedger(t, testRaidConfig())
	registerRaidMember(t, ledger, "alice")
	registerRaidMember(t, ledger, "bob")
	registerRaidMember(t, ledger, "carol")
	scheduleRaid(t, ledger, "raid-a", 3, 10)
	scheduleRaid(t, ledger, "raid-b", 3, 20)
	enrollRaidMember(t, ledger, "raid-a", "alice")
	enrollRaidMember(t, ledger, "raid-a", "bob")
	enrollRaidMember(t, ledger, "raid-b", "carol")
	checkInRaidMember(t, ledger, "raid-a", "alice")
	if err := ledger.Leave("raid-a", "bob"); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	checkInRaidMember(t, ledger, "raid-b", "carol")
	if _, err := ledger.Award("raid-b", "carol"); err != nil {
		t.Fatalf("Award: %v", err)
	}
	attended := ledger.MembersByStatus(impl.AttendanceAttended)
	if len(attended) != 1 || attended[0].RaidID != "raid-a" || attended[0].MemberID != "alice" {
		t.Fatalf("MembersByStatus(attended) = %+v, want alice in raid-a", attended)
	}
	credited := ledger.MembersByStatus(impl.AttendanceCredited)
	if len(credited) != 1 || credited[0].RaidID != "raid-b" || credited[0].MemberID != "carol" {
		t.Fatalf("MembersByStatus(credited) = %+v, want carol in raid-b", credited)
	}
	withdrawn := ledger.MembersByStatus(impl.AttendanceWithdrawn)
	if len(withdrawn) != 1 || withdrawn[0].RaidID != "raid-a" || withdrawn[0].MemberID != "bob" {
		t.Fatalf("MembersByStatus(withdrawn) = %+v, want bob in raid-a", withdrawn)
	}
	if got := ledger.MembersByStatus(impl.AttendanceEnrolled); len(got) != 0 {
		t.Fatalf("MembersByStatus(enrolled) = %+v, want none", got)
	}
	if got := ledger.MembersByStatus("unknown"); len(got) != 0 {
		t.Fatalf("MembersByStatus(unknown) = %+v, want none", got)
	}
	roster := ledger.RaidAttendance("raid-a")
	if len(roster) != 2 || roster[0].Status != impl.AttendanceAttended || roster[1].Status != impl.AttendanceWithdrawn {
		t.Fatalf("RaidAttendance(raid-a) = %+v, want alice attended then bob withdrawn", roster)
	}
	history := ledger.MemberAttendance("carol")
	if len(history) != 1 || history[0].RaidID != "raid-b" || history[0].Status != impl.AttendanceCredited {
		t.Fatalf("MemberAttendance(carol) = %+v, want raid-b credited", history)
	}
	if got := ledger.MemberCredits("carol"); got != 20 {
		t.Fatalf("MemberCredits(carol) = %d, want 20", got)
	}
	stats := ledger.Stats()
	if stats.Enrolled != 0 || stats.Attended != 1 || stats.Credited != 1 || stats.Withdrawn != 1 {
		t.Fatalf("Stats() = %+v, want one record in each live state", stats)
	}
}

func TestCloseRaidStaysWithinBudget(t *testing.T) {
	cfg := testRaidConfig()
	cfg.MaxMembers = 64
	cfg.MaxRaids = 4
	cfg.MaxAttendance = 100
	cfg.CloseBudget = 16
	ledger := newRaidLedger(t, cfg)
	for i := 0; i < 40; i++ {
		registerRaidMember(t, ledger, fmt.Sprintf("member-%02d", i))
	}
	scheduleRaid(t, ledger, "raid-a", 40, 5)
	for i := 0; i < 40; i++ {
		enrollRaidMember(t, ledger, "raid-a", fmt.Sprintf("member-%02d", i))
	}
	rounds := 0
	for {
		raid, ok := ledger.Raid("raid-a")
		if !ok {
			t.Fatalf("Raid(raid-a) disappeared")
		}
		if raid.Status == impl.RaidClosed {
			break
		}
		report, err := ledger.CloseRaid("raid-a")
		if err != nil {
			t.Fatalf("CloseRaid round %d: %v", rounds, err)
		}
		if report.Examined < 1 || report.Examined > cfg.CloseBudget {
			t.Fatalf("CloseRaid round %d examined %d records, want between 1 and %d", rounds, report.Examined, cfg.CloseBudget)
		}
		if report.MarkedAbsent != report.Examined {
			t.Fatalf("CloseRaid round %d = %+v, want every examined record marked absent", rounds, report)
		}
		if report.Remaining != 40-(rounds+1)*cfg.CloseBudget && report.Remaining != 0 {
			t.Fatalf("CloseRaid round %d remaining = %d, want the bounded remainder", rounds, report.Remaining)
		}
		if report.Generation != uint64(rounds+2) {
			t.Fatalf("CloseRaid round %d generation = %d, want %d", rounds, report.Generation, rounds+2)
		}
		rounds++
		if rounds > 6 {
			t.Fatal("CloseRaid did not converge within six bounded passes")
		}
	}
	if rounds != 3 {
		t.Fatalf("CloseRaid converged in %d passes, want 3", rounds)
	}
	raid, ok := ledger.Raid("raid-a")
	if !ok || raid.Status != impl.RaidClosed || raid.Enrolled != 0 || raid.Absent != 40 {
		t.Fatalf("Raid after closing = %+v/%v, want a closed raid with 40 absent members", raid, ok)
	}
	if got := ledger.MembersByStatus(impl.AttendanceAbsent); len(got) != 40 {
		t.Fatalf("MembersByStatus(absent) = %d records, want 40", len(got))
	}
	if _, err := ledger.Enroll("raid-a", "member-00"); !errors.Is(err, impl.ErrRaidState) {
		t.Fatalf("Enroll after closing = %v, want ErrRaidState", err)
	}
	if _, err := ledger.CloseRaid("raid-a"); !errors.Is(err, impl.ErrRaidState) {
		t.Fatalf("repeated CloseRaid = %v, want ErrRaidState", err)
	}
	stats := ledger.Stats()
	if stats.Absent != 40 || stats.Enrolled != 0 || stats.Closed != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want 40 absent records and two rejections", stats)
	}
}

func TestCloseRaidMarksOnlyEnrolled(t *testing.T) {
	ledger := newRaidLedger(t, testRaidConfig())
	registerRaidMember(t, ledger, "alice")
	registerRaidMember(t, ledger, "bob")
	scheduleRaid(t, ledger, "raid-a", 2, 30)
	enrollRaidMember(t, ledger, "raid-a", "alice")
	enrollRaidMember(t, ledger, "raid-a", "bob")
	checkInRaidMember(t, ledger, "raid-a", "alice")
	if _, err := ledger.Award("raid-a", "alice"); err != nil {
		t.Fatalf("Award: %v", err)
	}
	report, err := ledger.CloseRaid("raid-a")
	if err != nil {
		t.Fatalf("CloseRaid: %v", err)
	}
	if report.Examined != 1 || report.MarkedAbsent != 1 || report.Remaining != 0 || report.Status != impl.RaidClosed || report.Generation != 2 {
		t.Fatalf("CloseRaid = %+v, want bob marked absent and the raid closed", report)
	}
	aliceRecord, ok := ledger.Attendance("raid-a", "alice")
	if !ok || aliceRecord.Status != impl.AttendanceCredited {
		t.Fatalf("Attendance(alice) = %+v/%v, want the credited record preserved", aliceRecord, ok)
	}
	bobRecord, ok := ledger.Attendance("raid-a", "bob")
	if !ok || bobRecord.Status != impl.AttendanceAbsent {
		t.Fatalf("Attendance(bob) = %+v/%v, want the absent record", bobRecord, ok)
	}
	if _, err := ledger.Award("raid-a", "bob"); !errors.Is(err, impl.ErrAttendanceState) {
		t.Fatalf("Award for an absent member = %v, want ErrAttendanceState", err)
	}
	if _, err := ledger.CheckIn("raid-a", "bob"); !errors.Is(err, impl.ErrAttendanceState) {
		t.Fatalf("CheckIn for an absent member = %v, want ErrAttendanceState", err)
	}
	stats := ledger.Stats()
	if stats.Attended != 1 || stats.Credited != 1 || stats.Absent != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one credited and one absent record", stats)
	}
}

func TestCompactDropsClosedRaidAttendance(t *testing.T) {
	ledger := newRaidLedger(t, testRaidConfig())
	registerRaidMember(t, ledger, "alice")
	registerRaidMember(t, ledger, "bob")
	scheduleRaid(t, ledger, "raid-a", 2, 10)
	enrollRaidMember(t, ledger, "raid-a", "alice")
	enrollRaidMember(t, ledger, "raid-a", "bob")
	checkInRaidMember(t, ledger, "raid-a", "alice")
	if _, err := ledger.Award("raid-a", "alice"); err != nil {
		t.Fatalf("Award: %v", err)
	}
	if _, err := ledger.CloseRaid("raid-a"); err != nil {
		t.Fatalf("CloseRaid: %v", err)
	}
	scheduleRaid(t, ledger, "raid-b", 2, 20)
	enrollRaidMember(t, ledger, "raid-b", "alice")
	checkInRaidMember(t, ledger, "raid-b", "alice")
	compacted, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if compacted.EntriesBefore != 3 || compacted.EntriesAfter != 1 || compacted.Dropped != 2 || compacted.Generation != 3 {
		t.Fatalf("Compact = %+v, want the two closed-raid records dropped at generation 3", compacted)
	}
	if _, ok := ledger.Attendance("raid-a", "alice"); ok {
		t.Fatal("Attendance(raid-a, alice) survived compaction of the closed raid")
	}
	if _, ok := ledger.Attendance("raid-a", "bob"); ok {
		t.Fatal("Attendance(raid-a, bob) survived compaction of the closed raid")
	}
	live, ok := ledger.Attendance("raid-b", "alice")
	if !ok || live.Status != impl.AttendanceAttended {
		t.Fatalf("Attendance(raid-b, alice) = %+v/%v, want the open-raid record preserved", live, ok)
	}
	if got := ledger.MemberCredits("alice"); got != 10 {
		t.Fatalf("MemberCredits(alice) = %d, want the credited total preserved", got)
	}
	member, ok := ledger.Member("alice")
	if !ok || member.Raids != 1 || member.Credits != 10 {
		t.Fatalf("Member(alice) = %+v/%v, want one live record and 10 credits", member, ok)
	}
	if got := ledger.RaidAttendance("raid-a"); len(got) != 0 {
		t.Fatalf("RaidAttendance(raid-a) = %+v, want none", got)
	}
	stats := ledger.Stats()
	if stats.Raids != 2 || stats.Open != 1 || stats.Closed != 1 || stats.Attended != 1 || stats.Credited != 0 || stats.Absent != 0 {
		t.Fatalf("Stats() = %+v, want only the open raid's record", stats)
	}
	again, err := ledger.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if again.Dropped != 0 || again.Generation != 3 {
		t.Fatalf("empty Compact = %+v, want no change", again)
	}
}

func TestSnapshotRoundTripKeepsAttendance(t *testing.T) {
	cfg := testRaidConfig()
	ledger := newRaidLedger(t, cfg)
	registerRaidMember(t, ledger, "alice")
	registerRaidMember(t, ledger, "bob")
	scheduleRaid(t, ledger, "raid-a", 2, 10)
	enrollRaidMember(t, ledger, "raid-a", "alice")
	enrollRaidMember(t, ledger, "raid-a", "bob")
	checkInRaidMember(t, ledger, "raid-a", "alice")
	if _, err := ledger.Award("raid-a", "alice"); err != nil {
		t.Fatalf("Award: %v", err)
	}
	if _, err := ledger.CloseRaid("raid-a"); err != nil {
		t.Fatalf("CloseRaid: %v", err)
	}
	scheduleRaid(t, ledger, "raid-b", 2, 25)
	enrollRaidMember(t, ledger, "raid-b", "bob")
	checkInRaidMember(t, ledger, "raid-b", "bob")
	if _, err := ledger.Award("raid-b", "bob"); err != nil {
		t.Fatalf("Award: %v", err)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRaidAttendanceLedger(impl.RaidConfig{
		MaxRaids:      2,
		MaxMembers:    2,
		MaxAttendance: 2,
		CloseBudget:   1,
		CompactBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	raidA, ok := fresh.Raid("raid-a")
	if !ok || raidA.Status != impl.RaidClosed || raidA.Absent != 1 || raidA.Credited != 1 {
		t.Fatalf("Raid(raid-a) after restore = %+v/%v, want the closed raid", raidA, ok)
	}
	raidB, ok := fresh.Raid("raid-b")
	if !ok || raidB.Status != impl.RaidOpen || raidB.Credited != 1 {
		t.Fatalf("Raid(raid-b) after restore = %+v/%v, want the open raid", raidB, ok)
	}
	aliceRecord, ok := fresh.Attendance("raid-a", "alice")
	if !ok || aliceRecord.Status != impl.AttendanceCredited {
		t.Fatalf("Attendance(raid-a, alice) after restore = %+v/%v, want credited", aliceRecord, ok)
	}
	bobAbsent, ok := fresh.Attendance("raid-a", "bob")
	if !ok || bobAbsent.Status != impl.AttendanceAbsent {
		t.Fatalf("Attendance(raid-a, bob) after restore = %+v/%v, want absent", bobAbsent, ok)
	}
	bobCredited, ok := fresh.Attendance("raid-b", "bob")
	if !ok || bobCredited.Status != impl.AttendanceCredited {
		t.Fatalf("Attendance(raid-b, bob) after restore = %+v/%v, want credited", bobCredited, ok)
	}
	if got := fresh.MemberCredits("alice"); got != 10 {
		t.Fatalf("MemberCredits(alice) after restore = %d, want 10", got)
	}
	if got := fresh.MemberCredits("bob"); got != 25 {
		t.Fatalf("MemberCredits(bob) after restore = %d, want 25", got)
	}
	if got := fresh.MembersByStatus(impl.AttendanceCredited); len(got) != 2 || got[0].RaidID != "raid-a" || got[1].RaidID != "raid-b" {
		t.Fatalf("MembersByStatus(credited) after restore = %+v, want both credited records", got)
	}
	registerRaidMember(t, fresh, "carol")
	scheduleRaid(t, fresh, "raid-c", 2, 5)
	enrollRaidMember(t, fresh, "raid-c", "carol")
	checkInRaidMember(t, fresh, "raid-c", "carol")
	receipt, err := fresh.Award("raid-c", "carol")
	if err != nil {
		t.Fatalf("Award after restore: %v", err)
	}
	if receipt.Credit != 5 {
		t.Fatalf("Award after restore = %+v, want 5 credits", receipt)
	}
	closed, err := fresh.CloseRaid("raid-c")
	if err != nil {
		t.Fatalf("CloseRaid after restore: %v", err)
	}
	if closed.Status != impl.RaidClosed || closed.Generation != 3 {
		t.Fatalf("CloseRaid after restore = %+v, want the raid closed at generation 3", closed)
	}
	compacted, err := fresh.Compact()
	if err != nil {
		t.Fatalf("Compact after restore: %v", err)
	}
	if compacted.EntriesBefore != 4 || compacted.EntriesAfter != 1 || compacted.Dropped != 3 || compacted.Generation != 4 {
		t.Fatalf("Compact after restore = %+v, want both closed raids dropped", compacted)
	}
	if got := fresh.MemberCredits("carol"); got != 5 {
		t.Fatalf("MemberCredits(carol) after compaction = %d, want 5", got)
	}
	stats := fresh.Stats()
	if stats.Raids != 3 || stats.Members != 3 || stats.Open != 1 || stats.Closed != 2 || stats.Attended != 1 || stats.Credited != 1 || stats.Awards != 3 || stats.Credits != 40 {
		t.Fatalf("Stats() after restore operations = %+v", stats)
	}
}

func TestRestoreRejectsUnreadableRaidPayload(t *testing.T) {
	ledger := newRaidLedger(t, testRaidConfig())
	registerRaidMember(t, ledger, "alice")
	scheduleRaid(t, ledger, "raid-a", 2, 10)
	enrollRaidMember(t, ledger, "raid-a", "alice")
	checkInRaidMember(t, ledger, "raid-a", "alice")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-raid-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if stored, ok := ledger.Attendance("raid-a", "alice"); !ok || stored.Status != impl.AttendanceAttended {
			t.Fatalf("Attendance after rejected payload %d = %+v/%v, want the live record", i, stored, ok)
		}
		if got := ledger.MemberCredits("alice"); got != 0 {
			t.Fatalf("MemberCredits after rejected payload %d = %d, want 0", i, got)
		}
		if got := ledger.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	receipt, err := ledger.Award("raid-a", "alice")
	if err != nil {
		t.Fatalf("Award after rejected payloads: %v", err)
	}
	if receipt.Credit != 10 {
		t.Fatalf("Award after rejected payloads = %+v, want 10 credits", receipt)
	}
	stats := ledger.Stats()
	if stats.CheckIns != 1 || stats.Awards != 1 || stats.Credits != 10 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live ledger untouched", stats)
	}
}

func TestParallelCheckInsForSeparateMembers(t *testing.T) {
	cfg := testRaidConfig()
	cfg.MaxMembers = 16
	cfg.MaxRaids = 2
	cfg.MaxAttendance = 16
	ledger := newRaidLedger(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		memberID := fmt.Sprintf("member-%d", i)
		registerRaidMember(t, ledger, memberID)
	}
	scheduleRaid(t, ledger, "raid-a", 6, 5)
	for i := 0; i < 6; i++ {
		enrollRaidMember(t, ledger, "raid-a", fmt.Sprintf("member-%d", i))
	}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			memberID := fmt.Sprintf("member-%d", index)
			if _, err := ledger.CheckIn("raid-a", memberID); err != nil {
				failures <- fmt.Errorf("CheckIn(%s): %w", memberID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel check-in: %v", err)
	}
	raid, ok := ledger.Raid("raid-a")
	if !ok || raid.Enrolled != 0 || raid.Attended != 6 {
		t.Fatalf("Raid after parallel check-ins = %+v/%v, want six attended members", raid, ok)
	}
	stats := ledger.Stats()
	if stats.CheckIns != 6 || stats.Attended != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() after parallel check-ins = %+v, want six counted check-ins", stats)
	}
	awardFailures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			memberID := fmt.Sprintf("member-%d", index)
			receipt, err := ledger.Award("raid-a", memberID)
			if err != nil {
				awardFailures <- fmt.Errorf("Award(%s): %w", memberID, err)
				return
			}
			if receipt.Credit != 5 {
				awardFailures <- fmt.Errorf("Award(%s) = %+v, want 5 credits", memberID, receipt)
			}
		}(i)
	}
	wg.Wait()
	close(awardFailures)
	for err := range awardFailures {
		t.Fatalf("parallel award: %v", err)
	}
	for i := 0; i < 6; i++ {
		memberID := fmt.Sprintf("member-%d", i)
		if got := ledger.MemberCredits(memberID); got != 5 {
			t.Fatalf("MemberCredits(%s) = %d, want 5", memberID, got)
		}
	}
	if got := ledger.MembersByStatus(impl.AttendanceCredited); len(got) != 6 {
		t.Fatalf("MembersByStatus(credited) = %d records, want 6", len(got))
	}
	stats = ledger.Stats()
	if stats.Awards != 6 || stats.Credits != 30 || stats.Rejected != 0 {
		t.Fatalf("Stats() after parallel awards = %+v, want six awards worth 30", stats)
	}
}
