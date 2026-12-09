package task_test

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"

	impl "gsb/batch67-go-epoll-registration-01"
)

func newGate(t *testing.T) *impl.EpollRegistrationGenerationGate {
	t.Helper()
	g := impl.NewEpollRegistrationGenerationGate()
	if g == nil {
		t.Fatal("NewEpollRegistrationGenerationGate returned nil")
	}
	return g
}

func mustRegister(t *testing.T, g *impl.EpollRegistrationGenerationGate, fd int, mask impl.InterestMask) impl.Ticket {
	t.Helper()
	tk, err := g.Register(fd, mask)
	if err != nil {
		t.Fatalf("Register(%d, %v) failed: %v", fd, mask, err)
	}
	if tk.Epoch == 0 || tk.Generation == 0 {
		t.Fatalf("Register(%d, %v) ticket = %+v, want non-zero epoch and generation", fd, mask, tk)
	}
	if tk.FD != fd || tk.Mask != mask {
		t.Fatalf("Register(%d, %v) ticket = %+v, want FD=%d Mask=%v", fd, mask, tk, fd, mask)
	}
	return tk
}

func mustUpdateMask(t *testing.T, g *impl.EpollRegistrationGenerationGate, tk impl.Ticket, mask impl.InterestMask) impl.Ticket {
	t.Helper()
	next, err := g.UpdateMask(tk, mask)
	if err != nil {
		t.Fatalf("UpdateMask(%+v, %v) failed: %v", tk, mask, err)
	}
	if next.Slot != tk.Slot || next.Epoch != tk.Epoch {
		t.Fatalf("UpdateMask moved registration: got %+v, want slot=%d epoch=%d", next, tk.Slot, tk.Epoch)
	}
	if next.Generation == tk.Generation {
		t.Fatalf("UpdateMask generation did not advance: got %d", next.Generation)
	}
	if next.Mask != mask {
		t.Fatalf("UpdateMask mask = %v, want %v", next.Mask, mask)
	}
	return next
}

func mustAdmit(t *testing.T, g *impl.EpollRegistrationGenerationGate, ev impl.Event) impl.Decision {
	t.Helper()
	res := g.Admit([]impl.Event{ev})
	if len(res.Decisions) != 1 {
		t.Fatalf("Admit(%+v) returned %d decisions, want 1", ev, len(res.Decisions))
	}
	if res.Decisions[0].Seq != ev.Seq {
		t.Fatalf("decision seq = %d, want %d", res.Decisions[0].Seq, ev.Seq)
	}
	return res.Decisions[0]
}

func ticketEvent(tk impl.Ticket, mask impl.InterestMask, seq uint64) impl.Event {
	return impl.Event{
		Epoch:      tk.Epoch,
		Slot:       tk.Slot,
		Generation: tk.Generation,
		FD:         tk.FD,
		Mask:       mask,
		Seq:        seq,
	}
}

func TestRegisterReturnsTicketWithInitialGeneration(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn|impl.InterestOut)
	if tk.Epoch != 1 {
		t.Fatalf("ticket epoch = %d, want 1", tk.Epoch)
	}
	if tk.Generation != 1 {
		t.Fatalf("ticket generation = %d, want 1", tk.Generation)
	}
	if tk.Slot >= uint32(impl.GateTableCapacity) {
		t.Fatalf("ticket slot = %d, want < %d", tk.Slot, impl.GateTableCapacity)
	}
	if got := g.Capacity(); got != impl.GateTableCapacity {
		t.Fatalf("Capacity = %d, want %d", got, impl.GateTableCapacity)
	}
	if got := g.Epoch(); got != 1 {
		t.Fatalf("Epoch = %d, want 1", got)
	}
	if got := g.Version(); got != 1 {
		t.Fatalf("Version = %d, want 1", got)
	}
	st := g.Stats()
	if st.SlotsUsed != 1 || st.Active != 1 || st.Bindings != 1 {
		t.Fatalf("Stats = %+v, want 1 slot, 1 active, 1 binding", st)
	}
}

func TestRegisterRejectsInvalidFD(t *testing.T) {
	g := newGate(t)
	for _, fd := range []int{0, -1, -1000} {
		if _, err := g.Register(fd, impl.InterestIn); !errors.Is(err, impl.ErrInvalidFD) {
			t.Fatalf("Register(%d) error = %v, want ErrInvalidFD", fd, err)
		}
	}
	st := g.Stats()
	if st.SlotsUsed != 0 || st.Active != 0 || st.Bindings != 0 {
		t.Fatalf("Stats after invalid registrations = %+v, want untouched", st)
	}
}

func TestRegisterRejectsEmptyAndUnsupportedMask(t *testing.T) {
	g := newGate(t)
	if _, err := g.Register(10, 0); !errors.Is(err, impl.ErrMaskEmpty) {
		t.Fatalf("Register(10, 0) error = %v, want ErrMaskEmpty", err)
	}
	if _, err := g.Register(10, impl.InterestMask(1<<20)); !errors.Is(err, impl.ErrMaskInvalid) {
		t.Fatalf("Register(10, 1<<20) error = %v, want ErrMaskInvalid", err)
	}
	if got := g.Stats().SlotsUsed; got != 0 {
		t.Fatalf("SlotsUsed = %d, want 0", got)
	}
}

