package task

import (
	"errors"
	"sync"
)

// GateTableCapacity is the fixed number of registration slots the gate owns.
const GateTableCapacity = 4096

// InterestMask is the epoll-style interest set carried by a registration.
type InterestMask uint32

const (
	InterestIn InterestMask = 1 << iota
	InterestOut
	InterestErr
	InterestHup
	InterestEdge
	InterestOneShot

	// InterestAll is the union of every supported interest bit.
	InterestAll InterestMask = InterestIn | InterestOut | InterestErr |
		InterestHup | InterestEdge | InterestOneShot
)

// Errors returned by the registration generation gate.
var (
	ErrInvalidFD             = errors.New("invalid file descriptor")
	ErrMaskEmpty             = errors.New("interest mask is empty")
	ErrMaskInvalid           = errors.New("interest mask has unsupported bits")
	ErrDuplicateRegistration = errors.New("file descriptor already registered")
	ErrUnknownRegistration   = errors.New("registration not found")
	ErrStaleRegistration     = errors.New("registration generation is stale")
	ErrTableFull             = errors.New("registration table is full")
	ErrSnapshotInvalid       = errors.New("snapshot is invalid")
)

// Ticket is the event handle handed out for one registration generation.
type Ticket struct {
	Epoch      uint64
	Slot       uint32
	Generation uint32
	FD         int
	Mask       InterestMask
}

// Event is one epoll-style readiness record carrying the handle it was
// produced for; stale handles must never be admitted.
type Event struct {
	Epoch      uint64
	Slot       uint32
	Generation uint32
	FD         int
	Mask       InterestMask
	Seq        uint64
}

// Verdict is the admission outcome for one event.
type Verdict uint8

const (
	// VerdictAllow means the event matched a live registration generation.
	VerdictAllow Verdict = iota
	// VerdictUnknown means the slot or the descriptor binding is unknown.
	VerdictUnknown
	// VerdictStale means the event epoch or slot generation is outdated.
	VerdictStale
	// VerdictMaskMismatch means the event carried bits outside the
	// registered interest set or carried no bits at all.
	VerdictMaskMismatch
)

// Decision is the gate's judgement for one event.
type Decision struct {
	Seq        uint64
	Verdict    Verdict
	Slot       uint32
	Generation uint32
	Delivered  InterestMask
}

// BatchResult is the complete judgement of one event batch taken under a
// single gate stamp.
type BatchResult struct {
	Stamp     uint64
	Allowed   int
	Rejected  int
	Decisions []Decision
}

// SnapshotEntry is one registration slot captured in a snapshot.
type SnapshotEntry struct {
	Slot       uint32
	FD         int
	Generation uint32
	Mask       InterestMask
}

// Snapshot is a detached point-in-time copy of the registration table.
type Snapshot struct {
	Version uint64
	Epoch   uint64
	Entries []SnapshotEntry
}

// GateStats summarises gate activity for audit.
type GateStats struct {
	SlotsUsed         int
	Active            int
	Bindings          int
	StaleRejected     uint64
	MaskRejected      uint64
	Removed           uint64
	DuplicateRemovals uint64
	Restores          uint64
	Rollbacks         uint64
}

// gateSlot is one fixed table entry. A retired slot keeps its last
// generation so events carrying an older handle can be told apart from
// unknown slots when the physical slot is recycled.
type gateSlot struct {
	live       bool
	primaryFD  int
	mask       InterestMask
	generation uint32
	bindings   map[int]struct{}
}

// EpollRegistrationGenerationGate decides which epoll events are still valid
// for the registrations currently held in its fixed-size table.
type EpollRegistrationGenerationGate struct {
	mu        sync.Mutex
	epoch     uint64
	version   uint64
	slots     [GateTableCapacity]gateSlot
	fdToSlot  map[int]uint32
	aliasNext int
	stats     GateStats
}

