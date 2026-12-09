package task

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

// Errors reported by the replay window.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrStreamExists    = errors.New("stream already tracked")
	ErrStreamMissing   = errors.New("stream not tracked")
	ErrStreamBudget    = errors.New("stream budget exhausted")
	ErrReplayNonce     = errors.New("nonce already seen")
	ErrStaleNonce      = errors.New("nonce outside window")
	ErrNonceTooFar     = errors.New("nonce advance too large")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Reasons recorded on replay verdicts.
const (
	ReasonAccepted = "accepted"
	ReasonReplay   = "replay"
	ReasonStale    = "stale"
	ReasonTooFar   = "too-far"
)

const (
	snapshotMagic   = "RNPW"
	snapshotVersion = uint16(1)
)

const maxInt = int(^uint(0) >> 1)

// Config bounds one replay window.
type Config struct {
	WindowBits int
	MaxStreams int
	MaxAdvance uint64
	MaxBatch   int
}

// Verdict is the disposition of one nonce check.
type Verdict struct {
	Accepted bool
	Reason   string
	Words    int
	High     uint64
}

// BatchResult summarises one batch of nonce checks.
type BatchResult struct {
	Accepted int
	Replays  int
	Stale    int
	Verdicts []Verdict
}

// WindowState is the externally visible state of one stream.
type WindowState struct {
	StreamID   string
	High       uint64
	Low        uint64
	Generation uint64
}

// NonceStats counts the activity of one window set.
type NonceStats struct {
	Streams   int
	Accepted  int
	Replays   int
	Stale     int
	TooFar    int
	Batches   int
	LastWords int
	MaxWords  int
}

// ReplayNonceWindow keeps one sliding replay window per game stream.
type ReplayNonceWindow struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	streams    map[string]*nonceStream
	stats      NonceStats
}

// nonceStream is one stream and its window position. The bit at position
// high-nonce in bitmap records an accepted nonce still inside the window.
type nonceStream struct {
	id     string
	high   uint64
	bitmap []uint64
}

type snapshotState struct {
	cfg     Config
	stats   NonceStats
	streams map[string]*nonceStream
}

type snapshotReader struct {
	data []byte
	pos  int
	err  error
}

// NewReplayNonceWindow builds an empty window set with the given bounds.
func NewReplayNonceWindow(cfg Config) *ReplayNonceWindow {
	return &ReplayNonceWindow{
		cfg:        cfg,
		generation: 1,
		streams:    make(map[string]*nonceStream),
	}
}

