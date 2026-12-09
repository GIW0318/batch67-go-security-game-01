package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

// errNotImplemented is returned by every skeleton method until the fixed file
// table and credential personality gate described by the method comments is
// implemented.
var errNotImplemented = errors.New("not implemented")

// Errors reported while binding personalities, registering fixed file slots
// and draining completion events.
var (
	ErrInvalidConfig       = errors.New("invalid gate configuration")
	ErrInvalidRequest      = errors.New("invalid fixed file request")
	ErrInvalidSlot         = errors.New("invalid fixed file slot")
	ErrSlotBusy            = errors.New("fixed file slot already registered")
	ErrSlotNotFound        = errors.New("fixed file slot not found")
	ErrStaleGeneration     = errors.New("stale slot generation")
	ErrFDEpochMismatch     = errors.New("fd epoch mismatch")
	ErrPersonalityNotFound = errors.New("personality not found")
	ErrPersonalityBusy     = errors.New("personality already bound")
	ErrPersonalityRevoked  = errors.New("personality revoked")
	ErrCredentialMismatch  = errors.New("credential mismatch")
	ErrSlotBudget          = errors.New("fixed file slot budget exhausted")
	ErrCQEBackpressure     = errors.New("completion queue quota reached")
	ErrRingClosed          = errors.New("ring already torn down")
	ErrBadSnapshot         = errors.New("malformed fixed file snapshot")
)

// Completion event operations recorded in the completion queue.
const (
	OpRegister   = "register"
	OpUpdate     = "update"
	OpUnregister = "unregister"
	OpTeardown   = "teardown"
)

// Completion event results and failure codes.
const (
	CQEResultOK         = "ok"
	CQEResultFailed     = "failed"
	CQECodeRingClosed   = "ring_closed"
	CQECodeSlotReplaced = "slot_replaced"
)

// GateConfig bounds the fixed file table, the pending completion queue and one
// registration batch. MaxSlots is clipped to the hard ceiling of 1024.
type GateConfig struct {
	MaxSlots int
	MaxCQEs  int
	MaxBatch int
}

// PersonalitySpec describes one credential personality the caller wants to
// bind to the fixed file table.
type PersonalitySpec struct {
	ID                   string
	CredentialGeneration uint64
	Token                string
}

// Personality is the observable state of one credential personality. Slots is
// the number of active fixed file slots currently bound to it.
type Personality struct {
	ID                   string
	CredentialGeneration uint64
	Active               bool
	Slots                int
}

// Credential is the authorization tag presented by every table mutation. All
// three fields must match an active personality or the mutation is rejected.
type Credential struct {
	PersonalityID string
	Generation    uint64
	Token         string
}

// RegisterRequest registers one fixed file slot. FDEpoch identifies the
// generation of the file descriptor number and must advance whenever a slot is
// reused, because the kernel can recycle fd numbers.
type RegisterRequest struct {
	Slot       int
	FD         int
	FDEpoch    uint64
	Credential Credential
}

// UpdateRequest replaces the binding of an active slot. SlotGeneration must
// match the current generation and FDEpoch must be strictly greater than the
// current one; a successful update advances both generations.
type UpdateRequest struct {
	Slot           int
	SlotGeneration uint64
	FD             int
	FDEpoch        uint64
	Credential     Credential
}

// UnregisterRequest releases one active slot. SlotGeneration and the
// credential must match the binding recorded for that slot.
type UnregisterRequest struct {
	Slot           int
	SlotGeneration uint64
	Credential     Credential
}

// FixedFile is one slot binding in the fixed file table. SlotGeneration is the
// table generation of the binding while FDEpoch is the generation of the fd
// number captured at registration time.
type FixedFile struct {
	Slot           int
	FD             int
	FDEpoch        uint64
	SlotGeneration uint64
	PersonalityID  string
	Active         bool
}

// CQE is one completion event. Seq is a strictly increasing queue watermark;
// SlotGeneration and FDEpoch identify the binding the event refers to.
type CQE struct {
	Seq            uint64
	Slot           int
	SlotGeneration uint64
	FDEpoch        uint64
	Op             string
	Result         string
	Code           string
}

// TeardownReport summarizes one ring teardown pass.
type TeardownReport struct {
	Closed      bool
	Invalidated int
	Emitted     int
}

// GateStats reports the counters of one fixed file gate.
type GateStats struct {
	TableEpoch    uint64
	Registered    int
	Updated       int
	Unregistered  int
	Rejected      int
	CQEEmitted    uint64
	CQEPending    int
	ActiveSlots   int
	Personalities int
}

