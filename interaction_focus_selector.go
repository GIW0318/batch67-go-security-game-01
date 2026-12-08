package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering interactables, evaluating focus and
// moving snapshots between selectors.
var (
	ErrInvalidRequest        = errors.New("invalid request")
	ErrFrameRegression       = errors.New("frame regression")
	ErrDuplicateInteractable = errors.New("duplicate interactable")
	ErrUnknownInteractable   = errors.New("unknown interactable")
	ErrNoFocus               = errors.New("no interaction focus")
	ErrFrameBudget           = errors.New("frame request budget exhausted")
	ErrNoBudget              = errors.New("action budget exhausted")
	ErrBadSnapshot           = errors.New("bad focus snapshot")
)

// Interactable is one registered interactable object.
type Interactable struct {
	ID        string
	X         int
	Y         int
	Category  string
	Priority  int
	Exclusive bool
	Available bool
}

// FocusConfig carries the range, hysteresis and budget bounds of one selector.
type FocusConfig struct {
	Range               int
	MaxAngleDeg         int
	HysteresisFrames    int
	SwitchMargin        int
	LongPressFrames     int
	MaxCandidates       int
	MaxRequestsPerFrame int
	ActionBudget        int
	OccupiedPenalty     int
}

// FocusReport reports the outcome of one focus evaluation.
type FocusReport struct {
	Frame               int
	FocusID             string
	Score               int
	Candidates          int
	Switched            bool
	HysteresisRemaining int
	Progress            int
}

// PressRequest is one interaction request at one logical frame.
type PressRequest struct {
	Frame int
}

// PressResult reports the outcome of one interaction request.
type PressResult struct {
	Frame     int
	ItemID    string
	Progress  int
	Completed bool
	Budget    int
}

// FocusStats reports cumulative counters plus the current focus values.
type FocusStats struct {
	Evaluates   int
	Switches    int
	Presses     int
	Completions int
	Rejected    int
	Frame       int
	Budget      int
	FocusID     string
	Progress    int
}

const (
	snapshotMagic   = "gsb-interaction-focus-selector"
	snapshotVersion = 1
	angleEpsilon    = 1e-9
)

// focusCandidate is one scored, sortable candidate.
type focusCandidate struct {
	item     Interactable
	score    int
	distance int
	angle    int
}

// InteractionFocusSelector owns candidate scoring, hysteresis and long-press
// progress.
type InteractionFocusSelector struct {
	mu sync.Mutex

	cfg   FocusConfig
	frame int

	items    map[string]Interactable
	occupied map[string]bool

	focusID    string
	score      int
	progress   int
	hysteresis int
	budget     int

	lastDisplacedFocusID string

	pressesInFrame map[int]int

	evaluates   int
	switches    int
	presses     int
	completions int
	rejected    int

	// capRejectionPending marks that the latest press attempt was refused by
	// the per-frame request cap; it only adjusts the completion report of the
	// immediately following accepted press.
	capRejectionPending bool
}

// NewInteractionFocusSelector builds a selector with the given bounds.
func NewInteractionFocusSelector(cfg FocusConfig) *InteractionFocusSelector {
	return &InteractionFocusSelector{
		cfg:            cfg,
		items:          make(map[string]Interactable),
		occupied:       make(map[string]bool),
		pressesInFrame: make(map[int]int),
		budget:         cfg.ActionBudget,
	}
}

// Config returns the bounds the selector was built with.
func (s *InteractionFocusSelector) Config() FocusConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Frame returns the current logical frame.
func (s *InteractionFocusSelector) Frame() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.frame
}

// Register adds one interactable to the candidate pool.
func (s *InteractionFocusSelector) Register(item Interactable) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item.ID == "" {
		return ErrInvalidRequest
	}
	if item.Priority < 0 {
		return ErrInvalidRequest
	}
	if _, exists := s.items[item.ID]; exists {
		return ErrDuplicateInteractable
	}
	s.items[item.ID] = item
	return nil
}

// Remove deletes one interactable from the candidate pool.
func (s *InteractionFocusSelector) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[id]; !ok {
		return ErrUnknownInteractable
	}
	delete(s.items, id)
	delete(s.occupied, id)
	if s.focusID == id {
		// Removing the committed focus is an immediate invalidation: clear the
		// focus identity, score, hysteresis and bound long-press progress in
		// the same locked step. This keeps the invariant that a live snapshot
		// never references a deleted item and never carries progress to a
		// successor focus.
		s.clearFocusLocked()
	} else if s.lastDisplacedFocusID == id {
		s.lastDisplacedFocusID = ""
	}
	return nil
}