// NewEpollRegistrationGenerationGate builds an empty gate with a fresh epoch.
func NewEpollRegistrationGenerationGate() *EpollRegistrationGenerationGate {
	return &EpollRegistrationGenerationGate{
		// The live table starts in restore generation 1; every successful
		// restore advances it and invalidates every pre-restore handle.
		epoch:     1,
		fdToSlot:  make(map[int]uint32),
		aliasNext: 1 << 20,
	}
}

// Capacity returns the fixed number of registration slots.
func (g *EpollRegistrationGenerationGate) Capacity() int {
	return GateTableCapacity
}

// Version returns the monotonic state version used as the batch stamp.
func (g *EpollRegistrationGenerationGate) Version() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.version
}

// Epoch returns the restore epoch; every successful restore advances it.
func (g *EpollRegistrationGenerationGate) Epoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

// validInterestMask reports whether m is non-empty and contains only
// supported interest bits.
func validInterestMask(m InterestMask) bool {
	return m != 0 && m&^InterestAll == 0
}

// freeSlotLocked returns the index of a non-live slot, or -1 when the fixed
// table is full. Caller holds g.mu.
func (g *EpollRegistrationGenerationGate) freeSlotLocked() int {
	for i := 0; i < GateTableCapacity; i++ {
		if !g.slots[i].live {
			return i
		}
	}
	return -1
}

// Register binds one descriptor to a fresh registration generation. The
// descriptor check, uniqueness check and slot allocation happen under one
// lock hold, so concurrent registrations of the same fd have exactly one
// winner.
func (g *EpollRegistrationGenerationGate) Register(fd int, mask InterestMask) (Ticket, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if fd <= 0 {
		return Ticket{}, ErrInvalidFD
	}
	if mask == 0 {
		return Ticket{}, ErrMaskEmpty
	}
	if mask&^InterestAll != 0 {
		return Ticket{}, ErrMaskInvalid
	}
	if _, exists := g.fdToSlot[fd]; exists {
		return Ticket{}, ErrDuplicateRegistration
	}

	slotIndex := g.freeSlotLocked()
	if slotIndex < 0 {
		return Ticket{}, ErrTableFull
	}

	slot := &g.slots[slotIndex]
	// A recycled slot continues its monotonic per-slot generation sequence
	// above the retired last generation; a never-used slot starts at 1.
	generation := slot.generation + 1
	slot.live = true
	slot.primaryFD = fd
	slot.mask = mask
	slot.generation = generation
	slot.bindings = map[int]struct{}{fd: {}}
	g.fdToSlot[fd] = uint32(slotIndex)
	g.version++

	return Ticket{
		Epoch:      g.epoch,
		Slot:       uint32(slotIndex),
		Generation: generation,
		FD:         fd,
		Mask:       mask,
	}, nil
}

// Dup binds another descriptor to the registration behind fd. The alias is
// a distinct positive descriptor number sharing the slot, mask and
// generation of the original binding.
func (g *EpollRegistrationGenerationGate) Dup(fd int) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	slotIndex, ok := g.fdToSlot[fd]
	if !ok || !g.slots[slotIndex].live {
		return 0, ErrUnknownRegistration
	}

	alias := 0
	for {
		candidate := g.aliasNext
		g.aliasNext++
		if _, taken := g.fdToSlot[candidate]; !taken {
			alias = candidate
			break
		}
	}

	slot := &g.slots[slotIndex]
	g.fdToSlot[alias] = slotIndex
	slot.bindings[alias] = struct{}{}
	g.version++
	return alias, nil
}

// UpdateMask replaces the interest set atomically and advances the slot
// generation in the same critical section, so snapshots and batch judgements
// never observe a new mask paired with an old generation.
func (g *EpollRegistrationGenerationGate) UpdateMask(t Ticket, mask InterestMask) (Ticket, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if mask == 0 {
		return Ticket{}, ErrMaskEmpty
	}
	if mask&^InterestAll != 0 {
		return Ticket{}, ErrMaskInvalid
	}
	if t.Slot >= GateTableCapacity {
		return Ticket{}, ErrStaleRegistration
	}

	slot := &g.slots[t.Slot]
	if !slot.live || t.Epoch != g.epoch || t.Generation != slot.generation {
		return Ticket{}, ErrStaleRegistration
	}
	if _, bound := slot.bindings[t.FD]; !bound {
		return Ticket{}, ErrStaleRegistration
	}

	slot.mask = mask
	slot.generation++
	g.version++

	return Ticket{
		Epoch:      g.epoch,
		Slot:       t.Slot,
		Generation: slot.generation,
		FD:         t.FD,
		Mask:       mask,
	}, nil
}

