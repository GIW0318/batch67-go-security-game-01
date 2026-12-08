package task

import (
	"errors"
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

	pressesInFrame map[int]int

	evaluates   int
	switches    int
	presses     int
	completions int
	rejected    int
}

// NewInteractionFocusSelector builds a selector with the given bounds.
func NewInteractionFocusSelector(cfg FocusConfig) *InteractionFocusSelector {
	return &InteractionFocusSelector{cfg: cfg}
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
	return errNotImplemented
}

// Remove deletes one interactable from the candidate pool.
func (s *InteractionFocusSelector) Remove(id string) error {
	return errNotImplemented
}

// SetOccupied marks whether an interactable is currently occupied.
func (s *InteractionFocusSelector) SetOccupied(id string, occupied bool) error {
	return errNotImplemented
}

// SetAvailable marks whether an interactable can be interacted with.
func (s *InteractionFocusSelector) SetAvailable(id string, available bool) error {
	return errNotImplemented
}

// Evaluate scores all candidates and updates the current focus.
func (s *InteractionFocusSelector) Evaluate(frame int) (FocusReport, error) {
	return FocusReport{}, errNotImplemented
}

// Press applies one interaction request to the current focus.
func (s *InteractionFocusSelector) Press(req PressRequest) (PressResult, error) {
	return PressResult{}, errNotImplemented
}

// Focus returns the current focus identifier when one exists.
func (s *InteractionFocusSelector) Focus() (string, bool) {
	return "", false
}

// Progress returns the current long-press progress.
func (s *InteractionFocusSelector) Progress() int {
	return 0
}

// HysteresisRemaining returns the remaining hysteresis frames.
func (s *InteractionFocusSelector) HysteresisRemaining() int {
	return 0
}

// Budget returns the remaining interaction budget.
func (s *InteractionFocusSelector) Budget() int {
	return 0
}

// Snapshot exports the full selector state.
func (s *InteractionFocusSelector) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full selector state from a snapshot.
func (s *InteractionFocusSelector) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports cumulative counters plus current focus values.
func (s *InteractionFocusSelector) Stats() FocusStats {
	return FocusStats{}
}