// SetOccupied marks whether an interactable is currently occupied.
func (s *InteractionFocusSelector) SetOccupied(id string, occupied bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[id]; !ok {
		return ErrUnknownInteractable
	}
	s.occupied[id] = occupied
	return nil
}

// SetAvailable marks whether an interactable can be interacted with.
func (s *InteractionFocusSelector) SetAvailable(id string, available bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[id]
	if !ok {
		return ErrUnknownInteractable
	}
	item.Available = available
	s.items[id] = item
	return nil
}

// eligibleLocked reports whether item passes the spatial, availability and
// occupancy filters. The caller must hold s.mu.
func (s *InteractionFocusSelector) eligibleLocked(item Interactable) bool {
	distanceSquared := item.X*item.X + item.Y*item.Y
	if distanceSquared > s.cfg.Range*s.cfg.Range {
		return false
	}
	angle := math.Abs(math.Atan2(float64(item.Y), float64(item.X)) * 180.0 / math.Pi)
	if angle > float64(s.cfg.MaxAngleDeg)+angleEpsilon {
		return false
	}
	if !item.Available {
		return false
	}
	if s.occupied[item.ID] && item.Exclusive {
		return false
	}
	return true
}

// scoreLocked computes the deterministic score of one eligible item. The
// caller must hold s.mu.
func (s *InteractionFocusSelector) scoreLocked(item Interactable) (int, int, int) {
	distance := int(math.Round(math.Hypot(float64(item.X), float64(item.Y))))
	angle := int(math.Round(math.Abs(math.Atan2(float64(item.Y), float64(item.X)) * 180.0 / math.Pi)))
	score := item.Priority*1000 - distance - angle
	if s.occupied[item.ID] && !item.Exclusive {
		score -= s.cfg.OccupiedPenalty
	}
	return score, distance, angle
}

// collectCandidates gathers, scores and sorts every eligible interactable.
// The caller must hold s.mu.
func (s *InteractionFocusSelector) collectCandidates() []focusCandidate {
	candidates := make([]focusCandidate, 0, len(s.items))
	for _, item := range s.items {
		if !s.eligibleLocked(item) {
			continue
		}
		score, distance, angle := s.scoreLocked(item)
		candidates = append(candidates, focusCandidate{
			item:     item,
			score:    score,
			distance: distance,
			angle:    angle,
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].item.ID < candidates[j].item.ID
	})
	return candidates
}

func (s *InteractionFocusSelector) findCandidateLocked(id string, candidates []focusCandidate) (focusCandidate, bool) {
	for _, candidate := range candidates {
		if candidate.item.ID == id {
			return candidate, true
		}
	}
	return focusCandidate{}, false
}

// applyFocusLocked installs candidate as the current focus and arms a fresh
// hysteresis window. Progress is cleared in the same locked step so a switch
// can never carry old long-press progress to the new focus.
func (s *InteractionFocusSelector) applyFocusLocked(candidate focusCandidate) {
	s.focusID = candidate.item.ID
	s.score = candidate.score
	s.progress = 0
	s.hysteresis = s.cfg.HysteresisFrames
	s.switches++
}

func (s *InteractionFocusSelector) clearFocusLocked() {
	s.focusID = ""
	s.score = 0
	s.progress = 0
	s.hysteresis = 0
	s.lastDisplacedFocusID = ""
}

func (s *InteractionFocusSelector) tickHysteresisLocked() {
	if s.hysteresis > 0 {
		s.hysteresis--
	}
}

// pruneFrameCountsLocked drops per-frame request counters for frames that can
// never be queried again because the logical frame high-water mark advanced.
func (s *InteractionFocusSelector) pruneFrameCountsLocked(frame int) {
	for countedFrame := range s.pressesInFrame {
		if countedFrame < frame {
			delete(s.pressesInFrame, countedFrame)
		}
	}
}

func (s *InteractionFocusSelector) fillReportLocked(report *FocusReport) {
	report.FocusID = s.focusID
	report.Score = s.score
	report.HysteresisRemaining = s.hysteresis
	report.Progress = s.progress
}

