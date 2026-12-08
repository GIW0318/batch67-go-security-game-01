package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

// These are acceptance limits, independently of a caller supplied config.
// A config may be smaller, but it cannot make a tile or pixel exceed them.
const (
	maxTileEntriesPerTile = 4096
	maxPixelSamples       = 32
	snapshotMagic         = "GSB67-SPLAT-TILE-ACCUM-v1\n"
	snapshotVersion       = 1
)

// Errors reported while registering splats, preparing a frame and resolving
// pixels.
var (
	ErrInvalidSplat   = errors.New("invalid splat")
	ErrDuplicateSplat = errors.New("splat already registered")
	ErrSplatLimit     = errors.New("splat table is full")
	ErrSplatNotFound  = errors.New("splat not found")
	ErrBadFrame       = errors.New("invalid frame parameters")
	ErrBehindCamera   = errors.New("splat center behind the near plane")
	ErrNoFrame        = errors.New("no built frame")
	ErrTileRange      = errors.New("tile index out of range")
	ErrPixelRange     = errors.New("pixel index out of range")
	ErrBadSnapshot    = errors.New("malformed splat snapshot")
)

// Vec2 is a screen space point.
type Vec2 struct {
	X float64
	Y float64
}

// Vec3 is a point or direction in scene space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Mat3 is a row major three by three matrix.
type Mat3 struct {
	M [9]float64
}

// Splat is one registered gaussian sample.
type Splat struct {
	ID         string
	Center     Vec3
	Covariance Mat3
	Opacity    float64
	Color      Vec3
}

// SplatConfig bounds the splat table, tile tables and pixel accumulation.
type SplatConfig struct {
	MaxSplats           int
	TileSize            int
	TileCapacity        int
	MaxSamplesPerPixel  int
	MaxSplatsPerFrame   int
	TransmittanceCutoff float64
	MinVariance         float64
}

// FrameParams describes one camera and target.
type FrameParams struct {
	Right   Vec3
	Up      Vec3
	Forward Vec3
	FocalX  float64
	FocalY  float64
	Near    float64
	Width   int
	Height  int
}

// Bounds is a tile rectangle covered by one projected splat.
type Bounds struct {
	MinTileX int
	MinTileY int
	MaxTileX int
	MaxTileY int
}

// SplatProjection reports the screen footprint of one splat.
type SplatProjection struct {
	SplatID string
	Center  Vec2
	CovXX   float64
	CovXY   float64
	CovYY   float64
	Depth   float64
	Bounds  Bounds
}

// TileEntry is one splat registered in a tile.
type TileEntry struct {
	SplatID string
	Depth   float64
}

// PixelResult reports the accumulated color and remaining transmittance.
type PixelResult struct {
	Color         Vec3
	Transmittance float64
	Samples       int
	Truncated     bool
}

// FrameReport summarises one built frame.
type FrameReport struct {
	Frame      int
	Projected  int
	Culled     int
	Registered int
	Dropped    int
	Tiles      int
}

// SplatStats summarises the splat table and frame counters.
type SplatStats struct {
	Splats     int
	Frames     int
	Registered int
	Dropped    int
	Rejected   int
}

type tileKey struct {
	X int
	Y int
}

type frameState struct {
	begun       bool
	built       bool
	index       int
	params      FrameParams
	cols        int
	rows        int
	tiles       map[tileKey][]TileEntry
	projections map[string]SplatProjection
	report      FrameReport
}

// SplatTileAccum owns the splat table, the tile sample tables and the
// transmittance accumulator of the current frame.
type SplatTileAccum struct {
	mu         sync.RWMutex
	cfg        SplatConfig
	splats     []Splat
	splatIndex map[string]int
	stats      SplatStats
	frame      frameState
}

// NewSplatTileAccum builds an empty accumulator with the given limits.
func NewSplatTileAccum(cfg SplatConfig) *SplatTileAccum {
	return &SplatTileAccum{
		cfg:        cfg,
		splatIndex: make(map[string]int),
	}
}