// Config returns the bounds the window set was built with.
func (w *ReplayNonceWindow) Config() Config {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Configure replaces the bounds after validating them.
func (w *ReplayNonceWindow) Configure(cfg Config) error {
	if !validReplayConfig(cfg) {
		return ErrInvalidArgument
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	words := cfg.WindowBits / 64
	for _, stream := range w.streams {
		if len(stream.bitmap) == words {
			continue
		}
		bitmap := make([]uint64, words)
		copy(bitmap, stream.bitmap)
		stream.bitmap = bitmap
	}
	w.cfg = cfg
	return nil
}

// RegisterStream starts tracking one game stream.
func (w *ReplayNonceWindow) RegisterStream(streamID string) error {
	if streamID == "" {
		return ErrInvalidArgument
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if !validReplayConfig(w.cfg) {
		return ErrInvalidArgument
	}
	if _, exists := w.streams[streamID]; exists {
		return ErrStreamExists
	}
	if len(w.streams) >= w.cfg.MaxStreams {
		return ErrStreamBudget
	}

	w.streams[streamID] = &nonceStream{
		id:     streamID,
		bitmap: make([]uint64, w.cfg.WindowBits/64),
	}
	return nil
}

// AcceptReplay checks one nonce against the window of its stream.
func (w *ReplayNonceWindow) AcceptReplay(streamID string, nonce uint64) (Verdict, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	stream, exists := w.streams[streamID]
	if !exists {
		return Verdict{}, ErrStreamMissing
	}

	verdict := w.processLocked(stream, nonce)
	switch verdict.Reason {
	case ReasonReplay:
		return verdict, ErrReplayNonce
	case ReasonStale:
		return verdict, ErrStaleNonce
	case ReasonTooFar:
		return verdict, ErrNonceTooFar
	default:
		return verdict, nil
	}
}

// AcceptBatch checks nonces in submission order.
func (w *ReplayNonceWindow) AcceptBatch(streamID string, nonces []uint64) (BatchResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validReplayConfig(w.cfg) || len(nonces) > w.cfg.MaxBatch {
		return BatchResult{}, ErrInvalidArgument
	}
	stream, exists := w.streams[streamID]
	if !exists {
		return BatchResult{}, ErrStreamMissing
	}

	result := BatchResult{Verdicts: make([]Verdict, 0, len(nonces))}
	for _, nonce := range nonces {
		verdict := w.processLocked(stream, nonce)
		result.Verdicts = append(result.Verdicts, verdict)
		switch verdict.Reason {
		case ReasonAccepted:
			result.Accepted++
		case ReasonReplay:
			result.Replays++
		case ReasonStale:
			result.Stale++
		}
	}
	w.stats.Batches++
	return result, nil
}

// Seen reports whether one nonce is still recorded by its stream window.
func (w *ReplayNonceWindow) Seen(streamID string, nonce uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	stream, exists := w.streams[streamID]
	if !exists || stream.high == 0 || nonce == 0 || nonce > stream.high {
		return false
	}
	low := lowOf(stream.high, w.cfg.WindowBits)
	if nonce < low {
		return false
	}
	position := stream.high - nonce
	word := int(position / 64)
	bit := uint(position % 64)
	return word < len(stream.bitmap) && stream.bitmap[word]&(uint64(1)<<bit) != 0
}

// State reports the visible window position of one stream.
func (w *ReplayNonceWindow) State(streamID string) (WindowState, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	stream, exists := w.streams[streamID]
	if !exists {
		return WindowState{}, false
	}
	return WindowState{
		StreamID:   stream.id,
		High:       stream.high,
		Low:        lowOf(stream.high, w.cfg.WindowBits),
		Generation: w.generation,
	}, true
}

// Oldest reports the lowest nonce the window still accepts.
func (w *ReplayNonceWindow) Oldest(streamID string) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()

	stream, exists := w.streams[streamID]
	if !exists {
		return 0
	}
	return lowOf(stream.high, w.cfg.WindowBits)
}

// RetireStream stops tracking one game stream.
func (w *ReplayNonceWindow) RetireStream(streamID string) error {
	if streamID == "" {
		return ErrInvalidArgument
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if _, exists := w.streams[streamID]; !exists {
		return ErrStreamMissing
	}
	delete(w.streams, streamID)
	return nil
}

// Streams reports the tracked stream identifiers in lexical order.
func (w *ReplayNonceWindow) Streams() []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	streams := make([]string, 0, len(w.streams))
	for streamID := range w.streams {
		streams = append(streams, streamID)
	}
	sort.Strings(streams)
	return streams
}

// Generation reports the checkpoint generation.
func (w *ReplayNonceWindow) Generation() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.generation
}

// Stats reports the counters of the window set.
func (w *ReplayNonceWindow) Stats() NonceStats {
	w.mu.Lock()
	defer w.mu.Unlock()

	stats := w.stats
	stats.Streams = len(w.streams)
	return stats
}

// Snapshot exports an opaque copy of the window set.
func (w *ReplayNonceWindow) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	var payload bytes.Buffer
	payload.WriteString(snapshotMagic)
	writeSnapshotUint16(&payload, snapshotVersion)
	writeSnapshotUint64(&payload, uint64(w.cfg.WindowBits))
	writeSnapshotUint64(&payload, uint64(w.cfg.MaxStreams))
	writeSnapshotUint64(&payload, w.cfg.MaxAdvance)
	writeSnapshotUint64(&payload, uint64(w.cfg.MaxBatch))
	writeSnapshotUint64(&payload, uint64(w.stats.Accepted))
	writeSnapshotUint64(&payload, uint64(w.stats.Replays))
	writeSnapshotUint64(&payload, uint64(w.stats.Stale))
	writeSnapshotUint64(&payload, uint64(w.stats.TooFar))
	writeSnapshotUint64(&payload, uint64(w.stats.Batches))
	writeSnapshotUint64(&payload, uint64(w.stats.LastWords))
	writeSnapshotUint64(&payload, uint64(w.stats.MaxWords))

	streamIDs := make([]string, 0, len(w.streams))
	for streamID := range w.streams {
		streamIDs = append(streamIDs, streamID)
	}
	sort.Strings(streamIDs)
	writeSnapshotUint64(&payload, uint64(len(streamIDs)))
	for _, streamID := range streamIDs {
		stream := w.streams[streamID]
		writeSnapshotString(&payload, streamID)
		writeSnapshotUint64(&payload, stream.high)
		writeSnapshotUint64(&payload, uint64(len(stream.bitmap)))
		for _, word := range stream.bitmap {
			writeSnapshotUint64(&payload, word)
		}
	}

	encoded := payload.Bytes()
	snapshot := make([]byte, len(encoded)+crc32.Size)
	copy(snapshot, encoded)
	binary.BigEndian.PutUint32(snapshot[len(encoded):], crc32.ChecksumIEEE(encoded))
	return snapshot, nil
}

