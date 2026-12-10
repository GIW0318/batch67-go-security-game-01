package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-file-lease-break"
)

func testLeaseConfig() impl.FileLeaseConfig {
	return impl.FileLeaseConfig{
		MaxLeases:   8,
		BreakRounds: 4,
		PerInodeCap: 2,
		EvictBudget: 4,
	}
}

func newLeaseTable(t *testing.T, cfg impl.FileLeaseConfig) *impl.FileLeaseTable {
	t.Helper()
	return impl.NewLeaseTable(cfg)
}

func registerInode(t *testing.T, table *impl.FileLeaseTable, inodeID string) impl.Inode {
	t.Helper()
	inode, err := table.RegisterInode(inodeID)
	if err != nil {
		t.Fatalf("RegisterInode(%s): %v", inodeID, err)
	}
	return inode
}

func registerProcess(t *testing.T, table *impl.FileLeaseTable, pid string) impl.Process {
	t.Helper()
	process, err := table.RegisterProcess(pid)
	if err != nil {
		t.Fatalf("RegisterProcess(%s): %v", pid, err)
	}
	return process
}

func openFile(t *testing.T, table *impl.FileLeaseTable, fdID, inodeID string) impl.Descriptor {
	t.Helper()
	descriptor, err := table.OpenFile(fdID, inodeID)
	if err != nil {
		t.Fatalf("OpenFile(%s, %s): %v", fdID, inodeID, err)
	}
	return descriptor
}

func grantLease(t *testing.T, table *impl.FileLeaseTable, pid, inodeID string) impl.FileLease {
	t.Helper()
	lease, err := table.GrantLease(pid, inodeID)
	if err != nil {
		t.Fatalf("GrantLease(%s, %s): %v", pid, inodeID, err)
	}
	return lease
}

func requestWrite(t *testing.T, table *impl.FileLeaseTable, fdID, inodeID string) impl.Descriptor {
	t.Helper()
	descriptor, err := table.RequestWrite(fdID, inodeID)
	if err != nil {
		t.Fatalf("RequestWrite(%s, %s): %v", fdID, inodeID, err)
	}
	return descriptor
}

func commitWrite(t *testing.T, table *impl.FileLeaseTable, fdID, inodeID string) impl.Descriptor {
	t.Helper()
	descriptor, err := table.CommitWrite(fdID, inodeID)
	if err != nil {
		t.Fatalf("CommitWrite(%s, %s): %v", fdID, inodeID, err)
	}
	return descriptor
}