// Config returns the limits the accumulator was built with.
func (s *SplatTileAccum) Config() SplatConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// AddSplat validates and registers one splat.
func (s *SplatTileAccum) AddSplat(splat Splat) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validSplat(splat) {
		s.stats.Rejected++
		return ErrInvalidSplat
	}
	if _, exists := s.splatIndex[splat.ID]; exists {
		s.stats.Rejected++
		return ErrDuplicateSplat
	}
	if s.cfg.MaxSplats >= 0 && len(s.splats) >= s.cfg.MaxSplats {
		s.stats.Rejected++
		return ErrSplatLimit
	}

	s.splatIndex[splat.ID] = len(s.splats)
	s.splats = append(s.splats, splat)
	s.stats.Splats = len(s.splats)
	return nil
}

// SplatCount returns the number of registered splats.
func (s *SplatTileAccum) SplatCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.splats)
}

// BeginFrame validates the frame parameters and resets the tile tables.
func (s *SplatTileAccum) BeginFrame(p FrameParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validConfig(s.cfg) {
		return ErrBadFrame
	}
	normalized, err := normalizeFrame(p)
	if err != nil {
		return ErrBadFrame
	}

	nextIndex := s.frame.index + 1
	s.frame = frameState{
		begun:       true,
		index:       nextIndex,
		params:      normalized,
		cols:        tileCount(normalized.Width, s.cfg.TileSize),
		rows:        tileCount(normalized.Height, s.cfg.TileSize),
		tiles:       make(map[tileKey][]TileEntry),
		projections: make(map[string]SplatProjection),
	}
	s.stats.Frames++
	return nil
}

// Project culls and projects one splat into screen space.
func (s *SplatTileAccum) Project(splatID string) (SplatProjection, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if !s.frame.begun {
		return SplatProjection{}, ErrNoFrame
	}
	index, ok := s.splatIndex[splatID]
	if !ok {
		return SplatProjection{}, ErrSplatNotFound
	}
	return projectSplat(s.splats[index], s.frame.params, s.cfg.MinVariance, s.cfg.TileSize)
}

// BuildFrame culls, projects, bins and sorts every splat of the begun frame.
func (s *SplatTileAccum) BuildFrame() (FrameReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.frame.begun {
		return FrameReport{}, ErrNoFrame
	}
	if s.frame.built {
		return s.frame.report, nil
	}

	type candidate struct {
		proj    SplatProjection
		visible bool
	}

	candidates := make([]candidate, 0, len(s.splats))
	report := FrameReport{Frame: s.frame.index}
	for _, splat := range s.splats {
		proj, err := projectSplat(splat, s.frame.params, s.cfg.MinVariance, s.cfg.TileSize)
		if errors.Is(err, ErrBehindCamera) {
			report.Culled++
			continue
		}
		if err != nil {
			report.Culled++
			continue
		}
		report.Projected++
		s.frame.projections[splat.ID] = proj
		candidates = append(candidates, candidate{
			proj:    proj,
			visible: validBounds(proj.Bounds),
		})
	}

	sort.Slice(candidates, func(i, j int) bool {
		return projectionLess(candidates[i].proj, candidates[j].proj)
	})

	limit := s.cfg.MaxSplatsPerFrame
	if limit > len(candidates) {
		limit = len(candidates)
	}
	if limit < 0 {
		limit = 0
	}

	for _, cand := range candidates[:limit] {
		if !cand.visible {
			continue
		}
		b := cand.proj.Bounds
		for ty := b.MinTileY; ty <= b.MaxTileY; ty++ {
			for tx := b.MinTileX; tx <= b.MaxTileX; tx++ {
				key := tileKey{X: tx, Y: ty}
				s.frame.tiles[key] = append(s.frame.tiles[key], TileEntry{
					SplatID: cand.proj.SplatID,
					Depth:   cand.proj.Depth,
				})
			}
		}
	}

	capacity := effectiveTileCapacity(s.cfg)
	kept := make(map[string]struct{}, limit)
	for key, entries := range s.frame.tiles {
		sort.Slice(entries, func(i, j int) bool { return tileEntryLess(entries[i], entries[j]) })
		if len(entries) > capacity {
			entries = entries[:capacity]
			s.frame.tiles[key] = entries
		}
		if len(entries) == 0 {
			delete(s.frame.tiles, key)
			continue
		}
		for _, entry := range entries {
			kept[entry.SplatID] = struct{}{}
		}
	}

	report.Registered = len(kept)
	report.Dropped = len(candidates) - report.Registered
	report.Tiles = len(s.frame.tiles)

	s.stats.Registered += report.Registered
	s.stats.Dropped += report.Dropped
	s.frame.report = report
	s.frame.built = true
	return report, nil
}

