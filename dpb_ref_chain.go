package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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

// DpbConfig carries the slot count, frame number width and hard limits of the
// decoded picture buffer.
type DpbConfig struct {
	Slots        int
	FrameNumBits uint
	MaxGap       uint64
	MaxConceal   int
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

// DpbRefChain owns the picture slot table, the reference markings, the frame
// number cursor and the dependency graph.
type DpbRefChain struct {
	cfg DpbConfig
	mu  sync.Mutex
}

// NewDpbRefChain builds an empty chain with the given limits.
func NewDpbRefChain(cfg DpbConfig) *DpbRefChain {
	return &DpbRefChain{cfg: cfg}
}

// Config returns the limits the chain was built with.
func (c *DpbRefChain) Config() DpbConfig {
	return c.cfg
}

// Decode admits one frame, checks its frame number, allocates a slot and
// refreshes the reference list.
func (c *DpbRefChain) Decode(f FrameSpec) (DecodeReport, error) {
	return DecodeReport{}, errNotImplemented
}

// MarkReference updates the reference marking of one slot.
func (c *DpbRefChain) MarkReference(slot int, ref bool) error {
	return errNotImplemented
}

// NextOutput returns the slot with the smallest display order that is still
// waiting for output.
func (c *DpbRefChain) NextOutput() (int, bool) {
	return 0, false
}

// ReleaseOutput clears the output-pending marking of one slot.
func (c *DpbRefChain) ReleaseOutput(slot int) error {
	return errNotImplemented
}

// Slot returns the state of one picture slot.
func (c *DpbRefChain) Slot(id int) (SlotState, bool) {
	return SlotState{}, false
}

// Slots returns every occupied slot in slot order.
func (c *DpbRefChain) Slots() []SlotState {
	return nil
}

// Gaps returns the inferred missing frame runs in arrival order.
func (c *DpbRefChain) Gaps() []GapRecord {
	return nil
}

// InvalidSubtree returns the undecodable slots in ascending slot order.
func (c *DpbRefChain) InvalidSubtree() []int {
	return nil
}

// WaitingForKey reports whether the chain stopped and needs a key frame.
func (c *DpbRefChain) WaitingForKey() bool {
	return false
}

// Stats reports decoding, dropping, output, reset, gap and concealment counts.
func (c *DpbRefChain) Stats() DpbStats {
	return DpbStats{}
}

// Snapshot exports the slot table, markings, gaps and cursors.
func (c *DpbRefChain) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole chain state from a snapshot.
func (c *DpbRefChain) Restore(data []byte) error {
	return errNotImplemented
}

// NextFrameNum returns the frame number cursor of the chain.
func (c *DpbRefChain) NextFrameNum() uint64 {
	return 0
}
