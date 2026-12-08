package task

import (
	"errors"
	"sync"
)

// errNotImplemented is reported by every entry point whose mode decision,
// switch bookkeeping or decode-side recovery is still missing.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the encoder and decoder state machine.
var (
	ErrInvalidConfig  = errors.New("invalid codec mode config")
	ErrInvalidFeature = errors.New("invalid frame feature")
	ErrFrameOrder     = errors.New("frame id out of order")
	ErrInvalidPacket  = errors.New("invalid codec packet")
	ErrBadSnapshot    = errors.New("malformed codec snapshot")
)

// Mode is the coding mode selected for a stretch of frames.
type Mode int

// Coding modes understood by the hybrid encoder.
const (
	ModeSpeech Mode = iota
	ModeMusic
)

// ModeConfig bounds one codec instance. WindowFrames is the observation window
// used for a decision, LockFrames the number of frames a decision is held,
// SwitchesPerWindow the switch cap per observation window, RedundancyBytes the
// maximum redundant tail carried by a switch frame and ConcealLimit the number
// of consecutive lost frames the decoder may conceal.
type ModeConfig struct {
	WindowFrames      int
	LockFrames        int
	SwitchesPerWindow int
	RedundancyBytes   int
	ConcealLimit      int
	InitialMode       Mode
}

// FrameFeature is the encoder-side observation of one frame. Tail carries the
// tail samples of the previous mode so a switch frame can repeat them.
type FrameFeature struct {
	FrameID     int
	SpeechScore int
	MusicScore  int
	Tail        []byte
}

// FramePlan is the encoder decision for one frame. Switch marks the frame that
// changes mode; SwitchPoint is the length of the redundant tail at the start of
// the payload.
type FramePlan struct {
	FrameID     int
	Mode        Mode
	Switch      bool
	SwitchPoint int
	Redundancy  []byte
	Deferred    bool
	Window      int
}

// FramePacket is one coded frame. HasModeID marks packets that carry an
// explicit mode identifier; Switch marks an explicit mode change.
type FramePacket struct {
	FrameID     int
	Mode        Mode
	HasModeID   bool
	Switch      bool
	SwitchPoint int
	Redundancy  []byte
	Payload     []byte
	Lost        bool
}

// DecodeResult reports what the decoder produced for one packet.
type DecodeResult struct {
	FrameID           int
	Mode              Mode
	Samples           []byte
	Concealed         bool
	Silenced          bool
	RedundancyDropped bool
	Recovered         bool
	Reset             bool
}

// CodecStats reports window, switch and concealment counters.
type CodecStats struct {
	Frames            int
	Windows           int
	Switches          int
	Deferred          int
	Decoded           int
	Concealed         int
	Silenced          int
	RedundancyDropped int
}

// CodecModeRedundancy owns the encoder window, the mode lock and the decoder
// recovery state of one stream.
type CodecModeRedundancy struct {
	cfg ModeConfig
	mu  sync.Mutex
}

// NewCodecModeRedundancy builds a codec for the given limits. The initial mode
// comes from the configuration.
func NewCodecModeRedundancy(cfg ModeConfig) *CodecModeRedundancy {
	return &CodecModeRedundancy{cfg: cfg}
}

// Config returns the limits the codec was built with.
func (c *CodecModeRedundancy) Config() ModeConfig {
	return c.cfg
}

// Observe pushes one frame feature into the observation window and returns the
// plan for that frame.
func (c *CodecModeRedundancy) Observe(feature FrameFeature) (FramePlan, error) {
	return FramePlan{}, errNotImplemented
}

// CurrentMode returns the encoder mode after the most recent observation.
func (c *CodecModeRedundancy) CurrentMode() Mode {
	return ModeSpeech
}

// LockRemaining returns how many frames the current mode decision is still
// locked for.
func (c *CodecModeRedundancy) LockRemaining() int {
	return 0
}

// WindowIndex returns how many complete observation windows have elapsed.
func (c *CodecModeRedundancy) WindowIndex() int {
	return 0
}

// Decode consumes one packet, drops redundant tails on normal switch frames and
// conceals lost frames until the conceal limit is exceeded.
func (c *CodecModeRedundancy) Decode(packet FramePacket) (DecodeResult, error) {
	return DecodeResult{}, errNotImplemented
}

// DecoderMode returns the mode the decoder is currently running.
func (c *CodecModeRedundancy) DecoderMode() Mode {
	return ModeSpeech
}

// ConcealCount returns how many consecutive lost frames were concealed.
func (c *CodecModeRedundancy) ConcealCount() int {
	return 0
}

// Stats returns encoder and decoder counters.
func (c *CodecModeRedundancy) Stats() CodecStats {
	return CodecStats{}
}

// Snapshot exports the mode, lock counter, switch point, redundancy buffer,
// concealment count and counters.
func (c *CodecModeRedundancy) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole codec state from a snapshot.
func (c *CodecModeRedundancy) Restore(data []byte) error {
	return errNotImplemented
}
