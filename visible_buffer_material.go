package task

import (
	"encoding/json"
	"errors"
	"hash/crc32"
	"math"
	"sort"
	"strings"
	"sync"
)

// Errors reported while registering materials, submitting visible records and
// resolving the deferred pixels.
var (
	ErrInvalidMaterial   = errors.New("invalid material")
	ErrDuplicateMaterial = errors.New("material already registered")
	ErrMaterialLimit     = errors.New("material table is full")
	ErrUnknownMaterial   = errors.New("material not found")
	ErrLayoutMismatch    = errors.New("vertex layout not accepted by the material")
	ErrInvalidRecord     = errors.New("invalid visible record")
	ErrPixelRange        = errors.New("pixel outside the target")
	ErrPendingFull       = errors.New("pending table is full")
	ErrBadConfig         = errors.New("invalid target configuration")
	ErrPackRange         = errors.New("record field outside the packed range")
	ErrBadSnapshot       = errors.New("malformed visibility snapshot")
)

const (
	// These are runtime limits as well as acceptance limits. A configuration
	// may request less work, but never more.
	maxBucketPixels   = 8192
	maxPendingRecords = 65536

	packedDepthScale     = 4.0
	packedDepthMax       = 16383.75
	packedInstanceMax    = 65535
	packedPrimitiveMax   = 4095
	packedBaryScale      = 63.0
	packedInstanceShift  = 16
	packedPrimitiveShift = 32
	packedBaryUShift     = 44
	packedBaryVShift     = 50
	packedWordMask       = (uint64(1) << 56) - 1

	snapshotVersion = 1
)

var placeholderColor = Vec3{X: 0.25, Y: 0.25, Z: 0.25}

var errRecordRange = errors.Join(ErrInvalidRecord, ErrPackRange)

// Vec2 is a pair of barycentric weights.
type Vec2 struct {
	X float64
	Y float64
}

// Vec3 is a linear color.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Material is one deferred shading material together with the vertex layouts
// it accepts.
type Material struct {
	ID      string
	Color   Vec3
	Layouts []string
}

// VisibleRecord is the per pixel visibility result of the opaque pass.
type VisibleRecord struct {
	Pixel       int
	Depth       float64
	InstanceID  int
	PrimitiveID int
	BaryU       float64
	BaryV       float64
	MaterialID  string
	LayoutID    string
	Generation  int
}

// VisibleConfig bounds the target, the pending table and the resolve work.
type VisibleConfig struct {
	Width        int
	Height       int
	BucketBudget int
	MaxPending   int
	MaxMaterials int
}

// ResolveReport summarises one resolve pass.
type ResolveReport struct {
	Resolved      int
	Stale         int
	BudgetSkipped int
	Placeholder   int
}

// BucketInfo reports the state of one material and layout bucket.
type BucketInfo struct {
	MaterialID string
	LayoutID   string
	Pending    int
	Resolved   int
	Limit      int
}

// BufferStats summarises the visible records and the resolve counters.
type BufferStats struct {
	Records    int
	Materials  int
	Pending    int
	Resolved   int
	Stale      int
	Generation int
	Layouts    int
}

type bucketKey struct {
	materialID string
	layoutID   string
}

type bucketState struct {
	pending  int
	resolved int
	limit    int
}

// VisibleBufferMaterial owns the visible records, the pending table, the
// material buckets and the visibility generation.
type VisibleBufferMaterial struct {
	mu sync.Mutex

	cfg VisibleConfig

	materials map[string]Material
	buckets   map[bucketKey]*bucketState
	records   map[int]VisibleRecord
	pending   map[int]struct{}
	colors    map[int]Vec3

	generation int
	stale      int
}

// NewVisibleBufferMaterial builds an empty buffer with the given limits.
func NewVisibleBufferMaterial(cfg VisibleConfig) *VisibleBufferMaterial {
	return &VisibleBufferMaterial{
		cfg:       cfg,
		materials: make(map[string]Material),
		buckets:   make(map[bucketKey]*bucketState),
		records:   make(map[int]VisibleRecord),
		pending:   make(map[int]struct{}),
		colors:    make(map[int]Vec3),
	}
}

// Config returns the limits the buffer was built with.
func (v *VisibleBufferMaterial) Config() VisibleConfig {
	return v.cfg
}