// FixedFileGate is a versioned fixed file table guarded by credential
// personalities. Every successful table mutation advances TableEpoch exactly
// once and appends one completion event; failed mutations change no table
// state and append no event.
type FixedFileGate struct {
	cfg           GateConfig
	mu            sync.Mutex
	closed        bool
	tableEpoch    uint64
	nextSeq       uint64
	slots         map[int]*slotEntry
	slotOrder     []int
	personalities map[string]*personalityEntry
	cqes          []CQE
	stats         GateStats
}

// slotEntry is the internal record of one fixed file slot. lastFDEpoch is the
// high-water mark that makes fd reuse visible.
type slotEntry struct {
	file         FixedFile
	lastFDEpoch  uint64
	registeredAt int
}

// personalityEntry is the internal record of one credential personality.
type personalityEntry struct {
	personality Personality
	token       string
}

// NewFixedFileGate builds an empty gate. MaxSlots is clipped to 1024, MaxCQEs
// defaults to 1024 and MaxBatch defaults to 64 when left unset.
func NewFixedFileGate(cfg GateConfig) *FixedFileGate {
	if cfg.MaxSlots <= 0 {
		cfg.MaxSlots = 1024
	}
	if cfg.MaxSlots > 1024 {
		cfg.MaxSlots = 1024
	}
	if cfg.MaxCQEs <= 0 {
		cfg.MaxCQEs = 1024
	}
	if cfg.MaxBatch <= 0 {
		cfg.MaxBatch = 64
	}
	return &FixedFileGate{
		cfg:           cfg,
		slots:         make(map[int]*slotEntry),
		personalities: make(map[string]*personalityEntry),
	}
}

// Config returns the bounds the gate was built with.
func (g *FixedFileGate) Config() GateConfig {
	return g.cfg
}

// ---------------------------------------------------------------------------
// FixedFileGate implementation
// ---------------------------------------------------------------------------

// authorizeCredentialLocked validates the three-factor credential against the
// personality table. The caller must hold g.mu. A missing identity, a revoked
// personality or any generation/token mismatch is rejected.
func (g *FixedFileGate) authorizeCredentialLocked(credential Credential) (*personalityEntry, error) {
	personality, ok := g.personalities[credential.PersonalityID]
	if !ok {
		return nil, ErrPersonalityNotFound
	}
	if !personality.personality.Active {
		return nil, ErrPersonalityRevoked
	}
	if credential.Generation != personality.personality.CredentialGeneration ||
		credential.Token != personality.token {
		return nil, ErrCredentialMismatch
	}
	return personality, nil
}

// appendCQELocked enqueues one completion event with the next contiguous
// sequence number. The caller must hold g.mu.
func (g *FixedFileGate) appendCQELocked(slot int, slotGeneration, fdEpoch uint64, op, result, code string) CQE {
	g.nextSeq++
	cqe := CQE{
		Seq:            g.nextSeq,
		Slot:           slot,
		SlotGeneration: slotGeneration,
		FDEpoch:        fdEpoch,
		Op:             op,
		Result:         result,
		Code:           code,
	}
	g.cqes = append(g.cqes, cqe)
	return cqe
}

// removeSlotOrderLocked drops one slot from the active registration order
// while preserving the relative order of the remaining slots.
func (g *FixedFileGate) removeSlotOrderLocked(slot int) {
	for index, candidate := range g.slotOrder {
		if candidate == slot {
			g.slotOrder = append(g.slotOrder[:index], g.slotOrder[index+1:]...)
			return
		}
	}
}

// BindPersonality binds one credential personality. A duplicate identifier
// with an active personality is rejected; re-binding a revoked identifier is
// only allowed with a strictly greater credential generation. Once the ring is
// torn down the gate rejects new bindings.
func (g *FixedFileGate) BindPersonality(spec PersonalitySpec) (Personality, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		g.stats.Rejected++
		return Personality{}, ErrRingClosed
	}
	if spec.ID == "" || spec.CredentialGeneration == 0 || spec.Token == "" {
		g.stats.Rejected++
		return Personality{}, ErrInvalidRequest
	}

	if existing, ok := g.personalities[spec.ID]; ok {
		if existing.personality.Active {
			g.stats.Rejected++
			return Personality{}, ErrPersonalityBusy
		}
		if spec.CredentialGeneration <= existing.personality.CredentialGeneration {
			g.stats.Rejected++
			return Personality{}, ErrStaleGeneration
		}
		existing.personality.CredentialGeneration = spec.CredentialGeneration
		existing.personality.Active = true
		existing.token = spec.Token
		return existing.personality, nil
	}

	entry := &personalityEntry{
		personality: Personality{
			ID:                   spec.ID,
			CredentialGeneration: spec.CredentialGeneration,
			Active:               true,
		},
		token: spec.Token,
	}
	g.personalities[spec.ID] = entry
	return entry.personality, nil
}

