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

// Errors reported while registering guides, deriving strands, shading,
// submitting fragments and exchanging snapshots.
var (
	ErrInvalidConfig   = errors.New("invalid strand config")
	ErrInvalidFrame    = errors.New("invalid strand frame")
	ErrNoFrame         = errors.New("strand frame not begun")
	ErrInvalidGuide    = errors.New("invalid guide")
	ErrNotBuilt        = errors.New("strands not built")
	ErrInvalidLight    = errors.New("invalid light")
	ErrInvalidFragment = errors.New("invalid fragment")
	ErrBadSnapshot     = errors.New("malformed strand snapshot")
)

// Vec3 is one three dimensional vector.
type Vec3 struct{ X, Y, Z float64 }

// RGB is one linear color sample.
type RGB struct{ R, G, B float64 }

// StrandConfig carries the strand fan out, rebuild budget, per pixel fragment
// budget and the two specular lobe parameters.
type StrandConfig struct {
	StrandsPerGuide      int
	MaxRebuildPerFrame   int
	MaxFragmentsPerPixel int
	MinTransmittance     float64
	PrimaryShift         float64
	SecondaryShift       float64
	PrimaryExponent      float64
	SecondaryExponent    float64
	HairColor            RGB
}

// Guide is one registered guide curve.
type Guide struct {
	ID      int
	Version int
	Points  []Vec3
	Width   float64
}

// Strand is one derived strand of a guide version.
type Strand struct {
	GuideID int
	Index   int
	Version int
	Points  []Vec3
	Stale   bool
}

// Light is one directional light with its color.
type Light struct {
	Direction Vec3
	Color     RGB
}

// ShadeSample is the shading of one strand segment.
type ShadeSample struct {
	Segment   int
	Diffuse   RGB
	Primary   RGB
	Secondary RGB
}

// Fragment is one submitted hair fragment.
type Fragment struct {
	X      int
	Y      int
	Strand int
	Depth  float64
	Alpha  float64
	Color  RGB
}

// StrandStats reports the counters of the current frame and the strand cache.
type StrandStats struct {
	Frame     int
	Guides    int
	Built     int
	Rebuilt   int
	Stale     int
	Fragments int
	Kept      int
	Dropped   int
}

type pixelKey struct {
	X int
	Y int
}

type guideRecord struct {
	guide        Guide
	points       []Vec3
	strands      []Strand
	cacheVersion int
}

// StrandLobeBudget owns the guide table, the derived strand cache, the rebuild
// cursor, the per pixel fragment lists and the two lobe parameters.
type StrandLobeBudget struct {
	cfg StrandConfig
	mu  sync.Mutex

	frameActive bool
	frame       int
	width       int
	height      int

	guides    map[int]*guideRecord
	submitted map[pixelKey][]Fragment
	kept      map[pixelKey][]Fragment

	submittedCount int
	keptCount      int
	rebuiltFrame   int
	cursor         int
}

type strandSnapshot struct {
	Version      int             `json:"version"`
	Config       StrandConfig    `json:"config"`
	FrameActive  bool            `json:"frame_active"`
	Frame        int             `json:"frame"`
	Width        int             `json:"width"`
	Height       int             `json:"height"`
	RebuiltFrame int             `json:"rebuilt_frame"`
	Cursor       int             `json:"cursor"`
	Guides       []guideSnapshot `json:"guides"`
	Pixels       []pixelSnapshot `json:"pixels"`
}

type guideSnapshot struct {
	Guide        Guide    `json:"guide"`
	CacheVersion int      `json:"cache_version"`
	Strands      []Strand `json:"strands"`
}

type pixelSnapshot struct {
	X         int        `json:"x"`
	Y         int        `json:"y"`
	Fragments []Fragment `json:"fragments"`
}

// NewStrandLobeBudget builds an empty strand budget with the given fan out and
// limits.
func NewStrandLobeBudget(cfg StrandConfig) *StrandLobeBudget {
	return &StrandLobeBudget{
		cfg:       cfg,
		guides:    make(map[int]*guideRecord),
		submitted: make(map[pixelKey][]Fragment),
		kept:      make(map[pixelKey][]Fragment),
	}
}

