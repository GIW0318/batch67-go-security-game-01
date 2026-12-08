package task

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sync"
)

// errNotImplemented is retained as a package sentinel for tooling that may
// still reference the original stub marker; every entry point is implemented.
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

// windowVote is one retained observation inside the sliding decision window.
type windowVote struct {
	frameID     int
	speechScore int
	musicScore  int
}

// CodecModeRedundancy owns the encoder window, the mode lock and the decoder
// recovery state of one stream. All exported operations are safe for concurrent
// use; a single mutex serializes the whole state machine.
type CodecModeRedundancy struct {
	mu  sync.Mutex
	cfg ModeConfig

	// Encoder state.
	lastFeatureID int
	frameCount    int
	window        []windowVote
	mode          Mode
	lastSwitchSeq int
	switchSeqs    []int
	switchCount   int
	deferCount    int
	pendingMode   Mode
	pending       bool

	// Decoder state.
	lastPacketID int
	decMode      Mode
	concealRun   int
	lastSamples  []byte
	decodedCount int
	concealedCnt int
	silencedCnt  int
	redDropCnt   int
}

const (
	snapshotMagic   = "CMR1"
	snapshotVersion = uint16(1)
)

// NewCodecModeRedundancy builds a codec for the given limits. The initial mode
// comes from the configuration. Configuration is validated on first use so the
// constructor stays a pure allocation.
func NewCodecModeRedundancy(cfg ModeConfig) *CodecModeRedundancy {
	return &CodecModeRedundancy{
		cfg:     cfg,
		mode:    cfg.InitialMode,
		decMode: cfg.InitialMode,
	}
}

// Config returns the limits the codec was built with. The config is immutable
// for the lifetime of the codec, so the accessor needs no lock.
func (c *CodecModeRedundancy) Config() ModeConfig {
	return c.cfg
}

func validateModeConfig(cfg ModeConfig) error {
	if cfg.WindowFrames <= 0 ||
		cfg.LockFrames < 0 ||
		cfg.SwitchesPerWindow < 1 ||
		cfg.RedundancyBytes < 0 ||
		cfg.ConcealLimit < 0 {
		return ErrInvalidConfig
	}
	if cfg.InitialMode != ModeSpeech && cfg.InitialMode != ModeMusic {
		return ErrInvalidConfig
	}
	return nil
}

func validMode(mode Mode) bool {
	return mode == ModeSpeech || mode == ModeMusic
}

// selectRedundancy copies at most maxBytes tail samples. The returned slice is
// always an independent allocation so callers may retain the plan safely.
func selectRedundancy(tail []byte, maxBytes int) []byte {
	if maxBytes <= 0 || len(tail) == 0 {
		return nil
	}
	n := len(tail)
	if n > maxBytes {
		n = maxBytes
	}
	return append(make([]byte, 0, n), tail[:n]...)
}