// RevokePersonality revokes one personality at the stated generation. The
// generation must match the current one; older generations cannot revoke a
// newer personality. A revoked personality stays known, so credentials
// presented for it fail as revoked rather than missing.
func (g *FixedFileGate) RevokePersonality(id string, generation uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		g.stats.Rejected++
		return ErrRingClosed
	}
	personality, ok := g.personalities[id]
	if !ok {
		g.stats.Rejected++
		return ErrPersonalityNotFound
	}
	if generation != personality.personality.CredentialGeneration {
		g.stats.Rejected++
		return ErrStaleGeneration
	}
	personality.personality.Active = false
	return nil
}

// Personalities returns all known personalities in a deterministic order.
func (g *FixedFileGate) Personalities() []Personality {
	g.mu.Lock()
	defer g.mu.Unlock()

	ids := make([]string, 0, len(g.personalities))
	for id := range g.personalities {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	personalities := make([]Personality, 0, len(ids))
	for _, id := range ids {
		personalities = append(personalities, g.personalities[id].personality)
	}
	return personalities
}

// RegisterSlot binds one fd number to one slot. The slot must be free, the
// credential must match an active personality, and the fd epoch must exceed
// the slot's previous high-water mark. A registration that would exceed the
// pending CQE quota is rejected, and no mutation is accepted after teardown.
func (g *FixedFileGate) RegisterSlot(req RegisterRequest) (FixedFile, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		g.stats.Rejected++
		return FixedFile{}, ErrRingClosed
	}
	if req.Slot < 0 {
		g.stats.Rejected++
		return FixedFile{}, ErrInvalidSlot
	}
	if req.Slot >= g.cfg.MaxSlots {
		g.stats.Rejected++
		return FixedFile{}, ErrSlotBudget
	}
	if req.FD <= 0 || req.FDEpoch == 0 {
		g.stats.Rejected++
		return FixedFile{}, ErrInvalidRequest
	}
	if _, err := g.authorizeCredentialLocked(req.Credential); err != nil {
		g.stats.Rejected++
		return FixedFile{}, err
	}

	entry, exists := g.slots[req.Slot]
	if exists && entry.file.Active {
		g.stats.Rejected++
		return FixedFile{}, ErrSlotBusy
	}
	if exists && req.FDEpoch <= entry.lastFDEpoch {
		g.stats.Rejected++
		return FixedFile{}, ErrFDEpochMismatch
	}
	if len(g.cqes) >= g.cfg.MaxCQEs {
		g.stats.Rejected++
		return FixedFile{}, ErrCQEBackpressure
	}

	slotGeneration := uint64(1)
	if exists {
		slotGeneration = entry.file.SlotGeneration + 1
	}
	file := FixedFile{
		Slot:           req.Slot,
		FD:             req.FD,
		FDEpoch:        req.FDEpoch,
		SlotGeneration: slotGeneration,
		PersonalityID:  req.Credential.PersonalityID,
		Active:         true,
	}

	if exists {
		entry.file = file
		entry.lastFDEpoch = req.FDEpoch
		entry.registeredAt = len(g.slotOrder)
	} else {
		g.slots[req.Slot] = &slotEntry{
			file:         file,
			lastFDEpoch:  req.FDEpoch,
			registeredAt: len(g.slotOrder),
		}
	}
	g.slotOrder = append(g.slotOrder, req.Slot)
	g.personalities[req.Credential.PersonalityID].personality.Slots++

	g.tableEpoch++
	g.stats.Registered++
	g.appendCQELocked(req.Slot, slotGeneration, req.FDEpoch, OpRegister, CQEResultOK, "")
	return file, nil
}

