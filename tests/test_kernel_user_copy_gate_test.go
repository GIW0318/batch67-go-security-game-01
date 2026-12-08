package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-sys-10"
)

func baseCopyPolicy() impl.CopyPolicy {
	return impl.CopyPolicy{
		MaxCopyLength:  4096,
		MaxOutstanding: 4,
		MaxAttempts:    3,
		MaxSpaces:      4,
		PageSize:       16,
	}
}

func newCopyGate() *impl.KernelUserCopyGate {
	return impl.NewKernelUserCopyGate(baseCopyPolicy())
}

func spaceBytes(size int) []byte {
	out := make([]byte, size)
	for i := range out {
		out[i] = byte(i)
	}
	return out
}

func fillBytes(size int, value byte) []byte {
	out := make([]byte, size)
	for i := range out {
		out[i] = value
	}
	return out
}

func allZero(data []byte) bool {
	for _, value := range data {
		if value != 0 {
			return false
		}
	}
	return true
}

func mustCreateSpace(t *testing.T, g *impl.KernelUserCopyGate, id string, base, size uint64, data []byte) {
	t.Helper()
	if err := g.CreateSpace(id, base, size, data); err != nil {
		t.Fatalf("CreateSpace(%q) failed: %v", id, err)
	}
}

func mustReserve(t *testing.T, g *impl.KernelUserCopyGate, id string, addr, length uint64) impl.CopyTicket {
	t.Helper()
	ticket, err := g.Reserve(id, addr, length)
	if err != nil {
		t.Fatalf("Reserve(%q, %d, %d) failed: %v", id, addr, length, err)
	}
	return ticket
}

func mustSpace(t *testing.T, g *impl.KernelUserCopyGate, id string) impl.SpaceInfo {
	t.Helper()
	info, ok := g.Space(id)
	if !ok {
		t.Fatalf("Space(%q) not found", id)
	}
	return info
}

func mustTicket(t *testing.T, g *impl.KernelUserCopyGate, id string) impl.CopyTicket {
	t.Helper()
	ticket, ok := g.Ticket(id)
	if !ok {
		t.Fatalf("Ticket(%q) not found", id)
	}
	return ticket
}

func TestCreateSpaceValidation(t *testing.T) {
	g := newCopyGate()
	if err := g.CreateSpace("", 1000, 64, spaceBytes(64)); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank id error = %v, want ErrInvalidRequest", err)
	}
	if err := g.CreateSpace("user", 1000, 64, spaceBytes(32)); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("size mismatch error = %v, want ErrInvalidRequest", err)
	}
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	if err := g.CreateSpace("user", 2000, 64, spaceBytes(64)); !errors.Is(err, impl.ErrSpaceExists) {
		t.Fatalf("duplicate space error = %v, want ErrSpaceExists", err)
	}
	info := mustSpace(t, g, "user")
	if info.Base != 1000 || info.Size != 64 || info.Generation != 1 {
		t.Fatalf("space info = %+v, want base 1000 size 64 at generation 1", info)
	}
	small := baseCopyPolicy()
	small.MaxSpaces = 1
	limited := impl.NewKernelUserCopyGate(small)
	mustCreateSpace(t, limited, "one", 1000, 16, spaceBytes(16))
	if err := limited.CreateSpace("two", 2000, 16, spaceBytes(16)); !errors.Is(err, impl.ErrSpaceBudget) {
		t.Fatalf("space budget error = %v, want ErrSpaceBudget", err)
	}
}

func TestReserveValidatesAddressBounds(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	ticket := mustReserve(t, g, "user", 1000, 64)
	if ticket.State != impl.CopyReserved || ticket.Generation != 1 || ticket.Length != 64 {
		t.Fatalf("reserved ticket = %+v, want a reserved ticket for generation 1", ticket)
	}
	if _, err := g.Reserve("user", 1063, 2); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("past the end error = %v, want ErrOutOfRange", err)
	}
	if _, err := g.Reserve("user", 900, 4); !errors.Is(err, impl.ErrKernelAddress) {
		t.Fatalf("kernel side address error = %v, want ErrKernelAddress", err)
	}
	if _, err := g.Reserve("user", 0, 4); !errors.Is(err, impl.ErrNullPointer) {
		t.Fatalf("null pointer error = %v, want ErrNullPointer", err)
	}
	stats := g.Stats()
	if stats.KernelAddresses != 1 || stats.NullPointers != 1 || stats.OutOfRange != 1 {
		t.Fatalf("stats = %+v, want one kernel, one null and one out of range rejection", stats)
	}
}