// Observe pushes one frame feature into the sliding observation window and
// returns the plan for that frame.
//
// The decision rule is deliberately conservative at the speech/music
// boundary: the window aggregates the scores of the most recent
// WindowFrames frames, a strict majority selects the verdict and an exact
// tie keeps the committed mode. A verdict change is committed only when the
// lock has elapsed and the sliding switch cap has room; otherwise the request
// is reported as deferred and re-evaluated on the following frames.
func (c *CodecModeRedundancy) Observe(feature FrameFeature) (FramePlan, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := validateModeConfig(c.cfg); err != nil {
		return FramePlan{}, err
	}
	if feature.SpeechScore < 0 || feature.MusicScore < 0 {
		return FramePlan{}, ErrInvalidFeature
	}
	if feature.FrameID <= c.lastFeatureID {
		return FramePlan{}, ErrFrameOrder
	}

	// Commit the new observation only after every validation passed, so a
	// rejected call never advances ordering or window state.
	c.lastFeatureID = feature.FrameID
	c.frameCount++
	seq := c.frameCount

	c.window = append(c.window, windowVote{
		frameID:     feature.FrameID,
		speechScore: feature.SpeechScore,
		musicScore:  feature.MusicScore,
	})
	if len(c.window) > c.cfg.WindowFrames {
		c.window = c.window[len(c.window)-c.cfg.WindowFrames:]
	}

	plan := FramePlan{
		FrameID: feature.FrameID,
		Mode:    c.mode,
		Window:  (seq - 1) / c.cfg.WindowFrames,
	}

	verdict := c.mode
	if len(c.window) == c.cfg.WindowFrames {
		var speechScore, musicScore int
		for _, vote := range c.window {
			speechScore += vote.speechScore
			musicScore += vote.musicScore
		}
		switch {
		case musicScore > speechScore:
			verdict = ModeMusic
		case speechScore > musicScore:
			verdict = ModeSpeech
		default:
			verdict = c.mode
		}
	}

	if verdict == c.mode {
		return plan, nil
	}

	// Lock gate: the LockFrames frames following a committed switch stay on
	// the new mode. The switch frame itself starts the hold and the counter
	// reported by LockRemaining counts the frames still ahead.
	if c.lastSwitchSeq != 0 && seq-c.lastSwitchSeq <= c.cfg.LockFrames {
		return plan, nil
	}

	// Rate gate: keep only switch ordinals inside the trailing WindowFrames
	// span. With SwitchesPerWindow == 1 this spaces committed switches at
	// least WindowFrames frames apart, which bounds every observation window
	// (fixed or sliding) to a single switch.
	kept := c.switchSeqs[:0]
	for _, prior := range c.switchSeqs {
		if seq-prior < c.cfg.WindowFrames {
			kept = append(kept, prior)
		}
	}
	c.switchSeqs = kept
	if len(c.switchSeqs) >= c.cfg.SwitchesPerWindow {
		c.deferCount++
		c.pending = true
		c.pendingMode = verdict
		plan.Deferred = true
		return plan, nil
	}

	redundancy := selectRedundancy(feature.Tail, c.cfg.RedundancyBytes)
	c.mode = verdict
	c.lastSwitchSeq = seq
	c.switchSeqs = append(c.switchSeqs, seq)
	c.switchCount++
	c.pending = false

	plan.Mode = verdict
	plan.Switch = true
	plan.SwitchPoint = len(redundancy)
	plan.Redundancy = redundancy
	return plan, nil
}

// CurrentMode returns the encoder mode after the most recent observation.
func (c *CodecModeRedundancy) CurrentMode() Mode {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mode
}

// LockRemaining returns how many frames after the current one the active mode
// decision is still locked for. It is zero when no lock is active or elapsed.
func (c *CodecModeRedundancy) LockRemaining() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastSwitchSeq == 0 {
		return 0
	}
	remaining := c.cfg.LockFrames - (c.frameCount - c.lastSwitchSeq)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// WindowIndex returns how many complete fixed observation windows have elapsed.
func (c *CodecModeRedundancy) WindowIndex() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg.WindowFrames <= 0 {
		return 0
	}
	return c.frameCount / c.cfg.WindowFrames
}

// validatePacket checks header consistency and range bounds before any state
// is touched.
func validatePacket(packet FramePacket) error {
	if packet.FrameID <= 0 {
		return ErrInvalidPacket
	}
	if !validMode(packet.Mode) {
		return ErrInvalidPacket
	}
	if packet.Lost {
		if len(packet.Payload) != 0 || len(packet.Redundancy) != 0 || packet.Switch {
			return ErrInvalidPacket
		}
		return nil
	}
	if packet.Switch && !packet.HasModeID {
		return ErrInvalidPacket
	}
	if packet.SwitchPoint < 0 || packet.SwitchPoint > len(packet.Payload) {
		return ErrInvalidPacket
	}
	if packet.SwitchPoint > 0 && !packet.Switch {
		return ErrInvalidPacket
	}
	return nil
}

