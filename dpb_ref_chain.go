package task

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"sync"
)

// Errors reported while decoding frames, recycling slots and moving the
// reference chain through snapshots.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrSlotsExhausted  = errors.New("no recyclable picture slot")
	ErrWaitingKeyFrame = errors.New("waiting for key frame")
	ErrGapTooLarge     = errors.New("frame number gap exceeds limit")
	ErrDuplicateFrame  = errors.New("duplicate frame number")
	ErrFrameOrder      = errors.New("frame number goes backwards")
	ErrConcealLimit    = errors.New("concealment limit reached")
	ErrSlotNotFound    = errors.New("picture slot not found")
	ErrBadSnapshot     = errors.New("malformed dpb snapshot")
)

const maxFrameNumBits = 16
const maxSnapshotSlots = 1_000_000

const (
	snapshotMagic   = "DPBREF1"
	snapshotVersion = 1
)

// DpbConfig carries the slot count, frame number width and hard limits of the
// decoded picture buffer.
type DpbConfig struct {
	Slots        int
	FrameNumBits uint
	MaxGap       uint64
	MaxConceal   int
}

func (cfg DpbConfig) withDefaults() DpbConfig {
	if cfg.Slots < 0 {
		cfg.Slots = 0
	}
	if cfg.FrameNumBits == 0 || cfg.FrameNumBits > maxFrameNumBits {
		cfg.FrameNumBits = maxFrameNumBits
	}
	if cfg.MaxConceal < 0 {
		cfg.MaxConceal = 0
	}
	return cfg
}

func frameNumberModulus(bits uint) uint64 {
	return uint64(1) << bits
}

func wrapFrameNumber(frameNum uint64, modulus uint64) uint64 {
	return frameNum & (modulus - 1)
}

// FrameSpec is one access unit handed to the chain.
type FrameSpec struct {
	FrameNum uint64
	POC      int
	KeyFrame bool
	Refs     []int
}

// SlotState describes one occupied picture slot.
type SlotState struct {
	Slot          int
	FrameNum      uint64
	POC           int
	Reference     bool
	OutputPending bool
	Decodable     bool
	DependsOn     []int
}

// GapRecord is one inferred run of missing frame numbers.
type GapRecord struct {
	From  uint64
	Count uint64
}

// DecodeReport summarises one Decode call.
type DecodeReport struct {
	FrameNum      uint64
	Slot          int
	POC           int
	Missing       uint64
	Decodable     bool
	ConcealFrames int
	WaitingForKey bool
	Reset         bool
}

// DpbStats reports the decoding history of the chain.
type DpbStats struct {
	Decoded  int
	Dropped  int
	Outputs  int
	Resets   int
	Gaps     int
	Conceals int
}

type dpbSlot struct {
	state SlotState
	used  bool
}

type snapshotSlot struct {
	Index int       `json:"index"`
	State SlotState `json:"state"`
}

type snapshotData struct {
	Version      int            `json:"version"`
	Config       DpbConfig      `json:"config"`
	Cursor       uint64         `json:"cursor"`
	HasCursor    bool           `json:"has_cursor"`
	Waiting      bool           `json:"waiting"`
	ConcealCount int            `json:"conceal_count"`
	Stats        DpbStats       `json:"stats"`
	Slots        []snapshotSlot `json:"slots"`
	Gaps         []GapRecord    `json:"gaps"`
}

// DpbRefChain owns the picture slot table, the reference markings, the frame
// number cursor and the dependency graph.
type DpbRefChain struct {
	cfg       DpbConfig
	mu        sync.Mutex
	slots     []dpbSlot
	cursor    uint64
	hasCursor bool
	waiting   bool
	conceal   int
	stats     DpbStats
	gaps      []GapRecord
}

// NewDpbRefChain builds an empty chain with the given limits.
func NewDpbRefChain(cfg DpbConfig) *DpbRefChain {
	cfg = cfg.withDefaults()
	return &DpbRefChain{
		cfg:   cfg,
		slots: make([]dpbSlot, cfg.Slots),
	}
}

// Config returns the limits the chain was built with.
func (c *DpbRefChain) Config() DpbConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

func cloneInts(values []int) []int {
	if values == nil {
		return nil
	}
	cloned := make([]int, len(values))
	copy(cloned, values)
	return cloned
}

func cloneSlotState(state SlotState) SlotState {
	state.DependsOn = cloneInts(state.DependsOn)
	return state
}

func (c *DpbRefChain) ensureSlotsLocked() {
	if c.cfg.Slots >= 0 && len(c.slots) != c.cfg.Slots {
		c.slots = make([]dpbSlot, c.cfg.Slots)
	}
}

