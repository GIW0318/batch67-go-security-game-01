package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-mount-flag-revalidation"
)

func testMountConfig() impl.MountConfig {
	return impl.MountConfig{
		MaxMounts:   32,
		FlagSets:    8,
		SweepBudget: 4,
	}
}

func newMountGate(t *testing.T, cfg impl.MountConfig) *impl.MountGate {
	t.Helper()
	return impl.NewMountGate(cfg)
}

func addMount(t *testing.T, gate *impl.MountGate, path, source string, flags []string) impl.MountPoint {
	t.Helper()
	mount, err := gate.AddMount(path, source, flags)
	if err != nil {
		t.Fatalf("AddMount(%s, %s): %v", path, source, err)
	}
	return mount
}

func remount(t *testing.T, gate *impl.MountGate, path string, flags []string) impl.MountRemount {
	t.Helper()
	report, err := gate.Remount(path, flags)
	if err != nil {
		t.Fatalf("Remount(%s): %v", path, err)
	}
	return report
}

func beginRemount(t *testing.T, gate *impl.MountGate, path string, flags []string) impl.MountTicket {
	t.Helper()
	ticket, err := gate.BeginRemount(path, flags)
	if err != nil {
		t.Fatalf("BeginRemount(%s): %v", path, err)
	}
	return ticket
}

func commitRemount(t *testing.T, gate *impl.MountGate, ticketID string) impl.MountRemount {
	t.Helper()
	report, err := gate.CommitRemount(ticketID)
	if err != nil {
		t.Fatalf("CommitRemount(%s): %v", ticketID, err)
	}
	return report
}

func checkMountOpen(t *testing.T, gate *impl.MountGate, path string) impl.MountVerdict {
	t.Helper()
	verdict, err := gate.CheckOpen(path)
	if err != nil {
		t.Fatalf("CheckOpen(%s): %v", path, err)
	}
	return verdict
}