// Decode consumes one packet, drops redundant tails on normal switch frames and
// conceals lost frames until the conceal limit is exceeded. An explicit mode
// identifier immediately adopts the mode and clears the loss streak, so a
// recovered mode-ID frame never leaves the decoder latched to the old mode.
func (c *CodecModeRedundancy) Decode(packet FramePacket) (DecodeResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := validateModeConfig(c.cfg); err != nil {
		return DecodeResult{}, err
	}
	if err := validatePacket(packet); err != nil {
		return DecodeResult{}, err
	}
	if packet.FrameID <= c.lastPacketID {
		return DecodeResult{}, ErrFrameOrder
	}
	c.lastPacketID = packet.FrameID

	if packet.Lost {
		c.concealRun++
		result := DecodeResult{FrameID: packet.FrameID, Mode: c.decMode}
		if c.concealRun <= c.cfg.ConcealLimit && len(c.lastSamples) > 0 {
			// Bounded concealment: replay the last decoded samples.
			result.Concealed = true
			result.Samples = append(make([]byte, 0, len(c.lastSamples)), c.lastSamples...)
			c.concealedCnt++
		} else {
			// Past the conceal budget the decoder emits explicit silence of
			// the previous frame's sample length instead of hiding the loss
			// indefinitely under the stale mode.
			result.Silenced = true
			result.Samples = make([]byte, len(c.lastSamples))
			c.silencedCnt++
		}
		return result, nil
	}

	hadLossRun := c.concealRun > 0
	c.concealRun = 0

	result := DecodeResult{FrameID: packet.FrameID, Mode: c.decMode}
	if packet.HasModeID {
		c.decMode = packet.Mode
		result.Mode = c.decMode
		result.Reset = true
	}
	if hadLossRun {
		result.Recovered = true
	}

	samples := packet.Payload
	dropped := false
	if packet.SwitchPoint > 0 {
		// The prefix is the repeated tail copied from the previous mode;
		// strip it so the concatenated output contains zero repeated
		// samples at the switch point.
		samples = packet.Payload[packet.SwitchPoint:]
		dropped = true
		c.redDropCnt++
	}
	output := append(make([]byte, 0, len(samples)), samples...)
	c.lastSamples = output
	c.decodedCount++

	result.Samples = output
	result.RedundancyDropped = dropped
	return result, nil
}

// DecoderMode returns the mode the decoder is currently running.
func (c *CodecModeRedundancy) DecoderMode() Mode {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.decMode
}

// ConcealCount returns how many consecutive lost frames are currently tracked
// (the streak resets as soon as a delivered frame arrives).
func (c *CodecModeRedundancy) ConcealCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.concealRun
}

// Stats returns encoder and decoder counters.
func (c *CodecModeRedundancy) Stats() CodecStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	windows := 0
	if c.cfg.WindowFrames > 0 {
		windows = c.frameCount / c.cfg.WindowFrames
	}
	return CodecStats{
		Frames:            c.frameCount,
		Windows:           windows,
		Switches:          c.switchCount,
		Deferred:          c.deferCount,
		Decoded:           c.decodedCount,
		Concealed:         c.concealedCnt,
		Silenced:          c.silencedCnt,
		RedundancyDropped: c.redDropCnt,
	}
}

// snapReader is a bounds-checked little-endian reader for snapshots. Any
// truncated or malformed input makes subsequent reads fail and Restore reports
// ErrBadSnapshot without touching the live state.
type snapReader struct {
	data []byte
	pos  int
	bad  bool
}

func newSnapReader(data []byte) *snapReader {
	return &snapReader{data: data}
}

func (r *snapReader) readByte() byte {
	if r.bad || r.pos+1 > len(r.data) {
		r.bad = true
		return 0
	}
	value := r.data[r.pos]
	r.pos++
	return value
}

func (r *snapReader) readUint16() uint16 {
	if r.bad || r.pos+2 > len(r.data) {
		r.bad = true
		return 0
	}
	value := binary.LittleEndian.Uint16(r.data[r.pos:])
	r.pos += 2
	return value
}