func TestReserveRejectsZeroAndOversizedLength(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	if _, err := g.Reserve("user", 1000, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero length error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.Reserve("user", 1000, baseCopyPolicy().MaxCopyLength+1); !errors.Is(err, impl.ErrCopyTooLong) {
		t.Fatalf("oversized length error = %v, want ErrCopyTooLong", err)
	}
	if stats := g.Stats(); stats.TooLong != 1 {
		t.Fatalf("too long counter = %d, want 1", stats.TooLong)
	}
}

func TestReserveRejectsProtectedRegion(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	if err := g.Protect("user", 1008, 1016); err != nil {
		t.Fatalf("Protect failed: %v", err)
	}
	if _, err := g.Reserve("user", 1004, 8); !errors.Is(err, impl.ErrProtected) {
		t.Fatalf("overlapping range error = %v, want ErrProtected", err)
	}
	mustReserve(t, g, "user", 1000, 8)
	if err := g.Protect("user", 1200, 1300); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("out of space protect error = %v, want ErrInvalidRequest", err)
	}
	info := mustSpace(t, g, "user")
	if len(info.Protected) != 1 || info.Protected[0].Start != 1008 || info.Protected[0].End != 1016 {
		t.Fatalf("protected regions = %+v, want one region 1008..1016", info.Protected)
	}
	if stats := g.Stats(); stats.ProtectedRejects != 1 {
		t.Fatalf("protected counter = %d, want 1", stats.ProtectedRejects)
	}
}

func TestReserveBudgetAndAbandon(t *testing.T) {
	policy := baseCopyPolicy()
	policy.MaxOutstanding = 1
	g := impl.NewKernelUserCopyGate(policy)
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	ticket := mustReserve(t, g, "user", 1000, 8)
	if _, err := g.Reserve("user", 1008, 8); !errors.Is(err, impl.ErrCopyBudget) {
		t.Fatalf("second outstanding ticket error = %v, want ErrCopyBudget", err)
	}
	if err := g.Abandon(ticket.ID); err != nil {
		t.Fatalf("Abandon failed: %v", err)
	}
	if _, ok := g.Ticket(ticket.ID); ok {
		t.Fatalf("abandoned ticket still present")
	}
	mustReserve(t, g, "user", 1008, 8)
	if stats := g.Stats(); stats.BudgetRejects != 1 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one budget rejection and one active ticket", stats)
	}
}

func TestReadCopiesUserBytes(t *testing.T) {
	g := newCopyGate()
	data := spaceBytes(64)
	mustCreateSpace(t, g, "user", 1000, 64, data)
	dst := make([]byte, 8)
	report, err := g.Read("user", 1008, dst)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if report.Copied != 8 || report.State != impl.CopyCompleted {
		t.Fatalf("report = %+v, want eight copied bytes", report)
	}
	for i := range dst {
		if dst[i] != data[8+i] {
			t.Fatalf("byte %d = %d, want %d", i, dst[i], data[8+i])
		}
	}
	if ticket := mustTicket(t, g, report.Ticket); ticket.State != impl.CopyCompleted || ticket.Copied != 8 {
		t.Fatalf("ticket = %+v, want a completed ticket", ticket)
	}
	if stats := g.Stats(); stats.Completed != 1 {
		t.Fatalf("completed counter = %d, want 1", stats.Completed)
	}
}

func TestWriteCopiesIntoSpace(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	src := []byte{0xAA, 0xBB, 0xCC, 0xDD}
	report, err := g.Write("user", 1004, src)
	if err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if report.Copied != len(src) || report.State != impl.CopyCompleted {
		t.Fatalf("report = %+v, want four copied bytes", report)
	}
	back := make([]byte, len(src))
	if _, err := g.Read("user", 1004, back); err != nil {
		t.Fatalf("Read back failed: %v", err)
	}
	for i := range src {
		if back[i] != src[i] {
			t.Fatalf("byte %d = %d, want %d", i, back[i], src[i])
		}
	}
}

