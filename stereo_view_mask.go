package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

// Errors reported while registering cameras and instances and while
// publishing the stereo command table.
var (
	ErrBadEye            = errors.New("eye index must be zero or one")
	ErrBadMatrix         = errors.New("invalid view projection matrix")
	ErrCameraMissing     = errors.New("camera missing for an eye")
	ErrInvalidInstance   = errors.New("invalid instance")
	ErrDuplicateInstance = errors.New("instance already registered")
	ErrInstanceLimit     = errors.New("instance table is full")
	ErrInstanceNotFound  = errors.New("instance not found")
	ErrBadMask           = errors.New("view mask outside the two view bits")
	ErrBadSlice          = errors.New("empty eye slice target")
	ErrNoCommands        = errors.New("no published command table")
	ErrStaleMasks        = errors.New("view masks do not match the cameras")
	ErrBadSnapshot       = errors.New("malformed stereo snapshot")
)

const (
	snapshotMagic   = "stereo-view-mask/v1"
	snapshotVersion = 1
)

// Vec3 is a point in world space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Mat4 is a row major four by four matrix applied as M times a column
// vector (x, y, z, 1).
type Mat4 struct {
	M [16]float64
}

// Instance is one instanced draw candidate with its declared view mask.
type Instance struct {
	ID         string
	Center     Vec3
	Radius     float64
	ViewMask   uint8
	IndexCount int
}

// DrawItem is one entry of the published command table.
type DrawItem struct {
	InstanceID string
	ViewMask   uint8
	IndexCount int
}

// FrameReport summarises one command table build.
type FrameReport struct {
	Instances    int
	Culled       int
	Dropped      int
	LeftCount    int
	RightCount   int
	LeftIndices  int
	RightIndices int
	InvalidEyes  []int
	Generation   int
}

// StereoConfig bounds the instance table and the per eye index budget.
type StereoConfig struct {
	MaxInstances  int
	MaxEyeIndices int
}

// StereoStats summarises instances and published command tables.
type StereoStats struct {
	Instances  int
	Commands   int
	Builds     int
	Culled     int
	Dropped    int
	Generation int
}

type instanceRecord struct {
	ID         string  `json:"id"`
	Center     Vec3    `json:"center"`
	Radius     float64 `json:"radius"`
	ViewMask   uint8   `json:"view_mask"`
	IndexCount int     `json:"index_count"`
}

type snapshotPayload struct {
	Magic      string           `json:"magic"`
	Version    int              `json:"version"`
	Config     StereoConfig     `json:"config"`
	Generation int              `json:"generation"`
	Cameras    [2]Mat4          `json:"cameras"`
	CameraSet  [2]bool          `json:"camera_set"`
	Slices     [2]string        `json:"slices"`
	SliceSet   [2]bool          `json:"slice_set"`
	Instances  []instanceRecord `json:"instances"`
	HasTable   bool             `json:"has_table"`
	PubGen     int              `json:"pub_gen"`
	Commands   []DrawItem       `json:"commands"`
	PubMask    map[string]uint8 `json:"pub_mask"`
	Counts     [2]int           `json:"counts"`
	Indices    [2]int           `json:"indices"`
	Valid      [2]bool          `json:"valid"`
	Invalid    []int            `json:"invalid"`
	Stats      StereoStats      `json:"stats"`
}

type plane struct {
	A float64
	B float64
	C float64
	D float64
}

// StereoViewMask owns the two cameras, the per instance view masks, the eye
// slice bindings and the published command table.
type StereoViewMask struct {
	cfg StereoConfig
	mu  sync.Mutex

	generation int
	cameras    [2]Mat4
	cameraSet  [2]bool

	sliceTarget [2]string
	sliceBound  [2]bool

	instances map[string]*instanceRecord

	hasTable bool
	pubGen   int
	commands []DrawItem
	pubMask  map[string]uint8
	eyeCount [2]int
	eyeIndex [2]int
	eyeValid [2]bool
	invalid  []int
	stats    StereoStats
}