func TestNewLeaseTableStartsEmpty(t *testing.T) {
	cfg := testLeaseConfig()
	table := impl.NewLeaseTable(cfg)
	if got := table.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := table.Round(); got != 0 {
		t.Fatalf("Round() = %d, want a fresh table at round 0", got)
	}
	if got := table.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh table", got)
	}
	if got := table.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh table", got)
	}
	if got := table.InodeCount(); got != 0 {
		t.Fatalf("InodeCount() = %d, want no inodes", got)
	}
	if got := table.ProcessCount(); got != 0 {
		t.Fatalf("ProcessCount() = %d, want no processes", got)
	}
	if got := table.LeaseCount(); got != 0 {
		t.Fatalf("LeaseCount() = %d, want no leases", got)
	}
	if got := table.OpenFDCount(); got != 0 {
		t.Fatalf("OpenFDCount() = %d, want no descriptors", got)
	}
	if got := table.WritableCount(); got != 0 {
		t.Fatalf("WritableCount() = %d, want no writable descriptors", got)
	}
	if _, ok := table.Inode("inode-9"); ok {
		t.Fatal("Inode reported an inode that was never registered")
	}
	if _, ok := table.Process("pid-8"); ok {
		t.Fatal("Process reported a process that was never registered")
	}
	if _, ok := table.Descriptor("fd-3"); ok {
		t.Fatal("Descriptor reported a descriptor that was never opened")
	}
	if _, ok := table.Lease("pid-8", "inode-9"); ok {
		t.Fatal("Lease reported a lease that was never granted")
	}
	if got := table.Inodes(); len(got) != 0 {
		t.Fatalf("Inodes() = %+v, want none", got)
	}
	if got := table.Processes(); len(got) != 0 {
		t.Fatalf("Processes() = %+v, want none", got)
	}
	if got := table.Descriptors(); len(got) != 0 {
		t.Fatalf("Descriptors() = %+v, want none", got)
	}
	if got := table.Leases(); len(got) != 0 {
		t.Fatalf("Leases() = %+v, want none", got)
	}
	if got := table.LeasesOnInode("inode-9"); len(got) != 0 {
		t.Fatalf("LeasesOnInode(inode-9) = %+v, want none", got)
	}
	stats := table.Stats()
	if stats.Inodes != 0 || stats.Leases != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty table at generation 1", stats)
	}
	inode := registerInode(t, table, "inode-9")
	if inode.InodeID != "inode-9" || inode.Leases != 0 || inode.OpenWrites != 0 || inode.Revision != 1 {
		t.Fatalf("RegisterInode = %+v, want an unused inode at revision 1", inode)
	}
	if got := table.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted registration", got)
	}
	if got := table.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted registration", got)
	}
	stats = table.Stats()
	if stats.Inodes != 1 || stats.Revision != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one inode", stats)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	cfg := testLeaseConfig()
	table := newLeaseTable(t, cfg)
	wider := impl.FileLeaseConfig{MaxLeases: 16, BreakRounds: 8, PerInodeCap: 4, EvictBudget: 8}
	if err := table.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := table.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := table.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := table.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 because configuration is not a table revision", got)
	}
	registerProcess(t, table, "pid-8")
	if got := table.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after one registration", got)
	}
	if got := table.ProcessCount(); got != 1 {
		t.Fatalf("ProcessCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testLeaseConfig()
	table := newLeaseTable(t, cfg)
	cases := []struct {
		name string
		cfg  impl.FileLeaseConfig
	}{
		{"zero leases", impl.FileLeaseConfig{MaxLeases: 0, BreakRounds: 2, PerInodeCap: 2, EvictBudget: 2}},
		{"negative leases", impl.FileLeaseConfig{MaxLeases: -2, BreakRounds: 2, PerInodeCap: 2, EvictBudget: 2}},
		{"zero rounds", impl.FileLeaseConfig{MaxLeases: 4, BreakRounds: 0, PerInodeCap: 2, EvictBudget: 2}},
		{"negative per inode", impl.FileLeaseConfig{MaxLeases: 4, BreakRounds: 2, PerInodeCap: -1, EvictBudget: 2}},
		{"zero evict budget", impl.FileLeaseConfig{MaxLeases: 4, BreakRounds: 2, PerInodeCap: 2, EvictBudget: 0}},
	}
	for _, testCase := range cases {
		if err := table.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := table.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := table.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := table.Configure(cfg); err != nil {
		t.Fatalf("Configure(original bounds): %v", err)
	}
	if got := table.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestRegisterAndOpenFile(t *testing.T) {
	table := newLeaseTable(t, testLeaseConfig())
	registerInode(t, table, "inode-9")
	registerProcess(t, table, "pid-8")
	descriptor := openFile(t, table, "fd-3", "inode-9")
	if descriptor.FDID != "fd-3" || descriptor.InodeID != "inode-9" {
		t.Fatalf("OpenFile = %+v, want fd-3 on inode-9", descriptor)
	}
	if descriptor.Mode != impl.ModeRead || descriptor.Pending || !descriptor.Open || descriptor.Revision != 3 {
		t.Fatalf("OpenFile = %+v, want an open read-only descriptor at revision 3", descriptor)
	}
	inode, ok := table.Inode("inode-9")
	if !ok || inode.Leases != 0 || inode.OpenWrites != 0 || inode.Revision != 1 {
		t.Fatalf("Inode(inode-9) = %+v/%v, want an unused inode", inode, ok)
	}
	process, ok := table.Process("pid-8")
	if !ok || process.Leases != 0 || process.Revision != 2 {
		t.Fatalf("Process(pid-8) = %+v/%v, want an idle process", process, ok)
	}
	if got := table.OpenFDCount(); got != 1 {
		t.Fatalf("OpenFDCount() = %d, want 1", got)
	}
	if got := table.WritableCount(); got != 0 {
		t.Fatalf("WritableCount() = %d, want 0", got)
	}
	stats := table.Stats()
	if stats.Inodes != 1 || stats.Processes != 1 || stats.FDs != 1 || stats.Opens != 1 || stats.Writable != 0 {
		t.Fatalf("Stats() = %+v, want one open read-only descriptor", stats)
	}
	if got := table.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	if got := table.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
}

func TestCommitWriteOnFreeInode(t *testing.T) {
	table := newLeaseTable(t, testLeaseConfig())
	registerInode(t, table, "inode-9")
	registerProcess(t, table, "pid-8")
	openFile(t, table, "fd-3", "inode-9")
	pending := requestWrite(t, table, "fd-3", "inode-9")
	if !pending.Pending || pending.Mode != impl.ModeRead || pending.Revision != 4 {
		t.Fatalf("RequestWrite = %+v, want a pending intent on a read-only descriptor", pending)
	}
	if got := table.Stats().Intents; got != 1 {
		t.Fatalf("Stats().Intents = %d, want 1", got)
	}
	writable := commitWrite(t, table, "fd-3", "inode-9")
	if writable.Mode != impl.ModeWrite || writable.Pending || writable.Revision != 5 {
		t.Fatalf("CommitWrite = %+v, want a writable descriptor at revision 5", writable)
	}
	inode, ok := table.Inode("inode-9")
	if !ok || inode.OpenWrites != 1 {
		t.Fatalf("Inode(inode-9) = %+v/%v, want one write open", inode, ok)
	}
	if got := table.WritableCount(); got != 1 {
		t.Fatalf("WritableCount() = %d, want 1", got)
	}
	stats := table.Stats()
	if stats.Commits != 1 || stats.Writable != 1 || stats.Intents != 0 {
		t.Fatalf("Stats() = %+v, want one committed write and no pending intent", stats)
	}
	if err := table.CloseFile("fd-3"); err != nil {
		t.Fatalf("CloseFile: %v", err)
	}
	if _, ok := table.Descriptor("fd-3"); ok {
		t.Fatal("Descriptor(fd-3) still reported a closed descriptor")
	}
	inode, ok = table.Inode("inode-9")
	if !ok || inode.OpenWrites != 0 {
		t.Fatalf("Inode(inode-9) after close = %+v/%v, want no write open", inode, ok)
	}
	if got := table.WritableCount(); got != 0 {
		t.Fatalf("WritableCount() after close = %d, want 0", got)
	}
	if got := table.Stats().Closes; got != 1 {
		t.Fatalf("Stats().Closes = %d, want 1", got)
	}
}

func TestGrantAndBreakLease(t *testing.T) {
	table := newLeaseTable(t, testLeaseConfig())
	registerInode(t, table, "inode-9")
	registerProcess(t, table, "pid-8")
	lease := grantLease(t, table, "pid-8", "inode-9")
	if lease.State != impl.LeaseStateActive || lease.Round != 0 || lease.ExpiresAt != 4 {
		t.Fatalf("GrantLease = %+v, want an active lease expiring at round 4", lease)
	}
	if lease.Generation != table.Generation() || lease.Revision != 3 {
		t.Fatalf("GrantLease = %+v, want the live generation at revision 3", lease)
	}
	inode, ok := table.Inode("inode-9")
	if !ok || inode.Leases != 1 {
		t.Fatalf("Inode(inode-9) = %+v/%v, want one lease", inode, ok)
	}
	process, ok := table.Process("pid-8")
	if !ok || process.Leases != 1 {
		t.Fatalf("Process(pid-8) = %+v/%v, want one lease", process, ok)
	}
	stats := table.Stats()
	if stats.Leases != 1 || stats.Active != 1 || stats.Grants != 1 {
		t.Fatalf("Stats() = %+v, want one active lease", stats)
	}
	if err := table.BreakLease("pid-8", "inode-9"); err != nil {
		t.Fatalf("BreakLease: %v", err)
	}
	if _, ok := table.Lease("pid-8", "inode-9"); ok {
		t.Fatal("Lease(pid-8, inode-9) still reported a broken lease")
	}
	inode, ok = table.Inode("inode-9")
	if !ok || inode.Leases != 0 {
		t.Fatalf("Inode(inode-9) after break = %+v/%v, want no lease", inode, ok)
	}
	if got := table.Stats().Breaks; got != 1 {
		t.Fatalf("Stats().Breaks = %d, want 1", got)
	}
}

func TestRequestWriteBreaksLeaseBeforeCommit(t *testing.T) {
	table := newLeaseTable(t, testLeaseConfig())
	registerInode(t, table, "inode-9")
	registerProcess(t, table, "pid-8")
	openFile(t, table, "fd-3", "inode-9")
	grantLease(t, table, "pid-8", "inode-9")
	pending := requestWrite(t, table, "fd-3", "inode-9")
	if !pending.Pending || pending.Mode != impl.ModeRead {
		t.Fatalf("RequestWrite = %+v, want a pending read-only descriptor", pending)
	}
	lease, ok := table.Lease("pid-8", "inode-9")
	if !ok || lease.State != impl.LeaseStateBreaking || lease.BreakAt != 0 {
		t.Fatalf("Lease(pid-8, inode-9) = %+v/%v, want a lease breaking at round 0", lease, ok)
	}
	if err := table.BreakLease("pid-8", "inode-9"); err != nil {
		t.Fatalf("BreakLease: %v", err)
	}
	writable := commitWrite(t, table, "fd-3", "inode-9")
	if writable.Mode != impl.ModeWrite {
		t.Fatalf("CommitWrite after the break = %+v, want a writable descriptor", writable)
	}
	stats := table.Stats()
	if stats.Commits != 1 || stats.Breaks != 1 || stats.Writable != 1 {
		t.Fatalf("Stats() = %+v, want one commit and one break", stats)
	}
}

func TestRegisterAndOpenRejectInvalid(t *testing.T) {
	table := newLeaseTable(t, testLeaseConfig())
	if _, err := table.RegisterInode(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterInode with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := table.RegisterProcess(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterProcess with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	registerInode(t, table, "inode-9")
	registerProcess(t, table, "pid-8")
	if _, err := table.RegisterInode("inode-9"); !errors.Is(err, impl.ErrInodeExists) {
		t.Fatalf("duplicate RegisterInode = %v, want ErrInodeExists", err)
	}
	if _, err := table.RegisterProcess("pid-8"); !errors.Is(err, impl.ErrProcessExists) {
		t.Fatalf("duplicate RegisterProcess = %v, want ErrProcessExists", err)
	}
	if _, err := table.OpenFile("", "inode-9"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenFile with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := table.OpenFile("fd-3", "inode-x"); !errors.Is(err, impl.ErrInodeUnknown) {
		t.Fatalf("OpenFile on an unknown inode = %v, want ErrInodeUnknown", err)
	}
	openFile(t, table, "fd-3", "inode-9")
	if _, err := table.OpenFile("fd-3", "inode-9"); !errors.Is(err, impl.ErrFDExists) {
		t.Fatalf("duplicate OpenFile = %v, want ErrFDExists", err)
	}
	if got := table.Stats().Rejected; got != 7 {
		t.Fatalf("Stats().Rejected = %d, want 7", got)
	}
	if got := table.OpenFDCount(); got != 1 {
		t.Fatalf("OpenFDCount() = %d, want 1", got)
	}
}

func TestWriteRequestRejectsInvalidInput(t *testing.T) {
	table := newLeaseTable(t, testLeaseConfig())
	registerInode(t, table, "inode-9")
	registerInode(t, table, "inode-8")
	registerProcess(t, table, "pid-8")
	openFile(t, table, "fd-3", "inode-9")
	if _, err := table.RequestWrite("fd-3", "inode-8"); !errors.Is(err, impl.ErrFDState) {
		t.Fatalf("RequestWrite on a mismatched inode = %v, want ErrFDState", err)
	}
	requestWrite(t, table, "fd-3", "inode-9")
	if _, err := table.RequestWrite("fd-3", "inode-9"); !errors.Is(err, impl.ErrIntentExists) {
		t.Fatalf("duplicate RequestWrite = %v, want ErrIntentExists", err)
	}
	if _, err := table.CommitWrite("fd-3", "inode-8"); !errors.Is(err, impl.ErrFDState) {
		t.Fatalf("CommitWrite on a mismatched inode = %v, want ErrFDState", err)
	}
	registerInode(t, table, "inode-7")
	openFile(t, table, "fd-4", "inode-7")
	if _, err := table.CommitWrite("fd-4", "inode-7"); !errors.Is(err, impl.ErrIntentMissing) {
		t.Fatalf("CommitWrite without a request = %v, want ErrIntentMissing", err)
	}
	if _, err := table.RequestWrite("fd-9", "inode-9"); !errors.Is(err, impl.ErrFDUnknown) {
		t.Fatalf("RequestWrite for an unknown descriptor = %v, want ErrFDUnknown", err)
	}
	if got := table.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
	if got := table.WritableCount(); got != 0 {
		t.Fatalf("WritableCount() = %d, want 0", got)
	}
}

func TestGrantRejectsDuplicateAndUnknown(t *testing.T) {
	table := newLeaseTable(t, testLeaseConfig())
	registerInode(t, table, "inode-9")
	registerInode(t, table, "inode-8")
	registerProcess(t, table, "pid-1")
	registerProcess(t, table, "pid-2")
	registerProcess(t, table, "pid-3")
	grantLease(t, table, "pid-1", "inode-9")
	if _, err := table.GrantLease("pid-1", "inode-9"); !errors.Is(err, impl.ErrLeaseExists) {
		t.Fatalf("duplicate GrantLease = %v, want ErrLeaseExists", err)
	}
	grantLease(t, table, "pid-2", "inode-9")
	if _, err := table.GrantLease("pid-3", "inode-9"); !errors.Is(err, impl.ErrInodeCap) {
		t.Fatalf("GrantLease beyond the inode ceiling = %v, want ErrInodeCap", err)
	}
	if _, err := table.GrantLease("pid-9", "inode-9"); !errors.Is(err, impl.ErrProcessUnknown) {
		t.Fatalf("GrantLease for an unknown process = %v, want ErrProcessUnknown", err)
	}
	grantLease(t, table, "pid-1", "inode-8")
	if _, err := table.GrantLease("pid-1", "inode-7"); !errors.Is(err, impl.ErrInodeUnknown) {
		t.Fatalf("GrantLease on an unknown inode = %v, want ErrInodeUnknown", err)
	}
	if got := table.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
	if err := table.BreakLease("pid-1", "inode-9"); err != nil {
		t.Fatalf("BreakLease: %v", err)
	}
	grantLease(t, table, "pid-3", "inode-9")
	if got := table.LeaseCount(); got != 3 {
		t.Fatalf("LeaseCount() = %d, want three live leases", got)
	}
}

func TestLeaseCapacityLimits(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.MaxLeases = 2
	cfg.PerInodeCap = 4
	table := newLeaseTable(t, cfg)
	registerInode(t, table, "inode-9")
	registerInode(t, table, "inode-8")
	registerProcess(t, table, "pid-1")
	registerProcess(t, table, "pid-2")
	registerProcess(t, table, "pid-3")
	grantLease(t, table, "pid-1", "inode-9")
	grantLease(t, table, "pid-2", "inode-8")
	if _, err := table.GrantLease("pid-3", "inode-9"); !errors.Is(err, impl.ErrLeaseLimit) {
		t.Fatalf("GrantLease beyond capacity = %v, want ErrLeaseLimit", err)
	}
	if got := table.LeaseCount(); got != 2 {
		t.Fatalf("LeaseCount() = %d, want 2", got)
	}
	if got := table.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
	if err := table.BreakLease("pid-1", "inode-9"); err != nil {
		t.Fatalf("BreakLease: %v", err)
	}
	grantLease(t, table, "pid-3", "inode-9")
	if got := table.LeaseCount(); got != 2 {
		t.Fatalf("LeaseCount() after the replacement grant = %d, want 2", got)
	}
}

func TestEvictStaysWithinBudget(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.MaxLeases = 8
	cfg.BreakRounds = 2
	cfg.PerInodeCap = 2
	cfg.EvictBudget = 2
	table := newLeaseTable(t, cfg)
	for i := 1; i <= 5; i++ {
		registerInode(t, table, fmt.Sprintf("inode-%d", i))
	}
	for i := 1; i <= 4; i++ {
		registerProcess(t, table, fmt.Sprintf("pid-%d", i))
		grantLease(t, table, fmt.Sprintf("pid-%d", i), fmt.Sprintf("inode-%d", i))
	}
	if err := table.AdvanceRound(2); err != nil {
		t.Fatalf("AdvanceRound(2): %v", err)
	}
	genBefore := table.Generation()
	revBefore := table.Revision()
	first, err := table.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if first.Examined != 2 || first.Evicted != 2 || first.Inodes != 2 || first.BudgetLeft != 0 {
		t.Fatalf("Evict = %+v, want two evicted leases on two inodes", first)
	}
	if first.Round != 2 || first.Generation != genBefore+1 || first.Revision != revBefore+1 {
		t.Fatalf("Evict = %+v, want one generation and revision step from %d/%d", first, genBefore, revBefore)
	}
	if got := table.LeaseCount(); got != 2 {
		t.Fatalf("LeaseCount() = %d, want 2 after the first pass", got)
	}
	second, err := table.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if second.Examined != 2 || second.Evicted != 2 || second.BudgetLeft != 0 {
		t.Fatalf("second Evict = %+v, want the remaining two leases", second)
	}
	if got := table.LeaseCount(); got != 0 {
		t.Fatalf("LeaseCount() = %d, want 0", got)
	}
	empty, err := table.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.BudgetLeft != cfg.EvictBudget {
		t.Fatalf("empty Evict = %+v, want no work and the full budget", empty)
	}
	if empty.Generation != genBefore+2 || empty.Revision != revBefore+2 {
		t.Fatalf("empty Evict = %+v, want no generation or revision change", empty)
	}
	registerProcess(t, table, "pid-5")
	grantLease(t, table, "pid-5", "inode-5")
	if got := table.LeaseCount(); got != 1 {
		t.Fatalf("LeaseCount() after the replacement grant = %d, want 1", got)
	}
}

func TestSnapshotRoundTripKeepsDescriptors(t *testing.T) {
	cfg := testLeaseConfig()
	table := newLeaseTable(t, cfg)
	registerInode(t, table, "inode-9")
	registerInode(t, table, "inode-8")
	registerProcess(t, table, "pid-1")
	registerProcess(t, table, "pid-2")
	openFile(t, table, "fd-3", "inode-9")
	requestWrite(t, table, "fd-3", "inode-9")
	commitWrite(t, table, "fd-3", "inode-9")
	if err := table.AdvanceRound(1); err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	grantLease(t, table, "pid-1", "inode-8")
	gen := table.Generation()
	rev := table.Revision()
	data, err := table.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewLeaseTable(impl.FileLeaseConfig{MaxLeases: 1, BreakRounds: 1, PerInodeCap: 1, EvictBudget: 1})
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
	if got := fresh.InodeCount(); got != 2 {
		t.Fatalf("InodeCount() after restore = %d, want 2", got)
	}
	if got := fresh.ProcessCount(); got != 2 {
		t.Fatalf("ProcessCount() after restore = %d, want 2", got)
	}
	if got := fresh.OpenFDCount(); got != 1 {
		t.Fatalf("OpenFDCount() after restore = %d, want 1", got)
	}
	descriptor, ok := fresh.Descriptor("fd-3")
	if !ok || descriptor.Mode != impl.ModeWrite || descriptor.Pending {
		t.Fatalf("Descriptor(fd-3) after restore = %+v/%v, want a writable descriptor", descriptor, ok)
	}
	inode, ok := fresh.Inode("inode-9")
	if !ok || inode.OpenWrites != 1 {
		t.Fatalf("Inode(inode-9) after restore = %+v/%v, want one write open", inode, ok)
	}
	lease, ok := fresh.Lease("pid-1", "inode-8")
	if !ok || lease.State != impl.LeaseStateActive || lease.ExpiresAt != 5 {
		t.Fatalf("Lease(pid-1, inode-8) after restore = %+v/%v, want the active lease", lease, ok)
	}
	descriptors := fresh.Descriptors()
	if len(descriptors) != 1 || descriptors[0].FDID != "fd-3" {
		t.Fatalf("Descriptors() after restore = %+v, want fd-3", descriptors)
	}
	if err := fresh.CloseFile("fd-3"); err != nil {
		t.Fatalf("CloseFile after restore: %v", err)
	}
	grantLease(t, fresh, "pid-2", "inode-9")
	stats := fresh.Stats()
	if stats.Commits != 1 || stats.Grants != 2 || stats.Closes != 1 || stats.Inodes != 2 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters plus the new grant", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	table := newLeaseTable(t, testLeaseConfig())
	registerInode(t, table, "inode-9")
	registerProcess(t, table, "pid-8")
	grantLease(t, table, "pid-8", "inode-9")
	gen := table.Generation()
	rev := table.Revision()
	good, err := table.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-lease-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := table.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := table.Generation(); got != gen {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, gen)
		}
		if got := table.Revision(); got != rev {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, rev)
		}
		lease, ok := table.Lease("pid-8", "inode-9")
		if !ok || lease.State != impl.LeaseStateActive {
			t.Fatalf("Lease(pid-8, inode-9) after rejected payload %d = %+v/%v, want the live lease", i, lease, ok)
		}
	}
	if err := table.BreakLease("pid-8", "inode-9"); err != nil {
		t.Fatalf("BreakLease after rejected payloads: %v", err)
	}
}

func TestParallelWritesOnDistinctInodes(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.MaxLeases = 8
	cfg.PerInodeCap = 2
	table := newLeaseTable(t, cfg)
	for i := 0; i < 6; i++ {
		registerInode(t, table, fmt.Sprintf("inode-%d", i))
		registerProcess(t, table, fmt.Sprintf("pid-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			fdID := fmt.Sprintf("fd-%d", index)
			inodeID := fmt.Sprintf("inode-%d", index)
			if _, err := table.OpenFile(fdID, inodeID); err != nil {
				failures <- fmt.Errorf("OpenFile(%s): %w", fdID, err)
				return
			}
			if _, err := table.RequestWrite(fdID, inodeID); err != nil {
				failures <- fmt.Errorf("RequestWrite(%s): %w", fdID, err)
				return
			}
			if _, err := table.CommitWrite(fdID, inodeID); err != nil {
				failures <- fmt.Errorf("CommitWrite(%s): %w", fdID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel write: %v", err)
	}
	if got := table.OpenFDCount(); got != 6 {
		t.Fatalf("OpenFDCount() = %d, want 6", got)
	}
	if got := table.WritableCount(); got != 6 {
		t.Fatalf("WritableCount() = %d, want 6", got)
	}
	for i := 0; i < 6; i++ {
		inode, ok := table.Inode(fmt.Sprintf("inode-%d", i))
		if !ok || inode.OpenWrites != 1 {
			t.Fatalf("Inode(inode-%d) = %+v/%v, want one write open", i, inode, ok)
		}
	}
	stats := table.Stats()
	if stats.Commits != 6 || stats.Rejected != 0 || stats.Leases != 0 {
		t.Fatalf("Stats() = %+v, want six committed writes and no leases", stats)
	}
}
