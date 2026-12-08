package task

import (
	"bytes"
	"encoding/gob"
	"errors"
	"math"
	"strings"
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

// trimTrack keeps the single sample buffer owned by one track. While pushes are
// streaming it holds every post-priming sample that was accepted (including
// the trailing padding that is removed at FinishTrack); once the track is
// finished the same slice (or a newly planned timeline) is the presentation
// timeline returned by Presented.
type trimTrack struct {
	spec    TrackSpec
	state   TrimState
	samples []float64
}

// GaplessPrimingTrim owns the registered tracks, the trimming cursors and the
// presentation timelines.
type GaplessPrimingTrim struct {
	cfg    TrimConfig
	mu     sync.Mutex
	tracks map[string]*trimTrack
	order  []string
	stats  TrimStats
}

const snapshotMagic = "gapless-priming-trim-snapshot/v1\n"

type snapshotWire struct {
	Magic  string
	Stats  TrimStats
	Order  []string
	Tracks []snapshotTrackWire
}

type snapshotTrackWire struct {
	Spec    TrackSpec
	State   TrimState
	Samples []float64
}

// NewGaplessPrimingTrim builds an empty trimmer with the given limits.
func NewGaplessPrimingTrim(cfg TrimConfig) *GaplessPrimingTrim {
	return &GaplessPrimingTrim{
		cfg:    cfg,
		tracks: make(map[string]*trimTrack),
	}
}

// Config returns the limits the trimmer was built with.
func (g *GaplessPrimingTrim) Config() TrimConfig {
	return g.cfg
}

func validateTrackSpec(cfg TrimConfig, spec TrackSpec) error {
	if strings.TrimSpace(spec.ID) == "" {
		return ErrInvalidRequest
	}
	if spec.DeclaredSamples < 0 {
		return ErrInvalidRequest
	}
	if spec.PrimingSamples < 0 || spec.PrimingSamples > cfg.MaxDelaySamples {
		return ErrLimitExceeded
	}
	if spec.PaddingSamples < 0 || spec.PaddingSamples > cfg.MaxPadSamples {
		return ErrLimitExceeded
	}
	if len(spec.EditList) > cfg.MaxEditEntries {
		return ErrLimitExceeded
	}
	for _, entry := range spec.EditList {
		if entry.Duration <= 0 {
			return ErrInvalidRequest
		}
		if !entry.Gap {
			if entry.MediaStart < 0 {
				return ErrInvalidRequest
			}
			if entry.MediaStart > math.MaxInt64-entry.Duration {
				return ErrInvalidRequest
			}
		}
	}
	return nil
}

// RegisterTrack validates and registers one track with its delay and edit
// information.
func (g *GaplessPrimingTrim) RegisterTrack(spec TrackSpec) error {
	if err := validateTrackSpec(g.cfg, spec); err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.tracks[spec.ID]; exists {
		return ErrTrackExists
	}
	if len(g.order) >= g.cfg.MaxTracks {
		return ErrTrackLimit
	}

	spec.EditList = append([]EditEntry(nil), spec.EditList...)

	state := TrimState{
		TrackID:  spec.ID,
		Verified: spec.HasDelayInfo,
	}
	if spec.HasDelayInfo {
		state.PrimingRemaining = spec.PrimingSamples
		state.PaddingRemaining = spec.PaddingSamples
	}

	g.tracks[spec.ID] = &trimTrack{spec: spec, state: state}
	g.order = append(g.order, spec.ID)
	g.stats.Tracks = len(g.order)
	g.stats.Registered++
	return nil
}

// RemoveTrack removes one registered track and its accounting state.
func (g *GaplessPrimingTrim) RemoveTrack(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.tracks[id]; !exists {
		return ErrTrackNotFound
	}
	delete(g.tracks, id)
	for index, registeredID := range g.order {
		if registeredID == id {
			g.order = append(g.order[:index], g.order[index+1:]...)
			break
		}
	}
	g.stats.Tracks = len(g.order)
	return nil
}

// Tracks returns every registered track state in registration order.
func (g *GaplessPrimingTrim) Tracks() []TrimState {
	g.mu.Lock()
	defer g.mu.Unlock()

	states := make([]TrimState, 0, len(g.order))
	for _, id := range g.order {
		states = append(states, g.tracks[id].state)
	}
	return states
}

// TrackState returns the accounting state of one track.
func (g *GaplessPrimingTrim) TrackState(id string) (TrimState, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	track, exists := g.tracks[id]
	if !exists {
		return TrimState{}, false
	}
	return track.state, true
}

// Push consumes one decoded buffer, trimming the leading priming samples with
// any balance carried over from earlier buffers.
func (g *GaplessPrimingTrim) Push(id string, samples []float64) (PushReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	track, exists := g.tracks[id]
	if !exists {
		return PushReport{}, ErrTrackNotFound
	}
	if track.state.Finished || track.state.Rejected {
		return PushReport{}, ErrInvalidRequest
	}

	input := len(samples)
	trimmed := 0
	if track.state.PrimingRemaining > 0 {
		trimmed = input
		if trimmed > track.state.PrimingRemaining {
			trimmed = track.state.PrimingRemaining
		}
		track.state.PrimingRemaining -= trimmed
	}

	kept := samples[trimmed:]
	if len(kept) > 0 {
		if track.samples == nil {
			if hint := track.retainedCapacityHint(); hint > 0 {
				track.samples = make([]float64, 0, hint)
			}
		}
		track.samples = append(track.samples, kept...)
	}

	track.state.MediaReceived += int64(input)
	track.state.PresentedSamples += int64(len(kept))
	g.stats.Pushes++
	g.stats.Trimmed += trimmed

	return PushReport{Input: input, Trimmed: trimmed, Accepted: len(kept)}, nil
}

func (g *GaplessPrimingTrim) rejectLocked(track *trimTrack) {
	track.state.Rejected = true
	track.state.Finished = true
	g.stats.Rejected++
}

// maxPreallocatedSamples bounds the eager capacity hint so an implausibly
// large declared count can never trigger an oversized allocation at first
// push; beyond it the buffer falls back to ordinary append growth.
const maxPreallocatedSamples = 1 << 27

// retainedCapacityHint is the expected number of post-priming samples a
// verified track buffers before FinishTrack: the declared media plus the
// trailing padding. It is only a capacity hint; oversized streams still grow.
func (t *trimTrack) retainedCapacityHint() int {
	if !t.state.Verified {
		return 0
	}
	declared := t.spec.DeclaredSamples
	padding := int64(t.spec.PaddingSamples)
	if declared < 0 || padding < 0 || declared > math.MaxInt64-padding {
		return 0
	}
	hint := declared + padding
	if hint > int64(maxPreallocatedSamples) {
		return 0
	}
	return int(hint)
}

// FinishTrack trims the trailing padding, verifies the presented total and
// builds the presentation timeline from the edit list.
func (g *GaplessPrimingTrim) FinishTrack(id string) (TrackSummary, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	track, exists := g.tracks[id]
	if !exists {
		return TrackSummary{}, ErrTrackNotFound
	}
	summary := TrackSummary{TrackID: id, Declared: track.spec.DeclaredSamples}
	if track.state.Rejected {
		return summary, ErrTrackRejected
	}
	if track.state.Finished {
		return summary, ErrInvalidRequest
	}

	if !track.state.Verified {
		timeline, err := buildEditTimeline(track.spec.EditList, track.samples)
		if err != nil {
			g.rejectLocked(track)
			return summary, ErrAccountingMismatch
		}
		track.samples = timeline
		track.state.Finished = true
		track.state.PresentedSamples = track.state.MediaReceived
		summary.Presented = track.state.MediaReceived
		g.stats.Presented += summary.Presented
		return summary, nil
	}

	padRemaining := track.state.PaddingRemaining
	sampleCount := len(track.samples)
	trimPad := 0
	if padRemaining > 0 && sampleCount > 0 {
		trimPad = padRemaining
		if trimPad > sampleCount {
			trimPad = sampleCount
		}
	}
	core := track.samples[:sampleCount-trimPad]
	track.state.PaddingRemaining = 0

	if int64(len(core)) != track.spec.DeclaredSamples {
		g.rejectLocked(track)
		return summary, ErrAccountingMismatch
	}

	timeline, err := buildEditTimeline(track.spec.EditList, core)
	if err != nil {
		g.rejectLocked(track)
		return summary, ErrAccountingMismatch
	}
	track.samples = timeline
	track.state.Finished = true
	track.state.PresentedSamples = track.spec.DeclaredSamples

	summary.Presented = track.spec.DeclaredSamples
	summary.Verified = true
	summary.Matched = true
	g.stats.Presented += track.spec.DeclaredSamples
	return summary, nil
}

// Presented returns the presentation timeline of a finished track. The
// returned slice is an independent copy so callers cannot mutate accounting
// state or race with later snapshot/restore activity.
func (g *GaplessPrimingTrim) Presented(id string) ([]float64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	track, exists := g.tracks[id]
	if !exists {
		return nil, ErrTrackNotFound
	}
	if track.state.Rejected {
		return nil, ErrTrackRejected
	}
	if !track.state.Finished {
		return nil, ErrInvalidRequest
	}

	timeline := make([]float64, len(track.samples))
	copy(timeline, track.samples)
	return timeline, nil
}

// Stats reports registered, pushed, trimmed and presented totals.
func (g *GaplessPrimingTrim) Stats() TrimStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// editPiece is a contiguous range of the source media referenced by one
// contribution of an edit entry after later, higher-priority entries have
// claimed overlapping media.
type editPiece struct {
	start  int64
	length int64
}

func subtractEditInterval(pieces []editPiece, from, to int64) []editPiece {
	if from >= to {
		return pieces
	}
	result := make([]editPiece, 0, len(pieces)*2)
	for _, piece := range pieces {
		pieceEnd := piece.start + piece.length
		if to <= piece.start || from >= pieceEnd {
			result = append(result, piece)
			continue
		}
		if from > piece.start {
			result = append(result, editPiece{start: piece.start, length: from - piece.start})
		}
		if to < pieceEnd {
			result = append(result, editPiece{start: to, length: pieceEnd - to})
		}
	}
	return result
}

// buildEditTimeline materialises the presentation timeline. Gap entries become
// exact zero runs; media entries copy their source ranges. Overlapping media
// ranges are resolved by giving later entries priority: only the exact
// intersecting length is removed from the earlier entry's contribution, never
// its whole tail. All indexing is bounds checked and any unexpected panic is
// converted into an accounting error instead of escaping the caller.
func buildEditTimeline(entries []EditEntry, core []float64) (timeline []float64, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			timeline = nil
			err = ErrAccountingMismatch
		}
	}()

	if len(entries) == 0 {
		return core, nil
	}

	coreLength := int64(len(core))
	type mediaRef struct {
		entry int64
		start int64
		end   int64
	}
	refs := make([]mediaRef, 0, len(entries))
	for index, entry := range entries {
		if entry.Gap {
			continue
		}
		if entry.Duration <= 0 || entry.MediaStart < 0 {
			return nil, ErrInvalidRequest
		}
		end := entry.MediaStart + entry.Duration
		if end < entry.MediaStart {
			return nil, ErrInvalidRequest
		}
		if end > coreLength {
			return nil, ErrAccountingMismatch
		}
		refs = append(refs, mediaRef{entry: int64(index), start: entry.MediaStart, end: end})
	}

	contributions := make([][]editPiece, len(entries))
	total := int64(0)
	for index, entry := range entries {
		if entry.Gap {
			if entry.Duration < 0 || total > math.MaxInt64-entry.Duration {
				return nil, ErrInvalidRequest
			}
			total += entry.Duration
			continue
		}

		pieces := []editPiece{{start: entry.MediaStart, length: entry.Duration}}
		for _, ref := range refs {
			if ref.entry <= int64(index) {
				continue
			}
			pieces = subtractEditInterval(pieces, ref.start, ref.end)
			if len(pieces) == 0 {
				break
			}
		}
		contributions[index] = pieces

		for _, piece := range pieces {
			if piece.length <= 0 || piece.start < 0 || piece.start+piece.length > coreLength {
				return nil, ErrAccountingMismatch
			}
			if total > math.MaxInt64-piece.length {
				return nil, ErrInvalidRequest
			}
			total += piece.length
		}
	}

	if total < 0 || total > int64(math.MaxInt) {
		return nil, ErrInvalidRequest
	}

	out := make([]float64, int(total))
	pos := 0
	for index, entry := range entries {
		if entry.Gap {
			pos += int(entry.Duration)
			continue
		}
		for _, piece := range contributions[index] {
			length := int(piece.length)
			copy(out[pos:pos+length], core[piece.start:piece.start+piece.length])
			pos += length
		}
	}
	if pos != len(out) {
		return nil, ErrAccountingMismatch
	}
	return out, nil
}

