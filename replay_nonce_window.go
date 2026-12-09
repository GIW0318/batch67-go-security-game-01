package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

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

// NonceStats counts the activity of one window.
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

// nonceStream is one stream and its window position.
type nonceStream struct {
	id   string
	high uint64
	seen []uint64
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
	return w.cfg
}

// Configure replaces the bounds after validating them.
func (w *ReplayNonceWindow) Configure(cfg Config) error {
	return errNotImplemented
}

// RegisterStream starts tracking one game stream.
func (w *ReplayNonceWindow) RegisterStream(streamID string) error {
	return errNotImplemented
}

// AcceptReplay checks one nonce against the window of its stream.
func (w *ReplayNonceWindow) AcceptReplay(streamID string, nonce uint64) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// AcceptBatch checks nonces in submission order.
func (w *ReplayNonceWindow) AcceptBatch(streamID string, nonces []uint64) (BatchResult, error) {
	return BatchResult{}, errNotImplemented
}

// Seen reports whether one nonce is still recorded by its stream window.
func (w *ReplayNonceWindow) Seen(streamID string, nonce uint64) bool {
	return false
}

// State reports the visible window position of one stream.
func (w *ReplayNonceWindow) State(streamID string) (WindowState, bool) {
	return WindowState{}, false
}

// Oldest reports the lowest nonce the window still accepts.
func (w *ReplayNonceWindow) Oldest(streamID string) uint64 {
	return 0
}

// RetireStream stops tracking one game stream.
func (w *ReplayNonceWindow) RetireStream(streamID string) error {
	return errNotImplemented
}

// Streams reports the tracked stream identifiers in lexical order.
func (w *ReplayNonceWindow) Streams() []string {
	return nil
}

// Generation reports the checkpoint generation.
func (w *ReplayNonceWindow) Generation() uint64 {
	return 0
}

// Stats reports the counters of the window set.
func (w *ReplayNonceWindow) Stats() NonceStats {
	return NonceStats{}
}

// Snapshot exports an opaque copy of the window set.
func (w *ReplayNonceWindow) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the window state with a snapshot.
func (w *ReplayNonceWindow) Restore(data []byte) error {
	return errNotImplemented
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