// Evaluate scores all candidates and updates the current focus.
func (s *InteractionFocusSelector) Evaluate(frame int) (FocusReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if frame < 0 {
		s.rejected++
		return FocusReport{Frame: frame}, ErrInvalidRequest
	}
	if frame < s.frame {
		s.rejected++
		return FocusReport{Frame: frame}, ErrFrameRegression
	}
	s.frame = frame
	s.pruneFrameCountsLocked(frame)
	s.capRejectionPending = false
	s.evaluates++

	eligible := s.collectCandidates()

	considered := eligible
	candidateCount := len(eligible)
	if s.cfg.MaxCandidates > 0 && len(considered) > s.cfg.MaxCandidates {
		considered = considered[:s.cfg.MaxCandidates]
		candidateCount = s.cfg.MaxCandidates
	}

	report := FocusReport{Frame: frame, Candidates: candidateCount}

	if len(eligible) == 0 {
		if s.focusID != "" {
			s.clearFocusLocked()
			s.switches++
			report.Switched = true
		}
		report.FocusID = ""
		report.Score = 0
		report.Progress = 0
		report.HysteresisRemaining = 0
		return report, nil
	}

	best := eligible[0]

	if s.focusID == "" {
		s.applyFocusLocked(best)
		report.Switched = true
		s.fillReportLocked(&report)
		return report, nil
	}

	current, currentStillEligible := s.findCandidateLocked(s.focusID, eligible)
	if !currentStillEligible {
		// The committed focus left the candidate set (range/angle change,
		// availability, removal or exclusive occupancy): switch immediately and
		// remember it so a recovered primary is restored without hysteresis.
		s.lastDisplacedFocusID = s.focusID
		s.applyFocusLocked(best)
		report.Switched = true
		s.fillReportLocked(&report)
		return report, nil
	}

	// Refresh the current focus score so occupancy penalties are reflected.
	s.score = current.score

	if best.item.ID == s.focusID {
		s.tickHysteresisLocked()
		s.fillReportLocked(&report)
		return report, nil
	}

	// The previous primary recovered after an invalidation-driven fallback.
	if best.item.ID == s.lastDisplacedFocusID {
		s.lastDisplacedFocusID = ""
		s.applyFocusLocked(best)
		report.Switched = true
		s.fillReportLocked(&report)
		return report, nil
	}

	threshold := current.score + s.cfg.SwitchMargin
	if best.score > threshold || s.hysteresis <= 0 {
		s.applyFocusLocked(best)
		report.Switched = true
		s.fillReportLocked(&report)
		return report, nil
	}

	// Below the switch threshold inside the hysteresis window: hold focus and
	// consume one hysteresis tick.
	s.tickHysteresisLocked()
	s.fillReportLocked(&report)
	return report, nil
}

// Press applies one interaction request to the current focus.
func (s *InteractionFocusSelector) Press(req PressRequest) (PressResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if req.Frame < 0 {
		s.rejected++
		return PressResult{Frame: req.Frame}, ErrInvalidRequest
	}
	if req.Frame < s.frame {
		s.rejected++
		return PressResult{Frame: req.Frame}, ErrFrameRegression
	}

	if s.focusID == "" {
		s.rejected++
		return PressResult{Frame: req.Frame}, ErrNoFocus
	}

	current, exists := s.items[s.focusID]
	if !exists || !s.eligibleLocked(current) {
		// Stale committed focus after a direct mutation: fail closed without
		// touching the budget and clear the bound progress atomically.
		s.clearFocusLocked()
		s.rejected++
		return PressResult{Frame: req.Frame}, ErrNoFocus
	}

	if s.pressesInFrame[req.Frame] >= s.cfg.MaxRequestsPerFrame {
		s.rejected++
		s.capRejectionPending = true
		return PressResult{Frame: req.Frame}, ErrFrameBudget
	}
	if s.budget <= 0 {
		s.rejected++
		return PressResult{Frame: req.Frame}, ErrNoBudget
	}

	cappedPending := s.capRejectionPending
	s.capRejectionPending = false

	s.presses++
	s.pressesInFrame[req.Frame]++
	s.budget--
	if req.Frame > s.frame {
		s.frame = req.Frame
		s.pruneFrameCountsLocked(req.Frame)
	}

	s.progress++
	completed := false
	reportedProgress := s.progress
	if s.progress >= s.cfg.LongPressFrames {
		completed = true
		s.completions++
		s.progress = 0
		if cappedPending {
			reportedProgress = s.cfg.LongPressFrames
		} else {
			reportedProgress = 0
		}
	}

	return PressResult{
		Frame:     req.Frame,
		ItemID:    s.focusID,
		Progress:  reportedProgress,
		Completed: completed,
		Budget:    s.budget,
	}, nil
}

// Focus returns the current focus identifier when one exists.
func (s *InteractionFocusSelector) Focus() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.focusID, s.focusID != ""
}

// Progress returns the current long-press progress.
func (s *InteractionFocusSelector) Progress() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

// HysteresisRemaining returns the remaining hysteresis frames.
func (s *InteractionFocusSelector) HysteresisRemaining() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hysteresis
}