// Config returns the fan out, budgets and lobe parameters.
func (s *StrandLobeBudget) Config() StrandConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// BeginFrame opens one frame with its screen size.
func (s *StrandLobeBudget) BeginFrame(frame, width, height int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateConfig(s.cfg); err != nil {
		return err
	}
	if frame < 0 || width <= 0 || height <= 0 {
		return ErrInvalidFrame
	}

	s.frameActive = true
	s.frame = frame
	s.width = width
	s.height = height
	s.submitted = make(map[pixelKey][]Fragment)
	s.kept = make(map[pixelKey][]Fragment)
	s.submittedCount = 0
	s.keptCount = 0
	s.rebuiltFrame = 0
	return nil
}

// AddGuide registers or replaces one guide curve.
func (s *StrandLobeBudget) AddGuide(guide Guide) error {
	if err := validateGuide(guide); err != nil {
		return err
	}
	guide.Points = clonePoints(guide.Points)

	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.guides[guide.ID]; ok && existing.guide.Version == guide.Version {
		return ErrInvalidGuide
	}
	if existing, ok := s.guides[guide.ID]; ok {
		existing.guide = guide
		existing.points = guide.Points
		for i := range existing.strands {
			existing.strands[i].Stale = true
		}
		return nil
	}

	s.guides[guide.ID] = &guideRecord{
		guide:        guide,
		points:       guide.Points,
		cacheVersion: -1,
	}
	return nil
}

// Build derives the strands of every guide whose version changed inside the
// rebuild budget and returns how many guides were rebuilt.
func (s *StrandLobeBudget) Build() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.frameActive {
		return 0, ErrNoFrame
	}

	budget := s.cfg.MaxRebuildPerFrame
	if budget < 1 {
		budget = 1
	}

	pending := make([]int, 0, len(s.guides))
	for id, record := range s.guides {
		if record.cacheVersion < 0 || record.cacheVersion != record.guide.Version {
			pending = append(pending, id)
		}
	}
	sort.Ints(pending)
	if len(pending) > budget {
		pending = pending[:budget]
	}

	for _, id := range pending {
		record := s.guides[id]
		record.strands = deriveStrands(record.guide, record.points, s.cfg.StrandsPerGuide)
		record.cacheVersion = record.guide.Version
		s.rebuiltFrame++
		s.cursor++
	}
	return len(pending), nil
}

// Strands returns the cached strands of one guide.
func (s *StrandLobeBudget) Strands(guideID int) ([]Strand, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	record, ok := s.guides[guideID]
	if !ok {
		return nil, false
	}
	out := make([]Strand, len(record.strands))
	copy(out, record.strands)
	return out, true
}

// Tangent returns the oriented tangent of one strand segment.
func (s *StrandLobeBudget) Tangent(guideID, strand, segment int) (Vec3, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	record, ok := s.guides[guideID]
	if !ok {
		return Vec3{}, false
	}
	if strand < 0 || strand >= s.cfg.StrandsPerGuide {
		return Vec3{}, false
	}

	points := record.points
	if strand < len(record.strands) && len(record.strands[strand].Points) >= 2 {
		points = record.strands[strand].Points
	}
	if segment < 0 || segment >= len(points)-1 {
		return Vec3{}, false
	}

	tangents := segmentTangents(points)
	if segment >= len(tangents) {
		return Vec3{}, false
	}
	return tangents[segment], true
}