// RegisterMaterial validates and stores one material and its layouts.
func (v *VisibleBufferMaterial) RegisterMaterial(m Material) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := validateConfig(v.cfg); err != nil {
		return err
	}
	v.ensureMaps()
	m, err := normalizeMaterial(m)
	if err != nil {
		return err
	}
	if _, ok := v.materials[m.ID]; ok {
		return ErrDuplicateMaterial
	}
	if len(v.materials) >= v.cfg.MaxMaterials {
		return ErrMaterialLimit
	}

	v.materials[m.ID] = m
	for _, layoutID := range m.Layouts {
		key := bucketKey{materialID: m.ID, layoutID: layoutID}
		if _, ok := v.buckets[key]; !ok {
			v.buckets[key] = &bucketState{limit: effectiveBucketLimit(v.cfg)}
		}
	}
	return nil
}

// MaterialCount returns the number of registered materials.
func (v *VisibleBufferMaterial) MaterialCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.materials)
}

// BeginFrame clears the pending table, the colors and the bucket counters.
func (v *VisibleBufferMaterial) BeginFrame() error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := validateConfig(v.cfg); err != nil {
		return err
	}
	v.ensureMaps()
	v.records = make(map[int]VisibleRecord)
	v.pending = make(map[int]struct{})
	v.colors = make(map[int]Vec3)
	v.stale = 0
	for _, bucket := range v.buckets {
		bucket.pending = 0
		bucket.resolved = 0
		bucket.limit = effectiveBucketLimit(v.cfg)
	}
	return nil
}

// SubmitRecord keeps the winning visible record of one pixel.
func (v *VisibleBufferMaterial) SubmitRecord(r VisibleRecord) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := validateConfig(v.cfg); err != nil {
		return err
	}
	v.ensureMaps()
	if !v.validPixel(r.Pixel) {
		return ErrPixelRange
	}
	if !validRecordFields(r) {
		return errRecordRange
	}

	material, ok := v.materials[r.MaterialID]
	if !ok {
		return ErrUnknownMaterial
	}
	if !layoutAccepted(material, r.LayoutID) {
		return ErrLayoutMismatch
	}

	// Records submitted to the buffer belong to the visibility generation
	// that is current at submission time. A later bump makes them stale.
	r.Generation = v.generation

	old, hasOld := v.records[r.Pixel]
	if hasOld && old.Generation == v.generation {
		// Stale records must never beat a record written by the current
		// visibility pass, even if the stale depth happened to be nearer.
		if !(r.Depth < old.Depth) {
			return nil
		}
	}

	_, isPending := v.pending[r.Pixel]
	if !isPending && len(v.pending) >= maxPendingLimit(v.cfg) {
		return ErrPendingFull
	}

	newBucket := v.buckets[bucketKey{materialID: r.MaterialID, layoutID: r.LayoutID}]
	if isPending && hasOld {
		if oldBucket := v.buckets[bucketKey{materialID: old.MaterialID, layoutID: old.LayoutID}]; oldBucket != nil {
			decrementPending(oldBucket)
		}
	}

	v.records[r.Pixel] = r
	if !isPending {
		v.pending[r.Pixel] = struct{}{}
	}
	if newBucket != nil {
		newBucket.pending++
	}
	// A resolved color was produced for the old record. It is no longer a
	// valid answer for the pixel until the new record has been resolved.
	delete(v.colors, r.Pixel)
	return nil
}

// Record returns the winning visible record of one pixel.
func (v *VisibleBufferMaterial) Record(pixel int) (VisibleRecord, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := validateConfig(v.cfg); err != nil {
		return VisibleRecord{}, false, err
	}
	if !v.validPixel(pixel) {
		return VisibleRecord{}, false, ErrPixelRange
	}
	record, ok := v.records[pixel]
	if !ok {
		return VisibleRecord{}, false, nil
	}
	return record, true, nil
}

// Pending lists the unresolved pixels in ascending order.
func (v *VisibleBufferMaterial) Pending() []int {
	v.mu.Lock()
	defer v.mu.Unlock()

	pixels := make([]int, 0, len(v.pending))
	for pixel := range v.pending {
		pixels = append(pixels, pixel)
	}
	sort.Ints(pixels)
	return pixels
}