// NewStereoViewMask builds an empty stereo view model with the given limits.
func NewStereoViewMask(cfg StereoConfig) *StereoViewMask {
	return &StereoViewMask{
		cfg:       cfg,
		instances: make(map[string]*instanceRecord),
	}
}

// Config returns the limits the model was built with.
func (s *StereoViewMask) Config() StereoConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// SetCamera stores the view projection matrix of one eye.
func (s *StereoViewMask) SetCamera(eye int, viewProj Mat4) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validEye(eye) {
		return ErrBadEye
	}
	if !matrixFinite(viewProj) {
		return ErrBadMatrix
	}
	s.cameras[eye] = viewProj
	s.cameraSet[eye] = true
	s.generation++
	return nil
}

// CameraGeneration returns the generation of the camera pair.
func (s *StereoViewMask) CameraGeneration() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// AddInstance validates and registers one instance.
func (s *StereoViewMask) AddInstance(inst Instance) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(inst.ID) == "" {
		return ErrInvalidInstance
	}
	if !vec3Finite(inst.Center) || !positiveFinite(inst.Radius) {
		return ErrInvalidInstance
	}
	if inst.IndexCount < 0 {
		return ErrInvalidInstance
	}
	if !validViewMask(inst.ViewMask) {
		return ErrBadMask
	}
	if s.cfg.MaxInstances > 0 && len(s.instances) >= s.cfg.MaxInstances {
		return ErrInstanceLimit
	}
	if s.instances == nil {
		s.instances = make(map[string]*instanceRecord)
	}
	if _, exists := s.instances[inst.ID]; exists {
		return ErrDuplicateInstance
	}
	s.instances[inst.ID] = &instanceRecord{
		ID:         inst.ID,
		Center:     inst.Center,
		Radius:     inst.Radius,
		ViewMask:   inst.ViewMask,
		IndexCount: inst.IndexCount,
	}
	return nil
}

// InstanceCount returns the number of registered instances.
func (s *StereoViewMask) InstanceCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.instances)
}

// BindSlice binds the output target slice of one eye.
func (s *StereoViewMask) BindSlice(eye int, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validEye(eye) {
		return ErrBadEye
	}
	if strings.TrimSpace(target) == "" {
		return ErrBadSlice
	}
	s.sliceTarget[eye] = target
	s.sliceBound[eye] = true
	s.refreshEyeValidityLocked()
	return nil
}

// ClearSlice removes the output target binding of one eye.
func (s *StereoViewMask) ClearSlice(eye int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validEye(eye) {
		return ErrBadEye
	}
	s.sliceTarget[eye] = ""
	s.sliceBound[eye] = false
	s.refreshEyeValidityLocked()
	return nil
}

// SliceTarget returns the bound target of one eye.
func (s *StereoViewMask) SliceTarget(eye int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validEye(eye) {
		return "", ErrBadEye
	}
	if !s.sliceBound[eye] {
		return "", nil
	}
	return s.sliceTarget[eye], nil
}

// CullSphere returns the raw visibility bits of one instance for the two
// cameras.
func (s *StereoViewMask) CullSphere(instanceID string) (uint8, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.instances[instanceID]
	if !ok {
		return 0, ErrInstanceNotFound
	}
	return s.cullRawLocked(rec), nil
}

