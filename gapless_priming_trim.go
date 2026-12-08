package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering tracks, consuming decoded buffers and
// finishing the presentation timeline.
var (
	ErrInvalidRequest     = errors.New("invalid request")
	ErrTrackExists        = errors.New("track already registered")
	ErrTrackNotFound      = errors.New("track not found")
	ErrTrackLimit         = errors.New("track limit reached")
	ErrLimitExceeded      = errors.New("configured limit exceeded")
	ErrAccountingMismatch = errors.New("sample accounting mismatch")
	ErrTrackRejected      = errors.New("track rejected")
	ErrBadSnapshot        = errors.New("malformed trim snapshot")
)

// TrimConfig carries the hard limits of the gapless trimmer.
type TrimConfig struct {
	MaxTracks       int
	MaxEditEntries  int
	MaxDelaySamples int
	MaxPadSamples   int
}

// EditEntry is one edit list item, either a media segment or a silence gap.
type EditEntry struct {
	MediaStart int64
	Duration   int64
	Gap        bool
}

// TrackSpec is the registration record of one track.
type TrackSpec struct {
	ID              string
	DeclaredSamples int64
	PrimingSamples  int
	PaddingSamples  int
	HasDelayInfo    bool
	EditList        []EditEntry
}

// TrimState is the per-track accounting state.
type TrimState struct {
	TrackID          string
	PrimingRemaining int
	PaddingRemaining int
	PresentedSamples int64
	MediaReceived    int64
	Verified         bool
	Finished         bool
	Rejected         bool
}

// PushReport summarises one Push call.
type PushReport struct {
	Input    int
	Trimmed  int
	Accepted int
}

// TrackSummary is the result of finishing one track.
type TrackSummary struct {
	TrackID   string
	Presented int64
	Declared  int64
	Verified  bool
	Matched   bool
}

// TrimStats reports the work done so far.
type TrimStats struct {
	Tracks     int
	Registered int
	Pushes     int
	Trimmed    int
	Presented  int64
	Rejected   int
}

type trimTrack struct {
	spec     TrackSpec
	state    TrimState
	media    []float64
	timeline []float64
}

// GaplessPrimingTrim owns the registered tracks, the trimming cursors and the
// presentation timelines.
type GaplessPrimingTrim struct {
	cfg TrimConfig
	mu  sync.Mutex
}

// NewGaplessPrimingTrim builds an empty trimmer with the given limits.
func NewGaplessPrimingTrim(cfg TrimConfig) *GaplessPrimingTrim {
	return &GaplessPrimingTrim{cfg: cfg}
}

// Config returns the limits the trimmer was built with.
func (g *GaplessPrimingTrim) Config() TrimConfig {
	return g.cfg
}

// RegisterTrack validates and registers one track with its delay and edit
// information.
func (g *GaplessPrimingTrim) RegisterTrack(spec TrackSpec) error {
	return errNotImplemented
}

// RemoveTrack removes one registered track and its accounting state.
func (g *GaplessPrimingTrim) RemoveTrack(id string) error {
	return errNotImplemented
}

// Tracks returns every registered track state in registration order.
func (g *GaplessPrimingTrim) Tracks() []TrimState {
	return nil
}

// TrackState returns the accounting state of one track.
func (g *GaplessPrimingTrim) TrackState(id string) (TrimState, bool) {
	return TrimState{}, false
}

// Push consumes one decoded buffer, trimming the leading priming samples with
// any balance carried over from earlier buffers.
func (g *GaplessPrimingTrim) Push(id string, samples []float64) (PushReport, error) {
	return PushReport{}, errNotImplemented
}

// FinishTrack trims the trailing padding, verifies the presented total and
// builds the presentation timeline from the edit list.
func (g *GaplessPrimingTrim) FinishTrack(id string) (TrackSummary, error) {
	return TrackSummary{}, errNotImplemented
}

// Presented returns the presentation timeline of a finished track.
func (g *GaplessPrimingTrim) Presented(id string) ([]float64, error) {
	return nil, errNotImplemented
}

// Stats reports registered, pushed, trimmed and presented totals.
func (g *GaplessPrimingTrim) Stats() TrimStats {
	return TrimStats{}
}

// Snapshot exports every track state, the media buffers and the timelines.
func (g *GaplessPrimingTrim) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole trimmer state from a snapshot.
func (g *GaplessPrimingTrim) Restore(data []byte) error {
	return errNotImplemented
}