// Resolve shades the pending pixels honouring the per bucket budget and the
// visibility generation.
func (v *VisibleBufferMaterial) Resolve() (ResolveReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	report := ResolveReport{}
	if err := validateConfig(v.cfg); err != nil {
		return report, err
	}
	if len(v.pending) == 0 {
		return report, nil
	}

	pixels := make([]int, 0, len(v.pending))
	for pixel := range v.pending {
		pixels = append(pixels, pixel)
	}
	sort.Ints(pixels)

	for _, pixel := range pixels {
		record, ok := v.records[pixel]
		if !ok {
			delete(v.pending, pixel)
			report.Placeholder++
			continue
		}

		key := bucketKey{materialID: record.MaterialID, layoutID: record.LayoutID}
		bucket := v.buckets[key]

		if record.Generation != v.generation {
			// Stale work is discarded even when the bucket has no budget
			// left. A generation mismatch may never survive a resolve pass.
			delete(v.pending, pixel)
			delete(v.records, pixel)
			if bucket != nil {
				decrementPending(bucket)
			}
			v.colors[pixel] = placeholderColor
			report.Stale++
			report.Placeholder++
			continue
		}

		material, materialOK := v.materials[record.MaterialID]
		if !materialOK || !layoutAccepted(material, record.LayoutID) || bucket == nil {
			delete(v.pending, pixel)
			delete(v.records, pixel)
			if bucket != nil {
				decrementPending(bucket)
			}
			v.colors[pixel] = placeholderColor
			report.Placeholder++
			continue
		}

		if bucket.resolved >= bucket.limit {
			// The pixel stays exactly where it was in the pending table.
			report.BudgetSkipped++
			continue
		}

		bucket.resolved++
		decrementPending(bucket)
		report.Resolved++
		v.colors[pixel] = material.Color
		delete(v.pending, pixel)
	}

	v.stale += report.Stale
	return report, nil
}

// BumpVisibility raises the visibility generation and returns the new value.
func (v *VisibleBufferMaterial) BumpVisibility() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.generation++
	return v.generation
}

// Generation returns the current visibility generation.
func (v *VisibleBufferMaterial) Generation() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.generation
}

// Color returns the resolved color of one pixel.
func (v *VisibleBufferMaterial) Color(pixel int) (Vec3, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := validateConfig(v.cfg); err != nil {
		return Vec3{}, false, err
	}
	if !v.validPixel(pixel) {
		return Vec3{}, false, ErrPixelRange
	}
	color, ok := v.colors[pixel]
	return color, ok, nil
}

// Bucket reports one material and layout bucket.
func (v *VisibleBufferMaterial) Bucket(materialID, layoutID string) (BucketInfo, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	material, ok := v.materials[materialID]
	if !ok {
		return BucketInfo{}, ErrUnknownMaterial
	}
	if !layoutAccepted(material, layoutID) {
		return BucketInfo{}, ErrLayoutMismatch
	}
	key := bucketKey{materialID: materialID, layoutID: layoutID}
	bucket := v.buckets[key]
	if bucket == nil {
		bucket = &bucketState{limit: effectiveBucketLimit(v.cfg)}
		v.buckets[key] = bucket
	}
	return BucketInfo{
		MaterialID: materialID,
		LayoutID:   layoutID,
		Pending:    bucket.pending,
		Resolved:   bucket.resolved,
		Limit:      bucket.limit,
	}, nil
}

// PackRecord packs depth, instance, primitive and barycentrics into one word.
func (v *VisibleBufferMaterial) PackRecord(r VisibleRecord) (uint64, error) {
	if !finite(r.Depth) || r.Depth < 0 || r.Depth > packedDepthMax {
		return 0, ErrPackRange
	}
	if r.InstanceID < 0 || r.InstanceID > packedInstanceMax {
		return 0, ErrPackRange
	}
	if r.PrimitiveID < 0 || r.PrimitiveID > packedPrimitiveMax {
		return 0, ErrPackRange
	}
	if !finite(r.BaryU) || r.BaryU < 0 || r.BaryU > 1 {
		return 0, ErrPackRange
	}
	if !finite(r.BaryV) || r.BaryV < 0 || r.BaryV > 1 {
		return 0, ErrPackRange
	}

	depthWord := uint64(math.Round(r.Depth * packedDepthScale))
	baryUWord := uint64(math.Round(r.BaryU * packedBaryScale))
	baryVWord := uint64(math.Round(r.BaryV * packedBaryScale))

	word := depthWord |
		(uint64(r.InstanceID) << packedInstanceShift) |
		(uint64(r.PrimitiveID) << packedPrimitiveShift) |
		(baryUWord << packedBaryUShift) |
		(baryVWord << packedBaryVShift)
	return word, nil
}