func (c *DpbRefChain) usedSlotCountLocked() int {
	count := 0
	for i := range c.slots {
		if c.slots[i].used {
			count++
		}
	}
	return count
}

func (c *DpbRefChain) clearSlotsLocked() {
	for i := range c.slots {
		c.slots[i] = dpbSlot{}
	}
}

// allocatableSlotLocked returns the lowest slot that is unused or has both
// reference and output markings cleared.
func (c *DpbRefChain) allocatableSlotLocked() int {
	for i := range c.slots {
		slot := &c.slots[i]
		if !slot.used {
			return i
		}
		if !slot.state.Reference && !slot.state.OutputPending {
			return i
		}
	}
	return -1
}

func (c *DpbRefChain) recordGapLocked(from uint64, count uint64) {
	c.gaps = append(c.gaps, GapRecord{From: from, Count: count})
	c.stats.Gaps++
}

func gapStartAfter(cursor uint64, modulus uint64) uint64 {
	return (cursor + 1) & (modulus - 1)
}

// frameTransitionLocked returns the modular forward distance from the last
// accepted frame number to the incoming frame number.
func (c *DpbRefChain) frameTransitionLocked(frameNum uint64, modulus uint64, maxGap uint64) (uint64, error) {
	cursor := c.cursor
	if frameNum == cursor {
		return 0, ErrDuplicateFrame
	}
	if frameNum > cursor {
		return frameNum - cursor, nil
	}

	wrapDistance := modulus - cursor + frameNum
	if wrapDistance >= 1 && wrapDistance-1 <= maxGap {
		return wrapDistance, nil
	}
	return 0, ErrFrameOrder
}

func (c *DpbRefChain) dependenciesValidLocked(self int, refs []int) bool {
	for _, ref := range refs {
		if ref < 0 || ref >= len(c.slots) || ref == self {
			return false
		}
		slot := &c.slots[ref]
		if !slot.used || !slot.state.Decodable {
			return false
		}
	}
	return true
}

func (c *DpbRefChain) enterHardWaitingLocked(clearGaps bool) {
	c.clearSlotsLocked()
	c.cursor = 0
	c.hasCursor = false
	c.conceal = 0
	c.waiting = true
	c.stats.Resets++
	if clearGaps {
		c.gaps = nil
	}
}

func (c *DpbRefChain) recoverFromWaitingKeyLocked() {
	c.clearSlotsLocked()
	c.cursor = 0
	c.hasCursor = false
	c.conceal = 0
	c.waiting = false
	c.gaps = nil
}

func (c *DpbRefChain) resetForActiveKeyLocked() bool {
	active := c.usedSlotCountLocked() > 0 || c.hasCursor || len(c.gaps) > 0 || c.waiting
	c.clearSlotsLocked()
	c.cursor = 0
	c.hasCursor = false
	c.conceal = 0
	c.waiting = false
	c.gaps = nil
	if active {
		c.stats.Resets++
	}
	return active
}

// Decode admits one frame, checks its frame number, allocates a slot and
// refreshes the reference list.
func (c *DpbRefChain) Decode(frame FrameSpec) (report DecodeReport, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer func() {
		if err != nil {
			c.stats.Dropped++
		}
	}()

	c.ensureSlotsLocked()
	cfg := c.cfg.withDefaults()
	modulus := frameNumberModulus(cfg.FrameNumBits)
	frameNum := wrapFrameNumber(frame.FrameNum, modulus)

	resetOccurred := false
	if c.waiting {
		if !frame.KeyFrame {
			return DecodeReport{}, ErrWaitingKeyFrame
		}
		c.recoverFromWaitingKeyLocked()
		resetOccurred = true
	} else if frame.KeyFrame {
		resetOccurred = c.resetForActiveKeyLocked()
	}

	missing := uint64(0)
	if c.hasCursor {
		distance, transitionErr := c.frameTransitionLocked(frameNum, modulus, cfg.MaxGap)
		if transitionErr != nil {
			return DecodeReport{}, transitionErr
		}
		missing = distance - 1
		if missing > cfg.MaxGap {
			from := gapStartAfter(c.cursor, modulus)
			c.recordGapLocked(from, missing)
			c.enterHardWaitingLocked(false)
			return DecodeReport{
				FrameNum:      frame.FrameNum,
				Missing:       missing,
				WaitingForKey: true,
			}, ErrGapTooLarge
		}
		if missing > 0 {
			c.recordGapLocked(gapStartAfter(c.cursor, modulus), missing)
		}
	}

	slot := c.allocatableSlotLocked()
	if slot < 0 {
		c.enterHardWaitingLocked(true)
		return DecodeReport{}, ErrSlotsExhausted
	}

	dependsOn := cloneInts(frame.Refs)
	decodable := c.dependenciesValidLocked(slot, dependsOn)
	if !decodable && c.conceal >= cfg.MaxConceal {
		c.enterHardWaitingLocked(true)
		return DecodeReport{}, ErrConcealLimit
	}
	state := SlotState{
		Slot:          slot,
		FrameNum:      frameNum,
		POC:           frame.POC,
		Reference:     true,
		OutputPending: true,
		Decodable:     decodable,
		DependsOn:     dependsOn,
	}
	c.slots[slot] = dpbSlot{state: state, used: true}
	c.cursor = frameNum
	c.hasCursor = true
	c.stats.Decoded++

	if !decodable {
		c.conceal++
		c.stats.Conceals++
	} else {
		c.conceal = 0
	}

	return DecodeReport{
		FrameNum:      frameNum,
		Slot:          slot,
		POC:           frame.POC,
		Missing:       missing,
		Decodable:     decodable,
		ConcealFrames: c.conceal,
		WaitingForKey: false,
		Reset:         resetOccurred,
	}, nil
}