// Remove retires the registration behind a current ticket. A stale ticket,
// an already retired slot or a repeated removal is an idempotent no-op that
// only accumulates the duplicate-removal counter; it never touches a newer
// generation occupying the same slot.
func (g *EpollRegistrationGenerationGate) Remove(t Ticket) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if t.Slot >= GateTableCapacity {
		g.stats.DuplicateRemovals++
		return false, nil
	}

	slot := &g.slots[t.Slot]
	if !slot.live || t.Epoch != g.epoch || t.Generation != slot.generation {
		g.stats.DuplicateRemovals++
		return false, nil
	}

	// The ticket is the current generation: retire the whole registration
	// and release every descriptor bound to the slot, aliases included.
	for fd := range slot.bindings {
		delete(g.fdToSlot, fd)
	}
	slot.bindings = nil
	slot.primaryFD = 0
	slot.live = false
	// slot.generation is retained as the last generation for stale judges.

	g.stats.Removed++
	g.version++
	return true, nil
}

// Close releases one descriptor binding. Closing the last binding retires
// the registration; closing an unknown or already closed descriptor is an
// explicit error.
func (g *EpollRegistrationGenerationGate) Close(fd int) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	slotIndex, ok := g.fdToSlot[fd]
	if !ok {
		return ErrUnknownRegistration
	}

	slot := &g.slots[slotIndex]
	delete(g.fdToSlot, fd)
	delete(slot.bindings, fd)

	if len(slot.bindings) == 0 {
		slot.live = false
		slot.primaryFD = 0
		slot.bindings = nil
		// slot.generation is retained for strict stale generation checks.
	} else if slot.primaryFD == fd {
		primary := 0
		for bound := range slot.bindings {
			if primary == 0 || bound < primary {
				primary = bound
			}
		}
		slot.primaryFD = primary
	}

	g.version++
	return nil
}

// Lookup returns the ticket currently bound to fd.
func (g *EpollRegistrationGenerationGate) Lookup(fd int) (Ticket, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	slotIndex, ok := g.fdToSlot[fd]
	if !ok {
		return Ticket{}, false
	}
	slot := &g.slots[slotIndex]
	return Ticket{
		Epoch:      g.epoch,
		Slot:       uint32(slotIndex),
		Generation: slot.generation,
		FD:         fd,
		Mask:       slot.mask,
	}, true
}

// judgeLocked applies the strict adjudication order: restore epoch, slot
// range, live slot and exact slot generation, descriptor-to-slot binding,
// then non-empty subset of the registered interest mask. The caller holds
// g.mu.
func (g *EpollRegistrationGenerationGate) judgeLocked(ev Event) Decision {
	decision := Decision{Seq: ev.Seq, Slot: ev.Slot, Generation: ev.Generation}

	if ev.Epoch != g.epoch {
		decision.Verdict = VerdictStale
		return decision
	}

	if ev.Slot >= GateTableCapacity {
		decision.Verdict = VerdictUnknown
		return decision
	}

	slot := &g.slots[ev.Slot]
	if !slot.live || ev.Generation != slot.generation {
		decision.Verdict = VerdictStale
		return decision
	}

	boundSlot, bound := g.fdToSlot[ev.FD]
	if !bound || boundSlot != ev.Slot {
		decision.Verdict = VerdictUnknown
		return decision
	}

	if ev.Mask == 0 || ev.Mask&^slot.mask != 0 {
		decision.Verdict = VerdictMaskMismatch
		return decision
	}

	decision.Verdict = VerdictAllow
	decision.Delivered = ev.Mask
	return decision
}