// UnpackRecord unpacks one word into the four packed fields.
func (v *VisibleBufferMaterial) UnpackRecord(word uint64) (VisibleRecord, error) {
	if word > packedWordMask {
		return VisibleRecord{}, errRecordRange
	}
	const (
		instanceMask  = uint64(1)<<(packedPrimitiveShift-packedInstanceShift) - 1
		primitiveMask = uint64(1)<<(packedBaryUShift-packedPrimitiveShift) - 1
		baryUMask     = uint64(1)<<(packedBaryVShift-packedBaryUShift) - 1
		baryVMask     = uint64(1)<<(56-packedBaryVShift) - 1
		depthMask     = uint64(1)<<packedInstanceShift - 1
	)
	return VisibleRecord{
		Depth:       float64(word&depthMask) / packedDepthScale,
		InstanceID:  int((word >> packedInstanceShift) & instanceMask),
		PrimitiveID: int((word >> packedPrimitiveShift) & primitiveMask),
		BaryU:       float64((word>>packedBaryUShift)&baryUMask) / packedBaryScale,
		BaryV:       float64((word>>packedBaryVShift)&baryVMask) / packedBaryScale,
	}, nil
}

// Snapshot exports materials, records, colors, buckets and generation.
func (v *VisibleBufferMaterial) Snapshot() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	state := v.snapshotState()
	payload, err := json.Marshal(state)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: crc32.ChecksumIEEE(payload),
		Payload:  payload,
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the whole buffer state from a snapshot.
func (v *VisibleBufferMaterial) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Payload) == 0 ||
		crc32.ChecksumIEEE(envelope.Payload) != envelope.Checksum {
		return ErrBadSnapshot
	}
	var state snapshotState
	if err := json.Unmarshal(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if err := validateConfig(v.cfg); err != nil {
		return err
	}
	if state.Generation < 0 || state.Stale < 0 {
		return ErrBadSnapshot
	}

	materials := make(map[string]Material, len(state.Materials))
	normalized := make([]Material, 0, len(state.Materials))
	for _, stored := range state.Materials {
		m, err := normalizeMaterial(Material{ID: stored.ID, Color: stored.Color, Layouts: stored.Layouts})
		if err != nil {
			return ErrBadSnapshot
		}
		if _, duplicate := materials[m.ID]; duplicate {
			return ErrBadSnapshot
		}
		materials[m.ID] = m
		normalized = append(normalized, m)
	}
	if len(materials) > v.cfg.MaxMaterials {
		return ErrBadSnapshot
	}

	buckets := make(map[bucketKey]*bucketState)
	for _, m := range normalized {
		for _, layoutID := range m.Layouts {
			key := bucketKey{materialID: m.ID, layoutID: layoutID}
			buckets[key] = &bucketState{limit: effectiveBucketLimit(v.cfg)}
		}
	}
	seenBuckets := make(map[bucketKey]struct{}, len(state.Buckets))
	for _, stored := range state.Buckets {
		material, ok := materials[stored.MaterialID]
		if !ok || !layoutAccepted(material, stored.LayoutID) || stored.Resolved < 0 {
			return ErrBadSnapshot
		}
		key := bucketKey{materialID: stored.MaterialID, layoutID: stored.LayoutID}
		if _, duplicate := seenBuckets[key]; duplicate {
			return ErrBadSnapshot
		}
		seenBuckets[key] = struct{}{}
		bucket := buckets[key]
		if bucket == nil || stored.Resolved > bucket.limit {
			return ErrBadSnapshot
		}
		bucket.resolved = stored.Resolved
	}

	records := make(map[int]VisibleRecord, len(state.Records))
	for _, record := range state.Records {
		if !validPixelForConfig(v.cfg, record.Pixel) || !validRecordFields(record) || record.Generation < 0 {
			return ErrBadSnapshot
		}
		material, ok := materials[record.MaterialID]
		if !ok || !layoutAccepted(material, record.LayoutID) {
			return ErrBadSnapshot
		}
		if _, duplicate := records[record.Pixel]; duplicate {
			return ErrBadSnapshot
		}
		records[record.Pixel] = record
	}

	pending := make(map[int]struct{}, len(state.Pending))
	for _, pixel := range state.Pending {
		if !validPixelForConfig(v.cfg, pixel) {
			return ErrBadSnapshot
		}
		record, ok := records[pixel]
		if !ok {
			return ErrBadSnapshot
		}
		if _, duplicate := pending[pixel]; duplicate {
			return ErrBadSnapshot
		}
		if len(pending) >= maxPendingLimit(v.cfg) {
			return ErrBadSnapshot
		}
		pending[pixel] = struct{}{}
		bucket := buckets[bucketKey{materialID: record.MaterialID, layoutID: record.LayoutID}]
		if bucket == nil {
			return ErrBadSnapshot
		}
		bucket.pending++
	}

	colors := make(map[int]Vec3, len(state.Colors))
	for _, stored := range state.Colors {
		if !validPixelForConfig(v.cfg, stored.Pixel) || !validColor(stored.Color) {
			return ErrBadSnapshot
		}
		if _, duplicate := colors[stored.Pixel]; duplicate {
			return ErrBadSnapshot
		}
		colors[stored.Pixel] = stored.Color
	}

	v.materials = materials
	v.buckets = buckets
	v.records = records
	v.pending = pending
	v.colors = colors
	v.generation = state.Generation
	v.stale = state.Stale
	return nil
}