func (r *snapReader) readUint64() uint64 {
	if r.bad || r.pos+8 > len(r.data) {
		r.bad = true
		return 0
	}
	value := binary.LittleEndian.Uint64(r.data[r.pos:])
	r.pos += 8
	return value
}

func (r *snapReader) readInt() int {
	return int(r.readUint64())
}

func (r *snapReader) readBytes() []byte {
	length64 := r.readUint64()
	if r.bad {
		return nil
	}
	if length64 > uint64(len(r.data)-r.pos) {
		r.bad = true
		return nil
	}
	length := int(length64)
	value := append(make([]byte, 0, length), r.data[r.pos:r.pos+length]...)
	r.pos += length
	return value
}

func writeUint64(buf *bytes.Buffer, value uint64) {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], value)
	buf.Write(encoded[:])
}

func writeInt(buf *bytes.Buffer, value int) {
	writeUint64(buf, uint64(value))
}

func writeBytes(buf *bytes.Buffer, value []byte) {
	writeUint64(buf, uint64(len(value)))
	buf.Write(value)
}

func boolByte(value bool) byte {
	if value {
		return 1
	}
	return 0
}

// Snapshot exports the mode, lock counter, switch point, redundancy buffer,
// concealment count and all counters as a versioned, checksummed blob.
func (c *CodecModeRedundancy) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var buf bytes.Buffer
	buf.WriteString(snapshotMagic)
	var version [2]byte
	binary.LittleEndian.PutUint16(version[:], snapshotVersion)
	buf.Write(version[:])

	writeInt(&buf, c.cfg.WindowFrames)
	writeInt(&buf, c.cfg.LockFrames)
	writeInt(&buf, c.cfg.SwitchesPerWindow)
	writeInt(&buf, c.cfg.RedundancyBytes)
	writeInt(&buf, c.cfg.ConcealLimit)
	buf.WriteByte(byte(c.cfg.InitialMode))

	writeInt(&buf, c.lastFeatureID)
	writeInt(&buf, c.frameCount)
	buf.WriteByte(byte(c.mode))
	writeInt(&buf, c.lastSwitchSeq)

	writeUint64(&buf, uint64(len(c.switchSeqs)))
	for _, seq := range c.switchSeqs {
		writeInt(&buf, seq)
	}

	writeUint64(&buf, uint64(len(c.window)))
	for _, vote := range c.window {
		writeInt(&buf, vote.frameID)
		writeInt(&buf, vote.speechScore)
		writeInt(&buf, vote.musicScore)
	}

	writeInt(&buf, c.switchCount)
	writeInt(&buf, c.deferCount)
	buf.WriteByte(boolByte(c.pending))
	buf.WriteByte(byte(c.pendingMode))

	writeInt(&buf, c.lastPacketID)
	buf.WriteByte(byte(c.decMode))
	writeInt(&buf, c.concealRun)
	writeBytes(&buf, c.lastSamples)
	writeInt(&buf, c.decodedCount)
	writeInt(&buf, c.concealedCnt)
	writeInt(&buf, c.silencedCnt)
	writeInt(&buf, c.redDropCnt)

	checksum := crc32.ChecksumIEEE(buf.Bytes())
	var crcBytes [4]byte
	binary.LittleEndian.PutUint32(crcBytes[:], checksum)
	buf.Write(crcBytes[:])

	return buf.Bytes(), nil
}