func TestRegisterRejectsDuplicateFD(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn)
	if _, err := g.Register(10, impl.InterestOut); !errors.Is(err, impl.ErrDuplicateRegistration) {
		t.Fatalf("second Register(10) error = %v, want ErrDuplicateRegistration", err)
	}
	got, ok := g.Lookup(10)
	if !ok {
		t.Fatal("Lookup(10) not found after duplicate registration attempt")
	}
	if got.Slot != tk.Slot || got.Generation != tk.Generation || got.Mask != tk.Mask {
		t.Fatalf("Lookup(10) = %+v, want original ticket %+v", got, tk)
	}
	st := g.Stats()
	if st.SlotsUsed != 1 || st.Active != 1 || st.Bindings != 1 {
		t.Fatalf("Stats = %+v, want one untouched registration", st)
	}
}

func TestRegisterSameFDConcurrentlyOnlyOneWins(t *testing.T) {
	g := newGate(t)
	const workers = 256
	results := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = g.Register(2121, impl.InterestIn)
		}(i)
	}
	wg.Wait()
	success := 0
	for i, err := range results {
		if err == nil {
			success++
			continue
		}
		if !errors.Is(err, impl.ErrDuplicateRegistration) {
			t.Fatalf("worker %d error = %v, want nil or ErrDuplicateRegistration", i, err)
		}
	}
	if success != 1 {
		t.Fatalf("concurrent successes = %d, want exactly 1", success)
	}
	st := g.Stats()
	if st.Active != 1 || st.SlotsUsed != 1 || st.Bindings != 1 {
		t.Fatalf("Stats = %+v, want exactly one registration", st)
	}
}

func TestRegisterRespectsTableCapacity4096(t *testing.T) {
	g := newGate(t)
	for i := 0; i < impl.GateTableCapacity; i++ {
		if _, err := g.Register(1000+i, impl.InterestIn); err != nil {
			t.Fatalf("Register(%d) at slot %d failed: %v", 1000+i, i, err)
		}
	}
	st := g.Stats()
	if st.SlotsUsed != impl.GateTableCapacity || st.Active != impl.GateTableCapacity {
		t.Fatalf("Stats at capacity = %+v, want %d/%d", st, impl.GateTableCapacity, impl.GateTableCapacity)
	}
	if _, err := g.Register(900000, impl.InterestIn); !errors.Is(err, impl.ErrTableFull) {
		t.Fatalf("Register beyond capacity error = %v, want ErrTableFull", err)
	}
	if got := g.Stats().SlotsUsed; got != impl.GateTableCapacity {
		t.Fatalf("SlotsUsed after overflow = %d, want %d", got, impl.GateTableCapacity)
	}
}

func TestDupSharesRegistrationOnDistinctFD(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn|impl.InterestHup)
	alias, err := g.Dup(10)
	if err != nil {
		t.Fatalf("Dup(10) failed: %v", err)
	}
	if alias == 10 || alias <= 0 {
		t.Fatalf("Dup(10) = %d, want a distinct positive descriptor", alias)
	}
	got, ok := g.Lookup(alias)
	if !ok {
		t.Fatalf("Lookup(%d) not found after Dup", alias)
	}
	if got.Epoch != tk.Epoch || got.Slot != tk.Slot || got.Generation != tk.Generation || got.FD != alias || got.Mask != tk.Mask {
		t.Fatalf("Lookup(%d) = %+v, want alias of %+v", alias, got, tk)
	}
	d := mustAdmit(t, g, ticketEvent(tk, impl.InterestIn, 1))
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestIn {
		t.Fatalf("decision for alias fd = %+v, want allow with IN", d)
	}
	st := g.Stats()
	if st.Active != 1 || st.Bindings != 2 {
		t.Fatalf("Stats = %+v, want 1 active registration with 2 bindings", st)
	}
}

func TestDupRejectsUnknownFD(t *testing.T) {
	g := newGate(t)
	if _, err := g.Dup(404); !errors.Is(err, impl.ErrUnknownRegistration) {
		t.Fatalf("Dup(404) error = %v, want ErrUnknownRegistration", err)
	}
	tk := mustRegister(t, g, 10, impl.InterestIn)
	if err := g.Close(10); err != nil {
		t.Fatalf("Close(10) failed: %v", err)
	}
	if _, err := g.Dup(10); !errors.Is(err, impl.ErrUnknownRegistration) {
		t.Fatalf("Dup(10) after Close error = %v, want ErrUnknownRegistration", err)
	}
	if _, ok := g.Lookup(tk.FD); ok {
		t.Fatal("Lookup(10) found after Close")
	}
}