// Stats reports records, materials, pending pixels and resolve counters.
func (v *VisibleBufferMaterial) Stats() BufferStats {
	v.mu.Lock()
	defer v.mu.Unlock()

	resolved := 0
	for _, bucket := range v.buckets {
		resolved += bucket.resolved
	}
	layouts := 0
	for _, material := range v.materials {
		layouts += len(material.Layouts)
	}
	return BufferStats{
		Records:    len(v.records),
		Materials:  len(v.materials),
		Pending:    len(v.pending),
		Resolved:   resolved,
		Stale:      v.stale,
		Generation: v.generation,
		Layouts:    layouts,
	}
}

func validateConfig(cfg VisibleConfig) error {
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return ErrBadConfig
	}
	if cfg.BucketBudget < 0 || cfg.MaxPending < 0 || cfg.MaxMaterials < 0 {
		return ErrBadConfig
	}
	if cfg.Width > math.MaxInt/cfg.Height {
		return ErrBadConfig
	}
	return nil
}

func (v *VisibleBufferMaterial) ensureMaps() {
	if v.materials == nil {
		v.materials = make(map[string]Material)
	}
	if v.buckets == nil {
		v.buckets = make(map[bucketKey]*bucketState)
	}
	if v.records == nil {
		v.records = make(map[int]VisibleRecord)
	}
	if v.pending == nil {
		v.pending = make(map[int]struct{})
	}
	if v.colors == nil {
		v.colors = make(map[int]Vec3)
	}
}

func (v *VisibleBufferMaterial) validPixel(pixel int) bool {
	return validPixelForConfig(v.cfg, pixel)
}

func validPixelForConfig(cfg VisibleConfig, pixel int) bool {
	if cfg.Width <= 0 || cfg.Height <= 0 || pixel < 0 {
		return false
	}
	if cfg.Width > math.MaxInt/cfg.Height {
		return false
	}
	return pixel < cfg.Width*cfg.Height
}

func effectiveBucketLimit(cfg VisibleConfig) int {
	if cfg.BucketBudget < maxBucketPixels {
		return cfg.BucketBudget
	}
	return maxBucketPixels
}

func maxPendingLimit(cfg VisibleConfig) int {
	if cfg.MaxPending < maxPendingRecords {
		return cfg.MaxPending
	}
	return maxPendingRecords
}

func normalizeMaterial(m Material) (Material, error) {
	if strings.TrimSpace(m.ID) == "" {
		return Material{}, ErrInvalidMaterial
	}
	if !validColor(m.Color) {
		return Material{}, ErrInvalidMaterial
	}
	if len(m.Layouts) == 0 {
		return Material{}, ErrInvalidMaterial
	}
	layouts := make([]string, 0, len(m.Layouts))
	seen := make(map[string]struct{}, len(m.Layouts))
	for _, layoutID := range m.Layouts {
		if strings.TrimSpace(layoutID) == "" {
			return Material{}, ErrInvalidMaterial
		}
		if _, ok := seen[layoutID]; ok {
			continue
		}
		seen[layoutID] = struct{}{}
		layouts = append(layouts, layoutID)
	}
	m.Layouts = layouts
	return m, nil
}