func TestFaultRollsBackTarget(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	if err := g.SetFault("user", 4); err != nil {
		t.Fatalf("SetFault failed: %v", err)
	}
	dst := fillBytes(8, 0xAA)
	report, err := g.Read("user", 1000, dst)
	if !errors.Is(err, impl.ErrCopyFault) {
		t.Fatalf("faulted read error = %v, want ErrCopyFault", err)
	}
	if !allZero(dst) {
		t.Fatalf("destination after fault = %v, want all zero", dst)
	}
	if report.State != impl.CopyWaiting || report.FaultOffset != 1004 {
		t.Fatalf("report = %+v, want waiting at offset 1004", report)
	}
	if ticket := mustTicket(t, g, report.Ticket); ticket.State != impl.CopyWaiting || ticket.Attempts != 1 {
		t.Fatalf("ticket after fault = %+v, want one waiting attempt", ticket)
	}
	stats := g.Stats()
	if stats.Faults != 1 || stats.Rollbacks != 1 {
		t.Fatalf("stats = %+v, want one fault and one rollback", stats)
	}
}

func TestFaultOnWriteRestoresOriginal(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	before := make([]byte, 8)
	if _, err := g.Read("user", 1000, before); err != nil {
		t.Fatalf("initial Read failed: %v", err)
	}
	if err := g.SetFault("user", 4); err != nil {
		t.Fatalf("SetFault failed: %v", err)
	}
	if _, err := g.Write("user", 1000, fillBytes(8, 0xBB)); !errors.Is(err, impl.ErrCopyFault) {
		t.Fatalf("faulted write error = %v, want ErrCopyFault", err)
	}
	if err := g.ClearFault("user"); err != nil {
		t.Fatalf("ClearFault failed: %v", err)
	}
	after := make([]byte, 8)
	if _, err := g.Read("user", 1000, after); err != nil {
		t.Fatalf("Read after fault failed: %v", err)
	}
	for i := range before {
		if after[i] != before[i] {
			t.Fatalf("byte %d changed to %d, want the original %d", i, after[i], before[i])
		}
	}
}

func TestSpaceReplacementRejectsTicket(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	ticket := mustReserve(t, g, "user", 1000, 8)
	if err := g.ReplaceSpace("user", fillBytes(64, 0xEE)); err != nil {
		t.Fatalf("ReplaceSpace failed: %v", err)
	}
	if info := mustSpace(t, g, "user"); info.Generation != 2 {
		t.Fatalf("generation after replacement = %d, want 2", info.Generation)
	}
	dst := fillBytes(8, 0xAA)
	report, err := g.CopyIn(ticket.ID, dst)
	if !errors.Is(err, impl.ErrSpaceReplaced) {
		t.Fatalf("copy on replaced space error = %v, want ErrSpaceReplaced", err)
	}
	if !allZero(dst) {
		t.Fatalf("destination after stale ticket = %v, want all zero", dst)
	}
	if report.State != impl.CopyFailed {
		t.Fatalf("report state = %q, want failed", report.State)
	}
	if got := mustTicket(t, g, ticket.ID); got.State != impl.CopyFailed {
		t.Fatalf("ticket state = %q, want failed", got.State)
	}
}

func TestAttemptsExhausted(t *testing.T) {
	policy := baseCopyPolicy()
	policy.MaxAttempts = 2
	g := impl.NewKernelUserCopyGate(policy)
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	if err := g.SetFault("user", 4); err != nil {
		t.Fatalf("SetFault failed: %v", err)
	}
	ticket := mustReserve(t, g, "user", 1000, 8)
	dst := make([]byte, 8)
	if _, err := g.CopyIn(ticket.ID, dst); !errors.Is(err, impl.ErrCopyFault) {
		t.Fatalf("first attempt error = %v, want ErrCopyFault", err)
	}
	report, err := g.CopyIn(ticket.ID, dst)
	if !errors.Is(err, impl.ErrAttemptsExhausted) {
		t.Fatalf("second attempt error = %v, want ErrAttemptsExhausted", err)
	}
	if report.State != impl.CopyFailed || report.Attempts != 2 {
		t.Fatalf("report = %+v, want a failed second attempt", report)
	}
	mustReserve(t, g, "user", 1008, 8)
}