// TileSamples lists the samples of one tile ordered by depth and then id.
func (s *SplatTileAccum) TileSamples(tileX, tileY int) ([]TileEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if !s.frame.built {
		return nil, ErrNoFrame
	}
	if tileX < 0 || tileX >= s.frame.cols || tileY < 0 || tileY >= s.frame.rows {
		return nil, ErrTileRange
	}
	entries := s.frame.tiles[tileKey{X: tileX, Y: tileY}]
	result := make([]TileEntry, len(entries))
	copy(result, entries)
	return result, nil
}

// ResolvePixel accumulates the samples of the tile that contains one pixel.
func (s *SplatTileAccum) ResolvePixel(x, y int) (PixelResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if !s.frame.built {
		return PixelResult{}, ErrNoFrame
	}
	if x < 0 || x >= s.frame.params.Width || y < 0 || y >= s.frame.params.Height {
		return PixelResult{}, ErrPixelRange
	}

	tileX := x / s.cfg.TileSize
	tileY := y / s.cfg.TileSize
	entries := s.frame.tiles[tileKey{X: tileX, Y: tileY}]
	pixelX := float64(x)
	pixelY := float64(y)
	maxSamples := effectivePixelSamples(s.cfg)

	result := PixelResult{Transmittance: 1}
	transmittance := 1.0
	for _, entry := range entries {
		if result.Samples >= maxSamples {
			break
		}
		index, ok := s.splatIndex[entry.SplatID]
		if !ok {
			continue
		}
		proj, ok := s.frame.projections[entry.SplatID]
		if !ok {
			continue
		}

		dx := pixelX - proj.Center.X
		dy := pixelY - proj.Center.Y
		det := proj.CovXX*proj.CovYY - proj.CovXY*proj.CovXY
		if det <= 0 || math.IsNaN(det) || math.IsInf(det, 0) {
			continue
		}
		quadratic := (proj.CovYY*dx*dx - 2*proj.CovXY*dx*dy + proj.CovXX*dy*dy) / det
		if quadratic < 0 {
			quadratic = 0
		}
		weight := math.Exp(-0.5 * quadratic)
		alpha := s.splats[index].Opacity * weight
		if alpha < 0 || math.IsNaN(alpha) {
			alpha = 0
		}
		if alpha > 1 {
			alpha = 1
		}

		result.Samples++
		result.Color.X += transmittance * alpha * s.splats[index].Color.X
		result.Color.Y += transmittance * alpha * s.splats[index].Color.Y
		result.Color.Z += transmittance * alpha * s.splats[index].Color.Z
		transmittance *= 1 - alpha
		if transmittance < 0 {
			transmittance = 0
		}
		if transmittance < s.cfg.TransmittanceCutoff {
			result.Truncated = true
			break
		}
	}

	result.Transmittance = transmittance
	result.Color.X = clampUnit(result.Color.X)
	result.Color.Y = clampUnit(result.Color.Y)
	result.Color.Z = clampUnit(result.Color.Z)
	return result, nil
}

