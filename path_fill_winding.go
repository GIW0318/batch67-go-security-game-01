package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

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

const (
	hardMaxSpansPerPath = 4096
	maxFlattenDepth     = 32
	maxFramePixels      = 1 << 26
	snapshotVersion     = uint32(1)
	snapshotMagic       = "PFW-SNAP"
)

var snapshotMagicBytes = []byte(snapshotMagic)

type pathState uint8

const (
	pathPending pathState = iota
	pathFilled
	pathRejected
)

type pathEntry struct {
	path  Path
	spans []Span
	state pathState
}

// PathFillWinding owns path registration, flattening, winding template
// accumulation and coverage reduction.
type PathFillWinding struct {
	cfg FillConfig

	mu sync.RWMutex

	frameStarted bool
	frameID      int
	width        int
	height       int

	rule         FillRule
	ruleSelected bool

	paths     map[int]*pathEntry
	pathOrder []int

	template []int
	pixels   []bool
	resolved bool

	rejected []int
	stats    FillStats
}

// NewPathFillWinding builds an engine with the given tolerance and limits.
func NewPathFillWinding(cfg FillConfig) *PathFillWinding {
	return &PathFillWinding{cfg: cfg, paths: make(map[int]*pathEntry)}
}

// Config returns the tolerance and limits the engine was built with.
func (w *PathFillWinding) Config() FillConfig {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.cfg
}

func validConfig(cfg FillConfig) bool {
	if math.IsNaN(cfg.Tolerance) || math.IsInf(cfg.Tolerance, 0) || cfg.Tolerance <= 0 {
		return false
	}
	if cfg.MaxSpansPerPath <= 0 || cfg.MaxPassesPerFrame <= 0 {
		return false
	}
	return cfg.TemplateBits >= 2 && cfg.TemplateBits <= 16
}

func validFrameExtent(width, height int) bool {
	if width <= 0 || height <= 0 {
		return false
	}
	if int64(width) > math.MaxInt64/int64(height) {
		return false
	}
	return int64(width)*int64(height) <= maxFramePixels
}

func (w *PathFillWinding) clearLocked() {
	w.frameStarted = false
	w.frameID = 0
	w.width = 0
	w.height = 0
	w.rule = RuleNonZero
	w.ruleSelected = false
	w.paths = make(map[int]*pathEntry)
	w.pathOrder = nil
	w.template = nil
	w.pixels = nil
	w.resolved = false
	w.rejected = nil
	w.stats = FillStats{}
}

// BeginFrame opens one frame and clears the winding template and coverage.
func (w *PathFillWinding) BeginFrame(frameID, width, height int) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) {
		return ErrInvalidConfig
	}
	if frameID < 0 || !validFrameExtent(width, height) {
		return ErrInvalidFrame
	}

	w.frameStarted = true
	w.frameID = frameID
	w.width = width
	w.height = height
	w.rule = RuleNonZero
	w.ruleSelected = false
	w.paths = make(map[int]*pathEntry)
	w.pathOrder = nil
	w.template = make([]int, width*height)
	w.pixels = nil
	w.resolved = false
	w.rejected = nil
	w.stats = FillStats{FrameID: frameID}
	return nil
}

func clonePath(path Path) Path {
	out := Path{ID: path.ID}
	if path.Subpaths != nil {
		out.Subpaths = make([]Subpath, len(path.Subpaths))
		for i, sub := range path.Subpaths {
			out.Subpaths[i] = sub
			if sub.Curves != nil {
				out.Subpaths[i].Curves = make([]Curve, len(sub.Curves))
				copy(out.Subpaths[i].Curves, sub.Curves)
			}
		}
	}
	return out
}

func finitePt(p Pt) bool {
	return !math.IsNaN(p.X) && !math.IsInf(p.X, 0) && !math.IsNaN(p.Y) && !math.IsInf(p.Y, 0)
}

