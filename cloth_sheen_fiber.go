package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
)

var (
	ErrInvalidMaterial      = errors.New("invalid cloth material")
	ErrDuplicateMaterial    = errors.New("material already registered")
	ErrMaterialLimit        = errors.New("material table is full")
	ErrMaterialNotFound     = errors.New("material not found")
	ErrBadPage              = errors.New("malformed fiber page")
	ErrGenerationRegression = errors.New("fiber page generation regressed")
	ErrOutsidePage          = errors.New("fiber uv outside the page")
	ErrBadCoverage          = errors.New("coverage outside the valid range")
	ErrBadSnapshot          = errors.New("malformed sheen snapshot")
)

type Vec2 struct {
	X float64
	Y float64
}

type Vec3 struct {
	X float64
	Y float64
	Z float64
}

type ClothMaterial struct {
	ID            string
	BaseColor     Vec3
	SheenColor    Vec3
	SheenStrength float64
	Roughness     float64
	Opacity       float64
}

type FiberPage struct {
	Generation int
	Width      int
	Height     int
	Fibers     []Vec2
}

type SheenConfig struct {
	MaxTaps           int
	MaxMaterials      int
	CoverageLevels    int
	CoverageThreshold float64
	Hysteresis        float64
}

type ShadeInput struct {
	MaterialID     string
	FiberUV        Vec2
	DU             Vec3
	DV             Vec3
	Normal         Vec3
	View           Vec3
	Light          Vec3
	LightColor     Vec3
	Coverage       float64
	PageGeneration int
}

type ShadeResult struct {
	Color        Vec3
	SheenShare   float64
	DiffuseShare float64
	Taps         int
	Stale        bool
	Isotropic    bool
}

type SheenStats struct {
	Materials       int
	PageGeneration  int
	PagePublishes   int
	Shaded          int
	Stale           int
	Isotropic       int
	CoverageUpdates int
}

const maxClothTaps = 8
const lowCoverageTapCutoff = 0.05

type ClothSheenFiber struct {
	mu        sync.RWMutex
	cfg       SheenConfig
	materials map[string]ClothMaterial
	levels    map[string]int
	page      FiberPage
	hasPage   bool
	stats     SheenStats
}

type clothSnapshot struct {
	Version        int                      `json:"version"`
	Materials      map[string]ClothMaterial `json:"materials"`
	CoverageLevels map[string]int           `json:"coverage_levels"`
	Page           FiberPage                `json:"page"`
	HasPage        bool                     `json:"has_page"`
	Stats          SheenStats               `json:"stats"`
}

func NewClothSheenFiber(cfg SheenConfig) *ClothSheenFiber {
	return &ClothSheenFiber{
		cfg:       cfg,
		materials: make(map[string]ClothMaterial),
		levels:    make(map[string]int),
	}
}

func (c *ClothSheenFiber) Config() SheenConfig { return c.cfg }

func (c *ClothSheenFiber) RegisterMaterial(m ClothMaterial) error {
	if err := validateClothMaterial(m); err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.materials[m.ID]; exists {
		return ErrDuplicateMaterial
	}
	if c.cfg.MaxMaterials <= 0 || len(c.materials) >= c.cfg.MaxMaterials {
		return ErrMaterialLimit
	}

	c.materials[m.ID] = m
	c.levels[m.ID] = 0
	c.stats.Materials = len(c.materials)
	return nil
}

func (c *ClothSheenFiber) MaterialCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.materials)
}

func (c *ClothSheenFiber) PublishPage(page FiberPage) error {
	fibers, err := validateFiberPage(page)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.hasPage && page.Generation <= c.page.Generation {
		return ErrGenerationRegression
	}

	stored := page
	stored.Fibers = fibers
	c.page = stored
	c.hasPage = true
	c.stats.PageGeneration = page.Generation
	c.stats.PagePublishes++
	return nil
}

func (c *ClothSheenFiber) PageGeneration() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats.PageGeneration
}