func TestNewMountGateStartsEmpty(t *testing.T) {
	cfg := testMountConfig()
	gate := impl.NewMountGate(cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.MountCount(); got != 0 {
		t.Fatalf("MountCount() = %d, want no mount points", got)
	}
	if got := gate.FlagSetCount(); got != 0 {
		t.Fatalf("FlagSetCount() = %d, want no flag sets", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want an empty table", got)
	}
	if _, ok := gate.Mount("/data"); ok {
		t.Fatal("Mount reported a point that was never added")
	}
	if got := gate.Mounts(); len(got) != 0 {
		t.Fatalf("Mounts() = %+v, want none", got)
	}
	if _, ok := gate.FlagSet(1); ok {
		t.Fatal("FlagSet reported a set that was never interned")
	}
	if got := gate.FlagSets(); len(got) != 0 {
		t.Fatalf("FlagSets() = %+v, want none", got)
	}
	if got := gate.SuperblockFlags("/data"); len(got) != 0 {
		t.Fatalf("SuperblockFlags(/data) = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Mounts != 0 || stats.FlagSets != 0 || stats.Opens != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	mount := addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec, impl.MountNoSuid})
	if mount.Path != "/data" || mount.Source != "/dev/sda1" || mount.Generation != 1 || mount.Opens != 0 {
		t.Fatalf("AddMount = %+v, want the first mount revision", mount)
	}
	if len(mount.Flags) != 2 || mount.Flags[0] != impl.MountNoExec || mount.Flags[1] != impl.MountNoSuid {
		t.Fatalf("AddMount flags = %+v, want noexec and nosuid in flag order", mount.Flags)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() after the first mount = %d, want 2", got)
	}
	set, ok := gate.FlagSet(mount.FlagSet)
	if !ok || set.RefCount != 1 || len(set.Flags) != 2 {
		t.Fatalf("FlagSet(%d) = %+v/%v, want the one referenced flag set", mount.FlagSet, set, ok)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	gate := newMountGate(t, testMountConfig())
	tight := impl.MountConfig{MaxMounts: 1, FlagSets: 1, SweepBudget: 1}
	if err := gate.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec})
	if _, err := gate.AddMount("/srv", "/dev/sdb1", nil); !errors.Is(err, impl.ErrMountLimit) {
		t.Fatalf("AddMount beyond the configured capacity = %v, want ErrMountLimit", err)
	}
	if got := gate.MountCount(); got != 1 {
		t.Fatalf("MountCount() = %d, want the accepted mount", got)
	}
	verdict := checkMountOpen(t, gate, "/data/app")
	if verdict.Allowed || verdict.Reason != impl.OpenRestricted || verdict.Path != "/data" {
		t.Fatalf("CheckOpen = %+v, want a restricted verdict from /data", verdict)
	}
	stats := gate.Stats()
	if stats.Mounts != 1 || stats.FlagSets != 1 || stats.Opens != 1 || stats.Denied != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one mount and one denial", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testMountConfig()
	gate := impl.NewMountGate(cfg)
	cases := []struct {
		name string
		cfg  impl.MountConfig
	}{
		{"zero mounts", impl.MountConfig{MaxMounts: 0, FlagSets: 2, SweepBudget: 1}},
		{"negative mounts", impl.MountConfig{MaxMounts: -2, FlagSets: 2, SweepBudget: 1}},
		{"zero flag sets", impl.MountConfig{MaxMounts: 2, FlagSets: 0, SweepBudget: 1}},
		{"zero budget", impl.MountConfig{MaxMounts: 2, FlagSets: 2, SweepBudget: 0}},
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
	wider := cfg
	wider.MaxMounts = 40
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	addMount(t, gate, "/data", "/dev/sda1", nil)
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() after the first mount = %d, want 3", got)
	}
}

func TestAddMountAndCheckOpen(t *testing.T) {
	gate := newMountGate(t, testMountConfig())
	mount := addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec, impl.MountNoSuid})
	verdict := checkMountOpen(t, gate, "/data/app")
	if verdict.Allowed || verdict.Reason != impl.OpenRestricted || verdict.Path != "/data" || verdict.Source != "/dev/sda1" {
		t.Fatalf("CheckOpen(/data/app) = %+v, want the restricted /data mount", verdict)
	}
	if len(verdict.Flags) != 2 || verdict.Flags[0] != impl.MountNoExec || verdict.Flags[1] != impl.MountNoSuid {
		t.Fatalf("CheckOpen flags = %+v, want the current mount flags", verdict.Flags)
	}
	exact := checkMountOpen(t, gate, "/data")
	if exact.Allowed {
		t.Fatalf("CheckOpen(/data) = %+v, want a denial at the mount root", exact)
	}
	superblock := gate.SuperblockFlags("/data")
	if len(superblock) != 2 || superblock[0] != impl.MountNoExec || superblock[1] != impl.MountNoSuid {
		t.Fatalf("SuperblockFlags(/data) = %+v, want the mount flags", superblock)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Mounts != 1 || audit.FlagSets != 1 || audit.Superblocks != 1 || audit.Inconsistent != 0 || audit.Dirty {
		t.Fatalf("Audit() = %+v, want one consistent mount", audit)
	}
	stored, ok := gate.Mount("/data")
	if !ok || stored.Opens != 2 || stored.FlagSet != mount.FlagSet || stored.Generation != 1 {
		t.Fatalf("Mount(/data) = %+v/%v, want two access checks", stored, ok)
	}
	stats := gate.Stats()
	if stats.Mounts != 1 || stats.FlagSets != 1 || stats.Opens != 2 || stats.Denied != 2 || stats.Allowed != 0 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want two denials at generation 2", stats)
	}
}

func TestRemountAddsFlagAndKeepsDenial(t *testing.T) {
	gate := newMountGate(t, testMountConfig())
	addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec})
	first := checkMountOpen(t, gate, "/data/app")
	if first.Allowed {
		t.Fatalf("CheckOpen before the remount = %+v, want a denial", first)
	}
	report := remount(t, gate, "/data", []string{impl.MountNoExec, impl.MountReadOnly})
	if report.Path != "/data" || len(report.PreviousFlags) != 1 || report.PreviousFlags[0] != impl.MountNoExec {
		t.Fatalf("Remount = %+v, want the previous noexec flags", report)
	}
	if len(report.CurrentFlags) != 2 || report.CurrentFlags[0] != impl.MountNoExec || report.CurrentFlags[1] != impl.MountReadOnly || report.Generation != 3 {
		t.Fatalf("Remount = %+v, want noexec and readonly at generation 3", report)
	}
	stored, ok := gate.Mount("/data")
	if !ok || stored.Generation != 2 || len(stored.Flags) != 2 || stored.Flags[1] != impl.MountReadOnly {
		t.Fatalf("Mount(/data) = %+v/%v, want the second mount revision", stored, ok)
	}
	superblock := gate.SuperblockFlags("/data")
	if len(superblock) != 2 || superblock[1] != impl.MountReadOnly {
		t.Fatalf("SuperblockFlags(/data) = %+v, want the remounted flags", superblock)
	}
	second := checkMountOpen(t, gate, "/data/app")
	if second.Allowed || second.Reason != impl.OpenRestricted {
		t.Fatalf("CheckOpen after the remount = %+v, want the new restricted verdict", second)
	}
	stats := gate.Stats()
	if stats.Remounts != 1 || stats.Opens != 2 || stats.Denied != 2 {
		t.Fatalf("Stats() = %+v, want one remount and two denials", stats)
	}
}