func validPathGeometry(path Path) bool {
	if path.ID < 0 || len(path.Subpaths) == 0 {
		return false
	}
	for _, sub := range path.Subpaths {
		if !finitePt(sub.Start) {
			return false
		}
		for _, curve := range sub.Curves {
			if !finitePt(curve.To) {
				return false
			}
			switch curve.Op {
			case OpLine:
			case OpQuad:
				if !finitePt(curve.Ctrl[0]) {
					return false
				}
			case OpCubic:
				if !finitePt(curve.Ctrl[0]) || !finitePt(curve.Ctrl[1]) {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

type flattener struct {
	pathID       int
	height       int
	tolerance    float64
	maxSegments  int
	maxSpans     int
	spans        []Span
	segments     int
	subpath      int
	failedBudget bool
}

func (f *flattener) addSegment(a, b Pt) {
	if f.failedBudget {
		return
	}
	f.segments++
	if f.segments > f.maxSegments {
		f.failedBudget = true
		return
	}
	dy := b.Y - a.Y
	if dy == 0 {
		return
	}

	minY, maxY := a.Y, b.Y
	if minY > maxY {
		minY, maxY = maxY, minY
	}
	r0 := firstSampleRow(minY, f.height)
	r1 := firstSampleRow(maxY, f.height)
	if r0 >= r1 {
		return
	}

	dir := 1
	if dy < 0 {
		dir = -1
	}
	slope := (b.X - a.X) / dy
	for row := r0; row < r1; row++ {
		centerY := float64(row) + 0.5
		x := a.X + (centerY-a.Y)*slope
		if math.IsNaN(x) || math.IsInf(x, 0) {
			f.failedBudget = true
			return
		}
		if len(f.spans) >= f.maxSpans {
			f.failedBudget = true
			return
		}
		f.spans = append(f.spans, Span{
			PathID:  f.pathID,
			Subpath: f.subpath,
			Row:     row,
			X:       x,
			Dir:     dir,
			Order:   len(f.spans),
		})
	}
}

// firstSampleRow returns the first pixel row whose center has y >= value.
func firstSampleRow(y float64, height int) int {
	v := math.Ceil(y - 0.5)
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= float64(height) {
		return height
	}
	return int(v)
}

func midpoint(a, b Pt) Pt {
	return Pt{X: a.X + (b.X-a.X)/2, Y: a.Y + (b.Y-a.Y)/2}
}

func distanceToChord(p, a, b Pt) float64 {
	dx := b.X - a.X
	dy := b.Y - a.Y
	length := math.Hypot(dx, dy)
	if length == 0 {
		return math.Hypot(p.X-a.X, p.Y-a.Y)
	}
	cross := math.Abs((p.X-a.X)*dy - (p.Y-a.Y)*dx)
	return cross / length
}

func between(y, lo, hi float64) bool {
	return y >= lo && y <= hi
}

func quadYMonotone(a, c, b Pt) bool {
	lo, hi := a.Y, b.Y
	if lo > hi {
		lo, hi = hi, lo
	}
	return between(c.Y, lo, hi)
}

func cubicYMonotone(a, c0, c1, b Pt) bool {
	lo, hi := a.Y, b.Y
	if lo > hi {
		lo, hi = hi, lo
	}
	return between(c0.Y, lo, hi) && between(c1.Y, lo, hi)
}

func (f *flattener) quad(a, c, b Pt, depth int) {
	if f.failedBudget {
		return
	}
	if depth >= maxFlattenDepth || distanceToChord(c, a, b) <= f.tolerance && quadYMonotone(a, c, b) {
		f.addSegment(a, b)
		return
	}
	ac := midpoint(a, c)
	cb := midpoint(c, b)
	cc := midpoint(ac, cb)
	f.quad(a, ac, cc, depth+1)
	f.quad(cc, cb, b, depth+1)
}

func (f *flattener) cubic(a, c0, c1, b Pt, depth int) {
	if f.failedBudget {
		return
	}
	flat := distanceToChord(c0, a, b)
	if d := distanceToChord(c1, a, b); d > flat {
		flat = d
	}
	if depth >= maxFlattenDepth || flat <= f.tolerance && cubicYMonotone(a, c0, c1, b) {
		f.addSegment(a, b)
		return
	}
	p01 := midpoint(a, c0)
	p12 := midpoint(c0, c1)
	p23 := midpoint(c1, b)
	p012 := midpoint(p01, p12)
	p123 := midpoint(p12, p23)
	p0123 := midpoint(p012, p123)
	f.cubic(a, p01, p012, p0123, depth+1)
	f.cubic(p0123, p123, p23, b, depth+1)
}

func (w *PathFillWinding) flattenLocked(path Path) ([]Span, bool) {
	limit := w.cfg.MaxSpansPerPath
	if limit > hardMaxSpansPerPath {
		limit = hardMaxSpansPerPath
	}
	f := &flattener{
		pathID:      path.ID,
		height:      w.height,
		tolerance:   w.cfg.Tolerance,
		maxSegments: limit,
		maxSpans:    limit,
	}
	for i, sub := range path.Subpaths {
		if f.failedBudget {
			break
		}
		f.subpath = i
		current := sub.Start
		for _, curve := range sub.Curves {
			if f.failedBudget {
				break
			}
			switch curve.Op {
			case OpLine:
				f.addSegment(current, curve.To)
			case OpQuad:
				f.quad(current, curve.Ctrl[0], curve.To, 0)
			case OpCubic:
				f.cubic(current, curve.Ctrl[0], curve.Ctrl[1], curve.To, 0)
			}
			current = curve.To
		}
		if !f.failedBudget {
			f.addSegment(current, sub.Start)
		}
	}
	if f.failedBudget {
		return nil, false
	}
	sort.SliceStable(f.spans, func(i, j int) bool {
		if f.spans[i].Row != f.spans[j].Row {
			return f.spans[i].Row < f.spans[j].Row
		}
		if f.spans[i].X != f.spans[j].X {
			return f.spans[i].X > f.spans[j].X
		}
		return f.spans[i].Order < f.spans[j].Order
	})
	for i := range f.spans {
		f.spans[i].Order = i
	}
	return f.spans, true
}

func (w *PathFillWinding) rejectLocked(entry *pathEntry) {
	if entry.state == pathRejected {
		return
	}
	entry.state = pathRejected
	w.rejected = append(w.rejected, entry.path.ID)
	w.stats.Rejected++
}

func (w *PathFillWinding) invalidateCoverageLocked() {
	w.pixels = nil
	w.resolved = false
	w.stats.Covered = 0
}

// AddPath validates and registers one outline, flattening it into spans.
func (w *PathFillWinding) AddPath(path Path) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.frameStarted {
		return ErrNoFrame
	}
	if !validPathGeometry(path) {
		return ErrInvalidPath
	}
	if _, exists := w.paths[path.ID]; exists {
		return ErrInvalidPath
	}

	owned := clonePath(path)
	spans, ok := w.flattenLocked(owned)
	entry := &pathEntry{path: owned, spans: spans, state: pathPending}
	if !ok {
		entry.spans = nil
		entry.state = pathRejected
	}

	w.paths[path.ID] = entry
	w.pathOrder = append(w.pathOrder, path.ID)
	w.stats.Paths++
	w.stats.Spans += len(entry.spans)
	if entry.state == pathRejected {
		w.rejected = append(w.rejected, path.ID)
		w.stats.Rejected++
	}
	if len(entry.spans) != 0 {
		w.invalidateCoverageLocked()
	}
	return nil
}

// Flatten returns the monotone spans produced for one registered path.
func (w *PathFillWinding) Flatten(pathID int) ([]Span, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if !w.frameStarted {
		return nil, ErrNoFrame
	}
	entry, ok := w.paths[pathID]
	if !ok {
		return nil, ErrUnknownPath
	}
	out := make([]Span, len(entry.spans))
	copy(out, entry.spans)
	return out, nil
}

func crossingPixel(x float64, width int) int {
	v := math.Ceil(x - 0.5)
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= float64(width) {
		return width
	}
	return int(v)
}

func (w *PathFillWinding) walkPathLocked(spans []Span, apply bool) bool {
	minValue := -(1 << (w.cfg.TemplateBits - 1))
	maxValue := (1 << (w.cfg.TemplateBits - 1)) - 1

	for i := 0; i < len(spans); {
		row := spans[i].Row
		rowBase := row * w.width
		cursor := 0
		running := 0

		walkInterval := func(from, to int) bool {
			if running == 0 {
				return true
			}
			for x := from; x < to; x++ {
				idx := rowBase + x
				if apply {
					w.template[idx] += running
				} else {
					value := w.template[idx] + running
					if value < minValue || value > maxValue {
						return false
					}
				}
			}
			return true
		}

		ok := true
		for i < len(spans) && spans[i].Row == row {
			pixel := crossingPixel(spans[i].X, w.width)
			if pixel > cursor {
				if !walkInterval(cursor, pixel) {
					ok = false
					break
				}
				cursor = pixel
			}
			running += spans[i].Dir
			i++
		}
		if ok && cursor < w.width {
			ok = walkInterval(cursor, w.width)
		}

		if !ok {
			return false
		}
		if i >= len(spans) {
			break
		}
	}

	return true
}

func (w *PathFillWinding) applyPathLocked(entry *pathEntry) bool {
	spans := make([]Span, len(entry.spans))
	copy(spans, entry.spans)
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Row != spans[j].Row {
			return spans[i].Row < spans[j].Row
		}
		if spans[i].X != spans[j].X {
			return spans[i].X < spans[j].X
		}
		return spans[i].Order < spans[j].Order
	})
	if !w.walkPathLocked(spans, false) {
		return false
	}
	return w.walkPathLocked(spans, true)
}

// Fill accumulates the template of every pending path that fits the pass
// budget and returns how many paths were filled.
func (w *PathFillWinding) Fill(rule FillRule) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.frameStarted {
		return 0, ErrNoFrame
	}
	if rule != RuleNonZero && rule != RuleEvenOdd {
		return 0, ErrInvalidConfig
	}

	w.rule = rule
	w.ruleSelected = true
	w.invalidateCoverageLocked()

	remaining := w.cfg.MaxPassesPerFrame
	filled := 0

	for _, id := range w.pathOrder {
		entry := w.paths[id]
		if entry == nil || entry.state != pathPending {
			continue
		}

		cost := len(entry.spans)
		if cost > w.cfg.MaxPassesPerFrame {
			w.rejectLocked(entry)
			continue
		}
		if cost > remaining {
			break
		}
		if !w.applyPathLocked(entry) {
			w.rejectLocked(entry)
			continue
		}
		entry.state = pathFilled
		w.stats.Filled++
		w.stats.Passes += cost
		remaining -= cost
		filled++
	}

	w.stats.Deferred = 0
	for _, id := range w.pathOrder {
		if entry := w.paths[id]; entry != nil && entry.state == pathPending {
			w.stats.Deferred++
		}
	}
	return filled, nil
}

func insideRule(value int, rule FillRule) bool {
	if rule == RuleEvenOdd {
		return value%2 != 0
	}
	return value != 0
}

// Resolve reduces the winding template with the selected rule.
func (w *PathFillWinding) Resolve() (Coverage, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.frameStarted {
		return Coverage{}, ErrNoFrame
	}
	if !w.ruleSelected {
		return Coverage{}, ErrNoRule
	}

	pixels := make([]bool, len(w.template))
	covered := 0
	for i, value := range w.template {
		if insideRule(value, w.rule) {
			pixels[i] = true
			covered++
		}
	}
	w.pixels = pixels
	w.resolved = true
	w.stats.Covered = covered

	cov := Coverage{
		FrameID:  w.frameID,
		Width:    w.width,
		Height:   w.height,
		Rule:     w.rule,
		Pixels:   make([]bool, len(pixels)),
		Template: make([]int, len(w.template)),
	}
	copy(cov.Pixels, pixels)
	copy(cov.Template, w.template)
	return cov, nil
}

// Pixel reports whether one pixel of the resolved frame is inside the fill.
func (w *PathFillWinding) Pixel(x, y int) (bool, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if !w.frameStarted || !w.ruleSelected || x < 0 || y < 0 || x >= w.width || y >= w.height {
		return false, false
	}
	idx := y*w.width + x
	if w.resolved && len(w.pixels) == len(w.template) {
		return w.pixels[idx], true
	}
	return insideRule(w.template[idx], w.rule), true
}

// Template returns the winding value of one pixel of the resolved frame.
func (w *PathFillWinding) Template(x, y int) (int, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if !w.frameStarted || !w.ruleSelected || x < 0 || y < 0 || x >= w.width || y >= w.height {
		return 0, false
	}
	return w.template[y*w.width+x], true
}

// Spans returns the cached spans of one registered path.
func (w *PathFillWinding) Spans(pathID int) ([]Span, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if !w.frameStarted {
		return nil, false
	}
	entry, ok := w.paths[pathID]
	if !ok {
		return nil, false
	}
	out := make([]Span, len(entry.spans))
	copy(out, entry.spans)
	return out, true
}

// Rejected returns the identifiers of the paths that were not filled.
func (w *PathFillWinding) Rejected() []int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make([]int, len(w.rejected))
	copy(out, w.rejected)
	return out
}