// UpdateSlot replaces the fd binding of an active slot, advancing both the
// slot generation and the fd epoch. Only the personality currently bound to
// the slot may update it; a credential issued for another personality is
// rejected. A stale slot generation or a fd epoch that does not advance is
// rejected.
func (g *FixedFileGate) UpdateSlot(req UpdateRequest) (FixedFile, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		g.stats.Rejected++
		return FixedFile{}, ErrRingClosed
	}
	if req.Slot < 0 {
		g.stats.Rejected++
		return FixedFile{}, ErrInvalidSlot
	}
	if req.FD <= 0 || req.FDEpoch == 0 {
		g.stats.Rejected++
		return FixedFile{}, ErrInvalidRequest
	}

	entry, exists := g.slots[req.Slot]
	if !exists || !entry.file.Active {
		g.stats.Rejected++
		return FixedFile{}, ErrSlotNotFound
	}
	if _, err := g.authorizeCredentialLocked(req.Credential); err != nil {
		g.stats.Rejected++
		return FixedFile{}, err
	}
	if req.Credential.PersonalityID != entry.file.PersonalityID {
		g.stats.Rejected++
		return FixedFile{}, ErrCredentialMismatch
	}
	if req.SlotGeneration != entry.file.SlotGeneration {
		g.stats.Rejected++
		return FixedFile{}, ErrStaleGeneration
	}
	if req.FDEpoch <= entry.lastFDEpoch {
		g.stats.Rejected++
		return FixedFile{}, ErrFDEpochMismatch
	}
	if len(g.cqes) >= g.cfg.MaxCQEs {
		g.stats.Rejected++
		return FixedFile{}, ErrCQEBackpressure
	}

	slotGeneration := entry.file.SlotGeneration + 1
	entry.file.FD = req.FD
	entry.file.FDEpoch = req.FDEpoch
	entry.file.SlotGeneration = slotGeneration
	entry.file.PersonalityID = req.Credential.PersonalityID
	entry.file.Active = true
	entry.lastFDEpoch = req.FDEpoch

	g.tableEpoch++
	g.stats.Updated++
	g.appendCQELocked(req.Slot, slotGeneration, req.FDEpoch, OpUpdate, CQEResultOK, "")
	return entry.file, nil
}

// UnregisterSlot releases one active slot after checking its generation and
// credential. The slot generation high-water mark is retained for reuse.
func (g *FixedFileGate) UnregisterSlot(req UnregisterRequest) (FixedFile, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		g.stats.Rejected++
		return FixedFile{}, ErrRingClosed
	}
	if req.Slot < 0 {
		g.stats.Rejected++
		return FixedFile{}, ErrInvalidSlot
	}

	entry, exists := g.slots[req.Slot]
	if !exists || !entry.file.Active {
		g.stats.Rejected++
		return FixedFile{}, ErrSlotNotFound
	}
	if _, err := g.authorizeCredentialLocked(req.Credential); err != nil {
		g.stats.Rejected++
		return FixedFile{}, err
	}
	if req.Credential.PersonalityID != entry.file.PersonalityID {
		g.stats.Rejected++
		return FixedFile{}, ErrCredentialMismatch
	}
	if req.SlotGeneration != entry.file.SlotGeneration {
		g.stats.Rejected++
		return FixedFile{}, ErrStaleGeneration
	}
	if len(g.cqes) >= g.cfg.MaxCQEs {
		g.stats.Rejected++
		return FixedFile{}, ErrCQEBackpressure
	}

	released := entry.file
	released.Active = false
	entry.file.Active = false

	g.removeSlotOrderLocked(req.Slot)
	if owner := g.personalities[entry.file.PersonalityID]; owner != nil && owner.personality.Slots > 0 {
		owner.personality.Slots--
	}

	g.tableEpoch++
	g.stats.Unregistered++
	g.appendCQELocked(req.Slot, released.SlotGeneration, released.FDEpoch, OpUnregister, CQEResultOK, "")
	return released, nil
}

// LookupSlot resolves one slot only when the slot generation and the fd epoch
// both match the current binding.
func (g *FixedFileGate) LookupSlot(slot int, slotGeneration, fdEpoch uint64) (FixedFile, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return FixedFile{}, ErrRingClosed
	}
	entry, exists := g.slots[slot]
	if !exists || !entry.file.Active {
		return FixedFile{}, ErrSlotNotFound
	}
	if slotGeneration != entry.file.SlotGeneration {
		return FixedFile{}, ErrStaleGeneration
	}
	if fdEpoch != entry.file.FDEpoch {
		return FixedFile{}, ErrFDEpochMismatch
	}
	return entry.file, nil
}

// Slots returns the active slot bindings in registration order.
func (g *FixedFileGate) Slots() []FixedFile {
	g.mu.Lock()
	defer g.mu.Unlock()

	slots := make([]FixedFile, 0, len(g.slotOrder))
	for _, slot := range g.slotOrder {
		entry := g.slots[slot]
		if entry != nil && entry.file.Active {
			slots = append(slots, entry.file)
		}
	}
	return slots
}

// DrainCQEs removes and returns up to max completion events in linearization
// order. A non-positive max is rejected rather than treated as drain-all.
func (g *FixedFileGate) DrainCQEs(max int) ([]CQE, error) {
	if max <= 0 {
		return nil, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	limit := max
	if limit > len(g.cqes) {
		limit = len(g.cqes)
	}
	drained := make([]CQE, 0, limit)
	drained = append(drained, g.cqes[:limit]...)
	remaining := make([]CQE, 0, len(g.cqes)-limit)
	remaining = append(remaining, g.cqes[limit:]...)
	g.cqes = remaining
	g.stats.CQEEmitted += uint64(limit)
	return drained, nil
}

// PendingCQEs returns the number of completion events waiting to be drained.
func (g *FixedFileGate) PendingCQEs() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.cqes)
}