// Admit judges a whole event batch under one consistent gate stamp. The
// stamp is the state version at batch start and Admit never advances it, so
// every event in the batch is ruled against the same table state.
func (g *EpollRegistrationGenerationGate) Admit(events []Event) BatchResult {
	g.mu.Lock()
	defer g.mu.Unlock()

	stamp := g.version
	decisions := make([]Decision, len(events))
	allowed := 0
	rejected := 0

	for i, event := range events {
		decision := g.judgeLocked(event)
		decision.Seq = event.Seq
		decisions[i] = decision

		if decision.Verdict == VerdictAllow {
			allowed++
			continue
		}
		rejected++
		switch decision.Verdict {
		case VerdictStale:
			g.stats.StaleRejected++
		case VerdictMaskMismatch:
			g.stats.MaskRejected++
		}
	}

	return BatchResult{
		Stamp:     stamp,
		Allowed:   allowed,
		Rejected:  rejected,
		Decisions: decisions,
	}
}

// Snapshot returns a detached, slot-ordered copy of the registration table.
func (g *EpollRegistrationGenerationGate) Snapshot() Snapshot {
	g.mu.Lock()
	defer g.mu.Unlock()

	entries := make([]SnapshotEntry, 0)
	for slotIndex := 0; slotIndex < GateTableCapacity; slotIndex++ {
		slot := &g.slots[slotIndex]
		if !slot.live {
			continue
		}
		entries = append(entries, SnapshotEntry{
			Slot:       uint32(slotIndex),
			FD:         slot.primaryFD,
			Generation: slot.generation,
			Mask:       slot.mask,
		})
	}

	return Snapshot{
		Version: g.version,
		Epoch:   g.epoch,
		Entries: entries,
	}
}

// Restore validates an entire snapshot before touching the live table. Every
// structural violation rejects the whole snapshot and leaves the table,
// epoch, version and registration counters untouched (only Rollbacks
// advances). A valid restore rebuilds the table, drops runtime aliases and
// advances the restore epoch so every pre-restore handle is stale.
func (g *EpollRegistrationGenerationGate) Restore(snapshot Snapshot) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	seenSlots := make(map[uint32]struct{}, len(snapshot.Entries))
	seenFDs := make(map[int]struct{}, len(snapshot.Entries))

	for _, entry := range snapshot.Entries {
		if entry.Slot >= GateTableCapacity ||
			entry.FD <= 0 ||
			entry.Generation == 0 ||
			!validInterestMask(entry.Mask) {
			g.stats.Rollbacks++
			return ErrSnapshotInvalid
		}
		if _, duplicate := seenSlots[entry.Slot]; duplicate {
			g.stats.Rollbacks++
			return ErrSnapshotInvalid
		}
		if _, duplicate := seenFDs[entry.FD]; duplicate {
			g.stats.Rollbacks++
			return ErrSnapshotInvalid
		}
		seenSlots[entry.Slot] = struct{}{}
		seenFDs[entry.FD] = struct{}{}
	}

	var rebuiltSlots [GateTableCapacity]gateSlot
	rebuiltFDs := make(map[int]uint32, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		rebuiltSlots[entry.Slot] = gateSlot{
			live:       true,
			primaryFD:  entry.FD,
			mask:       entry.Mask,
			generation: entry.Generation,
			bindings:   map[int]struct{}{entry.FD: {}},
		}
		rebuiltFDs[entry.FD] = entry.Slot
	}

	g.slots = rebuiltSlots
	g.fdToSlot = rebuiltFDs
	g.epoch++
	g.version++
	g.stats.Restores++
	return nil
}

// Stats returns the gate counters. Live slot and binding counts are derived
// from the current table so they cannot drift from the adjudicated state.
func (g *EpollRegistrationGenerationGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := g.stats
	for slotIndex := 0; slotIndex < GateTableCapacity; slotIndex++ {
		if g.slots[slotIndex].live {
			stats.SlotsUsed++
			stats.Active++
		}
	}
	stats.Bindings = len(g.fdToSlot)
	return stats
}