// FrameIndex returns the index of the last begun frame.
func (s *SplatTileAccum) FrameIndex() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.frame.index
}

type snapshotState struct {
	Version int           `json:"version"`
	Config  SplatConfig   `json:"config"`
	Splats  []Splat       `json:"splats"`
	Stats   SplatStats    `json:"stats"`
	Frame   snapshotFrame `json:"frame"`
}

type snapshotFrame struct {
	Begun  bool           `json:"begun"`
	Built  bool           `json:"built"`
	Index  int            `json:"index"`
	Params FrameParams    `json:"params"`
	Tiles  []snapshotTile `json:"tiles,omitempty"`
	Report FrameReport    `json:"report"`
}

type snapshotTile struct {
	X       int         `json:"x"`
	Y       int         `json:"y"`
	Entries []TileEntry `json:"entries"`
}

// Snapshot exports splats, frame parameters, tile tables and the frame index.
func (s *SplatTileAccum) Snapshot() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	state := snapshotState{
		Version: snapshotVersion,
		Config:  s.cfg,
		Splats:  append([]Splat(nil), s.splats...),
		Stats:   s.stats,
		Frame: snapshotFrame{
			Begun:  s.frame.begun,
			Built:  s.frame.built,
			Index:  s.frame.index,
			Params: s.frame.params,
			Report: s.frame.report,
		},
	}
	if s.frame.built {
		keys := make([]tileKey, 0, len(s.frame.tiles))
		for key := range s.frame.tiles {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].X != keys[j].X {
				return keys[i].X < keys[j].X
			}
			return keys[i].Y < keys[j].Y
		})
		state.Frame.Tiles = make([]snapshotTile, 0, len(keys))
		for _, key := range keys {
			entries := s.frame.tiles[key]
			state.Frame.Tiles = append(state.Frame.Tiles, snapshotTile{
				X:       key.X,
				Y:       key.Y,
				Entries: append([]TileEntry(nil), entries...),
			})
		}
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(append([]byte(snapshotMagic), payload...))
	var out bytes.Buffer
	out.WriteString(snapshotMagic)
	out.WriteString(hex.EncodeToString(sum[:]))
	out.WriteByte('\n')
	out.Write(payload)
	return out.Bytes(), nil
}

// Restore replaces the whole accumulator state from a snapshot.
func (s *SplatTileAccum) Restore(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	state, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	if !validSnapshot(state) {
		return ErrBadSnapshot
	}

	tiles := make(map[tileKey][]TileEntry, len(state.Frame.Tiles))
	projections := make(map[string]SplatProjection)
	params, _ := normalizeFrame(state.Frame.Params)
	for _, tile := range state.Frame.Tiles {
		entries := append([]TileEntry(nil), tile.Entries...)
		tiles[tileKey{X: tile.X, Y: tile.Y}] = entries
	}
	if state.Frame.Built {
		for _, splat := range state.Splats {
			if proj, projErr := projectSplat(splat, params, state.Config.MinVariance, state.Config.TileSize); projErr == nil {
				projections[splat.ID] = proj
			}
		}
	}

	index := make(map[string]int, len(state.Splats))
	for i, splat := range state.Splats {
		index[splat.ID] = i
	}
	s.cfg = state.Config
	s.splats = append([]Splat(nil), state.Splats...)
	s.splatIndex = index
	s.stats = state.Stats
	s.frame = frameState{
		begun:       state.Frame.Begun,
		built:       state.Frame.Built,
		index:       state.Frame.Index,
		params:      params,
		cols:        tileCount(params.Width, state.Config.TileSize),
		rows:        tileCount(params.Height, state.Config.TileSize),
		tiles:       tiles,
		projections: projections,
		report:      state.Frame.Report,
	}
	if !s.frame.begun {
		s.frame.cols = 0
		s.frame.rows = 0
		s.frame.tiles = nil
		s.frame.projections = nil
	}
	return nil
}