func TestTwoPhaseRemountCommit(t *testing.T) {
	gate := newMountGate(t, testMountConfig())
	addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec})
	ticket := beginRemount(t, gate, "/data", []string{impl.MountNoSuid})
	if ticket.TicketID == "" || ticket.Path != "/data" || ticket.BaseGeneration != 1 || ticket.Serial != 1 {
		t.Fatalf("BeginRemount = %+v, want a ticket against mount revision 1", ticket)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() after BeginRemount = %d, want 2", got)
	}
	report := commitRemount(t, gate, ticket.TicketID)
	if len(report.PreviousFlags) != 1 || report.PreviousFlags[0] != impl.MountNoExec || len(report.CurrentFlags) != 1 || report.CurrentFlags[0] != impl.MountNoSuid || report.Generation != 3 {
		t.Fatalf("CommitRemount = %+v, want noexec replaced by nosuid at generation 3", report)
	}
	stored, ok := gate.Mount("/data")
	if !ok || stored.Generation != 2 || len(stored.Flags) != 1 || stored.Flags[0] != impl.MountNoSuid {
		t.Fatalf("Mount(/data) = %+v/%v, want the committed revision", stored, ok)
	}
	verdict := checkMountOpen(t, gate, "/data/app")
	if verdict.Allowed || len(verdict.Flags) != 1 || verdict.Flags[0] != impl.MountNoSuid {
		t.Fatalf("CheckOpen after the commit = %+v, want the nosuid denial", verdict)
	}
	second := beginRemount(t, gate, "/data", []string{impl.MountReadOnly})
	if second.BaseGeneration != 2 || second.Serial != 2 {
		t.Fatalf("second BeginRemount = %+v, want a ticket against mount revision 2", second)
	}
	if err := gate.AbortRemount(second.TicketID); err != nil {
		t.Fatalf("AbortRemount: %v", err)
	}
	after, ok := gate.Mount("/data")
	if !ok || len(after.Flags) != 1 || after.Flags[0] != impl.MountNoSuid {
		t.Fatalf("Mount(/data) after the abort = %+v/%v, want the committed flags", after, ok)
	}
	stats := gate.Stats()
	if stats.Remounts != 1 || stats.Opens != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one committed remount", stats)
	}
}

