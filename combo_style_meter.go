package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering moves, settling hits and restoring state.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrMoveExists     = errors.New("move already registered")
	ErrMoveUnknown    = errors.New("move unknown")
	ErrHitOrder       = errors.New("hit sequence out of order")
	ErrBadSnapshot    = errors.New("malformed style snapshot")
)

// StyleConfig carries the per-frame decay, the gain limits, the repeating
// move penalty and the rating thresholds of one style meter.
type StyleConfig struct {
	DecayPerFrame   int
	MaxScore        int
	GainCap         int
	RepeatStep      int
	RepeatFloor     int
	DiversityBonus  int
	DiversityWindow int
	FallLine        int
	FallFrames      int
	Thresholds      []int
}

// StyleResult is the outcome of one score change or frame advance.
type StyleResult struct {
	Score          int
	Rating         int
	Gain           int
	RepeatPenalty  int
	DiversityBonus int
	Promoted       bool
	Demoted        bool
	FallCounter    int
}

// StyleStats reports accepted and rejected actions of one meter.
type StyleStats struct {
	Hits         int
	Rejected     int
	Promotions   int
	Demotions    int
	DamageEvents int
	Frames       int
	Moves        int
}

// ComboStyleMeter owns the style score, the rating thresholds and the recent
// category order of one fighter.
type ComboStyleMeter struct{}

// NewComboStyleMeter builds an empty meter with the given configuration.
func NewComboStyleMeter(cfg StyleConfig) *ComboStyleMeter {
	return &ComboStyleMeter{}
}

// Config returns the limits the meter was built with.
func (m *ComboStyleMeter) Config() StyleConfig {
	return StyleConfig{}
}

// RegisterMove binds one move name to a style category.
func (m *ComboStyleMeter) RegisterMove(move, category string) error {
	return errNotImplemented
}

// LookupMove returns the category registered for one move.
func (m *ComboStyleMeter) LookupMove(move string) (string, bool) {
	return "", false
}

// Hit settles one successful hit at the given sequence number inside the
// current frame.
func (m *ComboStyleMeter) Hit(move string, base, sequence int) (StyleResult, error) {
	return StyleResult{}, errNotImplemented
}

// TakeDamage deducts score after an incoming hit and keeps the rating.
func (m *ComboStyleMeter) TakeDamage(amount int) (StyleResult, error) {
	return StyleResult{}, errNotImplemented
}

// AdvanceFrame applies decay for the given number of frames and evaluates the
// rating fall line.
func (m *ComboStyleMeter) AdvanceFrame(frames int) (StyleResult, error) {
	return StyleResult{}, errNotImplemented
}

// Score returns the current style score.
func (m *ComboStyleMeter) Score() int {
	return 0
}

// Rating returns the current rating index.
func (m *ComboStyleMeter) Rating() int {
	return 0
}

// RecentMove returns the last move that was settled successfully.
func (m *ComboStyleMeter) RecentMove() (string, bool) {
	return "", false
}

// Stats reports the accepted and rejected counters of the meter.
func (m *ComboStyleMeter) Stats() StyleStats {
	return StyleStats{}
}

// Snapshot exports score, rating, recent category order and fall counters.
func (m *ComboStyleMeter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole meter state from a snapshot.
func (m *ComboStyleMeter) Restore(data []byte) error {
	return errNotImplemented
}