// Stats reports splats, frames, registrations and drops.
func (s *SplatTileAccum) Stats() SplatStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	stats := s.stats
	stats.Splats = len(s.splats)
	return stats
}

func validConfig(cfg SplatConfig) bool {
	if cfg.MaxSplats < 0 || cfg.TileSize <= 0 || cfg.TileCapacity < 0 ||
		cfg.MaxSamplesPerPixel < 0 || cfg.MaxSplatsPerFrame < 0 {
		return false
	}
	if !finite(cfg.TransmittanceCutoff) || cfg.TransmittanceCutoff < 0 || cfg.TransmittanceCutoff > 1 {
		return false
	}
	if !finite(cfg.MinVariance) || cfg.MinVariance < 0 {
		return false
	}
	return true
}

func validSplat(splat Splat) bool {
	if strings.TrimSpace(splat.ID) == "" {
		return false
	}
	if !finiteVec(splat.Center) || !finiteVec(splat.Color) {
		return false
	}
	if !finite(splat.Opacity) || splat.Opacity <= 0 || splat.Opacity > 1 {
		return false
	}
	if splat.Color.X < 0 || splat.Color.X > 1 ||
		splat.Color.Y < 0 || splat.Color.Y > 1 ||
		splat.Color.Z < 0 || splat.Color.Z > 1 {
		return false
	}
	return validCovariance(splat.Covariance)
}

func validCovariance(cov Mat3) bool {
	for _, value := range cov.M {
		if !finite(value) {
			return false
		}
	}
	scale := 0.0
	for _, value := range cov.M {
		scale = math.Max(scale, math.Abs(value))
	}
	tol := 1e-9 * (1 + scale*scale)

	a := cov.M[0]
	b := cov.M[1]
	c := cov.M[2]
	d := cov.M[3]
	e := cov.M[4]
	f := cov.M[5]
	g := cov.M[6]
	h := cov.M[7]
	i := cov.M[8]
	if math.Abs(b-d) > tol || math.Abs(c-g) > tol || math.Abs(f-h) > tol {
		return false
	}
	if a < -tol || e < -tol || i < -tol {
		return false
	}
	if a*e-b*b < -tol || a*i-c*c < -tol || e*i-f*f < -tol {
		return false
	}
	det := a*(e*i-f*h) - b*(d*i-f*g) + c*(d*h-e*g)
	detTol := 1e-9 * (1 + scale*scale*scale)
	return det >= -detTol
}

func normalizeFrame(p FrameParams) (FrameParams, error) {
	if !finiteVec(p.Right) || !finiteVec(p.Up) || !finiteVec(p.Forward) ||
		!finite(p.FocalX) || !finite(p.FocalY) || !finite(p.Near) {
		return FrameParams{}, ErrBadFrame
	}
	if p.FocalX <= 0 || p.FocalY <= 0 || p.Near <= 0 || p.Width <= 0 || p.Height <= 0 {
		return FrameParams{}, ErrBadFrame
	}
	rightLen := vecLen(p.Right)
	upLen := vecLen(p.Up)
	forwardLen := vecLen(p.Forward)
	if rightLen == 0 || upLen == 0 || forwardLen == 0 {
		return FrameParams{}, ErrBadFrame
	}
	const basisTolerance = 1e-6
	if math.Abs(dot(p.Right, p.Up))/(rightLen*upLen) > basisTolerance ||
		math.Abs(dot(p.Right, p.Forward))/(rightLen*forwardLen) > basisTolerance ||
		math.Abs(dot(p.Up, p.Forward))/(upLen*forwardLen) > basisTolerance {
		return FrameParams{}, ErrBadFrame
	}
	p.Right = normalizeDirection(p.Right, rightLen)
	p.Up = normalizeDirection(p.Up, upLen)
	p.Forward = normalizeDirection(p.Forward, forwardLen)
	return p, nil
}

func normalizeDirection(v Vec3, length float64) Vec3 {
	if math.Abs(length-1) <= 1e-12 {
		return v
	}
	return scaleVec(v, 1/length)
}