func TestCloseKeepsRegistrationWhileAliasRemains(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn|impl.InterestOut)
	alias, err := g.Dup(10)
	if err != nil {
		t.Fatalf("Dup(10) failed: %v", err)
	}
	if err := g.Close(10); err != nil {
		t.Fatalf("Close(10) failed: %v", err)
	}
	if _, ok := g.Lookup(10); ok {
		t.Fatal("Lookup(10) found after Close")
	}
	got, ok := g.Lookup(alias)
	if !ok {
		t.Fatalf("Lookup(%d) not found while alias binding remains", alias)
	}
	if got.Slot != tk.Slot || got.Generation != tk.Generation {
		t.Fatalf("alias ticket = %+v, want slot %d generation %d", got, tk.Slot, tk.Generation)
	}
	ev := ticketEvent(tk, impl.InterestOut, 1)
	ev.FD = alias
	d := mustAdmit(t, g, ev)
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestOut {
		t.Fatalf("decision after closing primary fd = %+v, want allow with OUT", d)
	}
	if st := g.Stats(); st.Active != 1 || st.Bindings != 1 {
		t.Fatalf("Stats = %+v, want 1 active with 1 binding", st)
	}
}

func TestCloseLastBindingRetiresRegistration(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn)
	alias, err := g.Dup(10)
	if err != nil {
		t.Fatalf("Dup(10) failed: %v", err)
	}
	if err := g.Close(10); err != nil {
		t.Fatalf("Close(10) failed: %v", err)
	}
	if err := g.Close(alias); err != nil {
		t.Fatalf("Close(%d) failed: %v", alias, err)
	}
	if _, ok := g.Lookup(alias); ok {
		t.Fatalf("Lookup(%d) found after closing last binding", alias)
	}
	ev := ticketEvent(tk, impl.InterestIn, 1)
	ev.FD = alias
	d := mustAdmit(t, g, ev)
	if d.Verdict != impl.VerdictStale {
		t.Fatalf("decision for retired registration = %+v, want stale", d)
	}
	if st := g.Stats(); st.Active != 0 || st.SlotsUsed != 0 || st.Bindings != 0 {
		t.Fatalf("Stats = %+v, want empty table", st)
	}
}

func TestCloseRejectsUnknownAndRepeatedFD(t *testing.T) {
	g := newGate(t)
	if err := g.Close(77); !errors.Is(err, impl.ErrUnknownRegistration) {
		t.Fatalf("Close(77) error = %v, want ErrUnknownRegistration", err)
	}
	mustRegister(t, g, 10, impl.InterestIn)
	if err := g.Close(10); err != nil {
		t.Fatalf("Close(10) failed: %v", err)
	}
	if err := g.Close(10); !errors.Is(err, impl.ErrUnknownRegistration) {
		t.Fatalf("repeated Close(10) error = %v, want ErrUnknownRegistration", err)
	}
}

func TestReopenSameFDBumpsGeneration(t *testing.T) {
	g := newGate(t)
	first := mustRegister(t, g, 10, impl.InterestIn)
	if err := g.Close(10); err != nil {
		t.Fatalf("Close(10) failed: %v", err)
	}
	second := mustRegister(t, g, 10, impl.InterestIn)
	if second.Epoch != first.Epoch {
		t.Fatalf("reopen epoch = %d, want %d", second.Epoch, first.Epoch)
	}
	if second.Slot == first.Slot && second.Generation <= first.Generation {
		t.Fatalf("reopen generation = %d at same slot, want > %d", second.Generation, first.Generation)
	}
	d := mustAdmit(t, g, ticketEvent(first, impl.InterestIn, 1))
	if d.Verdict != impl.VerdictStale {
		t.Fatalf("decision for pre-close ticket = %+v, want stale", d)
	}
	d = mustAdmit(t, g, ticketEvent(second, impl.InterestIn, 2))
	if d.Verdict != impl.VerdictAllow {
		t.Fatalf("decision for reopened ticket = %+v, want allow", d)
	}
}

func TestRecycledFDOldGenerationMissesNewRegistration(t *testing.T) {
	g := newGate(t)
	first := mustRegister(t, g, 10, impl.InterestIn|impl.InterestOut)
	alias, err := g.Dup(10)
	if err != nil {
		t.Fatalf("Dup(10) failed: %v", err)
	}
	if err := g.Close(10); err != nil {
		t.Fatalf("Close(10) failed: %v", err)
	}
	if err := g.Close(alias); err != nil {
		t.Fatalf("Close(%d) failed: %v", alias, err)
	}
	second := mustRegister(t, g, 10, impl.InterestIn|impl.InterestOut)
	if second.Slot == first.Slot && second.Generation <= first.Generation {
		t.Fatalf("recycled slot generation = %d, want > %d", second.Generation, first.Generation)
	}
	stale := ticketEvent(first, impl.InterestIn, 1)
	d := mustAdmit(t, g, stale)
	if d.Verdict != impl.VerdictStale || d.Delivered != 0 {
		t.Fatalf("decision for old-generation data = %+v, want stale with no delivery", d)
	}
	d = mustAdmit(t, g, ticketEvent(second, impl.InterestOut, 2))
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestOut {
		t.Fatalf("decision for new registration = %+v, want allow with OUT", d)
	}
}