// Restore replaces the window state with a snapshot.
func (w *ReplayNonceWindow) Restore(data []byte) error {
	decoded, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	w.cfg = decoded.cfg
	w.stats = decoded.stats
	w.stats.Streams = len(decoded.streams)
	w.streams = decoded.streams
	w.generation++
	return nil
}

func (w *ReplayNonceWindow) processLocked(stream *nonceStream, nonce uint64) Verdict {
	verdict := Verdict{High: stream.high}

	if nonce > stream.high {
		advance := nonce - stream.high
		if advance > w.cfg.MaxAdvance {
			verdict.Reason = ReasonTooFar
			w.stats.TooFar++
			w.recordWordsLocked(0)
			return verdict
		}

		stream.advanceTo(nonce, w.cfg.WindowBits)
		verdict.Accepted = true
		verdict.Reason = ReasonAccepted
		verdict.Words = 1
		verdict.High = nonce
		w.stats.Accepted++
		w.recordWordsLocked(1)
		return verdict
	}

	low := lowOf(stream.high, w.cfg.WindowBits)
	if nonce < low {
		verdict.Reason = ReasonStale
		w.stats.Stale++
		w.recordWordsLocked(0)
		return verdict
	}

	position := stream.high - nonce
	wordIndex := int(position / 64)
	bit := uint(position % 64)
	verdict.Words = 1
	if stream.bitmap[wordIndex]&(uint64(1)<<bit) != 0 {
		verdict.Reason = ReasonReplay
		w.stats.Replays++
	} else {
		stream.bitmap[wordIndex] |= uint64(1) << bit
		verdict.Accepted = true
		verdict.Reason = ReasonAccepted
		w.stats.Accepted++
	}
	w.recordWordsLocked(verdict.Words)
	return verdict
}

func (w *ReplayNonceWindow) recordWordsLocked(words int) {
	w.stats.LastWords = words
	if words > w.stats.MaxWords {
		w.stats.MaxWords = words
	}
}

func (s *nonceStream) advanceTo(nextHigh uint64, windowBits int) {
	advance := nextHigh - s.high
	if advance >= uint64(windowBits) {
		clearBitmap(s.bitmap)
	} else {
		shiftBitmapForward(s.bitmap, advance)
	}
	s.high = nextHigh
	s.bitmap[0] |= 1
}

func clearBitmap(bitmap []uint64) {
	for index := range bitmap {
		bitmap[index] = 0
	}
}

func shiftBitmapForward(bitmap []uint64, shift uint64) {
	if shift == 0 || len(bitmap) == 0 {
		return
	}

	wordShift := int(shift / 64)
	bitShift := uint(shift % 64)
	words := len(bitmap)
	if wordShift >= words {
		clearBitmap(bitmap)
		return
	}

	if bitShift == 0 {
		for word := words - 1; word >= wordShift; word-- {
			bitmap[word] = bitmap[word-wordShift]
		}
		for word := 0; word < wordShift; word++ {
			bitmap[word] = 0
		}
		return
	}

	for word := words - 1; word >= wordShift; word-- {
		source := word - wordShift
		value := bitmap[source] << bitShift
		if source > 0 {
			value |= bitmap[source-1] >> (64 - bitShift)
		}
		bitmap[word] = value
	}
	for word := 0; word < wordShift; word++ {
		bitmap[word] = 0
	}
}

func writeSnapshotUint16(buffer *bytes.Buffer, value uint16) {
	var encoded [2]byte
	binary.BigEndian.PutUint16(encoded[:], value)
	buffer.Write(encoded[:])
}

func writeSnapshotUint64(buffer *bytes.Buffer, value uint64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	buffer.Write(encoded[:])
}