func (c *ClothSheenFiber) AdvanceCoverage(materialID string, coverage float64) (int, error) {
	if !validCoverage(coverage) {
		return 0, ErrBadCoverage
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.materials[materialID]; !ok {
		return 0, ErrMaterialNotFound
	}

	level := nextCoverageLevel(c.cfg, c.levels[materialID], coverage)
	c.levels[materialID] = level
	c.stats.CoverageUpdates++
	return level, nil
}

func (c *ClothSheenFiber) CoverageLevel(materialID string) (int, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if _, ok := c.materials[materialID]; !ok {
		return 0, ErrMaterialNotFound
	}
	return c.levels[materialID], nil
}

func (c *ClothSheenFiber) Shade(in ShadeInput) (ShadeResult, error) {
	c.mu.RLock()
	material, materialOK := c.materials[in.MaterialID]
	if !materialOK {
		c.mu.RUnlock()
		return ShadeResult{}, ErrMaterialNotFound
	}
	page := c.page
	hasPage := c.hasPage
	currentGeneration := c.stats.PageGeneration
	cfg := c.cfg
	c.mu.RUnlock()

	if !validCoverage(in.Coverage) {
		return ShadeResult{}, ErrBadCoverage
	}

	stale := !hasPage || in.PageGeneration != currentGeneration
	taps := coverageTapCount(in.Coverage, cfg, stale)

	var sheenShare float64
	var uvDirection Vec2
	var fiberDirection Vec3

	if stale {
		sheenShare = clamp01(isotropicSheenResponse(in, material.Roughness) * material.SheenStrength)
	} else {
		direction, err := fiberDirectionAt(page, in.FiberUV)
		if err != nil {
			return ShadeResult{}, err
		}
		uvDirection = direction
		fiberDirection = worldFiberDirection(direction, in.DU, in.DV, in.Normal)
		response := anisotropicSheenResponse(fiberDirection, in, taps, material.Roughness)
		sheenShare = clamp01(response * material.SheenStrength)
	}

	diffuseShare := 1 - sheenShare
	color := composeClothColor(material, sheenShare, diffuseShare, uvDirection, fiberDirection, stale, in)
	result := ShadeResult{
		Color:        color,
		SheenShare:   sheenShare,
		DiffuseShare: diffuseShare,
		Taps:         taps,
		Stale:        stale,
		Isotropic:    stale,
	}

	c.mu.Lock()
	c.stats.Shaded++
	if stale {
		c.stats.Stale++
		c.stats.Isotropic++
	}
	c.mu.Unlock()

	return result, nil
}

func (c *ClothSheenFiber) FiberDirection(uv Vec2) (Vec2, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if !c.hasPage {
		return Vec2{}, ErrBadPage
	}
	return fiberDirectionAt(c.page, uv)
}

func (c *ClothSheenFiber) Snapshot() ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	snapshot := clothSnapshot{
		Version:        1,
		Materials:      make(map[string]ClothMaterial, len(c.materials)),
		CoverageLevels: make(map[string]int, len(c.levels)),
		Page:           c.page,
		HasPage:        c.hasPage,
		Stats:          c.stats,
	}
	for id, material := range c.materials {
		snapshot.Materials[id] = material
	}
	for id, level := range c.levels {
		snapshot.CoverageLevels[id] = level
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

func (c *ClothSheenFiber) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot clothSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Version != 1 || snapshot.Materials == nil || snapshot.CoverageLevels == nil {
		return ErrBadSnapshot
	}

	for id, material := range snapshot.Materials {
		if material.ID != id || validateClothMaterial(material) != nil {
			return ErrBadSnapshot
		}
	}

	levelLimit := c.cfg.CoverageLevels
	if levelLimit < 1 {
		levelLimit = 1
	}
	for id, level := range snapshot.CoverageLevels {
		if _, ok := snapshot.Materials[id]; !ok || level < 0 || level >= levelLimit {
			return ErrBadSnapshot
		}
	}

	var restoredPage FiberPage
	if snapshot.HasPage {
		fibers, err := validateFiberPage(snapshot.Page)
		if err != nil {
			return ErrBadSnapshot
		}
		restoredPage = snapshot.Page
		restoredPage.Fibers = fibers
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	materials := make(map[string]ClothMaterial, len(snapshot.Materials))
	for id, material := range snapshot.Materials {
		materials[id] = material
	}
	levels := make(map[string]int, len(snapshot.CoverageLevels))
	for id, level := range snapshot.CoverageLevels {
		levels[id] = level
	}

	c.materials = materials
	c.levels = levels
	c.page = restoredPage
	c.hasPage = snapshot.HasPage
	c.stats = snapshot.Stats
	c.stats.Materials = len(materials)
	return nil
}

func (c *ClothSheenFiber) Stats() SheenStats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats
}

func validateClothMaterial(m ClothMaterial) error {
	if strings.TrimSpace(m.ID) == "" {
		return ErrInvalidMaterial
	}
	if !validColor(m.BaseColor) || !validColor(m.SheenColor) {
		return ErrInvalidMaterial
	}
	if !finiteFloat(m.SheenStrength) || m.SheenStrength < 0 {
		return ErrInvalidMaterial
	}
	if !finiteFloat(m.Roughness) || m.Roughness < 0 || m.Roughness > 1 {
		return ErrInvalidMaterial
	}
	if !finiteFloat(m.Opacity) || m.Opacity < 0 || m.Opacity > 1 {
		return ErrInvalidMaterial
	}
	return nil
}

func validColor(color Vec3) bool {
	return finiteFloat(color.X) && color.X >= 0 && color.X <= 1 &&
		finiteFloat(color.Y) && color.Y >= 0 && color.Y <= 1 &&
		finiteFloat(color.Z) && color.Z >= 0 && color.Z <= 1
}

func validateFiberPage(page FiberPage) ([]Vec2, error) {
	if page.Generation < 0 || page.Width <= 0 || page.Height <= 0 || len(page.Fibers) == 0 {
		return nil, ErrBadPage
	}

	maxInt := int(^uint(0) >> 1)
	if page.Width > maxInt/page.Height {
		return nil, ErrBadPage
	}
	expected := page.Width * page.Height
	if expected != len(page.Fibers) {
		return nil, ErrBadPage
	}

	fibers := make([]Vec2, len(page.Fibers))
	for i, direction := range page.Fibers {
		if !finiteFloat(direction.X) || !finiteFloat(direction.Y) {
			return nil, ErrBadPage
		}
		length := math.Hypot(direction.X, direction.Y)
		if length <= 1e-18 {
			return nil, ErrBadPage
		}
		fibers[i] = Vec2{X: direction.X / length, Y: direction.Y / length}
	}
	return fibers, nil
}

func validCoverage(coverage float64) bool {
	return finiteFloat(coverage) && coverage >= 0 && coverage <= 1
}

func finiteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func coverageTapCount(coverage float64, cfg SheenConfig, stale bool) int {
	if stale || coverage < lowCoverageTapCutoff {
		return 1
	}
	if finiteFloat(cfg.CoverageThreshold) && coverage < cfg.CoverageThreshold {
		return 1
	}

	levels := cfg.CoverageLevels
	if levels < 1 {
		levels = 1
	}
	maxTaps := cfg.MaxTaps
	if maxTaps < 1 {
		maxTaps = 1
	}

	grade := int(math.Floor(coverage * float64(levels)))
	if grade < 0 {
		grade = 0
	}
	if grade >= levels {
		grade = levels - 1
	}

	taps := grade + 1
	if taps > maxTaps {
		taps = maxTaps
	}
	if taps > maxClothTaps {
		taps = maxClothTaps
	}
	if taps < 1 {
		taps = 1
	}
	return taps
}

func nextCoverageLevel(cfg SheenConfig, current int, coverage float64) int {
	levels := cfg.CoverageLevels
	if levels < 1 {
		levels = 1
	}
	target := int(math.Floor(coverage * float64(levels)))
	if target < 0 {
		target = 0
	}
	if target >= levels {
		target = levels - 1
	}
	return target
}

func fiberDirectionAt(page FiberPage, uv Vec2) (Vec2, error) {
	if !finiteFloat(uv.X) || !finiteFloat(uv.Y) || uv.X < 0 || uv.Y < 0 || uv.X >= 1 || uv.Y >= 1 {
		return Vec2{}, ErrOutsidePage
	}

	x := int(math.Floor(uv.X * float64(page.Width)))
	y := int(math.Floor(uv.Y * float64(page.Height)))
	if x < 0 || y < 0 || x >= page.Width || y >= page.Height {
		return Vec2{}, ErrOutsidePage
	}
	index := y*page.Width + x
	if index < 0 || index >= len(page.Fibers) {
		return Vec2{}, ErrOutsidePage
	}
	return page.Fibers[index], nil
}

func worldFiberDirection(direction Vec2, du, dv, normal Vec3) Vec3 {
	candidate := Vec3{
		X: du.X*direction.X + dv.X*direction.Y,
		Y: du.Y*direction.X + dv.Y*direction.Y,
		Z: du.Z*direction.X + dv.Z*direction.Y,
	}
	n, ok := normalizedVec3(normal)
	if !ok {
		n = Vec3{Z: 1}
	}
	candidate = subtractVec3(candidate, scaleVec3(n, dotVec3(n, candidate)))
	if fiber, ok := normalizedVec3(candidate); ok {
		return fiber
	}
	if tangent, ok := normalizedVec3(subtractVec3(du, scaleVec3(n, dotVec3(n, du)))); ok {
		return tangent
	}
	return Vec3{X: 1}
}

func anisotropicSheenResponse(fiber Vec3, in ShadeInput, taps int, roughness float64) float64 {
	n, view, _, half := shadingBasis(in)
	envelope := velvetEnvelope(n, view, half, roughness)
	if envelope <= 0 {
		return 0
	}

	binormal := crossVec3(n, fiber)
	if b, ok := normalizedVec3(binormal); ok {
		binormal = b
	} else {
		binormal = crossVec3(n, Vec3{X: 1})
		if b, ok := normalizedVec3(binormal); ok {
			binormal = b
		} else {
			binormal = Vec3{Y: 1}
		}
	}

	total := 0.0
	for tap := 0; tap < taps; tap++ {
		offset := tapAngularOffset(tap, taps)
		sampled := addVec3(scaleVec3(fiber, math.Cos(offset)), scaleVec3(binormal, math.Sin(offset)))
		sampled, _ = normalizedVec3(sampled)
		total += envelope * fiberOrientationFactor(sampled, half, n, roughness)
	}
	return total / float64(taps)
}

func isotropicSheenResponse(in ShadeInput, roughness float64) float64 {
	n, view, _, half := shadingBasis(in)
	envelope := velvetEnvelope(n, view, half, roughness)
	isotropicOrientation := 0.5 + 0.25*(1-clamp01(roughness))
	return clamp01(envelope * isotropicOrientation)
}

func shadingBasis(in ShadeInput) (Vec3, Vec3, Vec3, Vec3) {
	n := normalizedOr(in.Normal, Vec3{Z: 1})
	view := normalizedOr(in.View, Vec3{Z: 1})
	light := normalizedOr(in.Light, Vec3{Z: 1})
	half, ok := normalizedVec3(addVec3(view, light))
	if !ok {
		half = n
	}
	return n, view, light, half
}

func velvetEnvelope(normal, view, half Vec3, roughness float64) float64 {
	normalHalf := clampFloat(dotVec3(normal, half), 0, 1)
	normalView := clampFloat(dotVec3(normal, view), 0, 1)
	tangentHalf := math.Sqrt(math.Max(0, 1-normalHalf*normalHalf))
	power := 0.65 + 0.35*clamp01(roughness)
	return tangentHalf * math.Pow(normalView, power)
}

func fiberOrientationFactor(fiber, half, normal Vec3, roughness float64) float64 {
	halfTangent := subtractVec3(half, scaleVec3(normal, dotVec3(normal, half)))
	halfTangentLength := lengthVec3(halfTangent)
	if halfTangentLength < 1e-14 {
		return 0.25
	}
	halfTangentDirection := scaleVec3(halfTangent, 1/halfTangentLength)
	alignment := clampFloat(dotVec3(fiber, halfTangentDirection), -1, 1)
	crossFiber := math.Max(0, 1-alignment*alignment)
	power := 1.25 + 2.25*(1-clamp01(roughness))
	return clamp01(0.25 + 0.75*math.Pow(crossFiber, power))
}

func tapAngularOffset(tap, taps int) float64 {
	if taps <= 1 {
		return 0
	}
	const halfSpread = 0.12
	position := float64(tap) - float64(taps-1)/2
	return position * (2 * halfSpread / float64(taps-1))
}

func composeClothColor(material ClothMaterial, sheenShare, diffuseShare float64, uvDirection Vec2, fiber Vec3, isotropic bool, in ShadeInput) Vec3 {
	lightColor := Vec3{
		X: nonnegativeFinite(in.LightColor.X),
		Y: nonnegativeFinite(in.LightColor.Y),
		Z: nonnegativeFinite(in.LightColor.Z),
	}
	normal := normalizedOr(in.Normal, Vec3{Z: 1})
	light := normalizedOr(in.Light, Vec3{Z: 1})
	incidence := clampFloat(dotVec3(normal, light), 0, 1)

	axisGain := Vec3{X: 1, Y: 1, Z: 1}
	if !isotropic {
		axisGain = Vec3{
			X: 0.82 + 0.18*math.Abs(uvDirection.X),
			Y: 0.82 + 0.18*math.Abs(uvDirection.Y),
			Z: 0.82 + 0.18*math.Abs(fiber.Z),
		}
	}

	base := [3]float64{material.BaseColor.X, material.BaseColor.Y, material.BaseColor.Z}
	sheen := [3]float64{material.SheenColor.X, material.SheenColor.Y, material.SheenColor.Z}
	gain := [3]float64{axisGain.X, axisGain.Y, axisGain.Z}
	lightChannel := [3]float64{lightColor.X, lightColor.Y, lightColor.Z}

	var color Vec3
	outputs := [3]*float64{&color.X, &color.Y, &color.Z}
	for channel := 0; channel < 3; channel++ {
		mixed := base[channel]*diffuseShare + sheen[channel]*sheenShare*gain[channel]
		value := mixed * material.Opacity * incidence * lightChannel[channel]
		if !finiteFloat(value) || value < 0 {
			value = 0
		}
		if value > lightChannel[channel] {
			value = lightChannel[channel]
		}
		*outputs[channel] = value
	}
	return color
}

func nonnegativeFinite(value float64) float64 {
	if !finiteFloat(value) || value < 0 {
		return 0
	}
	return value
}

func clamp01(value float64) float64 { return clampFloat(value, 0, 1) }

func clampFloat(value, minimum, maximum float64) float64 {
	if math.IsNaN(value) {
		return minimum
	}
	if value < minimum {
		return minimum
	}
	if value > maximum {
		return maximum
	}
	return value
}

func normalizedOr(value Vec3, fallback Vec3) Vec3 {
	if normalized, ok := normalizedVec3(value); ok {
		return normalized
	}
	return fallback
}

func normalizedVec3(value Vec3) (Vec3, bool) {
	if !finiteFloat(value.X) || !finiteFloat(value.Y) || !finiteFloat(value.Z) {
		return Vec3{}, false
	}
	length := math.Sqrt(dotVec3(value, value))
	if length <= 1e-18 {
		return Vec3{}, false
	}
	return scaleVec3(value, 1/length), true
}

func dotVec3(a, b Vec3) float64 {
	return a.X*b.X + a.Y*b.Y + a.Z*b.Z
}

func addVec3(a, b Vec3) Vec3 {
	return Vec3{X: a.X + b.X, Y: a.Y + b.Y, Z: a.Z + b.Z}
}

func subtractVec3(a, b Vec3) Vec3 {
	return Vec3{X: a.X - b.X, Y: a.Y - b.Y, Z: a.Z - b.Z}
}

func scaleVec3(value Vec3, scale float64) Vec3 {
	return Vec3{X: value.X * scale, Y: value.Y * scale, Z: value.Z * scale}
}

func lengthVec3(value Vec3) float64 {
	return math.Sqrt(dotVec3(value, value))
}

func crossVec3(a, b Vec3) Vec3 {
	return Vec3{
		X: a.Y*b.Z - a.Z*b.Y,
		Y: a.Z*b.X - a.X*b.Z,
		Z: a.X*b.Y - a.Y*b.X,
	}
}