func TestUpdateMaskAdvancesGeneration(t *testing.T) {
	g := newGate(t)
	first := mustRegister(t, g, 10, impl.InterestIn)
	versionBefore := g.Version()
	second := mustUpdateMask(t, g, first, impl.InterestIn|impl.InterestOut)
	if second.FD != 10 {
		t.Fatalf("updated ticket FD = %d, want 10", second.FD)
	}
	if g.Version() <= versionBefore {
		t.Fatalf("Version = %d after mask update, want > %d", g.Version(), versionBefore)
	}
	d := mustAdmit(t, g, ticketEvent(first, impl.InterestIn, 1))
	if d.Verdict != impl.VerdictStale {
		t.Fatalf("decision for pre-update ticket = %+v, want stale", d)
	}
	d = mustAdmit(t, g, ticketEvent(second, impl.InterestOut, 2))
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestOut {
		t.Fatalf("decision for updated ticket = %+v, want allow with OUT", d)
	}
}

func TestConcurrentUpdateMaskSnapshotStaysConsistent(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn)
	const rounds = 200
	errCh := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		cur := tk
		for i := 0; i < rounds; i++ {
			mask := impl.InterestIn | impl.InterestOut
			if i%2 == 1 {
				mask = impl.InterestIn
			}
			next, err := g.UpdateMask(cur, mask)
			if err != nil {
				select {
				case errCh <- err:
				default:
				}
				return
			}
			cur = next
		}
	}()

	reason := ""
	for i := 0; i < rounds; i++ {
		snap := g.Snapshot()
		if len(snap.Entries) != 1 {
			reason = fmt.Sprintf("snapshot has %d entries, want 1", len(snap.Entries))
			break
		}
		entry := snap.Entries[0]
		if entry.FD != 10 {
			reason = fmt.Sprintf("snapshot fd = %d, want 10", entry.FD)
			break
		}
		delta := int(entry.Generation) - int(tk.Generation)
		if delta < 0 {
			reason = fmt.Sprintf("snapshot generation %d below initial %d", entry.Generation, tk.Generation)
			break
		}
		want := impl.InterestIn
		if delta%2 == 1 {
			want = impl.InterestIn | impl.InterestOut
		}
		if entry.Mask != want {
			reason = fmt.Sprintf("snapshot mask=%v at generation delta %d, want %v (mask and generation split)", entry.Mask, delta, want)
			break
		}
		runtime.Gosched()
	}
	wg.Wait()
	select {
	case err := <-errCh:
		t.Fatalf("concurrent UpdateMask failed: %v", err)
	default:
	}
	if reason != "" {
		t.Fatalf("snapshot consistency violated: %s", reason)
	}
}

func TestUpdateMaskRejectsStaleTicket(t *testing.T) {
	g := newGate(t)
	first := mustRegister(t, g, 10, impl.InterestIn)
	second := mustUpdateMask(t, g, first, impl.InterestIn|impl.InterestOut)
	if _, err := g.UpdateMask(first, impl.InterestIn); !errors.Is(err, impl.ErrStaleRegistration) {
		t.Fatalf("UpdateMask with stale ticket error = %v, want ErrStaleRegistration", err)
	}
	removed, err := g.Remove(second)
	if err != nil {
		t.Fatalf("Remove(updated ticket) failed: %v", err)
	}
	if !removed {
		t.Fatal("Remove(updated ticket) = false, want true")
	}
	if _, err := g.UpdateMask(second, impl.InterestIn); !errors.Is(err, impl.ErrStaleRegistration) {
		t.Fatalf("UpdateMask after Remove error = %v, want ErrStaleRegistration", err)
	}
}

func TestUpdateMaskRejectsEmptyMaskAndKeepsOldTicket(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn|impl.InterestErr)
	if _, err := g.UpdateMask(tk, 0); !errors.Is(err, impl.ErrMaskEmpty) {
		t.Fatalf("UpdateMask(tk, 0) error = %v, want ErrMaskEmpty", err)
	}
	got, ok := g.Lookup(10)
	if !ok {
		t.Fatal("Lookup(10) not found after rejected mask update")
	}
	if got.Generation != tk.Generation || got.Mask != tk.Mask {
		t.Fatalf("Lookup(10) = %+v, want unchanged ticket %+v", got, tk)
	}
	d := mustAdmit(t, g, ticketEvent(tk, impl.InterestErr, 1))
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestErr {
		t.Fatalf("decision after rejected mask update = %+v, want allow with ERR", d)
	}
}