// Stats reports the counters of the current frame.
func (w *PathFillWinding) Stats() FillStats {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.stats
}

type snapshotPath struct {
	Path  Path      `json:"path"`
	Spans []Span    `json:"spans"`
	State pathState `json:"state"`
}

type snapshotState struct {
	Version      uint32         `json:"version"`
	Config       FillConfig     `json:"config"`
	FrameStarted bool           `json:"frame_started"`
	FrameID      int            `json:"frame_id"`
	Width        int            `json:"width"`
	Height       int            `json:"height"`
	Rule         FillRule       `json:"rule"`
	RuleSelected bool           `json:"rule_selected"`
	Resolved     bool           `json:"resolved"`
	Template     []int          `json:"template"`
	Pixels       []bool         `json:"pixels"`
	Paths        []snapshotPath `json:"paths"`
	Rejected     []int          `json:"rejected"`
	Stats        FillStats      `json:"stats"`
}

func cloneSpans(spans []Span) []Span {
	out := make([]Span, len(spans))
	copy(out, spans)
	return out
}

func (w *PathFillWinding) snapshotLocked() snapshotState {
	st := snapshotState{
		Version:      snapshotVersion,
		Config:       w.cfg,
		FrameStarted: w.frameStarted,
		FrameID:      w.frameID,
		Width:        w.width,
		Height:       w.height,
		Rule:         w.rule,
		RuleSelected: w.ruleSelected,
		Resolved:     w.resolved,
		Template:     make([]int, len(w.template)),
		Pixels:       make([]bool, len(w.pixels)),
		Stats:        w.stats,
	}
	copy(st.Template, w.template)
	copy(st.Pixels, w.pixels)
	st.Paths = make([]snapshotPath, 0, len(w.pathOrder))
	for _, id := range w.pathOrder {
		entry := w.paths[id]
		st.Paths = append(st.Paths, snapshotPath{
			Path:  clonePath(entry.path),
			Spans: cloneSpans(entry.spans),
			State: entry.state,
		})
	}
	st.Rejected = make([]int, len(w.rejected))
	copy(st.Rejected, w.rejected)
	return st
}