func projectSplat(splat Splat, p FrameParams, minVariance float64, tileSize int) (SplatProjection, error) {
	depth := dot(splat.Center, p.Forward)
	if !finite(depth) {
		return SplatProjection{}, ErrInvalidSplat
	}
	if depth < p.Near {
		return SplatProjection{}, ErrBehindCamera
	}

	cameraX := dot(splat.Center, p.Right)
	cameraY := dot(splat.Center, p.Up)
	screenX := float64(p.Width)/2 + p.FocalX*cameraX/depth
	screenY := float64(p.Height)/2 - p.FocalY*cameraY/depth
	if !finite(screenX) || !finite(screenY) {
		return SplatProjection{}, ErrInvalidSplat
	}

	viewCov := cameraCovariance(splat.Covariance, p)
	j00 := p.FocalX / depth
	j02 := -p.FocalX * cameraX / (depth * depth)
	j11 := -p.FocalY / depth
	j12 := p.FocalY * cameraY / (depth * depth)

	covXX := j00*j00*viewCov[0][0] + 2*j00*j02*viewCov[0][2] + j02*j02*viewCov[2][2]
	covXY := j00*j11*viewCov[0][1] + j00*j12*viewCov[0][2] +
		j02*j11*viewCov[2][1] + j02*j12*viewCov[2][2]
	covYY := j11*j11*viewCov[1][1] + 2*j11*j12*viewCov[1][2] + j12*j12*viewCov[2][2]
	covXX, covXY, covYY, ok := clampProjectedCovariance(covXX, covXY, covYY, minVariance)
	if !ok {
		return SplatProjection{}, ErrInvalidSplat
	}

	return SplatProjection{
		SplatID: splat.ID,
		Center:  Vec2{X: screenX, Y: screenY},
		CovXX:   covXX,
		CovXY:   covXY,
		CovYY:   covYY,
		Depth:   depth,
		Bounds:  projectionBounds(screenX, screenY, covXX, covYY, p.Width, p.Height, tileSize),
	}, nil
}

func projectionBounds(screenX, screenY, covXX, covYY float64, width, height, tileSize int) Bounds {
	empty := Bounds{MinTileX: 0, MinTileY: 0, MaxTileX: -1, MaxTileY: -1}
	if width <= 0 || height <= 0 || tileSize <= 0 {
		return empty
	}
	cols := tileCount(width, tileSize)
	rows := tileCount(height, tileSize)
	extentX := 3 * math.Sqrt(math.Max(covXX, 0))
	extentY := 3 * math.Sqrt(math.Max(covYY, 0))
	minX, maxX, visibleX := tileSpan(screenX, extentX, width, tileSize, cols)
	minY, maxY, visibleY := tileSpan(screenY, extentY, height, tileSize, rows)
	if !visibleX || !visibleY {
		return empty
	}
	return Bounds{MinTileX: minX, MinTileY: minY, MaxTileX: maxX, MaxTileY: maxY}
}

func tileSpan(center, extent float64, screenSize, tileSize, tiles int) (int, int, bool) {
	if !finite(center) || tiles <= 0 {
		return 0, 0, false
	}
	low := center - extent
	high := center + extent
	if math.IsInf(extent, 1) || math.IsInf(low, -1) || math.IsInf(high, 1) {
		return 0, tiles - 1, true
	}
	if !finite(low) || !finite(high) || high < 0 || low >= float64(screenSize) {
		return 0, 0, false
	}
	if low < 0 {
		low = 0
	}
	if high > float64(screenSize) {
		high = float64(screenSize)
	}
	minTile := int(math.Floor(low / float64(tileSize)))
	maxTile := int(math.Floor(high / float64(tileSize)))
	if minTile < 0 {
		minTile = 0
	}
	if maxTile >= tiles {
		maxTile = tiles - 1
	}
	if minTile >= tiles || maxTile < 0 || minTile > maxTile {
		return 0, 0, false
	}
	return minTile, maxTile, true
}