func TestGateAllowsSubsetMaskAndReportsDeliveredBits(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn|impl.InterestOut|impl.InterestHup)
	versionBefore := g.Version()
	batch := []impl.Event{
		ticketEvent(tk, impl.InterestIn, 11),
		ticketEvent(tk, impl.InterestOut|impl.InterestHup, 12),
		ticketEvent(tk, impl.InterestIn|impl.InterestOut, 13),
	}
	res := g.Admit(batch)
	if len(res.Decisions) != len(batch) {
		t.Fatalf("Admit returned %d decisions, want %d", len(res.Decisions), len(batch))
	}
	if res.Allowed != 3 || res.Rejected != 0 {
		t.Fatalf("batch result = %+v, want 3 allowed and 0 rejected", res)
	}
	if res.Stamp == 0 || res.Stamp != versionBefore {
		t.Fatalf("batch stamp = %d, want gate version %d", res.Stamp, versionBefore)
	}
	wants := []impl.InterestMask{impl.InterestIn, impl.InterestOut | impl.InterestHup, impl.InterestIn | impl.InterestOut}
	for i, want := range wants {
		d := res.Decisions[i]
		if d.Verdict != impl.VerdictAllow {
			t.Fatalf("decision %d = %+v, want allow", i, d)
		}
		if d.Seq != batch[i].Seq || d.Delivered != want {
			t.Fatalf("decision %d = %+v, want seq=%d delivered=%v", i, d, batch[i].Seq, want)
		}
	}
	if got := g.Version(); got != versionBefore {
		t.Fatalf("Version changed during Admit: %d -> %d", versionBefore, got)
	}
}

func TestGateRejectsStaleGenerationWithMatchingMask(t *testing.T) {
	g := newGate(t)
	old := mustRegister(t, g, 10, impl.InterestIn)
	fresh := mustUpdateMask(t, g, old, impl.InterestIn|impl.InterestOut)
	stale := ticketEvent(old, impl.InterestIn, 1)
	d := mustAdmit(t, g, stale)
	if d.Verdict != impl.VerdictStale {
		t.Fatalf("decision for old generation with matching mask = %+v, want stale", d)
	}
	if d.Delivered != 0 {
		t.Fatalf("stale event delivered %v, want 0", d.Delivered)
	}
	res := g.Admit([]impl.Event{stale})
	if res.Allowed != 0 {
		t.Fatalf("stale batch allowed = %d, want 0", res.Allowed)
	}
	d = mustAdmit(t, g, ticketEvent(fresh, impl.InterestOut, 2))
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestOut {
		t.Fatalf("decision for current generation = %+v, want allow with OUT", d)
	}
}

func TestGateRejectsBitsOutsideRegisteredMask(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn)
	wide := ticketEvent(tk, impl.InterestIn|impl.InterestOut, 1)
	d := mustAdmit(t, g, wide)
	if d.Verdict != impl.VerdictMaskMismatch {
		t.Fatalf("decision for event with unregistered bits = %+v, want mask mismatch", d)
	}
	if d.Delivered != 0 {
		t.Fatalf("mask-mismatch event delivered %v, want 0", d.Delivered)
	}
	empty := ticketEvent(tk, 0, 2)
	d = mustAdmit(t, g, empty)
	if d.Verdict != impl.VerdictMaskMismatch {
		t.Fatalf("decision for empty event mask = %+v, want mask mismatch", d)
	}
	d = mustAdmit(t, g, ticketEvent(tk, impl.InterestIn, 3))
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestIn {
		t.Fatalf("decision for registered bit = %+v, want allow with IN", d)
	}
	if st := g.Stats(); st.MaskRejected != 2 {
		t.Fatalf("MaskRejected = %d, want 2", st.MaskRejected)
	}
}

func TestGateRejectsUnknownSlotAndUnboundFD(t *testing.T) {
	g := newGate(t)
	first := mustRegister(t, g, 10, impl.InterestIn)
	second := mustRegister(t, g, 11, impl.InterestOut)
	outOfRange := impl.Event{
		Epoch:      first.Epoch,
		Slot:       uint32(impl.GateTableCapacity),
		Generation: 1,
		FD:         10,
		Mask:       impl.InterestIn,
		Seq:        1,
	}
	d := mustAdmit(t, g, outOfRange)
	if d.Verdict != impl.VerdictUnknown {
		t.Fatalf("decision for out-of-range slot = %+v, want unknown", d)
	}
	unbound := ticketEvent(first, impl.InterestIn, 2)
	unbound.FD = 999
	d = mustAdmit(t, g, unbound)
	if d.Verdict != impl.VerdictUnknown {
		t.Fatalf("decision for unbound fd = %+v, want unknown", d)
	}
	crossSlot := ticketEvent(first, impl.InterestIn, 3)
	crossSlot.Slot = second.Slot
	crossSlot.Generation = second.Generation
	d = mustAdmit(t, g, crossSlot)
	if d.Verdict != impl.VerdictUnknown && d.Verdict != impl.VerdictStale {
		t.Fatalf("decision for cross-slot fd = %+v, want unknown or stale", d)
	}
}