func writeSnapshotString(buffer *bytes.Buffer, value string) {
	writeSnapshotUint64(buffer, uint64(len(value)))
	buffer.WriteString(value)
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	if len(data) < crc32.Size {
		return nil, ErrBadSnapshot
	}

	payload := data[:len(data)-crc32.Size]
	expectedCRC := binary.BigEndian.Uint32(data[len(data)-crc32.Size:])
	if crc32.ChecksumIEEE(payload) != expectedCRC {
		return nil, ErrBadSnapshot
	}

	reader := &snapshotReader{data: payload}
	magic := reader.read(len(snapshotMagic))
	if reader.err != nil || string(magic) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	version := reader.uint16()
	if reader.err != nil || version != snapshotVersion {
		return nil, ErrBadSnapshot
	}

	windowBits := reader.uint64()
	maxStreams := reader.uint64()
	maxAdvance := reader.uint64()
	maxBatch := reader.uint64()
	if reader.err != nil {
		return nil, ErrBadSnapshot
	}
	cfg := Config{
		WindowBits: int(windowBits),
		MaxStreams: int(maxStreams),
		MaxAdvance: maxAdvance,
		MaxBatch:   int(maxBatch),
	}
	if !validReplayConfig(cfg) ||
		windowBits > uint64(maxInt) || maxStreams > uint64(maxInt) || maxBatch > uint64(maxInt) {
		return nil, ErrBadSnapshot
	}

	accepted := reader.uint64()
	replays := reader.uint64()
	staleCount := reader.uint64()
	tooFar := reader.uint64()
	batches := reader.uint64()
	lastWords := reader.uint64()
	maxWords := reader.uint64()
	if reader.err != nil ||
		accepted > uint64(maxInt) || replays > uint64(maxInt) || staleCount > uint64(maxInt) ||
		tooFar > uint64(maxInt) || batches > uint64(maxInt) ||
		lastWords > 2 || maxWords > 2 {
		return nil, ErrBadSnapshot
	}
	stats := NonceStats{
		Accepted:  int(accepted),
		Replays:   int(replays),
		Stale:     int(staleCount),
		TooFar:    int(tooFar),
		Batches:   int(batches),
		LastWords: int(lastWords),
		MaxWords:  int(maxWords),
	}

	streamCount := reader.uint64()
	if reader.err != nil || streamCount > uint64(len(payload)) {
		return nil, ErrBadSnapshot
	}

	streams := make(map[string]*nonceStream)
	for index := uint64(0); index < streamCount; index++ {
		streamID := reader.snapshotString()
		high := reader.uint64()
		wordCount := reader.uint64()
		if reader.err != nil || streamID == "" {
			return nil, ErrBadSnapshot
		}
		if wordCount != uint64(cfg.WindowBits/64) {
			return nil, ErrBadSnapshot
		}
		bitmap := make([]uint64, int(wordCount))
		for wordIndex := range bitmap {
			bitmap[wordIndex] = reader.uint64()
		}
		if reader.err != nil {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := streams[streamID]; duplicate {
			return nil, ErrBadSnapshot
		}
		streams[streamID] = &nonceStream{id: streamID, high: high, bitmap: bitmap}
	}

	if reader.err != nil || reader.pos != len(reader.data) {
		return nil, ErrBadSnapshot
	}
	return &snapshotState{cfg: cfg, stats: stats, streams: streams}, nil
}

func (r *snapshotReader) read(length int) []byte {
	if r.err != nil || length < 0 || r.pos > len(r.data) || length > len(r.data)-r.pos {
		r.err = ErrBadSnapshot
		return nil
	}
	block := r.data[r.pos : r.pos+length]
	r.pos += length
	return block
}

func (r *snapshotReader) uint16() uint16 {
	block := r.read(2)
	if block == nil {
		return 0
	}
	return binary.BigEndian.Uint16(block)
}

func (r *snapshotReader) uint64() uint64 {
	block := r.read(8)
	if block == nil {
		return 0
	}
	return binary.BigEndian.Uint64(block)
}

func (r *snapshotReader) snapshotString() string {
	length := r.uint64()
	if length > uint64(maxInt) {
		r.err = ErrBadSnapshot
		return ""
	}
	block := r.read(int(length))
	if block == nil {
		return ""
	}
	return string(block)
}

// validReplayConfig reports whether the bounds are usable.
func validReplayConfig(cfg Config) bool {
	return cfg.WindowBits >= 64 &&
		cfg.WindowBits <= 8192 &&
		cfg.WindowBits%64 == 0 &&
		cfg.MaxStreams > 0 &&
		cfg.MaxAdvance > 0 &&
		cfg.MaxBatch > 0
}

// lowOf reports the lowest nonce still inside a window that ends at high.
func lowOf(high uint64, bits int) uint64 {
	if high == 0 {
		return 1
	}
	span := uint64(bits)
	if high < span {
		return 1
	}
	return high - span + 1
}