// Snapshot exports every track state, the media buffers and the timelines.
func (g *GaplessPrimingTrim) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	wire := snapshotWire{
		Magic:  snapshotMagic,
		Stats:  g.stats,
		Order:  append([]string(nil), g.order...),
		Tracks: make([]snapshotTrackWire, 0, len(g.order)),
	}
	for _, id := range g.order {
		track := g.tracks[id]
		wire.Tracks = append(wire.Tracks, snapshotTrackWire{
			Spec:    track.spec,
			State:   track.state,
			Samples: append([]float64(nil), track.samples...),
		})
	}

	var buffer bytes.Buffer
	buffer.WriteString(snapshotMagic)
	if err := gob.NewEncoder(&buffer).Encode(&wire); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func validateSnapshotWire(wire *snapshotWire) error {
	if wire.Magic != snapshotMagic || len(wire.Order) != len(wire.Tracks) {
		return errors.New("malformed snapshot header")
	}
	seen := make(map[string]bool, len(wire.Tracks))
	for index, trackWire := range wire.Tracks {
		spec := trackWire.Spec
		if strings.TrimSpace(spec.ID) == "" || spec.ID != trackWire.State.TrackID {
			return errors.New("malformed snapshot track id")
		}
		if seen[spec.ID] {
			return errors.New("duplicate snapshot track")
		}
		seen[spec.ID] = true
		if wire.Order[index] != spec.ID {
			return errors.New("snapshot order mismatch")
		}
		if spec.DeclaredSamples < 0 || spec.PrimingSamples < 0 || spec.PaddingSamples < 0 {
			return errors.New("malformed snapshot counts")
		}
		if trackWire.State.MediaReceived < 0 || trackWire.State.PresentedSamples < 0 {
			return errors.New("malformed snapshot state")
		}
		for _, entry := range spec.EditList {
			if entry.Duration <= 0 {
				return errors.New("malformed snapshot edit duration")
			}
			if !entry.Gap && entry.MediaStart < 0 {
				return errors.New("malformed snapshot edit start")
			}
		}
	}
	for _, id := range wire.Order {
		if !seen[id] {
			return errors.New("snapshot order missing track")
		}
	}
	if wire.Stats.Tracks != len(wire.Order) {
		return errors.New("snapshot stats mismatch")
	}
	return nil
}

// Restore replaces the whole trimmer state from a snapshot. The snapshot is
// fully decoded and validated before the live state is touched, so a rejected
// snapshot leaves the receiver exactly as it was.
func (g *GaplessPrimingTrim) Restore(data []byte) error {
	if len(data) <= len(snapshotMagic) || !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		return ErrBadSnapshot
	}

	var wire snapshotWire
	decoder := gob.NewDecoder(bytes.NewReader(data[len(snapshotMagic):]))
	if err := decoder.Decode(&wire); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshotWire(&wire); err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	tracks := make(map[string]*trimTrack, len(wire.Tracks))
	order := make([]string, 0, len(wire.Order))
	for _, trackWire := range wire.Tracks {
		spec := trackWire.Spec
		spec.EditList = append([]EditEntry(nil), trackWire.Spec.EditList...)
		tracks[spec.ID] = &trimTrack{
			spec:    spec,
			state:   trackWire.State,
			samples: trackWire.Samples,
		}
		order = append(order, spec.ID)
	}

	g.tracks = tracks
	g.order = order
	g.stats = wire.Stats
	return nil
}