// Teardown stops accepting table mutations, emits one failure completion event
// for every active slot in registration order, and then invalidates the table.
// Already queued completion events remain drainable; a second teardown is
// rejected.
func (g *FixedFileGate) Teardown() (TeardownReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		g.stats.Rejected++
		return TeardownReport{}, ErrRingClosed
	}

	// The linearization point: from this moment on no mutation is accepted.
	g.closed = true

	order := make([]int, len(g.slotOrder))
	copy(order, g.slotOrder)

	invalidated := 0
	for _, slot := range order {
		entry := g.slots[slot]
		if entry == nil || !entry.file.Active {
			continue
		}
		g.appendCQELocked(slot, entry.file.SlotGeneration, entry.file.FDEpoch,
			OpTeardown, CQEResultFailed, CQECodeRingClosed)
		entry.file.Active = false
		if owner := g.personalities[entry.file.PersonalityID]; owner != nil && owner.personality.Slots > 0 {
			owner.personality.Slots--
		}
		invalidated++
	}
	g.slotOrder = nil

	return TeardownReport{Closed: true, Invalidated: invalidated, Emitted: invalidated}, nil
}

// Stats reports the counters of the gate.
func (g *FixedFileGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := g.stats
	stats.TableEpoch = g.tableEpoch
	stats.CQEPending = len(g.cqes)
	stats.Personalities = len(g.personalities)
	activeSlots := 0
	for _, entry := range g.slots {
		if entry.file.Active {
			activeSlots++
		}
	}
	stats.ActiveSlots = activeSlots
	return stats
}

// TableEpoch returns the version of the fixed file table. It advances exactly
// once per successful mutation and never advances on a rejected mutation.
func (g *FixedFileGate) TableEpoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tableEpoch
}

// ---------------------------------------------------------------------------
// Atomic snapshot codec
//
// The frame is magic + version + length-free payload + CRC32 over the whole
// preceding frame. Every state field is encoded with bounded readers so a
// truncated or flipped snapshot fails validation before any gate state is
// touched.
// ---------------------------------------------------------------------------

const (
	snapshotMagic   = "FFGT"
	snapshotVersion = uint16(1)

	snapshotMaxPersonalities = 1_000_000
	snapshotMaxSlots         = 1_024
	snapshotMaxCQEs          = 5_000_000
	snapshotMaxStringLen     = 1 << 20
)

type snapshotPersonality struct {
	id      string
	gen     uint64
	token   string
	active  bool
	slotCnt int
}

type snapshotSlot struct {
	slot        int64
	fd          int64
	fdEpoch     uint64
	slotGen     uint64
	personality string
	active      bool
	lastFDEpoch uint64
}

type snapshotState struct {
	closed        bool
	tableEpoch    uint64
	nextSeq       uint64
	registered    uint64
	updated       uint64
	unregistered  uint64
	rejected      uint64
	cqeEmitted    uint64
	personalities []snapshotPersonality
	slots         []snapshotSlot
	slotOrder     []int64
	cqes          []CQE
}

type snapshotEncoder struct {
	buffer []byte
}

func (e *snapshotEncoder) u8(value uint8) {
	e.buffer = append(e.buffer, value)
}

func (e *snapshotEncoder) u16(value uint16) {
	var encoded [2]byte
	binary.LittleEndian.PutUint16(encoded[:], value)
	e.buffer = append(e.buffer, encoded[:]...)
}

func (e *snapshotEncoder) u32(value uint32) {
	var encoded [4]byte
	binary.LittleEndian.PutUint32(encoded[:], value)
	e.buffer = append(e.buffer, encoded[:]...)
}

func (e *snapshotEncoder) u64(value uint64) {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], value)
	e.buffer = append(e.buffer, encoded[:]...)
}

func (e *snapshotEncoder) i64(value int64) {
	e.u64(uint64(value))
}

func (e *snapshotEncoder) boolean(value bool) {
	if value {
		e.u8(1)
	} else {
		e.u8(0)
	}
}

func (e *snapshotEncoder) str(value string) {
	e.u32(uint32(len(value)))
	e.buffer = append(e.buffer, value...)
}