// BuildCommands culls every instance, seals the masks and publishes the
// command table.
func (s *StereoViewMask) BuildCommands() (FrameReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.cameraSet[0] || !s.cameraSet[1] {
		return FrameReport{}, ErrCameraMissing
	}

	ids := make([]string, 0, len(s.instances))
	for id := range s.instances {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	masks := make(map[string]uint8, len(ids))
	commands := make([]DrawItem, 0, len(ids))
	used := [2]int{}
	culled := 0
	dropped := 0

	for _, id := range ids {
		rec := s.instances[id]
		mask := s.cullRawLocked(rec) & rec.ViewMask
		masks[id] = mask
		if mask == 0 {
			culled++
			continue
		}

		cost := [2]int{}
		for eye := 0; eye < 2; eye++ {
			if mask&(1<<uint(eye)) != 0 {
				cost[eye] = rec.IndexCount
			}
		}
		if !s.fitsBudgetLocked(used, cost) {
			dropped++
			continue
		}
		for eye := 0; eye < 2; eye++ {
			used[eye] += cost[eye]
		}
		commands = append(commands, DrawItem{
			InstanceID: id,
			ViewMask:   mask,
			IndexCount: rec.IndexCount,
		})
	}

	var counts, indices [2]int
	for _, command := range commands {
		for eye := 0; eye < 2; eye++ {
			if command.ViewMask&(1<<uint(eye)) != 0 {
				counts[eye]++
				indices[eye] += command.IndexCount
			}
		}
	}

	s.hasTable = true
	s.pubGen = s.generation
	s.commands = commands
	s.pubMask = masks
	s.eyeCount = counts
	s.eyeIndex = indices
	s.refreshEyeValidityLocked()

	s.stats.Instances = len(ids)
	s.stats.Commands = len(commands)
	s.stats.Builds++
	s.stats.Culled += culled
	s.stats.Dropped += dropped
	s.stats.Generation = s.generation

	return FrameReport{
		Instances:    len(ids),
		Culled:       culled,
		Dropped:      dropped,
		LeftCount:    counts[0],
		RightCount:   counts[1],
		LeftIndices:  indices[0],
		RightIndices: indices[1],
		InvalidEyes:  append([]int(nil), s.invalid...),
		Generation:   s.generation,
	}, nil
}

// Commands returns the published command table ordered by instance id.
func (s *StereoViewMask) Commands() ([]DrawItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.publishedLocked(); err != nil {
		return nil, err
	}
	return append([]DrawItem(nil), s.commands...), nil
}

// EyeIndices returns the published index count of one eye.
func (s *StereoViewMask) EyeIndices(eye int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validEye(eye) {
		return 0, ErrBadEye
	}
	if err := s.publishedLocked(); err != nil {
		return 0, err
	}
	return s.eyeIndex[eye], nil
}

// EyeValid reports whether one eye produced a usable output this frame.
func (s *StereoViewMask) EyeValid(eye int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validEye(eye) || s.publishedLocked() != nil {
		return false
	}
	return s.eyeValid[eye]
}

// EyeMask returns the published view mask of one instance.
func (s *StereoViewMask) EyeMask(instanceID string) (uint8, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.publishedLocked(); err != nil {
		return 0, err
	}
	if _, ok := s.instances[instanceID]; !ok {
		return 0, ErrInstanceNotFound
	}
	return s.pubMask[instanceID], nil
}

// Snapshot exports cameras, instances, slice bindings and the command table.
func (s *StereoViewMask) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ids := sortedIDs(s.instances)
	instances := make([]instanceRecord, 0, len(ids))
	for _, id := range ids {
		rec := *s.instances[id]
		instances = append(instances, rec)
	}

	payload := snapshotPayload{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     s.cfg,
		Generation: s.generation,
		Cameras:    s.cameras,
		CameraSet:  s.cameraSet,
		Slices:     s.sliceTarget,
		SliceSet:   s.sliceBound,
		Instances:  instances,
		HasTable:   s.hasTable,
		PubGen:     s.pubGen,
		Commands:   append([]DrawItem(nil), s.commands...),
		PubMask:    cloneMask(s.pubMask),
		Counts:     s.eyeCount,
		Indices:    s.eyeIndex,
		Valid:      s.eyeValid,
		Invalid:    append([]int(nil), s.invalid...),
		Stats:      s.stats,
	}
	return json.Marshal(payload)
}