// Restore replaces the whole codec state from a snapshot. The blob is fully
// parsed and verified before any live field is changed, so a malformed
// snapshot returns ErrBadSnapshot and leaves the codec untouched.
func (c *CodecModeRedundancy) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(data) < len(snapshotMagic)+2+4 {
		return ErrBadSnapshot
	}
	body := data[:len(data)-4]
	wantChecksum := binary.LittleEndian.Uint32(data[len(data)-4:])
	if crc32.ChecksumIEEE(body) != wantChecksum {
		return ErrBadSnapshot
	}

	reader := newSnapReader(body)
	magic := []byte{reader.readByte(), reader.readByte(), reader.readByte(), reader.readByte()}
	if reader.bad || string(magic) != snapshotMagic {
		return ErrBadSnapshot
	}
	if reader.readUint16() != snapshotVersion || reader.bad {
		return ErrBadSnapshot
	}

	cfg := ModeConfig{
		WindowFrames:      reader.readInt(),
		LockFrames:        reader.readInt(),
		SwitchesPerWindow: reader.readInt(),
		RedundancyBytes:   reader.readInt(),
		ConcealLimit:      reader.readInt(),
		InitialMode:       Mode(reader.readByte()),
	}
	if reader.bad || validateModeConfig(cfg) != nil || cfg != c.cfg {
		return ErrBadSnapshot
	}

	lastFeatureID := reader.readInt()
	frameCount := reader.readInt()
	encoderMode := Mode(reader.readByte())
	lastSwitchSeq := reader.readInt()
	if reader.bad || !validMode(encoderMode) || frameCount < 0 || lastFeatureID < 0 || lastSwitchSeq < 0 {
		return ErrBadSnapshot
	}

	switchSeqCount := int(reader.readUint64())
	if reader.bad || switchSeqCount < 0 || switchSeqCount > frameCount {
		return ErrBadSnapshot
	}
	switchSeqs := make([]int, 0, switchSeqCount)
	for i := 0; i < switchSeqCount; i++ {
		seq := reader.readInt()
		if reader.bad || seq <= 0 {
			return ErrBadSnapshot
		}
		switchSeqs = append(switchSeqs, seq)
	}

	windowLen := int(reader.readUint64())
	if reader.bad || windowLen < 0 || windowLen > cfg.WindowFrames {
		return ErrBadSnapshot
	}
	window := make([]windowVote, 0, windowLen)
	for i := 0; i < windowLen; i++ {
		vote := windowVote{
			frameID:     reader.readInt(),
			speechScore: reader.readInt(),
			musicScore:  reader.readInt(),
		}
		if reader.bad || vote.frameID <= 0 || vote.speechScore < 0 || vote.musicScore < 0 {
			return ErrBadSnapshot
		}
		window = append(window, vote)
	}

	switchCount := reader.readInt()
	deferCount := reader.readInt()
	pendingFlag := reader.readByte()
	pendingMode := Mode(reader.readByte())

	lastPacketID := reader.readInt()
	decoderMode := Mode(reader.readByte())
	concealRun := reader.readInt()
	lastSamples := reader.readBytes()
	decodedCount := reader.readInt()
	concealedCnt := reader.readInt()
	silencedCnt := reader.readInt()
	redDropCnt := reader.readInt()

	if reader.bad || pendingFlag > 1 || !validMode(pendingMode) ||
		!validMode(decoderMode) || lastPacketID < 0 || concealRun < 0 ||
		switchCount < 0 || deferCount < 0 || decodedCount < 0 ||
		concealedCnt < 0 || silencedCnt < 0 || redDropCnt < 0 {
		return ErrBadSnapshot
	}
	if reader.pos != len(body) {
		return ErrBadSnapshot
	}

	// All checks passed: swap the reconstructed state in atomically under the
	// same mutex that guards every other operation.
	c.lastFeatureID = lastFeatureID
	c.frameCount = frameCount
	c.window = window
	c.mode = encoderMode
	c.lastSwitchSeq = lastSwitchSeq
	c.switchSeqs = switchSeqs
	c.switchCount = switchCount
	c.deferCount = deferCount
	c.pending = pendingFlag == 1
	c.pendingMode = pendingMode
	c.lastPacketID = lastPacketID
	c.decMode = decoderMode
	c.concealRun = concealRun
	c.lastSamples = lastSamples
	c.decodedCount = decodedCount
	c.concealedCnt = concealedCnt
	c.silencedCnt = silencedCnt
	c.redDropCnt = redDropCnt
	return nil
}