func encodeSnapshotPayload(state *snapshotState) []byte {
	encoder := &snapshotEncoder{}

	encoder.boolean(state.closed)
	encoder.u64(state.tableEpoch)
	encoder.u64(state.nextSeq)
	encoder.u64(state.registered)
	encoder.u64(state.updated)
	encoder.u64(state.unregistered)
	encoder.u64(state.rejected)
	encoder.u64(state.cqeEmitted)

	encoder.u32(uint32(len(state.personalities)))
	for _, personality := range state.personalities {
		encoder.str(personality.id)
		encoder.u64(personality.gen)
		encoder.str(personality.token)
		encoder.boolean(personality.active)
		encoder.u32(uint32(personality.slotCnt))
	}

	encoder.u32(uint32(len(state.slots)))
	for _, slot := range state.slots {
		encoder.i64(slot.slot)
		encoder.i64(slot.fd)
		encoder.u64(slot.fdEpoch)
		encoder.u64(slot.slotGen)
		encoder.str(slot.personality)
		encoder.boolean(slot.active)
		encoder.u64(slot.lastFDEpoch)
	}

	encoder.u32(uint32(len(state.slotOrder)))
	for _, slot := range state.slotOrder {
		encoder.i64(slot)
	}

	encoder.u32(uint32(len(state.cqes)))
	for _, cqe := range state.cqes {
		encoder.u64(cqe.Seq)
		encoder.i64(int64(cqe.Slot))
		encoder.u64(cqe.SlotGeneration)
		encoder.u64(cqe.FDEpoch)
		encoder.str(cqe.Op)
		encoder.str(cqe.Result)
		encoder.str(cqe.Code)
	}

	return encoder.buffer
}

func encodeSnapshot(state *snapshotState) []byte {
	payload := encodeSnapshotPayload(state)
	frame := make([]byte, 0, len(snapshotMagic)+2+len(payload)+4)
	frame = append(frame, snapshotMagic...)

	var version [2]byte
	binary.LittleEndian.PutUint16(version[:], snapshotVersion)
	frame = append(frame, version[:]...)
	frame = append(frame, payload...)

	var checksum [4]byte
	binary.LittleEndian.PutUint32(checksum[:], crc32.ChecksumIEEE(frame))
	frame = append(frame, checksum[:]...)
	return frame
}

type snapshotDecoder struct {
	buffer []byte
	offset int
	err    error
}

func (d *snapshotDecoder) read(length int) []byte {
	if d.err != nil {
		return nil
	}
	if length < 0 || d.offset+length > len(d.buffer) {
		d.err = ErrBadSnapshot
		return nil
	}
	chunk := d.buffer[d.offset : d.offset+length]
	d.offset += length
	return chunk
}

func (d *snapshotDecoder) u8() uint8 {
	chunk := d.read(1)
	if d.err != nil {
		return 0
	}
	return chunk[0]
}

func (d *snapshotDecoder) u16() uint16 {
	chunk := d.read(2)
	if d.err != nil {
		return 0
	}
	return binary.LittleEndian.Uint16(chunk)
}

func (d *snapshotDecoder) u32() uint32 {
	chunk := d.read(4)
	if d.err != nil {
		return 0
	}
	return binary.LittleEndian.Uint32(chunk)
}

func (d *snapshotDecoder) u64() uint64 {
	chunk := d.read(8)
	if d.err != nil {
		return 0
	}
	return binary.LittleEndian.Uint64(chunk)
}

func (d *snapshotDecoder) i64() int64 {
	return int64(d.u64())
}

func (d *snapshotDecoder) boolean() bool {
	return d.u8() == 1
}

func (d *snapshotDecoder) str() string {
	length := int(d.u32())
	if d.err != nil {
		return ""
	}
	if length > snapshotMaxStringLen {
		d.err = ErrBadSnapshot
		return ""
	}
	chunk := d.read(length)
	if d.err != nil {
		return ""
	}
	return string(chunk)
}