// Restore replaces the whole stereo state from a snapshot.
func (s *StereoViewMask) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Magic != snapshotMagic || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(&payload); err != nil {
		return ErrBadSnapshot
	}

	instances := make(map[string]*instanceRecord, len(payload.Instances))
	for i := range payload.Instances {
		rec := payload.Instances[i]
		instances[rec.ID] = &rec
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = payload.Config
	s.generation = payload.Generation
	s.cameras = payload.Cameras
	s.cameraSet = payload.CameraSet
	s.sliceTarget = payload.Slices
	s.sliceBound = payload.SliceSet
	s.instances = instances
	s.hasTable = payload.HasTable
	s.pubGen = payload.PubGen
	s.commands = append([]DrawItem(nil), payload.Commands...)
	s.pubMask = cloneMask(payload.PubMask)
	s.eyeCount = payload.Counts
	s.eyeIndex = payload.Indices
	s.eyeValid = payload.Valid
	s.invalid = append([]int(nil), payload.Invalid...)
	s.stats = payload.Stats
	return nil
}

// Stats reports instances, command tables and culling counters.
func (s *StereoViewMask) Stats() StereoStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

func (s *StereoViewMask) refreshEyeValidityLocked() {
	if !s.hasTable {
		return
	}
	var valid [2]bool
	invalid := make([]int, 0, 2)
	for eye := 0; eye < 2; eye++ {
		valid[eye] = s.sliceBound[eye] && s.eyeCount[eye] > 0
		if !valid[eye] {
			invalid = append(invalid, eye)
		}
	}
	s.eyeValid = valid
	s.invalid = invalid
}

func (s *StereoViewMask) publishedLocked() error {
	if !s.hasTable {
		return ErrNoCommands
	}
	if s.pubGen != s.generation {
		return ErrStaleMasks
	}
	return nil
}

func (s *StereoViewMask) cullRawLocked(rec *instanceRecord) uint8 {
	var mask uint8
	for eye := 0; eye < 2; eye++ {
		if sphereVisible(s.cameras[eye], rec.Center, rec.Radius) {
			mask |= 1 << uint(eye)
		}
	}
	return mask
}

func (s *StereoViewMask) fitsBudgetLocked(used, cost [2]int) bool {
	limit := s.cfg.MaxEyeIndices
	if limit <= 0 {
		return true
	}
	for eye := 0; eye < 2; eye++ {
		if cost[eye] == 0 {
			continue
		}
		if cost[eye] > limit-used[eye] {
			return false
		}
	}
	return true
}

func validateSnapshot(p *snapshotPayload) error {
	if p.Config.MaxInstances > 0 && len(p.Instances) > p.Config.MaxInstances {
		return ErrBadSnapshot
	}
	if p.Generation < 0 || p.PubGen < 0 || p.PubGen > p.Generation {
		return ErrBadSnapshot
	}
	if p.Counts[0] < 0 || p.Counts[1] < 0 ||
		p.Indices[0] < 0 || p.Indices[1] < 0 {
		return ErrBadSnapshot
	}
	if p.Stats.Instances < 0 || p.Stats.Commands < 0 || p.Stats.Builds < 0 ||
		p.Stats.Culled < 0 || p.Stats.Dropped < 0 {
		return ErrBadSnapshot
	}

	seen := make(map[string]struct{}, len(p.Instances))
	for _, rec := range p.Instances {
		if strings.TrimSpace(rec.ID) == "" ||
			!vec3Finite(rec.Center) ||
			!positiveFinite(rec.Radius) ||
			rec.IndexCount < 0 ||
			!validViewMask(rec.ViewMask) {
			return ErrBadSnapshot
		}
		if _, exists := seen[rec.ID]; exists {
			return ErrBadSnapshot
		}
		seen[rec.ID] = struct{}{}
	}

	for eye := 0; eye < 2; eye++ {
		if p.CameraSet[eye] && !matrixFinite(p.Cameras[eye]) {
			return ErrBadSnapshot
		}
		if p.SliceSet[eye] && strings.TrimSpace(p.Slices[eye]) == "" {
			return ErrBadSnapshot
		}
	}

	if !p.HasTable {
		if len(p.Commands) != 0 || len(p.PubMask) != 0 ||
			p.Counts != [2]int{} || p.Indices != [2]int{} ||
			p.Valid != [2]bool{} || len(p.Invalid) != 0 {
			return ErrBadSnapshot
		}
		return nil
	}
	if p.Stats.Commands != len(p.Commands) {
		return ErrBadSnapshot
	}

	byID := make(map[string]instanceRecord, len(p.Instances))
	for _, rec := range p.Instances {
		byID[rec.ID] = rec
	}
	lastID := ""
	var counts, indices [2]int
	for i, command := range p.Commands {
		rec, exists := byID[command.InstanceID]
		if !exists ||
			!validViewMask(command.ViewMask) ||
			command.ViewMask&^rec.ViewMask != 0 ||
			p.PubMask[command.InstanceID] != command.ViewMask ||
			command.IndexCount < 0 ||
			command.IndexCount != rec.IndexCount {
			return ErrBadSnapshot
		}
		if i > 0 && command.InstanceID <= lastID {
			return ErrBadSnapshot
		}
		lastID = command.InstanceID
		for eye := 0; eye < 2; eye++ {
			if command.ViewMask&(1<<uint(eye)) != 0 {
				counts[eye]++
				indices[eye] += command.IndexCount
			}
		}
	}
	for id, mask := range p.PubMask {
		rec, exists := byID[id]
		if !exists || mask&^uint8(3) != 0 || mask&^rec.ViewMask != 0 {
			return ErrBadSnapshot
		}
	}
	if p.Counts != counts || p.Indices != indices {
		return ErrBadSnapshot
	}
	var valid [2]bool
	invalid := make([]int, 0, 2)
	for eye := 0; eye < 2; eye++ {
		valid[eye] = p.SliceSet[eye] && counts[eye] > 0
		if !valid[eye] {
			invalid = append(invalid, eye)
		}
	}
	if p.Valid != valid || len(p.Invalid) != len(invalid) {
		return ErrBadSnapshot
	}
	for i, eye := range p.Invalid {
		if eye != invalid[i] {
			return ErrBadSnapshot
		}
	}
	return nil
}