// Shade computes the diffuse term and the two offset specular lobes of one
// strand.
func (s *StrandLobeBudget) Shade(guideID, strand int, light Light) ([]ShadeSample, error) {
	if !finiteVec(light.Direction) {
		return nil, ErrInvalidLight
	}
	lightDir, ok := normalizeVec(light.Direction)
	if !ok {
		return nil, ErrInvalidLight
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	record, ok := s.guides[guideID]
	if !ok {
		return nil, ErrNotBuilt
	}
	if strand < 0 || strand >= len(record.strands) {
		return nil, ErrNotBuilt
	}
	points := record.strands[strand].Points
	if len(points) < 2 {
		return nil, ErrNotBuilt
	}

	cfg := s.cfg
	tangents := segmentTangents(points)
	samples := make([]ShadeSample, len(tangents))

	for i, tangent := range tangents {
		sineAngle := math.Min(1, vecLength(crossVec(tangent, lightDir)))
		side := lobeFrameSide(tangent)

		primaryLobe := shiftedLobe(tangent, side, lightDir, cfg.PrimaryShift, cfg.PrimaryExponent, +1)
		secondaryLobe := shiftedLobe(tangent, side, lightDir, cfg.SecondaryShift, cfg.SecondaryExponent, -1)

		samples[i] = ShadeSample{
			Segment: i,
			Diffuse: RGB{
				R: light.Color.R * sineAngle,
				G: light.Color.G * sineAngle,
				B: light.Color.B * sineAngle,
			},
			Primary: RGB{
				R: light.Color.R * primaryLobe,
				G: light.Color.G * primaryLobe,
				B: light.Color.B * primaryLobe,
			},
			Secondary: RGB{
				R: cfg.HairColor.R * secondaryLobe * light.Color.R,
				G: cfg.HairColor.G * secondaryLobe * light.Color.G,
				B: cfg.HairColor.B * secondaryLobe * light.Color.B,
			},
		}
	}
	return samples, nil
}

// Submit registers fragments for the current frame and culls each pixel to its
// budget.
func (s *StrandLobeBudget) Submit(fragments []Fragment) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.frameActive {
		return ErrNoFrame
	}

	for _, fragment := range fragments {
		if err := validateFragment(fragment, s.width, s.height); err != nil {
			return err
		}
	}

	touched := make(map[pixelKey]struct{})
	for _, fragment := range fragments {
		key := pixelKey{X: fragment.X, Y: fragment.Y}
		s.submitted[key] = append(s.submitted[key], fragment)
		s.submittedCount++
		touched[key] = struct{}{}
	}

	for key := range touched {
		s.kept[key] = cullFragments(s.submitted[key], s.cfg)
	}

	s.keptCount = 0
	for _, kept := range s.kept {
		s.keptCount += len(kept)
	}
	return nil
}

// PixelFragments returns the fragments kept for one pixel ordered by depth.
func (s *StrandLobeBudget) PixelFragments(x, y int) ([]Fragment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if x < 0 || y < 0 || x >= s.width || y >= s.height {
		return nil, false
	}
	kept, ok := s.kept[pixelKey{X: x, Y: y}]
	if !ok || len(kept) == 0 {
		return nil, false
	}
	out := make([]Fragment, len(kept))
	copy(out, kept)
	return out, true
}

// PixelColor returns the front to back composited color of one pixel.
func (s *StrandLobeBudget) PixelColor(x, y int) (RGB, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if x < 0 || y < 0 || x >= s.width || y >= s.height {
		return RGB{}, false
	}
	kept, ok := s.kept[pixelKey{X: x, Y: y}]
	if !ok || len(kept) == 0 {
		return RGB{}, false
	}

	color := RGB{}
	transmittance := 1.0
	for _, fragment := range kept {
		alpha := clampFloat(fragment.Alpha, 0, 1)
		weight := alpha * transmittance
		color.R += fragment.Color.R * weight
		color.G += fragment.Color.G * weight
		color.B += fragment.Color.B * weight
		transmittance *= 1 - alpha
	}
	return color, true
}

// Stats reports the frame and strand cache counters.
func (s *StrandLobeBudget) Stats() StrandStats {
	s.mu.Lock()
	defer s.mu.Unlock()

	built := 0
	stale := 0
	for _, record := range s.guides {
		if record.cacheVersion >= 0 && len(record.strands) > 0 {
			built++
		}
		if record.cacheVersion >= 0 && record.cacheVersion != record.guide.Version {
			stale++
		}
	}

	return StrandStats{
		Frame:     s.frame,
		Guides:    len(s.guides),
		Built:     built,
		Rebuilt:   s.rebuiltFrame,
		Stale:     stale,
		Fragments: s.submittedCount,
		Kept:      s.keptCount,
		Dropped:   s.submittedCount - s.keptCount,
	}
}

// Snapshot exports the guide table, strand cache, rebuild cursor, pixel
// fragments and stats.
func (s *StrandLobeBudget) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dto := strandSnapshot{
		Version:      1,
		Config:       s.cfg,
		FrameActive:  s.frameActive,
		Frame:        s.frame,
		Width:        s.width,
		Height:       s.height,
		RebuiltFrame: s.rebuiltFrame,
		Cursor:       s.cursor,
		Guides:       make([]guideSnapshot, 0, len(s.guides)),
		Pixels:       make([]pixelSnapshot, 0, len(s.submitted)),
	}

	ids := make([]int, 0, len(s.guides))
	for id := range s.guides {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		record := s.guides[id]
		dto.Guides = append(dto.Guides, guideSnapshot{
			Guide:        record.guide,
			CacheVersion: record.cacheVersion,
			Strands:      cloneStrands(record.strands),
		})
	}

	keys := make([]pixelKey, 0, len(s.submitted))
	for key := range s.submitted {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Y != keys[j].Y {
			return keys[i].Y < keys[j].Y
		}
		return keys[i].X < keys[j].X
	})
	for _, key := range keys {
		dto.Pixels = append(dto.Pixels, pixelSnapshot{
			X:         key.X,
			Y:         key.Y,
			Fragments: append([]Fragment(nil), s.submitted[key]...),
		})
	}

	data, err := json.Marshal(dto)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the whole strand state from a snapshot.