func validColor(color Vec3) bool {
	return finite(color.X) && finite(color.Y) && finite(color.Z) &&
		color.X >= 0 && color.Y >= 0 && color.Z >= 0
}

func validRecordFields(r VisibleRecord) bool {
	if !finite(r.Depth) || r.Depth < 0 || r.Depth > packedDepthMax {
		return false
	}
	if r.InstanceID < 0 || r.InstanceID > packedInstanceMax {
		return false
	}
	if r.PrimitiveID < 0 || r.PrimitiveID > packedPrimitiveMax {
		return false
	}
	if !finite(r.BaryU) || r.BaryU < 0 || r.BaryU > 1 {
		return false
	}
	if !finite(r.BaryV) || r.BaryV < 0 || r.BaryV > 1 {
		return false
	}
	return true
}

func layoutAccepted(material Material, layoutID string) bool {
	for _, candidate := range material.Layouts {
		if candidate == layoutID {
			return true
		}
	}
	return false
}

func decrementPending(bucket *bucketState) {
	if bucket.pending > 0 {
		bucket.pending--
	}
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum uint32          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotState struct {
	Materials  []snapshotMaterial `json:"materials"`
	Records    []VisibleRecord    `json:"records"`
	Colors     []snapshotColor    `json:"colors"`
	Buckets    []snapshotBucket   `json:"buckets"`
	Pending    []int              `json:"pending"`
	Generation int                `json:"generation"`
	Stale      int                `json:"stale"`
}

type snapshotMaterial struct {
	ID      string   `json:"id"`
	Color   Vec3     `json:"color"`
	Layouts []string `json:"layouts"`
}

type snapshotColor struct {
	Pixel int  `json:"pixel"`
	Color Vec3 `json:"color"`
}

type snapshotBucket struct {
	MaterialID string `json:"materialID"`
	LayoutID   string `json:"layoutID"`
	Resolved   int    `json:"resolved"`
}

func (v *VisibleBufferMaterial) snapshotState() snapshotState {
	materialIDs := make([]string, 0, len(v.materials))
	for materialID := range v.materials {
		materialIDs = append(materialIDs, materialID)
	}
	sort.Strings(materialIDs)
	materials := make([]snapshotMaterial, 0, len(materialIDs))
	for _, materialID := range materialIDs {
		material := v.materials[materialID]
		materials = append(materials, snapshotMaterial{
			ID:      material.ID,
			Color:   material.Color,
			Layouts: append([]string(nil), material.Layouts...),
		})
	}

	pixels := make([]int, 0, len(v.records))
	for pixel := range v.records {
		pixels = append(pixels, pixel)
	}
	sort.Ints(pixels)
	records := make([]VisibleRecord, 0, len(pixels))
	for _, pixel := range pixels {
		records = append(records, v.records[pixel])
	}

	colorPixels := make([]int, 0, len(v.colors))
	for pixel := range v.colors {
		colorPixels = append(colorPixels, pixel)
	}
	sort.Ints(colorPixels)
	colors := make([]snapshotColor, 0, len(colorPixels))
	for _, pixel := range colorPixels {
		colors = append(colors, snapshotColor{Pixel: pixel, Color: v.colors[pixel]})
	}

	bucketKeys := make([]bucketKey, 0, len(v.buckets))
	for key := range v.buckets {
		bucketKeys = append(bucketKeys, key)
	}
	sort.Slice(bucketKeys, func(i, j int) bool {
		if bucketKeys[i].materialID != bucketKeys[j].materialID {
			return bucketKeys[i].materialID < bucketKeys[j].materialID
		}
		return bucketKeys[i].layoutID < bucketKeys[j].layoutID
	})
	buckets := make([]snapshotBucket, 0, len(bucketKeys))
	for _, key := range bucketKeys {
		buckets = append(buckets, snapshotBucket{
			MaterialID: key.materialID,
			LayoutID:   key.layoutID,
			Resolved:   v.buckets[key].resolved,
		})
	}

	pending := make([]int, 0, len(v.pending))
	for pixel := range v.pending {
		pending = append(pending, pixel)
	}
	sort.Ints(pending)

	return snapshotState{
		Materials:  materials,
		Records:    records,
		Colors:     colors,
		Buckets:    buckets,
		Pending:    pending,
		Generation: v.generation,
		Stale:      v.stale,
	}
}