// MarkReference updates the reference marking of one slot.
func (c *DpbRefChain) MarkReference(slot int, reference bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if slot < 0 || slot >= len(c.slots) || !c.slots[slot].used {
		return ErrSlotNotFound
	}
	c.slots[slot].state.Reference = reference
	return nil
}

// NextOutput returns the slot with the smallest display order that is still
// waiting for output.
func (c *DpbRefChain) NextOutput() (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	best := -1
	for i := range c.slots {
		slot := &c.slots[i]
		if !slot.used || !slot.state.OutputPending || !slot.state.Decodable {
			continue
		}
		if best == -1 || displayOrderLess(slot.state, c.slots[best].state) {
			best = i
		}
	}
	return best, best >= 0
}

func displayOrderLess(candidate SlotState, current SlotState) bool {
	if candidate.POC != current.POC {
		return candidate.POC < current.POC
	}
	if candidate.FrameNum != current.FrameNum {
		return candidate.FrameNum < current.FrameNum
	}
	return candidate.Slot < current.Slot
}

// ReleaseOutput clears the output-pending marking of one slot.
func (c *DpbRefChain) ReleaseOutput(slot int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if slot < 0 || slot >= len(c.slots) || !c.slots[slot].used {
		return ErrSlotNotFound
	}
	if !c.slots[slot].state.OutputPending {
		return ErrInvalidRequest
	}
	c.slots[slot].state.OutputPending = false
	c.stats.Outputs++
	return nil
}

// Slot returns the state of one picture slot.
func (c *DpbRefChain) Slot(id int) (SlotState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id < 0 || id >= len(c.slots) || !c.slots[id].used {
		return SlotState{}, false
	}
	return cloneSlotState(c.slots[id].state), true
}

// Slots returns every occupied slot in slot order.
func (c *DpbRefChain) Slots() []SlotState {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]SlotState, 0, c.usedSlotCountLocked())
	for i := range c.slots {
		if c.slots[i].used {
			result = append(result, cloneSlotState(c.slots[i].state))
		}
	}
	return result
}

// Gaps returns the inferred missing frame runs in arrival order.
func (c *DpbRefChain) Gaps() []GapRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]GapRecord(nil), c.gaps...)
}

// InvalidSubtree returns the undecodable slots in ascending slot order.
func (c *DpbRefChain) InvalidSubtree() []int {
	c.mu.Lock()
	defer c.mu.Unlock()

	invalid := make([]bool, len(c.slots))
	queue := make([]int, 0)
	dependents := make([][]int, len(c.slots))
	for i := range c.slots {
		if !c.slots[i].used {
			continue
		}
		if !c.slots[i].state.Decodable {
			invalid[i] = true
			queue = append(queue, i)
		}
		for _, ref := range c.slots[i].state.DependsOn {
			if ref >= 0 && ref < len(c.slots) && c.slots[ref].used {
				dependents[ref] = append(dependents[ref], i)
			}
		}
	}

	for head := 0; head < len(queue); head++ {
		invalidSlot := queue[head]
		for _, dependent := range dependents[invalidSlot] {
			if !invalid[dependent] {
				invalid[dependent] = true
				queue = append(queue, dependent)
			}
		}
	}

	var result []int
	for i := range c.slots {
		if invalid[i] {
			result = append(result, i)
		}
	}
	return result
}

