package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while opening frames, registering outlines, flattening
// curves, accumulating winding templates and exchanging snapshots.
var (
	ErrInvalidConfig = errors.New("invalid fill config")
	ErrInvalidFrame  = errors.New("invalid fill frame")
	ErrNoFrame       = errors.New("fill frame not begun")
	ErrInvalidPath   = errors.New("invalid fill path")
	ErrUnknownPath   = errors.New("unknown fill path")
	ErrNoRule        = errors.New("fill rule not selected")
	ErrBadSnapshot   = errors.New("malformed fill snapshot")
)

// FillRule selects how the winding template is reduced to coverage.
type FillRule int

// Fill rules understood by the engine.
const (
	RuleNonZero FillRule = iota
	RuleEvenOdd
)

// CurveOp is the kind of one outline command.
type CurveOp int

// Outline command kinds.
const (
	OpLine CurveOp = iota
	OpQuad
	OpCubic
)

// Pt is one two dimensional outline coordinate.
type Pt struct{ X, Y float64 }

// Curve is one outline command that ends at To.
type Curve struct {
	Op   CurveOp
	Ctrl [2]Pt
	To   Pt
}

// Subpath is one connected contour of an outline.
type Subpath struct {
	Start  Pt
	Curves []Curve
	Closed bool
}

// Path is one registered outline.
type Path struct {
	ID       int
	Subpaths []Subpath
}

// Span is one monotone row crossing together with its direction sign.
type Span struct {
	PathID  int
	Subpath int
	Row     int
	X       float64
	Dir     int
	Order   int
}

// FillConfig carries the flatten tolerance and the hard limits.
type FillConfig struct {
	Tolerance         float64
	MaxSpansPerPath   int
	MaxPassesPerFrame int
	TemplateBits      int
}

// Coverage is one reduced frame.
type Coverage struct {
	FrameID  int
	Width    int
	Height   int
	Rule     FillRule
	Pixels   []bool
	Template []int
}

// FillStats reports the counters of the current frame.
type FillStats struct {
	FrameID  int
	Paths    int
	Filled   int
	Rejected int
	Deferred int
	Spans    int
	Passes   int
	Covered  int
}

// PathFillWinding owns path registration, flattening, winding template
// accumulation and coverage reduction.
type PathFillWinding struct {
	cfg FillConfig
	mu  sync.Mutex
}

// NewPathFillWinding builds an engine with the given tolerance and limits.
func NewPathFillWinding(cfg FillConfig) *PathFillWinding {
	return &PathFillWinding{cfg: cfg}
}

// Config returns the tolerance and limits the engine was built with.
func (w *PathFillWinding) Config() FillConfig {
	return w.cfg
}

// BeginFrame opens one frame and clears the winding template and coverage.
func (w *PathFillWinding) BeginFrame(frameID, width, height int) error {
	return errNotImplemented
}

// AddPath validates and registers one outline, flattening it into spans.
func (w *PathFillWinding) AddPath(path Path) error {
	return errNotImplemented
}

// Flatten returns the monotone spans produced for one registered path.
func (w *PathFillWinding) Flatten(pathID int) ([]Span, error) {
	return nil, errNotImplemented
}

// Fill accumulates the template of every pending path that fits the pass
// budget and returns how many paths were filled.
func (w *PathFillWinding) Fill(rule FillRule) (int, error) {
	return 0, errNotImplemented
}

// Resolve reduces the winding template with the selected rule.
func (w *PathFillWinding) Resolve() (Coverage, error) {
	return Coverage{}, errNotImplemented
}

// Pixel reports whether one pixel of the resolved frame is inside the fill.
func (w *PathFillWinding) Pixel(x, y int) (bool, bool) {
	return false, false
}

// Template returns the winding value of one pixel of the resolved frame.
func (w *PathFillWinding) Template(x, y int) (int, bool) {
	return 0, false
}

// Spans returns the cached spans of one registered path.
func (w *PathFillWinding) Spans(pathID int) ([]Span, bool) {
	return nil, false
}

// Rejected returns the identifiers of the paths that were not filled.
func (w *PathFillWinding) Rejected() []int {
	return nil
}

// Stats reports the counters of the current frame.
func (w *PathFillWinding) Stats() FillStats {
	return FillStats{}
}

// Snapshot exports the frame, path table, span table, template reference
// values, coverage, fill cursor, rejected table and stats.
func (w *PathFillWinding) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole engine state from a snapshot.
func (w *PathFillWinding) Restore(data []byte) error {
	return errNotImplemented
}

// Reset drops the frame, paths, spans, template and coverage but keeps the
// configured tolerance and limits.
func (w *PathFillWinding) Reset() {}