func TestCompletedTicketRejectsSecondCopy(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	ticket := mustReserve(t, g, "user", 1000, 4)
	if _, err := g.CopyIn(ticket.ID, make([]byte, 4)); err != nil {
		t.Fatalf("CopyIn failed: %v", err)
	}
	if _, err := g.CopyIn(ticket.ID, make([]byte, 4)); !errors.Is(err, impl.ErrTicketState) {
		t.Fatalf("second copy error = %v, want ErrTicketState", err)
	}
	if err := g.Abandon(ticket.ID); !errors.Is(err, impl.ErrTicketState) {
		t.Fatalf("abandon completed ticket error = %v, want ErrTicketState", err)
	}
}

func TestSnapshotRestorePreservesSpacesAndTickets(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	if err := g.SetFault("user", 4); err != nil {
		t.Fatalf("SetFault failed: %v", err)
	}
	ticket := mustReserve(t, g, "user", 1000, 8)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewKernelUserCopyGate(baseCopyPolicy())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	info := mustSpace(t, restored, "user")
	if info.Generation != 1 || !info.HasFault || info.FaultOffset != 4 {
		t.Fatalf("restored space = %+v, want generation 1 and the injected fault", info)
	}
	if got := mustTicket(t, restored, ticket.ID); got.State != impl.CopyReserved || got.Generation != 1 {
		t.Fatalf("restored ticket = %+v, want the reserved generation 1 ticket", got)
	}
	dst := fillBytes(8, 0xAA)
	if _, err := restored.CopyIn(ticket.ID, dst); !errors.Is(err, impl.ErrCopyFault) {
		t.Fatalf("copy after restore error = %v, want the preserved fault", err)
	}
	if !allZero(dst) {
		t.Fatalf("destination after fault = %v, want all zero", dst)
	}
	if err := restored.ClearFault("user"); err != nil {
		t.Fatalf("ClearFault failed: %v", err)
	}
	if err := restored.Abandon(ticket.ID); err != nil {
		t.Fatalf("Abandon failed: %v", err)
	}
	fresh := mustReserve(t, restored, "user", 1000, 8)
	if _, err := restored.CopyIn(fresh.ID, dst); err != nil {
		t.Fatalf("copy after clearing the fault failed: %v", err)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	before := mustSpace(t, g, "user")
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	after := mustSpace(t, g, "user")
	if after.ID != before.ID || after.Base != before.Base || after.Size != before.Size || after.Generation != before.Generation {
		t.Fatalf("space changed after bad restore:\n%+v\n%+v", before, after)
	}
	mustReserve(t, g, "user", 1000, 8)
}

func TestStatsCounters(t *testing.T) {
	g := newCopyGate()
	mustCreateSpace(t, g, "user", 1000, 64, spaceBytes(64))
	mustCreateSpace(t, g, "second", 2000, 32, spaceBytes(32))
	if _, err := g.Reserve("user", 0, 4); !errors.Is(err, impl.ErrNullPointer) {
		t.Fatalf("null pointer error = %v, want ErrNullPointer", err)
	}
	if _, err := g.Reserve("user", 900, 4); !errors.Is(err, impl.ErrKernelAddress) {
		t.Fatalf("kernel address error = %v, want ErrKernelAddress", err)
	}
	if _, err := g.Reserve("user", 1060, 8); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("out of range error = %v, want ErrOutOfRange", err)
	}
	if err := g.Protect("user", 1016, 1024); err != nil {
		t.Fatalf("Protect failed: %v", err)
	}
	if _, err := g.Reserve("user", 1016, 4); !errors.Is(err, impl.ErrProtected) {
		t.Fatalf("protected error = %v, want ErrProtected", err)
	}
	if _, err := g.Reserve("user", 1000, 5000); !errors.Is(err, impl.ErrCopyTooLong) {
		t.Fatalf("too long error = %v, want ErrCopyTooLong", err)
	}
	if _, err := g.Read("user", 1000, make([]byte, 8)); err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	stats := g.Stats()
	if stats.Spaces != 2 || stats.NullPointers != 1 || stats.KernelAddresses != 1 ||
		stats.OutOfRange != 1 || stats.ProtectedRejects != 1 || stats.TooLong != 1 || stats.Completed != 1 {
		t.Fatalf("stats = %+v, want every rejection category counted once", stats)
	}
	if stats.Active != 0 {
		t.Fatalf("active tickets = %d, want 0 after a completed read", stats.Active)
	}
}