func sortedIDs(instances map[string]*instanceRecord) []string {
	ids := make([]string, 0, len(instances))
	for id := range instances {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func cloneMask(src map[string]uint8) map[string]uint8 {
	if src == nil {
		return nil
	}
	dst := make(map[string]uint8, len(src))
	for id, mask := range src {
		dst[id] = mask
	}
	return dst
}

func validEye(eye int) bool {
	return eye == 0 || eye == 1
}

func validViewMask(mask uint8) bool {
	return mask != 0 && mask&^uint8(3) == 0
}

func positiveFinite(value float64) bool {
	return value > 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func vec3Finite(v Vec3) bool {
	return finite(v.X) && finite(v.Y) && finite(v.Z)
}

func matrixFinite(m Mat4) bool {
	for _, value := range m.M {
		if !finite(value) {
			return false
		}
	}
	return true
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func sphereVisible(viewProj Mat4, center Vec3, radius float64) bool {
	planes := extractPlanes(viewProj)
	for _, p := range planes {
		norm := math.Hypot(math.Hypot(p.A, p.B), p.C)
		if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
			continue
		}
		distance := (p.A*center.X + p.B*center.Y + p.C*center.Z + p.D) / norm
		if distance < -radius {
			return false
		}
	}
	return true
}

func extractPlanes(m Mat4) [6]plane {
	row0 := [4]float64{m.M[0], m.M[1], m.M[2], m.M[3]}
	row1 := [4]float64{m.M[4], m.M[5], m.M[6], m.M[7]}
	row2 := [4]float64{m.M[8], m.M[9], m.M[10], m.M[11]}
	row3 := [4]float64{m.M[12], m.M[13], m.M[14], m.M[15]}

	return [6]plane{
		planeFromRows(row3, row0, 1),
		planeFromRows(row3, row0, -1),
		planeFromRows(row3, row1, 1),
		planeFromRows(row3, row1, -1),
		planeFromRows(row3, row2, 1),
		planeFromRows(row3, row2, -1),
	}
}

func planeFromRows(w, axis [4]float64, sign float64) plane {
	return plane{
		A: w[0] + sign*axis[0],
		B: w[1] + sign*axis[1],
		C: w[2] + sign*axis[2],
		D: w[3] + sign*axis[3],
	}
}