// WaitingForKey reports whether the chain stopped and needs a key frame.
func (c *DpbRefChain) WaitingForKey() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waiting
}

// Stats reports decoding, dropping, output, reset, gap and concealment counts.
func (c *DpbRefChain) Stats() DpbStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Snapshot exports the slot table, markings, gaps and cursors.
func (c *DpbRefChain) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	data := snapshotData{
		Version:      snapshotVersion,
		Config:       c.cfg,
		Cursor:       c.cursor,
		HasCursor:    c.hasCursor,
		Waiting:      c.waiting,
		ConcealCount: c.conceal,
		Stats:        c.stats,
		Gaps:         append([]GapRecord(nil), c.gaps...),
		Slots:        make([]snapshotSlot, 0, c.usedSlotCountLocked()),
	}
	for i := range c.slots {
		if !c.slots[i].used {
			continue
		}
		state := cloneSlotState(c.slots[i].state)
		data.Slots = append(data.Slots, snapshotSlot{Index: i, State: state})
	}

	body, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("marshal dpb snapshot: %w", err)
	}
	checksum := crc32.ChecksumIEEE(body)
	result := make([]byte, 0, len(snapshotMagic)+4+len(body))
	result = append(result, []byte(snapshotMagic)...)
	var checksumBytes [4]byte
	binary.BigEndian.PutUint32(checksumBytes[:], checksum)
	result = append(result, checksumBytes[:]...)
	result = append(result, body...)
	return result, nil
}

func validateSnapshotData(data *snapshotData) error {
	if data.Version != snapshotVersion {
		return errors.New("unsupported snapshot version")
	}
	cfg := data.Config.withDefaults()
	if cfg.Slots > maxSnapshotSlots {
		return errors.New("snapshot slot capacity out of range")
	}
	if data.ConcealCount < 0 || data.Stats.Decoded < 0 || data.Stats.Dropped < 0 ||
		data.Stats.Outputs < 0 || data.Stats.Resets < 0 || data.Stats.Gaps < 0 ||
		data.Stats.Conceals < 0 {
		return errors.New("negative snapshot counter")
	}
	modulus := frameNumberModulus(cfg.FrameNumBits)
	if data.HasCursor && data.Cursor >= modulus {
		return errors.New("snapshot cursor outside frame number width")
	}
	seen := make(map[int]struct{}, len(data.Slots))
	for _, slot := range data.Slots {
		if slot.Index < 0 || slot.Index >= cfg.Slots {
			return errors.New("snapshot slot index out of range")
		}
		if _, exists := seen[slot.Index]; exists {
			return errors.New("duplicate snapshot slot")
		}
		seen[slot.Index] = struct{}{}
		if slot.State.Slot != slot.Index {
			return errors.New("snapshot slot identity mismatch")
		}
		if slot.State.FrameNum >= modulus {
			return errors.New("snapshot frame number outside width")
		}
	}
	for _, gap := range data.Gaps {
		if gap.Count == 0 || gap.From >= modulus {
			return errors.New("invalid snapshot gap")
		}
	}
	return nil
}

// Restore replaces the whole chain state from a snapshot.
func (c *DpbRefChain) Restore(data []byte) error {
	magicLength := len(snapshotMagic)
	if len(data) < magicLength+4 || string(data[:magicLength]) != snapshotMagic {
		return fmt.Errorf("%w: missing magic", ErrBadSnapshot)
	}
	checksum := binary.BigEndian.Uint32(data[magicLength : magicLength+4])
	body := data[magicLength+4:]
	if crc32.ChecksumIEEE(body) != checksum {
		return fmt.Errorf("%w: checksum mismatch", ErrBadSnapshot)
	}

	var snapshot snapshotData
	if err := json.Unmarshal(body, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshotData(&snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	cfg := snapshot.Config.withDefaults()
	slots := make([]dpbSlot, cfg.Slots)
	for _, item := range snapshot.Slots {
		state := cloneSlotState(item.State)
		state.Slot = item.Index
		slots[item.Index] = dpbSlot{state: state, used: true}
	}
	gaps := append([]GapRecord(nil), snapshot.Gaps...)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	c.slots = slots
	c.cursor = snapshot.Cursor
	c.hasCursor = snapshot.HasCursor
	c.waiting = snapshot.Waiting
	c.conceal = snapshot.ConcealCount
	c.stats = snapshot.Stats
	c.gaps = gaps
	return nil
}

// NextFrameNum returns the frame number cursor of the chain.
func (c *DpbRefChain) NextFrameNum() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cursor
}