func TestForgetMountAndReclaimFlags(t *testing.T) {
	gate := newMountGate(t, testMountConfig())
	addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec})
	removed, err := gate.ForgetMount("/data")
	if err != nil || !removed {
		t.Fatalf("ForgetMount(/data) = %v/%v, want a removal", removed, err)
	}
	if got := gate.MountCount(); got != 0 {
		t.Fatalf("MountCount() after the removal = %d, want 0", got)
	}
	if got := gate.FlagSetCount(); got != 1 {
		t.Fatalf("FlagSetCount() after the removal = %d, want the unreferenced set retained", got)
	}
	report, err := gate.ReclaimFlags()
	if err != nil {
		t.Fatalf("ReclaimFlags: %v", err)
	}
	if report.Examined != 1 || report.Released != 1 || report.BudgetLeft != 0 || report.Generation != 4 {
		t.Fatalf("ReclaimFlags = %+v, want the unreferenced set released at generation 4", report)
	}
	if got := gate.FlagSetCount(); got != 0 {
		t.Fatalf("FlagSetCount() after the reclaim = %d, want 0", got)
	}
	addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec})
	stats := gate.Stats()
	if stats.Mounts != 1 || stats.FlagSets != 1 || stats.Reclaims != 1 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want one mount and one reclaim", stats)
	}
}