func cameraCovariance(cov Mat3, p FrameParams) [3][3]float64 {
	axes := [3]Vec3{p.Right, p.Up, p.Forward}
	var out [3][3]float64
	for row := 0; row < 3; row++ {
		for col := 0; col < 3; col++ {
			var sum float64
			for a := 0; a < 3; a++ {
				for b := 0; b < 3; b++ {
					sum += axisComponent(axes[row], a) * cov.M[a*3+b] * axisComponent(axes[col], b)
				}
			}
			out[row][col] = sum
		}
	}
	return out
}

func clampProjectedCovariance(a, b, c, floor float64) (float64, float64, float64, bool) {
	if !finite(a) || !finite(b) || !finite(c) {
		return 0, 0, 0, false
	}
	if floor <= 0 {
		floor = 1e-15
	}
	mid := (a + c) / 2
	half := (a - c) / 2
	radius := math.Hypot(half, b)
	lambda1 := mid + radius
	lambda2 := mid - radius
	if !finite(lambda1) || !finite(lambda2) {
		return 0, 0, 0, false
	}
	if lambda1 >= floor && lambda2 >= floor {
		return a, b, c, true
	}
	if lambda1 < floor {
		lambda1 = floor
	}
	if lambda2 < floor {
		lambda2 = floor
	}

	// Rebuild the covariance from clamped eigenvalues. A zero cross term has
	// unambiguous eigenvectors, which also avoids division by zero.
	if b == 0 {
		if a >= c {
			return lambda1, 0, lambda2, true
		}
		return lambda2, 0, lambda1, true
	}
	vx := b
	vy := lambda1 - a
	if math.Abs(vy) < math.Abs(vx) {
		vx = lambda1 - c
		vy = b
	}
	norm := math.Hypot(vx, vy)
	if norm == 0 || !finite(norm) {
		return 0, 0, 0, false
	}
	vx /= norm
	vy /= norm
	return lambda1*vx*vx + lambda2*vy*vy,
		(lambda1 - lambda2) * vx * vy,
		lambda1*vy*vy + lambda2*vx*vx, true
}

func effectiveTileCapacity(cfg SplatConfig) int {
	if cfg.TileCapacity < 0 {
		return 0
	}
	if cfg.TileCapacity > maxTileEntriesPerTile {
		return maxTileEntriesPerTile
	}
	return cfg.TileCapacity
}

func effectivePixelSamples(cfg SplatConfig) int {
	if cfg.MaxSamplesPerPixel < 0 {
		return 0
	}
	if cfg.MaxSamplesPerPixel > maxPixelSamples {
		return maxPixelSamples
	}
	return cfg.MaxSamplesPerPixel
}

func tileEntryLess(a, b TileEntry) bool {
	if a.Depth != b.Depth {
		return a.Depth < b.Depth
	}
	return a.SplatID < b.SplatID
}

func projectionLess(a, b SplatProjection) bool {
	if a.Depth != b.Depth {
		return a.Depth < b.Depth
	}
	return a.SplatID < b.SplatID
}

func validBounds(b Bounds) bool {
	return b.MinTileX >= 0 && b.MinTileY >= 0 && b.MaxTileX >= b.MinTileX && b.MaxTileY >= b.MinTileY
}