func TestGateBatchKeepsOrderAndSingleStamp(t *testing.T) {
	g := newGate(t)
	first := mustRegister(t, g, 10, impl.InterestIn)
	second := mustRegister(t, g, 11, impl.InterestOut)
	before := g.Version()
	batch := []impl.Event{
		ticketEvent(first, impl.InterestIn, 101),
		ticketEvent(first, impl.InterestIn, 102),
		ticketEvent(second, impl.InterestIn, 103),
		{
			Epoch:      first.Epoch,
			Slot:       uint32(impl.GateTableCapacity),
			Generation: 1,
			FD:         10,
			Mask:       impl.InterestIn,
			Seq:        104,
		},
	}
	batch[1].Generation = first.Generation + 1
	res := g.Admit(batch)
	if len(res.Decisions) != len(batch) {
		t.Fatalf("Admit returned %d decisions, want %d", len(res.Decisions), len(batch))
	}
	if res.Stamp != before || before == 0 {
		t.Fatalf("batch stamp = %d, want %d", res.Stamp, before)
	}
	if res.Allowed != 1 || res.Rejected != 3 {
		t.Fatalf("batch result = %+v, want 1 allowed and 3 rejected", res)
	}
	wantVerdicts := []impl.Verdict{impl.VerdictAllow, impl.VerdictStale, impl.VerdictMaskMismatch, impl.VerdictUnknown}
	for i, want := range wantVerdicts {
		d := res.Decisions[i]
		if d.Seq != batch[i].Seq {
			t.Fatalf("decision %d seq = %d, want %d", i, d.Seq, batch[i].Seq)
		}
		if d.Verdict != want {
			t.Fatalf("decision %d = %+v, want verdict %v", i, d, want)
		}
	}
	if got := g.Version(); got != before {
		t.Fatalf("Version changed during batch admit: %d -> %d", before, got)
	}
	if st := g.Stats(); st.StaleRejected != 1 || st.MaskRejected != 1 {
		t.Fatalf("Stats = %+v, want 1 stale and 1 mask rejection", st)
	}
}

func TestGateRejectsPreRestoreTicket(t *testing.T) {
	g := newGate(t)
	old := mustRegister(t, g, 10, impl.InterestIn)
	snap := g.Snapshot()
	if len(snap.Entries) != 1 {
		t.Fatalf("Snapshot entries = %d, want 1", len(snap.Entries))
	}
	if err := g.Restore(snap); err != nil {
		t.Fatalf("Restore(snapshot) failed: %v", err)
	}
	if g.Epoch() <= old.Epoch {
		t.Fatalf("Epoch = %d after restore, want > %d", g.Epoch(), old.Epoch)
	}
	d := mustAdmit(t, g, ticketEvent(old, impl.InterestIn, 1))
	if d.Verdict != impl.VerdictStale || d.Delivered != 0 {
		t.Fatalf("decision for pre-restore ticket = %+v, want stale with no delivery", d)
	}
	fresh, ok := g.Lookup(10)
	if !ok {
		t.Fatal("Lookup(10) not found after restore")
	}
	if fresh.Epoch != g.Epoch() {
		t.Fatalf("restored ticket epoch = %d, want %d", fresh.Epoch, g.Epoch())
	}
	d = mustAdmit(t, g, ticketEvent(fresh, impl.InterestIn, 2))
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestIn {
		t.Fatalf("decision for restored ticket = %+v, want allow with IN", d)
	}
	if st := g.Stats(); st.Restores != 1 {
		t.Fatalf("Restores = %d, want 1", st.Restores)
	}
}

func TestRestoreRejectsDuplicateFDAtomically(t *testing.T) {
	g := newGate(t)
	first := mustRegister(t, g, 10, impl.InterestIn)
	second := mustRegister(t, g, 11, impl.InterestOut)
	versionBefore := g.Version()
	snap := g.Snapshot()
	if len(snap.Entries) != 2 {
		t.Fatalf("Snapshot entries = %d, want 2", len(snap.Entries))
	}
	snap.Entries[1].FD = snap.Entries[0].FD
	if err := g.Restore(snap); !errors.Is(err, impl.ErrSnapshotInvalid) {
		t.Fatalf("Restore with duplicate fd error = %v, want ErrSnapshotInvalid", err)
	}
	if g.Epoch() != 1 || g.Version() != versionBefore {
		t.Fatalf("state changed after failed restore: epoch=%d version=%d, want 1/%d", g.Epoch(), g.Version(), versionBefore)
	}
	d := mustAdmit(t, g, ticketEvent(first, impl.InterestIn, 1))
	if d.Verdict != impl.VerdictAllow {
		t.Fatalf("first ticket after failed restore = %+v, want allow", d)
	}
	d = mustAdmit(t, g, ticketEvent(second, impl.InterestOut, 2))
	if d.Verdict != impl.VerdictAllow {
		t.Fatalf("second ticket after failed restore = %+v, want allow", d)
	}
	if st := g.Stats(); st.Rollbacks != 1 {
		t.Fatalf("Rollbacks = %d, want 1", st.Rollbacks)
	}
}