func (s *StrandLobeBudget) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var dto strandSnapshot
	if err := json.Unmarshal(data, &dto); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshot(&dto); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.cfg = dto.Config
	s.frameActive = dto.FrameActive
	s.frame = dto.Frame
	s.width = dto.Width
	s.height = dto.Height
	s.rebuiltFrame = dto.RebuiltFrame
	s.cursor = dto.Cursor

	guides := make(map[int]*guideRecord, len(dto.Guides))
	for _, snapshotGuide := range dto.Guides {
		guides[snapshotGuide.Guide.ID] = &guideRecord{
			guide:        snapshotGuide.Guide,
			points:       clonePoints(snapshotGuide.Guide.Points),
			strands:      cloneStrands(snapshotGuide.Strands),
			cacheVersion: snapshotGuide.CacheVersion,
		}
	}

	submitted := make(map[pixelKey][]Fragment, len(dto.Pixels))
	kept := make(map[pixelKey][]Fragment)
	total := 0
	keptTotal := 0
	for _, pixel := range dto.Pixels {
		key := pixelKey{X: pixel.X, Y: pixel.Y}
		fragments := append([]Fragment(nil), pixel.Fragments...)
		submitted[key] = fragments
		total += len(fragments)
		keptFragments := cullFragments(fragments, dto.Config)
		kept[key] = keptFragments
		keptTotal += len(keptFragments)
	}

	s.guides = guides
	s.submitted = submitted
	s.kept = kept
	s.submittedCount = total
	s.keptCount = keptTotal
	return nil
}

// Reset drops the frame, guides, strands, pixel fragments and stats but keeps
// the configured fan out and limits.
func (s *StrandLobeBudget) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.frameActive = false
	s.frame = 0
	s.width = 0
	s.height = 0
	s.guides = make(map[int]*guideRecord)
	s.submitted = make(map[pixelKey][]Fragment)
	s.kept = make(map[pixelKey][]Fragment)
	s.submittedCount = 0
	s.keptCount = 0
	s.rebuiltFrame = 0
	s.cursor = 0
}

func validateConfig(cfg StrandConfig) error {
	if cfg.StrandsPerGuide < 1 || cfg.MaxRebuildPerFrame < 1 || cfg.MaxFragmentsPerPixel < 1 {
		return ErrInvalidConfig
	}
	if !finiteFloat(cfg.MinTransmittance) || cfg.MinTransmittance <= 0 || cfg.MinTransmittance > 1 {
		return ErrInvalidConfig
	}
	if !finiteFloat(cfg.PrimaryShift) || cfg.PrimaryShift < 0 {
		return ErrInvalidConfig
	}
	if !finiteFloat(cfg.SecondaryShift) || cfg.SecondaryShift < 0 {
		return ErrInvalidConfig
	}
	if !finiteFloat(cfg.PrimaryExponent) || cfg.PrimaryExponent <= 0 {
		return ErrInvalidConfig
	}
	if !finiteFloat(cfg.SecondaryExponent) || cfg.SecondaryExponent <= 0 {
		return ErrInvalidConfig
	}
	for _, channel := range [3]float64{cfg.HairColor.R, cfg.HairColor.G, cfg.HairColor.B} {
		if !finiteFloat(channel) || channel < 0 || channel > 1 {
			return ErrInvalidConfig
		}
	}
	return nil
}

func validateGuide(guide Guide) error {
	if guide.ID < 0 || guide.Version < 0 {
		return ErrInvalidGuide
	}
	if len(guide.Points) < 2 {
		return ErrInvalidGuide
	}
	if !finiteFloat(guide.Width) || guide.Width <= 0 {
		return ErrInvalidGuide
	}
	for _, point := range guide.Points {
		if !finiteVec(point) {
			return ErrInvalidGuide
		}
	}
	return nil
}