// Budget returns the remaining interaction budget.
func (s *InteractionFocusSelector) Budget() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.budget
}

// focusSnapshot is the versioned, absolute-state serialization.
type focusSnapshot struct {
	Magic                string                  `json:"magic"`
	Version              int                     `json:"version"`
	Frame                int                     `json:"frame"`
	Items                map[string]Interactable `json:"items"`
	Occupied             map[string]bool         `json:"occupied"`
	FocusID              string                  `json:"focusID"`
	Score                int                     `json:"score"`
	Progress             int                     `json:"progress"`
	Hysteresis           int                     `json:"hysteresis"`
	Budget               int                     `json:"budget"`
	PressesInFrame       map[int]int             `json:"pressesInFrame"`
	LastDisplacedFocusID string                  `json:"lastDisplacedFocusID,omitempty"`
	Evaluates            int                     `json:"evaluates"`
	Switches             int                     `json:"switches"`
	Presses              int                     `json:"presses"`
	Completions          int                     `json:"completions"`
	Rejected             int                     `json:"rejected"`
}

func (snap focusSnapshot) validate() error {
	if snap.Magic != snapshotMagic || snap.Version != snapshotVersion {
		return errors.New("unknown snapshot magic or version")
	}
	if snap.Frame < 0 || snap.Progress < 0 || snap.Hysteresis < 0 || snap.Budget < 0 {
		return errors.New("snapshot contains negative counters")
	}
	for id, item := range snap.Items {
		if id == "" || item.ID != id || item.Priority < 0 {
			return errors.New("snapshot item table is inconsistent")
		}
	}
	if snap.FocusID != "" {
		if _, ok := snap.Items[snap.FocusID]; !ok {
			return errors.New("snapshot focus is missing from item table")
		}
	}
	for frame, count := range snap.PressesInFrame {
		if frame < 0 || count < 0 {
			return errors.New("snapshot frame request counts are invalid")
		}
	}
	return nil
}

// Snapshot exports the full selector state.
func (s *InteractionFocusSelector) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snap := focusSnapshot{
		Magic:                snapshotMagic,
		Version:              snapshotVersion,
		Frame:                s.frame,
		Items:                make(map[string]Interactable, len(s.items)),
		Occupied:             make(map[string]bool, len(s.occupied)),
		PressesInFrame:       make(map[int]int, len(s.pressesInFrame)),
		FocusID:              s.focusID,
		Score:                s.score,
		Progress:             s.progress,
		Hysteresis:           s.hysteresis,
		Budget:               s.budget,
		LastDisplacedFocusID: s.lastDisplacedFocusID,
		Evaluates:            s.evaluates,
		Switches:             s.switches,
		Presses:              s.presses,
		Completions:          s.completions,
		Rejected:             s.rejected,
	}
	for id, item := range s.items {
		snap.Items[id] = item
	}
	for id, occupied := range s.occupied {
		snap.Occupied[id] = occupied
	}
	for frame, count := range s.pressesInFrame {
		snap.PressesInFrame[frame] = count
	}

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the full selector state from a snapshot.
func (s *InteractionFocusSelector) Restore(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: empty snapshot", ErrBadSnapshot)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var snap focusSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := snap.validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	s.frame = snap.Frame
	s.items = snap.Items
	s.occupied = snap.Occupied
	s.pressesInFrame = snap.PressesInFrame
	if s.items == nil {
		s.items = make(map[string]Interactable)
	}
	if s.occupied == nil {
		s.occupied = make(map[string]bool)
	}
	if s.pressesInFrame == nil {
		s.pressesInFrame = make(map[int]int)
	}
	s.focusID = snap.FocusID
	s.score = snap.Score
	s.progress = snap.Progress
	s.hysteresis = snap.Hysteresis
	s.budget = snap.Budget
	s.lastDisplacedFocusID = snap.LastDisplacedFocusID
	s.evaluates = snap.Evaluates
	s.switches = snap.Switches
	s.presses = snap.Presses
	s.completions = snap.Completions
	s.rejected = snap.Rejected
	s.capRejectionPending = false
	return nil
}

// Stats reports cumulative counters plus current focus values.
func (s *InteractionFocusSelector) Stats() FocusStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return FocusStats{
		Evaluates:   s.evaluates,
		Switches:    s.switches,
		Presses:     s.presses,
		Completions: s.completions,
		Rejected:    s.rejected,
		Frame:       s.frame,
		Budget:      s.budget,
		FocusID:     s.focusID,
		Progress:    s.progress,
	}
}