func clampUnit(value float64) float64 {
	if value < 0 || math.IsNaN(value) {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func tileCount(size, tileSize int) int {
	if size <= 0 || tileSize <= 0 {
		return 0
	}
	return (size-1)/tileSize + 1
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func finiteVec(v Vec3) bool {
	return finite(v.X) && finite(v.Y) && finite(v.Z)
}

func vecLen(v Vec3) float64 {
	return math.Sqrt(dot(v, v))
}

func dot(a, b Vec3) float64 {
	return a.X*b.X + a.Y*b.Y + a.Z*b.Z
}

func scaleVec(v Vec3, scale float64) Vec3 {
	return Vec3{X: v.X * scale, Y: v.Y * scale, Z: v.Z * scale}
}

func axisComponent(v Vec3, index int) float64 {
	switch index {
	case 0:
		return v.X
	case 1:
		return v.Y
	default:
		return v.Z
	}
}

func decodeSnapshot(data []byte) (snapshotState, error) {
	var state snapshotState
	if !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		return state, ErrBadSnapshot
	}
	rest := data[len(snapshotMagic):]
	lineEnd := bytes.IndexByte(rest, '\n')
	if lineEnd != sha256.Size*2 {
		return state, ErrBadSnapshot
	}
	checksum := make([]byte, sha256.Size)
	if _, err := hex.Decode(checksum, rest[:lineEnd]); err != nil {
		return state, ErrBadSnapshot
	}
	payload := rest[lineEnd+1:]
	sum := sha256.Sum256(append([]byte(snapshotMagic), payload...))
	if !bytes.Equal(checksum, sum[:]) {
		return state, ErrBadSnapshot
	}
	if err := json.Unmarshal(payload, &state); err != nil {
		return state, ErrBadSnapshot
	}
	return state, nil
}

func validSnapshot(state snapshotState) bool {
	if state.Version != snapshotVersion || !validConfig(state.Config) {
		return false
	}
	if state.Stats.Splats != len(state.Splats) || state.Stats.Frames < 0 ||
		state.Stats.Registered < 0 || state.Stats.Dropped < 0 || state.Stats.Rejected < 0 {
		return false
	}
	if len(state.Splats) > state.Config.MaxSplats {
		return false
	}
	splatByID := make(map[string]Splat, len(state.Splats))
	for _, splat := range state.Splats {
		if !validSplat(splat) {
			return false
		}
		if _, duplicate := splatByID[splat.ID]; duplicate {
			return false
		}
		splatByID[splat.ID] = splat
	}

	if !state.Frame.Begun {
		return state.Frame.Index == 0 && !state.Frame.Built && len(state.Frame.Tiles) == 0
	}
	params, err := normalizeFrame(state.Frame.Params)
	if err != nil || state.Frame.Index <= 0 {
		return false
	}
	cols := tileCount(params.Width, state.Config.TileSize)
	rows := tileCount(params.Height, state.Config.TileSize)
	if !state.Frame.Built {
		return len(state.Frame.Tiles) == 0
	}
	if state.Frame.Report.Frame != state.Frame.Index {
		return false
	}

	seenTiles := make(map[tileKey]struct{}, len(state.Frame.Tiles))
	capacity := effectiveTileCapacity(state.Config)
	for _, tile := range state.Frame.Tiles {
		key := tileKey{X: tile.X, Y: tile.Y}
		if tile.X < 0 || tile.X >= cols || tile.Y < 0 || tile.Y >= rows {
			return false
		}
		if _, duplicate := seenTiles[key]; duplicate {
			return false
		}
		seenTiles[key] = struct{}{}
		if len(tile.Entries) == 0 || len(tile.Entries) > capacity {
			return false
		}
		seenEntries := make(map[string]struct{}, len(tile.Entries))
		for i, entry := range tile.Entries {
			if !finite(entry.Depth) || i > 0 && tileEntryLess(tile.Entries[i], tile.Entries[i-1]) {
				return false
			}
			splat, ok := splatByID[entry.SplatID]
			if !ok {
				return false
			}
			if _, duplicate := seenEntries[entry.SplatID]; duplicate {
				return false
			}
			seenEntries[entry.SplatID] = struct{}{}
			proj, projErr := projectSplat(splat, params, state.Config.MinVariance, state.Config.TileSize)
			if projErr != nil || entry.Depth != proj.Depth {
				return false
			}
		}
	}
	if state.Frame.Report.Tiles != len(state.Frame.Tiles) {
		return false
	}
	return true
}