func TestRestoreRejectsDuplicateSlotAtomically(t *testing.T) {
	g := newGate(t)
	first := mustRegister(t, g, 10, impl.InterestIn)
	second := mustRegister(t, g, 11, impl.InterestOut)
	snap := g.Snapshot()
	if len(snap.Entries) != 2 {
		t.Fatalf("Snapshot entries = %d, want 2", len(snap.Entries))
	}
	snap.Entries[1].Slot = snap.Entries[0].Slot
	if err := g.Restore(snap); !errors.Is(err, impl.ErrSnapshotInvalid) {
		t.Fatalf("Restore with duplicate slot error = %v, want ErrSnapshotInvalid", err)
	}
	if g.Epoch() != 1 {
		t.Fatalf("Epoch = %d after failed restore, want 1", g.Epoch())
	}
	d := mustAdmit(t, g, ticketEvent(first, impl.InterestIn, 1))
	if d.Verdict != impl.VerdictAllow {
		t.Fatalf("first ticket after failed restore = %+v, want allow", d)
	}
	d = mustAdmit(t, g, ticketEvent(second, impl.InterestOut, 2))
	if d.Verdict != impl.VerdictAllow {
		t.Fatalf("second ticket after failed restore = %+v, want allow", d)
	}
	if st := g.Stats(); st.Rollbacks != 1 {
		t.Fatalf("Rollbacks = %d, want 1", st.Rollbacks)
	}
}

func TestRestoreRejectsEmptyMaskAtomically(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn)
	snap := g.Snapshot()
	if len(snap.Entries) != 1 {
		t.Fatalf("Snapshot entries = %d, want 1", len(snap.Entries))
	}
	snap.Entries[0].Mask = 0
	if err := g.Restore(snap); !errors.Is(err, impl.ErrSnapshotInvalid) {
		t.Fatalf("Restore with empty mask error = %v, want ErrSnapshotInvalid", err)
	}
	if g.Epoch() != 1 {
		t.Fatalf("Epoch = %d after failed restore, want 1", g.Epoch())
	}
	d := mustAdmit(t, g, ticketEvent(tk, impl.InterestIn, 1))
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestIn {
		t.Fatalf("ticket after failed restore = %+v, want allow with IN", d)
	}
	if st := g.Stats(); st.Rollbacks != 1 {
		t.Fatalf("Rollbacks = %d, want 1", st.Rollbacks)
	}
}

func TestRestoreRejectsOutOfRangeEntryAtomically(t *testing.T) {
	g := newGate(t)
	tk := mustRegister(t, g, 10, impl.InterestIn)
	versionBefore := g.Version()
	mutations := []struct {
		name   string
		mutate func(*impl.Snapshot)
	}{
		{"slot at capacity", func(s *impl.Snapshot) { s.Entries[0].Slot = uint32(impl.GateTableCapacity) }},
		{"zero fd", func(s *impl.Snapshot) { s.Entries[0].FD = 0 }},
		{"zero generation", func(s *impl.Snapshot) { s.Entries[0].Generation = 0 }},
	}
	for _, tc := range mutations {
		snap := g.Snapshot()
		if len(snap.Entries) != 1 {
			t.Fatalf("%s: snapshot entries = %d, want 1", tc.name, len(snap.Entries))
		}
		tc.mutate(&snap)
		if err := g.Restore(snap); !errors.Is(err, impl.ErrSnapshotInvalid) {
			t.Fatalf("%s: Restore error = %v, want ErrSnapshotInvalid", tc.name, err)
		}
		if g.Epoch() != 1 || g.Version() != versionBefore {
			t.Fatalf("%s: state changed after failed restore: epoch=%d version=%d", tc.name, g.Epoch(), g.Version())
		}
		d := mustAdmit(t, g, ticketEvent(tk, impl.InterestIn, 1))
		if d.Verdict != impl.VerdictAllow {
			t.Fatalf("%s: ticket after failed restore = %+v, want allow", tc.name, d)
		}
	}
	if st := g.Stats(); st.Rollbacks != uint64(len(mutations)) {
		t.Fatalf("Rollbacks = %d, want %d", st.Rollbacks, len(mutations))
	}
}