// Snapshot exports the frame, path table, span table, template reference
// values, coverage, fill cursor, rejected table and stats.
func (w *PathFillWinding) Snapshot() ([]byte, error) {
	w.mu.RLock()
	st := w.snapshotLocked()
	w.mu.RUnlock()

	payload, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)

	headerLen := len(snapshotMagicBytes) + 4 + 8 + len(sum)
	out := make([]byte, headerLen+len(payload))
	pos := copy(out, snapshotMagicBytes)
	binary.BigEndian.PutUint32(out[pos:], snapshotVersion)
	pos += 4
	binary.BigEndian.PutUint64(out[pos:], uint64(len(payload)))
	pos += 8
	copy(out[pos:], sum[:])
	pos += len(sum)
	copy(out[pos:], payload)
	return out, nil
}

func validateSnapshot(st snapshotState) bool {
	if st.Version != snapshotVersion || !validConfig(st.Config) {
		return false
	}
	if !st.FrameStarted {
		if len(st.Paths) != 0 || len(st.Template) != 0 || len(st.Pixels) != 0 || st.RuleSelected || st.Resolved {
			return false
		}
		if st.Stats != (FillStats{}) || len(st.Rejected) != 0 {
			return false
		}
		return true
	}
	if st.FrameID < 0 || !validFrameExtent(st.Width, st.Height) {
		return false
	}
	n := st.Width * st.Height
	if len(st.Template) != n {
		return false
	}
	if st.Rule != RuleNonZero && st.Rule != RuleEvenOdd {
		return false
	}
	if st.Resolved && !st.RuleSelected {
		return false
	}
	if st.Resolved {
		if len(st.Pixels) != n {
			return false
		}
	} else if len(st.Pixels) != 0 {
		return false
	}
	minValue := -(1 << (st.Config.TemplateBits - 1))
	maxValue := (1 << (st.Config.TemplateBits - 1)) - 1
	for _, value := range st.Template {
		if value < minValue || value > maxValue {
			return false
		}
	}

	seen := make(map[int]struct{}, len(st.Paths))
	totalSpans := 0
	totalPasses := 0
	filled := 0
	rejected := 0
	for _, sp := range st.Paths {
		if !validPathGeometry(sp.Path) || sp.State > pathRejected {
			return false
		}
		if _, exists := seen[sp.Path.ID]; exists {
			return false
		}
		seen[sp.Path.ID] = struct{}{}
		for _, span := range sp.Spans {
			if span.PathID != sp.Path.ID || span.Row < 0 || span.Row >= st.Height || span.Dir != 1 && span.Dir != -1 {
				return false
			}
			if math.IsNaN(span.X) || math.IsInf(span.X, 0) || span.Order < 0 || span.Subpath < 0 || span.Subpath >= len(sp.Path.Subpaths) {
				return false
			}
		}
		if len(sp.Spans) > hardMaxSpansPerPath {
			return false
		}
		totalSpans += len(sp.Spans)
		switch sp.State {
		case pathFilled:
			filled++
			totalPasses += len(sp.Spans)
		case pathRejected:
			rejected++
		}
	}
	if len(st.Rejected) != rejected {
		return false
	}
	rejectedIDs := make(map[int]struct{}, len(st.Rejected))
	for _, id := range st.Rejected {
		if _, ok := rejectedIDs[id]; ok {
			return false
		}
		rejectedIDs[id] = struct{}{}
		entry, ok := findSnapshotPath(st.Paths, id)
		if !ok || entry.State != pathRejected {
			return false
		}
	}
	if st.Stats.FrameID != st.FrameID || st.Stats.Paths != len(st.Paths) ||
		st.Stats.Filled != filled || st.Stats.Rejected != rejected ||
		st.Stats.Spans != totalSpans || st.Stats.Passes != totalPasses {
		return false
	}
	if st.Resolved {
		covered := 0
		for _, in := range st.Pixels {
			if in {
				covered++
			}
		}
		if st.Stats.Covered != covered {
			return false
		}
	} else if st.Stats.Covered != 0 {
		return false
	}
	return true
}