func (d *snapshotDecoder) fullyConsumed() bool {
	return d.err == nil && d.offset == len(d.buffer)
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	headerLen := len(snapshotMagic) + 2 + 4
	if len(data) < headerLen {
		return nil, ErrBadSnapshot
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	if binary.LittleEndian.Uint16(data[len(snapshotMagic):]) != snapshotVersion {
		return nil, ErrBadSnapshot
	}

	checksumOffset := len(data) - 4
	storedChecksum := binary.LittleEndian.Uint32(data[checksumOffset:])
	if crc32.ChecksumIEEE(data[:checksumOffset]) != storedChecksum {
		return nil, ErrBadSnapshot
	}

	payload := data[len(snapshotMagic)+2 : checksumOffset]
	decoder := &snapshotDecoder{buffer: payload}
	state := &snapshotState{}

	state.closed = decoder.boolean()
	state.tableEpoch = decoder.u64()
	state.nextSeq = decoder.u64()
	state.registered = decoder.u64()
	state.updated = decoder.u64()
	state.unregistered = decoder.u64()
	state.rejected = decoder.u64()
	state.cqeEmitted = decoder.u64()

	personalityCount := int(decoder.u32())
	if decoder.err != nil || personalityCount < 0 || personalityCount > snapshotMaxPersonalities {
		return nil, ErrBadSnapshot
	}
	state.personalities = make([]snapshotPersonality, 0, personalityCount)
	knownPersonalities := make(map[string]bool, personalityCount)
	for i := 0; i < personalityCount; i++ {
		personality := snapshotPersonality{
			id:      decoder.str(),
			gen:     decoder.u64(),
			token:   decoder.str(),
			active:  decoder.boolean(),
			slotCnt: int(decoder.u32()),
		}
		if decoder.err != nil {
			return nil, ErrBadSnapshot
		}
		if personality.id == "" || personality.gen == 0 || personality.token == "" ||
			personality.slotCnt < 0 || knownPersonalities[personality.id] {
			return nil, ErrBadSnapshot
		}
		knownPersonalities[personality.id] = true
		state.personalities = append(state.personalities, personality)
	}

	slotCount := int(decoder.u32())
	if decoder.err != nil || slotCount < 0 || slotCount > snapshotMaxSlots {
		return nil, ErrBadSnapshot
	}
	state.slots = make([]snapshotSlot, 0, slotCount)
	knownSlots := make(map[int]bool, slotCount)
	activeSlots := make(map[int]bool, slotCount)
	for i := 0; i < slotCount; i++ {
		slot := snapshotSlot{
			slot:        decoder.i64(),
			fd:          decoder.i64(),
			fdEpoch:     decoder.u64(),
			slotGen:     decoder.u64(),
			personality: decoder.str(),
			active:      decoder.boolean(),
			lastFDEpoch: decoder.u64(),
		}
		if decoder.err != nil {
			return nil, ErrBadSnapshot
		}
		slotIndex := int(slot.slot)
		if slot.slot < 0 || slot.slot > snapshotMaxSlots || slot.fd <= 0 ||
			slot.fdEpoch == 0 || slot.slotGen == 0 || slot.lastFDEpoch == 0 ||
			slot.personality == "" || !knownPersonalities[slot.personality] ||
			knownSlots[slotIndex] {
			return nil, ErrBadSnapshot
		}
		knownSlots[slotIndex] = true
		if slot.active {
			activeSlots[slotIndex] = true
		}
		state.slots = append(state.slots, slot)
	}

	orderCount := int(decoder.u32())
	if decoder.err != nil || orderCount < 0 || orderCount > slotCount {
		return nil, ErrBadSnapshot
	}
	state.slotOrder = make([]int64, 0, orderCount)
	orderSeen := make(map[int]bool, orderCount)
	for i := 0; i < orderCount; i++ {
		slot := decoder.i64()
		if decoder.err != nil {
			return nil, ErrBadSnapshot
		}
		slotIndex := int(slot)
		if slot < 0 || slot > snapshotMaxSlots || !knownSlots[slotIndex] ||
			!activeSlots[slotIndex] || orderSeen[slotIndex] {
			return nil, ErrBadSnapshot
		}
		orderSeen[slotIndex] = true
		state.slotOrder = append(state.slotOrder, slot)
	}
	if len(orderSeen) != len(activeSlots) {
		return nil, ErrBadSnapshot
	}

	cqeCount := int(decoder.u32())
	if decoder.err != nil || cqeCount < 0 || cqeCount > snapshotMaxCQEs {
		return nil, ErrBadSnapshot
	}
	state.cqes = make([]CQE, 0, cqeCount)
	var previousSeq uint64
	for i := 0; i < cqeCount; i++ {
		cqe := CQE{
			Seq:            decoder.u64(),
			Slot:           int(decoder.i64()),
			SlotGeneration: decoder.u64(),
			FDEpoch:        decoder.u64(),
			Op:             decoder.str(),
			Result:         decoder.str(),
			Code:           decoder.str(),
		}
		if decoder.err != nil {
			return nil, ErrBadSnapshot
		}
		if cqe.Seq == 0 || cqe.Seq <= previousSeq || cqe.Seq > state.nextSeq ||
			cqe.Slot < 0 || !knownSlots[cqe.Slot] || cqe.SlotGeneration == 0 || cqe.FDEpoch == 0 {
			return nil, ErrBadSnapshot
		}
		previousSeq = cqe.Seq
		switch cqe.Op {
		case OpRegister, OpUpdate, OpUnregister:
			if cqe.Result != CQEResultOK || cqe.Code != "" {
				return nil, ErrBadSnapshot
			}
		case OpTeardown:
			if cqe.Result != CQEResultFailed || cqe.Code != CQECodeRingClosed {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}
		state.cqes = append(state.cqes, cqe)
	}

	if !decoder.fullyConsumed() {
		return nil, ErrBadSnapshot
	}
	if state.tableEpoch != state.registered+state.updated+state.unregistered {
		return nil, ErrBadSnapshot
	}
	if state.cqeEmitted+uint64(len(state.cqes)) != state.nextSeq {
		return nil, ErrBadSnapshot
	}

	activeCounts := make(map[string]int, len(state.personalities))
	for _, slot := range state.slots {
		if slot.active {
			activeCounts[slot.personality]++
		}
	}
	for _, personality := range state.personalities {
		if personality.slotCnt != activeCounts[personality.id] {
			return nil, ErrBadSnapshot
		}
	}

	return state, nil
}

// Snapshot exports personalities, slot bindings, generation high-water marks,
// pending completion events, the completion sequence watermark and counters
// after validating the whole state.
func (g *FixedFileGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state := &snapshotState{
		closed:        g.closed,
		tableEpoch:    g.tableEpoch,
		nextSeq:       g.nextSeq,
		registered:    uint64(g.stats.Registered),
		updated:       uint64(g.stats.Updated),
		unregistered:  uint64(g.stats.Unregistered),
		rejected:      uint64(g.stats.Rejected),
		cqeEmitted:    g.stats.CQEEmitted,
		personalities: make([]snapshotPersonality, 0, len(g.personalities)),
		slots:         make([]snapshotSlot, 0, len(g.slots)),
		slotOrder:     make([]int64, 0, len(g.slotOrder)),
		cqes:          append([]CQE(nil), g.cqes...),
	}

	personalityIDs := make([]string, 0, len(g.personalities))
	for id := range g.personalities {
		personalityIDs = append(personalityIDs, id)
	}
	sort.Strings(personalityIDs)
	for _, id := range personalityIDs {
		personality := g.personalities[id]
		state.personalities = append(state.personalities, snapshotPersonality{
			id:      id,
			gen:     personality.personality.CredentialGeneration,
			token:   personality.token,
			active:  personality.personality.Active,
			slotCnt: personality.personality.Slots,
		})
	}

	slotKeys := make([]int, 0, len(g.slots))
	for slot := range g.slots {
		slotKeys = append(slotKeys, slot)
	}
	sort.Ints(slotKeys)
	for _, slotKey := range slotKeys {
		entry := g.slots[slotKey]
		state.slots = append(state.slots, snapshotSlot{
			slot:        int64(entry.file.Slot),
			fd:          int64(entry.file.FD),
			fdEpoch:     entry.file.FDEpoch,
			slotGen:     entry.file.SlotGeneration,
			personality: entry.file.PersonalityID,
			active:      entry.file.Active,
			lastFDEpoch: entry.lastFDEpoch,
		})
	}

	for _, slot := range g.slotOrder {
		state.slotOrder = append(state.slotOrder, int64(slot))
	}

	return encodeSnapshot(state), nil
}

// Restore validates a snapshot in full and only then replaces the gate state;
// a malformed snapshot leaves the gate untouched.
func (g *FixedFileGate) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.closed = snapshot.closed
	g.tableEpoch = snapshot.tableEpoch
	g.nextSeq = snapshot.nextSeq
	g.stats = GateStats{
		TableEpoch:   snapshot.tableEpoch,
		Registered:   int(snapshot.registered),
		Updated:      int(snapshot.updated),
		Unregistered: int(snapshot.unregistered),
		Rejected:     int(snapshot.rejected),
		CQEEmitted:   snapshot.cqeEmitted,
	}

	g.personalities = make(map[string]*personalityEntry, len(snapshot.personalities))
	for _, personality := range snapshot.personalities {
		g.personalities[personality.id] = &personalityEntry{
			personality: Personality{
				ID:                   personality.id,
				CredentialGeneration: personality.gen,
				Active:               personality.active,
				Slots:                personality.slotCnt,
			},
			token: personality.token,
		}
	}

	g.slots = make(map[int]*slotEntry, len(snapshot.slots))
	for _, slot := range snapshot.slots {
		g.slots[int(slot.slot)] = &slotEntry{
			file: FixedFile{
				Slot:           int(slot.slot),
				FD:             int(slot.fd),
				FDEpoch:        slot.fdEpoch,
				SlotGeneration: slot.slotGen,
				PersonalityID:  slot.personality,
				Active:         slot.active,
			},
			lastFDEpoch: slot.lastFDEpoch,
		}
	}

	g.slotOrder = make([]int, 0, len(snapshot.slotOrder))
	for _, slot := range snapshot.slotOrder {
		g.slotOrder = append(g.slotOrder, int(slot))
	}

	g.cqes = append([]CQE(nil), snapshot.cqes...)
	return nil
}