func TestRestoreSuccessRebuildsTableAndDropsAliases(t *testing.T) {
	g := newGate(t)
	old := mustRegister(t, g, 10, impl.InterestIn)
	alias, err := g.Dup(10)
	if err != nil {
		t.Fatalf("Dup(10) failed: %v", err)
	}
	snap := g.Snapshot()
	if len(snap.Entries) != 1 {
		t.Fatalf("Snapshot entries = %d, want 1", len(snap.Entries))
	}
	if err := g.Restore(snap); err != nil {
		t.Fatalf("Restore(snapshot) failed: %v", err)
	}
	if g.Epoch() <= old.Epoch {
		t.Fatalf("Epoch = %d after restore, want > %d", g.Epoch(), old.Epoch)
	}
	if _, ok := g.Lookup(alias); ok {
		t.Fatalf("Lookup(%d) found after restore, want aliases dropped", alias)
	}
	fresh, ok := g.Lookup(10)
	if !ok {
		t.Fatal("Lookup(10) not found after restore")
	}
	if fresh.Epoch != g.Epoch() || fresh.Mask != impl.InterestIn {
		t.Fatalf("restored ticket = %+v, want epoch %d mask IN", fresh, g.Epoch())
	}
	d := mustAdmit(t, g, ticketEvent(old, impl.InterestIn, 1))
	if d.Verdict != impl.VerdictStale {
		t.Fatalf("pre-restore ticket = %+v, want stale", d)
	}
	d = mustAdmit(t, g, ticketEvent(fresh, impl.InterestIn, 2))
	if d.Verdict != impl.VerdictAllow {
		t.Fatalf("restored ticket = %+v, want allow", d)
	}
	st := g.Stats()
	if st.Active != 1 || st.SlotsUsed != 1 || st.Bindings != 1 || st.Restores != 1 {
		t.Fatalf("Stats = %+v, want 1 active, 1 slot, 1 binding, 1 restore", st)
	}
}

func TestSnapshotIsSortedAndDetached(t *testing.T) {
	g := newGate(t)
	mustRegister(t, g, 30, impl.InterestIn)
	mustRegister(t, g, 10, impl.InterestOut)
	mustRegister(t, g, 20, impl.InterestHup)
	snap := g.Snapshot()
	if len(snap.Entries) != 3 {
		t.Fatalf("Snapshot entries = %d, want 3", len(snap.Entries))
	}
	for i := 1; i < len(snap.Entries); i++ {
		if snap.Entries[i-1].Slot >= snap.Entries[i].Slot {
			t.Fatalf("snapshot not sorted at %d: %d >= %d", i, snap.Entries[i-1].Slot, snap.Entries[i].Slot)
		}
	}
	if snap.Epoch != g.Epoch() || snap.Version != g.Version() {
		t.Fatalf("snapshot epoch/version = %d/%d, want %d/%d", snap.Epoch, snap.Version, g.Epoch(), g.Version())
	}
	if snap.Entries[0].FD != 30 || snap.Entries[0].Mask != impl.InterestIn {
		t.Fatalf("first entry = %+v, want fd 30 mask IN", snap.Entries[0])
	}
	snap.Entries[0].FD = 12345
	snap.Entries[0].Mask = 0
	again := g.Snapshot()
	if len(again.Entries) != 3 {
		t.Fatalf("second Snapshot entries = %d, want 3", len(again.Entries))
	}
	if again.Entries[0].FD != 30 || again.Entries[0].Mask != impl.InterestIn {
		t.Fatalf("snapshot aliases live table: first entry = %+v, want fd 30 mask IN", again.Entries[0])
	}
}

func TestRemoveIsIdempotentForStaleAndDuplicateTickets(t *testing.T) {
	g := newGate(t)
	first := mustRegister(t, g, 10, impl.InterestIn)
	removed, err := g.Remove(first)
	if err != nil {
		t.Fatalf("Remove(first) failed: %v", err)
	}
	if !removed {
		t.Fatal("Remove(first) = false, want true")
	}
	removed, err = g.Remove(first)
	if err != nil {
		t.Fatalf("duplicate Remove(first) failed: %v", err)
	}
	if removed {
		t.Fatal("duplicate Remove(first) = true, want false")
	}
	removed, err = g.Remove(impl.Ticket{Epoch: first.Epoch, Slot: first.Slot, Generation: first.Generation, FD: first.FD})
	if err != nil || removed {
		t.Fatalf("stale Remove = (%v, %v), want (false, nil)", removed, err)
	}
	if st := g.Stats(); st.Removed != 1 || st.DuplicateRemovals != 2 || st.Active != 0 {
		t.Fatalf("Stats = %+v, want 1 removed, 2 duplicate removals, 0 active", st)
	}

	other := newGate(t)
	old := mustRegister(t, other, 20, impl.InterestIn)
	fresh := mustUpdateMask(t, other, old, impl.InterestIn|impl.InterestOut)
	removed, err = other.Remove(old)
	if err != nil {
		t.Fatalf("Remove(stale generation) failed: %v", err)
	}
	if removed {
		t.Fatal("Remove(stale generation) = true, want false")
	}
	d := mustAdmit(t, other, ticketEvent(fresh, impl.InterestOut, 1))
	if d.Verdict != impl.VerdictAllow || d.Delivered != impl.InterestOut {
		t.Fatalf("newer generation after stale remove = %+v, want allow with OUT", d)
	}
	removed, err = other.Remove(fresh)
	if err != nil || !removed {
		t.Fatalf("Remove(fresh) = (%v, %v), want (true, nil)", removed, err)
	}
	d = mustAdmit(t, other, ticketEvent(fresh, impl.InterestOut, 2))
	if d.Verdict != impl.VerdictStale {
		t.Fatalf("removed generation = %+v, want stale", d)
	}
}