func TestAddMountRejectsInvalidInput(t *testing.T) {
	gate := newMountGate(t, testMountConfig())
	if _, err := gate.AddMount("", "/dev/sda1", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddMount with an empty path = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.AddMount("data", "/dev/sda1", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddMount with a relative path = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.AddMount("/data", "", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddMount with an empty source = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.AddMount("/data", "/dev/sda1", []string{"writeable"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddMount with an unknown flag = %v, want ErrInvalidArgument", err)
	}
	addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec})
	if _, err := gate.AddMount("/data", "/dev/sdb1", nil); !errors.Is(err, impl.ErrMountExists) {
		t.Fatalf("duplicate AddMount = %v, want ErrMountExists", err)
	}
	addMount(t, gate, "/srv", "/dev/sdb1", nil)
	if got := gate.MountCount(); got != 2 {
		t.Fatalf("MountCount() = %d, want 2", got)
	}
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two mounts", got)
	}
}

func TestRemountAndCheckRejectInvalidInput(t *testing.T) {
	gate := newMountGate(t, testMountConfig())
	addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec})
	addMount(t, gate, "/srv", "/dev/sdb1", nil)
	if _, err := gate.Remount("", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Remount with an empty path = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Remount("/nope", nil); !errors.Is(err, impl.ErrMountUnknown) {
		t.Fatalf("Remount for an unknown mount = %v, want ErrMountUnknown", err)
	}
	if _, err := gate.Remount("/data", []string{"writeable"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Remount with an unknown flag = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.CheckOpen(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CheckOpen with an empty path = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.CheckOpen("/nope/file"); !errors.Is(err, impl.ErrMountUnknown) {
		t.Fatalf("CheckOpen for an uncovered path = %v, want ErrMountUnknown", err)
	}
	if _, err := gate.BeginRemount("/nope", nil); !errors.Is(err, impl.ErrMountUnknown) {
		t.Fatalf("BeginRemount for an unknown mount = %v, want ErrMountUnknown", err)
	}
	if _, err := gate.BeginRemount("/data", []string{"writeable"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginRemount with an unknown flag = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.CommitRemount(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CommitRemount with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.CommitRemount("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitRemount for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	if err := gate.AbortRemount("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortRemount for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	ticket := beginRemount(t, gate, "/data", []string{impl.MountNoSuid})
	if err := gate.AbortRemount(ticket.TicketID); err != nil {
		t.Fatalf("AbortRemount: %v", err)
	}
	stored, ok := gate.Mount("/data")
	if !ok || len(stored.Flags) != 1 || stored.Flags[0] != impl.MountNoExec {
		t.Fatalf("Mount(/data) after the abort = %+v/%v, want the original flags", stored, ok)
	}
	stats := gate.Stats()
	if stats.Remounts != 0 || stats.Mounts != 2 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want no accepted remount", stats)
	}
}

func TestForgetMountRejectsUnknown(t *testing.T) {
	gate := newMountGate(t, testMountConfig())
	addMount(t, gate, "/data", "/dev/sda1", nil)
	if _, err := gate.ForgetMount("/nope"); !errors.Is(err, impl.ErrMountUnknown) {
		t.Fatalf("ForgetMount for an unknown mount = %v, want ErrMountUnknown", err)
	}
	removed, err := gate.ForgetMount("/data")
	if err != nil || !removed {
		t.Fatalf("ForgetMount(/data) = %v/%v, want a removal", removed, err)
	}
	if _, err := gate.ForgetMount("/data"); !errors.Is(err, impl.ErrMountUnknown) {
		t.Fatalf("repeated ForgetMount = %v, want ErrMountUnknown", err)
	}
	if got := gate.MountCount(); got != 0 {
		t.Fatalf("MountCount() = %d, want 0", got)
	}
	stats := gate.Stats()
	if stats.Mounts != 0 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want the mount removed at generation 3", stats)
	}
}

func TestMountCapacityRejectsExtraMount(t *testing.T) {
	cfg := testMountConfig()
	cfg.MaxMounts = 2
	gate := impl.NewMountGate(cfg)
	addMount(t, gate, "/one", "/dev/one", nil)
	addMount(t, gate, "/two", "/dev/two", nil)
	if _, err := gate.AddMount("/three", "/dev/three", nil); !errors.Is(err, impl.ErrMountLimit) {
		t.Fatalf("AddMount beyond the mount capacity = %v, want ErrMountLimit", err)
	}
	if got := gate.MountCount(); got != 2 {
		t.Fatalf("MountCount() after the rejected mount = %d, want 2", got)
	}
	allowed := checkMountOpen(t, gate, "/one/app")
	if !allowed.Allowed || allowed.Reason != impl.OpenAllowed {
		t.Fatalf("CheckOpen after the rejected mount = %+v, want an allowed access", allowed)
	}
	stats := gate.Stats()
	if stats.Mounts != 2 || stats.Opens != 1 || stats.Allowed != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want the two accepted mounts", stats)
	}
}

func TestFlagSetCapacityAndReclaimBudget(t *testing.T) {
	cfg := impl.MountConfig{MaxMounts: 4, FlagSets: 2, SweepBudget: 1}
	gate := impl.NewMountGate(cfg)
	addMount(t, gate, "/one", "/dev/one", []string{impl.MountNoExec})
	if _, err := gate.ForgetMount("/one"); err != nil {
		t.Fatalf("ForgetMount: %v", err)
	}
	addMount(t, gate, "/two", "/dev/two", []string{impl.MountNoSuid})
	if _, err := gate.AddMount("/three", "/dev/three", []string{impl.MountReadOnly}); !errors.Is(err, impl.ErrFlagSetLimit) {
		t.Fatalf("AddMount beyond the flag set capacity = %v, want ErrFlagSetLimit", err)
	}
	reclaim, err := gate.ReclaimFlags()
	if err != nil {
		t.Fatalf("ReclaimFlags: %v", err)
	}
	if reclaim.Examined != 1 || reclaim.Released != 1 || reclaim.BudgetLeft != 0 || reclaim.Generation != 5 {
		t.Fatalf("ReclaimFlags = %+v, want the unreferenced set released at generation 5", reclaim)
	}
	addMount(t, gate, "/three", "/dev/three", []string{impl.MountReadOnly})
	if got := gate.Generation(); got != 6 {
		t.Fatalf("Generation() after the new mount = %d, want 6", got)
	}
	empty, err := gate.ReclaimFlags()
	if err != nil {
		t.Fatalf("empty ReclaimFlags: %v", err)
	}
	if empty.Examined != 0 || empty.Released != 0 || empty.BudgetLeft != 1 || empty.Generation != 6 {
		t.Fatalf("empty ReclaimFlags = %+v, want no change at generation 6", empty)
	}
	stats := gate.Stats()
	if stats.Mounts != 2 || stats.FlagSets != 2 || stats.Reclaims != 1 {
		t.Fatalf("Stats() = %+v, want two mounts and one reclaim", stats)
	}
}

func TestSnapshotRoundTripKeepsMountFlags(t *testing.T) {
	cfg := testMountConfig()
	gate := impl.NewMountGate(cfg)
	addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec, impl.MountNoSuid})
	addMount(t, gate, "/srv", "/dev/sdb1", nil)
	checkMountOpen(t, gate, "/data/app")
	remount(t, gate, "/data", []string{impl.MountNoSuid})
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMountGate(impl.MountConfig{MaxMounts: 1, FlagSets: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.MountCount(); got != 2 {
		t.Fatalf("MountCount() after restore = %d, want 2", got)
	}
	stored, ok := fresh.Mount("/data")
	if !ok || stored.Source != "/dev/sda1" || stored.Generation != 2 || len(stored.Flags) != 1 || stored.Flags[0] != impl.MountNoSuid {
		t.Fatalf("Mount(/data) after restore = %+v/%v, want the remounted revision", stored, ok)
	}
	superblock := fresh.SuperblockFlags("/data")
	if len(superblock) != 1 || superblock[0] != impl.MountNoSuid {
		t.Fatalf("SuperblockFlags(/data) after restore = %+v, want the remounted flags", superblock)
	}
	denied := checkMountOpen(t, fresh, "/data/app")
	if denied.Allowed || denied.Reason != impl.OpenRestricted {
		t.Fatalf("CheckOpen(/data/app) after restore = %+v, want a denial from the restored flags", denied)
	}
	allowed := checkMountOpen(t, fresh, "/srv/file")
	if !allowed.Allowed || allowed.Reason != impl.OpenAllowed || allowed.Path != "/srv" {
		t.Fatalf("CheckOpen(/srv/file) after restore = %+v, want an allowed access", allowed)
	}
	addMount(t, fresh, "/var", "/dev/sdc1", []string{impl.MountReadOnly})
	stats := fresh.Stats()
	if stats.Mounts != 3 || stats.FlagSets != 4 || stats.Opens != 2 || stats.Allowed != 1 || stats.Denied != 1 || stats.Generation != 5 {
		t.Fatalf("Stats() after restore = %+v, want three mounts and two checks", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newMountGate(t, testMountConfig())
	addMount(t, gate, "/data", "/dev/sda1", []string{impl.MountNoExec})
	checkMountOpen(t, gate, "/data/app")
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-mount-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		stored, ok := gate.Mount("/data")
		if !ok || len(stored.Flags) != 1 || stored.Flags[0] != impl.MountNoExec || stored.Generation != 1 {
			t.Fatalf("Mount(/data) after rejected payload %d = %+v/%v, want the live mount", index, stored, ok)
		}
		if got := gate.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", index, got)
		}
	}
	verdict := checkMountOpen(t, gate, "/data/app")
	if verdict.Allowed {
		t.Fatalf("CheckOpen after the rejected payloads = %+v, want the live denial", verdict)
	}
	removed, err := gate.ForgetMount("/data")
	if err != nil || !removed {
		t.Fatalf("ForgetMount after the rejected payloads = %v/%v, want a removal", removed, err)
	}
}

func TestParallelMountsAddAndCheck(t *testing.T) {
	cfg := testMountConfig()
	cfg.MaxMounts = 16
	gate := impl.NewMountGate(cfg)
	flagSets := [][]string{
		{impl.MountNoExec},
		{impl.MountNoSuid},
		{impl.MountReadOnly},
		{impl.MountNoExec, impl.MountNoSuid},
		{impl.MountNoExec, impl.MountReadOnly},
		{impl.MountNoSuid, impl.MountReadOnly},
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			path := fmt.Sprintf("/vol-%d", position)
			if _, err := gate.AddMount(path, fmt.Sprintf("/dev/vol-%d", position), flagSets[position]); err != nil {
				failures <- fmt.Errorf("AddMount(%s): %w", path, err)
				return
			}
			verdict, err := gate.CheckOpen(path + "/file")
			if err != nil {
				failures <- fmt.Errorf("CheckOpen(%s): %w", path, err)
				return
			}
			if verdict.Allowed {
				failures <- fmt.Errorf("CheckOpen(%s) = %+v, want a denial", path, verdict)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel mount: %v", err)
	}
	if got := gate.MountCount(); got != 6 {
		t.Fatalf("MountCount() = %d, want six independent mounts", got)
	}
	if got := gate.FlagSetCount(); got != 6 {
		t.Fatalf("FlagSetCount() = %d, want six distinct flag sets", got)
	}
	stats := gate.Stats()
	if stats.Mounts != 6 || stats.Opens != 6 || stats.Denied != 6 || stats.Allowed != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent mounts and denials", stats)
	}
}