func findSnapshotPath(paths []snapshotPath, id int) (snapshotPath, bool) {
	for _, p := range paths {
		if p.Path.ID == id {
			return p, true
		}
	}
	return snapshotPath{}, false
}

// Restore replaces the whole engine state from a snapshot.
func (w *PathFillWinding) Restore(data []byte) error {
	if len(data) < len(snapshotMagicBytes)+4+8+sha256.Size {
		return ErrBadSnapshot
	}
	if !bytes.Equal(data[:len(snapshotMagicBytes)], snapshotMagicBytes) {
		return ErrBadSnapshot
	}
	pos := len(snapshotMagicBytes)
	if binary.BigEndian.Uint32(data[pos:]) != snapshotVersion {
		return ErrBadSnapshot
	}
	pos += 4
	payloadLen := binary.BigEndian.Uint64(data[pos:])
	pos += 8
	if payloadLen > uint64(len(data)-pos-sha256.Size) {
		return ErrBadSnapshot
	}
	sum := data[pos : pos+sha256.Size]
	pos += sha256.Size
	payload := data[pos : pos+int(payloadLen)]
	want := sha256.Sum256(payload)
	if !bytes.Equal(sum, want[:]) {
		return ErrBadSnapshot
	}
	if len(data) != pos+int(payloadLen) {
		return ErrBadSnapshot
	}

	var st snapshotState
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return ErrBadSnapshot
	}
	if !validateSnapshot(st) {
		return ErrBadSnapshot
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.cfg = st.Config
	w.frameStarted = st.FrameStarted
	w.frameID = st.FrameID
	w.width = st.Width
	w.height = st.Height
	w.rule = st.Rule
	w.ruleSelected = st.RuleSelected
	w.resolved = st.Resolved
	w.template = st.Template
	w.pixels = st.Pixels
	w.rejected = st.Rejected
	w.stats = st.Stats
	w.paths = make(map[int]*pathEntry, len(st.Paths))
	w.pathOrder = make([]int, 0, len(st.Paths))
	for _, sp := range st.Paths {
		entry := &pathEntry{path: sp.Path, spans: sp.Spans, state: sp.State}
		w.paths[sp.Path.ID] = entry
		w.pathOrder = append(w.pathOrder, sp.Path.ID)
	}
	return nil
}

// Reset drops the frame, paths, spans, template and coverage but keeps the
// configured tolerance and limits.
func (w *PathFillWinding) Reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.clearLocked()
}