func validateFragment(fragment Fragment, width, height int) error {
	if fragment.X < 0 || fragment.Y < 0 || fragment.X >= width || fragment.Y >= height {
		return ErrInvalidFragment
	}
	return validateFragmentFields(fragment)
}

func validateFragmentFields(fragment Fragment) error {
	if !finiteFloat(fragment.Depth) || fragment.Depth < 0 {
		return ErrInvalidFragment
	}
	if !finiteFloat(fragment.Alpha) || fragment.Alpha < 0 || fragment.Alpha > 1 {
		return ErrInvalidFragment
	}
	if !finiteFloat(fragment.Color.R) || !finiteFloat(fragment.Color.G) || !finiteFloat(fragment.Color.B) {
		return ErrInvalidFragment
	}
	return nil
}

func validateSnapshot(dto *strandSnapshot) error {
	if dto.Version != 1 {
		return ErrBadSnapshot
	}
	if err := validateConfig(dto.Config); err != nil {
		return ErrBadSnapshot
	}

	seenGuides := make(map[int]bool, len(dto.Guides))
	for _, snapshotGuide := range dto.Guides {
		if err := validateGuide(snapshotGuide.Guide); err != nil {
			return ErrBadSnapshot
		}
		id := snapshotGuide.Guide.ID
		if seenGuides[id] {
			return ErrBadSnapshot
		}
		seenGuides[id] = true
		if snapshotGuide.CacheVersion < -1 {
			return ErrBadSnapshot
		}
		if len(snapshotGuide.Strands) > 0 {
			if snapshotGuide.CacheVersion < 0 {
				return ErrBadSnapshot
			}
			for index, strand := range snapshotGuide.Strands {
				if strand.GuideID != id || strand.Index != index || strand.Version != snapshotGuide.CacheVersion {
					return ErrBadSnapshot
				}
				if len(strand.Points) < 2 {
					return ErrBadSnapshot
				}
				for _, point := range strand.Points {
					if !finiteVec(point) {
						return ErrBadSnapshot
					}
				}
			}
		}
	}

	seenPixels := make(map[pixelKey]bool, len(dto.Pixels))
	for _, pixel := range dto.Pixels {
		key := pixelKey{X: pixel.X, Y: pixel.Y}
		if seenPixels[key] {
			return ErrBadSnapshot
		}
		seenPixels[key] = true
		if dto.Width > 0 && dto.Height > 0 {
			if pixel.X < 0 || pixel.Y < 0 || pixel.X >= dto.Width || pixel.Y >= dto.Height {
				return ErrBadSnapshot
			}
		}
		for _, fragment := range pixel.Fragments {
			if err := validateFragmentFields(fragment); err != nil {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}

func deriveStrands(guide Guide, points []Vec3, strandsPerGuide int) []Strand {
	if strandsPerGuide < 1 {
		strandsPerGuide = 1
	}
	strands := make([]Strand, strandsPerGuide)
	for index := 0; index < strandsPerGuide; index++ {
		fanOffset := (float64(index) - float64(strandsPerGuide-1)/2) * guide.Width
		derivedPoints := make([]Vec3, len(points))
		for pointIndex, point := range points {
			derivedPoints[pointIndex] = Vec3{X: point.X, Y: point.Y + fanOffset, Z: point.Z}
		}
		strands[index] = Strand{
			GuideID: guide.ID,
			Index:   index,
			Version: guide.Version,
			Points:  derivedPoints,
			Stale:   false,
		}
	}
	return strands
}

func cullFragments(all []Fragment, cfg StrandConfig) []Fragment {
	if len(all) == 0 {
		return nil
	}

	sorted := append([]Fragment(nil), all...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Depth != sorted[j].Depth {
			return sorted[i].Depth < sorted[j].Depth
		}
		return fragmentTieLess(sorted[i], sorted[j])
	})

	capacity := cfg.MaxFragmentsPerPixel
	if capacity < 1 {
		capacity = 1
	}
	minTransmittance := cfg.MinTransmittance
	if minTransmittance <= 0 {
		minTransmittance = 0.1
	}

	kept := make([]Fragment, 0, min(capacity, len(sorted)))
	transmittance := 1.0
	for _, fragment := range sorted {
		if len(kept) >= capacity {
			break
		}
		if transmittance <= minTransmittance {
			break
		}
		alpha := clampFloat(fragment.Alpha, 0, 1)
		kept = append(kept, fragment)
		transmittance *= 1 - alpha
	}
	return kept
}

func fragmentTieLess(a, b Fragment) bool {
	if a.Strand != b.Strand {
		return a.Strand < b.Strand
	}
	if a.Alpha != b.Alpha {
		return a.Alpha < b.Alpha
	}
	if a.Color.R != b.Color.R {
		return a.Color.R < b.Color.R
	}
	if a.Color.G != b.Color.G {
		return a.Color.G < b.Color.G
	}
	if a.Color.B != b.Color.B {
		return a.Color.B < b.Color.B
	}
	if a.X != b.X {
		return a.X < b.X
	}
	return a.Y < b.Y
}

func segmentTangents(points []Vec3) []Vec3 {
	segmentCount := len(points) - 1
	tangents := make([]Vec3, segmentCount)
	for i := 0; i < segmentCount; i++ {
		if tangent, ok := normalizeVec(subVec(points[i+1], points[i])); ok {
			tangents[i] = tangent
		}
	}
	for i := range tangents {
		if tangents[i] != (Vec3{}) {
			continue
		}
		filled := false
		for j := i - 1; j >= 0; j-- {
			if tangents[j] != (Vec3{}) {
				tangents[i] = tangents[j]
				filled = true
				break
			}
		}
		if filled {
			continue
		}
		for j := i + 1; j < segmentCount; j++ {
			if tangents[j] != (Vec3{}) {
				tangents[i] = tangents[j]
				filled = true
				break
			}
		}
		if !filled {
			tangents[i] = Vec3{X: 1}
		}
	}
	return tangents
}

func lobeFrameSide(tangent Vec3) Vec3 {
	reference := Vec3{Z: 1}
	if math.Abs(tangent.Z) > 0.999 {
		reference = Vec3{Y: 1}
	}
	axis, ok := normalizeVec(crossVec(tangent, reference))
	if !ok {
		axis = Vec3{Y: 1}
	}
	side := crossVec(axis, tangent)
	if normalized, ok := normalizeVec(side); ok {
		return normalized
	}
	return Vec3{Z: 1}
}

func shiftedLobe(tangent, side, light Vec3, shift, exponent float64, sign float64) float64 {
	offsetTangent := tangent
	if shift != 0 {
		cosShift := math.Cos(shift)
		sinShift := math.Sin(shift)
		offsetTangent = Vec3{
			X: tangent.X*cosShift + side.X*sinShift*sign,
			Y: tangent.Y*cosShift + side.Y*sinShift*sign,
			Z: tangent.Z*cosShift + side.Z*sinShift*sign,
		}
		if normalized, ok := normalizeVec(offsetTangent); ok {
			offsetTangent = normalized
		}
	}
	alignment := dotVec(offsetTangent, light)
	if alignment <= 0 {
		return 0
	}
	return math.Pow(alignment, exponent)
}

func clonePoints(points []Vec3) []Vec3 {
	if points == nil {
		return nil
	}
	clone := make([]Vec3, len(points))
	copy(clone, points)
	return clone
}

func cloneStrands(strands []Strand) []Strand {
	if strands == nil {
		return nil
	}
	clone := make([]Strand, len(strands))
	copy(clone, strands)
	return clone
}

func finiteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func finiteVec(value Vec3) bool {
	return finiteFloat(value.X) && finiteFloat(value.Y) && finiteFloat(value.Z)
}

func clampFloat(value, minimum, maximum float64) float64 {
	if value < minimum {
		return minimum
	}
	if value > maximum {
		return maximum
	}
	return value
}

func dotVec(a, b Vec3) float64 {
	return a.X*b.X + a.Y*b.Y + a.Z*b.Z
}

func crossVec(a, b Vec3) Vec3 {
	return Vec3{
		X: a.Y*b.Z - a.Z*b.Y,
		Y: a.Z*b.X - a.X*b.Z,
		Z: a.X*b.Y - a.Y*b.X,
	}
}

func subVec(a, b Vec3) Vec3 {
	return Vec3{X: a.X - b.X, Y: a.Y - b.Y, Z: a.Z - b.Z}
}

func vecLength(value Vec3) float64 {
	return math.Sqrt(dotVec(value, value))
}

func normalizeVec(value Vec3) (Vec3, bool) {
	length := vecLength(value)
	if !finiteFloat(length) || length < 1e-14 {
		return Vec3{}, false
	}
	inverse := 1 / length
	return Vec3{X: value.X * inverse, Y: value.Y * inverse, Z: value.Z * inverse}, true
}
